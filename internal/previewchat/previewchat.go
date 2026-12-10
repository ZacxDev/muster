// Package previewchat is CHAT INSIDE A PREVIEW: the conversations a viewer of
// one preview has with a model through the plugin UI kit's <muster-chat>
// element (docs/ui-kit.md, docs/design/previews.md "Chat inside a preview").
//
// Who may chat is decided by the preview gateway, which alone can see a
// viewer's preview cookie: it asks muster, with the preview owner's plugin
// token, to mint a CHAT TOKEN for one viewer of one open preview
// (internal/api preview_chat.go). A chat token:
//
//   - is "mpc_" plus 32 random bytes, stored as its sha256 only;
//   - lasts TokenTTL and is never renewed: the element asks the gateway for a
//     fresh one, and the gateway re-checks the preview is open and the viewer
//     admitted each time;
//   - names its preview, the exact preview origin the chat frame may be framed
//     by and talk to, and the viewer ("owner", or "share:<id>" for a session
//     share's holder, who may have no muster account);
//   - acts as the preview's OWNER, through authz.ViaPreviewChat, on the
//     embedded chat's own routes and nothing else.
//
// 🔴 A PREVIEW'S CHAT REACHES NOTHING ELSE OF ITS OWNER'S: its conversations
// are their own tables (not the chief's chat sessions), a token opens only its
// own preview's chats, for its own viewer, and the model is offered no muster
// tool, only the tools the preview page declared, which the page answers.
//
// 🔴 THE KEY IS THE MINTED ONE AND NOTHING ELSE (key.go): with no management
// key configured there is no key, and the chat says it is not set up.
package previewchat

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// TokenPrefix starts every chat token.
const TokenPrefix = "mpc_"

// TokenTTL is how long a chat token lasts.
const TokenTTL = 15 * time.Minute

// Errors the store answers.
var (
	// ErrNotFound: no such token or chat (unknown, expired, revoked, or
	// another preview's or viewer's).
	ErrNotFound = errors.New("previewchat: not found")
	// ErrClosed: the preview was closed; nothing more is minted or said.
	ErrClosed = errors.New("previewchat: the preview is closed")
)

// Token is a live chat token's record.
type Token struct {
	ID       int64
	OwnerID  int64
	PluginID int64
	Preview  string
	Origin   string
	Viewer   string
	Expires  time.Time
}

// Chat is one conversation.
type Chat struct {
	ID      int64
	OwnerID int64
	Handle  string
	Preview string
	Viewer  string
	// Model is the model its viewer picked ("" for the allowlist's first).
	Model  string
	Closed bool
}

// Message is one stored message: role user or assistant, content the
// provider's content blocks.
type Message struct {
	ID      int64
	Role    string
	Content []Block
}

// Block is one Anthropic Messages content block, as stored and sent.
type Block struct {
	Type string `json:"type"`
	// text
	Text string `json:"text,omitempty"`
	// tool_use
	ID    string         `json:"id,omitempty"`
	Name  string         `json:"name,omitempty"`
	Input map[string]any `json:"input,omitempty"`
	// tool_result
	ToolUseID string `json:"tool_use_id,omitempty"`
	Content   string `json:"content,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
}

var previewIDRe = regexp.MustCompile(`^[a-z2-7]{26}$`)

// ValidPreviewID reports whether id is a preview id as the gateway mints them
// (26 lowercase base32 characters).
func ValidPreviewID(id string) bool { return previewIDRe.MatchString(id) }

// ValidViewer reports whether v is a viewer key: "owner", or "share:<id>".
func ValidViewer(v string) bool {
	if v == "owner" {
		return true
	}
	n, ok := strings.CutPrefix(v, "share:")
	if !ok || n == "" || n[0] == '0' || len(n) > 19 {
		return false
	}
	id, err := strconv.ParseInt(n, 10, 64)
	return err == nil && id > 0 && strconv.FormatInt(id, 10) == n
}

// PreviewOrigin checks that origin is EXACTLY preview's own origin under
// zone: "https://p-<preview>.<zone>", no port, path, user info or upper case.
// It answers origin when it is, "" otherwise. zone is a viewer plugin's
// origin pattern's host ("*.example.net" → "example.net").
func PreviewOrigin(origin, preview, zone string) string {
	if !ValidPreviewID(preview) || zone == "" {
		return ""
	}
	want := "https://p-" + preview + "." + zone
	if origin != want {
		return ""
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Host != "p-"+preview+"."+zone || u.Path != "" || u.User != nil || u.RawQuery != "" {
		return ""
	}
	return origin
}

// PreviewOfOrigin is the preview id an origin of the shape
// "https://p-<id>.<zone>" names under zone, or "".
func PreviewOfOrigin(origin, zone string) string {
	rest, ok := strings.CutPrefix(origin, "https://p-")
	if !ok {
		return ""
	}
	id, ok := strings.CutSuffix(rest, "."+zone)
	if !ok || !ValidPreviewID(id) {
		return ""
	}
	if PreviewOrigin(origin, id, zone) == "" {
		return ""
	}
	return id
}

// NewToken is a fresh chat token and its hash.
func NewToken() (string, string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	tok := TokenPrefix + strings.TrimRight(base32.StdEncoding.EncodeToString(b), "=")
	return tok, TokenHash(tok), nil
}

// TokenHash is a token's stored form.
func TokenHash(tok string) string {
	s := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(s[:])
}

// TokenShapeOK reports whether tok looks like a chat token (before any
// lookup).
func TokenShapeOK(tok string) bool {
	rest, ok := strings.CutPrefix(tok, TokenPrefix)
	if !ok || len(rest) != 52 {
		return false
	}
	for _, c := range rest {
		if !(c >= 'A' && c <= 'Z' || c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}

// LooksLikeToken reports whether a credential is chat-token-shaped at all,
// so every other door can refuse one.
func LooksLikeToken(tok string) bool { return strings.HasPrefix(tok, TokenPrefix) }

// NewHandle is a fresh chat handle: 26 lowercase base32 characters (128
// random bits).
func NewHandle() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return strings.ToLower(strings.TrimRight(base32.StdEncoding.EncodeToString(b), "=")), nil
}
