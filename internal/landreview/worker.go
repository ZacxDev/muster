package landreview

import (
	"context"
	"errors"
	"fmt"
	"os"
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

// Result is what one pass did.
type Result struct {
	Reviewed int `json:"reviewed"`
	// Refused are changes nobody can review as they are.
	Refused int `json:"cannot_be_reviewed,omitempty"`
	// Problems are why reviews got no verdict, or could not be asked for.
	Problems []string `json:"problems,omitempty"`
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

// Run does every review that is due, the reviewers side by side, and returns.
func Run(ctx context.Context, q Queue, g Git, reviewers []Reviewer) Result {
	var (
		res Result
		mu  sync.Mutex
		wg  sync.WaitGroup
	)
	note := func(f func()) { mu.Lock(); defer mu.Unlock(); f() }
	finish := func(c landverdict.Claim, a landverdict.Answer) error {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callLimit)
		defer cancel()
		return q.Finish(cctx, c, a)
	}
	claim := func(vendor string) (landverdict.Claim, bool, error) {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callLimit)
		defer cancel()
		return q.Claim(cctx, vendor)
	}
	for _, r := range reviewers {
		// Asked before anything is claimed: a machine that cannot review
		// leaves the review to one that can.
		if err := r.Ready(); err != nil {
			note(func() { res.NotReady = append(res.NotReady, err.Error()) })
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range maxPerPass {
				if ctx.Err() != nil {
					return
				}
				c, ok, err := claim(r.Vendor)
				if err != nil {
					note(func() {
						res.Problems = append(res.Problems, fmt.Sprintf("%s: ask for a review: %v", Name(r), err))
					})
					return
				}
				if !ok {
					return
				}
				v, err := one(ctx, g, r, c)
				var cannot *landverdict.Cannot
				if errors.As(err, &cannot) {
					// The change's own fault, not the reviewer's: said at once,
					// and the next change is looked at.
					if err := finish(c, landverdict.Answer{Cannot: cannot}); err != nil {
						note(func() { res.Problems = append(res.Problems, fmt.Sprintf("%s: %v", Name(r), err)) })
						return
					}
					note(func() { res.Refused++ })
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
					if ferr := finish(c, landverdict.Answer{Why: "the run that did it was stopped", Stopped: true}); ferr != nil {
						note(func() {
							res.Problems = append(res.Problems, fmt.Sprintf("%s: give its review back: %v", Name(r), ferr))
						})
						return
					}
					note(func() { res.GivenBack++ })
					return
				}
				if err != nil {
					note(func() { res.Problems = append(res.Problems, fmt.Sprintf("%s: %v", Name(r), err)) })
					// 🔴 NO VERDICT IS SAID AS THAT.
					if ferr := finish(c, landverdict.Answer{Why: err.Error(), Trouble: troubleOf(err)}); ferr != nil {
						note(func() { res.Problems = append(res.Problems, fmt.Sprintf("%s: %v", Name(r), ferr)) })
					}
					// The next one would most likely end the same way (no
					// allowance left, signed out): leave it for later.
					return
				}
				if err := finish(c, landverdict.Answer{Verdict: &v}); err != nil {
					note(func() {
						res.Problems = append(res.Problems, fmt.Sprintf("%s: give its verdict: %v", Name(r), err))
					})
					return
				}
				note(func() { res.Reviewed++ })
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
	return r.Review(ctx, dir)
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
	if r.GivenBack > 0 {
		b.WriteString("\nThe run was stopped before it was done. What it had begun was given back and will be done later.\n")
	}
	for _, p := range append(append([]string{}, r.NotReady...), r.Problems...) {
		b.WriteString("\n- " + p)
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}
