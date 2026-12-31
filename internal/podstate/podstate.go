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

// TimerScript prints the transcript lines under $1 (the CLI's config
// directory), from the last 8 days, that name a tool which makes the CLI speak
// again by itself. It fails when a transcript cannot be read.
const TimerScript = `[ -d "$1/projects" ] || exit 0
[ -z "$(find "$1/projects" ! -readable -print 2>&1 | head -n 1)" ] || { echo "a transcript cannot be read" >&2; exit 1; }
find "$1/projects" -type f -name '*.jsonl' -mtime -8 -exec grep -hE '"name" ?: ?"(ScheduleWakeup|CronCreate|CronDelete)"' {} + || [ $? -le 1 ]`

// cronLife is how long Claude Code keeps a scheduled task it was given; a
// recurring one ends by itself after it.
const cronLife = 7 * 24 * time.Hour

// timerSlack is how late a timer may fire and still be waited for.
const timerSlack = 10 * time.Minute

// PendingTimer reads TimerScript's answer: what will make the agent's CLI speak
// again by itself, "" for nothing. A one-shot is pending until it is due; a
// recurring task until the CLI drops it, or every task made in that time was
// deleted: a deletion does not say here which task it was.
func PendingTimer(out string, now time.Time) (string, error) {
	if len(out) >= maxTimerBytes {
		return "", errors.New("podstate: too many timers to read")
	}
	created, live, deleted, wake := 0, 0, 0, time.Time{}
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
			Type  string `json:"type"`
			Name  string `json:"name"`
			Input struct {
				Delay     float64 `json:"delaySeconds"`
				Cron      string  `json:"cron"`
				Recurring *bool   `json:"recurring"`
			} `json:"input"`
		}
		if json.Unmarshal(rec.Message.Content, &parts) != nil {
			continue // a message's plain text that quotes one
		}
		for _, p := range parts {
			if p.Type != "tool_use" {
				continue
			}
			if rec.Timestamp.IsZero() {
				return "", errors.New("podstate: a timer with no time")
			}
			switch p.Name {
			case "ScheduleWakeup":
				if at := rec.Timestamp.Add(time.Duration(p.Input.Delay * float64(time.Second))); at.After(wake) {
					wake = at
				}
			case "CronDelete":
				deleted++
			case "CronCreate":
				created++
				until := rec.Timestamp.Add(cronLife)
				if p.Input.Recurring != nil && !*p.Input.Recurring {
					if c, err := cronspec.Parse(p.Input.Cron); err == nil {
						if next, ok := c.Next(rec.Timestamp.UTC()); ok {
							until = next
						}
					}
				}
				if now.Before(until.Add(timerSlack)) {
					live++
				}
			}
		}
	}
	switch {
	case now.Before(wake.Add(timerSlack)):
		return "it set itself a wake-up for " + wake.UTC().Format("2006-01-02 15:04 UTC"), nil
	case live > 0 && created > deleted:
		return "it has a scheduled task", nil
	}
	return "", nil
}

// ---------------------------------------------------------------------------
// FILES OUTSIDE THE VOLUME
// ---------------------------------------------------------------------------

// KeepDir is where a sleeping agent's files from outside its volume are: on the
// volume, beside its workspace and never in it.
const KeepDir = "/data/muster-kept"

// The bounds of one archive. Past them the agent stays awake.
const (
	KeepMaxBytes = 512 << 20
	KeepMaxFiles = 50_000
	// KeepTimeout bounds making and checking one, RestoreTimeout putting one back.
	KeepTimeout    = 60 * time.Second
	RestoreTimeout = 90 * time.Second
	// keepSpareKB is what must stay free on the volume beside the archive.
	keepSpareKB = 256 << 10
)

// keepSkip is what is not carried: other filesystems, the package store and
// caches (downloaded again on demand), and the sockets and scratch of the
// programs the image itself runs. Relative to the root, as find -path takes it.
func keepSkip(home string) []string {
	home = "." + strings.TrimRight(home, "/")
	return []string{"./proc", "./sys", "./dev", "./data", "./nix",
		"./tmp/ccd-*", "./tmp/tmux-*", "./tmp/node-compile-cache", "./tmp/go-build*", "./tmp/.bun-*",
		home + "/.cache", home + "/.npm", home + "/go/pkg/mod", home + "/.cargo/registry", home + "/.nix-*", home + "/.local/state/nix"}
}

// KeepArgs is KeepScript's arguments.
func KeepArgs(root, dir, home string, maxBytes, maxFiles int64) []string {
	return append([]string{root, dir, strconv.FormatInt(maxBytes, 10), strconv.FormatInt(maxFiles, 10), strconv.Itoa(keepSpareKB)}, keepSkip(home)...)
}

// KeepScript archives into $2 every file, link and directory under $1 that this
// user owns and that changed since the container started (its change time, which
// an unpacked archive or a copied old file cannot backdate), except the paths
// from $6 on. $3 and $4 are the most bytes and files, $5 the KiB left free.
//
// 🔴 IT IS KEPT ONLY WHEN PROVED: `tar --compare` reads every file back against
// the archive before the archive gets its name. Anything unreadable, too big,
// or changed meanwhile is a failure with no archive, and the agent stays awake.
// An older archive of this same container is then dropped: it is of a sleep that
// was called off. One of an earlier container stays, for RestoreScript.
// Prints "kept <files> <bytes>".
const KeepScript = `set -u; umask 077; export LC_ALL=C
root=$1 dir=$2 max=$3 most=$4 spare=$5; shift 5
no() { rm -f "$dir/.list" "$dir/.tar" "$dir/.dirs"; echo "$1" >&2; exit 1; }
mkdir -p "$dir" && cd "$root" || no "no place to keep them"
up=$(sed 's/^.*) //' /proc/1/stat | cut -d' ' -f20); hz=$(getconf CLK_TCK)
since=$(awk -v u="$up" -v h="$hz" '/^btime/ { printf "%d", $2 + u / h - 2 }' /proc/stat)
[ -n "$since" ] || no "the container's start is unknown"
n=$#; while [ "$n" -gt 0 ]; do p=$1; shift; set -- "$@" -path "$p" -prune -o; n=$((n - 1)); done
mine() { find . -xdev "$@" 2>/dev/null; }
u=$(id -u)
[ -z "$(mine "$@" -user "$u" \( -type d ! \( -readable -executable \) -o -type f ! -readable \) -newerct "@$since" -print | head -n 1)" ] ||
	no "some of its files cannot be read"
mine "$@" -user "$u" -newerct "@$since" \( -type f -o -type l \) -print0 > "$dir/.list"
mine "$@" -user "$u" -newerct "@$since" -type d -print0 |
	tar --null --no-recursion -T - -cpf "$dir/.dirs" 2>/dev/null || no "its directories could not be archived"
set -- $(mine "$@" -user "$u" -newerct "@$since" \( -type f -o -type l \) -printf '%s\n' | awk '{ n++; b += $1 } END { printf "%d %d", n, b }')
[ "$1" -le "$most" ] && [ "$2" -le "$max" ] || no "too much to keep: $1 files, $2 bytes"
if [ "$1" -eq 0 ]; then rm -f "$dir/.list" "$dir/.dirs"; echo "kept 0 0"; exit 0; fi
free=$(df -Pk "$dir" | awk 'NR == 2 { print $4 }')
[ "$free" -gt $(($2 / 1024 + $1 * 2 + spare)) ] || no "no room on the volume for $2 bytes"
tar --null --no-recursion -T "$dir/.list" -cpf "$dir/.tar" 2>/dev/null || no "its files could not be archived"
tar -df "$dir/.tar" >/dev/null 2>&1 || no "the archive does not match the files"
sync "$dir/.tar" "$dir/.dirs" 2>/dev/null
name=$dir/$(date +%s)-$up
mv "$dir/.dirs" "$name.dirs" && mv "$dir/.tar" "$name.tar" || no "the archive could not be named"
rm -f "$dir/.list"
for old in "$dir"/*-"$up".tar; do [ "$old" = "$name.tar" ] || rm -f "$old" "${old%.tar}.dirs"; done
echo "kept $1 $2"`

// RestoreScript puts every archive in $2 back under $1, oldest first, and
// deletes each once it is back. 🔴 A FILE THAT IS NEWER NOW IS LEFT AS IT IS
// (what the container wrote as it started). The files come first, then the
// directories' own modes: a read-only one would refuse its files.
// Prints "restored <archives>".
const RestoreScript = `set -u; umask 077; export LC_ALL=C
n=0
for a in "$2"/*.tar; do
	[ -f "$a" ] || continue
	d=${a%.tar}.dirs
	tar -C "$1" --keep-newer-files --warning=no-ignore-newer -xpf "$a" >/dev/null 2>&1 &&
		{ [ ! -f "$d" ] || tar -C "$1" -xpf "$d" >/dev/null 2>&1; } || { echo "an archive could not be put back" >&2; exit 1; }
	rm -f "$a" "$d"; n=$((n + 1))
done
echo "restored $n"`
