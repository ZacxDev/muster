package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE AUTOMATIC PRIMARY ROLLOVER (chief_primary_rollover.go), in memory: one
// owner's chief, its chats, its delivery claim and its usage rows held by the
// fakes below, and the real sweep, gate, fresh primary and handover over them.
// The Postgres half (the store's column and the whole path on real stores) is
// chief_primary_rollover_pg_test.go.
// ---------------------------------------------------------------------------

const rollChiefID, rollOwner = 71, 1

// rollAgents is one owner's chief and its chats, in memory.
type rollAgents struct {
	stubAgentsStore
	mu       sync.Mutex
	chief    agents.Agent
	sessions []agents.ChatSession
	msgs     []agents.ChatMessage
	claim    string // the delivery claim's holder, "" unheld
	fresh    int    // FreshPrimary calls
	// duringSwitch, when set, runs inside FreshPrimary before it switches: a
	// delivery arriving while the switch is under way.
	duringSwitch func()
}

func newRollAgents() *rollAgents {
	return &rollAgents{
		chief: agents.Agent{ID: rollChiefID, Name: "brisk-heron", DisplayName: ChiefDisplayName, OwnerID: rollOwner,
			Status: agents.StatusRunning, HooksToken: "roll-chief-token"},
		sessions: []agents.ChatSession{{ID: 500, AgentID: rollChiefID, SessionKey: "brisk-heron-primary", IsDefault: true}},
	}
}

func (r *rollAgents) List(context.Context) ([]agents.Agent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return []agents.Agent{r.chief}, nil
}

func (r *rollAgents) Get(_ context.Context, id int64) (agents.Agent, error) {
	if id != rollChiefID {
		return agents.Agent{}, pgx.ErrNoRows
	}
	return r.chief, nil
}

func (r *rollAgents) GetByName(_ context.Context, name string) (agents.Agent, error) {
	if name != r.chief.Name {
		return agents.Agent{}, pgx.ErrNoRows
	}
	return r.chief, nil
}

func (r *rollAgents) primary() agents.ChatSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.sessions {
		if s.IsDefault {
			return s
		}
	}
	return agents.ChatSession{}
}

func (r *rollAgents) DefaultSession(context.Context, int64, string) (agents.ChatSession, error) {
	return r.primary(), nil
}

func (r *rollAgents) LatestOrCreateSession(ctx context.Context, id int64, name string) (agents.ChatSession, error) {
	return r.DefaultSession(ctx, id, name)
}

func (r *rollAgents) GetSession(_ context.Context, id int64) (agents.ChatSession, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.sessions {
		if s.ID == id {
			return s, nil
		}
	}
	return agents.ChatSession{}, pgx.ErrNoRows
}

func (r *rollAgents) SessionByKey(_ context.Context, _ int64, key string) (agents.ChatSession, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.sessions {
		if s.SessionKey == key {
			return s, nil
		}
	}
	return agents.ChatSession{}, pgx.ErrNoRows
}

func (r *rollAgents) CreateSessionOn(context.Context, int64, string, string, string) (agents.ChatSession, error) {
	return agents.ChatSession{}, errors.New("rollAgents: no session is opened here")
}

func (r *rollAgents) SetDefaultSession(context.Context, int64, int64) error {
	return errors.New("rollAgents: the default is moved only by FreshPrimary")
}

func (r *rollAgents) ListChats(context.Context, int64) ([]agents.ChatListing, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]agents.ChatListing, 0, len(r.sessions))
	for _, s := range r.sessions {
		out = append(out, agents.ChatListing{ChatSession: s})
	}
	return out, nil
}

func (r *rollAgents) SetArchived(context.Context, int64, int64, bool) (agents.ChatSession, error) {
	return agents.ChatSession{}, errors.New("rollAgents: not archived here")
}

// FreshPrimary is the store's switch: the old default archived, a new one made.
func (r *rollAgents) FreshPrimary(_ context.Context, agentID int64, name, runtime, _ string) (agents.ChatSession, agents.ChatSession, error) {
	if hook := r.duringSwitch; hook != nil {
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fresh++
	now := time.Now()
	var old agents.ChatSession
	for i := range r.sessions {
		if r.sessions[i].IsDefault {
			r.sessions[i].IsDefault, r.sessions[i].ArchivedAt = false, &now
			old = r.sessions[i]
		}
	}
	fresh := agents.ChatSession{ID: int64(500 + len(r.sessions)), AgentID: agentID, IsDefault: true, Runtime: runtime,
		SessionKey: fmt.Sprintf("%s-fresh-%d", name, len(r.sessions))}
	r.sessions = append(r.sessions, fresh)
	return old, fresh, nil
}

func (r *rollAgents) freshCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fresh
}

func (r *rollAgents) AddChatMessage(_ context.Context, m agents.ChatMessage) (agents.ChatMessage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m.ID = int64(len(r.msgs) + 1)
	r.msgs = append(r.msgs, m)
	return m, nil
}

func (r *rollAgents) ListRecentChatMessages(_ context.Context, sessionID int64, _ int) ([]agents.ChatMessage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []agents.ChatMessage
	for _, m := range r.msgs {
		if m.SessionID == sessionID {
			out = append(out, m)
		}
	}
	return out, nil
}

func (r *rollAgents) LastMessageByAgentIDs(context.Context, []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

// The delivery claim: one holder at a time, as the store's conditional UPDATE.
func (r *rollAgents) ClaimKickoff(_ context.Context, _ int64, owner string, _ time.Duration) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.claim != "" {
		return false, nil
	}
	r.claim = owner
	return true, nil
}

func (r *rollAgents) ClaimKickoffForDelivery(ctx context.Context, id int64, owner string, ttl time.Duration) (bool, error) {
	return r.ClaimKickoff(ctx, id, owner, ttl)
}

func (r *rollAgents) ReleaseKickoffClaim(_ context.Context, _ int64, owner string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.claim == owner {
		r.claim = ""
	}
	return nil
}

func (r *rollAgents) holder() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.claim
}

// rollUsage is the chief's usage rows: per session, its latest fill and
// whether its newest turn overflowed; every recorded turn is kept.
type rollUsage struct {
	mu       sync.Mutex
	fill     map[int64]int64 // session -> latest context_tokens (absent: none recorded)
	overflow map[int64]bool  // session -> newest turn failed on the window
	turns    []chiefusage.Turn
}

func newRollUsage() *rollUsage {
	return &rollUsage{fill: map[int64]int64{}, overflow: map[int64]bool{}}
}

func (u *rollUsage) RecordTurn(_ context.Context, t chiefusage.Turn) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.turns = append(u.turns, t)
	return nil
}
func (u *rollUsage) RecordHandling(context.Context, chiefusage.Handling) error { return nil }
func (u *rollUsage) Report(context.Context, time.Time) (chiefusage.Report, error) {
	return chiefusage.Report{}, nil
}

func (u *rollUsage) LatestContext(_ context.Context, id int64) (chiefusage.SessionContext, bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	n, ok := u.fill[id]
	return chiefusage.SessionContext{Tokens: n}, ok, nil
}

func (u *rollUsage) LatestOverflowed(_ context.Context, id int64) (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.overflow[id], nil
}

func (u *rollUsage) recorded() []chiefusage.Turn {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]chiefusage.Turn(nil), u.turns...)
}

// rollPlugins is the owner's plugin queue: queued is how many messages wait.
type rollPlugins struct {
	plugins.Store
	mu     sync.Mutex
	queued int
}

func (p *rollPlugins) QueuedForOwner(context.Context, int64, int) ([]plugins.Message, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]plugins.Message, p.queued)
	return out, nil
}

// rollGateway answers every turn, recording (session key, text); a turn in a
// session key listed in fail fails with that error.
type rollGateway struct {
	mu    sync.Mutex
	keys  []string
	texts []string
	fail  map[string]error
}

func (g *rollGateway) Chat(context.Context, agents.Agent, string, string, func(string)) (string, error) {
	return "", errors.New("rollGateway: the tool-less path is not expected here")
}

func (g *rollGateway) ChatWithTools(_ context.Context, _ agents.Agent, key, _, text string, _ []agents.ToolDef, _ agents.ToolDispatch, emit agents.StreamEmit) (string, error) {
	g.mu.Lock()
	g.keys, g.texts = append(g.keys, key), append(g.texts, text)
	err := g.fail[key]
	g.mu.Unlock()
	if err != nil {
		return "", err
	}
	reply := "HANDOVER: two deploys in flight"
	if emit != nil {
		emit(agents.StreamEvent{Kind: "text", Text: reply})
	}
	return reply, nil
}

func (g *rollGateway) turns() (keys, texts []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.keys...), append([]string(nil), g.texts...)
}

// syncLog is a log sink the handover goroutine and the test both read.
type syncLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type rollFixture struct {
	s     *Server
	ag    *rollAgents
	usage *rollUsage
	plug  *rollPlugins
	gw    *rollGateway
	logs  *syncLog
}

func newRollFixture(t *testing.T, threshold int64) *rollFixture {
	t.Helper()
	f := &rollFixture{ag: newRollAgents(), usage: newRollUsage(), plug: &rollPlugins{}, gw: &rollGateway{fail: map[string]error{}}, logs: &syncLog{}}
	f.s = New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(f.logs, "", 0))
	f.s.UseExtensions(Extensions{
		Notes:                      stubNotesStore{},
		Agents:                     f.ag,
		Gateway:                    f.gw,
		ChiefUsage:                 f.usage,
		Plugins:                    f.plug,
		ChiefPrimaryRolloverTokens: threshold,
	})
	t.Cleanup(func() {
		if out := f.logs.String(); strings.Contains(out, "panic") {
			t.Errorf("a goroutine panicked:\n%s", out)
		}
	})
	return f
}

// pass runs one sweep and waits for the handover it started (if any) to end.
func (f *rollFixture) pass(t *testing.T) int {
	t.Helper()
	n, err := f.s.ChiefPrimaryRolloverPass(context.Background())
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	eventuallyAPI(t, "the fresh-primary hold to be released", func() bool {
		_, held := f.s.freshPrimaries.Load(int64(rollChiefID))
		return !held
	})
	return n
}

// TestRolloverDue pins the threshold rule, with a fill on each side of the
// threshold and at it, an overflow with and without a fill, and the off
// switch over a case that would otherwise roll.
func TestRolloverDue(t *testing.T) {
	for _, c := range []struct {
		name              string
		threshold, tokens int64
		found, overflowed bool
		wantDue           bool
		wantSize          int64
	}{
		{"above", 150_000, 918_000, true, false, true, 918_000},
		{"just above", 150_000, 150_001, true, false, true, 150_001},
		{"at the threshold", 150_000, 150_000, true, false, false, 0},
		{"below", 150_000, 40_000, true, false, false, 0},
		{"none recorded", 150_000, 0, false, false, false, 0},
		{"overflowed, none recorded", 150_000, 0, false, true, true, -1},
		{"overflowed under a fill below", 150_000, 90_000, true, true, true, -1},
		{"overflowed over a fill above", 150_000, 918_000, true, true, true, 918_000},
		{"off", 0, 918_000, true, true, false, 0},
		{"negative is off", -5, 918_000, true, true, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			due, size := rolloverDue(c.threshold, c.tokens, c.found, c.overflowed)
			if due != c.wantDue || size != c.wantSize {
				t.Errorf("rolloverDue(%d, %d, %v, %v) = %v, %d; want %v, %d", c.threshold, c.tokens, c.found, c.overflowed,
					due, size, c.wantDue, c.wantSize)
			}
		})
	}
}

// TestTheHandoverPromptsAreTheirOwn pins both last prompts whole: the owner's
// Fresh primary says the owner started it, the rollover says muster did,
// automatically, because the context grew.
func TestTheHandoverPromptsAreTheirOwn(t *testing.T) {
	const owner = "[muster] Your owner started a FRESH primary chat; this conversation is now archived " +
		"and nothing more will be delivered to it. Write a short handover for your next primary chat — at most 200 words: " +
		"what is in flight, what you are waiting on, and anything you promised your owner. Plain text, no preamble."
	const auto = "[muster] This primary chat was rolled over AUTOMATICALLY because its context " +
		"grew too large; muster started a fresh primary chat, this conversation is now archived and nothing more will be " +
		"delivered to it. Write a short handover for your next primary chat — at most 200 words: what is in flight, what " +
		"you are waiting on, and anything you promised your owner. Plain text, no preamble."
	if FreshPrimaryHandoverPrompt != owner {
		t.Errorf("the owner's handover prompt is\n%q\nwant\n%q", FreshPrimaryHandoverPrompt, owner)
	}
	if FreshPrimaryRolloverHandoverPrompt != auto {
		t.Errorf("the rollover's handover prompt is\n%q\nwant\n%q", FreshPrimaryRolloverHandoverPrompt, auto)
	}
}

// TestTheSweepRollsAPrimaryOverItsThreshold: a primary whose latest fill is
// over the threshold is rolled: a new primary, the old archived, the old chat's
// last turn the ROLLOVER prompt (not the owner's), the new primary's first turn
// the fenced handover, the delivery claim released, the rollover logged with
// the chief, both chats, the size and whether the handover was written.
func TestTheSweepRollsAPrimaryOverItsThreshold(t *testing.T) {
	f := newRollFixture(t, 150_000)
	old := f.ag.primary()
	f.usage.fill[old.ID] = 918_000
	if n := f.pass(t); n != 1 {
		t.Fatalf("the pass rolled %d primaries, want 1", n)
	}
	fresh := f.ag.primary()
	if fresh.ID == old.ID {
		t.Fatal("the primary did not move")
	}
	if got, _ := f.ag.GetSession(context.Background(), old.ID); got.ArchivedAt == nil || got.IsDefault {
		t.Errorf("the old primary is not archived: %+v", got)
	}
	eventuallyAPI(t, "the handover's two turns", func() bool { k, _ := f.gw.turns(); return len(k) == 2 })
	keys, texts := f.gw.turns()
	if keys[0] != old.SessionKey || texts[0] != FreshPrimaryRolloverHandoverPrompt {
		t.Errorf("first turn %q in %q, want the rollover's handover prompt in the old primary", texts[0], keys[0])
	}
	if keys[1] != fresh.SessionKey || !strings.HasPrefix(texts[1], FreshPrimaryHandoverPreface) ||
		!strings.Contains(texts[1], "| HANDOVER: two deploys in flight") {
		t.Errorf("second turn %q in %q, want the fenced handover in the new primary", texts[1], keys[1])
	}
	if h := f.ag.holder(); h != "" {
		t.Errorf("the delivery claim is still held by %q after the switch", h)
	}
	eventuallyAPI(t, "the handover's log line", func() bool { return strings.Contains(f.logs.String(), "handover written: true") })
	logs := f.logs.String()
	for _, want := range []string{
		fmt.Sprintf("brisk-heron (chief %d): primary %d rolled over to fresh primary %d (context 918000 tokens; threshold 150000)", rollChiefID, old.ID, fresh.ID),
		fmt.Sprintf("handover from primary %d to fresh primary %d ended (handover written: true)", old.ID, fresh.ID),
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("the log has no %q:\n%s", want, logs)
		}
	}
	// The new primary has no usage yet: the next pass leaves it alone.
	if n := f.pass(t); n != 0 || f.ag.freshCalls() != 1 {
		t.Errorf("the next pass rolled %d (switches %d), want the fresh primary left alone", n, f.ag.freshCalls())
	}
}

// TestTheSweepLeavesAPrimaryAtOrUnderItsThreshold: a fill at the threshold, or
// under it, or none recorded, is not rolled, and nothing is switched or sent.
func TestTheSweepLeavesAPrimaryAtOrUnderItsThreshold(t *testing.T) {
	for _, c := range []struct {
		name string
		fill int64
		set  bool
	}{{"under", 149_999, true}, {"at", 150_000, true}, {"none recorded", 0, false}} {
		t.Run(c.name, func(t *testing.T) {
			f := newRollFixture(t, 150_000)
			if c.set {
				f.usage.fill[f.ag.primary().ID] = c.fill
			}
			if n := f.pass(t); n != 0 || f.ag.freshCalls() != 0 {
				t.Errorf("rolled %d (switches %d), want none", n, f.ag.freshCalls())
			}
			if k, _ := f.gw.turns(); len(k) != 0 {
				t.Errorf("turns were sent: %v", k)
			}
		})
	}
}

// TestAZeroThresholdTurnsTheRolloverOff: with the threshold 0, a primary far
// over any threshold and overflowed is not rolled, and the loop returns at
// once. Control: the same primary with a threshold is rolled.
func TestAZeroThresholdTurnsTheRolloverOff(t *testing.T) {
	f := newRollFixture(t, 0)
	id := f.ag.primary().ID
	f.usage.fill[id], f.usage.overflow[id] = 918_000, true
	if n := f.pass(t); n != 0 || f.ag.freshCalls() != 0 {
		t.Fatalf("off: rolled %d (switches %d), want none", n, f.ag.freshCalls())
	}
	done := make(chan struct{})
	go func() { f.s.RunChiefPrimaryRollover(context.Background(), time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("off: the loop did not return")
	}
	f.s.ext.ChiefPrimaryRolloverTokens = 150_000
	if n := f.pass(t); n != 1 {
		t.Fatalf("control: with a threshold the same primary rolled %d, want 1", n)
	}
}

// TestTheSweepWaitsForAnIdleChief: over its threshold, a primary is NOT rolled
// while the chief is busy — a turn running on the chief, a turn in the primary
// itself, a plugin message queued, a retry of them running, a delivery holding
// the claim, another fresh primary being made, the chief not running — and
// nothing is switched; another's claim is left where it was, and the sweep's
// own claim never outlives the check. Once the obstacle is gone the next pass
// rolls it.
func TestTheSweepWaitsForAnIdleChief(t *testing.T) {
	for _, c := range []struct {
		name  string
		block func(f *rollFixture) (unblock func())
		why   string
	}{
		{"a turn on the chief", func(f *rollFixture) func() {
			f.s.turns.enter(rollChiefID)
			return func() { f.s.turns.leave(rollChiefID) }
		}, rolloverTurnRunning},
		{"a turn in the primary", func(f *rollFixture) func() {
			return f.s.sessionTurns.begin(f.ag.primary().SessionKey)
		}, rolloverTurnRunning},
		{"a message queued", func(f *rollFixture) func() {
			f.plug.queued = 1
			return func() { f.plug.queued = 0 }
		}, rolloverDeliveryQueued},
		{"a retry running", func(f *rollFixture) func() {
			f.s.pluginRetrying.Store(int64(rollOwner), true)
			return func() { f.s.pluginRetrying.Delete(int64(rollOwner)) }
		}, rolloverDeliveryQueued},
		{"a delivery holding the claim", func(f *rollFixture) func() {
			f.ag.claim = "host/plugins/abc"
			return func() { f.ag.claim = "" }
		}, rolloverDeliveryInFlight},
		{"another fresh primary", func(f *rollFixture) func() {
			f.s.freshPrimaries.Store(int64(rollChiefID), struct{}{})
			return func() { f.s.freshPrimaries.Delete(int64(rollChiefID)) }
		}, "a fresh primary is already being made"},
		{"the chief not running", func(f *rollFixture) func() {
			f.ag.chief.Status = agents.StatusStopped
			return func() { f.ag.chief.Status = agents.StatusRunning }
		}, rolloverChiefNotRunning},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newRollFixture(t, 150_000)
			f.usage.fill[f.ag.primary().ID] = 400_000
			unblock := c.block(f)
			claimBefore := f.ag.holder()
			n, err := f.s.ChiefPrimaryRolloverPass(context.Background())
			if err != nil || n != 0 || f.ag.freshCalls() != 0 {
				t.Fatalf("busy: rolled %d (switches %d, %v), want none", n, f.ag.freshCalls(), err)
			}
			if h := f.ag.holder(); h != claimBefore {
				t.Errorf("busy: the claim is held by %q, want %q as before", h, claimBefore)
			}
			if k, _ := f.gw.turns(); len(k) != 0 {
				t.Errorf("busy: turns were sent: %v", k)
			}
			if !strings.Contains(f.logs.String(), c.why) {
				t.Errorf("busy: the log does not say why (%q):\n%s", c.why, f.logs.String())
			}
			unblock()
			if n := f.pass(t); n != 1 {
				t.Errorf("idle again: rolled %d, want 1", n)
			}
		})
	}
}

// TestAnOverflowedPrimaryIsRolledAndTheNewOneStarts: a primary whose newest
// turn failed on the context window — no fill recorded at all — is rolled; its
// handover turn fails the same way (stored, and recorded as an overflow by the
// one recorder), and the new primary still starts, told no handover was
// written.
func TestAnOverflowedPrimaryIsRolledAndTheNewOneStarts(t *testing.T) {
	f := newRollFixture(t, 150_000)
	old := f.ag.primary()
	f.usage.overflow[old.ID] = true
	f.gw.fail[old.SessionKey] = &agents.RuntimeError{Status: 502, Type: "turn_failed",
		Message: "API Error: 400 Your input exceeds the context window of this model. Please adjust your input and try again."}
	if n := f.pass(t); n != 1 {
		t.Fatalf("an overflowed primary rolled %d, want 1", n)
	}
	fresh := f.ag.primary()
	eventuallyAPI(t, "the handover's two turns", func() bool { k, _ := f.gw.turns(); return len(k) == 2 })
	keys, texts := f.gw.turns()
	if keys[0] != old.SessionKey || texts[0] != FreshPrimaryRolloverHandoverPrompt {
		t.Errorf("first turn %q in %q, want the rollover's prompt in the old primary", texts[0], keys[0])
	}
	if keys[1] != fresh.SessionKey || texts[1] != FreshPrimaryNoHandover {
		t.Errorf("second turn %q in %q, want FreshPrimaryNoHandover in the new primary", texts[1], keys[1])
	}
	eventuallyAPI(t, "the handover's log line", func() bool { return strings.Contains(f.logs.String(), "handover written: false") })
	if !strings.Contains(f.logs.String(), "its newest turn failed on the model's context window") {
		t.Errorf("the log does not say the overflow triggered it:\n%s", f.logs.String())
	}
	msgs, _ := f.ag.ListRecentChatMessages(context.Background(), old.ID, 0)
	stored := false
	for _, m := range msgs {
		stored = stored || (m.Role == "assistant" && strings.HasPrefix(m.Content, AgentTurnFailedPrefix))
	}
	if !stored {
		t.Errorf("the failed handover turn was not stored in the old primary: %+v", msgs)
	}
	var overflowed, clean int
	for _, tu := range f.usage.recorded() {
		switch {
		case tu.SessionID == old.ID && tu.ContextOverflow:
			overflowed++
		case tu.SessionID == fresh.ID && !tu.ContextOverflow:
			clean++
		}
	}
	if overflowed != 1 || clean != 1 {
		t.Errorf("recorded turns: %d overflowed in the old primary, %d clean in the new; want 1 and 1: %+v", overflowed, clean, f.usage.recorded())
	}
}

// TestADeliveryDuringTheRolloverLandsInTheNewPrimary: a delivery arriving
// while the switch runs does what every delivery does — take the chief's
// delivery claim, then pick the primary under it — and LOSES the claim, so it
// stays queued; its retry once the switch is done takes the claim and picks
// the NEW primary. Control: the same delivery with the rollover's claim
// removed takes the claim mid-switch, and would have picked the old primary.
func TestADeliveryDuringTheRolloverLandsInTheNewPrimary(t *testing.T) {
	deliver := func(f *rollFixture) (won bool, into agents.ChatSession) {
		ctx := context.Background()
		won, _ = f.ag.ClaimKickoffForDelivery(ctx, rollChiefID, "host/plugins/msg-9", time.Minute)
		if !won {
			return false, agents.ChatSession{}
		}
		defer func() { _ = f.ag.ReleaseKickoffClaim(ctx, rollChiefID, "host/plugins/msg-9") }()
		into, _ = f.s.primarySession(ctx, f.ag.chief)
		return true, into
	}

	f := newRollFixture(t, 150_000)
	old := f.ag.primary()
	f.usage.fill[old.ID] = 400_000
	var midWon bool
	var midInto agents.ChatSession
	f.ag.duringSwitch = func() { midWon, midInto = deliver(f) }
	if n := f.pass(t); n != 1 {
		t.Fatalf("rolled %d, want 1", n)
	}
	if midWon {
		t.Fatalf("a delivery took the claim during the switch and picked chat %d", midInto.ID)
	}
	won, into := deliver(f)
	if fresh := f.ag.primary(); !won || into.ID != fresh.ID || into.ID == old.ID {
		t.Fatalf("the retried delivery: won %v, into %d; want the new primary %d (old %d)", won, into.ID, fresh.ID, old.ID)
	}

	// Control: without the rollover's claim the mid-switch delivery gets in,
	// into the chat being archived — what the claim is there to prevent.
	c := newRollFixture(t, 150_000)
	cOld := c.ag.primary()
	c.ag.duringSwitch = func() {
		_ = c.ag.ReleaseKickoffClaim(context.Background(), rollChiefID, chiefRolloverClaimPrefix+"71")
		midWon, midInto = deliver(c)
	}
	c.usage.fill[cOld.ID] = 400_000
	c.pass(t)
	if !midWon || midInto.ID != cOld.ID {
		t.Fatalf("control: without the claim the mid-switch delivery won %v into %d, want it in the old primary %d", midWon, midInto.ID, cOld.ID)
	}
}

// TestTheOwnersFreshPrimaryRunsThroughTheSharedSwitch: the browser route
// (POST fresh-primary) still switches through startFreshPrimary — one switch,
// answered with the new primary — and its old chat's last turn is the OWNER'S
// prompt, never the rollover's; it takes no delivery claim of its own.
func TestTheOwnersFreshPrimaryRunsThroughTheSharedSwitch(t *testing.T) {
	f := newRollFixture(t, 150_000)
	ts := httptest.NewServer(f.s.Handler())
	t.Cleanup(ts.Close)
	old := f.ag.primary()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+ui.ChiefFreshPrimaryPath(rollChiefID), nil)
	req.Header.Set("Cookie", sessionCookieFor(f.s))
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	fresh := f.ag.primary()
	if resp.StatusCode != http.StatusOK || fresh.ID == old.ID || f.ag.freshCalls() != 1 {
		t.Fatalf("POST fresh-primary: %d, primary %d (was %d), %d switches", resp.StatusCode, fresh.ID, old.ID, f.ag.freshCalls())
	}
	if got := resp.Header.Get("HX-Redirect"); got != ui.AgentSessionHref(f.ag.chief.Name, fresh.ID) {
		t.Errorf("answered %q, want the new primary", got)
	}
	eventuallyAPI(t, "the handover's two turns", func() bool { k, _ := f.gw.turns(); return len(k) == 2 })
	keys, texts := f.gw.turns()
	if keys[0] != old.SessionKey || texts[0] != FreshPrimaryHandoverPrompt {
		t.Errorf("first turn %q in %q, want the OWNER's handover prompt in the old primary", texts[0], keys[0])
	}
	eventuallyAPI(t, "the fresh-primary hold to be released", func() bool {
		_, held := f.s.freshPrimaries.Load(int64(rollChiefID))
		return !held
	})
}
