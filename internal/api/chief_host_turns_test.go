package api

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE CHIEF ON A HOST: TURNS, THE CHAT, chief_ask, THE RESTART
// (chief_host_turns.go; three components PR 5b), over PR 5a's rig
// (chief_host_test.go): owner 1's chief started on host-bravo in window
// "@"+(spawn id+7) running hostOffSess. Texts, windows, sessions and status
// times below are pairwise distinct and distinct from every constant the code
// names.
// ---------------------------------------------------------------------------

const (
	turnText     = "muster turn: a question about the release train"
	turnSince    = int64(1750000000123)
	turnSess3    = "9fa0b1c2-d3e4-45f6-8708-192a3b4c5d6e"
	turnWinOther = "@71"
)

// upAndIdle lists rec's window on its host and reports it idle in its own
// conversation at turnSince.
func upAndIdle(r *hostChiefRig, rec chiefpref.HostChief) {
	r.m.list(rec.Host, mirror.Window{ID: rec.Window, Session: mirror.AgentSpawnSession, Dispatch: rec.SpawnID, Claude: true, ClaudeSession: rec.Session},
		mirror.Window{ID: turnWinOther, Session: "work", Claude: true, ClaudeSession: chiefHostSess2})
	r.m.mu.Lock()
	r.m.state[rec.Host+"/"+rec.Window] = mirror.AgentState{Status: mirror.StatusIdle, Session: rec.Session, Since: turnSince}
	r.m.mu.Unlock()
}

func (r *hostChiefRig) setState(rec chiefpref.HostChief, st mirror.AgentState) {
	r.m.mu.Lock()
	r.m.state[rec.Host+"/"+rec.Window] = st
	r.m.mu.Unlock()
}

func (r *hostChiefRig) pastes() []spawnPaste {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	return append([]spawnPaste(nil), r.m.pastes...)
}

func (r *hostChiefRig) chiefRow(t *testing.T) agents.Agent {
	t.Helper()
	a, err := r.rows.GetByName(context.Background(), agents.ChiefNameFor(chiefHostOwner))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// hostNotSent is err's NotSent reason, "" for none.
func hostNotSent(err error) string {
	var ns *agentgateway.NotSent
	if errors.As(err, &ns) {
		return ns.Reason
	}
	return ""
}

// pasteErrMirror is the rig's hub whose PasteWindow answers err.
type pasteErrMirror struct {
	*hostOfficerMirror
	err error
}

func (m pasteErrMirror) PasteWindow(context.Context, string, string, string, string, mirror.PasteTarget, ...mirror.PasteOption) error {
	return m.err
}

// TestATurnIsPastedIntoTheChiefsWindowOnlyWhileIdle: hostChiefTurn pastes
// into the RECORDED window of the RECORDED host, stamped with the spawn's id,
// only while the host reports that window idle in the recorded conversation
// with no paste pending; every other case types nothing and says why
// (agentgateway.NotSent, which Unsent reads), and a paste the host may have
// taken is not called unsent.
func TestATurnIsPastedIntoTheChiefsWindowOnlyWhileIdle(t *testing.T) {
	r := newHostChiefRig(t)
	rec := r.started(t)
	a := r.chiefRow(t)
	ctx := chiefHostAs(chiefHostOwner)
	upAndIdle(r, rec)

	if err := r.s.hostChiefTurn(ctx, a, turnText); err != nil {
		t.Fatalf("idle in its conversation: %v, want pasted", err)
	}
	got := r.pastes()
	if len(got) != 1 || got[0] != (spawnPaste{rec.Host, mirror.AgentSpawnSession, rec.Window, turnText, rec.SpawnID}) {
		t.Fatalf("pastes %+v, want one into %s %s:%s stamped %d", got, rec.Host, mirror.AgentSpawnSession, rec.Window, rec.SpawnID)
	}
	refused := func(name, wantReason, wantWhy string) {
		t.Helper()
		before := len(r.pastes())
		err := r.s.hostChiefTurn(ctx, a, turnText)
		if hostNotSent(err) != wantReason || agentgateway.Unsent(err) != wantReason || !strings.Contains(err.Error(), wantWhy) {
			t.Errorf("%s: %v, want NotSent %q saying %q", name, err, wantReason, wantWhy)
		}
		if n := len(r.pastes()); n != before {
			t.Errorf("%s: %d pastes made, want none", name, n-before)
		}
	}
	r.setState(rec, mirror.AgentState{Status: mirror.StatusBusy, Session: rec.Session, Since: turnSince + 1})
	refused("busy", agentgateway.UnsentBusy, "the chief is busy")
	r.setState(rec, mirror.AgentState{Status: mirror.StatusWaiting, Session: rec.Session, Since: turnSince + 2})
	refused("waiting on a person", agentgateway.UnsentBusy, "the chief is waiting")
	r.setState(rec, mirror.AgentState{Status: mirror.StatusIdle, Session: turnSess3, Since: turnSince + 3})
	refused("idle in another conversation", agentgateway.UnsentBusy, "runs another conversation")
	r.setState(rec, mirror.AgentState{Status: mirror.StatusIdle, Session: rec.Session, Since: turnSince + 4, Pasted: turnSince + 4})
	refused("idle, a paste not yet started", agentgateway.UnsentBusy, "was just pasted")
	r.setState(rec, mirror.AgentState{Unknown: errors.New("the window is not listed")})
	refused("not seen", agentgateway.UnsentNotReady, "cannot be seen")
	// Control for the pending-paste guard: a paste at an OLDER status time.
	r.setState(rec, mirror.AgentState{Status: mirror.StatusIdle, Session: rec.Session, Since: turnSince + 5, Pasted: turnSince + 4})
	if err := r.s.hostChiefTurn(ctx, a, turnText); err != nil {
		t.Fatalf("idle after an older paste: %v, want pasted", err)
	}

	// The paste refused by the hub or the host (nothing typed), and one handed
	// to the host and not confirmed (it may have been typed).
	r.s.ext.Mirror = pasteErrMirror{r.m, mirror.ErrInteractiveRefused}
	refused("a refused paste", agentgateway.UnsentBusy, "was refused")
	r.s.ext.Mirror = pasteErrMirror{r.m, errors.Join(errors.New("timed out"), mirror.ErrPasteUnconfirmed)}
	if err := r.s.hostChiefTurn(ctx, a, turnText); err == nil || agentgateway.Unsent(err) != "" {
		t.Errorf("an unconfirmed paste: %v, want an error Unsent does not read as unsent", err)
	}
	r.s.ext.Mirror = r.m
	// A turn the window can never take (round 1, F1): refused FOR GOOD, never
	// as unsent — or every deliverer would queue it again for ever. Over the
	// paste limit (checked before the paste), and refused by the paste itself.
	r.setState(rec, mirror.AgentState{Status: mirror.StatusIdle, Session: rec.Session, Since: turnSince + 6})
	before := len(r.pastes())
	if err := r.s.hostChiefTurn(ctx, a, strings.Repeat("x", mirror.MaxPaste+1)); !errors.Is(err, errHostChiefTurnRefused) || !errors.Is(err, plugins.ErrTurnRefused) || agentgateway.Unsent(err) != "" {
		t.Errorf("a turn over the paste limit: %v, want refused for good (not unsent)", err)
	}
	if n := len(r.pastes()); n != before {
		t.Errorf("a turn over the paste limit was pasted")
	}
	r.s.ext.Mirror = pasteErrMirror{r.m, mirror.ErrBadPaste}
	if err := r.s.hostChiefTurn(ctx, a, turnText); !errors.Is(err, errHostChiefTurnRefused) || !errors.Is(err, plugins.ErrTurnRefused) || agentgateway.Unsent(err) != "" {
		t.Errorf("a paste refused as bad: %v, want refused for good (not unsent)", err)
	}
	r.s.ext.Mirror = r.m

	// The record: a refused spawn, a spawn not answered yet, a record on
	// another host than the row's.
	saved := rec
	next, _ := r.host.BeginChiefSpawn(ctx, chiefHostOwner, hostOffHost, "claude")
	refused("a spawn not answered yet", agentgateway.UnsentNotReady, "has not started yet")
	_, _ = r.host.RecordChiefSpawnRefusal(ctx, chiefHostOwner, next.SpawnID, hostOffHost, "failed: no tmux server")
	refused("a refused spawn", agentgateway.UnsentNotReady, "refused to start the chief")
	other, _ := r.host.BeginChiefSpawn(ctx, chiefHostOwner, hostOffOther, "claude")
	_, _ = r.host.RecordChiefSpawnWindow(ctx, chiefHostOwner, other.SpawnID, hostOffOther, saved.Window, saved.Session)
	refused("a record on another host", agentgateway.UnsentNotReady, "but its spawn is recorded on")
	// The opt-in off: nothing, whatever the record.
	r.s.ext.ChiefHost = nil
	refused("the opt-in off", agentgateway.UnsentNotReady, "not offered on this install")
}

// TestTurnChiefIsTheHostChiefOnlyWithTheOptIn: the paths that deliver a turn
// (turnChief) reach the owner's chief on a host; everything that needs
// muster's own turn (chiefAgent) still reads it as no chief; with the opt-in
// off both read it as no chief, as in 5a.
func TestTurnChiefIsTheHostChiefOnlyWithTheOptIn(t *testing.T) {
	r := newHostChiefRig(t)
	r.started(t)
	ctx := chiefHostAs(chiefHostOwner)
	a := r.chiefRow(t)
	if got, err := r.s.turnChief(ctx); err != nil || got.ID != a.ID {
		t.Fatalf("turnChief = %+v %v, want the host chief's row", got, err)
	}
	if _, err := r.s.chiefAgent(ctx); !errors.Is(err, ErrChiefOnHost) {
		t.Fatalf("chiefAgent = %v, want ErrChiefOnHost", err)
	}
	_ = r.prefs.SetEnabled(ctx, chiefHostOwner, false)
	if _, err := r.s.turnChief(ctx); !errors.Is(err, ErrChiefOff) {
		t.Fatalf("turnChief with the chief off = %v, want ErrChiefOff", err)
	}
	_ = r.prefs.SetEnabled(ctx, chiefHostOwner, true)
	r.s.ext.ChiefHost = nil
	if _, err := r.s.turnChief(ctx); !errors.Is(err, ErrChiefOnHost) {
		t.Fatalf("turnChief with the opt-in off = %v, want ErrChiefOnHost", err)
	}
}

// chiefAskAttention is the attention store chief_ask's host path uses: Create,
// Get and the question's turn mark, in memory.
type chiefAskAttention struct {
	attention.Store
	mu     sync.Mutex
	asks   map[int64]attention.Ask
	marked map[int64]bool
	next   int64
}

func newChiefAskAttention() *chiefAskAttention {
	return &chiefAskAttention{asks: map[int64]attention.Ask{}, marked: map[int64]bool{}, next: 640}
}

func (a *chiefAskAttention) Create(_ context.Context, n attention.New) (attention.Ask, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.next++
	q := attention.Ask{ID: a.next, Owner: chiefHostOwner, Asker: n.Asker, Question: n.Question, Options: n.Options, ToChief: n.ToChief,
		Status: attention.Open, ExpiresAt: time.Now().Add(n.Timeout)}
	a.asks[q.ID] = q
	return q, nil
}

func (a *chiefAskAttention) Get(_ context.Context, id int64) (attention.Ask, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	q, ok := a.asks[id]
	if !ok {
		return attention.Ask{}, attention.ErrNotFound
	}
	return q, nil
}

func (a *chiefAskAttention) MarkQuestionTurn(_ context.Context, id int64) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.marked[id] {
		return false, nil
	}
	a.marked[id] = true
	return true, nil
}

func (a *chiefAskAttention) UnmarkQuestionTurn(_ context.Context, id int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.marked[id] = false
	return nil
}

func (a *chiefAskAttention) isMarked(id int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.marked[id]
}

// TestChiefAskPutsTheQuestionIntoTheHostChiefsWindow: a session's chief_ask
// to a chief on a host files the ask (the async contract: an id, then
// attention_wait) and pastes the fenced question into the chief's window,
// marking its turn taken; while the chief is busy nothing is typed and the
// turn is given back (the sweep's retry puts it once it is idle, exactly
// once); with the chief's machine not connected chief_ask refuses towards
// attention_ask, filing nothing.
func TestChiefAskPutsTheQuestionIntoTheHostChiefsWindow(t *testing.T) {
	r := newHostChiefRig(t)
	rec := r.started(t)
	att := newChiefAskAttention()
	r.s.ext.Attention = att
	ctx := chiefHostAs(chiefHostOwner)
	upAndIdle(r, rec)
	asker := chiefCaller(hostOffHost, chiefHostSess2, turnWinOther)
	ask := func() map[string]any {
		t.Helper()
		out := r.s.toolChiefAsk(ctx, asker, `{"question":"Which branch holds the fix?"}`)
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil || isToolErr(out) {
			t.Fatalf("chief_ask: %s", out)
		}
		return m
	}
	first := ask()
	id := int64(first["id"].(float64))
	if first["status"] != "pending" || !strings.Contains(first["next"].(string), "attention_wait") {
		t.Fatalf("chief_ask answered %v, want the ask-and-wait contract", first)
	}
	got := r.pastes()
	if len(got) != 1 || got[0].window != rec.Window || got[0].dispatch != rec.SpawnID ||
		!strings.Contains(got[0].text, "session question #"+strconv.FormatInt(id, 10)) || !strings.Contains(got[0].text, "Which branch holds the fix?") ||
		!strings.Contains(got[0].text, "answer_session_question") {
		t.Fatalf("pastes %+v, want the fenced question in the chief's window", got)
	}
	if !att.isMarked(id) {
		t.Fatal("the pasted question's turn is not marked taken")
	}

	// Busy: nothing typed, the turn given back for the sweep.
	r.setState(rec, mirror.AgentState{Status: mirror.StatusBusy, Session: rec.Session, Since: turnSince + 9})
	second := int64(ask()["id"].(float64))
	if n := len(r.pastes()); n != 1 {
		t.Fatalf("a busy chief was pasted into (%d pastes)", n)
	}
	if att.isMarked(second) {
		t.Fatal("a question not pasted kept its turn: the sweep would never retry it")
	}
	// The sweep's retry, once idle: put once.
	r.setState(rec, mirror.AgentState{Status: mirror.StatusIdle, Session: rec.Session, Since: turnSince + 10})
	if got := r.s.retryQuestion(context.Background(), chiefHostOwner, second); got != chiefQuestionTurn {
		t.Fatalf("the retry = %q, want %q", got, chiefQuestionTurn)
	}
	if got := r.s.retryQuestion(context.Background(), chiefHostOwner, second); got == chiefQuestionTurn || len(r.pastes()) != 2 {
		t.Fatalf("a second retry = %q with %d pastes, want the question put once", got, len(r.pastes()))
	}

	// The chief's machine not connected: the fallback, nothing filed.
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.Online = false })
	before := len(att.asks)
	if out := r.s.toolChiefAsk(ctx, asker, `{"question":"Is the chief there?"}`); !isToolErr(out) ||
		!strings.Contains(out, "runs on "+hostOffHost+", which is not connected now; ask your owner with attention_ask") {
		t.Fatalf("an offline chief: %s, want the attention_ask fallback", out)
	}
	if len(att.asks) != before {
		t.Fatal("the offline fallback filed an ask")
	}
}

// TestTheHookTokenNeverTypesIntoAHostChief (PR 5b round 0, D1): `muster chief
// ask` — POST /api/agents/{name}/messages, the shared hook token's door —
// addressed to the owner's chief on a host types NOTHING into its window,
// with the opt-in on, the chief on and its window idle (every condition a
// turn would need), and does not answer as if it had delivered (no 2xx). The
// door keeps 5a's answer for that row; the owner types to the chief in its
// window's Rendered view.
func TestTheHookTokenNeverTypesIntoAHostChief(t *testing.T) {
	r := newHostChiefRig(t)
	rec := r.started(t)
	upAndIdle(r, rec)
	// Positive control: the window takes a turn now (the same paste a
	// question gets), so a door that typed into it would be seen.
	if err := r.s.hostChiefTurn(chiefHostAs(chiefHostOwner), r.chiefRow(t), turnText); err != nil {
		t.Fatalf("control: the chief's window takes no turn (%v), so this test could not see a paste", err)
	}
	r.setState(rec, mirror.AgentState{Status: mirror.StatusIdle, Session: rec.Session, Since: turnSince + 50})
	before := len(r.pastes())
	name := agents.ChiefNameFor(chiefHostOwner)
	req := httptest.NewRequest(http.MethodPost, "/api/agents/"+name+"/messages", strings.NewReader(`{"message":"`+turnText+` over the hook token"}`))
	req.SetPathValue("name", name)
	req = req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: authz.OperatorUserID, Role: authz.RoleAdmin, Via: authz.ViaHook}))
	w := httptest.NewRecorder()
	func() {
		// 5a's path runs a gateway turn on a row nothing provisions, which
		// this rig's fakes cannot complete: what it answers is 5a's, not this
		// test's — only that nothing was typed and nothing claimed delivery.
		defer func() { _ = recover() }()
		r.s.handleAPIAgentSendMessage(w, req)
	}()
	if got := r.pastes(); len(got) != before {
		t.Fatalf("the hook token's chief ask typed into the host chief's window: %+v", got[before:])
	}
	if w.Code >= 200 && w.Code < 300 && strings.Contains(w.Body.String(), `"view"`) {
		t.Fatalf("the hook token's chief ask answered %d %s, as if delivered to the host chief", w.Code, w.Body)
	}
}

// TestAPluginMessageReachesTheHostChief: with the opt-in and no agent gateway
// the plugin deliverer exists, and its host turn is hostChiefTurn; without the
// opt-in and with no gateway there is none, as before.
func TestAPluginMessageReachesTheHostChief(t *testing.T) {
	r := newHostChiefRig(t)
	ext := r.s.ext
	ext.Plugins = &pluginsNoStore{}
	r.s.UseExtensions(ext)
	if r.s.pluginDeliverer == nil {
		t.Fatal("the opt-in with no agent gateway built no plugin deliverer: a host chief's messages would stay queued forever")
	}
	if !r.s.pluginDeliverer.DeliversOnHosts() {
		t.Fatal("the opt-in's plugin deliverer has no host turn: a host chief's messages would stay queued (chief_on_host)")
	}
	if got := r.s.pluginDeliverer.HostTurnLimit(); got != mirror.MaxPaste {
		t.Fatalf("the deliverer renders a host turn within %d bytes, want the paste limit %d", got, mirror.MaxPaste)
	}
	ext.ChiefHost = nil
	r.s.UseExtensions(ext)
	if r.s.pluginDeliverer != nil {
		t.Fatal("no opt-in and no agent gateway built a plugin deliverer")
	}
}

// pluginsNoStore is a plugins store no call reaches here.
type pluginsNoStore struct{ plugins.Store }

// TestTheChiefsChatIsItsWindowsRenderedView: home and the chief's agent page
// open the Rendered view of the host chief's recorded window — not when the
// viewer is leaving that page, not with no window recorded, not for another
// owner, not with the opt-in off — and Account → Chief links it.
func TestTheChiefsChatIsItsWindowsRenderedView(t *testing.T) {
	r := newHostChiefRig(t)
	rec := r.started(t)
	view := ui.MirrorRef{Host: rec.Host, Session: mirror.AgentSpawnSession, Window: rec.Window}.ViewPath()
	as := func(owner int64, path string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		return req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: owner, Role: authz.RoleAdmin, Via: authz.ViaSession}))
	}
	home := func(except homeExcept) string {
		to, _, err := r.s.homeResolve(as(chiefHostOwner, "/"), except)
		if err != nil {
			t.Fatal(err)
		}
		return to
	}
	if to := home(homeExcept{}); to != view {
		t.Fatalf("home = %q, want the chief's Rendered view %q", to, view)
	}
	if to := home(homeExcept{mirror: ui.MirrorRef{Host: rec.Host, Session: mirror.AgentSpawnSession, Window: rec.Window}}); to == view {
		t.Fatal("home reopened the chief's window the viewer is leaving")
	}
	a := r.chiefRow(t)
	if to := r.s.hostChiefChatHref(as(chiefHostOwner, "/").Context(), a); to != view {
		t.Fatalf("the chief's page opens %q, want %q", to, view)
	}
	w := httptest.NewRecorder()
	req := as(chiefHostOwner, "/agents/"+a.Name)
	req.SetPathValue("name", a.Name)
	func() {
		// Past the redirect the handler draws the agent page, which this
		// rig's fakes cannot: a panic there means "no redirect".
		defer func() { _ = recover() }()
		r.s.handleAgentDetail(w, req)
	}()
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != view {
		t.Fatalf("GET /agents/%s: %d %q, want a redirect to %q", a.Name, w.Code, w.Header().Get("Location"), view)
	}
	// Another owner with a chief window of their own on a host of the same
	// name: owner 1's chief row never opens owner 2's window.
	ctx2 := chiefHostAs(chiefHostOther)
	rec2, _ := r.host.BeginChiefSpawn(ctx2, chiefHostOther, hostOffHost, "claude")
	_, _ = r.host.RecordChiefSpawnWindow(ctx2, chiefHostOther, rec2.SpawnID, hostOffHost, "@94", chiefHostSess2)
	if to := r.s.hostChiefChatHref(as(chiefHostOther, "/").Context(), a); to != "" {
		t.Fatalf("another owner's chat href for owner 1's chief = %q, want none", to)
	}
	page := func() string {
		return r.s.accountChiefSection(as(chiefHostOwner, accountPath))
	}
	if got := page(); !strings.Contains(got, `id="chief-host-chat" class="underline" href="`+html.EscapeString(view)+`"`) {
		t.Fatalf("Account → Chief does not link the chief's window:\n%s", got)
	}
	// The machine not connected: Account says so; home does not change.
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.Online = false })
	if got := page(); !strings.Contains(got, `data-state="offline"`) || !strings.Contains(got, hostOffHost+" is not connected, so your chief is not running") {
		t.Fatalf("Account → Chief for an offline machine:\n%s", got)
	}
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.Online = true })
	// No window recorded: home is not the chief's (the 5a rule).
	ctx := chiefHostAs(chiefHostOwner)
	_, _ = r.host.BeginChiefSpawn(ctx, chiefHostOwner, hostOffHost, "claude")
	if to := home(homeExcept{}); to == view || strings.Contains(to, "/agents/"+a.Name) {
		t.Fatalf("home with no window recorded = %q: the old window, or the host chief's (empty) agent chat", to)
	}
	if to := r.s.hostChiefChatHref(as(chiefHostOwner, "/").Context(), a); to != "" {
		t.Fatalf("the chat href with no window recorded = %q", to)
	}
}

// reconcileRig is the rig with its clock under the test's hand.
func reconcileRig(t *testing.T) (*hostChiefRig, *outcomeClock) {
	t.Helper()
	r := newHostChiefRig(t)
	clock := &outcomeClock{t: time.Date(2031, 4, 5, 6, 7, 8, 0, time.UTC)}
	r.s.now = clock.Now
	r.host.Now = clock.Now
	return r, clock
}

// spawnsSent is how many chief spawns the fake host received.
func (r *hostChiefRig) spawnsSent() int {
	n, _, _ := r.m.counts()
	return n
}

// awaitSpawns waits for the background spawn goroutine to reach the host n
// times in all.
func (r *hostChiefRig) awaitSpawns(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for r.spawnsSent() < n && time.Now().Before(deadline) {
		select {
		case <-r.m.spawned:
		case <-time.After(10 * time.Millisecond):
		}
	}
	if got := r.spawnsSent(); got != n {
		t.Fatalf("%d spawns reached the host, want %d", got, n)
	}
	// And its reply recorded (the fake answers with a window at once).
	for time.Now().Before(deadline) {
		if rec, _ := r.host.HostChief(chiefHostAs(chiefHostOwner), chiefHostOwner); rec.Window != "" || rec.Refusal != "" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the restarted spawn's reply was never recorded")
}

// TestTheReconcilerRestartsAGoneChiefWithoutALoop: a chief whose window is
// listed is up; once it is gone it is started again only after
// hostChiefGoneGrace AND hostChiefRestartDelay since its last spawn, the delay
// doubling with each restart in a row (1, 2, 4 minutes) and back to the base
// once a spawn stayed up hostChiefStable; never while the chief is off, its
// machine is offline (nothing decided) or cannot start it, or its row runs
// elsewhere.
func TestTheReconcilerRestartsAGoneChiefWithoutALoop(t *testing.T) {
	r, clock := reconcileRig(t)
	rec := r.started(t)
	upAndIdle(r, rec)
	if got := r.s.reconcileHostChief(context.Background(), chiefHostOwner); got != hostChiefUp {
		t.Fatalf("listed: %q, want up", got)
	}
	gone := func() {
		r.m.list(hostOffHost, mirror.Window{ID: turnWinOther, Session: "work", Claude: true, ClaudeSession: chiefHostSess2})
	}
	gone()
	step := func(d time.Duration, want string) {
		t.Helper()
		clock.Add(d)
		if got := r.s.reconcileHostChief(context.Background(), chiefHostOwner); got != want {
			t.Fatalf("at +%s: %q, want %q", d, got, want)
		}
	}
	// First seen gone: the grace. The spawn was sent at the clock's start, so
	// after the grace the base delay (1 minute) has not passed yet.
	step(0, hostChiefWaiting)
	step(hostChiefGoneGrace, hostChiefBackingOff)
	step(time.Minute-hostChiefGoneGrace, hostChiefRestarted)
	r.awaitSpawns(t, 2)
	// The new spawn's window comes up (the fake answers at once), then goes:
	// the next restart waits 2 minutes from it.
	gone()
	step(0, hostChiefWaiting)
	step(hostChiefGoneGrace, hostChiefBackingOff)
	step(2*time.Minute-hostChiefGoneGrace-time.Second, hostChiefBackingOff)
	step(time.Second, hostChiefRestarted)
	r.awaitSpawns(t, 3)
	gone()
	step(0, hostChiefWaiting)
	step(4*time.Minute-time.Second, hostChiefBackingOff)
	step(time.Second, hostChiefRestarted)
	r.awaitSpawns(t, 4)

	// Up for hostChiefStable: the run of restarts ends (the base delay again).
	cur, _ := r.host.HostChief(chiefHostAs(chiefHostOwner), chiefHostOwner)
	upAndIdle(r, cur)
	step(hostChiefStable, hostChiefUp)
	gone()
	step(0, hostChiefWaiting)
	step(hostChiefGoneGrace, hostChiefRestarted)
	r.awaitSpawns(t, 5)
	// …and the run starts again from 1: the next restart waits 2 minutes, not
	// the 16 a run of four would.
	gone()
	step(0, hostChiefWaiting)
	step(2*time.Minute-time.Second, hostChiefBackingOff)
	step(time.Second, hostChiefRestarted)
	r.awaitSpawns(t, 6)

	// Never while: the chief off; its machine offline; its machine unable to
	// start it; its row on another machine.
	cur, _ = r.host.HostChief(chiefHostAs(chiefHostOwner), chiefHostOwner)
	gone()
	step(0, hostChiefWaiting)
	clock.Add(time.Hour)
	_ = r.prefs.SetEnabled(context.Background(), chiefHostOwner, false)
	if got := r.s.reconcileHostChief(context.Background(), chiefHostOwner); !strings.HasPrefix(got, hostChiefNotStarted) || !strings.Contains(got, "off") {
		t.Errorf("the chief off: %q", got)
	}
	_ = r.prefs.SetEnabled(context.Background(), chiefHostOwner, true)
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.Online = false })
	if got := r.s.reconcileHostChief(context.Background(), chiefHostOwner); got != hostChiefOffline {
		t.Errorf("its machine offline: %q", got)
	}
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.Online, v.SpawnReady.Chief = true, false })
	if got := r.s.reconcileHostChief(context.Background(), chiefHostOwner); !strings.Contains(got, hostChiefOldMirror) {
		t.Errorf("its machine unable to start it: %q", got)
	}
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.SpawnReady.ChiefNoMCP = true })
	if got := r.s.reconcileHostChief(context.Background(), chiefHostOwner); !strings.Contains(got, hostChiefNoMCP) {
		t.Errorf("its machine without its MCP endpoint: %q", got)
	}
	r.m.setHost(hostOffHost, chiefReadyHost)
	r.rows.mu.Lock()
	for i := range r.rows.rows {
		if r.rows.rows[i].Name == agents.ChiefNameFor(chiefHostOwner) {
			r.rows.rows[i].RunsOnHost = hostOffOther
		}
	}
	r.rows.mu.Unlock()
	if got := r.s.reconcileHostChief(context.Background(), chiefHostOwner); !strings.Contains(got, "does not run on "+hostOffHost) {
		t.Errorf("its row elsewhere: %q", got)
	}
	if n := r.spawnsSent(); n != 6 {
		t.Fatalf("%d spawns, want none more than 6", n)
	}
	if got, _ := r.host.HostChief(chiefHostAs(chiefHostOwner), chiefHostOwner); got.SpawnID != cur.SpawnID {
		t.Fatalf("the record moved to %d without a spawn", got.SpawnID)
	}
}

// TestTheReconcilerFollowsAClearInTheChiefsWindow: when the chief's RECORDED
// window runs another Claude conversation (a /clear), the record follows it,
// so the binding and the turns follow too; a window that is not the
// recorded one, an invalid session id, or a session in another window moves
// nothing.
func TestTheReconcilerFollowsAClearInTheChiefsWindow(t *testing.T) {
	r, _ := reconcileRig(t)
	rec := r.started(t)
	ctx := chiefHostAs(chiefHostOwner)
	list := func(ws ...mirror.Window) { r.m.list(hostOffHost, ws...) }
	tagged := func(id, sess string) mirror.Window {
		return mirror.Window{ID: id, Session: mirror.AgentSpawnSession, Dispatch: rec.SpawnID, Claude: true, ClaudeSession: sess}
	}
	// Another window carrying the chief's tag, running another conversation:
	// not the recorded window, nothing moves.
	list(tagged(rec.Window, rec.Session), tagged(turnWinOther, turnSess3))
	r.s.reconcileHostChief(context.Background(), chiefHostOwner)
	list(tagged(rec.Window, "../not a session id"))
	r.s.reconcileHostChief(context.Background(), chiefHostOwner)
	if got, _ := r.host.HostChief(ctx, chiefHostOwner); got.Session != rec.Session {
		t.Fatalf("the record moved to %q", got.Session)
	}
	list(tagged(rec.Window, turnSess3))
	if got := r.s.reconcileHostChief(context.Background(), chiefHostOwner); got != hostChiefUp {
		t.Fatalf("after a /clear: %q, want up", got)
	}
	if got, _ := r.host.HostChief(ctx, chiefHostOwner); got.Session != turnSess3 || got.Window != rec.Window {
		t.Fatalf("after a /clear the record is %+v, want window %s running %s", got, rec.Window, turnSess3)
	}
	// The binding follows: the new conversation is the chief, the old is not.
	if _, ok := r.s.hostChiefCaller(ctx, hostOffHost, chiefCaller(hostOffHost, turnSess3, rec.Window)); !ok {
		t.Fatal("the cleared conversation is not bound")
	}
	if _, ok := r.s.hostChiefCaller(ctx, hostOffHost, chiefCaller(hostOffHost, rec.Session, rec.Window)); ok {
		t.Fatal("the conversation before the /clear is still bound")
	}
}

// TestTheReconcilerRetriesQueuedTurnsWhileTheChiefIsIdle: the listing hook
// reconciles only the host the chief is recorded on; with the chief up and
// idle it retries the owner's queued plugin messages (retryQueuedForOwner),
// and not while it is busy.
func TestTheReconcilerRetriesQueuedTurnsWhileTheChiefIsIdle(t *testing.T) {
	r, _ := reconcileRig(t)
	rec := r.started(t)
	upAndIdle(r, rec)
	q := &queuedCounter{}
	r.s.ext.Plugins = q
	r.s.pluginDeliverer = &plugins.Deliverer{}
	r.s.hostChiefListing(context.Background(), chiefHostOwner, hostOffOther)
	r.s.WaitForPluginDeliveries()
	if n := q.calls(); n != 0 {
		t.Fatalf("a listing of another host retried %d times", n)
	}
	r.s.hostChiefListing(context.Background(), chiefHostOwner, hostOffHost)
	r.s.WaitForPluginDeliveries()
	if n := q.calls(); n != 1 {
		t.Fatalf("an idle chief: %d retries, want 1", n)
	}
	r.setState(rec, mirror.AgentState{Status: mirror.StatusBusy, Session: rec.Session, Since: turnSince + 30})
	r.s.hostChiefListing(context.Background(), chiefHostOwner, hostOffHost)
	r.s.WaitForPluginDeliveries()
	if n := q.calls(); n != 1 {
		t.Fatalf("a busy chief: %d retries, want still 1", n)
	}
	// Idle again, but the chief turned off (round 1, F5): nothing is retried
	// (it would only count a no_chief attempt at every sweep).
	r.setState(rec, mirror.AgentState{Status: mirror.StatusIdle, Session: rec.Session, Since: turnSince + 31})
	_ = r.prefs.SetEnabled(context.Background(), chiefHostOwner, false)
	r.s.hostChiefListing(context.Background(), chiefHostOwner, hostOffHost)
	r.s.WaitForPluginDeliveries()
	if n := q.calls(); n != 1 {
		t.Fatalf("the chief off: %d retries, want still 1", n)
	}
	_ = r.prefs.SetEnabled(context.Background(), chiefHostOwner, true)
	r.s.hostChiefListing(context.Background(), chiefHostOwner, hostOffHost)
	r.s.WaitForPluginDeliveries()
	if n := q.calls(); n != 2 {
		t.Fatalf("control, the chief on again: %d retries, want 2", n)
	}
}

// TestALongQuestionFitsAndTheChiefNeverAsksItself (round 1, F6 and F4): a
// question whose rendered turn is over the paste limit is cut to fit (the
// note says so) and pasted, never refused at every sweep; and the chief's own
// window asking chief_ask is told there is no chief above it, with nothing
// filed or pasted.
func TestALongQuestionFitsAndTheChiefNeverAsksItself(t *testing.T) {
	r := newHostChiefRig(t)
	rec := r.started(t)
	att := newChiefAskAttention()
	r.s.ext.Attention = att
	ctx := chiefHostAs(chiefHostOwner)
	upAndIdle(r, rec)
	question := strings.Repeat("€\n", 2000) // 4,000 runes; " ⏎ " makes it 16,000 bytes rendered
	q := attention.Ask{ID: 707, Owner: chiefHostOwner, Question: question, ToChief: true, ExpiresAt: time.Now().Add(time.Hour),
		Asker: attention.Asker{MirrorHost: hostOffHost, MirrorSession: chiefHostSess2, Label: "a long one"}}
	if full := renderChiefQuestion(q, "nowhere", nil, "0123456789abcdef"); len(full) <= mirror.MaxPaste {
		t.Fatalf("instrument check: the question renders %d bytes, within the limit", len(full))
	}
	att.asks[q.ID] = q
	if got := r.s.putQuestionToChief(ctx, r.chiefRow(t), q, nil); got != chiefQuestionTurn {
		t.Fatalf("a long question: %q, want put", got)
	}
	got := r.pastes()
	if len(got) != 1 || len(got[0].text) > mirror.MaxPaste || !strings.Contains(got[0].text, "[truncated, "+strconv.Itoa(len(question))+" bytes") {
		n := 0
		if len(got) > 0 {
			n = len(got[0].text)
		}
		t.Fatalf("the long question's paste: %d pastes, %d bytes", len(got), n)
	}
	// The chief's own window asks: no chief above it.
	before := len(att.asks)
	if out := r.s.toolChiefAsk(ctx, chiefCaller(hostOffHost, rec.Session, rec.Window), `{"question":"Who is the chief?"}`); !isToolErr(out) ||
		!strings.Contains(out, "your owner has no chief agent to ask") {
		t.Fatalf("the chief asking itself: %s", out)
	}
	if len(att.asks) != before || len(r.pastes()) != 1 {
		t.Fatal("the chief's own question was filed or pasted")
	}
}

// TestARestartNeverLeavesASecondChiefWindow (round 1, F2): while the recorded
// spawn is still awaited (no window, inside the countdown) chief_restart is
// refused unless force; with force a new spawn replaces it, and when the
// replaced spawn's reply arrives late, its window is closed (agent-close
// naming the conversation it reported) and the record stays the new spawn's.
// A late reply for a spawn this process never sent is left to the others.
func TestARestartNeverLeavesASecondChiefWindow(t *testing.T) {
	r := newHostChiefRig(t)
	r.m.mu.Lock()
	r.m.spawnErr = mirror.ErrSpawnUnconfirmed
	r.m.mu.Unlock()
	if back := r.choose(t, chiefHostOwner, hostOffHost); !strings.Contains(back, "chief=hostsaved") {
		t.Fatal(back)
	}
	r.awaitSent(t, 1)
	ctx := chiefHostAs(chiefHostOwner)
	first, _ := r.host.HostChief(ctx, chiefHostOwner)
	r.m.list(hostOffHost, mirror.Window{ID: turnWinOther, Session: "work", Claude: true, ClaudeSession: chiefHostSess2})
	mine := toolCaller{asker: attention.Asker{MirrorHost: hostOffHost, MirrorSession: chiefHostSess2}, mirrorWindow: turnWinOther}
	if out := r.s.toolChiefRestart(ctx, mine, `{}`); !isToolErr(out) || !strings.Contains(out, "is still starting on "+hostOffHost) {
		t.Fatalf("restart while starting: %s, want refused", out)
	}
	if n := r.spawnsSent(); n != 1 {
		t.Fatalf("a refused restart sent a spawn (%d)", n)
	}
	if out := r.s.toolChiefRestart(ctx, mine, `{"force":true}`); isToolErr(out) || !strings.Contains(out, `"restarted":true`) {
		t.Fatalf("forced: %s", out)
	}
	r.awaitSent(t, 2)
	second, _ := r.host.HostChief(ctx, chiefHostOwner)
	if second.SpawnID == first.SpawnID {
		t.Fatal("no new spawn recorded")
	}
	// The replaced spawn answers late. From ANOTHER host first: nothing is
	// closed there (it was never sent there), and it still closes on its own.
	late := mirror.Msg{Type: mirror.TypeAgentSpawned, Dispatch: first.SpawnID,
		Spawned: &mirror.AgentSpawned{Session: mirror.AgentSpawnSession, Window: "@81", AgentSession: turnSess3}}
	r.s.HostDispatchSpawnReply(chiefHostOwner, hostOffOther, late)
	time.Sleep(50 * time.Millisecond)
	if _, closes, _ := r.m.counts(); closes != 0 {
		t.Fatalf("a reply from another host closed %d windows", closes)
	}
	r.s.HostDispatchSpawnReply(chiefHostOwner, hostOffHost, late)
	deadline := time.Now().Add(5 * time.Second)
	var closes []mirror.AgentCloseReq
	for time.Now().Before(deadline) {
		r.m.mu.Lock()
		closes = append([]mirror.AgentCloseReq(nil), r.m.closes...)
		r.m.mu.Unlock()
		if len(closes) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(closes) != 1 || closes[0] != (mirror.AgentCloseReq{Session: mirror.AgentSpawnSession, Window: "@81", Key: turnSess3}) {
		t.Fatalf("closes %+v, want the replaced spawn's window @81 naming its conversation", closes)
	}
	if got, _ := r.host.HostChief(ctx, chiefHostOwner); got.SpawnID != second.SpawnID || got.Window != "" {
		t.Fatalf("the record after the late reply = %+v, want the new spawn's, unanswered", got)
	}
	// A reply for a spawn id this process never sent as the chief's is not
	// the host chief's to close.
	if r.s.applyChiefSpawnReply(context.Background(), chiefHostOwner, hostOffHost, mirror.Msg{Type: mirror.TypeAgentSpawned, Dispatch: first.SpawnID + 900,
		Spawned: &mirror.AgentSpawned{Session: mirror.AgentSpawnSession, Window: "@82", AgentSession: turnSess3}}) {
		t.Fatal("a reply for an unknown dispatch was taken as a replaced chief spawn's")
	}
}

// TestARestartPastTheCountdownNeedsNoForce (round 2): the "still starting"
// refusal holds only INSIDE the pending countdown; a spawn awaited longer
// than that is restarted without force (and a late reply for it is still
// closed, within hostChiefSentKept). Past hostChiefSentKept a late reply
// closes nothing, and the list forgets the id (it is bounded).
func TestARestartPastTheCountdownNeedsNoForce(t *testing.T) {
	r := newHostChiefRig(t)
	// The real time until the test sets one, installed BEFORE the choose: its
	// spawn reply is applied on its own goroutine, which reads s.now.
	var fixed atomic.Pointer[time.Time]
	r.s.now = func() time.Time {
		if at := fixed.Load(); at != nil {
			return *at
		}
		return time.Now()
	}
	setClock := func(at time.Time) { fixed.Store(&at) }
	r.m.mu.Lock()
	r.m.spawnErr = mirror.ErrSpawnUnconfirmed
	r.m.mu.Unlock()
	if back := r.choose(t, chiefHostOwner, hostOffHost); !strings.Contains(back, "chief=hostsaved") {
		t.Fatal(back)
	}
	r.awaitSent(t, 1)
	ctx := chiefHostAs(chiefHostOwner)
	first, _ := r.host.HostChief(ctx, chiefHostOwner)
	r.m.list(hostOffHost, mirror.Window{ID: turnWinOther, Session: "work", Claude: true, ClaudeSession: chiefHostSess2})
	mine := toolCaller{asker: attention.Asker{MirrorHost: hostOffHost, MirrorSession: chiefHostSess2}, mirrorWindow: turnWinOther}
	setClock(first.SpawnedAt.Add(hostPendingCountdown + time.Second))
	if out := r.s.toolChiefRestart(ctx, mine, `{}`); isToolErr(out) || !strings.Contains(out, `"restarted":true`) {
		t.Fatalf("a spawn awaited past the countdown, no force: %s, want restarted", out)
	}
	r.awaitSent(t, 2)
	// Past hostChiefSentKept since it was sent: its late reply closes nothing.
	setClock(first.SpawnedAt.Add(hostChiefSentKept + time.Second))
	late := mirror.Msg{Type: mirror.TypeAgentSpawned, Dispatch: first.SpawnID,
		Spawned: &mirror.AgentSpawned{Session: mirror.AgentSpawnSession, Window: "@83", AgentSession: turnSess3}}
	if r.s.applyChiefSpawnReply(context.Background(), chiefHostOwner, hostOffHost, late) {
		t.Fatal("a reply later than hostChiefSentKept was taken as a replaced chief spawn's")
	}
	time.Sleep(50 * time.Millisecond)
	if _, closes, _ := r.m.counts(); closes != 0 {
		t.Fatalf("a reply later than hostChiefSentKept closed %d windows", closes)
	}
	r.s.hostChief.mu.Lock()
	_, kept := r.s.hostChief.sent[chiefHostOwner][first.SpawnID]
	r.s.hostChief.mu.Unlock()
	if kept {
		t.Fatal("the expired spawn id is still remembered: the list is not bounded")
	}
}

// awaitSent waits until n spawns in all reached the fake host.
func (r *hostChiefRig) awaitSent(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for r.spawnsSent() < n && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := r.spawnsSent(); got != n {
		t.Fatalf("%d spawns reached the host, want %d", got, n)
	}
}

// queuedCounter is a plugins store whose QueuedForOwner counts its calls and
// lists nothing.
type queuedCounter struct {
	plugins.Store
	mu sync.Mutex
	n  int
}

func (q *queuedCounter) QueuedForOwner(context.Context, int64, int) ([]plugins.Message, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.n++
	return nil, nil
}

func (q *queuedCounter) calls() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.n
}

// TestTheSweepReconcilesEveryHostChief: the sweep reconciles each owner the
// store names (and nothing without the opt-in).
func TestTheSweepReconcilesEveryHostChief(t *testing.T) {
	r, clock := reconcileRig(t)
	r.started(t)
	r.m.list(hostOffHost)
	r.s.sweepHostChiefs(context.Background())
	clock.Add(hostChiefRestartBase)
	r.s.sweepHostChiefs(context.Background())
	r.awaitSpawns(t, 2)
	r.s.ext.ChiefHost = nil
	done := make(chan struct{})
	go func() { r.s.RunHostChiefSweep(context.Background(), time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the sweep did not return at once without the opt-in")
	}
}

// TestChiefRestartClosesTheHostChiefsWindowAndStartsItAgain: chief_restart for
// a chief on a host closes its recorded window (agent-close naming the
// recorded conversation) and starts a new spawn at once, whatever the
// reconciler's delay; mid-turn it is refused unless force; its machine
// offline, or one that cannot close windows, is refused with nothing done.
func TestChiefRestartClosesTheHostChiefsWindowAndStartsItAgain(t *testing.T) {
	r := newHostChiefRig(t)
	rec := r.started(t)
	upAndIdle(r, rec)
	ctx := chiefHostAs(chiefHostOwner)
	if !r.s.chiefRestartOn() {
		t.Fatal("chief_restart is not offered with the chief on a host and no provisioner")
	}
	mine := toolCaller{asker: attention.Asker{MirrorHost: hostOffHost, MirrorSession: chiefHostSess2}, mirrorWindow: turnWinOther}
	restart := func(args string) string { return r.s.toolChiefRestart(ctx, mine, args) }
	// The chief's own window is a window muster started: never the owner's.
	if out := r.s.toolChiefRestart(ctx, chiefCaller(hostOffHost, rec.Session, rec.Window), `{"force":true}`); !isToolErr(out) ||
		!strings.Contains(out, ownerAuthoritySpawned) {
		t.Fatalf("the chief restarting itself: %s, want refused", out)
	}

	r.setState(rec, mirror.AgentState{Status: mirror.StatusBusy, Session: rec.Session, Since: turnSince + 40})
	if out := restart(`{}`); !isToolErr(out) || !strings.Contains(out, "is mid-turn in its window") {
		t.Fatalf("mid-turn: %s, want refused", out)
	}
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.AgentClose = false })
	if out := restart(`{"force":true}`); !isToolErr(out) || !strings.Contains(out, "does not close windows") {
		t.Fatalf("no agent-close: %s, want refused", out)
	}
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.AgentClose, v.Online = true, false })
	if out := restart(`{"force":true}`); !isToolErr(out) || !strings.Contains(out, "which is not connected") {
		t.Fatalf("offline: %s, want refused", out)
	}
	r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.Online = true })
	if _, closes, _ := r.m.counts(); closes != 0 || r.spawnsSent() != 1 {
		t.Fatalf("a refused restart closed %d windows / sent %d spawns", closes, r.spawnsSent())
	}
	out := restart(`{"force":true}`)
	if isToolErr(out) || !strings.Contains(out, `"restarted":true`) || !strings.Contains(out, `"forced":true`) {
		t.Fatalf("forced: %s", out)
	}
	r.m.mu.Lock()
	closes := append([]mirror.AgentCloseReq(nil), r.m.closes...)
	r.m.mu.Unlock()
	if len(closes) != 1 || closes[0] != (mirror.AgentCloseReq{Session: mirror.AgentSpawnSession, Window: rec.Window, Key: rec.Session}) {
		t.Fatalf("closes %+v, want the recorded window naming the recorded conversation", closes)
	}
	r.awaitSpawns(t, 2)
	if got, _ := r.host.HostChief(ctx, chiefHostOwner); got.SpawnID == rec.SpawnID || got.Host != hostOffHost {
		t.Fatalf("the record after the restart = %+v", got)
	}
}

// TestNothingOfTheHostChiefWithoutTheOptIn pins the opt-in: on a server
// WITHOUT MUSTER_CHIEF_RUNTIME=host (Extensions.ChiefHost nil) that still
// holds a host chief's row and record (left from a time it was on), nothing
// of 5b acts — no paste, no restart, no Rendered-view home or redirect, no
// chief ask reply of its own, chief_restart not offered without a
// provisioner, and the plugin deliverer as before.
func TestNothingOfTheHostChiefWithoutTheOptIn(t *testing.T) {
	r, clock := reconcileRig(t)
	rec := r.started(t)
	upAndIdle(r, rec)
	a := r.chiefRow(t)
	ctx := chiefHostAs(chiefHostOwner)
	r.s.ext.ChiefHost = nil
	if err := r.s.hostChiefTurn(ctx, a, turnText); hostNotSent(err) == "" {
		t.Errorf("hostChiefTurn = %v, want not sent", err)
	}
	r.m.list(hostOffHost)
	clock.Add(time.Hour)
	if got := r.s.reconcileHostChief(context.Background(), chiefHostOwner); got != hostChiefOff {
		t.Errorf("reconcile = %q, want off", got)
	}
	r.s.hostChiefListing(context.Background(), chiefHostOwner, hostOffHost)
	if r.s.chiefRestartOn() {
		t.Error("chief_restart is offered with no provisioner and no opt-in")
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req = req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: chiefHostOwner, Role: authz.RoleAdmin, Via: authz.ViaSession}))
	if to := r.s.hostChiefChatHref(req.Context(), a); to != "" {
		t.Errorf("the chat href = %q", to)
	}
	if to, _, _ := r.s.homeResolve(req, homeExcept{}); strings.Contains(to, "window="+strings.TrimPrefix(rec.Window, "@")) || strings.Contains(to, rec.Window) {
		t.Errorf("home = %q, the chief's window", to)
	}
	if _, err := r.s.turnChief(ctx); !errors.Is(err, ErrChiefOnHost) {
		t.Errorf("turnChief = %v", err)
	}
	if n := len(r.pastes()); n != 0 {
		t.Errorf("%d pastes", n)
	}
	if n := r.spawnsSent(); n != 1 {
		t.Errorf("%d spawns, want only the designation's", n)
	}
}

// pasteRaceMirror is the rig's hub whose paste runs during while it is on its way, and
// after it is a paste the host has not reported a turn for.
type pasteRaceMirror struct {
	*hostOfficerMirror
	during, after func()
}

func (m pasteRaceMirror) PasteWindow(context.Context, string, string, string, string, mirror.PasteTarget, ...mirror.PasteOption) error {
	m.during()
	m.after()
	return nil
}

// TestAChiefsWindowIsNotClosedOverAMessageJustPasted: neither door that closes the window
// of a chief to start it again closes it while a turn is being pasted, nor right after,
// when the window still reads idle. chief_restart with force does, once the paste is done.
func TestAChiefsWindowIsNotClosedOverAMessageJustPasted(t *testing.T) {
	mine := toolCaller{asker: attention.Asker{MirrorHost: hostOffHost, MirrorSession: chiefHostSess2}, mirrorWindow: turnWinOther}
	for name, c := range map[string]struct {
		again func(r *hostChiefRig) string
		says  string
		close int
	}{
		"chosen to run as Codex": {func(r *hostChiefRig) string {
			return r.s.closeHostChiefFor(chiefHostAs(chiefHostOwner), chiefHostOwner, hostOffHost, "codex")
		}, "movebusy", 0},
		"chief_restart": {func(r *hostChiefRig) string {
			return r.s.toolChiefRestart(chiefHostAs(chiefHostOwner), mine, `{}`)
		}, "a message was just pasted into the chief's window", 0},
		"chief_restart with force": {func(r *hostChiefRig) string {
			return r.s.toolChiefRestart(chiefHostAs(chiefHostOwner), mine, `{"force":true}`)
		}, `"forced":true`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHostChiefRig(t)
			rec := r.started(t)
			upAndIdle(r, rec)
			said := make(chan string, 1)
			r.s.ext.Mirror = pasteRaceMirror{r.m, func() {
				go func() { said <- c.again(r) }()
				time.Sleep(200 * time.Millisecond) // long enough for a close that does not wait
				if _, closes, _ := r.m.counts(); closes != 0 {
					t.Errorf("closed %d windows while the message was on its way", closes)
				}
			}, func() {
				r.setState(rec, mirror.AgentState{Status: mirror.StatusIdle, Session: rec.Session, Since: turnSince, Pasted: turnSince})
			}}
			if err := r.s.hostChiefTurn(context.Background(), r.chiefRow(t), "a question"); err != nil {
				t.Fatal(err)
			}
			if got := <-said; !strings.Contains(got, c.says) {
				t.Errorf("answered %q, want %q", got, c.says)
			}
			if _, closes, _ := r.m.counts(); closes != c.close {
				t.Errorf("closed %d windows, want %d", closes, c.close)
			}
		})
	}
}
