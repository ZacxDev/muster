// Package oidctest is an in-memory OpenID Connect provider for tests: an
// httptest server with discovery, the token endpoint (authorization code with
// PKCE, refresh with rotation), userinfo, JWKS and revocation, signing
// id_tokens with ES256. Its knobs (Tamper) make each id_token check fail on
// its own, so a test can show a refusal comes from the check it names.
package oidctest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// ClientID and ClientSecret are the one client the fake knows.
const (
	ClientID     = "muster-test-client"
	ClientSecret = "muster-test-client-secret-0123456789"
)

// User is a provider account.
type User struct {
	Sub           string
	Email         string
	EmailVerified bool
	Username      string
	Roles         []string
	// Banned makes userinfo refuse the account's tokens (401), as a provider
	// does for a banned or deleted account.
	Banned bool
}

// Tamper changes what the NEXT id_tokens look like. The zero value is an
// honest token.
type Tamper struct {
	Issuer     string        // "" = the fake's own issuer
	Audience   []string      // nil = the client id
	Azp        string        // "" = none
	ExpIn      time.Duration // 0 = 5 minutes; negative = already expired
	IatIn      time.Duration // 0 = now; positive = in the future
	Nonce      *string       // nil = the authorization request's nonce
	Subject    *string       // nil = the account's sub
	OtherKey   bool          // sign with a key the JWKS does not publish (same kid)
	Alg        string        // "" = ES256 (the header only; the signature stays ES256)
	NoIDToken  bool          // answer the code with no id_token at all
	AuthTime   *time.Time    // nil = now
	NoRefresh  bool          // answer the code with no refresh token
	UserinfoAs string        // "" = the token's own account; else userinfo answers for this sub
}

type grant struct {
	sub, nonce, challenge, redirect string
	used                            bool
}

// Fake is the provider.
type Fake struct {
	Server *httptest.Server
	key    *ecdsa.PrivateKey
	other  *ecdsa.PrivateKey

	mu       sync.Mutex
	now      time.Time
	clock    func() time.Time
	users    map[string]*User
	codes    map[string]*grant
	access   map[string]string // access token -> sub
	refresh  map[string]string // refresh token -> sub
	tamper   Tamper
	revoked  []string
	calls    map[string]int
	failNext map[string]int // path -> answer 503 this many times
}

// New starts a fake provider; it is closed when the test ends.
func New(t testing.TB) *Fake {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	o, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &Fake{key: k, other: o, now: time.Unix(946684800, 0), users: map[string]*User{}, codes: map[string]*grant{},
		access: map[string]string{}, refresh: map[string]string{}, calls: map[string]int{}, failNext: map[string]int{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Server.Close)
	return f
}

// Issuer is the fake's issuer (its base URL).
func (f *Fake) Issuer() string { return f.Server.URL }

// Now is the fake's clock; SetNow and Advance move it. The provider under test
// must share it (oidc.Config.Now) for exp and iat to line up.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nowLocked()
}

func (f *Fake) nowLocked() time.Time {
	if f.clock != nil {
		return f.clock()
	}
	return f.now
}

// SetClock makes the fake read its time from clock (another fake's, so the
// two agree); Advance then has no effect.
func (f *Fake) SetClock(clock func() time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = clock
}

// Advance moves the clock.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// AddUser adds (or replaces) an account.
func (f *Fake) AddUser(u User) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := u
	f.users[u.Sub] = &cp
}

// SetRoles replaces an account's roles.
func (f *Fake) SetRoles(sub string, roles ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[sub].Roles = roles
}

// Ban marks an account banned (userinfo refuses it).
func (f *Fake) Ban(sub string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[sub].Banned = true
}

// RevokeRefreshTokens makes every refresh token of sub invalid_grant.
func (f *Fake) RevokeRefreshTokens(sub string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for rt, s := range f.refresh {
		if s == sub {
			delete(f.refresh, rt)
		}
	}
}

// SetTamper sets what the next id_tokens look like (Tamper{} for honest ones).
func (f *Fake) SetTamper(t Tamper) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tamper = t
}

// FailNext answers the next n requests to path (e.g. "/token") with 503.
func (f *Fake) FailNext(path string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failNext[path] = n
}

// Calls is how many requests path has had.
func (f *Fake) Calls(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[path]
}

// LiveRefreshTokens is how many refresh tokens of sub the provider would
// still accept.
func (f *Fake) LiveRefreshTokens(sub string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.refresh {
		if s == sub {
			n++
		}
	}
	return n
}

// Revoked is the refresh tokens revoked so far.
func (f *Fake) Revoked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.revoked...)
}

// Authorize plays the browser at the authorization endpoint: it reads the
// authorization request muster redirected to (authURL), signs sub in, and
// returns the callback's query (code and state) as the provider would send
// the browser back with. It fails the test on a request muster should never
// make (wrong client, no PKCE S256, another redirect URI).
func (f *Fake) Authorize(t testing.TB, authURL, sub string) url.Values {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("authorization URL: %v", err)
	}
	q := u.Query()
	if u.Path != "/authorize" || q.Get("response_type") != "code" || q.Get("client_id") != ClientID ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" || q.Get("nonce") == "" {
		t.Fatalf("muster sent an authorization request the provider must refuse: %s", authURL)
	}
	if !strings.Contains(" "+q.Get("scope")+" ", " openid ") {
		t.Fatalf("authorization request without openid: %s", authURL)
	}
	code := randString()
	f.mu.Lock()
	f.codes[code] = &grant{sub: sub, nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri")}
	f.mu.Unlock()
	return url.Values{"code": {code}, "state": {q.Get("state")}}
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls[r.URL.Path]++
	if n := f.failNext[r.URL.Path]; n > 0 {
		f.failNext[r.URL.Path] = n - 1
		f.mu.Unlock()
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	f.mu.Unlock()
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		base := f.Server.URL
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer":                                base,
			"authorization_endpoint":                base + "/authorize",
			"token_endpoint":                        base + "/token",
			"userinfo_endpoint":                     base + "/userinfo",
			"jwks_uri":                              base + "/jwks",
			"revocation_endpoint":                   base + "/revoke",
			"id_token_signing_alg_values_supported": []string{"ES256"},
			"response_types_supported":              []string{"code"},
			"code_challenge_methods_supported":      []string{"S256"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		})
	case "/jwks":
		writeJSON(w, http.StatusOK, map[string]any{"keys": []any{map[string]string{
			"kty": "EC", "crv": "P-256", "kid": "k1", "use": "sig", "alg": "ES256",
			"x": b64(pad32(f.key.X)), "y": b64(pad32(f.key.Y)),
		}}})
	case "/token":
		f.token(w, r)
	case "/userinfo":
		f.userinfo(w, r)
	case "/revoke":
		_ = r.ParseForm()
		f.mu.Lock()
		f.revoked = append(f.revoked, r.PostForm.Get("token"))
		delete(f.refresh, r.PostForm.Get("token"))
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	default:
		http.NotFound(w, r)
	}
}

func (f *Fake) clientOK(r *http.Request) bool {
	id, secret, ok := r.BasicAuth()
	if ok {
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	return id == ClientID && secret == ClientSecret
}

func (f *Fake) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !f.clientOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		g, ok := f.codes[r.PostForm.Get("code")]
		if !ok || g.used || g.redirect != r.PostForm.Get("redirect_uri") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		g.used = true
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if b64(sum[:]) != g.challenge {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "PKCE"})
			return
		}
		at, rt := randString(), randString()
		f.access[at] = g.sub
		out := map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": 3600}
		if !f.tamper.NoRefresh {
			f.refresh[rt] = g.sub
			out["refresh_token"] = rt
		}
		if !f.tamper.NoIDToken {
			out["id_token"] = f.idTokenLocked(g)
		}
		writeJSON(w, http.StatusOK, out)
	case "refresh_token":
		sub, ok := f.refresh[r.PostForm.Get("refresh_token")]
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		// Rotation: the presented token is spent.
		delete(f.refresh, r.PostForm.Get("refresh_token"))
		at, rt := randString(), randString()
		f.access[at], f.refresh[rt] = sub, sub
		writeJSON(w, http.StatusOK, map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": 3600, "refresh_token": rt})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
	}
}

func (f *Fake) idTokenLocked(g *grant) string {
	t := f.tamper
	iss := f.Server.URL
	if t.Issuer != "" {
		iss = t.Issuer
	}
	var aud any = ClientID
	if t.Audience != nil {
		aud = t.Audience
	}
	now := f.nowLocked()
	exp := now.Add(5 * time.Minute)
	if t.ExpIn != 0 {
		exp = now.Add(t.ExpIn)
	}
	nonce := g.nonce
	if t.Nonce != nil {
		nonce = *t.Nonce
	}
	sub := g.sub
	if t.Subject != nil {
		sub = *t.Subject
	}
	authTime := now
	if t.AuthTime != nil {
		authTime = *t.AuthTime
	}
	claims := map[string]any{"iss": iss, "sub": sub, "aud": aud, "exp": exp.Unix(), "iat": now.Add(t.IatIn).Unix(),
		"auth_time": authTime.Unix()}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	if t.Azp != "" {
		claims["azp"] = t.Azp
	}
	alg := "ES256"
	if t.Alg != "" {
		alg = t.Alg
	}
	key := f.key
	if t.OtherKey {
		key = f.other
	}
	return SignES256(key, map[string]any{"alg": alg, "kid": "k1", "typ": "JWT"}, claims)
}

func (f *Fake) userinfo(w http.ResponseWriter, r *http.Request) {
	at, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	defer f.mu.Unlock()
	sub, live := f.access[at]
	if !ok || !live {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_token"})
		return
	}
	if f.tamper.UserinfoAs != "" {
		sub = f.tamper.UserinfoAs
	}
	u, ok := f.users[sub]
	if !ok || u.Banned {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_token"})
		return
	}
	out := map[string]any{"sub": u.Sub, "preferred_username": u.Username, "roles": append([]string{}, u.Roles...)}
	if u.Email != "" {
		out["email"], out["email_verified"] = u.Email, u.EmailVerified
	}
	writeJSON(w, http.StatusOK, out)
}

// SignES256 signs a JWT with key: the fake's id_tokens, and a test's own
// hand-made ones.
func SignES256(key *ecdsa.PrivateKey, header, claims map[string]any) string {
	hb, _ := json.Marshal(header)
	cb, _ := json.Marshal(claims)
	signed := b64(hb) + "." + b64(cb)
	sum := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		panic(err)
	}
	return signed + "." + b64(append(pad32(r), pad32(s)...))
}

func pad32(n *big.Int) []byte {
	b := n.Bytes()
	out := make([]byte, 32)
	copy(out[32-len(b):], b)
	return out
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func randString() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return b64(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
