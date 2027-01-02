package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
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
	// beforeClaim and afterPrimary, when set, run before each delivery claim
	// is tried, and after each read of the primary (the caller then goes on
	// with the chat it read). Set before the test's goroutines start.
	beforeClaim, afterPrimary func()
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
	s := r.primary()
	if hook := r.afterPrimary; hook != nil {
		hook()
	}
	return s, nil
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

// FreshPrimary is the store's switch: the old default archived, a new one
// made — refused (agents.ErrPrimaryMoved) when expectOld names another chat
// than the default, as the store's compare under the row's lock does.
func (r *rollAgents) FreshPrimary(_ context.Context, agentID, expectOld int64, name, runtime, _ string) (agents.ChatSession, agents.ChatSession, error) {
	if hook := r.duringSwitch; hook != nil {
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.switchLocked(agentID, expectOld, name, runtime)
}

func (r *rollAgents) switchLocked(agentID, expectOld int64, name, runtime string) (agents.ChatSession, agents.ChatSession, error) {
	now := time.Now()
	idx := -1
	for i := range r.sessions {
		if r.sessions[i].IsDefault {
			idx = i
		}
	}
	if idx < 0 {
		return agents.ChatSession{}, agents.ChatSession{}, agents.ErrFreshPrimaryBusy
	}
	if expectOld > 0 && r.sessions[idx].ID != expectOld {
		return agents.ChatSession{}, agents.ChatSession{}, agents.ErrPrimaryMoved
	}
	r.fresh++
	r.sessions[idx].IsDefault, r.sessions[idx].ArchivedAt = false, &now
	old := r.sessions[idx]
	fresh := agents.ChatSession{ID: int64(500 + len(r.sessions)), AgentID: agentID, IsDefault: true, Runtime: runtime,
		SessionKey: fmt.Sprintf("%s-fresh-%d", name, len(r.sessions)), CreatedAt: now}
	r.sessions = append(r.sessions, fresh)
	return old, fresh, nil
}

// switchElsewhere is another process replacing the primary (another
// replica's sweep, a tap on another server): the store's switch, from outside.
func (r *rollAgents) switchElsewhere() {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, _, _ = r.switchLocked(rollChiefID, 0, "elsewhere", "")
}

// setPrimaryCreated sets when the current primary was created.
func (r *rollAgents) setPrimaryCreated(at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.sessions {
		if r.sessions[i].IsDefault {
			r.sessions[i].CreatedAt = at
		}
	}
}

// LastTypedAt is agents.TypedTurnReader over the stored rows.
func (r *rollAgents) LastTypedAt(_ context.Context, sessionID int64) (time.Time, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var at time.Time
	found := false
	for _, m := range r.msgs {
		if m.SessionID == sessionID && m.Role == "user" && m.TypedBy > 0 && (!found || m.CreatedAt.After(at)) {
			at, found = m.CreatedAt, true
		}
	}
	return at, found, nil
}

// typedAgo restamps every typed line as written ago.
func (r *rollAgents) typedAgo(ago time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.msgs {
		if r.msgs[i].TypedBy > 0 {
			r.msgs[i].CreatedAt = time.Now().Add(-ago)
		}
	}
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
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now()
	}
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
	if hook := r.beforeClaim; hook != nil {
		hook()
	}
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
// every recorded turn is kept.
type rollUsage struct {
	mu    sync.Mutex
	fill  map[int64]int64 // session -> latest context_tokens (absent: none recorded)
	turns []chiefusage.Turn
	// every, when > 0, is the fill of every session the map does not name.
	every int64
	// onRead, when set, runs at each LatestContext (after the sweep picked the
	// primary it measures).
	onRead func()
}

func newRollUsage() *rollUsage {
	return &rollUsage{fill: map[int64]int64{}}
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
	if u.onRead != nil {
		u.mu.Unlock()
		u.onRead()
		u.mu.Lock()
	}
	n, ok := u.fill[id]
	if !ok && u.every > 0 {
		n, ok = u.every, true
	}
	return chiefusage.SessionContext{Tokens: n}, ok, nil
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
	// onTurn, when set, runs at the start of each turn with its session key
	// (outside mu): what a runtime's requests do meanwhile, e.g. reach the
	// spend door.
	onTurn func(key string)
}

func (g *rollGateway) Chat(context.Context, agents.Agent, string, string, func(string)) (string, error) {
	return "", errors.New("rollGateway: the tool-less path is not expected here")
}

func (g *rollGateway) ChatWithTools(_ context.Context, _ agents.Agent, key, _, text string, _ []agents.ToolDef, _ agents.ToolDispatch, emit agents.StreamEmit) (string, error) {
	if g.onTurn != nil {
		g.onTurn(key)
	}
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
// threshold and at it, none recorded, and the off switch over a fill that
// would otherwise roll.
func TestRolloverDue(t *testing.T) {
	for _, c := range []struct {
		name              string
		threshold, tokens int64
		found, want       bool
	}{
		{"above", 150_000, 918_000, true, true},
		{"just above", 150_000, 150_001, true, true},
		{"at the threshold", 150_000, 150_000, true, false},
		{"below", 150_000, 40_000, true, false},
		{"none recorded", 150_000, 918_000, false, false},
		{"off", 0, 918_000, true, false},
		{"negative is off", -5, 918_000, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := rolloverDue(c.threshold, c.tokens, c.found); got != c.want {
				t.Errorf("rolloverDue(%d, %d, %v) = %v, want %v", c.threshold, c.tokens, c.found, got, c.want)
			}
		})
	}
}

// TestRolloverHardLimit pins the hard limit (1.5 × the threshold, derived) at
// two thresholds that are no powers of two, and the hard-limit rule strictly
// above it: one token under, at, one over, none recorded, and off.
func TestRolloverHardLimit(t *testing.T) {
	for _, c := range []struct{ threshold, want int64 }{
		{123_458, 185_187},
		{50_002, 75_003},
		{150_000, 225_000},
	} {
		if got := rolloverHardLimit(c.threshold); got != c.want {
			t.Errorf("rolloverHardLimit(%d) = %d, want %d", c.threshold, got, c.want)
		}
	}
	for _, c := range []struct {
		name              string
		threshold, tokens int64
		found, want       bool
	}{
		{"one under", 123_458, 185_186, true, false},
		{"at", 123_458, 185_187, true, false},
		{"one over", 123_458, 185_188, true, true},
		{"one over, the lowest threshold", 50_002, 75_004, true, true},
		{"at, the lowest threshold", 50_002, 75_003, true, false},
		{"none recorded", 123_458, 918_000, false, false},
		{"off", 0, 918_000, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := rolloverPastHardLimit(c.threshold, c.tokens, c.found); got != c.want {
				t.Errorf("rolloverPastHardLimit(%d, %d, %v) = %v, want %v", c.threshold, c.tokens, c.found, got, c.want)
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
// the fenced handover, the delivery claim never taken, the rollover logged with
// the chief, both chats, the size and whether the handover was written.
func TestTheSweepRollsAPrimaryOverItsThreshold(t *testing.T) {
	f := newRollFixture(t, 150_000)
	old := f.ag.primary()
	// Over the threshold, under the hard limit (225000): the idle path.
	f.usage.fill[old.ID] = 201_234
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
		t.Errorf("the delivery claim is held by %q after the switch; the rollover takes none", h)
	}
	eventuallyAPI(t, "the handover's log line", func() bool { return strings.Contains(f.logs.String(), "handover written: true") })
	logs := f.logs.String()
	for _, want := range []string{
		fmt.Sprintf("brisk-heron (chief %d): primary %d rolled over to fresh primary %d (context 201234 tokens; threshold 150000)", rollChiefID, old.ID, fresh.ID),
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
// over any threshold is not rolled, and the loop returns at
// once. Control: the same primary with a threshold is rolled.
func TestAZeroThresholdTurnsTheRolloverOff(t *testing.T) {
	f := newRollFixture(t, 0)
	id := f.ag.primary().ID
	f.usage.fill[id] = 918_000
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
// another fresh primary being made, the chief not running — and nothing is
// switched, and the delivery claim is left as it was. Once the obstacle is
// gone the next pass
// rolls it. The fill is over the threshold and UNDER the hard limit: past it,
// TestTheHardLimitBoundaryWithADeliveryQueued is the rule.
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
			_, end := f.s.sessionTurns.beginEdge(f.ag.primary().SessionKey)
			return func() { end() }
		}, rolloverTurnRunning},
		{"a message queued", func(f *rollFixture) func() {
			f.plug.queued = 1
			return func() { f.plug.queued = 0 }
		}, rolloverDeliveryQueued},
		{"a retry running", func(f *rollFixture) func() {
			f.s.pluginRetrying.Store(int64(rollOwner), true)
			return func() { f.s.pluginRetrying.Delete(int64(rollOwner)) }
		}, rolloverDeliveryQueued},
		{"another fresh primary", func(f *rollFixture) func() {
			f.s.freshPrimaries.Store(int64(rollChiefID), struct{}{})
			return func() { f.s.freshPrimaries.Delete(int64(rollChiefID)) }
		}, "a fresh primary is already being made"},
		{"the owner typed into it recently", func(f *rollFixture) func() {
			_, _ = f.ag.AddChatMessage(context.Background(), agents.ChatMessage{AgentID: rollChiefID, SessionID: f.ag.primary().ID,
				Role: "user", Content: "are you there?", TypedBy: rollOwner, CreatedAt: time.Now().Add(-14 * time.Minute)})
			return func() { f.ag.typedAgo(16 * time.Minute) }
		}, rolloverOwnerRecent},
		{"its chat is open on a page", func(f *rollFixture) func() {
			f.s.chiefReply.setPresence(presenceChat{agent: rollChiefID, session: f.ag.primary().ID}, "tab-1", 1, true, f.s.now())
			return func() {
				f.s.chiefReply.setPresence(presenceChat{agent: rollChiefID, session: f.ag.primary().ID}, "tab-1", 2, false, f.s.now())
			}
		}, rolloverChatOpen},
		{"the primary is under an hour old", func(f *rollFixture) func() {
			f.ag.setPrimaryCreated(time.Now().Add(-59 * time.Minute))
			return func() { f.ag.setPrimaryCreated(time.Now().Add(-61 * time.Minute)) }
		}, rolloverTooNew},
		{"the chief not running", func(f *rollFixture) func() {
			f.ag.chief.Status = agents.StatusStopped
			return func() { f.ag.chief.Status = agents.StatusRunning }
		}, rolloverChiefNotRunning},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newRollFixture(t, 150_000)
			f.usage.fill[f.ag.primary().ID] = 201_234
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

// TestABrokenPrimaryOverItsFillIsRolledAndTheNewOneStarts is the incident's
// shape: a primary whose last RECORDED fill is far over the threshold and
// whose every turn since fails with the provider's context-window error. It is
// rolled by the fill rule; its handover turn fails the same way and is stored
// in the old chat, and the new primary still starts, told no handover was
// written.
func TestABrokenPrimaryOverItsFillIsRolledAndTheNewOneStarts(t *testing.T) {
	f := newRollFixture(t, 150_000)
	old := f.ag.primary()
	f.usage.fill[old.ID] = 918_000
	f.gw.fail[old.SessionKey] = &agents.RuntimeError{Status: 502, Type: "turn_failed",
		Message: "API Error: 400 Your input exceeds the context window of this model. Please adjust your input and try again."}
	if n := f.pass(t); n != 1 {
		t.Fatalf("a broken primary over its fill rolled %d, want 1", n)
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
	msgs, _ := f.ag.ListRecentChatMessages(context.Background(), old.ID, 0)
	stored := false
	for _, m := range msgs {
		stored = stored || (m.Role == "assistant" && strings.HasPrefix(m.Content, AgentTurnFailedPrefix))
	}
	if !stored {
		t.Errorf("the failed handover turn was not stored in the old primary: %+v", msgs)
	}
}

// TestTheSweepSwitchesAsTheOwnersFreshPrimaryDoes: the rollover's switch is
// the store's ONE FreshPrimary call, made with nothing of the sweep's held —
// a delivery reaching for the chief's claim while it runs gets it, exactly as
// during the owner's Fresh primary — so the store's one-transaction rule is
// the whole guarantee on both paths (over Postgres:
// TestTheRolloverIsAtomicForAConcurrentDelivery). Under the hard limit only:
// past it the sweep holds the claim on purpose
// (TestPastTheHardLimitTheSweepHoldsTheClaimForTheSwitch).
func TestTheSweepSwitchesAsTheOwnersFreshPrimaryDoes(t *testing.T) {
	f := newRollFixture(t, 150_000)
	f.usage.fill[f.ag.primary().ID] = 201_234
	var midWon bool
	f.ag.duringSwitch = func() {
		midWon, _ = f.ag.ClaimKickoffForDelivery(context.Background(), rollChiefID, "host/plugins/msg-9", time.Minute)
		_ = f.ag.ReleaseKickoffClaim(context.Background(), rollChiefID, "host/plugins/msg-9")
	}
	if n := f.pass(t); n != 1 || f.ag.freshCalls() != 1 {
		t.Fatalf("rolled %d with %d switches, want one of each", n, f.ag.freshCalls())
	}
	if !midWon {
		t.Error("a delivery could not take the chief's claim during the rollover's switch: the sweep held something the owner's Fresh primary does not")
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

// TestNoConfigurationRollsAChiefInALoop: at the lowest threshold the server
// accepts, with EVERY chat — the fresh primary included — reading a fill far
// over it, the sweep rolls once and then leaves the new primary alone: it is
// under ChiefRolloverMinAge old.
func TestNoConfigurationRollsAChiefInALoop(t *testing.T) {
	f := newRollFixture(t, 50_000)
	f.usage.every = 900_000
	if n := f.pass(t); n != 1 {
		t.Fatalf("first pass rolled %d, want 1", n)
	}
	for i := 0; i < 3; i++ {
		if n := f.pass(t); n != 0 {
			t.Fatalf("pass %d rolled the fresh primary again (%d)", i+2, n)
		}
	}
	if f.ag.freshCalls() != 1 {
		t.Errorf("%d switches, want 1", f.ag.freshCalls())
	}
	if !strings.Contains(f.logs.String(), rolloverTooNew) {
		t.Errorf("the log does not say why the fresh primary was left:\n%s", f.logs.String())
	}
}

// TestTheSweepNeverReplacesAPrimaryAnotherProcessReplaced: the sweep measured
// primary P over its threshold, and right after its measurement — before the
// shared switch reads the primary again — another process (a second
// replica's sweep, a tap served elsewhere) replaced P with Q. The sweep's
// switch names P, so the store refuses it (agents.ErrPrimaryMoved): Q — new,
// nothing measured — is not replaced too. A second case moves it later, inside
// the switch.
func TestTheSweepNeverReplacesAPrimaryAnotherProcessReplaced(t *testing.T) {
	t.Run("after the measurement", func(t *testing.T) {
		f := newRollFixture(t, 150_000)
		f.usage.fill[f.ag.primary().ID] = 900_000
		var once sync.Once
		f.usage.onRead = func() { once.Do(f.ag.switchElsewhere) }
		if n := f.pass(t); n != 0 || f.ag.freshCalls() != 1 {
			t.Fatalf("rolled %d with %d switches; want 0 and only the other process's 1", n, f.ag.freshCalls())
		}
	})
	f := newRollFixture(t, 150_000)
	f.usage.fill[f.ag.primary().ID] = 900_000
	var once sync.Once
	f.ag.duringSwitch = func() { once.Do(f.ag.switchElsewhere) }
	if n := f.pass(t); n != 0 {
		t.Fatalf("the sweep rolled %d after another process replaced the primary, want 0", n)
	}
	if f.ag.freshCalls() != 1 {
		t.Errorf("%d switches, want only the other process's 1", f.ag.freshCalls())
	}
	if k, _ := f.gw.turns(); len(k) != 0 {
		t.Errorf("the sweep ran a handover: %v", k)
	}
}

// postAs is an owner's form POST to path, answered as an XHR.
func (f *rollFixture) postAs(t *testing.T, path string, form url.Values) int {
	t.Helper()
	ts := httptest.NewServer(f.s.Handler())
	defer ts.Close()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", sessionCookieFor(f.s))
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// TestTheButtonReplacesOnlyThePrimaryItWasDrawnFor: Fresh primary names the
// primary it was drawn for (ui.ChiefFreshPrimaryPathFor); a page still showing
// a primary that has since been replaced gets 409 and nothing changes; the
// current one's is served.
func TestTheButtonReplacesOnlyThePrimaryItWasDrawnFor(t *testing.T) {
	f := newRollFixture(t, 150_000)
	stale := f.ag.primary()
	f.ag.switchElsewhere()
	current := f.ag.primary()
	if code := f.postAs(t, ui.ChiefFreshPrimaryPathFor(rollChiefID, stale.ID), nil); code != http.StatusConflict {
		t.Fatalf("Fresh primary drawn for a replaced primary: %d, want 409", code)
	}
	if f.ag.primary().ID != current.ID || f.ag.freshCalls() != 1 {
		t.Fatalf("the stale tap switched: primary %d (was %d), %d switches", f.ag.primary().ID, current.ID, f.ag.freshCalls())
	}
	if code := f.postAs(t, ui.ChiefFreshPrimaryPathFor(rollChiefID, current.ID), nil); code != http.StatusOK || f.ag.primary().ID == current.ID {
		t.Fatalf("Fresh primary drawn for the current primary: %d, primary %d", code, f.ag.primary().ID)
	}
	eventuallyAPI(t, "the fresh-primary hold to be released", func() bool {
		_, held := f.s.freshPrimaries.Load(int64(rollChiefID))
		return !held
	})
}

// TestALineTypedIntoARolledPrimaryIsRefused: after the rollover the owner's
// page still shows the old primary; a line sent from it naming that chat is
// refused with ErrPrimaryReplaced — never sent to the runtime in the archived
// conversation, and never answered "sent": 409, so the page keeps the text.
// Control: the rollover's own last turn in that chat (muster's, untyped) ran.
// Both paths: idle (201234, under the hard limit) and past the hard limit
// (900000), where the page may well be open — the gate no longer waits for it.
func TestALineTypedIntoARolledPrimaryIsRefused(t *testing.T) {
	for _, fill := range []int64{201_234, 900_000} {
		t.Run(strconv.FormatInt(fill, 10), func(t *testing.T) { lineTypedIntoARolledPrimary(t, fill) })
	}
}

func lineTypedIntoARolledPrimary(t *testing.T, fill int64) {
	f := newRollFixture(t, 150_000)
	old := f.ag.primary()
	f.usage.fill[old.ID] = fill
	if fill > 225_000 {
		// Past the hard limit the page showing the primary does not hold it back.
		f.s.chiefReply.setPresence(presenceChat{agent: rollChiefID, session: old.ID}, "tab-1", 1, true, f.s.now())
	}
	if n := f.pass(t); n != 1 {
		t.Fatalf("rolled %d, want 1", n)
	}
	eventuallyAPI(t, "the handover's two turns", func() bool { k, _ := f.gw.turns(); return len(k) == 2 })
	if code := f.postAs(t, ui.AgentSendPath(f.ag.chief.Name), url.Values{"text": {"still there?"}, "session": {strconv.FormatInt(old.ID, 10)}}); code != http.StatusConflict {
		t.Fatalf("the send answered %d, want 409 (the page then keeps the text)", code)
	}
	keys, texts := f.gw.turns()
	for i := range keys {
		if strings.Contains(texts[i], "still there?") {
			t.Fatalf("the typed line ran as a turn in %q", keys[i])
		}
	}
	if keys[0] != old.SessionKey {
		t.Fatalf("control: the rollover's own last turn did not run in the old chat (%v)", keys)
	}
	msgs, _ := f.ag.ListRecentChatMessages(context.Background(), old.ID, 0)
	for _, m := range msgs {
		if m.Role == "user" && m.Content == "still there?" {
			t.Errorf("the refused line was stored in the archived chat")
		}
	}
}

// TestAChiefOnAHostIsNeverRolled: a chief whose row runs on a host (no
// gateway turn, nothing provisioned) is not rolled however full, and nothing
// is switched or sent. Control: the same chief provisioned is rolled.
func TestAChiefOnAHostIsNeverRolled(t *testing.T) {
	f := newRollFixture(t, 150_000)
	f.usage.fill[f.ag.primary().ID] = 900_000
	f.ag.chief.RunsOnHost = "host-a"
	if n := f.pass(t); n != 0 || f.ag.freshCalls() != 0 {
		t.Fatalf("a host chief rolled %d (switches %d), want none", n, f.ag.freshCalls())
	}
	f.ag.chief.RunsOnHost = ""
	if n := f.pass(t); n != 1 {
		t.Fatalf("control: the provisioned chief rolled %d, want 1", n)
	}
}
