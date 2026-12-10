package api

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/jobs"
)

// TestTheReaperLogsWhatItFailedByKind (5.2's J3, 4.1's B2): one reaper pass
// fails a running job past its deadline, two queued jobs that never started
// and one queued job an account failover re-queued after it ran. The one line
// it logs counts each kind apart, so "how often did we tell a caller nothing
// was sent, and was any such job ever started?" is answerable. Every count is
// distinct, so a line that swapped two of them is caught.
func TestTheReaperLogsWhatItFailedByKind(t *testing.T) {
	f := newJobFixture(t, testServiceToken)
	var logs bytes.Buffer
	f.s.logger = log.New(&logs, "", 0)
	t0 := time.Now()
	f.s.jobNow = func() time.Time { return t0.Add(jobs.MaxQueueWait + time.Minute) }
	running := f.store.putQueued(jobs.Job{AgentID: 7, Agent: "keen-wren", Prompt: "running", TimeoutSeconds: 60, CreatedAt: t0})
	requeued := f.store.putQueued(jobs.Job{AgentID: 7, Agent: "keen-wren", Prompt: "requeued", TimeoutSeconds: 60, CreatedAt: t0})
	f.store.putQueued(jobs.Job{AgentID: 7, Agent: "keen-wren", Prompt: "never one", TimeoutSeconds: 60, CreatedAt: t0})
	f.store.putQueued(jobs.Job{AgentID: 7, Agent: "keen-wren", Prompt: "never two", TimeoutSeconds: 60, CreatedAt: t0})
	f.store.mu.Lock()
	r := f.store.rows[running.ID]
	r.Status, r.StartedAt = jobs.StatusRunning, t0
	f.store.rows[running.ID] = r
	q := f.store.rows[requeued.ID]
	q.StartedAt = t0 // started, then re-queued: queued with a started_at
	f.store.rows[requeued.ID] = q
	f.store.mu.Unlock()

	f.s.reapJobsOnce(context.Background())

	const want = `jobs: failed 4 job(s) past their deadline with nothing running them (reason "interrupted"): ` +
		`running=1 queued_never_started=2 queued_requeued=1`
	var lines []string
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.HasPrefix(l, "jobs: failed ") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 1 || lines[0] != want {
		t.Fatalf("reaper lines = %q\nwant exactly [%q]", lines, want)
	}
}
