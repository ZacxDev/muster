package agentprovision

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ZacxDev/muster/internal/agentprovision/worktreetest"
	"github.com/ZacxDev/muster/internal/agentspec"
	"github.com/ZacxDev/muster/internal/githubapp"
	"github.com/ZacxDev/muster/internal/podagent"
)

// THE LAGGING PULL REF (jobOverlayScript), through the real scripts and real
// git, with GitHub's API played by an httptest server read through
// githubapp.PublicPullRequestState (the unauthenticated read the server falls
// back to). The fixture's refs/pull/7/head stays at r.Commit while the pull
// request's branch on the origin, refs/heads/feature, has moved on to a
// newer commit: the pull ref LAGS the pull request.

// lagBranch is the pull request's branch on the fixture's origin.
const lagBranch = "feature"

// pushNewerHead commits on top of the pull request's head (r.Commit) and
// pushes it to the origin's refs/heads/feature ONLY — refs/pull/7/head is left
// where it was, as GitHub's lagging pull ref is — and returns the new commit.
func pushNewerHead(t *testing.T, r worktreetest.Repo) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "author")
	worktreetest.Git(t, "", "clone", "-q", "file://"+r.Origin, dir)
	worktreetest.Git(t, dir, "fetch", "-q", "origin", "refs/pull/7/head")
	worktreetest.Git(t, dir, "checkout", "-q", "--detach", r.Commit)
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("three\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	worktreetest.Git(t, dir, "commit", "-q", "-am", "pushed after the pull ref was last updated")
	newer := worktreetest.Git(t, dir, "rev-parse", "HEAD")
	worktreetest.Git(t, dir, "push", "-q", "origin", "HEAD:refs/heads/"+lagBranch)
	if got := worktreetest.Git(t, r.Origin, "rev-parse", "refs/pull/7/head"); got != r.Commit {
		t.Fatalf("fixture: refs/pull/7/head = %s, want it still at %s (lagging)", got, r.Commit)
	}
	return newer
}

// fakePullAPI serves GET /repos/acme/widgets/pulls/7 as head (status 200), or
// fails it with status. It counts the requests and fails the test on a request
// for any other path or one carrying an Authorization header (the read is the
// unauthenticated one).
func fakePullAPI(t *testing.T, head PullHead, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n.Add(1)
		if req.URL.Path != "/repos/acme/widgets/pulls/7" || req.Header.Get("Authorization") != "" {
			t.Errorf("API request %s (Authorization %q), want /repos/acme/widgets/pulls/7 with none", req.URL.Path, req.Header.Get("Authorization"))
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		body := map[string]any{
			"state": "open",
			"head":  map[string]any{"sha": head.SHA, "ref": head.Ref, "repo": map[string]any{"full_name": head.Repo}},
			"base":  map[string]any{"repo": map[string]any{"full_name": head.BaseRepo}},
		}
		if head.Repo == "" {
			body["head"].(map[string]any)["repo"] = nil
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

// usePullAPI wires a's pull-head reader to srv.
func usePullAPI(a *Adapter, srv *httptest.Server) {
	a.UsePullHeads(func(ctx context.Context, repo string, pr int) (PullHead, error) {
		st, err := githubapp.PublicPullRequestState(ctx, srv.Client(), srv.URL, repo, int64(pr))
		return PullHead{SHA: st.HeadSHA, Ref: st.HeadRef, Repo: st.HeadRepo, BaseRepo: st.BaseRepo}, err
	})
}

// sameRepoHead is the API's answer for a same-repository pull request at sha.
func sameRepoHead(sha string) PullHead {
	return PullHead{SHA: sha, Ref: lagBranch, Repo: "acme/widgets", BaseRepo: "acme/widgets"}
}

// prepareLag prepares job overlayJobID of workspaceAgent at sha.
func prepareLag(a *Adapter, r worktreetest.Repo, sha string) (string, error) {
	a.anonGitBase = r.AnonBase
	return a.PrepareJobWorktree(context.Background(), workspaceAgent, overlayJobID, worktreetest.RepoName, worktreetest.PR, sha, "", "")
}

func assertNoWorktree(t *testing.T, d *localExecDriver) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(d.root, ".muster-jobs", "41")); !os.IsNotExist(err) {
		t.Fatalf("a worktree was created (lstat: %v)", err)
	}
}

// (1) The pull ref lags; the branch's tip IS the API's head: the job's
// worktree is made at the newer commit, after one API read and a second run
// of the script that names the branch and the API's head.
func TestALaggingPullRefFallsBackToTheBranchAtTheAPIsHead(t *testing.T) {
	a, d := newWorkspaceAdapter(t)
	r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
	newer := pushNewerHead(t, r)
	srv, calls := fakePullAPI(t, sameRepoHead(newer), http.StatusOK)
	usePullAPI(a, srv)

	if _, err := prepareLag(a, r, newer); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	wt := filepath.Join(d.root, ".muster-jobs", "41")
	if got := worktreetest.Git(t, wt, "rev-parse", "HEAD"); got != newer {
		t.Fatalf("worktree HEAD = %s, want the pull request's newer head %s", got, newer)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("the API was asked %d time(s), want 1", got)
	}
	if got := d.count(); got != 2 {
		t.Fatalf("%d exec(s), want 2 (the refused run, then the one naming the branch)", got)
	}
	args := lastArgs(t, d)
	if args[11] != "refs/heads/"+lagBranch || args[12] != newer {
		t.Fatalf("second run's branch ref %q, API head %q; want %q, %q", args[11], args[12], "refs/heads/"+lagBranch, newer)
	}
	// The removal deletes the branch ref with the others.
	if err := a.RemoveJobWorktree(context.Background(), workspaceAgent, overlayJobID); err != nil {
		t.Fatal(err)
	}
	if refs := worktreetest.Git(t, r.Checkout, "for-each-ref", "refs/muster-jobs/"); refs != "" {
		t.Fatalf("refs left after the removal: %s", refs)
	}
}

// (2) The pull ref lags and the branch's tip is NOT the API's head (the branch
// moved again, or the API is stale): refused with PullBranchMovedMessage,
// naming both, and no worktree.
func TestALaggingPullRefWhoseBranchIsNotAtTheAPIsHeadIsRefused(t *testing.T) {
	a, d := newWorkspaceAdapter(t)
	r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
	newer := pushNewerHead(t, r)
	apiHead := strings.Repeat("e", 40)
	srv, _ := fakePullAPI(t, sameRepoHead(apiHead), http.StatusOK)
	usePullAPI(a, srv)

	_, err := prepareLag(a, r, newer)
	if err == nil || !strings.Contains(err.Error(), PullBranchMovedMessage) ||
		!strings.Contains(err.Error(), apiHead) || !strings.Contains(err.Error(), newer) {
		t.Fatalf("prepare = %v, want %q naming the API's head %s and the branch's tip %s", err, PullBranchMovedMessage, apiHead, newer)
	}
	if st, ok := execExitStatus(err); !ok || st != 15 {
		t.Fatalf("exit status %d (%v), want 15", st, ok)
	}
	assertNoWorktree(t, d)
}

// (3) A pull request from a FORK with a lagging pull ref: today's refusal,
// with PullFromForkNote; the script is not run again.
func TestALaggingPullRefFromAForkIsRefusedAsBefore(t *testing.T) {
	for name, head := range map[string]PullHead{
		"fork":         {Ref: lagBranch, Repo: "someone/widgets", BaseRepo: "acme/widgets"},
		"deleted fork": {Ref: lagBranch, Repo: "", BaseRepo: "acme/widgets"},
	} {
		t.Run(name, func(t *testing.T) {
			a, d := newWorkspaceAdapter(t)
			r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
			newer := pushNewerHead(t, r)
			head.SHA = newer
			srv, calls := fakePullAPI(t, head, http.StatusOK)
			usePullAPI(a, srv)

			_, err := prepareLag(a, r, newer)
			if err == nil || !strings.Contains(err.Error(), NotOnPullRequestMessage) || !strings.Contains(err.Error(), PullFromForkNote) {
				t.Fatalf("prepare = %v, want %q with %q", err, NotOnPullRequestMessage, PullFromForkNote)
			}
			if calls.Load() != 1 || d.count() != 1 {
				t.Fatalf("API reads %d, execs %d; want 1 and 1 (no second run)", calls.Load(), d.count())
			}
			assertNoWorktree(t, d)
		})
	}
}

// (4) The API cannot answer — an error status, or no reader wired at all:
// today's refusal, with PullHeadUnavailableNote; the script is not run again.
func TestALaggingPullRefWithNoAPIAnswerIsRefusedAsBefore(t *testing.T) {
	for _, name := range []string{"api error", "no reader"} {
		t.Run(name, func(t *testing.T) {
			a, d := newWorkspaceAdapter(t)
			r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
			newer := pushNewerHead(t, r)
			if name == "api error" {
				srv, _ := fakePullAPI(t, PullHead{}, http.StatusNotFound)
				usePullAPI(a, srv)
			}
			_, err := prepareLag(a, r, newer)
			if err == nil || !strings.Contains(err.Error(), NotOnPullRequestMessage) || !strings.Contains(err.Error(), PullHeadUnavailableNote) {
				t.Fatalf("prepare = %v, want %q with %q", err, NotOnPullRequestMessage, PullHeadUnavailableNote)
			}
			if d.count() != 1 {
				t.Fatalf("%d exec(s), want 1 (no second run)", d.count())
			}
			assertNoWorktree(t, d)
		})
	}
}

// (5) A sha on neither the pull ref nor the branch (whose tip IS the API's
// head): refused by the second run with NotOnPullRequestMessage, naming the
// branch's tip.
func TestAShaOnNeitherThePullRefNorTheBranchIsRefused(t *testing.T) {
	a, d := newWorkspaceAdapter(t)
	r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
	newer := pushNewerHead(t, r)
	srv, _ := fakePullAPI(t, sameRepoHead(newer), http.StatusOK)
	usePullAPI(a, srv)
	// The checkout already HAS the stray commit (as from an earlier fetch), so
	// only the check refuses it: `git worktree add` alone would succeed.
	worktreetest.Git(t, r.Checkout, "fetch", "-q", "origin", "stray")

	_, err := prepareLag(a, r, r.Stray)
	if err == nil || !strings.Contains(err.Error(), NotOnPullRequestMessage) || !strings.Contains(err.Error(), "by GitHub's API and its branch") ||
		!strings.Contains(err.Error(), newer) {
		t.Fatalf("prepare = %v, want the second run's %q naming the branch's tip %s", err, NotOnPullRequestMessage, newer)
	}
	if d.count() != 2 {
		t.Fatalf("%d exec(s), want 2", d.count())
	}
	assertNoWorktree(t, d)
}

// (6) The normal path is unchanged: a sha the pull ref reaches never asks the
// API, and the script runs once, with no branch.
func TestAShaOnThePullRefNeverAsksTheAPI(t *testing.T) {
	a, d := newWorkspaceAdapter(t)
	r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
	newer := pushNewerHead(t, r)
	srv, calls := fakePullAPI(t, sameRepoHead(newer), http.StatusOK)
	usePullAPI(a, srv)

	if _, err := prepareLag(a, r, r.Commit); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if calls.Load() != 0 || d.count() != 1 {
		t.Fatalf("API reads %d, execs %d; want 0 and 1", calls.Load(), d.count())
	}
	if args := lastArgs(t, d); args[11] != "" || args[12] != "" {
		t.Fatalf("branch ref %q, API head %q; want none", args[11], args[12])
	}
}

// An API answer naming a branch git would not accept as a ref is refused
// before any second run: the name never reaches a refspec.
func TestAnInvalidBranchNameFromTheAPIIsNeverFetched(t *testing.T) {
	for _, ref := range []string{"a..b", "x:y", "a b", "a/.b", "x.lock", "", "a~1", "a^b", "a?b", "a*b", "a[b", "a\\b", "a@{1}", "a/"} {
		t.Run(ref, func(t *testing.T) {
			a, d := newWorkspaceAdapter(t)
			r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
			newer := pushNewerHead(t, r)
			h := sameRepoHead(newer)
			h.Ref = ref
			srv, _ := fakePullAPI(t, h, http.StatusOK)
			usePullAPI(a, srv)
			_, err := prepareLag(a, r, newer)
			if err == nil || !strings.Contains(err.Error(), NotOnPullRequestMessage) || !strings.Contains(err.Error(), "not a valid branch name") {
				t.Fatalf("prepare = %v, want the refusal naming an invalid branch", err)
			}
			if d.count() != 1 {
				t.Fatalf("%d exec(s), want 1", d.count())
			}
		})
	}
}

// The same fallback on a pool with a DEPLOY KEY: the key holder fetches the
// branch into its mirror (podagent.MirrorPullBranchRef) on a second holder
// exec, and the worktree script's second run fetches it from the mirror and
// checks its tip against the API's head there.
func TestALaggingPullRefOnADeployKeyPool(t *testing.T) {
	t.Run("tip is the API's head", func(t *testing.T) {
		a, d := newDeployKeyAdapter(t, worktreetest.RepoName)
		r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
		worktreetest.FakeSSH(t, os.Getenv("PATH"), r.AnonRoot(), false)
		newer := pushNewerHead(t, r)
		srv, _ := fakePullAPI(t, sameRepoHead(newer), http.StatusOK)
		usePullAPI(a, srv)

		a.anonGitBase = r.AnonBase
		if _, err := a.PrepareJobWorktree(context.Background(), poolAgent(privatePool), overlayJobID, worktreetest.RepoName,
			worktreetest.PR, newer, "", ""); err != nil {
			t.Fatalf("prepare: %v", err)
		}
		want := []string{agentspec.DeployKeyHolderName, "", agentspec.DeployKeyHolderName, ""}
		if got := execContainers(d); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("execs ran in %q, want %q", got, want)
		}
		if holder := execArgs(t, d, 2); len(holder) < 7 || holder[6] != lagBranch {
			t.Fatalf("second holder exec's arguments %q, want the branch %q as $6", holder, lagBranch)
		}
		if args := lastArgs(t, d); args[11] != podagent.MirrorPullBranchRef(7) || args[12] != newer {
			t.Fatalf("second worktree run's branch ref %q, API head %q; want %q, %q", args[11], args[12], podagent.MirrorPullBranchRef(7), newer)
		}
		mirror := filepath.Join(d.root, ".mirror", "repo.git")
		if got := worktreetest.Git(t, mirror, "rev-parse", podagent.MirrorPullBranchRef(7)); got != newer {
			t.Fatalf("mirror's branch ref = %s, want %s", got, newer)
		}
		if got := worktreetest.Git(t, filepath.Join(d.root, ".muster-jobs", "41"), "rev-parse", "HEAD"); got != newer {
			t.Fatalf("worktree HEAD = %s, want %s", got, newer)
		}
	})
	t.Run("tip is not the API's head", func(t *testing.T) {
		a, d := newDeployKeyAdapter(t, worktreetest.RepoName)
		r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
		worktreetest.FakeSSH(t, os.Getenv("PATH"), r.AnonRoot(), false)
		newer := pushNewerHead(t, r)
		srv, _ := fakePullAPI(t, sameRepoHead(strings.Repeat("e", 40)), http.StatusOK)
		usePullAPI(a, srv)

		a.anonGitBase = r.AnonBase
		_, err := a.PrepareJobWorktree(context.Background(), poolAgent(privatePool), overlayJobID, worktreetest.RepoName,
			worktreetest.PR, newer, "", "")
		if err == nil || !strings.Contains(err.Error(), PullBranchMovedMessage) {
			t.Fatalf("prepare = %v, want %q", err, PullBranchMovedMessage)
		}
		assertNoWorktree(t, d)
	})
	t.Run("fork", func(t *testing.T) {
		a, d := newDeployKeyAdapter(t, worktreetest.RepoName)
		r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
		worktreetest.FakeSSH(t, os.Getenv("PATH"), r.AnonRoot(), false)
		newer := pushNewerHead(t, r)
		srv, _ := fakePullAPI(t, PullHead{SHA: newer, Ref: lagBranch, Repo: "someone/widgets", BaseRepo: "acme/widgets"}, http.StatusOK)
		usePullAPI(a, srv)

		a.anonGitBase = r.AnonBase
		_, err := a.PrepareJobWorktree(context.Background(), poolAgent(privatePool), overlayJobID, worktreetest.RepoName,
			worktreetest.PR, newer, "", "")
		if err == nil || !strings.Contains(err.Error(), NotOnPullRequestMessage) || !strings.Contains(err.Error(), PullFromForkNote) {
			t.Fatalf("prepare = %v, want %q with %q", err, NotOnPullRequestMessage, PullFromForkNote)
		}
		if got := execContainers(d); len(got) != 2 {
			t.Fatalf("execs ran in %q, want only the first holder exec and the first worktree run", got)
		}
		assertNoWorktree(t, d)
	})
}

// The script's own guard on ${11} and ${12}, run directly (PrepareJobWorktree
// validates the branch first, so these cannot reach it from there). Each case
// would otherwise reach the fetch: the non-branch refs EXIST on the origin
// (the pull ref itself, and a tag made here), so their fetch would succeed and
// only the guard refuses them; and each case is asserted by its guard's own
// text, never only by exit 14 (which a failed fetch also gives): "not a
// branch ref:" (the refs/heads/ or mirror-prefix case), "an invalid ref:"
// (git check-ref-format), "no head commit:" (a non-hex API head). The control,
// a valid branch at the API's head, makes the worktree.
func TestTheScriptRefusesABranchRefItWasNotMeantToFetch(t *testing.T) {
	root := t.TempDir()
	r := worktreetest.New(t, filepath.Join(root, "widgets"), filepath.Join(root, "markers"))
	newer := pushNewerHead(t, r)
	worktreetest.Git(t, r.Origin, "update-ref", "refs/tags/v1", newer)
	run := func(id, bref, apiHead string) (string, int) {
		args := append([]string{"-c", jobOverlayScript, "muster-job-worktree", r.Checkout, filepath.Join(root, ".muster-jobs", id),
			newer, r.Origin, "7", "", "", "1", "", "0", bref, apiHead}, JobOverlayRootFiles...)
		out, err := exec.Command("sh", args...).CombinedOutput()
		st, _ := execExitStatus(err)
		return string(out), st
	}
	for i, tc := range []struct{ bref, apiHead, want string }{
		{"refs/pull/7/head", r.Commit, "not a branch ref: refs/pull/7/head"},
		{"refs/tags/v1", newer, "not a branch ref: refs/tags/v1"},
		{"refs/heads/a..b", newer, "an invalid ref: refs/heads/a..b"},
		{"refs/heads/x.lock", newer, "an invalid ref: refs/heads/x.lock"},
		{"refs/heads/" + lagBranch, "HEAD", "no head commit: HEAD"},
		{"refs/heads/" + lagBranch, "", "no head commit: "},
	} {
		id := strconv.Itoa(50 + i)
		out, st := run(id, tc.bref, tc.apiHead)
		if st != 14 || !strings.Contains(out, PullBranchFetchMessage+" ("+tc.want) {
			t.Errorf("%q / %q: exit %d, %q; want 14 with %q", tc.bref, tc.apiHead, st, out, PullBranchFetchMessage+" ("+tc.want)
		}
		if refs := worktreetest.Git(t, r.Checkout, "for-each-ref", "refs/muster-jobs/"+id+"-branch"); refs != "" {
			t.Errorf("%q / %q: the branch was fetched: %s", tc.bref, tc.apiHead, refs)
		}
	}
	if out, st := run("60", "refs/heads/"+lagBranch, newer); st != 0 {
		t.Fatalf("control: exit %d: %s", st, out)
	}
}

// Only the not-on-the-pull-request refusal (exit 6) asks the API and runs the
// script again: a pull request whose pull ref cannot be fetched at all (exit
// 8, PullFetchMessage) fails once, with no API read.
func TestOnlyExitSixAsksTheAPI(t *testing.T) {
	a, d := newWorkspaceAdapter(t)
	r := worktreetest.New(t, filepath.Join(d.root, "widgets"), filepath.Join(d.root, "markers"))
	newer := pushNewerHead(t, r)
	srv, calls := fakePullAPI(t, sameRepoHead(newer), http.StatusOK)
	usePullAPI(a, srv)
	a.anonGitBase = r.AnonBase
	// Pull request 8 has no refs/pull/8/head on the origin.
	_, err := a.PrepareJobWorktree(context.Background(), workspaceAgent, overlayJobID, worktreetest.RepoName, 8, newer, "", "")
	if err == nil || !strings.Contains(err.Error(), PullFetchMessage) {
		t.Fatalf("prepare = %v, want %q", err, PullFetchMessage)
	}
	if st, ok := execExitStatus(err); !ok || st != 8 {
		t.Fatalf("exit status %d (%v), want 8", st, ok)
	}
	if calls.Load() != 0 || d.count() != 1 {
		t.Fatalf("API reads %d, execs %d; want 0 and 1 (no retry for exit 8)", calls.Load(), d.count())
	}
}

// laggingPullHead refuses an API answer whose head is not a full lowercase
// hex commit id, before its branch could be tried; a valid one is returned.
func TestLaggingPullHeadRefusesANonHexHead(t *testing.T) {
	for _, sha := range []string{"HEAD", strings.Repeat("z", 40), strings.Repeat("A", 40), strings.Repeat("a", 39), ""} {
		a, _ := newWorkspaceAdapter(t)
		a.UsePullHeads(func(context.Context, string, int) (PullHead, error) {
			return PullHead{SHA: sha, Ref: lagBranch, Repo: "acme/widgets", BaseRepo: "acme/widgets"}, nil
		})
		if _, why := a.laggingPullHead(context.Background(), worktreetest.RepoName, 7); !strings.Contains(why, PullHeadUnavailableNote+": its answer names no full commit id") {
			t.Errorf("head %q: why = %q, want the no-commit-id refusal", sha, why)
		}
	}
	a, _ := newWorkspaceAdapter(t)
	ok := PullHead{SHA: strings.Repeat("a", 40), Ref: lagBranch, Repo: "acme/widgets", BaseRepo: "acme/widgets"}
	a.UsePullHeads(func(context.Context, string, int) (PullHead, error) { return ok, nil })
	if h, why := a.laggingPullHead(context.Background(), worktreetest.RepoName, 7); why != "" || h != ok {
		t.Fatalf("control: %+v, %q; want %+v and no refusal", h, why, ok)
	}
}
