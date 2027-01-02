package lander_test

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/lander"
)

// THE REVIEWERS ARE ASKED BESIDE A PULL REQUEST'S OWN TESTS, and what they say
// never stands in for those.

// going is a world where #1 was asked for while its own tests run.
func going(t *testing.T) (*world, *fakeRun) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.gh.runs = nil
	r := w.gh.run(w.gh.prs[1].HeadSHA, "pull_request", w.gh.prs[1].HeadRef)
	w.ask(1)
	w.tick()
	return w, r
}

// both has each reviewer answer, and wants each to have been asked once.
func (w *world) both(claude, codex *lander.Verdict) {
	w.t.Helper()
	if n := w.review(lander.VendorClaude, claude, ""); n != 1 {
		w.t.Fatalf("Claude was asked %d times while the tests run, want once", n)
	}
	if n := w.review(lander.VendorCodex, codex, ""); n != 1 {
		w.t.Fatalf("Codex was asked %d times while the tests run, want once", n)
	}
}

// TestApprovedBeforeItsTestsEndItStillWaitsForThem: two approvals give no place
// in a batch until the pull request's own run is green, however it ends.
func TestApprovedBeforeItsTestsEndItStillWaitsForThem(t *testing.T) {
	t.Run("green", func(t *testing.T) {
		w, r := going(t)
		if c := w.want(1, lander.Waiting); c.WaitingOn != "Its own tests have not finished yet. Two reviewers are reading it." {
			t.Fatalf("waiting on %q", c.WaitingOn)
		}
		w.both(approve(), approve())
		w.tick()
		w.tick()
		if c := w.want(1, lander.Waiting); c.WaitingOn != "Its own tests have not finished yet." {
			t.Fatalf("waiting on %q", c.WaitingOn)
		}
		r.finish("success")
		w.tick()
		w.want(1, lander.InBatch)
		if w.gh.moves != 0 {
			t.Fatal("it landed before its batch was tested")
		}
		w.gh.finishCI()
		w.tick()
		w.want(1, lander.Landed)
	})
	t.Run("red", func(t *testing.T) {
		w, r := going(t)
		w.both(approve(), approve())
		r.finish("failure")
		w.tick()
		if c := w.want(1, lander.Rejected); c.Kind != lander.KindChecks {
			t.Fatalf("%+v", c)
		}
	})
	for name, spoil := range map[string]func(r *fakeRun){
		"cancelled":                 func(r *fakeRun) { r.finish("cancelled") },
		"the required job skipped":  func(r *fakeRun) { r.finish("success"); r.jobs[1].Conclusion = "skipped" },
		"the run is gone from view": func(r *fakeRun) { r.unlisted = true },
	} {
		t.Run(name, func(t *testing.T) {
			w, r := going(t)
			w.both(approve(), approve())
			spoil(r)
			w.tick()
			w.tick()
			w.want(1, lander.Waiting)
		})
	}
}

// TestABlockIsSentBackBeforeTheTestsEnd: the author hears of it at once, and it
// counts as a round like any other.
func TestABlockIsSentBackBeforeTheTestsEnd(t *testing.T) {
	w, _ := going(t)
	w.both(approve(), block())
	w.tick()
	if c := w.want(1, lander.Rejected); c.Kind != lander.KindReview || c.Round != 1 {
		t.Fatalf("%+v", c)
	}
	w.gh.push(1)
	if c := w.ask(1); c.Round != 2 {
		t.Fatalf("the next request is round %d, want 2", c.Round)
	}
}

// TestNoReviewerIsSpentWhereTheTestsSayNothing: not before they have begun, as
// for a change that conflicts, nor when they ended without an answer; and a
// review not begun yet is not handed out once they failed.
func TestNoReviewerIsSpentWhereTheTestsSayNothing(t *testing.T) {
	none := func(t *testing.T, w *world) {
		t.Helper()
		for _, v := range []string{lander.VendorClaude, lander.VendorCodex} {
			if n := w.review(v, approve(), ""); n != 0 {
				t.Fatalf("%s was asked %d times", v, n)
			}
		}
	}
	t.Run("no run yet", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.gh.runs = nil
		w.ask(1)
		w.tick()
		none(t, w)
		if c := w.want(1, lander.Waiting); strings.Contains(c.WaitingOn, "reviewers") {
			t.Fatalf("waiting on %q, and nobody was asked", c.WaitingOn)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.gh.prRun(1, "cancelled")
		w.ask(1)
		w.tick()
		none(t, w)
	})
	t.Run("red before a reviewer began", func(t *testing.T) {
		w, r := going(t)
		r.finish("failure")
		w.tick()
		w.want(1, lander.Rejected)
		none(t, w)
	})
	t.Run("held", func(t *testing.T) {
		w, _ := going(t)
		if err := w.pg.Hold(w.ctx, w.change(1).ID, lander.ByToken, w.now); err != nil {
			t.Fatal(err)
		}
		none(t, w)
	})
}

// TestAPushDuringTheTestsEndsTheReviews: an approval is of one commit, so one
// given while the tests ran is no approval of the next.
func TestAPushDuringTheTestsEndsTheReviews(t *testing.T) {
	w, _ := going(t)
	w.both(approve(), approve())
	w.gh.push(1)
	w.tick()
	w.want(1, lander.Moved)
	w.ask(1)
	w.tick()
	w.tick()
	w.want(1, lander.Waiting)
	w.both(approve(), approve())
	w.tick()
	w.want(1, lander.InBatch)
}

// TestTheOwnersYesToTheChecksWaitsForTheTests: they are not asked about a change
// whose own tests may still turn it back.
func TestTheOwnersYesToTheChecksWaitsForTheTests(t *testing.T) {
	w, r := going(t)
	if _, err := w.pool.Exec(w.ctx, `UPDATE lander_changes SET gate_files = '{ci.yml}' WHERE pr = 1`); err != nil {
		t.Fatal(err)
	}
	w.both(approve(), approve())
	w.tick()
	w.want(1, lander.Waiting)
	r.finish("success")
	w.tick()
	if c := w.want(1, lander.NeedsOwner); c.Kind != lander.KindGate {
		t.Fatalf("%+v", c)
	}
}
