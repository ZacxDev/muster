package builtin_test

import (
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestNavStatesReadsWhatTheStuckRuleNeeds: ONE query answers, per officer,
// its switch and mode and when its def last changed, when its oldest DUE
// open item came due (its not_before when it has one; a blocked one and one
// whose not_before is still ahead are not due), how many items an instance
// holds, when it last finished one, today's raise, yesterday's spend, and its
// refusals waiting on its owner. Pinned to literal times.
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
	if st := read(); !st.Enabled || st.Mode != "live" || st.OldestDue != nil || st.Working != 0 || st.LastFinished != nil || st.Refusals != 0 {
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
	// A deferred item queued 9 h ago that came due 30 min ago: due at its
	// not_before, so the oldest due is still the one queued 5 h ago.
	exec(`INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, not_before, created_at, updated_at) VALUES (1, $1, 'plugin.note', 'deferred', 'open', $2, $3, $3)`,
		budgetOfficer, now.Add(-30*time.Minute), now.Add(-9*time.Hour))
	raised := now.Add(-20 * time.Minute)
	exec(`INSERT INTO officer_cap_raises (owner_id, officer, day, daily_usd, raised_at) VALUES (1, $1, $2::date, 20, $3)`, budgetOfficer, now.UTC().Format("2006-01-02"), raised)
	t.Cleanup(func() { exec(`DELETE FROM officer_cap_raises WHERE owner_id = 1 AND officer = $1`, budgetOfficer) })
	bookSpend(t, s, now.UTC().AddDate(0, 0, -1).Format("2006-01-02"), "judgement", 1, 12.5)
	st := read()
	if st.RaisedAt == nil || !st.RaisedAt.Equal(raised) || st.SpentYesterday != 12.5 || st.EnabledAt.IsZero() {
		t.Errorf("raised %v (want %v), spent yesterday %v (want 12.5), enabled at %v", st.RaisedAt, raised, st.SpentYesterday, st.EnabledAt)
	}
	if st.OldestDue == nil || !st.OldestDue.Equal(now.Add(-5*time.Hour)) {
		t.Errorf("oldest due open %v, want %v (the blocked one and the one not yet due left out)", st.OldestDue, now.Add(-5*time.Hour))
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
