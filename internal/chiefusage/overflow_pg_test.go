package chiefusage

import (
	"context"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// TestLatestOverflowedReadsTheNewestTurnOfItsOwnersSession: the column a
// context-window failure writes (migration 0233) and the read the primary
// rollover takes it by. A failed overflowed turn reports no usage, so
// LatestContext still answers the fill before it — which is why the rollover
// needs this read — and LatestOverflowed answers true; a later turn that is no
// overflow answers false again; a turn that SUCCEEDED is never stored as an
// overflow, whatever it was handed; another owner reads false.
func TestLatestOverflowedReadsTheNewestTurnOfItsOwnersSession(t *testing.T) {
	s, pool := pgUsage(t)
	const sess = 9101
	read := func(uid int64) bool {
		t.Helper()
		got, err := s.LatestOverflowed(as(uid), sess)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if read(2) {
		t.Fatal("a session with no turn reads overflowed")
	}
	if err := s.RecordTurn(as(2), Turn{Chief: 41, Outcome: OutcomeOther, Known: true, SessionID: sess, ContextTokens: 900_000}); err != nil {
		t.Fatal(err)
	}
	if read(2) {
		t.Fatal("a full but answered turn reads overflowed")
	}
	if err := s.RecordTurn(as(2), Turn{Chief: 41, Outcome: OutcomeFailed, SessionID: sess, ContextOverflow: true}); err != nil {
		t.Fatal(err)
	}
	if !read(2) {
		t.Fatal("the newest turn failed on the context window and the read says it did not")
	}
	if c, ok, err := s.LatestContext(as(2), sess); err != nil || !ok || c.Tokens != 900_000 {
		t.Errorf("LatestContext after the overflow = %+v %v %v; want the 900000 fill before it (the failed turn reported none)", c, ok, err)
	}
	if read(3) {
		t.Error("another owner reads the session overflowed")
	}
	var stored bool
	if err := pool.QueryRow(authz.System(context.Background()), `SELECT context_overflow FROM chief_turn_usage WHERE session_id = $1 ORDER BY id DESC LIMIT 1`,
		sess).Scan(&stored); err != nil || !stored {
		t.Fatalf("the stored column: %v (%v), want true", stored, err)
	}
	// A turn that answered is never an overflow, even handed one.
	if err := s.RecordTurn(as(2), Turn{Chief: 41, Outcome: OutcomeSettled, Known: true, SessionID: sess, ContextOverflow: true}); err != nil {
		t.Fatal(err)
	}
	if read(2) {
		t.Error("an answered turn was stored as a context-window failure")
	}
}
