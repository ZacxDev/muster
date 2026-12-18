package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// pluginRouteCapabilities is THE LEDGER of what each /plugin/v1/* route needs
// (plugins.capabilities, migrations 0102, 0112, 0141, 0167, 0168): "messages", "viewer", "draft_checks",
// "chief_extension", "messages or tasks" (POST /plugin/v1/tasks, decision 11), "viewer or app" (the
// hand-off redeem, meetings PR 1b), "app" (the knock notification, meetings PR 1e), or "any" for a route every
// live plugin token opens. It is written out here by hand, not read from the
// registration, so a route moving between capabilities is a diff a person reads.
var pluginRouteCapabilities = map[string]string{
	"GET /plugin/v1/self":                          "any",
	"POST /plugin/v1/messages":                     "messages",
	"POST /plugin/v1/drafts/claim":                 "messages",
	"POST /plugin/v1/drafts/{id}/result":           "messages",
	"POST /plugin/v1/drafts/{id}/renew":            "messages",
	"POST /plugin/v1/readbacks/claim":              "messages",
	"POST /plugin/v1/readbacks/{id}/answer":        "messages",
	"POST /plugin/v1/post-metrics/claim":           "post_metrics",
	"POST /plugin/v1/post-metrics/{id}/answer":     "post_metrics",
	"POST /plugin/v1/tasks":                        "messages or tasks",
	"GET /plugin/v1/tasks":                         "messages",
	"POST /plugin/v1/task-writes/claim":            "messages",
	"POST /plugin/v1/task-writes/{id}/result":      "messages",
	"POST /plugin/v1/messages/{id}/owner-answered": "messages",
	"POST /plugin/v1/handoffs/redeem":              "viewer or app",
	// A preview gateway's pull of the session shares it admitted (session_preview.go).
	"POST /plugin/v1/shares/check": "viewer",
	// A preview gateway's chat tokens and closes (preview_chat.go).
	"POST /plugin/v1/preview-chat/tokens": "viewer",
	"POST /plugin/v1/preview-chat/close":  "viewer",
	// The knock notification and its withdrawal (plugin_notify.go, meetings PR 1e).
	"POST /plugin/v1/notify":         "app",
	"DELETE /plugin/v1/notify/{ref}": "app",
	// Which of a server app's subjects are live (plugin_server.go, core PR
	// 1h): a server app's token alone; every personal token is 403.
	"POST /plugin/v1/owners/check":                              "server app",
	"GET /plugin/v1/drafts/checks":                              "draft_checks",
	"POST /plugin/v1/drafts/{id}/check":                         "draft_checks",
	"POST /plugin/v1/drafts/{id}/media":                         "draft_checks",
	"GET /plugin/v1/content-entries/{id}/media/{n}":             "draft_checks",
	"GET /plugin/v1/drafts/{id}/task-media/{task}/{attachment}": "draft_checks",
	"PUT /plugin/v1/chief/instructions":                         "chief_extension",
	// Pairing (plugin_pairing.go): NO plugin token at all — the request
	// carries none, the poll carries its poll secret.
	"POST /plugin/v1/pair":             "none",
	"GET /plugin/v1/pair/{request_id}": "none",
}

// goldenPluginRoutes is every /plugin/v1/* route in the checked-in route golden.
func goldenPluginRoutes(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "routes.golden"))
	if err != nil {
		t.Fatalf("reading the route golden: %v", err)
	}
	var out []string
	for _, l := range strings.Split(string(raw), "\n") {
		l = strings.TrimSpace(l)
		if _, path, ok := strings.Cut(l, " "); ok && strings.HasPrefix(path, pluginAPIPrefix+"/") {
			out = append(out, l)
		}
	}
	sort.Strings(out)
	return out
}

// capabilityRefused serves one request and reports whether it was refused for
// a missing capability (403 naming it). A handler that panics on this fixture's
// unwired stores got past the door, so a panic counts as not refused.
func capabilityRefused(h http.Handler, method, path, tok string) (refused bool, code int) {
	r := httptest.NewRequest(method, path, strings.NewReader(`{}`))
	r.Host = "muster.test"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	func() {
		defer func() {
			if recover() != nil {
				rec.Code = -1
			}
		}()
		h.ServeHTTP(rec, r)
	}()
	return rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), `capability this route needs`), rec.Code
}

// TestEveryPluginRouteNamesOneCapability: the plugin routes in the route golden
// are exactly the ledger's (red when a route is added or dropped without it),
// and each one, DRIVEN, refuses a live token that lacks the ledger's capability
// and admits one that has it — so the ledger is checked against what the door
// does, not against a list the registration keeps.
func TestEveryPluginRouteNamesOneCapability(t *testing.T) {
	golden := goldenPluginRoutes(t)
	if len(golden) < 8 {
		t.Fatalf("positive control: the golden lists %d plugin routes; want every one (at least 8)", len(golden))
	}
	var ledger []string
	for k := range pluginRouteCapabilities {
		ledger = append(ledger, k)
	}
	sort.Strings(ledger)
	if strings.Join(golden, "\n") != strings.Join(ledger, "\n") {
		t.Fatalf("the plugin routes and the capability ledger disagree:\n golden: %v\n ledger: %v", golden, ledger)
	}

	_, h, _ := newPluginsDoorServer(t, &countingPlugins{})
	for _, route := range golden {
		method, pattern, _ := strings.Cut(route, " ")
		path := strings.NewReplacer("{id}", "5", "{ref}", "m-5").Replace(pattern)
		viewerRefused, viewerCode := capabilityRefused(h, method, path, pgnViewerTok)
		messagesRefused, messagesCode := capabilityRefused(h, method, path, pgnTok)
		tasksRefused, tasksCode := capabilityRefused(h, method, path, pgnTasksTok)
		appRefused, appCode := capabilityRefused(h, method, path, pgnAppTok)
		switch want := pluginRouteCapabilities[route]; want {
		case "any", "none", "viewer or app", "app":
			if appRefused {
				t.Errorf("%s with an app-only token: refused (%d); want it past the capability check", route, appCode)
			}
		default:
			if !appRefused {
				t.Errorf("%s with an app-only token: %d; want 403, the route needs %s", route, appCode, want)
			}
		}
		switch want := pluginRouteCapabilities[route]; want {
		case "any", "none", "messages or tasks":
			if tasksRefused {
				t.Errorf("%s with a tasks-only token: refused (%d); want it past the capability check", route, tasksCode)
			}
		default:
			if !tasksRefused {
				t.Errorf("%s with a tasks-only token: %d; want 403, the route needs %s", route, tasksCode, want)
			}
		}
		switch want := pluginRouteCapabilities[route]; want {
		case "messages or tasks":
			if !viewerRefused {
				t.Errorf("%s with a viewer-only token: %d; want 403, the route needs messages or tasks", route, viewerCode)
			}
			if messagesRefused {
				t.Errorf("CONTROL %s with a messages token: refused (%d); want it past the capability check (messages still files tasks)", route, messagesCode)
			}
		case "messages":
			if !viewerRefused {
				t.Errorf("%s with a viewer-only token: %d; want 403, the route needs messages", route, viewerCode)
			}
			if messagesRefused {
				t.Errorf("CONTROL %s with a messages token: refused (%d); want it past the capability check", route, messagesCode)
			}
		case "app":
			if !messagesRefused || !viewerRefused {
				t.Errorf("%s: messages-only %d, viewer-only %d; want both 403, the route needs app", route, messagesCode, viewerCode)
			}
		case "viewer", "viewer or app":
			if !messagesRefused {
				t.Errorf("%s with a messages-only token: %d; want 403, the route needs viewer", route, messagesCode)
			}
			if viewerRefused {
				t.Errorf("CONTROL %s with a viewer token: refused (%d); want it past the capability check", route, viewerCode)
			}
		case "any", "none":
			if viewerRefused || messagesRefused {
				t.Errorf("%s: viewer-only %d, messages %d; want both past the capability check", route, viewerCode, messagesCode)
			}
		case "draft_checks":
			if !messagesRefused || !viewerRefused {
				t.Errorf("%s: messages-only %d, viewer-only %d; want both 403, the route needs draft_checks", route, messagesCode, viewerCode)
			}
			if refused, code := capabilityRefused(h, method, path, pgnChecksTok); refused {
				t.Errorf("CONTROL %s with a draft_checks token: refused (%d); want it past the capability check", route, code)
			}
		case "post_metrics":
			if !messagesRefused || !viewerRefused {
				t.Errorf("%s: messages-only %d, viewer-only %d; want both 403, the route needs post_metrics", route, messagesCode, viewerCode)
			}
			if refused, code := capabilityRefused(h, method, path, pgnMetricsTok); refused {
				t.Errorf("CONTROL %s with a post_metrics token: refused (%d); want it past the capability check", route, code)
			}
		case "server app":
			if !messagesRefused || !viewerRefused || !appRefused {
				t.Errorf("%s: messages-only %d, viewer-only %d, app-only %d; want each 403, the route is a server app's", route, messagesCode, viewerCode, appCode)
			}
		case "chief_extension":
			if !messagesRefused || !viewerRefused {
				t.Errorf("%s: messages-only %d, viewer-only %d; want both 403, the route needs chief_extension", route, messagesCode, viewerCode)
			}
			if refused, code := capabilityRefused(h, method, path, pgnChecksTok); !refused {
				t.Errorf("%s with a draft_checks token: %d; want 403, the route needs chief_extension", route, code)
			}
			if refused, code := capabilityRefused(h, method, path, pgnExtTok); refused {
				t.Errorf("CONTROL %s with a chief_extension token: refused (%d); want it past the capability check", route, code)
			}
		default:
			t.Fatalf("ledger %s: unknown capability %q", route, want)
		}
	}
}

// TestAViewerOnlyTokenIsRefusedOnTheMessagesRoutes: a live token without
// `messages` cannot post to the chief. POST /plugin/v1/messages answers 403
// naming the capability, and the store sees only the token lookup — Submit is
// never reached. The control is the messages token reaching Submit.
func TestAViewerOnlyTokenIsRefusedOnTheMessagesRoutes(t *testing.T) {
	f := &countingPlugins{}
	_, h, _ := newPluginsDoorServer(t, f)
	rec := pServe(h, "POST", "/plugin/v1/messages", pgnMsg, pBearer(pgnViewerTok))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `does not have the \"messages\" capability`) {
		t.Fatalf("viewer-only token on POST /plugin/v1/messages: %d %q; want 403 naming messages", rec.Code, rec.Body.String())
	}
	if got := f.snapshot(); len(got) != 1 || got[0] != "Authenticate as system" {
		t.Fatalf("viewer-only token made store calls %v; want only the token lookup", got)
	}
	f.reset()
	if rec := pServe(h, "POST", "/plugin/v1/messages", pgnMsg, pBearer(pgnTok)); rec.Code != http.StatusAccepted {
		t.Fatalf("CONTROL: the messages token: %d %q; want 202", rec.Code, rec.Body.String())
	}
	if got := f.snapshot(); len(got) != 2 || got[1] != "Submit as plugin" {
		t.Fatalf("CONTROL: the messages token made store calls %v; want it to reach Submit", got)
	}
}

// TestPluginSelfNamesTheTokensPluginAndOwner: GET /plugin/v1/self answers the
// presented token's own plugin, owner and capabilities — each token its own —
// and refuses what the plugin door refuses (no credential, another kind of
// token, an unknown one) with the door's 401.
func TestPluginSelfNamesTheTokensPluginAndOwner(t *testing.T) {
	_, h, personal := newPluginsDoorServer(t, &countingPlugins{})
	for tok, want := range map[string]string{
		pgnTok:       `{"plugin_id":3,"plugin_name":"example-inbox","owner_id":1,"owner_login":"owner@example.invalid","owner_kind":"person","capabilities":["messages"],"deliver_to":null}`,
		pgnViewerTok: `{"plugin_id":4,"plugin_name":"example-viewer","owner_id":1,"owner_login":"owner@example.invalid","owner_kind":"person","capabilities":["viewer"],"deliver_to":null}`,
	} {
		rec := pServe(h, "GET", "/plugin/v1/self", "", pBearer(tok))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /plugin/v1/self (%s…): %d %q; want 200", tok[:6], rec.Code, rec.Body.String())
		}
		var got, exp any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("GET /plugin/v1/self: %v in %q", err, rec.Body.String())
		}
		_ = json.Unmarshal([]byte(want), &exp)
		gb, _ := json.Marshal(got)
		eb, _ := json.Marshal(exp)
		if string(gb) != string(eb) {
			t.Errorf("GET /plugin/v1/self (%s…):\n got %s\nwant %s", tok[:6], gb, eb)
		}
	}
	for name, c := range map[string]pluginCred{
		"no credential":  func(*http.Request) {},
		"personal token": pBearer(personal),
		"unknown plugin": pBearer("mpl_" + strings.Repeat("Z", len(pgnTok)-4)),
	} {
		if rec := pServe(h, "GET", "/plugin/v1/self", "", c); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET /plugin/v1/self with %s: %d; want 401", name, rec.Code)
		}
	}
}

// TestATasksTokenIsRefusedOnEveryOtherPluginRoute (docs/design/meetings.md
// decision 11): every /plugin/v1/* route the REAL registration records (the
// mux, not the golden nor a hand list) is classified in the ledger — a new
// plugin route nobody classified turns it red — and a tasks-only token,
// DRIVEN at each one, is past the capability check on POST /plugin/v1/tasks,
// GET /plugin/v1/self and the token-less pairing routes alone, and 403 naming
// the capability on every other. The controls: the same driver sees the tasks
// token admitted (the tasks route), and sees the messages token admitted on
// POST /plugin/v1/messages, so a 403 is the door's answer and not the driver's.
func TestATasksTokenIsRefusedOnEveryOtherPluginRoute(t *testing.T) {
	var recorded []string
	for _, p := range recordRoutes(t) {
		if _, path, ok := strings.Cut(p, " "); (ok && strings.HasPrefix(path, pluginAPIPrefix+"/")) || strings.HasPrefix(p, pluginAPIPrefix+"/") {
			recorded = append(recorded, p)
		}
	}
	if len(recorded) < 8 {
		t.Fatalf("positive control: the mux records %d plugin routes; want every one (at least 8)", len(recorded))
	}
	_, h, _ := newPluginsDoorServer(t, &countingPlugins{})
	admitted, refused := 0, 0
	for _, route := range recorded {
		want, ok := pluginRouteCapabilities[route]
		if !ok {
			t.Errorf("%s is a plugin route the capability ledger does not classify: say which capability opens it, and whether a tasks token may", route)
			continue
		}
		method, pattern, _ := strings.Cut(route, " ")
		path := strings.NewReplacer("{id}", "5", "{ref}", "m-5", "{request_id}", "AAAAAAAAAAAAAAAAAAAAAA").Replace(pattern)
		isRefused, code := capabilityRefused(h, method, path, pgnTasksTok)
		switch route {
		case "POST /plugin/v1/tasks", "GET /plugin/v1/self", "POST /plugin/v1/pair", "GET /plugin/v1/pair/{request_id}":
			if isRefused {
				t.Errorf("%s (%s) with a tasks-only token: refused (%d); want it past the capability check", route, want, code)
			}
			admitted++
		default:
			if !isRefused {
				t.Errorf("%s (%s) with a tasks-only token: %d; want 403, a tasks token opens POST /plugin/v1/tasks only", route, want, code)
			}
			refused++
		}
	}
	if isRefused, code := capabilityRefused(h, "POST", "/plugin/v1/tasks", pgnTasksTok); isRefused {
		t.Errorf("CONTROL: the tasks token on its own route: %d", code)
	}
	if isRefused, code := capabilityRefused(h, "POST", "/plugin/v1/messages", pgnTok); isRefused {
		t.Errorf("CONTROL: the messages token on POST /plugin/v1/messages: %d; want past the capability check", code)
	}
	if admitted != 4 || refused < 8 {
		t.Errorf("drove %d admitted and %d refused routes; want exactly 4 admitted and every other refused", admitted, refused)
	}
}
