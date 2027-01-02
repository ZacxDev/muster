package api

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE CHIEF ON A HOST: TURNS, THE CHAT, chief_ask, THE RESTART
// (docs/design/three-components.md, "The chief on a host", points 5, 6 and 8;
// PR 5b). PR 5a (chief_host.go) designates the machine, starts the chief's
// window and binds the chief tools to it.
//
// 🔴 OPT-IN, AS 5a: everything here starts with hostChiefOn()
// (Extensions.ChiefHost, MUSTER_CHIEF_RUNTIME=host). Without it a host chief's
// row (left from a time the setting was on) is "no chief" to every path, as
// in 5a, the reconciler does nothing, and no paste is ever made.
//
// 🔴 A TURN IS A PASTE INTO THE CHIEF'S WINDOW, THE HOST OFFICERS' WAY
// (officer_host.go hostReprompt): ONLY while the host reports the RECORDED
// window idle in the RECORDED conversation, and stamped with the spawn's id
// (mirror.ForDispatch), so the host types it only into the window whose own
// tag is that spawn's. Anything else types nothing and says why
// (agentgateway.NotSent), so every deliverer queues it as it queues a busy
// gateway turn: a plugin message stays queued (retried when the window is
// idle again), and a session's question stays due (the attention sweep). Its
// authority is this gate, not a sign-in (withForwardAuth's rule).
//
// 🔴 ONLY THE PATHS THAT DELIVER A TURN reach a host chief (turnChief): plugin
// messages and a session's chief_ask. 🔴 NOT `muster chief ask` (POST
// /api/agents/{name}/messages, the shared hook token's door): it keeps 5a's
// answer for a host chief, so that token never types into the chief's
// machine (PR 5b round 0, D1; TestTheHookTokenNeverTypesIntoAHostChief). The
// owner types to it in its window's Rendered view. Everything that
// needs the chief's REPLY from muster's own turn — recaps, digests, triage,
// notes in its chat — still reads a host chief as no chief (chiefAgent's
// ErrChiefOnHost): the chief answers in its window, never to muster.
//
// 🔴 THE CHIEF'S CHAT IS ITS WINDOW'S RENDERED VIEW (hostChiefChatHref): home,
// the chief's agent page and Account → Chief open it.
//
// 🔴 ALWAYS ON, WITH NO RESTART LOOP (reconcileHostChief): on every listing of
// the owner's hosts and on a sweep, a recorded spawn that is not up
// (hostSpawnUp, the officers' rule) for hostChiefGoneGrace is started again —
// a NEW chief spawn (a new window, a new conversation), never sooner than
// hostChiefRestartDelay after the last spawn, a delay that doubles with each
// restart in a row that did not stay up for hostChiefStable. The host's own
// -agent-spawn-rate still applies to every spawn (it refuses, and the refusal
// is recorded and waited out the same way). Not while the chief is off, its
// machine is not connected or cannot start it, or its row is not there.
// ---------------------------------------------------------------------------

// The reconciler's timings.
const (
	// hostChiefGoneGrace: a recorded spawn must be seen not up for this long
	// before it is started again (one stale listing restarts nothing).
	hostChiefGoneGrace = 20 * time.Second
	// hostChiefRestartBase is the least time between two spawns of one
	// owner's chief; it doubles with each restart in a row, up to
	// hostChiefRestartMax.
	hostChiefRestartBase = time.Minute
	hostChiefRestartMax  = 30 * time.Minute
	// hostChiefStable: a spawn seen up this long after it was sent ends the
	// run of restarts (the next restart waits hostChiefRestartBase again).
	hostChiefStable = 10 * time.Minute
	// HostChiefSweepInterval is how often RunHostChiefSweep looks at every
	// owner's host chief: a host sends a listing only when it changes.
	HostChiefSweepInterval = 30 * time.Second
)

// hostChiefRestartDelay is the least time after the last spawn before a
// restart, after streak restarts in a row.
func hostChiefRestartDelay(streak int) time.Duration {
	d := hostChiefRestartBase
	for i := 0; i < streak && d < hostChiefRestartMax; i++ {
		d *= 2
	}
	return min(d, hostChiefRestartMax)
}

// hostChiefState is the reconciler's in-process state per owner. Never a
// safety input on its own: the least delay is measured from the RECORD's
// spawned_at, so a restarted server waits it too; a restart forgets only the
// streak (and so waits the base delay at worst).
type hostChiefState struct {
	mu     sync.Mutex
	owners map[int64]*hostChiefOwnerState
	// paste is each owner's paste lock (hostChiefPasteLock).
	paste sync.Map
	// sent is each owner's chief spawn ids this process sent, to which host, as
	// what and when, until their reply or hostChiefSentKept (hostChiefSpawnSent).
	sent map[int64]map[int64]hostChiefSent
}

type hostChiefOwnerState struct {
	// spawn is the spawn goneSince is about.
	spawn int64
	// goneSince is when spawn was first seen not up; zero while it is up.
	goneSince time.Time
	// streak is the restarts in a row that did not stay up hostChiefStable.
	streak int
}

func (s *Server) hostChiefOwner(owner int64) *hostChiefOwnerState {
	st := &s.hostChief
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.owners == nil {
		st.owners = map[int64]*hostChiefOwnerState{}
	}
	o := st.owners[owner]
	if o == nil {
		o = &hostChiefOwnerState{}
		st.owners[owner] = o
	}
	return o
}

// --- the turn -------------------------------------------------------------------

// hostChiefNotSent is a host chief's turn refused before anything was typed.
func hostChiefNotSent(reason, format string, a ...any) error {
	return &agentgateway.NotSent{Reason: reason, Why: fmt.Sprintf(format, a...)}
}

// hostChiefTurn delivers text to chief — the owner's chief on a host — as a
// paste into its recorded window: nil once pasted; an agentgateway.NotSent
// (Unsent reads it) when nothing was typed; any other error when it may have
// been (the paste was handed to the host and not confirmed).
func (s *Server) hostChiefTurn(ctx context.Context, chief agents.Agent, text string) error {
	owner := chief.OwnerID
	if !s.hostChiefOn() || owner <= 0 || chief.Provisioned() {
		return hostChiefNotSent(agentgateway.UnsentNotReady, "the chief on a host is not offered on this install")
	}
	mu := s.hostChiefPasteLock(owner)
	mu.Lock()
	defer mu.Unlock()
	pctx := s.hostDispatchPrincipal(ctx, owner)
	rec, err := s.ext.ChiefHost.HostChief(pctx, owner)
	switch {
	case err != nil:
		return hostChiefNotSent(agentgateway.UnsentNotReady, "the chief's spawn could not be read: %v", err)
	case rec.Host != chief.RunsOnHost:
		return hostChiefNotSent(agentgateway.UnsentNotReady, "the chief's row runs on %s, but its spawn is recorded on %q", chief.RunsOnHost, rec.Host)
	case rec.Refusal != "":
		return hostChiefNotSent(agentgateway.UnsentNotReady, "%s refused to start the chief (%s)", rec.Host, rec.Refusal)
	case rec.Window == "" || rec.Session == "":
		return hostChiefNotSent(agentgateway.UnsentNotReady, "the chief's window on %s has not started yet", rec.Host)
	}
	if err := hostChiefIdleRefusal(rec, s.ext.Mirror.AgentState(pctx, rec.Host, mirror.AgentSpawnSession, rec.Window)); err != nil {
		return err
	}
	// 🔴 A TURN THE PASTE CAN NEVER TAKE (over mirror.MaxPaste, or text it
	// refuses) is refused FOR GOOD, never as busy: read as unsent it would be
	// queued again at every attempt and hold up every turn behind it. Every
	// caller renders within the limit (RenderMessageWithin,
	// renderChiefQuestionWithin), so this is the backstop.
	if _, err := mirror.SanitizePaste(text); err != nil {
		return fmt.Errorf("%w: %v", errHostChiefTurnRefused, err)
	}
	err = s.ext.Mirror.PasteWindow(stepup.WithAuthTime(pctx, s.stepUpNow()), rec.Host, mirror.AgentSpawnSession, rec.Window, text,
		mirror.PasteClaude, standingPaste(rec.SpawnID, rec.Runtime, rec.Session)...)
	if errors.Is(err, mirror.ErrBadPaste) || mirror.GatedRefusedForGood(err) {
		return fmt.Errorf("%w: %v", errHostChiefTurnRefused, err)
	}
	if err != nil && !errors.Is(err, mirror.ErrPasteUnconfirmed) && !mirror.ClaudePastedRefusal(err) {
		// Refused before it was written to the host, or by the host: nothing
		// was typed (mirror.ErrPasteUnconfirmed's contract).
		return hostChiefNotSent(agentgateway.UnsentBusy, "the paste into the chief's window %s on %s was refused: %v", rec.Window, rec.Host, err)
	}
	return err
}

// errHostChiefTurnRefused is a turn the chief's window can never take (the
// paste refuses its text): not unsent, so no deliverer queues it again.
var errHostChiefTurnRefused = fmt.Errorf("%w (refused for good)", plugins.ErrTurnRefused)

// hostChiefIdleRefusal is THE "may a turn be typed into the chief's window
// now" rule, for the turn and for the queued retry alike: nil only when the
// host reports rec's window idle in rec's conversation with no paste of
// muster's still waiting for its turn; otherwise why, as a NotSent.
func hostChiefIdleRefusal(rec chiefpref.HostChief, as mirror.AgentState) error {
	since, idle := as.IdleSince()
	switch {
	case as.Unknown != nil:
		return hostChiefNotSent(agentgateway.UnsentNotReady, "the chief's window %s on %s cannot be seen: %v", rec.Window, rec.Host, as.Unknown)
	case !idle:
		return hostChiefNotSent(agentgateway.UnsentBusy, "the chief is %s in its window %s on %s", as.Status, rec.Window, rec.Host)
	case !as.Shows(rec.Session):
		return hostChiefNotSent(agentgateway.UnsentBusy, "the chief's window %s on %s runs another conversation than the one recorded", rec.Window, rec.Host)
	case as.Pasted != 0 && as.Pasted >= since:
		// 🔴 A PASTE THE HOST HAS NOT REPORTED A TURN FOR YET: the window
		// still reads idle at the status it held when the last paste was made,
		// so a second paste now would land in the first one's turn.
		return hostChiefNotSent(agentgateway.UnsentBusy, "a message was just pasted into the chief's window %s on %s", rec.Window, rec.Host)
	}
	return nil
}

// hostChiefPasteLock is owner's paste lock: one turn into the chief's window at a time,
// and no close of it while one is on its way (closeHostChiefWindow).
func (s *Server) hostChiefPasteLock(owner int64) *sync.Mutex {
	mu, _ := s.hostChief.paste.LoadOrStore(owner, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

// hostChiefBusyError is closeHostChiefWindow's refusal: the chief takes no turn now
// (hostChiefIdleRefusal's reason), so its window was not closed.
type hostChiefBusyError struct{ why string }

func (e *hostChiefBusyError) Error() string { return e.why }

// closeHostChiefWindow is THE one close of the window of a chief that is about to be
// started again (chief_restart, or chosen to run as something else). 🔴 UNDER THE PASTE
// LOCK, AND BY THE TURN'S OWN RULE (hostChiefIdleRefusal): a message pasted a moment ago
// still reads as idle, and a close then would lose it. A chief that is not idle is a
// *hostChiefBusyError and nothing is closed, unless force; busy says whether there was
// one. unseen lets a window whose status the host does not report be closed without force.
func (s *Server) closeHostChiefWindow(ctx context.Context, closer agentCloser, owner int64, rec chiefpref.HostChief, force, unseen bool) (res mirror.AgentCloseResult, busy bool, err error) {
	mu := s.hostChiefPasteLock(owner)
	mu.Lock()
	defer mu.Unlock()
	as := s.ext.Mirror.AgentState(ctx, rec.Host, mirror.AgentSpawnSession, rec.Window)
	if as.Unknown == nil || !unseen {
		if no := hostChiefIdleRefusal(rec, as); no != nil {
			if busy = true; !force {
				why := no.Error()
				var ns *agentgateway.NotSent
				if errors.As(no, &ns) {
					why = ns.Why
				}
				return res, busy, &hostChiefBusyError{why}
			}
		}
	}
	res, err = closer.CloseAgent(ctx, rec.Host, mirror.AgentCloseReq{Session: mirror.AgentSpawnSession, Window: rec.Window, Key: rec.Session})
	return res, busy, err
}

// noPluginGateway is the plugin deliverer's gateway on a server with the chief
// on a host and no agent gateway: it resolves nothing, so a message for a
// chief that is not on a host stays queued (unresolved) as it would with no
// deliverer at all.
type noPluginGateway struct{}

func (noPluginGateway) Resolve(context.Context, agents.Agent) (agentgateway.Target, error) {
	return agentgateway.Target{}, errors.New("this server has no agent gateway (MUSTER_AGENT_GATEWAY)")
}

// hostChiefAway is why owner's chief on a host cannot take a question now
// ("" when it can, or its machine is connected and muster will start it):
// its machine is not connected. chief_ask then falls back to attention_ask,
// as with the chief off (the design's point 6).
func (s *Server) hostChiefAway(ctx context.Context, chief agents.Agent) string {
	if chief.Provisioned() {
		return ""
	}
	if !s.hostOnline(ctx, chief.RunsOnHost) {
		return "your owner's chief runs on " + chief.RunsOnHost + ", which is not connected now"
	}
	return ""
}

// putQuestionToHostChief is putQuestionToChief for a chief on a host: the
// question's turn is taken (MarkQuestionTurn: exactly once) and pasted into
// its window; when nothing was typed it is given back to the sweep.
func (s *Server) putQuestionToHostChief(ctx context.Context, chief agents.Agent, q attention.Ask, text string) string {
	if marked, err := s.ext.Attention.MarkQuestionTurn(ctx, q.ID); err != nil || !marked {
		return chiefQuestionLeft
	}
	err := s.hostChiefTurn(ctx, chief, text)
	if reason := agentgateway.Unsent(err); reason != "" {
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if uerr := s.ext.Attention.UnmarkQuestionTurn(bctx, q.ID); uerr != nil {
			s.logger.Printf("chief_ask: question %d: give its turn back: %v", q.ID, uerr)
		}
		s.logger.Printf("chief_ask: question %d: not pasted into the chief's window (%v); left for the sweep", q.ID, err)
		return chiefQuestionLeft
	}
	if err != nil {
		// It may have been typed, or the window can never take it
		// (errHostChiefTurnRefused): never put again; it expires unanswered.
		s.logger.Printf("chief_ask: question %d: not put again: %v", q.ID, err)
	}
	return chiefQuestionTurn
}

// renderChiefQuestionWithin is renderChiefQuestion no longer than max bytes
// RENDERED (a host chief's turn is a paste, bounded by mirror.MaxPaste): the
// routed message's body, then the question, is cut to fit, measured on the
// rendered turn, and ends with plugins.TruncatedNote.
func renderChiefQuestionWithin(q attention.Ask, where string, about *routedAbout, nonce string, max int) string {
	text := renderChiefQuestion(q, where, about, nonce)
	if len(text) <= max {
		return text
	}
	if about != nil {
		a := *about
		note := plugins.TruncatedNote(len(a.msg.Body))
		body := a.msg.Body
		a.msg.Body = fence.FitPrefix(body, func(b string) bool {
			c := a
			c.msg.Body = b + note
			return len(renderChiefQuestion(q, where, &c, nonce)) <= max
		}) + note
		about = &a
		if text = renderChiefQuestion(q, where, about, nonce); len(text) <= max {
			return text
		}
	}
	note := plugins.TruncatedNote(len(q.Question))
	question := q.Question
	q.Question = fence.FitPrefix(question, func(t string) bool {
		c := q
		c.Question = t + note
		return len(renderChiefQuestion(c, where, about, nonce)) <= max
	}) + note
	return renderChiefQuestion(q, where, about, nonce)
}

// --- the chat ------------------------------------------------------------------

// hostChiefViewPath is the Rendered view of rec's window.
func hostChiefViewPath(rec chiefpref.HostChief) string {
	return ui.MirrorRef{Host: rec.Host, Session: mirror.AgentSpawnSession, Window: rec.Window}.ViewPath()
}

// hostChiefChatHref is where agent a's chat opens when a is the viewer's own
// chief on a host with a window recorded: the Rendered view of that window
// (the design's point 5). "" otherwise — the chat opens as before.
func (s *Server) hostChiefChatHref(ctx context.Context, a agents.Agent) string {
	owner := requestOwner(ctx)
	if !s.hostChiefOn() || owner <= 0 || a.OwnerID != owner || a.Provisioned() || !agents.IsChiefName(a.Name) {
		return ""
	}
	rec, err := s.ext.ChiefHost.HostChief(ctx, owner)
	if err != nil || rec.Host != a.RunsOnHost || rec.Window == "" || rec.Refusal != "" {
		return ""
	}
	return hostChiefViewPath(rec)
}

// hostChiefWindowIs reports whether ref names chief's (a chief on a host)
// recorded window: home must not reopen the page the viewer is leaving.
func (s *Server) hostChiefWindowIs(ctx context.Context, chief agents.Agent, ref ui.MirrorRef) bool {
	if ref.Host == "" || ref.Host != chief.RunsOnHost || ref.Session != mirror.AgentSpawnSession {
		return false
	}
	rec, err := s.ext.ChiefHost.HostChief(ctx, chief.OwnerID)
	return err == nil && rec.Window != "" && ref.Window == rec.Window
}

// --- always on -----------------------------------------------------------------

// Where reconcileHostChief left owner's chief (logged; asserted by tests).
const (
	hostChiefOff        = "off"
	hostChiefNone       = "none"
	hostChiefOffline    = "offline"
	hostChiefUp         = "up"
	hostChiefWaiting    = "gone, within the grace"
	hostChiefBackingOff = "gone, backing off"
	hostChiefRestarted  = "restarted"
	hostChiefNotStarted = "not started"
)

// hostChiefListing is the listing hook's half for the host chief: one listing
// of owner's host reconciles owner's chief when it is recorded there.
func (s *Server) hostChiefListing(ctx context.Context, owner int64, host string) {
	if !s.hostChiefOn() || owner <= 0 {
		return
	}
	rec, err := s.ext.ChiefHost.HostChief(s.hostDispatchPrincipal(ctx, owner), owner)
	if err != nil || rec.Host != host {
		return
	}
	s.reconcileHostChief(ctx, owner)
}

// RunHostChiefSweep reconciles every owner's host chief every interval (a
// host sends a listing only when it changes, so a chief whose restart waits
// out its delay is looked at again here). Returns at once without the opt-in.
func (s *Server) RunHostChiefSweep(ctx context.Context, interval time.Duration) {
	if !s.hostChiefOn() {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.sweepHostChiefs(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// sweepHostChiefs is one sweep.
func (s *Server) sweepHostChiefs(ctx context.Context) {
	owners, err := s.ext.ChiefHost.HostChiefs(authz.System(ctx))
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			s.logger.Printf("chief: host chief sweep: %v", err)
		}
		return
	}
	for owner := range owners {
		s.reconcileHostChief(ctx, owner)
	}
}

// reconcileHostChief is THE reconciler of owner's chief on a host, returning
// where it left it: follow a /clear in its window; when it is up and idle,
// retry the turns queued for it; when it has not been up for
// hostChiefGoneGrace, start it again (restartHostChief).
func (s *Server) reconcileHostChief(ctx context.Context, owner int64) string {
	if !s.hostChiefOn() || owner <= 0 {
		return hostChiefOff
	}
	pctx := s.hostDispatchPrincipal(ctx, owner)
	rec, err := s.ext.ChiefHost.HostChief(pctx, owner)
	if err != nil || rec.Host == "" || rec.SpawnID <= 0 {
		return hostChiefNone
	}
	v, online := s.officerHostView(pctx, rec.Host)
	if !online {
		// Its windows cannot be seen: nothing is decided (fail blind).
		return hostChiefOffline
	}
	if s.followHostChiefSession(pctx, owner, rec, v.Windows) {
		rec, _ = s.ext.ChiefHost.HostChief(pctx, owner)
	}
	now := s.now()
	o := s.hostChiefOwner(owner)
	if hostSpawnUp(hostChiefSpawnRow(rec), v.Windows, now) {
		s.hostChief.mu.Lock()
		o.goneSince = time.Time{}
		if rec.Window != "" && now.Sub(rec.SpawnedAt) >= hostChiefStable {
			o.streak = 0
		}
		s.hostChief.mu.Unlock()
		s.retryHostChiefTurns(pctx, owner, rec)
		return hostChiefUp
	}
	s.hostChief.mu.Lock()
	if o.spawn != rec.SpawnID || o.goneSince.IsZero() {
		o.spawn, o.goneSince = rec.SpawnID, now
	}
	gone := now.Sub(o.goneSince)
	s.hostChief.mu.Unlock()
	if gone < hostChiefGoneGrace {
		return hostChiefWaiting
	}
	return s.restartHostChief(ctx, owner, rec, false)
}

// followHostChiefSession re-records the chief's conversation when its
// RECORDED window now runs another one (a /clear in it, or its CLI
// restarted there; or the first, of a runtime that names it late), reporting whether it moved: the window is muster's
// record, and whatever conversation runs in it IS the chief, as a host
// officer instance's (followHostSpawnSession). Without it a /clear would
// leave the chief's tools bound to a conversation that is gone, and every
// turn refused as "another conversation".
func (s *Server) followHostChiefSession(ctx context.Context, owner int64, rec chiefpref.HostChief, windows []mirror.Window) bool {
	if rec.Refusal != "" {
		return false
	}
	now := movedSession(hostChiefSpawnRow(rec), windows)
	if now == "" {
		return false
	}
	moved, err := s.ext.ChiefHost.RecordChiefSpawnSession(ctx, owner, rec.SpawnID, rec.Host, rec.Window, now)
	if err != nil {
		s.logger.Printf("chief: owner %d: re-record the chief's conversation: %v", owner, err)
		return false
	}
	if moved {
		s.logger.Printf("chief: owner %d: the chief's window %s on %s now runs another conversation (%s); following it", owner, rec.Window, rec.Host, now)
	}
	return moved
}

// retryHostChiefTurns retries owner's queued plugin messages while the chief's
// window is idle (the queued half of "pasted while idle, queued otherwise").
// A session's question is retried by the attention sweep (putDueQuestions).
func (s *Server) retryHostChiefTurns(ctx context.Context, owner int64, rec chiefpref.HostChief) {
	if rec.Window == "" || rec.Session == "" {
		return
	}
	if hostChiefIdleRefusal(rec, s.ext.Mirror.AgentState(ctx, rec.Host, mirror.AgentSpawnSession, rec.Window)) != nil {
		return
	}
	// With the chief off there is no chief to deliver to: retrying would only
	// count an attempt (no_chief) on the oldest message at every sweep.
	if on, err := s.chiefOnFor(ctx, owner); err != nil || !on {
		return
	}
	s.retryQueuedForOwner(ctx, owner)
}

// restartHostChief starts owner's chief on its host again — a new chief spawn
// (startHostChief) — under the owner's switch lock, when record rec is still
// the record and still not up, the chief is on, its row runs on that host and
// the host can start it; and, unless the owner asked (chief_restart), only
// once hostChiefRestartDelay has passed since the last spawn.
func (s *Server) restartHostChief(ctx context.Context, owner int64, rec chiefpref.HostChief, asked bool) string {
	mu := s.chiefSwitchLock(owner)
	mu.Lock()
	defer mu.Unlock()
	pctx := s.hostDispatchPrincipal(ctx, owner)
	cur, err := s.ext.ChiefHost.HostChief(pctx, owner)
	if err != nil || cur.SpawnID != rec.SpawnID || cur.Host != rec.Host {
		return hostChiefNotStarted + ": its record moved on"
	}
	if on, err := s.chiefOnFor(pctx, owner); err != nil || !on {
		return hostChiefNotStarted + ": the chief is off"
	}
	a, err := s.ext.Agents.GetByName(pctx, agents.ChiefNameFor(owner))
	if err != nil || a.OwnerID != owner || a.RunsOnHost != cur.Host {
		return hostChiefNotStarted + ": its row does not run on " + cur.Host
	}
	v, online := s.officerHostView(pctx, cur.Host)
	if why := hostChiefReadyRefusal(v, mirror.SpawnRuntimeOr(cur.Runtime), online); why != "" {
		return hostChiefNotStarted + ": " + cur.Host + ": " + why
	}
	o := s.hostChiefOwner(owner)
	now := s.now()
	if !asked {
		// 🔴 NO RESTART LOOP: a restart waits hostChiefRestartDelay after the
		// last spawn, measured from the RECORD (a restarted server waits it
		// too), doubling with each restart in a row.
		s.hostChief.mu.Lock()
		delay := hostChiefRestartDelay(o.streak)
		s.hostChief.mu.Unlock()
		if wait := delay - now.Sub(cur.SpawnedAt); wait > 0 {
			return hostChiefBackingOff
		}
		// The spawn about to be replaced must be not up NOW, by the same rule
		// (a reply or a listing may have arrived since).
		if hostSpawnUp(hostChiefSpawnRow(cur), v.Windows, now) {
			return hostChiefUp
		}
	}
	next, err := s.startHostChief(pctx, owner, cur.Host, mirror.SpawnRuntimeOr(cur.Runtime))
	if err != nil {
		s.logger.Printf("chief: owner %d: restart on %s: %v", owner, cur.Host, err)
		return hostChiefNotStarted + ": " + err.Error()
	}
	s.hostChief.mu.Lock()
	o.streak++
	o.spawn, o.goneSince = next.SpawnID, time.Time{}
	s.hostChief.mu.Unlock()
	why := "its window was gone"
	if asked {
		why = "chief_restart"
	}
	s.logger.Printf("chief: owner %d: the chief restarted on %s (%s; spawn %d replaces %d)", owner, cur.Host, why, next.SpawnID, cur.SpawnID)
	s.agentChangedFor(owner, a.Name)
	return hostChiefRestarted
}

// hostChiefSpawnSent records that owner's chief spawn id was sent to host by
// this process, so a reply that arrives after a newer spawn replaced it can
// be recognised as the chief's and its window closed (hostChiefSpawnWasSent).
func (s *Server) hostChiefSpawnSent(owner, id int64, host, cli string) {
	st := &s.hostChief
	st.mu.Lock()
	defer st.mu.Unlock()
	now := s.now()
	if st.sent == nil {
		st.sent = map[int64]map[int64]hostChiefSent{}
	}
	// 🔴 BOUNDED: a spawn that never answered is forgotten once it is older
	// than hostChiefSentKept (evicted here, on every send, for every owner).
	for o, ids := range st.sent {
		for i, e := range ids {
			if now.Sub(e.at) > hostChiefSentKept {
				delete(ids, i)
			}
		}
		if len(ids) == 0 {
			delete(st.sent, o)
		}
	}
	if st.sent[owner] == nil {
		st.sent[owner] = map[int64]hostChiefSent{}
	}
	st.sent[owner][id] = hostChiefSent{host: host, cli: cli, at: now}
}

// hostChiefSent is one chief spawn this process sent: to which host, as what, when.
type hostChiefSent struct {
	host, cli string
	at        time.Time
}

// hostChiefSentKept is how long a sent chief spawn is remembered without a
// reply: the pending countdown (the server's wait and its slack) plus the
// reconciler's grace. A reply later than that, or after this process
// restarted, finds nothing, and its window is left (it holds no chief tools:
// the binding is the record's).
const hostChiefSentKept = hostPendingCountdown + hostChiefGoneGrace

// hostChiefSpawnWasSent is what owner's chief spawn id was sent to host as by
// this process, "" when it was not; forget, when set, forgets it (its window or refusal
// arrived: a spawn is answered once).
func (s *Server) hostChiefSpawnWasSent(owner, id int64, host string, forget bool) string {
	st := &s.hostChief
	st.mu.Lock()
	defer st.mu.Unlock()
	e, ok := st.sent[owner][id]
	if ok && s.now().Sub(e.at) > hostChiefSentKept {
		delete(st.sent[owner], id)
		return ""
	}
	if !ok || e.host != host {
		// Another host's word about it changes nothing.
		return ""
	}
	if forget {
		delete(st.sent[owner], id)
	}
	return e.cli
}

// closeReplacedChiefWindow closes the window a REPLACED chief spawn's late
// reply names (a restart, or chief_restart with force, sent a newer spawn
// while it was still awaited): no record binds it, and left open it would be
// a second chief window with nothing to close it. agent-close names the
// conversation the reply gave; in the background (a close may wait out its
// grace).
func (s *Server) closeReplacedChiefWindow(ctx context.Context, owner int64, host, cli string, m mirror.Msg) {
	w, err := lateSpawnWindow(cli, m)
	if err != nil || w.Window == "" {
		return
	}
	closer, ok := s.ext.Mirror.(agentCloser)
	if w.AgentSession == "" {
		// A host closes a window by the conversation it runs. It is no chief's.
		s.logger.Printf("chief: owner %d: spawn %d (replaced) started window %s on %s, which names no conversation yet, so muster cannot close it", owner, m.Dispatch, w.Window, host)
		return
	}
	if !ok {
		s.logger.Printf("chief: owner %d: spawn %d (replaced) started window %s on %s, and this muster cannot close it", owner, m.Dispatch, w.Window, host)
		return
	}
	req := mirror.AgentCloseReq{Session: mirror.AgentSpawnSession, Window: w.Window, Key: mirror.SpawnSessionKey(cli, w.AgentSession)}
	cctx, end := s.streamContext(context.WithoutCancel(ctx))
	safeGo(s.logger, "host chief close replaced", func() {
		defer end()
		if _, err := closer.CloseAgent(cctx, host, req); err != nil {
			s.logger.Printf("chief: owner %d: close window %s of replaced spawn %d on %s: %v", owner, w.Window, m.Dispatch, host, err)
			return
		}
		s.logger.Printf("chief: owner %d: closed window %s on %s: spawn %d was replaced before it answered", owner, w.Window, host, m.Dispatch)
	})
}

// --- chief_restart -----------------------------------------------------------------

// toolChiefRestartOnHost is chief_restart for owner's chief on a host (the
// design's point 8): its window is closed (agent-close, naming the recorded
// conversation) and the reconciler's restart starts a new one at once. Refused
// while the chief is mid-turn unless force — as the container's restart —
// and when its machine is not connected or cannot close windows.
func (s *Server) toolChiefRestartOnHost(ctx context.Context, owner int64, chief agents.Agent, force bool) string {
	if !s.hostChiefOn() {
		return toolErr("%s", hostChiefOffRefusal)
	}
	pctx := s.hostDispatchPrincipal(ctx, owner)
	rec, err := s.ext.ChiefHost.HostChief(pctx, owner)
	if err != nil {
		return toolErr("the chief's spawn could not be read; nothing was restarted")
	}
	if rec.Host == "" || rec.Host != chief.RunsOnHost || rec.SpawnID <= 0 {
		return toolErr("your owner's chief %s has no spawn recorded on %s; choose its machine under Account → Chief; nothing was restarted", chief.Name, chief.RunsOnHost)
	}
	v, online := s.officerHostView(pctx, rec.Host)
	if !online {
		return toolErr("your owner's chief runs on %s, which is not connected; nothing was restarted — muster starts it when the machine is back", rec.Host)
	}
	// 🔴 A SPAWN STILL AWAITED (no window, no refusal, inside the countdown)
	// may yet start: restarting now would leave that window running beside
	// the new one. Refused unless force; with force, a late reply for it
	// closes its window (applyChiefSpawnReply).
	if !force && rec.Window == "" && rec.Refusal == "" && s.now().Sub(rec.SpawnedAt) < hostPendingCountdown {
		return toolErr("your owner's chief %s is still starting on %s (spawn %d, no window yet); nothing was restarted — retry once it is up, "+
			"or pass force:true", chief.Name, rec.Host, rec.SpawnID)
	}
	out := map[string]any{"agent_id": chief.ID, "agent": chief.Name, "host": rec.Host, "before": map[string]any{"spawn": rec.SpawnID, "window": rec.Window}}
	if w, listed := hostSpawnWindow(hostChiefSpawnRow(rec), v.Windows); listed && rec.Refusal == "" && rec.Window != "" {
		closer, ok := s.ext.Mirror.(agentCloser)
		if !ok || !v.AgentClose {
			return toolErr("%s's muster-mirror does not close windows (update muster there); nothing was restarted", rec.Host)
		}
		closing := rec
		closing.Window = w.ID
		res, busy, err := s.closeHostChiefWindow(pctx, closer, owner, closing, force, true)
		var no *hostChiefBusyError
		if errors.As(err, &no) {
			return toolErr("the chief %s is mid-turn in its window %s on %s, or about to be (%s); nothing was restarted — retry when it is idle, or pass "+
				"force:true to close its window anyway", chief.Name, rec.Window, rec.Host, no.why)
		}
		if err != nil {
			s.logger.Printf("chief_restart: owner %d: close the chief's window %s on %s: %v", owner, rec.Window, rec.Host, err)
			return toolErr("the chief's window %s on %s could not be closed (%v); nothing was restarted", rec.Window, rec.Host, err)
		}
		out["closed"] = map[string]any{"window": w.ID, "graceful": res.Graceful}
		if busy {
			out["forced"] = true
		}
	}
	switch got := s.restartHostChief(ctx, owner, rec, true); got {
	case hostChiefRestarted:
		next, _ := s.ext.ChiefHost.HostChief(pctx, owner)
		out["restarted"] = true
		out["after"] = map[string]any{"spawn": next.SpawnID}
		out["note"] = "muster asked " + rec.Host + " to start the chief in a new window, with a new conversation; it is listed once the host answers"
		s.logger.Printf("chief_restart: owner %d: the chief on %s restarted (spawn %d)", owner, rec.Host, next.SpawnID)
		return toolJSON(out)
	default:
		return toolErr("the chief's window was closed, but it was not started again (%s); muster tries again when its machine can start it", got)
	}
}
