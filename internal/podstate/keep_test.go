package podstate

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/podstate/podstatetest"
)

const testHome = "/home/node"

// world is a container's root and the volume beside it.
func world(t *testing.T) (root, vol string) {
	t.Helper()
	podstatetest.NeedPerl(t)
	root = t.TempDir()
	return root, filepath.Join(t.TempDir(), "kept")
}

// place is root as a container of its own, with its volume at vol: each root has
// its own first process, started a minute ago, on one node.
func place(t *testing.T, root, vol string) Place {
	t.Helper()
	proc := root + "-proc"
	p := Place{Root: root, Proc: proc, Home: testHome, Dir: vol}
	if !isGone(proc) {
		return p
	}
	const hz = 100 // CLK_TCK, everywhere this runs
	started++
	write(t, proc+"/stat", fmt.Sprintf("cpu 1 2 3\nbtime %d\n", time.Now().Unix()-1060))
	write(t, proc+"/1/stat", fmt.Sprintf("1 (ccd (x) y) S %s%d 5 6\n", strings.Repeat("0 ", 18), 1000*hz+started))
	write(t, proc+"/uptime", "1060.00 9.9\n") // so it is 60 s old
	write(t, proc+"/sys/kernel/random/boot_id", "0123abcd-0000-0000-0000-000000000000\n")
	return p
}

var started int

func run(t *testing.T, cmd []string) string {
	t.Helper()
	out, err := exec.Command(cmd[0], cmd[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return string(out)
}

func keepWithin(t *testing.T, root, vol string, maxBytes, maxFiles int64) (Kept, error) {
	t.Helper()
	return ReadKept(run(t, KeepCommand(place(t, root, vol), maxBytes, maxFiles)))
}

// keptAs is the archive muster would name for each volume: its last keep's.
var keptAs = map[string]string{}

// keep keeps root's files and fails the test when it could not.
func keep(t *testing.T, root, vol string) (files int64) {
	t.Helper()
	k, err := keepWithin(t, root, vol, 1<<20, 1000)
	must(t, err)
	keptAs[vol] = k.Name
	return k.Files
}

// putBack is the restore a start asks for.
func putBack(t *testing.T, root, vol string) []string {
	t.Helper()
	return RestoreCommand(place(t, root, vol), Restore{Name: keptAs[vol], Age: time.Hour})
}

func restore(t *testing.T, root, vol string, want Restored) {
	t.Helper()
	got, err := ReadRestored(run(t, putBack(t, root, vol)))
	if (got.Number == "") != want.Empty() {
		t.Errorf("the answer's number is %q", got.Number)
	}
	got.Number = ""
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("restored %+v, %v; want %+v", got, err, want)
	}
	recorded(t, root, vol)
}

func recorded(t *testing.T, root, vol string) {
	t.Helper()
	if out := run(t, RecordedCommand(place(t, root, vol))); out != "recorded\n" {
		t.Fatalf("forget the answer: %q", out)
	}
	delete(keptAs, vol)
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
		// make makes the thing as kind, "" for its own.
		make := func(p, file, kind string) {
			t.Helper()
			if kind == "" {
				kind = r.Kind
			}
			switch kind {
			case "f":
				write(t, p, "work")
			case "l":
				must(t, os.MkdirAll(filepath.Dir(p), 0o700))
				must(t, os.Symlink("somewhere", p))
			default:
				write(t, filepath.Join(p, file), "work")
			}
		}
		// kept is whether path/file comes along, the rule's own neighbour there.
		keptAs := func(path, file, kind string, neighbour bool) bool {
			t.Helper()
			root, vol := world(t)
			p := filepath.Join(root, path)
			make(p, file, kind)
			if neighbour && beside[r.Doc] != "" {
				write(t, filepath.Join(root, filepath.Dir(path), beside[r.Doc]), "{}")
			}
			if r.Built && path == r.Like {
				must(t, os.Chtimes(filepath.Join(root, path), time.Unix(1, 0), time.Unix(1, 0)))
			}
			keep(t, root, vol)
			if fi, err := os.Lstat(p); err == nil && fi.IsDir() {
				path += "/" + file
			}
			for _, l := range archives(t, vol) {
				if strings.HasSuffix(l, ".names") && strings.Contains(read(l), "\t"+path+"\x00") {
					return true
				}
			}
			return false
		}
		kept := func(path, file string, neighbour bool) bool { return keptAs(path, file, "", neighbour) }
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
		for _, kind := range []string{"d", "f", "l"} {
			if own := r.Kind == kind || r.Kind == "" && kind == "d"; own || r.Kind == "*" {
				continue
			}
			if !keptAs(r.Like, in, kind, true) {
				t.Errorf("%s: something else (%s) under that name is lost", r.Like, kind)
			}
		}
		if !r.Sure && r.Kind == "" && !kept(r.Like, "deep/er/.git/HEAD", true) {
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
	for p, want := range map[string]string{"f": "newest", "f.kept": "someone's", "f.kept2": "newer", "f.kept.kept": "the agent's f"} {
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
		_, err := keepWithin(t, root, vol, tc.bytes, tc.files)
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
	_, err := keepWithin(t, root, vol, 1<<20, 10)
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
	keptAs[cp] = keptAs[vol]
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
	keptAs[other] = keptAs[vol]
	restore(t, t.TempDir(), other, Restored{Aside: 1})
	t.Setenv("PATH", path)

	fakeTar(t, vol, "kill -9 $PPID; exit 1", "")
	for range 3 {
		cmd := putBack(t, next, vol)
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
	if r, err := ReadRestored(run(t, putBack(t, next, vol))); err == nil {
		t.Errorf("two restores at once: %+v", r)
	}
	if _, err := keepWithin(t, root, vol, 1<<20, 10); err == nil {
		t.Error("a keep beside a restore")
	}
	if !isGone(filepath.Join(next, "tmp/f")) {
		t.Error("the second restore wrote a file")
	}
	must(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_UN))
	restore(t, next, vol, Restored{Archives: 1})
}

// TestOnlyTheNamedArchiveGoesToTheRealPaths: a wake went on without A1, the
// agent cloned the same path again and slept (A2). A2 is put back; A1, old
// dates and all, is in a folder of its own, whole. Also when A2's node had an
// older clock, which makes A1 the newer one by name.
func TestOnlyTheNamedArchiveGoesToTheRealPaths(t *testing.T) {
	for _, olderClock := range []bool{false, true} {
		t.Run(fmt.Sprintf("an older clock %v", olderClock), func(t *testing.T) { namedArchive(t, olderClock) })
	}
}

func namedArchive(t *testing.T, olderClock bool) {
	past := time.Now().Add(-24 * time.Hour)
	first, vol := world(t)
	for p, text := range map[string]string{"tmp/r/f": "first", "tmp/r/.git/only-first": "x", "tmp/alone": "x"} {
		write(t, filepath.Join(first, p), text)
		must(t, os.Chtimes(filepath.Join(first, p), past, past))
	}
	must(t, os.MkdirAll(filepath.Join(first, "tmp/empty"), 0o700))
	keep(t, first, vol)
	a1 := strings.TrimSuffix(filepath.Base(archives(t, vol)[0]), ".names")
	time.Sleep(1100 * time.Millisecond) // an archive is named by its second
	second := t.TempDir()
	older := past.Add(-24 * time.Hour)
	for p, text := range map[string]string{"tmp/r/f": "second", "tmp/r/.git/only-second": "x"} {
		write(t, filepath.Join(second, p), text)
		must(t, os.Chtimes(filepath.Join(second, p), older, older))
	}
	keep(t, second, vol)
	if left := archives(t, vol); len(left) != 4 {
		t.Fatalf("control: on the volume %v, want two archives", left)
	}
	if olderClock {
		was, _, _ := strings.Cut(keptAs[vol], "-")
		is := "5" + strings.TrimPrefix(keptAs[vol], was)
		for _, end := range []string{".tar", ".names"} {
			must(t, os.Rename(filepath.Join(vol, keptAs[vol]+end), filepath.Join(vol, is+end)))
		}
		keptAs[vol] = is
	}

	third := t.TempDir()
	restore(t, third, vol, Restored{Archives: 1, Older: []string{"older-" + a1}})
	for p, want := range map[string]string{"tmp/r/f": "second", "tmp/r/.git/only-second": "x", "tmp/r/.git/only-first": "(none)", "tmp/alone": "(none)",
		"tmp/r/f.kept": "(none)"} {
		if got := read(filepath.Join(third, p)); got != want {
			t.Errorf("%s is %q, want %q", p, got, want)
		}
	}
	side := filepath.Join(vol, "older-"+a1)
	for p, want := range map[string]string{"tmp/r/f": "first", "tmp/r/.git/only-first": "x", "tmp/alone": "x", "tmp/r/.git/only-second": "(none)"} {
		if got := read(filepath.Join(side, p)); got != want {
			t.Errorf("aside, %s is %q, want %q", p, got, want)
		}
	}
	if isGone(filepath.Join(side, "tmp/empty")) {
		t.Error("aside, an empty folder is gone")
	}
	if left := archives(t, vol); len(left) != 1 {
		t.Errorf("on the volume: %v, want the folder only", left)
	}
	restore(t, third, vol, Restored{}) // and never again
}

// TestAnArchiveIsNotPutBackIntoItsOwnContainer: the sleep was called off after
// its files were kept, and the agent worked on.
func TestAnArchiveIsNotPutBackIntoItsOwnContainer(t *testing.T) {
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/f"), "before")
	write(t, filepath.Join(root, "tmp/deleted"), "x")
	keep(t, root, vol)
	past := time.Now().Add(-time.Hour)
	write(t, filepath.Join(root, "tmp/f"), "after")
	must(t, os.Chtimes(filepath.Join(root, "tmp/f"), past, past))
	must(t, os.Remove(filepath.Join(root, "tmp/deleted")))
	// Asked for by name, this container is the one that ended, or is about to:
	// no answer that would end the wake.
	if got, err := ReadRestored(run(t, putBack(t, root, vol))); !errors.Is(err, ErrOwnContainer) {
		t.Errorf("%+v, %v; want that this container is ending", got, err)
	}
	delete(keptAs, vol)
	restore(t, root, vol, Restored{})
	if read(filepath.Join(root, "tmp/f")) != "after" || !isGone(filepath.Join(root, "tmp/deleted")) {
		t.Error("live files were taken back to what they were")
	}
	if left := archives(t, vol); len(left) != 2 {
		t.Errorf("on the volume: %v, want the archive still", left)
	}
}

// TestALostAnswerIsGivenAgain: until muster has recorded it.
func TestALostAnswerIsGivenAgain(t *testing.T) {
	root, vol := world(t)
	past := time.Now().Add(-time.Hour)
	write(t, filepath.Join(root, "tmp/f"), "the agent's")
	must(t, os.Chtimes(filepath.Join(root, "tmp/f"), past, past))
	keep(t, root, vol)
	next := t.TempDir()
	write(t, filepath.Join(next, "tmp/f"), "newer")
	run(t, putBack(t, next, vol)) // lost
	restore(t, next, vol, Restored{Archives: 1, Beside: 1})
	restore(t, next, vol, Restored{})
}

// TestARestoreThatWasCutOffEndsTheSame: begun again, it puts each file where it
// belongs once.
func TestARestoreThatWasCutOffEndsTheSame(t *testing.T) {
	root, vol := world(t)
	past := time.Now().Add(-time.Hour)
	for _, f := range []string{"a", "b"} {
		write(t, filepath.Join(root, "tmp", f), "the agent's "+f)
		must(t, os.Chtimes(filepath.Join(root, "tmp", f), past, past))
	}
	keep(t, root, vol)
	next := t.TempDir()
	write(t, filepath.Join(next, "tmp/a"), "newer")
	// The first try got as far as a's copy, and left its unpacked files.
	write(t, filepath.Join(next, "tmp/a.kept"), "the agent's a")
	write(t, filepath.Join(next, "tmp/.muster-restore/tmp/b"), "half")
	restore(t, next, vol, Restored{Archives: 1, Beside: 1})
	for p, want := range map[string]string{"a": "newer", "a.kept": "the agent's a", "a.kept2": "(none)", "b": "the agent's b", ".muster-restore": "(none)"} {
		if got := read(filepath.Join(next, "tmp", p)); got != want {
			t.Errorf("%s is %q, want %q", p, got, want)
		}
	}
	if !isGone(filepath.Join(next, "tmp/.muster-restore")) {
		t.Error("what it unpacked is still there")
	}
}

// TestAFileIsNeverHalfThere: a tar that ends half-way through a file leaves
// nothing of it at its real path, and the archive is set aside.
func TestAFileIsNeverHalfThere(t *testing.T) {
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/a"), "whole")
	write(t, filepath.Join(root, "tmp/z"), "0123456789")
	keep(t, root, vol)
	next := t.TempDir()
	fakeTar(t, vol, "", "printf 01234 > '"+next+"/tmp/.muster-restore/tmp/z'")
	must(t, os.MkdirAll(filepath.Join(next, "tmp"), 0o700))
	restore(t, next, vol, Restored{Aside: 1})
	if got := read(filepath.Join(next, "tmp/z")); got != "(none)" {
		t.Errorf("half a file is at its real path: %q", got)
	}
	if read(filepath.Join(next, "tmp/a")) != "whole" {
		t.Error("the whole one is not back")
	}
}

// TestACommandEndsItself: before muster stops waiting for it, so nothing writes
// in the container after that.
func TestACommandEndsItself(t *testing.T) {
	podstatetest.NeedPerl(t)
	for _, tc := range []struct {
		cmd    []string
		within time.Duration
	}{{RestoreCommand(Place{}, Restore{}), RestoreTimeout}, {KeepCommand(Place{}, 1, 1), KeepTimeout}, {RecordedCommand(Place{}), RestoreTimeout}} {
		if tc.cmd[0] != "timeout" {
			t.Fatalf("%q does not end itself", tc.cmd[0])
		}
		if n, err := strconv.Atoi(tc.cmd[3]); err != nil || time.Duration(n)*time.Second > tc.within-10*time.Second {
			t.Errorf("it ends itself after %s s, and muster waits %s", tc.cmd[3], tc.within)
		}
	}
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/f"), "f")
	keep(t, root, vol)
	next := t.TempDir()
	fakeTar(t, vol, "sleep 30; touch '"+next+"/late'", "")
	cmd := putBack(t, next, vol)
	cmd[3] = "1"
	begun := time.Now()
	if err := exec.Command(cmd[0], cmd[1:]...).Run(); err == nil || time.Since(begun) > 20*time.Second {
		t.Fatalf("after %s: %v", time.Since(begun), err)
	}
	if out, _ := exec.Command("pgrep", "-f", next+"/late").Output(); len(out) != 0 {
		t.Errorf("what it started still runs: %s", out)
	}
}

// TestWhatAContainerSaysIsPlain: a refusal's words and folder are the container's
// to choose.
func TestWhatAContainerSaysIsPlain(t *testing.T) {
	_, err := ReadKept("refused\tno\x1b[31m\u202eway" + strings.Repeat("x", 500) + "\t1\t2\t/tmp/\x07a\n")
	var no *Refused
	if !errors.As(err, &no) {
		t.Fatal(err)
	}
	for _, s := range []string{no.Why, no.Folder} {
		if strings.ContainsAny(s, "\x1b\x07\u202e") || len([]rune(s)) > 121 {
			t.Errorf("%q", s)
		}
	}
	if _, err := ReadRestored("restored\t1-1\t0\t0\t0\t../../etc\n"); err == nil {
		t.Error("a folder of any name is taken")
	}
}

// TestWithoutItsNameNothingGoesToTheRealPaths: no name, one that is not there,
// or a container older than the start: each archive goes apart, whole.
func TestWithoutItsNameNothingGoesToTheRealPaths(t *testing.T) {
	for name, tc := range map[string]struct {
		name string
		age  time.Duration
		own  bool // the archive's own name
		want bool
	}{
		"control":                        {own: true, age: 90 * time.Second, want: true},
		"no name":                        {age: time.Hour},
		"no such archive":                {name: "5-5x01234567", age: time.Hour},
		"a container that ran all along": {own: true, age: 30 * time.Second},
		"never":                          {own: true, age: Never},
	} {
		root, vol := world(t)
		write(t, filepath.Join(root, "tmp/f"), "kept")
		keep(t, root, vol)
		a := keptAs[vol]
		if tc.own {
			tc.name = a
		}
		next := t.TempDir()
		got, err := ReadRestored(run(t, RestoreCommand(place(t, next, vol), Restore{Name: tc.name, Age: tc.age})))
		must(t, err)
		if back := read(filepath.Join(next, "tmp/f")) == "kept"; back != tc.want {
			t.Errorf("%s: at its real path %v, want %v", name, back, tc.want)
		}
		if apart := read(filepath.Join(vol, "older-"+a, "tmp/f")) == "kept"; apart == tc.want || apart != (len(got.Older) == 1) {
			t.Errorf("%s: apart %v, and the answer is %+v", name, apart, got)
		}
	}
}

// TestACutOffRestoreTakesNoOtherForTheNamedOne: it ended once the named archive
// was put back and before the older one was unpacked. The next try only does
// that.
func TestACutOffRestoreTakesNoOtherForTheNamedOne(t *testing.T) {
	first, vol := world(t)
	write(t, filepath.Join(first, "tmp/f"), "first")
	keep(t, first, vol)
	second := t.TempDir()
	write(t, filepath.Join(second, "tmp/f"), "second")
	keep(t, second, vol)
	next := t.TempDir()
	path := os.Getenv("PATH")
	fakeTar(t, vol, `case "$*" in *.older*) kill -9 $PPID; exit 1;; esac`, "")
	cmd := putBack(t, next, vol)
	if out, err := exec.Command(cmd[0], cmd[1:]...).Output(); err == nil {
		t.Fatalf("control: it was not cut off: %s", out)
	}
	t.Setenv("PATH", path)
	past := time.Now().Add(-time.Hour)
	write(t, filepath.Join(next, "tmp/f"), "worked on")
	must(t, os.Chtimes(filepath.Join(next, "tmp/f"), past, past))
	got, err := ReadRestored(run(t, cmd))
	if err != nil || got.Archives != 1 || len(got.Older) != 1 {
		t.Errorf("%+v %v, want one put back and one apart", got, err)
	}
	if text := read(filepath.Join(next, "tmp/f")); text != "worked on" {
		t.Errorf("the file is %q, want it left as it is", text)
	}
}

// TestAnArchiveStaysUntilItsRestoreIsRecorded: the container that got the files
// ended before that; the next one gets them, and says so once.
func TestAnArchiveStaysUntilItsRestoreIsRecorded(t *testing.T) {
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/f"), "kept")
	keep(t, root, vol)
	run(t, putBack(t, t.TempDir(), vol)) // a container that is gone
	next := t.TempDir()
	restore(t, next, vol, Restored{Archives: 1})
	if read(filepath.Join(next, "tmp/f")) != "kept" {
		t.Error("the files went with the container that was stopped")
	}
	if left := archives(t, vol); len(left) != 0 {
		t.Errorf("recorded, on the volume: %v", left)
	}
}

// TestWhatACutOffLeavesIsTidied: at the next keep, which carries none of it, and
// at the next restore.
func TestWhatACutOffLeavesIsTidied(t *testing.T) {
	for _, what := range []string{"keep", "restore"} {
		root, vol := world(t)
		write(t, filepath.Join(root, "tmp/f"), "f")
		junk := []string{filepath.Join(vol, ".tar"), filepath.Join(vol, ".older/x"), filepath.Join(root, "dev/shm/f.muster-new"),
			filepath.Join(root, "tmp/.muster-restore/x")}
		for _, p := range junk {
			write(t, p, "half")
		}
		write(t, filepath.Join(vol, ".moving"), junk[2])
		mine := filepath.Join(root, "tmp/mine.muster-new")
		write(t, mine, "the agent's")
		if what == "keep" {
			if n := keep(t, root, vol); n != 2 {
				t.Errorf("kept %d files, want the agent's 2", n)
			}
		} else {
			restore(t, root, vol, Restored{})
		}
		for _, p := range junk {
			if !isGone(p) {
				t.Errorf("after a %s, %s is still there", what, p)
			}
		}
		if isGone(mine) {
			t.Error("the agent's own file is gone")
		}
	}
}

// TestARetryStartsNoProgramPerFile: a second try of many files is as quick as
// the first.
func TestARetryStartsNoProgramPerFile(t *testing.T) {
	root, vol := world(t)
	for i := range 300 {
		write(t, filepath.Join(root, "tmp", strconv.Itoa(i)), "same")
	}
	keep(t, root, vol)
	next := t.TempDir()
	must(t, exec.Command("cp", "-a", root+"/tmp", next+"/tmp").Run())
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	for _, p := range []string{"cmp", "cp", "mv"} {
		must(t, os.WriteFile(filepath.Join(bin, p), []byte("#!/bin/sh\necho x >> '"+log+"'\n"), 0o700))
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	restore(t, next, vol, Restored{Archives: 1})
	if n := strings.Count(read(log), "x"); n != 0 {
		t.Errorf("%d programs were started for 300 files", n)
	}
}

// TestOnlyTheContainerThatWasGivenTheFilesIsHeard: the one asked to forget the
// answer is a new one. It says so, nothing is deleted, and it gets the files.
func TestOnlyTheContainerThatWasGivenTheFilesIsHeard(t *testing.T) {
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/f"), "kept")
	keep(t, root, vol)
	run(t, putBack(t, t.TempDir(), vol))
	next := t.TempDir()
	if err := ReadRecorded(run(t, RecordedCommand(place(t, next, vol)))); !errors.Is(err, ErrOtherContainer) {
		t.Errorf("another container forgot the answer: %v", err)
	}
	restore(t, next, vol, Restored{Archives: 1})
	if read(filepath.Join(next, "tmp/f")) != "kept" {
		t.Error("it did not get the files")
	}
}

// TestAnAnswerThatWasRecordedIsNotCountedAgain: muster said it, and could not
// tell the container so. The next restore's answer is only its own.
func TestAnAnswerThatWasRecordedIsNotCountedAgain(t *testing.T) {
	first, vol := world(t)
	past := time.Now().Add(-time.Hour)
	write(t, filepath.Join(first, "tmp/f"), "the agent's")
	must(t, os.Chtimes(filepath.Join(first, "tmp/f"), past, past))
	keep(t, first, vol)
	second := t.TempDir()
	write(t, filepath.Join(second, "tmp/f"), "newer")
	said, err := ReadRestored(run(t, putBack(t, second, vol)))
	if err != nil || said.Beside != 1 {
		t.Fatalf("control: %+v %v", said, err)
	}
	keep(t, second, vol)
	for _, seen := range []string{"", said.Number} {
		cp := filepath.Join(t.TempDir(), "kept")
		must(t, exec.Command("cp", "-a", vol, cp).Run())
		got, err := ReadRestored(run(t, RestoreCommand(place(t, t.TempDir(), cp), Restore{Name: keptAs[vol], Age: time.Hour, Seen: seen})))
		must(t, err)
		if want := map[bool]int{true: 1, false: 0}[seen == ""]; got.Beside != want || got.Number == said.Number && seen != "" {
			t.Errorf("recorded %q: %+v; want %d beside", seen, got, want)
		}
		if l := archives(t, cp); len(l) != 2 {
			t.Errorf("recorded %q: on the volume %v, want the last archive only", seen, l)
		}
	}
}
