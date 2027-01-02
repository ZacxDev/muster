package api

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
)

// countingPlugins is a plugins.Store that records which methods ran and as
// whom. It resolves one plugin token (pgnTok) to user 1.
type countingPlugins struct {
	plugins.Store
	mu    sync.Mutex
	calls []string
}

// Short aliases: the leak gate reads `Bearer "+<a long identifier>` as a
// credential-shaped string.
const (
	pgnTok = "mpl_CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
	// pgnViewerTok is a live token with the viewer capability and not messages.
	pgnViewerTok = "mpl_VVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVV"
	// pgnChecksTok is a live token with messages and draft_checks.
	pgnChecksTok = "mpl_KKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKKK"
	// pgnMetricsTok is a live token with messages and post_metrics.
	pgnMetricsTok = "mpl_MMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMM"
	// pgnExtTok is a live token with chief_extension alone.
	pgnExtTok = "mpl_XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX"
	// pgnTasksTok is a live token with tasks alone (0167).
	pgnTasksTok = "mpl_TTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTT"
	// pgnAppTok is a live token with app alone (0168).
	pgnAppTok = "mpl_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	pgnSvc    = "plugins-test-service-token-0123456789abcd"
	pgnRunner = "mfr_DDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDD"
	pgnAgent  = "plugins-test-agent-own-token-0123456789"
	pgnMsg    = `{"external_id":"ext-1","sender":"a@example.invalid","subject":"s","body":"hello"}`
)

func (c *countingPlugins) note(ctx context.Context, m string) {
	p, _ := authz.From(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, m+" as "+string(p.Via))
}

func (c *countingPlugins) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...)
}

func (c *countingPlugins) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = nil
}

func (c *countingPlugins) Authenticate(ctx context.Context, tok string) (plugins.Plugin, error) {
	c.note(ctx, "Authenticate")
	switch tok {
	case pgnTok:
		return plugins.Plugin{ID: 3, Name: "example-inbox", Label: "Example inbox",
			Capabilities: []plugins.Capability{plugins.CapMessages}, OwnerLogin: "owner@example.invalid"}.OwnedBy(authz.OperatorUserID), nil
	case pgnViewerTok:
		return plugins.Plugin{ID: 4, Name: "example-viewer", Label: "Example viewer",
			Capabilities: []plugins.Capability{plugins.CapViewer}, OwnerLogin: "owner@example.invalid"}.OwnedBy(authz.OperatorUserID), nil
	case pgnChecksTok:
		return plugins.Plugin{ID: 6, Name: "example-checker", Label: "Example checker",
			Capabilities: []plugins.Capability{plugins.CapMessages, plugins.CapDraftChecks}, OwnerLogin: "owner@example.invalid"}.OwnedBy(authz.OperatorUserID), nil
	case pgnExtTok:
		return plugins.Plugin{ID: 7, Name: "example-guide", Label: "Example guide",
			Capabilities: []plugins.Capability{plugins.CapChiefExtension}, OwnerLogin: "owner@example.invalid"}.OwnedBy(authz.OperatorUserID), nil
	case pgnTasksTok:
		return plugins.Plugin{ID: 8, Name: "example-filer", Label: "Example filer",
			Capabilities: []plugins.Capability{plugins.CapTasks}, OwnerLogin: "owner@example.invalid"}.OwnedBy(authz.OperatorUserID), nil
	case pgnMetricsTok:
		return plugins.Plugin{ID: 10, Name: "example-reader", Label: "Example reader",
			Capabilities: []plugins.Capability{plugins.CapMessages, plugins.CapPostMetrics}, OwnerLogin: "owner@example.invalid"}.OwnedBy(authz.OperatorUserID), nil
	case pgnAppTok:
		return plugins.Plugin{ID: 9, Name: "example-app", Label: "Example app",
			Capabilities: []plugins.Capability{plugins.CapApp}, OwnerLogin: "owner@example.invalid"}.OwnedBy(authz.OperatorUserID), nil
	}
	return plugins.Plugin{}, plugins.ErrBadToken
}

func (c *countingPlugins) Submit(ctx context.Context, _ int64, in plugins.MessageIn) (plugins.Message, bool, error) {
	c.note(ctx, "Submit")
	return plugins.Message{ID: 11, ExternalID: in.ExternalID, Status: plugins.StatusQueued}, true, nil
}

func (c *countingPlugins) List(ctx context.Context) ([]plugins.Plugin, error) {
	c.note(ctx, "List")
	return nil, nil
}

func (c *countingPlugins) QueuedCounts(ctx context.Context) (map[int64]int, error) {
	c.note(ctx, "QueuedCounts")
	return map[int64]int{}, nil
}

func (c *countingPlugins) DraftCards(ctx context.Context, _ int) ([]plugins.DraftCard, error) {
	c.note(ctx, "DraftCards")
	return nil, nil
}

func (c *countingPlugins) DraftCard(ctx context.Context, _ int64) (plugins.DraftCard, error) {
	c.note(ctx, "DraftCard")
	return plugins.DraftCard{}, plugins.ErrNotFound
}

func (c *countingPlugins) Retryable(ctx context.Context, _ int) ([]plugins.Message, error) {
	c.note(ctx, "Retryable")
	return nil, nil
}

func (c *countingPlugins) RenewDraft(ctx context.Context, _, _ int64) (plugins.Draft, error) {
	c.note(ctx, "RenewDraft")
	return plugins.Draft{}, plugins.ErrNotFound
}

func (c *countingPlugins) ClaimDraft(ctx context.Context, _ int64) (plugins.Claim, bool, error) {
	c.note(ctx, "ClaimDraft")
	return plugins.Claim{}, false, nil
}

func (c *countingPlugins) FinishDraft(ctx context.Context, _, _ int64, _ plugins.DraftResult) (plugins.Draft, bool, error) {
	c.note(ctx, "FinishDraft")
	return plugins.Draft{}, false, plugins.ErrNotFound
}

func (c *countingPlugins) ClaimReadbacks(ctx context.Context, _ int64, _ int) ([]plugins.ReadbackClaim, error) {
	c.note(ctx, "ClaimReadbacks")
	return nil, nil
}

func (c *countingPlugins) AnswerReadback(ctx context.Context, _ plugins.Plugin, _ int64, _ plugins.ReadbackAnswer) (plugins.Readback, bool, error) {
	c.note(ctx, "AnswerReadback")
	return plugins.Readback{}, false, plugins.ErrNotFound
}

// pluginsTestAgents resolves one agent by its own token (pgnAgent).
type pluginsTestAgents struct{ agents.Store }

func (pluginsTestAgents) GetByHooksToken(_ context.Context, tok string) (agents.Agent, error) {
	if tok == pgnAgent {
		return agents.Agent{ID: 7, Name: "plugins-test-agent", OwnerID: authz.OperatorUserID}, nil
	}
	return agents.Agent{}, http.ErrNoCookie
}

func newPluginsDoorServer(t *testing.T, store plugins.Store) (*Server, http.Handler, string) {
	t.Helper()
	tf := newFakeAPITokens()
	s := New(nil, AuthConfig{HookToken: tokTestHook, ServiceToken: pgnSvc, UIPassword: "plugins-test-operator-password"},
		log.New(io.Discard, "", 0))
	ext := Extensions{APITokens: tf, Users: stubUsers{}, Agents: pluginsTestAgents{}, Flows: principalFlows{},
		// The viewer routes are on (plugin_handoffs.go), so the door tests reach them.
		PluginOrigins: []plugins.OriginPattern{{Wildcard: true, Host: "plugin.example.test"}}}
	if store != nil {
		ext.Plugins = store
	}
	s.UseExtensions(ext)
	mux := http.NewServeMux()
	s.registerAll(mux)
	return s, mux, tf.add(t, authz.OperatorUserID)
}

type pluginCred func(r *http.Request)

func pBearer(tok string) pluginCred {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

func pServe(h http.Handler, method, path, body string, c pluginCred) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "muster.test"
	if strings.HasPrefix(body, "{") {
		r.Header.Set("Content-Type", "application/json")
	} else if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	c(r)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// TestThePluginDoorRefusesEveryOtherCredential: POST /plugin/v1/messages takes a
// PLUGIN token and nothing else. The shared hook and service tokens, a personal
// token, a runner token, an agent's own token and a browser session are each
// refused 401 WITHOUT reaching the plugin store at all — not even its token
// lookup: the shape check refuses them first. The positive control is the
// plugin's own token reaching Submit, as the plugin door, and answering 202.
func TestThePluginDoorRefusesEveryOtherCredential(t *testing.T) {
	f := &countingPlugins{}
	s, h, personal := newPluginsDoorServer(t, f)
	foreign := map[string]pluginCred{
		"hook token (Bearer)":         pBearer(tokTestHook),
		"hook token (X-Muster-Token)": func(r *http.Request) { r.Header.Set("X-Muster-Token", tokTestHook) },
		"service token + actor": func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+pgnSvc)
			r.Header.Set(ActorHeader, "some-service")
		},
		"personal token":    pBearer(personal),
		"runner token":      pBearer(pgnRunner),
		"agent's own token": func(r *http.Request) { r.Header.Set("X-Muster-Token", pgnAgent) },
		"browser session": func(r *http.Request) {
			r.Header.Set("Cookie", sessionCookieFor(s))
			r.Header.Set("Origin", "http://"+r.Host)
		},
		"no credential":          func(*http.Request) {},
		"malformed plugin token": pBearer(pgnTok[:len(pgnTok)-1]),
	}
	for _, door := range pluginDoorRoutes {
		for name, c := range foreign {
			f.reset()
			rec := pServe(h, door.verb(), door.path, door.body, c)
			if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "this route takes a plugin token") {
				t.Errorf("%s %s: %d %q; want 401 with the plugin-token refusal", door.path, name, rec.Code, rec.Body.String())
			}
			if got := f.snapshot(); len(got) != 0 {
				t.Errorf("%s %s reached the plugin store: %v", door.path, name, got)
			}
		}
	}
	f.reset()
	rec := pServe(h, "POST", "/plugin/v1/messages", pgnMsg, pBearer(pgnTok))
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"status":"queued"`) {
		t.Fatalf("CONTROL: the plugin's own token: %d %q; want 202 queued", rec.Code, rec.Body.String())
	}
	got := f.snapshot()
	if len(got) != 2 || got[0] != "Authenticate as system" || got[1] != "Submit as plugin" {
		t.Fatalf("CONTROL: the plugin's own token made store calls %v; want [Authenticate as system, Submit as plugin]", got)
	}
	// CONTROL on the other routes: the plugin's own token gets past the door. A
	// route that reaches no plugin-store method (reaches "") must still have been
	// authenticated, and answer its own code: the task route answers 503 here
	// because this server wires no task store.
	for _, door := range pluginDoorRoutes[1:] {
		f.reset()
		rec := pServe(h, door.verb(), door.path, door.body, pBearer(pgnTok))
		if door.reaches == "" {
			if got := f.snapshot(); rec.Code != door.ownCode || len(got) != 1 || got[0] != "Authenticate as system" {
				t.Errorf("CONTROL %s: %d, store calls %v; want %d after only the token lookup", door.path, rec.Code, got, door.ownCode)
			}
			continue
		}
		if got := f.snapshot(); rec.Code != door.ownCode || len(got) < 2 || got[0] != "Authenticate as system" || got[len(got)-1] != door.reaches+" as plugin" {
			t.Errorf("CONTROL %s: %d, store calls %v; want %d reaching %s as the plugin", door.path, rec.Code, got, door.ownCode, door.reaches)
		}
	}
}

// pluginDoorRoutes is every /plugin/v1/* route with a body, the store method the
// plugin's own token reaches, and what the countingPlugins fake makes it answer.
var pluginDoorRoutes = []pluginDoorRoute{
	{"/plugin/v1/messages", pgnMsg, "Submit", http.StatusAccepted, ""},
	{"/plugin/v1/drafts/claim", `{"wait_seconds":0}`, "ClaimDraft", http.StatusNoContent, ""},
	{"/plugin/v1/drafts/5/result", `{"ok":true}`, "FinishDraft", http.StatusNotFound, ""},
	{"/plugin/v1/drafts/5/renew", "", "RenewDraft", http.StatusNotFound, ""},
	// An officer's read-backs (plugin_readbacks.go).
	{"/plugin/v1/readbacks/claim", `{"limit":1}`, "ClaimReadbacks", http.StatusOK, ""},
	{"/plugin/v1/readbacks/5/answer", `{"status":"unknown","detail":"x"}`, "AnswerReadback", http.StatusNotFound, ""},
	// Post-metric reads (plugin_post_metrics.go): the messages-only token is
	// refused by the door (403, post_metrics), after only the token lookup.
	{"/plugin/v1/post-metrics/claim", `{"limit":1}`, "", http.StatusForbidden, ""},
	{"/plugin/v1/post-metrics/5/answer", `{"status":"unavailable","detail":"x"}`, "", http.StatusForbidden, ""},
	{"/plugin/v1/tasks", `{"key":"tracker:abc","comment":"x"}`, "", http.StatusServiceUnavailable, ""},
	{"/plugin/v1/messages/5/owner-answered", `{}`, "", http.StatusNotFound, ""},
	// Plugin task references (plugin_task_refs.go). They reach the task store,
	// which this fixture does not wire: a 503 is still past the door.
	{"/plugin/v1/tasks?namespace=tracker&live=true", "", "", http.StatusServiceUnavailable, http.MethodGet},
	{"/plugin/v1/task-writes/claim", `{"wait_s":0}`, "", http.StatusServiceUnavailable, ""},
	{"/plugin/v1/task-writes/5/result", `{"ok":true}`, "", http.StatusServiceUnavailable, ""},
	// Who the token is (plugin_capabilities_test.go): it reaches no store
	// method past the token lookup.
	{"/plugin/v1/self", "", "", http.StatusOK, http.MethodGet},
	// A hand-off redeem (plugin_handoffs.go) needs viewer: this fixture's
	// messages token is refused at the capability check.
	{"/plugin/v1/handoffs/redeem", `{"code":"x"}`, "", http.StatusForbidden, ""},
	// The share check (session_preview.go) needs viewer too.
	{"/plugin/v1/shares/check", `{"shares":[]}`, "", http.StatusForbidden, ""},
	// The preview chat's tokens and closes (preview_chat.go) need viewer too.
	{"/plugin/v1/preview-chat/tokens", `{"preview":"x"}`, "", http.StatusForbidden, ""},
	{"/plugin/v1/preview-chat/close", `{"preview":"x"}`, "", http.StatusForbidden, ""},
	// The pre-approval check (plugin_drafts.go) needs draft_checks: this
	// fixture's messages token is refused at the capability check.
	{"/plugin/v1/drafts/checks", "", "", http.StatusForbidden, http.MethodGet},
	{"/plugin/v1/drafts/5/check", `{"sendable":true}`, "", http.StatusForbidden, ""},
	{"/plugin/v1/drafts/5/media?ref=a/b", "x", "", http.StatusForbidden, ""},
	// A content entry's bound media (content_sets.go), read by the set's
	// plugin, need draft_checks too.
	{"/plugin/v1/content-entries/{id}/media/{n}", "", "", http.StatusForbidden, http.MethodGet},
	// A task's file as an officer draft's medium (officer_task_media.go):
	// draft_checks too.
	{"/plugin/v1/drafts/{id}/task-media/{task}/{attachment}", "", "", http.StatusForbidden, http.MethodGet},
	// A plugin's chief instructions (plugin_chief_instructions.go) need
	// chief_extension: this fixture's messages token is refused at the
	// capability check.
	{"/plugin/v1/chief/instructions", `{"markdown":"x"}`, "", http.StatusForbidden, http.MethodPut},
	// The knock notification (plugin_notify.go) needs app: this fixture's
	// messages token is refused at the capability check. The withdrawal's
	// path is the pattern itself ({ref} is one segment).
	{"/plugin/v1/notify", `{"kind":"knock","ref":"m-5","count":1}`, "", http.StatusForbidden, ""},
	{"/plugin/v1/notify/{ref}", "", "", http.StatusForbidden, http.MethodDelete},
}

// pluginDoorRoute is one pluginDoorRoutes entry; method "" is POST.
type pluginDoorRoute struct {
	path, body, reaches string
	ownCode             int
	method              string
}

func (d pluginDoorRoute) verb() string {
	if d.method == "" {
		return http.MethodPost
	}
	return d.method
}

// TestPluginDoorRoutesListsEveryPluginRoute: pluginDoorRoutes is a hand list that
// the refusal test above walks, so a plugin route missing from it is a route
// whose credential refusal nobody checks. Pin it against routeVias, both ways.
func TestPluginDoorRoutesListsEveryPluginRoute(t *testing.T) {
	listed := map[string]bool{}
	for _, d := range pluginDoorRoutes {
		path, _, _ := strings.Cut(d.path, "?")
		listed[d.verb()+" "+strings.Replace(path, "/5/", "/{id}/", 1)] = true
	}
	want := map[string]bool{}
	for _, pattern := range routeVias[authz.ViaPlugin] {
		want[pattern] = true
		if !listed[pattern] {
			t.Errorf("plugin route %s is not in pluginDoorRoutes, so its credential refusal is untested", pattern)
		}
	}
	for pattern := range listed {
		if !want[pattern] {
			t.Errorf("pluginDoorRoutes lists %s, which routeVias does not classify as a plugin route", pattern)
		}
	}
	if len(want) < 4 {
		t.Fatalf("CONTROL: routeVias[ViaPlugin] has %d routes; want at least the 4 this file knows", len(want))
	}
}

// TestAPluginTokenIsRefusedOnEveryOtherRoute: a plugin token opens nothing but
// the plugin door. (1) Every classified route, driven with ONLY a valid plugin
// token, hands no principal to its handler. (2) admit's own refusal — the one
// reachable when ANOTHER credential would admit the request — is driven on every
// session route: a real session cookie plus a plugin token is refused 401 with
// PluginTokenElsewhere, and no principal reaches the handler.
func TestAPluginTokenIsRefusedOnEveryOtherRoute(t *testing.T) {
	s, h, seen := newPrincipalTestServer(t)
	for via, routes := range routeVias {
		// The plugin door is both a personal plugin's and a server app's.
		if authz.IsPluginVia(via) {
			continue
		}
		for _, pattern := range routes {
			method, path := concretePath(pattern)
			*seen = nil
			req := httptest.NewRequest(method, path, nil)
			req.Header.Set("Authorization", "Bearer "+pPluginToken)
			if aborted, code := serve(t, h, req); aborted || len(*seen) != 0 {
				t.Errorf("%s with only a plugin token reached its handler as %v (status %d)", pattern, *seen, code)
			}
		}
	}
	reached := 0
	for _, pattern := range routeVias[authz.ViaSession] {
		method, path := concretePath(pattern)
		*seen = nil
		req := httptest.NewRequest(method, path, nil)
		credential(s, req, authz.ViaSession)
		req.Header.Set("Authorization", "Bearer "+pPluginToken)
		rec := httptest.NewRecorder()
		aborted := false
		func() {
			defer func() { aborted = recover() == errProbeAbort }() //nolint:errorlint
			h.ServeHTTP(rec, req)
		}()
		if aborted || len(*seen) != 0 {
			t.Errorf("%s: a session carrying a plugin token reached its handler as %v", pattern, *seen)
			continue
		}
		if rec.Code == http.StatusUnauthorized && strings.Contains(rec.Body.String(), "opens /plugin/v1/* only") {
			reached++
		}
	}
	// Every session route admits the cookie, so admit's refusal must be what
	// answered on each one; the plugin page routes are session routes too.
	if want := len(routeVias[authz.ViaSession]); reached != want {
		t.Fatalf("admit's plugin-token refusal answered on %d of %d session routes", reached, want)
	}
}

// TestPluginsOffIsNotFound: with no plugin store (MUSTER_PLUGINS unset) every
// plugin route answers 404 — whatever the credential, before any is examined —
// and the page is not drawn.
func TestPluginsOffIsNotFound(t *testing.T) {
	s, h, _ := newPluginsDoorServer(t, nil)
	session := func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookieFor(s))
		r.Header.Set("Origin", "http://"+r.Host)
	}
	for _, rt := range []struct{ method, path, body string }{
		{"GET", "/plugins", ""}, {"POST", "/plugins", "name=example-inbox&label=x&data_scope=x"},
		{"POST", "/plugins/1/revoke", ""}, {"POST", "/plugin/v1/messages", pgnMsg},
		{"POST", "/plugins/drafts/1/approve", ""},
		{"POST", "/plugins/drafts/1/reject", ""},
		{"POST", "/plugins/messages/1/retry", ""}, {"POST", "/api/plugins/messages/1/retry", ""},
		{"POST", "/plugin/v1/drafts/claim", `{"wait_seconds":0}`}, {"POST", "/plugin/v1/drafts/1/result", `{"ok":true}`},
		{"POST", "/plugin/v1/tasks", `{"key":"tracker:abc","comment":"x"}`},
		{"GET", "/plugin/v1/self", ""},
	} {
		for name, c := range map[string]pluginCred{"plugin token": pBearer(pgnTok), "session": session,
			"hook token": pBearer(tokTestHook), "none": func(*http.Request) {}} {
			if rec := pServe(h, rt.method, rt.path, rt.body, c); rec.Code != http.StatusNotFound ||
				strings.Contains(rec.Body.String(), "plugins-page") {
				t.Errorf("plugins OFF: %s %s with %s: %d; want 404", rt.method, rt.path, name, rec.Code)
			}
		}
	}
	// CONTROL: the same server with a store wired answers the page.
	onS, on, _ := newPluginsDoorServer(t, &countingPlugins{})
	if rec := pServe(on, "GET", "/plugins", "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(onS)) }); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `data-testid="plugins-page"`) {
		t.Fatalf("CONTROL: plugins ON, GET /plugins with a session: %d; want the page", rec.Code)
	}
}

// validatingPlugins is countingPlugins whose Submit applies the real per-field
// caps (MessageIn.Validate) and keeps the decoded body.
type validatingPlugins struct {
	countingPlugins
	body string
	refs int
}

func (v *validatingPlugins) Submit(ctx context.Context, id int64, in plugins.MessageIn) (plugins.Message, bool, error) {
	if err := in.Validate(); err != nil {
		return plugins.Message{}, false, err
	}
	v.body, v.refs = in.Body, len(in.Messages)
	return v.countingPlugins.Submit(ctx, id, in)
}

// TestAValidMessageIsReadWhateverItsJSONEscaping (audit round 1): the route's
// READ cap must admit every message the per-field caps admit, however the plugin
// spelled it. JSON escapes a control character as six bytes, and encoding/json
// escapes `<` the same way, so a valid 16 KiB body arrives as up to 96 KiB; a
// 4-byte rune may arrive as a 12-byte surrogate pair. The decoded caps still
// refuse a body one byte over 16 KiB.
func TestAValidMessageIsReadWhateverItsJSONEscaping(t *testing.T) {
	// The read cap is the route's DoS bound, so its VALUE is pinned as a literal:
	// the "over the read cap" row pads by the constant and so follows any value.
	if plugins.MaxRequestBytes != 156880 {
		t.Fatalf("MaxRequestBytes = %d; want 156880 (6×16384 + 12×200 + 12×200 + 12×200 + 6×200 + 1024 + messages' 48×1024)", plugins.MaxRequestBytes)
	}
	store := &validatingPlugins{}
	_, h, _ := newPluginsDoorServer(t, store)
	marshal := func(in map[string]string) string {
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	// Every field at its cap, every character at its widest spelling.
	// Escapes are built at run time so no tool between here and the file can decode them.
	esc := func(hex string) string { return string(rune(92)) + "u" + hex }
	surrogates := strings.Repeat(esc("d83d")+esc("de00"), plugins.MaxSenderRunes) // U+1F600 as a surrogate pair, 200 runes
	worst := `{"external_id":"` + strings.Repeat(esc("0041"), plugins.MaxExternalIDLen) +
		`","sender":"` + surrogates + `","sender_name":"` + surrogates + `","subject":"` + surrogates +
		`","body":"` + strings.Repeat(esc("0001"), plugins.MaxBodyBytes) + `","received_at":"2000-01-02T03:04:05Z"}`
	// The same with the longest list of messages that is read, 200 entries padded to the byte,
	// and with one a byte longer: that list is dropped, never the message.
	withList := func(size int) string {
		entries := make([]string, plugins.MaxMessageRefs)
		for i := range entries {
			entries[i] = `{"external_id":"m-` + strconv.Itoa(i) + `","own":false,"reply_to":"m-0","reply_to_code":null,"agent_code":"00000000000000a1","via_code":null}`
		}
		list := "[" + strings.Join(entries, ",")
		list += strings.Repeat(" ", size-len(list)-1) + "]"
		return strings.TrimSuffix(worst, "}") + `,"messages":` + list + "}"
	}
	for _, c := range []struct {
		name       string
		size, refs int
	}{{"the longest list", 49152, 200}, {"one a byte longer", 49153, 0}} {
		store.body, store.refs = "", -1
		body := withList(c.size)
		if rec := pServe(h, "POST", "/plugin/v1/messages", body, pBearer(pgnTok)); rec.Code != http.StatusAccepted || len(store.body) != plugins.MaxBodyBytes || store.refs != c.refs {
			t.Errorf("%s (%d bytes on the wire): %d %s, %d bytes and %d entries; want the whole message and %d", c.name, len(body), rec.Code, rec.Body.String(), len(store.body), store.refs, c.refs)
		}
	}
	for _, c := range []struct {
		name, body string
		want       int
		wantLen    int
	}{
		{"16 KiB of control characters", marshal(map[string]string{"external_id": "c-1", "body": strings.Repeat("\x01", plugins.MaxBodyBytes)}), http.StatusAccepted, plugins.MaxBodyBytes},
		{"16 KiB of <", marshal(map[string]string{"external_id": "c-2", "body": strings.Repeat("<", plugins.MaxBodyBytes)}), http.StatusAccepted, plugins.MaxBodyBytes},
		{"every field at its widest", worst, http.StatusAccepted, plugins.MaxBodyBytes},
		{"one byte over the body cap", marshal(map[string]string{"external_id": "c-3", "body": strings.Repeat("a", plugins.MaxBodyBytes+1)}), http.StatusBadRequest, 0},
		// A VALID message (accepted if read in full) padded with insignificant
		// whitespace between tokens past the read cap: only the cap can refuse it.
		{"over the read cap", `{"external_id":"c-4",` + strings.Repeat(" ", plugins.MaxRequestBytes) + `"body":"x"}`, http.StatusBadRequest, 0},
	} {
		store.body = ""
		rec := pServe(h, "POST", "/plugin/v1/messages", c.body, pBearer(pgnTok))
		if c.name == "over the read cap" && !strings.Contains(rec.Body.String(), "the body is {") {
			t.Errorf("%s: %d %s; want the read refusal, not a per-field one", c.name, rec.Code, rec.Body.String())
		}
		if rec.Code != c.want || len(store.body) != c.wantLen {
			t.Errorf("%s (%d bytes on the wire): %d %s, stored %d bytes; want %d, %d bytes",
				c.name, len(c.body), rec.Code, rec.Body.String(), len(store.body), c.want, c.wantLen)
		}
	}
	if len(worst) > plugins.MaxRequestBytes {
		t.Fatalf("the worst-case fixture is %d bytes, over the %d read cap it is meant to fit", len(worst), plugins.MaxRequestBytes)
	}
}

// resultPlugins is countingPlugins whose FinishDraft applies the real result
// caps (DraftResult.Validate) and keeps the decoded detail.
type resultPlugins struct {
	countingPlugins
	detail string
}

func (v *resultPlugins) FinishDraft(_ context.Context, _, id int64, r plugins.DraftResult) (plugins.Draft, bool, error) {
	if err := r.Validate(); err != nil {
		return plugins.Draft{}, false, err
	}
	v.detail = r.Detail
	return plugins.Draft{ID: id, Status: plugins.DraftSent}, true, nil
}

// TestAValidDraftResultIsReadWhateverItsJSONEscaping (audit round 1): the result
// route's READ cap must admit every result the decoded caps admit. A detail of
// 4,096 '<' is valid, and encoding/json sends it as 24,576 bytes; the old cap
// (3x the detail cap) refused it. external_ref is capped in runes, and a 4-byte
// rune may arrive as a 12-byte surrogate pair. The decoded caps still refuse a
// detail one byte over.
func TestAValidDraftResultIsReadWhateverItsJSONEscaping(t *testing.T) {
	// The read cap is the route's DoS bound, so its VALUE is pinned as a literal:
	// the "over the read cap" row pads by the constant and so follows any value.
	if plugins.MaxResultRequestBytes != 28000 {
		t.Fatalf("MaxResultRequestBytes = %d; want 28000 (6×4096 + 12×200 + 1024)", plugins.MaxResultRequestBytes)
	}
	store := &resultPlugins{}
	_, h, _ := newPluginsDoorServer(t, store)
	marshal := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	// Built at run time so no tool between here and the file can decode them.
	esc := func(hex string) string { return string(rune(92)) + "u" + hex }
	worst := `{"ok":true,"external_ref":"` + strings.Repeat(esc("d83d")+esc("de00"), plugins.MaxExternalRefRunes) +
		`","detail":"` + strings.Repeat(esc("0001"), plugins.MaxDetailBytes) + `"}`
	for _, c := range []struct {
		name, body string
		want, n    int
	}{
		{"4,096 '<' via encoding/json", marshal(map[string]any{"ok": true, "detail": strings.Repeat("<", plugins.MaxDetailBytes)}), http.StatusOK, plugins.MaxDetailBytes},
		{"every field at its widest", worst, http.StatusOK, plugins.MaxDetailBytes},
		{"one byte over the detail cap", marshal(map[string]any{"ok": true, "detail": strings.Repeat("a", plugins.MaxDetailBytes+1)}), http.StatusBadRequest, 0},
		// A VALID result (accepted if read in full) padded with insignificant
		// whitespace between tokens past the read cap: only the cap can refuse it.
		{"over the read cap", `{"ok":true,` + strings.Repeat(" ", plugins.MaxResultRequestBytes) + `"detail":"x"}`, http.StatusBadRequest, 0},
	} {
		store.detail = ""
		rec := pServe(h, "POST", "/plugin/v1/drafts/5/result", c.body, pBearer(pgnTok))
		if c.name == "over the read cap" && !strings.Contains(rec.Body.String(), "the body is {") {
			t.Errorf("%s: %d %s; want the read refusal, not a per-field one", c.name, rec.Code, rec.Body.String())
		}
		if rec.Code != c.want || len(store.detail) != c.n {
			t.Errorf("%s (%d bytes on the wire): %d %s, kept %d bytes; want %d, %d bytes",
				c.name, len(c.body), rec.Code, rec.Body.String(), len(store.detail), c.want, c.n)
		}
	}
	if len(worst) > plugins.MaxResultRequestBytes {
		t.Fatalf("the worst-case fixture is %d bytes, over the %d read cap it is meant to fit", len(worst), plugins.MaxResultRequestBytes)
	}
}

// VisibleServerApps: this fake has no server apps (every page's app tabs read
// it since core PR 1h.2).
func (*countingPlugins) VisibleServerApps(context.Context) ([]plugins.Plugin, error) { return nil, nil }

// List is what a nav page's global switcher bar reads (navFeatures):
// none, so the bar's build reaches no other method of the embedded nil Store.
func (pluginsTestAgents) List(context.Context) ([]agents.Agent, error) { return nil, nil }
