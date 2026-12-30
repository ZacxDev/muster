package lander

import (
	"time"

	"github.com/ZacxDev/muster/internal/landverdict"
)

// ReviewState is where one vendor's review is.
type ReviewState string

const (
	ReviewQueued  ReviewState = "queued"
	ReviewRunning ReviewState = "running"
	ReviewApprove ReviewState = landverdict.Approve
	ReviewBlock   ReviewState = landverdict.Block
)

// Review is one vendor's verdict on one change.
type Review struct {
	ID         int64
	ChangeID   int64
	Vendor     string
	HeadSHA    string
	State      ReviewState
	Attempts   int // runs that gave no verdict
	RetryAt    time.Time
	LeaseUntil time.Time
	Verdict    Verdict
	Error      string // why the last run gave none
	QueuedAt   time.Time
	DoneAt     time.Time
}

// Decided reports whether the review has a verdict.
func (r Review) Decided() bool { return r.State == ReviewApprove || r.State == ReviewBlock }

// The verdict and its one reading are internal/landverdict's.
type (
	Verdict = landverdict.Verdict
	Finding = landverdict.Finding
	Claim   = landverdict.Claim
	Answer  = landverdict.Answer
	Cannot  = landverdict.Cannot
)

// ErrVerdict is an answer that is not a verdict: the change waits.
var ErrVerdict = landverdict.ErrUnreadable

// ParseVerdict reads a reviewer's answer.
func ParseVerdict(raw []byte) (Verdict, error) { return landverdict.Parse(raw) }

func clean(s string, max int) string { return landverdict.Clean(s, max) }

// ReviewLease is how long a claimed review may take before another run may
// claim it.
const ReviewLease = landverdict.Lease

// retryAfter is when a review that gave no verdict is tried again: a reviewer
// out of quota is asked again and again, never counted as a pass.
func retryAfter(attempts int) time.Duration {
	d := 10 * time.Minute
	for i := 1; i < attempts && d < 2*time.Hour; i++ {
		d *= 2
	}
	return min(d, 2*time.Hour)
}

// reviewOutcome is what a change's reviews say together.
type reviewOutcome int

const (
	reviewsPending reviewOutcome = iota
	reviewsApproved
	reviewsBlocked
)

// judge reads a change's reviews. 🔴 APPROVED NEEDS EVERY VENDOR'S APPROVAL OF
// THIS COMMIT; one missing, still running, failed or about another commit is
// pending. A block is answered once every reviewer has, so the author gets
// both lists in one round — unless the other has already failed to answer.
func judge(c Change, rs []Review) reviewOutcome {
	by := map[string]Review{}
	for _, r := range rs {
		if r.ChangeID == c.ID && r.HeadSHA == c.HeadSHA {
			by[r.Vendor] = r
		}
	}
	approved, blocked, waiting := 0, 0, 0
	for _, v := range Vendors {
		switch r := by[v]; {
		case r.State == ReviewApprove:
			approved++
		case r.State == ReviewBlock:
			blocked++
		case r.Attempts == 0:
			waiting++
		}
	}
	switch {
	case blocked > 0 && waiting == 0:
		return reviewsBlocked
	case approved == len(Vendors):
		return reviewsApproved
	}
	return reviewsPending
}
