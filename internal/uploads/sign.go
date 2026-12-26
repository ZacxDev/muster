package uploads

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MinSigningKeyBytes is the shortest signing key accepted. A link's whole
// strength is this key's: 32 bytes is HMAC-SHA256's own block of security.
const MinSigningKeyBytes = 32

// LinkPath is the public route a signed link names: GET /f/{id}.
const LinkPath = "/f/"

// Errors Verify answers. A handler answers every one of them identically (404),
// so a caller cannot learn which check failed; they are distinct for tests and
// the log.
var (
	ErrBadLink     = errors.New("uploads: malformed link")
	ErrBadSig      = errors.New("uploads: link signature does not match")
	ErrLinkExpired = errors.New("uploads: link has expired")
)

// Signer mints and checks the muster-signed links GET /f/{id} serves.
type Signer struct{ key []byte }

// NewSigner returns a Signer over key, which must be at least
// MinSigningKeyBytes long.
func NewSigner(key string) (Signer, error) {
	if len(key) < MinSigningKeyBytes {
		return Signer{}, errors.New("uploads: the signing key is shorter than 32 bytes")
	}
	return Signer{key: []byte(key)}, nil
}

// linkDomain separates this HMAC from any other use of the same key.
const linkDomain = "muster-upload-link-v1"

// mac is the link's MAC over (id, exp).
func (s Signer) mac(id string, exp int64) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(linkDomain + "\n" + id + "\n" + strconv.FormatInt(exp, 10)))
	return m.Sum(nil)
}

// Sign is the link signature for public id id, valid until exp (Unix seconds):
// 43 characters of unpadded base64url.
func (s Signer) Sign(id string, exp int64) string {
	return base64.RawURLEncoding.EncodeToString(s.mac(id, exp))
}

// URL is the signed link to id on base (MUSTER_PUBLIC_URL), valid until exp.
func (s Signer) URL(base, id string, exp time.Time) string {
	e := exp.Unix()
	return strings.TrimRight(base, "/") + LinkPath + id + "?exp=" + strconv.FormatInt(e, 10) + "&sig=" + s.Sign(id, e)
}

// Verify checks a link's id, its exp and sig query values against now.
//
// 🔴 THE SIGNATURE IS COMPARED IN CONSTANT TIME (hmac.Equal), and it is checked
// BEFORE the expiry is believed: an exp is only a number until the MAC over it
// matches.
func (s Signer) Verify(id string, q url.Values, now time.Time) error {
	return s.verify(id, q, now, func(exp int64) []byte { return s.mac(id, exp) })
}

// verify is Verify's checks with the MAC computed by mac: one parser of a
// link's exp and sig for every credential this key signs.
func (s Signer) verify(id string, q url.Values, now time.Time, mac func(exp int64) []byte) error {
	if len(s.key) == 0 || !ValidPublicID(id) {
		return ErrBadLink
	}
	expStr, sig := q.Get("exp"), q.Get("sig")
	if len(q["exp"]) != 1 || len(q["sig"]) != 1 || expStr == "" || len(expStr) > 12 {
		return ErrBadLink
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || exp <= 0 || strconv.FormatInt(exp, 10) != expStr {
		return ErrBadLink
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return ErrBadSig
	}
	if !hmac.Equal(got, mac(exp)) {
		return ErrBadSig
	}
	if now.Unix() >= exp {
		return ErrLinkExpired
	}
	return nil
}

// Tag is the HMAC of msg under the signing key in domain, as 43 characters of
// unpadded base64url: a credential of another kind than a link (a page's
// media stream, internal/api page_asset_stream.go), each kind under its own
// domain so none verifies as another's. The domain is length-prefixed.
func (s Signer) Tag(domain, msg string) string {
	return base64.RawURLEncoding.EncodeToString(s.tag(domain, msg))
}

func (s Signer) tag(domain, msg string) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("muster-tag-v1\n" + strconv.Itoa(len(domain)) + ":" + domain + "\n" + msg))
	return m.Sum(nil)
}

// TagOK reports whether tag is Tag(domain, msg), compared in constant time.
// A signer with no key, or no domain, verifies nothing.
func (s Signer) TagOK(domain, msg, tag string) bool {
	if len(s.key) == 0 || domain == "" {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(tag)
	if err != nil {
		return false
	}
	return hmac.Equal(got, s.tag(domain, msg))
}

// scopedDomain separates a SCOPED credential's HMAC from a link's (linkDomain)
// and from any other use of the same key: a link's signature never verifies as
// a scoped credential, nor one scoped credential as another scope's.
const scopedDomain = "muster-upload-scoped-v1"

// scopedMAC is a scoped credential's MAC over (scope, id, exp). The scope is
// length-prefixed, so no (scope, id) pair can spell another's input.
func (s Signer) scopedMAC(scope, id string, exp int64) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(scopedDomain + "\n" + strconv.Itoa(len(scope)) + ":" + scope + "\n" + id + "\n" + strconv.FormatInt(exp, 10)))
	return m.Sum(nil)
}

// ScopedQuery is the query (exp=…&sig=…) of a credential for public id id
// that holds only in scope (a caller's own name for who may use it: an
// officer chat's id), valid until exp.
func (s Signer) ScopedQuery(scope, id string, exp time.Time) string {
	e := exp.Unix()
	return "exp=" + strconv.FormatInt(e, 10) + "&sig=" + base64.RawURLEncoding.EncodeToString(s.scopedMAC(scope, id, e))
}

// VerifyScoped checks a scoped credential's exp and sig query values for id
// in scope against now, by Verify's rules (constant time, signature before
// expiry). An empty scope is refused: a credential always names one.
func (s Signer) VerifyScoped(scope, id string, q url.Values, now time.Time) error {
	if scope == "" {
		return ErrBadLink
	}
	return s.verify(id, q, now, func(exp int64) []byte { return s.scopedMAC(scope, id, exp) })
}
