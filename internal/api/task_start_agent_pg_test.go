package api

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// START AGENT ON A TASK'S PAGE (task_start_agent.go), over a real Postgres:
// the owner's own button, through the ONE held-start path.

// startAgentPost posts the Start agent form for task id through the server's
// own mux, as user uid's browser session signed in at signedIn (the route's
// whole chain: the session, the same origin, the fresh sign-in, the task's
// role, the handler).
func startAgentPost(h *holdFixture, uid, id int64, signedIn time.Time, form url.Values) *httptest.ResponseRecorder {
	h.srv.sessionUserOverride = func(*http.Request) int64 { return uid }
	r := httptest.NewRequest(http.MethodPost, taskStartAgentPath(id), strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	r.Header.Set("Origin", "http://example.com")
	r.Header.Set("Cookie", sessionCookieName+"="+auth.SignSession(h.srv.auth.uiSessionSecret(), signedIn, sessionTTL))
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, r)
	return w
}

// TestStartAgentOnATasksPage: an owner listed in MUSTER_CHIEF_DISPATCH_OWNERS,
// with the chief turned off, presses Start agent on their own open task:
//   - on a STALE sign-in is refused 403 with the step-up header and its
//     sentence, and starts nothing;
//   - on a fresh one starts exactly one agent on the task through the held
//     path: a hold row (door browser), a reservation naming the hold, an
//     approval row naming the agent, the budget up by one;
//   - pressed again (the task now has its agent) starts nothing more;
//   - another owner's task answers 404 and starts nothing;
//   - with the live cap full, a fresh press is refused in plain words and
//     starts nothing.
func TestStartAgentOnATasksPage(t *testing.T) {
	h := newHoldFixture(t)
	prefs := &memChiefPrefs{}
	_ = prefs.SetEnabled(context.Background(), h.owner, false)
	h.srv.ext.ChiefPrefs = prefs
	n := h.task(t, "start from the page")
	form := url.Values{"target": {"pod/claude-code"}}
	stale, fresh := time.Now().Add(-stepup.Window()-time.Minute), time.Now()

	w := startAgentPost(h, h.owner, n.ID, stale, form)
	if w.Code != http.StatusForbidden || w.Header().Get("X-Muster-Step-Up") == "" || !strings.Contains(w.Body.String(), TaskStartAgentStepUp) {
		t.Fatalf("a stale sign-in: %d (step-up %q) %s, want 403 asking to confirm", w.Code, w.Header().Get("X-Muster-Step-Up"), w.Body)
	}
	h.nothingStarted(t)

	before := h.budget(t)
	w = startAgentPost(h, h.owner, n.ID, fresh, form)
	if w.Code != http.StatusOK {
		t.Fatalf("a fresh press: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "data-task-start-problem") {
		t.Fatalf("a fresh press answered a problem: %s", w.Body)
	}
	list := h.ownersAgents(t)
	if len(list) != 1 || list[0].NoteID == nil || *list[0].NoteID != n.ID {
		t.Fatalf("agents %+v, want exactly one on task %d", list, n.ID)
	}
	if n := h.prov.calls(1); n != 1 {
		t.Errorf("provisioner dispatches %d, want one", n)
	}
	if got := h.auditRows(t, plugins.ActionDispatchHeld); got != 1 {
		t.Fatalf("%d hold rows, want 1", got)
	}
	var holdID string
	if err := h.pool.QueryRow(h.asOwner, `SELECT object FROM audit_log WHERE action = $1 AND user_id = $2`, plugins.ActionDispatchHeld, h.owner).Scan(&holdID); err != nil {
		t.Fatal(err)
	}
	hd, via := h.auditDetail(t, plugins.ActionDispatchHeld, holdID)
	if via != string(authz.ViaSession) || hd["door"] != heldDoorBrowser || hd["target"] != "pod/claude-code" || hd["task_id"] != float64(n.ID) {
		t.Errorf("hold row via=%s %v: want the browser door, the target and the task", via, hd)
	}
	rd, _ := h.auditDetail(t, plugins.ActionChiefDispatch, plugins.NoteObject(n.ID))
	if rd[plugins.DetailHeld] != holdID || rd["door"] != heldDoorBrowser || rd["approved_from"] != heldDoorBrowser {
		t.Errorf("reservation detail %v: want it to name the hold and the browser", rd)
	}
	ad, _ := h.auditDetail(t, plugins.ActionDispatchApproved, holdID)
	if ad["agent"] != list[0].Name || ad["door"] != heldDoorBrowser || ad["task_id"] != float64(n.ID) {
		t.Errorf("approval row %v: want the agent, the browser door and the task", ad)
	}
	if after := h.budget(t); after.Today != before.Today+1 || after.Live != before.Live+1 {
		t.Errorf("budget %+v after the start, want today and live up by one from %+v", after, before)
	}

	// Again: the task has its agent, so nothing more starts; the card shows
	// the agent (its Open chat) and no form.
	w = startAgentPost(h, h.owner, n.ID, fresh, form)
	if body := w.Body.String(); w.Code != http.StatusOK || !strings.Contains(body, "/agents/"+list[0].Name) || strings.Contains(body, "data-task-start-form") {
		t.Errorf("a second press: %d, want the card with its agent and no form: %s", w.Code, body)
	}
	if got := h.ownersAgents(t); len(got) != 1 {
		t.Errorf("agents after a second press: %d, want 1", len(got))
	}

	// Another owner's task: 404, nothing started.
	theirs, err := h.notes.Create(asUser(h.other), notes.Note{Title: "theirs to start", Body: "theirs", Status: notes.StatusOpen})
	if err != nil {
		t.Fatal(err)
	}
	if w := startAgentPost(h, h.owner, theirs.ID, fresh, form); w.Code != http.StatusNotFound {
		t.Errorf("another owner's task: %d %s, want 404", w.Code, w.Body)
	}
	if got := h.auditRows(t, plugins.ActionDispatchHeld); got != 1 {
		t.Errorf("%d hold rows after another owner's task, want still 1", got)
	}

	// The live cap full: refused in plain words, nothing started.
	for i := 0; i < plugins.MaxChiefLiveAgents; i++ {
		obj, _ := plugins.NewDispatchObject()
		if _, err := h.plugins.ReserveChiefDispatch(h.asOwner, obj, map[string]any{"target": "pod/claude-code"}, nil); err != nil {
			break // full already
		}
	}
	capped := h.task(t, "start when full")
	w = startAgentPost(h, h.owner, capped.ID, fresh, form)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), html.EscapeString(taskStartLiveFull)) {
		t.Errorf("a press at the live cap: %d, want %q: %s", w.Code, taskStartLiveFull, w.Body)
	}
	if got := h.ownersAgents(t); len(got) != 1 {
		t.Errorf("agents after a press at the cap: %d, want still 1", len(got))
	}
}

// TestATasksPageOffersStartAgentToItsOwner: the owner's open task's page draws
// the Start agent form in plain words, marked data-step-up-form, with the
// "Confirm it's you" dialog on the page; another owner's view of their own
// page never offers it on this owner's task (404), and a task with an agent
// on it offers no form.
func TestATasksPageOffersStartAgentToItsOwner(t *testing.T) {
	h := newHoldFixture(t)
	n := h.task(t, "offer start")
	get := func(uid int64, id int64) *httptest.ResponseRecorder {
		h.srv.sessionUserOverride = func(*http.Request) int64 { return uid }
		r := httptest.NewRequest(http.MethodGet, canonicalTaskPath(id), nil)
		r.Header.Set("Cookie", sessionCookieFor(h.srv))
		w := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(w, r)
		return w
	}
	w := get(h.owner, n.ID)
	body := w.Body.String()
	for _, want := range []string{`data-task-start-form="` + itoa(n.ID) + `"`, `data-step-up-form`, `id="term-confirm"`, "window.musterStepUpForms",
		">" + ui.TaskStartAgentLabel + "<", ">Claude Code (in the cloud)<"} {
		if !strings.Contains(body, want) {
			t.Errorf("the owner's task page (%d) lacks %q", w.Code, want)
		}
	}
	if w := get(h.other, n.ID); w.Code != http.StatusNotFound {
		t.Errorf("another owner's GET of the task: %d, want 404", w.Code)
	}
	if w := startAgentPost(h, h.owner, n.ID, time.Now(), url.Values{"target": {"pod/claude-code"}}); w.Code != http.StatusOK {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	if body := get(h.owner, n.ID).Body.String(); strings.Contains(body, "data-task-start-form") {
		t.Errorf("a task with its agent still offers Start agent")
	}
}

// startAgentPostFrom is startAgentPost with the request's Origin set to origin.
func startAgentPostFrom(h *holdFixture, uid, id int64, origin string, form url.Values) *httptest.ResponseRecorder {
	h.srv.sessionUserOverride = func(*http.Request) int64 { return uid }
	r := httptest.NewRequest(http.MethodPost, taskStartAgentPath(id), strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	r.Header.Set("Origin", origin)
	r.Header.Set("Cookie", sessionCookieName+"="+auth.SignSession(h.srv.auth.uiSessionSecret(), time.Now(), sessionTTL))
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, r)
	return w
}

// pageOf is GET /tasks/{id} as uid's browser session.
func pageOf(h *holdFixture, uid, id int64) string {
	h.srv.sessionUserOverride = func(*http.Request) int64 { return uid }
	r := httptest.NewRequest(http.MethodGet, canonicalTaskPath(id), nil)
	r.Header.Set("Cookie", sessionCookieFor(h.srv))
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, r)
	return w.Body.String()
}

// TestStartAgentIsForAdminsAndListedOwners (operator decision): with nobody in
// MUSTER_CHIEF_DISPATCH_OWNERS, a MEMBER sees no Start agent on their own task
// and the route refuses them in plain words, starting nothing; made an ADMIN,
// the same person sees it and starts one. (A listed member is
// TestStartAgentOnATasksPage.)
func TestStartAgentIsForAdminsAndListedOwners(t *testing.T) {
	h := newHoldFixtureOff(t)
	h.srv.ext.Users = users.NewPG(h.pool) // the session's role is read from users.role
	n := h.task(t, "start gated")
	form := url.Values{"target": {"pod/claude-code"}}
	if body := pageOf(h, h.owner, n.ID); strings.Contains(body, "data-task-start-form") {
		t.Fatalf("an unlisted member's task page offers Start agent")
	}
	w := startAgentPost(h, h.owner, n.ID, time.Now(), form)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), taskStartNotAllowed) {
		t.Fatalf("an unlisted member's press: %d %s, want 403 with %q", w.Code, w.Body, taskStartNotAllowed)
	}
	h.nothingStarted(t)
	h.promoteOwner(t)
	if body := pageOf(h, h.owner, n.ID); !strings.Contains(body, "data-task-start-form") {
		t.Fatalf("an admin's task page lacks Start agent")
	}
	if w := startAgentPost(h, h.owner, n.ID, time.Now(), form); w.Code != http.StatusOK || len(h.ownersAgents(t)) != 1 {
		t.Fatalf("an admin's press: %d, %d agents, want one started: %s", w.Code, len(h.ownersAgents(t)), w.Body)
	}
}

// TestStartAgentRefusals (audit round 1's probes): a cross-origin post is
// refused before anything; a gateway model outside the catalogue and a
// repository that is not connected are refused in plain words with nothing
// started; a hold the browser filed is never approved through a session's
// dispatch_approve.
func TestStartAgentRefusals(t *testing.T) {
	h, _ := newHoldHostFixture(t) // an admin owner with acme/widgets connected
	n := h.task(t, "start refused")
	if w := startAgentPostFrom(h, h.owner, n.ID, "https://evil.example", url.Values{"target": {"pod/claude-code"}}); w.Code == http.StatusOK {
		t.Errorf("a cross-origin press: %d, want refused", w.Code)
	}
	h.nothingStarted(t)
	w := startAgentPost(h, h.owner, n.ID, time.Now(), url.Values{"target": {"pod/gateway"}, "model": {"no-such/model-x"}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data-task-start-problem") {
		t.Errorf("a model outside the catalogue: %d, want the card with a problem: %s", w.Code, w.Body)
	}
	h.nothingStarted(t)
	w = startAgentPost(h, h.owner, n.ID, time.Now(), url.Values{"target": {"pod/claude-code"}, "repo": {"acme/not-connected"}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), html.EscapeString(taskStartRepoMissing)) {
		t.Errorf("a repository not connected: %d, want %q: %s", w.Code, taskStartRepoMissing, w.Body)
	}
	h.nothingStarted(t)
	held := h.srv.requestHold(h.asOwner, browserDispatchDoor(), h.owner, dispatchRequestIn{Target: "pod/claude-code", TaskID: n.ID})
	var out struct {
		HoldID string `json:"hold_id"`
	}
	if err := json.Unmarshal([]byte(held), &out); err != nil || out.HoldID == "" {
		t.Fatalf("a browser hold: %s", held)
	}
	text, isErr, _ := h.tool(t, h.ws, focusSID, dispatchApproveTool, map[string]any{"hold_id": out.HoldID})
	if !isErr || !strings.Contains(text, "no held dispatch") {
		t.Errorf("a session approving a browser hold: %s, want it read as missing", text)
	}
	h.nothingStarted(t)
}

// TestStartAgentOnAHost: Start agent on host/builder/claude asks that host to
// start Claude Code in the task's repository, its first message ending with
// the task page's rules (not a session's).
func TestStartAgentOnAHost(t *testing.T) {
	h, m := newHoldHostFixture(t)
	n, err := h.notes.Create(h.asOwner, notes.Note{Title: "host start", Body: "Do the thing on the host.", Repo: "acme/widgets"})
	if err != nil {
		t.Fatal(err)
	}
	w := startAgentPost(h, h.owner, n.ID, time.Now(), url.Values{"target": {"host/builder/claude"}})
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "data-task-start-problem") {
		t.Fatalf("a host press: %d %s", w.Code, w.Body)
	}
	calls := m.spawnCalls()
	if len(calls) != 1 || calls[0].req.Repo != "acme/widgets" || !strings.HasSuffix(calls[0].req.Prompt, browserDispatchRules) {
		t.Fatalf("spawn requests %+v: want one in acme/widgets ending with the task page's rules", calls)
	}
}
