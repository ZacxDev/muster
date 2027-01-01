package lander_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/landverdict"
)

// THE TWO REVIEWS, as the queue and its tables treat them.

// TestBothReviewersMustApproveThisCommit.
func TestBothReviewersMustApproveThisCommit(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.tick()
	w.review(lander.VendorClaude, approve(), "")
	w.tick()
	w.want(1, lander.Waiting) // one is not two
	w.review(lander.VendorCodex, approve(), "")
	w.tick()
	w.want(1, lander.InBatch)
}

// TestAReviewerWithNoVerdictMakesTheChangeWait: out of quota, a timeout, an
// answer nobody can read. It is asked again later, and in the end its owner is
// told; it is never a pass.
func TestAReviewerWithNoVerdictMakesTheChangeWait(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.tick()
	w.review(lander.VendorClaude, approve(), "")
	if n := w.review(lander.VendorCodex, nil, "usage limit reached"); n != 1 {
		t.Fatalf("it was handed out %d times at once, want 1", n)
	}
	w.tick()
	if c := w.want(1, lander.Waiting); !strings.Contains(c.WaitingOn, "could not answer") {
		t.Fatalf("waiting on %q", c.WaitingOn)
	}
	for range 40 {
		w.now = w.now.Add(20 * time.Minute)
		w.tick()
		w.review(lander.VendorCodex, nil, "usage limit reached")
	}
	w.want(1, lander.Waiting)
	if w.gh.moves != 0 {
		t.Fatal("it landed with one approval")
	}
	if n := len(w.told.owner); n != 1 && n != 2 { // once a day; the 14 hours may cross midnight
		t.Fatalf("the owner was told %d times: %+v", n, w.told.owner)
	}
	if !strings.Contains(w.told.owner[0].Text, "Codex") {
		t.Fatalf("told %q", w.told.owner[0].Text)
	}
	w.now = w.now.Add(3 * time.Hour)
	w.review(lander.VendorCodex, approve(), "")
	w.tick()
	w.want(1, lander.InBatch)
}

// TestOneApprovalAndOneBlockSendsItBack, whichever vendor blocks; the last time it
// is the owner's, and a request after that is not reviewed at all.
func TestOneApprovalAndOneBlockSendsItBack(t *testing.T) {
	for _, blocker := range landverdict.Default() {
		t.Run(blocker, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.gh.open(1)
			round := func() {
				w.ask(1)
				w.tick()
				for _, v := range landverdict.Default() {
					verdict := approve()
					if v == blocker {
						verdict = block()
					}
					if n := w.review(v, verdict, ""); n != 1 {
						t.Fatalf("%s was asked %d times", v, n)
					}
				}
				w.tick()
			}
			round()
			if c := w.want(1, lander.Rejected); c.Kind != lander.KindReview || c.Round != 1 {
				t.Fatalf("%+v", c)
			}
			for n := 2; n <= lander.MaxRounds; n++ {
				w.want(1, lander.Rejected)
				w.gh.push(1)
				round()
			}
			c := w.want(1, lander.NeedsOwner)
			if len(w.told.owner) != 1 || w.told.owner[0].Kind != lander.EventOwner {
				t.Fatalf("the owner was told %+v", w.told.owner)
			}
			// Pushing again does not buy another review.
			w.gh.push(1)
			w.ask(1)
			w.tick()
			c = w.want(1, lander.NeedsOwner)
			if n := w.review(lander.VendorClaude, approve(), ""); n != 0 {
				t.Fatalf("one more round was reviewed %d times", n)
			}
			// The owner lets it through: the tests still decide.
			if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAllow, "", w.now); err != nil {
				t.Fatal(err)
			}
			w.gh.ci = func([]string, int) string { return "failure" }
			for range 5 {
				w.tick()
				w.gh.finishCI()
			}
			w.want(1, lander.Rejected)
			if w.gh.moves != 0 {
				t.Fatal("the owner's word landed a red change")
			}
			// The owner's word was for that commit alone.
			w.gh.push(1)
			w.gh.ci = nil
			w.ask(1)
			for range 4 {
				w.tick()
				w.gh.finishCI()
			}
			w.want(1, lander.Waiting)
		})
	}
}

// TestABlockWaitsForTheOtherReviewer, so the author gets both lists at once —
// unless the other one cannot answer.
func TestABlockWaitsForTheOtherReviewer(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.tick()
	w.review(lander.VendorClaude, block(), "")
	w.tick()
	w.want(1, lander.Waiting)
	w.review(lander.VendorCodex, nil, "timeout")
	w.tick()
	w.want(1, lander.Rejected)
}

// TestAReviewIsAnsweredOnlyByTheRunThatHoldsIt: another secret, a run whose
// lease was handed to the next one, a second answer, and a change that ended.
func TestAReviewIsAnsweredOnlyByTheRunThatHoldsIt(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.tick()
	first, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorClaude, w.now)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	finish := func(id int64, lease string) error {
		return w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), id, lease, lander.Answer{Verdict: approve()}, w.now)
	}
	if err := finish(first.ID, strings.Repeat("0", 64)); !errors.Is(err, lander.ErrStale) {
		t.Fatalf("a guessed lease: %v", err)
	}
	if _, ok, _ := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorClaude, w.now); ok {
		t.Fatal("one review was handed out twice")
	}
	w.now = w.now.Add(lander.ReviewLease + time.Second)
	second, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorClaude, w.now)
	if !ok || err != nil || second.ID != first.ID {
		t.Fatal(second, ok, err)
	}
	if err := finish(first.ID, first.Lease); !errors.Is(err, lander.ErrStale) {
		t.Fatalf("the run that lost its lease: %v", err)
	}
	if err := finish(second.ID, second.Lease); err != nil {
		t.Fatal(err)
	}
	if err := finish(second.ID, second.Lease); !errors.Is(err, lander.ErrStale) {
		t.Fatalf("a second answer: %v", err)
	}
	codex, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorCodex, w.now)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := w.pg.Withdraw(w.ctx, w.change(1).ID, w.now); err != nil {
		t.Fatal(err)
	}
	if err := finish(codex.ID, codex.Lease); !errors.Is(err, lander.ErrStale) {
		t.Fatalf("an answer for a change that ended: %v", err)
	}
}

// TestAClaimSaysNothingAboutWhose: the claim is all a review run ever hears
// from the server.
func TestAClaimSaysNothingAboutWhose(t *testing.T) {
	b, _ := json.Marshal(lander.Claim{ID: 1, Lease: "l", Vendor: "codex", Repo: testRepo, Base: "main", HeadSHA: "abc"})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if want := []string{"base", "head_sha", "id", "lease", "repo", "vendor"}; !slices.Equal(keys, want) {
		t.Fatalf("a claim carries %v, want only %v", keys, want)
	}
}

// TestAnAnswerThatIsNotAVerdict is refused, never read as one.
func TestAnAnswerThatIsNotAVerdict(t *testing.T) {
	finding := `{"file":"a.go","line":1,"blocking":true,"scenario":"s","evidence":"e"}`
	for name, raw := range map[string]string{
		"nothing":                            ``,
		"prose":                              `I approve this change.`,
		"prose around it":                    `{"verdict":"approve","summary":"ok","findings":[]} and more`,
		"two of them":                        `{"verdict":"block","summary":"x","findings":[` + finding + `]}{"verdict":"approve","summary":"ok","findings":[]}`,
		"another word":                       `{"verdict":"lgtm","summary":"ok","findings":[]}`,
		"no verdict":                         `{"summary":"ok","findings":[]}`,
		"no summary":                         `{"verdict":"approve","findings":[]}`,
		"a field of its own":                 `{"verdict":"approve","summary":"ok","findings":[],"merge":true}`,
		"approves with a blocking finding":   `{"verdict":"approve","summary":"ok","findings":[` + finding + `]}`,
		"blocks for nothing":                 `{"verdict":"block","summary":"no","findings":[]}`,
		"blocks without saying how it fails": `{"verdict":"block","summary":"no","findings":[{"file":"a.go","line":1,"blocking":true,"scenario":"","evidence":"e"}]}`,
		"blocks without evidence":            `{"verdict":"block","summary":"no","findings":[{"file":"a.go","line":1,"blocking":true,"scenario":"s","evidence":" "}]}`,
		"too long":                           `{"verdict":"approve","summary":"` + strings.Repeat("a", landverdict.MaxBytes) + `","findings":[]}`,
	} {
		if v, err := lander.ParseVerdict([]byte(raw)); !errors.Is(err, lander.ErrVerdict) {
			t.Errorf("%s: read as %+v, %v", name, v, err)
		}
	}
	for _, raw := range []string{`{"verdict":"approve","summary":"ok","findings":[]}`, `{"verdict":"block","summary":"no","findings":[` + finding + `]}`} {
		if _, err := lander.ParseVerdict([]byte(raw)); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if !json.Valid([]byte(landverdict.Schema)) {
		t.Fatal("the schema the reviewers are given is not JSON")
	}
}
