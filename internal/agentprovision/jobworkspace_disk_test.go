package agentprovision

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agentprovision/worktreetest"
	"github.com/ZacxDev/muster/internal/agentspec"
	"golang.org/x/sys/unix"
)

// WHAT A REVIEW WORKER'S VOLUME GROWS BY, PER JOB: the git objects a job's
// pull-request fetch brings in, and the CLI transcript of the job's lane.

// advanceOrigin gives the fixture's origin n more commits on main (each
// adding a file of its own, pairwise distinct), then pushes each pull request
// in prs as one commit on top of that new main. The agent's checkout is NOT
// fetched: its origin/main stays where the fixture cloned it, as a worker's
// does between restarts. It returns each pull request's head.
func advanceOrigin(t *testing.T, r worktreetest.Repo, n int, prs ...int) map[int]string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src")
	worktreetest.Git(t, "", "clone", "-q", "file://"+r.Origin, src)
	for i := 0; i < n; i++ {
		name := "m" + strconv.Itoa(i)
		if err := os.WriteFile(filepath.Join(src, name), []byte(strings.Repeat(name+"\n", 50)), 0o644); err != nil {
			t.Fatal(err)
		}
		worktreetest.Git(t, src, "add", "--", name)
		worktreetest.Git(t, src, "commit", "-q", "-m", name)
	}
	worktreetest.Git(t, src, "push", "-q", "origin", "main")
	heads := map[int]string{}
	for _, pr := range prs {
		p := strconv.Itoa(pr)
		worktreetest.Git(t, src, "checkout", "-q", "-B", "pr"+p, "main")
		if err := os.WriteFile(filepath.Join(src, "pr-"+p), []byte("pull request "+p+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		worktreetest.Git(t, src, "add", "--", "pr-"+p)
		worktreetest.Git(t, src, "commit", "-q", "-m", "pr "+p)
		heads[pr] = worktreetest.Git(t, src, "rev-parse", "HEAD")
		worktreetest.Git(t, src, "push", "-q", "origin", "HEAD:refs/pull/"+p+"/head")
	}
	return heads
}

// TestAStaleCheckoutFetchesTheDefaultBranchOnceNotOnEveryJob: the agent's
// checkout was cloned before the default branch gained 80 commits (240
// objects), and two jobs then run on two pull requests on top of the new main.
// The SECOND job's preparation adds at most the pull request's own 3 objects.
//
// Without a persistent ref at the default branch's tip, a job's fetch can offer
// only the clone's old main as common ground, so it downloads the 80 commits
// again; the job's ref is deleted when the job ends, so the NEXT job cannot
// offer them either, and every job leaves another full copy in a new pack.
//
// THE POSITIVE CONTROL is the first job: it must add at least those 240
// objects, or the fixture does not carry the gap.
func TestAStaleCheckoutFetchesTheDefaultBranchOnceNotOnEveryJob(t *testing.T) {
	a, d := newWorkspaceAdapter(t)
	r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
	a.anonGitBase = r.AnonBase
	heads := advanceOrigin(t, r, 80, 9, 11)
	ctx := context.Background()

	before := objectCount(t, r.Checkout)
	if _, err := a.PrepareJobWorktree(ctx, workspaceAgent, 41, worktreetest.RepoName, 9, heads[9], "", ""); err != nil {
		t.Fatalf("prepare (pull request 9): %v", err)
	}
	first := objectCount(t, r.Checkout) - before
	t.Logf("first job added %d object(s)", first)
	if first < 240 {
		t.Fatalf("control: the first job added only %d objects; the fixture does not carry the stale default branch", first)
	}
	if err := a.RemoveJobWorktree(ctx, workspaceAgent, 41); err != nil {
		t.Fatal(err)
	}

	before = objectCount(t, r.Checkout)
	if _, err := a.PrepareJobWorktree(ctx, workspaceAgent, 42, worktreetest.RepoName, 11, heads[11], "", ""); err != nil {
		t.Fatalf("prepare (pull request 11): %v", err)
	}
	added := objectCount(t, r.Checkout) - before
	t.Logf("second job added %d object(s)", added)
	if added > 3 {
		t.Fatalf("the second job added %d objects, want at most 3 (its pull request's own): the default branch's history was downloaded again", added)
	}
	if err := a.RemoveJobWorktree(ctx, workspaceAgent, 42); err != nil {
		t.Fatal(err)
	}
	// The ref that holds the default branch's history outlives the job: the
	// removal and the sweep delete refs/muster-jobs/* only.
	if _, err := a.SweepJobWorktrees(ctx, workspaceAgent); err != nil {
		t.Fatal(err)
	}
	main := worktreetest.Git(t, r.Origin, "rev-parse", "main")
	if got := worktreetest.Git(t, r.Checkout, "rev-parse", DefaultBranchTipRef); got != main {
		t.Fatalf("%s = %s after the jobs and the sweep, want the origin's main %s", DefaultBranchTipRef, got, main)
	}
}

// projectDirName is the directory the CLI keeps a session's transcripts in
// for the working directory dir: every byte that is not an ASCII letter or
// digit becomes '-' (the pinned CLI: /data/workspace/.muster-jobs/12 →
// -data-workspace--muster-jobs-12).
func projectDirName(dir string) string {
	b := []byte(dir)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	return string(b)
}

// mkAged makes directory p (with one transcript in it) last modified age ago.
func mkAged(t *testing.T, p string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(p, "s.jsonl")
	if err := os.WriteFile(f, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	for _, x := range []string{f, p} {
		if err := os.Chtimes(x, at, at); err != nil {
			t.Fatal(err)
		}
	}
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// TestRemovingAJobPrunesOnlyOldJobTranscripts: the removal of a job's
// worktree also deletes the CLI's project directories of EARLIER job lanes
// last modified more than JobTranscriptRetention ago. Kept: a job's that is
// younger (60 h: past the 48 h usage read-back, under the retention; 1 h), the
// agent's own checkout's project however old, a name that is the job prefix
// with a non-numeric tail, a symlink with a job's name (and its target), and
// an old directory whose transcript was written 40 h ago, and one whose
// SUBAGENT's transcript (two levels down) was.
func TestRemovingAJobPrunesOnlyOldJobTranscripts(t *testing.T) {
	a, d := newWorkspaceAdapter(t)
	proj := filepath.Join(d.root, ".claude-config", "projects")
	jobPfx := projectDirName(filepath.Join(d.root, ".muster-jobs")) + "-"

	old := filepath.Join(proj, jobPfx+"100")
	mid := filepath.Join(proj, jobPfx+"101")
	young := filepath.Join(proj, jobPfx+"102")
	primary := filepath.Join(proj, projectDirName(filepath.Join(d.root, "widgets")))
	odd := filepath.Join(proj, jobPfx+"12x")
	target := filepath.Join(d.root, "elsewhere")
	link := filepath.Join(proj, jobPfx+"103")
	mkAged(t, old, 96*time.Hour)
	mkAged(t, mid, 60*time.Hour)
	mkAged(t, young, time.Hour)
	mkAged(t, primary, 96*time.Hour)
	mkAged(t, odd, 96*time.Hour)
	mkAged(t, target, 96*time.Hour)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	// The LINK's own mtime old too (find's -mmin reads the link, not its
	// target), so only its not being a directory keeps it.
	at := unix.NsecToTimespec(time.Now().Add(-96 * time.Hour).UnixNano())
	if err := unix.UtimesNanoAt(unix.AT_FDCWD, link, []unix.Timespec{at, at}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		t.Fatal(err)
	}

	// A lane that kept appending: its directory is 96 h old, its transcript
	// was last written 40 h ago (inside ccd's 48 h usage read-back).
	live := filepath.Join(proj, jobPfx+"104")
	mkAged(t, live, 96*time.Hour)
	at40 := time.Now().Add(-40 * time.Hour)
	if err := os.Chtimes(filepath.Join(live, "s.jsonl"), at40, at40); err != nil {
		t.Fatal(err)
	}

	// A subagent that kept writing: its directory and the session's own
	// transcript are 96 h old, <session>/subagents/x.jsonl was written 40 h ago.
	sub := filepath.Join(proj, jobPfx+"105")
	mkAged(t, sub, 96*time.Hour)
	subFile := filepath.Join(sub, "s", "subagents", "x.jsonl")
	if err := os.MkdirAll(filepath.Dir(subFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, x := range []string{filepath.Join(sub, "s", "subagents"), filepath.Join(sub, "s"), sub} {
		if err := os.Chtimes(x, time.Now().Add(-96*time.Hour), time.Now().Add(-96*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(subFile, at40, at40); err != nil {
		t.Fatal(err)
	}

	if err := a.RemoveJobWorktree(context.Background(), workspaceAgent, 41); err != nil {
		t.Fatal(err)
	}
	if exists(old) {
		t.Errorf("the 96 h old job transcript %s was not pruned", old)
	}
	for _, p := range []string{mid, young, primary, odd, link, filepath.Join(target, "s.jsonl"), filepath.Join(live, "s.jsonl"), subFile} {
		if !exists(p) {
			t.Errorf("%s was pruned; it must be kept", p)
		}
	}
}

// TestJobTranscriptPruningIsBatched: one removal deletes at most
// jobTranscriptPruneBatch old job transcripts (a backlog of tens of thousands
// is worked off over several jobs, inside the removal's timeout); the next
// removal takes the rest. As many YOUNG job transcripts sit among them,
// created interleaved with the old, so whatever order the directory lists in,
// a batch that counted young ones too would delete fewer than a full batch of
// old ones: the batch is of OLD directories only. The young are all kept.
func TestJobTranscriptPruningIsBatched(t *testing.T) {
	a, d := newWorkspaceAdapter(t)
	proj := filepath.Join(d.root, ".claude-config", "projects")
	jobPfx := projectDirName(filepath.Join(d.root, ".muster-jobs")) + "-"
	n := jobTranscriptPruneBatch + 7
	for i := 1; i <= n; i++ {
		mkAged(t, filepath.Join(proj, jobPfx+strconv.Itoa(1000+2*i)), 96*time.Hour)
		mkAged(t, filepath.Join(proj, jobPfx+strconv.Itoa(1001+2*i)), time.Hour)
	}
	left := func() (old, young int) {
		es, err := os.ReadDir(proj)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			id, err := strconv.Atoi(strings.TrimPrefix(e.Name(), jobPfx))
			switch {
			case err != nil:
				t.Fatalf("unexpected entry %q", e.Name())
			case id%2 == 0:
				old++
			default:
				young++
			}
		}
		return old, young
	}
	if err := a.RemoveJobWorktree(context.Background(), workspaceAgent, 41); err != nil {
		t.Fatal(err)
	}
	if old, young := left(); old != 7 || young != n {
		t.Fatalf("after one removal %d of %d old and %d of %d young transcripts are left, want 7 and %d", old, n, young, n, n)
	}
	if err := a.RemoveJobWorktree(context.Background(), workspaceAgent, 41); err != nil {
		t.Fatal(err)
	}
	if old, young := left(); old != 0 || young != n {
		t.Fatalf("after two removals %d old and %d young transcripts are left, want 0 and %d", old, young, n)
	}
}

// The projects directory the removal prunes is the image's CLAUDE_CONFIG_DIR's.
func TestJobTranscriptsAreUnderTheImagesConfigDir(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "images", "claude-code-agent", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^ENV CLAUDE_CONFIG_DIR=(\S+)`).FindSubmatch(b)
	if m == nil {
		t.Fatal("instrument: the image's Dockerfile sets no CLAUDE_CONFIG_DIR on an ENV line")
	}
	if got := string(m[1]); agentspec.ClaudeCodeConfigPath != got {
		t.Fatalf("ClaudeCodeConfigPath = %q, the image's CLAUDE_CONFIG_DIR is %q", agentspec.ClaudeCodeConfigPath, got)
	}
	if JobTranscriptRetention < 72*time.Hour {
		t.Fatalf("JobTranscriptRetention = %s: it must outlive ccd's 48 h usage read-back with a day to spare", JobTranscriptRetention)
	}
}

// TestTheJobScriptBoundsTheCheckoutsGC: after a job's worktree is prepared,
// the checkout's own configuration holds every CheckoutGCConfig value — the
// literals below, not read from the slice.
func TestTheJobScriptBoundsTheCheckoutsGC(t *testing.T) {
	a, d := newWorkspaceAdapter(t)
	r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
	for k, want := range map[string]string{
		"core.packedGitLimit": "256m", "core.packedGitWindowSize": "32m",
		"pack.threads": "1", "pack.windowMemory": "256m", "gc.cruftPacks": "true",
	} {
		if got, err := exec.Command("git", "-C", r.Checkout, "config", "--local", "--get", k).Output(); err == nil {
			t.Fatalf("control: the fixture's checkout already sets %s=%s", k, got)
		}
		defer func(k, want string) {
			if got := worktreetest.Git(t, r.Checkout, "config", "--local", "--get", k); got != want {
				t.Errorf("the checkout's %s = %q, want %q", k, got, want)
			}
		}(k, want)
	}
	if _, err := prepareJob(a, r, r.Commit); err != nil {
		t.Fatalf("prepare: %v", err)
	}
}

// TestASlowTranscriptPruneDoesNotFailTheRemoval: with every `find` the prune
// runs hanging, a removal under a 2 s deadline (the job runner bounds its
// removal the same way) still succeeds, the worktree is gone, and it returns
// once the prune's own bound (shortened here) cuts the prune off. The old
// transcript is still there: the prune DID hang, so this is the case it is
// meant to be.
func TestASlowTranscriptPruneDoesNotFailTheRemoval(t *testing.T) {
	a, d := newWorkspaceAdapter(t)
	r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
	dir, err := prepareJob(a, r, r.Commit)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	wt := filepath.Join(d.root, ".muster-jobs", strconv.Itoa(overlayJobID))
	proj := filepath.Join(d.root, ".claude-config", "projects")
	old := filepath.Join(proj, projectDirName(filepath.Join(d.root, ".muster-jobs"))+"-100")
	mkAged(t, old, 96*time.Hour)

	shim := t.TempDir()
	if err := os.WriteFile(filepath.Join(shim, "find"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	prev := jobTranscriptPruneTimeout
	jobTranscriptPruneTimeout = 300 * time.Millisecond
	t.Cleanup(func() { jobTranscriptPruneTimeout = prev })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	if err := a.RemoveJobWorktree(ctx, workspaceAgent, overlayJobID); err != nil {
		t.Fatalf("the removal failed with a slow prune: %v", err)
	}
	took := time.Since(start)
	t.Logf("removal returned after %s (worktree %s)", took, dir)
	if exists(wt) {
		t.Fatalf("the job's worktree %s is still there", wt)
	}
	if took > 10*time.Second {
		t.Fatalf("the removal took %s: the prune was not cut off by its own bound", took)
	}
	if !exists(old) {
		t.Fatal("instrument: the old transcript was pruned, so the prune did not hang")
	}
}
