package builtin_test

import (
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestNavStatesReadsWhatTheStuckRuleNeeds: ONE query answers, per officer,
// its switch and mode, its oldest DUE open item (a blocked one and one whose
// not_before is still ahead are not due), how many items an instance holds,
// when it last finished one, and its refusals waiting on its owner. Pinned
// to literal times.
func TestNavStatesReadsWhatTheStuckRuleNeeds(t *testing.T) {
	s := budgetStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.Pool().Exec(ctxOp(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	ref := builtin.OfficerRef{Owner: 1, Officer: budgetOfficer}
	read := func() builtin.NavState {
		t.Helper()
		m, err := s.NavStates(ctxOp(), []int64{1}, now)
		if err != nil {
			t.Fatal(err)
		}
		st, ok := m[ref]
		if !ok {
			t.Fatalf("no state for %v: %+v", ref, m)
		}
		return st
	}
	// Control: nothing queued, nothing done.
	if st := read(); !st.Enabled || st.Mode != "live" || st.OldestOpen != nil || st.Working != 0 || st.LastFinished != nil || st.Refusals != 0 {
		t.Fatalf("an officer with no items: %+v", st)
	}
	const ins = `INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, created_at, updated_at) VALUES (1, $1, 'plugin.note', $2, $3, $4, $5)`
	exec(ins, budgetOfficer, "due-5h", "open", now.Add(-5*time.Hour), now.Add(-5*time.Hour))
	exec(`INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, not_before, created_at, updated_at) VALUES (1, $1, 'plugin.note', 'not-yet-due', 'open', $2, $3, $3)`,
		budgetOfficer, now.Add(time.Hour), now.Add(-10*time.Hour))
	exec(`INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, blocked, created_at, updated_at) VALUES (1, $1, 'plugin.note', 'blocked', 'open', true, $2, $2)`,
		budgetOfficer, now.Add(-20*time.Hour))
	exec(`INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, outcome, created_at, updated_at) VALUES (1, $1, 'plugin.note', 'done-3h', 'done', 'done', $2, $3)`,
		budgetOfficer, now.Add(-4*time.Hour), now.Add(-3*time.Hour))
	exec(`INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, outcome, created_at, updated_at) VALUES (1, $1, 'plugin.note', 'done-9h', 'done', 'done', $2, $2)`,
		budgetOfficer, now.Add(-9*time.Hour))
	st := read()
	if st.OldestOpen == nil || !st.OldestOpen.Equal(now.Add(-5*time.Hour)) {
		t.Errorf("oldest due open %v, want %v (the blocked one and the one not yet due left out)", st.OldestOpen, now.Add(-5*time.Hour))
	}
	if st.LastFinished == nil || !st.LastFinished.Equal(now.Add(-3*time.Hour)) || st.Working != 0 {
		t.Errorf("last finished %v working %d, want %v and 0", st.LastFinished, st.Working, now.Add(-3*time.Hour))
	}
	exec(`INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, claimed_by, claimed_at, lease_expires_at, created_at, updated_at)
		VALUES (1, $1, 'plugin.note', 'held', 'claimed', 'officer-budgetdemo-main-1', $2, $3, $2, $2)`, budgetOfficer, now.Add(-time.Hour), now.Add(time.Hour))
	exec(`UPDATE officer_defs SET enabled = false, mode = 'shadow' WHERE owner_id = 1 AND officer = $1`, budgetOfficer)
	if st := read(); st.Working != 1 || st.Enabled || st.Mode != "shadow" {
		t.Errorf("held and paused: %+v, want working 1, paused, shadow", st)
	}
}
