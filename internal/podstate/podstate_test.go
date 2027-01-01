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

// use is a tool call as a transcript holds it, its id made from its time.
func use(at time.Time, name, input string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"content":[{"type":"tool_use","id":"toolu_%d","name":%q,"input":%s}]}}`,
		at.Format(time.RFC3339), at.Unix(), name, input)
}

// said is the CLI's answer to the call made at at.
func said(at time.Time, text string, failed bool) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":[{"tool_use_id":"toolu_%d","type":"tool_result","content":%q,"is_error":%v}]}}`,
		at.Format(time.RFC3339), at.Unix(), text, failed)
}

// TestPendingTimer: what makes the CLI speak again is pending until it fired, or
// until the CLI said it dropped that very task.
func TestPendingTimer(t *testing.T) {
	now := time.Date(2020, 1, 8, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	h := time.Hour
	daily := func(at time.Time, id string) string {
		return use(at, "CronCreate", `{"cron":"0 9 * * *"}`) + "\n" + said(at, "Scheduled recurring job "+id+" (every day). Auto-expires after 7 days.", false)
	}
	drop := func(at time.Time, id string) string {
		return use(at, "CronDelete", `{"id":"`+id+`"}`) + "\n" + said(at, "Cancelled job "+id+".", false)
	}
	for name, tc := range map[string]struct {
		lines []string
		want  bool
		bad   bool
	}{
		"none":                        {},
		"a wake-up to come":           {lines: []string{use(ago(h), "ScheduleWakeup", `{"delaySeconds":7200}`)}, want: true},
		"a wake-up long past":         {lines: []string{use(ago(3*h), "ScheduleWakeup", `{"delaySeconds":3600}`)}},
		"a recurring task":            {lines: []string{daily(ago(24*h), "a1")}, want: true},
		"a recurring task, its week":  {lines: []string{daily(ago(8*24*h), "a1")}},
		"a one-shot to come":          {lines: []string{use(ago(h), "CronCreate", `{"cron":"0 13 * * *","recurring":false}`)}, want: true},
		"a one-shot that fired":       {lines: []string{use(ago(5*h), "CronCreate", `{"cron":"0 8 * * *","recurring":false}`)}},
		"a one-shot never due":        {lines: []string{use(ago(h), "CronCreate", `{"cron":"0 0 31 2 *","recurring":false}`)}},
		"a one-shot nobody can parse": {lines: []string{use(ago(h), "CronCreate", `{"cron":"soon","recurring":false}`)}, want: true},
		"a task that was deleted":     {lines: []string{daily(ago(3*h), "a1"), drop(ago(h), "a1")}},
		"a one-shot that was deleted": {lines: []string{use(ago(3*h), "CronCreate", `{"cron":"0 13 * * *","recurring":false}`),
			said(ago(3*h), "Scheduled one-shot task a1 (at 13:00). It will fire once then auto-delete.", false), drop(ago(h), "a1")}},
		"another task was deleted":        {lines: []string{daily(ago(3*h), "a1"), daily(ago(2*h), "b2"), drop(ago(h), "a1")}, want: true},
		"two deletions of one, two tasks": {lines: []string{daily(ago(4*h), "a1"), daily(ago(3*h), "b2"), drop(ago(2*h), "a1"), drop(ago(h), "a1")}, want: true},
		"a deletion that failed": {lines: []string{daily(ago(3*h), "a1"), use(ago(h), "CronDelete", `{"id":"a1"}`),
			said(ago(h), "No scheduled job with id 'a1'", true)}, want: true},
		"a deletion nobody answered": {lines: []string{daily(ago(3*h), "a1"), use(ago(h), "CronDelete", `{"id":"a1"}`)}, want: true},
		"a task whose id is not known": {lines: []string{use(ago(3*h), "CronCreate", `{"cron":"0 9 * * *"}`), said(ago(3*h), "ok", false),
			drop(ago(h), "a1")}, want: true},
		"a task that was refused": {lines: []string{use(ago(3*h), "CronCreate", `{"cron":"bad"}`), said(ago(3*h), "Invalid cron expression", true)}},
		"text that quotes one":    {lines: []string{`{"type":"user","message":{"content":"\"name\":\"CronCreate\""}}`}},
		"a line that is torn":     {lines: []string{`{"type":"assistant","mess`}, bad: true},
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
	at := time.Now()
	line, answer := use(at, "CronCreate", `{"cron":"0 9 * * *"}`), said(at, "Scheduled recurring job a1", false)
	write(t, filepath.Join(dir, "projects/p/quiet.jsonl"), "{}\n")
	if out, err := sh(t, TimerScript, dir); err != nil || out != "" {
		t.Fatalf("no timers: %q %v", out, err)
	}
	deep := filepath.Join(dir, "projects/p/s/subagents/a.jsonl")
	write(t, deep, "{}\n"+line+"\n"+answer+"\n")
	if out, err := sh(t, TimerScript, dir); err != nil || !strings.Contains(out, line) || !strings.Contains(out, answer) {
		t.Fatalf("a timer and its answer: %q %v", out, err)
	}
	// A search that fails is a failure too.
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "grep"), []byte("#!/bin/sh\nexit 2\n"), 0o700))
	path := os.Getenv("PATH")
	t.Setenv("PATH", bin+":"+path)
	if out, err := sh(t, TimerScript, dir); err == nil {
		t.Fatalf("a search that failed: %q, want a failure", out)
	}
	t.Setenv("PATH", path)
	if os.Getuid() == 0 {
		return // root reads everything
	}
	must(t, os.Chmod(deep, 0))
	if out, err := sh(t, TimerScript, dir); err == nil {
		t.Fatalf("a transcript that cannot be read: %q, want a failure", out)
	}
}
