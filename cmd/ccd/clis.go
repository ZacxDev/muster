package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/procstat"
)

// GET /v1/clis — WHICH CLIs IN THIS POD ARE WORKING, BY THEIR OWN ACCOUNT.
//
// muster's owner_asked (internal/api chief_owner_release.go) releases a gate
// only while the owner's turn runs in ONE lane and every OTHER CLI in the pod
// is idle: the pod's CLIs share one muster credential, so a tool call does not
// say which CLI made it, and "only the owner's lane is working" is what makes
// the caller the owner's lane.
//
// 🔴 THE STATUS IS THE CLI'S OWN — the `status` Claude Code writes in its
// sessions file (<CLAUDE_CONFIG_DIR>/sessions/<pid>.json: busy, waiting,
// shell, idle) — for every LIVE process that wrote one (the pid is running, not
// a zombie, and has the start time the file records). Never ccd's turn slot or
// hook bookkeeping: a turn ccd answered 504 to that the CLI is still running,
// and a turn the CLI started by itself (a background task finishing), both say
// "busy" here. Every CLI in the pod shares CLAUDE_CONFIG_DIR, so every one —
// the primary, each lane, a job's lane, a background job's own process — is
// listed; one ccd cannot name is listed as not Known. A live CLI PROCESS with no
// matching sessions file is listed as Unaccounted (liveCLIs), never skipped.
//
// ⚠ WHAT IT DOES NOT SEE: a process that is not a Claude Code CLI. Any process
// the CLI's tools leave behind (a detached loop a Bash call started) runs as the
// same user with the agent's muster token, and can call muster's MCP door
// directly; ccd already treats such processes as out of its reach (the hook
// listener's note in server.go). This answer is about Claude Code CLIs only.
//
// The wire is muster's agents.CLIActivity (TestTheCLIsAnswerIsMusters).

const cliActivityVersion = 1

type cliEntry struct {
	Lane        string `json:"lane"`
	Primary     bool   `json:"primary"`
	Known       bool   `json:"known"`
	PID         int    `json:"pid"`
	SessionID   string `json:"session_id"`
	Status      string `json:"status"`
	Unaccounted bool   `json:"unaccounted"`
}

type cliActivity struct {
	Version int        `json:"version"`
	CLIs    []cliEntry `json:"clis"`
}

// knownCLIs is the session id of the primary's CLI and each lane's, from their
// SessionStart hooks: session id -> (lane key, primary).
func (s *server) knownCLIs() map[string]cliEntry {
	out := map[string]cliEntry{}
	s.mu.Lock()
	if s.sessionID != "" {
		out[s.sessionID] = cliEntry{Primary: true, Known: true}
	}
	s.mu.Unlock()
	if s.lanes == nil {
		return out
	}
	s.lanes.mu.Lock()
	list := make([]*lane, 0, len(s.lanes.set))
	for _, ln := range s.lanes.set {
		list = append(list, ln)
	}
	s.lanes.mu.Unlock()
	for _, ln := range list {
		ln.srv.mu.Lock()
		id := ln.srv.sessionID
		ln.srv.mu.Unlock()
		if id != "" {
			out[id] = cliEntry{Lane: ln.key, Known: true}
		}
	}
	return out
}

// cliStatusUnaccounted is the status of a live CLI process with no matching
// sessions file: it cannot say whether it is working, so it counts as working.
const cliStatusUnaccounted = "unaccounted"

// isCLIProcess reports whether a process is a Claude Code CLI: its argv[0]
// (base name) or its comm is the program ccd starts its CLIs as (bin, base
// name; "claude" by default). That is how every CLI in the pod is launched —
// the primary, each lane (`env CCD_LANE=… claude`, which execs it), and a
// `claude` a tool call runs — whether the binary is native or a node script
// that names itself.
func isCLIProcess(argv0, comm, bin string) bool {
	name := filepath.Base(bin)
	return name != "" && name != "." && (filepath.Base(argv0) == name || comm == name)
}

// liveCLIs is every live CLI process in the pod (root is /proc). One with a
// live sessions file under configDir — the pid running, not a zombie, with the
// start time the file records — is listed with the status the CLI wrote there
// and the lane known names it by. One with NO such file (missing, unreadable,
// naming another pid or a reused pid's start time) is listed too, Unaccounted
// and with status cliStatusUnaccounted: 🔴 it is never left out, because left
// out it would read as idle and muster's check would fail OPEN.
func liveCLIs(configDir, root string, known map[string]cliEntry, bin string) []cliEntry {
	type proc struct {
		argv0 string
		st    procstat.Stat
	}
	procs := map[int]proc{}
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 {
			continue
		}
		stat, err := os.ReadFile(filepath.Join(root, e.Name(), "stat"))
		if err != nil {
			continue
		}
		st, ok := procstat.Parse(stat)
		if !ok || st.State == "Z" {
			continue
		}
		argv0 := ""
		if cmd, err := os.ReadFile(filepath.Join(root, e.Name(), "cmdline")); err == nil {
			argv0, _, _ = strings.Cut(string(cmd), "\x00")
		}
		procs[pid] = proc{argv0: argv0, st: st}
	}
	out := []cliEntry{}
	registered := map[int]bool{}
	files, _ := filepath.Glob(filepath.Join(configDir, "sessions", "*.json"))
	for _, f := range files {
		pid, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(f), ".json"))
		if err != nil || pid <= 1 {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var cs cliSession
		if json.Unmarshal(b, &cs) != nil || cs.PID != pid {
			continue
		}
		p, ok := procs[pid]
		if !ok || (cs.ProcStart != "" && cs.ProcStart != p.st.Start) {
			continue // dead, a zombie, or the pid was reused
		}
		registered[pid] = true
		c := known[cs.SessionID]
		c.PID, c.SessionID, c.Status = pid, cs.SessionID, cs.Status
		out = append(out, c)
	}
	for pid, p := range procs {
		if !registered[pid] && isCLIProcess(p.argv0, p.st.Comm, bin) {
			out = append(out, cliEntry{PID: pid, Status: cliStatusUnaccounted, Unaccounted: true})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SessionID != out[j].SessionID {
			return out[i].SessionID < out[j].SessionID
		}
		return out[i].PID < out[j].PID
	})
	return out
}

func (s *server) handleCLIs(w http.ResponseWriter, r *http.Request) {
	if !bearerOK(r, s.cfg.Bearer) {
		writeFailure(w, &failure{Status: http.StatusUnauthorized, Type: failUnauthorized, Message: "missing or wrong bearer"})
		return
	}
	clis := liveCLIs(s.cfg.ConfigDir, procRoot, s.knownCLIs(), s.cliBin())
	// 🔴 AND EVERY OPENCODE PROCESS (opencode.go): each lane's server with its
	// busy state, and any other opencode process as Unaccounted. Left out, a
	// busy opencode lane would read as idle and owner_asked would fail OPEN.
	clis = append(clis, s.opencodeCLIs(r.Context(), procRoot)...)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(cliActivity{Version: cliActivityVersion, CLIs: clis})
}

// cliStatusBusy is an opencode lane's status while it works: anything but
// agents.CLIStatusIdle counts as working.
const cliStatusBusy = "busy"

// opencodeBin is the program name opencode servers run as.
func (s *server) opencodeBin() string {
	if s.lanes != nil && s.lanes.ocCfg != nil && s.lanes.ocCfg.bin != "" {
		return s.lanes.ocCfg.bin
	}
	return "opencode"
}

// opencodeCLIs is the opencode part of GET /v1/clis (root is /proc):
//
//   - every opencode lane, by its session key (Lane, Known), with status
//     busy while ccd drives a turn in it OR its server says ANY session is
//     running (opencode's own account, GET /api/session/active), idle only
//     when both say idle — and Unaccounted when its server cannot be asked.
//     🔴 ANY SESSION, not only the lane's own (ocSessionID): the lane's
//     Terminal TUI can open another session on the same server, and a run
//     there is this lane working;
//   - every live opencode PROCESS that is not exactly a lane's server or a
//     lane's Terminal TUI (opencode_tui.go: the pane's own process, measured
//     to start none of its own) — one a tool call started, a lane's server
//     ccd no longer holds — Unaccounted. Exactly: an opencode a server's
//     tool started is NOT the lane's, whatever its parent.
//
// 🔴 BOTH HALVES FAIL CLOSED: what cannot be shown idle counts as working.
func (s *server) opencodeCLIs(ctx context.Context, root string) []cliEntry {
	out := []cliEntry{}
	own := map[int]bool{}
	if s.lanes != nil {
		s.lanes.mu.Lock()
		list := make([]*ocLane, 0, len(s.lanes.oc))
		for _, ln := range s.lanes.oc {
			list = append(list, ln)
		}
		s.lanes.mu.Unlock()
		for _, ln := range list {
			e := cliEntry{Lane: ln.key, Known: true, SessionID: ocSessionID(ln.key), Status: agents.CLIStatusIdle}
			if ln.proc != nil {
				e.PID = ln.proc.PID()
				own[e.PID] = true
			}
			// The lane's Terminal is the lane's own process, not a stray one.
			if pid := ln.tuiPID(); pid > 0 {
				own[pid] = true
			}
			if ln.busy() {
				e.Status = cliStatusBusy
			}
			if ln.client == nil {
				e.Status, e.Unaccounted = cliStatusUnaccounted, true
			} else if e.Status == agents.CLIStatusIdle {
				qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				running, err := ln.client.Running(qctx)
				cancel()
				switch {
				case err != nil:
					e.Status, e.Unaccounted = cliStatusUnaccounted, true
				case len(running) > 0:
					e.Status = cliStatusBusy
				}
			}
			out = append(out, e)
		}
	}
	bin := s.opencodeBin()
	ents, _ := os.ReadDir(root)
	for _, d := range ents {
		pid, err := strconv.Atoi(d.Name())
		if err != nil || pid <= 1 || own[pid] {
			continue
		}
		stat, err := os.ReadFile(filepath.Join(root, d.Name(), "stat"))
		if err != nil {
			continue
		}
		st, ok := procstat.Parse(stat)
		if !ok || st.State == "Z" {
			continue
		}
		argv0 := ""
		if cmd, err := os.ReadFile(filepath.Join(root, d.Name(), "cmdline")); err == nil {
			argv0, _, _ = strings.Cut(string(cmd), "\x00")
		}
		if isCLIProcess(argv0, st.Comm, bin) {
			out = append(out, cliEntry{PID: pid, Status: cliStatusUnaccounted, Unaccounted: true})
		}
	}
	return out
}

// cliBin is the program ccd starts its CLIs as: the primary's supervisor's,
// else ccd's default.
func (s *server) cliBin() string {
	if s.sup != nil && s.sup.bin != "" {
		return s.sup.bin
	}
	return "claude"
}
