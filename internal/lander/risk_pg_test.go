package lander_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
)

// WHICH CHANGES TO THE CHECKS REACH THEIR OWNER (risk.go), through the queue and
// its tables.

const (
	checkFile = "tests/goshard.py"
	ciBefore  = "on: [push]\njobs:\n  a:\n    permissions: {contents: read}\n    steps: [{run: go test}]\n"
)

// gateWorld is a world where #1 changes a file of the checks, its own tests green
// and both reviewers asked.
func gateWorld(t *testing.T) *world {
	w := newWorld(t, lander.ModeOn)
	w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
	w.gh.open(1)
	w.gh.files[1] = []officership.File{{Path: checkFile, Status: "modified", Patch: "+faster"}}
	w.ask(1)
	w.tick()
	return w
}

// calls is an approval that calls the change to the checks answer.
func calls(answer, why string) *lander.Verdict {
	v, err := lander.ParseVerdict([]byte(`{"verdict":"approve","summary":"fine","findings":[],"risk":{"answer":"` + answer + `","why":"` + why + `"}}`))
	if err != nil {
		panic(err)
	}
	return &v
}

func routine() *lander.Verdict { return calls("routine", "It only runs the same tests faster.") }

func (w *world) answers(claude, codex *lander.Verdict) {
	w.review(lander.VendorClaude, claude, "")
	w.review(lander.VendorCodex, codex, "")
}

// asked wants #1 to need its owner's yes for a reason that says why, told to them
// once, and main untouched.
func (w *world) asked(why string) lander.Change {
	w.t.Helper()
	w.land()
	c := w.want(1, lander.NeedsOwner)
	if c.Kind != lander.KindGate || !strings.Contains(c.Reason, why) {
		w.t.Fatalf("asked as %s: %q, want %q", c.Kind, c.Reason, why)
	}
	if w.gh.moves != 0 {
		w.t.Fatal("it landed")
	}
	if w.says(lander.EventOwner, why) != 1 {
		w.t.Fatalf("its owner was told %+v, want once why", w.told.owner)
	}
	return c
}

// TestARoutineChangeToTheChecksLandsWithoutItsOwner, by itself, with both
// reviewers asked what it is; and it says afterwards that it went so.
func TestARoutineChangeToTheChecksLandsWithoutItsOwner(t *testing.T) {
	w := gateWorld(t)
	for _, v := range []string{lander.VendorClaude, lander.VendorCodex} {
		c, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), v, w.now)
		if !ok || err != nil || !c.Risk {
			t.Fatalf("%s is handed %+v, %v, %v; want the question too", v, c, ok, err)
		}
		if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), c.ID, c.Lease, lander.Answer{Verdict: routine()}, w.now); err != nil {
			t.Fatal(err)
		}
	}
	w.land()
	c := w.want(1, lander.Landed)
	if !c.Core || c.GateAllowed || !c.RoutineGate() {
		t.Fatalf("it landed as %+v", c)
	}
	if len(w.told.owner) != 0 {
		t.Fatalf("its owner was told %+v", w.told.owner)
	}
	// A change that touches no check is not asked about, nor marked.
	w.gh.open(2)
	w.ask(2)
	w.tick()
	got, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorClaude, w.now)
	if !ok || err != nil || got.Risk {
		t.Fatalf("handed %+v, %v, %v", got, ok, err)
	}
	if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), got.ID, got.Lease, lander.Answer{Verdict: calls("sensitive", "x")}, w.now); err != nil {
		t.Fatal(err)
	}
	w.review(lander.VendorCodex, approve(), "")
	w.land()
	if c := w.want(2, lander.Landed); c.RoutineGate() {
		t.Fatal("it is marked as a change to the checks")
	}
}

// TestWhateverIsNotTwiceRoutineAsksTheOwner.
func TestWhateverIsNotTwiceRoutineAsksTheOwner(t *testing.T) {
	const why = "It lets a failed test through."
	raw := func(risk string) *lander.Verdict {
		v, err := lander.ParseVerdict([]byte(`{"verdict":"approve","summary":"fine","findings":[]` + risk + `}`))
		if err != nil {
			t.Fatalf("%s spoils the verdict: %v", risk, err)
		}
		return &v
	}
	const silent = "did not say whether that is routine"
	for name, c := range map[string]struct {
		claude, codex *lander.Verdict
		say           string
	}{
		"Claude says sensitive":  {calls("sensitive", why), routine(), "“" + why + "”"},
		"Codex says sensitive":   {routine(), calls("sensitive", why), "“" + why + "”"},
		"one sensitive, one not": {approve(), calls("sensitive", why), "“" + why + "”"},
		"an older reviewer":      {routine(), approve(), silent},
		"two older reviewers":    {approve(), approve(), silent},
		"another word":           {routine(), raw(`,"risk":{"answer":"harmless","why":"x"}`), silent},
		"no reason":              {raw(`,"risk":{"answer":"routine","why":" "}`), routine(), silent},
		"only a word":            {raw(`,"risk":"routine"`), routine(), silent},
		"a list":                 {raw(`,"risk":[{"answer":"routine","why":"x"}]`), routine(), silent},
		"nothing in it":          {raw(`,"risk":null`), routine(), silent},
		"more than was asked":    {raw(`,"risk":{"answer":"routine","why":"x","allow":true}`), routine(), silent},
	} {
		t.Run(name, func(t *testing.T) {
			w := gateWorld(t)
			w.answers(c.claude, c.codex)
			got := w.asked(c.say)
			if err := w.pg.Decide(w.ctx, got.ID, lander.DecisionAllowGate, w.change(1).Shown(), w.now); err != nil {
				t.Fatal(err)
			}
			w.land()
			if c := w.want(1, lander.Landed); c.RoutineGate() {
				t.Fatal("it is said to have landed without its owner")
			}
		})
	}
}

// TestRoutineFromAReviewerNotAskedNowCountsForNothing.
func TestRoutineFromAReviewerNotAskedNowCountsForNothing(t *testing.T) {
	w := gateWorld(t)
	w.answers(routine(), routine())
	w.restart(twoClaudes)
	w.tick()
	w.review(lander.VendorClaudeB, approve(), "")
	w.asked("did not say whether that is routine")
}

// TestTheShortListAsksWhateverTheReviewersSay.
func TestTheShortListAsksWhateverTheReviewersSay(t *testing.T) {
	for name, c := range map[string]struct {
		path, was, is, say string
	}{
		"a permission": {".github/workflows/ci.yml", ciBefore, strings.Replace(ciBefore, "contents: read", "contents: write", 1), "an automatic job on GitHub may do"},
		"this rule":    {"internal/lander/risk.go", "package lander\nvar a = 1\n", "package lander\nvar a = 2\n", "the rule that decides which changes"},
		"the door":     {"internal/landverdict/landverdict.go", "package landverdict\nconst Needed = 2\n", "package landverdict\nconst Needed = 1\n", "the code that takes the reviewers' answers"},
	} {
		for _, touched := range []bool{true, false} {
			w := newWorld(t, lander.ModeOn)
			w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
			w.gh.write(w.gh.branches["main"], c.path, c.was)
			head := w.gh.open(1)
			w.gh.files[1] = []officership.File{{Path: c.path, Status: "modified", Patch: "+x"}}
			if touched {
				w.gh.write(head, c.path, c.is)
			} else {
				w.gh.write(head, c.path, c.was+"# x\n")
				if strings.HasSuffix(c.path, ".go") {
					w.gh.write(head, c.path, c.was+"// x\n")
				}
			}
			w.ask(1)
			w.tick()
			w.answers(routine(), routine())
			if touched {
				w.asked(c.say)
				continue
			}
			w.land()
			if got := w.change(1); got.State != lander.Landed {
				t.Errorf("%s: control: only a comment is changed, and it is %s: %s", name, got.State, got.Reason)
			}
		}
	}
}

// TestWhatTheListCannotReadIsNotTaken: whoever asked tries again. And a request
// that nobody looked at, from before there was a list, asks its owner.
func TestWhatTheListCannotReadIsNotTaken(t *testing.T) {
	w := gateWorld(t)
	w.answers(routine(), routine())
	if _, err := w.pool.Exec(w.ctx, `UPDATE lander_changes SET gate_rule = NULL`); err != nil {
		t.Fatal(err)
	}
	w.asked("before the Lander could tell a routine change")
	w.gh.errCompare = errors.New("502")
	var no *lander.Refusal
	if c, err := lander.Prepare(w.ctx, w.eng.Cfg, w.gh, lander.Request{PR: 1}, w.now); err == nil || errors.As(err, &no) {
		t.Fatalf("taken as %+v, %v", c, err)
	}
}

// TestAnAnswerIsOfOneCommit: what was called routine before a push says nothing of
// what came after, and a run still reading the old commit is not heard.
func TestAnAnswerIsOfOneCommit(t *testing.T) {
	w := gateWorld(t)
	w.review(lander.VendorClaude, routine(), "")
	old, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorCodex, w.now)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	w.gh.push(1)
	w.ask(1)
	if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), old.ID, old.Lease, lander.Answer{Verdict: routine()}, w.now); !errors.Is(err, lander.ErrStale) {
		t.Fatalf("an answer about the commit before: %v", err)
	}
	w.tick()
	w.review(lander.VendorCodex, routine(), "")
	w.land()
	w.want(1, lander.Waiting) // Claude has not read this one
	w.review(lander.VendorClaude, calls("sensitive", "The new part skips a test."), "")
	w.asked("The new part skips a test.")
}

// TestPushingAgainDoesNotFindMilderReviewers: once a reviewer's "sensitive" brought
// it to its owner, the same work asks them until they answer, under its number or
// another. A version that was sent back for a defect does not count.
func TestPushingAgainDoesNotFindMilderReviewers(t *testing.T) {
	again := func(w *world, n int) {
		w.ask(n)
		w.tick()
		w.answers(routine(), routine())
		w.land()
	}
	t.Run("pushed", func(t *testing.T) {
		w := gateWorld(t)
		w.answers(calls("sensitive", "It skips a test."), routine())
		w.asked("It skips a test.")
		for range 2 {
			w.gh.push(1)
			again(w, 1)
			if c := w.want(1, lander.NeedsOwner); !strings.Contains(c.Reason, "another version of this work sensitive") {
				t.Fatalf("asked because %q", c.Reason)
			}
		}
		// Their yes to one version ends it: the next is judged by itself.
		if err := w.pg.Decide(w.ctx, w.change(1).ID, lander.DecisionAllowGate, w.change(1).Shown(), w.now); err != nil {
			t.Fatal(err)
		}
		w.gh.push(1)
		again(w, 1)
		w.want(1, lander.Landed)
	})
	t.Run("opened anew", func(t *testing.T) {
		w := gateWorld(t)
		w.answers(calls("sensitive", "It skips a test."), routine())
		c := w.asked("It skips a test.")
		if err := w.pg.Withdraw(w.ctx, c.ID, w.now); err != nil {
			t.Fatal(err)
		}
		w.gh.open(2)
		w.gh.files[2] = w.gh.files[1]
		again(w, 2)
		w.want(2, lander.NeedsOwner)
	})
	t.Run("sent back and changed", func(t *testing.T) {
		w := gateWorld(t)
		v := block()
		v.Risk = calls("sensitive", "It skips a test.").Risk
		w.answers(v, routine())
		w.tick()
		w.want(1, lander.Rejected)
		if w.toldOf(lander.EventOwner) != 0 {
			t.Fatal("its owner was asked about a version that goes back anyway")
		}
		// The very same thing once more is not said to have changed.
		w.gh.push(1)
		again(w, 1)
		if c := w.want(1, lander.NeedsOwner); strings.Contains(c.Reason, "changed since") {
			t.Fatalf("asked because %q", c.Reason)
		}
		// Changed, both call it routine, and only they say that the harm is gone.
		w.gh.push(1)
		w.gh.files[1] = []officership.File{{Path: checkFile, Status: "modified", Patch: "+the same skip, and a word more"}}
		again(w, 1)
		c := w.want(1, lander.NeedsOwner)
		if c.Kind != lander.KindGate || !strings.Contains(c.Reason, "was sent back, and it has been changed since. What was said of it: “It skips a test.”") || w.gh.moves != 0 {
			t.Fatalf("asked because %q; main moved %d times", c.Reason, w.gh.moves)
		}
		if w.says(lander.EventOwner, "changed since") != 1 {
			t.Fatalf("its owner was told %+v", w.told.owner)
		}
		if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAllowGate, w.change(1).Shown(), w.now); err != nil {
			t.Fatal(err)
		}
		w.land()
		w.want(1, lander.Landed)
	})
	t.Run("sent back, and nobody called it sensitive", func(t *testing.T) {
		w := gateWorld(t)
		v := block()
		v.Risk = routine().Risk
		w.answers(v, routine())
		w.tick()
		w.gh.push(1)
		again(w, 1)
		w.want(1, lander.Landed)
	})
}

// TestWhatWasLetPastTheReviewersSaysSo: nobody was asked what it does to the checks,
// and that is no fault of the program that reviews.
func TestWhatWasLetPastTheReviewersSaysSo(t *testing.T) {
	w := gateWorld(t)
	for n := 1; n <= lander.MaxRounds; n++ {
		w.answers(block(), approve())
		w.tick()
		w.gh.push(1)
		w.ask(1)
		w.tick()
	}
	c := w.want(1, lander.NeedsOwner)
	if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAllow, "", w.now); err != nil {
		t.Fatal(err)
	}
	w.land()
	c = w.want(1, lander.NeedsOwner)
	if c.Kind != lander.KindGate || !strings.Contains(c.Reason, "You let it go on past the reviewers") || strings.Contains(c.Reason, "older") {
		t.Fatalf("asked because %q", c.Reason)
	}
}

// TestTheLastLookAsksToo: whatever put it into a batch, one that needs its owner's
// yes does not land without.
func TestTheLastLookAsksToo(t *testing.T) {
	w := gateWorld(t)
	w.answers(routine(), routine())
	w.tick()
	w.want(1, lander.InBatch)
	if _, err := w.pool.Exec(w.ctx, `UPDATE lander_reviews SET risk = '' WHERE vendor = 'codex'`); err != nil {
		t.Fatal(err)
	}
	w.gh.finishCI()
	w.asked("did not say whether that is routine")
}

// TestFourBlocksGoBackAndTheFifthAsks, and then nothing more is spent on it.
func TestFourBlocksGoBackAndTheFifthAsks(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	for n := 1; n <= 5; n++ {
		if c := w.ask(1); c.State != lander.Waiting || c.Round != n {
			t.Fatalf("request %d is %s, round %d", n, c.State, c.Round)
		}
		w.tick()
		w.answers(block(), approve())
		w.tick()
		want := lander.Rejected
		if n == 5 {
			want = lander.NeedsOwner
		}
		if c := w.want(1, want); c.Kind != lander.KindReview {
			t.Fatalf("round %d: %+v", n, c)
		}
		if told := w.toldOf(lander.EventOwner); (told == 1) != (n == 5) {
			t.Fatalf("after round %d its owner was asked %d times", n, told)
		}
		w.gh.push(1)
	}
	w.ask(1)
	w.tick()
	w.want(1, lander.NeedsOwner)
	if n := w.review(lander.VendorClaude, approve(), ""); n != 0 {
		t.Fatalf("a sixth round was reviewed %d times", n)
	}
}
