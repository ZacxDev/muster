package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/prroute"
	"github.com/ZacxDev/muster/internal/sendqueue"
)

// STARTING, REOPENING, ROUTING INTO AND NUDGING A Codex OR opencode SESSION
// (docs/design/codex-first-class.md, phase 5), server half, over a real Postgres.

// TestAnAgentIsStartedOnCodexWithNoModel: on a host that offers it, and only there; the
// host is sent no model and rules that work with or without muster's tools.
func TestAnAgentIsStartedOnCodexWithNoModel(t *testing.T) {
	f := newOCHostFixture(t)
	f.m.hosts = append(f.m.hosts, ocHost("host-golf", "claude", "codex"))
	f.ownerTurn(t, f.chief, f.owner, "Start it mirrored on host-golf with Codex.")
	for _, c := range []struct{ target, model, want string }{
		{"host/host-golf/codex", "qwen/qwen3-coder", "this target takes its model from its own configuration"},
		{"host/host-bravo/codex", "", `host "host-bravo" does not offer codex`}, // an older host
	} {
		if got := errorText(t, f.callRaw(f.chief, agentDispatchTool, ocCall(c.target, c.model, "cx-refused", true))); got != c.want {
			t.Errorf("%s with model %q: %q, want %q", c.target, c.model, got, c.want)
		}
	}
	if len(f.m.spawnCalls()) != 0 {
		t.Fatal("a refused start reached a host")
	}
	id := hostDispatchIDOf(t, f.callRaw(f.chief, agentDispatchTool, ocCall("host/host-golf/codex", "", "cx-1", true)))
	calls := f.m.spawnCalls()
	if len(calls) != 1 || calls[0].host != "host-golf" || calls[0].req.Runtime != "codex" || calls[0].req.Model != "" {
		t.Fatalf("the host was sent %+v", calls)
	}
	for _, want := range []string{"What you ask before is set on this machine", "agent_report_done", "If this session has no muster tools",
		"exactly: MUSTER-DONE: <a one-line summary>"} {
		if !strings.Contains(calls[0].req.Prompt, want) {
			t.Errorf("its first message lacks %q", want)
		}
	}
	if strings.Contains(calls[0].req.Prompt, "You run without permission prompts") {
		t.Error("it is told what only Claude Code does")
	}
	if r := f.row(t, id); r.Runtime != "codex" || r.Model != "" {
		t.Errorf("the row: %+v", r)
	}
	// The runtime left to the owner: Codex is offered beside Claude.
	f.ownerTurn(t, f.chief, f.owner, "Start a mirrored agent on host-golf.")
	f.callRaw(f.chief, agentDispatchTool, hostCall("host/host-golf/?", "cx-card", true))
	if cs := f.cards(t); len(cs) != 1 || strings.Join(cs[0].Options, "|") != "Claude (Claude Code)|Codex" {
		t.Errorf("the card: %+v", cs)
	}
}

// TestACodexDispatchTakesItsSessionFromItsOwnWindow: the host's answer may come before
// Codex has a conversation. The row then takes the one its own window first shows,
// never one from another window that carries its tag, and keeps it. From then on that
// session is one muster started, whatever its window's tag says; and its last reply
// tells the owner how it ended.
func TestACodexDispatchTakesItsSessionFromItsOwnWindow(t *testing.T) {
	f := newHostOutcomeFixture(t)
	f.m.hosts = append(f.m.hosts, ocHost("host-golf", "codex"))
	f.m.reply = func(_ string, dispatch int64, _ mirror.AgentSpawnReq) (mirror.AgentSpawned, error) {
		// Before the host's answer: another window with the tag, a conversation in it.
		f.srv.reconcileListing(context.Background(), f.owner, "host-golf", []mirror.Window{{Session: "agents", ID: "@900", Runtime: "codex",
			AgentSession: cxOther, Dispatch: dispatch, Status: "idle"}}, time.Now())
		return mirror.AgentSpawned{Session: "agents", Window: "@" + strconv.FormatInt(dispatch, 10), Worktree: "/w/cx", Branch: "muster/cx"}, nil
	}
	f.ownerTurn(t, f.chief, f.owner, "Do it mirrored on host-golf with Codex.")
	id := hostDispatchIDOf(t, f.callRaw(f.chief, agentDispatchTool, ocCall("host/host-golf/codex", "", "cx-late", true)))
	own := mirror.Window{Session: "agents", ID: "@" + strconv.FormatInt(id, 10), Runtime: "codex", Dispatch: id}
	forged := own
	forged.ID, forged.AgentSession, forged.Status = "@900", cxOther, "idle"
	list := func(ws ...mirror.Window) {
		f.listOn("host-golf", ws...)
		f.srv.reconcileListing(context.Background(), f.owner, "host-golf", ws, time.Now())
	}
	list(forged, own)
	if r := f.row(t, id); r.Status != plugins.HostDispatchRunning || r.AgentSession != "" {
		t.Fatalf("at its startup screen: %+v", r)
	}
	for window, wait := range map[string]bool{own.ID: true, forged.ID: false} {
		got := f.srv.toolHostReportDone(f.asOwner, "host-golf", cxHere, window, `{"summary":"x"}`)
		if strings.Contains(got, "try again in a few seconds") != wait || strings.Contains(got, `"ok":true`) {
			t.Errorf("a done from window %s before its row names a session: %s", window, got)
		}
	}
	own.AgentSession, own.Status, own.StatusSince, own.AgentBind = cxHere, "busy", 5, "verified"
	list(forged, own)
	if r := f.row(t, id); r.AgentSession != cxHere {
		t.Fatalf("its session is %q", r.AgentSession)
	}
	// Neither a late copy of the host's answer nor another conversation in the window
	// changes it.
	f.srv.applySpawnReply(context.Background(), f.owner, "host-golf", mirror.Msg{Type: mirror.TypeAgentSpawned, Dispatch: id,
		Spawned: &mirror.AgentSpawned{Session: "agents", Window: own.ID, Worktree: "/w/cx", Branch: "muster/cx"}})
	moved := own
	moved.AgentSession = cxOther
	list(moved)
	if r := f.row(t, id); r.AgentSession != cxHere {
		t.Fatalf("its session became %q", r.AgentSession)
	}
	untagged := own
	untagged.Dispatch = 0
	list(untagged)
	c := toolCaller{mirrorWindow: own.ID}
	c.asker.MirrorHost, c.asker.MirrorSession = "host-golf", "codex:"+cxHere
	if why := f.srv.ownersOwnSession(f.asOwner, c); why != ownerAuthoritySpawned {
		t.Errorf("a session muster started, its tag cleared: %q", why)
	}
	list(own)
	f.snap(f.owner, "host-golf", busy(own), nil)
	ws, oc := f.idleWith(own, "turn-1", "All done.", "MUSTER-DONE: fixed the typo")
	f.snap(f.owner, "host-golf", ws, oc)
	if r := f.row(t, id); r.DoneAt.IsZero() || r.DoneSummary != "fixed the typo" {
		t.Fatalf("its end: %+v", r)
	}
	if ps := f.pushes(id); len(ps) != 1 || !strings.Contains(ps[0].Title, "Codex") {
		t.Errorf("the owner was told %+v", ps)
	}
	f.snap(f.owner, "host-golf", busy(own), nil)
	ws, oc = f.idleWith(own, "turn-2", "Which branch?")
	f.snap(f.owner, "host-golf", ws, oc)
	if r := f.row(t, id); !r.DoneAt.IsZero() || r.WaitingLine != "Which branch?" {
		t.Fatalf("its next turn: %+v", r)
	}
}

// TestTwoForgedListingsGiveADispatchNoSession: another window with a dispatch's tag,
// listed alone twice before the host answers, gives the row its window but never its
// session; the answer then names the window, and the row takes that one's. So does an
// answer that says only that the window is not listed yet. The owner's notice of a
// started Codex says it was started.
func TestTwoForgedListingsGiveADispatchNoSession(t *testing.T) {
	for _, late := range []bool{false, true} {
		f := newHostOutcomeFixture(t)
		f.m.hosts = append(f.m.hosts, ocHost("host-golf", "codex"))
		win := func(id, session string, dispatch int64) mirror.Window {
			return mirror.Window{Session: "agents", ID: id, Runtime: "codex", AgentSession: session, AgentBind: "verified", Dispatch: dispatch, Status: "idle"}
		}
		f.m.reply = func(_ string, dispatch int64, _ mirror.AgentSpawnReq) (mirror.AgentSpawned, error) {
			for range 2 {
				f.srv.reconcileListing(context.Background(), f.owner, "host-golf", []mirror.Window{win("@900", cxOther, dispatch)}, time.Now())
			}
			w := mirror.AgentSpawned{Session: "agents", Window: "@" + strconv.FormatInt(dispatch, 10), Worktree: "/w/cx", Branch: "muster/cx"}
			if late {
				f.srv.applySpawnReply(context.Background(), f.owner, "host-golf", mirror.Msg{Type: mirror.TypeAgentSpawned, Dispatch: dispatch,
					Refusal: mirror.SpawnNotListed, Error: "not yet", Spawned: &w})
				return mirror.AgentSpawned{}, &mirror.SpawnRefusedError{Code: mirror.SpawnNotListed, Detail: "not yet"}
			}
			return w, nil
		}
		f.ownerTurn(t, f.chief, f.owner, "Do it mirrored on host-golf with Codex.")
		f.callRaw(f.chief, agentDispatchTool, ocCall("host/host-golf/codex", "", "cx-forged", true))
		calls := f.m.spawnCalls()
		id := calls[len(calls)-1].dispatch
		own := "@" + strconv.FormatInt(id, 10)
		if r := f.row(t, id); r.AgentSession != "" || r.Window != own {
			t.Fatalf("late %v: after the forged listings and the answer: window %q, session %q", late, r.Window, r.AgentSession)
		}
		f.listOn("host-golf", win("@900", cxOther, id), win(own, cxHere, id))
		f.srv.reconcileListing(context.Background(), f.owner, "host-golf", []mirror.Window{win("@900", cxOther, id), win(own, cxHere, id)}, time.Now())
		if r := f.row(t, id); r.AgentSession != cxHere {
			t.Fatalf("late %v: its session is %q", late, r.AgentSession)
		}
		c := toolCaller{mirrorWindow: own}
		c.asker.MirrorHost, c.asker.MirrorSession = "host-golf", "codex:"+cxHere
		if n, ok := f.srv.notifySenderOf(f.asOwner, c); !ok || n.kind != notifyKindSpawned {
			t.Errorf("late %v: its notices are from %+v", late, n)
		}
	}
}

// TestAStartedCodexHasNoneOfItsOwnersPowers: every tool that acts for the owner refuses
// a Codex muster started, and files no card, by each of the three things that say so
// alone: its window's tag, muster's record of the window, muster's record of the
// session. The owner's own Codex beside it is not refused that way.
func TestAStartedCodexHasNoneOfItsOwnersPowers(t *testing.T) {
	const refused = "a session muster started for the chief cannot use it"
	tools := []string{"attention_answer", "connector_request_decide", "plugin_draft_decide", "agent_destroy", "dispatch_approve", "route_reply",
		"plugin_message_route", "plugin_request_decide", "plugin_outbound_batch_decide", "officer_item_enqueue", "plugin_content_set_decide",
		"session_route", "chief_restart", "plugin_draft_retry", "plugin_content_entry_veto", "plugin_content_set_suspend", "plugin_content_template_suspend"}
	f := newHostOutcomeFixture(t)
	f.m.hosts = append(f.m.hosts, ocHost("host-golf", "codex"))
	f.m.reply = func(_ string, dispatch int64, _ mirror.AgentSpawnReq) (mirror.AgentSpawned, error) {
		return mirror.AgentSpawned{Session: "agents", Window: "@" + strconv.FormatInt(dispatch, 10), Worktree: "/w/cx", Branch: "muster/cx"}, nil
	}
	f.ownerTurn(t, f.chief, f.owner, "Do it mirrored on host-golf with Codex.")
	id := hostDispatchIDOf(t, f.callRaw(f.chief, agentDispatchTool, ocCall("host/host-golf/codex", "", "cx-powers", true)))
	win := func(id, session string, dispatch int64) mirror.Window {
		return mirror.Window{Session: "agents", ID: id, Runtime: "codex", AgentSession: session, AgentBind: "verified", Dispatch: dispatch, Status: "idle"}
	}
	started := "@" + strconv.FormatInt(id, 10)
	check := func(name string, w mirror.Window, want bool) {
		t.Helper()
		f.listOn("host-golf", w)
		c := toolCaller{mirrorWindow: w.ID}
		c.asker.MirrorHost, c.asker.MirrorSession = "host-golf", "codex:"+w.AgentSession
		for _, tool := range tools {
			out, held := f.srv.hostStepUpGate(f.asOwner, "host-golf", c, tool, `{"id":1}`)
			if !held || strings.Contains(out, refused) != want {
				t.Errorf("%s: %s answered %q (held %v)", name, tool, out, held)
			}
		}
	}
	check("the owner's own", win("@901", cxOther, 0), false)
	check("by its window's tag", win("@902", cxOther, id), true)
	check("by the record of its window", win(started, cxOther, 0), true)
	named := win(started, cxHere, id)
	f.listOn("host-golf", named)
	f.srv.reconcileListing(context.Background(), f.owner, "host-golf", []mirror.Window{named}, time.Now())
	if r := f.row(t, id); r.AgentSession != cxHere {
		t.Fatalf("its session is %q", r.AgentSession)
	}
	check("by the record of its session", win("@903", cxHere, 0), true)
	// Reopened, and muster never had its host's answer: no record, no tag.
	reopened := win("@904", "01900000-0000-7000-8000-00000000fa11", 0)
	check("unknown to muster", reopened, false)
	reopened.Started = true
	check("by the directory it works in", reopened, true)
}

// TestATurnThatEndsBeforeItsDispatchRunsIsRecorded: the host's snapshot of a first turn
// already over comes before the listing hook has the row running, and is the last word
// an idle window sends.
func TestATurnThatEndsBeforeItsDispatchRunsIsRecorded(t *testing.T) {
	// The listing may show the session before the host's answer names it, or not.
	for _, listed := range []string{cxHere, ""} {
		t.Run("listed with "+strconv.Quote(listed), func(t *testing.T) { endsAtOnce(t, listed, false) })
	}
	t.Run("listed after the answer", func(t *testing.T) { endsAtOnce(t, cxHere, true) })
}

func endsAtOnce(t *testing.T, listed string, after bool) {
	f := newHostOutcomeFixture(t)
	f.m.hosts = append(f.m.hosts, ocHost("host-golf", "codex"))
	var listing func()
	f.m.reply = func(_ string, dispatch int64, _ mirror.AgentSpawnReq) (mirror.AgentSpawned, error) {
		w := mirror.Window{Session: "agents", ID: "@" + strconv.FormatInt(dispatch, 10), Runtime: "codex", AgentSession: cxHere, Dispatch: dispatch}
		ws, oc := f.idleWith(w, "turn-1", "MUSTER-DONE: quick")
		f.snap(f.owner, "host-golf", ws, oc)
		w.AgentSession = listed
		listing = func() {
			f.srv.reconcileListing(context.Background(), f.owner, "host-golf", []mirror.Window{w}, time.Now())
		}
		if !after {
			listing()
		}
		return mirror.AgentSpawned{Session: "agents", Window: w.ID, Worktree: "/w/cx", Branch: "muster/cx", AgentSession: cxHere}, nil
	}
	f.ownerTurn(t, f.chief, f.owner, "Do it mirrored on host-golf with Codex.")
	id := hostDispatchIDOf(t, f.callRaw(f.chief, agentDispatchTool, ocCall("host/host-golf/codex", "", "cx-quick", true)))
	if after {
		listing()
	}
	if r := f.row(t, id); r.DoneSummary != "quick" {
		t.Fatalf("its end is lost: %+v", r)
	}
	if ps := f.pushes(id); len(ps) != 1 {
		t.Errorf("the owner was told %d times", len(ps))
	}
}

// TestAnOpenCodeTurnThatEndsBeforeItsSessionIsRecorded: its row runs by the listing, and
// has its session only with the host's answer, after the last snapshot.
func TestAnOpenCodeTurnThatEndsBeforeItsSessionIsRecorded(t *testing.T) {
	f := newHostOutcomeFixture(t)
	f.m.reply = func(_ string, dispatch int64, _ mirror.AgentSpawnReq) (mirror.AgentSpawned, error) {
		w := mirror.Window{Session: "agents", ID: "@" + strconv.FormatInt(dispatch, 10), Runtime: "opencode", AgentSend: true,
			AgentSession: ocOutcomeSID, Dispatch: dispatch}
		ws, oc := f.idleWith(w, "msg_1", "MUSTER-DONE: quick")
		f.srv.reconcileListing(context.Background(), f.owner, "host-echo", ws, time.Now())
		f.snap(f.owner, "host-echo", ws, oc)
		return mirror.AgentSpawned{Session: "agents", Window: w.ID, Worktree: "/w/oc", Branch: "muster/oc", AgentSession: ocOutcomeSID}, nil
	}
	f.ownerTurn(t, f.chief, f.owner, "Do it mirrored on host-echo with qwen.")
	id := hostDispatchIDOf(t, f.callRaw(f.chief, agentDispatchTool, ocCall("host/host-echo/opencode", "qwen/qwen3-coder", "oc-quick", true)))
	if r := f.row(t, id); r.DoneSummary != "quick" {
		t.Fatalf("its end is lost: %+v", r)
	}
}

// TestADoneItsSessionReportedIsNotUndoneByItsReply: Codex with muster's tools says it
// with agent_report_done; the rest of that turn, and a last reply without the done
// line, change nothing and tell nobody twice. The next turn counts again.
func TestADoneItsSessionReportedIsNotUndoneByItsReply(t *testing.T) {
	f := newHostOutcomeFixture(t)
	id, w := f.startOC(t, "oc-tool", ocOutcomeSID)
	if ok, err := f.plugins.MarkHostDispatchDone(f.asOwner, id, "host-echo", ocOutcomeSID, "typo fixed"); err != nil || !ok {
		t.Fatalf("%v, %v", ok, err)
	}
	is := func(when, done, waiting string) {
		t.Helper()
		if r := f.row(t, id); r.DoneSummary != done || r.WaitingLine != waiting || r.DoneAt.IsZero() == (done != "") {
			t.Fatalf("%s: %+v", when, r)
		}
	}
	f.snap(f.owner, "host-echo", busy(w), nil)
	is("the turn goes on", "typo fixed", "")
	ws, oc := f.idleWith(w, "msg_1", "That is all.")
	f.snap(f.owner, "host-echo", ws, oc)
	f.snap(f.owner, "host-echo", ws, oc)
	is("it ended without the line", "typo fixed", "")
	if ps := f.pushes(id); len(ps) != 0 {
		t.Errorf("the reply told the owner again: %+v", ps)
	}
	f.snap(f.owner, "host-echo", busy(w), nil)
	is("a later turn", "", "")
	ws, oc = f.idleWith(w, "msg_2", "Which one?")
	f.snap(f.owner, "host-echo", ws, oc)
	is("its end", "", "Which one?")
}

// TestAForwardToACodexAgentNamesItsSession: Codex's gated send takes no message that
// names none.
func TestAForwardToACodexAgentNamesItsSession(t *testing.T) {
	f := newOCHostFixture(t)
	for runtime, want := range map[string]string{"codex": cxHere, "opencode": cxHere, "claude": ""} {
		it, err := func() (sendqueue.Item, error) {
			q := &recordingQueue{}
			f.srv.ext.SendQueue = q
			_, err := f.srv.queueChiefForward(f.asOwner, plugins.HostDispatch{ID: 3, Host: "host-golf", Runtime: runtime, Window: "@3", AgentSession: cxHere}, "x", 0)
			return q.got, err
		}()
		if err != nil || it.AgentSession != want || it.ChiefForwardDispatch != 3 {
			t.Errorf("%s: %+v, %v; want session %q", runtime, it, err, want)
		}
	}
}

// recordingQueue keeps what it was asked to queue.
type recordingQueue struct {
	SendQueue
	got sendqueue.Item
}

func (q *recordingQueue) Enqueue(_ context.Context, it sendqueue.Item) (sendqueue.Item, error) {
	q.got = it
	return it, nil
}

// TestATaskPageStartsWhatEachHostOffers: Codex with no model, whatever the form's field
// holds; opencode only with one, asked for in plain words. The browser's own door and
// held start, as for Claude Code.
func TestATaskPageStartsWhatEachHostOffers(t *testing.T) {
	h, m := newHoldHostFixture(t)
	builder := spawnableHost("builder", true)
	builder.AgentSpawn = []string{"claude", "codex", "opencode"}
	m.extra = []mirror.HostView{builder}
	n, err := h.notes.Create(h.asOwner, notes.Note{Title: "fix it", Body: "the typo", Status: notes.StatusOpen, Repo: "acme/widgets", Model: "openrouter/acme/task-model"})
	if err != nil {
		t.Fatal(err)
	}
	v := h.srv.taskStartAgentView(h.asOwner, n, false)
	if v == nil {
		t.Fatal("the form is not offered")
	}
	got := map[string]string{}
	for _, x := range v.Targets {
		if strings.HasPrefix(x.Value, "host/") {
			got[x.Value] = x.Label + " " + strconv.FormatBool(x.NeedsModel)
		}
	}
	for value, want := range map[string]string{"host/builder/claude": "Claude Code on builder false", "host/builder/codex": "Codex on builder false",
		"host/builder/opencode": "opencode on builder true"} {
		if got[value] != want {
			t.Errorf("%s is offered as %q, want %q", value, got[value], want)
		}
	}
	w := startAgentPost(h, h.owner, n.ID, time.Now(), url.Values{"target": {"host/builder/opencode"}, "model": {"no such shape"}})
	if !strings.Contains(w.Body.String(), "Name the AI model for opencode") || len(m.spawnCalls()) != 0 {
		t.Fatalf("opencode with no usable model: %d calls, %s", len(m.spawnCalls()), w.Body)
	}
	w = startAgentPost(h, h.owner, n.ID, time.Now(), url.Values{"target": {"host/builder/codex"}, "model": {"openrouter/acme/task-model"}})
	calls := m.spawnCalls()
	if w.Code != http.StatusOK || len(calls) != 1 || calls[0].req.Runtime != "codex" || calls[0].req.Model != "" || calls[0].req.Repo != "acme/widgets" {
		t.Fatalf("Codex: %d, %+v: %s", w.Code, calls, w.Body)
	}
	if !strings.Contains(calls[0].req.Prompt, "MUSTER-DONE:") || !strings.Contains(calls[0].req.Prompt, "in muster (the task's page") {
		t.Errorf("its first message: %s", calls[0].req.Prompt)
	}
	n2, err := h.notes.Create(h.asOwner, notes.Note{Title: "fix it too", Body: "the other", Status: notes.StatusOpen, Repo: "acme/widgets"})
	if err != nil {
		t.Fatal(err)
	}
	startAgentPost(h, h.owner, n2.ID, time.Now(), url.Values{"target": {"host/builder/opencode"}, "model": {"openrouter/acme/model-a"}})
	if calls = m.spawnCalls(); len(calls) != 2 || calls[1].req.Runtime != "opencode" || calls[1].req.Model != "openrouter/acme/model-a" {
		t.Fatalf("opencode: %+v", calls)
	}
}

// prCreatedIn is a report that a session opened pull request n of repo.
func prCreatedIn(repo string, n int64) prroute.Signal {
	return prroute.Signal{Kind: prroute.KindPRCreate, Repo: repo, PR: n}
}

// runs makes window @4 a window of runtime, and what its host says of it.
func (f *routeFixture) runs(runtime string, sends bool) {
	f.mirror.set(func(m *routeMirror) { m.runtime, m.sends, m.claudeSession = runtime, sends, cxHere })
}

// routeText is route_to_session's answer for the owner's typed request to subject.
func (f *routeFixture) routeText(t *testing.T, c plugins.Message, key string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(f.srv.AgentToolDispatch(f.asOwner, f.chief)("route_to_session", routeArgs(c, "mirror:"+key))), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAMessageIsRoutedIntoACodexOrOpenCodeSessionAndAnswered: found by the pull request
// it opened, queued for exactly that session as outside text, answered with route_reply
// by that session alone; and refused, with the reason, where the host does not send.
func TestAMessageIsRoutedIntoACodexOrOpenCodeSessionAndAnswered(t *testing.T) {
	for _, runtime := range []string{"codex", "opencode"} {
		t.Run(runtime, func(t *testing.T) {
			f := newRouteFixture(t)
			tok := f.withRouteReply(t)
			key := runtime + ":" + cxHere
			f.runs(runtime, true)
			authored := func() {
				if _, err := f.plugins.RecordPRSession(f.asOwner, key, "tower", prCreatedIn(routeFixtureRepo, routeFixturePR)); err != nil {
					t.Fatal(err)
				}
			}
			m := f.deliveredMessage(t, f.owner, f.chief.ID, "rt-"+runtime)
			authored()
			out := f.routeText(t, m, key)
			id, _ := out["route_id"].(string)
			if !plugins.ValidRouteID(id) {
				t.Fatalf("routed: %v", out)
			}
			items := f.queued(t)
			if len(items) != 1 || items[0].AgentSession != cxHere || items[0].RouteID != id ||
				!strings.Contains(items[0].Body, "UNTRUSTED external message") || !strings.Contains(items[0].Body, "<<<routed-message untrusted nonce=") {
				t.Fatalf("queued: %+v", items)
			}
			if why := f.srv.sendQueueRoutedGate(f.asOwner, items[0]); why != "" {
				t.Fatalf("its delivery is refused: %s", why)
			}
			ask := func(session, id string) (string, bool) {
				w := f.call(t, http.MethodPost, "/mirror/mcp", strings.NewReader(mcpToolCall("route_reply", map[string]any{"route_id": id, "body": "Noon works."})),
					map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + tok, "X-Muster-Client": runtime, "X-Muster-Agent-Session": session})
				var r mcpReply
				if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || r.Error != nil {
					t.Fatalf("route_reply: %d %s", w.Code, w.Body)
				}
				return toolText(t, &r)
			}
			// The answer would leave muster, or its approval is the owner's: the tap the
			// owner asked for of these runtimes stands (session_tap.go).
			if text, _ := ask(key, id); strings.Contains(text, `"draft_id"`) {
				t.Fatalf("an answer to an outside sender went without the owner's tap: %s", text)
			}
			// One that stays with the owner's own sessions needs none, whoever could give it.
			own, _, refused := f.srv.routeItem(f.asOwner, 0, f.owner, routedItem{req: &routedRequest{text: "Status?", timeout: time.Hour,
				from: &routeSender{host: "tower", session: otherRouteSID}, batchID: plugins.NewBatchID()}}, focus.MirrorSubject(key), plugins.RouteOrigin{Via: plugins.RouteViaMCP})
			if refused != "" {
				t.Fatal(refused)
			}
			if text, isErr := ask(key, own.RouteID); isErr {
				t.Fatalf("its answer to another of the owner's sessions: %s", text)
			}
			// Behind it, only the session it was sent to.
			c := toolCaller{mirrorWindow: "@4"}
			c.asker.MirrorHost, c.asker.MirrorSession = "tower", key
			other := c
			other.asker.MirrorSession = runtime + ":" + cxOther
			args := `{"route_id":"` + id + `","body":"Noon works."}`
			if got := f.srv.toolRouteReply(f.asOwner, other, args); !strings.Contains(got, "was not routed to this session") {
				t.Fatalf("another session's answer: %s", got)
			}
			if got := f.srv.toolRouteReply(f.asOwner, c, args); !strings.Contains(got, `"draft_id"`) {
				t.Fatalf("its answer: %s", got)
			}
			// The window moved on to another conversation: the message is not for it.
			m2 := f.deliveredMessage(t, f.owner, f.chief.ID, "rt2-"+runtime)
			authored()
			if out := f.routeText(t, m2, key); out["route_id"] == nil {
				t.Fatalf("routed: %v", out)
			}
			items = f.queued(t)
			f.mirror.set(func(m *routeMirror) { m.claudeSession = cxOther })
			if why := f.srv.sendQueueRoutedGate(f.asOwner, items[len(items)-1]); why != SendQueueRouteMoved {
				t.Errorf("a window that moved on: %q", why)
			}
			// A host that does not send to it: refused before anything is written.
			f.runs(runtime, false)
			m3 := f.deliveredMessage(t, f.owner, f.chief.ID, "rt3-"+runtime)
			authored()
			before := len(f.queued(t))
			if out := f.routeText(t, m3, key); out["refused"] == nil || len(f.queued(t)) != before {
				t.Errorf("a host that does not send: %v", out)
			}
		})
	}
}

// TestARoutedMessageCodexDidNotConfirmIsNeverSentAgain: Codex may hold it, and cannot
// tell a repeat from a new message. The row says so and stays; no sweep queues another.
func TestARoutedMessageCodexDidNotConfirmIsNeverSentAgain(t *testing.T) {
	f := newRouteFixture(t)
	f.withRouteReply(t)
	f.runs("codex", true)
	rt, _ := mirror.LookupRuntime("codex")
	f.mirror.set(func(m *routeMirror) {
		m.state = &mirror.AgentState{Runtime: "codex", Status: "idle", Since: 5, Observed: time.Now().Add(-time.Hour)}
		m.pasteErr = &mirror.PasteRefusedError{Why: mirror.CodexNotYetText, Refusal: rt.Gated.Unconfirmed, Cause: mirror.ErrPasteUnconfirmed}
	})
	m := f.deliveredMessage(t, f.owner, f.chief.ID, "rt-unconfirmed")
	if _, err := f.plugins.RecordPRSession(f.asOwner, "codex:"+cxHere, "tower", prCreatedIn(routeFixtureRepo, routeFixturePR)); err != nil {
		t.Fatal(err)
	}
	if out := f.routeText(t, m, "codex:"+cxHere); out["route_id"] == nil {
		t.Fatalf("routed: %v", out)
	}
	for range 3 {
		if _, err := f.srv.newSendQueueDispatcher().Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := f.srv.RouteTimeoutPass(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.mirror.pastes(); n != 1 {
		t.Errorf("it reached the host %d times", n)
	}
	if items := f.queued(t); len(items) != 1 || items[0].State != sendqueue.Failed || !items[0].MayHaveDelivered {
		t.Errorf("queued: %+v", items)
	}
}

// TestASessionThatCannotBeSentToDoesNotMakeATargetAmbiguous: with the pull request
// recorded for two sessions, the one its host does not send to is no candidate.
func TestASessionThatCannotBeSentToDoesNotMakeATargetAmbiguous(t *testing.T) {
	f := newRouteFixture(t)
	f.withRouteReply(t)
	sig := prCreatedIn(routeFixtureRepo, routeFixturePR)
	for _, key := range []string{"codex:" + cxHere, otherRouteSID} {
		if _, err := f.plugins.RecordPRSession(f.asOwner, key, "tower", sig); err != nil {
			t.Fatal(err)
		}
	}
	targets := func() (out []string) {
		for _, x := range f.srv.exactRouteTargets(f.asOwner, routedItem{msg: plugins.Message{Subject: "about " + routeFixtureRef}}).targets {
			out = append(out, x.subject)
		}
		return out
	}
	f.runs("codex", true)
	if got := targets(); len(got) != 2 {
		t.Fatalf("control: both can be sent to: %q", got)
	}
	f.runs("codex", false)
	if got := targets(); len(got) != 1 || got[0] != "mirror:"+otherRouteSID {
		t.Fatalf("targets: %q", got)
	}
}

// TestAHookReportsACodexSessionsPullRequest: by the session's key, so the review finds
// it; a key of no runtime is refused.
func TestAHookReportsACodexSessionsPullRequest(t *testing.T) {
	f := newPRFixture(t)
	f.runs("codex", true)
	if code, body := f.report(t, "", reportBody(createReport("codex:"+cxHere))); code != 201 {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := f.report(t, "", reportBody(createReport("robot:"+cxHere))); code != 400 {
		t.Errorf("a key of no runtime: %d", code)
	}
	m := f.review(t, "cx-review", prSender, true, reviewBody(fullFields()))
	rs := f.routesOf(t, m)
	if len(rs) != 1 || rs[0].TargetKey != "codex:"+cxHere || rs[0].State != plugins.RouteRouted {
		t.Fatalf("the review went to %+v", rs)
	}
	if items := f.queued(t); len(items) != 1 || items[0].AgentSession != cxHere {
		t.Fatalf("queued: %+v", items)
	}
}

// TestMailReopensAClosedCodexSession: on a host that reopens Codex sessions, by the
// session's key; never asked of one that reopens Claude Code's alone (an older host).
func TestMailReopensAClosedCodexSession(t *testing.T) {
	for _, old := range []bool{false, true} {
		f := newResumeFixture(t)
		key := "codex:" + cxHere
		f.runs("codex", true)
		if code, _ := f.bind(t, "", "7399", key); code != 201 {
			t.Fatalf("bind: %d", code)
		}
		f.mirror.set(func(m *routeMirror) { m.runtime, m.claudeSession = "", goneSID })
		f.rm.setR(func(m *resumeMirror) {
			if !old {
				m.others = []string{"codex"}
			}
			m.comesUp = func() { f.runs("codex", true) }
		})
		m, _, err := f.plugins.Submit(f.asOwner, f.agentMail.ID, plugins.MessageIn{ExternalID: "cx-resume-" + strconv.FormatBool(old), Sender: resumeSender,
			Subject: "re: the build", Body: "it is green", SenderVerified: true, Thread: "7399"})
		if err != nil {
			t.Fatal(err)
		}
		f.dispatch(t, m)
		spawned, rs := f.rm.spawned(), f.routesOf(t, m)
		if old {
			if len(spawned) != 0 || len(rs) != 0 || f.turns.count() != 1 {
				t.Errorf("an older host: asked %q, routes %+v, %d chief turns", spawned, rs, f.turns.count())
			}
			continue
		}
		if len(spawned) != 1 || spawned[0] != "tower "+key || len(rs) != 1 || rs[0].TargetKey != key {
			t.Fatalf("asked %q, routes %+v", spawned, rs)
		}
		if items := f.queued(t); len(items) != 1 || items[0].AgentSession != cxHere {
			t.Errorf("queued: %+v", items)
		}
	}
}

// TestACodexOrOpenCodeWindowItsHostSendsToIsNudged: live, the owner's own words are
// queued for exactly that session, once; where the host does not send, the notice.
func TestACodexOrOpenCodeWindowItsHostSendsToIsNudged(t *testing.T) {
	for _, runtime := range []string{"codex", "opencode"} {
		for _, sends := range []bool{true, false} {
			t.Run(runtime+" "+strconv.FormatBool(sends), func(t *testing.T) {
				f := opencodeFixtureAt(t, time.Now().Add(-15*time.Minute).UnixMilli())
				f.mirror.mu.Lock()
				f.mirror.windows[0].Runtime, f.mirror.windows[0].AgentSession = runtime, ocSID
				f.mirror.windows[0].AgentSend, f.mirror.windows[0].AgentBind = runtime == "opencode", "verified"
				f.mirror.agentState.Runtime = runtime
				f.mirror.interactive, f.mirror.codexSend, f.mirror.openCodeSend = true, sends, sends
				f.mirror.mu.Unlock()
				f.gw.set(nudgeReply("line:"+strconv.FormatInt(ocLine, 10), "push the branch when the tests pass", "push the branch"))
				if n := f.pass(t); n != 1 {
					t.Fatalf("decided %d", n)
				}
				d := f.one(t)
				if !sends {
					if d.Outcome != chiefnudge.OutcomeAsked || d.SendQueueID != 0 || f.queuedRows(t) != 0 || !strings.HasPrefix(d.Reason, "view_only:") {
						t.Fatalf("its host does not send: %+v", d)
					}
					return
				}
				if d.Decision != chiefnudge.DecisionNudge || d.Outcome != chiefnudge.OutcomeQueued || d.SendQueueID == 0 || f.queuedRows(t) != 1 {
					t.Fatalf("decision %+v, %d queued", d, f.queuedRows(t))
				}
				it, err := f.queue.Get(asUser(authz.OperatorUserID), d.SendQueueID)
				if err != nil || it.AgentSession != ocSID || !strings.Contains(it.Body, "push the branch when the tests pass") {
					t.Fatalf("queued %+v, %v", it, err)
				}
				f.pass(t)
				if n := f.queuedRows(t); n != 1 {
					t.Errorf("the same stop was nudged again: %d rows", n)
				}
				// Handed to the host, which confirms nothing: it may have arrived, so the
				// same stop, no longer waiting on a queued row, is still not nudged again.
				rt, _ := mirror.LookupRuntime(runtime)
				f.mirror.v2.mu.Lock()
				f.mirror.v2.pasteErr = &mirror.PasteRefusedError{Why: "not confirmed", Refusal: rt.Gated.Unconfirmed, Cause: mirror.ErrPasteUnconfirmed}
				f.mirror.v2.mu.Unlock()
				f.tick(t)
				if it, err := f.queue.Get(asUser(authz.OperatorUserID), d.SendQueueID); err != nil || it.State != sendqueue.Failed || !it.MayHaveDelivered {
					t.Fatalf("after the send: %+v, %v", it, err)
				}
				for range 3 {
					f.pass(t)
					f.tick(t)
				}
				if n, sent := f.queuedRows(t), len(f.pastes()); n != 1 || sent != 1 {
					t.Errorf("a nudge that may have arrived: %d rows, handed over %d times", n, sent)
				}
			})
		}
	}
}

// TestAnUpstreamClaimCanNameACodexSession: the claimant's session is then linked to the
// task by its key, as a Claude Code one is.
func TestAnUpstreamClaimCanNameACodexSession(t *testing.T) {
	f := newRouteFixture(t)
	f.runs("codex", true)
	if host, _, ok := f.srv.knownMirrorSession(f.asOwner, "codex:"+cxHere); !ok || host != "tower" {
		t.Errorf("a listed Codex session: %q, %v", host, ok)
	}
	if _, _, ok := f.srv.knownMirrorSession(f.asOwner, "codex:"+cxOther); ok {
		t.Error("a session no window shows is known")
	}
	var in pluginRefIn
	if err := json.Unmarshal([]byte(`{"claimants":[{"agent":"a","agent_session":"codex:`+cxHere+`"},{"agent":"b","agent_session":"robot:x"}]}`), &in); err != nil {
		t.Fatal(err)
	}
	snap := in.snapshot("k")
	if len(snap.Claimants) != 1 || snap.Claimants[0].AgentSession != "codex:"+cxHere {
		t.Errorf("claimants: %+v", snap.Claimants)
	}
}
