package api

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
)

// switchingAgents is the real store whose next delivery claim comes after
// before has run.
type switchingAgents struct {
	*agents.PGStore
	once   sync.Once
	before func()
}

func (s *switchingAgents) ClaimKickoffForDelivery(ctx context.Context, id int64, owner string, ttl time.Duration) (bool, error) {
	s.once.Do(s.before)
	return s.PGStore.ClaimKickoffForDelivery(ctx, id, owner, ttl)
}

// TestAnAnswerAcrossASwitchReachesTheNewPrimaryOnce: the chief asked its owner
// in the primary. The owner's answer picks that chat, and a whole fresh
// primary (switch and handover) lands before it wins the chief's claim; or the
// switch came first and the card was still open. Either way the card's answer
// is delivered once, as a turn in the NEW primary, and no later sweep gives it
// again.
func TestAnAnswerAcrossASwitchReachesTheNewPrimaryOnce(t *testing.T) {
	for _, between := range []bool{true, false} {
		name := "the switch before the answer"
		if between {
			name = "the switch between the pick and the claim"
		}
		t.Run(name, func(t *testing.T) {
			f := newDeliveryFixture(t)
			id := f.ask(t, f.chiefTok, "SEAM-6b8: keep the old index?", "keep", "drop")
			if _, err := f.pool.Exec(authzSystem(), `UPDATE attention_asks SET asked_session = $2 WHERE id = $1`, id, f.def.SessionKey); err != nil {
				t.Fatal(err)
			}
			var fresh agents.ChatSession
			roll := func() {
				var err error
				if _, fresh, err = f.srv.startFreshPrimary(asUser(1), f.chief, f.def.ID, FreshPrimaryRolloverHandoverPrompt, nil, nil); err != nil {
					t.Errorf("the fresh primary: %v", err)
				}
				eventuallyAPI(t, "the handover to end", func() bool {
					_, held := f.srv.freshPrimaries.Load(f.chief.ID)
					return !held
				})
			}
			if between {
				f.srv.ext.Agents = &switchingAgents{PGStore: f.agentsStore, before: roll}
			} else {
				roll()
			}
			f.answerForm(t, id, "drop")
			a := f.delivery(t, id)
			if fresh.ID == 0 || fresh.ID == f.def.ID {
				t.Fatalf("control: the primary was not replaced (%d)", fresh.ID)
			}
			if a.Delivery != attention.DeliveryDelivered || a.DeliveredSession != fresh.ID {
				t.Fatalf("delivery %q into chat %d (%s); want delivered into the new primary %d", a.Delivery, a.DeliveredSession, a.DeliveryDetail, fresh.ID)
			}
			f.srv.deliverDueAnswers(context.Background())
			f.srv.WaitForAttentionDeliveries()
			answers := func(s agents.ChatSession) (n int) {
				for _, turn := range f.turnsInto(s) {
					if containsAll(turn, "your owner answered attention #", "SEAM-6b8", "drop") {
						n++
					}
				}
				return n
			}
			if in, out := answers(fresh), answers(f.def); in != 1 || out != 0 {
				t.Errorf("the answer ran %d times in the new primary and %d in the archived one; want 1 and 0", in, out)
			}
		})
	}
}

// readThenSwitch is the real store whose next read of the primary is followed
// by after: the caller goes on with the chat it read.
type readThenSwitch struct {
	*agents.PGStore
	done  atomic.Bool // not a sync.Once: the switch itself reads the primary
	after func()
}

func (s *readThenSwitch) DefaultSession(ctx context.Context, id int64, name string) (agents.ChatSession, error) {
	sess, err := s.PGStore.DefaultSession(ctx, id, name)
	if s.done.CompareAndSwap(false, true) {
		s.after()
	}
	return sess, err
}

// TestALineFromASessionsViewFollowsTheSwitch: the owner asks the chief about a
// session from that session's view, and a whole fresh primary (switch and
// handover) lands just after the door read the primary. The line is accepted,
// and is stored and answered once, in the new primary.
func TestALineFromASessionsViewFollowsTheSwitch(t *testing.T) {
	const typed = "SEAM-5a7: what is this session waiting on?"
	f := newViewChiefFixture(t)
	store := agents.NewPG(f.pool)
	old, err := store.DefaultSession(asUser(1), f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	var fresh agents.ChatSession
	f.srv.ext.Agents = &readThenSwitch{PGStore: store, after: func() {
		var err error
		if _, fresh, err = f.srv.startFreshPrimary(asUser(1), f.chief, old.ID, FreshPrimaryRolloverHandoverPrompt, nil, nil); err != nil {
			t.Errorf("the fresh primary: %v", err)
		}
		eventuallyAPI(t, "the handover to end", func() bool {
			_, held := f.srv.freshPrimaries.Load(f.chief.ID)
			return !held
		})
	}}
	if w := f.post(t, "@1", typed, nil); w.Code != http.StatusNoContent {
		t.Fatalf("the send: %d %s", w.Code, w.Body)
	}
	f.delivered(t, typed)
	eventuallyAPI(t, "the turn to end", func() bool { return !f.srv.turns.busy(f.chief.ID) })
	if fresh.ID == 0 || fresh.ID == old.ID {
		t.Fatalf("control: the primary was not replaced (%d)", fresh.ID)
	}
	var in, out int
	if err := f.pool.QueryRow(authzSystem(), `SELECT count(*) FILTER (WHERE session_id = $2), count(*) FILTER (WHERE session_id <> $2)
		FROM chat_messages WHERE agent_id = $1 AND role = 'user' AND content = $3`, f.chief.ID, fresh.ID, typed).Scan(&in, &out); err != nil {
		t.Fatal(err)
	}
	if in != 1 || out != 0 {
		t.Errorf("the line is stored %d times in the new primary and %d elsewhere; want 1 and 0", in, out)
	}
}
