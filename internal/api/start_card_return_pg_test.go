package api

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
)

// A start card that lapses gives its task back to its owner (start_card_return.go).

// taskStartCard is a task handed to the chief (kind: how), and the card asking to approve an
// agent on it, filed under key.
func (f *hostFixture) taskStartCard(t *testing.T, kind, key string) (int64, attention.Ask) {
	t.Helper()
	tok, _ := f.plugin(t)
	name := "tracker:start" + strconv.FormatInt(time.Now().UnixNano(), 36)
	id := f.fileTask(t, tok, name, map[string]any{"create": map[string]any{"title": "Fix the gizmo", "body": "It is broken."}})
	f.notice(t, tok, name, kind, "upstream says so", false)
	f.untypedTurn(t)
	args := apCall("host/host-bravo/claude", apRealRepo, key)
	args["task_id"] = id
	if held := f.callRaw(f.chief, agentDispatchTool, args); !strings.Contains(held, `"blanks":["approve"]`) {
		t.Fatalf("not an approval card: %s", held)
	}
	return id, f.newestCard(t)
}

// sweepOnce is the attention sweep's part in a start card and its task.
func (f *hostFixture) sweepOnce() {
	f.srv.expireAsks(context.Background())
	f.srv.withdrawLapsedHoldCards(context.Background())
	f.taskSweep()
	f.srv.returnLapsedStarts(context.Background())
}

func (f *hostFixture) owners() context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleAdmin, Via: authz.ViaSession})
}

// TestALapsedStartCardGivesItsTaskBack: nobody answered. The offer ends, nothing starts,
// and the task is on one ordinary card that stays, with no second notification.
func TestALapsedStartCardGivesItsTaskBack(t *testing.T) {
	f := newApprovalFixture(t)
	pushed := f.pushesSent()
	id, card := f.taskStartCard(t, noticeAssigned, "back-1")
	f.sweepOnce()
	if asks := f.asksAbout(t, id); len(asks) != 0 || f.askStatus(t, card.ID) != attention.Open {
		t.Fatalf("CONTROL: while the start card is open: it is %s, and %+v", f.askStatus(t, card.ID), asks)
	}
	first := pushed()
	f.ageHold(t, "back-1", "24 hours 1 minute")
	f.sweepOnce()
	f.sweepOnce()
	asks := f.asksAbout(t, id)
	if len(asks) != 1 || asks[0].Asker.AgentID != f.chief.ID || asks[0].ExpiresAt.Before(time.Now().AddDate(1, 0, 0)) ||
		!strings.HasPrefix(asks[0].Question, "Task #"+strconv.FormatInt(id, 10)+" needs you: Fix the gizmo") || !strings.Contains(asks[0].Question, startLapsedNote) {
		t.Fatalf("the task's cards: %+v, want one that stays", asks)
	}
	if st := f.askStatus(t, card.ID); st != attention.Cancelled {
		t.Errorf("the start card is %s", st)
	}
	if first != 1 || pushed() != 1 {
		t.Errorf("%d notifications, then %d; want the start card's one only", first, pushed())
	}
	if n := f.lapseNotes(t, card.ID); len(n) != 1 || !strings.Contains(n[0], "do not ask about it yourself") {
		t.Errorf("the chief's note: %q", n)
	}
	if len(f.m.spawnCalls()) != 0 || f.allReservations(t) != 0 {
		t.Error("something started")
	}
	// Dismissed, it is over.
	if _, err := f.srv.cancelAsk(attention.WithCancelActor(f.asOwner, attention.CancelledByOwner), asks[0].ID); err != nil {
		t.Fatal(err)
	}
	f.sweepOnce()
	if asks := f.asksAbout(t, id); len(asks) != 0 {
		t.Fatalf("a dismissed task came back: %+v", asks)
	}
}

// TestALateTapOnAStartCardGivesItsTaskBack: the tap that finds the offer over starts
// nothing, says the task comes back, and is not taken for the owner's dismissal.
func TestALateTapOnAStartCardGivesItsTaskBack(t *testing.T) {
	f := newApprovalFixture(t)
	id, card := f.taskStartCard(t, noticeAssigned, "late-1")
	f.ageHold(t, "late-1", "24 hours 1 minute")
	_, err := f.srv.answerAsk(f.owners(), card.ID, approveLabel)
	if err == nil || attentionErrText(err, attention.Ask{}) != "This request expired, so nothing was started. Its task comes back as a new card in a moment." {
		t.Fatalf("the late tap: %v", err)
	}
	f.sweepOnce()
	if asks := f.asksAbout(t, id); len(asks) != 1 {
		t.Fatalf("the task's cards: %+v", asks)
	}
	if len(f.m.spawnCalls()) != 0 || f.allReservations(t) != 0 {
		t.Error("something started")
	}
}

// TestAStartCardMissedWhileTheServerWasDown: the card itself expired before any sweep saw
// its hold lapse. The task still comes back.
func TestAStartCardMissedWhileTheServerWasDown(t *testing.T) {
	f := newApprovalFixture(t)
	id, card := f.taskStartCard(t, noticeAssigned, "down-1")
	f.ageHold(t, "down-1", "3 days")
	if _, err := f.pool.Exec(f.asOwner, `UPDATE attention_asks SET created_at = created_at - interval '3 days', expires_at = expires_at - interval '3 days' WHERE id = $1`, card.ID); err != nil {
		t.Fatal(err)
	}
	f.sweepOnce()
	if asks := f.asksAbout(t, id); len(asks) != 1 || f.askStatus(t, card.ID) != attention.Expired {
		t.Fatalf("the start card is %s, the task's cards: %+v", f.askStatus(t, card.ID), asks)
	}
}

// TestATaskThatNeedsNoStartCardBack: what the owner decided, and a task somebody has, or
// that nobody assigned, does not come back.
func TestATaskThatNeedsNoStartCardBack(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		do         func(t *testing.T, f *hostFixture, id int64, card attention.Ask) error
	}{
		{"the owner said no", noticeAssigned, func(t *testing.T, f *hostFixture, _ int64, card attention.Ask) error {
			f.tap(t, card.ID, card.Options[len(card.Options)-1], authz.ViaSession)
			return nil
		}},
		{"the owner dismissed the card", noticeAssigned, func(_ *testing.T, f *hostFixture, _ int64, card attention.Ask) error {
			_, err := f.srv.cancelAsk(attention.WithCancelActor(f.asOwner, attention.CancelledByOwner), card.ID)
			return err
		}},
		{"the task is dismissed", noticeAssigned, func(_ *testing.T, f *hostFixture, id int64, _ attention.Ask) error {
			return f.notes.SoftDelete(f.asOwner, id)
		}},
		{"an agent works it", noticeAssigned, func(_ *testing.T, f *hostFixture, id int64, _ attention.Ask) error {
			_, err := f.pool.Exec(f.asOwner, `UPDATE agents SET note_id = $1, status = 'running', kicked_off = true WHERE id = $2`, id, f.worker.ID)
			return err
		}},
		{"nobody assigned it", noticeUpdate, func(*testing.T, *hostFixture, int64, attention.Ask) error { return nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newApprovalFixture(t)
			id, card := f.taskStartCard(t, c.kind, "none-1")
			if err := c.do(t, f, id, card); err != nil {
				t.Fatal(err)
			}
			f.ageHold(t, "none-1", "24 hours 1 minute")
			f.sweepOnce()
			if asks := f.asksAbout(t, id); len(asks) != 0 {
				t.Fatalf("it came back: %+v", asks)
			}
		})
	}
}

// TestWithTheChiefOffALapsedStartCardIsMustersOwn: muster's start card, with no
// notification.
func TestWithTheChiefOffALapsedStartCardIsMustersOwn(t *testing.T) {
	f := newApprovalFixture(t)
	// Both before the first request: what it started may still read them.
	pushed := f.pushesSent()
	prefs := &memChiefPrefs{}
	f.srv.ext.ChiefPrefs = prefs
	id, _ := f.taskStartCard(t, noticeAssigned, "off-1")
	if err := prefs.SetEnabled(context.Background(), f.owner, false); err != nil {
		t.Fatal(err)
	}
	before := pushed()
	f.ageHold(t, "off-1", "24 hours 1 minute")
	f.sweepOnce()
	asks := f.asksAbout(t, id)
	if len(asks) != 1 || !asks[0].Asker.System || !asks[0].StaysOpen() || pushed() != before {
		t.Fatalf("%d notifications and the cards %+v", pushed()-before, asks)
	}
}
