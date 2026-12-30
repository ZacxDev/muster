package agentprovision

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// TestUnsavedWorkFindsWhatAStopWouldLose runs the real script over real
// checkouts outside the volume: uncommitted files, unpushed commits and a
// linked worktree's files are found; a clean clone, a suite's own scratch
// repository and an empty directory are not.
func TestUnsavedWorkFindsWhatAStopWouldLose(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	was := unsavedWorkRoots
	unsavedWorkRoots = []string{root}
	t.Cleanup(func() { unsavedWorkRoots = was })
	a, _ := newWorkspaceAdapter(t)
	ag := agents.Agent{ID: 1, Name: "example", Kind: agents.KindClaudeCode}
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	// clone is a checkout whose one commit its remote has.
	clone := func(dir, url string) string {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		git(dir, "init", "-q", "-b", "main")
		git(dir, "commit", "-q", "--allow-empty", "-m", "one")
		if url != "" {
			git(dir, "remote", "add", "origin", url)
			git(dir, "update-ref", "refs/remotes/origin/main", "HEAD")
		}
		return dir
	}
	touch := func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "work.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const url = "https://git.example.test/a/b.git"
	look := func() string {
		t.Helper()
		got, err := a.UnsavedWork(context.Background(), ag)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	clean := clone(filepath.Join(root, "clean"), url)
	touch(clone(filepath.Join(root, "suite", "001"), ""))
	touch(clone(filepath.Join(root, "suite", "002"), filepath.Join(root, "bare")))
	if got := look(); got != "" {
		t.Fatalf("with nothing to lose it names %q", got)
	}
	dirty := clone(filepath.Join(root, "x", "dirty"), url)
	touch(dirty)
	if got := look(); got != dirty {
		t.Errorf("uncommitted files: %q, want %q", got, dirty)
	}
	if err := os.RemoveAll(dirty); err != nil {
		t.Fatal(err)
	}
	ahead := clone(filepath.Join(home, "ahead"), url)
	git(ahead, "commit", "-q", "--allow-empty", "-m", "two")
	if got := look(); got != ahead {
		t.Errorf("an unpushed commit: %q, want %q", got, ahead)
	}
	if err := os.RemoveAll(ahead); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(root, "tree")
	git(clean, "worktree", "add", "-q", "--detach", tree)
	if got := look(); got != "" {
		t.Errorf("a clean worktree: %q, want nothing", got)
	}
	touch(tree)
	if got := look(); got != tree {
		t.Errorf("a worktree's uncommitted files: %q, want %q", got, tree)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.UnsavedWork(ctx, ag); err == nil {
		t.Error("a pod that could not be asked reads as holding nothing")
	}
}
