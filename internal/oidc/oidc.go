// Package oidc is muster's OpenID Connect RELYING PARTY: muster signing people
// in through an outside identity provider ("Sign in with <provider>",
// docs/auth.md#single-sign-on). It is the protocol half only — discovery, the
// authorization-code flow with PKCE, the id_token check, userinfo, refresh and
// revocation. What a verified identity is allowed to become (an account, a
// session, a link) is internal/api's (oidc_signin.go), and where the link is
// stored is internal/users' (identities.go).
//
// 🔴 THE ISSUER IS PINNED, EXACTLY. The configured issuer is compared byte for
// byte with the discovery document's `issuer` and with every id_token's `iss`.
// No trailing-slash forgiveness, no case folding: a provider that answers with
// another issuer is a different provider (OIDC Discovery §4.3, OIDC Core
// §3.1.3.7 step 2). Discover refuses the mismatch (ErrIssuerMismatch), and
// cmd/muster-server refuses to boot on it.
//
// 🔴 ONLY ASYMMETRIC SIGNATURES, AND THE ALGORITHM IS CHOSEN BY MUSTER. The
// id_token's `alg` must be one of SupportedAlgs (ES256, RS256) AND one the
// discovery document lists, and the key that checks it must carry the same
// key type. `none` and every HMAC algorithm are refused before anything is
// computed: with HS256 the client secret — which muster holds — would be the
// key, so anyone holding it could mint an identity.
//
// No JWT library is used, for the reason internal/gotrue gives: the format
// accepted is two algorithms and a handful of claims.
package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/noredirect"
)

// DefaultScopes is what muster asks for: an id_token (openid), the profile and
// email claims, and a refresh token (offline_access), which the daily role
// re-check uses.
var DefaultScopes = []string{"openid", "profile", "email", "offline_access"}

// HTTPTimeout bounds every call to the provider.
const HTTPTimeout = 15 * time.Second

// maxBody bounds every response body read from the provider.
const maxBody = 1 << 20

// Config is one provider.
type Config struct {
	// Issuer is the provider's issuer identifier, exactly as its discovery
	// document and its id_tokens spell it.
	Issuer       string
	ClientID     string
	ClientSecret string
	// RedirectURL is muster's callback, registered with the provider exactly.
	RedirectURL string
	// Scopes defaults to DefaultScopes.
	Scopes []string
	// HTTP is the client (nil: one with HTTPTimeout). It never follows a
	// redirect (noredirect): the token endpoint is sent the client secret.
	HTTP *http.Client
	// Now is the clock (nil: time.Now).
	Now func() time.Time
}

// Discovery is the part of the provider's discovery document muster reads.
type Discovery struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	UserinfoEndpoint      string   `json:"userinfo_endpoint"`
	JWKSURI               string   `json:"jwks_uri"`
	RevocationEndpoint    string   `json:"revocation_endpoint"`
	IDTokenAlgs           []string `json:"id_token_signing_alg_values_supported"`
	CodeChallengeMethods  []string `json:"code_challenge_methods_supported"`
	TokenAuthMethods      []string `json:"token_endpoint_auth_methods_supported"`
}

// The refusals.
var (
	// ErrIssuerMismatch: the discovery document names another issuer than the
	// one configured. A configuration error: muster refuses to boot on it.
	ErrIssuerMismatch = errors.New("oidc: the provider's discovery document names a different issuer")
	// ErrDiscovery: the discovery document could not be fetched or lacks what
	// muster needs (a transient failure is retried on the next use).
	ErrDiscovery = errors.New("oidc: discovery failed")
	// ErrNoIDToken: the token response carried no id_token. Refused: without
	// it nothing ties the code to the nonce this browser was given.
	ErrNoIDToken = errors.New("oidc: the token response has no id_token")
	// ErrInvalidGrant: the provider refused the code or the refresh token
	// (invalid_grant) — definitive, unlike a network failure.
	ErrInvalidGrant = errors.New("oidc: the provider refused the grant")
	// ErrUserInfoRefused: userinfo answered 401 or 403 to a token the
	// provider just issued — the account is banned, deleted or otherwise
	// refused there.
	ErrUserInfoRefused = errors.New("oidc: the provider refused userinfo for this token")
)

// Provider is a discovered provider. Safe for concurrent use.
type Provider struct {
	cfg  Config
	http *http.Client

	mu   sync.Mutex
	disc *Discovery
	// lastTry is the last failed discovery, so a provider outage is asked
	// at most once per discoveryRetry.
	lastTry time.Time

	keys keySet
}

// discoveryRetry is how soon a failed discovery is tried again.
const discoveryRetry = 30 * time.Second

// New returns the provider for cfg without contacting it: Discover (or the
// first call that needs the document) fetches it.
func New(cfg Config) (*Provider, error) {
	if err := checkIssuer(cfg.Issuer); err != nil {
		return nil, err
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("oidc: a client id and a client secret are required")
	}
	if _, err := url.Parse(cfg.RedirectURL); err != nil || cfg.RedirectURL == "" {
		return nil, fmt.Errorf("oidc: redirect URL %q is not a URL", cfg.RedirectURL)
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = DefaultScopes
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: HTTPTimeout}
	}
	p := &Provider{cfg: cfg, http: noredirect.Client(hc)}
	p.keys.p = p
	return p, nil
}

// checkIssuer: an https URL with a host and no query or fragment. A loopback
// http issuer is allowed for tests (httptest); cmd/muster-server separately
// requires https.
func checkIssuer(iss string) error {
	u, err := url.Parse(iss)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("oidc: issuer %q is not an https URL with a host", iss)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && isLoopback(u.Hostname()) {
		return nil
	}
	return fmt.Errorf("oidc: issuer %q is not https", iss)
}

func isLoopback(h string) bool { return h == "127.0.0.1" || h == "localhost" || h == "::1" }

// Issuer is the configured issuer.
func (p *Provider) Issuer() string { return p.cfg.Issuer }

// ClientID is the configured client id.
func (p *Provider) ClientID() string { return p.cfg.ClientID }

func (p *Provider) now() time.Time { return p.cfg.Now() }

// Discover fetches and checks the discovery document, once: later calls return
// the cached one. ErrIssuerMismatch is permanent; any other failure is
// retried by a later call (no sooner than discoveryRetry).
func (p *Provider) Discover(ctx context.Context) (Discovery, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.disc != nil {
		return *p.disc, nil
	}
	if !p.lastTry.IsZero() && p.now().Sub(p.lastTry) < discoveryRetry {
		return Discovery{}, fmt.Errorf("%w: the provider was unreachable moments ago", ErrDiscovery)
	}
	d, err := p.fetchDiscovery(ctx)
	if err != nil {
		if !errors.Is(err, ErrIssuerMismatch) {
			p.lastTry = p.now()
		}
		return Discovery{}, err
	}
	p.disc = &d
	return d, nil
}

func (p *Provider) fetchDiscovery(ctx context.Context) (Discovery, error) {
	var d Discovery
	where := strings.TrimSuffix(p.cfg.Issuer, "/") + "/.well-known/openid-configuration"
	if err := p.getJSON(ctx, where, "", &d); err != nil {
		return Discovery{}, fmt.Errorf("%w: %v", ErrDiscovery, err)
	}
	// 🔴 EXACT: see the package doc.
	if d.Issuer != p.cfg.Issuer {
		return Discovery{}, fmt.Errorf("%w: configured %q, the provider says %q", ErrIssuerMismatch, p.cfg.Issuer, d.Issuer)
	}
	for name, v := range map[string]string{"authorization_endpoint": d.AuthorizationEndpoint, "token_endpoint": d.TokenEndpoint,
		"userinfo_endpoint": d.UserinfoEndpoint, "jwks_uri": d.JWKSURI} {
		if err := checkEndpoint(v); err != nil {
			return Discovery{}, fmt.Errorf("%w: %s: %v", ErrDiscovery, name, err)
		}
	}
	if d.RevocationEndpoint != "" {
		if err := checkEndpoint(d.RevocationEndpoint); err != nil {
			d.RevocationEndpoint = ""
		}
	}
	// PKCE S256 is required, whatever the provider would allow.
	if !slices.Contains(d.CodeChallengeMethods, "S256") {
		return Discovery{}, fmt.Errorf("%w: the provider does not list PKCE S256", ErrDiscovery)
	}
	if len(usableAlgs(d.IDTokenAlgs)) == 0 {
		return Discovery{}, fmt.Errorf("%w: the provider signs id_tokens with none of %v (it lists %v)", ErrDiscovery, SupportedAlgs, d.IDTokenAlgs)
	}
	return d, nil
}

func checkEndpoint(v string) error {
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%q is not a URL", v)
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return fmt.Errorf("%q is not https", v)
	}
	return nil
}

// usableAlgs is the provider's id_token algorithms muster accepts, in muster's
// order.
func usableAlgs(listed []string) []string {
	var out []string
	for _, a := range SupportedAlgs {
		if slices.Contains(listed, a) {
			out = append(out, a)
		}
	}
	return out
}

// AuthCodeURL is the authorization request this browser is sent to: the code
// flow, the state, the nonce and the PKCE S256 challenge of verifier. A
// positive maxAge also asks the provider for an authentication no older than
// that (OIDC Core §3.1.2.1 max_age): a provider that honours it makes the
// person enter a credential again when theirs is older, and reports the new
// auth_time; one that ignores it is unaffected.
func (p *Provider) AuthCodeURL(ctx context.Context, state, nonce, verifier string, maxAge time.Duration) (string, error) {
	d, err := p.Discover(ctx)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(d.AuthorizationEndpoint)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", p.cfg.ClientID)
	q.Set("redirect_uri", p.cfg.RedirectURL)
	q.Set("scope", strings.Join(p.cfg.Scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", Challenge(verifier))
	q.Set("code_challenge_method", "S256")
	if maxAge > 0 {
		q.Set("max_age", strconv.FormatInt(int64(maxAge/time.Second), 10))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Tokens is a token endpoint answer.
type Tokens struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int64  `json:"expires_in"`
}

// tokenError is the token endpoint's error body (RFC 6749 §5.2).
type tokenError struct {
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

// Exchange redeems an authorization code with its PKCE verifier. A response
// with no id_token is ErrNoIDToken (see its doc).
func (p *Provider) Exchange(ctx context.Context, code, verifier string) (Tokens, error) {
	t, err := p.token(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {p.cfg.RedirectURL},
		"code_verifier": {verifier},
	})
	if err != nil {
		return Tokens{}, err
	}
	if t.IDToken == "" {
		return Tokens{}, ErrNoIDToken
	}
	return t, nil
}

// Refresh exchanges a refresh token. The provider may rotate it: a non-empty
// Tokens.RefreshToken replaces the one sent.
func (p *Provider) Refresh(ctx context.Context, refresh string) (Tokens, error) {
	return p.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
}

func (p *Provider) token(ctx context.Context, form url.Values) (Tokens, error) {
	d, err := p.Discover(ctx)
	if err != nil {
		return Tokens{}, err
	}
	basic := len(d.TokenAuthMethods) == 0 || slices.Contains(d.TokenAuthMethods, "client_secret_basic")
	if !basic {
		if !slices.Contains(d.TokenAuthMethods, "client_secret_post") {
			return Tokens{}, fmt.Errorf("%w: the token endpoint takes neither client_secret_basic nor client_secret_post", ErrDiscovery)
		}
		form.Set("client_id", p.cfg.ClientID)
		form.Set("client_secret", p.cfg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if basic {
		// RFC 6749 §2.3.1: both halves form-encoded before the Basic pair.
		req.SetBasicAuth(url.QueryEscape(p.cfg.ClientID), url.QueryEscape(p.cfg.ClientSecret))
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return Tokens{}, fmt.Errorf("oidc: token endpoint: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return Tokens{}, fmt.Errorf("oidc: token endpoint: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var te tokenError
		_ = json.Unmarshal(body, &te)
		if te.Error == "invalid_grant" {
			return Tokens{}, fmt.Errorf("%w (%s)", ErrInvalidGrant, te.Description)
		}
		return Tokens{}, fmt.Errorf("oidc: token endpoint answered %d %s", resp.StatusCode, te.Error)
	}
	var t Tokens
	if err := json.Unmarshal(body, &t); err != nil {
		return Tokens{}, fmt.Errorf("oidc: token endpoint: %w", err)
	}
	if t.AccessToken == "" {
		return Tokens{}, errors.New("oidc: token endpoint answered no access_token")
	}
	return t, nil
}

// UserInfo is the userinfo response. Raw keeps every claim, so a configured
// roles claim other than "roles" can be read (Roles).
type UserInfo struct {
	Subject           string `json:"sub"`
	Email             string `json:"email"`
	EmailVerified     bool   `json:"email_verified"`
	PreferredUsername string `json:"preferred_username"`
	Name              string `json:"name"`
	Raw               map[string]json.RawMessage
}

// Roles is the string array under claim name in the userinfo response, nil
// when it is absent or not an array of strings.
func (u UserInfo) Roles(claim string) []string {
	raw, ok := u.Raw[claim]
	if !ok {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

// HasRole reports whether role is exactly one of the strings under claim.
func (u UserInfo) HasRole(claim, role string) bool {
	return role != "" && slices.Contains(u.Roles(claim), role)
}

// UserInfo reads the userinfo endpoint with an access token. 401 and 403 are
// ErrUserInfoRefused.
func (p *Provider) UserInfo(ctx context.Context, accessToken string) (UserInfo, error) {
	d, err := p.Discover(ctx)
	if err != nil {
		return UserInfo{}, err
	}
	var raw map[string]json.RawMessage
	if err := p.getJSON(ctx, d.UserinfoEndpoint, accessToken, &raw); err != nil {
		return UserInfo{}, err
	}
	var u UserInfo
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, &u); err != nil {
		return UserInfo{}, fmt.Errorf("oidc: userinfo: %w", err)
	}
	u.Raw = raw
	if u.Subject == "" {
		return UserInfo{}, errors.New("oidc: userinfo names no subject")
	}
	return u, nil
}

// Revoke revokes a refresh token at the provider (RFC 7009), best effort: a
// provider without a revocation endpoint is no error.
func (p *Provider) Revoke(ctx context.Context, refresh string) error {
	d, err := p.Discover(ctx)
	if err != nil {
		return err
	}
	if d.RevocationEndpoint == "" || refresh == "" {
		return nil
	}
	form := url.Values{"token": {refresh}, "token_type_hint": {"refresh_token"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.RevocationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(p.cfg.ClientID), url.QueryEscape(p.cfg.ClientSecret))
	resp, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("oidc: revoke: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("oidc: revoke answered %d", resp.StatusCode)
	}
	return nil
}

func (p *Provider) getJSON(ctx context.Context, where, bearer string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, where, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return err
	}
	if bearer != "" && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
		return fmt.Errorf("%w (%d)", ErrUserInfoRefused, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", where, resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}
