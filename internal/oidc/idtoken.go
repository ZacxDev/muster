package oidc

import (
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"
)

// SupportedAlgs are the id_token algorithms muster accepts, at most: the
// provider's discovery document narrows them further (usableAlgs).
var SupportedAlgs = []string{"ES256", "RS256"}

// Skew is the clock tolerance applied to exp, iat and auth_time.
const Skew = 2 * time.Minute

// The id_token refusals. Each is its own value so a test can say which check
// refused (and a mutant that removes one check fails that check's own test).
var (
	ErrTokenMalformed = errors.New("oidc: malformed id_token")
	ErrTokenAlg       = errors.New("oidc: id_token algorithm is not accepted")
	ErrTokenKey       = errors.New("oidc: no provider key matches the id_token")
	ErrTokenSignature = errors.New("oidc: id_token signature does not verify")
	ErrTokenIssuer    = errors.New("oidc: id_token issuer is not the configured issuer")
	ErrTokenAudience  = errors.New("oidc: id_token audience is not this client")
	ErrTokenExpired   = errors.New("oidc: id_token expired")
	ErrTokenIssuedAt  = errors.New("oidc: id_token issued-at is missing or in the future")
	ErrTokenNonce     = errors.New("oidc: id_token nonce does not match this sign-in")
	ErrTokenSubject   = errors.New("oidc: id_token names no subject")
)

// IDClaims is what muster reads from a verified id_token.
type IDClaims struct {
	Subject string
	// AuthTime is the provider's auth_time, zero when the token has none.
	AuthTime time.Time
	IssuedAt time.Time
}

type idTokenHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

type idTokenClaims struct {
	Iss      string   `json:"iss"`
	Sub      string   `json:"sub"`
	Aud      audience `json:"aud"`
	Azp      string   `json:"azp"`
	Exp      *int64   `json:"exp"`
	Iat      *int64   `json:"iat"`
	Nonce    string   `json:"nonce"`
	AuthTime *int64   `json:"auth_time"`
}

// audience is `aud`, a string or an array of strings.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*a = audience{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

// VerifyIDToken checks raw as OIDC Core §3.1.3.7 asks, in this order: the
// header's algorithm (one muster accepts and the provider lists), the
// signature against the provider's published key, then iss (exactly the
// configured issuer), aud (contains this client; azp, when there are several
// audiences, is this client), exp, iat, the subject and the nonce (exactly the
// one this browser's flow was given).
//
// 🔴 THE NONCE IS REQUIRED, NEVER "CHECKED IF PRESENT". A provider that drops
// it (one that keeps the code's nonce in a best-effort cache, say) yields a
// token that is refused here: nothing else ties the id_token to this
// browser's request.
func (p *Provider) VerifyIDToken(ctx context.Context, raw, nonce string) (IDClaims, error) {
	d, err := p.Discover(ctx)
	if err != nil {
		return IDClaims{}, err
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return IDClaims{}, ErrTokenMalformed
	}
	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return IDClaims{}, ErrTokenMalformed
	}
	var h idTokenHeader
	if err := json.Unmarshal(hb, &h); err != nil {
		return IDClaims{}, ErrTokenMalformed
	}
	// 🔴 BEFORE ANYTHING IS COMPUTED: an algorithm muster does not accept is
	// refused on the header alone (see the package doc).
	if !slices.Contains(usableAlgs(d.IDTokenAlgs), h.Alg) {
		return IDClaims{}, fmt.Errorf("%w: %q", ErrTokenAlg, h.Alg)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return IDClaims{}, ErrTokenMalformed
	}
	key, err := p.keys.lookup(ctx, d.JWKSURI, h.Kid, h.Alg)
	if err != nil {
		return IDClaims{}, err
	}
	if !verifySignature(h.Alg, key, []byte(parts[0]+"."+parts[1]), sig) {
		return IDClaims{}, ErrTokenSignature
	}
	cb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return IDClaims{}, ErrTokenMalformed
	}
	var c idTokenClaims
	if err := json.Unmarshal(cb, &c); err != nil {
		return IDClaims{}, ErrTokenMalformed
	}
	if c.Iss != p.cfg.Issuer {
		return IDClaims{}, ErrTokenIssuer
	}
	if !slices.Contains([]string(c.Aud), p.cfg.ClientID) || (len(c.Aud) > 1 && c.Azp != p.cfg.ClientID) {
		return IDClaims{}, ErrTokenAudience
	}
	now := p.now()
	if c.Exp == nil || !now.Before(time.Unix(*c.Exp, 0).Add(Skew)) {
		return IDClaims{}, ErrTokenExpired
	}
	if c.Iat == nil || time.Unix(*c.Iat, 0).After(now.Add(Skew)) {
		return IDClaims{}, ErrTokenIssuedAt
	}
	if c.Sub == "" {
		return IDClaims{}, ErrTokenSubject
	}
	if nonce == "" || subtle.ConstantTimeCompare([]byte(c.Nonce), []byte(nonce)) != 1 {
		return IDClaims{}, ErrTokenNonce
	}
	out := IDClaims{Subject: c.Sub, IssuedAt: time.Unix(*c.Iat, 0)}
	if c.AuthTime != nil && *c.AuthTime > 0 {
		out.AuthTime = time.Unix(*c.AuthTime, 0)
	}
	return out, nil
}

func verifySignature(alg string, key crypto.PublicKey, signed, sig []byte) bool {
	sum := sha256.Sum256(signed)
	switch alg {
	case "ES256":
		k, ok := key.(*ecdsa.PublicKey)
		if !ok || k.Curve != elliptic.P256() || len(sig) != 64 {
			return false
		}
		r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
		return ecdsa.Verify(k, sum[:], r, s)
	case "RS256":
		k, ok := key.(*rsa.PublicKey)
		if !ok || k.N.BitLen() < 2048 {
			return false
		}
		return rsa.VerifyPKCS1v15(k, crypto.SHA256, sum[:], sig) == nil
	}
	return false
}

// --- the provider's keys (JWKS) -----------------------------------------------
//
// Cached by kid. An unknown kid (the provider rotated) refetches the set, at
// most once per jwksMinRefetch, so a token naming an invented kid cannot make
// muster fetch on every request; the set is also refetched when older than
// jwksMaxAge.

const (
	jwksMinRefetch = time.Minute
	jwksMaxAge     = time.Hour
)

type keySet struct {
	p       *Provider
	mu      sync.Mutex
	keys    map[string]jwk // by kid
	fetched time.Time
}

type jwk struct {
	alg string // "" when the key does not say
	key crypto.PublicKey
}

func (ks *keySet) lookup(ctx context.Context, jwksURI, kid, alg string) (crypto.PublicKey, error) {
	ks.mu.Lock()
	defer ks.mu.Unlock()
	now := ks.p.now()
	_, known := ks.keys[kid]
	age := now.Sub(ks.fetched)
	if ks.keys == nil || age > jwksMaxAge || (!known && age >= jwksMinRefetch) {
		keys, err := ks.fetch(ctx, jwksURI)
		if err != nil && ks.keys == nil {
			return nil, fmt.Errorf("%w: %v", ErrTokenKey, err)
		}
		if err == nil {
			ks.keys, ks.fetched = keys, now
		}
	}
	k, ok := ks.keys[kid]
	if !ok && kid == "" && len(ks.keys) == 1 {
		// A provider with one key may leave kid out of the header.
		for _, only := range ks.keys {
			k, ok = only, true
		}
	}
	if !ok {
		return nil, fmt.Errorf("%w: kid %q", ErrTokenKey, kid)
	}
	if k.alg != "" && k.alg != alg {
		return nil, fmt.Errorf("%w: kid %q is for %s, not %s", ErrTokenKey, kid, k.alg, alg)
	}
	return k.key, nil
}

type rawJWK struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func (ks *keySet) fetch(ctx context.Context, jwksURI string) (map[string]jwk, error) {
	var set struct {
		Keys []rawJWK `json:"keys"`
	}
	if err := ks.p.getJSON(ctx, jwksURI, "", &set); err != nil {
		return nil, err
	}
	out := map[string]jwk{}
	for _, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		pk, alg, err := parseJWK(k)
		if err != nil {
			continue
		}
		out[k.Kid] = jwk{alg: alg, key: pk}
	}
	if len(out) == 0 {
		return nil, errors.New("the provider's key set holds no usable signing key")
	}
	return out, nil
}

// parseJWK reads an EC P-256 or an RSA public key. The returned alg is the
// key's own `alg`, or the one its type implies ("" for none stated).
func parseJWK(k rawJWK) (crypto.PublicKey, string, error) {
	b := func(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }
	switch k.Kty {
	case "EC":
		if k.Crv != "P-256" || (k.Alg != "" && k.Alg != "ES256") {
			return nil, "", errors.New("unsupported EC key")
		}
		x, err := b(k.X)
		if err != nil {
			return nil, "", err
		}
		y, err := b(k.Y)
		if err != nil {
			return nil, "", err
		}
		if len(x) != 32 || len(y) != 32 {
			return nil, "", errors.New("bad P-256 coordinates")
		}
		// The uncompressed point, checked by crypto/ecdh so an off-curve point
		// is refused (ecdsa.PublicKey has no checker of its own).
		pt := append([]byte{4}, append(x, y...)...)
		if _, err := ecdh.P256().NewPublicKey(pt); err != nil {
			return nil, "", errors.New("the point is not on P-256")
		}
		return &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}, "ES256", nil
	case "RSA":
		if k.Alg != "" && k.Alg != "RS256" {
			return nil, "", errors.New("unsupported RSA alg")
		}
		n, err := b(k.N)
		if err != nil {
			return nil, "", err
		}
		e, err := b(k.E)
		if err != nil || len(e) > 4 || len(e) == 0 {
			return nil, "", errors.New("bad RSA exponent")
		}
		ev := 0
		for _, c := range e {
			ev = ev<<8 | int(c)
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: ev}, "RS256", nil
	}
	return nil, "", fmt.Errorf("unsupported key type %q", k.Kty)
}

// --- random values and PKCE ---------------------------------------------------

// RandomString is n random bytes, base64url without padding: a state, a nonce
// or a PKCE verifier (32 bytes gives the 43 characters RFC 7636 asks at least).
func RandomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Challenge is the PKCE S256 challenge of verifier (RFC 7636 §4.2).
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
