package landreview

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/landverdict"
)

// Queue is the server's side of the reviews.
type Queue interface {
	// Claim takes the next review due for vendor; ok is false for none.
	Claim(ctx context.Context, vendor string) (c landverdict.Claim, ok bool, err error)
	// Finish gives its answer back.
	Finish(ctx context.Context, c landverdict.Claim, a landverdict.Answer) error
}

// ErrNotWanted is Finish's answer for a review that nobody waits for any more:
// something was pushed, the change was taken back, or the setting changed.
var ErrNotWanted = errors.New("that review is not wanted any more")

// Result is what one pass did.
type Result struct {
	Reviewed int `json:"reviewed"`
	// Refused are changes nobody can review as they are.
	Refused int `json:"cannot_be_reviewed,omitempty"`
	// Problems are why reviews got no verdict, or could not be asked for.
	Problems []string `json:"problems,omitempty"`
	// NotWanted are answers that nobody waited for any more.
	NotWanted int `json:"not_wanted_any_more,omitempty"`
	// Waiting are the reviewers whose allowance is used up. That is no fault: the
	// review is due again later.
	Waiting []string `json:"allowance_used_up,omitempty"`
	// GivenBack are reviews this run was stopped in the middle of: the server
	// has them again.
	GivenBack int `json:"given_back,omitempty"`
	// NotReady are the reviewers that cannot run on this machine, and why.
	NotReady []string `json:"not_ready,omitempty"`
}

// Failed reports whether nothing was reviewed because something went wrong.
func (r Result) Failed() bool { return r.Reviewed+r.Refused == 0 && len(r.Problems) > 0 }

// maxPerPass bounds one reviewer's work in one pass.
const maxPerPass = 20

// callLimit bounds one call of the server. A stop does not end one: whether the
// server handed out a review must be known, to give it back.
const callLimit = 30 * time.Second

// Run does every review that is due, the reviewers side by side, and returns when none
// of them has one. One that failed or has nothing due asks again while another works
// (again.go).
func Run(ctx context.Context, q Queue, g Git, reviewers []Reviewer) Result {
	var (
		res Result
		mu  sync.Mutex
		wg  sync.WaitGroup
	)
	note := func(f func()) { mu.Lock(); defer mu.Unlock(); f() }
	// finish reports whether the server took the answer. One it does not want any
	// more is no problem of anyone's.
	finish := func(r Reviewer, what string, c landverdict.Claim, a landverdict.Answer) (taken, ok bool) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callLimit)
		defer cancel()
		err := q.Finish(cctx, c, a)
		switch {
		case errors.Is(err, ErrNotWanted):
			note(func() { res.NotWanted++ })
			return false, true
		case err != nil:
			note(func() { res.Problems = append(res.Problems, fmt.Sprintf("%s: %s: %v", Name(r), what, err)) })
			return false, false
		}
		return true, true
	}
	claim := func(vendor string) (landverdict.Claim, bool, error) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callLimit)
		defer cancel()
		return q.Claim(cctx, vendor)
	}
	var ready []Reviewer
	for _, r := range reviewers {
		// Asked before anything is claimed: a machine that cannot review
		// leaves the review to one that can.
		if err := r.Ready(); err != nil {
			note(func() { res.NotReady = append(res.NotReady, err.Error()) })
			continue
		}
		ready = append(ready, r)
	}
	sh := newShift(len(ready))
	for _, r := range ready {
		wg.Add(1)
		go func() {
			defer wg.Done()
			failed := 0 // in a row
			failure := func(trouble string) (again bool) {
				failed++
				return sh.rest(ctx, failPause(failed, trouble))
			}
			for claims := 0; ; {
				if claims == maxPerPass {
					sh.end() // for all: the next run goes on with what is left
				}
				if ctx.Err() != nil || sh.ended() {
					return
				}
				c, ok, err := claim(r.Vendor)
				if err != nil {
					note(func() {
						res.Problems = append(res.Problems, fmt.Sprintf("%s: ask for a review: %v", Name(r), err))
					})
					if !failure("") {
						return
					}
					continue
				}
				if !ok {
					if !sh.rest(ctx, askEvery) {
						return
					}
					continue
				}
				claims++
				v, err := one(ctx, g, r, c)
				var cannot *landverdict.Cannot
				if errors.As(err, &cannot) {
					// The change's own fault, not the reviewer's: said at once,
					// and the next change is looked at.
					taken, ok := finish(r, "say that a change cannot be reviewed", c, landverdict.Answer{Cannot: cannot})
					if !ok {
						if !failure("") {
							return
						}
						continue
					}
					failed = 0
					if taken {
						note(func() { res.Refused++ })
					}
					continue
				}
				if endedByASignal(err) {
					// Whoever stops this program often stops its children in the
					// same moment (systemd does): let the news get here too.
					select {
					case <-ctx.Done():
					case <-time.After(time.Second):
					}
				}
				if err != nil && ctx.Err() != nil {
					// This run is being stopped: the review is not held until its
					// lease ends, and nothing is said against the reviewer.
					if taken, _ := finish(r, "give its review back", c, landverdict.Answer{Why: "the run that did it was stopped", Stopped: true}); taken {
						note(func() { res.GivenBack++ })
					}
					return
				}
				if err != nil {
					trouble := troubleOf(err)
					note(func() {
						if trouble == landverdict.Allowance {
							if !slices.Contains(res.Waiting, Name(r)) {
								res.Waiting = append(res.Waiting, Name(r))
							}
							return
						}
						res.Problems = append(res.Problems, fmt.Sprintf("%s: %v", Name(r), err))
					})
					// 🔴 NO VERDICT IS SAID AS THAT.
					finish(r, "say why it has no verdict", c, landverdict.Answer{Why: err.Error(), Trouble: trouble})
					// The next one may well end the same way: not at once.
					if !failure(trouble) {
						return
					}
					continue
				}
				taken, ok := finish(r, "give its verdict", c, landverdict.Answer{Verdict: &v})
				if !ok {
					if !failure("") {
						return
					}
					continue
				}
				failed = 0
				if taken {
					note(func() { res.Reviewed++ })
				}
			}
		}()
	}
	wg.Wait()
	return res
}

func one(ctx context.Context, g Git, r Reviewer, c landverdict.Claim) (landverdict.Verdict, error) {
	if c.Vendor != r.Vendor {
		return landverdict.Verdict{}, fmt.Errorf("the server handed it %q's review", c.Vendor)
	}
	dir, err := g.Prepare(ctx, c)
	if err != nil {
		return landverdict.Verdict{}, fmt.Errorf("prepare the change: %w", err)
	}
	defer os.RemoveAll(dir)
	r.Risk = c.Risk
	v, err := r.Review(ctx, dir)
	if !c.Risk {
		v.Risk = nil // an older server reads no answer with it
	}
	return v, err
}

// Text is the result as the job's page shows it. It is the same whenever
// nothing was due, so an idle job writes no new page versions.
func (r Result) Text() string {
	var b strings.Builder
	switch r.Reviewed {
	case 0:
		b.WriteString("No review was finished in the last run.\n")
	case 1:
		b.WriteString("One review was finished in the last run.\n")
	default:
		fmt.Fprintf(&b, "%d reviews were finished in the last run.\n", r.Reviewed)
	}
	if r.Refused > 0 {
		b.WriteString("\nSome changes could not be reviewed as they are. The Lander's page says why.\n")
	}
	if r.NotWanted > 0 {
		b.WriteString("\nWhat was reviewed besides had changed meanwhile, so nobody waited for it any more.\n")
	}
	for _, name := range r.Waiting {
		b.WriteString("\n" + name + "'s allowance is used up for now. It will be asked again.\n")
	}
	if r.GivenBack > 0 {
		b.WriteString("\nThe run was stopped before it was done. What it had begun was given back and will be done later.\n")
	}
	for _, p := range append(append([]string{}, r.NotReady...), r.Problems...) {
		b.WriteString("\n- " + p)
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}
