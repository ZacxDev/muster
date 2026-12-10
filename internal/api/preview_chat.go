package api

// preview_chat.go — CHAT INSIDE A PREVIEW: the doors of the UI kit's
// <muster-chat> (internal/previewchat; docs/ui-kit.md "<muster-chat>";
// docs/design/previews.md "Chat inside a preview").
//
//	POST /plugin/v1/preview-chat/tokens   the gateway, with the preview owner's
//	     viewer plugin token: mint a chat token for one viewer of one preview
//	POST /plugin/v1/preview-chat/close    the gateway: that preview closed
//	GET  /embed/preview-chat?origin=…     the chat frame (no credential)
//	POST /embed/preview-chat/api/open     the frame, with a chat token
//	POST /embed/preview-chat/api/turn     the frame, with a chat token: a turn,
//	     streamed as server-sent events
//
// 🔴 WHO MAY CHAT IS THE GATEWAY'S CALL, because only the gateway sees the
// viewer's preview cookie (the owner's, or a session share's holder's, who may
// have no muster account): it asks for a token only for a viewer it has
// admitted to an OPEN preview, and asks again (the token lasts
// previewchat.TokenTTL) each time the frame needs one. muster checks what it
// can itself: the plugin is the owner's live viewer plugin, the origin is
// EXACTLY that preview's origin under the plugin's own origin pattern, and the
// preview was not closed.
//
// 🔴 A CHAT TOKEN OPENS THESE TWO ROUTES AND NOTHING ELSE (admit refuses an
// mpc_ credential at every other door), acts as the preview's owner with role
// member, and reaches only its own preview's chats for its own viewer. The
// frame's postMessage partner is the token's origin: the frame page is
// framed only by the origin its URL names (frame-ancestors), and the API
// refuses a token whose origin is not that one (wrong_origin).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/llmproxy"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/previewchat"
	"github.com/ZacxDev/muster/internal/ui"
)

// The routes.
const (
	previewChatTokensPath = pluginAPIPrefix + "/preview-chat/tokens"
	previewChatClosePath  = pluginAPIPrefix + "/preview-chat/close"
	PreviewChatFramePath  = "/embed/preview-chat"
	previewChatOpenPath   = PreviewChatFramePath + "/api/open"
	previewChatTurnPath   = PreviewChatFramePath + "/api/turn"
)

// PreviewChatStore is what the doors need of previewchat.PGStore.
type PreviewChatStore interface {
	previewchat.Store
	MintToken(ctx context.Context, pluginID int64, preview, origin, viewer string, now time.Time, ttl time.Duration) (string, previewchat.Token, error)
	TokenByValue(ctx context.Context, tok string, now time.Time) (previewchat.Token, error)
	ClosePreview(ctx context.Context, preview string) (int, error)
	OpenChat(ctx context.Context, preview, viewer, handle string) (previewchat.Chat, error)
}

// PreviewChat is EnablePreviewChat's input.
type PreviewChat struct {
	Store PreviewChatStore
	// Budget is the one reservation ledger (chiefusage.PGStore). Required.
	Budget previewchat.Budget
	// Keys is the minted key (previewchat.Keys). Required: there is no other
	// key a preview chat may run on.
	Keys previewchat.KeySource
	// Model is the OpenRouter model id every preview chat is pinned to.
	Model string
	// DailyUSD is the per-preview daily cap (> 0).
	DailyUSD float64
	// Upstream replaces the provider's API base, HTTP its transport: tests.
	Upstream string
	HTTP     *http.Client
}

// previewChatRuntime is set exactly when preview chats are set up (a
// management key is configured); nil: every door answers "not set up".
type previewChatRuntime struct {
	store   PreviewChatStore
	engine  *previewchat.Engine
	limiter *previewchat.Limiter
}

// EnablePreviewChat turns preview chats on. Call it after UseExtensions.
func (s *Server) EnablePreviewChat(c PreviewChat) error {
	switch {
	case c.Store == nil:
		return errors.New("preview chat: no store")
	case c.Budget == nil:
		return errors.New("preview chat: no budget ledger")
	case c.Keys == nil:
		return errors.New("preview chat: no key")
	case strings.TrimSpace(c.Model) == "":
		return errors.New("preview chat: no model")
	case !(c.DailyUSD > 0):
		return errors.New("preview chat: the daily cap must be above 0")
	case s.ext.Plugins == nil || len(s.ext.PluginOrigins) == 0:
		return errors.New("preview chat: needs MUSTER_PLUGINS=1 and MUSTER_PLUGIN_ORIGINS (previews' viewer plugins)")
	}
	px, err := llmproxy.New(llmproxy.Config{Upstream: c.Upstream, HTTP: c.HTTP, Audit: s.llmAudit(c.Upstream), Logger: s.logger, Now: s.now})
	if err != nil {
		return err
	}
	s.previewChat = &previewChatRuntime{store: c.Store, limiter: previewchat.NewLimiter(),
		engine: &previewchat.Engine{Proxy: px, Keys: c.Keys, Store: c.Store, Budget: c.Budget, Model: c.Model, DailyUSD: c.DailyUSD, Logger: s.logger}}
	return nil
}

func (s *Server) registerPreviewChatRoutes(mux Mux) {
	mux.HandleFunc("POST "+previewChatTokensPath, s.requirePluginOriginsOn(s.requirePluginToken(s.handlePreviewChatToken, plugins.CapViewer)))
	mux.HandleFunc("POST "+previewChatClosePath, s.requirePluginOriginsOn(s.requirePluginToken(s.handlePreviewChatClose, plugins.CapViewer)))
	mux.HandleFunc("GET "+PreviewChatFramePath, s.requirePluginOriginsOn(s.handlePreviewChatFrame))
	mux.HandleFunc("POST "+previewChatOpenPath, s.requirePluginOriginsOn(s.requirePreviewChatToken(s.handlePreviewChatOpen)))
	mux.HandleFunc("POST "+previewChatTurnPath, s.requirePluginOriginsOn(s.requirePreviewChatToken(s.handlePreviewChatTurn)))
}

// previewZone is the zone a viewer plugin's origin pattern names
// ("https://*.example.net" → "example.net"): only a wildcard pattern holds
// preview hosts. "" for any other.
func previewZone(p plugins.Plugin) string {
	if p.Origin == nil {
		return ""
	}
	z, ok := strings.CutPrefix(*p.Origin, "https://*.")
	if !ok || z == "" || strings.ContainsAny(z, "/*:@?#") {
		return ""
	}
	return strings.ToLower(z)
}

// previewChatFrameOrigin is origin when it is a preview's origin under one of
// MUSTER_PLUGIN_ORIGINS' wildcard patterns, else "".
func (s *Server) previewChatFrameOrigin(origin string) string {
	for _, o := range s.ext.PluginOrigins {
		if !o.Wildcard {
			continue
		}
		if id := previewchat.PreviewOfOrigin(origin, o.Host); id != "" {
			return origin
		}
	}
	return ""
}

// --- the gateway's routes ----------------------------------------------------

type previewChatTokenIn struct {
	Preview string `json:"preview"`
	Origin  string `json:"origin"`
	Viewer  string `json:"viewer"`
}

// handlePreviewChatToken is POST /plugin/v1/preview-chat/tokens.
func (s *Server) handlePreviewChatToken(w http.ResponseWriter, r *http.Request) {
	var in previewChatTokenIn
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_request"})
		return
	}
	p := pluginFromContext(r.Context())
	zone := previewZone(p)
	if zone == "" || previewchat.PreviewOrigin(in.Origin, in.Preview, zone) == "" || !previewchat.ValidViewer(in.Viewer) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_request",
			"message": "preview must be a preview id, origin exactly https://p-<preview>.<this plugin's zone>, viewer owner or share:<id>"})
		return
	}
	rt := s.previewChat
	if rt == nil {
		s.writeJSON(w, http.StatusOK, map[string]any{"state": "not_set_up", "message": ui.PreviewChatNotSetUp})
		return
	}
	now := s.now()
	if !rt.limiter.Allow("mint:"+in.Preview, previewchat.MintsPerPreviewPerMinute, now) {
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate_limited"})
		return
	}
	tok, t, err := rt.store.MintToken(r.Context(), p.ID, in.Preview, in.Origin, in.Viewer, now, previewchat.TokenTTL)
	switch {
	case errors.Is(err, previewchat.ErrClosed):
		s.writeJSON(w, http.StatusGone, map[string]any{"error": "preview_closed"})
		return
	case err != nil:
		s.logger.Printf("preview chat: mint a token for preview %s: %v", in.Preview, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "internal"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusOK, map[string]any{"state": "ready", "token": tok, "expires_at": t.Expires.UTC().Format(time.RFC3339)})
}

// handlePreviewChatClose is POST /plugin/v1/preview-chat/close.
func (s *Server) handlePreviewChatClose(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Preview string `json:"preview"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil || !previewchat.ValidPreviewID(in.Preview) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_request"})
		return
	}
	rt := s.previewChat
	if rt == nil {
		s.writeJSON(w, http.StatusOK, map[string]any{"closed": 0})
		return
	}
	n, err := rt.store.ClosePreview(r.Context(), in.Preview)
	if err != nil {
		s.logger.Printf("preview chat: close preview %s: %v", in.Preview, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "internal"})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"closed": n})
}

// --- the frame ---------------------------------------------------------------

// handlePreviewChatFrame is GET /embed/preview-chat?origin=<preview origin>:
// the chat frame, framed only by that origin.
func (s *Server) handlePreviewChatFrame(w http.ResponseWriter, r *http.Request) {
	origin := s.previewChatFrameOrigin(r.URL.Query().Get("origin"))
	if origin == "" {
		// Not a preview origin: the default headers stand (frame-ancestors
		// 'none'), so no page can frame even this refusal.
		http.Error(w, "this chat is framed by a muster preview only", http.StatusBadRequest)
		return
	}
	h := w.Header()
	// 🔴 frame-ancestors checks EVERY ancestor, not just the parent: a preview
	// opened in muster's own Preview panel (Show here) is framed by muster, so
	// the chat it frames has muster as its top ancestor. 'self' admits that,
	// and nothing else: framed by muster directly, the page's partner (its
	// parent) is not the preview origin it posts to, so it hears nothing.
	h.Set("Content-Security-Policy", contentSecurityPolicy(origin+" 'self'", ""))
	// X-Frame-Options cannot name another origin; frame-ancestors governs.
	h.Del("X-Frame-Options")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "text/html; charset=utf-8")
	_ = ui.PreviewChatPage(ui.PreviewChatView{Origin: origin, SetUp: s.previewChat != nil, Brand: s.uiBrand(r.Context())}).Render(w)
}

// --- the chat token's door -----------------------------------------------------

type previewChatTokenCtxKey struct{}

func previewChatTokenFrom(ctx context.Context) previewchat.Token {
	t, _ := ctx.Value(previewChatTokenCtxKey{}).(previewchat.Token)
	return t
}

// requirePreviewChatToken admits a request carrying a live chat token, as the
// preview's OWNER through authz.ViaPreviewChat (role member, no team), with
// the token on its context. 🔴 NO OTHER CREDENTIAL IS READ: not a cookie,
// not another kind of bearer.
func (s *Server) requirePreviewChatToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		rt := s.previewChat
		if rt == nil {
			s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_set_up", "message": ui.PreviewChatNotSetUp})
			return
		}
		tok := hookTokenFromRequest(r)
		if !previewchat.TokenShapeOK(tok) {
			s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "bad_token"})
			return
		}
		// 🔴 authz.System for this one lookup: it is how the owner is learned
		// (pluginFor's reason). Never handed on.
		t, err := rt.store.TokenByValue(authz.System(r.Context()), tok, s.now())
		switch {
		case errors.Is(err, previewchat.ErrClosed):
			s.writeJSON(w, http.StatusGone, map[string]any{"error": "preview_closed"})
			return
		case errors.Is(err, previewchat.ErrNotFound):
			s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "token_expired"})
			return
		case err != nil:
			s.logger.Printf("preview chat: token lookup failed: %v", err)
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "internal"})
			return
		}
		ctx := context.WithValue(r.Context(), previewChatTokenCtxKey{}, t)
		p := s.principalFor(r.Context(), t.OwnerID, authz.ViaPreviewChat)
		p.Role, p.Teams = authz.RoleMember, ""
		s.admit(w, r.WithContext(ctx), next, p)
	}
}

// refusePreviewChatTokenElsewhere is admit's half of "a chat token opens the
// chat's own routes only".
func (s *Server) refusePreviewChatTokenElsewhere(w http.ResponseWriter, r *http.Request, via authz.Via) bool {
	if via == authz.ViaPreviewChat || !previewchat.LooksLikeToken(hookTokenFromRequest(r)) {
		return false
	}
	s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "a preview chat token opens " + PreviewChatFramePath + "/api/* only"})
	return true
}

type previewChatIn struct {
	Origin string `json:"origin"`
	Chat   string `json:"chat"`
	previewchat.TurnIn
}

// previewChatRequest reads the body and checks the frame's origin is the
// token's: the second half of the origin binding (the first is the frame's
// frame-ancestors). ok false: answered.
func (s *Server) previewChatRequest(w http.ResponseWriter, r *http.Request) (previewChatIn, previewchat.Token, bool) {
	var in previewChatIn
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_request"})
		return in, previewchat.Token{}, false
	}
	t := previewChatTokenFrom(r.Context())
	if in.Origin != t.Origin {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": "wrong_origin"})
		return in, t, false
	}
	return in, t, true
}

// handlePreviewChatOpen is POST /embed/preview-chat/api/open: the chat the
// frame names (one of this token's preview AND viewer), or a new one.
func (s *Server) handlePreviewChatOpen(w http.ResponseWriter, r *http.Request) {
	in, t, ok := s.previewChatRequest(w, r)
	if !ok {
		return
	}
	rt := s.previewChat
	c, err := rt.store.OpenChat(r.Context(), t.Preview, t.Viewer, in.Chat)
	if errors.Is(err, previewchat.ErrNotFound) && in.Chat != "" {
		// Another preview's or viewer's handle, or a stale one: a new chat,
		// never theirs.
		c, err = rt.store.OpenChat(r.Context(), t.Preview, t.Viewer, "")
	}
	switch {
	case errors.Is(err, previewchat.ErrClosed):
		s.writeJSON(w, http.StatusGone, map[string]any{"error": "preview_closed"})
		return
	case err != nil:
		s.logger.Printf("preview chat: open a chat of preview %s: %v", t.Preview, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "internal"})
		return
	}
	msgs, err := rt.store.Messages(r.Context(), c.ID)
	if err != nil {
		s.logger.Printf("preview chat: read chat %s: %v", c.Handle, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "internal"})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"chat": c.Handle, "html": ui.PreviewChatHistoryHTML(previewChatLines(msgs))})
}

// handlePreviewChatTurn is POST /embed/preview-chat/api/turn: one turn, as
// server-sent events (user, delta, message, tool_calls, error, done).
func (s *Server) handlePreviewChatTurn(w http.ResponseWriter, r *http.Request) {
	in, t, ok := s.previewChatRequest(w, r)
	if !ok {
		return
	}
	rt := s.previewChat
	now := s.now()
	if !rt.limiter.Allow("turn:"+t.Preview, previewchat.TurnsPerPreviewPerMinute, now) ||
		!rt.limiter.Allow("viewer:"+t.Preview+":"+t.Viewer, previewchat.TurnsPerViewerPerMinute, now) {
		w.Header().Set("Retry-After", "60")
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate_limited"})
		return
	}
	c, err := rt.store.OpenChat(r.Context(), t.Preview, t.Viewer, in.Chat)
	switch {
	case in.Chat == "" || errors.Is(err, previewchat.ErrNotFound):
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no_such_chat"})
		return
	case errors.Is(err, previewchat.ErrClosed):
		s.writeJSON(w, http.StatusGone, map[string]any{"error": "preview_closed"})
		return
	case err != nil:
		s.logger.Printf("preview chat: open chat of preview %s: %v", t.Preview, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "internal"})
		return
	}
	if why := in.TurnIn.Validate(); why != "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_request", "message": why})
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	send := func(kind string, v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		if fl != nil {
			fl.Flush()
		}
	}
	var last time.Time
	rt.engine.Turn(r.Context(), c, in.TurnIn, func(e previewchat.Event) {
		switch e.Kind {
		case "user":
			send("user", map[string]any{"html": ui.PreviewChatBubbleHTML("user", e.Text)})
		case "delta":
			// At most every 100 ms, as the agent chat's stream (chat_stream.go).
			if n := time.Now(); n.Sub(last) >= 100*time.Millisecond {
				last = n
				send("delta", map[string]any{"bubble": ui.PreviewChatBubbleHTML("assistant", ""), "html": ui.PreviewChatStreamHTML(e.Text)})
			}
		case "message":
			b := ""
			if strings.TrimSpace(e.Text) != "" {
				b = ui.PreviewChatBubbleHTML("assistant", e.Text)
			}
			send("message", map[string]any{"bubble": b})
		case "tool_calls":
			calls := make([]map[string]any, 0, len(e.Calls))
			for _, c := range e.Calls {
				in, _ := json.Marshal(c.Input)
				calls = append(calls, map[string]any{"id": c.ID, "name": c.Name, "input": c.Input,
					"html": ui.PreviewChatToolHTML(ui.PreviewChatLine{ToolID: c.ID, ToolName: c.Name, ToolInput: string(in)})})
			}
			send("tool_calls", map[string]any{"calls": calls})
		case "error":
			send("error", map[string]any{"code": e.Code, "message": e.Message})
		case "done":
			send("done", map[string]any{})
		}
	})
}

// previewChatLines is a stored conversation as the frame draws it: each
// message's text as a bubble, each tool call as a row with its answer.
func previewChatLines(msgs []previewchat.Message) []ui.PreviewChatLine {
	results := map[string]previewchat.Block{}
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == "tool_result" {
				results[b.ToolUseID] = b
			}
		}
	}
	var out []ui.PreviewChatLine
	for _, m := range msgs {
		var text strings.Builder
		for _, b := range m.Content {
			if b.Type == "text" {
				text.WriteString(b.Text)
			}
		}
		if text.Len() > 0 {
			out = append(out, ui.PreviewChatLine{Role: m.Role, Text: text.String()})
		}
		for _, b := range m.Content {
			if b.Type != "tool_use" {
				continue
			}
			in, _ := json.Marshal(b.Input)
			l := ui.PreviewChatLine{Role: "assistant", ToolID: b.ID, ToolName: b.Name, ToolInput: string(in)}
			if res, ok := results[b.ID]; ok {
				l.ToolDone, l.ToolOK, l.ToolResult = true, !res.IsError, res.Content
			}
			out = append(out, l)
		}
	}
	return out
}
