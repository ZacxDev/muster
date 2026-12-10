package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// TestTheReaperNeverTellsARequeuedJobNothingWasSent (4.1's B2,
// HonestAbandonMessage). Queued jobs pass MaxQueueWait. Those that never
// started: nothing was sent to the agent for them, and their message says so.
// One was started, so its turn ran, and an account failover re-queued it:
// "nothing was sent" would tell its caller that re-submitting is safe when the
// agent may already have done the work. Its message must say what happened.
// The pass also fails two running jobs past their deadline, and counts each
// kind apart; every count is distinct, so a swapped count is caught.
func TestTheReaperNeverTellsARequeuedJobNothingWasSent(t *testing.T) {
	s, pool := pgStore(t)
	a := mustAgent(t, pool, 1, "job-reap-requeued")
	b := mustAgent(t, pool, 1, "job-reap-never")
	ctx := as(1)
	mk := func(on agents.Agent) Job {
		t.Helper()
		j, _, err := s.Create(ctx, NewJob{AgentID: on.ID, Agent: on.Name, Prompt: "p", TimeoutSeconds: 60})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	requeued, run1, run2 := mk(a), mk(a), mk(a)
	never, never2, never3 := mk(b), mk(b), mk(b)
	// Started, as Start leaves a row, without calling it: this test is about
	// the reaper, and must not depend on what Start returns.
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE jobs SET status = 'running', started_at = now(), cc_account = 'north'
		WHERE id = ANY($1) AND status = 'queued'`, []int64{requeued.ID, run1.ID, run2.ID})
	for _, j := range []Job{requeued, run1, run2} {
		if got, err := s.Get(ctx, j.ID); err != nil || got.Status != StatusRunning || got.StartedAt.IsZero() {
			t.Fatalf("instrument check FAILED: job %d = %+v, %v; want running with a started_at", j.ID, got, err)
		}
	}
	if ok, err := s.Requeue(ctx, requeued.ID, Failover{From: "north", To: "south", Reason: "rate_limited"}); err != nil || !ok {
		t.Fatalf("re-queue = %v, %v", ok, err)
	}

	r, err := s.ReapOverdue(context.Background(), time.Now().Add(MaxQueueWait+30*time.Second))
	if want := (Reaped{Running: 2, QueuedNeverStarted: 3, QueuedRequeued: 1}); err != nil || r != want {
		t.Fatalf("ReapOverdue past the queue wait = %+v, %v; want %+v", r, err, want)
	}
	const (
		nothingWasSent = "this job never started within the longest a queued job can wait: nothing ran it in " +
			"that time (its agent stayed busy, or no server was running jobs). Nothing was sent to the agent for it"
		runningAbandoned = "nothing recorded this job's outcome by its deadline (timeout_s plus a grace period): " +
			"the server running it stopped, crashed or could not record the outcome. The agent may have done some " +
			"or all of the work, so re-submit it only if repeating that is safe"
		mayHaveRun = "this job ran on its agent, was re-queued by an account failover, and did not start again " +
			"within the longest a queued job can wait. The agent may have done some or all of the work, so " +
			"re-submit it only if repeating that is safe"
	)
	for _, c := range []struct {
		name string
		id   int64
		want string
	}{
		{"a never-started job", never.ID, nothingWasSent},
		{"a never-started job", never2.ID, nothingWasSent},
		{"a never-started job", never3.ID, nothingWasSent},
		{"the re-queued job", requeued.ID, mayHaveRun},
		{"a running job", run1.ID, runningAbandoned},
		{"a running job", run2.ID, runningAbandoned},
	} {
		got, err := s.Get(ctx, c.id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "failed" || got.Reason != "interrupted" || got.Error != c.want {
			t.Errorf("%s after the reaper = %s/%s %q; want failed/interrupted %q", c.name, got.Status, got.Reason, got.Error, c.want)
		}
	}
}
