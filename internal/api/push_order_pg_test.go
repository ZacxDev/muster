package api

import (
	"sync"
	"time"
)

// A WITHDRAWAL NEVER OVERTAKES WHAT IT WITHDRAWS (push_order.go). The
// withdrawal tests (connector_push_retract_pg_test.go,
// pair_push_retract_pg_test.go, pair_push_withdraw_test.go) hold the
// scheduled re-check through this seam (the episodes' clearRetry.after).

// capturedAfter is the clearRetry.after seam: each scheduled re-check, held
// until the test runs it.
type capturedAfter struct {
	mu sync.Mutex
	fs []func()
}

func (c *capturedAfter) after(_ time.Duration, f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fs = append(c.fs, f)
}

// runAll runs every re-check scheduled so far, once.
func (c *capturedAfter) runAll() int {
	c.mu.Lock()
	fs := c.fs
	c.fs = nil
	c.mu.Unlock()
	for _, f := range fs {
		f()
	}
	return len(fs)
}
