package api

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/jobs"
	"github.com/ZacxDev/muster/internal/repeatlog"
)

// TestARefusedPoolLogsItsNoFailoverLineOnceUntilItChanges is the 2026-12-03
// log flood: with every account cooling, every submission to the pool was
// refused and logged the same "no worker failed over" line (~23 a minute, for
// days, until the weekly limit reset). The line is logged once; a CHANGED line
// at once; the same line again only after repeatlog.Every, with the number of
// repeats not logged.
func TestARefusedPoolLogsItsNoFailoverLineOnceUntilItChanges(t *testing.T) {
	r := newIncidentRig(t)
	r.markLimited(t, "sara")
	r.markLimited(t, "devin")
	var mu sync.Mutex
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	r.s.jobNow = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	var logs bytes.Buffer
	r.s.logger = log.New(&logs, "", 0)
	submit := func() {
		t.Helper()
		if code, out := r.call(t, http.MethodPost, "/api/jobs", map[string]any{"worker_pool": incidentPool, "prompt": "review"}, true); code != http.StatusTooManyRequests {
			t.Fatalf("POST /api/jobs = %d %v, want 429 with every account cooling", code, out)
		}
	}
	poolLines := func() []string {
		var out []string
		for _, l := range strings.Split(logs.String(), "\n") {
			if strings.HasPrefix(l, `jobs: pool "`) {
				out = append(out, l)
			}
		}
		return out
	}
	const noTarget = `no other Claude account is usable (every other one is cooling down or failed authentication)`
	const idle = `jobs: pool "civ-hq-reviewers": no worker failed over: keen-fox (` + noTarget + `)`

	for range 20 {
		submit()
	}
	if got := poolLines(); len(got) != 1 || got[0] != idle {
		t.Fatalf("after 20 refused submissions, pool lines (%d) = %q\nwant exactly [%q]", len(got), got, idle)
	}

	// keen-fox gets a job: the line changes, and is logged at once.
	r.store.mu.Lock()
	r.store.next++
	busyID := r.store.next
	r.store.rows[busyID] = jobs.Job{ID: busyID, AgentID: keenFoxID, Agent: "keen-fox", Prompt: "earlier",
		TimeoutSeconds: 60, Status: jobs.StatusRunning, CreatedAt: time.Now()}
	r.store.mu.Unlock()
	for range 3 {
		submit()
	}
	busy := `jobs: pool "civ-hq-reviewers": no worker failed over: keen-fox (1 job(s) queued or running); mellow-claw (` + noTarget + `)`
	if got := poolLines(); len(got) != 2 || got[1] != busy {
		t.Fatalf("after keen-fox got a job, pool lines = %q\nwant a second: %q", got, busy)
	}

	// keen-fox is idle again, and the interval passes: the first line once
	// more, with the repeats of it not logged (19 before the change).
	r.store.mu.Lock()
	delete(r.store.rows, busyID)
	r.store.mu.Unlock()
	mu.Lock()
	now = now.Add(repeatlog.Every + time.Minute)
	mu.Unlock()
	for range 4 {
		submit()
	}
	want := idle + " (repeated 19 more time(s) since it was last logged)"
	if got := poolLines(); len(got) != 3 || got[2] != want {
		t.Fatalf("after the interval, pool lines = %q\nwant a third: %q", got, want)
	}

	// sara's mark clears: the next submission moves keen-fox there (its line
	// is logged as ever) and the job runs.
	ctx := context.Background()
	c, err := r.pool.Cooldown(ctx, 1, "sara")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.pool.ClearRateLimit(ctx, 1, "sara", c.MarkedAt); err != nil || !ok {
		t.Fatalf("clear sara's mark = %v, %v", ok, err)
	}
	code, out := r.call(t, http.MethodPost, "/api/jobs", map[string]any{"worker_pool": incidentPool, "prompt": "review"}, true)
	if code != http.StatusAccepted {
		t.Fatalf("POST /api/jobs with sara usable = %d %v, want 202", code, out)
	}
	r.await(t, int64(out["job_id"].(float64)))
	moved := `jobs: pool "civ-hq-reviewers": worker keen-fox failed over from devin to sara`
	if got := poolLines(); len(got) != 4 || !strings.HasPrefix(got[3], moved) {
		t.Fatalf("after sara cleared, pool lines = %q\nwant a fourth starting %q", got, moved)
	}

	// keen-fox back on devin and sara cooling again: the first line recurs
	// less than the interval after it was last logged, and is logged, because
	// the move in between changed the outcome.
	r.ags.rowMu.Lock()
	a := r.ags.rows[keenFoxID]
	a.CCAccount = "devin"
	r.ags.rows[keenFoxID] = a
	r.ags.rowMu.Unlock()
	r.markLimited(t, "sara")
	submit()
	submit()
	if got := poolLines(); len(got) != 5 || got[4] != idle {
		t.Fatalf("after the move, pool lines = %q\nwant a fifth: %q", got, idle)
	}
}
