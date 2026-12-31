package podstate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
)

// table is a process table as ProcScript prints it.
func table(self int, rows ...string) string {
	return fmt.Sprintf("self %d\n%s\n", self, strings.Join(rows, "\n"))
}

func row(pid, ppid int, comm, state string, args ...string) string {
	line := fmt.Sprintf("%d (%s) %s %d %d %d 0 -1 4194560 1 0 0 0 0 0 0 0 20 0 1 0 100 1000 10 1", pid, comm, state, ppid, pid, pid)
	return line + "\t" + strings.Join(args, "\x1f") + "\x1f"
}

var idlePod = []string{
	row(1, 0, "ccd", "S", "ccd", "serve"),
	row(20, 1, "tmux: server", "S", "tmux", "new-session"),
	row(30, 20, "claude", "S", "claude", "--resume"),
	row(31, 30, "hq", "S", "/usr/local/bin/hq", "mcp"),
	row(32, 1, "git", "Z"),
	row(40, 0, "sh", "S", "sh", "-c", "x"),
	row(41, 40, "tr", "R", "tr"),
}

var idleCLI = []agents.CLIState{{PID: 30, Status: agents.CLIStatusIdle}}

// TestLeftoversAreEverythingUnknown: an idle container has none, and any other
// process in it is one, whatever it is called or whoever its parent is.
func TestLeftoversAreEverythingUnknown(t *testing.T) {
	if left, err := Leftovers(table(40, idlePod...), idleCLI); err != nil || len(left) != 0 {
		t.Fatalf("an idle container: %v, %v; want nothing", left, err)
	}
	for name, r := range map[string]string{
		"a build left by nohup":          row(50, 1, "make", "S", "make", "all"),
		"a dev server left by setsid":    row(50, 1, "node", "S", "node", "server.js"),
		"a shell under the CLI":          row(50, 30, "bash", "S", "bash", "-c", "sleep 9"),
		"another tmux":                   row(50, 30, "tmux: server", "S", "tmux", "-L", "mine"),
		"the CLI's name, not listed":     row(50, 1, "claude", "S", "claude", "-p", "x"),
		"hq outside a CLI":               row(50, 1, "hq", "S", "hq", "mcp"),
		"ccd as the agent's own command": row(50, 30, "ccd", "S", "gh", "run", "watch"),
		"a stopped process":              row(50, 1, "vim", "T", "vim"),
		"one with no arguments":          row(50, 1, "x", "S"),
	} {
		left, err := Leftovers(table(40, append(idlePod[:len(idlePod):len(idlePod)], r)...), idleCLI)
		if err != nil || len(left) != 1 || left[0].PID != 50 {
			t.Errorf("%s: %v, %v; want it named", name, left, err)
		}
	}
	if left, err := Leftovers(table(40, idlePod...), nil); err != nil || len(left) == 0 {
		t.Errorf("a CLI nobody said is idle: %v, %v; want it named", left, err)
	}
}

// TestAnUnknownContainerIsAnError: no first line, no ccd at pid 1, a line that
// is no process.
func TestAnUnknownContainerIsAnError(t *testing.T) {
	for name, out := range map[string]string{
		"nothing":        "",
		"no pid 1":       table(40, idlePod[1:]...),
		"another init":   table(40, row(1, 0, "tini", "S", "tini")),
		"a torn line":    table(40, append(idlePod[:2:2], "garbage")...),
		"only its asker": "self 40\n",
	} {
		if _, err := Leftovers(out, idleCLI); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func use(at time.Time, name, input string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"content":[{"type":"tool_use","name":%q,"input":%s}]}}`,
		at.Format(time.RFC3339), name, input)
}

// TestPendingTimer: what makes the CLI speak again is pending until it fired.
func TestPendingTimer(t *testing.T) {
	now := time.Date(2020, 1, 8, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	for name, tc := range map[string]struct {
		lines []string
		want  bool
		bad   bool
	}{
		"none":                        {},
		"a wake-up to come":           {lines: []string{use(ago(time.Hour), "ScheduleWakeup", `{"delaySeconds":7200}`)}, want: true},
		"a wake-up long past":         {lines: []string{use(ago(3*time.Hour), "ScheduleWakeup", `{"delaySeconds":3600}`)}},
		"a recurring task":            {lines: []string{use(ago(24*time.Hour), "CronCreate", `{"cron":"0 9 * * *"}`)}, want: true},
		"a recurring task, its week":  {lines: []string{use(ago(8*24*time.Hour), "CronCreate", `{"cron":"0 9 * * *"}`)}},
		"a one-shot to come":          {lines: []string{use(ago(time.Hour), "CronCreate", `{"cron":"0 13 * * *","recurring":false}`)}, want: true},
		"a one-shot that fired":       {lines: []string{use(ago(5*time.Hour), "CronCreate", `{"cron":"0 8 * * *","recurring":false}`)}},
		"a one-shot nobody can parse": {lines: []string{use(ago(time.Hour), "CronCreate", `{"cron":"soon","recurring":false}`)}, want: true},
		"a task that was deleted": {lines: []string{use(ago(3*time.Hour), "CronCreate", `{"cron":"0 9 * * *"}`),
			use(ago(time.Hour), "CronDelete", `{"id":"a"}`)}},
		"another task was deleted": {lines: []string{use(ago(30*time.Hour), "CronCreate", `{"cron":"0 9 * * *","recurring":false}`),
			use(ago(29*time.Hour), "CronDelete", `{"id":"a"}`), use(ago(time.Hour), "CronCreate", `{"cron":"0 9 * * *"}`)}, want: true},
		"text that quotes one": {lines: []string{`{"type":"user","message":{"content":"\"name\":\"CronCreate\""}}`}},
		"a line that is torn":  {lines: []string{`{"type":"assistant","mess`}, bad: true},
	} {
		got, err := PendingTimer(strings.Join(tc.lines, "\n"), now)
		if (got != "") != tc.want || (err != nil) != tc.bad {
			t.Errorf("%s: %q, %v; want pending %v, an error %v", name, got, err, tc.want, tc.bad)
		}
	}
}

func sh(t *testing.T, script string, args ...string) (string, error) {
	t.Helper()
	out, err := exec.Command("sh", append([]string{"-c", script, "sh"}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, p, content string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(p), 0o700))
	must(t, os.WriteFile(p, []byte(content), 0o600))
}

func read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "(none)"
	}
	return string(b)
}

// TestTimerScriptReadsEveryTranscript: subagents' too, and one it cannot read is
// a failure, not "none".
func TestTimerScriptReadsEveryTranscript(t *testing.T) {
	dir := t.TempDir()
	if out, err := sh(t, TimerScript, dir); err != nil || out != "" {
		t.Fatalf("no transcripts: %q %v", out, err)
	}
	line := use(time.Now(), "ScheduleWakeup", `{"delaySeconds":3600}`)
	write(t, filepath.Join(dir, "projects/p/quiet.jsonl"), "{}\n")
	if out, err := sh(t, TimerScript, dir); err != nil || out != "" {
		t.Fatalf("no timers: %q %v", out, err)
	}
	deep := filepath.Join(dir, "projects/p/s/subagents/a.jsonl")
	write(t, deep, "{}\n"+line+"\n")
	if out, err := sh(t, TimerScript, dir); err != nil || out != line {
		t.Fatalf("a timer: %q %v", out, err)
	}
	if os.Getuid() == 0 {
		return // root reads everything
	}
	must(t, os.Chmod(deep, 0))
	if out, err := sh(t, TimerScript, dir); err == nil {
		t.Fatalf("a transcript that cannot be read: %q, want a failure", out)
	}
}

// world is a container's root and the volume beside it.
func world(t *testing.T) (root, vol string) {
	t.Helper()
	root = t.TempDir()
	return root, filepath.Join(t.TempDir(), "kept")
}

func keep(t *testing.T, root, vol string, maxBytes, maxFiles int64) (string, error) {
	t.Helper()
	return sh(t, KeepScript, KeepArgs(root, vol, "/home/node", maxBytes, maxFiles)...)
}

// TestFilesOutsideTheVolumeSurvive: a repository with a commit and no remote, a
// worktree whose repository is in /tmp, a stash, plain and hidden files, links
// and old modification times come back in a new container as they were; caches
// and the volume itself are not carried, and the archive is private.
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
	write(t, filepath.Join(root, "home/node/.bashrc"), "mine")
	old := filepath.Join(root, "tmp/old")
	write(t, old, "old")
	then := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	must(t, os.Chtimes(old, then, then))
	must(t, os.Symlink("old", filepath.Join(root, "tmp/link")))
	write(t, filepath.Join(root, "tmp/ro/f"), "in a read-only directory")
	must(t, os.Chmod(filepath.Join(root, "tmp/ro"), 0o500))
	must(t, os.MkdirAll(filepath.Join(root, "tmp/empty"), 0o750))
	write(t, filepath.Join(root, "home/node/.cache/big"), "cache")
	write(t, filepath.Join(root, "data/workspace/w"), "on the volume")

	if out, err := keep(t, root, vol, 1<<20, 1000); err != nil || !strings.HasPrefix(out, "kept ") || out == "kept 0 0" {
		t.Fatalf("keep: %q %v", out, err)
	}
	archives, _ := filepath.Glob(vol + "/*.tar")
	if len(archives) != 1 {
		t.Fatalf("archives: %v, want one", archives)
	}
	fi, err := os.Stat(archives[0])
	must(t, err)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("the archive is %v, want 0600", fi.Mode())
	}

	next := t.TempDir()
	write(t, filepath.Join(next, "home/node/.bashrc"), "the image's")
	must(t, os.Chtimes(filepath.Join(next, "home/node/.bashrc"), then, then))
	if out, err := sh(t, RestoreScript, next, vol); err != nil || out != "restored 1" {
		t.Fatalf("restore: %q %v", out, err)
	}
	again := filepath.Join(next, "tmp/clone")
	if got := git(again, "rev-parse", "HEAD"); got != head {
		t.Errorf("the commit is %s, want %s", got, head)
	}
	if got := git(again, "stash", "list"); !strings.Contains(got, "stash@{0}") {
		t.Errorf("the stash is gone: %q", got)
	}
	for p, want := range map[string]string{"tmp/plain file\nwith a newline": "x", "home/node/.bashrc": "mine", "tmp/link": "old", "tmp/wt/a": "one",
		"tmp/ro/f": "in a read-only directory",
		"home/node/.cache/big": "(none)", "data/workspace/w": "(none)"} {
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
	if left, _ := filepath.Glob(vol + "/*"); len(left) != 0 {
		t.Errorf("left on the volume: %v", left)
	}
}

// TestARestoreLeavesNewerFiles: what the new container wrote stays.
func TestARestoreLeavesNewerFiles(t *testing.T) {
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/f"), "before")
	past := time.Now().Add(-time.Hour)
	must(t, os.Chtimes(filepath.Join(root, "tmp/f"), past, past))
	if out, err := keep(t, root, vol, 1<<20, 1000); err != nil {
		t.Fatalf("keep: %q %v", out, err)
	}
	next := t.TempDir()
	write(t, filepath.Join(next, "tmp/f"), "newer")
	if out, err := sh(t, RestoreScript, next, vol); err != nil || out != "restored 1" {
		t.Fatalf("restore: %q %v", out, err)
	}
	if got := read(filepath.Join(next, "tmp/f")); got != "newer" {
		t.Errorf("a newer file was overwritten with %q", got)
	}
}

// TestWhatCannotBeKeptIsAFailure: too many bytes, too many files, one that
// cannot be read; and none leaves an archive behind.
func TestWhatCannotBeKeptIsAFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		bytes, files int64
		mode         os.FileMode
		why          string
	}{
		"control":        {1 << 20, 10, 0o600, ""},
		"too many bytes": {4, 10, 0o600, "too much to keep"},
		"too many files": {1 << 20, 1, 0o600, "too much to keep"},
		"unreadable":     {1 << 20, 10, 0, "cannot be read"},
	} {
		if tc.mode == 0 && os.Getuid() == 0 {
			continue
		}
		root, vol := world(t)
		write(t, filepath.Join(root, "tmp/a"), "12345")
		write(t, filepath.Join(root, "tmp/b"), "12345")
		must(t, os.Chmod(filepath.Join(root, "tmp/b"), tc.mode))
		out, err := keep(t, root, vol, tc.bytes, tc.files)
		if (err != nil) != (tc.why != "") || !strings.Contains(out, tc.why) {
			t.Errorf("%s: %q %v; want %q", name, out, err, tc.why)
		}
		left, _ := os.ReadDir(vol)
		if tc.why != "" && len(left) != 0 {
			t.Errorf("%s: left %v on the volume", name, left)
		}
	}
}

// TestACorruptArchiveIsNotKept: the archive is read back against the files. A
// tar whose archive differs stands in for a disk that loses a byte.
func TestACorruptArchiveIsNotKept(t *testing.T) {
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/a"), "12345")
	real, err := exec.LookPath("tar")
	must(t, err)
	bin := t.TempDir()
	fake := "#!/bin/sh\n" + real + ` "$@" || exit
case $1 in --null) sed -i s/12345/12045/ "` + vol + `/.tar" 2>/dev/null; esac; true
`
	must(t, os.WriteFile(filepath.Join(bin, "tar"), []byte(fake), 0o700))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	out, err := keep(t, root, vol, 1<<20, 10)
	if err == nil || !strings.Contains(out, "does not match") {
		t.Fatalf("a corrupt archive: %q %v; want a failure", out, err)
	}
	if left, _ := filepath.Glob(vol + "/*.tar"); len(left) != 0 {
		t.Errorf("it was kept: %v", left)
	}
}

// TestACalledOffSleepsArchiveIsReplaced: a second archive of the same container
// is the only one.
func TestACalledOffSleepsArchiveIsReplaced(t *testing.T) {
	root, vol := world(t)
	write(t, filepath.Join(root, "tmp/gone"), "x")
	write(t, filepath.Join(root, "tmp/stays"), "x")
	if out, err := keep(t, root, vol, 1<<20, 10); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	must(t, os.Remove(filepath.Join(root, "tmp/gone")))
	time.Sleep(1100 * time.Millisecond) // an archive is named by its second
	if out, err := keep(t, root, vol, 1<<20, 10); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	next := t.TempDir()
	if out, err := sh(t, RestoreScript, next, vol); err != nil || out != "restored 1" {
		t.Fatalf("restore: %q %v", out, err)
	}
	if got := read(filepath.Join(next, "tmp/gone")); got != "(none)" {
		t.Error("a file deleted after a called-off sleep came back")
	}
}
