package oidc_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/oidc"
	"github.com/ZacxDev/muster/internal/oidc/oidctest"
)

const redirect = "https://muster.example.test/auth/oidc/callback"

func newProvider(t *testing.T, f *oidctest.Fake, issuer string) *oidc.Provider {
	t.Helper()
	p, err := oidc.New(oidc.Config{Issuer: issuer, ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
		RedirectURL: redirect, Now: f.Now})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// flow runs one authorization: the URL muster would redirect to, the
// provider's answer for sub, and the code exchange. It returns the tokens and
// the nonce the flow was given.
func flow(t *testing.T, f *oidctest.Fake, p *oidc.Provider, sub string) (oidc.Tokens, string, error) {
	t.Helper()
	state, _ := oidc.RandomString(16)
	nonce, _ := oidc.RandomString(16)
	verifier, _ := oidc.RandomString(32)
	u, err := p.AuthCodeURL(context.Background(), state, nonce, verifier, false)
	if err != nil {
		t.Fatal(err)
	}
	back := f.Authorize(t, u, sub)
	if back.Get("state") != state {
		t.Fatalf("state came back %q, want %q", back.Get("state"), state)
	}
	tok, err := p.Exchange(context.Background(), back.Get("code"), verifier)
	return tok, nonce, err
}

func addAlice(f *oidctest.Fake) {
	f.AddUser(oidctest.User{Sub: "1001", Email: "alice@example.test", EmailVerified: true, Username: "alice",
		Roles: []string{"internal-tools", "tester"}})
}

func TestTheHappyPathVerifiesAndReadsRoles(t *testing.T) {
	f := oidctest.New(t)
	addAlice(f)
	p := newProvider(t, f, f.Issuer())
	tok, nonce, err := flow(t, f, p, "1001")
	if err != nil {
		t.Fatal(err)
	}
	if tok.RefreshToken == "" {
		t.Fatal("no refresh token")
	}
	c, err := p.VerifyIDToken(context.Background(), tok.IDToken, nonce)
	if err != nil {
		t.Fatalf("an honest id_token was refused: %v", err)
	}
	if c.Subject != "1001" || c.AuthTime.IsZero() {
		t.Fatalf("claims = %+v", c)
	}
	ui, err := p.UserInfo(context.Background(), tok.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if ui.Subject != "1001" || ui.Email != "alice@example.test" || !ui.EmailVerified || ui.PreferredUsername != "alice" {
		t.Fatalf("userinfo = %+v", ui)
	}
	if !ui.HasRole("roles", "internal-tools") || ui.HasRole("roles", "internal") || ui.HasRole("groups", "internal-tools") || ui.HasRole("roles", "") {
		t.Fatalf("HasRole is not an exact member test: roles = %v", ui.Roles("roles"))
	}
}

// TestTheIssuerIsPinnedExactly: a discovery document naming another issuer —
// even only by a trailing slash — is refused, and so is an id_token whose iss
// differs.
func TestTheIssuerIsPinnedExactly(t *testing.T) {
	f := oidctest.New(t)
	p := newProvider(t, f, f.Issuer()+"/")
	if _, err := p.Discover(context.Background()); !errors.Is(err, oidc.ErrIssuerMismatch) {
		t.Fatalf("a discovery document with another issuer: err = %v, want ErrIssuerMismatch", err)
	}
	// The positive control: the exact issuer discovers.
	if _, err := newProvider(t, f, f.Issuer()).Discover(context.Background()); err != nil {
		t.Fatalf("the exact issuer did not discover: %v", err)
	}
}

func TestEachIDTokenCheckRefusesOnItsOwn(t *testing.T) {
	wrong := "not-the-nonce"
	empty := ""
	noSub := ""
	cases := []struct {
		name   string
		tamper oidctest.Tamper
		want   error
	}{
		{"wrong issuer", oidctest.Tamper{Issuer: "https://idp.other.example.test"}, oidc.ErrTokenIssuer},
		{"wrong audience", oidctest.Tamper{Audience: []string{"someone-else"}}, oidc.ErrTokenAudience},
		{"several audiences, azp not us", oidctest.Tamper{Audience: []string{oidctest.ClientID, "x"}, Azp: "x"}, oidc.ErrTokenAudience},
		{"expired", oidctest.Tamper{ExpIn: -3 * time.Minute}, oidc.ErrTokenExpired},
		{"issued in the future", oidctest.Tamper{IatIn: 10 * time.Minute}, oidc.ErrTokenIssuedAt},
		{"another nonce", oidctest.Tamper{Nonce: &wrong}, oidc.ErrTokenNonce},
		{"no nonce", oidctest.Tamper{Nonce: &empty}, oidc.ErrTokenNonce},
		{"no subject", oidctest.Tamper{Subject: &noSub}, oidc.ErrTokenSubject},
		{"signed with another key", oidctest.Tamper{OtherKey: true}, oidc.ErrTokenSignature},
		{"alg HS256", oidctest.Tamper{Alg: "HS256"}, oidc.ErrTokenAlg},
		{"alg none", oidctest.Tamper{Alg: "none"}, oidc.ErrTokenAlg},
		{"alg RS256 not listed by the provider", oidctest.Tamper{Alg: "RS256"}, oidc.ErrTokenAlg},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := oidctest.New(t)
			addAlice(f)
			p := newProvider(t, f, f.Issuer())
			f.SetTamper(c.tamper)
			tok, nonce, err := flow(t, f, p, "1001")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.VerifyIDToken(context.Background(), tok.IDToken, nonce); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}
}

func TestAnEmptyExpectedNonceIsRefused(t *testing.T) {
	f := oidctest.New(t)
	addAlice(f)
	p := newProvider(t, f, f.Issuer())
	empty := ""
	f.SetTamper(oidctest.Tamper{Nonce: &empty})
	tok, _, err := flow(t, f, p, "1001")
	if err != nil {
		t.Fatal(err)
	}
	// A token with no nonce must not pass against an empty expectation.
	if _, err := p.VerifyIDToken(context.Background(), tok.IDToken, ""); !errors.Is(err, oidc.ErrTokenNonce) {
		t.Fatalf("err = %v, want ErrTokenNonce", err)
	}
}

func TestAMissingIDTokenIsARefusal(t *testing.T) {
	f := oidctest.New(t)
	addAlice(f)
	p := newProvider(t, f, f.Issuer())
	f.SetTamper(oidctest.Tamper{NoIDToken: true})
	if _, _, err := flow(t, f, p, "1001"); !errors.Is(err, oidc.ErrNoIDToken) {
		t.Fatalf("err = %v, want ErrNoIDToken", err)
	}
}

func TestTheCodeNeedsItsPKCEVerifierAndIsSingleUse(t *testing.T) {
	f := oidctest.New(t)
	addAlice(f)
	p := newProvider(t, f, f.Issuer())
	state, nonce, verifier := "s", "n", strings.Repeat("v", 43)
	u, err := p.AuthCodeURL(context.Background(), state, nonce, verifier, false)
	if err != nil {
		t.Fatal(err)
	}
	back := f.Authorize(t, u, "1001")
	if _, err := p.Exchange(context.Background(), back.Get("code"), strings.Repeat("w", 43)); !errors.Is(err, oidc.ErrInvalidGrant) {
		t.Fatalf("a wrong verifier: err = %v, want ErrInvalidGrant", err)
	}
	back = f.Authorize(t, u, "1001")
	if _, err := p.Exchange(context.Background(), back.Get("code"), verifier); err != nil {
		t.Fatalf("the right verifier: %v", err)
	}
	if _, err := p.Exchange(context.Background(), back.Get("code"), verifier); !errors.Is(err, oidc.ErrInvalidGrant) {
		t.Fatalf("a replayed code: err = %v, want ErrInvalidGrant", err)
	}
}

func TestRefreshRotatesAndARevokedTokenIsInvalidGrant(t *testing.T) {
	f := oidctest.New(t)
	addAlice(f)
	p := newProvider(t, f, f.Issuer())
	tok, _, err := flow(t, f, p, "1001")
	if err != nil {
		t.Fatal(err)
	}
	next, err := p.Refresh(context.Background(), tok.RefreshToken)
	if err != nil || next.RefreshToken == "" || next.RefreshToken == tok.RefreshToken {
		t.Fatalf("refresh = %+v, %v; want a rotated token", next, err)
	}
	if _, err := p.Refresh(context.Background(), tok.RefreshToken); !errors.Is(err, oidc.ErrInvalidGrant) {
		t.Fatalf("the spent token: err = %v, want ErrInvalidGrant", err)
	}
	f.Ban("1001")
	if _, err := p.UserInfo(context.Background(), next.AccessToken); !errors.Is(err, oidc.ErrUserInfoRefused) {
		t.Fatalf("userinfo for a banned account: err = %v, want ErrUserInfoRefused", err)
	}
	// A transient failure is not a refusal.
	f.FailNext("/token", 1)
	if _, err := p.Refresh(context.Background(), next.RefreshToken); err == nil || errors.Is(err, oidc.ErrInvalidGrant) {
		t.Fatalf("a 503: err = %v, want a non-definitive error", err)
	}
}

func TestDiscoveryRefusesAProviderWithoutPKCEOrUsableAlgs(t *testing.T) {
	for name, doc := range map[string]string{
		"no S256":  `"code_challenge_methods_supported":["plain"],"id_token_signing_alg_values_supported":["ES256"]`,
		"only HS*": `"code_challenge_methods_supported":["S256"],"id_token_signing_alg_values_supported":["HS256"]`,
	} {
		t.Run(name, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b := srv.URL
				_, _ = w.Write([]byte(`{"issuer":"` + b + `","authorization_endpoint":"` + b + `/a","token_endpoint":"` + b +
					`/t","userinfo_endpoint":"` + b + `/u","jwks_uri":"` + b + `/j",` + doc + `}`))
			}))
			defer srv.Close()
			p, err := oidc.New(oidc.Config{Issuer: srv.URL, ClientID: "c", ClientSecret: "s", RedirectURL: redirect})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.Discover(context.Background()); !errors.Is(err, oidc.ErrDiscovery) {
				t.Fatalf("err = %v, want ErrDiscovery", err)
			}
		})
	}
}

func TestAPlainHTTPIssuerIsRefusedUnlessLoopback(t *testing.T) {
	if _, err := oidc.New(oidc.Config{Issuer: "http://idp.example.test", ClientID: "c", ClientSecret: "s", RedirectURL: redirect}); err == nil {
		t.Fatal("a plain-http issuer was accepted")
	}
}

func TestASealedTokenOpensOnlyOnItsOwnRow(t *testing.T) {
	s, err := oidc.NewSealer([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	blob, err := s.Seal(7, "https://idp.example.test", "1001", "rt-secret")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Open(7, "https://idp.example.test", "1001", blob); err != nil || got != "rt-secret" {
		t.Fatalf("open on its row = %q, %v", got, err)
	}
	for name, open := range map[string]func() (string, error){
		"another user":    func() (string, error) { return s.Open(8, "https://idp.example.test", "1001", blob) },
		"another subject": func() (string, error) { return s.Open(7, "https://idp.example.test", "1002", blob) },
		"another issuer":  func() (string, error) { return s.Open(7, "https://idp.other.example.test", "1001", blob) },
	} {
		if _, err := open(); !errors.Is(err, oidc.ErrDecrypt) {
			t.Errorf("%s: err = %v, want ErrDecrypt", name, err)
		}
	}
	other, _ := oidc.NewSealer([]byte(strings.Repeat("j", 32)))
	if _, err := other.Open(7, "https://idp.example.test", "1001", blob); !errors.Is(err, oidc.ErrDecrypt) {
		t.Errorf("another key: err = %v, want ErrDecrypt", err)
	}
}
