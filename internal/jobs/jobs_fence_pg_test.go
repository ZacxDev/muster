package jobs

import (
	"testing"
	"time"
)

// TestAFinishFromARunnerThatNoLongerHoldsTheJobChangesNothing: a Finish from
// a runner that no longer holds the job must not overwrite another run's
// result. Runner one starts the job and an account failover re-queues it.
// Its hold (started_at + timeout_s + ReapSlack) runs out before it can start
// the job again, so the job is a queue head once more and runner two, on
// another server, starts it. Runner one then records its own outcome. That
// write must change nothing: the job is runner two's, and its real result is
// the one that must land.
func TestAFinishFromARunnerThatNoLongerHoldsTheJobChangesNothing(t *testing.T) {
	s, pool := pgStore(t)
	a := mustAgent(t, pool, 1, "job-fence")
	ctx := as(1)
	j, _, err := s.Create(ctx, NewJob{AgentID: a.ID, Agent: a.Name, Prompt: "review", TimeoutSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	oneHeld, ok, err := s.Start(ctx, j.ID, "north", 0)
	if err != nil || !ok {
		t.Fatalf("runner one's start = %v, %v", ok, err)
	}
	if ok, err := s.Requeue(ctx, j.ID, Failover{From: "north", To: "south", Reason: "rate_limited"}); err != nil || !ok {
		t.Fatalf("runner one's re-queue = %v, %v", ok, err)
	}
	// The hold has run out: past the start's deadline the job is its agent's
	// head again, which is how another server's dispatcher comes to start it.
	first, err := s.Get(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	past := first.StartedAt.Add(60*time.Second + ReapSlack + time.Second)
	heads, err := s.Heads(ctx, a.ID, past)
	if err != nil || len(heads) != 1 || heads[0].ID != j.ID {
		t.Fatalf("instrument check FAILED: heads past the hold = %+v, %v; want job %d", heads, err, j.ID)
	}
	twoHeld, ok, err := s.Start(ctx, j.ID, "south", 0)
	if err != nil || !ok {
		t.Fatalf("runner two's start = %v, %v", ok, err)
	}
	second, err := s.Get(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Runner one, which no longer holds the job, records its outcome.
	ok, err = s.Finish(ctx, j.ID, oneHeld, Failed("rate_limited", "runner one's stale outcome"))
	if err != nil || ok {
		t.Fatalf("runner one's Finish = %v, %v; want false (it no longer holds the job)", ok, err)
	}
	got, err := s.Get(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || got.Reason != "" || got.Error != "" || got.CCAccount != "south" ||
		!got.StartedAt.Equal(second.StartedAt) || !got.FinishedAt.IsZero() {
		t.Fatalf("after runner one's Finish the job is %s/%q %q on %q started %v finished %v; "+
			"want still running on \"south\", started %v, not finished",
			got.Status, got.Reason, got.Error, got.CCAccount, got.StartedAt, got.FinishedAt, second.StartedAt)
	}

	// Runner two's real result lands.
	ok, err = s.Finish(ctx, j.ID, twoHeld, Outcome{Status: StatusSucceeded, Result: "runner two's review"})
	if err != nil || !ok {
		t.Fatalf("runner two's Finish = %v, %v; want true", ok, err)
	}
	if got, _ := s.Get(ctx, j.ID); got.Status != "succeeded" || got.Result != "runner two's review" {
		t.Fatalf("runner two's outcome read back as %s/%q", got.Status, got.Result)
	}
}
