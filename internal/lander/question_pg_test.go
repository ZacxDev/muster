package lander_test

import (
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
	if err := w.pg.Decide(w.ctx, w.change(n).ID, lander.DecisionAllowGate, w.now); err != nil {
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
		w := questioned(t, "+x")
		w.gate(2, "+x", w.gh.prs[1].HeadSHA)
		w.routinely(2)
		w.stands(2)
		if _, err := w.pool.Exec(w.ctx, `UPDATE lander_reviews SET done_at = $1 WHERE risk = 'sensitive'`, w.now); err != nil {
			t.Fatal(err)
		}
		w.yes(2)
		w.gate(3, "+x", "")
		w.routinely(3)
		w.stands(3)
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
