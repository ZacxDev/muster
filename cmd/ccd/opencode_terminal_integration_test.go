//go:build tmuxit

package main

// An opencode lane's Terminal (opencode_tui.go) against REAL tmux: ccd starts
// the TUI in `oc-<lane>` on its server, and muster's own attach command
// (internal/agents.TerminalCommand with agents.OpencodeTerminalLane) reaches
// it from an outer server's pane, as the pod exec does — read-only and
// interactive. The TUI here is a stand-in script (it prints its argv and
// environment, then echoes what is typed): the real binary's behaviour behind
// the same tmux session is `ccd opencode-check`'s (opencode_tui_check.go).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
)

// outerAttach starts an outer tmux server whose pane runs muster's attach
// command for lane, with env, and answers a rig addressing it.
func outerAttach(t *testing.T, env []string, lane agents.TerminalLane, readOnly bool) *attachRig {
	t.Helper()
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal("tmux is REQUIRED by the tmuxit suite and is not on PATH; install it (this suite never skips)")
	}
	outerSock := filepath.Join(t.TempDir(), "outer.sock")
	r := &attachRig{tmux: tmuxBin, outer: []string{"-S", outerSock, "-f", "/dev/null"}}
	tag, err := agents.NewTerminalTag()
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := agents.TerminalCommand(agents.KindClaudeCode, readOnly, tag, lane)
	if err != nil {
		t.Fatal(err)
	}
	pane := append(append([]string{"env", "-u", "TMUX"}, env...), cmd...)
	quoted := make([]string, len(pane))
	for i, a := range pane {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	r.run(t, r.outer, "new-session", "-d", "-s", "outer", "-x", "120", "-y", "30", strings.Join(quoted, " ")+"; sleep 30")
	t.Cleanup(func() {
		k := exec.Command(tmuxBin, "-S", outerSock, "kill-server")
		k.Env = scrubbedEnv()
		_ = k.Run()
	})
	return r
}

// fakeTUIBin writes the stand-in TUI: it prints a marker with its argv, how
// many MUSTER_ variables it can see, then echoes its input.
func fakeTUIBin(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "opencode")
	script := "#!/bin/sh\necho \"FAKE-OC-TUI $*\"\necho \"MUSTER-VARS=$(env | grep -c '^MUSTER_')\"\nexec cat\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestTmuxTerminalAttachReachesAnOpencodeLanesTUI: with a claude lane's
// `cc-<id>` AND an opencode lane's `oc-<id>` on one server, the opencode
// attach shows the TUI's pane (never the CLI's), and an interactive attach
// delivers keys to it — the operator types into the real TUI. The read-only
// attach is the control: its keys never arrive.
func TestTmuxTerminalAttachReachesAnOpencodeLanesTUI(t *testing.T) {
	key := "agent:chief:webchat:1795560103695715423"
	lane := agents.OpencodeTerminalLane(key)
	for _, readOnly := range []bool{false, true} {
		dir := t.TempDir()
		sock := filepath.Join(filepath.Dir(innerSocketIn(t, dir)), "ccd-named")
		r := startAttachRigOn(t, sock, string(lane), readOnly,
			[]string{"TMUX_TMPDIR=" + dir, "CCD_TMUX_SOCKET=ccd-named"}, lane, agents.CCLaneTmuxPrefix+agents.CCLaneID(key))
		r.waitOuter(t, r.innerReady)
		if got := r.capture(t, r.outer, "outer"); strings.Contains(got, r.innerReady+"-ALSO") {
			t.Fatalf("the opencode attach shows the claude lane's pane:\n%s", got)
		}
		r.run(t, r.outer, "send-keys", "-t", "outer", "typed-into-the-tui", "Enter")
		var got string
		arrived := false
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline) && !arrived; time.Sleep(50 * time.Millisecond) {
			got = r.capture(t, r.inner, "="+string(lane)+":")
			arrived = strings.Contains(got, "typed-into-the-tui")
		}
		if arrived == readOnly {
			t.Fatalf("readOnly=%v: keys arrived=%v; the TUI's pane shows:\n%s", readOnly, arrived, got)
		}
	}
}

// TestTmuxAnOpencodeTerminalIsWatchedReapedAndStoppedWithItsLane: ccd starts
// the TUI in real tmux with the lane's server and session and none of ccd's
// MUSTER_ variables; muster's attach shows it; the reaper keeps it while the
// attach is there and stops it once nobody has watched it for the grace; the
// next open starts it again; stopping the lane kills it.
func TestTmuxAnOpencodeTerminalIsWatchedReapedAndStoppedWithItsLane(t *testing.T) {
	dir := t.TempDir()
	_ = innerSocketIn(t, dir)
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("TMUX", "")
	t.Setenv("MUSTER_HOOK_TOKEN", "agent-token-the-tui-must-not-see")
	srv, _, _ := ocTestServer(t, 3)
	srv.lanes.ocCfg.bin = fakeTUIBin(t)
	srv.lanes.ocTUIGrace = 400 * time.Millisecond
	srv.lanes.ocTUITerm = func(target string) ocTUITerminal {
		return tmuxTerminal{bin: "tmux", socket: "ccd-named", conf: "/dev/null", target: target}
	}
	t.Cleanup(func() {
		k := exec.Command("tmux", "-L", "ccd-named", "kill-server")
		k.Env = scrubbedEnv("TMUX_TMPDIR=" + dir)
		_ = k.Run()
	})
	inner := tmuxTerminal{bin: "tmux", socket: "ccd-named", conf: "/dev/null", target: ocTUITarget(laneID(ocTestKey))}
	hasSession := func() bool { return inner.run(context.Background(), nil, "has-session", "-t", "="+inner.target) == nil }
	open := func() {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.handleOpencodeTerminal(rec, ocTerminalReq(srv, ocTestKey, ocTestModel))
		if rec.Code != http.StatusOK {
			t.Fatalf("the Terminal route: %d %s", rec.Code, rec.Body)
		}
	}
	open()
	srv.lanes.mu.Lock()
	ln := srv.lanes.oc[laneID(ocTestKey)]
	srv.lanes.mu.Unlock()
	screen, err := inner.output(context.Background(), "capture-pane", "-p", "-t", "="+inner.target+":")
	if err != nil {
		t.Fatal(err)
	}
	if want := "FAKE-OC-TUI --server " + ln.base + " --session " + ocSessionID(ocTestKey) + " " + srv.lanes.workspace; !strings.Contains(screen, want) {
		t.Fatalf("the TUI's pane does not run %q:\n%s", want, screen)
	}
	if !strings.Contains(screen, "MUSTER-VARS=0") {
		t.Fatalf("the TUI can see ccd's MUSTER_ variables:\n%s", screen)
	}

	// Watched: muster's attach, as the pod exec runs it.
	r := outerAttach(t, []string{"TMUX_TMPDIR=" + dir, "CCD_TMUX_SOCKET=ccd-named"}, agents.OpencodeTerminalLane(ocTestKey), true)
	// The client is smaller than the window and follows its cursor: the TUI's
	// last line is what it shows.
	r.waitOuter(t, "MUSTER-VARS=0")
	for i := 0; i < 4; i++ {
		srv.lanes.reapOCTUIs(context.Background())
		time.Sleep(200 * time.Millisecond)
	}
	if !hasSession() {
		t.Fatal("a watched TUI was reaped")
	}
	// Nobody watching: reaped after the grace.
	r.run(t, r.outer, "kill-server")
	deadline := time.Now().Add(5 * time.Second)
	for hasSession() && time.Now().Before(deadline) {
		srv.lanes.reapOCTUIs(context.Background())
		time.Sleep(100 * time.Millisecond)
	}
	if hasSession() {
		t.Fatal("an unwatched TUI outlived its grace")
	}
	open()
	if !hasSession() {
		t.Fatal("the open after a reap started no TUI")
	}
	srv.lanes.stopAllOC()
	srv.lanes.runs.Wait()
	if hasSession() {
		t.Fatal("the lane stopped and its TUI's tmux session is still there")
	}
}

// TestTmuxAClaudeLaneThatIsNotRunningSaysSo: a claude-code chat whose
// `cc-<lane>` is not there (no turn since a restart, evicted at the cap) shows
// a plain line from muster's attach, not tmux's "can't find session" — on a
// server where the primary `cc` IS running, so the attach did reach ccd's
// tmux. The opencode lane's attach (which muster starts first) and the
// primary's keep tmux's own answer.
func TestTmuxAClaudeLaneThatIsNotRunningSaysSo(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(filepath.Dir(innerSocketIn(t, dir)), "ccd-named")
	lane := agents.TerminalLane(agents.CCLaneID("agent:chief:webchat:1794631028366043016"))
	r := startAttachRigOn(t, sock, defaultTmuxTarget, false, []string{"TMUX_TMPDIR=" + dir, "CCD_TMUX_SOCKET=ccd-named"}, lane, "")
	r.waitOuter(t, "terminal isn't running yet")
	got := r.capture(t, r.outer, "outer")
	if strings.Contains(got, "can't find session") || strings.Contains(got, r.innerReady) {
		t.Fatalf("a missing claude lane's attach shows:\n%s", got)
	}
	// Control: the opencode lane of the same id, also missing, is tmux's answer.
	dir2 := t.TempDir()
	sock2 := filepath.Join(filepath.Dir(innerSocketIn(t, dir2)), "ccd-named")
	oc := startAttachRigOn(t, sock2, defaultTmuxTarget, false, []string{"TMUX_TMPDIR=" + dir2, "CCD_TMUX_SOCKET=ccd-named"},
		agents.TerminalLane(agents.OCLaneTmuxPrefix+string(lane)), "")
	oc.waitOuter(t, "can't find session")
}

// TestTmuxAWebTerminalCannotLeaveItsSession — 🔴 a web terminal's client,
// read-only or read-write, stays on the session it attached: tmux's default
// bindings (C-b ( / ) / L to switch, C-b s and choose-tree, C-b w) move a
// client — a read-only one included — to ANOTHER session of ccd's server, the
// primary's CLI here. And a read-write client's C-b : (a tmux command prompt:
// run-shell, kill-server) is no prompt: the keys reach the pane as text, and
// the server lives. Red at 5fdd2e2d5: C-b ( put the client on `cc`.
func TestTmuxAWebTerminalCannotLeaveItsSession(t *testing.T) {
	lane := agents.OpencodeTerminalLane("agent:chief:webchat:1795560103695715423")
	for _, readOnly := range []bool{true, false} {
		dir := t.TempDir()
		sock := filepath.Join(filepath.Dir(innerSocketIn(t, dir)), "ccd-named")
		r := startAttachRigOn(t, sock, string(lane), readOnly, []string{"TMUX_TMPDIR=" + dir, "CCD_TMUX_SOCKET=ccd-named"}, lane, defaultTmuxTarget)
		r.waitOuter(t, r.innerReady)
		for _, keys := range [][]string{{"C-b", "("}, {"C-b", ")"}, {"C-b", "L"}, {"C-b", "s", "Enter"}, {"C-b", "w", "Enter"}} {
			for _, k := range keys {
				r.run(t, r.outer, "send-keys", "-t", "outer", k)
				time.Sleep(150 * time.Millisecond)
			}
			time.Sleep(300 * time.Millisecond)
			if got := strings.TrimSpace(r.run(t, r.inner, "list-clients", "-F", "#{client_session}")); got != string(lane) {
				t.Fatalf("readOnly=%v: after %v the web client is on %q, want %q", readOnly, keys, got, lane)
			}
		}
		if readOnly {
			continue
		}
		r.run(t, r.outer, "send-keys", "-t", "outer", "C-b", ":")
		time.Sleep(200 * time.Millisecond)
		r.run(t, r.outer, "send-keys", "-t", "outer", "kill-server", "Enter")
		time.Sleep(500 * time.Millisecond)
		if got := r.capture(t, r.inner, "="+string(lane)+":"); !strings.Contains(got, "kill-server") {
			t.Fatalf("C-b : kill-server did not reach the pane as text; it shows:\n%s", got)
		}
		// The server is alive (r.run fails the test if it is not).
		r.run(t, r.inner, "has-session", "-t", "="+defaultTmuxTarget)
		// Another session keeps its own key table: the lock is the web
		// terminal's session's only.
		if got := r.run(t, r.inner, "show-options", "-t", "="+defaultTmuxTarget+":", "key-table"); strings.Contains(got, agents.TerminalKeyTable) {
			t.Fatalf("the primary's session took the web terminal's key table: %q", got)
		}
	}
}
