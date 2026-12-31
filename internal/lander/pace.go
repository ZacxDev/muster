package lander

import (
	"time"

	"github.com/ZacxDev/muster/internal/officership"
)

// pace keeps the Lander inside what GitHub allows in an hour. 🔴 IT SLOWS DOWN
// BEFORE THE LIMIT, NOT AT IT: at the limit the Lander is blind, to the rule and
// to main as much as to the changes that wait. So only looking at those is ever
// put off; the watch, a batch under way and a landing are not.
type pace struct {
	next time.Time // no look at the waiting changes before
}

const (
	// keepBack is the part of a limit that looking never spends: a fifth.
	keepBack = 5
	// atMost is the longest it is put off at a time.
	atMost = time.Hour
)

// may is whether to look now, with what is left as it is: other calls spend of
// it too.
func (p *pace) may(now time.Time, is []officership.Allowance) bool {
	for _, a := range is {
		if a.Limit > 0 && now.Before(a.Reset) && a.Left <= a.Limit/keepBack {
			return false
		}
	}
	return !now.Before(p.next)
}

// spent takes up what one look cost, and puts the next one off so far that what
// is left lasts until it is renewed. It answers by how much, 0 for not at all.
func (p *pace) spent(now time.Time, was, is []officership.Allowance) time.Duration {
	before := map[string]officership.Allowance{}
	for _, a := range was {
		before[a.Name] = a
	}
	var off time.Duration
	for _, a := range is {
		left := a.Reset.Sub(now)
		if a.Limit <= 0 || left <= 0 {
			continue
		}
		free := a.Left - a.Limit/keepBack
		if free <= 0 {
			off = max(off, left)
			continue
		}
		cost := 0
		if b, ok := before[a.Name]; ok && b.Reset.Equal(a.Reset) {
			cost = b.Left - a.Left
		}
		off = max(off, time.Duration(float64(left)*float64(cost)/float64(free)))
	}
	if off = min(off, atMost); off <= passEvery {
		p.next = time.Time{} // the next pass is no sooner than that
		return 0
	}
	p.next = now.Add(off)
	return off
}

// passEvery is about how often a pass is made.
const passEvery = time.Minute
