package podstate

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testHome = "/home/node"

// world is a container's root and the volume beside it.
func world(t *testing.T) (root, vol string) {
	t.Helper()
	root = t.TempDir()
	return root, filepath.Join(t.TempDir(), "kept")
}

func run(t *testing.T, cmd []string) string {
	t.Helper()
	out, err := exec.Command(cmd[0], cmd[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return string(out)
}

func keepWithin(t *testing.T, root, vol string, maxBytes, maxFiles int64) (files, size int64, err error) {
	t.Helper()
	return Kept(run(t, KeepCommand(root, vol, testHome, maxBytes, maxFiles)))
}

// keep keeps root's files and fails the test when it could not.
func keep(t *testing.T, root, vol string) (files int64) {
	t.Helper()
	files, _, err := keepWithin(t, root, vol, 1<<20, 1000)
	must(t, err)
	return files
}

func restore(t *testing.T, root, vol string, want Restored) {
	t.Helper()
	got, err := ReadRestored(run(t, RestoreCommand(root, vol)))
	if err != nil || got != want {
		t.Fatalf("restored %+v, %v; want %+v", got, err, want)
	}
}

func archives(t *testing.T, vol string) []string {
	t.Helper()
	l, err := filepath.Glob(vol + "/[^.]*")
	must(t, err)
	return l
}

func isGone(p string) bool {
	_, err := os.Lstat(p)
	return os.IsNotExist(err)
}

// TestFilesOutsideTheVolumeSurvive: a repository with a commit and no remote, a
// worktree whose repository is in /tmp, a stash, plain and hidden files, links
// and old modification times come back in a new container as they were; the
// volume itself is not carried, and the archive is private.
func TestFilesOutsideTheVolumeSurvive(t *testing.T) {
	root, vol := world(t)
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	repo := filepath.Join(root, "tmp/clone")
	write(t, filepath.Join(repo, "a"), "one")
	git(repo, "init", "-q")
	git(repo, "add", "a")
	git(repo, "commit", "-qm", "only here")
	write(t, filepath.Join(repo, "a"), "stashed")
	git(repo, "stash")
	git(repo, "worktree", "add", "-q", "--detach", filepath.Join(root, "tmp/wt"))
	head := git(repo, "rev-parse", "HEAD")
	write(t, filepath.Join(root, "tmp/plain file\nwith a newline"), "x")
	write(t, filepath.Join(root, "dev/shm/f"), "in memory")
	write(t, filepath.Join(root, "home/node/.bashrc"), "mine")
	old := filepath.Join(root, "tmp/old")
	write(t, old, "old")
	must(t, os.Link(old, filepath.Join(root, "tmp/hard")))
	then := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	must(t, os.Chtimes(old, then, then))
	must(t, os.Symlink("old", filepath.Join(root, "tmp/link")))
	write(t, filepath.Join(root, "tmp/ro/f"), "in a read-only directory")
	must(t, os.Chmod(filepath.Join(root, "tmp/ro"), 0o500))
	must(t, os.MkdirAll(filepath.Join(root, "tmp/empty"), 0o750))
	write(t, filepath.Join(root, "data/workspace/w"), "on the volume")

	if n := keep(t, root, vol); n < 10 {
		t.Fatalf("kept %d files", n)
	}
	for _, p := range archives(t, vol) {
		fi, err := os.Stat(p)
		must(t, err)
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s is %v, want 0600", p, fi.Mode())
		}
	}

	next := t.TempDir()
	write(t, filepath.Join(next, "home/node/.bashrc"), "the image's")
	must(t, os.Chtimes(filepath.Join(next, "home/node/.bashrc"), then, then))
	restore(t, next, vol, Restored{Archives: 1})
	again := filepath.Join(next, "tmp/clone")
	if got := git(again, "rev-parse", "HEAD"); got != head {
		t.Errorf("the commit is %s, want %s", got, head)
	}
	if got := git(again, "stash", "list"); !strings.Contains(got, "stash@{0}") {
		t.Errorf("the stash is gone: %q", got)
	}
	for p, want := range map[string]string{"tmp/plain file\nwith a newline": "x", "home/node/.bashrc": "mine", "tmp/link": "old", "tmp/wt/a": "one",
		"tmp/ro/f": "in a read-only directory", "tmp/hard": "old", "dev/shm/f": "in memory", "data/workspace/w": "(none)"} {
		if got := read(filepath.Join(next, p)); got != want {
			t.Errorf("%q is %q, want %q", p, got, want)
		}
	}
	if fi, err := os.Stat(filepath.Join(next, "tmp/old")); err != nil || !fi.ModTime().Equal(then) {
		t.Errorf("an old file's time did not come back: %v", err)
	}
	for p, want := range map[string]os.FileMode{"tmp/ro": 0o500, "tmp/empty": 0o750} {
		if fi, err := os.Stat(filepath.Join(next, p)); err != nil || fi.Mode().Perm() != want {
			t.Errorf("directory %s: %v, want %v", p, err, want)
		}
	}
	for _, dir := range []string{root, next} { // for TempDir's cleanup
		must(t, os.Chmod(filepath.Join(dir, "tmp/ro"), 0o700))
	}
	if left := archives(t, vol); len(left) != 0 {
		t.Errorf("left on the volume: %v", left)
	}
}

// TestASkipRuleNamesOneThing: each rule leaves out the thing it names, and
// nothing that only looks like it: a longer or shorter name, a folder that holds
// a repository, one without the file it is built again from, one with anything
// else in it.
func TestASkipRuleNamesOneThing(t *testing.T) {
	// What each rule's folder holds, and what stands beside it, when it is the
	// real thing.
	inside := map[string]string{"/tmp/go-build": "b001/x.a", "/tmp/node-compile-cache": "v22.1.0-x64/x", "__pycache__": "m.cpython-312.pyc"}
	beside := map[string]string{"node_modules": "package.json", "target": "Cargo.toml", ".venv": "uv.lock", "__pycache__": "m.py"}
	for _, r := range SkipRules(testHome) {
		in := inside[r.Doc]
		if in == "" {
			in = "sub/f"
		}
		isFile := strings.HasSuffix(r.Like, ".so")
		// kept is whether path/file comes along, the rule's own neighbour there.
		kept := func(path, file string, neighbour bool) bool {
			t.Helper()
			root, vol := world(t)
			p := filepath.Join(root, path, file)
			if isFile {
				p = filepath.Join(root, path)
			}
			write(t, p, "work")
			if neighbour && beside[r.Doc] != "" {
				write(t, filepath.Join(root, filepath.Dir(path), beside[r.Doc]), "{}")
			}
			if r.Built && path == r.Like {
				must(t, os.Chtimes(filepath.Join(root, path), time.Unix(1, 0), time.Unix(1, 0)))
			}
			keep(t, root, vol)
			next := t.TempDir()
			run(t, RestoreCommand(next, vol))
			return !isGone(strings.Replace(p, root, next, 1))
		}
		if kept(r.Like, in, true) {
			t.Errorf("%s: it is carried, so this test shows nothing", r.Like)
		}
		dir, base := filepath.Split(r.Like)
		looks := []string{r.Like + "-notes", r.Like + ".bak", dir + "my" + base}
		if strings.HasPrefix(r.Like, "./nix/store/") {
			looks = append(looks, "./nix/store/mine")
		}
		for _, look := range looks {
			if !kept(look, in, true) {
				t.Errorf("%s: %s is lost", r.Doc, look)
			}
		}
		if !r.Sure && !isFile && !kept(r.Like, "deep/er/.git/HEAD", true) {
			t.Errorf("%s: a repository in it is lost", r.Doc)
		}
		if r.Beside != "" && !kept(r.Like, in, false) {
			t.Errorf("%s: it is lost with nothing to build it again from", r.Doc)
		}
		if r.Only != "" && !kept(r.Like, "notes.md", true) {
			t.Errorf("%s: a note in it is lost", r.Doc)
		}
	}
	// Folders the rules stop short of.
	for _, p := range []string{"home/node/.cache/mine/f", "home/node/.npm/f", "home/node/.cargo/f", "nix/mine/f", "dev/shm/f", "tmp/tmux-notes/f",
		"tmp/ccd-review/f", "tmp/ccd-opencode/f", "tmp/ccd-hook-1/f"} {
		root, vol := world(t)
		write(t, filepath.Join(root, p), "work")
		if keep(t, root, vol) != 1 {
			t.Errorf("%s is lost", p)
		}
	}
}

// TestTheDocsNameWhatIsNotCarried: docs/provisioner.md lists every rule.
func TestTheDocsNameWhatIsNotCarried(t *testing.T) {
	doc := read("../../docs/provisioner.md")
	i := strings.Index(doc, "**Not carried:**")
	if i < 0 {
		t.Fatal("the list is gone")
	}
	list, _, _ := strings.Cut(doc[i:], "\n\n")
	list = regexp.MustCompile(`\s+`).ReplaceAllString(list, " ")
	for _, r := range SkipRules(testHome) {
		if !strings.Contains(list, "`"+r.Doc) {
			t.Errorf("the docs do not say that %s is not carried", r.Doc)
		}
	}
}

// TestBothVersionsOfAFileSurvive: a newer one of the new container stays, the
// agent's is put beside it under a name nothing has, and nothing is said of one
// that is the same.
func TestBothVersionsOfAFileSurvive(t *testing.T) {
	root, vol := world(t)
	past := time.Now().Add(-time.Hour)
	for _, f := range []string{"f", "same", "taken"} {
		write(t, filepath.Join(root, "tmp", f), "the agent's "+f)
		must(t, os.Chtimes(filepath.Join(root, "tmp", f), past, past))
	}
	keep(t, root, vol)
	next := t.TempDir()
	write(t, filepath.Join(next, "tmp/f"), "newer")
	write(t, filepath.Join(next, "tmp/same"), "the agent's same")
	restore(t, next, vol, Restored{Archives: 1, Beside: 1})
	for p, want := range map[string]string{"f": "newer", "f.kept": "the agent's f", "same": "the agent's same", "same.kept": "(none)", "taken": "the agent's taken"} {
		if got := read(filepath.Join(next, "tmp", p)); got != want {
			t.Errorf("%s is %q, want %q", p, got, want)
		}
	}

	// The next wake's version of it does not replace this one's.
	must(t, os.Chtimes(filepath.Join(next, "tmp/f"), past, past))
	keep(t, next, vol)
	third := t.TempDir()
	write(t, filepath.Join(third, "tmp/f"), "newest")
	write(t, filepath.Join(third, "tmp/f.kept"), "someone's")
	restore(t, third, vol, Restored{Archives: 1, Beside: 2})
	for p, want := range map[string]string{"f": "newest", "f.kept": "someone's", "f.kept2": "newer", "f.kept.kept2": "the agent's f"} {
		if got := read(filepath.Join(third, "tmp", p)); got != want {
			t.Errorf("%s is %q, want %q", p, got, want)
		}
	}
}

// TestWhatCannotBeKeptIsRefused: too many bytes, too many files, one that cannot
// be read; the refusal says how much and where, and leaves no archive.
func TestWhatCannotBeKeptIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		bytes, files int64
		mode         os.FileMode
		why          string
	}{
		"control":        {1 << 20, 10, 0o600, ""},
		"too many bytes": {4, 10, 0o600, "too much to keep"},
		"too many files": {1 << 20, 1, 0o600, "too much to keep"},
		"unreadable":     {1 << 20, 10, 0, "some of its files cannot be read"},
	} {
		if tc.mode == 0 && os.Getuid() == 0 {
			continue
		}
		root, vol := world(t)
		write(t, filepath.Join(root, "tmp/a"), "123")
		write(t, filepath.Join(root, "tmp/big/deep/b"), "1234567")
		must(t, os.Chmod(filepath.Join(root, "tmp/a"), tc.mode))
		_, _, err := keepWithin(t, root, vol, tc.bytes, tc.files)
		var no *Refused
		if errors.As(err, &no) != (tc.why != "") || no != nil && no.Why != tc.why {
			t.Errorf("%s: %v; want %q", name, err, tc.why)
			continue
		}
		if tc.why == "too much to keep" && *no != (Refused{tc.why, 2, 10, "/tmp/big"}) {
			t.Errorf("%s: %+v; want 2 files, 10 bytes, most in /tmp/big", name, *no)
		}
		if left := archives(t, vol); tc.why != "" && len(left) != 0 {
			t.Errorf("%s: left %v on the volume", name, left)
		}
	}
}

// fakeTar puts a tar first on PATH that runs before, then the real one, then
// after; $f is the volume.
func fakeTar(t *testing.T, vol, before, after string) {
	t.Helper()
	real, err := exec.LookPath("tar")
	must(t, err)
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "tar"), []byte("#!/bin/sh\nf='"+vol+"'\n"+before+"\n"+real+` "$@"; rc=$?`+"\n"+after+"\nexit $rc\n"), 0o700))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

// TestACorruptArchiveIsNotKept: the archive is read back against the files. A
// tar whose archive differs stands in for a disk that loses a byte.
func TestACorruptArchiveIsNotKept(t *testing.T) {
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/a"), "12345")
	fakeTar(t, vol, "", `case $1 in --null) sed -i s/12345/12045/ "$f/.tar" 2>/dev/null; esac`)
	_, _, err := keepWithin(t, root, vol, 1<<20, 10)
	var no *Refused
	if !errors.As(err, &no) || no.Why != "the archive does not match the files" {
		t.Fatalf("a corrupt archive: %v; want it refused", err)
	}
	if left := archives(t, vol); len(left) != 0 {
		t.Errorf("it was kept: %v", left)
	}
}

// TestACalledOffSleepsArchiveIsReplaced: a second archive of the same container
// is the only one, and with nothing left to keep there is none.
func TestACalledOffSleepsArchiveIsReplaced(t *testing.T) {
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/gone"), "x")
	write(t, filepath.Join(root, "tmp/stays"), "x")
	keep(t, root, vol)
	must(t, os.Remove(filepath.Join(root, "tmp/gone")))
	time.Sleep(1100 * time.Millisecond) // an archive is named by its second
	keep(t, root, vol)
	if left := archives(t, vol); len(left) != 2 {
		t.Fatalf("on the volume: %v, want one archive's 2 files", left)
	}
	next := t.TempDir()
	cp := filepath.Join(t.TempDir(), "kept")
	must(t, exec.Command("cp", "-a", vol, cp).Run())
	restore(t, next, cp, Restored{Archives: 1})
	if !isGone(filepath.Join(next, "tmp/gone")) || isGone(filepath.Join(next, "tmp/stays")) {
		t.Error("the first archive came back, or the second did not")
	}

	must(t, os.Remove(filepath.Join(root, "tmp/stays")))
	if n := keep(t, root, vol); n != 0 {
		t.Fatalf("kept %d files of none", n)
	}
	if left := archives(t, vol); len(left) != 0 {
		t.Errorf("with nothing left to keep, on the volume: %v", left)
	}
}

// TestAnArchiveThatCannotBePutBackIsSetAside: what can be is back, the archive
// stays, and the next wake does not try it again. So is one that was begun three
// times and never ended.
func TestAnArchiveThatCannotBePutBackIsSetAside(t *testing.T) {
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/a/f"), "f")
	write(t, filepath.Join(root, "tmp/z"), "z")
	keep(t, root, vol)
	next := t.TempDir()
	write(t, filepath.Join(next, "tmp/a"), "a file where the folder was")
	restore(t, next, vol, Restored{Aside: 1})
	if read(filepath.Join(next, "tmp/z")) != "z" {
		t.Error("the rest is not back")
	}
	if left := archives(t, vol); len(left) != 2 || !strings.Contains(left[0], ".partial.") {
		t.Errorf("on the volume: %v, want the archive set aside", left)
	}
	if read(filepath.Join(next, "tmp/a")) != "a file where the folder was" {
		t.Error("the container's own file is gone")
	}
	restore(t, next, vol, Restored{})

	root, vol = world(t)
	write(t, filepath.Join(root, "tmp/f"), "f")
	keep(t, root, vol)
	path := os.Getenv("PATH")
	fakeTar(t, vol, "exit 0", "") // it says it worked, and wrote nothing
	other := filepath.Join(t.TempDir(), "kept")
	must(t, exec.Command("cp", "-a", vol, other).Run())
	restore(t, t.TempDir(), other, Restored{Aside: 1})
	t.Setenv("PATH", path)

	fakeTar(t, vol, "kill -9 $PPID; exit 1", "")
	for range 3 {
		cmd := RestoreCommand(next, vol)
		if out, err := exec.Command(cmd[0], cmd[1:]...).Output(); err == nil {
			t.Fatalf("control: the restore ended: %s", out)
		}
	}
	restore(t, next, vol, Restored{Aside: 1})
}

// TestOneRestoreAtATime: a second one says so and touches nothing; so does a
// keep.
func TestOneRestoreAtATime(t *testing.T) {
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/f"), "f")
	keep(t, root, vol)
	lock, err := os.OpenFile(filepath.Join(vol, ".lock"), os.O_RDWR, 0)
	must(t, err)
	defer lock.Close()
	must(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	next := t.TempDir()
	if r, err := ReadRestored(run(t, RestoreCommand(next, vol))); err == nil {
		t.Errorf("two restores at once: %+v", r)
	}
	if _, _, err := keepWithin(t, root, vol, 1<<20, 10); err == nil {
		t.Error("a keep beside a restore")
	}
	if !isGone(filepath.Join(next, "tmp/f")) {
		t.Error("the second restore wrote a file")
	}
	must(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_UN))
	restore(t, next, vol, Restored{Archives: 1})
}
