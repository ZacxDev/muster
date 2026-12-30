package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/managed"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// MANAGED SESSIONS end to end on a real Postgres (managed_sessions.go): a fake
// chief (nudgeGateway) and a fake host (the nudge fixture's mirror), the real
// stores, send queue and gate.

const managedPrompt = "Keep going: pick the next idea, try it, check the result."

type managedFixture struct {
	*nudgeFixture
	ms *managed.PG
	// clock is the test's; the server reads tick, a copy of it taken as each step
	// begins, so a push still going out never races the test moving it.
	clock time.Time
	tick  atomic.Int64
}

func newManagedFixture(t *testing.T) *managedFixture {
	t.Helper()
	f := &managedFixture{nudgeFixture: newNudgeFixture(t, false)}
	f.ms = managed.NewPG(f.pool)
	f.srv.ext.Managed = f.ms
	f.clock = time.Now().UTC().Truncate(time.Second)
	f.tick.Store(f.clock.UnixNano())
	f.srv.now = func() time.Time { return time.Unix(0, f.tick.Load()).UTC() }
	f.mirror.mu.Lock()
	f.mirror.interactive = true
	f.mirror.mu.Unlock()
	f.idle(20 * time.Minute)
	wipe := func() {
		sys := authz.System(context.Background())
		for _, q := range []string{`DELETE FROM managed_sessions WHERE owner_id IN ($1, $2)`, `DELETE FROM send_queue WHERE owner_id IN ($1, $2)`,
			`DELETE FROM attention_asks WHERE owner_id IN ($1, $2) AND (system_asker OR mirror_session IS NOT NULL)`} {
			if _, err := f.pool.Exec(sys, q, authz.OperatorUserID, f.member); err != nil {
				t.Errorf("wipe: %v", err)
			}
		}
	}
	wipe() // a test may make several, one after another
	t.Cleanup(wipe)
	return f
}

func managedReply(decision string, progress bool, minutes int) string {
	b, _ := json.Marshal(map[string]any{"decision": decision, "progress": progress, "wait_minutes": minutes, "line": "It says " + decision})
	return string(b)
}

// on turns managing on for the fixture's session as its owner.
func (f *managedFixture) on(t *testing.T, gap time.Duration, daily int) managed.Session {
	t.Helper()
	m, err := f.ms.Save(asUser(authz.OperatorUserID), nudgeSID, managed.Place{Host: f.host(), TmuxSession: "main", Window: "@1"},
		managed.Settings{Prompt: managedPrompt, Gap: gap, Daily: daily, Zone: "UTC"}, f.clock, "")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// host is the fake mirror's one host.
func (f *managedFixture) host() string { return f.mirror.Hosts(asUser(authz.OperatorUserID))[0].Host }

// stops puts the session idle at the clock now, in idle stretch n.
func (f *managedFixture) stops(n int64) {
	f.state(func(st *mirror.AgentState) {
		*st = mirror.AgentState{Runtime: mirror.RuntimeClaude, Status: mirror.StatusIdle, Since: nudgeSince + n*1000, Observed: f.clock, Session: nudgeSID}
	})
}

func (f *managedFixture) sweep(t *testing.T) {
	t.Helper()
	f.tick.Store(f.clock.UnixNano())
	if err := f.srv.ManagedPass(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (f *managedFixture) checks() int { c, _ := f.gw.seen(); return len(c) }

func (f *managedFixture) now(t *testing.T) managed.Session {
	t.Helper()
	list, err := f.ms.List(asUser(authz.OperatorUserID))
	if err != nil || len(list) != 1 {
		t.Fatalf("managed sessions: %+v, %v; want one", list, err)
	}
	return list[0]
}

func (f *managedFixture) rounds(t *testing.T) []managed.Round {
	t.Helper()
	r, err := f.ms.Rounds(asUser(authz.OperatorUserID), f.now(t).ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// row is the newest managed message on the queue.
func (f *managedFixture) row(t *testing.T) sendqueue.Item {
	t.Helper()
	r := f.rounds(t)
	if len(r) == 0 {
		t.Fatal("no round")
	}
	it, ok, err := f.queue.ForManagedRound(asUser(authz.OperatorUserID), r[0].ID)
	if err != nil || !ok {
		t.Fatalf("round %d has no message: %v", r[0].ID, err)
	}
	return it
}

// deliver runs the queue's own delivery of the newest message, and records its
// outcome as the dispatcher does.
func (f *managedFixture) deliver(t *testing.T) sendqueue.Outcome {
	t.Helper()
	it := f.row(t)
	out := f.srv.sendQueueDeliver(asUser(authz.OperatorUserID), it)
	if out.Superseded {
		return out
	}
	state := "failed"
	if out.Sent {
		state = "sent"
	}
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE send_queue SET state = $2, detail = $3, may_have_delivered = $4, claimed_at = now(), claim_since = 0, finished_at = now() WHERE id = $1`,
		it.ID, state, out.Detail, out.MayHaveDelivered); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *managedFixture) typed() []string {
	var out []string
	for _, p := range f.pastes() {
		out = append(out, p.text)
	}
	return out
}

// notices is the owner's open notices' texts.
func (f *managedFixture) notices(t *testing.T) []string {
	t.Helper()
	open, err := f.srv.ext.Attention.Open(asUser(authz.OperatorUserID))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range open {
		if a.Kind == attention.KindNotice {
			out = append(out, a.Question)
		}
	}
	return out
}

// TestAManagedSessionIsKeptGoing is the whole life of one: idle, a check, the
// prompt typed word for word, the gap respected without a call, a wait
// honoured, three rounds of no progress, the owner's Resume.
func TestAManagedSessionIsKeptGoing(t *testing.T) {
	f := newManagedFixture(t)
	f.on(t, 2*time.Hour, 6)
	f.stops(1)

	// Idle for 14 minutes: nothing is asked.
	f.clock = f.clock.Add(14 * time.Minute)
	f.sweep(t)
	if n := f.checks(); n != 0 {
		t.Fatalf("idle 14 minutes: %d checks; want 0", n)
	}
	f.clock = f.clock.Add(time.Minute)
	f.gw.set(managedReply("send", true, 0))
	f.sweep(t)
	if n := f.checks(); n != 1 {
		t.Fatalf("idle 15 minutes: %d checks; want 1", n)
	}
	if out := f.deliver(t); !out.Sent {
		t.Fatalf("the prompt was not typed: %+v", out)
	}
	if got := f.typed(); len(got) != 1 || got[0] != managed.PasteText(managedPrompt) {
		t.Fatalf("typed %q; want the saved prompt, word for word, once", got)
	}
	f.sweep(t) // settles the round
	if r := f.rounds(t); len(r) != 1 || r[0].Outcome != managed.OutSent {
		t.Fatalf("rounds: %+v; want one, sent", r)
	}

	// It works, then stops again: the gap is respected and costs nothing.
	f.clock = f.clock.Add(30 * time.Minute)
	f.stops(2)
	f.clock = f.clock.Add(80 * time.Minute)
	f.sweep(t)
	if n := f.checks(); n != 1 {
		t.Fatalf("10 minutes inside the gap: %d checks; want still 1", n)
	}
	// Past it, the chief says wait 6 hours: nothing is sent or asked until then.
	f.clock = f.clock.Add(11 * time.Minute)
	f.gw.set(managedReply("wait", false, 360))
	f.sweep(t)
	waited := f.clock
	f.clock = waited.Add(6*time.Hour - time.Minute)
	f.sweep(t)
	if n := f.checks(); n != 2 {
		t.Fatalf("a minute before the wait ends: %d checks; want 2", n)
	}
	if m := f.now(t); !m.WaitUntil.Equal(waited.Add(6*time.Hour)) || m.NoProgress != 0 {
		t.Fatalf("a wait until %v with %d rounds of no progress; want %v and none", m.WaitUntil, m.NoProgress, waited.Add(6*time.Hour))
	}

	// Three prompts in a row bring nothing: the first was judged at the second
	// check, and the fourth check pauses instead of sending.
	f.clock = f.clock.Add(time.Minute)
	f.gw.set(managedReply("send", false, 0))
	for i := int64(1); i <= 3; i++ {
		f.sweep(t)
		if i < 3 {
			if out := f.deliver(t); !out.Sent {
				t.Fatalf("round %d was not typed: %+v", i, out)
			}
			f.sweep(t)
			if m := f.now(t); m.NoProgress != int(i) || m.Status != managed.Active {
				t.Fatalf("after round %d: %d without progress, %s", i, m.NoProgress, m.Status)
			}
			f.stops(2 + i)
			f.clock = f.clock.Add(2*time.Hour + time.Minute)
		}
	}
	m := f.now(t)
	if m.Status != managed.Paused || m.PauseReason != managed.PauseNoProgress || len(f.typed()) != 3 {
		t.Fatalf("three rounds without progress: %s (%s), %d prompts typed; want paused, no_progress, 3", m.Status, m.PauseReason, len(f.typed()))
	}
	if n := f.notices(t); len(n) != 1 || !strings.Contains(n[0], "What should it try next?") {
		t.Fatalf("the owner was told %q; want one notice asking for a direction", n)
	}
	before := f.checks()
	f.clock = f.clock.Add(5 * time.Hour)
	f.sweep(t)
	if f.checks() != before {
		t.Fatal("a paused session was checked")
	}

	// The owner resumes: the count starts afresh and it carries on.
	if w := f.press(t, m.ID, "resume", true); w.Code != http.StatusSeeOther {
		t.Fatalf("Resume: %d %s", w.Code, w.Body)
	}
	if n := f.notices(t); len(n) != 0 {
		t.Errorf("Resume left the notice open: %q", n)
	}
	f.sweep(t)
	if out := f.deliver(t); !out.Sent || len(f.typed()) != 4 {
		t.Fatalf("after Resume: %+v, %d typed; want the fourth prompt", out, len(f.typed()))
	}
}

// press posts one of the owner's buttons; fresh: with a recent sign-in.
func (f *managedFixture) press(t *testing.T, id int64, what string, fresh bool) *httptest.ResponseRecorder {
	t.Helper()
	return f.post(t, authz.OperatorUserID, ui.ManagedPath+"/"+strconv.FormatInt(id, 10)+"/"+what, url.Values{"from": {"list"}}, fresh)
}

// post is a signed-in browser's form post to the managed routes, through their
// own gate.
func (f *managedFixture) post(t *testing.T, user int64, path string, form url.Values, fresh bool) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return f.serve(user, r, fresh)
}

func (f *managedFixture) serve(user int64, r *http.Request, fresh bool) *httptest.ResponseRecorder {
	f.tick.Store(f.clock.UnixNano())
	at := f.srv.stepUpNow()
	if !fresh {
		at = at.Add(-48 * time.Hour)
	}
	r = r.WithContext(stepup.WithAuthTime(asUser(user), at))
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+ui.ManagedPath, f.srv.handleManagedPage)
	mux.HandleFunc("GET "+ui.ManagedLinePath, f.srv.handleManagedLine)
	mux.HandleFunc(managedSaveGate.route, f.srv.requireFreshSignIn(f.srv.handleManagedSave, managedSaveGate))
	mux.HandleFunc(managedResumeGate.route, f.srv.requireFreshSignIn(f.srv.handleManagedResume, managedResumeGate))
	mux.HandleFunc("POST "+ui.ManagedPath+"/{id}/pause", f.srv.handleManagedPause)
	mux.HandleFunc("POST "+ui.ManagedPath+"/{id}/off", f.srv.handleManagedOff)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func (f *managedFixture) form(over url.Values) url.Values {
	v := url.Values{"host": {f.host()}, "session": {"main"}, "window": {"@1"}, "key": {nudgeSID}, "prompt": {managedPrompt},
		"gap": {"120"}, "daily": {"6"}, "tz": {"Asia/Tokyo"}}
	for k, x := range over {
		v[k] = x
	}
	return v
}

// TestOnlyAFreshSignInTurnsItOn: turning it on, changing it and resuming need
// the step-up; pausing and turning off do not.
func TestOnlyAFreshSignInTurnsItOn(t *testing.T) {
	f := newManagedFixture(t)
	op := asUser(authz.OperatorUserID)
	w := f.post(t, authz.OperatorUserID, ui.ManagedPath, f.form(nil), false)
	if list, _ := f.ms.List(op); w.Code != http.StatusForbidden || w.Header().Get("X-Muster-Step-Up") == "" || len(list) != 0 {
		t.Fatalf("a stale sign-in: %d, %d managed; want 403 with the step-up header, and none", w.Code, len(list))
	}
	if !strings.Contains(w.Body.String(), managedPrompt) || !strings.Contains(w.Body.String(), "data-step-up-form") {
		t.Error("the refusal loses what was typed, or cannot be confirmed in place")
	}
	if w = f.post(t, authz.OperatorUserID, ui.ManagedPath, f.form(nil), true); w.Code != http.StatusSeeOther {
		t.Fatalf("a fresh sign-in: %d %s", w.Code, w.Body)
	}
	m := f.now(t)
	if m.Prompt != managedPrompt || m.Gap != 2*time.Hour || m.Daily != 6 || m.Zone != "Asia/Tokyo" || m.Status != managed.Active {
		t.Fatalf("saved %+v", m)
	}
	if w = f.post(t, authz.OperatorUserID, ui.ManagedPath, f.form(url.Values{"prompt": {"do something else"}}), false); w.Code != http.StatusForbidden || f.now(t).Prompt != managedPrompt {
		t.Fatalf("a stale change: %d, the prompt is now %q", w.Code, f.now(t).Prompt)
	}
	if w = f.press(t, m.ID, "pause", false); w.Code != http.StatusSeeOther || f.now(t).PauseReason != managed.PauseOwner {
		t.Fatalf("Pause with a stale sign-in: %d, %+v; want it paused", w.Code, f.now(t))
	}
	if w = f.press(t, m.ID, "resume", false); w.Code != http.StatusForbidden || f.now(t).Status != managed.Paused {
		t.Fatalf("Resume with a stale sign-in: %d, %s; want 403 and still paused", w.Code, f.now(t).Status)
	}
	if w = f.press(t, m.ID, "off", false); w.Code != http.StatusSeeOther {
		t.Fatalf("Turn off: %d", w.Code)
	}
	if list, _ := f.ms.List(op); len(list) != 0 {
		t.Errorf("turned off, and still listed: %+v", list)
	}
	// The conversation the page was drawn for is the one it is saved for.
	if w = f.post(t, authz.OperatorUserID, ui.ManagedPath, f.form(url.Values{"key": {"1c5d7a52-6f1e-4c39-9a3e-2d4c8b1f0e77"}}), true); w.Code != http.StatusConflict {
		t.Errorf("saved for another conversation than the page showed: %d", w.Code)
	}
	for k, v := range map[string]string{"gap": "29", "daily": "25", "prompt": " "} {
		if w = f.post(t, authz.OperatorUserID, ui.ManagedPath, f.form(url.Values{k: {v}}), true); w.Code != http.StatusBadRequest {
			t.Errorf("%s=%q: %d; want 400", k, v, w.Code)
		}
	}
}

// TestALinkOnlyFillsTheFormIn: a prefilled page shows the exact prompt under a
// warning, and changes nothing.
func TestALinkOnlyFillsTheFormIn(t *testing.T) {
	f := newManagedFixture(t)
	q := url.Values{"host": {f.host()}, "session": {"main"}, "window": {"@1"}, "prompt": {"watch <the> graphs"}, "gap": {"240"}, "daily": {"3"}}
	w := f.serve(authz.OperatorUserID, httptest.NewRequest("GET", ui.ManagedPath+"?"+q.Encode(), nil), true)
	body := w.Body.String()
	for _, want := range []string{"watch &lt;the&gt; graphs", ui.ManagedPrefilled, `value="240" selected`, `value="3"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if list, _ := f.ms.List(asUser(authz.OperatorUserID)); w.Code != http.StatusOK || len(list) != 0 {
		t.Errorf("opening a link: %d, and %d managed; want 200 and none", w.Code, len(list))
	}
}

func TestAnotherOwnersManagedSessionIsRefused(t *testing.T) {
	f := newManagedFixture(t)
	m := f.on(t, 2*time.Hour, 6)
	for _, what := range []string{"pause", "resume", "off"} {
		w := f.post(t, f.member, ui.ManagedPath+"/"+strconv.FormatInt(m.ID, 10)+"/"+what, url.Values{}, true)
		if w.Code != http.StatusNotFound {
			t.Errorf("another person's %s: %d; want 404", what, w.Code)
		}
	}
	if got := f.now(t); got.Status != managed.Active || got.Rev != m.Rev {
		t.Errorf("another person changed it: %+v", got)
	}
	w := f.serve(f.member, httptest.NewRequest("GET", ui.ManagedPath, nil), true)
	if strings.Contains(w.Body.String(), "data-managed-session=") {
		t.Error("another person's list shows it")
	}
	if _, err := f.ms.Resume(asUser(f.member), m.ID, f.clock, ""); !errors.Is(err, managed.ErrNotFound) {
		t.Errorf("another person's Resume at the store: %v", err)
	}
}

// ready is a session whose next sweep asks the chief.
func (f *managedFixture) ready(t *testing.T) managed.Session {
	t.Helper()
	m := f.on(t, 2*time.Hour, 6)
	f.stops(1)
	f.clock = f.clock.Add(16 * time.Minute)
	f.gw.set(managedReply("send", true, 0))
	return m
}

// TestARestartMidRoundSendsOnce: the round is recorded and muster stops before
// its message is written; and again after it was typed but not settled.
func TestARestartMidRoundSendsOnce(t *testing.T) {
	f := newManagedFixture(t)
	m := f.ready(t)
	yes := true
	d, ok, err := f.ms.Decide(asUser(authz.OperatorUserID), managed.Verdict{ID: m.ID, Rev: m.Rev, Streak: windowStreakKey(*f.mirror.agentState),
		Answer: managed.Answer{Decision: managed.Send, Progress: &yes, Line: "x"}, Now: f.clock})
	if err != nil || !ok || d.Round.Outcome != managed.OutQueued {
		t.Fatalf("CONTROL: the round: %+v, %v, %v", d, ok, err)
	}
	// "Restarted": two passes find the round with no message, and write one.
	f.sweep(t)
	f.sweep(t)
	var n int
	if err := f.pool.QueryRow(asUser(authz.OperatorUserID), `SELECT count(*) FROM send_queue WHERE managed_round_id = $1`, d.Round.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d messages for the round (%v); want 1", n, err)
	}
	if out := f.deliver(t); !out.Sent {
		t.Fatalf("%+v", out)
	}
	// Restarted again before the round was settled, the window not moved yet.
	for range 3 {
		f.sweep(t)
	}
	f.clock = f.clock.Add(10 * time.Minute)
	f.sweep(t)
	if len(f.typed()) != 1 || f.checks() != 0 || len(f.rounds(t)) != 1 {
		t.Fatalf("%d typed, %d checks, %d rounds; want 1, 0, 1", len(f.typed()), f.checks(), len(f.rounds(t)))
	}
	// The same idle stretch can never hold a second.
	if _, ok, err := f.ms.Decide(asUser(authz.OperatorUserID), managed.Verdict{ID: m.ID, Rev: m.Rev, Streak: d.Round.Streak,
		Answer: managed.Answer{Decision: managed.Send, Progress: &yes, Line: "x"}, Now: f.clock.Add(24 * time.Hour)}); ok || err != nil {
		t.Errorf("a second prompt in one idle stretch: recorded %v, %v", ok, err)
	}
}

// TestNothingIsTypedOnceSomethingChanged: every check of the paste gate, each
// broken alone after the prompt was queued.
func TestNothingIsTypedOnceSomethingChanged(t *testing.T) {
	op := asUser(authz.OperatorUserID)
	for name, c := range map[string]struct {
		change func(*testing.T, *managedFixture, managed.Session)
		want   string
	}{
		"another conversation in the window": {func(_ *testing.T, f *managedFixture, _ managed.Session) {
			f.state(func(st *mirror.AgentState) { st.Session = "1c5d7a52-6f1e-4c39-9a3e-2d4c8b1f0e77" })
		}, SendQueueManagedMoved},
		"a newer idle stretch": {func(_ *testing.T, f *managedFixture, _ managed.Session) { f.stops(9) }, SendQueueManagedMoved},
		"paused": {func(t *testing.T, f *managedFixture, m managed.Session) {
			if _, err := f.ms.Pause(op, m.ID, managed.PauseOwner, ""); err != nil {
				t.Fatal(err)
			}
		}, SendQueueManagedChanged},
		"turned off": {func(t *testing.T, f *managedFixture, m managed.Session) {
			if _, err := f.ms.End(op, m.ID); err != nil {
				t.Fatal(err)
			}
		}, SendQueueManagedChanged},
		"its prompt changed": {func(t *testing.T, f *managedFixture, _ managed.Session) { f.on(t, time.Hour, 6) }, SendQueueManagedChanged},
		"it asked its owner": {func(t *testing.T, f *managedFixture, _ managed.Session) {
			if _, err := f.srv.ext.Attention.Create(op, attention.New{Asker: attention.Asker{MirrorHost: f.host(), MirrorSession: nudgeSID}, Question: "Which one?"}); err != nil {
				t.Fatal(err)
			}
		}, SendQueueManagedAsked},
		"the feature off": {func(_ *testing.T, f *managedFixture, _ managed.Session) { f.srv.ext.Managed = nil }, SendQueueManagedOff},
	} {
		t.Run(name, func(t *testing.T) {
			f := newManagedFixture(t)
			m := f.ready(t)
			f.sweep(t)
			it := f.row(t)
			if why := f.srv.sendQueueManagedGate(op, it); why != "" {
				t.Fatalf("CONTROL: before the change: %q", why)
			}
			c.change(t, f, m)
			if out := f.srv.sendQueueDeliver(op, it); out.Sent || out.Detail != c.want || len(f.typed()) != 0 {
				t.Errorf("%+v, typed %q; want %q and nothing typed", out, f.typed(), c.want)
			}
		})
	}
}

// TestAConversationThatIsReplacedPausesIt: /clear puts another conversation in
// the window. One missing listing is not enough; three are.
func TestAConversationThatIsReplacedPausesIt(t *testing.T) {
	f := newManagedFixture(t)
	f.ready(t)
	f.mirror.mu.Lock()
	f.mirror.windows[0].ClaudeSession = "1c5d7a52-6f1e-4c39-9a3e-2d4c8b1f0e77"
	f.mirror.agentState.Session = f.mirror.windows[0].ClaudeSession
	f.mirror.mu.Unlock()
	f.sweep(t)
	f.sweep(t)
	if m := f.now(t); m.Status != managed.Active {
		t.Fatalf("paused after two passes: %s", m.PauseReason)
	}
	f.sweep(t)
	if m := f.now(t); m.PauseReason != managed.PauseChanged || f.checks() != 0 || len(f.typed()) != 0 {
		t.Fatalf("%q, %d checks, %q typed; want paused as changed, nothing asked or typed", m.PauseReason, f.checks(), f.typed())
	}
	if n := f.notices(t); len(n) != 1 {
		t.Errorf("told %q; want one notice", n)
	}
	// The new conversation's page offers the old prompt, and is not on.
	q := url.Values{"host": {f.host()}, "session": {"main"}, "window": {"@1"}}
	body := f.serve(authz.OperatorUserID, httptest.NewRequest("GET", ui.ManagedPath+"?"+q.Encode(), nil), true).Body.String()
	if !strings.Contains(body, managedPrompt) || !strings.Contains(body, ui.ManagedOffered) || strings.Contains(body, `id="managed-state"`) {
		t.Error("the new conversation's page does not offer the old prompt, or says it is on")
	}
}

func TestAnOfflineComputerNeverPausesIt(t *testing.T) {
	f := newManagedFixture(t)
	f.ready(t)
	f.mirror.mu.Lock()
	f.mirror.windows = nil
	f.mirror.online = false
	f.mirror.mu.Unlock()
	for range 5 {
		f.sweep(t)
	}
	if m := f.now(t); m.Status != managed.Active || m.Missed != 0 {
		t.Errorf("an offline computer: %s, %d misses; want active and none", m.Status, m.Missed)
	}
}

// TestALimitOrAnErrorIsTheOwnersToSee, and Resume carries on from that stop.
func TestALimitOrAnErrorIsTheOwnersToSee(t *testing.T) {
	for kind, want := range map[string]string{mirror.TurnErrorLimit: managed.PauseLimit, "server_error": managed.PauseError} {
		f := newManagedFixture(t)
		m := f.ready(t)
		f.state(func(st *mirror.AgentState) { st.TurnError = &mirror.TurnError{Kind: kind} })
		f.sweep(t)
		if got := f.now(t); got.PauseReason != want || f.checks() != 0 {
			t.Fatalf("%s: paused as %q with %d checks; want %q and none", kind, got.PauseReason, f.checks(), want)
		}
		if w := f.press(t, m.ID, "resume", true); w.Code != http.StatusSeeOther {
			t.Fatalf("Resume: %d", w.Code)
		}
		f.sweep(t)
		if got := f.now(t); got.Status != managed.Active || f.checks() != 1 {
			t.Errorf("%s, resumed: %s with %d checks; want active and one", kind, got.Status, f.checks())
		}
	}
}

func TestTheDailyLimitHoldsUntilTheOwnersMidnight(t *testing.T) {
	f := newManagedFixture(t)
	f.clock = managed.DayStart(f.clock, "UTC").Add(2 * time.Hour)
	f.on(t, 30*time.Minute, 2)
	f.gw.set(managedReply("send", true, 0))
	for i := int64(1); i <= 4; i++ {
		f.stops(i)
		f.clock = f.clock.Add(time.Hour)
		f.sweep(t)
		if i <= 2 {
			f.deliver(t)
			f.sweep(t)
		}
	}
	if len(f.typed()) != 2 || f.checks() != 2 {
		t.Fatalf("%d typed and %d checks on a limit of 2; want 2 and 2", len(f.typed()), f.checks())
	}
	f.clock = managed.NextDay(f.clock, "UTC").Add(-time.Minute)
	f.sweep(t)
	if f.checks() != 2 {
		t.Fatal("checked a minute before midnight")
	}
	f.clock = f.clock.Add(time.Minute)
	f.sweep(t)
	if f.checks() != 3 {
		t.Fatalf("%d checks at midnight; want the third", f.checks())
	}
}

// TestWhatTheChiefAnswersCannotSendMore: a stop pauses, a broken answer and a
// failed call send nothing and back off, a busy chief records nothing.
func TestWhatTheChiefAnswersCannotSendMore(t *testing.T) {
	f := newManagedFixture(t)
	f.ready(t)
	f.gw.set(managedReply("stop", true, 0))
	f.sweep(t)
	if m := f.now(t); m.PauseReason != managed.PauseStopped || m.PauseLine != "It says stop" || len(f.notices(t)) != 1 {
		t.Fatalf("a stop: %+v, notices %q", m, f.notices(t))
	}

	f = newManagedFixture(t)
	f.ready(t)
	f.gw.set("Sure, sending it now!")
	f.sweep(t)
	f.sweep(t)
	if f.checks() != 1 || f.now(t).FailedChecks != 1 {
		t.Fatalf("an unreadable answer: %d checks, %d failed; want one, then a pause between tries", f.checks(), f.now(t).FailedChecks)
	}
	f.clock = f.clock.Add(31 * time.Minute)
	f.gw.mu.Lock()
	f.gw.fails = 1
	f.gw.mu.Unlock()
	f.sweep(t)
	f.clock = f.clock.Add(59 * time.Minute)
	f.sweep(t)
	if f.checks() != 2 || f.now(t).FailedChecks != 2 {
		t.Fatalf("a failed call: %d checks, %d failed; want two, the next an hour later", f.checks(), f.now(t).FailedChecks)
	}
	f.clock = f.clock.Add(2 * time.Minute)
	f.gw.set(managedReply("send", true, 0))
	f.sweep(t)
	if m := f.now(t); f.checks() != 3 || m.FailedChecks != 0 || f.row(t).ID == 0 {
		t.Fatalf("a good answer after them: %d checks, %+v", f.checks(), m)
	}

	f = newManagedFixture(t)
	f.ready(t)
	if ok, _ := f.srv.turns.enterIdle(f.boss.ID); !ok {
		t.Fatal("fixture: the chief is busy")
	}
	f.sweep(t)
	if f.checks() != 0 || len(f.rounds(t)) != 0 {
		t.Errorf("a busy chief: %d checks, %d rounds; want none", f.checks(), len(f.rounds(t)))
	}
}

// TestTheSessionMovingWhileTheChiefThinksDropsTheAnswer: and an owner's Pause
// pressed meanwhile wins.
func TestTheSessionMovingWhileTheChiefThinksDropsTheAnswer(t *testing.T) {
	f := newManagedFixture(t)
	f.ready(t)
	f.gw.during = func() { f.stops(7) }
	f.sweep(t)
	if f.checks() != 1 || len(f.rounds(t)) != 0 {
		t.Fatalf("it moved on: %d checks, %d rounds; want 1 and 0", f.checks(), len(f.rounds(t)))
	}
	f = newManagedFixture(t)
	m := f.ready(t)
	f.gw.during = func() { _, _ = f.ms.Pause(asUser(authz.OperatorUserID), m.ID, managed.PauseOwner, "") }
	f.sweep(t)
	if f.checks() != 1 || len(f.rounds(t)) != 0 || f.now(t).PauseReason != managed.PauseOwner {
		t.Errorf("paused meanwhile: %d checks, %d rounds, %+v", f.checks(), len(f.rounds(t)), f.now(t))
	}
}

// TestTheLimitsHoldAgainAsARoundIsRecorded: Decide asks them itself, whatever
// the sweep read minutes before: each change alone records nothing.
func TestTheLimitsHoldAgainAsARoundIsRecorded(t *testing.T) {
	op := asUser(authz.OperatorUserID)
	yes := true
	for name, c := range map[string]struct {
		change func(*testing.T, *managedFixture, managed.Session)
		ok     bool
	}{
		"CONTROL: nothing": {func(*testing.T, *managedFixture, managed.Session) {}, true},
		"a prompt sent inside the gap": {func(t *testing.T, f *managedFixture, m managed.Session) {
			f.sentAt(t, m, "since:1", f.clock.Add(-119*time.Minute))
		}, false},
		"the day's limit reached": {func(t *testing.T, f *managedFixture, m managed.Session) {
			for i := range 6 {
				f.sentAt(t, m, "since:"+strconv.Itoa(i), managed.DayStart(f.clock, "UTC"))
			}
		}, false},
		"its settings changed": {func(t *testing.T, f *managedFixture, _ managed.Session) { f.on(t, 2*time.Hour, 6) }, false},
		"paused": {func(t *testing.T, f *managedFixture, m managed.Session) {
			if _, err := f.ms.Pause(op, m.ID, managed.PauseOwner, ""); err != nil {
				t.Fatal(err)
			}
		}, false},
		"turned off": {func(t *testing.T, f *managedFixture, m managed.Session) {
			if _, err := f.ms.End(op, m.ID); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newManagedFixture(t)
			f.clock = managed.DayStart(f.clock, "UTC").Add(5 * time.Hour)
			m := f.on(t, 2*time.Hour, 6)
			c.change(t, f, m)
			_, ok, err := f.ms.Decide(op, managed.Verdict{ID: m.ID, Rev: m.Rev, Streak: "since:99", Now: f.clock,
				Answer: managed.Answer{Decision: managed.Send, Progress: &yes, Line: "x"}})
			if err != nil || ok != c.ok {
				t.Errorf("recorded %v, %v; want %v", ok, err, c.ok)
			}
		})
	}
}

// sentAt writes a prompt already sent for m at at.
func (f *managedFixture) sentAt(t *testing.T, m managed.Session, streak string, at time.Time) {
	t.Helper()
	if _, err := f.pool.Exec(asUser(authz.OperatorUserID), `INSERT INTO managed_rounds (managed_id, rev, run, streak_key, decision, outcome, decided_at, sent_at)
		VALUES ($1, 1, 1, $2, 'send', 'sent', $3, $3)`, m.ID, streak, at); err != nil {
		t.Fatal(err)
	}
}

// TestProgressStartsTheCountAgain: two rounds with nothing new, one with, two
// without: five prompts, and it is still going.
func TestProgressStartsTheCountAgain(t *testing.T) {
	f := newManagedFixture(t)
	f.on(t, 30*time.Minute, 24)
	for i, progress := range []bool{true, false, false, true, false, false} {
		f.stops(int64(i + 1))
		f.clock = f.clock.Add(time.Hour)
		f.gw.set(managedReply("send", progress, 0))
		f.sweep(t)
		f.deliver(t)
		f.sweep(t)
	}
	if m := f.now(t); m.Status != managed.Active || m.NoProgress != 2 || len(f.typed()) != 6 {
		t.Errorf("%s, %d without progress, %d typed; want active, 2 and 6", m.Status, m.NoProgress, len(f.typed()))
	}
}

// TestCancellingAPromptPausesIt: the owner's Cancel in the queue is a no, not a
// reason to queue it again.
func TestCancellingAPromptPausesIt(t *testing.T) {
	f := newManagedFixture(t)
	f.ready(t)
	f.sweep(t)
	if _, err := f.queue.Cancel(asUser(authz.OperatorUserID), f.row(t).ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	f.clock = f.clock.Add(5 * time.Hour)
	f.sweep(t)
	if m := f.now(t); m.PauseReason != managed.PauseCancelled || f.checks() != 1 {
		t.Errorf("%q with %d checks; want paused as cancelled, and one", m.PauseReason, f.checks())
	}
}

// TestWhoSpokeLast: a session its owner wrote to last is left alone and its page
// says why; one that ended on the saved prompt with no word is still checked.
func TestWhoSpokeLast(t *testing.T) {
	f := newManagedFixture(t)
	f.ready(t)
	say := func(text string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.script = []chiefnudge.Msg{{Role: "assistant", Text: "Done."}, {Role: "user", ID: "line:9", Text: text}}
	}
	say("stop that for now")
	f.sweep(t)
	body := f.serve(authz.OperatorUserID, httptest.NewRequest("GET", ui.ManagedPath, nil), true).Body.String()
	if f.checks() != 0 || !strings.Contains(body, "Waiting: you wrote to it last") {
		t.Errorf("its owner spoke last: %d checks; want none, and the list to say why", f.checks())
	}
	say(managed.PasteText(managedPrompt))
	f.sweep(t)
	if f.checks() != 1 {
		t.Errorf("it ended on the saved prompt: %d checks; want 1", f.checks())
	}
}

// TestAPromptThatStartsNothingComesToTheOwner: sent, and the session never
// began a turn on it.
func TestAPromptThatStartsNothingComesToTheOwner(t *testing.T) {
	f := newManagedFixture(t)
	f.ready(t)
	f.sweep(t)
	f.deliver(t)
	f.sweep(t)
	f.clock = f.clock.Add(2*time.Hour + time.Minute)
	f.sweep(t)
	if m := f.now(t); m.PauseReason != managed.PauseStopped || f.checks() != 1 || len(f.typed()) != 1 {
		t.Errorf("%q, %d checks, %d typed; want paused, 1 and 1", m.PauseReason, f.checks(), len(f.typed()))
	}
}

// TestAWaitIsBoundedInAll: the chief says wait for ever; after 3 days on one
// message the owner is told.
func TestAWaitIsBoundedInAll(t *testing.T) {
	f := newManagedFixture(t)
	f.ready(t)
	f.gw.set(managedReply("wait", true, 100000))
	start := f.clock
	for i := 0; i < 10 && f.now(t).Status == managed.Active; i++ {
		f.sweep(t)
		f.clock = f.clock.Add(24*time.Hour + time.Second)
	}
	if m := f.now(t); m.PauseReason != managed.PauseWaited || f.checks() != 4 || f.clock.Sub(start) > 5*24*time.Hour {
		t.Errorf("%q after %d checks and %v; want paused as waited, at the fourth", m.PauseReason, f.checks(), f.clock.Sub(start))
	}
}

// TestAManagedSessionIsNotNudgedOrMarked: while it is on, the nudge sweep and
// the push rule leave its ordinary stop alone; paused, it is ordinary again.
func TestAManagedSessionIsNotNudgedOrMarked(t *testing.T) {
	f := newManagedFixture(t)
	m := f.on(t, 2*time.Hour, 6)
	f.idle(20 * time.Minute)
	if n := f.pass(t); n != 0 || f.checks() != 0 {
		t.Fatalf("a managed session was put to the nudge sweep: %d decided, %d checks", n, f.checks())
	}
	card := []ui.MirrorCardView{{FocusKey: nudgeSID}, {FocusKey: "other"}, {FocusKey: nudgeSID, Owner: 99}}
	f.srv.markStalled(asUser(authz.OperatorUserID), nil, card)
	if card[0].Managed != "active" || card[1].Managed != "" || card[2].Managed != "" {
		t.Errorf("marks %q %q %q; want only the owner's own session marked", card[0].Managed, card[1].Managed, card[2].Managed)
	}
	if _, err := f.ms.Pause(asUser(authz.OperatorUserID), m.ID, managed.PauseOwner, ""); err != nil {
		t.Fatal(err)
	}
	if n := f.pass(t); n != 1 {
		t.Errorf("CONTROL: paused, the nudge sweep decided %d; want 1", n)
	}
}

func TestAManagedStopIsQuietUnlessItNeedsYou(t *testing.T) {
	base := episodeFacts{Managed: true, Classified: true, Stalled: true, Now: time.Now()}
	with := func(mut func(*episodeFacts)) string { f := base; mut(&f); return episodeVerdict(f) }
	for name, c := range map[string][2]string{
		"between rounds":         {with(func(*episodeFacts) {}), sessionstate.QuietManaged},
		"it asked":               {with(func(f *episodeFacts) { f.Asked, f.Stalled = true, false }), verdictPush},
		"a prompt on its screen": {with(func(f *episodeFacts) { f.Waiting = true }), verdictPush},
		"the classifier failed":  {with(func(f *episodeFacts) { f.Asked = true }), verdictPush},
		"not read yet":           {with(func(f *episodeFacts) { f.Asked, f.Classified = true, false }), verdictHold},
		"never read":             {with(func(f *episodeFacts) { f.Asked, f.Classified, f.OpenFor = true, false, episodeChiefWait }), verdictPush},
		"CONTROL: not managed":   {with(func(f *episodeFacts) { f.Managed = false }), verdictStalled},
	} {
		if c[0] != c[1] {
			t.Errorf("%s: %q; want %q", name, c[0], c[1])
		}
	}
}

// TestASavedPromptIsNeverTheOwnersWord: a nudge cannot quote it, by its row and
// by its label.
func TestASavedPromptIsNeverTheOwnersWord(t *testing.T) {
	f := newManagedFixture(t)
	f.ready(t)
	f.sweep(t)
	bodies, err := f.queue.InjectedBodies(asUser(authz.OperatorUserID), time.Now().Add(-time.Hour), 10)
	if err != nil || len(bodies) != 1 || bodies[0] != managed.PasteText(managedPrompt) {
		t.Fatalf("injected bodies %q, %v", bodies, err)
	}
	msgs := []chiefnudge.Msg{{Role: "user", ID: "line:1", At: time.Now(), Text: managed.PasteText(managedPrompt)}}
	if got := chiefnudge.OwnerMessages(msgs, nil, nudgeInjectedPrefixes, time.Time{}, false); len(got) != 0 {
		t.Errorf("a saved prompt reads as the owner's: %+v", got)
	}
}

// TestASignOutEverywhereEndsIt: a prompt saved under a sign-in that a later
// sign-out everywhere revoked is neither checked nor sent.
func TestASignOutEverywhereEndsIt(t *testing.T) {
	f := newManagedFixture(t)
	f.ready(t)
	store := users.NewPG(f.pool)
	f.srv.gt = &gotrueState{GoTrueAuth: GoTrueAuth{Users: store}, now: time.Now}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `UPDATE users SET signed_out_at = NULL WHERE id = $1`, authz.OperatorUserID)
	})
	if _, err := store.RecordSignOutEverywhere(asUser(authz.OperatorUserID), authz.OperatorUserID); err != nil {
		t.Fatal(err)
	}
	f.sweep(t)
	if m := f.now(t); m.PauseReason != managed.PauseSignedOut || f.checks() != 0 || len(f.rounds(t)) != 0 {
		t.Errorf("%q, %d checks, %d rounds; want paused as signed_out, and none", m.PauseReason, f.checks(), len(f.rounds(t)))
	}
}

// TestTheRegisteredRoutesAskForAFreshSignIn drives the routes as the server
// registers them, with a real session cookie: a stale one is refused at both
// gates, a fresh one gets past, and Pause asks for none.
func TestTheRegisteredRoutesAskForAFreshSignIn(t *testing.T) {
	s, h, _, _ := freshGateServer(t)
	stale := passwordCookie(s, time.Now().Add(-stepup.Window()-time.Minute))
	for path, gated := range map[string]bool{ui.ManagedPath: true, ui.ManagedPath + "/7/resume": true, ui.ManagedPath + "/7/pause": false, ui.ManagedPath + "/7/off": false} {
		if got := do(h, http.MethodPost, path, url.Values{}, stale).Header().Get("X-Muster-Step-Up") != ""; got != gated {
			t.Errorf("POST %s on a stale sign-in: asks for a step-up %v; want %v", path, got, gated)
		}
		if w := do(h, http.MethodPost, path, url.Values{}, passwordCookie(s, time.Now())); w.Header().Get("X-Muster-Step-Up") != "" {
			t.Errorf("CONTROL: POST %s on a fresh sign-in was refused", path)
		}
		if w := do(h, http.MethodPost, path, url.Values{}); w.Code != http.StatusUnauthorized && w.Code != http.StatusSeeOther {
			t.Errorf("POST %s with no session: %d; want it refused", path, w.Code)
		}
	}
}

func TestTheQueuedPromptCarriesTheSignInItWasSavedUnder(t *testing.T) {
	f := newManagedFixture(t)
	m := f.ready(t)
	f.sweep(t)
	it := f.row(t)
	if !it.StepUpAt.Equal(m.AuthorizedAt) || it.AgentSession != nudgeSID {
		t.Errorf("queued under %v for %q; want %v, %q", it.StepUpAt, it.AgentSession, m.AuthorizedAt, nudgeSID)
	}
	if _, err := f.queue.Hold(asUser(authz.OperatorUserID), it.ID); !errors.Is(err, sendqueue.ErrNudgeNotEditable) {
		t.Errorf("a saved prompt was opened for editing: %v", err)
	}
}

// TestOnlyTheOwnersPagesTurnManagingOn: no tool the chief, an agent or a session
// is offered names managed sessions.
func TestOnlyTheOwnersPagesTurnManagingOn(t *testing.T) {
	var calls []string
	for c := range storeCalls(t, "Managed") {
		if strings.HasSuffix(c, ":Save") || strings.HasSuffix(c, ":Resume") {
			calls = append(calls, c)
		}
	}
	sort.Strings(calls)
	want := "[managed_sessions_ui.go:handleManagedResume:Resume managed_sessions_ui.go:handleManagedSave:Save]"
	if got := fmt.Sprint(calls); got != want {
		t.Errorf("callers that turn managing on: %s; want %s", got, want)
	}
}
