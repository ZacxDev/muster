// Package podstate is what muster asks an agent's own container before it puts
// the agent to sleep, and what it carries over a sleep (internal/api
// agent_sleep.go; docs/provisioner.md, "Sleeping agents"): the processes it
// runs, the timers its CLI holds, and the files it made outside its volume.
//
// 🔴 ASKED BY EXEC, NOT BY ccd. The scripts here run in the container through
// the provisioner's Exec (agentprovision.Adapter), so they answer for a pod
// started by any image, one from before this package included. What is known
// infrastructure is decided here, in Go, from the raw process table.
//
// 🔴 EVERY ANSWER FAILS TOWARDS "BUSY". A process nobody can name, a transcript
// that does not parse, a table with no ccd in it: the agent stays awake.
package podstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/cronspec"
	"github.com/ZacxDev/muster/internal/podagent"
	"github.com/ZacxDev/muster/internal/procstat"
)

// ---------------------------------------------------------------------------
// PROCESSES
// ---------------------------------------------------------------------------

// ProcScript prints its own pid, then every process: its stat line, a tab, and
// its arguments, 0x1f after each. One that ends while it is read is left out.
const ProcScript = `echo "self $$"
for d in /proc/[0-9]*; do
	s=$(cat "$d/stat" 2>/dev/null) || continue
	[ -n "$s" ] || continue
	printf '%s\t%s\n' "$s" "$(tr '\0\n\t' '\037  ' < "$d/cmdline" 2>/dev/null)"
done`

// Proc is one process of the container.
type Proc struct {
	PID, PPID int
	Comm      string
	State     string
	Args      []string
}

// String names a process for the log and the chief: its program and its pid,
// never its arguments, which can hold a secret.
func (p Proc) String() string { return p.Comm + " (" + strconv.Itoa(p.PID) + ")" }

// program is what p was started as: argv[0]'s base name.
func (p Proc) program() string {
	if len(p.Args) == 0 {
		return ""
	}
	return path.Base(p.Args[0])
}

// Leftovers reads ProcScript's answer: every live process of the container that
// is not known infrastructure and not a CLI in clis, each of which said it is
// idle. Known, by its place in the tree as well as its name:
//
//   - pid 1 and any process running ccd itself, by a ccd verb the image runs;
//   - the tmux server ccd started (pid 1's child), which holds the CLIs;
//   - the idle CLIs, an opencode lane's server among them;
//   - `hq mcp`, the one MCP server ccd configures as a program, under a CLI;
//   - this script, and what it runs.
//
// Everything else is work: a build left by nohup or setsid, a dev server, a
// repository's own MCP server, another tmux.
func Leftovers(out string, clis []agents.CLIState) ([]Proc, error) {
	first, rest, _ := strings.Cut(out, "\n")
	self, err := strconv.Atoi(strings.TrimPrefix(first, "self "))
	if err != nil {
		return nil, errors.New("podstate: the process table did not say who asked")
	}
	procs := map[int]Proc{}
	var order []int
	for _, line := range strings.Split(strings.TrimRight(rest, "\n"), "\n") {
		stat, args, _ := strings.Cut(line, "\t")
		pid, err := strconv.Atoi(strings.TrimSpace(strings.SplitN(stat, "(", 2)[0]))
		st, ok := procstat.Parse([]byte(stat))
		if err != nil || !ok {
			return nil, fmt.Errorf("podstate: %d lines of the process table, and one is not a process", len(order)+1)
		}
		p := Proc{PID: pid, PPID: st.PPID, Comm: st.Comm, State: st.State}
		if args = strings.TrimRight(args, "\x1f"); args != "" {
			p.Args = strings.Split(args, "\x1f")
		}
		procs[pid] = p
		order = append(order, pid)
	}
	if init, ok := procs[1]; !ok || !isCCD(init) {
		return nil, errors.New("podstate: the container's first process is not ccd, so nothing in it is known")
	}
	cli := map[int]bool{}
	for _, c := range clis {
		cli[c.PID] = true
	}
	mine := func(p Proc) bool { // the script itself, and its descendants
		for n := 0; n < 64; n++ {
			if p.PID == self {
				return true
			}
			next, ok := procs[p.PPID]
			if !ok {
				return false
			}
			p = next
		}
		return false
	}
	var left []Proc
	for _, pid := range order {
		p := procs[pid]
		switch {
		case p.State == "Z", isCCD(p), cli[pid], mine(p):
		case p.Comm == "tmux: server" && p.PPID == 1:
		case p.program() == podagent.HQCommand && len(p.Args) > 1 && p.Args[1] == "mcp" && cli[p.PPID]:
		default:
			left = append(left, p)
		}
	}
	return left, nil
}

// ccdVerbs are the ccd commands the image itself runs. The same binary is `gh`
// to a tool call: that is the agent's, and not listed.
var ccdVerbs = map[string]bool{"serve": true, "hook": true, "approve": true, "connect-git": true, "seed": true}

func isCCD(p Proc) bool {
	return p.Comm == "ccd" && p.program() == "ccd" && len(p.Args) > 1 && ccdVerbs[p.Args[1]]
}

// ---------------------------------------------------------------------------
// TIMERS
// ---------------------------------------------------------------------------

// maxTimerBytes bounds the timer script's answer; more than that is not read,
// and unknown is awake.
const maxTimerBytes = 8 << 20

// MaxAnswer is the most a command here may print: a container that prints more
// is answered by an error, never held in memory.
const MaxAnswer = maxTimerBytes + 1

// TimerScript prints the transcript lines under $1 (the CLI's config
// directory), from the last 8 days, that name a tool which makes the CLI speak
// again by itself, and then every line that names one of those calls: its
// answer among them. It fails when a transcript cannot be read.
const TimerScript = `[ -d "$1/projects" ] || exit 0
[ -z "$(find "$1/projects" ! -readable -print 2>&1 | head -n 1)" ] || { echo "a transcript cannot be read" >&2; exit 1; }
calls=$(find "$1/projects" -type f -name '*.jsonl' -mtime -8 -exec sh -c \
	'grep -hE "\"name\" ?: ?\"(ScheduleWakeup|CronCreate|CronDelete)\"" "$@"; [ $? -le 1 ]' sh {} +) || { echo "the transcripts could not be searched" >&2; exit 1; }
[ -n "$calls" ] || exit 0
printf '%s\n' "$calls"
ids=$(printf '%s\n' "$calls" | grep -oE '"toolu_[A-Za-z0-9_-]+"' | sort -u)
[ -n "$ids" ] || exit 0
printf '%s\n' "$ids" | grep -rhF --include='*.jsonl' -f - "$1/projects" || [ $? -le 1 ]`

// cronLife is how long Claude Code keeps a scheduled task it was given; a
// recurring one ends by itself after it.
const cronLife = 7 * 24 * time.Hour

// timerSlack is how late a timer may fire and still be waited for.
const timerSlack = 10 * time.Minute

// The words Claude Code answers a scheduled task's tools with.
var (
	cronMade    = regexp.MustCompile(`^Scheduled (?:recurring job|one-shot task) ([0-9A-Za-z_-]+)`)
	cronDropped = regexp.MustCompile(`^Cancelled job ([0-9A-Za-z_-]+)`)
)

// PendingTimer reads TimerScript's answer: what will make the agent's CLI speak
// again by itself, "" for nothing. A one-shot is pending until it is due, and
// never when it has no due time at all (31 February); a recurring task until the
// CLI drops it, or a deletion of it, by its id, that the CLI answered it had
// done. A task whose id is not known is pending.
func PendingTimer(out string, now time.Time) (string, error) {
	if len(out) >= maxTimerBytes {
		return "", errors.New("podstate: too many timers to read")
	}
	type call struct {
		name string
		at   time.Time
		in   timerInput
	}
	// By the call's id: a transcript copied by a resumed or forked session
	// holds the same call again.
	calls, answers := map[string]call{}, map[string]string{}
	refused := map[string]bool{}
	for _, line := range bytes.Split([]byte(out), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec struct {
			Timestamp time.Time `json:"timestamp"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			return "", fmt.Errorf("podstate: a transcript line that names a timer does not parse: %w", err)
		}
		var parts []struct {
			Type    string          `json:"type"`
			ID      string          `json:"id"`
			Name    string          `json:"name"`
			Input   json.RawMessage `json:"input"`
			Of      string          `json:"tool_use_id"`
			IsError bool            `json:"is_error"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(rec.Message.Content, &parts) != nil {
			continue // a message's plain text that quotes one
		}
		for _, p := range parts {
			switch {
			case p.Type == "tool_result" && p.Of != "":
				answers[p.Of] = resultText(p.Content)
				refused[p.Of] = p.IsError
			case p.Type == "tool_use" && (p.Name == "ScheduleWakeup" || p.Name == "CronCreate" || p.Name == "CronDelete"):
				c := call{name: p.Name, at: rec.Timestamp}
				if rec.Timestamp.IsZero() || p.ID == "" {
					return "", errors.New("podstate: a timer with no time or no id")
				}
				if err := json.Unmarshal(p.Input, &c.in); err != nil {
					return "", fmt.Errorf("podstate: a timer that does not parse: %w", err)
				}
				calls[p.ID] = c
			}
		}
	}
	dropped := map[string]time.Time{} // a task's id, and when it was last dropped
	for id, c := range calls {
		if m := cronDropped.FindStringSubmatch(answers[id]); c.name == "CronDelete" && m != nil && c.at.After(dropped[m[1]]) {
			dropped[m[1]] = c.at
		}
	}
	cron, wake := false, time.Time{}
	for id, c := range calls {
		if refused[id] {
			continue
		}
		switch c.name {
		case "ScheduleWakeup":
			if at := c.at.Add(time.Duration(c.in.Delay * float64(time.Second))); at.After(wake) {
				wake = at
			}
		case "CronCreate":
			until := c.at.Add(cronLife)
			if c.in.Recurring != nil && !*c.in.Recurring {
				if spec, err := cronspec.Parse(c.in.Cron); err == nil {
					next, ok := spec.Next(c.at.UTC())
					if !ok {
						continue // never due
					}
					until = next
				}
			}
			if m := cronMade.FindStringSubmatch(answers[id]); m != nil && !dropped[m[1]].Before(c.at) {
				continue
			}
			cron = cron || now.Before(until.Add(timerSlack))
		}
	}
	switch {
	case now.Before(wake.Add(timerSlack)):
		return "it set itself a wake-up for " + wake.UTC().Format("2006-01-02 15:04 UTC"), nil
	case cron:
		return "it has a scheduled task", nil
	}
	return "", nil
}

type timerInput struct {
	Delay     float64 `json:"delaySeconds"`
	Cron      string  `json:"cron"`
	Recurring *bool   `json:"recurring"`
}

// resultText is a tool result's text: a string, or its text blocks.
func resultText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &blocks)
	for _, b := range blocks {
		text += b.Text
	}
	return text
}
