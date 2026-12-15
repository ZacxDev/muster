package api

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
)

// rolloverPass runs one sweep on f and waits for the handover it started.
func rolloverPass(t *testing.T, f *chatsFixture) int {
	t.Helper()
	n, err := f.srv.ChiefPrimaryRolloverPass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	eventuallyAPI(t, "the fresh-primary hold to be released", func() bool {
		_, held := f.srv.freshPrimaries.Load(f.chief.ID)
		return !held
	})
	return n
}

// agePrimary makes session id older than the rollover's minimum age
// (ChiefRolloverMinAge), as a primary that has been in use is.
func agePrimary(t *testing.T, f *chatsFixture, id int64) {
	t.Helper()
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE chat_sessions SET created_at = now() - interval '2 hours' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

// recordChiefTurn records turn as one of f's chief's turns in session id.
func recordChiefTurn(t *testing.T, f *chatsFixture, id int64, turn chiefusage.Turn) {
	t.Helper()
	turn.Chief, turn.SessionID = f.chief.ID, id
	if err := f.srv.ext.ChiefUsage.RecordTurn(asUser(1), turn); err != nil {
		t.Fatal(err)
	}
}

// TestTheRolloverRollsAChiefOnTheRealStores is the rollover over Postgres:
// the chief's usage rows (chief_turn_usage), its chats (the store's
// one-transaction FreshPrimary), all real. A primary under the threshold is
// left; one whose recorded fill is over it is rolled, with the ROLLOVER prompt
// as the old chat's last turn; and — the incident's shape — a primary whose
// last recorded fill is over it and whose turns since all FAILED (reporting no
// usage) is rolled too: the failures do not hide the fill. The in-memory half
// (each idle condition) is chief_primary_rollover_test.go.
func TestTheRolloverRollsAChiefOnTheRealStores(t *testing.T) {
	f := newChatsFixture(t, "")
	f.srv.ext.ChiefPrimaryRolloverTokens = 150_000
	ctx := asUser(1)
	first, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	agePrimary(t, f, first.ID)
	recordChiefTurn(t, f, first.ID, chiefusage.Turn{Outcome: chiefusage.OutcomeOther, Known: true, ContextTokens: 120_000})
	if n := rolloverPass(t, f); n != 0 {
		t.Fatalf("a primary at 120000 of 150000 rolled %d", n)
	}
	recordChiefTurn(t, f, first.ID, chiefusage.Turn{Outcome: chiefusage.OutcomeOther, Known: true, ContextTokens: 400_000})
	if n := rolloverPass(t, f); n != 1 {
		t.Fatalf("a primary at 400000 rolled %d, want 1", n)
	}
	second, err := f.srv.primarySession(ctx, f.chief)
	if err != nil || second.ID == first.ID {
		t.Fatalf("the primary did not move: %d (%v)", second.ID, err)
	}
	if s := f.sessions(t)[first.ID]; s.ArchivedAt == nil || s.IsDefault {
		t.Errorf("the old primary is not archived: %+v", s)
	}
	eventuallyAPI(t, "the handover's two turns", func() bool { k, _, _ := f.gw.turns(); return len(k) >= 2 })
	keys, _, texts := f.gw.turns()
	if keys[0] != first.SessionKey || texts[0] != FreshPrimaryRolloverHandoverPrompt {
		t.Errorf("first turn %q in %q, want the rollover's prompt in the old primary", texts[0], keys[0])
	}
	if keys[1] != second.SessionKey {
		t.Errorf("second turn in %q, want the new primary %q", keys[1], second.SessionKey)
	}

	// The incident: a recorded 918k fill, then failed turns that report none.
	// First, while the new primary is under the minimum age, it is left.
	recordChiefTurn(t, f, second.ID, chiefusage.Turn{Outcome: chiefusage.OutcomeOther, Known: true, ContextTokens: 918_000})
	if n := rolloverPass(t, f); n != 0 {
		t.Fatalf("a primary created moments ago rolled %d", n)
	}
	agePrimary(t, f, second.ID)
	recordChiefTurn(t, f, second.ID, chiefusage.Turn{Outcome: chiefusage.OutcomeOther, Known: true, ContextTokens: 918_000})
	for i := 0; i < 3; i++ {
		recordChiefTurn(t, f, second.ID, chiefusage.Turn{Outcome: chiefusage.OutcomeFailed})
	}
	if n := rolloverPass(t, f); n != 1 {
		t.Fatalf("a primary over its fill whose newest turns failed rolled %d, want 1", n)
	}
	if third, err := f.srv.primarySession(ctx, f.chief); err != nil || third.ID == second.ID || third.ID == first.ID {
		t.Fatalf("the broken primary did not move: %d (%v)", third.ID, err)
	}
}

// TestTheRolloverIsAtomicForAConcurrentDelivery is
// TestAFreshPrimaryIsAtomicForAConcurrentDelivery on the SWEEP's path: with
// deliveries being written to the chief the whole time, the rollover's switch
// loses none and duplicates none — each lands in exactly one of the two chats
// — every one started after the sweep returned lands in the new primary, and
// the chief ends with exactly one primary. The sweep holds nothing of its
// own: the store's one transaction is the guarantee, as for the owner's. The
// fill is under the hard limit (225000): past it the sweep holds the chief's
// session claim for the switch (chief_primary_rollover.go).
func TestTheRolloverIsAtomicForAConcurrentDelivery(t *testing.T) {
	f := newChatsFixture(t, "")
	f.srv.ext.ChiefPrimaryRolloverTokens = 150_000
	ctx := asUser(1)
	old, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	agePrimary(t, f, old.ID)
	recordChiefTurn(t, f, old.ID, chiefusage.Turn{Outcome: chiefusage.OutcomeOther, Known: true, ContextTokens: 201_234})
	const writers, each = 8, 25
	var wg sync.WaitGroup
	var mu sync.Mutex
	after := map[string]bool{}
	var switchDone bool
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				body := fmt.Sprintf("ROLL-DELIVERY-%d-%d", w, i)
				mu.Lock()
				late := switchDone
				mu.Unlock()
				if err := f.srv.writeChiefNote(ctx, f.chief, body); err != nil {
					t.Errorf("delivery %s: %v", body, err)
				}
				if late {
					mu.Lock()
					after[body] = true
					mu.Unlock()
				}
			}
		}(w)
	}
	n, perr := f.srv.ChiefPrimaryRolloverPass(context.Background())
	mu.Lock()
	switchDone = true
	mu.Unlock()
	// The writers are waited for before any failure ends the test (a t.Fatal
	// with them running would have them log after the test completed).
	wg.Wait()
	eventuallyAPI(t, "the fresh-primary hold to be released", func() bool {
		_, held := f.srv.freshPrimaries.Load(f.chief.ID)
		return !held
	})
	if perr != nil || n != 1 {
		t.Fatalf("the sweep during deliveries: rolled %d (%v), want 1", n, perr)
	}
	fresh, err := f.srv.primarySession(ctx, f.chief)
	if err != nil || fresh.ID == old.ID {
		t.Fatalf("the primary did not move: %d (%v)", fresh.ID, err)
	}
	defaults := 0
	for _, s := range f.sessions(t) {
		if s.IsDefault {
			defaults++
		}
	}
	if defaults != 1 {
		t.Fatalf("%d primaries after the rollover", defaults)
	}
	seen := map[string]int{}
	where := map[string]int64{}
	for _, id := range []int64{old.ID, fresh.ID} {
		for _, row := range f.rowsIn(t, id) {
			seen[row]++
			where[row] = id
		}
	}
	for w := 0; w < writers; w++ {
		for i := 0; i < each; i++ {
			body := fmt.Sprintf("ROLL-DELIVERY-%d-%d", w, i)
			if seen[body] != 1 {
				t.Errorf("%s was delivered %d times across the two chats", body, seen[body])
			}
			if after[body] && where[body] != fresh.ID {
				t.Errorf("%s started after the rollover but landed in the old primary", body)
			}
		}
	}
	if len(after) == 0 {
		t.Error("control: no delivery started after the rollover, so the test proved nothing about the new primary")
	}
}

// TestAFreshPrimaryNamingAReplacedPrimaryChangesNothing is the store's half of
// the two-replica race: process A measured primary P; process B replaced P
// with Q; A's switch, naming P, is refused (agents.ErrPrimaryMoved) and
// changes nothing — Q stays the primary, no third chat is made. Control: the
// same switch naming Q is applied.
func TestAFreshPrimaryNamingAReplacedPrimaryChangesNothing(t *testing.T) {
	f := newChatsFixture(t, "")
	ctx := asUser(1)
	cs := f.srv.ext.Agents.(agents.ChatStore)
	p, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	_, q, err := cs.FreshPrimary(ctx, f.chief.ID, p.ID, f.chief.Name, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := cs.FreshPrimary(ctx, f.chief.ID, p.ID, f.chief.Name, "", ""); !errors.Is(err, agents.ErrPrimaryMoved) {
		t.Fatalf("a switch naming the replaced primary: %v, want ErrPrimaryMoved", err)
	}
	if now, _ := f.srv.primarySession(ctx, f.chief); now.ID != q.ID {
		t.Fatalf("the primary is %d, want %d untouched", now.ID, q.ID)
	}
	if n := len(f.sessions(t)); n != 2 {
		t.Fatalf("%d chats, want the two", n)
	}
	if _, r, err := cs.FreshPrimary(ctx, f.chief.ID, q.ID, f.chief.Name, "", ""); err != nil || r.ID == q.ID {
		t.Fatalf("control: a switch naming the current primary: %v", err)
	}
}

// TestLastTypedAtReadsOnlyTypedLines is the rollover's "the owner is talking"
// read on the real store: muster's own rows (a delivery, a reply) do not
// count, a typed line does, in its own chat only.
func TestLastTypedAtReadsOnlyTypedLines(t *testing.T) {
	f := newChatsFixture(t, "")
	ctx := asUser(1)
	rd := f.srv.ext.Agents.(agents.TypedTurnReader)
	p, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	add := func(m agents.ChatMessage) {
		t.Helper()
		m.AgentID = f.chief.ID
		if _, err := f.srv.ext.Agents.AddChatMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	add(agents.ChatMessage{SessionID: p.ID, Role: "user", Content: "a delivery"})
	add(agents.ChatMessage{SessionID: p.ID, Role: "assistant", Content: "a reply"})
	if _, ok, err := rd.LastTypedAt(ctx, p.ID); err != nil || ok {
		t.Fatalf("with only muster's rows: found %v (%v), want none", ok, err)
	}
	side := f.sideChat(t)
	add(agents.ChatMessage{SessionID: side.ID, Role: "user", Content: "typed elsewhere", TypedBy: 1})
	if _, ok, _ := rd.LastTypedAt(ctx, p.ID); ok {
		t.Fatal("a line typed in another chat counts for the primary")
	}
	before := time.Now().Add(-time.Minute)
	add(agents.ChatMessage{SessionID: p.ID, Role: "user", Content: "typed here", TypedBy: 1})
	if at, ok, err := rd.LastTypedAt(ctx, p.ID); err != nil || !ok || at.Before(before) {
		t.Fatalf("after a typed line: %v %v (%v)", at, ok, err)
	}
}
