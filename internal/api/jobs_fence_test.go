package api

import (
	"context"
	"log"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/jobs"
)

// TestARunnerThatNoLongerHoldsItsJobLeavesTheNewRunAloneAndSaysSo: a runner's
// Finish is fenced on its own start, and a refused write is logged rather
// than dropped silently. Through the real runner: while this runner's turn is
// in flight the job is re-queued and started again by another server, as a
// failover whose hold ran out leaves it. When the turn returns, the runner's outcome
// must not land: the job stays the other server's run, untouched. And the
// runner says so, once, naming the job and the outcome's status and reason,
// never the outcome's text.
func TestARunnerThatNoLongerHoldsItsJobLeavesTheNewRunAloneAndSaysSo(t *testing.T) {
	f := newJobFixture(t, testServiceToken)
	logs := &syncBuffer{}
	f.s.logger = log.New(logs, "", 0)
	const marker = "reply-text-marker-5c1e"
	f.gw.reply = marker
	f.gw.release = make(chan struct{})

	id := f.submit(t, map[string]any{"agent": "keen-wren", "prompt": "review"})
	deadline := time.Now().Add(5 * time.Second)
	for len(f.gw.seen()) == 0 || f.store.row(id).Status != jobs.StatusRunning {
		if time.Now().After(deadline) {
			t.Fatalf("instrument check FAILED: the job's turn never started (row %+v)", f.store.row(id))
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Another server: the job is re-queued, then started again there.
	if ok, err := f.store.Requeue(context.Background(), id, jobs.Failover{From: "alpha", To: "south", Reason: "rate_limited"}); err != nil || !ok {
		t.Fatalf("re-queue = %v, %v", ok, err)
	}
	f.store.mu.Lock()
	other := f.store.rows[id]
	other.Status, other.CCAccount, other.StartedAt = jobs.StatusRunning, "south", other.StartedAt.Add(time.Hour)
	f.store.rows[id] = other
	f.store.mu.Unlock()

	close(f.gw.release)
	want := "jobs: " + strconv.FormatInt(id, 10) + ": outcome succeeded/ not recorded: this runner no longer holds the job " +
		"(another server started it again, or it already ended)"
	for !strings.Contains(logs.String(), want) {
		if got := f.store.row(id); got.Terminal() {
			t.Fatalf("the stale runner's outcome landed: the job is %s %q on %q; want still running on \"south\"",
				got.Status, got.Result, got.CCAccount)
		}
		if time.Now().After(deadline.Add(5 * time.Second)) {
			t.Fatalf("no lost-outcome line; logs:\n%s", logs.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	got := f.store.row(id)
	if got.Status != jobs.StatusRunning || got.CCAccount != "south" || !got.StartedAt.Equal(other.StartedAt) ||
		got.HasResult || got.Reason != "" || !got.FinishedAt.IsZero() {
		t.Fatalf("the other server's run after the stale outcome = %+v; want it untouched", got)
	}
	if n := strings.Count(logs.String(), want); n != 1 {
		t.Fatalf("the lost-outcome line was logged %d times, want 1:\n%s", n, logs.String())
	}
	if strings.Contains(logs.String(), marker) {
		t.Fatalf("the log carries the outcome's text:\n%s", logs.String())
	}
}

// TestAShutdownLeavesAJobAnotherServerStartedAgain: the same fence on the
// graceful-shutdown path. This process started a job, an account failover re-queued it, and
// another server started it again. This process's graceful shutdown must not
// fail that run. The control is a job whose last start is still this
// process's own: the same shutdown fails it, so the zero above is the fence's
// doing, not a shutdown that fails nothing.
func TestAShutdownLeavesAJobAnotherServerStartedAgain(t *testing.T) {
	f := newJobFixture(t, testServiceToken)
	ctx := context.Background()
	startHere := func(prompt string) jobs.Job {
		t.Helper()
		j := f.store.putQueued(jobs.Job{AgentID: 7, Agent: "keen-wren", Prompt: prompt, TimeoutSeconds: 60})
		f.s.ownJobs.add(j.ID, serviceCtx())
		f.s.ownJobs.markStarted(j.ID)
		held, ok, err := f.store.Start(ctx, j.ID, "alpha", 0)
		if !ok || err != nil {
			t.Fatalf("start %d = %v, %v", j.ID, ok, err)
		}
		f.s.ownJobs.markHeld(j.ID, held)
		return j
	}
	moved, mine := startHere("moved"), startHere("mine")

	if ok, err := f.store.Requeue(ctx, moved.ID, jobs.Failover{From: "alpha", To: "south", Reason: "rate_limited"}); err != nil || !ok {
		t.Fatalf("re-queue = %v, %v", ok, err)
	}
	f.store.mu.Lock()
	other := f.store.rows[moved.ID]
	other.Status, other.CCAccount, other.StartedAt = jobs.StatusRunning, "south", other.StartedAt.Add(time.Hour)
	f.store.rows[moved.ID] = other
	f.store.mu.Unlock()

	if n := f.s.FailOwnJobs(time.Second); n != 1 {
		t.Fatalf("FailOwnJobs failed %d job(s), want 1 (the control only)", n)
	}
	if got := f.store.row(mine.ID); got.Status != jobs.StatusFailed || got.Reason != jobs.ReasonInterrupted ||
		got.Error != jobs.ShutdownRunningError {
		t.Fatalf("control: this process's own run after shutdown = %s/%s %q; want failed/interrupted with the running message",
			got.Status, got.Reason, got.Error)
	}
	got := f.store.row(moved.ID)
	if got.Status != jobs.StatusRunning || got.CCAccount != "south" || !got.StartedAt.Equal(other.StartedAt) ||
		got.Reason != "" || got.Error != "" || !got.FinishedAt.IsZero() {
		t.Fatalf("the other server's run after this shutdown = %+v; want it untouched", got)
	}
}
