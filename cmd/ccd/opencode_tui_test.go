package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/opencodehost"
)

// The opencode Terminal's logic on fakes (opencode_tui.go). The same claims on
// the REAL pinned binary in real tmux are `ccd opencode-check`'s Terminal half
// (opencode_tui_check.go), which the image smoke runs.

// fakeTUITerm is an ocTUITerminal with no tmux: it records what it is asked.
type fakeTUITerm struct {
	mu      sync.Mutex
	target  string
	starts  [][]string
	kills   []paneRef
	alive   bool
	clients int
	nextPID int
}

func (f *fakeTUITerm) StartDetached(_ context.Context, _ string, argv []string) (paneRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, argv)
	f.alive = true
	return paneRef{Server: "1 2", Pane: "%" + string(rune('0'+len(f.starts)))}, nil
}

func (f *fakeTUITerm) PanePID(context.Context, paneRef) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextPID++
	return 7000 + f.nextPID, nil
}

func (f *fakeTUITerm) Alive(context.Context, paneRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.alive {
		return errTerminalLost
	}
	return nil
}

func (f *fakeTUITerm) KillPane(_ context.Context, ref paneRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kills = append(f.kills, ref)
	f.alive = false
	return nil
}

func (f *fakeTUITerm) KillSession(context.Context) error { return nil }

func (f *fakeTUITerm) ClientCount(context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.alive {
		return 0, errors.New("no session")
	}
	return f.clients, nil
}

func (f *fakeTUITerm) counts() (starts, kills int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.starts), len(f.kills)
}

// ocTUITestServer is ocTestServer with a fake TUI terminal, and the TUI's
// start check shortened.
func ocTUITestServer(t *testing.T) (*server, *fakeLauncher, *fakeTUITerm) {
	t.Helper()
	srv, _, fl := ocTestServer(t, 3)
	ft := &fakeTUITerm{}
	srv.lanes.ocTUITerm = func(target string) ocTUITerminal {
		ft.mu.Lock()
		ft.target = target
		ft.mu.Unlock()
		return ft
	}
	return srv, fl, ft
}

func ocTerminalReq(s *server, key, model string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, agents.OpencodeTerminalPath, nil)
	req.Header.Set("Authorization", "Bearer "+s.cfg.Bearer)
	req.Header.Set(headerOCSession, key)
	req.Header.Set(headerOCModel, model)
	return req
}

func ocTurnsReq(s *server, key, after string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, agents.OpencodeTerminalTurnsPath+"?"+agents.OpencodeTurnsAfter+"="+after, nil)
	req.Header.Set("Authorization", "Bearer "+s.cfg.Bearer)
	req.Header.Set(headerOCSession, key)
	return req
}

// TestTheOpencodeTerminalStartsOnceAndDiesWithItsLane: the Terminal route
// starts the lane (and its session) and the TUI in tmux `oc-<lane>` once; a
// second open finds it running; stopping the lane kills it; the next open
// starts the lane and a new TUI.
func TestTheOpencodeTerminalStartsOnceAndDiesWithItsLane(t *testing.T) {
	srv, fl, ft := ocTUITestServer(t)
	open := func() agents.OpencodeTerminal {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.gatewayHandler().ServeHTTP(rec, ocTerminalReq(srv, ocTestKey, ocTestModel))
		if rec.Code != http.StatusOK {
			t.Fatalf("the Terminal route: %d %s", rec.Code, rec.Body)
		}
		var out agents.OpencodeTerminal
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := open()
	if want := "oc-" + laneID(ocTestKey); out.Tmux != want || !out.Started || ft.target != want {
		t.Fatalf("first open: %+v (tmux target %q), want %s started", out, ft.target, want)
	}
	if agents.OpencodeTerminalLane(ocTestKey) != agents.TerminalLane(out.Tmux) {
		t.Fatalf("ccd names the TUI %q, muster attaches %q", out.Tmux, agents.OpencodeTerminalLane(ocTestKey))
	}
	fl.f.mu.Lock()
	_, created := fl.f.sessions[ocSessionID(ocTestKey)]
	fl.f.mu.Unlock()
	if !created {
		t.Fatal("the Terminal opened on a session that does not exist on the server (the TUI's --session would name nothing)")
	}
	if out := open(); out.Started {
		t.Fatal("a second open started another TUI")
	}
	if s, k := ft.counts(); s != 1 || k != 0 {
		t.Fatalf("after two opens: %d starts, %d kills", s, k)
	}
	srv.lanes.mu.Lock()
	ln := srv.lanes.oc[laneID(ocTestKey)]
	srv.lanes.mu.Unlock()
	if ln.tuiPID() == 0 {
		t.Fatal("the lane records no TUI pid (its /v1/clis entry would list it unaccounted)")
	}
	srv.lanes.stopAllOC()
	srv.lanes.runs.Wait()
	if _, k := ft.counts(); k != 1 {
		t.Fatalf("stopping the lane killed %d TUIs, want 1", k)
	}
	if out := open(); !out.Started || len(fl.procs) != 2 {
		t.Fatalf("an open after the lane stopped: %+v, %d servers (want a new lane and a new TUI)", out, len(fl.procs))
	}
}

// TestAnOpencodeServerThatExitsTakesItsTUI: a server that exits on its own
// (a crash) takes its TUI with it — the TUI could not reach its next start.
func TestAnOpencodeServerThatExitsTakesItsTUI(t *testing.T) {
	srv, fl, ft := ocTUITestServer(t)
	rec := httptest.NewRecorder()
	srv.handleOpencodeTerminal(rec, ocTerminalReq(srv, ocTestKey, ocTestModel))
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	fl.procs[0].Stop() // the server exits by itself
	waitFor(t, "the TUI to be killed with its server", func() bool { _, k := ft.counts(); return k == 1 })
}

// TestTheReaperStopsOnlyAnUnwatchedTUI: a TUI with a client attached is kept
// however long; with none for the grace it is stopped; one that exited by
// itself is forgotten, and the next open starts a new one.
func TestTheReaperStopsOnlyAnUnwatchedTUI(t *testing.T) {
	srv, _, ft := ocTUITestServer(t)
	now := time.Unix(1_000_000, 0)
	srv.lanes.now = func() time.Time { return now }
	srv.lanes.ocTUIGrace = time.Minute
	rec := httptest.NewRecorder()
	srv.handleOpencodeTerminal(rec, ocTerminalReq(srv, ocTestKey, ocTestModel))
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	ctx := context.Background()
	ft.mu.Lock()
	ft.clients = 1
	ft.mu.Unlock()
	for i := 0; i < 5; i++ {
		srv.lanes.reapOCTUIs(ctx)
		now = now.Add(time.Hour)
	}
	if _, k := ft.counts(); k != 0 {
		t.Fatal("a watched TUI was reaped")
	}
	ft.mu.Lock()
	ft.clients = 0
	ft.mu.Unlock()
	srv.lanes.reapOCTUIs(ctx) // first seen unwatched
	now = now.Add(59 * time.Second)
	srv.lanes.reapOCTUIs(ctx)
	if _, k := ft.counts(); k != 0 {
		t.Fatal("a TUI was reaped before its grace")
	}
	now = now.Add(2 * time.Second)
	srv.lanes.reapOCTUIs(ctx)
	if _, k := ft.counts(); k != 1 {
		t.Fatal("an unwatched TUI outlived its grace")
	}
	rec = httptest.NewRecorder()
	srv.handleOpencodeTerminal(rec, ocTerminalReq(srv, ocTestKey, ocTestModel))
	var out agents.OpencodeTerminal
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !out.Started {
		t.Fatalf("the open after a reap: %s (want a new TUI)", rec.Body)
	}
	// It exits by itself (the operator quit it): forgotten, and started again.
	ft.mu.Lock()
	ft.alive = false
	ft.mu.Unlock()
	srv.lanes.reapOCTUIs(ctx)
	srv.lanes.mu.Lock()
	ln := srv.lanes.oc[laneID(ocTestKey)]
	srv.lanes.mu.Unlock()
	if ln.tuiPID() != 0 {
		t.Fatal("a TUI that exited is still recorded as the lane's")
	}
}

// TestAnotherSessionRunningOnTheLanesServerIsTheLaneWorking — 🔴 THE
// FAIL-OPEN SEAM the TUI opens: it can start a session of its own on the
// lane's server. A run there is the lane working: owner_asked (the primary's
// owner turn) must be refused while it runs. Red before: only the lane's own
// session was asked about.
func TestAnotherSessionRunningOnTheLanesServerIsTheLaneWorking(t *testing.T) {
	srv, _, fl := ocTestServer(t, 3)
	old := procRoot
	procRoot = t.TempDir()
	t.Cleanup(func() { procRoot = old })
	writeSession(t, srv.cfg.ConfigDir, 4242, fixtureSessionID, "busy", "")
	writeProc(t, procRoot, 4242, "S", "800")
	rec := httptest.NewRecorder()
	srv.handleOpencodeResponses(rec, ocTurnReq(srv, ocTestKey, ocTestModel, "hi"))
	if rec.Code != http.StatusOK {
		t.Fatalf("turn: %d %s", rec.Code, rec.Body)
	}
	if v, act := cliVerdict(t, srv, ""); v != agents.LaneVerdictOK {
		t.Fatalf("control: the lane idle, verdict %q (%+v)", v, act)
	}
	fl.f.mu.Lock()
	fl.f.running["ses_openedInTheTerminal"] = true
	fl.f.mu.Unlock()
	if v, act := cliVerdict(t, srv, ""); v != agents.LaneVerdictOtherBusy {
		t.Fatalf("another session on the lane's server running: verdict %q, want %q (%+v)", v, agents.LaneVerdictOtherBusy, act)
	}
}

// TestTheTUIIsTheLanesOwnProcess: the TUI's pid is the lane's, never an
// unaccounted opencode process (owner_asked would fail closed for as long as
// a Terminal was open). Red before: only the server's pid was the lane's.
func TestTheTUIIsTheLanesOwnProcess(t *testing.T) {
	srv, fl, _ := ocTUITestServer(t)
	old := procRoot
	procRoot = t.TempDir()
	t.Cleanup(func() { procRoot = old })
	writeSession(t, srv.cfg.ConfigDir, 4242, fixtureSessionID, "idle", "")
	writeProc(t, procRoot, 4242, "S", "800")
	rec := httptest.NewRecorder()
	srv.handleOpencodeTerminal(rec, ocTerminalReq(srv, ocTestKey, ocTestModel))
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	srv.lanes.mu.Lock()
	ln := srv.lanes.oc[laneID(ocTestKey)]
	srv.lanes.mu.Unlock()
	writeProcAs(t, procRoot, fl.procs[0].pid, "opencode", "/usr/local/bin/opencode", "S", "900")
	writeProcAs(t, procRoot, ln.tuiPID(), "opencode", "/usr/local/bin/opencode", "S", "901")
	if v, act := cliVerdict(t, srv, ""); v != agents.LaneVerdictOK {
		t.Fatalf("an idle lane with its Terminal open: verdict %q (%+v)", v, act)
	}
	// Control: an opencode process that is neither is still unaccounted.
	writeProcAs(t, procRoot, 5555, "opencode", "opencode", "S", "902")
	if v, _ := cliVerdict(t, srv, ""); v != agents.LaneVerdictUnaccounted {
		t.Fatalf("a stray opencode beside the TUI: verdict %q, want unaccounted", v)
	}
}

// TestACcdTurnIsRefusedWhileTheTerminalsTurnRuns: while the server runs the
// session (a turn typed in the Terminal), ccd's turn is refused busy after
// its wait, and nothing is posted into the run. Red before: it was posted.
func TestACcdTurnIsRefusedWhileTheTerminalsTurnRuns(t *testing.T) {
	srv, _, fl := ocTestServer(t, 3)
	srv.lanes.ocCfg.busyWait = 300 * time.Millisecond
	rec := httptest.NewRecorder()
	srv.handleOpencodeResponses(rec, ocTurnReq(srv, ocTestKey, ocTestModel, "first"))
	if rec.Code != http.StatusOK {
		t.Fatalf("control turn: %d %s", rec.Code, rec.Body)
	}
	fl.f.mu.Lock()
	fl.f.running[ocSessionID(ocTestKey)] = true // a turn typed in the TUI
	n := len(fl.f.prompts)
	fl.f.mu.Unlock()
	rec = httptest.NewRecorder()
	srv.handleOpencodeResponses(rec, ocTurnReq(srv, ocTestKey, ocTestModel, "while the terminal runs"))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), failBusy) {
		t.Fatalf("a ccd turn while the session runs: %d %s, want 409 busy", rec.Code, rec.Body)
	}
	fl.f.mu.Lock()
	posted := len(fl.f.prompts) - n
	fl.f.mu.Unlock()
	if posted != 0 {
		t.Fatalf("%d prompts were posted into the Terminal's run", posted)
	}
	// It ends within the wait: the turn runs (the moment after a turn of ccd's own).
	go func() {
		time.Sleep(100 * time.Millisecond)
		fl.f.mu.Lock()
		fl.f.running[ocSessionID(ocTestKey)] = false
		fl.f.mu.Unlock()
	}()
	rec = httptest.NewRecorder()
	srv.handleOpencodeResponses(rec, ocTurnReq(srv, ocTestKey, ocTestModel, "after"))
	if rec.Code != http.StatusOK {
		t.Fatalf("a ccd turn once the session stopped within the wait: %d %s", rec.Code, rec.Body)
	}
}

// ocMsg builds a measured message record (the shapes of the real 2.3.2 run
// opencode_tui.go's header cites).
func ocMsg(id, typ string, created float64, f func(m *opencodehost.Message)) opencodehost.Message {
	m := opencodehost.Message{ID: id, Type: typ}
	m.Time.Created = created
	if f != nil {
		f(&m)
	}
	return m
}

func withText(s string) func(*opencodehost.Message) {
	return func(m *opencodehost.Message) {
		m.Content = []opencodehost.Content{{Type: "text", Text: s}}
		m.Finish = "stop"
	}
}

func withUser(s string) func(*opencodehost.Message) {
	return func(m *opencodehost.Message) { m.Text = s }
}

func withTool(name string) func(*opencodehost.Message) {
	return func(m *opencodehost.Message) {
		m.Content = []opencodehost.Content{{Type: "tool", ID: "toolu_1", Name: name, State: opencodehost.ToolState{Status: "completed", Input: json.RawMessage(`{}`)}}}
		m.Finish = "tool-calls"
	}
}

func idleRec(m *opencodehost.Message) { m.Outcome = "succeeded" }

func replyTexts(res ocTurnResult) []string {
	var out []string
	for _, it := range res.items {
		if it.Text != "" {
			out = append(out, it.Text)
		}
		if it.Tool != nil {
			out = append(out, "tool")
		}
	}
	return out
}

// TestACcdTurnsReplyStopsAtAMessageTypedInTheTerminal — 🔴 THE TWO-WRITER
// SEAM, on the message sequences the real binary wrote (a TUI message typed
// during a ccd turn is inserted at the run's next step boundary, and one idle
// follows both): ccd's reply is what came before the message it did not send.
// Red before: it collected everything up to the idle, the Terminal turn's
// answer included.
func TestACcdTurnsReplyStopsAtAMessageTypedInTheTerminal(t *testing.T) {
	const own = "msg_ccd0000000001ccdccdccdccdcc"
	// One step: ccd's answer, then the typed message and its answer.
	msgs := []opencodehost.Message{
		ocMsg(own, "user", 100, withUser("SLOW ECHO ccd-turn")),
		ocMsg("msg_s", "agent-switched", 101, nil),
		ocMsg("msg_a1", "assistant", 102, withText("reply to the ccd turn")),
		ocMsg("msg_tui", "user", 103, withUser("ECHO tui-typed")),
		ocMsg("msg_a2", "assistant", 104, withText("reply to the TUI turn")),
		ocMsg("msg_i", "idle", 105, idleRec),
	}
	res, f, done := ocTurnOutcome(msgs, own, 100)
	if !done || f != nil || !slices.Equal(replyTexts(res), []string{"reply to the ccd turn"}) {
		t.Fatalf("one-step turn: done=%v f=%v reply=%q", done, f, replyTexts(res))
	}
	// Done as soon as the typed message is there, without waiting for the idle.
	res, f, done = ocTurnOutcome(msgs[:4], own, 100)
	if !done || f != nil || !slices.Equal(replyTexts(res), []string{"reply to the ccd turn"}) {
		t.Fatalf("before the idle: done=%v f=%v reply=%q", done, f, replyTexts(res))
	}
	// Two steps: the typed message lands after ccd's tool step and the run's
	// answer follows it — ccd's reply is its tool call, said to have continued.
	msgs = []opencodehost.Message{
		ocMsg(own, "user", 100, withUser("SLOW CALLMCP ECHO ccd-multi")),
		ocMsg("msg_a1", "assistant", 102, withTool("muster_fleet_list")),
		ocMsg("msg_tui", "user", 103, withUser("ECHO tui-typed")),
		ocMsg("msg_a2", "assistant", 104, withText("reply to the TUI turn")),
		ocMsg("msg_i", "idle", 105, idleRec),
	}
	res, f, done = ocTurnOutcome(msgs, own, 100)
	if !done || f != nil || !slices.Equal(replyTexts(res), []string{"tool", ocCutShortNote}) {
		t.Fatalf("two-step turn: done=%v f=%v reply=%q", done, f, replyTexts(res))
	}
	// Control: alone in the session, the whole turn up to the idle.
	msgs = []opencodehost.Message{
		ocMsg(own, "user", 100, withUser("x")),
		ocMsg("msg_a1", "assistant", 102, withTool("muster_fleet_list")),
		ocMsg("msg_a2", "assistant", 104, withText("the answer")),
		ocMsg("msg_i", "idle", 105, idleRec),
	}
	res, f, done = ocTurnOutcome(msgs, own, 100)
	if !done || f != nil || !slices.Equal(replyTexts(res), []string{"tool", "the answer"}) {
		t.Fatalf("a turn alone: done=%v f=%v reply=%q", done, f, replyTexts(res))
	}
}

// TestTheTerminalsTurnsAreTheOnesCcdDidNotSend: the turns route lists every
// user message ccd did not sign, from the lane's first TUI on, newer than
// `after`, each with its answer; one still running is listed not done.
func TestTheTerminalsTurnsAreTheOnesCcdDidNotSend(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	mine := ocOwnMessageID(key, time.UnixMilli(1000))
	isOwn := func(id string) bool { return isOCOwnMessageID(key, id) }
	msgs := []opencodehost.Message{
		ocMsg("msg_000000000000old", "user", 50, withUser("ccd's, before ids were signed")),
		ocMsg("msg_a0", "assistant", 51, withText("old answer")),
		ocMsg("msg_i0", "idle", 52, idleRec),
		ocMsg(mine, "user", 100, withUser("ccd's own")),
		ocMsg("msg_a1", "assistant", 101, withText("ccd answer")),
		ocMsg("msg_100000000001tuiA", "user", 102, withUser("typed one")),
		ocMsg("msg_a2", "assistant", 103, withTool("muster_task_get")),
		ocMsg("msg_a3", "assistant", 104, withText("typed one's answer")),
		ocMsg("msg_i1", "idle", 105, idleRec),
		ocMsg("msg_100000000002tuiB", "user", 106, withUser("typed two")),
		ocMsg("msg_a4", "assistant", 107, withText("partial")),
	}
	got := ocTerminalTurns(msgs, 60, isOwn, "")
	if len(got) != 2 {
		t.Fatalf("turns %+v, want the two typed ones", got)
	}
	if got[0].ID != "msg_100000000001tuiA" || got[0].Text != "typed one" || !got[0].Done ||
		len(got[0].Parts) != 2 || got[0].Parts[0].Kind != "tool_call" || got[0].Parts[0].ToolName != "muster_task_get" ||
		got[0].Parts[1].Text != "typed one's answer" {
		t.Fatalf("the first typed turn: %+v", got[0])
	}
	if got[1].Text != "typed two" || got[1].Done {
		t.Fatalf("a typed turn still running: %+v (want it not done)", got[1])
	}
	if got := ocTerminalTurns(msgs, 60, isOwn, "msg_100000000001tuiA"); len(got) != 1 || got[0].Text != "typed two" {
		t.Fatalf("after the first: %+v", got)
	}
	// Control: with no own key every user message reads typed (the since bound
	// keeps ccd's pre-signing messages out either way).
	if got := ocTerminalTurns(msgs, 60, func(string) bool { return false }, ""); len(got) != 3 {
		t.Fatalf("with nothing own: %d turns, want 3", len(got))
	}
}

// TestCcdsOwnMessageIDsAreOpencodesShapeAndSigned: ccd's ids pass opencode's
// shape, sort by time with upstream's, and only ccd's key reads them as its
// own.
func TestCcdsOwnMessageIDsAreOpencodesShapeAndSigned(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	at := time.UnixMilli(1_795_923_541_656)
	id := ocOwnMessageID(key, at)
	up := opencodehost.NewMessageID(at)
	if !opencodehost.ValidMessageID(id) || len(id) != len(up) || id[:16] != up[:16] {
		t.Fatalf("own id %q against upstream's %q", id, up)
	}
	if !isOCOwnMessageID(key, id) {
		t.Fatal("ccd does not know its own id")
	}
	if isOCOwnMessageID(key, up) || isOCOwnMessageID([]byte("another key, another key, anothe"), id) || isOCOwnMessageID(nil, id) {
		t.Fatal("an id ccd did not make reads as its own")
	}
	if later := ocOwnMessageID(key, at.Add(time.Millisecond)); later <= id {
		t.Fatalf("ids do not ascend with time: %q then %q", id, later)
	}
}

// TestTheTUIGetsNoneOfCcdsSecrets: the TUI's environment is the allow-list
// only — not the agent's muster token, not a provider key, not the Claude
// credential — plus the lane's server password and its own dirs.
func TestTheTUIGetsNoneOfCcdsSecrets(t *testing.T) {
	environ := []string{"PATH=/usr/bin", "LANG=C.UTF-8", "MUSTER_HOOK_TOKEN=agent-token", "ANTHROPIC_API_KEY=sk-ant-x",
		"OPENROUTER_API_KEY=sk-or-x", "CLAUDE_CODE_OAUTH_TOKEN=oauth-x", "CCD_HOOK_SECRET=hook-x", "HOME=/home/agent"}
	argv := ocTUIArgv("/usr/local/bin/opencode", "/data/opencode/abc", "/data/workspace", "http://127.0.0.1:4096", "pw", "ses_ccd1", environ)
	joined := strings.Join(argv, "\n")
	for _, bad := range []string{"agent-token", "sk-ant-x", "sk-or-x", "oauth-x", "hook-x", "HOME=/home/agent"} {
		if strings.Contains(joined, bad) {
			t.Errorf("the TUI's argv carries %q", bad)
		}
	}
	for _, want := range []string{"PATH=/usr/bin", "LANG=C.UTF-8", "OPENCODE_SERVER_PASSWORD=pw", "HOME=/data/opencode/abc/tui"} {
		if !slices.Contains(argv, want) {
			t.Errorf("the TUI's argv lacks %q", want)
		}
	}
	if argv[0] != "env" || argv[1] != "-i" {
		t.Fatalf("argv %q does not clear the environment first", argv)
	}
	if tail := argv[len(argv)-6:]; !slices.Equal(tail, []string{"/usr/local/bin/opencode", "--server", "http://127.0.0.1:4096", "--session", "ses_ccd1", "/data/workspace"}) {
		t.Fatalf("the command is %q", tail)
	}
}

// TestTheTerminalTurnsRouteDoesNotStartALane: asked about a session whose lane
// is not running, the route answers none and starts nothing.
func TestTheTerminalTurnsRouteDoesNotStartALane(t *testing.T) {
	srv, fl, _ := ocTUITestServer(t)
	rec := httptest.NewRecorder()
	srv.gatewayHandler().ServeHTTP(rec, ocTurnsReq(srv, ocTestKey, ""))
	var out agents.OpencodeTerminalTurns
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if out.Lane || len(out.Turns) != 0 || len(fl.procs) != 0 {
		t.Fatalf("the turns route on a stopped lane: %+v, %d servers started", out, len(fl.procs))
	}
}
