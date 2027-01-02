package api

import (
	"context"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/metrics"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// THE ROLLOVER'S HARD LIMIT (chief_primary_rollover.go, rollPrimaryPastHardLimit),
// in memory, with a REAL plugins.Deliverer over an in-memory queue: past
// 1.5 × the threshold a primary is rolled at the next gap between turns even
// when the chief is not idle — a queued delivery, the owner's recent typing
// and an open page do not hold it back; a running turn still does — and the
// queued delivery then runs in the NEW primary, exactly once.
//
// The fixture threshold, 123458, is no round number and no power of two, so
// its hard limit (185187) is not one either: a fill at the hard limit, one
// under and one over are three distinct values no other constant here equals.
// ---------------------------------------------------------------------------

const (
	hardThreshold = 123_458
	hardLimit     = 185_187 // 1.5 × hardThreshold, literal (not derived here)
	hardPluginID  = 31
	hardMessageID = 7_301
	hardBody      = "ROLL-QUEUED-7f3: the nightly import failed twice"
)

// Secrets is the chief's credentials for the Deliverer (agents.WithSecrets).
func (r *rollAgents) Secrets(context.Context, int64) (agents.Secrets, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return agents.Secrets{HooksToken: r.chief.HooksToken}, nil
}

// rollQueue is the owner's plugin and its message queue, as much of
// plugins.Store as plugins.Deliverer uses: messages move queued → delivering
// → delivered, each write counted.
type rollQueue struct {
	plugins.Store
	mu        sync.Mutex
	plugin    plugins.Plugin
	msgs      map[int64]*plugins.Message
	begun     map[int64]int
	delivered map[int64]int
}

func newRollQueue() *rollQueue {
	return &rollQueue{plugin: plugins.Plugin{ID: hardPluginID, Name: "inbox"}.OwnedBy(rollOwner),
		msgs: map[int64]*plugins.Message{}, begun: map[int64]int{}, delivered: map[int64]int{}}
}

// enqueue stores one queued message of the owner's.
func (q *rollQueue) enqueue(id int64, body string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.msgs[id] = &plugins.Message{ID: id, OwnerID: rollOwner, PluginID: hardPluginID, Sender: "ops@example.test",
		Subject: "import", Body: body, Status: plugins.StatusQueued, CreatedAt: time.Now()}
}

func (q *rollQueue) status(id int64) (plugins.Status, int, int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.msgs[id].Status, q.begun[id], q.delivered[id]
}

func (q *rollQueue) Plugin(context.Context, int64) (plugins.Plugin, error) { return q.plugin, nil }

func (q *rollQueue) Message(_ context.Context, id int64) (plugins.Message, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return *q.msgs[id], nil
}

func (q *rollQueue) QueuedForOwner(_ context.Context, owner int64, limit int) ([]plugins.Message, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []plugins.Message
	for _, m := range q.msgs {
		if m.OwnerID == owner && m.Status == plugins.StatusQueued && len(out) < limit {
			out = append(out, *m)
		}
	}
	return out, nil
}

func (q *rollQueue) SetChiefSession(context.Context, int64, int64, int64) error { return nil }
func (q *rollQueue) Retries(context.Context, int64) (int, error)                { return 0, nil }
func (q *rollQueue) RecordAttempt(context.Context, int64) error                 { return nil }
func (q *rollQueue) RecoverDeliveries(context.Context, int64) (int, error)      { return 0, nil }

func (q *rollQueue) BeginDelivery(_ context.Context, id, agent int64) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	m := q.msgs[id]
	if m.Status != plugins.StatusQueued {
		return false, nil
	}
	m.Status, m.AgentID = plugins.StatusDelivering, &agent
	q.begun[id]++
	return true, nil
}

func (q *rollQueue) AbandonDelivery(_ context.Context, id, _ int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.msgs[id].Status, q.msgs[id].AgentID = plugins.StatusQueued, nil
	return nil
}

func (q *rollQueue) RecordDelivery(_ context.Context, id, _ int64, outcome plugins.Status) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.msgs[id].Status = outcome
	q.delivered[id]++
	return true, nil
}

// rollResolver reaches every chief (plugins.Gateway).
type rollResolver struct{}

func (rollResolver) Resolve(context.Context, agents.Agent) (agentgateway.Target, error) {
	return agentgateway.Target{}, nil
}

// hardFixture is rollFixture with a real Deliverer over q.
type hardFixture struct {
	*rollFixture
	q *rollQueue
}

func newHardFixture(t *testing.T) *hardFixture {
	t.Helper()
	f := &rollFixture{ag: newRollAgents(), usage: newRollUsage(), gw: &rollGateway{fail: map[string]error{}}, logs: &syncLog{}}
	q := newRollQueue()
	f.s = New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(f.logs, "", 0))
	f.s.UseExtensions(Extensions{
		Notes:                      stubNotesStore{},
		Agents:                     f.ag,
		Gateway:                    f.gw,
		PluginGateway:              rollResolver{},
		ChiefUsage:                 f.usage,
		Plugins:                    q,
		ChiefPrimaryRolloverTokens: hardThreshold,
	})
	if f.s.pluginDeliverer == nil {
		t.Fatal("no plugin deliverer was wired")
	}
	// Every primary in these tests has been in use for a while.
	f.ag.setPrimaryCreated(time.Now().Add(-2 * time.Hour))
	t.Cleanup(func() {
		(&hardFixture{rollFixture: f}).settle(t)
		if out := f.logs.String(); strings.Contains(out, "panic") {
			t.Errorf("a goroutine panicked:\n%s", out)
		}
	})
	return &hardFixture{rollFixture: f, q: q}
}

// settle waits for every delivery and handover this fixture started.
func (f *hardFixture) settle(t *testing.T) {
	t.Helper()
	// A retry of the queue can start a rollover, and a handover's end starts a
	// retry, so both are seen ended before the deliveries are waited for.
	eventuallyAPI(t, "the rollover and the queue's retry to end", func() bool {
		held := func() bool { _, h := f.s.freshPrimaries.Load(int64(rollChiefID)); return h }
		if held() {
			return false
		}
		_, retrying := f.s.pluginRetrying.Load(int64(rollOwner))
		return !retrying && !held() // again: that retry may have begun one
	})
	f.s.WaitForPluginDeliveries()
}

// deliveryTurns is every turn that carried the queued message: its session
// key per turn.
func (f *hardFixture) deliveryTurns() []string {
	keys, texts := f.gw.turns()
	var out []string
	for i := range keys {
		if strings.Contains(texts[i], hardBody) {
			out = append(out, keys[i])
		}
	}
	return out
}

// retry starts the owner's queued-message retry (what a plugin's claim does)
// and waits for it.
func (f *hardFixture) retry(t *testing.T) {
	t.Helper()
	f.s.retryQueuedForOwner(f.s.attentionPrincipal(context.Background(), rollOwner), rollOwner)
	f.settle(t)
}

func hardRolled() float64 {
	return testutil.ToFloat64(metrics.ChiefPrimaryRollovers.WithLabelValues("hard_limit"))
}

// TestTheHardLimitBoundaryWithADeliveryQueued is cases (a) and (e): a message
// is queued for the chief (so it is never idle), and the primary's fill is
// set on each side of the hard limit (185187 for the threshold 123458). Over
// the threshold but at or under the hard limit the queued message holds the
// rollover back, exactly as before; strictly over the hard limit the primary
// is rolled. Nothing is delivered by the sweep's own decision not to roll.
func TestTheHardLimitBoundaryWithADeliveryQueued(t *testing.T) {
	for _, c := range []struct {
		name string
		fill int64
		roll bool
	}{
		{"over the threshold, under the hard limit", 160_001, false},
		{"one under the hard limit", hardLimit - 1, false},
		{"at the hard limit", hardLimit, false},
		{"one over the hard limit", hardLimit + 1, true},
		{"far over the hard limit", 918_000, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHardFixture(t)
			f.q.enqueue(hardMessageID, hardBody)
			f.usage.fill[f.ag.primary().ID] = c.fill
			n := f.pass(t)
			f.settle(t)
			if got := n == 1 && f.ag.freshCalls() == 1; got != c.roll {
				t.Fatalf("fill %d: rolled %d (switches %d), want rolled=%v\n%s", c.fill, n, f.ag.freshCalls(), c.roll, f.logs.String())
			}
			if !c.roll {
				if !strings.Contains(f.logs.String(), rolloverDeliveryQueued) {
					t.Errorf("fill %d: the log does not say a delivery is queued:\n%s", c.fill, f.logs.String())
				}
				if st, begun, _ := f.q.status(hardMessageID); st != plugins.StatusQueued || begun != 0 {
					t.Errorf("fill %d: the message is %s (begun %d), want still queued", c.fill, st, begun)
				}
			}
		})
	}
}

// TestPastTheHardLimitTheQueuedDeliveryRunsInTheNewPrimaryOnce is case (b):
// past the hard limit with a message queued, the sweep rolls the primary at
// the gap, then hands the queue on; the message is delivered exactly once, in
// the NEW primary — never in the retired one — and settles delivered once.
// The rollover is logged as past the hard limit and counted as hard_limit.
func TestPastTheHardLimitTheQueuedDeliveryRunsInTheNewPrimaryOnce(t *testing.T) {
	f := newHardFixture(t)
	old := f.ag.primary()
	f.q.enqueue(hardMessageID, hardBody)
	f.usage.fill[old.ID] = 400_000
	before := hardRolled()
	if n := f.pass(t); n != 1 || f.ag.freshCalls() != 1 {
		t.Fatalf("rolled %d (switches %d), want 1\n%s", n, f.ag.freshCalls(), f.logs.String())
	}
	fresh := f.ag.primary()
	eventuallyAPI(t, "the queued message to be delivered", func() bool {
		st, _, _ := f.q.status(hardMessageID)
		return st == plugins.StatusDelivered
	})
	f.settle(t)
	if got := f.deliveryTurns(); len(got) != 1 || got[0] != fresh.SessionKey {
		t.Fatalf("the queued message ran in %v, want once in the new primary %q (old %q)", got, fresh.SessionKey, old.SessionKey)
	}
	if st, begun, delivered := f.q.status(hardMessageID); st != plugins.StatusDelivered || begun != 1 || delivered != 1 {
		t.Errorf("the message is %s, begun %d, recorded %d; want delivered, 1, 1", st, begun, delivered)
	}
	rows := 0
	for _, sid := range []int64{old.ID, fresh.ID} {
		msgs, _ := f.ag.ListRecentChatMessages(context.Background(), sid, 0)
		for _, m := range msgs {
			if m.PluginMessageID == hardMessageID {
				rows++
				if sid != fresh.ID {
					t.Errorf("the delivery's row is in the retired primary %d", sid)
				}
			}
		}
	}
	if rows != 1 {
		t.Errorf("%d rows relay the message, want 1", rows)
	}
	if got := hardRolled() - before; got != 1 {
		t.Errorf("hard_limit counted %v, want 1", got)
	}
	want := "primary 500 is past the hard limit and was rolled over to fresh primary " +
		"501 without waiting for idle (context 400000 tokens; hard limit 185187; threshold 123458)"
	if !strings.Contains(f.logs.String(), want) {
		t.Errorf("the log has no %q:\n%s", want, f.logs.String())
	}
	if h := f.ag.holder(); h != "" {
		t.Errorf("the session claim is still held by %q", h)
	}
}

// TestPastTheHardLimitAMidTurnChiefIsRolledBeforeItsNextQueuedTurn is case
// (c): past the hard limit, a turn is running on the chief at the sweep's
// tick — it is NOT rolled (the turn is never cut off: no switch, no turn
// sent, the claim left free) and the log says a turn is running. Once that
// turn ends, the next queued delivery rolls the primary BEFORE its own turn
// (the Deliverer's BeforeTurn, under its claim) and runs in the new primary.
func TestPastTheHardLimitAMidTurnChiefIsRolledBeforeItsNextQueuedTurn(t *testing.T) {
	for _, c := range []struct {
		name  string
		start func(f *hardFixture) (end func())
	}{
		{"a turn on the chief", func(f *hardFixture) func() {
			f.s.turns.enter(rollChiefID)
			return func() { f.s.turns.leave(rollChiefID) }
		}},
		{"a turn in the primary", func(f *hardFixture) func() {
			_, end := f.s.sessionTurns.beginEdge(f.ag.primary().SessionKey)
			return func() { end() }
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHardFixture(t)
			old := f.ag.primary()
			f.usage.fill[old.ID] = 400_000
			f.q.enqueue(hardMessageID, hardBody)
			end := c.start(f)
			if n := f.pass(t); n != 0 || f.ag.freshCalls() != 0 {
				t.Fatalf("mid-turn: rolled %d (switches %d), want none", n, f.ag.freshCalls())
			}
			if k, _ := f.gw.turns(); len(k) != 0 {
				t.Fatalf("mid-turn: turns were sent: %v", k)
			}
			if !strings.Contains(f.logs.String(), "past the hard limit") || !strings.Contains(f.logs.String(), rolloverTurnRunning) {
				t.Errorf("mid-turn: the log does not say a turn is running past the hard limit:\n%s", f.logs.String())
			}
			if h := f.ag.holder(); h != "" {
				t.Errorf("mid-turn: the claim is held by %q after the sweep", h)
			}
			end()
			f.retry(t)
			fresh := f.ag.primary()
			if fresh.ID == old.ID || f.ag.freshCalls() != 1 {
				t.Fatalf("after the turn: primary %d (was %d), %d switches; want rolled once", fresh.ID, old.ID, f.ag.freshCalls())
			}
			if got := f.deliveryTurns(); len(got) != 1 || got[0] != fresh.SessionKey {
				t.Fatalf("the next queued turn ran in %v, want once in the new primary %q", got, fresh.SessionKey)
			}
			if st, begun, delivered := f.q.status(hardMessageID); st != plugins.StatusDelivered || begun != 1 || delivered != 1 {
				t.Errorf("the message is %s, begun %d, recorded %d; want delivered, 1, 1", st, begun, delivered)
			}
		})
	}
}

// TestUnderTheHardLimitADeliveryNeverRollsThePrimary is the control for the
// Deliverer's BeforeTurn: over the threshold but at the hard limit, a queued
// message is delivered into the CURRENT primary and nothing is switched.
func TestUnderTheHardLimitADeliveryNeverRollsThePrimary(t *testing.T) {
	f := newHardFixture(t)
	old := f.ag.primary()
	f.usage.fill[old.ID] = hardLimit
	f.q.enqueue(hardMessageID, hardBody)
	f.retry(t)
	if f.ag.freshCalls() != 0 {
		t.Fatalf("a delivery at the hard limit switched %d times", f.ag.freshCalls())
	}
	if got := f.deliveryTurns(); len(got) != 1 || got[0] != old.SessionKey {
		t.Fatalf("the message ran in %v, want once in the current primary %q", got, old.SessionKey)
	}
}

// TestPastTheHardLimitTheOwnerAndAnOpenPageDoNotHoldItBack is case (d): the
// owner typed into the primary a minute ago, or the primary is open on a
// page — past the hard limit it is rolled anyway. Control: the same obstacle
// under the hard limit (one token under it) holds it back.
func TestPastTheHardLimitTheOwnerAndAnOpenPageDoNotHoldItBack(t *testing.T) {
	for _, c := range []struct {
		name  string
		block func(f *hardFixture)
		why   string
	}{
		{"the owner typed a minute ago", func(f *hardFixture) {
			_, _ = f.ag.AddChatMessage(context.Background(), agents.ChatMessage{AgentID: rollChiefID, SessionID: f.ag.primary().ID,
				Role: "user", Content: "are you there?", TypedBy: rollOwner, CreatedAt: time.Now().Add(-time.Minute)})
		}, rolloverOwnerRecent},
		{"the chat is open on a page", func(f *hardFixture) {
			f.s.chiefReply.setPresence(presenceChat{agent: rollChiefID, session: f.ag.primary().ID}, "tab-1", 1, true, f.s.now())
		}, rolloverChatOpen},
	} {
		t.Run(c.name+": under the hard limit, held back", func(t *testing.T) {
			f := newHardFixture(t)
			f.usage.fill[f.ag.primary().ID] = hardLimit - 1
			c.block(f)
			if n := f.pass(t); n != 0 || f.ag.freshCalls() != 0 {
				t.Fatalf("rolled %d (switches %d), want none", n, f.ag.freshCalls())
			}
			if !strings.Contains(f.logs.String(), c.why) {
				t.Errorf("the log does not say why (%q):\n%s", c.why, f.logs.String())
			}
		})
		t.Run(c.name+": past the hard limit, rolled", func(t *testing.T) {
			f := newHardFixture(t)
			f.usage.fill[f.ag.primary().ID] = hardLimit + 1
			c.block(f)
			if n := f.pass(t); n != 1 || f.ag.freshCalls() != 1 {
				t.Fatalf("rolled %d (switches %d), want 1\n%s", n, f.ag.freshCalls(), f.logs.String())
			}
		})
	}
}

// TestPastTheHardLimitTheRestStillRefuses: past the hard limit the gate still
// refuses a primary under an hour old, a chief that is not running, another
// fresh primary under way, and a session claim held by someone else (a
// delivered turn under way) — and in each case nothing is switched or sent,
// and a claim the sweep did not take is left as it was. Once the obstacle is
// gone the next pass rolls it.
func TestPastTheHardLimitTheRestStillRefuses(t *testing.T) {
	for _, c := range []struct {
		name  string
		block func(f *hardFixture) (unblock func())
		why   string
	}{
		{"the primary is under an hour old", func(f *hardFixture) func() {
			f.ag.setPrimaryCreated(time.Now().Add(-59 * time.Minute))
			return func() { f.ag.setPrimaryCreated(time.Now().Add(-61 * time.Minute)) }
		}, rolloverTooNew},
		{"the chief not running", func(f *hardFixture) func() {
			f.ag.chief.Status = agents.StatusStopped
			return func() { f.ag.chief.Status = agents.StatusRunning }
		}, rolloverChiefNotRunning},
		{"another fresh primary", func(f *hardFixture) func() {
			f.s.freshPrimaries.Store(int64(rollChiefID), struct{}{})
			return func() { f.s.freshPrimaries.Delete(int64(rollChiefID)) }
		}, "a fresh primary is already being made"},
		{"a delivery holds the claim", func(f *hardFixture) func() {
			_, _ = f.ag.ClaimKickoffForDelivery(context.Background(), rollChiefID, "host/plugins/msg-4", time.Minute)
			return func() { _ = f.ag.ReleaseKickoffClaim(context.Background(), rollChiefID, "host/plugins/msg-4") }
		}, "claim_held"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHardFixture(t)
			f.usage.fill[f.ag.primary().ID] = 400_000
			unblock := c.block(f)
			claimBefore := f.ag.holder()
			// Not f.pass: "another fresh primary" holds the hold it waits on.
			if n, err := f.s.ChiefPrimaryRolloverPass(context.Background()); err != nil || n != 0 || f.ag.freshCalls() != 0 {
				t.Fatalf("rolled %d (switches %d, %v), want none", n, f.ag.freshCalls(), err)
			}
			if h := f.ag.holder(); h != claimBefore {
				t.Errorf("the claim is held by %q, want %q as before", h, claimBefore)
			}
			if k, _ := f.gw.turns(); len(k) != 0 {
				t.Errorf("turns were sent: %v", k)
			}
			if !strings.Contains(f.logs.String(), c.why) {
				t.Errorf("the log does not say why (%q):\n%s", c.why, f.logs.String())
			}
			unblock()
			if n := f.pass(t); n != 1 {
				t.Errorf("unblocked: rolled %d, want 1", n)
			}
		})
	}
}

// TestPastTheHardLimitTheSweepHoldsTheClaimForTheSwitch: past the hard limit
// the sweep's switch runs under the chief's session claim, so a delivery
// reaching for it during the switch LOSES (and is retried into the new
// primary afterwards); the claim is free again once the sweep returns.
// Under the hard limit the sweep holds nothing
// (TestTheSweepSwitchesAsTheOwnersFreshPrimaryDoes).
func TestPastTheHardLimitTheSweepHoldsTheClaimForTheSwitch(t *testing.T) {
	f := newHardFixture(t)
	f.usage.fill[f.ag.primary().ID] = 400_000
	midWon := true
	f.ag.duringSwitch = func() {
		midWon, _ = f.ag.ClaimKickoffForDelivery(context.Background(), rollChiefID, "host/plugins/msg-9", time.Minute)
		if midWon {
			_ = f.ag.ReleaseKickoffClaim(context.Background(), rollChiefID, "host/plugins/msg-9")
		}
	}
	if n := f.pass(t); n != 1 || f.ag.freshCalls() != 1 {
		t.Fatalf("rolled %d with %d switches, want one of each", n, f.ag.freshCalls())
	}
	if midWon {
		t.Error("a delivery took the chief's claim during a hard-limit switch")
	}
	if h := f.ag.holder(); h != "" {
		t.Errorf("the claim is still held by %q after the sweep", h)
	}
}
