package ccfailover

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/repeatlog"
)

// TestTheStaysOnAccountLineIsLoggedOnceUntilItChanges is the 2026-12-03 log
// flood: with every other account cooling, each failed turn (and each pool
// submission) asks the failover again, and every ask logged the same
// "stays on account" line — ~46 lines a minute, for days. The line is logged
// once, then again only after repeatlog.Every (with the count not logged), at
// once when it changes, and at once after the agent was moved.
func TestTheStaysOnAccountLineIsLoggedOnceUntilItChanges(t *testing.T) {
	f := newFixture(t, true, "north", "south")
	var mu sync.Mutex
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	f.svc.cfg.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	ctx := context.Background()
	if err := f.pool.MarkFailure(ctx, 1, "south", ccpool.FailureRateLimited, "limit"); err != nil {
		t.Fatal(err)
	}
	const stays = "ccfailover: agent keen-wren stays on account north after rate_limited: " +
		"no other Claude account is usable (every other one is cooling down or failed authentication)"
	staysLines := func() []string {
		var out []string
		for _, l := range strings.Split(f.logs.String(), "\n") {
			if strings.Contains(l, " stays on account ") {
				out = append(out, l)
			}
		}
		return out
	}

	for range 50 {
		if res := f.fail(t, "north", ccpool.FailureRateLimited, "limit"); res.Moved || !res.NoTarget {
			t.Fatalf("result = %+v, want not moved, no target", res)
		}
	}
	if got := staysLines(); len(got) != 1 || got[0] != stays {
		t.Fatalf("after 50 asks, stays lines (%d) = %q\nwant exactly [%q]", len(got), got, stays)
	}

	// Past the interval: logged once more, with the repeats it did not log.
	advance(repeatlog.Every + time.Minute)
	for range 5 {
		f.fail(t, "north", ccpool.FailureRateLimited, "limit")
	}
	want := []string{stays, stays + " (repeated 49 more time(s) since it was last logged)"}
	if got := staysLines(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("after the interval, stays lines = %q\nwant %q", got, want)
	}

	// A different outcome is logged at once.
	if err := f.pool.MarkFailure(ctx, 1, "north", ccpool.FailureAuthFailed, "Invalid API key"); err != nil {
		t.Fatal(err)
	}
	f.svc.AccountFailed(ctx, agentID, "north", ccpool.FailureAuthFailed, "Invalid API key")
	if got := staysLines(); len(got) != 3 || !strings.Contains(got[2], "stays on account north after auth_failed: ") {
		t.Fatalf("after a different failure, stays lines = %q, want a third, after auth_failed", got)
	}

	// south's cooldown ends and the agent is moved: the rebind line is logged
	// as ever.
	f.marks.mu.Lock()
	m := f.marks.m["south"]
	m.RateLimitedAt, m.RateLimitedDetail = time.Time{}, ""
	f.marks.m["south"] = m
	f.marks.mu.Unlock()
	if res := f.svc.AccountFailed(ctx, agentID, "north", ccpool.FailureRateLimited, "limit"); !res.Rebound || res.To != "south" {
		t.Fatalf("result = %+v, want rebound onto south", res)
	}
	if n := strings.Count(f.logs.String(), "account_failover from north to south, reason rate_limited"); n != 1 {
		t.Fatalf("%d rebind line(s), want 1:\n%s", n, f.logs.String())
	}
	// Back on north with south cooling again, the first line recurs less than
	// the interval after it was last logged — and is logged, because the move
	// in between changed the outcome.
	f.ags.mu.Lock()
	f.ags.row.CCAccount = "north"
	f.ags.mu.Unlock()
	if err := f.pool.MarkFailure(ctx, 1, "south", ccpool.FailureRateLimited, "limit"); err != nil {
		t.Fatal(err)
	}
	f.svc.AccountFailed(ctx, agentID, "north", ccpool.FailureRateLimited, "limit")
	f.svc.AccountFailed(ctx, agentID, "north", ccpool.FailureRateLimited, "limit")
	if got := staysLines(); len(got) != 4 || got[3] != stays {
		t.Fatalf("after the move, stays lines = %q\nwant a fourth: %q", got, stays)
	}
}
