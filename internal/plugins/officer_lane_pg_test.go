package plugins

import (
	"errors"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/dbtest"
)

// THE OFFICER LANE (chief_dispatch.go: DetailLane, laneOf, laneBudget) on a
// real Postgres. The lane's caps are CONFIGURED here to 3 live and 4 a day —
// distinct from its defaults (2, 5) and from the chief's (5, 10) — so a lane
// that read the wrong caps cannot pass.

// officerDetail is a reservation detail naming the officer lane.
func officerDetail() map[string]any {
	return map[string]any{DetailLane: LaneOfficer, "target": "pod/claude-code"}
}

// TestTheOfficerLaneCountsOnlyItsOwnStarts: an officer-lane reservation in
// flight, its recorded running agent and its host dispatch count in the officer lane and
// NOT in the chief's; the chief's count in the chief's and NOT in the officer
// lane; each lane refuses on its own caps only, with its own error.
func TestTheOfficerLaneCountsOnlyItsOwnStarts(t *testing.T) {
	s, _, dsn := pgStore(t)
	s.WithOfficerLaneCaps(LaneCaps{Live: 3, PerDay: 4})
	// Owner 2's ledger and host dispatches start empty (a host dispatch row
	// outlives its reservation's audit rows, so a rerun would count it).
	wipe := func() {
		dbtest.OwnerExec(t, dsn, `DELETE FROM audit_log WHERE action LIKE 'task.chief_%'`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM host_dispatches WHERE owner_id = 2`)
	}
	wipe()
	t.Cleanup(wipe)

	// Officer lane: a start whose agent is recorded and running (task 870),
	// one in flight (871).
	for _, task := range []int64{870, 871} {
		if _, err := s.ReserveChiefDispatch(session(2), NoteObject(task), officerDetail(), nil); err != nil {
			t.Fatalf("officer reserve %d: %v", task, err)
		}
	}
	running := mustAgent(t, dsn, 2, "plg-lane-officer-running")
	if err := s.RecordChiefDispatchAgent(session(2), NoteObject(870), running.ID); err != nil {
		t.Fatal(err)
	}
	// The chief's: one start in flight (880).
	if _, err := s.ReserveChiefDispatch(session(2), NoteObject(880), nil, nil); err != nil {
		t.Fatal(err)
	}

	chief, err := s.ChiefDispatchBudget(session(2))
	if err != nil {
		t.Fatal(err)
	}
	if chief.Live != 1 || chief.Today != 1 || chief.LiveCap != MaxChiefLiveAgents || chief.DailyCap != MaxChiefDispatchesPerDay || chief.Lane != "" {
		t.Fatalf("the chief's budget counts the officer lane: %s", budgetString(chief))
	}
	off, err := s.OfficerLaneBudget(session(2))
	if err != nil {
		t.Fatal(err)
	}
	if off.Live != 2 || off.Today != 2 || off.LiveCap != 3 || off.DailyCap != 4 || off.Lane != LaneOfficer {
		t.Fatalf("the officer lane's budget: %s; want live 2/3, today 2/4", budgetString(off))
	}

	// The officer lane's live cap (3): one more passes — a HOST dispatch,
	// counted by its host_dispatches row in the lane of its reservation — and
	// the next is refused with the lane's own error, though the chief's lane
	// has room.
	hostDetail := officerDetail()
	hostDetail["target"] = "host/host-lane/claude"
	hostObj, err := NewDispatchObject()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReserveHostDispatch(session(2), hostObj, hostDetail, nil,
		HostDispatchNew{Host: "host-lane", Runtime: "claude", Repo: "acme/lane"}); err != nil {
		t.Fatalf("the officer lane's third live start (a host): %v", err)
	}
	if b, err := s.ChiefDispatchBudget(session(2)); err != nil || b.Live != 1 {
		t.Fatalf("the chief's live after an officer host start: %s %v; want 1 (its own)", budgetString(b), err)
	}
	r, err := s.ReserveChiefDispatch(session(2), NoteObject(873), officerDetail(), nil)
	if !errors.Is(err, ErrOfficerLaneLiveCap) || r.Budget == nil || r.Budget.Live != 3 || r.Budget.Lane != LaneOfficer {
		t.Fatalf("the officer lane's fourth live start: %+v %v; want ErrOfficerLaneLiveCap at live 3", r, err)
	}
	// ...and the chief's lane is untouched by it.
	if _, err := s.ReserveChiefDispatch(session(2), NoteObject(881), nil, nil); err != nil {
		t.Fatalf("a chief start beside a full officer lane: %v", err)
	}

	// The officer lane's day (4): the agent ends, so live frees, and the
	// fourth start of the day passes; the fifth is refused on the day, naming
	// when it frees.
	dbtest.OwnerExec(t, dsn, `UPDATE agents SET status = 'stopped' WHERE id = $1`, running.ID)
	// Every start so far an hour old, at one whole second (t0): the oldest a
	// full day can age out.
	t0 := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	dbtest.OwnerExec(t, dsn, `UPDATE audit_log SET at = $2 WHERE user_id = 2 AND action = $1`, ActionChiefDispatch, t0)
	if _, err := s.ReserveChiefDispatch(session(2), NoteObject(874), officerDetail(), nil); err != nil {
		t.Fatalf("the officer lane's fourth start of the day: %v", err)
	}
	r, err = s.ReserveChiefDispatch(session(2), NoteObject(875), officerDetail(), nil)
	if !errors.Is(err, ErrOfficerLaneDailyCap) || r.Budget == nil || r.Budget.Today != 4 || r.Budget.DailyFreesAt == nil {
		t.Fatalf("the officer lane's fifth start of the day: %+v %v; want ErrOfficerLaneDailyCap at today 4 with when it frees", r, err)
	}
	if want := t0.Add(24 * time.Hour); !r.Budget.DailyFreesAt.Equal(want) {
		t.Fatalf("the day frees at %s; want %s (the oldest start, plus a day)", r.Budget.DailyFreesAt, want)
	}
	// The chief's day still has room: officer starts were never counted in it.
	if b, err := s.ChiefDispatchBudget(session(2)); err != nil || b.Today != 2 {
		t.Fatalf("the chief's day after five officer starts: %s %v; want today 2 (its own)", budgetString(b), err)
	}
}
