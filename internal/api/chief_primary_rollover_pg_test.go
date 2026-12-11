package api

import (
	"context"
	"testing"

	"github.com/ZacxDev/muster/internal/chiefusage"
)

// TestTheRolloverRollsAChiefOnTheRealStores is the rollover over Postgres: the
// chief's usage rows (chief_turn_usage, its context_tokens and, since 0233,
// context_overflow), its chats (the store's one-transaction FreshPrimary) and
// its delivery claim, all real. A primary under the threshold is left; one
// whose recorded fill is over it is rolled, with the ROLLOVER prompt as the
// old chat's last turn; the fresh primary, once its newest turn failed on the
// context window, is rolled in its turn; and the claim is free afterwards.
// The in-memory half (each idle condition, a delivery during the switch) is
// chief_primary_rollover_test.go.
func TestTheRolloverRollsAChiefOnTheRealStores(t *testing.T) {
	f := newChatsFixture(t, "")
	f.srv.ext.ChiefPrimaryRolloverTokens = 150_000
	ctx := asUser(1)
	record := func(t *testing.T, sessionID int64, turn chiefusage.Turn) {
		t.Helper()
		turn.Chief, turn.SessionID = f.chief.ID, sessionID
		if err := f.srv.ext.ChiefUsage.RecordTurn(ctx, turn); err != nil {
			t.Fatal(err)
		}
	}
	pass := func(t *testing.T) int {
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
	first, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	record(t, first.ID, chiefusage.Turn{Outcome: chiefusage.OutcomeOther, Known: true, ContextTokens: 120_000})
	if n := pass(t); n != 0 {
		t.Fatalf("a primary at 120000 of 150000 rolled %d", n)
	}
	record(t, first.ID, chiefusage.Turn{Outcome: chiefusage.OutcomeOther, Known: true, ContextTokens: 400_000})
	if n := pass(t); n != 1 {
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
	if h, err := f.srv.ext.Agents.KickoffClaimHolder(ctx, f.chief.ID); err != nil || h != "" {
		t.Errorf("the delivery claim after the rollover: %q (%v), want free", h, err)
	}

	// The new primary's newest turn overflows (no usage reported): rolled too.
	record(t, second.ID, chiefusage.Turn{Outcome: chiefusage.OutcomeFailed, ContextOverflow: true})
	if n := pass(t); n != 1 {
		t.Fatalf("an overflowed primary rolled %d, want 1", n)
	}
	if third, err := f.srv.primarySession(ctx, f.chief); err != nil || third.ID == second.ID || third.ID == first.ID {
		t.Fatalf("the overflowed primary did not move: %d (%v)", third.ID, err)
	}
}
