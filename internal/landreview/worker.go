package landreview

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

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
	// NotReady are the reviewers that cannot run on this machine, and why.
	NotReady []string `json:"not_ready,omitempty"`
}

// maxPerPass bounds one reviewer's work in one pass.
const maxPerPass = 20

// Run does every review that is due, the reviewers side by side, and returns.
func Run(ctx context.Context, q Queue, g Git, reviewers []Reviewer) Result {
	var (
		res Result
		mu  sync.Mutex
		wg  sync.WaitGroup
	)
	note := func(f func()) { mu.Lock(); defer mu.Unlock(); f() }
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
				c, ok, err := q.Claim(ctx, r.Vendor)
				if err != nil {
					note(func() {
						res.Problems = append(res.Problems, fmt.Sprintf("%s: ask for a review: %v", name(r.Vendor), err))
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
					if err := q.Finish(ctx, c, landverdict.Answer{Cannot: cannot}); err != nil {
						note(func() { res.Problems = append(res.Problems, fmt.Sprintf("%s: %v", name(r.Vendor), err)) })
						return
					}
					note(func() { res.Refused++ })
					continue
				}
				if err != nil {
					note(func() { res.Problems = append(res.Problems, fmt.Sprintf("%s: %v", name(r.Vendor), err)) })
					// 🔴 NO VERDICT IS SAID AS THAT. Even when this pass is being
					// stopped the server is told, so the review is not held until
					// its lease ends.
					if ferr := q.Finish(context.WithoutCancel(ctx), c, landverdict.Answer{Why: err.Error()}); ferr != nil {
						note(func() { res.Problems = append(res.Problems, fmt.Sprintf("%s: %v", name(r.Vendor), ferr)) })
					}
					// The next one would most likely end the same way (no
					// allowance left, signed out): leave it for later.
					return
				}
				if err := q.Finish(ctx, c, landverdict.Answer{Verdict: &v}); err != nil {
					note(func() {
						res.Problems = append(res.Problems, fmt.Sprintf("%s: give its verdict: %v", name(r.Vendor), err))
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
	for _, p := range append(append([]string{}, r.NotReady...), r.Problems...) {
		b.WriteString("\n- " + p)
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}
