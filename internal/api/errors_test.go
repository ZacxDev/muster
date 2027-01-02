package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/askattempt"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/errlog"
	"github.com/ZacxDev/muster/internal/llmproxy"
	"github.com/ZacxDev/muster/internal/mirror"
)

// The error log's chokepoints, its browser door and its read side
// (errors.go; internal/errlog; docs/errors.md).

// errorsRig is a server whose error log is a Mem store, written by a running
// recorder, and its httptest server.
func errorsRig(t *testing.T) (*Server, *httptest.Server, *errlog.Recorder, *errlog.Mem) {
	t.Helper()
	rec, mem := errlog.NewRecorder("v-recorder", nil), &errlog.Mem{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go rec.Run(ctx, mem)
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	// The server's build is what every event is stamped with (recordError),
	// ahead of the recorder's own.
	s.buildVersion = "v-test"
	s.UseExtensions(Extensions{Notes: stubNotesStore{}, Agents: mirrorAgents{}, SessionLiveness: stubLiveness{},
		ErrorLog: rec, ErrorStore: mem})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts, rec, mem
}

// errorRows is mem's rows after rec has written what it was handed.
func errorRows(t *testing.T, rec *errlog.Recorder, mem *errlog.Mem) []errlog.Row {
	t.Helper()
	rec.Flush()
	rows, err := mem.Rows(context.Background(), time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// TestAHandlerPanicAndA5xxAreRecorded: through the real middleware chain, a
// handler's panic is one "http.panic" row (its value redacted, its location
// the panicking function); a 502 is one "http.502" row under its ROUTE
// PATTERN, not the path that was asked for; a 503, a 404, a 200 and an
// http.ErrAbortHandler (a client that left) are none.
// Red with recoverMiddleware's or accessLog's chokepoint removed
// (mutation-checked).
func TestAHandlerPanicAndA5xxAreRecorded(t *testing.T) {
	s, _, rec, mem := errorsRig(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /boom/{id}", func(http.ResponseWriter, *http.Request) {
		panic("boom with token=" + "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789")
	})
	mux.HandleFunc("GET /bad/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	mux.HandleFunc("GET /off", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	mux.HandleFunc("GET /fine", func(w http.ResponseWriter, _ *http.Request) {})
	// ReverseProxy's way of ending a request whose client left: not an error.
	mux.HandleFunc("GET /left", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	h := s.withMiddleware(mux)
	for _, p := range []string{"/boom/41", "/boom/42", "/bad/7", "/off", "/fine", "/nothing-here", "/left"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	rows := errorRows(t, rec, mem)
	byKind := map[string]errlog.Row{}
	for _, r := range rows {
		byKind[r.Kind] = r
	}
	if len(rows) != 2 {
		t.Fatalf("%d rows, want 2 (a panic, a 502): %+v", len(rows), rows)
	}
	p := byKind["http.panic"]
	if p.Count != 2 || p.Source != errlog.SourceServer || p.Message != "boom with token=«redacted»" || p.Version != "v-test" ||
		!strings.HasPrefix(p.Location, "internal/api.TestAHandlerPanicAndA5xxAreRecorded") {
		t.Errorf("the panic's row: %+v", p)
	}
	b := byKind["http.502"]
	if b.Count != 1 || b.Location != "GET /bad/{id}" || b.Message != "GET /bad/{id} answered 502 Bad Gateway" {
		t.Errorf("the 502's row: %+v", b)
	}
}

// TestAModelRequests502IsCountedByItsCause: a 502 of the LLM proxy, through
// the real middleware chain, is a kind of its own per cause, still under its
// route; a 502 whose handler gives no cause keeps the plain kind, as rows
// from before the causes do.
func TestAModelRequests502IsCountedByItsCause(t *testing.T) {
	s, _, rec, mem := errorsRig(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
			c.Close()
		}
	}))
	t.Cleanup(up.Close)
	px, err := llmproxy.New(llmproxy.Config{Upstream: up.URL, Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /llm/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		px.ServeMessages(w, r, llmproxy.Caller{Officer: "errors-test", InstanceLabel: "t", Model: "example/m", Key: "k", Unbudgeted: true})
	})
	mux.HandleFunc("GET /bad", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	h := s.withMiddleware(mux)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/llm/v1/messages?beta=true", strings.NewReader(`{"messages":[]}`)))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/bad", nil))
	got := map[string]string{}
	for _, r := range errorRows(t, rec, mem) {
		got[r.Kind+" @ "+r.Location] = r.Message
	}
	want := map[string]string{
		"http.502.upstream_closed @ POST /llm/v1/messages": "POST /llm/v1/messages answered 502 Bad Gateway: upstream_closed",
		"http.502 @ GET /bad":                              "GET /bad answered 502 Bad Gateway",
	}
	if !maps.Equal(got, want) {
		t.Errorf("rows %v, want %v", got, want)
	}
}

// TestErrorStatusIsTheOneRule pins which statuses are errors.
func TestErrorStatusIsTheOneRule(t *testing.T) {
	for status, want := range map[int]bool{200: false, 404: false, 499: false, 500: true, 501: false, 502: true, 503: false, 504: true, 599: true, 600: false} {
		if errorStatus(status) != want {
			t.Errorf("errorStatus(%d) = %v, want %v", status, !want, want)
		}
	}
}

// TestAMirrorReportIsStoredAsAMirrorsError: the hub's hook stores a host's
// report with source mirror, its kind prefixed, the host as its origin and
// the versions the hub filled in.
func TestAMirrorReportIsStoredAsAMirrorsError(t *testing.T) {
	s, _, rec, mem := errorsRig(t)
	s.MirrorHostError(1, "ws", mirror.HostErrorReport{Kind: "tunnel.lost", Message: "read: connection reset", Where: "mirrorhost.(*Client).Run",
		Count: 3, MirrorVersion: "v1.2.3", ClaudeVersion: "2.1.300"})
	rows := errorRows(t, rec, mem)
	if len(rows) != 1 {
		t.Fatalf("%d rows", len(rows))
	}
	r := rows[0]
	if r.Source != errlog.SourceMirror || r.Kind != "mirror.tunnel.lost" || r.Origin != "ws" || r.Count != 3 ||
		r.MirrorVersion != "v1.2.3" || r.ClaudeVersion != "2.1.300" || r.Version != "v-test" {
		t.Errorf("row %+v", r)
	}
}

// TestEveryAskErrorReasonIsAFailure: askErrorReasons is a subset of the
// answer-attempt log's FAILED reasons, and a failed attempt for one of them is
// summarised (its reason's text, never a snapshot), while "touched" — someone
// answering in the terminal — is not.
func TestEveryAskErrorReasonIsAFailure(t *testing.T) {
	for r := range askErrorReasons {
		if askattempt.OutcomeOf(r) != askattempt.OutcomeFailed {
			t.Errorf("%q is not a failed reason (%q)", r, askattempt.OutcomeOf(r))
		}
	}
	if len(askErrorReasons) < 5 {
		t.Fatalf("CONTROL: %d reasons", len(askErrorReasons))
	}
	s, _, rec, mem := errorsRig(t)
	for _, reason := range []string{"unrecognised", "touched", "typed"} {
		s.recordAskFailure(askattempt.Attempt{Runtime: askattempt.RuntimeClaudeCode, Method: askattempt.MethodTyped, Host: "ws",
			Reason: reason, Snapshot: "the pane, never stored here"})
	}
	rows := errorRows(t, rec, mem)
	if len(rows) != 1 || rows[0].Kind != "ask.unrecognised" || rows[0].Message != askattempt.Reasons["unrecognised"].Text ||
		rows[0].Source != errlog.SourceMirror || rows[0].Origin != "ws" {
		t.Errorf("rows %+v", rows)
	}
}

// browserPost posts a page's error report as a signed-in page (or not).
func browserPost(t *testing.T, s *Server, ts *httptest.Server, body string, cookie bool) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+BrowserErrorsPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", ts.URL)
	if cookie {
		req.Header.Set("Cookie", sessionCookieFor(s))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// TestThePageErrorDoorTakesASignedInReportAndIsRateLimited: a signed-in,
// same-origin report is one "browser.error" row whose location is the static
// script's path (its query cut); an inline script is "page"; a signed-out
// post and a malformed one are refused; past browserErrorBurst a minute, 429.
func TestThePageErrorDoorTakesASignedInReportAndIsRateLimited(t *testing.T) {
	s, ts, rec, mem := errorsRig(t)
	ok := `{"kind":"error","message":"TypeError: x is null","script":"https://muster.example.test/static/js/mirror-view.js?v=abc"}`
	if code := browserPost(t, s, ts, ok, true); code != http.StatusNoContent {
		t.Fatalf("POSITIVE CONTROL: a signed-in report answered %d", code)
	}
	_ = browserPost(t, s, ts, `{"kind":"rejection","message":"Error: lost","script":"https://muster.example.test/mirror/view?host=ws"}`, true)
	if code := browserPost(t, s, ts, ok, false); code < 300 {
		t.Errorf("a signed-out report answered %d", code)
	}
	if code := browserPost(t, s, ts, `{"kind":"anything","message":"x"}`, true); code != http.StatusBadRequest {
		t.Errorf("a malformed report answered %d", code)
	}
	rows := errorRows(t, rec, mem)
	locs := map[string]string{}
	for _, r := range rows {
		locs[r.Kind] = r.Location
	}
	if len(rows) != 2 || locs["browser.error"] != "/static/js/mirror-view.js" || locs["browser.rejection"] != "page" {
		t.Errorf("rows %+v", rows)
	}
	limited := false
	for range browserErrorBurst + 2 {
		if browserPost(t, s, ts, ok, true) == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Error("no 429 past the burst")
	}
}

// TestTheErrorLogIsAnAdminsToRead: the JSON list and the page show the
// group to an admin; a member is refused; the export carries no origin.
func TestTheErrorLogIsAnAdminsToRead(t *testing.T) {
	s, _, rec, _ := errorsRig(t)
	s.MirrorHostError(1, "secret-host-name", mirror.HostErrorReport{Kind: "paste.failed", Message: "tmux: exit status 1", MirrorVersion: "v9"})
	rec.Flush()

	get := func(h http.HandlerFunc, path string, role authz.Role) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodGet, path, nil).WithContext(asRole(role)))
		return w
	}
	if w := get(s.handleAPIErrors, apiErrorsPath, authz.RoleMember); w.Code != http.StatusForbidden {
		t.Errorf("a member's list answered %d", w.Code)
	}
	w := get(s.handleAPIErrors, apiErrorsPath+"?since=1d", authz.RoleAdmin)
	var list struct {
		Groups []errorGroupJSON `json:"groups"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Groups) != 1 ||
		list.Groups[0].Kind != "mirror.paste.failed" || len(list.Groups[0].Rows) != 1 || list.Groups[0].Rows[0].Origin != "secret-host-name" {
		t.Fatalf("list %d: %s", w.Code, w.Body.String())
	}
	w = get(s.handleAPIErrorsExport, apiErrorsExportPath, authz.RoleAdmin)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"format":"muster-errors/1"`) ||
		!strings.Contains(w.Body.String(), "mirror.paste.failed") || strings.Contains(w.Body.String(), "secret-host-name") {
		t.Errorf("export %d: %s", w.Code, w.Body.String())
	}
	// The export scrubs what leaves: a URL, a host and a user name in a
	// message stay in the list (this install's own) and are gone from the
	// export.
	s.MirrorHostError(1, "ws", mirror.HostErrorReport{Kind: "tunnel.connect", Message: "dial https://muster.acme.example/mirror/connect: lookup muster.acme.example: no such host, for user jsmith"})
	rec.Flush()
	if w := get(s.handleAPIErrors, apiErrorsPath, authz.RoleAdmin); !strings.Contains(w.Body.String(), "jsmith") {
		t.Errorf("CONTROL: the list lacks the message as stored: %s", w.Body.String())
	}
	w = get(s.handleAPIErrorsExport, apiErrorsExportPath, authz.RoleAdmin)
	for _, never := range []string{"acme", "jsmith", "mirror/connect"} {
		if strings.Contains(w.Body.String(), never) {
			t.Errorf("the export carries %q: %s", never, w.Body.String())
		}
	}
	if !strings.Contains(w.Body.String(), "no such host") {
		t.Errorf("the export lost the error's words: %s", w.Body.String())
	}
	// No LOCAL fingerprint of a message that names something leaves: it is a
	// hash of the unscrubbed text. (One whose message names nothing has the
	// same fingerprint either way, and reveals nothing.)
	var listed struct {
		Groups []errorGroupJSON `json:"groups"`
	}
	_ = json.Unmarshal(get(s.handleAPIErrors, apiErrorsPath, authz.RoleAdmin).Body.Bytes(), &listed)
	named := 0
	for _, g := range listed.Groups {
		if errlog.Scrub(g.Message) == errlog.Normalise(g.Message) {
			continue
		}
		named++
		if strings.Contains(w.Body.String(), g.Fingerprint) {
			t.Errorf("the export carries the local fingerprint %s (%s)", g.Fingerprint, g.Kind)
		}
	}
	if named == 0 {
		t.Error("CONTROL: no listed group names anything")
	}
	page := pageAs(t, s.handleErrorsPage, errorsPath, authz.RoleAdmin)
	for _, want := range []string{`data-error-kind="mirror.paste.failed"`, "A connected computer had a problem", "tmux: exit status 1", "v9"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if w := get(s.handleAPIErrors, apiErrorsPath+"?since=never", authz.RoleAdmin); w.Code != http.StatusBadRequest {
		t.Errorf("a bad since answered %d", w.Code)
	}
}

// TestTheErrorsPageSaysWhatWasDropped: errors handed in faster than they could
// be written are said on the page, with their count; none, nothing is said.
func TestTheErrorsPageSaysWhatWasDropped(t *testing.T) {
	s, _, _, _ := errorsRig(t)
	if page := pageAs(t, s.handleErrorsPage, errorsPath, authz.RoleAdmin); strings.Contains(page, "errors-dropped") {
		t.Error("nothing was dropped, and the page says something was")
	}
	full := errlog.NewRecorder("v", nil) // never Run: its queue fills
	for range errlog.QueueSize + 3 {
		full.Record(errlog.Event{Source: errlog.SourceServer, Kind: "k", Message: "m"})
	}
	s.ext.ErrorLog = full
	if page := pageAs(t, s.handleErrorsPage, errorsPath, authz.RoleAdmin); !strings.Contains(page, `data-testid="errors-dropped" data-count="3"`) {
		t.Errorf("the page does not say 3 were dropped")
	}
}

// TestAnAttemptWithNoLogSaysNothingOfAMissingReason: with no answer-attempt
// log, an attempt that ended without a reason logs nothing (as before the
// error log); with one, the 🔴 line is logged (the control).
func TestAnAttemptWithNoLogSaysNothingOfAMissingReason(t *testing.T) {
	for _, withLog := range []bool{false, true} {
		var buf bytes.Buffer
		s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(&buf, "", 0))
		ext := Extensions{Notes: stubNotesStore{}, Agents: mirrorAgents{}, SessionLiveness: stubLiveness{}}
		if withLog {
			ext.AskAttempts = &askattempt.Mem{}
		}
		s.UseExtensions(ext)
		a := s.beginAttempt(httptest.NewRequest(http.MethodPost, "/x", nil), askattempt.DoorCard, askattempt.ActionSubmit, askattempt.MethodTyped)
		a.done()
		s.flushAskAttempts()
		if got := strings.Contains(buf.String(), "ended without a reason"); got != withLog {
			t.Errorf("with the log %v: the line logged %v", withLog, got)
		}
	}
}

// TestALocationLeavesAsAPathOnlyWhenThisServerHasIt: with internal/api's
// knownPath, a registered route pattern and a served /static/ file leave;
// a path of the same shape that is not one does not.
func TestALocationLeavesAsAPathOnlyWhenThisServerHasIt(t *testing.T) {
	for in, want := range map[string]string{
		"GET /agents/{name}":        "GET /agents/{name}",
		"POST /telemetry/errors":    "POST /telemetry/errors",
		"/static/js/page-errors.js": "/static/js/page-errors.js",
		"/static/jdoe.js":           errlog.ScrubMark,
		"GET /agents/jdoe":          errlog.ScrubMark,
		"/srv/jdoe/x":               errlog.ScrubMark,
	} {
		if got := errlog.ScrubLocation(in); got != want {
			t.Errorf("ScrubLocation(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAnUnknownMirrorKindIsOther: a host's kind muster does not list is
// recorded as mirror.other; a listed one as itself.
func TestAnUnknownMirrorKindIsOther(t *testing.T) {
	s, _, rec, mem := errorsRig(t)
	s.MirrorHostError(1, "ws", mirror.HostErrorReport{Kind: "tunnel.jdoes-laptop", Message: "x"})
	s.MirrorHostError(1, "ws", mirror.HostErrorReport{Kind: mirror.HostErrorPasteFailed, Message: "y"})
	kinds := map[string]bool{}
	for _, r := range errorRows(t, rec, mem) {
		kinds[r.Kind] = true
	}
	if !kinds["mirror.other"] || !kinds["mirror.paste.failed"] || len(kinds) != 2 {
		t.Errorf("kinds %v", kinds)
	}
}
