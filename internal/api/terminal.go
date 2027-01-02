package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/sessiontags"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/telemetry"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE LIVE TERMINAL OF A claude-code AGENT.
//
// GET /agents/{name}/terminal is the page; GET /agents/{name}/terminal/ws is
// the socket that bridges the browser's terminal to a pty exec in the agent's
// pod running `tmux attach` on the session ccd drives
// (Provisioner.AttachTerminal).
//
// 🔴 THIS IS THE FIRST ROUTE IN muster THAT REACHES A TERMINAL, AND auth.go's
// HISTORY SAYS muster HAD NONE. That was true of the carve: the permission
// router's send-keys surface onto the OPERATOR'S terminals stayed on its side.
// This one reaches only an agent's own session, inside that agent's pod, and it
// sits behind exactly the door the chat socket beside it does — requireSession,
// the human tier — and NO OTHER. The machine tier's bearer token (hook token)
// does not open it: TestTheTerminalSocketRefusesTheHookToken.
//
// 🔴 READ-ONLY IS THE DEFAULT AND IT IS ENFORCED TWICE. Anything but ?mode=rw
// attaches read-only, so a missing or mangled parameter cannot widen it. A
// read-only terminal (1) attaches tmux with -r, which ignores the client's keys,
// and (2) has NO input forwarded to it at all: this handler drops every input
// frame, so even a tmux that honoured them would receive nothing.
//
// The wire, both directions over one socket:
//   - binary frames are terminal bytes (browser→pod: keys; pod→browser: screen);
//   - text frames are JSON control messages: browser→server
//     {"type":"resize","cols":C,"rows":R}; server→browser {"type":"ready",
//     "mode":"ro"|"rw"} before the terminal's first output, then
//     {"type":"error","message":…} or {"type":"exit","message":…} as the last
//     message before the close.
// ---------------------------------------------------------------------------

const (
	terminalModeReadOnly    = "ro"
	terminalModeInteractive = "rw"

	// terminalMaxDim clamps a client-sent size; tmux has its own limits and a
	// browser has no business sending more.
	terminalMaxDim = 1000
)

// handleAgentTerminalPage serves the terminal page for a claude-code agent.
func (s *Server) handleAgentTerminalPage(w http.ResponseWriter, r *http.Request) {
	a, err := s.ext.Agents.GetByName(r.Context(), r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if agents.ResolveKind(a.Kind) != agents.KindClaudeCode {
		http.Error(w, fmt.Sprintf("agent %q is a %s agent, which has no terminal", a.Name, agents.KindLabel(a.Kind)), http.StatusNotFound)
		return
	}
	// 🔴 THE SESSION IS THE CHAT PAGE'S (viewedSession): the Terminal shows the
	// CLI of the chat session the Rendered view showed, and its switch goes back
	// to that same session — never the pod's first CLI, never "the latest".
	// A deployment that can attach no terminal at all (no provisioner, the
	// Compose chief) has no session's CLI to pick: it says why, below.
	sessionParam := r.URL.Query().Get("session")
	var active agents.ChatSession
	named := false
	if s.ext.Provisioner != nil && s.ext.ComposeChief == nil {
		active, named = s.terminalSession(r.Context(), a, sessionParam)
	}
	if named && sessionParam == "" && active.ID != 0 {
		// A bare open names the session in the URL, as the chat page does, so the
		// page, its socket and its composer agree on it.
		// Any other parameter (a send's notice) is kept.
		q := r.URL.Query()
		q.Set("session", strconv.FormatInt(active.ID, 10))
		http.Redirect(w, r, ui.AgentTerminalPath(a.Name)+"?"+q.Encode(), http.StatusSeeOther)
		return
	}
	v := ui.AgentTerminalView{Name: a.Name, DisplayName: a.DisplayName, SessionName: s.agentName(r.Context(), a),
		Session: active.ID,
		// The Rendered | Terminal switch: the session's chat is its rendered view.
		RenderedHref: ui.AgentSessionHref(a.Name, active.ID)}
	if !named {
		v.RenderedHref = s.agentPageHref(r.Context(), a)
	}
	// 🔴 A TEAM agent's terminal is an operator's or a manager's WITH A FRESH
	// SIGN-IN (teamAgentTerminal): the whole attach is gated, so the page
	// carries the confirm dialog and asks before it attaches on a stale one.
	if memberOnTeamAgent(r.Context(), a) && !teamWatcherOf(r.Context(), a.OwnerID) {
		v.StepUp = s.stepUpView(r)
		v.StepUp.Why = TeamAgentTerminalWhy()
		v.StepUpAttach = true
	} else {
		// 🔴 ANY OTHER agent's live keys need a fresh sign-in
		// (handleAgentTerminalWS): on a stale one the page watches and asks
		// "Confirm it's you" at the first key, as a mirrored host's does.
		v.StepUp = s.stepUpView(r)
		v.StepUp.Why = AgentTerminalStepUpWhy()
	}
	if s.ext.Provisioner == nil {
		v.Unavailable = "this build has no agent provisioner wired, so it cannot attach a terminal"
	} else if s.ext.ComposeChief != nil {
		v.Unavailable = ComposeChiefNoTerminal
	} else if s.codexAgentModel(a) != "" {
		v.Unavailable = "this agent runs in Codex, which has no terminal here; its chat shows what it does"
	} else if _, err := agents.SessionTerminalLane(active); named && err != nil {
		v.Unavailable = sessionNoTerminalWords(active)
	} else if _, oc := s.ocTerminalGateway(); named && active.Runtime == agents.SessionRuntimeOpencode && !oc {
		v.Unavailable = "this build cannot reach the chief's runtime, so it cannot open an OpenRouter chat's terminal"
	}
	// 🔴 THE TERMINAL HAS A MESSAGE BOX TOO — the SAME composer as a mirrored
	// session's views (ui.ComposerView), posting to the agent's send route, which
	// hands the text to the agent as a chat turn. It is drawn DISABLED, saying
	// why, when the message could not be delivered: an agent that is not
	// running, or a build with no gateway to deliver through. The route refuses
	// such a send regardless.
	c := s.withComposerTools(ui.ComposerView{SendPath: ui.AgentSendPath(a.Name),
		// The session the terminal shows: a message typed here is that
		// session's turn, as one typed in its chat is.
		Extra:       terminalComposerFields(active.ID),
		Placeholder: "Message the agent…", Aria: "Send a message to this agent", DisabledPlaceholder: "Cannot be sent a message",
		DraftKey: ui.AgentTerminalDraftKey(draftUser(r.Context()), a.Name)})
	c.Notice, c.NoticeOK = composerNotice(r)
	switch {
	case s.ext.Gateway == nil:
		c.Disabled = "This build has no agent gateway wired, so a message cannot be delivered."
	case !a.AwaitsWake() && !agentCanBeSent(s.liveStatus(r.Context(), a)):
		// (One that sleeps takes the message, and wakes for it.)
		c.Disabled = AgentNotRunningNotice
	}
	v.Composer = &c
	// The viewer opened this agent (best-effort): the Terminal view counts as
	// a visit, as the agent's chat page and a mirrored window's Terminal view
	// do — a reload or a shared link of this view lands here, not on the chat.
	// (The switcher's Recent leaves the page's own session out whatever is
	// recorded: ui.NewSwitcher.)
	s.recordAgentVisit(r.Context(), a)
	// The session switcher at the page's foot (ui/switcher.go), as the chat
	// page draws it — its pin posting back to THIS view.
	v.Switcher = s.switcher(r.Context(), ui.SwitcherCurrent{AgentID: a.ID, Back: ui.AgentTerminalHref(a.Name, active.ID)})
	// The viewer's tags on the agent, in the header (ui/session_tags.go).
	v.Tags = s.sessionTagsFor(r.Context(), sessiontags.Target{AgentID: a.ID})
	v.TagTarget = ui.SessionTagTarget{AgentID: a.ID}
	// The Terminal half of the switch, which the agent's chat opens in a frame
	// (ui/view_swap.go).
	v.Nav = ui.NavChrome{Feat: s.shellFeatures(r.Context())}
	allowSameOriginFrame(w, "")
	viewDocument(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.AgentTerminalPage(v).Render(w); err != nil {
		s.logger.Printf("agents: render terminal page: %v", err)
	}
}

// terminalSession is the chat session an agent's Terminal view shows, by
// its ?session= param: THE chat page's rule (pickViewedSession), READ-ONLY —
// a Terminal elects no primary and opens no chat. named false is a
// non-chief's bare Terminal (every session of a non-chief runs in its pod's
// one CLI: only the chief's sessions have runtimes, sessionRuntimesFor, so
// nothing is read for it), or a chat that does not exist yet: the primary CLI.
func (s *Server) terminalSession(ctx context.Context, a agents.Agent, sessionParam string) (agents.ChatSession, bool) {
	if sessionParam == "" && !s.isChiefAgent(ctx, a) {
		return agents.ChatSession{}, false
	}
	return s.pickViewedSession(ctx, a, sessionParam, false)
}

// terminalLane is the CLI in a's pod the Terminal of session sessionParam
// attaches to — agents.SessionTerminalLane of terminalSession's session (an
// opencode chat's is its TUI), the primary for a non-chief's bare Terminal —
// with that session (zero for the bare Terminal). An error is a session that
// runs in no terminal: refused, never the primary instead.
//
// 🔴 A NAMED CHAT THAT CANNOT BE READ IS REFUSED, not replaced: a ?session=
// whose read fails for any reason but "no such row" (a store error) would
// otherwise fall back to the chat page's pick — another chat's CLI under this
// chat's name. A missing row, or another agent's (pickViewedSession's check),
// is a stale link and falls back as the chat page does.
func (s *Server) terminalLane(ctx context.Context, a agents.Agent, sessionParam string) (agents.ChatSession, agents.TerminalLane, error) {
	if id, perr := strconv.ParseInt(sessionParam, 10, 64); perr == nil && id > 0 {
		if _, err := s.ext.Agents.GetSession(ctx, id); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return agents.ChatSession{}, "", fmt.Errorf("the chat this Terminal names (session %d) could not be read: %w", id, err)
		}
	}
	sess, named := s.terminalSession(ctx, a, sessionParam)
	if !named {
		return agents.ChatSession{}, agents.TerminalPrimary, nil
	}
	lane, err := agents.SessionTerminalLane(sess)
	return sess, lane, err
}

// terminalComposerFields are the Terminal composer's extra fields: where the
// send returns to, and the session it is a turn of (0: none named, the send
// door's own pick).
func terminalComposerFields(session int64) []ui.ComposerField {
	f := []ui.ComposerField{{Name: "from", Value: ui.AgentSendFromTerminal}}
	if session > 0 {
		f = append(f, ui.ComposerField{Name: "session", Value: strconv.FormatInt(session, 10)})
	}
	return f
}

// sessionNoTerminalWords is what the Terminal view of a chat session that
// runs in no terminal says instead of attaching (agents.SessionTerminalLane:
// a runtime this build does not know), naming the chat as the Sessions list
// does (agents.SessionRuntimeLabel). Every runtime muster starts has one: an
// opencode chat's is its TUI (terminal_turns.go).
func sessionNoTerminalWords(sess agents.ChatSession) string {
	return "This " + agents.SessionRuntimeLabel(sess.Runtime) + " chat doesn't have a terminal view. Its conversation is in the Rendered view."
}

// handleAgentTerminalWS bridges a browser socket to the agent's terminal.
func (s *Server) handleAgentTerminalWS(w http.ResponseWriter, r *http.Request) {
	a, err := s.ext.Agents.GetByName(r.Context(), r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Refused BEFORE the upgrade, while a status code can still say why.
	if err := agents.CheckTerminal(a.Kind); err != nil {
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	q := r.URL.Query()
	// 🔴 TYPING INTO AN AGENT'S TERMINAL NEEDS A FRESH SIGN-IN, as typing into
	// an interactive mirrored host does (handleMirrorTerminalWS): the pty is a
	// shell in the agent's pod, with the credentials it was started with. A
	// stale session still WATCHES (read-only); its page attaches that way and
	// the first key pressed asks "Confirm it's you" (AgentTerminalView.StepUp).
	// Refused before anything is started or upgraded (an opencode chat's TUI
	// included, below), while a status can still say so.
	if q.Get("mode") == terminalModeInteractive && !stepup.Fresh(r.Context(), s.stepUpNow()) {
		w.Header().Set("X-Muster-Step-Up", "required")
		http.Error(w, AgentTerminalStepUp, http.StatusForbidden)
		return
	}
	// The CLI of the chat session the page shows (viewedSession, the chat
	// page's own rule): refused here, with a status, for a session that runs in
	// no terminal — never attached to the pod's first CLI instead.
	sess, lane, err := s.terminalLane(r.Context(), a, q.Get("session"))
	if err != nil {
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	// 🔴 AN OPENCODE CHAT'S TERMINAL IS STARTED FIRST (terminal_turns.go): its
	// TUI runs only on demand, so ccd starts it — and the chat's server, if it
	// is not running — before the attach names its tmux session. Refused here,
	// with a status, when ccd cannot (an image that predates it answers 404).
	_, opencode := lane.Opencode()
	if opencode {
		if code, err := s.openOpencodeTerminal(r.Context(), a, sess); err != nil {
			s.logger.Printf("agents: terminal %s: opening opencode session %d's TUI: %v", a.Name, sess.ID, err)
			s.writeJSON(w, code, map[string]any{"error": err.Error()})
			return
		}
	}
	// A sleeping agent has nothing to attach to: said while a status can say it.
	if a.AsleepAt != nil {
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": AgentAsleepTerminal})
		return
	}
	readOnly := q.Get("mode") != terminalModeInteractive
	initial, hasInitial := terminalSize(q.Get("cols"), q.Get("rows"))

	// Same-origin only, exactly as the chat socket: a cross-site page cannot
	// open an authenticated terminal in a logged-in operator's browser.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.wsAllowedOrigins(r)})
	if err != nil {
		s.logger.Printf("agents: terminal ws accept: %v", err)
		return
	}
	defer c.CloseNow()
	defer forgetPage(c)

	// Registered so a shutdown can end it: a hijacked connection is outside
	// http.Server.Shutdown's reach, and a process that exits with a terminal
	// open skips that terminal's release (Provisioner.AttachTerminal).
	ctx, done, ok := s.terminals.add(r.Context())
	if !ok {
		_ = c.Close(websocket.StatusGoingAway, "muster is shutting down")
		return
	}
	defer done()
	// The page judges the socket alive by hearing from it (ui/live.go); a
	// protocol ping is answered by the browser itself and never reaches the
	// page's script, and an idle TUI prints nothing, so it beats too. Deferred
	// HERE, not in bridgeTerminal: its stop forgets the stalled note, which
	// this handler reads to classify the end.
	defer socketHeartbeat(ctx, s.logger, c)()
	// 🔴 AN OPEN TERMINAL KEEPS ITS AGENT AWAKE (agent_sleep.go), from before it
	// attaches.
	if !s.holdTerminal(ctx, a) {
		_ = c.Close(websocket.StatusPolicyViolation, AgentAsleepTerminal)
		return
	}
	defer s.keepTerminalHeld(ctx, a)()
	// 🔴 LIVE KEYS END WITH THE STEP-UP WINDOW (withStepUpLapse): an
	// interactive attach is ended the moment its sign-in stops being fresh, and
	// the page attaches again to watch. (Sign out everywhere and a disable end
	// it already: track.)
	ctx, endLapse := s.withStepUpLapse(ctx, !readOnly)
	defer endLapse()

	mode := terminalModeInteractive
	if readOnly {
		mode = terminalModeReadOnly
	}
	// 🔴 "attached (<mode>)" IS A CONTRACT: e2e/tests/view-swap.spec.ts counts
	// attaches by it. The lane goes AFTER it.
	s.logger.Printf("agents: terminal %s attached (%s) on lane %q", a.Name, mode, lane)
	if opencode {
		// What is typed into the TUI reaches the chat log, while it is open
		// and for a while after (followTerminalTurns).
		defer s.followTerminalTurns(r.Context(), a, sess)()
	}
	err = bridgeTerminal(ctx, s.logger, c, "", false, readOnly, initial, hasInitial,
		func(ctx context.Context, stdin io.Reader, stdout io.Writer, resize <-chan provision.TermSize) error {
			// The open ends at the first output (telemetry.OpenDone).
			return s.ext.Provisioner.AttachTerminal(ctx, a, lane, readOnly, stdin,
				&firstWriter{w: stdout, first: func() { telemetry.OpenDone(r, telemetry.ReasonOK) }}, resize)
		})
	s.logger.Printf("agents: terminal %s detached: %v", a.Name, errOrNone(err))
}

// AgentAsleepTerminal answers a terminal opened on a sleeping agent.
const AgentAsleepTerminal = "This agent is asleep, so it has no terminal. It wakes when you message it."

// holdTerminal marks a terminal open on a now; false when a sleeps. A mark that
// cannot be written lets the terminal open: the sleep's own check asks the pod.
func (s *Server) holdTerminal(ctx context.Context, a agents.Agent) bool {
	st := s.sleepStore()
	if st == nil {
		return true
	}
	ok, err := st.TouchTerminal(s.reapPrincipal(context.WithoutCancel(ctx), a.OwnerID), a.ID)
	if err != nil {
		s.logger.Printf("agents: terminal %s: mark it open: %v", a.Name, err)
		return true
	}
	return ok
}

// keepTerminalHeld marks a's terminal open again and again until stop is
// called or ctx ends.
func (s *Server) keepTerminalHeld(ctx context.Context, a agents.Agent) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	safeGo(s.logger, "terminal hold", func() {
		t := time.NewTicker(agents.TerminalHeld / 4)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.holdTerminal(ctx, a)
			}
		}
	})
	return cancel
}

// EndTerminals ends every live agent terminal, refuses new ones, and waits up
// to timeout for their handlers to return — which is after each terminal's
// release has run (Provisioner.AttachTerminal returns only then). It reports
// whether they all did. Call during graceful shutdown.
//
// 🔴 WITHOUT IT A REDEPLOY LEAKS EVERY OPEN TERMINAL'S tmux CLIENT. A terminal's
// socket is hijacked, so http.Server.Shutdown neither cancels nor waits for
// it; the process would exit with the handler mid-bridge and the release that
// ends the client in the agent's pod would never run.
func (s *Server) EndTerminals(timeout time.Duration) bool {
	return s.terminals.endAll(s.logger, time.After(timeout))
}

// terminalSet tracks live terminals. The zero value is ready to use.
type terminalSet struct {
	mu      sync.Mutex
	closed  bool
	next    uint64
	cancels map[uint64]context.CancelCauseFunc
	wg      sync.WaitGroup
}

// add registers a terminal whose context is parent's, also cancelled by
// endAll. ok is false once endAll has run; otherwise done must be called when
// the terminal's handler returns.
func (t *terminalSet) add(parent context.Context) (ctx context.Context, done func(), ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, nil, false
	}
	if t.cancels == nil {
		t.cancels = map[uint64]context.CancelCauseFunc{}
	}
	ctx, cancel := context.WithCancelCause(parent)
	id := t.next
	t.next++
	t.cancels[id] = cancel
	t.wg.Add(1)
	return ctx, func() {
		t.mu.Lock()
		delete(t.cancels, id)
		t.mu.Unlock()
		cancel(nil)
		t.wg.Done()
	}, true
}

// endAll cancels every registered terminal, refuses new ones, and waits for
// their handlers to return until giveUp delivers. It reports whether they all
// returned first.
//
// giveUp is a channel rather than a duration so a test can decide WHEN the
// budget runs out instead of racing a wall-clock timer against the scheduler;
// EndTerminals is the one production caller and passes time.After.
func (t *terminalSet) endAll(logger *log.Logger, giveUp <-chan time.Time) bool {
	t.mu.Lock()
	t.closed = true
	// 🔴 WITH A CAUSE: a stream ended here is a DEPLOY, not the browser
	// leaving (telemetry.EndedBy), and its page is told so (shutdownFrame).
	for _, cancel := range t.cancels {
		cancel(telemetry.ErrShuttingDown)
	}
	t.mu.Unlock()
	finished := make(chan struct{})
	safeGo(logger, "terminal drain", func() {
		t.wg.Wait()
		close(finished)
	})
	select {
	case <-finished:
		return true
	case <-giveUp:
		return false
	}
}

func errOrNone(err error) string {
	if err == nil {
		return "exited"
	}
	return err.Error()
}

// terminalSize parses a client-sent size, clamped; ok is false when either is
// missing or not a positive number.
func terminalSize(cols, rows string) (provision.TermSize, bool) {
	c, err1 := strconv.Atoi(cols)
	r, err2 := strconv.Atoi(rows)
	if err1 != nil || err2 != nil || c < 1 || r < 1 {
		return provision.TermSize{}, false
	}
	return provision.TermSize{Cols: uint16(min(c, terminalMaxDim)), Rows: uint16(min(r, terminalMaxDim))}, true
}

// attachFunc is the terminal on the far side of the bridge.
type attachFunc func(ctx context.Context, stdin io.Reader, stdout io.Writer, resize <-chan provision.TermSize) error

// bridgeTerminal runs attach with its stdin, stdout and resize fed from c, and
// closes c when attach returns. It returns attach's error.
//
// 🔴 EVERY EXIT PATH ENDS THE OTHER SIDE, AND THAT IS THE TEARDOWN CONTRACT.
// The browser closing (a closed tab, a lost phone) ends the read loop, which
// cancels attach's context; so do a failed keepalive and a shutdown
// (EndTerminals). attach returning (the client exited, or the exec was
// refused) closes the socket. Nothing here outlives the call:
// TestClosingTheTerminalSocketEndsTheExecAndLeaksNothing.
//
// ⚠ CANCELLING attach's CONTEXT CLOSES THE EXEC STREAM, AND THAT DOES NOT END
// tmux's CLIENT IN THE POD: the container runtime keeps an exec'd process
// running after its stream is gone. Ending it is attach's own job
// (Provisioner.AttachTerminal releases it before returning), so this function
// waits for attach to return rather than abandoning it.
//
// host is the mirrored computer a refusal is worded for (mirror.PlainWords),
// "" for an agent's terminal; setup is whether the viewer is an admin, the
// only one whose error frame carries the exact error (terminalErrorWords).
func bridgeTerminal(parent context.Context, logger *log.Logger, c *websocket.Conn, host string, setup, readOnly bool, initial provision.TermSize, hasInitial bool, attach attachFunc) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// sockCtx is what the SOCKET's own reads and pings run on: ended with the
	// bridge, but NOT by parent. coder/websocket closes the connection when a
	// read's context ends, and a shutdown ends parent — which would close the
	// socket before the page could be told why (shutdownFrame).
	sockCtx, sockCancel := context.WithCancel(context.WithoutCancel(parent))
	defer sockCancel()

	stdinR, stdinW := io.Pipe()
	resize := make(chan provision.TermSize, 8)
	if hasInitial {
		resize <- initial
	}

	readDone := make(chan struct{})
	safeGo(logger, "terminal read loop", func() {
		defer close(readDone)
		defer cancel()
		defer stdinW.Close()
		for {
			typ, data, err := c.Read(sockCtx)
			if err != nil {
				return
			}
			switch typ {
			case websocket.MessageBinary:
				// 🔴 THE FIRST LAYER OF READ-ONLY: nothing typed is forwarded.
				if readOnly {
					continue
				}
				if _, err := stdinW.Write(data); err != nil {
					return
				}
			case websocket.MessageText:
				var msg struct {
					Type string `json:"type"`
					Cols int    `json:"cols"`
					Rows int    `json:"rows"`
				}
				if json.Unmarshal(data, &msg) != nil || msg.Type != "resize" {
					continue
				}
				sz, ok := terminalSize(strconv.Itoa(msg.Cols), strconv.Itoa(msg.Rows))
				if !ok {
					continue
				}
				// Never block the read loop on a slow consumer: a newer size
				// supersedes an unread one.
				select {
				case resize <- sz:
				default:
					select {
					case <-resize:
					default:
					}
					select {
					case resize <- sz:
					default:
					}
				}
			}
		}
	})

	pingDone := make(chan struct{})
	safeGo(logger, "terminal keepalive", func() {
		defer close(pingDone)
		t := time.NewTicker(socketSettingsOf(sockCtx).pingInterval())
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				// ⚠ THE ONE PAGE WRITE NOT BOUNDED BY armStall, on purpose.
				// coder/websocket caps the ping FRAME's write at 5 s and closes
				// the connection itself then, before Ping returns, so output
				// queued behind a stalled ping can fail before the note below
				// and be marked as the page gone (audit #713 round 1). That
				// reaches only the text of the terminal's "detached" log line:
				// the metric is right (streamEndReason runs after pingDone,
				// once the note has landed). Bounding it with armStall would
				// mean telling a blocked frame from an unanswered pong, which
				// coder/websocket does not expose; doing it at the frame cap
				// cut the wait for a pong from terminalWriteTimeout (10 s) to
				// 4 s, which was declined (2026-11-16). Pinned by
				// TestAnUnansweredKeepaliveWaitsTheFullWriteTimeout.
				pctx, pcancel := context.WithTimeout(sockCtx, socketSettingsOf(sockCtx).writeTimeout())
				err := c.Ping(pctx)
				notePageWrite(socketSettingsOf(pctx), c, err)
				pcancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	})

	mode := terminalModeInteractive
	if readOnly {
		mode = terminalModeReadOnly
	}
	err := attach(ctx, stdinR, &terminalWriter{ctx: ctx, c: c, mode: mode}, resize)
	_ = stdinR.Close()

	// The last word, unless the browser is already gone — or muster is
	// shutting down, which the page is told in a closed word it reports.
	if errors.Is(context.Cause(parent), telemetry.ErrShuttingDown) {
		shutdownFrame(c)
	} else if errors.Is(context.Cause(parent), errStepUpLapsed) {
		stepUpLapsedFrame(c)
	} else if ctx.Err() == nil {
		if err != nil {
			// reason is the closed word the page reports a disconnect by
			// (mirror.Reason; open_trace.go), beside the words it shows.
			msg, detail := terminalErrorWords(err, host, setup)
			if wordsHost(ctx, host) == "" && host != "" {
				// A session link's holder: "this computer", never its name.
				msg = MirrorTerminalEndedPlain
				if mirror.IsAttachRefusal(err) {
					msg = mirror.PlainWords(err, "")
				}
			}
			_ = terminalWriteJSON(ctx, c, map[string]string{"type": "error", "message": msg, "detail": detail, "reason": mirror.Reason(err)})
			_ = c.Close(websocket.StatusInternalError, "terminal refused")
		} else {
			_ = terminalWriteJSON(ctx, c, map[string]string{"type": "exit", "message": "The terminal closed."})
			_ = c.Close(websocket.StatusNormalClosure, "terminal exited")
		}
	}
	cancel()
	_ = c.CloseNow()
	<-readDone
	<-pingDone
	return err
}

// terminalErrorText is what the browser is told. The refusals carry their own
// remedy (the RBAC rule, the kind, the driver), so they are passed through.
func terminalErrorText(err error) string {
	switch {
	case errors.Is(err, agents.ErrNoTerminal), errors.Is(err, provision.ErrUnsupported),
		errors.Is(err, provision.ErrNotFound), mirror.IsAttachRefusal(err):
		return err.Error()
	}
	return "the terminal ended with an error: " + err.Error()
}

// terminalErrorWords is an error frame's two texts: the plain line the page
// shows, and the exact error behind its ⓘ. A MIRRORED session's (host the
// window's computer, not "") end is said plainly — a refusal by
// mirror.PlainWords, anything else as MirrorTerminalEndedPlain — and its
// exact error is the detail only when setup (an admin: ui.Features.Setup).
// An agent's terminal (host "") keeps terminalErrorText, its own remedy text,
// as the line.
func terminalErrorWords(err error, host string, setup bool) (msg, detail string) {
	if host == "" {
		return terminalErrorText(err), ""
	}
	msg = MirrorTerminalEndedPlain
	if mirror.IsAttachRefusal(err) {
		msg = mirror.PlainWords(err, host)
	}
	if setup {
		detail = err.Error()
	}
	return msg, detail
}

// MirrorTerminalEndedPlain is what a mirrored session's Terminal view that
// ended on an error it has no words for says; the error itself is its ⓘ.
const MirrorTerminalEndedPlain = "The terminal stopped unexpectedly. Reconnect to carry on."

// shutdownFrame tells a socket's page that muster is shutting down — an error
// frame with reason "shutdown" — and closes it as going away. The stream's own
// context has ended by then, so it writes on a short context of its own.
func shutdownFrame(c *websocket.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = terminalWriteJSON(ctx, c, map[string]string{"type": "error", "message": "muster is restarting; reconnecting", "reason": telemetry.ReasonShutdown})
	_ = c.Close(websocket.StatusGoingAway, "muster is shutting down")
}

// stepUpLapsedFrame tells an interactive socket's page that its sign-in is no
// longer fresh — a {"type":"step_up"} frame — and closes it; the page attaches
// again read-only and asks "Confirm it's you" at the next key
// (withStepUpLapse). Like shutdownFrame, on a short context of its own.
func stepUpLapsedFrame(c *websocket.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = terminalWriteJSON(ctx, c, map[string]string{"type": "step_up", "message": TerminalStepUpLapsed})
	_ = c.Close(websocket.StatusPolicyViolation, "step-up expired")
}

// terminalPingInterval keeps an idle terminal's socket alive through proxies
// that close quiet connections (a read-only view of an idle TUI can send
// nothing for minutes), and detects a peer that vanished without a close
// frame — a phone that lost signal — so its exec does not stay attached until
// TCP gives up. Production's: a test pings sooner on its own socket's context
// (socketSettings), never by reassigning a package variable.
const terminalPingInterval = 25 * time.Second

// terminalWriteTimeout bounds one write to the browser. A stalled browser
// ends the exec rather than backing the pod's output up into muster.
// Production's: a test stalls a page sooner on its own socket's context
// (socketSettings).
const terminalWriteTimeout = 10 * time.Second

// pageWriteGrace is how long a write to the page may still take once its
// stream's context has been CANCELLED (a shutdown, the bridge ending) — whether
// the write was already in flight then or started after. Production's: a test
// measures a shorter one on its own context (socketSettings).
const pageWriteGrace = time.Second

// pageWriteContext is the context ONE write to the page runs on. It ends at
// the EARLIEST of:
//   - terminalWriteTimeout from now (a stalled page);
//   - ctx's own deadline, if it has one — as context.DeadlineExceeded, exactly
//     as a write on ctx would (shutdownFrame's one second stays one second);
//   - pageWriteGrace after ctx is CANCELLED — not at that instant.
//
// 🔴 coder/websocket CLOSES THE CONNECTION, WITH NO CLOSE FRAME, WHEN A WRITE'S
// CONTEXT ENDS WHILE THE FRAME IS BEING WRITTEN (Conn.setupWriteTimeout). A
// shutdown (EndTerminals) ends every stream's context, so a page write that
// happened to be in flight at that instant cut the socket: the page read EOF
// and was never told "shutdown" (shutdownFrame) — measured as about 1 in 30
// runs of TestADeployIsReportedAsShutdownNotTheBrowserLeaving under load
// (63 of 1800 on origin/main at 237d535b), 0 of 1800 with this. The grace is
// short so a stalled page cannot hold a shutdown up for the whole write
// timeout; the heartbeat's writePing applies the same rule (a context the
// stream's end does not cancel).
func pageWriteContext(ctx context.Context) (context.Context, context.CancelFunc) {
	set := socketSettingsOf(ctx)
	deadline := time.Now().Add(set.writeTimeout())
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	wctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	grace := set.writeGrace()
	stop := context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			// ctx ran out of time: wctx carries the same deadline and ends
			// at it, as DeadlineExceeded. No grace past a deadline.
			return
		}
		time.AfterFunc(grace, cancel)
	})
	return wctx, func() { stop(); cancel() }
}

func terminalWriteJSON(ctx context.Context, c *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return pageWrite(ctx, c, websocket.MessageText, b)
}

// pageWrite writes one message to the page's socket c, bounded as
// pageWriteContext(ctx) says, with the bound kept by armStall: a write not done
// by then is a stalled page, NOTED and then the connection closed.
//
// 🔴 coder/websocket CLOSES THE CONNECTION ITSELF WHEN A WRITE'S CONTEXT
// EXPIRES — from a goroutine of its own, before Write returns — and every
// other writer on c then fails "use of closed network connection" at once: a
// batch queued behind the asks relay's stalled write failed before the relay's
// note, written after Write returned, existed, and was marked as the page gone
// (audit #713 F1). So the write's own context runs stallGrace past the bound
// (still cancelled, as pageWriteContext cancels, pageWriteGrace after the
// stream's), and the bound's timer — note first, then close — is what ends it.
func pageWrite(ctx context.Context, c *websocket.Conn, typ websocket.MessageType, b []byte) error {
	bounded, cancel := pageWriteContext(ctx)
	defer cancel()
	deadline, _ := bounded.Deadline() // pageWriteContext always sets one
	wctx, wcancel := context.WithDeadline(context.WithoutCancel(bounded), deadline.Add(stallGrace))
	defer wcancel()
	// bounded's CANCELLATION ends the write as before; its deadline is the
	// stall timer's.
	defer context.AfterFunc(bounded, func() {
		if !errors.Is(bounded.Err(), context.DeadlineExceeded) {
			wcancel()
		}
	})()
	seams := socketSettingsOf(ctx)
	disarm := armStall(seams, c, deadline)
	seams.writeStarting()
	err := c.Write(wctx, typ, b)
	seams.writeReturned()
	if disarm() {
		return stalledWriteErr(err)
	}
	notePageWrite(seams, c, err)
	return err
}

// stallGrace is how much longer than its bound a write to the page may run,
// so that the bound's own timer (armStall) — not the write's context — ends a
// stalled one.
const stallGrace = time.Second

// armStall arms the bound of one write to c: at deadline it notes the stall
// (notePageWrite) and then closes the connection, IN THAT ORDER, so a writer
// that finds c closed by the stall always finds the note (markPageGone,
// streamEndReason). disarm stops it and reports whether it fired; a fired
// callback has finished noting and closing by the time disarm returns.
func armStall(seams *socketSettings, c *websocket.Conn, deadline time.Time) (disarm func() (fired bool)) {
	done := make(chan struct{})
	t := time.AfterFunc(time.Until(deadline), func() {
		defer close(done)
		seams.fireStall()
		notePageWrite(seams, c, context.DeadlineExceeded)
		_ = c.CloseNow()
	})
	return func() bool {
		if t.Stop() {
			return false
		}
		<-done
		return true
	}
}

// stalledWriteErr is the error of a write whose stall bound fired: a timeout,
// whatever the write itself returned (it may have landed as the timer fired,
// or failed on the connection the timer closed).
func stalledWriteErr(err error) error {
	switch {
	case err == nil:
		return context.DeadlineExceeded
	case errors.Is(err, context.DeadlineExceeded):
		return err
	}
	return fmt.Errorf("%w: %w", errPageStalled, err)
}

// stalledPages is every page socket a write to which has TIMED OUT — a page
// alive but not reading. The stall's bound closes the connection then
// (armStall, after noting it here), so the next write by anyone else (a batch
// after the asks relay's or the suggestions' write stalled) fails as if the
// page had left; this is how the end is still told apart (pageStalled). Only
// a stalled socket is stored, and its handler forgets it (forgetPage) when it
// returns.
var stalledPages sync.Map // *websocket.Conn → struct{}

// notePageWrite records that a write to c timed out, when err says so, and
// tells the write's seams (stallNoted: a test's count of the notes made, which
// a note forgotten moments later leaves no other trace of).
func notePageWrite(seams *socketSettings, c *websocket.Conn, err error) {
	if err != nil && errors.Is(err, context.DeadlineExceeded) {
		stalledPages.Store(c, struct{}{})
		seams.noteStall()
	}
}

// pageStalled reports whether a write to c has timed out.
func pageStalled(c *websocket.Conn) bool {
	if c == nil {
		return false
	}
	_, ok := stalledPages.Load(c)
	return ok
}

// forgetPage drops c from stalledPages: its handler is done with it.
func forgetPage(c *websocket.Conn) { stalledPages.Delete(c) }

// terminalWriter sends the terminal's output to the browser as binary frames.
//
// 🔴 "ready" IS SENT ON THE FIRST OUTPUT, NOT WHEN THE SOCKET OPENS. The first
// byte from the terminal is the first evidence that anything attached (tmux
// draws the session immediately); announcing "connected" before that would
// show a connected terminal over an exec the cluster then refuses.
type terminalWriter struct {
	ctx   context.Context
	c     *websocket.Conn
	mode  string
	ready bool
}

func (w *terminalWriter) Write(p []byte) (int, error) {
	if !w.ready {
		w.ready = true
		if err := terminalWriteJSON(w.ctx, w.c, map[string]string{"type": "ready", "mode": w.mode}); err != nil {
			return 0, err
		}
	}
	if err := pageWrite(w.ctx, w.c, websocket.MessageBinary, p); err != nil {
		return 0, err
	}
	return len(p), nil
}
