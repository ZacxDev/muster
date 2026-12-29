package mirror

import (
	"context"
	"errors"
	"fmt"
	"github.com/ZacxDev/muster/internal/authz"
	"time"
)

// AGENT STATE: whether the Claude Code session in a mirrored window is busy,
// idle or waiting on the person, and SINCE WHEN — what the server-side send
// queue (internal/sendqueue) waits on before it sends a queued message.
//
// 🔴 IT COMES FROM THE HOST, NOT FROM A BROWSER. A per-window host that
// advertised Msg.StatusReport puts Claude Code's own session status on every
// window it lists (Window.Status), with the time Claude Code itself wrote it
// (Window.StatusSince: its sessions file's statusUpdatedAt), re-sent whenever
// either changes. Nothing here depends on a page being open, which is what lets
// a queued message be sent after the page that queued it has closed.
//
// 🔴 "SINCE" IS THE CLI'S OWN TIMESTAMP, ON THE HOST'S CLOCK. So a turn that
// starts and ends between two host refreshes still moves it — the status reads
// idle both times, and its time is newer. It is compared only with Pasted (also
// a host time); how long the window has been idle is measured from Observed, on
// muster's clock (turns.go).
//
// 🔴 UNKNOWN IS NOT IDLE. A host that never advertised StatusReport (an older
// muster-mirror, or a per-session one), a window whose pane is not Claude Code,
// a Claude pane whose status the host cannot read, and a status that comes
// WITHOUT its time are each UNKNOWN, with the reason — and the queue sends
// nothing to an unknown target.

var (
	// ErrNoStatusReport: the host's muster-mirror does not report whether
	// Claude Code is busy.
	ErrNoStatusReport = errors.New("mirror: this host's muster-mirror does not report whether Claude Code is busy (it predates the send queue), so nothing queued for it is sent; upgrade it, or send by hand")
	// ErrNoStatus: the window runs Claude Code and the host cannot read its
	// status (its sessions file is missing or names no status).
	ErrNoStatus = errors.New("mirror: the host cannot read whether this window's Claude Code session is busy, so nothing queued for it is sent")
	// ErrNoStatusSince: the host reports the status but not when Claude Code
	// wrote it (an older muster-mirror, or a Claude Code whose sessions file has
	// no statusUpdatedAt). Without it a turn cannot be told from no turn.
	ErrNoStatusSince = errors.New("mirror: the host does not report since when this window's Claude Code session has been idle, so nothing queued for it is sent; upgrade muster-mirror (or Claude Code), or send by hand")
)

// AgentState is what the hub knows of the agent session in one window.
type AgentState struct {
	// Runtime is the agent CLI in the window (Window.AgentRuntime):
	// RuntimeClaude, RuntimeOpenCode or RuntimeCodex — set whenever the hub knows it, ALSO
	// when Status is unknown. "" when the window runs no agent, or the hub
	// cannot say.
	Runtime string
	// Status is StatusBusy, StatusIdle or StatusWaiting; "" when unknown.
	Status string
	// Since is when Claude Code wrote Status (its statusUpdatedAt), in Unix
	// milliseconds ON THE HOST'S CLOCK. 0 when unknown.
	Since int64
	// TurnOver is, for a window that waits only on a question a finished turn left
	// (Codex; Pending.TurnOver), when that turn ended: a message to it goes as to one
	// idle since then. 0 otherwise.
	TurnOver int64
	// Observed is when the hub first saw this (Status, Since) pair (of a window with
	// TurnOver: idle since then), on MUSTER's clock: what an idle duration is measured
	// from.
	Observed time.Time
	// Pasted is the Since the window held at its latest paste through this
	// hub (a Send or a queued message), on the host's clock; 0 for none.
	Pasted int64
	// TurnError is how the window's latest turn ended, when it ended in an
	// error Claude Code wrote itself (Window.TurnError); nil otherwise, and
	// whenever Status is not idle.
	TurnError *TurnError
	// HostLimit is a usage limit the window's HOST reports for the window's account:
	// for all its Claude windows (Msg.HostLimit) on a Claude window, for the windows
	// that name it (Msg.AgentLimits) on another; nil otherwise.
	HostLimit *HostLimit
	// Session is the Claude Code session id of the conversation in the window
	// (Window.ClaudeSession), "" when the host does not say.
	Session string
	// Key is the session key of the conversation the window shows, whatever its
	// runtime (Window.SessionKey); "" when the host does not say.
	Key string
	// Unknown is why Status is unknown; nil when it is known.
	Unknown error

	// GuardHeld is, while the window is held by the Claude prompt guard's
	// backoff (turns.go guardHold), why — the host's refusal, in words — and
	// "" otherwise. The send queue sends nothing while it is set.
	GuardHeld string
}

// AgentState is the state of the agent session (Claude Code or opencode) in
// owner's host's (session, window) — window "" being the session's active
// window — or why it is unknown. Another owner's host answers ErrHostOffline,
// like a host that does not exist. A window that runs no agent answers
// ErrNotClaude, as it always did; an opencode window never does (its Runtime
// says which it is, and its status is read like Claude Code's).
func (h *Hub) AgentState(owner int64, host, session, window string) AgentState {
	h.mu.Lock()
	hc := h.hosts[hostKey{owner, host}]
	h.mu.Unlock()
	if hc == nil {
		return AgentState{Unknown: fmt.Errorf("%w (host %q)", ErrHostOffline, host)}
	}
	// 🔴 A HOST THAT REPORTS STATUS BUT HAS SENT NO WINDOW LIST HAS NOT BEEN
	// READ — not "every session gone". muster-mirror registers with an empty
	// listing when its first windows read fails (internal/mirrorhost's
	// connect), so judging the target against that empty list would call every
	// window gone (ErrSessionGone), which the chief-nudge sweep reads as moved
	// on. It is unknown until a list arrives. (An empty list that WAS read is
	// sent as no list too — Msg.Windows is omitempty — so a host with no tmux
	// windows at all is unknown here as well, never "gone".)
	hc.mu.Lock()
	unread := hc.statusReport && hc.windows == nil
	hc.mu.Unlock()
	if unread {
		return AgentState{Unknown: fmt.Errorf("%w (host %q has sent no window list)", ErrNoStatusReport, host)}
	}
	id, runtime, err := hc.targetRuntime(session, window)
	if err != nil {
		return AgentState{Unknown: err}
	}
	noStatus := ErrNoStatus
	hc.mu.Lock()
	defer hc.mu.Unlock()
	switch {
	case !hc.statusReport || hc.windows == nil:
		return AgentState{Runtime: runtime, Unknown: fmt.Errorf("%w (host %q)", ErrNoStatusReport, host)}
	case runtime == "":
		return AgentState{Unknown: fmt.Errorf("%w (host %q, session %q)", ErrNotClaude, host, session)}
	}
	for _, w := range hc.windows {
		if w.Session != session || w.ID != id {
			continue
		}
		switch {
		case w.Status == "":
			return AgentState{Runtime: runtime, Unknown: fmt.Errorf("%w (host %q, session %q)", noStatus, host, session)}
		case w.StatusSince <= 0:
			return AgentState{Runtime: runtime, Unknown: fmt.Errorf("%w (host %q, session %q)", ErrNoStatusSince, host, session)}
		}
		st := AgentState{Runtime: runtime, Status: w.Status, Since: w.StatusSince, TurnError: w.TurnError, Key: w.SessionKey()}
		st.HostLimit = limitOf(w, hc.agentLimits)
		if runtime == RuntimeClaude {
			st.HostLimit, st.Session = hc.hostLimit, w.ClaudeSession
		}
		t := h.turn(owner, host, session, id)
		status, since := w.turn()
		if status == StatusIdle && w.Status == StatusWaiting {
			st.TurnOver = since
		}
		if t.since == since && t.status == status {
			st.Observed = t.observed
		}
		st.Pasted = t.pasted
		st.GuardHeld = t.guardHeld(h.now())
		return st
	}
	return AgentState{Runtime: runtime, Unknown: fmt.Errorf("%w (host %q, session %q)", noStatus, host, session)}
}

// Shows reports whether the window shows the conversation keyed key.
func (a AgentState) Shows(key string) bool {
	return key != "" && (a.Key == key || a.Session == key)
}

// IdleSince is since when the window takes a message, on the host's clock: it is
// idle, or waits only on a question its finished turn left (TurnOver). ok false:
// it takes none now.
func (a AgentState) IdleSince() (int64, bool) {
	switch {
	case a.Unknown != nil:
		return 0, false
	case a.Status == StatusIdle:
		return a.Since, true
	}
	return a.TurnOver, a.TurnOver > 0
}

// AgentState is Hub.AgentState for the viewing principal's host.
func (s *Service) AgentState(ctx context.Context, host, session, window string) AgentState {
	o, err := access(ctx, authz.TeamViewer)
	if err != nil {
		return AgentState{Unknown: err}
	}
	return s.hub.AgentState(o, host, session, window)
}

// ErrPasteUnconfirmed marks a paste that was HANDED TO THE HOST and never
// confirmed either way — the host's answer timed out, the caller gave up, or
// the connection ended first. It may have been pasted. (A paste refused before
// it was written to the host, or refused by the host, carries no such mark: it
// was not pasted.)
var ErrPasteUnconfirmed = errors.New("mirror: the message was handed to the host, which did not confirm it")

// unconfirmed is err marked ErrPasteUnconfirmed; its text is err's own.
type unconfirmed struct{ err error }

func (u unconfirmed) Error() string   { return u.err.Error() }
func (u unconfirmed) Unwrap() []error { return []error{u.err, ErrPasteUnconfirmed} }
