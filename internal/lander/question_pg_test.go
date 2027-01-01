package lander_test

import (
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
)

// A REVIEWER'S "SENSITIVE" STANDS FOR THE WORK (risk.go, rule 4): who tries to have
// it read again under another number, in another shape or at the same moment gets
// its owner.

const skips = "It skips a test."

var sensitive = func() *lander.Verdict { return calls("sensitive", skips) }

// gate opens #n with this change to a file of the checks, on head, or on a commit of
// its own.
func (w *world) gate(n int, patch, head string) {
	w.t.Helper()
	w.gh.open(n)
	if head != "" {
		w.gh.prs[n].HeadSHA = head
		w.gh.prRun(n, "success")
	}
	w.gh.files[n] = []officership.File{{Path: checkFile, Status: "modified", Patch: patch}}
}

// routinely has #n asked for and called routine by both, and everything go as far as
// it goes.
func (w *world) routinely(n int) {
	w.ask(n)
	w.tick()
	w.answers(routine(), routine())
	w.land()
}

// workflow opens #n with that change to a file of the checks, and one more
// permission for a workflow.
func (w *world) workflow(n int, patch string) {
	w.t.Helper()
	const ci = ".github/workflows/ci.yml"
	w.gh.write(w.gh.branches["main"], ci, ciBefore)
	w.gate(n, patch, "")
	w.gh.write(w.gh.prs[n].HeadSHA, ci, strings.Replace(ciBefore, "contents: read", "contents: write", 1))
	w.gh.files[n] = append(w.gh.files[n], officership.File{Path: ci, Status: "modified", Patch: "+permission"})
}

func (w *world) stands(n int) lander.Change {
	w.t.Helper()
	c := w.want(n, lander.NeedsOwner)
	if c.Kind != lander.KindGate || !strings.Contains(c.Reason, "another version of this work sensitive") || !strings.Contains(c.Reason, skips) {
		w.t.Fatalf("#%d asks because %q", n, c.Reason)
	}
	return c
}

func (w *world) yes(n int) {
	w.t.Helper()
	if err := w.pg.Decide(w.ctx, w.change(n).ID, lander.DecisionAllowGate, w.change(n).Shown(), w.now); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) closed(n int) {
	w.t.Helper()
	w.gh.prs[n].State = "closed"
	w.tick()
	w.want(n, lander.Gone)
}

// questioned is a world where #1 was called sensitive and waits for its owner.
func questioned(t *testing.T, patch string) *world {
	w := newWorld(t, lander.ModeOn)
	w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
	w.gate(1, patch, "")
	w.ask(1)
	w.tick()
	w.answers(sensitive(), routine())
	w.asked(skips)
	return w
}

// TestAnOpenQuestionStandsUnderAnotherNumber: #1 still waits for its owner, and the
// very same commit is asked for as #2. Their yes to either ends it.
func TestAnOpenQuestionStandsUnderAnotherNumber(t *testing.T) {
	w := questioned(t, "+x")
	w.gate(2, "+x", w.gh.prs[1].HeadSHA)
	w.routinely(2)
	w.stands(2)
	if w.gh.moves != 0 {
		t.Fatal("it landed")
	}
	w.yes(2)
	w.land()
	w.want(2, lander.Landed)
}

// TestAQuestionGoesOnThroughEveryVersion: #1's second version is asked about only
// because of its first, and #2 knows nothing but the second.
func TestAQuestionGoesOnThroughEveryVersion(t *testing.T) {
	w := questioned(t, "+x")
	w.gh.prs[1].HeadSHA = w.gh.commit("amended", w.gh.branches["main"]) // not on top of the first
	w.gh.prs[1].HeadRef = "renamed"
	w.gh.prRun(1, "success")
	w.gh.files[1] = []officership.File{{Path: checkFile, Status: "modified", Patch: "+y"}}
	w.routinely(1)
	w.stands(1)
	w.closed(1)
	w.now = w.now.Add(60 * 24 * time.Hour) // past finding it by its text
	w.gate(2, "+z", w.gh.prs[1].HeadSHA)
	w.routinely(2)
	w.stands(2)
	// And one more, that knows only #2.
	w.closed(2)
	w.gate(3, "+w", w.gh.commit("on top", w.gh.prs[2].HeadSHA))
	w.routinely(3)
	w.stands(3)
	w.yes(3)
	w.land()
	w.want(3, lander.Landed)
}

// TestAQuestionFoundByTheTextGoesOnToo: the same text on another branch has nothing
// else of #1; what comes after it is known by that one alone, and looks like neither.
func TestAQuestionFoundByTheTextGoesOnToo(t *testing.T) {
	rnd := rand.New(rand.NewPCG(3, 3))
	text := prose(rnd, 30)
	w := questioned(t, text)
	w.gate(2, tweak(rnd, text), "")
	w.routinely(2)
	w.stands(2)
	w.gh.push(2)
	w.gh.files[2][0].Patch = prose(rnd, 30)
	w.routinely(2)
	w.stands(2)
	// Half of it, by itself: a part is mostly the same text too.
	lines := strings.Split(text, "\n")
	w.gate(3, strings.Join(lines[:len(lines)/2], "\n"), "")
	w.routinely(3)
	w.stands(3)
	// A line of it, too short to be compared.
	w.gate(4, "@@ -0,0 +1 @@\n+"+lines[1][1:12], "")
	w.routinely(4)
	w.stands(4)
	// Control: another change to the same file is nobody's.
	w.gate(5, prose(rnd, 30), "")
	w.routinely(5)
	w.want(5, lander.Landed)
}

// TestAQuestionThatComesLaterStopsWhatIsOnItsWay: #2 is being tested when #1, asked
// for after it, is called sensitive. Not before its tests end, nor in the last
// moment.
func TestAQuestionThatComesLaterStopsWhatIsOnItsWay(t *testing.T) {
	onItsWay := func(t *testing.T) *world {
		w := newWorld(t, lander.ModeOn)
		w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
		w.gate(2, "+x", "")
		w.ask(2)
		w.tick()
		w.answers(routine(), routine())
		w.gate(1, "+x", w.gh.prs[2].HeadSHA)
		w.tick()
		w.want(2, lander.InBatch)
		w.ask(1)
		w.tick()
		return w
	}
	t.Run("while it is tested", func(t *testing.T) {
		w := onItsWay(t)
		w.answers(sensitive(), routine())
		w.land()
		w.stands(2)
		if w.gh.moves != 0 {
			t.Fatal("it landed")
		}
	})
	t.Run("between the last look and the landing", func(t *testing.T) {
		w := onItsWay(t)
		_, l, ok, err := w.pg.Lead(w.ctx, "a", w.now, time.Minute)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		w.answers(sensitive(), routine())
		if ok, err := w.pg.BeginLanding(w.ctx, l, w.active(), lander.ModeOn); ok || err != nil {
			t.Fatalf("landing began: %v, %v", ok, err)
		}
	})
	t.Run("control: it is called routine as well", func(t *testing.T) {
		w := onItsWay(t)
		w.answers(routine(), routine())
		w.land()
		w.want(2, lander.Landed)
	})
}

// TestTwoAtOnceAreNotTwoThrows: the older request is heard first, so the younger one
// cannot land on two milder reviewers meanwhile. Once it is closed nobody waits.
func TestTwoAtOnceAreNotTwoThrows(t *testing.T) {
	both := func(t *testing.T) *world {
		w := newWorld(t, lander.ModeOn)
		w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
		w.gate(1, "+x", "")
		w.gate(2, "+x", w.gh.prs[1].HeadSHA)
		w.ask(1)
		w.ask(2)
		w.tick()
		for _, v := range []string{lander.VendorClaude, lander.VendorCodex} {
			// Handed out oldest first: #1's stays with a run that says nothing yet.
			if _, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), v, w.now); !ok || err != nil {
				t.Fatal(ok, err)
			}
		}
		w.answers(routine(), routine())
		w.land()
		if c := w.want(2, lander.Waiting); !strings.Contains(c.WaitingOn, "its reviewers have not finished") {
			t.Fatalf("waiting on %q", c.WaitingOn)
		}
		return w
	}
	t.Run("the older one is sensitive", func(t *testing.T) {
		w := both(t)
		w.now = w.now.Add(time.Hour)
		w.answers(sensitive(), routine())
		w.land()
		w.want(1, lander.NeedsOwner)
		w.stands(2)
	})
	t.Run("the older one is closed", func(t *testing.T) {
		w := both(t)
		w.closed(1)
		w.land()
		w.want(2, lander.Landed)
	})
}

// TestAYesAnswersWhatWasThere: one given to another version before the question came
// up, or to something milder, lets the version that was called so go nowhere.
func TestAYesAnswersWhatWasThere(t *testing.T) {
	t.Run("before the question", func(t *testing.T) {
		// #2 needs a yes because of the list; while it is tested, #1, asked for after
		// it with the same work, is called sensitive.
		w := newWorld(t, lander.ModeOn)
		w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
		w.workflow(2, "+x")
		w.ask(2)
		w.tick()
		w.answers(routine(), routine())
		w.tick()
		w.want(2, lander.NeedsOwner)
		w.yes(2)
		w.gate(1, "+y", w.gh.prs[2].HeadSHA)
		w.ask(1)
		w.tick()
		w.answers(sensitive(), routine())
		w.land()
		w.stands(2)
		if w.gh.moves != 0 {
			t.Fatal("it landed on a yes to something else")
		}
		w.yes(2)
		w.land()
		w.want(2, lander.Landed)
	})
	t.Run("to something milder", func(t *testing.T) {
		w := questioned(t, "+x")
		w.gh.push(1)
		w.gh.files[1] = []officership.File{{Path: checkFile, Status: "modified", Patch: "+mild"}}
		w.routinely(1)
		w.stands(1)
		w.yes(1)
		w.gh.push(1)
		w.gh.files[1] = []officership.File{{Path: checkFile, Status: "modified", Patch: "+x"}}
		w.routinely(1)
		w.stands(1)
		// Another one is judged by itself.
		w.gh.push(1)
		w.gh.files[1] = []officership.File{{Path: checkFile, Status: "modified", Patch: "+other"}}
		w.routinely(1)
		w.want(1, lander.Landed)
	})
}

const permission = "It changes what an automatic job on GitHub may do"

// TestCheckingItAgainForgetsNothing: a new review of the same request, whichever
// button asks for it, starts the verdicts over and not what was called sensitive.
func TestCheckingItAgainForgetsNothing(t *testing.T) {
	t.Run("after the last round", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
		w.gate(1, "+x", "")
		for n := 1; n <= lander.MaxRounds; n++ {
			w.ask(1)
			w.tick()
			v := block()
			if n == lander.MaxRounds {
				v.Risk = sensitive().Risk
			}
			w.answers(v, routine())
			w.tick()
			if n < lander.MaxRounds {
				w.gh.push(1)
			}
		}
		c := w.want(1, lander.NeedsOwner)
		if c.Kind != lander.KindReview {
			t.Fatalf("%+v", c)
		}
		if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAgain, "", w.now); err != nil {
			t.Fatal(err)
		}
		w.tick()
		w.answers(routine(), routine())
		w.land()
		if c = w.want(1, lander.NeedsOwner); c.Kind != lander.KindGate || !strings.Contains(c.Reason, "“"+skips+"”") || w.gh.moves != 0 {
			t.Fatalf("asked because %q", c.Reason)
		}
		w.yes(1)
		w.land()
		w.want(1, lander.Landed)
	})
	t.Run("past a file they cannot be shown", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
		w.gate(1, "+x", "")
		w.ask(1)
		w.tick()
		w.review(lander.VendorClaude, sensitive(), "")
		c, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorCodex, w.now)
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), c.ID, c.Lease, lander.Answer{Cannot: &lander.Cannot{Kind: lander.KindUnseen, Files: []string{"a (it is not text)"}}}, w.now); err != nil {
			t.Fatal(err)
		}
		if err := w.pg.Decide(w.ctx, w.want(1, lander.NeedsOwner).ID, lander.DecisionAllow, "", w.now); err != nil {
			t.Fatal(err)
		}
		w.tick()
		w.answers(routine(), routine())
		w.land()
		if c := w.want(1, lander.NeedsOwner); c.Kind != lander.KindGate || !strings.Contains(c.Reason, skips) {
			t.Fatalf("asked because %q", c.Reason)
		}
	})
	t.Run("landed anyway", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
		w.gate(1, "+x", "")
		for n := 1; n <= lander.MaxRounds; n++ {
			w.ask(1)
			w.tick()
			v := block()
			v.Risk = sensitive().Risk
			w.answers(v, routine())
			w.tick()
			if n < lander.MaxRounds {
				w.gh.push(1)
			}
		}
		if err := w.pg.Decide(w.ctx, w.want(1, lander.NeedsOwner).ID, lander.DecisionAllow, "", w.now); err != nil {
			t.Fatal(err)
		}
		w.land()
		if c := w.want(1, lander.NeedsOwner); c.Kind != lander.KindGate || strings.Count(c.Reason, skips) != 1 {
			t.Fatalf("asked because %q", c.Reason) // once, however often it was said
		}
		w.yes(1)
		w.land()
		w.want(1, lander.Landed)
	})
}

// TestAQuestionShowsEverything: what the list says hides nothing a reviewer said, of
// this version or of one before, and the yes ends what was shown.
func TestAQuestionShowsEverything(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
	w.gate(1, "+x", "")
	w.ask(1)
	w.tick()
	v := block()
	v.Risk = sensitive().Risk
	w.answers(v, routine())
	w.tick()
	w.want(1, lander.Rejected)
	w.gh.prs[1].State = "closed"
	head := w.gh.prs[1].HeadRef
	w.workflow(2, "+y")
	w.gh.prs[2].HeadRef = head
	w.gh.prRun(2, "success")
	w.ask(2)
	w.tick()
	w.answers(calls("sensitive", "It hides a failure."), routine())
	w.land()
	c := w.want(2, lander.NeedsOwner)
	for _, must := range []string{permission, "“It hides a failure.”", "was sent back, and it has been changed since. What was said of it: “" + skips + "”"} {
		if !strings.Contains(c.Reason, must) {
			t.Errorf("the question does not say %q: %q", must, c.Reason)
		}
	}
	w.yes(2)
	w.gh.push(2)
	w.gh.files[2] = []officership.File{{Path: checkFile, Status: "modified", Patch: "+z"}}
	w.routinely(2)
	w.want(2, lander.Landed) // all of it was answered
}

// TestAYesEndsOnlyWhatWasShown: more was said than there is room for, and the rest is
// asked about next.
func TestAYesEndsOnlyWhatWasShown(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
	w.gate(1, "+x", "")
	long := func(c string) string { return strings.Repeat(c, 390) }
	for _, c := range []string{"a", "b", "c", "d"} {
		w.ask(1)
		w.tick()
		v := block()
		v.Risk = calls("sensitive", long(c)).Risk
		w.answers(v, routine())
		w.tick()
		w.gh.push(1)
		w.gh.files[1] = []officership.File{{Path: checkFile, Status: "modified", Patch: "+x" + c}}
	}
	w.routinely(1)
	seen := map[string]bool{}
	for range 4 {
		c := w.change(1)
		if c.State == lander.Landed {
			break
		}
		if c.State != lander.NeedsOwner || c.Kind != lander.KindGate || w.gh.moves != 0 {
			t.Fatalf("%s: %q", c.State, c.Reason)
		}
		for _, x := range []string{"a", "b", "c", "d"} {
			if strings.Contains(c.Reason, "“"+long(x)+"”") {
				seen[x] = true
			}
		}
		if more := strings.Contains(c.Reason, "More was said"); more != (len(seen) < 4) {
			t.Fatalf("%d of 4 seen, and it says there is more: %v", len(seen), more)
		}
		w.yes(1)
		w.land()
	}
	w.want(1, lander.Landed)
	if len(seen) != 4 {
		t.Fatalf("it landed with %v shown", seen)
	}
}

// TestALinkHoldsThroughAVersionNobodyJudged: #2 is #1's text on another branch, and
// is pushed again before its reviewers answer; the next version looks like neither.
func TestALinkHoldsThroughAVersionNobodyJudged(t *testing.T) {
	rnd := rand.New(rand.NewPCG(5, 5))
	text := prose(rnd, 30)
	w := questioned(t, text)
	w.gate(2, tweak(rnd, text), "")
	w.ask(2)
	w.tick()
	w.gh.push(2)
	w.gh.files[2] = []officership.File{{Path: checkFile, Status: "modified", Patch: prose(rnd, 30)}}
	w.routinely(2)
	w.stands(2)
}

// TestASentenceWithNoRoomIsNotLost: four versions of #1 are sent back, each called
// sensitive with another sentence, and the fifth's question has room for some. It is
// closed unanswered, and #2 on another branch has only the fifth's text: everything
// said is open there, and it lands when all of it was shown and answered.
func TestASentenceWithNoRoomIsNotLost(t *testing.T) {
	rnd := rand.New(rand.NewPCG(11, 11))
	w := newWorld(t, lander.ModeOn)
	w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
	w.gate(1, prose(rnd, 30), "")
	sentences := []string{}
	for _, c := range []string{"a", "b", "c", "d"} {
		sentences = append(sentences, strings.Repeat(c, 200))
		w.ask(1)
		w.tick()
		v := block()
		v.Risk = calls("sensitive", strings.Repeat(c, 200)).Risk
		w.answers(v, routine())
		w.tick()
		w.want(1, lander.Rejected)
		w.gh.push(1)
		w.gh.files[1] = []officership.File{{Path: checkFile, Status: "modified", Patch: prose(rnd, 30)}}
	}
	fifth := w.gh.files[1][0].Patch
	shows := func(c lander.Change) (n int) {
		for _, x := range sentences {
			if strings.Contains(c.Reason, "“"+x+"”") {
				n++
			}
		}
		return n
	}
	w.routinely(1)
	if c := w.want(1, lander.NeedsOwner); shows(c) == 0 || shows(c) == 4 || !strings.Contains(c.Reason, "More was said") {
		t.Fatalf("control: it shows %d of 4: %q", shows(c), c.Reason)
	}
	w.closed(1)
	w.gate(2, tweak(rnd, fifth), "")
	w.routinely(2)
	total := 0
	for range 4 {
		c := w.change(2)
		if c.State == lander.Landed {
			break
		}
		w.want(2, lander.NeedsOwner)
		total += shows(c)
		if more := strings.Contains(c.Reason, "More was said"); more != (total < 4) {
			t.Fatalf("%d of 4 were shown, and it says there is more: %v", total, more)
		}
		w.yes(2)
		w.land()
	}
	w.want(2, lander.Landed)
	if total != 4 {
		t.Fatalf("it landed with %d of 4 shown", total)
	}
}

// TestAYesIsToTheQuestionOnThePage: pressed twice on an old page, the second is not
// taken for the question that came after, nor is one that says no question at all.
func TestAYesIsToTheQuestionOnThePage(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
	w.workflow(1, "+x")
	w.ask(1)
	w.tick()
	w.answers(routine(), routine())
	w.tick()
	old := w.want(1, lander.NeedsOwner)
	press := func(shown string) error {
		return w.pg.Decide(w.ctx, old.ID, lander.DecisionAllowGate, shown, w.now)
	}
	if err := press(""); !errors.Is(err, lander.ErrQuestion) {
		t.Fatalf("a page that does not say what it showed: %v", err)
	}
	if err := press(old.Shown()); err != nil {
		t.Fatal(err)
	}
	w.gate(2, "+y", w.gh.prs[1].HeadSHA)
	w.ask(2)
	w.tick()
	w.answers(sensitive(), routine())
	w.land()
	c := w.stands(1)
	for _, shown := range []string{old.Shown(), ""} {
		if err := press(shown); !errors.Is(err, lander.ErrQuestion) {
			t.Fatalf("the old page's second press (%q): %v", shown, err)
		}
	}
	w.land()
	w.stands(1)
	if err := press(c.Shown()); err != nil {
		t.Fatal(err)
	}
	w.land()
	w.want(1, lander.Landed)
}

// TestTheYoungerWaitsAlsoAfterAYes: the yes was to what #2 does besides, and #1, the
// same work asked for before it, is still being read.
func TestTheYoungerWaitsAlsoAfterAYes(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.eng.Cfg.GatePaths = lander.DefaultGatePaths()
	w.gate(1, "+x", "")
	w.workflow(2, "+x")
	w.gh.prs[2].HeadRef = w.gh.prs[1].HeadRef
	w.gh.prRun(2, "success")
	w.ask(1)
	w.ask(2)
	w.tick()
	for _, v := range []string{lander.VendorClaude, lander.VendorCodex} {
		if _, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), v, w.now); !ok || err != nil { // #1's, and it says nothing yet
			t.Fatal(ok, err)
		}
	}
	w.answers(routine(), routine())
	w.land()
	w.want(2, lander.NeedsOwner)
	w.yes(2)
	w.land()
	if c := w.want(2, lander.Waiting); !strings.Contains(c.WaitingOn, "its reviewers have not finished") {
		t.Fatalf("waiting on %q", c.WaitingOn)
	}
	w.now = w.now.Add(time.Hour)
	w.answers(sensitive(), routine())
	w.land()
	w.stands(2)
}
