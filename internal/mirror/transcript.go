package mirror

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/ZacxDev/muster/internal/metrics"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/telemetry"
)

// THE RENDERED VIEW's server half (tunnel v2): a transcript stream per open
// view, and pasting a message into a Claude pane.
//
// 🔴 NOTHING HERE IS PERSISTED. A transcript batch passes from the host's
// connection to the one browser socket that asked for it, through a bounded
// buffer, and is gone: no table, no cache, no copy on another owner's path. The
// hub is in-memory by design (see Hub), and the transcript is the host's file,
// read on the host, for as long as somebody is looking at it.
//
// 🔴 OWNER-SCOPED EXACTLY LIKE A TERMINAL: every entry point looks the host up
// by (owner, host), so another owner's host answers ErrHostOffline, the same
// as a host that does not exist.

var (
	// ErrNoRenderedView: the host speaks tunnel v1, which carries no transcript.
	ErrNoRenderedView = errors.New("mirror: this host's muster-mirror predates the rendered view (tunnel v1); upgrade it, or use the Terminal")
	// ErrNotClaude: the host does not report Claude Code in the session's pane.
	ErrNotClaude = errors.New("mirror: the host reports no Claude Code session in this tmux session's pane")
	// ErrTooManyWatches: the host already has MaxWatchesPerHost views open.
	ErrTooManyWatches = fmt.Errorf("mirror: this host already has %d rendered views open; close one first — a view left open in another tab or window may hold one: close that window", MaxWatchesPerHost)
	// ErrViewOverrun: the browser fell streamBuffer batches behind a view.
	ErrViewOverrun = errors.New("mirror: the transcript arrived faster than the browser read it; reconnect to resume")
	// ErrPasteTimeout: the host did not confirm a paste in time.
	ErrPasteTimeout = errors.New("mirror: the host did not confirm the message in time")
	// ErrPasteRefused wraps the host's own reason for refusing a paste.
	ErrPasteRefused = errors.New("mirror: the host refused the message")
	// ErrPanePasteUnsupported: the session's pane does not run Claude Code and
	// the host's muster-mirror predates pasting into any other pane.
	ErrPanePasteUnsupported = errors.New("mirror: this host's muster-mirror can only send to a Claude Code pane; upgrade it to send into this session, or use the Interactive terminal")
	// ErrBadPaste: a message SanitizePaste refuses (empty, oversized, or
	// carrying a control character).
	ErrBadPaste = errors.New("mirror: the message cannot be pasted")
)

// pasteTimeout bounds how long a paste waits for the host's confirmation.
const pasteTimeout = 15 * time.Second

// watch is one open transcript stream: the batches the host sent and the
// browser has not read yet.
type watch struct {
	out  chan Msg
	done chan struct{}
	once sync.Once
	err  error
	// firstBytes is the first batch's size as it was read off the tunnel: its
	// open span's
	// mirror.first_batch_bytes.
	firstBytes atomic.Int64
}

func (w *watch) finish(err error) {
	w.once.Do(func() {
		w.err = err
		close(w.done)
	})
}

// deliverEvents hands one events message to its watch, or ends the watch with
// ErrViewOverrun when the browser has fallen streamBuffer batches behind — never
// blocking the host's read loop, which serves every stream on the host.
func (hc *hostConn) deliverEvents(m Msg, size int) {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	w := hc.watches[m.ID]
	if w == nil {
		return
	}
	w.firstBytes.CompareAndSwap(0, int64(size))
	select {
	case w.out <- m:
	default:
		w.finish(ErrViewOverrun)
	}
}

func (hc *hostConn) pasted(id uint32, why, refusal string) {
	hc.mu.Lock()
	ch := hc.pastes[id]
	delete(hc.pastes, id)
	hc.mu.Unlock()
	if ch == nil {
		return
	}
	if why != "" {
		// The host posted an opencode message and heard no answer: it MAY
		// have been admitted. That is unconfirmed, never "not sent".
		if refusal == PasteRefusalOpenCodeUnconfirmed {
			ch <- unconfirmed{errors.New(why)}
			return
		}
		// The host's refusal, of the kind it named. A kind muster does not
		// know (an older host's) is a plain refusal (PasteGuardRefusal "").
		ch <- &PasteRefusedError{Why: why, Refusal: refusal}
		return
	}
	ch <- nil
}

// ErrCodexNoSend: muster does not send a rendered-view message to Codex
// (RuntimeSpec.NoSend). Nothing reached the host.
var ErrCodexNoSend = errors.New("mirror: muster does not send to Codex from the rendered view")

// PasteRefusedError is ErrPasteRefused with the host's reason (Why, its prose,
// never parsed) and the kind it named (Refusal, a PasteRefusal* or "").
//
// Cause is set when MUSTER refused it, before anything was sent (the Claude
// prompt guard's server half: ErrClaudeWaiting); nil for a refusal the host
// itself sent.
type PasteRefusedError struct {
	Why     string
	Refusal string
	Cause   error
}

func (e *PasteRefusedError) Error() string {
	if e.Cause != nil {
		return e.Cause.Error() + ": " + e.Why
	}
	return ErrPasteRefused.Error() + ": " + e.Why
}

func (e *PasteRefusedError) Unwrap() []error {
	if e.Cause != nil {
		return []error{ErrPasteRefused, e.Cause}
	}
	return []error{ErrPasteRefused}
}

// PasteGuardRefusal is the host's paste-guard refusal err carries (one of the
// PasteRefusal* kinds), or "" when it is not one.
func PasteGuardRefusal(err error) string {
	var pr *PasteRefusedError
	if !errors.As(err, &pr) {
		return ""
	}
	switch pr.Refusal {
	case PasteRefusalMultiplexer, PasteRefusalUnchecked, PasteRefusalOpenCode, PasteRefusalCodex,
		PasteRefusalOpenCodeOff, PasteRefusalOpenCodeUnbound, PasteRefusalOpenCodeNotIdle,
		PasteRefusalOpenCodeSlash, PasteRefusalOpenCodeGone, PasteRefusalOpenCodeConflict, PasteRefusalOpenCodeMoved:
		return pr.Refusal
	}
	return ""
}

// lookupClaude is owner's host serving (session, window) as a Claude pane over
// v2 and the window id to send it (hostConn.target), or the refusal that says
// which of those it is not.
func (h *Hub) lookupClaude(owner int64, host, session, window string) (*hostConn, string, error) {
	h.mu.Lock()
	hc := h.hosts[hostKey{owner, host}]
	h.mu.Unlock()
	if hc == nil {
		return nil, "", fmt.Errorf("%w (host %q)", ErrHostOffline, host)
	}
	id, claude, err := hc.target(session, window)
	switch {
	case err != nil:
		return nil, "", err
	case hc.version < 2:
		return nil, "", fmt.Errorf("%w (host %q)", ErrNoRenderedView, host)
	case !claude:
		return nil, "", fmt.Errorf("%w (host %q, session %q)", ErrNotClaude, host, session)
	}
	return hc, id, nil
}

// lookupAgent is lookupClaude for a PasteClaude send: the window's agent
// pane, of a runtime muster sends to (Caps.Send: Claude Code).
func (h *Hub) lookupAgent(owner int64, host, session, window string) (*hostConn, string, error) {
	h.mu.Lock()
	hc := h.hosts[hostKey{owner, host}]
	h.mu.Unlock()
	if hc == nil {
		return nil, "", fmt.Errorf("%w (host %q)", ErrHostOffline, host)
	}
	id, runtime, err := hc.targetRuntime(session, window)
	r, known := LookupRuntime(runtime)
	switch {
	case err != nil:
		return nil, "", err
	case hc.version < 2:
		return nil, "", fmt.Errorf("%w (host %q)", ErrNoRenderedView, host)
	case known && r.Caps.Send:
		// A gated-send runtime's switch and binding are PasteWindow's
		// (gatedSendCheck), which say which it is.
		return hc, id, nil
	case known && r.NoSend != nil:
		return nil, "", r.NoSend()
	}
	return nil, "", fmt.Errorf("%w (host %q, session %q)", ErrNotClaude, host, session)
}

// lookupRendered is lookupClaude for a RENDERED VIEW, which an opencode
// window has too once its host names its session (Window.AgentSession).
// Everything that SENDS stays on lookupClaude.
func (h *Hub) lookupRendered(owner int64, host, session, window string) (*hostConn, string, error) {
	h.mu.Lock()
	hc := h.hosts[hostKey{owner, host}]
	h.mu.Unlock()
	if hc == nil {
		return nil, "", fmt.Errorf("%w (host %q)", ErrHostOffline, host)
	}
	id, runtime, err := hc.targetRuntime(session, window)
	r, known := LookupRuntime(runtime)
	switch {
	case err != nil:
		return nil, "", err
	case hc.version < 2:
		return nil, "", fmt.Errorf("%w (host %q)", ErrNoRenderedView, host)
	case known && r.HasView(hc.agentSession(session, id)):
		return hc, id, nil
	}
	return nil, "", fmt.Errorf("%w (host %q, session %q)", ErrNotClaude, host, session)
}

// Watch streams owner's host's session's Claude Code transcript to out until ctx
// ends (nil), the host ends it, or the connection drops. gen and offset ask to
// RESUME (the browser reconnecting with what it already drew); the host honours
// them only when gen is still the session's transcript, and otherwise starts
// with a Reset backfill.
//
// Each batch out receives is an events Msg exactly as the host sent it
// (bounded by MaxBatchEvents / MaxBatchBytes, every field capped by
// cctranscript). An out error ends the watch.
func (h *Hub) Watch(ctx context.Context, owner int64, host, session, gen string, offset int64, out func(Msg) error) error {
	return h.WatchWindow(ctx, owner, host, session, "", gen, offset, out)
}

// WatchWindow is Watch on one WINDOW of the session (its tmux window id), or —
// window == "" — on the session's active window: the transcript of the Claude
// Code session running in THAT window's pane.
//
// An opencode window's view is the same stream, its Gen the conversation's
// id.
func (h *Hub) WatchWindow(ctx context.Context, owner int64, host, session, window, gen string, offset int64, out func(Msg) error) (err error) {
	// The view's whole stream, and why it ended (trace.go).
	// The watch's OPEN, and why it failed if it did: the span ends at the
	// first batch (firstAnswer), so a view open for hours grows no trace. How
	// the stream ENDED is the socket's own close span (internal/api).
	ctx, life := telemetry.Start(ctx, "mirror.watch", attribute.Bool("mirror.resume", gen != "" && offset > 0))
	lifeEnded := false
	defer func() {
		if !lifeEnded {
			telemetry.End(life, streamReason(ctx, err))
		}
	}()
	hc, windowID, err := h.lookupRendered(owner, host, session, window)
	if err != nil {
		return err
	}
	if offset < 0 {
		offset = 0
	}
	hc.mu.Lock()
	if len(hc.watches) >= MaxWatchesPerHost {
		hc.mu.Unlock()
		return fmt.Errorf("%w (host %q)", ErrTooManyWatches, host)
	}
	hc.next++
	id := hc.next
	w := &watch{out: make(chan Msg, streamBuffer), done: make(chan struct{})}
	hc.watches[id] = w
	hc.mu.Unlock()
	defer func() {
		hc.mu.Lock()
		delete(hc.watches, id)
		hc.mu.Unlock()
	}()

	// The open's round trip: the watch written to the first batch read. The
	// host's spans for the watch are this span's children (writeJSON).
	fctx, first := telemetry.Start(ctx, "mirror.watch.first_batch")
	sent, gotFirst := time.Now(), false
	deliver := func(m Msg) error {
		if !gotFirst {
			gotFirst = true
			// What the first batch cost to bring here, and over what link:
			// sizes, counts and the link's round trip — never its text.
			attrs := []attribute.KeyValue{attribute.Int64("mirror.first_batch_bytes", w.firstBytes.Load()),
				attribute.Int("mirror.first_batch_events", len(m.Events))}
			// mirror.host_rtt_ms is the last keepalive round trip, which
			// includes the server read loop's delay in reading the pong
			// (hostConn.rtt) — an upper bound on the network's.
			if rtt := hc.rtt.Load(); rtt > 0 {
				attrs = append(attrs, attribute.Float64("mirror.host_rtt_ms", float64(rtt)/float64(time.Millisecond)))
			}
			first.SetAttributes(attrs...)
			life.SetAttributes(attrs...)
			firstAnswer(first, "watch", openStatsOf(ctx), sent)
			telemetry.End(life, telemetry.ReasonOK)
			lifeEnded = true
		}
		return out(m)
	}
	defer func() {
		if !gotFirst {
			reason := streamReason(ctx, err)
			metrics.MirrorHubRoundTrip.WithLabelValues("watch", reason).Observe(time.Since(sent).Seconds())
			telemetry.End(first, reason)
		}
	}()
	if err := writeJSON(fctx, hc.ws, Msg{Type: TypeWatch, ID: id, Session: session, Window: windowID, Gen: gen, Offset: offset}); err != nil {
		return fmt.Errorf("mirror: ask the host to stream the transcript: %w", err)
	}
	defer func() { _ = writeJSON(hc.ctx, hc.ws, Msg{Type: TypeClose, ID: id}) }()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-w.done:
			// Batches the host sent before it ended the stream are still owed.
			for {
				select {
				case m := <-w.out:
					if err := deliver(m); err != nil {
						return err
					}
				default:
					return w.err
				}
			}
		case m := <-w.out:
			if err := deliver(m); err != nil {
				return err
			}
		}
	}
}

// PasteTarget is WHICH pane of a session a paste may land in.
type PasteTarget int

const (
	// PasteClaude: only a pane the host resolves as Claude Code — the rendered
	// view's composer. A session whose pane runs anything else is refused, on
	// muster and again on the host: a prompt written for Claude must never be
	// typed into a shell.
	PasteClaude PasteTarget = iota
	// PasteActivePane: the session's active pane, whatever runs in it — the
	// Terminal view's composer, where the person is looking at that pane.
	PasteActivePane
)

// lookupPaste is owner's host for a paste into (session, window) at target, the
// window id to send it, and whether to ask the host for the active pane
// (Msg.AnyPane) — or the refusal.
//
// An older muster-mirror (no Msg.PanePaste) is never sent AnyPane: for a
// session it reports as Claude Code its Claude-only paste reaches the very pane
// PasteActivePane means, so that is used; for any other session the answer is
// ErrPanePasteUnsupported, here, without asking the host.
func (h *Hub) lookupPaste(owner int64, host, session, window string, target PasteTarget) (*hostConn, string, bool, error) {
	if target != PasteActivePane {
		hc, id, err := h.lookupAgent(owner, host, session, window)
		return hc, id, false, err
	}
	h.mu.Lock()
	hc := h.hosts[hostKey{owner, host}]
	h.mu.Unlock()
	if hc == nil {
		return nil, "", false, fmt.Errorf("%w (host %q)", ErrHostOffline, host)
	}
	id, claude, err := hc.target(session, window)
	switch {
	case err != nil:
		return nil, "", false, err
	case !hc.interactive:
		// Before "can it paste into this pane": a read-only host's answer is
		// that it is read-only, not that it wants upgrading.
		return nil, "", false, fmt.Errorf("%w (host %q)", ErrInteractiveRefused, host)
	case hc.panePaste:
		return hc, id, true, nil
	case hc.version >= 2 && claude:
		return hc, id, false, nil
	}
	return nil, "", false, fmt.Errorf("%w (host %q, session %q)", ErrPanePasteUnsupported, host, session)
}

// Paste types text into a pane of owner's host's session and presses Enter —
// the way ccd hands a provisioned agent a prompt (a bracketed paste, then
// Enter) — and waits for the host to confirm it. target says which pane it may
// be (PasteTarget).
//
// 🔴 IT IS A WRITE INTO THE OPERATOR'S SESSION, SO IT IS REFUSED UNLESS THE
// REQUEST'S SIGN-IN IS FRESH (internal/stepup) AND THE HOST ADVERTISED
// -interactive — both here, whatever the caller (internal/api) already checked,
// and the host refuses a paste it did not opt into again.
func (h *Hub) Paste(ctx context.Context, owner int64, host, session, text string, target PasteTarget) error {
	return h.PasteWindow(ctx, owner, host, session, "", text, target)
}

// PasteWindow is Paste into one WINDOW of the session (its tmux window id), or
// — window == "" — into the session's active window.
//
// 🔴 A PASTE NEVER MOVES ANYONE'S WINDOW. The host pastes into a PANE id
// (tmux's paste-buffer -t %<n>), which needs no client and no current window,
// so a message can be sent to a window nobody is looking at.
//
// opts: ExpectTurn makes it a QUEUED paste, refused (ErrSuperseded) unless the
// window's turn is still the one it was decided on; ReportWindow reports the
// window id it resolved to.
func (h *Hub) PasteWindow(ctx context.Context, owner int64, host, session, window, text string, target PasteTarget, opts ...PasteOption) error {
	o := PasteOptionsOf(opts...)
	// 🔴 A FRESH SIGN-IN, checked HERE as well as by internal/api — the same
	// gate, on the same clock, as an interactive Attach (Service.Attach): a
	// paste types into the operator's session exactly as a keystroke does. A
	// context with no sign-in time is never fresh.
	if !stepup.Fresh(ctx, h.now()) {
		return ErrStepUpRequired
	}
	text, err := SanitizePaste(text)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadPaste, err)
	}
	hc, windowID, anyPane, err := h.lookupPaste(owner, host, session, window, target)
	if err != nil {
		return err
	}
	if !hc.interactive {
		return fmt.Errorf("%w (host %q)", ErrInteractiveRefused, host)
	}
	// 🔴 THE GATED SEND, SERVER HALF (opencode_send.go). Every paste muster
	// makes passes here, so Send, Send now, Queue, a routed message and any
	// later caller are refused for a window the host REPORTS as a gated-send
	// runtime (opencode) unless the host advertised that send AND reports the
	// window as one it sends to (launcher-bound) — before anything reaches it.
	// Only a Rendered-view send can be one: the Terminal composer's paste
	// (AnyPane) still meets the host's paste guard, which never types into
	// opencode.
	gated, since, agentSession, claudeSession := "", int64(0), "", ""
	if !anyPane {
		if err := hc.gatedSendCheck(session, windowID); err != nil {
			return err
		}
		// 🔴 ONLY THE SESSION THE MESSAGE WAS WRITTEN FOR (ShownSession;
		// session_pin.go), whatever the runtime: the send, or the queued
		// row, names the session it was written for, and the window must
		// hold that one NOW — an opencode pane's session the page showed, a
		// Claude Code window's session the row was queued in. Refused in
		// words — never superseded, so a queued row whose window moved on
		// (a restarted or cleared Claude Code, another opencode session)
		// fails visibly instead of waiting to land in another session.
		if err := hc.shownSessionRefusal(session, windowID, o.Shown); err != nil {
			return err
		}
		// 🔴 IDLE ONLY, and the paste carries the StatusSince it was decided
		// on, which the host checks again at the moment it posts. A QUEUED
		// paste (ExpectTurn) is SUPERSEDED, as on Claude Code: nothing was
		// sent, and the row is decided on again.
		if rt, st, s, as, _, ok := hc.gatedStatus(session, windowID); ok {
			// The session was checked just above (shownSessionRefusal: a
			// hand-opened pane's paste naming none goes nowhere).
			if st != StatusIdle || s <= 0 {
				if o.Expect != nil {
					return &SupersededError{Pasted: h.turn(owner, host, session, windowID).pasted}
				}
				return &OpenCodeNotIdleError{Status: st}
			}
			gated, since, agentSession = rt, s, as
		} else if hc.pastePinned(session, windowID) {
			// A Claude Code paste carries the session it was queued for —
			// which the check above has just required the list to name — for
			// a current host to check against the pane at the moment it types
			// (Msg.AgentSession). "" (a person's Send, an older row) names none.
			claudeSession = o.Shown
		}
	}
	// 🔴 THE CLAUDE PROMPT GUARD, SERVER HALF: a Claude Code window the host
	// REPORTS as waiting on the person (a permission prompt, a question) takes
	// no rendered-view paste. Enter there would answer the dialog — approve a
	// tool call with nobody watching. A person's Send is refused in words; a
	// QUEUED paste (ExpectTurn) is superseded, so it goes back to queued and the
	// queue holds it (its probe reads waiting as not idle) until the prompt
	// clears. A current muster-mirror checks again at the moment it types
	// (mirrorhost's claudeReady), which is what covers a prompt that opened
	// after the host's last report. 🔴 KEEP THIS HALF: for a host still on an
	// older muster-mirror, which has no check of its own, it is the ONLY
	// protection there is. The Terminal view's
	// composer (AnyPane) is the person typing into the pane they see, and is
	// not gated here.
	if !anyPane && hc.claudeWaiting(session, windowID) {
		if o.Expect != nil {
			return &SupersededError{Pasted: h.turn(owner, host, session, windowID).pasted}
		}
		return &PasteRefusedError{Why: ClaudeWaitingText, Refusal: PasteRefusalClaudeWaiting, Cause: ErrClaudeWaiting}
	}
	if o.Window != nil {
		*o.Window = windowID
	}
	// The window's status time NOW, before the paste is written: the turn
	// this paste starts is a status write newer than it (turns.go). Under
	// turnsMu, a queued paste is refused here if another paste got in first.
	held, err := h.beginPaste(owner, host, session, windowID, hc.statusSince(session, windowID), o.Expect)
	if err != nil {
		return err
	}
	err = h.pasteTo(ctx, hc, session, windowID, text, anyPane, gatedPaste{runtime: gated, since: since, agentSession: agentSession,
		messageID: OpenCodeMessageID(owner, o.Key), dispatch: o.Dispatch, claudeSession: claudeSession})
	// 🔴 A "PASTED, NOT SUBMITTED" LANDED: its text is in the input box, and the
	// next message would be pasted after it and submitted with it as one turn,
	// so it is recorded like a paste that may have reached the window.
	h.endPaste(owner, host, session, windowID, held, err == nil || errors.Is(err, ErrPasteUnconfirmed) || ClaudePastedRefusal(err))
	// The host's own idle check refused a gated send: nothing was sent. A
	// queued message is decided on again, as for the Claude prompt guard.
	if o.Expect != nil && gated != "" && GatedNotIdleRefusal(err) {
		return &SupersededError{Pasted: h.turn(owner, host, session, windowID).pasted}
	}
	if ClaudeWaitingRefusal(err) {
		// The host's half of the Claude prompt guard refused it: nothing was
		// typed. The window is held (backing off, guardHold) with the host's
		// reason, so the queue neither re-sends at every pass nor hides why;
		// a queued message is decided on again, as above.
		var pr *PasteRefusedError
		errors.As(err, &pr)
		h.guardHold(owner, host, session, windowID, pr.Why)
		if o.Expect != nil {
			return &SupersededError{Pasted: h.turn(owner, host, session, windowID).pasted}
		}
	}
	return err
}

// ErrClaudeWaiting is the cause of the hub's own Claude prompt guard refusal
// (a *PasteRefusedError with PasteRefusalClaudeWaiting): the host reports the
// window waiting on the person. Nothing was sent to the host.
var ErrClaudeWaiting = errors.New("mirror: muster did not send it: Claude Code is waiting on the person")

// ClaudeWaitingRefusal reports whether err is one of the Claude prompt guard's
// NOTHING-TYPED refusals — the hub's or the host's (PasteRefusalClaudeWaiting,
// PasteRefusalClaudeBox): a queued message is held on it, not failed.
func ClaudeWaitingRefusal(err error) bool {
	var pr *PasteRefusedError
	return errors.As(err, &pr) && (pr.Refusal == PasteRefusalClaudeWaiting || pr.Refusal == PasteRefusalClaudeBox)
}

// ClaudePastedRefusal reports whether err is the Claude prompt guard's
// "pasted, not submitted" (PasteRefusalClaudePasted): the text is in Claude
// Code's input box. It counts as landed — what follows it would be pasted
// after it — so the queue holds behind it and its Retry warns.
func ClaudePastedRefusal(err error) bool {
	var pr *PasteRefusedError
	return errors.As(err, &pr) && pr.Refusal == PasteRefusalClaudePasted
}

// claudeWaiting reports whether hc lists (session, window id) as a Claude Code
// window whose status is StatusWaiting. A window the host does not list with
// a status answers false: the host's half of the guard is then all there is.
func (hc *hostConn) claudeWaiting(session, id string) bool {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	for _, w := range hc.windows {
		if w.Session == session && w.ID == id && w.AgentRuntime() == RuntimeClaude {
			return w.Status == StatusWaiting
		}
	}
	return false
}

// PasteOption is an option of PasteWindow.
type PasteOption func(*PasteOptions)

// PasteOptions is what a list of PasteOptions asks for: Expect, the turn a
// queued paste was decided on (nil: a person's paste); Window, where to report
// the window id the paste resolved to (nil: nowhere).
type PasteOptions struct {
	Expect *Turn
	Window *string
	// Key is what a gated send's message id is derived from (MessageKey).
	Key string
	// Dispatch is the host dispatch the paste is for (ForDispatch), 0 none.
	Dispatch int64
	// Shown is the agent session the sender's view was showing for the
	// window (ShownSession), "" for none named.
	Shown string
}

// ShownSession names the agent session (Window.AgentSession) the sender's
// view was showing when the message was written — the composer's, or the one
// a queued row was stored with. A gated send goes only while the window shows
// exactly that session (ShownSessionCheck); "" names none.
func ShownSession(id string) PasteOption { return func(o *PasteOptions) { o.Shown = id } }

// PasteOptionsOf applies opts. A PasteWindow implementation reads its options
// through it (the hub, and internal/api's test fakes).
func PasteOptionsOf(opts ...PasteOption) PasteOptions {
	var o PasteOptions
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// Turn is the window's turn a queued message was decided on: the AgentState's
// Since and Pasted that the send queue read when it decided to send.
type Turn struct {
	Since, Pasted int64
}

// ExpectTurn makes the paste a QUEUED one, decided on turn t: the hub refuses
// it with ErrSuperseded — before anything reaches the host — when another
// paste into the window is in flight, or the window's Since or Pasted is no
// longer t's (another paste, or a status write, came between the decision and
// this paste). A person's own Send carries no turn and is never refused so.
func ExpectTurn(t Turn) PasteOption { return func(o *PasteOptions) { o.Expect = &t } }

// ReportWindow has PasteWindow write the window id it resolved to into dst
// (window "" being the session's active window), once it has resolved it.
func ReportWindow(dst *string) PasteOption { return func(o *PasteOptions) { o.Window = dst } }

// ErrSuperseded refuses a queued paste whose turn is no longer the one it was
// decided on (ExpectTurn). Nothing was sent to the host; the message can be
// queued again and decided on afresh. It is a *SupersededError.
var ErrSuperseded = errors.New("mirror: superseded by a newer turn: something else was pasted into the window (or its status changed) after this message was decided on, so it was not pasted")

// SupersededError is ErrSuperseded with the window's Pasted at the refusal:
// what the message must now wait behind.
type SupersededError struct {
	Pasted int64
}

func (e *SupersededError) Error() string { return ErrSuperseded.Error() }
func (e *SupersededError) Unwrap() error { return ErrSuperseded }

// agentSession is the AgentSession hc lists for (session, window id), "" for
// none.
func (hc *hostConn) agentSession(session, id string) string {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	for _, w := range hc.windows {
		if w.Session == session && w.ID == id {
			return w.AgentSession
		}
	}
	return ""
}

// statusSince is the StatusSince hc lists for (session, window id), 0 for none.
func (hc *hostConn) statusSince(session, id string) int64 {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	for _, w := range hc.windows {
		if w.Session == session && w.ID == id {
			return w.StatusSince
		}
	}
	return 0
}

// gatedPaste is what a gated send's paste carries (opencode_send.go): the
// runtime, the StatusSince decided on and the message id; zero for any other
// paste.
type gatedPaste struct {
	runtime   string
	since     int64
	messageID string
	// agentSession is the session the window list names for the window —
	// which ShownSessionCheck has just required to be the one the message was
	// written for, when one was named (Msg.AgentSession): the only one the
	// host may post to.
	agentSession string
	// dispatch is the paste's host dispatch (ForDispatch), stamped on the
	// message for the host's tag check; 0 for none.
	dispatch int64
	// claudeSession is, on a Claude Code paste (no runtime), the Claude
	// session the message was queued for — which the hub has just required
	// the window list to name — sent as Msg.AgentSession for the host's own
	// check against the pane; "" names none.
	claudeSession string
}

// GatedNotIdleRefusal reports whether err is a host's refusal of a gated send
// because the window was not idle when it checked (nothing was sent).
func GatedNotIdleRefusal(err error) bool {
	var pr *PasteRefusedError
	return errors.As(err, &pr) && pr.Refusal == PasteRefusalOpenCodeNotIdle
}

// pasteTo hands text to hc for (session, window id) and waits for the answer.
func (h *Hub) pasteTo(ctx context.Context, hc *hostConn, session, windowID, text string, anyPane bool, g gatedPaste) (err error) {
	ctx, done := hubOp(ctx, "paste")
	defer func() { done(err) }()
	hc.mu.Lock()
	hc.next++
	id := hc.next
	ch := make(chan error, 1)
	hc.pastes[id] = ch
	hc.mu.Unlock()
	defer func() {
		hc.mu.Lock()
		delete(hc.pastes, id)
		hc.mu.Unlock()
	}()
	m := Msg{Type: TypePaste, ID: id, Session: session, Window: windowID, Text: text, AnyPane: anyPane, Dispatch: g.dispatch}
	wait := pasteTimeout
	if r, ok := LookupRuntime(g.runtime); ok && r.GatedSend {
		m.Runtime, m.Since, m.MessageID, m.AgentSession, wait = r.Name, g.since, g.messageID, g.agentSession, r.PasteTimeout
	} else if g.claudeSession != "" {
		m.AgentSession = g.claudeSession
	}
	if err := writeJSON(ctx, hc.ws, m); err != nil {
		return fmt.Errorf("mirror: send the message to the host: %w", err)
	}
	// From here the host has the message: an answer that never comes is
	// UNCONFIRMED (ErrPasteUnconfirmed), not "not sent" — it may have landed.
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case err := <-ch:
		if errors.Is(err, ErrHostDisconnected) {
			return unconfirmed{err}
		}
		return err
	case <-ctx.Done():
		return unconfirmed{ctx.Err()}
	case <-t.C:
		return unconfirmed{ErrPasteTimeout}
	}
}
