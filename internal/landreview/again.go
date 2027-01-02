package landreview

import (
	"context"
	"regexp"
	"sync"
	"time"
)

// WHEN SOMETHING IS TRIED AGAIN within one run: a reviewer that had nothing to do or
// failed asks the server again for as long as the other one works, and a download that
// broke off is made again.

// after is time.After; a test that need not wait puts its own here.
var after = time.After

// askEvery is how often a reviewer with nothing due asks again. More than callLimit, so
// two that have nothing to do cannot keep each other's run alive by asking in turn.
const askEvery = time.Minute

// failPause is how long a reviewer rests after its nth failure in a row. 🔴 NOT SHORT:
// each failure is of another change, whose wait for both answers it ends (the server's
// judge). With no allowance or sign-in the next one fails too, so that is left alone for
// as long as the server leaves the review itself.
func failPause(n int, trouble string) time.Duration {
	const most = 10 * time.Minute
	if trouble != "" || n > 4 {
		return most
	}
	return time.Minute << (n - 1)
}

// shift is one run's reviewers. It is over once none of them is asking or reviewing.
type shift struct {
	mu      sync.Mutex
	working int
	over    chan struct{}
	end     func()
}

func newShift(reviewers int) *shift {
	over := make(chan struct{})
	return &shift{working: reviewers, over: over, end: sync.OnceFunc(func() { close(over) })}
}

// ended reports whether nobody is to take another review.
func (s *shift) ended() bool {
	select {
	case <-s.over:
		return true
	default:
		return false
	}
}

// rest has one reviewer wait for d, and reports whether it is to ask again: not when the
// run is stopped, or over because the others have nothing to do either.
func (s *shift) rest(ctx context.Context, d time.Duration) bool {
	s.mu.Lock()
	if s.working--; s.working == 0 {
		s.end()
	}
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return false
	case <-s.over:
		return false
	case <-after(d):
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended() || ctx.Err() != nil {
		return false
	}
	s.working++
	return true
}

// fetchPauses are the waits before a download that broke off is made again. They, and
// every try, are within fetchLimit.
var fetchPauses = []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second}

var (
	// brokeOff is what git says of a connection that was not made or did not last.
	brokeOff = regexp.MustCompile(`(?i)RPC failed|early EOF|unexpected disconnect|hung up unexpectedly|could not resolve host|failed to connect|couldn't connect|connection (was )?(reset|timed out|refused)|operation timed out|recv failure|transfer closed|(HTTP|error:) (429|5\d\d)\b`)
	// forGood is what it says when another try ends the same way, also beside one of those.
	forGood = regexp.MustCompile(`(?i)not our ref|couldn't find remote ref|not found|authentication failed|could not read username|(HTTP|error:) 4(0\d|10)\b`)
)

// fetch is git fetch, made again when the connection broke off.
func (g Git) fetch(ctx context.Context, clone string, args ...string) error {
	for try := 0; ; try++ {
		_, err := g.git(ctx, clone, append([]string{"fetch"}, args...)...)
		if err == nil || try == len(fetchPauses) || ctx.Err() != nil || !brokeOff.MatchString(err.Error()) || forGood.MatchString(err.Error()) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-after(fetchPauses[try]):
		}
	}
}
