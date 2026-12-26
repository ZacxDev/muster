package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/updatelock"
	"github.com/ZacxDev/muster/internal/usageping"
	"github.com/ZacxDev/muster/internal/users"
)

// AN UPDATE STARTED ON A COMPUTER IS A HOST START (updates.go updateOnHost),
// over a real Postgres: the same reservation — the chief.dispatch audit row,
// the caps, the host_dispatches row — and the same spawn, of the update kind.

// updateFixture is the host fixture with the update half on: the server runs
// 0.413.0, its check found 0.414.0, it was installed with Compose, and
// host-bravo and host-charlie can start an update agent.
func newUpdateFixture(t *testing.T) *hostFixture {
	t.Helper()
	f := newHostFixture(t)
	f.srv.buildVersion = "0.413.0"
	f.srv.UseUpdates(fixedLatest("0.414.0"))
	f.srv.UseDeployMode(usageping.DeployCompose)
	f.m.mu.Lock()
	f.m.hosts = []mirror.HostView{updateHost("host-bravo", "0.413.0"), updateHost("host-charlie", "0.413.0"), spawnableHost("host-delta", false)}
	f.m.mu.Unlock()
	// The server-wide lock in the audit log, as production wires it; its runs
	// are wiped around each test (they are server-wide, so one test's would
	// hold the next one's).
	f.srv.UseUpdateLock(updatelock.NewPG(f.pool))
	dsn := dbtest.DSN(t)
	wipe := func() { dbtest.OwnerExec(t, dsn, `DELETE FROM audit_log WHERE object = '`+updatelock.Object+`'`) }
	wipe()
	t.Cleanup(wipe)
	return f
}

// startUpdate posts the start as the fixture's owner, past the route's
// wrappers (their own tests are updates_test.go's): the handler alone.
func (f *hostFixture) startUpdate(t *testing.T, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, ui.UpdatePagePath, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r = r.WithContext(f.asOwner)
	w := httptest.NewRecorder()
	f.srv.handleUpdateStart(w, r)
	return w
}

// allHostRows is every host_dispatches row of the owner's, on any host.
func (f *hostFixture) allHostRows(t *testing.T) []plugins.HostDispatch {
	t.Helper()
	var out []plugins.HostDispatch
	for _, h := range []string{"host-bravo", "host-charlie", "host-delta", "host-old", "host-preupdate", "host-nobody", ""} {
		rows, err := f.plugins.HostDispatchesForHost(f.asOwner, h)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, rows...)
	}
	return out
}

// updateAuditRows is the owner's chief.dispatch audit rows whose detail says
// they are an update's, oldest first.
func (f *hostFixture) updateAuditRows(t *testing.T) []map[string]any {
	t.Helper()
	rows, err := f.pool.Query(authz.System(t.Context()), `SELECT detail FROM audit_log WHERE user_id = $1 AND action = $2
		AND detail->>'purpose' = 'update' ORDER BY id`, f.owner, plugins.ActionChiefDispatch)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var d map[string]any
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

// TestAnUpdateStartsThroughTheHostStartPath: the admin's start on
// host-charlie (not the first host: a mutant that takes "the first" is
// seen) reserves a host dispatch — one chief.dispatch audit row naming the
// update, from and to, and one host_dispatches row on host-charlie with no
// repository — and sends ONE scratch spawn of the update kind there. The
// page says it started and links its window.
func TestAnUpdateStartsThroughTheHostStartPath(t *testing.T) {
	f := newUpdateFixture(t)
	w := f.startUpdate(t, url.Values{"via": {"host"}, "host": {"host-charlie"}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Started on host-charlie") {
		t.Fatalf("start: %d\n%s", w.Code, w.Body)
	}
	calls := f.m.spawnCalls()
	if len(calls) != 1 {
		t.Fatalf("%d spawns, want 1", len(calls))
	}
	c := calls[0]
	if k, _ := mirror.SpawnKindOf(c.req.Prompt); c.host != "host-charlie" || !c.req.Scratch || c.req.Repo != "" || c.req.Runtime != mirror.SpawnRuntimeClaude ||
		k != mirror.SpawnKindUpdate {
		t.Fatalf("spawn %+v (kind %q); want a claude scratch spawn of the update kind on host-charlie", c, k)
	}
	if !strings.Contains(c.req.Prompt, "releases/download/v0.414.0/install.sh") {
		t.Errorf("the prompt does not name the release's installer:\n%s", c.req.Prompt)
	}
	rows := f.allHostRows(t)
	if len(rows) != 1 || rows[0].Host != "host-charlie" || rows[0].Repo != "" || rows[0].ID != c.dispatch {
		t.Fatalf("host_dispatches %+v; want one row on host-charlie, no repo, the spawn's dispatch %d", rows, c.dispatch)
	}
	audit := f.updateAuditRows(t)
	if len(audit) != 1 || audit[0]["to_version"] != "0.414.0" || audit[0]["from_version"] != "0.413.0" || audit[0]["target"] != "host/host-charlie/claude" ||
		audit[0]["deploy"] != usageping.DeployCompose {
		t.Fatalf("audit rows %v; want one naming the update from 0.413.0 to 0.414.0 on host-charlie", audit)
	}
	if !strings.Contains(w.Body.String(), `id="update-open"`) {
		t.Errorf("the page does not link the started window:\n%s", w.Body)
	}
}

// TestOneUpdateRunsAtATime: while an update runs on a computer, a second
// start — the same computer, another one, or the chief route — is refused,
// naming the running one (release, who, how); one spawn, one dispatch
// audit row. Cancel frees the lock, and a start then runs.
func TestOneUpdateRunsAtATime(t *testing.T) {
	f := newUpdateFixture(t)
	rec := &handoffChief{agent: f.chief}
	f.srv.answerTurn = rec.record
	if w := f.startUpdate(t, url.Values{"via": {"host"}, "host": {"host-bravo"}}); w.Code != http.StatusOK {
		t.Fatalf("first: %d %s", w.Code, w.Body)
	}
	for _, form := range []url.Values{{"via": {"host"}, "host": {"host-bravo"}}, {"via": {"host"}, "host": {"host-charlie"}}, {"via": {"chief"}}} {
		w := f.startUpdate(t, form)
		body := w.Body.String()
		if w.Code != http.StatusConflict || !says(body, UpdateRunningLead+"to 0.414.0, started by ") || !says(body, "(Claude Code on host-bravo)") {
			t.Errorf("%v while one runs: %d, want 409 naming the running update:\n%s", form, w.Code, body)
		}
	}
	f.srv.attention.deliveries.Wait()
	if n, a, turns := len(f.m.spawnCalls()), len(f.updateAuditRows(t)), len(rec.seen()); n != 1 || a != 1 || turns != 0 {
		t.Fatalf("%d spawns, %d audit rows and %d chief turns after four taps; want 1, 1 and 0", n, a, turns)
	}
	// The page names it, with Cancel, and offers no start.
	page := f.page(t)
	if !says(page, UpdateRunningLead) || !strings.Contains(page, `id="update-cancel"`) || strings.Contains(page, `id="update-form"`) {
		t.Fatalf("the page while it runs:\n%s", page)
	}
	if w := f.cancelUpdate(t); w.Code != http.StatusOK || !says(w.Body.String(), UpdateCancelled) {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
	if w := f.startUpdate(t, url.Values{"via": {"host"}, "host": {"host-charlie"}}); w.Code != http.StatusOK || len(f.m.spawnCalls()) != 2 {
		t.Fatalf("a start after Cancel: %d (spawns %d)\n%s", w.Code, len(f.m.spawnCalls()), w.Body)
	}
}

// TestAStartNobodyConfirmedCanBeRetried: a host that never answers the
// spawn leaves the run unconfirmed; it holds the lock (a retry at once is
// refused) only for updateUnconfirmed — past it, a retry starts.
func TestAStartNobodyConfirmedCanBeRetried(t *testing.T) {
	f := newUpdateFixture(t)
	f.m.mu.Lock()
	f.m.reply = func(string, int64, mirror.AgentSpawnReq) (mirror.AgentSpawned, error) {
		return mirror.AgentSpawned{}, mirror.ErrSpawnUnconfirmed
	}
	f.m.mu.Unlock()
	w := f.startUpdate(t, url.Values{"via": {"host"}, "host": {"host-bravo"}})
	if w.Code != http.StatusOK || !says(w.Body.String(), "host-bravo has not answered yet") {
		t.Fatalf("unconfirmed start: %d\n%s", w.Code, w.Body)
	}
	if w := f.startUpdate(t, url.Values{"via": {"host"}, "host": {"host-charlie"}}); w.Code != http.StatusConflict {
		t.Fatalf("a retry at once: %d, want 409 (the start may still answer)", w.Code)
	}
	f.m.mu.Lock()
	f.m.reply = nil
	f.m.mu.Unlock()
	later := time.Now().Add(updateUnconfirmed + time.Minute)
	f.srv.now = func() time.Time { return later }
	if w := f.startUpdate(t, url.Values{"via": {"host"}, "host": {"host-charlie"}}); w.Code != http.StatusOK || len(f.m.spawnCalls()) != 2 {
		t.Fatalf("a retry past %s: %d (spawns %d)\n%s", updateUnconfirmed, w.Code, len(f.m.spawnCalls()), w.Body)
	}
}

// TestARefusedStartFreesTheLock: a host that refuses the spawn ends the run
// at once (the admin reads it in their own words, never the chief's), so a
// retry on another computer starts.
func TestARefusedStartFreesTheLock(t *testing.T) {
	f := newUpdateFixture(t)
	f.m.mu.Lock()
	f.m.reply = func(string, int64, mirror.AgentSpawnReq) (mirror.AgentSpawned, error) {
		return mirror.AgentSpawned{}, &mirror.SpawnRefusedError{Code: mirror.SpawnUnavailable, Detail: "rate limited"}
	}
	f.m.mu.Unlock()
	w := f.startUpdate(t, url.Values{"via": {"host"}, "host": {"host-bravo"}})
	if !says(w.Body.String(), UpdateHostRefused("host-bravo")) || says(w.Body.String(), "Offer your owner") {
		t.Fatalf("refused: %d\n%s", w.Code, w.Body)
	}
	// Ended, not merely stale: the refusal is recorded on the run itself.
	if cur, ok, err := updatelock.NewPG(f.pool).Current(f.asOwner); err != nil || ok {
		t.Fatalf("after a refusal the run is still current (%+v, %v): it was not ended", cur, err)
	}
	f.m.mu.Lock()
	f.m.reply = nil
	f.m.mu.Unlock()
	if w := f.startUpdate(t, url.Values{"via": {"host"}, "host": {"host-charlie"}}); w.Code != http.StatusOK {
		t.Fatalf("a retry after a refusal: %d\n%s", w.Code, w.Body)
	}
}

// page is the update page as the fixture's owner sees it.
func (f *hostFixture) page(t *testing.T) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, ui.UpdatePagePath, nil).WithContext(f.asOwner)
	w := httptest.NewRecorder()
	f.srv.handleUpdatePage(w, r)
	return w.Body.String()
}

// cancelUpdate posts Cancel as the fixture's owner (the handler alone).
func (f *hostFixture) cancelUpdate(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, updateCancelPath, nil).WithContext(f.asOwner)
	w := httptest.NewRecorder()
	f.srv.handleUpdateCancel(w, r)
	return w
}

// TestAnUpdateIsNeverSentToAComputerThatCannotStartIt: an offline computer,
// an unknown one, and one whose muster-mirror predates update agents are
// refused before anything is reserved; the control (host-bravo) starts.
func TestAnUpdateIsNeverSentToAComputerThatCannotStartIt(t *testing.T) {
	f := newUpdateFixture(t)
	f.m.mu.Lock()
	f.m.hosts = append(f.m.hosts, spawnableHost("host-old", true), preUpdateHost("host-preupdate"))
	f.m.mu.Unlock()
	for _, host := range []string{"host-delta", "host-nobody", "host-old", "host-preupdate", ""} {
		if w := f.startUpdate(t, url.Values{"via": {"host"}, "host": {host}}); w.Code != http.StatusConflict || !says(w.Body.String(), UpdateBadHost) {
			t.Errorf("%q: %d, want 409 %q", host, w.Code, UpdateBadHost)
		}
	}
	if n, r := len(f.m.spawnCalls()), len(f.allHostRows(t)); n != 0 || r != 0 {
		t.Fatalf("refused starts sent %d spawns and reserved %d rows", n, r)
	}
	if w := f.startUpdate(t, url.Values{"via": {"host"}, "host": {"host-bravo"}}); w.Code != http.StatusOK || len(f.m.spawnCalls()) != 1 {
		t.Fatalf("control: host-bravo: %d (spawns %d)", w.Code, len(f.m.spawnCalls()))
	}
}

// TestWithNoComputerTheChiefIsAsked: no computer can start an update agent,
// so the page offers the chief; the start puts ONE turn to it — muster's
// own fenced text, asking it to start an agent with agent_dispatch — and
// writes the muster.update audit row; a second tap puts none.
func TestWithNoComputerTheChiefIsAsked(t *testing.T) {
	f := newUpdateFixture(t)
	f.m.mu.Lock()
	f.m.hosts = nil
	f.m.mu.Unlock()
	// The audit row is written through the users store, as in production.
	f.srv.ext.Users = users.NewPG(f.pool)
	rec := &handoffChief{agent: f.chief}
	f.srv.answerTurn = rec.record
	if c, ok := f.srv.updateChief(f.asOwner); !ok || c.ID != f.chief.ID {
		t.Fatalf("CONTROL: the fixture's chief %d cannot take a turn (%d, %v)", f.chief.ID, c.ID, ok)
	}
	w := f.startUpdate(t, url.Values{"via": {"chief"}})
	if w.Code != http.StatusOK || !says(w.Body.String(), UpdateChiefSent) {
		t.Fatalf("chief start: %d, want 200 %q:\n%s", w.Code, UpdateChiefSent, w.Body)
	}
	f.srv.attention.deliveries.Wait()
	sent := rec.seen()
	if len(sent) != 1 || !strings.Contains(sent[0], "agent_dispatch") || !strings.Contains(sent[0], "releases/download/v0.414.0/install.sh") {
		t.Fatalf("the chief got %d turns, want one asking for agent_dispatch with the steps: %q", len(sent), sent)
	}
	var n int
	if err := f.pool.QueryRow(authz.System(t.Context()), `SELECT count(*) FROM audit_log WHERE user_id = $1 AND action = $2`, f.owner, updateAuditAction).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d %s audit rows (%v), want 1", n, updateAuditAction, err)
	}
	if w := f.startUpdate(t, url.Values{"via": {"chief"}}); w.Code != http.StatusConflict || !says(w.Body.String(), "(asked of their chief)") {
		t.Errorf("a second tap: %d, want 409 naming the chief's run (no second turn)", w.Code)
	}
	f.srv.attention.deliveries.Wait()
	if got := len(rec.seen()); got != 1 {
		t.Errorf("after a second tap the chief got %d turns, want 1", got)
	}
	if len(f.m.spawnCalls()) != 0 {
		t.Error("the chief route started a host agent itself")
	}
}
