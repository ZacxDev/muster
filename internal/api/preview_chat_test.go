package api

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/previewchat"
	"github.com/ZacxDev/muster/internal/ui"
)

// principalPreviewChats is the principal tests' chat store: one live token,
// pPreviewChatToken, of user 1, and nothing else (no handler body is reached
// there: the probe stops each request at admit).
type principalPreviewChats struct{ previewchat.Store }

func (principalPreviewChats) MintToken(context.Context, int64, string, string, string, time.Time, time.Duration) (string, previewchat.Token, error) {
	return "", previewchat.Token{}, previewchat.ErrNotFound
}

func (principalPreviewChats) TokenByValue(_ context.Context, tok string, _ time.Time) (previewchat.Token, error) {
	if tok != pPreviewChatToken {
		return previewchat.Token{}, previewchat.ErrNotFound
	}
	return previewchat.Token{ID: 1, OwnerID: 1, PluginID: 1, Preview: "aaaaaaaaaaaaaaaaaaaaaaaaaa",
		Origin: "https://p-aaaaaaaaaaaaaaaaaaaaaaaaaa.plugin.example.test", Viewer: "owner", Expires: time.Now().Add(time.Hour)}, nil
}

func (principalPreviewChats) ClosePreview(context.Context, string) (int, error) { return 0, nil }

func (principalPreviewChats) SetModel(context.Context, int64, string) error { return nil }

func (principalPreviewChats) LockChat(context.Context, int64) (func(), bool, error) {
	return func() {}, true, nil
}

func (principalPreviewChats) OpenChat(context.Context, string, string, string) (previewchat.Chat, error) {
	return previewchat.Chat{}, previewchat.ErrNotFound
}

// TestAPreviewChatTokenIsRefusedOnEveryOtherRoute is the chat token's SEAM
// across the doors: a live chat token — the one credential an anonymous
// viewer of a preview holds — reaches no handler on any route but the chat
// frame's own two, whatever door guards that route (every route of every
// other door in routeVias), and a signed-in session that also carries one is
// refused at admit on every session route. CONTROL: the same token reaches
// its own routes' handlers (the probe sees the owner, through
// ViaPreviewChat, as a member).
func TestAPreviewChatTokenIsRefusedOnEveryOtherRoute(t *testing.T) {
	s, h, seen := newPrincipalTestServer(t)
	walked := 0
	for via, routes := range routeVias {
		if via == authz.ViaPreviewChat {
			continue
		}
		for _, pattern := range routes {
			method, path := concretePath(pattern)
			*seen = nil
			req := httptest.NewRequest(method, path, nil)
			req.Header.Set("Authorization", "Bearer "+pPreviewChatToken)
			if aborted, code := serve(t, h, req); aborted || len(*seen) != 0 {
				t.Errorf("%s with only a preview chat token reached its handler as %v (status %d)", pattern, *seen, code)
			}
			walked++
		}
	}
	if walked < 400 {
		t.Fatalf("walked only %d routes: routeVias is not the route table", walked)
	}
	reached := 0
	for _, pattern := range routeVias[authz.ViaSession] {
		method, path := concretePath(pattern)
		*seen = nil
		req := httptest.NewRequest(method, path, nil)
		credential(s, req, authz.ViaSession)
		req.Header.Set("Authorization", "Bearer "+pPreviewChatToken)
		rec := httptest.NewRecorder()
		aborted := false
		func() {
			defer func() { aborted = recover() == errProbeAbort }() //nolint:errorlint
			h.ServeHTTP(rec, req)
		}()
		if aborted || len(*seen) != 0 {
			t.Errorf("%s: a session carrying a preview chat token reached its handler as %v", pattern, *seen)
			continue
		}
		if rec.Code == http.StatusUnauthorized && strings.Contains(rec.Body.String(), "a preview chat token opens") {
			reached++
		}
	}
	if want := len(routeVias[authz.ViaSession]); reached != want {
		t.Fatalf("admit's preview-chat-token refusal answered on %d of %d session routes", reached, want)
	}
	// CONTROL: its own routes admit it, as the owner and a member.
	for _, pattern := range routeVias[authz.ViaPreviewChat] {
		method, path := concretePath(pattern)
		*seen = nil
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		credential(s, req, authz.ViaPreviewChat)
		if aborted, code := serve(t, h, req); !aborted || len(*seen) != 1 || (*seen)[0].UserID != 1 ||
			(*seen)[0].Via != authz.ViaPreviewChat || (*seen)[0].Role != authz.RoleMember {
			t.Fatalf("CONTROL: %s with its chat token: aborted=%v %v (status %d); want the owner as a member", pattern, aborted, *seen, code)
		}
	}
}

// previewChatFrameServer is a server with viewer plugins on (zone
// preview.example.net) and preview chats set up or not.
func previewChatFrameServer(t *testing.T, setUp bool) http.Handler {
	t.Helper()
	s := New(nil, AuthConfig{HookToken: tokTestHook, UIPassword: "preview-chat-frame-pw"}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Plugins: principalPlugins{},
		PluginOrigins: []plugins.OriginPattern{{Wildcard: true, Host: "preview.example.net"}}})
	if setUp {
		s.previewChat = &previewChatRuntime{store: principalPreviewChats{}, limiter: previewchat.NewLimiter()}
	}
	return s.Handler()
}

const pcOrigin = "https://p-abcdefghijklmnopqrstuvwxyz.preview.example.net"

// TestTheChatFrameIsFramedOnlyByItsPreviewOrigin is muster's side of the
// frame's origin binding: the frame page is served only for an origin that IS
// a preview's (p-<26 base32>.<a MUSTER_PLUGIN_ORIGINS zone>), with
// frame-ancestors EXACTLY that origin plus 'self' (muster's own Preview panel
// frames the preview that frames the chat: every ancestor is checked) and no
// X-Frame-Options; every other
// origin — a sibling host of the zone, another zone, a look-alike, a path, a
// port — is a 400 that keeps the default frame-ancestors 'none'. The page's
// script then talks to that one origin only (its config names it; the
// listener compares event.origin and event.source).
func TestTheChatFrameIsFramedOnlyByItsPreviewOrigin(t *testing.T) {
	h := previewChatFrameServer(t, true)
	get := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", PreviewChatFramePath+"?origin="+strings.ReplaceAll(origin, ":", "%3A"), nil)
		r.Host = "muster.test"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	rec := get(pcOrigin)
	csp := rec.Header().Get("Content-Security-Policy")
	if rec.Code != http.StatusOK || !strings.Contains(csp, "frame-ancestors "+pcOrigin+" 'self';") || rec.Header().Get("X-Frame-Options") != "" {
		t.Fatalf("the preview's own origin: %d, CSP %q, XFO %q; want 200 framed by exactly it", rec.Code, csp, rec.Header().Get("X-Frame-Options"))
	}
	body := rec.Body.String()
	for _, want := range []string{`"origin":"` + pcOrigin + `"`, "e.origin !== ORIGIN || e.source !== parentWin", "parentWin.postMessage(m, ORIGIN)"} {
		if !strings.Contains(body, want) {
			t.Errorf("the frame's script lacks %q", want)
		}
	}
	for _, bad := range []string{
		"https://w.preview.example.net",
		"https://p-abcdefghijklmnopqrstuvwxy.preview.example.net",
		"https://p-abcdefghijklmnopqrstuvwxyz.preview.example.net.evil.example",
		"https://p-abcdefghijklmnopqrstuvwxyz.other.example.net",
		"https://p-abcdefghijklmnopqrstuvwxyz.preview.example.net:8443",
		"https://p-abcdefghijklmnopqrstuvwxyz.preview.example.net/x",
		"http://p-abcdefghijklmnopqrstuvwxyz.preview.example.net",
		"https://p-ABCDEFGHIJKLMNOPQRSTUVWXYZ.preview.example.net",
		"",
	} {
		rec := get(bad)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Errorf("origin %q: %d, CSP %q; want 400 with frame-ancestors 'none'", bad, rec.Code, rec.Header().Get("Content-Security-Policy"))
		}
	}
}

// TestWithNoManagementKeyTheChatSaysItIsNotSetUp: a server with no management
// key (no runtime) serves the frame saying "Chat isn't set up on this server",
// with no composer and a script that only reports that state; its API
// answers not_set_up whatever the credential, before any lookup.
func TestWithNoManagementKeyTheChatSaysItIsNotSetUp(t *testing.T) {
	h := previewChatFrameServer(t, false)
	r := httptest.NewRequest("GET", PreviewChatFramePath+"?origin="+pcOrigin, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	b := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(b, `id="pc-not-set-up"`) || !strings.Contains(b, "Chat isn&#39;t set up on this server") ||
		strings.Contains(b, `id="pc-form"`) || !strings.Contains(b, `"setUp":false`) {
		t.Fatalf("frame with no key: %d; want the not-set-up page with no composer:\n%s", rec.Code, b)
	}
	for _, p := range []string{previewChatOpenPath, previewChatTurnPath} {
		r := httptest.NewRequest("POST", p, strings.NewReader("{}"))
		r.Header.Set("Authorization", "Bearer "+pPreviewChatToken)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"not_set_up"`) {
			t.Errorf("%s with no key: %d %s; want 404 not_set_up", p, rec.Code, rec.Body.String())
		}
	}
	if ui.PreviewChatNotSetUp != "Chat isn't set up on this server" {
		t.Fatalf("the sentence moved: %q", ui.PreviewChatNotSetUp)
	}
}
