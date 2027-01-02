package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/opencodehost"
)

// `ccd opencode-check`'s TERMINAL HALF: an opencode lane's TUI (opencode_tui.go)
// on the REAL binary, in a private tmux server, against the same fake muster.
// It runs where the check runs — the image smoke (cc-smoke step 13), whose
// image carries the pinned opencode and tmux — so every claim below is
// measured on the pinned binary in CI, not on a fake:
//
//   - the Terminal route starts the TUI in tmux `oc-<lane>`, once (a second
//     call finds it running), and it shows the session's turns: an earlier
//     turn's text, then a turn ccd posts through the API, live;
//   - GET /v1/clis lists no unaccounted opencode process while it runs (the
//     TUI is the lane's own);
//   - a turn typed in the TUI is listed on the turns route, done, with its
//     answer;
//   - 🔴 TWO WRITERS: a ccd turn with a turn typed in the TUI while it runs
//     answers with its own reply only, and the typed turn is listed with ITS
//     answer;
//   - a ccd turn sent while a TUI-typed turn runs waits for it, unposted,
//     and answers with its own reply;
//   - Esc in the TUI during a ccd turn ends that turn as interrupted, at once,
//     and the next ccd turn runs;
//   - 🔴 the lane counts BUSY while ANOTHER session on its server runs (the
//     TUI can open one);
//   - the reaper stops a TUI nobody watches, and the next open starts it again;
//   - stopping the lane kills its TUI.

// ocCheckTUISocket is set by newOCCheckEnv: the check's own tmux server (-L).
func (e *ocCheckEnv) tmux(args ...string) (string, error) {
	out, err := exec.Command("tmux", append([]string{"-L", e.tuiSocket, "-f", "/dev/null"}, args...)...).CombinedOutput()
	return string(out), err
}

// tuiSession is the TUI's tmux session as an exact target; tuiPane its active
// pane ("=<session>:" — a bare "=<session>" names no pane).
func (e *ocCheckEnv) tuiSession() string { return "=" + ocTUITarget(laneID(e.key)) }
func (e *ocCheckEnv) tuiTarget() string  { return e.tuiSession() + ":" }

// screen is what the TUI shows now.
func (e *ocCheckEnv) screen() string {
	out, _ := e.tmux("capture-pane", "-p", "-t", e.tuiTarget())
	return out
}

// waitScreen waits until the TUI shows want.
func (e *ocCheckEnv) waitScreen(want string, d time.Duration) error {
	deadline := time.Now().Add(d)
	for {
		if strings.Contains(e.screen(), want) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the TUI never showed %q within %s; it shows:\n%s", want, d, e.screen())
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// typeLine types text into the TUI and submits it.
func (e *ocCheckEnv) typeLine(text string) error {
	if out, err := e.tmux("send-keys", "-t", e.tuiTarget(), "-l", text); err != nil {
		return fmt.Errorf("send-keys: %v: %s", err, out)
	}
	time.Sleep(300 * time.Millisecond)
	if out, err := e.tmux("send-keys", "-t", e.tuiTarget(), "Enter"); err != nil {
		return fmt.Errorf("send-keys Enter: %v: %s", err, out)
	}
	return nil
}

// terminal is POST agents.OpencodeTerminalPath for the check's session.
func (e *ocCheckEnv) terminal(ctx context.Context) (int, agents.OpencodeTerminal, string) {
	req := httptest.NewRequest(http.MethodPost, agents.OpencodeTerminalPath, nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer check-bearer")
	req.Header.Set(headerOCSession, e.key)
	req.Header.Set(headerOCModel, e.model)
	rec := httptest.NewRecorder()
	e.srv.handleOpencodeTerminal(rec, req)
	var out agents.OpencodeTerminal
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Body.String()
}

// terminalTurns is GET agents.OpencodeTerminalTurnsPath for the check's session.
func (e *ocCheckEnv) terminalTurns(ctx context.Context) (agents.OpencodeTerminalTurns, error) {
	req := httptest.NewRequest(http.MethodGet, agents.OpencodeTerminalTurnsPath, nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer check-bearer")
	req.Header.Set(headerOCSession, e.key)
	rec := httptest.NewRecorder()
	e.srv.handleOpencodeTurns(rec, req)
	var out agents.OpencodeTerminalTurns
	if rec.Code != http.StatusOK {
		return out, fmt.Errorf("the turns route: HTTP %d %s", rec.Code, rec.Body.String())
	}
	return out, json.Unmarshal(rec.Body.Bytes(), &out)
}

// waitTerminalTurn waits until the turns route lists a DONE turn whose text is
// text, and answers it.
func (e *ocCheckEnv) waitTerminalTurn(ctx context.Context, text string, d time.Duration) (agents.OpencodeTerminalTurn, error) {
	deadline := time.Now().Add(d)
	var last agents.OpencodeTerminalTurns
	for {
		got, err := e.terminalTurns(ctx)
		if err != nil {
			return agents.OpencodeTerminalTurn{}, err
		}
		last = got
		for _, t := range got.Turns {
			if t.Text == text && t.Done {
				return t, nil
			}
		}
		if time.Now().After(deadline) {
			b, _ := json.Marshal(last)
			return agents.OpencodeTerminalTurn{}, fmt.Errorf("no done terminal turn %q within %s; the route lists %s", text, d, b)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// laneStatus is the lane's /v1/clis entry status, and whether any opencode
// entry is unaccounted.
func (e *ocCheckEnv) laneStatus(ctx context.Context) (status string, unaccounted []int) {
	for _, c := range e.srv.opencodeCLIs(ctx, procRoot) {
		if c.Lane == e.key {
			status = c.Status
		}
		if c.Unaccounted {
			unaccounted = append(unaccounted, c.PID)
		}
	}
	return status, unaccounted
}

// partsText is a terminal turn's answer text.
func partsText(t agents.OpencodeTerminalTurn) string {
	var b strings.Builder
	for _, p := range t.Parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

// runOpencodeTUICheck is the Terminal half of the check, on e's lane.
func runOpencodeTUICheck(ctx context.Context, e *ocCheckEnv, logf func(string, ...any)) error {
	if _, err := exec.LookPath("tmux"); err != nil {
		return errors.New("tmux is not on PATH: the opencode Terminal runs in it")
	}
	ln := e.lane()
	if ln == nil {
		return errors.New("the check's lane is not running")
	}

	// 5. The Terminal starts once, and shows the session.
	code, term, body := e.terminal(ctx)
	if code != http.StatusOK || term.Tmux != ocTUITarget(laneID(e.key)) || !term.Started {
		return fmt.Errorf("the Terminal route: HTTP %d %s", code, trimOut(body))
	}
	if code, term, body = e.terminal(ctx); code != http.StatusOK || term.Started {
		return fmt.Errorf("a second Terminal call: HTTP %d %s (want the running TUI, not a new one)", code, trimOut(body))
	}
	tuiPID := ln.tuiPID()
	if tuiPID <= 0 {
		return errors.New("the lane records no TUI pid")
	}
	if err := e.waitScreen("Reply with exactly one word", 30*time.Second); err != nil {
		return fmt.Errorf("the TUI does not show the session's earlier turn: %w", err)
	}
	if code, out := e.turn(ctx, "ECHO sent-through-the-api"); code != http.StatusOK || !strings.Contains(out, "fake-reply-to[ECHO sent-through-the-api]") {
		return fmt.Errorf("a ccd turn with the TUI open: HTTP %d %s", code, trimOut(out))
	}
	if err := e.waitScreen("ECHO sent-through-the-api", 15*time.Second); err != nil {
		return fmt.Errorf("a turn ccd posted is not on the TUI: %w", err)
	}
	logf("ok: the Terminal starts the TUI once in tmux %s, and it shows the session's turns live", term.Tmux)

	// 6. The TUI is the lane's own process.
	// The TUI's own pid, not "none at all": a developer's host runs opencode
	// processes of its own, which are rightly unaccounted.
	if st, un := e.laneStatus(ctx); st != agents.CLIStatusIdle || slices.Contains(un, tuiPID) {
		return fmt.Errorf("with the TUI (pid %d) open: the lane reads %q, unaccounted opencode processes %v", tuiPID, st, un)
	}
	logf("ok: /v1/clis lists the TUI (pid %d) as the lane's own, the lane idle", tuiPID)

	// 7. A turn typed in the TUI is handed to muster.
	if err := e.typeLine("ECHO typed-in-the-terminal"); err != nil {
		return err
	}
	t, err := e.waitTerminalTurn(ctx, "ECHO typed-in-the-terminal", 30*time.Second)
	if err != nil {
		return err
	}
	if !strings.Contains(partsText(t), "fake-reply-to[ECHO typed-in-the-terminal]") {
		return fmt.Errorf("the typed turn's answer is %q", partsText(t))
	}
	if got, _ := e.terminalTurns(ctx); func() bool {
		for _, x := range got.Turns {
			if strings.Contains(x.Text, "sent-through-the-api") || strings.Contains(x.Text, "Reply with exactly") {
				return true
			}
		}
		return false
	}() {
		return errors.New("the turns route lists a turn ccd sent as typed in the Terminal")
	}
	logf("ok: a turn typed in the TUI is listed on the turns route with its answer; ccd's own are not")

	// 8. Two writers: ccd's reply stops at the message it did not send.
	done := make(chan string, 1)
	go func() {
		c, o := e.turn(ctx, "SLOW ECHO ccd-with-a-second-writer")
		done <- fmt.Sprintf("%d %s", c, o)
	}()
	if err := e.waitRunning(ctx, true, 20*time.Second); err != nil {
		return err
	}
	if err := e.typeLine("ECHO typed-during-a-ccd-turn"); err != nil {
		return err
	}
	// The typed message is queued in the run before the model call is let go.
	time.Sleep(1500 * time.Millisecond)
	// A release before the model call reaches the fake closes a gate it never
	// waits on: wait for the call first (as step 10 does).
	if _, err := e.fake.waitSlowCall("ccd-with-a-second-writer", 10*time.Second); err != nil {
		e.fake.release()
		return err
	}
	e.fake.release()
	var ccdReply string
	select {
	case ccdReply = <-done:
	case <-time.After(60 * time.Second):
		return errors.New("the ccd turn with a second writer never ended")
	}
	if !strings.HasPrefix(ccdReply, "200 ") || !strings.Contains(ccdReply, "fake-reply-to[SLOW ECHO ccd-with-a-second-writer]") {
		return fmt.Errorf("the ccd turn with a second writer: %s", trimOut(ccdReply))
	}
	if strings.Contains(ccdReply, "typed-during-a-ccd-turn") {
		return fmt.Errorf("🔴 the ccd turn's reply carries the answer to the turn typed in the Terminal: %s", trimOut(ccdReply))
	}
	t, err = e.waitTerminalTurn(ctx, "ECHO typed-during-a-ccd-turn", 30*time.Second)
	if err != nil {
		return err
	}
	if !strings.Contains(partsText(t), "fake-reply-to[ECHO typed-during-a-ccd-turn]") {
		return fmt.Errorf("the turn typed during a ccd turn is listed with answer %q", partsText(t))
	}
	logf("ok: two writers — ccd's reply is its own turn's only, the typed turn is listed with its own answer")

	// 9. A ccd turn sent while a typed turn runs waits for it, unposted, then
	// answers with its own reply.
	if err := e.waitRunning(ctx, false, 20*time.Second); err != nil {
		return err
	}
	if err := e.typeLine("SLOW ECHO typed-and-slow"); err != nil {
		return err
	}
	if err := e.waitRunning(ctx, true, 20*time.Second); err != nil {
		return err
	}
	go func() {
		c, o := e.turn(ctx, "ECHO sent-while-the-terminal-runs")
		done <- fmt.Sprintf("%d %s", c, o)
	}()
	time.Sleep(2 * time.Second)
	select {
	case r := <-done:
		return fmt.Errorf("a ccd turn sent while a typed turn ran answered before that turn ended: %s", trimOut(r))
	default:
	}
	if strings.Contains(e.screen(), "sent-while-the-terminal-runs") {
		return fmt.Errorf("🔴 the ccd turn was posted into the Terminal's run:\n%s", e.screen())
	}
	if _, err := e.fake.waitSlowCall("typed-and-slow", 10*time.Second); err != nil {
		e.fake.release()
		return err
	}
	e.fake.release()
	select {
	case ccdReply = <-done:
	case <-time.After(60 * time.Second):
		return errors.New("the ccd turn that waited for a typed turn never ended")
	}
	if !strings.HasPrefix(ccdReply, "200 ") || !strings.Contains(ccdReply, "fake-reply-to[ECHO sent-while-the-terminal-runs]") ||
		strings.Contains(ccdReply, "typed-and-slow") {
		return fmt.Errorf("the ccd turn that waited for a typed turn: %s (want its own reply only)", trimOut(ccdReply))
	}
	t, err = e.waitTerminalTurn(ctx, "SLOW ECHO typed-and-slow", 30*time.Second)
	if err != nil {
		return err
	}
	if !strings.Contains(partsText(t), "fake-reply-to[SLOW ECHO typed-and-slow]") || strings.Contains(partsText(t), "sent-while") {
		return fmt.Errorf("the slow typed turn is listed with answer %q", partsText(t))
	}
	// tui-since is in opencode's own unit: the typed message's created time
	// (ms, the server's) lies between the lane's first TUI and now.
	since, _ := ocTUISince(filepath.Join(e.srv.lanes.ocCfg.dataDir, ln.id))
	msgs, err := ln.client.Messages(ctx, ocSessionID(e.key), opencodeMessageWindow)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		if m.ID == t.ID && (m.Time.Created < since || m.Time.Created > float64(time.Now().UnixMilli())) {
			return fmt.Errorf("a typed message created at %v is outside [tui-since %v, now]: the units differ", m.Time.Created, since)
		}
	}
	logf("ok: a ccd turn sent while a typed turn runs waits for it, unposted, and answers with its own reply")

	// 10. Esc in the TUI interrupts a ccd turn cleanly.
	if err := e.waitRunning(ctx, false, 20*time.Second); err != nil {
		return err
	}
	go func() {
		c, o := e.turn(ctx, "SLOW ECHO to-be-interrupted")
		done <- fmt.Sprintf("%d %s", c, o)
	}()
	if err := e.waitRunning(ctx, true, 20*time.Second); err != nil {
		return err
	}
	if err := e.waitScreen("esc interrupt", 10*time.Second); err != nil {
		return fmt.Errorf("the TUI offers no interrupt while the ccd turn runs: %w", err)
	}
	// 🔴 The guard on ensureTUI's seed (seedOCTUIGettingStartedDismissed):
	// every TUI start marks opencode's "Getting started" panel dismissed, so it
	// never appears and never changes the screen mid-step.
	if s := e.screen(); strings.Contains(s, ocTUIGettingStartedText) {
		e.fake.release()
		<-done
		return fmt.Errorf("🔴 opencode's \"Getting started\" sidebar panel is on the TUI before the interrupt step, though ensureTUI marked it dismissed (%s): the seed no longer reaches it:\n%s", ocTUIGettingStartedFile, s)
	}
	// The Escs go only once the turn's model call has reached the fake and is
	// held on the SLOW gate. Neither wait above shows that: "running" is
	// opencode's execution existing, and the bar is the TUI seeing it start —
	// both hold before opencode has promoted the prompt and called the model.
	// A run failed with the TUI taking both Escs (the bar disarmed at once)
	// and the turn then completing on the gate's release. An interrupt landing
	// in that pre-call window is one explanation, NOT a proven one; this wait
	// removes the window, and the failure below reports when the call arrived
	// and how it ended, which tells the window apart from an abort that missed
	// a call already in flight.
	if _, err := e.fake.waitSlowCall("to-be-interrupted", 10*time.Second); err != nil {
		e.fake.release()
		return fmt.Errorf("the ccd turn to interrupt: %w", err)
	}
	// opencode asks for Esc twice: the first arms ("esc again to interrupt"),
	// the second interrupts. 🔴 THE SECOND ESC IS SENT ONLY ONCE THE SCREEN SHOWS
	// THE FIRST WAS TAKEN, never after a fixed sleep: two ESC bytes the TUI reads
	// in one go parse as ONE key (meta+Esc), which only arms — so a TUI busy for
	// longer than the sleep left the turn running, and the fake's SLOW gate
	// (released below) ended it as completed, not interrupted.
	start := time.Now()
	bar := e.watchInterruptBar(start)
	if out, err := e.tmux("send-keys", "-t", e.tuiTarget(), "Escape"); err != nil {
		bar.stop()
		return fmt.Errorf("send-keys Escape: %v: %s", err, out)
	}
	if err := e.waitScreen("again to interrupt", 10*time.Second); err != nil {
		e.fake.release()
		<-done
		return fmt.Errorf("the TUI did not arm its interrupt on the first Esc: %w; its bar: %s\n%s", err, bar.stop(), e.opencodeLogTails(ln.id))
	}
	bar.mark("second Esc")
	if out, err := e.tmux("send-keys", "-t", e.tuiTarget(), "Escape"); err != nil {
		bar.stop()
		return fmt.Errorf("send-keys Escape: %v: %s", err, out)
	}
	select {
	case ccdReply = <-done:
		bar.stop()
	case <-time.After(20 * time.Second):
		screen, timeline := e.screen(), bar.stop()
		// Read before the release, so it says whether opencode ever let go of
		// the held call (cancelled) or left it waiting.
		calls := e.fake.slowCallReport("to-be-interrupted", start)
		e.fake.release()
		return fmt.Errorf("🔴 a ccd turn interrupted in the TUI did not end within 20s (it ended: %s)\nthe TUI's interrupt bar: %s\nits model call, from the first Esc: %s\n%s\nthe TUI showed:\n%s",
			trimOut(<-done), timeline, calls, e.opencodeLogTails(ln.id), screen)
	}
	if strings.HasPrefix(ccdReply, "200 ") || !strings.Contains(ccdReply, "interrupted outside muster") {
		return fmt.Errorf("a ccd turn interrupted in the TUI answered %s", trimOut(ccdReply))
	}
	e.fake.release()
	if code, out := e.turn(ctx, "ECHO after-the-interrupt"); code != http.StatusOK || !strings.Contains(out, "fake-reply-to[ECHO after-the-interrupt]") {
		return fmt.Errorf("the turn after an interrupt: HTTP %d %s", code, trimOut(out))
	}
	logf("ok: Esc in the TUI ends a ccd turn as interrupted in %s, and the next turn runs (its model call, from the first Esc: %s)",
		time.Since(start).Round(time.Millisecond), e.fake.slowCallReport("to-be-interrupted", start))

	// 11. Busy while ANOTHER session on the lane's server runs.
	other := opencodehost.NewSessionID(time.Now())
	if _, err := ln.client.CreateSession(ctx, other, e.srv.lanes.workspace, &opencodehost.ModelRef{ProviderID: opencodeProvider, ID: ocCatalogID(e.model)}); err != nil {
		return fmt.Errorf("a second session: %v", err)
	}
	if _, err := ln.client.Prompt(ctx, other, opencodehost.NewMessageID(time.Now()), "SLOW ECHO in-another-session"); err != nil {
		return fmt.Errorf("a second session's prompt: %v", err)
	}
	var st string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if st, _ = e.laneStatus(ctx); st == cliStatusBusy {
			break
		}
	}
	e.fake.release()
	if st != cliStatusBusy {
		return fmt.Errorf("🔴 with another session on its server running, the lane reads %q", st)
	}
	logf("ok: the lane reads busy while another session on its server runs")

	// 12. The reaper stops a TUI nobody watches; the next open starts one.
	e.srv.lanes.ocTUIGrace = 500 * time.Millisecond
	e.srv.lanes.reapOCTUIs(ctx)
	time.Sleep(700 * time.Millisecond)
	e.srv.lanes.reapOCTUIs(ctx)
	if _, err := e.tmux("has-session", "-t", e.tuiSession()); err == nil {
		return errors.New("the reaper left an unwatched TUI running past its grace")
	}
	if ln.tuiPID() != 0 {
		return errors.New("the reaper stopped the TUI but the lane still records it")
	}
	if code, term, body = e.terminal(ctx); code != http.StatusOK || !term.Started {
		return fmt.Errorf("the Terminal after a reap: HTTP %d %s (want a new TUI)", code, trimOut(body))
	}
	logf("ok: an unwatched TUI is reaped after its grace, and the next open starts a new one")

	// 13. Stopping the lane kills its TUI.
	e.srv.lanes.stopAllOC()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if _, err := e.tmux("has-session", "-t", e.tuiSession()); err != nil {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("🔴 the lane stopped and its TUI is still running")
		}
	}
	logf("ok: stopping the lane kills its TUI")
	return nil
}

// interruptBar samples the TUI's interrupt bar while step 10 presses Esc,
// and records each change of state with its offset from the first Esc. A
// failed interrupt then says which of three things happened after the
// second Esc: the bar stayed armed until opencode's 5s reset (the key never
// reached the prompt), it armed AGAIN (the prompt's press count had been
// reset, so the second press counted as a first), or it went straight back
// to unarmed with the turn still running (the TUI asked opencode to
// interrupt and the turn went on).
type interruptBar struct {
	e     *ocCheckEnv
	start time.Time
	mu    sync.Mutex
	log   []string
	quit  chan struct{}
	done  chan struct{}
}

func (e *ocCheckEnv) watchInterruptBar(start time.Time) *interruptBar {
	b := &interruptBar{e: e, start: start, quit: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(b.done)
		last := ""
		for {
			st := interruptBarState(e.screen())
			if st != last {
				b.mark(st)
				last = st
			}
			select {
			case <-b.quit:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()
	return b
}

// interruptBarState is what the bar shows: armed, unarmed, or neither (the
// turn is not running in the TUI's eyes).
func interruptBarState(screen string) string {
	switch {
	case strings.Contains(screen, "again to interrupt"):
		return "armed"
	case strings.Contains(screen, "esc interrupt"):
		return "unarmed"
	}
	return "no interrupt offered"
}

func (b *interruptBar) mark(what string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.log = append(b.log, fmt.Sprintf("+%s %s", time.Since(b.start).Round(time.Millisecond), what))
}

// stop ends the sampling and answers the timeline. Idempotent.
func (b *interruptBar) stop() string {
	select {
	case <-b.quit:
	default:
		close(b.quit)
	}
	<-b.done
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.log, ", ")
}

// opencodeLogTails is the end of the lane's opencode logs, the server's and
// the TUI's (each runs with its own data dir under the lane's).
func (e *ocCheckEnv) opencodeLogTails(laneDir string) string {
	var sb strings.Builder
	for _, l := range []struct{ name, path string }{
		{"opencode server log", filepath.Join(e.srv.lanes.ocCfg.dataDir, laneDir, "data", "opencode", "log", "opencode.log")},
		{"opencode TUI log", filepath.Join(e.srv.lanes.ocCfg.dataDir, laneDir, "tui", "data", "opencode", "log", "opencode.log")},
	} {
		b, err := os.ReadFile(l.path)
		if err != nil {
			fmt.Fprintf(&sb, "%s: %v\n", l.name, err)
			continue
		}
		lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		if len(lines) > 25 {
			lines = lines[len(lines)-25:]
		}
		fmt.Fprintf(&sb, "%s (last %d lines):\n%s\n", l.name, len(lines), strings.Join(lines, "\n"))
	}
	return sb.String()
}

// lane is the check's running opencode lane.
func (e *ocCheckEnv) lane() *ocLane {
	e.srv.lanes.mu.Lock()
	defer e.srv.lanes.mu.Unlock()
	return e.srv.lanes.oc[laneID(e.key)]
}

// waitRunning waits until the server reports the check's session running (or
// not, want false).
func (e *ocCheckEnv) waitRunning(ctx context.Context, want bool, d time.Duration) error {
	ln := e.lane()
	if ln == nil {
		return errors.New("the check's lane is not running")
	}
	sid := ocSessionID(e.key)
	deadline := time.Now().Add(d)
	for {
		running, err := ln.client.Running(ctx)
		if err == nil && running[sid] == want {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the session never read running=%v within %s (%v, %v)", want, d, running, err)
		}
		time.Sleep(150 * time.Millisecond)
	}
}
