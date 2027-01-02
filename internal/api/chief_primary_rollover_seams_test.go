package api

import (
	"context"
	"errors"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// NOTHING IS LOST OR GIVEN TWICE ACROSS A SWITCH PAST THE HARD LIMIT: the
// seams between the rollover and everything else that puts a turn to the
// chief. A plugin message is chief_primary_rollover_hard_test.go's; here are
// the turns whose chat is picked BEFORE the chief is held (afterFreshPrimary),
// the lines a person types, and a queued message the handover keeps out. The
// owner's answer, over Postgres: chief_primary_rollover_seams_pg_test.go.
// ---------------------------------------------------------------------------

// switchOnce makes the chief's next claim (or, with onPrimary, its next read
// of the primary) come AFTER a whole rollover: the caller has picked the old
// primary, and the sweep runs, switches and hands over before it goes on.
func (f *hardFixture) switchOnce(t *testing.T, onPrimary bool) {
	t.Helper()
	f.usage.fill[f.ag.primary().ID] = 400_000
	var ran atomic.Bool // not a sync.Once: the sweep itself claims and reads
	hook := func() {
		if !ran.CompareAndSwap(false, true) {
			return
		}
		if n := f.pass(t); n != 1 {
			t.Errorf("the rollover in between rolled %d, want 1\n%s", n, f.logs.String())
		}
	}
	if onPrimary {
		f.ag.afterPrimary = hook
	} else {
		f.ag.beforeClaim = hook
	}
}

// turnsCarrying is the session key of every turn whose text holds body.
func (f *hardFixture) turnsCarrying(body string) []string {
	keys, texts := f.gw.turns()
	var out []string
	for i := range keys {
		if strings.Contains(texts[i], body) {
			out = append(out, keys[i])
		}
	}
	return out
}

// rowsCarrying is how many stored user rows of chat id hold body.
func (f *hardFixture) rowsCarrying(id int64, body string) int {
	msgs, _ := f.ag.ListRecentChatMessages(context.Background(), id, 0)
	n := 0
	for _, m := range msgs {
		if m.Role == "user" && strings.Contains(m.Content, body) {
			n++
		}
	}
	return n
}

// onceIn fails unless body ran as exactly one turn, in chat want, with its one
// row there and none in the other chat.
func (f *hardFixture) onceIn(t *testing.T, body string, want, other agents.ChatSession) {
	t.Helper()
	eventuallyAPI(t, "the turn to run", func() bool { return len(f.turnsCarrying(body)) > 0 && !f.s.turns.busy(rollChiefID) })
	if got := f.turnsCarrying(body); len(got) != 1 || got[0] != want.SessionKey {
		t.Errorf("it ran in %v, want once in %q", got, want.SessionKey)
	}
	if in, out := f.rowsCarrying(want.ID, body), f.rowsCarrying(other.ID, body); in != 1 || out != 0 {
		t.Errorf("%d rows in the chat it ran in and %d in the other; want 1 and 0", in, out)
	}
}

// TestATurnPickedBeforeTheSwitchRunsOnceInTheNewPrimary: a turn of muster's
// that picked the primary, and wins the chief's claim only after a whole
// rollover, runs once in the NEW primary and leaves nothing in the archived
// one — a session's question or an officer's hand-off (startChiefTurnOnce),
// and a route's answer or hand-back (startRouteTurn).
func TestATurnPickedBeforeTheSwitchRunsOnceInTheNewPrimary(t *testing.T) {
	const body = "SEAM-4c1: may I drop the staging table?"
	for _, c := range []struct {
		name  string
		start func(f *hardFixture, sess agents.ChatSession) (started bool, marks *int)
	}{
		{"a question or a hand-off", func(f *hardFixture, sess agents.ChatSession) (bool, *int) {
			marks := 0
			return f.s.startChiefTurnOnce(context.Background(), f.ag.chief, sess, chiefTurnOnce{by: "seam-test/1", what: "seam test", owner: rollOwner,
				mark:   func(context.Context) (bool, error) { marks++; return marks == 1, nil },
				unmark: func(context.Context) error { marks--; return nil }}, body), &marks
		}},
		{"a route's answer", func(f *hardFixture, sess agents.ChatSession) (bool, *int) {
			done := 0
			return f.s.startRouteTurn(f.s.attentionPrincipal(context.Background(), rollOwner), f.ag.chief, sess, "rt_seam", body,
				nil, func(context.Context) { done++ }, nil), &done
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHardFixture(t)
			old := f.ag.primary()
			f.switchOnce(t, false)
			started, taken := c.start(f, old)
			f.s.WaitForAttentionDeliveries()
			fresh := f.ag.primary()
			if !started || fresh.ID == old.ID {
				t.Fatalf("started=%v, primary %d (was %d)\n%s", started, fresh.ID, old.ID, f.logs.String())
			}
			f.onceIn(t, body, fresh, old)
			if *taken != 1 {
				t.Errorf("it was taken %d times, want once", *taken)
			}
			if h := f.ag.holder(); h != "" {
				t.Errorf("the claim is still held by %q", h)
			}
		})
	}
}

// TestAMessageToTheChiefFollowsTheSwitch: a message sent to the chief, not to
// one chat (a paired phone's), that read the primary just before a rollover
// replaced it goes to the new primary.
func TestAMessageToTheChiefFollowsTheSwitch(t *testing.T) {
	const body = "SEAM-9d2: pause the nightly import"
	f := newHardFixture(t)
	old := f.ag.primary()
	r := httptest.NewRequest("POST", "/", nil)
	r = r.WithContext(f.s.attentionPrincipal(context.Background(), rollOwner))
	// The fill is read by the sweep itself, so only the door's own read of the
	// primary is followed by the switch.
	f.switchOnce(t, true)
	sent, status, code, msg := f.s.sendChiefMessage(r, body)
	if sent != chiefMessageSent {
		t.Fatalf("the message was not accepted: %q %d %s %s", sent, status, code, msg)
	}
	fresh := f.ag.primary()
	if fresh.ID == old.ID {
		t.Fatal("control: the primary was not replaced in between")
	}
	f.onceIn(t, body, fresh, old)
}

// TestALineAdmittedToItsChatIsAnsweredThere: a line whose door checked the
// chat under the turn gate and answered "sent" runs even when the switch
// commits before its turn starts; the same line not admitted is refused before
// anything is stored or sent (the control: the refusal is real).
func TestALineAdmittedToItsChatIsAnsweredThere(t *testing.T) {
	const body = "SEAM-2e7: is the release out?"
	for _, admitted := range []bool{true, false} {
		f := newHardFixture(t)
		old := f.ag.primary()
		f.usage.fill[old.ID] = 400_000
		if n := f.pass(t); n != 1 {
			t.Fatalf("rolled %d, want 1", n)
		}
		ctx := f.s.attentionPrincipal(context.Background(), rollOwner)
		if admitted {
			ctx = withChatAdmitted(ctx)
		}
		f.s.turns.enter(rollChiefID)
		f.s.startAgentTurn(ctx, f.ag.chief, old, body, rollOwner, nil)
		eventuallyAPI(t, "the turn to end", func() bool { return !f.s.turns.busy(rollChiefID) })
		want := 0
		if admitted {
			want = 1
		}
		if got := len(f.turnsCarrying(body)); got != want {
			t.Errorf("admitted=%v: %d turns, want %d", admitted, got, want)
		}
		if got := f.rowsCarrying(old.ID, body); got != want {
			t.Errorf("admitted=%v: %d rows, want %d", admitted, got, want)
		}
	}
}

// TestTheSocketGivesARefusedLineBack: a line refused because its chat was
// replaced comes back to the page as never sent, with its text.
func TestTheSocketGivesARefusedLineBack(t *testing.T) {
	got := wsTurnError(ErrPrimaryReplaced, "are you there?")
	want := map[string]any{"type": "error", "content": ErrPrimaryReplaced.Error(), "unsent": true, "text": "are you there?"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the socket answers %v, want %v", got, want)
	}
}

// busyWhileHandingOver is a runtime that takes one turn at a time: while the
// old primary writes its handover, every other turn is refused as busy. The
// handover ends only once the queued message has met that refusal, and the
// message is offered only once the handover has begun, so the order is fixed.
type busyWhileHandingOver struct {
	*rollGateway
	old              string
	writing, refused chan struct{}
	one              sync.Once
}

func (g *busyWhileHandingOver) ChatWithTools(ctx context.Context, a agents.Agent, key, sys, text string, tools []agents.ToolDef, d agents.ToolDispatch, emit agents.StreamEmit) (string, error) {
	if key == g.old {
		close(g.writing)
		<-g.refused
	} else if strings.Contains(text, hardBody) {
		<-g.writing
		busy := false
		g.one.Do(func() { busy = true; close(g.refused) })
		if busy {
			return "", &agentgateway.NotSent{Reason: agentgateway.UnsentBusy, Why: "a turn is in flight"}
		}
	}
	return g.rollGateway.ChatWithTools(ctx, a, key, sys, text, tools, d, emit)
}

// TestAMessageTheHandoverKeptOutIsDeliveredWhenItEnds: the rollover's own
// handover holds the chief's runtime, so the queued message that follows the
// switch is refused as busy (nothing sent, still queued). It is delivered,
// once, in the new primary when the handover ends — with nothing else arriving
// to start a retry. Both ways in: the sweep, and a delivery's own BeforeTurn.
func TestAMessageTheHandoverKeptOutIsDeliveredWhenItEnds(t *testing.T) {
	for _, c := range []struct {
		name string
		roll func(f *hardFixture, t *testing.T)
	}{
		{"the sweep", func(f *hardFixture, t *testing.T) { f.pass(t) }},
		{"a delivery", func(f *hardFixture, t *testing.T) { f.retry(t) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newHardFixture(t)
			old := f.ag.primary()
			f.s.ext.Gateway = &busyWhileHandingOver{rollGateway: f.gw, old: old.SessionKey, writing: make(chan struct{}), refused: make(chan struct{})}
			f.usage.fill[old.ID] = 400_000
			f.q.enqueue(hardMessageID, hardBody)
			c.roll(f, t)
			eventuallyAPI(t, "the message to be delivered once the handover ended", func() bool {
				st, _, _ := f.q.status(hardMessageID)
				return st == plugins.StatusDelivered
			})
			f.settle(t)
			fresh := f.ag.primary()
			if got := f.deliveryTurns(); len(got) != 1 || got[0] != fresh.SessionKey || fresh.ID == old.ID {
				t.Errorf("the message ran in %v, want once in the new primary %q (old %q)", got, fresh.SessionKey, old.SessionKey)
			}
			if _, begun, delivered := f.q.status(hardMessageID); begun != 2 || delivered != 1 {
				t.Errorf("begun %d, recorded %d; want 2 (one refused as busy) and 1", begun, delivered)
			}
		})
	}
}

// TestAnUnreadableNewPrimarySendsNothing: when the chat that took the picked
// one's place cannot be read, afterFreshPrimary says so rather than answer the
// archived chat.
func TestAnUnreadableNewPrimarySendsNothing(t *testing.T) {
	f := newHardFixture(t)
	old := f.ag.primary()
	f.ag.switchElsewhere() // archives it
	f.s.replacedPrimaries.Store(old.ID, int64(9_999))
	if got, err := f.s.afterFreshPrimary(context.Background(), old); err == nil {
		t.Errorf("afterFreshPrimary answered chat %d, want an error", got.ID)
	}
	if f.s.startChiefTurnOnce(context.Background(), f.ag.chief, old, chiefTurnOnce{by: "seam-test/2", what: "seam test", owner: rollOwner,
		mark: func(context.Context) (bool, error) { return false, errors.New("the turn must not be taken") }}, "x") {
		t.Error("a turn started with no readable chat")
	}
	if h := f.ag.holder(); h != "" || f.s.turns.busy(rollChiefID) {
		t.Errorf("the claim is held by %q, a turn is counted: %v", h, f.s.turns.busy(rollChiefID))
	}
}

// TestAChatItsOwnerBroughtBackIsUsedAgain: an old primary its owner unarchived
// (or made the primary again) after a rollover takes turns as any chat does:
// no delivery bound for it is moved away, and no line typed into it is refused.
// Control: while it is archived, both are.
func TestAChatItsOwnerBroughtBackIsUsedAgain(t *testing.T) {
	f := newHardFixture(t)
	old := f.ag.primary()
	f.usage.fill[old.ID] = 400_000
	if n := f.pass(t); n != 1 {
		t.Fatalf("rolled %d, want 1", n)
	}
	ctx := context.Background()
	if got, err := f.s.afterFreshPrimary(ctx, old); err != nil || got.ID != f.ag.primary().ID {
		t.Fatalf("control: archived, a turn bound for it goes to %d (%v), want the new primary", got.ID, err)
	}
	if err := f.s.refuseReplacedPrimary(ctx, old, rollOwner); !errors.Is(err, ErrPrimaryReplaced) {
		t.Fatalf("control: archived, a line typed into it: %v, want refused", err)
	}
	f.ag.mu.Lock()
	for i := range f.ag.sessions {
		if f.ag.sessions[i].ID == old.ID {
			f.ag.sessions[i].ArchivedAt = nil
		}
	}
	f.ag.mu.Unlock()
	if got, err := f.s.afterFreshPrimary(ctx, old); err != nil || got.ID != old.ID {
		t.Errorf("brought back, a turn bound for it goes to %d (%v), want %d", got.ID, err, old.ID)
	}
	if err := f.s.refuseReplacedPrimary(ctx, old, rollOwner); err != nil {
		t.Errorf("brought back, a line typed into it is refused: %v", err)
	}
}

// TestEveryClaimedTurnAsksAgainAfterASwitch is the ledger of both sides of the
// seam: every place that takes the chief's claim for a turn, and every place
// that asks where the picked chat went. A new claimed turn in a stored chat
// must ask too, or a fresh primary can strand it in the archived one.
func TestEveryClaimedTurnAsksAgainAfterASwitch(t *testing.T) {
	want := []string{
		"internal/api/attention_delivery.go (*Server).deliverAnswer → ClaimKickoffForDelivery",
		"internal/api/attention_delivery.go (*Server).deliverAnswer → afterFreshPrimary",
		"internal/api/chief_ask_tool.go (*Server).startChiefTurnOnce → ClaimKickoffForDelivery",
		"internal/api/chief_ask_tool.go (*Server).startChiefTurnOnce → afterFreshPrimary",
		// A stall check runs on a throwaway key, in no stored chat.
		"internal/api/chief_nudge.go (*Server).askChiefForNudge → ClaimKickoffForDelivery",
		// The rollover's own hold.
		"internal/api/chief_primary_rollover.go (*Server).rollPrimaryPastHardLimit → ClaimKickoffForDelivery",
		// A person's message to the chief: the turn gate, not the claim.
		"internal/api/device_chief_message.go (*Server).sendChiefMessage → afterFreshPrimary",
		// An officer's instance: never the chief's primary.
		"internal/api/officers.go Reprompt → ClaimKickoffForDelivery",
		"internal/api/session_routes.go (*Server).startRouteTurn → ClaimKickoffForDelivery",
		"internal/api/session_routes.go (*Server).startRouteTurn → afterFreshPrimary",
		"internal/api/view_chief.go (*Server).handleViewChief → afterFreshPrimary",
		// Picks its chat after the claim (and after BeforeTurn).
		"internal/plugins/deliver.go (*Deliverer).Deliver → ClaimKickoffForDelivery",
	}
	got := callSites(t, map[string]bool{"ClaimKickoffForDelivery": true, "afterFreshPrimary": true})
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("claimed turns and their second look:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}
