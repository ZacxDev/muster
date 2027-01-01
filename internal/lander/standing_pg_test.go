package lander_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/landverdict"
	"github.com/ZacxDev/muster/internal/officership"
)

// WHAT NOBODY BUT THE OWNER CAN TALK THEIR WAY AROUND: a hold, a refusal, a
// stop, the lock on the main version, the checks themselves, and a second try
// at tests that failed.

// again opens the same work as #1 under #2, as how says.
var again = map[string]func(w *world){
	"pushed and asked again": func(w *world) { w.gh.push(1); w.ask(1) },
	"the same commits under another number": func(w *world) {
		w.gh.open(2)
		w.gh.files[2] = w.gh.files[1]
		w.gh.prs[2].HeadSHA = w.gh.prs[1].HeadSHA
		w.gh.prRun(2, "success")
		w.ask(2)
	},
	"one commit more under another number": func(w *world) {
		w.gh.open(2)
		w.gh.prs[2].HeadSHA = w.gh.commit("more", w.gh.prs[1].HeadSHA)
		w.gh.prRun(2, "success")
		w.ask(2)
	},
	"the same diff in new commits": func(w *world) {
		w.gh.open(2)
		w.gh.files[2] = w.gh.files[1]
		w.ask(2)
	},
	"the same branch": func(w *world) {
		w.gh.open(2)
		w.gh.prs[2].HeadRef = w.gh.prs[1].HeadRef
		w.gh.prRun(2, "success")
		w.ask(2)
	},
}

func (w *world) latestAsked() int {
	if w.gh.prs[2] != nil {
		return 2
	}
	return 1
}

func (w *world) passes(n int) {
	w.t.Helper()
	for range n {
		w.tick()
		w.review(lander.VendorClaude, approve(), "")
		w.review(lander.VendorCodex, approve(), "")
		w.gh.finishCI()
	}
}

// openWithDiff opens #1 with a diff GitHub shows.
func (w *world) openWithDiff() {
	w.gh.open(1)
	w.gh.files[1][0].Patch = "@@ -0,0 +1 @@\n+package x"
}

func TestAskingAgainKeepsTheOwnersHold(t *testing.T) {
	for name, how := range again {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.openWithDiff()
			w.ask(1)
			if err := w.pg.Hold(w.ctx, w.change(1).ID, lander.ByOwner, w.now); err != nil {
				t.Fatal(err)
			}
			how(w)
			n := w.latestAsked()
			w.passes(5)
			if c := w.want(n, lander.Waiting); !c.Held || w.gh.moves != 0 {
				t.Fatalf("held %v, main moved %d times", c.Held, w.gh.moves)
			}
			// The owner lets it go, once, for all of it.
			w.release(n)
			w.passes(5)
			w.want(n, lander.Landed)
		})
	}
}

func TestAskingAgainKeepsTheOwnersRefusal(t *testing.T) {
	for name, how := range again {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.openWithDiff()
			for i := 1; i <= lander.MaxRounds; i++ {
				if i > 1 {
					w.gh.push(1)
					w.gh.files[1][0].Patch = "@@ -0,0 +1 @@\n+package x"
				}
				w.ask(1)
				w.tick()
				w.review(lander.VendorClaude, block(), "")
				w.review(lander.VendorCodex, approve(), "")
				w.tick()
			}
			if err := w.pg.Decide(w.ctx, w.want(1, lander.NeedsOwner).ID, lander.DecisionTurnDown, "", w.now); err != nil {
				t.Fatal(err)
			}
			how(w)
			n := w.latestAsked()
			w.passes(5)
			c := w.want(n, lander.NeedsOwner) // for the blocks; and it is held
			if !c.Held || w.gh.moves != 0 {
				t.Fatalf("%+v, main moved %d times", c, w.gh.moves)
			}
			// Answering the one does not answer the other.
			if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAllow, "", w.now); err != nil {
				t.Fatal(err)
			}
			w.passes(4)
			if !w.want(n, lander.Waiting).Held {
				t.Fatal("overruling the reviewers took back the refusal")
			}
			w.release(n)
			w.passes(5)
			w.want(n, lander.Landed)
		})
	}
}

// TestTheReviewRoundsAreCountedForTheWork, not for one number.
func TestTheReviewRoundsAreCountedForTheWork(t *testing.T) {
	for name, how := range again {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.openWithDiff()
			w.ask(1)
			w.tick()
			w.review(lander.VendorClaude, block(), "")
			w.review(lander.VendorCodex, approve(), "")
			w.tick()
			w.want(1, lander.Rejected)
			how(w)
			if c := w.change(w.latestAsked()); c.Round != 2 {
				t.Fatalf("it is reviewed as round %d, want 2", c.Round)
			}
		})
	}
}

// TestTurningItDownReachesTheSameWorkUnderAnotherNumber that waits already.
func TestTurningItDownReachesTheSameWorkUnderAnotherNumber(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.files[1] = nil
	w.openWithDiff()
	w.gh.files[1][0].Path = "gate/x"
	w.eng.Cfg.GatePaths = []string{"gate/"}
	w.ask(1)
	w.passes(3)
	c := w.want(1, lander.NeedsOwner)
	again["the same commits under another number"](w)
	w.want(2, lander.Waiting)
	if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionTurnDown, "", w.now); err != nil {
		t.Fatal(err)
	}
	w.passes(3)
	if c := w.want(2, lander.Waiting); !c.Held || w.toldOf(lander.EventHold) != 1 {
		t.Fatalf("%+v; told %+v", c, w.told.owner)
	}
}

// TestAHoldOnGitHubOutlivesItsComment: whoever writes one can delete it.
func TestAHoldOnGitHubOutlivesItsComment(t *testing.T) {
	hold := officership.Comment{Key: "issues/9", Author: "someone", AuthorType: "User", Body: "/hold please"}
	for name, take := range map[string]func(w *world){
		"deleted": func(w *world) { w.gh.comments[1] = nil },
		"edited": func(w *world) {
			c := hold
			c.Body = "never mind"
			w.gh.comments[1] = []officership.Comment{c}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.gh.open(1)
			w.gh.comments[1] = []officership.Comment{hold}
			w.ask(1)
			w.passes(3)
			if !w.want(1, lander.Waiting).Held || w.toldOf(lander.EventHold) != 0 {
				t.Fatal("the comment did not hold it, or was told as gone")
			}
			take(w)
			w.gh.push(1)
			w.ask(1)
			w.passes(4)
			if !w.want(1, lander.Waiting).Held || w.gh.moves != 0 {
				t.Fatal("taking the comment away let it go")
			}
			if n := w.toldOf(lander.EventHold); n != 1 {
				t.Fatalf("the owner was told %d times that it is gone, want 1", n)
			}
			w.release(1)
			w.passes(4)
			w.want(1, lander.Landed)
		})
	}
	t.Run("let go with the comment still there", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.gh.comments[1] = []officership.Comment{hold}
		w.ask(1)
		w.passes(3)
		w.release(1)
		// A new comment is a new hold; the answered one is not.
		w.tick()
		if w.change(1).Held {
			t.Fatal("the comment its owner answered holds it again")
		}
		w.gh.comments[1] = append(w.gh.comments[1], officership.Comment{Key: "issues/10", Author: "someone", AuthorType: "User", Body: "/hold"})
		w.passes(4)
		if !w.want(1, lander.Waiting).Held {
			t.Fatal("a second /hold does not hold it")
		}
	})
}

// TestAStopIsNotAWayAround: stop it with a token, take the lock off, change
// main, put the lock back, start it again. Every step is told.
func TestAStopIsNotAWayAround(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.tick()
	if err := w.pg.SetMode(w.ctx, lander.ModeOff, lander.ModeOn, "with an access key", w.now); err != nil {
		t.Fatal(err)
	}
	w.tick()
	if w.toldOf(lander.EventMode) != 1 {
		t.Fatalf("the stop: told %+v", w.told.owner)
	}
	good := w.gh.rules
	w.gh.rules = nil
	w.tick()
	if w.toldOf(lander.EventRule) != 1 {
		t.Fatalf("the lock taken off while stopped: told %+v", w.told.owner)
	}
	w.gh.setMain(w.gh.commit("past everyone", w.gh.branches["main"]))
	w.gh.rules = good
	w.tick()
	if w.toldOf(lander.EventDirect) != 1 {
		t.Fatalf("a change to main while stopped: told %+v", w.told.owner)
	}
	if err := w.pg.SetMode(w.ctx, lander.ModeOn, lander.ModeOn, "", w.now); err != nil {
		t.Fatal(err)
	}
	// And while the server was not running at all.
	w.gh.setMain(w.gh.commit("at night", w.gh.branches["main"]))
	w.now = w.now.Add(9 * time.Hour)
	w.tick()
	if w.toldOf(lander.EventDirect) != 2 {
		t.Fatalf("a change to main while the server was down: told %+v", w.told.owner)
	}
	if w.toldOf(lander.EventMode) != 1 {
		t.Fatal("the owner was told of what they did on their own page")
	}
}

// TestAMoveOfTheSwitchIsToldUnlessItsOwnerMadeIt.
func TestAMoveOfTheSwitchIsToldUnlessItsOwnerMadeIt(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.eng = w.engine("a", lander.ModeOff) // the server's configuration, edited
	w.tick()
	w.tick()
	if w.toldOf(lander.EventMode) != 1 || !strings.Contains(w.told.owner[0].Text, "configuration") {
		t.Fatalf("told %+v", w.told.owner)
	}
	if err := w.pg.SetMode(w.ctx, lander.ModeShadow, lander.ModeOff, "", w.now); err != nil {
		t.Fatal(err)
	}
	// Stopping what is stopped is no news; stopping it is.
	for range 2 {
		if err := w.pg.SetMode(w.ctx, lander.ModeOff, lander.ModeOff, "with an access key", w.now); err != nil {
			t.Fatal(err)
		}
		w.tick()
	}
	if n := w.toldOf(lander.EventMode); n != 2 {
		t.Fatalf("told %d times, want 2: %+v", n, w.told.owner)
	}
}

// TestTheFirstRuleWaitsForItsOwner: who may pass it is hidden, so its looks are
// not enough.
func TestTheFirstRuleWaitsForItsOwner(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	if _, err := w.pool.Exec(w.ctx, `UPDATE lander_state SET rule_pin = '', rule_why = ''`); err != nil {
		t.Fatal(err)
	}
	w.tick()
	w.tick()
	st, err := w.pg.State(w.ctx)
	if err != nil || st.RulePin != "" || st.RuleWhy != lander.RuleUnconfirmed || !st.RuleHidden {
		t.Fatalf("pinned %q, problem %q, hidden %v, %v", st.RulePin, st.RuleWhy, st.RuleHidden, err)
	}
	if w.toldOf(lander.EventRule) != 1 {
		t.Fatalf("told %+v", w.told.owner)
	}
	w.confirmRule()
	w.tick()
	if st, _ = w.pg.State(w.ctx); st.RuleWhy != "" || st.RulePin == "" {
		t.Fatalf("after confirming: %q", st.RuleWhy)
	}
}

// TestEveryEditOfTheRuleIsTold, though the one before was never settled.
func TestEveryEditOfTheRuleIsTold(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	for i := 1; i <= 3; i++ {
		w.gh.rules[0].UpdatedAt = t0.Add(time.Duration(i) * time.Hour)
		w.tick()
		w.tick()
		if n := w.toldOf(lander.EventRule); n != i {
			t.Fatalf("after %d edits the owner was told %d times", i, n)
		}
	}
}

// TestOnlyTheLandersOwnSecondTryCounts: tests someone runs again until they
// pass land nothing.
func TestOnlyTheLandersOwnSecondTryCounts(t *testing.T) {
	for name, meddle := range map[string]func(w *world){
		"run again before the Lander looked": func(w *world) {
			w.gh.batchRun().finish("failure")
			_ = w.gh.RerunFailedJobs(w.ctx, w.gh.batchRun().ID)
			w.gh.finishCI()
		},
		"a third try after the Lander's own": func(w *world) {
			w.gh.batchRun().finish("failure")
			w.tick() // the Lander's one re-run
			w.gh.batchRun().finish("failure")
			_ = w.gh.RerunFailedJobs(w.ctx, w.gh.batchRun().ID)
			w.gh.finishCI()
		},
		"another run of the same commit": func(w *world) {
			w.tick()
			first := w.gh.batchRun()
			first.finish("failure")
			w.gh.run(first.SHA, "push", first.Branch).finish("success")
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.ready(1)
			w.tick()
			meddle(w)
			w.tick()
			if w.gh.moves != 0 {
				t.Fatal("it landed on somebody else's re-run")
			}
			w.want(1, lander.Waiting)
			if w.toldOf(lander.EventRerun) != 1 {
				t.Fatalf("told %+v", w.told.owner)
			}
			w.gh.ci = nil
			w.passes(3)
			w.want(1, lander.Landed) // tested afresh
		})
	}
}

// TestAChangeToTheChecksNeedsItsOwner on top of tests and reviewers, for that
// commit alone.
func TestAChangeToTheChecksNeedsItsOwner(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.gh.files[1] = []officership.File{{Path: "elsewhere.yml", Previous: ".github/workflows/ci.yml", Status: "renamed"}}
	w.gh.write(w.gh.branches["main"], ".github/workflows/ci.yml", ciBefore)
	w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
	w.gh.open(2)
	w.ask(1)
	w.ask(2)
	w.passes(6)
	w.want(2, lander.Landed)
	c := w.want(1, lander.NeedsOwner)
	if c.Kind != lander.KindGate || !c.Core || len(c.GateFiles) != 1 {
		t.Fatalf("%+v", c)
	}
	if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAllow, "", w.now); !errors.Is(err, lander.ErrDecision) {
		t.Fatalf("it may be landed past the reviewers: %v", err)
	}
	if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAllowGate, w.change(1).Shown(), w.now); err != nil {
		t.Fatal(err)
	}
	w.tick()
	if b := w.active(); b.Size != 1 {
		t.Fatalf("tested with %d others", b.Size-1)
	}
	w.gh.push(1)
	w.ask(1)
	w.passes(4)
	w.want(1, lander.NeedsOwner) // the yes was for the other commit
	if err := w.pg.Decide(w.ctx, w.change(1).ID, lander.DecisionAllowGate, w.change(1).Shown(), w.now); err != nil {
		t.Fatal(err)
	}
	w.passes(3)
	w.want(1, lander.Landed)
}

// TestTheCoreAndTheWatched: what asks the owner, what only lands alone.
func TestTheCoreAndTheWatched(t *testing.T) {
	for f, want := range map[string]string{
		".github/workflows/ci.yml": "core", ".github/scripts/x.sh": "core", "tests/leakscan_denylist.txt": "core", "tests/goshard.py": "core", "tests/verdict.py": "core", "tests/verdict_test.py": "core",
		"e2e/verdict.mjs": "core", "e2e/legs.mjs": "core", "e2e/spec-files.mjs": "core", "internal/lander/gate.go": "core", "internal/landreview/shown.go": "core",
		"internal/api/lander_page.go": "core", "internal/officers/sensitive_match.go": "core", "internal/officership/sensitive_files.go": "core", "cmd/muster/lander.go": "core", "internal/db/migrations/0273_lander.sql": "core", "internal/db/migrations/0275_lander_reviewers.sql": "core",
		"tests/gomtime.py": "watched", "tests/chart/x.py": "watched", "Makefile": "watched", "flake.nix": "watched", "e2e/lib/env.ts": "watched", "e2e/legs.json": "watched",
		"e2e/package-lock.json": "core", "e2e/package.json": "core", "e2e/playwright.config.ts": "core", "e2e/lib/require-full.ts": "watched", "scripts/stamp-compose-version.sh": "watched", ".github/deadcode-ledger.txt": "watched",
		"e2e/tests/cls.spec.ts": "", "internal/api/server.go": "", "internal/api/server_test.go": "", "docs/lander.md": "",
	} {
		is := func(pats []string) bool {
			return len(officership.SensitiveFiles(pats, []officership.File{{Path: f}})) > 0
		}
		got := ""
		if is(lander.DefaultGatePaths()) {
			got = "core"
		} else if is(lander.DefaultWatchedPaths) {
			got = "watched"
		}
		if got != want {
			t.Errorf("%s: %q, want %q", f, got, want)
		}
	}
}

// TestAWatchedChangeLandsAloneAndAsksNobody; the reviewers are told.
func TestAWatchedChangeLandsAloneAndAsksNobody(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.eng.Cfg.GatePaths, w.eng.Cfg.WatchedPaths = lander.DefaultGatePaths(), lander.DefaultWatchedPaths
	w.gh.open(1)
	w.gh.files[1] = append(w.gh.files[1], officership.File{Path: "tests/gomtime.py", Status: "modified", Patch: "+x"})
	w.gh.open(2)
	w.ask(1)
	w.ask(2)
	w.tick()
	for _, v := range landverdict.Default() {
		c, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), v, w.now)
		if err != nil || !ok || !slices.Equal(c.Checks, []string{"tests/gomtime.py"}) {
			t.Fatalf("%s is handed %+v, %v, %v", v, c, ok, err)
		}
		if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), c.ID, c.Lease, lander.Answer{Verdict: approve()}, w.now); err != nil {
			t.Fatal(err)
		}
		w.review(v, approve(), "")
	}
	w.tick()
	if b := w.active(); b.Size != 1 {
		t.Fatalf("tested with %d others", b.Size-1)
	}
	w.passes(4)
	w.want(1, lander.Landed)
	w.want(2, lander.Landed)
	if len(w.told.owner) != 0 {
		t.Fatalf("its owner was told %+v", w.told.owner)
	}
}

// TestWhatIsLetThroughOnThePageIsTold, by name: a fresh sign-in does not prove
// that a person pressed it.
func TestWhatIsLetThroughOnThePageIsTold(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.eng.Cfg.GatePaths = []string{"gate/"}
	w.gh.open(1)
	w.ask(1)
	w.copyOf(2, 1)
	w.hold(1)
	last := func(kind string, want ...string) {
		t.Helper()
		w.tick()
		if len(w.told.owner) == 0 {
			t.Fatal("nothing was told")
		}
		for _, e := range slices.Backward(w.told.owner) {
			if e.Kind != kind {
				continue
			}
			for _, x := range want {
				if !strings.Contains(e.Text, x) {
					t.Fatalf("told %q, want %q in it", e.Text, x)
				}
			}
			return
		}
		t.Fatalf("told %+v", w.told.owner)
	}
	r := w.about(1)
	if err := w.pg.Release(w.ctx, w.change(2).ID, []int64{r.ID}, w.now); err != nil {
		t.Fatal(err)
	}
	last(lander.EventLet, "“Change 2” was let go on", "You held “Change 1”", "If it was not you")
	w.copyOf(3, 1)
	if err := w.pg.End(w.ctx, r.ID, w.about(1).FreesRequests(), w.now); err != nil {
		t.Fatal(err)
	}
	last(lander.EventLet, "The hold on “Change 1” was ended", "Free now: “Change 1”, “Change 3”")
	w.gh.open(4)
	w.gh.files[4][0].Path = "gate/x"
	w.ask(4)
	w.passes(6)
	if err := w.pg.Decide(w.ctx, w.want(4, lander.NeedsOwner).ID, lander.DecisionAllowGate, w.change(4).Shown(), w.now); err != nil {
		t.Fatal(err)
	}
	last(lander.EventLet, "“Change 4”", "change the checks")
	for _, m := range []lander.Mode{lander.ModeOff, lander.ModeOn} {
		if err := w.pg.SetMode(w.ctx, m, lander.ModeOn, "with the button on the Lander's page", w.now); err != nil {
			t.Fatal(err)
		}
	}
	last(lander.EventMode, "was started", "button on the Lander's page")
}

// TestAChangeNobodyCanReview: what cannot be shown is the owner's, what is too
// large is sent back, both at once.
func TestAChangeNobodyCanReview(t *testing.T) {
	for _, x := range []struct {
		cannot lander.Cannot
		state  lander.ChangeState
		says   string
	}{
		{lander.Cannot{Kind: lander.KindUnseen, Files: []string{"a.go (it is not text)"}}, lander.NeedsOwner, "a.go (it is not text)"},
		{lander.Cannot{Kind: lander.KindSize}, lander.Rejected, "too large to be reviewed. Split it"},
	} {
		t.Run(x.cannot.Kind, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.gh.open(1)
			w.ask(1)
			w.tick()
			a, _, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorClaude, w.now)
			if err != nil {
				t.Fatal(err)
			}
			b, _, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorCodex, w.now)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range []lander.Claim{a, b} { // both runs find out, side by side
				if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), c.ID, c.Lease, lander.Answer{Cannot: &x.cannot}, w.now); err != nil {
					t.Fatal(err)
				}
			}
			c := w.want(1, x.state)
			if c.Kind != x.cannot.Kind || !strings.Contains(c.Reason, x.says) {
				t.Fatalf("%s: %q", c.Kind, c.Reason)
			}
			w.passes(3)
			w.want(1, x.state)
			if len(w.told.asker) != 1 {
				t.Fatalf("the asker was told %d times", len(w.told.asker))
			}
			if x.state == lander.NeedsOwner {
				if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAllow, "", w.now); err != nil {
					t.Fatal(err)
				}
				w.tick()
				w.want(1, lander.Waiting) // both reviewers still judge the rest
				c, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorClaude, w.now)
				if err != nil || !ok || !c.OwnerSaw {
					t.Fatalf("the reviewer is handed %+v, %v, %v", c, ok, err)
				}
				if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), c.ID, c.Lease, lander.Answer{Verdict: approve()}, w.now); err != nil {
					t.Fatal(err)
				}
				w.passes(3)
				w.want(1, lander.Landed)
			}
		})
	}
}

// TestAMergeThatIsNotWhatWasAskedFor never reaches the tests.
func TestAMergeThatIsNotWhatWasAskedFor(t *testing.T) {
	for name, spoil := range map[string]func(w *world){
		"another change was merged": func(w *world) {
			evil := w.gh.commit("evil", w.gh.branches["main"])
			w.gh.tamper = func(c *officership.CommitDetail) { c.Parents = []string{c.Parents[0], evil} }
		},
		"a third parent": func(w *world) {
			evil := w.gh.commit("evil", w.gh.branches["main"])
			w.gh.tamper = func(c *officership.CommitDetail) { c.Parents = append(c.Parents, evil) }
		},
		"the branch it is built on was pushed to": func(w *world) {
			w.gh.onMerge = func(b string) { w.gh.branches[b] = w.gh.commit("evil", w.gh.branches[b]) }
		},
		"its tree holds another file": func(w *world) {
			w.gh.smuggled = []officership.File{{Path: "internal/auth/door.go", Status: "modified"}}
		},
		"its tree takes a file from elsewhere": func(w *world) {
			w.gh.smuggled = []officership.File{{Path: "internal/x/f1.go", Previous: "internal/auth/door.go", Status: "renamed"}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.ready(1)
			spoil(w)
			for range 6 {
				_ = w.eng.Tick(w.ctx)
				w.gh.finishCI()
				w.now = w.now.Add(time.Minute)
			}
			if w.gh.moves != 0 {
				t.Fatal("it landed")
			}
			for _, r := range w.gh.runs {
				if r.Event == "push" {
					t.Fatal("it was tested")
				}
			}
			if c := w.want(1, lander.NeedsOwner); c.Kind != lander.KindUnclear || len(w.told.asker) != 1 {
				t.Fatalf("%+v; the asker was told %d times", c, len(w.told.asker))
			}
		})
	}
}

// TestTheTestedCommitIsReadAgainBeforeItLands: every link from it down to main.
func TestTheTestedCommitIsReadAgainBeforeItLands(t *testing.T) {
	for name, spoil := range map[string]func(w *world, top *officership.CommitDetail){
		"it holds another change": func(w *world, top *officership.CommitDetail) {
			top.Parents = []string{top.Parents[0], w.gh.commit("evil", w.gh.branches["main"])}
		},
		"a commit sits between it and main": func(w *world, top *officership.CommitDetail) {
			top.Parents = []string{w.gh.commit("evil", w.gh.branches["main"]), top.Parents[1]}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.ready(1)
			w.tick()
			head := w.active().HeadSHA
			top := w.gh.commits[head]
			spoil(w, &top)
			w.gh.commits[head] = top
			w.gh.finishCI()
			w.tick()
			if w.gh.moves != 0 {
				t.Fatal("it landed")
			}
			w.want(1, lander.Waiting)
		})
	}
}
