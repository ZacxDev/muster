package api

import (
	"context"
	"errors"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// AN OPENCODE CHIEF CHAT'S TERMINAL (terminal_turns.go): the socket asks the
// chief's ccd to start the chat's TUI, then attaches its tmux session
// `oc-<lane>`; and what is typed into it reaches the chat log, once, marked as
// typed in the Terminal. Over the live session set (chief_terminal_fakes_test.go):
// 161 and 160 are opencode chats, lanes "642036618480" and "9244f9bca8c8".

// ocTermGateway plays the chief's ccd for the Terminal: it records each open
// and answers turns.
type ocTermGateway struct {
	stubGateway
	mu      sync.Mutex
	opened  [][2]string // key, model
	openErr error
	turns   agents.OpencodeTerminalTurns
	afters  []string
	// anonymous counts the turns reads made with no principal in ctx: the
	// real gateway's reads (its target, the store) run as that principal.
	anonymous int
}

func (g *ocTermGateway) OpencodeTerminal(_ context.Context, a agents.Agent, key, model string) (agents.OpencodeTerminal, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.opened = append(g.opened, [2]string{key, model})
	if g.openErr != nil {
		return agents.OpencodeTerminal{}, g.openErr
	}
	return agents.OpencodeTerminal{Version: 1, Tmux: string(agents.OpencodeTerminalLane(key)), Started: true}, nil
}

func (g *ocTermGateway) OpencodeTerminalTurns(ctx context.Context, _ agents.Agent, _, after string) (agents.OpencodeTerminalTurns, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := authz.From(ctx); !ok {
		g.anonymous++
	}
	g.afters = append(g.afters, after)
	out := agents.OpencodeTerminalTurns{Version: 1, Lane: true, Running: g.turns.Running}
	turns := g.turns.Turns
	for i, t := range turns { // after's PLACE, as ccd answers
		if t.ID == after {
			turns = turns[i+1:]
			break
		}
	}
	out.Turns = append(out.Turns, turns...)
	return out, nil
}

func (g *ocTermGateway) setTurns(t agents.OpencodeTerminalTurns) {
	g.mu.Lock()
	g.turns = t
	g.mu.Unlock()
}

// ocTermAgents is the live session set with a chat log: AddChatMessage
// stores, refusing a terminal turn's second user row as the store's unique
// index does (0197), and LatestTerminalTurn reads it.
type ocTermAgents struct {
	chiefTermAgents
	mu   *sync.Mutex
	rows *[]agents.ChatMessage
}

func newOCTermAgents() ocTermAgents {
	return ocTermAgents{mu: &sync.Mutex{}, rows: &[]agents.ChatMessage{}}
}

func (a ocTermAgents) AddChatMessage(_ context.Context, m agents.ChatMessage) (agents.ChatMessage, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if m.TerminalTurn != "" && m.Role == "user" {
		for _, r := range *a.rows {
			if r.SessionID == m.SessionID && r.Role == "user" && r.TerminalTurn == m.TerminalTurn {
				return m, agents.ErrTerminalTurnStored
			}
		}
	}
	m.ID = int64(len(*a.rows) + 1)
	*a.rows = append(*a.rows, m)
	return m, nil
}

func (a ocTermAgents) LatestTerminalTurn(_ context.Context, session int64) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	latest := ""
	for _, r := range *a.rows {
		if r.SessionID == session && r.Role == "user" && r.TerminalTurn > latest {
			latest = r.TerminalTurn
		}
	}
	return latest, nil
}

func (a ocTermAgents) snapshot() []agents.ChatMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]agents.ChatMessage(nil), *a.rows...)
}

// ocTerminalServer is chiefTerminalServer with g as the gateway (nil: none)
// and st as the store.
func ocTerminalServer(t *testing.T, prov Provisioner, g Gateway, st ocTermAgents) (*Server, *httptest.Server) {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Notes: stubNotesStore{}, Agents: st, SessionLiveness: stubLiveness{}, Provisioner: prov, Gateway: g})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

// TestAnOpencodeChatsTerminalSocketStartsAndAttachesItsTUI: per opencode chat,
// the socket asks ccd to start THAT chat's TUI (its own key and model) and
// then attaches tmux `oc-<its lane>` — never the pod's original CLI. Red at
// the #1101 head: the socket was refused 409 and attached nothing.
func TestAnOpencodeChatsTerminalSocketStartsAndAttachesItsTUI(t *testing.T) {
	for _, tc := range []struct {
		session int64
		want    agents.TerminalLane
	}{{liveOpencodeNewer, "oc-642036618480"}, {liveOpencodeOld, "oc-9244f9bca8c8"}} {
		ft, g := newFakeTerminal(), &ocTermGateway{}
		s, ts := ocTerminalServer(t, ft, g, newOCTermAgents())
		c, _, err := dialTerm(t, s, ts, "/agents/chief/terminal/ws?session="+strconv.FormatInt(tc.session, 10))
		if err != nil {
			t.Fatalf("session %d: %v", tc.session, err)
		}
		readUntil(t, c, "ready")
		c.CloseNow()
		calls, _, _, _, _ := ft.snapshot()
		if len(calls) != 1 || calls[0].lane != tc.want {
			t.Fatalf("session %d attaches %+v, want one on %q", tc.session, calls, tc.want)
		}
		sess := liveChiefSessions[tc.session]
		g.mu.Lock()
		opened := append([][2]string(nil), g.opened...)
		g.mu.Unlock()
		if len(opened) != 1 || opened[0] != [2]string{sess.SessionKey, sess.Model} {
			t.Fatalf("session %d: ccd was asked to open %v, want its own key and model once", tc.session, opened)
		}
	}
}

// TestAnOpencodeChatsTerminalIsRefusedWhenCcdCannotStartIt: a ccd that
// predates the route (404), one that fails, and a build with no gateway: the
// socket is refused with a status BEFORE the upgrade, and nothing is attached.
// The claude-code primary is the control.
func TestAnOpencodeChatsTerminalIsRefusedWhenCcdCannotStartIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		g    Gateway
		want int
	}{
		{"an old ccd", &ocTermGateway{openErr: agentgateway.ErrOpencodeTerminalUnsupported}, http.StatusConflict},
		{"a failing ccd", &ocTermGateway{openErr: errors.New("the session's opencode server did not answer")}, http.StatusBadGateway},
		{"no gateway", nil, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ft := newFakeTerminal()
			s, ts := ocTerminalServer(t, ft, tc.g, newOCTermAgents())
			_, resp, err := dialTerm(t, s, ts, "/agents/chief/terminal/ws?session=161")
			if err == nil {
				t.Fatal("the socket upgraded")
			}
			if resp == nil || resp.StatusCode != tc.want {
				t.Fatalf("refused with %v, want %d", resp, tc.want)
			}
			if calls, _, _, _, _ := ft.snapshot(); len(calls) != 0 {
				t.Fatalf("attached %+v", calls)
			}
			c, _, err := dialTerm(t, s, ts, "/agents/chief/terminal/ws?session=154")
			if err != nil {
				t.Fatalf("control: the primary's socket: %v", err)
			}
			defer c.CloseNow()
			readUntil(t, c, "ready")
		})
	}
}

// TestAnOpencodeChatsTerminalPageOffersTheTerminal: the page of an opencode
// chat's Terminal attaches (no data-unavailable) and no longer says it has no
// terminal; a build with no gateway says why it cannot. Red at the #1101 head:
// "doesn't have a terminal view yet".
func TestAnOpencodeChatsTerminalPageOffersTheTerminal(t *testing.T) {
	unavailable := regexp.MustCompile(`<div id="term"[^>]*\sdata-unavailable[\s=>]`)
	s, ts := ocTerminalServer(t, newFakeTerminal(), &ocTermGateway{}, newOCTermAgents())
	resp, body := chiefTermGet(t, s, ts.URL, "/agents/chief/terminal?session=161")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if unavailable.MatchString(body) || strings.Contains(html.UnescapeString(body), "have a terminal view") {
		t.Fatal("the opencode chat's Terminal page does not offer its terminal")
	}
	if !strings.Contains(body, `href="/agents/chief?session=161"`) {
		t.Error("its Rendered link is not the same chat")
	}
	s, ts = ocTerminalServer(t, newFakeTerminal(), nil, newOCTermAgents())
	_, body = chiefTermGet(t, s, ts.URL, "/agents/chief/terminal?session=161")
	if !unavailable.MatchString(body) || !strings.Contains(html.UnescapeString(body), "cannot open an OpenRouter chat's terminal") {
		t.Fatal("with no gateway, the page does not say why it cannot attach")
	}
}

// TestTurnsTypedInTheTerminalReachTheChatOnce — 🔴 THE CHAT AND THE TERMINAL
// DO NOT DRIFT: a turn typed in the TUI is stored in the chat with its answer
// (text and tool call), every row carrying the turn, no row typed_by anyone;
// a turn still running is not stored until it is done; and reading again —
// a second poll, a second Terminal — stores nothing twice (it asks for turns
// after the newest it has).
func TestTurnsTypedInTheTerminalReachTheChatOnce(t *testing.T) {
	g, st := &ocTermGateway{}, newOCTermAgents()
	s, _ := ocTerminalServer(t, newFakeTerminal(), g, st)
	a := agents.Agent{ID: liveChiefID, Name: "chief", Kind: agents.KindClaudeCode}
	sess := liveChiefSessions[liveOpencodeNewer]
	g.setTurns(agents.OpencodeTerminalTurns{Running: true, Turns: []agents.OpencodeTerminalTurn{
		{ID: "msg_1", Text: "what is on the board?", Done: true, Parts: []agents.OpencodeTerminalPart{
			{Kind: "tool_call", ToolID: "toolu_1", ToolName: "muster_tasks_list", Input: `{}`},
			{Kind: "text", Text: "Three tasks are open."}}},
		{ID: "msg_2", Text: "and the oldest?", Done: false, Parts: []agents.OpencodeTerminalPart{{Kind: "text", Text: "Looking"}}},
	}})
	busy, err := s.syncTerminalTurns(context.Background(), g, a, sess)
	if err != nil || !busy {
		t.Fatalf("sync: busy=%v err=%v (a turn is running)", busy, err)
	}
	rows := st.snapshot()
	if len(rows) != 3 {
		t.Fatalf("rows %+v, want the done turn's three", rows)
	}
	want := []agents.ChatMessage{
		{Role: "user", Content: "what is on the board?", Kind: ""},
		{Role: "assistant", Content: `{}`, Kind: "tool_call", ToolID: "toolu_1", ToolName: "muster_tasks_list"},
		{Role: "assistant", Content: "Three tasks are open.", Kind: "text"},
	}
	for i, r := range rows {
		w := want[i]
		if r.Role != w.Role || r.Content != w.Content || r.Kind != w.Kind || r.ToolID != w.ToolID || r.ToolName != w.ToolName ||
			r.TerminalTurn != "msg_1" || r.SessionID != sess.ID || r.TypedBy != 0 {
			t.Errorf("row %d: %+v, want %+v of turn msg_1 in session %d, typed by nobody", i, r, w, sess.ID)
		}
	}
	// The second turn ends; a sync stores it, and only it.
	g.setTurns(agents.OpencodeTerminalTurns{Turns: []agents.OpencodeTerminalTurn{
		{ID: "msg_1", Text: "what is on the board?", Done: true},
		{ID: "msg_2", Text: "and the oldest?", Done: true, Parts: []agents.OpencodeTerminalPart{{Kind: "text", Text: "Task 4."}}},
	}})
	if busy, err := s.syncTerminalTurns(context.Background(), g, a, sess); err != nil || busy {
		t.Fatalf("sync 2: busy=%v err=%v", busy, err)
	}
	if busy, err := s.syncTerminalTurns(context.Background(), g, a, sess); err != nil || busy {
		t.Fatalf("sync 3: busy=%v err=%v", busy, err)
	}
	rows = st.snapshot()
	if len(rows) != 5 || rows[3].Content != "and the oldest?" || rows[4].Content != "Task 4." {
		t.Fatalf("after the second turn: %+v", rows)
	}
	g.mu.Lock()
	afters := append([]string(nil), g.afters...)
	g.mu.Unlock()
	if afters[0] != "" || afters[1] != "msg_1" || afters[2] != "msg_2" {
		t.Fatalf("asked for turns after %q, want \"\", msg_1, msg_2", afters)
	}
	// A store that cannot say what it has (no LatestTerminalTurn): the
	// store's own refusal keeps it to one copy.
	s2, _ := ocTerminalServer(t, newFakeTerminal(), g, newOCTermAgents())
	s2.ext.Agents = plainAgents{inner: st}
	if _, err := s2.syncTerminalTurns(context.Background(), g, a, sess); err != nil {
		t.Fatal(err)
	}
	if rows := st.snapshot(); len(rows) != 5 {
		t.Fatalf("a store without the read stored a turn twice: %d rows", len(rows))
	}
}

// plainAgents is st without LatestTerminalTurn.
type plainAgents struct {
	chiefTermAgents
	inner ocTermAgents
}

func (p plainAgents) AddChatMessage(ctx context.Context, m agents.ChatMessage) (agents.ChatMessage, error) {
	return p.inner.AddChatMessage(ctx, m)
}

// TestAnOpenTerminalFollowsTheTurnsTypedInIt: while the socket is attached
// the turns are read and stored; after it closes, a turn still running is
// followed to its end. Red at the #1101 head: nothing was read.
func TestAnOpenTerminalFollowsTheTurnsTypedInIt(t *testing.T) {
	ft, g, st := newFakeTerminal(), &ocTermGateway{}, newOCTermAgents()
	s, ts := ocTerminalServer(t, ft, g, st)
	s.terminalFollowers.poll, s.terminalFollowers.tail = 20*time.Millisecond, 5*time.Second
	c, _, err := dialTerm(t, s, ts, "/agents/chief/terminal/ws?session=161")
	if err != nil {
		t.Fatal(err)
	}
	readUntil(t, c, "ready")
	g.setTurns(agents.OpencodeTerminalTurns{Turns: []agents.OpencodeTerminalTurn{{ID: "msg_1", Text: "typed while attached", Done: true,
		Parts: []agents.OpencodeTerminalPart{{Kind: "text", Text: "answered"}}}}})
	waitForRows(t, st, 2)
	// Typed just before the close, still running when it closes.
	g.setTurns(agents.OpencodeTerminalTurns{Running: true, Turns: []agents.OpencodeTerminalTurn{
		{ID: "msg_2", Text: "typed then closed", Done: false}}})
	time.Sleep(60 * time.Millisecond)
	c.CloseNow()
	time.Sleep(100 * time.Millisecond)
	g.setTurns(agents.OpencodeTerminalTurns{Turns: []agents.OpencodeTerminalTurn{
		{ID: "msg_2", Text: "typed then closed", Done: true, Parts: []agents.OpencodeTerminalPart{{Kind: "text", Text: "answered after the close"}}}}})
	rows := waitForRows(t, st, 4)
	if rows[2].Content != "typed then closed" || rows[3].Content != "answered after the close" {
		t.Fatalf("rows %+v", rows)
	}
	// 🔴 Every read ran as the Terminal's principal — attached and in the
	// tail: under row-level security a read as nobody finds nothing (the e2e
	// spec's live server read no turn at 540d16b85).
	g.mu.Lock()
	anon, reads := g.anonymous, len(g.afters)
	g.mu.Unlock()
	if reads == 0 || anon != 0 {
		t.Fatalf("%d of %d turns reads ran with no principal", anon, reads)
	}
}

func waitForRows(t *testing.T, st ocTermAgents, n int) []agents.ChatMessage {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rows := st.snapshot()
		if len(rows) >= n {
			return rows
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d chat rows, want %d: %+v", len(rows), n, rows)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestATurnTypedInTheTerminalIsDrawnAsSuch: the stored row's terminal turn is
// what draws the label — on the user line only.
func TestATurnTypedInTheTerminalIsDrawnAsSuch(t *testing.T) {
	lines := chatLinesOf([]agents.ChatMessage{
		{ID: 1, Role: "user", Content: "typed in the TUI", TerminalTurn: "msg_1"},
		{ID: 2, Role: "assistant", Content: "answer", TerminalTurn: "msg_1"},
		{ID: 3, Role: "user", Content: "typed in the chat", TypedBy: 1},
	})
	if !lines[0].Terminal || !lines[1].Terminal || lines[2].Terminal {
		t.Fatalf("lines %+v", lines)
	}
	body, _, err := ui.ChatLogBody(ui.AgentDetailView{Name: "chief", Messages: lines})
	if err != nil {
		t.Fatal(err)
	}
	out := string(body)
	if strings.Count(out, "data-typed-in-terminal") != 1 || !strings.Contains(out, "Typed in the Terminal") {
		t.Fatalf("the log draws the Terminal's label %d times, want once (the user line):\n%s", strings.Count(out, "data-typed-in-terminal"), out)
	}
}

// txAgents is ocTermAgents with InChatTx: rows a failed fn wrote are dropped,
// as a rolled-back transaction's; failOnce fails the first row whose content
// is it.
type txAgents struct {
	ocTermAgents
	failOnce *string
}

func (a txAgents) AddChatMessage(ctx context.Context, m agents.ChatMessage) (agents.ChatMessage, error) {
	a.mu.Lock()
	if *a.failOnce != "" && m.Content == *a.failOnce {
		*a.failOnce = ""
		a.mu.Unlock()
		return m, errors.New("the database refused the row")
	}
	a.mu.Unlock()
	return a.ocTermAgents.AddChatMessage(ctx, m)
}

func (a txAgents) InChatTx(ctx context.Context, fn func(ctx context.Context) error) error {
	a.mu.Lock()
	n := len(*a.rows)
	a.mu.Unlock()
	if err := fn(ctx); err != nil {
		a.mu.Lock()
		*a.rows = (*a.rows)[:n]
		a.mu.Unlock()
		return err
	}
	return nil
}

// TestATerminalTurnThatFailsHalfWayIsStoredWholeNextTime — 🔴 a turn whose
// answer row fails after its user row was written is stored NOT AT ALL
// (one transaction), so the next read asks for it again and stores it whole.
// Red at 5fdd2e2d5: the user row stayed, became the cursor, and the answer
// was never read again.
func TestATerminalTurnThatFailsHalfWayIsStoredWholeNextTime(t *testing.T) {
	g, base := &ocTermGateway{}, newOCTermAgents()
	fail := "the answer"
	st := txAgents{ocTermAgents: base, failOnce: &fail}
	s, _ := ocTerminalServer(t, newFakeTerminal(), g, base)
	s.ext.Agents = st
	a := agents.Agent{ID: liveChiefID, Name: "chief", Kind: agents.KindClaudeCode}
	sess := liveChiefSessions[liveOpencodeNewer]
	g.setTurns(agents.OpencodeTerminalTurns{Turns: []agents.OpencodeTerminalTurn{{ID: "msg_1", Text: "typed", Done: true,
		Parts: []agents.OpencodeTerminalPart{{Kind: "text", Text: "the answer"}}}}})
	if _, err := s.syncTerminalTurns(context.Background(), g, a, sess); err == nil {
		t.Fatal("the failed store was not reported")
	}
	if rows := base.snapshot(); len(rows) != 0 {
		t.Fatalf("a half-stored turn left rows %+v", rows)
	}
	if _, err := s.syncTerminalTurns(context.Background(), g, a, sess); err != nil {
		t.Fatal(err)
	}
	rows := base.snapshot()
	if len(rows) != 2 || rows[0].Content != "typed" || rows[1].Content != "the answer" {
		t.Fatalf("the retry stored %+v, want the whole turn", rows)
	}
}

// TestTerminalsOnOneChatShareOneFollower: two Terminals open on one chat (or
// one reconnecting) run ONE follower, and it lives until the last closes
// (and its tail ends). Red at 5fdd2e2d5: each socket started its own poller.
func TestTerminalsOnOneChatShareOneFollower(t *testing.T) {
	ft, g, st := newFakeTerminal(), &ocTermGateway{}, newOCTermAgents()
	s, ts := ocTerminalServer(t, ft, g, st)
	s.terminalFollowers.poll, s.terminalFollowers.tail = 20*time.Millisecond, 50*time.Millisecond
	followers := func() int {
		s.terminalFollowers.mu.Lock()
		defer s.terminalFollowers.mu.Unlock()
		return len(s.terminalFollowers.m)
	}
	var conns []*websocket.Conn
	for i := 0; i < 3; i++ {
		c, _, err := dialTerm(t, s, ts, "/agents/chief/terminal/ws?session=161")
		if err != nil {
			t.Fatal(err)
		}
		readUntil(t, c, "ready")
		conns = append(conns, c)
	}
	if n := followers(); n != 1 {
		t.Fatalf("%d followers for three Terminals on one chat, want 1", n)
	}
	reads := func() int { g.mu.Lock(); defer g.mu.Unlock(); return len(g.afters) }
	r0 := reads()
	time.Sleep(200 * time.Millisecond)
	// One poller at 20ms over 200ms is about ten reads; three would be ~30.
	if got := reads() - r0; got > 15 {
		t.Fatalf("%d reads in 200ms: more than one poller", got)
	}
	conns[0].CloseNow()
	conns[1].CloseNow()
	time.Sleep(150 * time.Millisecond)
	if n := followers(); n != 1 {
		t.Fatalf("with one Terminal still open: %d followers, want 1", n)
	}
	conns[2].CloseNow()
	deadline := time.Now().Add(3 * time.Second)
	for followers() != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := followers(); n != 0 {
		t.Fatalf("after the last Terminal closed and its tail: %d followers, want 0", n)
	}
}
