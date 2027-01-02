package lander_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
)

// blind is GitHub with some of its answers gone, by the method's name.
type blind struct {
	*fakeGitHub
	bad map[string]bool
}

func (b blind) no(method string) error {
	if b.bad[method] {
		return errors.New("GitHub answered 404 for " + method)
	}
	return nil
}

func (b blind) PR(ctx context.Context, n int) (officership.PR, error) {
	if err := b.no("PR"); err != nil {
		return officership.PR{}, err
	}
	return b.fakeGitHub.PR(ctx, n)
}
func (b blind) Looks(ctx context.Context, ns []int) map[int]officership.Look {
	if err := b.no("Looks"); err != nil {
		out := map[int]officership.Look{}
		for _, n := range ns {
			out[n] = officership.Look{Err: err}
		}
		return out
	}
	return b.fakeGitHub.Looks(ctx, ns)
}
func (b blind) Allowances() []officership.Allowance {
	if b.bad["Allowances"] {
		return nil
	}
	return b.fakeGitHub.Allowances()
}
func (b blind) PRFiles(ctx context.Context, n int) ([]officership.File, error) {
	if err := b.no("PRFiles"); err != nil {
		return nil, err
	}
	return b.fakeGitHub.PRFiles(ctx, n)
}
func (b blind) PRComments(ctx context.Context, n int) ([]officership.Comment, error) {
	if err := b.no("PRComments"); err != nil {
		return nil, err
	}
	return b.fakeGitHub.PRComments(ctx, n)
}
func (b blind) CommentTrail(ctx context.Context, n int) (officership.CommentTrail, error) {
	if err := b.no("CommentTrail"); err != nil {
		return officership.CommentTrail{}, err
	}
	return b.fakeGitHub.CommentTrail(ctx, n)
}
func (b blind) PRCommits(ctx context.Context, n int) ([]officership.CommitDetail, error) {
	if err := b.no("PRCommits"); err != nil {
		return nil, err
	}
	return b.fakeGitHub.PRCommits(ctx, n)
}
func (b blind) Compare(ctx context.Context, x, y string) (officership.Compare, error) {
	if err := b.no("Compare"); err != nil {
		return officership.Compare{}, err
	}
	return b.fakeGitHub.Compare(ctx, x, y)
}
func (b blind) Tree(ctx context.Context, sha string) (map[string]string, error) {
	if err := b.no("Tree"); err != nil {
		return nil, err
	}
	return b.fakeGitHub.Tree(ctx, sha)
}
func (b blind) Access(ctx context.Context) (officership.RepoOwner, error) {
	if err := b.no("Access"); err != nil {
		return officership.RepoOwner{}, err
	}
	return b.fakeGitHub.Access(ctx)
}
func (b blind) BranchSHA(ctx context.Context, x string) (string, error) {
	if err := b.no("BranchSHA"); err != nil {
		return "", err
	}
	return b.fakeGitHub.BranchSHA(ctx, x)
}
func (b blind) CommitDetail(ctx context.Context, sha string) (officership.CommitDetail, error) {
	if err := b.no("CommitDetail"); err != nil {
		return officership.CommitDetail{}, err
	}
	return b.fakeGitHub.CommitDetail(ctx, sha)
}
func (b blind) CreateRef(ctx context.Context, ref, sha string) error {
	if err := b.no("CreateRef"); err != nil {
		return err
	}
	return b.fakeGitHub.CreateRef(ctx, ref, sha)
}
func (b blind) MergeInto(ctx context.Context, x, y, m string) (string, error) {
	if err := b.no("MergeInto"); err != nil {
		return "", err
	}
	return b.fakeGitHub.MergeInto(ctx, x, y, m)
}
func (b blind) UpdateBranch(ctx context.Context, x, y, z string) error {
	if err := b.no("UpdateBranch"); err != nil {
		return err
	}
	return b.fakeGitHub.UpdateBranch(ctx, x, y, z)
}
func (b blind) DeleteBranch(ctx context.Context, x string) error {
	if err := b.no("DeleteBranch"); err != nil {
		return err
	}
	return b.fakeGitHub.DeleteBranch(ctx, x)
}
func (b blind) WorkflowRuns(ctx context.Context, x, y, z string) ([]officership.WorkflowRun, error) {
	if err := b.no("WorkflowRuns"); err != nil {
		return nil, err
	}
	return b.fakeGitHub.WorkflowRuns(ctx, x, y, z)
}
func (b blind) RunJobs(ctx context.Context, id int64) ([]officership.WorkflowJob, error) {
	if err := b.no("RunJobs"); err != nil {
		return nil, err
	}
	return b.fakeGitHub.RunJobs(ctx, id)
}
func (b blind) RerunFailedJobs(ctx context.Context, id int64) error {
	if err := b.no("RerunFailedJobs"); err != nil {
		return err
	}
	return b.fakeGitHub.RerunFailedJobs(ctx, id)
}
func (b blind) CancelRun(ctx context.Context, id int64) error {
	if err := b.no("CancelRun"); err != nil {
		return err
	}
	return b.fakeGitHub.CancelRun(ctx, id)
}
func (b blind) FileAt(ctx context.Context, path, ref string) ([]byte, error) {
	if err := b.no("FileAt"); err != nil {
		return nil, err
	}
	return b.fakeGitHub.FileAt(ctx, path, ref)
}
func (b blind) Rulesets(ctx context.Context) ([]officership.Ruleset, error) {
	if err := b.no("Rulesets"); err != nil {
		return nil, err
	}
	return b.fakeGitHub.Rulesets(ctx)
}

// told is the owner's notices of a kind that say what.
func (w *world) says(kind, what string) int {
	n := 0
	for _, e := range w.told.owner {
		if e.Kind == kind && strings.Contains(e.Text, what) {
			n++
		}
	}
	return n
}

func (w *world) hours(n int) {
	for range n * 2 {
		_ = w.eng.Tick(w.ctx)
		w.now = w.now.Add(30 * time.Minute)
	}
}

// TestNoFailureHidesTheWatch: with each of GitHub's answers gone in turn, and a
// batch under way, the rule is switched off and main is pushed to. Within hours
// the owner knows of both, or that the Lander cannot see it.
func TestNoFailureHidesTheWatch(t *testing.T) {
	calls := reflect.TypeFor[lander.GitHub]()
	var names []string
	for i := range calls.NumMethod() {
		names = append(names, calls.Method(i).Name)
	}
	own := reflect.TypeFor[blind]()
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			if m, ok := own.MethodByName(name); !ok || m.Type.NumIn() == 0 {
				t.Fatal("no stand-in")
			}
			w := newWorld(t, lander.ModeOn)
			w.ready(1, 2)
			w.tick()
			gh := blind{w.gh, map[string]bool{name: true}}
			if gh.no(name) == nil {
				t.Fatal("control")
			}
			w.eng.GH = gh
			w.gh.rules = nil
			w.gh.setMain(w.gh.commit("past everyone", w.gh.branches["main"]))
			w.hours(4)
			rule, direct := w.says(lander.EventRule, "No rule"), w.says(lander.EventDirect, "past everyone")
			main, noRule, app := w.says(lander.EventHealth, "read the main version"), w.says(lander.EventHealth, "read the rule"), w.says(lander.EventHealth, "read the repository")
			got := [5]int{rule, direct, main, noRule, app}
			want := [5]int{1, 1, 0, 0, 0}
			switch name {
			case "BranchSHA", "CommitDetail":
				want = [5]int{1, 0, 1, 0, 0}
			case "Rulesets":
				want = [5]int{0, 1, 0, 1, 0}
			case "Access":
				want = [5]int{1, 1, 0, 0, 1}
			}
			if got != want {
				t.Fatalf("told rule %d, push %d, blind to main %d, rule %d, repository %d; want %v\n%+v", rule, direct, main, noRule, app, want, w.told.owner)
			}
		})
	}
}

// TestTheAppTakenAwayIsTold: everything fails at once. One notice after an hour,
// none for the days it lasts, and one when it is back, with what happened.
func TestTheAppTakenAwayIsTold(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.tick()
	calls := reflect.TypeFor[lander.GitHub]()
	all := map[string]bool{}
	for i := range calls.NumMethod() {
		all[calls.Method(i).Name] = true
	}
	w.eng.GH = blind{w.gh, all}
	good := w.gh.rules
	w.gh.rules = nil
	_ = w.eng.Tick(w.ctx)
	if len(w.told.owner) != 0 {
		t.Fatalf("told at the first failure: %+v", w.told.owner)
	}
	w.hours(72)
	if len(w.told.owner) != 1 || w.says(lander.EventHealth, "read the repository on GitHub") != 1 {
		t.Fatalf("after 72 hours: %+v", w.told.owner)
	}
	if st, _ := w.pg.State(w.ctx); st.Blind(w.now) == "" {
		t.Fatal("the page says nothing of it")
	}
	w.gh.setMain(w.gh.commit("at night", w.gh.branches["main"]))
	w.gh.rules = good
	w.eng.GH = w.gh
	w.tick()
	if w.says(lander.EventHealth, "again") != 0 {
		t.Fatal("one good answer was taken for the end of it")
	}
	w.hours(2)
	if w.says(lander.EventHealth, "again, after 72 hours. One change reached the main version without the Lander meanwhile.") != 1 || w.says(lander.EventDirect, "at night") != 1 {
		t.Fatalf("when it is back: %+v", w.told.owner[1:])
	}
	// The next spell is news again.
	w.eng.GH = blind{w.gh, map[string]bool{"Rulesets": true}}
	w.hours(3)
	if w.says(lander.EventHealth, "read the rule") != 1 {
		t.Fatalf("a second spell: %+v", w.told.owner)
	}
}

// TestShortRecoveriesDoNotHideAnOutage: three days, readable for one pass in
// five. The owner hears of it within hours, once, and a change's day of waiting
// goes on through it.
func TestShortRecoveriesDoNotHideAnOutage(t *testing.T) {
	for name, bad := range map[string]map[string]bool{
		"the rule": {"Rulesets": true},
		"all":      {"Access": true, "BranchSHA": true, "Rulesets": true, "Looks": true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.gh.open(1)
			w.ask(1)
			for i := range 72 * 6 {
				w.eng.GH = blind{w.gh, bad}
				if i%5 == 4 {
					w.eng.GH = w.gh
				}
				_ = w.eng.Tick(w.ctx)
				w.now = w.now.Add(10 * time.Minute)
				if i == 12 && w.toldOf(lander.EventHealth) != 1 {
					t.Fatalf("after two hours: %+v", w.told.owner)
				}
			}
			if w.toldOf(lander.EventHealth) != 1 || w.says(lander.EventHealth, "of the last day, on and off") > 1 {
				t.Fatalf("after three days: %+v", w.told.owner)
			}
		})
	}
	// A few bad minutes a day are nothing.
	w := newWorld(t, lander.ModeOn)
	for i := range 72 * 6 {
		w.eng.GH = w.gh
		if i%72 == 0 {
			w.eng.GH = blind{w.gh, map[string]bool{"Rulesets": true}}
		}
		_ = w.eng.Tick(w.ctx)
		w.now = w.now.Add(10 * time.Minute)
	}
	if len(w.told.owner) != 0 {
		t.Fatalf("told of a few minutes: %+v", w.told.owner)
	}
}

// TestAReadErrorDoesNotRestartTheWait: a change that waits for one thing, with
// GitHub unreadable every other pass, is told of after a day.
func TestAReadErrorDoesNotRestartTheWait(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	for _, r := range w.gh.runs {
		r.finish("cancelled")
	}
	for i := range 30 * 2 {
		w.eng.GH = w.gh
		if i%2 == 1 {
			w.eng.GH = blind{w.gh, map[string]bool{"Looks": true}}
		}
		_ = w.eng.Tick(w.ctx)
		w.now = w.now.Add(30 * time.Minute)
	}
	if w.toldOf(lander.EventWait) != 1 {
		t.Fatalf("after 30 hours: %+v", w.told.owner)
	}
}

// TestAHeldChangeIsLookedAtSeldom, and at once when it is let go.
func TestAHeldChangeIsLookedAtSeldom(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.hold(1)
	w.tick()
	w.gh.looked = nil
	for range 60 {
		w.tick() // a minute
	}
	if n := len(w.gh.looked); n < 5 || n > 7 {
		t.Fatalf("looked at %d times in an hour", n)
	}
	w.release(1)
	w.gh.looked = nil
	w.tick()
	if len(w.gh.looked) != 1 {
		t.Fatal("not looked at when it was let go")
	}
}

// TestAnOrganizationsRepositoryNeedsItsOwnersNames: nothing lands, and the
// owner is told.
func TestAnOrganizationsRepositoryNeedsItsOwnersNames(t *testing.T) {
	for _, named := range []bool{false, true} {
		w := newWorld(t, lander.ModeOn)
		w.gh.org = true
		if named {
			w.eng.Cfg.OwnerLogins = []string{"someone"}
		}
		w.ready(1)
		for range 8 {
			_ = w.eng.Tick(w.ctx)
			w.gh.finishCI()
			w.now = w.now.Add(15 * time.Minute)
		}
		if landed := w.change(1).State == lander.Landed; landed != named || (w.says(lander.EventHealth, "owner_logins") == 1) == named {
			t.Fatalf("named %v: landed %v, told %+v", named, landed, w.told.owner)
		}
	}
}

// TestNobodyWaitsInSilence: the asker hears of a hold at once, and asker and
// owner once when a change has waited a day for the same thing.
func TestNobodyWaitsInSilence(t *testing.T) {
	waits := func(w *world, what string) (n int) {
		for _, x := range w.told.waits {
			if x == what {
				n++
			}
		}
		return n
	}
	t.Run("held", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.ask(1)
		w.tick()
		if err := w.pg.Hold(w.ctx, w.change(1).ID, lander.ByToken, w.now); err != nil {
			t.Fatal(err)
		}
		w.tick()
		w.tick()
		if waits(w, "1 held") != 1 {
			t.Fatalf("the asker was told %v", w.told.waits)
		}
	})
	for name, spoil := range map[string]func(w *world){
		"held with a token": func(w *world) { _ = w.pg.Hold(w.ctx, w.change(1).ID, lander.ByToken, w.now) },
		"a deleted comment": func(w *world) { w.gh.deleted[1] = []string{"E1"} },
		"unreadable":        func(w *world) { w.gh.broken[w.gh.prs[1].HeadSHA] = "pr" },
		"its tests were cancelled": func(w *world) {
			for _, r := range w.gh.runs {
				r.finish("cancelled")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.gh.open(1)
			w.ask(1)
			spoil(w)
			w.hours(20)
			if w.toldOf(lander.EventWait) != 0 || waits(w, "1 waits") != 0 {
				t.Fatalf("told before a day: %+v %v", w.told.owner, w.told.waits)
			}
			w.hours(60)
			if w.toldOf(lander.EventWait) != 1 || waits(w, "1 waits") != 1 {
				t.Fatalf("after days: the owner %+v, the asker %v", w.told.owner, w.told.waits)
			}
		})
	}
}

// TestABatchsBranchesCannotBeGuessed: a name is made with the batch and never
// again.
func TestABatchsBranchesCannotBeGuessed(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.ci = func([]string, int) string { return "cancelled" }
	w.ready(1)
	var names []string
	for range 8 {
		w.tick()
		if b, err := w.pg.ActiveBatch(w.ctx); err == nil && b != nil && !slices.Contains(names, b.BatchBranch()) {
			names = append(names, b.BatchBranch())
			if _, there := w.gh.branches[b.BatchBranch()]; !there {
				t.Fatalf("%s is not the branch that was made", b.BatchBranch())
			}
		}
		w.gh.finishCI()
	}
	if len(names) < 2 {
		t.Fatalf("control: %v", names)
	}
	ends := map[string]bool{}
	for _, n := range names {
		_, end, ok := strings.Cut(strings.TrimPrefix(n, lander.BatchPrefix), "-")
		if !ok || len(end) < 32 || ends[end] {
			t.Fatalf("%v", names)
		}
		ends[end] = true
	}
}
