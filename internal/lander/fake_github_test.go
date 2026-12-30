package lander_test

import (
	"context"
	"errors"
	"fmt"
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
	conflict map[string]bool // heads that do not merge
	runs     []*fakeRun
	rules    []officership.Ruleset
	moves    int // times main was moved by the Lander

	// ci is what a batch's run answers, from the heads merged in it; nil:
	// everything passes.
	ci func(heads []string, attempt int) string
	// The failures a test asks for.
	errPR, errRuns, errRules, errMove, errMerge, errRef error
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
}

const (
	testRepo = "acme/widgets"
	gateJob  = "publish gate (every test job green)"
	workflow = ".github/workflows/ci.yml"
	appID    = 4242
)

func newGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{t: t, commits: map[string]officership.CommitDetail{}, branches: map[string]string{}, prs: map[int]*officership.PR{},
		files: map[int][]officership.File{}, comments: map[int][]officership.Comment{}, conflict: map[string]bool{}}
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
	return *pr, nil
}

func (g *fakeGitHub) PRFiles(_ context.Context, n int) ([]officership.File, error) {
	return g.files[n], nil
}

func (g *fakeGitHub) PRComments(_ context.Context, n int) ([]officership.Comment, error) {
	return g.comments[n], nil
}

// PRCommits is the head and what it stands on, down to the first commit.
func (g *fakeGitHub) PRCommits(_ context.Context, n int) ([]officership.CommitDetail, error) {
	var out []officership.CommitDetail
	for c := g.commits[g.prs[n].HeadSHA]; len(c.Parents) > 0; c = g.commits[c.Parents[0]] {
		out = append(out, c)
	}
	return out, nil
}

func (g *fakeGitHub) Compare(_ context.Context, base, head string) (officership.Compare, error) {
	c := g.commits[head]
	if len(c.Parents) != 2 || c.Parents[0] != base {
		return officership.Compare{}, errors.New("these tests compare only a merge with what it was made on")
	}
	var out officership.Compare
	for n, pr := range g.prs {
		if pr.HeadSHA == c.Parents[1] {
			out.Files = append(out.Files, g.files[n]...)
		}
	}
	out.Files = append(out.Files, g.smuggled...)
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
	sha := g.commit(msg, g.branches[base], head)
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
	var out []officership.WorkflowRun
	for _, r := range slices.Backward(g.runs) {
		if r.SHA == sha && r.Event == event && r.Path == path {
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
