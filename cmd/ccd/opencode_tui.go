package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/opencodehost"
)

// AN OPENCODE LANE'S TERMINAL: THE REAL opencode TUI, ATTACHED TO THE LANE'S
// SERVER, IN tmux.
//
// muster's Terminal view of an opencode chat attaches tmux session
// `oc-<laneID>` (agents.OpencodeTerminalLane). ccd starts it on demand
// (POST agents.OpencodeTerminalPath) running
//
//	env -i <the allowed environment> OPENCODE_SERVER_PASSWORD=<the lane's> \
//	  opencode --server http://127.0.0.1:<lane port> --session <ses_ccd…> <workspace>
//
// — the TUI as a CLIENT of the lane's own `opencode serve` (measured on the
// pinned 2.3.2: it starts no second server, shows the session's turns live,
// and what is typed into it becomes turns of the same session). The operator
// can type into it, so the session has TWO WRITERS; how each is kept apart:
//
//   - 🔴 A ccd TURN STOPS AT THE FIRST USER MESSAGE IT DID NOT SEND
//     (ocTurnOutcome). opencode has no per-client lock: a prompt that arrives
//     while a run is active is queued INTO that run and inserted at its next
//     step boundary, and one idle follows both (measured: a TUI message typed
//     during a two-step ccd turn landed after the tool step, before the
//     answer). Collecting up to the idle put the TUI's answer in muster's
//     reply.
//   - a ccd turn WAITS, unposted, while the server reports the session
//     running (a turn typed in the TUI), and is sent when it ends — so its
//     answer is its own and its deadline never interrupts the TUI's turn.
//     Only past three quarters of its budget is it refused busy
//     (runOCTurn, waitNotRunning).
//   - every turn typed in the TUI is handed to muster (GET
//     agents.OpencodeTerminalTurnsPath), which stores it in the chat log
//     marked as typed in the Terminal. A turn is the TUI's when its user
//     message's id is not ccd's: ccd MARKS its own (ocOwnMessageID: a fixed
//     marker in the id's random part), so it knows them across restarts with
//     nothing to keep.
//   - Esc in the TUI interrupts the run, ccd's turn included: ccd answers it as
//     interrupted at once (ocTurnOutcome), and its next turn runs normally.
//
// 🔴 THE TUI DIES WITH ITS LANE. Its server's port and password are new on
// every start, so a TUI cannot follow its server across a restart (measured: it
// stays up as a stale screen). It is killed whenever the lane stops (ocLane.stop
// — an eviction, a trim, ccd's shutdown) or its server exits, and the next
// Terminal open starts a new one. It is also REAPED after ocTUIGrace with no
// client attached: ~150–185 MB each (measured), started only on demand.
//
// 🔴 IT IS THE LANE'S OWN PROCESS (clis.go): listed as an unaccounted opencode
// process, it would make muster's owner_asked fail closed for as long as a
// Terminal was open. And the lane counts busy while ANY session on its server
// runs: the TUI can open another session ("+") on the same server.

// ocTUIGrace is how long a lane's TUI is kept with no client attached.
const ocTUIGrace = 5 * time.Minute

// ocTUIStartCheck is how long a new TUI is watched for exiting at once (a
// refused password, a broken binary): its session ends, and the start fails.
const ocTUIStartCheck = 750 * time.Millisecond

// ocTUITerminal is the tmux session an opencode lane's TUI runs in
// (tmuxTerminal with target `oc-<laneID>`).
type ocTUITerminal interface {
	StartDetached(ctx context.Context, dir string, env, argv []string) (paneRef, error)
	PanePID(ctx context.Context, ref paneRef) (int, error)
	Alive(ctx context.Context, ref paneRef) error
	KillPane(ctx context.Context, ref paneRef) error
	KillSession(ctx context.Context) error
	ClientCount(ctx context.Context) (int, error)
}

// ocTUI is a lane's running TUI.
type ocTUI struct {
	term ocTUITerminal
	ref  paneRef
	pid  int
	// unwatched is when the reaper first saw no client attached; zero while
	// one is (and before the reaper's first look).
	unwatched time.Time
}

// ocTUIDirs are the TUI's own data directories, under the lane's: never the
// server's (a second process writing the server's state), and kept across
// starts (its settings).
func ocTUIDir(laneDir string) string { return filepath.Join(laneDir, "tui") }

// ocTUIEnvAllowed reports whether variable name of ccd's environment is handed
// to a lane's TUI: the shell basics only. 🔴 NOT muster's variables (the agent's
// token): the TUI is a client of a server that already has its own provider
// and tools, and a terminal anyone may type into needs none of ccd's secrets.
func ocTUIEnvAllowed(name string) bool {
	switch name {
	case "PATH", "USER", "LOGNAME", "SHELL", "LANG", "TZ":
		return true
	}
	return strings.HasPrefix(name, "LC_")
}

// ocTUIPasswordVar is the variable the TUI reads its server's password from
// (measured on 2.3.2: the TUI with --server authenticates with it, and exits
// "rejected the password" on a wrong one).
const ocTUIPasswordVar = "OPENCODE_SERVER_PASSWORD"

// ocTUIScript is the pane's program: `env -i` (ONLY the environment named in
// its arguments, then the command), with the password passed on from the
// pane's own environment by NAME — so its value is in no argv and not in the
// pane's start command, which tmux keeps and prints on request.
const ocTUIScript = `exec env -i ` + ocTUIPasswordVar + `="$` + ocTUIPasswordVar + `" "$@"`

// ocTUIArgv is the TUI's command (ocTUIScript: the allow-listed environment,
// then opencode as a client of ln's server) and the environment its tmux
// session is started with, which carries the password alone (tmux -e).
//
// ⚠ The password is then in the tmux session's environment (show-environment)
// and the TUI's /proc environ: the same boundary as the server's own
// (/proc/<server>/environ) — ccd's user in ccd's container.
func ocTUIArgv(bin, laneDir, workspace, base, password, sessionID string, environ []string) (env, argv []string) {
	dir := ocTUIDir(laneDir)
	argv = []string{"sh", "-c", ocTUIScript, "ccd-oc-tui"}
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if ocTUIEnvAllowed(name) {
			argv = append(argv, kv)
		}
	}
	argv = append(argv,
		"HOME="+dir,
		// tmux's pane would set TERM, but env -i clears it.
		"TERM=xterm-256color",
		"XDG_DATA_HOME="+filepath.Join(dir, "data"),
		"XDG_STATE_HOME="+filepath.Join(dir, "state"),
		"XDG_CONFIG_HOME="+filepath.Join(dir, "config"),
		"XDG_CACHE_HOME="+filepath.Join(dir, "cache"),
		"OPENCODE_DISABLE_AUTOUPDATE=1",
		"OPENCODE_DISABLE_MODELS_FETCH=1",
		"OPENCODE_DISABLE_PROJECT_CONFIG=1",
		bin, "--server", base, "--session", sessionID, workspace)
	return []string{ocTUIPasswordVar + "=" + password}, argv
}

// ocTUITarget is lane id's TUI tmux session: agents.OpencodeTerminalLane's
// spelling, ONE rule on both sides of the pod boundary.
func ocTUITarget(id string) string { return agents.OCLaneTmuxPrefix + id }

// tuiPID is the lane's TUI's pid, 0 for none.
func (ln *ocLane) tuiPID() int {
	ln.tuiMu.Lock()
	defer ln.tuiMu.Unlock()
	if ln.tui == nil {
		return 0
	}
	return ln.tui.pid
}

// stopTUI kills the lane's TUI, if it has one. final: the lane is ending, and
// no TUI may be started on it again (ensureTUI refuses).
func (ln *ocLane) stopTUI(final bool) {
	ln.tuiMu.Lock()
	defer ln.tuiMu.Unlock()
	if final {
		ln.tuiClosed = true
	}
	if ln.tui == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ln.tui.term.KillPane(ctx, ln.tui.ref); err != nil {
		log.Printf("ccd: opencode session %s: killing its Terminal TUI: %v", ln.id, err)
	}
	ln.tui = nil
}

// ensureOCTerminal makes sure key's opencode lane runs, its session exists, and
// its TUI is up in tmux.
func (l *lanes) ensureOCTerminal(ctx context.Context, key, model string) (agents.OpencodeTerminal, *failure) {
	out := agents.OpencodeTerminal{Version: agents.OpencodeTerminalVersion}
	if l.ocTUITerm == nil {
		return out, paneNotReady("this ccd runs no opencode Terminal (it has no tmux to run one in)")
	}
	ln, f := l.acquireOC(key, model)
	if f != nil {
		return out, f
	}
	defer l.releaseOC(ln)
	if f := l.ensureOCSession(ctx, ln); f != nil {
		return out, f
	}
	started, f := l.ensureTUI(ctx, ln)
	if f != nil {
		return out, f
	}
	l.touchOC(ln)
	out.Tmux, out.Started = ocTUITarget(ln.id), started
	return out, nil
}

// touchOC marks ln used now: an open Terminal keeps its lane at the head of
// the least-recently-used order, as a turn does.
func (l *lanes) touchOC(ln *ocLane) {
	l.mu.Lock()
	ln.lastUsed = l.now()
	l.mu.Unlock()
}

// opencode's "Getting started" sidebar panel (2.3.2: SidebarOnboarding in
// packages/tui/src/feature-plugins/sidebar/footer.tsx) offers "Connect
// provider" while the session has no connected provider — which is ALWAYS
// the case on a lane: muster gives the server its model through muster's
// proxy, so connecting one in the TUI does not apply. It shows unless its
// plugin storage entry says dismissed: a JSON file in the TUI's state dir,
// $XDG_STATE_HOME/opencode/<channel>/tui/<key>.json, the key
// "plugin.<plugin id>.getting-started" and the channel the binary's ("latest"
// on the pinned release). `ccd opencode-check` asserts the panel is absent
// from a TUI started here, so a release that moves the entry fails there.
const (
	ocTUIGettingStartedFile = "state/opencode/latest/tui/plugin.opencode.sidebar.footer.getting-started.json"
	ocTUIGettingStartedText = "Getting started"
)

// seedOCTUIGettingStartedDismissed marks the panel dismissed in the TUI's
// state under laneDir, before a TUI start. A file already there is left as
// it is: it is the TUI's own (written when the panel's ✕ is clicked, or by an
// earlier start).
func seedOCTUIGettingStartedDismissed(laneDir string) error {
	p := filepath.Join(ocTUIDir(laneDir), filepath.FromSlash(ocTUIGettingStartedFile))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	fh, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := fh.WriteString(`{"dismissed":true}` + "\n"); err != nil {
		fh.Close()
		return err
	}
	return fh.Close()
}

// ensureTUI starts ln's TUI unless it is running; started reports a start.
func (l *lanes) ensureTUI(ctx context.Context, ln *ocLane) (started bool, f *failure) {
	ln.tuiMu.Lock()
	defer ln.tuiMu.Unlock()
	if ln.tuiClosed {
		return false, paneNotReady("the session's opencode server stopped; open the Terminal again")
	}
	term := l.ocTUITerm(ocTUITarget(ln.id))
	if ln.tui != nil {
		if err := ln.tui.term.Alive(ctx, ln.tui.ref); err == nil {
			return false, nil
		}
		ln.tui = nil // it exited (the operator quit it): start another
	}
	// A session of that name with no TUI of this lane's in it is stale (a
	// lane before this one, a start that failed half-way): it cannot reach
	// this server.
	_ = term.KillSession(ctx)
	laneDir := filepath.Join(l.ocCfg.dataDir, ln.id)
	for _, d := range []string{"data", "state", "config", "cache"} {
		if err := os.MkdirAll(filepath.Join(ocTUIDir(laneDir), d), 0o700); err != nil {
			return false, &failure{Status: http.StatusInternalServerError, Type: failNotReady, Message: "opencode Terminal: " + err.Error()}
		}
	}
	if err := markOCTUISince(laneDir, l.now()); err != nil {
		return false, &failure{Status: http.StatusInternalServerError, Type: failNotReady, Message: "opencode Terminal: " + err.Error()}
	}
	if err := seedOCTUIGettingStartedDismissed(laneDir); err != nil {
		return false, &failure{Status: http.StatusInternalServerError, Type: failNotReady, Message: "opencode Terminal: " + err.Error()}
	}
	env, argv := ocTUIArgv(l.ocCfg.bin, laneDir, l.workspace, ln.base, ln.password, ocSessionID(ln.key), os.Environ())
	ref, err := term.StartDetached(ctx, l.workspace, env, argv)
	if err != nil {
		return false, &failure{Status: http.StatusBadGateway, Type: failTerminal, Message: "opencode Terminal: " + err.Error()}
	}
	t := &ocTUI{term: term, ref: ref}
	if t.pid, err = term.PanePID(ctx, ref); err != nil {
		_ = term.KillPane(ctx, ref)
		return false, &failure{Status: http.StatusBadGateway, Type: failTerminal, Message: "opencode Terminal: its pane: " + err.Error()}
	}
	// A TUI that exits at once ends its session (no remain-on-exit): say so
	// here, rather than hand muster a session to attach that is gone.
	select {
	case <-time.After(ocTUIStartCheck):
	case <-ctx.Done():
	}
	if err := term.Alive(ctx, ref); err != nil {
		return false, &failure{Status: http.StatusBadGateway, Type: failTerminal,
			Message: "the opencode TUI exited as soon as it started (see the lane's serve.log): " + err.Error()}
	}
	select {
	case <-ln.done:
		_ = term.KillPane(ctx, ref)
		return false, paneNotReady("the session's opencode server stopped while its Terminal started")
	default:
	}
	ln.tui = t
	log.Printf("ccd: opencode session %s (%s): Terminal TUI started (pid %d)", ln.id, ln.key, t.pid)
	return true, nil
}

// ocTUIGraceOr is the lanes' TUI grace, ocTUIGrace by default.
func (l *lanes) ocTUIGraceOr() time.Duration {
	if l.ocTUIGrace > 0 {
		return l.ocTUIGrace
	}
	return ocTUIGrace
}

// reapOCTUIs is one pass of the TUI reaper: a TUI with no client attached for
// the grace is killed; one that exited by itself is forgotten; one being
// watched keeps its lane at the head of the eviction order.
func (l *lanes) reapOCTUIs(ctx context.Context) {
	l.mu.Lock()
	list := make([]*ocLane, 0, len(l.oc))
	for _, ln := range l.oc {
		list = append(list, ln)
	}
	l.mu.Unlock()
	grace := l.ocTUIGraceOr()
	for _, ln := range list {
		ln.tuiMu.Lock()
		t := ln.tui
		if t == nil {
			ln.tuiMu.Unlock()
			continue
		}
		qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		n, err := t.term.ClientCount(qctx)
		alive := t.term.Alive(qctx, t.ref)
		cancel()
		now := l.now()
		reap := false
		switch {
		case alive != nil:
			ln.tui = nil
			log.Printf("ccd: opencode session %s: its Terminal TUI has exited", ln.id)
		case err == nil && n > 0:
			t.unwatched = time.Time{}
		case t.unwatched.IsZero():
			t.unwatched = now
		case now.Sub(t.unwatched) >= grace:
			reap = true
		}
		ln.tuiMu.Unlock()
		if err == nil && n > 0 && alive == nil {
			l.touchOC(ln)
		}
		if reap {
			log.Printf("ccd: opencode session %s: no one has watched its Terminal for %s: stopping its TUI", ln.id, grace)
			ln.stopTUI(false)
		}
	}
}

// runOCTUIReaper runs reapOCTUIs every tick until ctx ends.
func (l *lanes) runOCTUIReaper(ctx context.Context) {
	every := l.ocTUIGraceOr() / 4
	if every > 30*time.Second {
		every = 30 * time.Second
	}
	if every < 50*time.Millisecond {
		every = 50 * time.Millisecond
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			l.reapOCTUIs(ctx)
		}
	}
}

// ensureOCSession creates ln's opencode session the first time.
func (l *lanes) ensureOCSession(ctx context.Context, ln *ocLane) *failure {
	sid := ocSessionID(ln.key)
	if _, err := ln.client.GetSession(ctx, sid); errors.Is(err, opencodehost.ErrSessionNotFound) {
		if _, err := ln.client.CreateSession(ctx, sid, l.workspace, &opencodehost.ModelRef{ProviderID: opencodeProvider, ID: ocCatalogID(ln.model)}); err != nil {
			return &failure{Status: http.StatusBadGateway, Type: failTurn, Message: "opencode could not create the session: " + err.Error()}
		}
	} else if err != nil {
		return &failure{Status: http.StatusServiceUnavailable, Type: failNotReady, Message: "opencode did not answer: " + err.Error()}
	}
	return nil
}

// ocHeaders reads an opencode request's session key, and its model when
// needModel: the two headers a turn carries, checked as handleOpencodeResponses
// checks them.
func ocHeaders(r *http.Request, needModel bool) (key, model string, f *failure) {
	key, model = r.Header.Get(headerOCSession), r.Header.Get(headerOCModel)
	if key == "" || len(key) > 200 {
		return "", "", &failure{Status: http.StatusBadRequest, Type: failBadRequest, Message: "an opencode request names its session (" + headerOCSession + ")"}
	}
	if needModel && !opencodeModelPattern.MatchString(model) {
		return "", "", &failure{Status: http.StatusBadRequest, Type: failInvalidInput,
			Message: fmt.Sprintf("%q is not an OpenRouter model ccd will configure (%s)", model, headerOCModel)}
	}
	return key, model, nil
}

// ocLanesOff is the refusal when ccd runs no opencode lanes; nil when it does.
func (s *server) ocLanesOff() *failure {
	if s.lanes != nil && s.lanes.ocCfg != nil {
		return nil
	}
	why := "this ccd runs no sessions of its own (CCD_MAX_SESSIONS is 0, or it does not supervise)"
	if s.lanes != nil {
		why = s.lanes.ocOff
	}
	return paneNotReady("this ccd runs no opencode sessions: " + why)
}

// handleOpencodeTerminal serves POST agents.OpencodeTerminalPath.
func (s *server) handleOpencodeTerminal(w http.ResponseWriter, r *http.Request) {
	if !bearerOK(r, s.cfg.Bearer) {
		writeFailure(w, &failure{Status: http.StatusUnauthorized, Type: failUnauthorized, Message: "missing or wrong bearer"})
		return
	}
	key, model, f := ocHeaders(r, true)
	if f == nil {
		f = s.ocLanesOff()
	}
	if f == nil && s.checkout != nil && !s.checkout.Ready() {
		f = paneNotReady(s.checkout.NotReady())
	}
	if f != nil {
		writeFailure(w, f)
		return
	}
	out, f := s.lanes.ensureOCTerminal(r.Context(), key, model)
	if f != nil {
		log.Printf("ccd: opencode Terminal: %s", f.Error())
		writeFailure(w, f)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// handleOpencodeTurns serves GET agents.OpencodeTerminalTurnsPath: the turns
// typed in key's TUI, newer than ?after=. A lane that is not running answers
// none (no TUI runs without its lane) and is NOT started for it.
func (s *server) handleOpencodeTurns(w http.ResponseWriter, r *http.Request) {
	if !bearerOK(r, s.cfg.Bearer) {
		writeFailure(w, &failure{Status: http.StatusUnauthorized, Type: failUnauthorized, Message: "missing or wrong bearer"})
		return
	}
	key, _, f := ocHeaders(r, false)
	if f == nil {
		f = s.ocLanesOff()
	}
	if f != nil {
		writeFailure(w, f)
		return
	}
	out := agents.OpencodeTerminalTurns{Version: agents.OpencodeTerminalVersion, Turns: []agents.OpencodeTerminalTurn{}}
	s.lanes.mu.Lock()
	ln := s.lanes.oc[laneID(key)]
	s.lanes.mu.Unlock()
	if ln != nil && ln.client != nil {
		out.Lane = true
		sid := ocSessionID(key)
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		running, err := ln.client.Running(ctx)
		if err != nil {
			writeFailure(w, &failure{Status: http.StatusServiceUnavailable, Type: failNotReady, Message: "opencode did not answer: " + err.Error()})
			return
		}
		out.Running = running[sid]
		if since, ok := ocTUISince(filepath.Join(s.lanes.ocCfg.dataDir, ln.id)); ok {
			msgs, err := ln.client.Messages(ctx, sid, opencodeMessageWindow)
			if err != nil && !errors.Is(err, opencodehost.ErrSessionNotFound) {
				writeFailure(w, &failure{Status: http.StatusServiceUnavailable, Type: failNotReady, Message: "opencode did not answer: " + err.Error()})
				return
			}
			out.Turns = ocTerminalTurns(msgs, since, isOCOwnMessageID,
				r.URL.Query().Get(agents.OpencodeTurnsAfter))
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// ocTerminalTurns is the turns typed in the TUI among msgs (a session's
// messages, oldest first): every USER message that ccd did not send (own),
// created at or after since (Time.Created, unix milliseconds: the lane's
// first TUI — before it nothing but ccd wrote to the session, and ccd's
// messages from before it marked them read as foreign), and listed AFTER the
// user message whose id is after (by its place in msgs, the server's own
// order — never by comparing ids; when after is not among msgs, every turn
// is answered and muster's store keeps one copy); each with the assistant
// messages that follow it up to the next user message or idle record — done
// once one of those follows.
func ocTerminalTurns(msgs []opencodehost.Message, since float64, own func(string) bool, after string) []agents.OpencodeTerminalTurn {
	out := []agents.OpencodeTerminalTurn{}
	var cur *agents.OpencodeTerminalTurn
	end := func() {
		if cur != nil {
			cur.Done = true
			out = append(out, *cur)
			cur = nil
		}
	}
	if after != "" {
		for i, m := range msgs {
			if m.ID == after {
				msgs = msgs[i+1:]
				break
			}
		}
	}
	for _, m := range msgs {
		switch m.Type {
		case "user":
			end()
			if own(m.ID) || m.Time.Created < since {
				continue
			}
			cur = &agents.OpencodeTerminalTurn{ID: m.ID, Text: m.Text, Parts: []agents.OpencodeTerminalPart{}}
		case "assistant":
			if cur == nil {
				continue
			}
			for _, c := range m.Content {
				switch c.Type {
				case "text":
					if strings.TrimSpace(c.Text) != "" {
						cur.Parts = append(cur.Parts, agents.OpencodeTerminalPart{Kind: "text", Text: c.Text})
					}
				case "tool":
					cur.Parts = append(cur.Parts, agents.OpencodeTerminalPart{Kind: "tool_call", ToolID: c.ID, ToolName: c.Name, Input: string(c.State.Input)})
				}
			}
			if e := ocErrorText(m.Error); e != "" {
				cur.Parts = append(cur.Parts, agents.OpencodeTerminalPart{Kind: "text", Text: "(" + e + ")"})
			}
		case "idle":
			end()
		}
	}
	if cur != nil {
		out = append(out, *cur) // still running: not Done
	}
	return out
}

// ocTUISinceFile is the lane data directory's record of when a TUI was first
// started on it (unix milliseconds).
const ocTUISinceFile = "tui-since"

// markOCTUISince records now as the lane's first TUI start, unless one is
// recorded already.
func markOCTUISince(laneDir string, now time.Time) error {
	p := filepath.Join(laneDir, ocTUISinceFile)
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	return os.WriteFile(p, []byte(strconv.FormatInt(now.UnixMilli(), 10)), 0o600)
}

// ocTUISince is the lane's first TUI start, false when none was ever started.
func ocTUISince(laneDir string) (float64, bool) {
	b, err := os.ReadFile(filepath.Join(laneDir, ocTUISinceFile))
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, false
	}
	return float64(n), true
}

// ocOwnMarker starts the random part of ccd's own message ids
// (ocOwnMessageID). Not a secret and not a signature: it tells ccd's prompts
// from the TUI's, whose 14 random characters begin with it once in 62^7
// (about 3.5e12). A process that forges it can only keep its own turn out of
// the chat log.
const ocOwnMarker = "ccdMstr"

// ocIDChars is opencode's identifier alphabet (opencodehost's idChars).
const ocIDChars = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// ocOwnMessageID is a message id in opencode's format ("msg_", 12 hex digits
// of the millisecond counter, 14 characters of its alphabet —
// opencodehost.NewMessageID) whose 14 characters start with ocOwnMarker: ccd's
// own prompts, told apart from the TUI's by isOCOwnMessageID.
func ocOwnMessageID(now time.Time) string {
	head := fmt.Sprintf("msg_%012x", (uint64(now.UnixMilli())*0x1000+1)&(1<<48-1))
	b := make([]byte, 14-len(ocOwnMarker))
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	tail := ocOwnMarker
	for _, c := range b {
		tail += string(ocIDChars[int(c)%len(ocIDChars)])
	}
	return head + tail
}

// isOCOwnMessageID reports whether id is one ocOwnMessageID made.
func isOCOwnMessageID(id string) bool {
	return len(id) == len("msg_")+12+14 && strings.HasPrefix(id, "msg_") && strings.HasPrefix(id[len(id)-14:], ocOwnMarker)
}
