package api

import (
	"context"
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

// TestStartAgentOnATasksPage: with the chief's dispatch opt-in OFF and the
// chief turned off, the owner's Start agent on their own open task:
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
	h := newHoldFixtureOff(t)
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
	h := newHoldFixtureOff(t)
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
