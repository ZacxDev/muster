package officership

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/officers"
)

// fakeGH is an in-memory GitHub for one repository. Nothing here talks to a
// network; every value is synthetic.
type fakeGH struct {
	mu         sync.Mutex
	slug       string
	prs        map[int]PR
	files      map[int][]File
	contents   map[string]string // "path@ref" -> body
	compares   map[string]Compare
	statuses   map[string]map[string]string
	checkRuns  map[string][]CheckRun // sha -> runs
	comments   map[int][]Comment
	branches   map[string]string
	tags       []TagRef
	tagObjects map[string]TagObject
	commits    map[string]commitInfo
	prsFor     map[string][]PR
	// closedInto is RecentlyClosedPRs' answer per base.
	closedInto map[string][]PR
	mergeErr   error
	refErr     error
	// existingRefs answer ErrRefExists on create.
	existingRefs map[string]bool
	// mergedInto is every head MergeInto merged into a branch, in order.
	mergedInto []string

	merged      []int
	mergedSHA   []string
	createdTags []string
	// taggerEmails is each created tag's tagger email, in order.
	taggerEmails []string
	createdRefs  []string
	// readied is every node id MarkReady was called with; readyErr fails it.
	readied  []string
	readyErr error
	// drafted is every node id ConvertToDraft was called with; draftErr fails
	// it. afterReady, when set, runs inside MarkReady once it converted (a
	// push racing the mutation).
	// byBranchErr, when set, fails PRsForBranch (still counted in byBranch).
	byBranchErr error
	// onPR, when set, may change what one PR read answers.
	onPR       func(n int, p *PR)
	drafted    []string
	draftErr   error
	afterReady func()
	// listed is what a newest-N window of the repository's pull requests
	// would hold (nothing reads it any more: a test sets it to show the gate
	// no longer depends on one); listCalls counts OfficerPRs calls;
	// commitTimes is what CommitTime answers.
	listed    []PR
	listCalls int
	// listSince is each OfficerPRs call's state and since bound, in order.
	listSince   []string
	commitTimes map[string]time.Time
	// closed is every pull request ClosePR closed; closeErr fails it.
	closed   []int
	closeErr error
	// all is EVERY pull request of the repository (PRsForBranch and
	// OfficerPRs read it).
	// byBranch counts PRsForBranch calls, compareCalls Compare's.
	all          []PR
	byBranch     int
	compareCalls int
	// deleted is every branch DeleteBranch deleted; deleteErr fails it.
	deleted   []string
	deleteErr error
	// creatorBlind makes OfficerPRs answer an empty list, as its author
	// filter does (not an error) for a login it does not match.
	creatorBlind bool
	// updated is every UpdateBranch that moved a branch ("branch
	// before->after"); updateErr fails every call. UpdateBranch is a
	// compare-and-swap here as on GitHub: a branch not at before is an error.
	updated   []string
	updateErr error
	// deletedRefs is every DeleteRef call; refsDeleteErr fails it.
	deletedRefs   []string
	refsDeleteErr error
	// openedDrafts is every OpenDraftPR, in order (its head branch);
	// openDraftErr fails it. An opened draft is added to all and prs as the
	// bot's own, numbered from nextPR (500 when 0). comments are every
	// CommentPR ("#n body"). branchErr fails every BranchSHA.
	openedDrafts []string
	openDraftErr error
	// openDraftErrFor fails OpenDraftPR of one head branch only.
	openDraftErrFor map[string]error
	nextPR          int
	prComments      []string
	branchErr       error
}

type commitInfo struct {
	tree    string
	parents []string
}

func newFakeGH() *fakeGH {
	return &fakeGH{slug: "ship-officer", prs: map[int]PR{}, files: map[int][]File{}, contents: map[string]string{},
		compares: map[string]Compare{}, statuses: map[string]map[string]string{}, checkRuns: map[string][]CheckRun{},
		comments: map[int][]Comment{}, branches: map[string]string{}, tagObjects: map[string]TagObject{},
		commits: map[string]commitInfo{}, prsFor: map[string][]PR{}, commitTimes: map[string]time.Time{}}
}

var errNotFound = errors.New("fake: not found")

func (f *fakeGH) AppSlug(context.Context) (string, error) { return f.slug, nil }
func (f *fakeGH) PR(_ context.Context, n int) (PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.prs[n]
	if !ok {
		return PR{}, errNotFound
	}
	if f.onPR != nil {
		f.onPR(n, &p) // a test's view of this read only
	}
	return p, nil
}
func (f *fakeGH) PRFiles(_ context.Context, n int) ([]File, error) { return f.files[n], nil }
func (f *fakeGH) Compare(_ context.Context, base, head string) (Compare, error) {
	f.mu.Lock()
	f.compareCalls++
	f.mu.Unlock()
	c, ok := f.compares[base+"..."+head]
	if !ok {
		return Compare{}, fmt.Errorf("fake: no comparison %s...%s", base, head)
	}
	return c, nil
}
func (f *fakeGH) Statuses(_ context.Context, sha string) (map[string]string, error) {
	return f.statuses[sha], nil
}
func (f *fakeGH) CheckRuns(_ context.Context, sha, name string) ([]CheckRun, error) {
	var out []CheckRun
	for _, r := range f.checkRuns[sha] {
		if r.Name == name {
			out = append(out, r)
		}
	}
	return out, nil
}
func (f *fakeGH) PRComments(_ context.Context, n int) ([]Comment, error) { return f.comments[n], nil }
func (f *fakeGH) FileAt(_ context.Context, path, ref string) ([]byte, error) {
	b, ok := f.contents[path+"@"+ref]
	if !ok {
		return nil, errNotFound
	}
	return []byte(b), nil
}
func (f *fakeGH) BranchSHA(_ context.Context, b string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.branchErr != nil {
		return "", f.branchErr
	}
	s, ok := f.branches[b]
	if !ok {
		return "", fmt.Errorf("%w: %s (%v)", ErrRefMissing, b, errNotFound)
	}
	return s, nil
}
func (f *fakeGH) Tags(context.Context) ([]TagRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]TagRef(nil), f.tags...), nil
}
func (f *fakeGH) TagObject(_ context.Context, sha string) (TagObject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tagObjects[sha]
	if !ok {
		return TagObject{}, errNotFound
	}
	return t, nil
}
func (f *fakeGH) Commit(_ context.Context, sha string) (string, []string, error) {
	c, ok := f.commits[sha]
	if !ok {
		return "", nil, errNotFound
	}
	return c.tree, c.parents, nil
}
func (f *fakeGH) PRsForCommit(_ context.Context, sha string) ([]PR, error) { return f.prsFor[sha], nil }
func (f *fakeGH) RecentlyClosedPRs(_ context.Context, base string) ([]PR, error) {
	return f.closedInto[base], nil
}
func (f *fakeGH) Merge(_ context.Context, n int, sha string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mergeErr != nil {
		return "", f.mergeErr
	}
	f.merged = append(f.merged, n)
	f.mergedSHA = append(f.mergedSHA, sha)
	f.branches["main"] = "squash" + sha // the base now points at the merge
	return "squash" + sha, nil
}
func (f *fakeGH) CreateTag(_ context.Context, name, msg, sha string, t Tagger) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	obj := "tagobj-" + name
	f.tagObjects[obj] = TagObject{SHA: obj, Tagger: t.Name, TaggedAt: t.When, TargetSHA: sha, TargetType: "commit", Message: msg}
	f.createdTags = append(f.createdTags, name)
	f.taggerEmails = append(f.taggerEmails, t.Email)
	return obj, nil
}
func (f *fakeGH) CreateRef(_ context.Context, ref, sha string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refErr != nil {
		return f.refErr
	}
	if f.existingRefs[ref] {
		return fmt.Errorf("%w: %s", ErrRefExists, ref)
	}
	f.createdRefs = append(f.createdRefs, ref+"="+sha)
	return nil
}
func (f *fakeGH) CreateCommit(_ context.Context, _, tree string, parents []string) (string, error) {
	return "revert-of-" + parents[0], nil
}
func (f *fakeGH) MergeInto(_ context.Context, base, head, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mergedInto = append(f.mergedInto, head)
	return "merged-" + head, nil
}
func (f *fakeGH) OpenPR(_ context.Context, _, head, base, _ string) (int, error) { return 900, nil }

func (f *fakeGH) OpenDraftPR(_ context.Context, title, head, base, body string) (PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openDraftErr != nil {
		return PR{}, f.openDraftErr
	}
	if err := f.openDraftErrFor[head]; err != nil {
		return PR{}, err
	}
	if f.nextPR == 0 {
		f.nextPR = 500
	}
	f.nextPR++
	p := PR{Number: f.nextPR, State: "open", Draft: true, Author: BotLogin(f.slug), AuthorType: "Bot", HeadRef: head,
		HeadSHA: f.branches[head], BaseRef: base, Title: title, Body: body}
	f.openedDrafts = append(f.openedDrafts, head)
	f.all = append(f.all, p)
	f.prs[p.Number] = p
	return p, nil
}

func (f *fakeGH) CommentPR(_ context.Context, n int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prComments = append(f.prComments, "#"+fmt.Sprint(n)+" "+body)
	return nil
}
func (f *fakeGH) MarkReady(_ context.Context, n int, nodeID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readyErr != nil {
		return f.readyErr
	}
	f.readied = append(f.readied, nodeID)
	if p, ok := f.prs[n]; ok && p.NodeID == nodeID {
		p.Draft = false
		f.prs[n] = p
	}
	if f.afterReady != nil {
		f.afterReady()
	}
	return nil
}

// ConvertToDraft records the node id (drafted) and makes the pull request a
// draft again; draftErr fails it.
func (f *fakeGH) ConvertToDraft(_ context.Context, n int, nodeID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.draftErr != nil {
		return f.draftErr
	}
	f.drafted = append(f.drafted, nodeID)
	if p, ok := f.prs[n]; ok && p.NodeID == nodeID {
		p.Draft = true
		f.prs[n] = p
	}
	return nil
}

func (f *fakeGH) ClosePR(_ context.Context, n int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closeErr != nil {
		return f.closeErr
	}
	f.closed = append(f.closed, n)
	for i := range f.listed {
		if f.listed[i].Number == n {
			f.listed[i].State = "closed"
		}
	}
	for i := range f.all {
		if f.all[i].Number == n {
			f.all[i].State = "closed"
		}
	}
	if p, ok := f.prs[n]; ok {
		p.State = "closed"
		f.prs[n] = p
	}
	return nil
}

func stateIs(want, have string) bool { return want == "all" || want == have }

func (f *fakeGH) PRsForBranch(_ context.Context, branch, state string) ([]PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byBranch++
	if f.byBranchErr != nil {
		return nil, f.byBranchErr
	}
	var out []PR
	for _, p := range f.all {
		if p.HeadRef == branch && stateIs(state, p.State) {
			out = append(out, p)
		}
	}
	return out, nil
}

// OfficerPRs answers every listed pull request of login in state, older than
// since or not (GitHub's last page read reaches past it too); since is
// recorded, per state.
func (f *fakeGH) OfficerPRs(_ context.Context, login, state string, since time.Time) ([]PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	f.listSince = append(f.listSince, state+"@"+since.UTC().Format(time.RFC3339))
	if f.creatorBlind {
		return nil, nil
	}
	var out []PR
	for _, p := range f.all {
		if p.Author == login && stateIs(state, p.State) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeGH) DeleteBranch(_ context.Context, branch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.deleted = append(f.deleted, branch)
	delete(f.branches, branch)
	return nil
}

func (f *fakeGH) UpdateBranch(_ context.Context, branch, before, after string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.updateErr != nil {
		return f.updateErr
	}
	if cur := f.branches[branch]; cur != before {
		return fmt.Errorf("fake: branch %s is at %s, not %s", branch, cur, before)
	}
	f.updated = append(f.updated, branch+" "+before+"->"+after)
	f.branches[branch] = after
	return nil
}

func (f *fakeGH) DeleteRef(_ context.Context, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedRefs = append(f.deletedRefs, ref)
	return f.refsDeleteErr
}

func (f *fakeGH) Branches(_ context.Context, prefix string) ([]Branch, error) {
	var out []Branch
	for name, sha := range f.branches {
		if len(name) >= len(prefix) && name[:len(prefix)] == prefix {
			out = append(out, Branch{Name: name, SHA: sha})
		}
	}
	return out, nil
}
func (f *fakeGH) CommitTime(_ context.Context, sha string) (time.Time, error) {
	t, ok := f.commitTimes[sha]
	if !ok {
		return time.Time{}, errNotFound
	}
	return t, nil
}

// fakeHQ is the HQ side of the gates.
type fakeHQ struct {
	mu         sync.Mutex
	enabled    bool
	enabledErr error
	noticeErr  error
	notices    []officers.Notice
	noticePath string
	preflight  officers.Preflight
	preErr     error
}

func (h *fakeHQ) Enabled(context.Context) (bool, error) { return h.enabled, h.enabledErr }
func (h *fakeHQ) PostNotice(_ context.Context, path string, n officers.Notice) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.noticeErr != nil {
		return h.noticeErr
	}
	h.noticePath = path
	h.notices = append(h.notices, n)
	return nil
}
func (h *fakeHQ) Preflight(context.Context) (officers.Preflight, error) { return h.preflight, h.preErr }

// fixture constants. 🔴 Every sha and name is pairwise distinct, and none
// equals a constant the gates spell.
const (
	fxRepo    = "example-org/example-web"
	fxHead    = "1111111111111111111111111111111111111111"
	fxMain    = "2222222222222222222222222222222222222222"
	fxPrevTag = "3333333333333333333333333333333333333333"
	fxPRHead  = "4444444444444444444444444444444444444444"
	fxPR      = 42
)

var fxChecks = []string{"ci / build", "ci / e2e", "ci / lint"}

func fxShip() *officers.Ship {
	return &officers.Ship{Stage: officers.StageRelease, Base: "main", BranchPrefix: "officer/", RequiredChecks: fxChecks,
		ReviewCheck: "pr-review", Migrations: "db/migrations/", SensitivePaths: []string{"internal/auth/", "*token*"},
		NoticePath: officers.DefaultNoticePath, NoticeChannel: "ch/example-alerts", ReleasesPerDay: 3, MinReleaseGap: 30 * time.Minute,
		Rollout: &officers.Rollout{HealthURL: "https://svc.example.test/healthz", VersionKey: "version", LiveReads: 2,
			LiveWithin: 20 * time.Minute, HealthyFor: 2 * time.Minute, Interval: 30 * time.Second, Rollback: officers.RollbackOff,
			RollbackWithin: 10 * time.Minute}}
}

func ptrBool(b bool) *bool { return &b }

// greenMergeFixture: a pull request that passes every merge gate.
func greenMergeFixture() (*Gates, *fakeGH, *fakeHQ) {
	gh := newFakeGH()
	hq := &fakeHQ{enabled: true}
	gh.prs[fxPR] = PR{Number: fxPR, State: "open", Mergeable: ptrBool(true), Author: BotLogin(gh.slug), AuthorType: "Bot",
		HeadRef: "officer/17-fix-thing", HeadSHA: fxHead, HeadRepo: fxRepo, BaseRef: "main", BaseRepo: fxRepo, Title: "fix the thing"}
	gh.compares["main..."+fxHead] = Compare{Status: "ahead", AheadBy: 2}
	gh.statuses[fxHead] = map[string]string{"ci / build": "success", "ci / e2e": "success", "ci / lint": "success"}
	gh.checkRuns[fxHead] = []CheckRun{{ID: 5, Name: "pr-review", Status: "completed", Conclusion: "success", AppSlug: "reviewer"}}
	gh.files[fxPR] = []File{{Path: "internal/web/handler.go", Status: "modified"}, {Path: "db/migrations/0090_add.sql", Status: "added"}}
	gh.contents["db/migrations/0090_add.sql@"+fxHead] = "CREATE TABLE widgets (id bigint);\nALTER TABLE things ADD COLUMN note text;"
	// The base the gates check, and the merge GitHub makes on top of it.
	gh.branches["main"] = fxMain
	gh.commits["squash"+fxHead] = commitInfo{tree: "tree-merged", parents: []string{fxMain}}
	g := &Gates{OfficerID: "engineering:example-web", Repo: fxRepo, Ship: fxShip(), GH: gh, HQ: hq,
		Now:      func() time.Time { return time.Date(2000, 1, 5, 15, 0, 0, 0, time.UTC) },
		InFlight: func() (string, bool) { return "", false }}
	return g, gh, hq
}
