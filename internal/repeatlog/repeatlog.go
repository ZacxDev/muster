// Package repeatlog keeps a recurring log line from flooding the log: a line
// is logged the first time it is seen in a scope, and the same line in the same
// scope is not logged again until [Every] has passed since it last was — and
// then with the number of repeats not logged in between. A DIFFERENT line in
// the scope is logged at once, and [Limiter.Reset] (the outcome changed: an
// agent was moved, a pool got a worker) lets the next line of the scope through
// whatever it says.
//
// # Why
//
// When every Claude account of an owner is cooling down, every pool
// submission and every failed turn asks the account failover again, and each
// logged the same "no other Claude account is usable" pair: ~46 lines a minute
// on a production deployment (2026-12-03), for days, until the weekly limit
// reset.
package repeatlog

import (
	"fmt"
	"sync"
	"time"
)

// Every is how long the same line in a scope stays unlogged.
const Every = 10 * time.Minute

// Limiter decides which lines are logged. The zero value is ready to use.
type Limiter struct {
	mu sync.Mutex
	m  map[string]map[string]*entry
}

type entry struct {
	last       time.Time
	suppressed int
}

// Allow reports whether line, in scope, is to be logged at now, and how many
// repeats of it were not logged since it last was (0 for a line not seen
// within Every).
func (l *Limiter) Allow(scope, line string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]map[string]*entry{}
	}
	lines := l.m[scope]
	if lines == nil {
		lines = map[string]*entry{}
		l.m[scope] = lines
	}
	if e, ok := lines[line]; ok && now.Sub(e.last) < Every {
		e.suppressed++
		return false, 0
	}
	n := 0
	if e, ok := lines[line]; ok {
		n = e.suppressed
	}
	// Forget the scope's other lines that are past Every: logged again they
	// are logged anyway, so keeping them only grows the map.
	for k, e := range lines {
		if now.Sub(e.last) >= Every {
			delete(lines, k)
		}
	}
	lines[line] = &entry{last: now}
	return true, n
}

// Reset forgets scope: its next line is logged whatever it says.
func (l *Limiter) Reset(scope string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.m, scope)
}

// Note is the suffix a logged line carries for n repeats not logged ("" for 0).
func Note(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(" (repeated %d more time(s) since it was last logged)", n)
}
