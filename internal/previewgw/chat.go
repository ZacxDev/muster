package previewgw

// chat.go — CHAT INSIDE A PREVIEW, the gateway's part (docs/ui-kit.md
// "<muster-chat>", docs/design/previews.md "Chat inside a preview").
//
//	POST p-<id>.<zone>/__muster/chat-token   (the preview page's own fetch)
//
// The UI kit's <muster-chat> element, on a preview's page, asks its own origin
// for a chat token. The gateway alone can see the viewer's cookie, so it alone
// decides who may chat: anyone it admits to that open preview (the owner's
// cookie, or a session share's, whose holder may have no muster account), on
// the same checks as every other request to the preview (the same-site rule
// in front, the cookie, the preview open). It then asks muster, with the
// preview owner's plugin token, to mint a chat token for exactly that preview,
// its origin and that viewer (POST /plugin/v1/preview-chat/tokens), and hands
// muster's answer to the page.
//
// When ANY preview closes, the gateway tells muster (POST
// /plugin/v1/preview-chat/close; muster's answer is idempotent), so its chats
// end at once. 🔴 NOT ONLY FOR A PREVIEW IT REMEMBERS MINTING FOR: that memory
// would not survive a gateway restart, and a preview the restarted gateway
// closes may well have tokens out. A token also expires on its own within
// muster's TTL.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// chatTokenPath is the route a preview page asks for a chat token on.
const chatTokenPath = "/__muster/chat-token"

// ChatTokenAnswer is muster's answer to a chat-token mint, passed to the page.
type ChatTokenAnswer struct {
	State     string `json:"state"` // "ready" or "not_set_up"
	Token     string `json:"token,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
	Message   string `json:"message,omitempty"`
}

// ErrChatPreviewClosed is muster's answer for a preview it recorded closed.
var ErrChatPreviewClosed = errors.New("muster: the preview's chat is closed")

// ChatAPI is muster's preview-chat routes (MusterClient). A MusterAPI that
// does not implement it serves no chat.
type ChatAPI interface {
	MintChatToken(ctx context.Context, token, preview, origin, viewer string) (ChatTokenAnswer, error)
	CloseChat(ctx context.Context, token, preview string) error
}

// chatToken answers POST /__muster/chat-token for a viewer admitted to
// preview id of owner (share 0: the owner's own cookie).
func (g *Gateway) chatToken(w http.ResponseWriter, r *http.Request, id string, owner, share int64) {
	g.gatewayPageHeaders(w)
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ca, ok := g.mc.(ChatAPI)
	tok := g.ownerToken(owner)
	if !ok || tok == "" {
		writeChatJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
		return
	}
	viewer := "owner"
	if share != 0 {
		viewer = "share:" + strconv.FormatInt(share, 10)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	ans, err := ca.MintChatToken(ctx, tok, id, g.previewOrigin(id), viewer)
	switch {
	case errors.Is(err, ErrChatPreviewClosed):
		writeChatJSON(w, http.StatusGone, map[string]string{"error": "preview_closed"})
		return
	case err != nil:
		g.log.Warn("chat token mint failed", "err", err.Error())
		writeChatJSON(w, http.StatusBadGateway, map[string]string{"error": "muster_unavailable"})
		return
	}
	writeChatJSON(w, http.StatusOK, ans)
}

func writeChatJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ownerToken is a live plugin token of owner's, or "".
func (g *Gateway) ownerToken(owner int64) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, ts := range g.tokens {
		if ts.owner == owner && ts.verdict == SelfLive {
			return g.cfg.PluginTokens[i]
		}
	}
	return ""
}

// chatClosedLocked tells muster that p has closed, in the background: a
// failure is logged, and its tokens expire on their own. g.mu is held by the
// caller: the token is read here, the call made after.
func (g *Gateway) chatClosedLocked(p *Preview) {
	ca, ok := g.mc.(ChatAPI)
	if !ok {
		return
	}
	tok := ""
	for i, ts := range g.tokens {
		if ts.owner == p.OwnerID && ts.verdict == SelfLive {
			tok = g.cfg.PluginTokens[i]
			break
		}
	}
	if tok == "" {
		return
	}
	id := p.ID
	go func() {
		ctx, cancel := context.WithTimeout(g.ctx, 15*time.Second)
		defer cancel()
		if err := ca.CloseChat(ctx, tok, id); err != nil {
			g.log.Warn("telling muster a preview's chat closed failed", "err", err.Error())
		}
	}()
}

// MintChatToken asks muster for a chat token (POST
// /plugin/v1/preview-chat/tokens).
func (m *MusterClient) MintChatToken(ctx context.Context, token, preview, origin, viewer string) (ChatTokenAnswer, error) {
	b, status, err := m.postJSON(ctx, token, "/plugin/v1/preview-chat/tokens",
		map[string]string{"preview": preview, "origin": origin, "viewer": viewer})
	if err != nil {
		return ChatTokenAnswer{}, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusGone:
		return ChatTokenAnswer{}, ErrChatPreviewClosed
	default:
		return ChatTokenAnswer{}, fmt.Errorf("muster chat token: HTTP %d", status)
	}
	var a ChatTokenAnswer
	if err := json.Unmarshal(b, &a); err != nil || (a.State != "ready" && a.State != "not_set_up") || (a.State == "ready" && a.Token == "") {
		return ChatTokenAnswer{}, errors.New("muster chat token: the answer does not parse")
	}
	return a, nil
}

// CloseChat tells muster a preview closed (POST /plugin/v1/preview-chat/close).
func (m *MusterClient) CloseChat(ctx context.Context, token, preview string) error {
	_, status, err := m.postJSON(ctx, token, "/plugin/v1/preview-chat/close", map[string]string{"preview": preview})
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("muster chat close: HTTP %d", status)
	}
	return nil
}

// postJSON posts v to muster's path with token; it answers the body (64 KiB
// at most) and the status.
func (m *MusterClient) postJSON(ctx context.Context, token, path string, v any) ([]byte, int, error) {
	body, _ := json.Marshal(v)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.Base+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, errors.New("bad muster request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if m.UA != "" {
		req.Header.Set("User-Agent", m.UA)
	}
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("muster %s: %s", strings.TrimPrefix(path, "/plugin/v1/"), transportReason(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, resp.StatusCode, errors.New("muster: reading the answer failed")
	}
	return b, resp.StatusCode, nil
}
