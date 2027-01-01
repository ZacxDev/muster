package lander_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
)

// fakeGitHub is one repository: commits, branches, pull requests, runs and
// rulesets. It behaves as GitHub does where the Lander depends on it: a merge
// makes a commit of the two parents, main moves only by a compare-and-swap
// that is a fast-forward, a push to a lander-batch branch starts a run, and a
// pull request reads as merged once main contains its head.
type fakeGitHub struct {
	t        *testing.T
	n        int
	commits  map[string]officership.CommitDetail
	branches map[string]string
	prs      map[int]*officership.PR
	files    map[int][]officership.File
	comments map[int][]officership.Comment
	deleted  map[int][]string // the timeline's ids of the owner's deleted comments
	edited   map[int][]string // the keys of comments that held before they were edited
	// trees is every commit's files, moved what main renamed since the pull
	// requests were made (old path to new), and patches what each merge did.
	trees   map[string]map[string]string
	moved   map[string]string
	patches map[string]map[string]string
	// broken makes every call about a head, and about any commit holding it,
	// fail in the ways named: "pr", "merge", "files", "tree", "branch", "runs",
	// "move".
	broken map[string]string
	// texts is what files hold (write).
	texts    map[string]string
	conflict map[string]bool // heads that do not merge
	runs     []*fakeRun
	rules    []officership.Ruleset
	moves    int // times main was moved by the Lander
	looked   [][]int
	left     []officership.Allowance
	lookCost int
	org      bool // the repository is an organization's

	// ci is what a batch's run answers, from the heads merged in it; nil:
	// everything passes.
	ci func(heads []string, attempt int) string
	// The failures a test asks for.
	errPR, errRuns, errRules, errMove, errMerge, errRef, errCompare error
	// onMerge runs before a merge, tamper changes the commit it made, and
	// smuggled are files a merge changes that its pull request does not.
	onMerge  func(branch string)
	tamper   func(c *officership.CommitDetail)
	smuggled []officership.File
	// onMove runs inside the request that moves main, before it.
	onMove func()
	// lateMove makes the move happen and its answer an error.
	lateMove bool
}

type fakeRun struct {
	officership.WorkflowRun
	jobs      []officership.WorkflowJob
	heads     []string
	cancelled bool
	// unlisted leaves it out of the list of runs, as GitHub does now and then.
	unlisted bool
}

const (
	testRepo = "acme/widgets"
	gateJob  = "publish gate (every test job green)"
	workflow = ".github/workflows/ci.yml"
	appID    = 4242
)

func newGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{t: t, commits: map[string]officership.CommitDetail{}, branches: map[string]string{}, prs: map[int]*officership.PR{},
		files: map[int][]officership.File{}, comments: map[int][]officership.Comment{}, conflict: map[string]bool{},
		deleted: map[int][]string{}, edited: map[int][]string{}, trees: map[string]map[string]string{"": {"README.md": "r", "internal/auth/door.go": "d", "a.go": "a"}},
		moved: map[string]string{}, patches: map[string]map[string]string{}, broken: map[string]string{}, texts: map[string]string{}}
	g.branches["main"] = g.commit("first")
	g.rules = []officership.Ruleset{goodRule()}
	return g
}

func goodRule() officership.Ruleset {
	return officership.Ruleset{ID: 7, Name: "only the Lander", Target: "branch", Enforcement: "active", Include: []string{"refs/heads/main"},
		Rules: map[string]string{"update": "", "deletion": "", "non_fast_forward": ""}, CanBypass: "always", UpdatedAt: t0}
}

func (g *fakeGitHub) commit(msg string, parents ...string) string {
	g.n++
	sha := fmt.Sprintf("%040x", 0xa0000+g.n)
	g.commits[sha] = officership.CommitDetail{SHA: sha, Parents: parents, Message: msg, At: t0}
	from := ""
	if len(parents) > 0 {
		from = parents[0]
	}
	g.trees[sha] = maps.Clone(g.trees[from])
	return sha
}

// open opens pull request n from a branch off main, its own run green.
func (g *fakeGitHub) open(n int) string {
	head := g.commit(fmt.Sprintf("work of %d", n), g.branches["main"])
	g.prs[n] = &officership.PR{Number: n, State: "open", Title: fmt.Sprintf("Change %d", n), HeadRef: fmt.Sprintf("topic-%d", n), HeadSHA: head,
		HeadRepo: testRepo, BaseRef: "main", BaseRepo: testRepo}
	g.files[n] = []officership.File{{Path: fmt.Sprintf("internal/x/f%d.go", n), Status: "added"}}
	g.prRun(n, "success")
	return head
}

// push gives pull request n a new head.
func (g *fakeGitHub) push(n int) string {
	pr := g.prs[n]
	pr.HeadSHA = g.commit("more", pr.HeadSHA)
	g.prRun(n, "success")
	return pr.HeadSHA
}

func (g *fakeGitHub) prRun(n int, conclusion string) *fakeRun {
	r := g.run(g.prs[n].HeadSHA, "pull_request", g.prs[n].HeadRef)
	r.finish(conclusion)
	return r
}

func (g *fakeGitHub) run(sha, event, branch string) *fakeRun {
	g.n++
	r := &fakeRun{WorkflowRun: officership.WorkflowRun{ID: int64(g.n), Path: workflow, Event: event, Branch: branch, SHA: sha, Status: "in_progress", Attempt: 1,
		URL: fmt.Sprintf("https://example.test/runs/%d", g.n), CreatedAt: t0}}
	g.runs = append(g.runs, r)
	return r
}

func (r *fakeRun) finish(conclusion string) {
	r.Status, r.Conclusion = "completed", conclusion
	job := conclusion
	if conclusion != "success" {
		job = "failure"
	}
	r.jobs = []officership.WorkflowJob{{Name: "build", Status: "completed", Conclusion: job, URL: r.URL + "/build"},
		{Name: gateJob, Status: "completed", Conclusion: job, URL: r.URL + "/gate"}}
	if conclusion == "cancelled" {
		r.jobs[0].Conclusion, r.jobs[1].Conclusion = "cancelled", "skipped"
	}
}

// finishCI ends every batch run still going, as ci says.
func (g *fakeGitHub) finishCI() {
	for _, r := range g.runs {
		if r.Event != "push" || r.Status == "completed" {
			continue
		}
		c := "success"
		if g.ci != nil {
			c = g.ci(r.heads, r.Attempt)
		}
		r.finish(c)
	}
}

func (g *fakeGitHub) batchRun() *fakeRun {
	g.t.Helper()
	for _, r := range slices.Backward(g.runs) {
		if r.Event == "push" {
			return r
		}
	}
	g.t.Fatal("no batch run was started")
	return nil
}

func (g *fakeGitHub) contains(tip, sha string) bool {
	todo := []string{tip}
	seen := map[string]bool{}
	for len(todo) > 0 {
		x := todo[0]
		todo = todo[1:]
		if x == sha {
			return true
		}
		if !seen[x] {
			seen[x] = true
			todo = append(todo, g.commits[x].Parents...)
		}
	}
	return false
}

func (g *fakeGitHub) setMain(sha string) {
	g.branches["main"] = sha
	for _, pr := range g.prs {
		if g.contains(sha, pr.HeadSHA) {
			pr.Merged, pr.State = true, "closed"
		}
	}
}

// --- lander.GitHub ---

func (g *fakeGitHub) PR(_ context.Context, n int) (officership.PR, error) {
	if g.errPR != nil {
		return officership.PR{}, g.errPR
	}
	pr, ok := g.prs[n]
	if !ok {
		return officership.PR{}, errors.New("404")
	}
	if err := g.fails("pr", pr.HeadSHA); err != nil {
		return officership.PR{}, err
	}
	return *pr, nil
}

func (g *fakeGitHub) PRFiles(_ context.Context, n int) ([]officership.File, error) {
	return g.files[n], g.fails("files", g.prs[n].HeadSHA)
}

// fails is the error a broken head gives for what, on it or on a merge of it.
func (g *fakeGitHub) fails(what, sha string) error {
	for head, how := range g.broken {
		if how != what {
			continue
		}
		for x := sha; x != ""; {
			c := g.commits[x]
			if x == head || (len(c.Parents) == 2 && c.Parents[1] == head) {
				return errors.New("500 about " + what)
			}
			if x = ""; len(c.Parents) == 2 {
				x = c.Parents[0]
			}
		}
	}
	return nil
}

func (g *fakeGitHub) CommentTrail(_ context.Context, n int) (officership.CommentTrail, error) {
	return officership.CommentTrail{Deleted: g.deleted[n], EditedHolds: g.edited[n]}, nil
}

func (g *fakeGitHub) Access(context.Context) (officership.RepoOwner, error) {
	return officership.RepoOwner{Login: "o", Organization: g.org}, nil
}

func (g *fakeGitHub) Allowances() []officership.Allowance { return slices.Clone(g.left) }

func (g *fakeGitHub) Looks(ctx context.Context, ns []int) map[int]officership.Look {
	g.looked = append(g.looked, slices.Clone(ns))
	for i := range g.left {
		g.left[i].Left -= g.lookCost
	}
	out := map[int]officership.Look{}
	for _, n := range ns {
		var l officership.Look
		if l.PR, l.Err = g.PR(ctx, n); l.Err == nil {
			l.Comments, l.Err = g.PRComments(ctx, n)
			l.Trail, _ = g.CommentTrail(ctx, n)
		}
		out[n] = l
	}
	return out
}

func (g *fakeGitHub) Tree(_ context.Context, sha string) (map[string]string, error) {
	t, ok := g.trees[sha]
	if !ok {
		return nil, errors.New("404")
	}
	return maps.Clone(t), g.fails("tree", sha)
}

// apply puts files' changes into the tree of merge sha, following moved.
func (g *fakeGitHub) apply(sha string, files []officership.File) {
	t := g.trees[sha]
	if g.patches[sha] == nil {
		g.patches[sha] = map[string]string{}
	}
	for _, f := range files {
		at := f.Path
		if to, ok := g.moved[at]; ok && f.Status == "modified" {
			at = to
		}
		if f.Previous != "" {
			delete(t, f.Previous)
		}
		if f.Status == "removed" {
			delete(t, at)
			continue
		}
		t[at] += "+" + f.Patch + sha
		g.patches[sha][at] = f.Patch
	}
}

// rename is someone's commit on main that moves a file.
func (g *fakeGitHub) rename(from, to string) {
	sha := g.commit("move a file", g.branches["main"])
	g.trees[sha][to] = g.trees[sha][from]
	delete(g.trees[sha], from)
	g.moved[from] = to
	g.setMain(sha)
}

// FileAt is a file that write put there, at that commit or one before it.
func (g *fakeGitHub) FileAt(_ context.Context, path, ref string) ([]byte, error) {
	for {
		if b, ok := g.texts[ref+" "+path]; ok {
			return []byte(b), nil
		}
		c := g.commits[ref]
		if len(c.Parents) == 0 {
			return nil, errors.New("404")
		}
		ref = c.Parents[0]
	}
}

// write is what file path holds from commit sha on.
func (g *fakeGitHub) write(sha, path, text string) { g.texts[sha+" "+path] = text }

func (g *fakeGitHub) PRComments(_ context.Context, n int) ([]officership.Comment, error) {
	return g.comments[n], nil
}

// PRCommits is the head and what it stands on, as far as main does not have it.
func (g *fakeGitHub) PRCommits(_ context.Context, n int) ([]officership.CommitDetail, error) {
	var out []officership.CommitDetail
	for c := g.commits[g.prs[n].HeadSHA]; len(c.Parents) > 0 && !g.contains(g.branches["main"], c.SHA); c = g.commits[c.Parents[0]] {
		out = append(out, c)
	}
	return out, nil
}

func (g *fakeGitHub) Compare(_ context.Context, base, head string) (officership.Compare, error) {
	if base == "main" { // a pull request's commit, and where it left main
		for n, pr := range g.prs {
			if pr.HeadSHA == head {
				from := head
				for !g.contains(g.branches["main"], from) {
					from = g.commits[from].Parents[0]
				}
				return officership.Compare{Files: g.files[n], MergeBase: from}, g.errCompare
			}
		}
	}
	var out officership.Compare
	was, is := g.trees[base], g.trees[head]
	for f, now := range is {
		if old, there := was[f]; !there {
			out.Files = append(out.Files, officership.File{Path: f, Status: "added", Patch: g.patches[head][f]})
		} else if old != now {
			out.Files = append(out.Files, officership.File{Path: f, Status: "modified", Patch: g.patches[head][f]})
		}
	}
	if len(out.Files) >= 300 {
		return officership.Compare{}, errors.New("larger than GitHub lists in one answer")
	}
	return out, nil
}

func (g *fakeGitHub) BranchSHA(_ context.Context, b string) (string, error) {
	if sha, ok := g.branches[b]; ok {
		return sha, nil
	}
	return "", officership.ErrRefMissing
}

func (g *fakeGitHub) CommitDetail(_ context.Context, sha string) (officership.CommitDetail, error) {
	c, ok := g.commits[sha]
	if !ok {
		return c, errors.New("no such commit")
	}
	return c, nil
}

func (g *fakeGitHub) CreateRef(_ context.Context, ref, sha string) error {
	if g.errRef != nil {
		return g.errRef
	}
	b := strings.TrimPrefix(ref, "refs/heads/")
	if _, ok := g.branches[b]; ok {
		return officership.ErrRefExists
	}
	g.branches[b] = sha
	if strings.HasPrefix(b, "lander-batch/") {
		if err := g.fails("branch", sha); err != nil {
			delete(g.branches, b)
			return err
		}
		r := g.run(sha, "push", b)
		for x := sha; len(g.commits[x].Parents) == 2; x = g.commits[x].Parents[0] {
			r.heads = append(r.heads, g.commits[x].Parents[1])
		}
	}
	return nil
}

func (g *fakeGitHub) MergeInto(_ context.Context, base, head, msg string) (string, error) {
	if g.conflict[head] {
		return "", officership.ErrMergeConflict
	}
	if g.errMerge != nil {
		return "", g.errMerge
	}
	if g.onMerge != nil {
		g.onMerge(base)
	}
	if err := g.fails("merge", head); err != nil {
		return "", err
	}
	sha := g.commit(msg, g.branches[base], head)
	for n, pr := range g.prs {
		if pr.HeadSHA == head {
			g.apply(sha, g.files[n])
			break
		}
	}
	g.apply(sha, g.smuggled)
	if g.tamper != nil {
		c := g.commits[sha]
		g.tamper(&c)
		g.commits[sha] = c
	}
	g.branches[base] = sha
	return sha, nil
}

func (g *fakeGitHub) UpdateBranch(_ context.Context, b, before, after string) error {
	if g.onMove != nil {
		g.onMove()
	}
	if g.errMove != nil {
		return g.errMove
	}
	if err := g.fails("move", after); err != nil {
		return err
	}
	if g.branches[b] != before || !g.contains(after, before) {
		return errors.New("not at the expected commit")
	}
	g.moves++
	g.setMain(after)
	if g.lateMove {
		return errors.New("timeout")
	}
	return nil
}

func (g *fakeGitHub) DeleteBranch(_ context.Context, b string) error {
	if _, ok := g.branches[b]; !ok {
		return errors.New("422")
	}
	delete(g.branches, b)
	return nil
}

func (g *fakeGitHub) WorkflowRuns(_ context.Context, path, sha, event string) ([]officership.WorkflowRun, error) {
	if g.errRuns != nil {
		return nil, g.errRuns
	}
	if err := g.fails("runs", sha); err != nil && event == "push" {
		return nil, err
	}
	var out []officership.WorkflowRun
	for _, r := range slices.Backward(g.runs) {
		if r.SHA == sha && r.Event == event && r.Path == path && !r.unlisted {
			out = append(out, r.WorkflowRun)
		}
	}
	return out, nil
}

func (g *fakeGitHub) RunJobs(_ context.Context, id int64) ([]officership.WorkflowJob, error) {
	for _, r := range g.runs {
		if r.ID == id {
			return r.jobs, nil
		}
	}
	return nil, errors.New("404")
}

func (g *fakeGitHub) RerunFailedJobs(_ context.Context, id int64) error {
	for _, r := range g.runs {
		if r.ID == id {
			r.Attempt++
			r.Status, r.Conclusion, r.jobs = "in_progress", "", nil
		}
	}
	return nil
}

func (g *fakeGitHub) CancelRun(_ context.Context, id int64) error {
	for _, r := range g.runs {
		if r.ID == id {
			r.cancelled = true
			r.finish("cancelled")
		}
	}
	return nil
}

func (g *fakeGitHub) Rulesets(context.Context) ([]officership.Ruleset, error) {
	return g.rules, g.errRules
}

var _ lander.GitHub = (*fakeGitHub)(nil)

var t0 = time.Date(2000, 1, 3, 9, 0, 0, 0, time.UTC) // a Monday
