package lander_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
)

// THE QUEUE, engine and tables together, on a real Postgres with a fake
// GitHub. The guards against a hold, a second server and a crash are
// transactions, so a fake store would test itself.

type told struct {
	owner []lander.Event
	asker []lander.Change
	waits []string
	needs []int64 // SettleOwner's last
}

func (x *told) SettleOwner(_ context.Context, needs []int64) error {
	x.needs = needs
	return nil
}

func (x *told) TellWait(_ context.Context, c lander.Change, what string) error {
	x.waits = append(x.waits, fmt.Sprint(c.PR, " ", what))
	return nil
}

func (x *told) TellOwner(_ context.Context, e lander.Event) error {
	x.owner = append(x.owner, e)
	return nil
}

func (x *told) TellAsker(_ context.Context, c lander.Change) error {
	x.asker = append(x.asker, c)
	return nil
}

type world struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	pg   *lander.PG
	gh   *fakeGitHub
	eng  *lander.Engine
	told *told
	now  time.Time
}

func newWorld(t *testing.T, mode lander.Mode) *world {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	pool, err := db.Connect(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var id int64
	if err := pool.QueryRow(authz.System(ctx), `INSERT INTO users (role, display_name) VALUES ('member', $1) RETURNING id`,
		"lander-"+strconv.FormatInt(time.Now().UnixNano(), 36)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, pool: pool, pg: lander.NewPG(pool), gh: newGitHub(t), told: &told{}, now: t0,
		ctx: authz.WithPrincipal(ctx, authz.Principal{UserID: id, Role: authz.RoleMember, Via: authz.ViaSession})}
	w.eng = w.engine("a", mode)
	w.tick() // the first look at main
	w.confirmRule()
	w.told.owner = nil // that there is a rule to confirm, and that it was
	if _, err := w.pool.Exec(w.ctx, `DELETE FROM lander_events WHERE kind = 'let'`); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *world) engine(holder string, mode lander.Mode) *lander.Engine {
	return &lander.Engine{Cfg: lander.Config{Repo: testRepo, Base: "main", AppID: appID, Workflow: workflow, RequiredJobs: []string{gateJob},
		CorePaths: []string{"internal/auth/"}, Mode: mode}, GH: w.gh, Store: w.pg, Tell: w.told, Holder: holder, Now: func() time.Time { return w.now },
		Logf: w.t.Logf}
}

func (w *world) confirmRule() {
	w.t.Helper()
	st, err := w.pg.State(w.ctx)
	if err == nil {
		err = w.pg.ConfirmRule(w.ctx, st.RuleNow, w.now)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

// release lets pull request n, as it is now, go from everything that stops it,
// as the page does.
func (w *world) release(n int) {
	w.t.Helper()
	rs, err := w.pg.Records(w.ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	ids := lander.Stops(rs, n)
	if len(ids) == 0 {
		return
	}
	if err := w.pg.Release(w.ctx, w.change(n).ID, ids, w.now); err != nil {
		w.t.Fatal(err)
	}
}

// toldOf is how many notices of a kind the owner had.
func (w *world) toldOf(kind string) int {
	n := 0
	for _, e := range w.told.owner {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

func (w *world) tick() {
	w.t.Helper()
	if err := w.eng.Tick(w.ctx); err != nil {
		w.t.Fatalf("tick: %v", err)
	}
	w.now = w.now.Add(time.Minute)
}

func (w *world) ask(n int) lander.Change {
	w.t.Helper()
	c, err := lander.Prepare(w.ctx, w.eng.Cfg, w.gh, lander.Request{PR: n, AskedBy: "a session", AskHost: "host-a", AskSession: "sess-1"}, w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	got, _, err := w.pg.Ask(w.ctx, c)
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

func approve() *lander.Verdict { return &lander.Verdict{Verdict: "approve", Summary: "fine"} }

func block() *lander.Verdict {
	return &lander.Verdict{Verdict: "block", Summary: "broken", Findings: []lander.Finding{{File: "a.go", Line: 3, Blocking: true, Scenario: "nil input panics", Evidence: "a.go:3 dereferences it"}}}
}

// review has vendor answer every review due for it.
func (w *world) review(vendor string, v *lander.Verdict, why string) int {
	w.t.Helper()
	n := 0
	for {
		c, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), vendor, w.now)
		if err != nil {
			w.t.Fatal(err)
		}
		if !ok {
			return n
		}
		n++
		if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), c.ID, c.Lease, lander.Answer{Verdict: v, Why: why}, w.now); err != nil {
			w.t.Fatal(err)
		}
	}
}

// ready opens and asks for changes and has both reviewers approve them.
func (w *world) ready(ns ...int) {
	w.t.Helper()
	for _, n := range ns {
		if w.gh.prs[n] == nil {
			w.gh.open(n)
		}
		w.ask(n)
	}
	// Held back from a batch until all are reviewed: the first tick only asks
	// the reviewers.
	w.tick()
	w.review(lander.VendorClaude, approve(), "")
	w.review(lander.VendorCodex, approve(), "")
}

func (w *world) change(n int) lander.Change {
	w.t.Helper()
	c, err := w.pg.Latest(w.ctx, n)
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

func (w *world) want(n int, st lander.ChangeState) lander.Change {
	w.t.Helper()
	c := w.change(n)
	if c.State != st {
		w.t.Fatalf("#%d is %s (%s %s; waiting on %q), want %s", n, c.State, c.Kind, c.Reason, c.WaitingOn, st)
	}
	return c
}

func (w *world) active() lander.Batch {
	w.t.Helper()
	b, err := w.pg.ActiveBatch(w.ctx)
	if err != nil || b == nil {
		w.t.Fatalf("active batch: %+v, %v", b, err)
	}
	return *b
}

// TestABatchLandsAtExactlyTheTestedCommit: three ready changes are tested
// together, and main ends at the very commit CI ran on, containing each pull
// request's own head.
func TestABatchLandsAtExactlyTheTestedCommit(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	base := w.gh.branches["main"]
	w.ready(1, 2, 3, 4)
	w.tick()
	b := w.active()
	if b.Size != 3 || b.BaseSHA != base {
		t.Fatalf("batch %+v, want three changes on %s", b, base)
	}
	w.want(4, lander.Waiting) // at most three together
	w.tick()
	if w.gh.moves != 0 {
		t.Fatal("main moved while the tests were running")
	}
	w.gh.finishCI()
	w.tick()
	if got := w.gh.branches["main"]; got != b.HeadSHA || got != w.gh.batchRun().SHA {
		t.Fatalf("main is %s, the tested commit %s", got, b.HeadSHA)
	}
	for _, n := range []int{1, 2, 3} {
		c := w.want(n, lander.Landed)
		if !w.gh.prs[n].Merged || w.gh.commits[c.MergeSHA].Parents[1] != c.HeadSHA {
			t.Fatalf("#%d: merged %v by %s", n, w.gh.prs[n].Merged, c.MergeSHA)
		}
		if m := w.gh.commits[c.MergeSHA].Message; !strings.HasPrefix(m, fmt.Sprintf("Change %d (#%d)\n", n, n)) {
			t.Fatalf("its merge reads %q", m)
		}
	}
	if len(w.told.owner) != 0 {
		t.Fatalf("the owner was told %+v about the Lander's own landing", w.told.owner)
	}
	if len(w.told.asker) != 3 || w.told.asker[0].Outcome() != "landed" {
		t.Fatalf("told the askers %+v", w.told.asker)
	}
	for b := range w.gh.branches {
		if strings.HasPrefix(b, "lander-") {
			t.Fatalf("branch %s is still there", b)
		}
	}
	w.tick()
	w.want(4, lander.InBatch)
}

// TestACoreChangeLandsAlone, wherever it stands in the queue.
func TestACoreChangeLandsAlone(t *testing.T) {
	core := lander.Change{ID: 2, Core: true}
	batch, _ := lander.Pick([]lander.Change{{ID: 1}, core, {ID: 3}})
	if len(batch) != 2 || batch[1].ID != 3 {
		t.Fatalf("batch %+v, want 1 and 3", batch)
	}
	if batch, _ = lander.Pick([]lander.Change{core, {ID: 3}}); len(batch) != 1 || !batch[0].Core {
		t.Fatalf("batch %+v, want the core change alone", batch)
	}
	gh := newGitHub(t)
	gh.open(1)
	gh.files[1] = []officership.File{{Path: "x.go", Previous: "internal/auth/x.go", Status: "renamed"}}
	c, err := lander.Prepare(context.Background(), lander.Config{Repo: testRepo, Base: "main", CorePaths: []string{"internal/auth/"}}, gh, lander.Request{PR: 1}, t0)
	if err != nil || !c.Core {
		t.Fatalf("a file moved OUT of a core path: core %v, %v", c.Core, err)
	}
}

// TestWhatIsNotAPassWaits: every answer about the tests that is not a full
// green leaves main where it was.
func TestWhatIsNotAPassWaits(t *testing.T) {
	for name, spoil := range map[string]func(w *world, r *fakeRun){
		"the required job was skipped": func(_ *world, r *fakeRun) { r.jobs[1].Conclusion = "skipped" },
		"the required job is absent":   func(_ *world, r *fakeRun) { r.jobs = r.jobs[:1] },
		"the required job is neutral":  func(_ *world, r *fakeRun) { r.jobs[1].Conclusion = "neutral" },
		"the runs cannot be read":      func(w *world, _ *fakeRun) { w.gh.errRuns = errors.New("503") },
		"the run is another branch's":  func(_ *world, r *fakeRun) { r.Branch = "topic-1" },
		"the run is another workflow's": func(_ *world, r *fakeRun) {
			r.Path = ".github/workflows/fake.yml"
		},
		"the run was cancelled": func(_ *world, r *fakeRun) { r.finish("cancelled") },
		"it is still running":   func(_ *world, r *fakeRun) { r.Status, r.Conclusion = "in_progress", "" },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.ready(1)
			w.tick()
			w.gh.finishCI()
			spoil(w, w.gh.batchRun())
			_ = w.eng.Tick(w.ctx)
			if w.gh.moves != 0 {
				t.Fatal("main moved")
			}
			if c := w.change(1); c.State != lander.InBatch && c.State != lander.Waiting {
				t.Fatalf("the change is %s, want still waiting", c.State)
			}
		})
	}
}

// TestUnclearTestsGoToTheOwnerInTheEnd: tests that never say yes or no are not
// repeated for ever.
func TestUnclearTestsGoToTheOwnerInTheEnd(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.ci = func([]string, int) string { return "cancelled" }
	w.ready(1)
	for range 30 {
		w.tick()
		w.gh.finishCI()
	}
	c := w.want(1, lander.NeedsOwner)
	if c.Kind != lander.KindUnclear || w.gh.moves != 0 {
		t.Fatalf("%+v, moves %d", c, w.gh.moves)
	}
	if len(w.told.owner) != 1 {
		t.Fatalf("the owner was told %d times", len(w.told.owner))
	}
	if got := w.told.owner[0].Change(); got != c.ID || !slices.Equal(w.told.needs, []int64{c.ID}) {
		t.Fatalf("the question is about change %d and %v need the owner, want %d", got, w.told.needs, c.ID)
	}
	if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAllow, "", w.now); !errors.Is(err, lander.ErrDecision) {
		t.Fatalf("landing it without tests: %v, want refused", err)
	}
	w.gh.ci = nil
	if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAgain, "", w.now); err != nil {
		t.Fatal(err)
	}
	if w.tick(); len(w.told.needs) != 0 {
		t.Fatalf("decided, and %v still need the owner", w.told.needs)
	}
	for range 3 {
		w.tick()
		w.gh.finishCI()
	}
	w.want(1, lander.Landed)
}

// TestARunMissingFromOneListIsWaitedFor: GitHub's list of runs may leave out,
// for a moment, a run the Lander has seen. Its batch is not dropped for that,
// and one whose run was never seen still is.
func TestARunMissingFromOneListIsWaitedFor(t *testing.T) {
	for _, seen := range []bool{true, false} {
		t.Run(fmt.Sprintf("seen=%v", seen), func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.ready(1)
			w.tick()
			b, run := w.active(), w.gh.batchRun()
			run.unlisted = !seen
			w.tick()
			if got := w.active(); (got.RunID != 0) != seen {
				t.Fatalf("control: the batch's run is %d", got.RunID)
			}
			run.unlisted = true
			w.now = w.now.Add(40 * time.Minute)
			w.tick()
			if !seen {
				if c := w.change(1); c.Unclear != 1 {
					t.Fatalf("a run that never appeared was unclear %d times, want 1", c.Unclear)
				}
				return
			}
			if got := w.active(); got.ID != b.ID || w.change(1).Unclear != 0 {
				t.Fatalf("batch %d was given up for batch %d", b.ID, got.ID)
			}
			run.unlisted = false
			run.finish("success")
			w.tick()
			w.want(1, lander.Landed)
		})
	}
}

// TestOneBadOfThreeIsFoundAndTheOthersLand: a red batch of three is halved
// until the bad one is alone, whichever it is.
func TestOneBadOfThreeIsFoundAndTheOthersLand(t *testing.T) {
	for bad := 1; bad <= 3; bad++ {
		t.Run(fmt.Sprint("the bad one is ", bad), func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.ready(1, 2, 3)
			head := w.gh.prs[bad].HeadSHA
			w.gh.ci = func(heads []string, _ int) string {
				if slices.Contains(heads, head) {
					return "failure"
				}
				return "success"
			}
			for range 20 {
				w.tick()
				w.gh.finishCI()
			}
			for n := 1; n <= 3; n++ {
				if n != bad {
					w.want(n, lander.Landed)
					continue
				}
				c := w.want(n, lander.Rejected)
				if c.Kind != lander.KindChecks || c.CheckName != "build" || c.CheckURL == "" {
					t.Fatalf("rejected as %+v", c)
				}
			}
			if w.gh.contains(w.gh.branches["main"], head) {
				t.Fatal("main contains the bad change")
			}
			batches := 0
			for _, r := range w.gh.runs {
				if r.Event == "push" {
					batches++
				}
			}
			if batches > 5 {
				t.Fatalf("%d batches were tested", batches)
			}
		})
	}
}

// TestAFlakyFailureIsRunAgainOnceAndRecorded.
func TestAFlakyFailureIsRunAgainOnceAndRecorded(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.ci = func(_ []string, attempt int) string {
		if attempt == 1 {
			return "failure"
		}
		return "success"
	}
	w.ready(1)
	for range 4 {
		w.tick()
		w.gh.finishCI()
	}
	w.want(1, lander.Landed)
	_, _, bs, err := w.pg.Report(w.ctx, w.now)
	if err != nil || len(bs) != 1 || !slices.Equal(bs[0].Flaky, []string{"build", gateJob}) {
		t.Fatalf("batches %+v, %v", bs, err)
	}
}

// TestAMovedHeadEndsTheRequest: before the batch, and while its tests run. Its
// reviews were for the other commit.
func TestAMovedHeadEndsTheRequest(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.ready(1, 2)
	w.gh.push(1)
	w.tick()
	w.want(1, lander.Moved)
	w.want(2, lander.InBatch)

	w.gh.push(2)
	w.gh.finishCI()
	w.tick()
	w.tick()
	w.want(2, lander.Moved)
	if w.gh.moves != 0 {
		t.Fatal("main moved to a commit without the pull request's head")
	}
	// Asked again, it is reviewed again.
	w.ask(2)
	w.tick()
	if n := w.review(lander.VendorClaude, approve(), ""); n != 1 {
		t.Fatalf("%d reviews asked for the new commit, want 1", n)
	}
}

// TestAMovedMainIsTestedAgain: a commit someone put on main while the batch
// was tested means a new tree, and a new test of it. The owner hears of it.
func TestAMovedMainIsTestedAgain(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.ready(1)
	w.tick()
	first := w.active()
	by := w.gh.commit("sneaked in\n\nThis reverts commit "+strings.Repeat("a", 40)+".", w.gh.branches["main"])
	w.gh.setMain(by)
	w.gh.finishCI()
	w.tick()
	if w.gh.moves != 0 {
		t.Fatal("it landed a tree nobody tested")
	}
	w.tick()
	second := w.active()
	if second.ID == first.ID || second.BaseSHA != by {
		t.Fatalf("the second batch is %+v, want one on %s", second, by)
	}
	w.gh.finishCI()
	w.tick()
	w.want(1, lander.Landed)
	if len(w.told.owner) != 1 || w.told.owner[0].Kind != lander.EventDirect || !strings.Contains(w.told.owner[0].Text, "sneaked in") {
		t.Fatalf("the owner was told %+v", w.told.owner)
	}
	if e := w.told.owner[0]; e.Count != 1 || len(e.Reverts) != 1 {
		t.Fatalf("the event is %+v", e)
	}
}

// TestSomeoneElsePushingTheTestedCommitIsNotALanding: the batch's own commit,
// put on main by hand before its tests ended.
func TestSomeoneElsePushingTheTestedCommitIsNotALanding(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.ready(1)
	w.tick()
	w.gh.setMain(w.active().HeadSHA)
	w.tick()
	if len(w.told.owner) != 1 || w.told.owner[0].Kind != lander.EventDirect {
		t.Fatalf("the owner was told %+v", w.told.owner)
	}
	if c := w.change(1); c.State == lander.Landed {
		t.Fatal("recorded as landed by the Lander")
	}
}

// TestARewrittenMainIsTold: the last commit it knew is not in main's history.
func TestARewrittenMainIsTold(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.setMain(w.gh.commit("another history"))
	w.tick()
	if len(w.told.owner) != 1 || !strings.Contains(w.told.owner[0].Text, "rewritten") {
		t.Fatalf("the owner was told %+v", w.told.owner)
	}
}

// TestAHoldStopsALandingUntilTheLastMoment: on the page, on GitHub, and in the
// moment between green tests and the move.
func TestAHoldStopsALandingUntilTheLastMoment(t *testing.T) {
	t.Run("on the page while it is tested", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.ready(1, 2)
		w.tick()
		if err := w.pg.Hold(w.ctx, w.change(1).ID, lander.ByOwner, w.now); err != nil {
			t.Fatal(err)
		}
		w.gh.finishCI()
		w.tick()
		if w.gh.moves != 0 {
			t.Fatal("a held change landed")
		}
		for range 3 {
			w.tick()
			w.gh.finishCI()
		}
		w.want(1, lander.Waiting)
		w.want(2, lander.Landed)
		w.release(1)
		for range 3 {
			w.tick()
			w.gh.finishCI()
		}
		w.want(1, lander.Landed)
	})
	t.Run("on GitHub while it is tested", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.ready(1)
		w.tick()
		w.gh.comments[1] = []officership.Comment{{Key: "issues/1", Author: "someone", AuthorType: "User", Body: "/hold please"}}
		w.gh.finishCI()
		w.tick()
		w.want(1, lander.Waiting)
	})
	t.Run("between the engine's last look and its landing", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.ready(1)
		w.tick()
		b := w.active()
		_, l, ok, err := w.pg.Lead(w.ctx, "a", w.now, time.Minute)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		if err := w.pg.Hold(w.ctx, w.change(1).ID, lander.ByOwner, w.now); err != nil {
			t.Fatal(err)
		}
		if ok, err := w.pg.BeginLanding(w.ctx, l, b, lander.ModeOn); ok || err != nil {
			t.Fatalf("landing began on a held change: %v, %v", ok, err)
		}
	})
	t.Run("too late", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.ready(1)
		w.tick()
		w.gh.finishCI()
		var err error
		w.gh.onMove = func() { err = w.pg.Hold(w.ctx, w.change(1).ID, lander.ByOwner, w.now) }
		w.tick()
		if !errors.Is(err, lander.ErrTooLate) {
			t.Fatalf("a hold during the move answered %v, want too late", err)
		}
		w.want(1, lander.Landed)
	})
}

// TestTheStopSwitchStopsATestedBatch, with no restart, even in the last
// moment.
func TestTheStopSwitchStopsATestedBatch(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.ready(1)
	w.tick()
	b := w.active()
	if err := w.pg.SetMode(w.ctx, lander.ModeOff, lander.ModeOn, "", w.now); err != nil {
		t.Fatal(err)
	}
	_, l, _, err := w.pg.Lead(w.ctx, "a", w.now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := w.pg.BeginLanding(w.ctx, l, b, lander.ModeOn); ok || err != nil {
		t.Fatalf("landing began while stopped: %v, %v", ok, err)
	}
	w.gh.finishCI()
	w.tick()
	w.tick()
	if w.gh.moves != 0 {
		t.Fatal("it landed while stopped")
	}
	w.want(1, lander.Waiting)
}

// TestACrashAroundTheMove: the server stops between green tests and the move,
// and between the move and its record.
func TestACrashAroundTheMove(t *testing.T) {
	t.Run("before the move", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.ready(1)
		w.tick()
		w.gh.finishCI()
		_, l, _, err := w.pg.Lead(w.ctx, "a", w.now, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := w.pg.BeginLanding(w.ctx, l, w.active(), lander.ModeOn); !ok || err != nil {
			t.Fatal(ok, err)
		}
		// The process that comes back reads everything again: a red answer
		// now stops it.
		w.gh.ci = func([]string, int) string { return "failure" }
		w.gh.batchRun().finish("failure")
		for range 3 {
			w.tick()
			w.gh.finishCI()
		}
		if w.gh.moves != 0 {
			t.Fatal("it landed on what it remembered")
		}
		w.want(1, lander.Rejected)
	})
	t.Run("after the move", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.ready(1)
		w.tick()
		w.gh.finishCI()
		_, l, _, err := w.pg.Lead(w.ctx, "a", w.now, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		b := w.active()
		if ok, err := w.pg.BeginLanding(w.ctx, l, b, lander.ModeOn); !ok || err != nil {
			t.Fatal(ok, err)
		}
		w.gh.setMain(b.HeadSHA) // the move arrived; the server died
		// And someone added to main since.
		w.gh.setMain(w.gh.commit("by hand", b.HeadSHA))
		w.tick()
		w.want(1, lander.Landed)
		if len(w.told.owner) != 1 || w.told.owner[0].Count != 1 {
			t.Fatalf("the owner was told %+v, want the one commit by hand", w.told.owner)
		}
	})
	t.Run("the answer was lost", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.ready(1)
		w.tick()
		w.gh.finishCI()
		w.gh.lateMove = true
		w.tick()
		w.want(1, lander.Landed)
	})
	t.Run("while building", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.ready(1)
		_, l, _, err := w.pg.Lead(w.ctx, "a", w.now, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		b, err := w.pg.NewBatch(w.ctx, l, lander.Batch{Mode: lander.ModeOn, BaseSHA: w.gh.branches["main"], CreatedAt: w.now})
		if err != nil {
			t.Fatal(err)
		}
		w.gh.branches[b.BuildBranch()] = b.BaseSHA
		w.tick()
		if _, there := w.gh.branches[b.BuildBranch()]; there {
			t.Fatal("the interrupted batch's branch is still there")
		}
		for range 2 {
			w.tick()
			w.gh.finishCI()
		}
		w.tick()
		w.want(1, lander.Landed)
	})
}

// TestARefusedMoveIsToldAndTriedAgain: GitHub's rule does not know the Lander.
func TestARefusedMoveIsToldAndTriedAgain(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.ready(1)
	w.tick()
	w.gh.finishCI()
	w.gh.errMove = errors.New("Repository rule violations found")
	w.tick()
	w.tick()
	w.want(1, lander.InBatch)
	if len(w.told.owner) != 1 || w.told.owner[0].Kind != lander.EventRefused {
		t.Fatalf("the owner was told %+v, want one refusal", w.told.owner)
	}
	w.gh.errMove = nil
	w.tick()
	w.want(1, lander.Landed)
}

// TestTwoServersOneLeader: the second does nothing while the first leads; once
// the second took over, nothing the first still does is written, and it cannot
// begin a landing.
func TestTwoServersOneLeader(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.ready(1)
	w.tick()
	w.gh.finishCI()
	second := w.engine("b", lander.ModeOn)
	if err := second.Tick(w.ctx); err != nil {
		t.Fatal(err)
	}
	if w.gh.moves != 0 {
		t.Fatal("a server that does not lead moved main")
	}
	b := w.active()
	_, old, ok, err := w.pg.Lead(w.ctx, "a", w.now, time.Minute)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := w.pool.Exec(w.ctx, `UPDATE lander_state SET lease_until = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := w.pg.Lead(w.ctx, "b", w.now, time.Minute); err != nil || !ok {
		t.Fatalf("take over: %v, %v", ok, err)
	}
	if _, err := w.pg.BeginLanding(w.ctx, old, b, lander.ModeOn); !errors.Is(err, lander.ErrFenced) {
		t.Fatalf("the old leader began a landing: %v", err)
	}
	if err := w.pg.EndBatch(w.ctx, old, b, nil, ""); !errors.Is(err, lander.ErrFenced) {
		t.Fatalf("the old leader ended a batch: %v", err)
	}
	if w.active().State != lander.BatchTesting {
		t.Fatal("the old leader's write is there")
	}
	if err := second.Tick(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.want(1, lander.Landed)
	if w.gh.moves != 1 {
		t.Fatalf("main moved %d times", w.gh.moves)
	}
}

// TestALandingIsNotSentLateInALease.
func TestALandingIsNotSentLateInALease(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.ready(1)
	w.tick()
	w.gh.finishCI()
	calls := 0
	real := w.eng.Now
	w.eng.Now = func() time.Time { // the first reading takes the lease; the rest are 4 minutes on
		calls++
		if calls == 1 {
			return real()
		}
		return real().Add(4 * time.Minute)
	}
	w.tick()
	if w.gh.moves != 0 {
		t.Fatal("main was moved with a minute of the lease left")
	}
	w.eng.Now = real
	w.tick()
	w.want(1, lander.Landed)
}

// TestPracticeModeNeverMovesMain and says what it would have done. Other
// people's commits are counted, not told.
func TestPracticeModeNeverMovesMain(t *testing.T) {
	w := newWorld(t, lander.ModeShadow)
	w.ready(1)
	w.tick()
	w.gh.setMain(w.gh.commit("a person's own merge", w.gh.branches["main"]))
	w.gh.finishCI()
	w.tick()
	w.want(1, lander.WouldLand)
	if w.gh.moves != 0 || len(w.told.owner) != 0 {
		t.Fatalf("moves %d, told %+v", w.gh.moves, w.told.owner)
	}
	_, es, _, err := w.pg.Report(w.ctx, w.now)
	if err != nil || !slices.ContainsFunc(es, func(e lander.Event) bool { return e.Kind == lander.EventDirect && e.Count == 1 }) {
		t.Fatalf("events %+v, %v", es, err)
	}
}

// TestAConflictAloneIsRejected, and one with an earlier change only waits.
func TestAConflictAloneIsRejected(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.ready(1, 2)
	w.gh.conflict[w.gh.prs[2].HeadSHA] = true
	w.tick()
	w.want(2, lander.Waiting)
	w.gh.finishCI()
	w.tick()
	w.want(1, lander.Landed)
	w.tick()
	if c := w.want(2, lander.Rejected); c.Kind != lander.KindConflict {
		t.Fatalf("%+v", c)
	}
}

// TestARedPullRequestIsNotReviewed: no reviewer is spent on it, and it takes
// no place in a batch.
func TestARedPullRequestIsNotReviewed(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.gh.prRun(1, "failure")
	w.ask(1)
	w.tick()
	w.want(1, lander.Rejected)
	if n := w.review(lander.VendorClaude, approve(), ""); n != 0 {
		t.Fatalf("%d reviews were asked for", n)
	}
}

// TestOneChangeThatCannotBeReadHoldsNobodyElseUp.
func TestOneChangeThatCannotBeReadHoldsNobodyElseUp(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.ready(1, 2)
	delete(w.gh.prs, 1)
	w.tick()
	w.want(1, lander.Waiting)
	w.want(2, lander.InBatch)
}

// TestTheOwnerHearsOnceThatTheRuleChanged, and settles an edit by confirming
// the rule as it is now — only the one they were shown.
func TestTheOwnerHearsOnceThatTheRuleChanged(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.rules[0].UpdatedAt = t0.Add(time.Hour)
	w.tick()
	w.tick()
	if len(w.told.owner) != 1 || w.told.owner[0].Kind != lander.EventRule || !strings.Contains(w.told.owner[0].Text, "edited") {
		t.Fatalf("the owner was told %+v", w.told.owner)
	}
	st, err := w.pg.State(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.pg.ConfirmRule(w.ctx, st.RulePin, w.now); !errors.Is(err, lander.ErrDecision) {
		t.Fatalf("confirmed a rule that is not the one there: %v", err)
	}
	if err := w.pg.ConfirmRule(w.ctx, st.RuleNow, w.now); err != nil {
		t.Fatal(err)
	}
	w.tick()
	if len(w.told.owner) != 2 || w.told.owner[1].Kind != lander.EventLet {
		t.Fatalf("after confirming, told %+v; want that, and nothing of the rule", w.told.owner)
	}
	w.told.owner = w.told.owner[:1]
	w.gh.rules = nil
	w.tick()
	w.tick()
	if len(w.told.owner) != 2 || !strings.Contains(w.told.owner[1].Text, "No rule") {
		t.Fatalf("the owner was told %+v", w.told.owner)
	}
	// It comes back as it was, and goes again: that is news again.
	w.gh.rules = []officership.Ruleset{goodRule()}
	w.gh.rules[0].UpdatedAt = t0.Add(time.Hour)
	w.tick()
	w.gh.rules = nil
	w.tick()
	if len(w.told.owner) != 3 {
		t.Fatalf("told %d times, want 3", len(w.told.owner))
	}
}

// TestARuleThatCannotBeReadIsTold after an hour, not at the first error.
func TestARuleThatCannotBeReadIsTold(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.errRules = errors.New("403")
	w.tick()
	if len(w.told.owner) != 0 {
		t.Fatalf("told at once: %+v", w.told.owner)
	}
	w.now = w.now.Add(2 * time.Hour)
	w.tick()
	w.tick()
	if len(w.told.owner) != 1 {
		t.Fatalf("told %d times, want 1", len(w.told.owner))
	}
}

// TestTheScoreboardIsPublishedOncePerFinishedWeek, and when the owner asks.
func TestTheScoreboardIsPublishedOncePerFinishedWeek(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	var weeks []string
	w.eng.Publish = func(_ context.Context, _ lander.State, from, to time.Time) (int64, error) {
		weeks = append(weeks, from.Format("01-02")+" to "+to.Format("01-02 15:04"))
		return 9, nil
	}
	w.tick()
	if len(weeks) != 0 {
		t.Fatalf("published %v for a week with no Lander", weeks)
	}
	if err := w.pg.PublishNow(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.tick()
	w.tick()
	w.now = w.now.AddDate(0, 0, 8)
	w.tick()
	w.tick()
	if want := []string{"01-03 to 01-03 09:02", "01-03 to 01-10 00:00"}; !slices.Equal(weeks, want) {
		t.Fatalf("published %v, want %v", weeks, want)
	}
	if st, _ := w.pg.State(w.ctx); st.PageID != 9 {
		t.Fatalf("the page is %d", st.PageID)
	}
}

// TestAForkMadeOfAWaitingChangeEndsIt: the head's repository is read again
// before a batch is built.
func TestAForkMadeOfAWaitingChangeEndsIt(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.ready(1)
	w.gh.prs[1].HeadRepo = "someone/widgets"
	w.tick()
	w.want(1, lander.Gone)
}

// TestAPullRequestThatConflictsIsSentBack at once: GitHub runs no tests for
// one, so waiting for them would never end.
func TestAPullRequestThatConflictsIsSentBack(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.gh.runs = nil // none was started
	no := false
	w.gh.prs[1].Mergeable = &no
	w.ask(1)
	w.tick()
	if c := w.want(1, lander.Rejected); c.Kind != lander.KindConflict {
		t.Fatalf("%+v", c)
	}
}

// TestABatchGitHubWillNotBuildIsNotTriedForEver in silence.
func TestABatchGitHubWillNotBuildIsNotTriedForEver(t *testing.T) {
	t.Run("one change it will not merge", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.ready(1)
		w.gh.errMerge = errors.New("403 workflows permission")
		for range 12 {
			_ = w.eng.Tick(w.ctx)
			w.now = w.now.Add(time.Minute)
		}
		c := w.want(1, lander.NeedsOwner)
		if len(w.told.owner) != 1 || w.told.owner[0].Kind != lander.EventOwner {
			t.Fatalf("the owner was told %+v", w.told.owner)
		}
		w.gh.errMerge = nil
		if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAgain, "", w.now); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			w.tick()
			w.gh.finishCI()
		}
		w.want(1, lander.Landed)
	})
	t.Run("no branch may be made", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.ready(1)
		w.gh.errRef = errors.New("403 contents permission")
		for range 20 {
			_ = w.eng.Tick(w.ctx)
			w.now = w.now.Add(time.Minute)
		}
		w.want(1, lander.Waiting)
		if len(w.told.owner) != 1 || w.told.owner[0].Kind != lander.EventRefused {
			t.Fatalf("the owner was told %+v", w.told.owner)
		}
	})
}

// TestTheOwnerIsAskedAgainAboutTheSameChange: a second question about one
// change is a second notice, and the asker hears again too.
func TestTheOwnerIsAskedAgainAboutTheSameChange(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.ci = func([]string, int) string { return "cancelled" }
	w.ready(1)
	for i := 1; i <= 2; i++ {
		for range 30 {
			w.tick()
			w.gh.finishCI()
		}
		c := w.want(1, lander.NeedsOwner)
		if len(w.told.owner) != i || len(w.told.asker) != i {
			t.Fatalf("round %d: the owner was told %d times, the asker %d", i, len(w.told.owner), len(w.told.asker))
		}
		if err := w.pg.Decide(w.ctx, c.ID, lander.DecisionAgain, "", w.now); err != nil {
			t.Fatal(err)
		}
	}
}
