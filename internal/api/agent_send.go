package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// A MESSAGE TO A DISPATCHED AGENT, AS A FORM POST: POST /agents/{name}/send.
//
// The agent's chat page sends over its socket (handleAgentWS), which streams
// the reply back as it is written. This is the door for everything that has no
// such socket:
//
//   - the composer on the agent's TERMINAL page, where the reply is watched in
//     the terminal above it;
//   - the chat page's own form, submitted by the BROWSER because its script did
//     not run or its socket is not open (ui.agentChatPane) — before this, Send
//     did nothing at all in that state.
//
// It hands the text to the SAME turn the socket runs (runUserTurn), in the
// background: the request answers as soon as the message is accepted, the turn
// carries on, and the stored reply reaches open pages through chat.reply.
//
// 🔴 SAME DOOR AS EVERY OPERATOR WRITE: a session and same-origin (the two
// gates requireOperatorWrite composes; here the gateway check sits between
// them, as on the chat socket), and row-level security decides whose agent
// {name} is. There is no step-up here — an agent is not the operator's own terminal,
// and its chat has never had one.
// ---------------------------------------------------------------------------

// agentTurnTimeout bounds a turn started by a POST. The socket's turn is bounded
// by the socket; this one has no connection to end it.
const agentTurnTimeout = 30 * time.Minute

// agentTurnKindSlack is how far past a kind's own turn budget a muster-side turn
// waits — plugin delivery's margin (internal/plugins kindSlack).
const agentTurnKindSlack = 2 * time.Minute

// agentTurnBudget is the budget for a turn to an agent of kind: agentTurnTimeout,
// or — for a kind with its own turn budget (claude-code: agents.ClaudeCodeTurnTimeout,
// which itself outlasts ccd's 30m) — that budget plus agentTurnKindSlack, so the
// typed answer ccd gives at ITS deadline always reaches muster before muster's
// own deadline cuts the turn (agents/kind.go). 37m for claude-code, 30m otherwise.
func agentTurnBudget(kind string) time.Duration {
	if k := agents.KindTurnTimeout(kind); k > 0 && k+agentTurnKindSlack > agentTurnTimeout {
		return k + agentTurnKindSlack
	}
	return agentTurnTimeout
}

// agentSendMax bounds the form: the text, generously, and nothing else of size.
const agentSendMax = 256 << 10

// AgentSendEmpty answers a send with no text.
const AgentSendEmpty = "nothing to send: type a message first"

// agentSendBack is where a send returns the browser to: the agent's Terminal
// when it came from there, else its chat page (on the session it was sent in).
func agentSendBack(name, from, session string) string {
	id, _ := strconv.ParseInt(session, 10, 64) // unparsable → 0 → the bare page
	if from == ui.AgentSendFromTerminal {
		return ui.AgentTerminalHref(name, id)
	}
	return ui.AgentSessionHref(name, id)
}

func (s *Server) handleAgentSendAgain(w http.ResponseWriter, r *http.Request) {
	// Only for an agent the principal can see: anyone else's is not found, like
	// its pages.
	a, err := s.ext.Agents.GetByName(r.Context(), r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	http.Redirect(w, r, withNotice(agentSendBack(a.Name, q.Get("from"), q.Get("session")), noticeAgain), http.StatusSeeOther)
}

// handleAgentSend is POST /agents/{name}/send (text, session, from, nonce).
func (s *Server) handleAgentSend(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, err := s.ext.Agents.GetByName(ctx, r.PathValue("name"))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		s.logger.Printf("agents: send get %q: %v", r.PathValue("name"), err)
		http.Error(w, "could not load agent", http.StatusInternalServerError)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, agentSendMax)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the message is too large", http.StatusRequestEntityTooLarge)
		return
	}
	text, sessionParam, nonce := r.PostFormValue("text"), r.PostFormValue("session"), r.PostFormValue("nonce")
	nav := isDocumentNavigation(r)
	back := agentSendBack(a.Name, r.PostFormValue("from"), sessionParam)
	refuse := func(status int, msg, notice string) {
		if nav {
			http.Redirect(w, r, withNotice(back, notice), http.StatusSeeOther)
			return
		}
		http.Error(w, msg, status)
	}
	sent := func() {
		if nav {
			http.Redirect(w, r, withNotice(back, noticeSent), http.StatusSeeOther)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
	if strings.TrimSpace(text) == "" {
		refuse(http.StatusBadRequest, AgentSendEmpty, noticeEmpty)
		return
	}
	// 🔴 ONLY A RUNNING AGENT. A turn handed to an agent that is stopped, failed
	// or still starting is not queued anywhere: the gateway refuses it, in the
	// background, after this request has answered "sent". Refusing here is the
	// only place the person can be told.
	// Or one that sleeps, which this message wakes (holdForWake, below).
	if !s.takesMessages(ctx, a) {
		refuse(http.StatusConflict, AgentNotRunningNotice, noticeNotRunning)
		return
	}
	// A member on a team agent sends only in its one shared room.
	session, err := s.resolveTurnSession(ctx, a, sessionParam)
	if errors.Is(err, ErrNotTheTeamRoom) {
		refuse(http.StatusForbidden, err.Error(), noticeFailed)
		return
	}
	if err != nil {
		s.logger.Printf("agents: send session for %q: %v", a.Name, err)
		refuse(http.StatusInternalServerError, "could not open a chat session for that agent", noticeFailed)
		return
	}
	repeat, finish := s.sends.begin(requestOwner(ctx), nonce, text)
	if repeat {
		s.logger.Printf("agents: a repeat of a message to %s was not sent again", a.Name)
		sent()
		return
	}
	// An agent that sleeps is woken, and gets the message once it is up. The
	// message is kept from here on, so its asks are answered now, as below.
	switch held, err := s.holdForWake(ctx, a, session, text, ownerTypedBy(ctx)); {
	case err != nil:
		finish(false)
		s.logger.Printf("agents: keep a message for %q while it wakes: %v", a.Name, err)
		refuse(http.StatusInternalServerError, "the message could not be kept; send it again", noticeFailed)
		return
	case held:
		finish(true)
		s.addressAsker(ctx, a, text, ownerCardParam(r.PostFormValue(ui.OwnerCardField)))
		if nav {
			http.Redirect(w, r, withNotice(back, noticeWaking), http.StatusSeeOther)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// 🔴 THE TURN GATE FIRST, THEN THE ASKS (chief replacement × #134): a
	// message refused because the agent is being replaced starts no turn, so it
	// answers none of the agent's asks, and the nonce is released (finish(false))
	// so the same text can be sent again to the new chief.
	if !s.turns.enter(a.ID) {
		finish(false)
		refuse(http.StatusConflict, ErrAgentBeingReplaced.Error(), noticeNotRunning)
		return
	}
	// The page may still show a primary a fresh one replaced: refused here,
	// where the page keeps the text, and never after "sent".
	if err := s.refuseReplacedPrimary(ctx, session, ownerTypedBy(ctx)); err != nil {
		s.turns.leave(a.ID)
		finish(false)
		refuse(http.StatusConflict, err.Error(), noticeReplaced)
		return
	}
	// Accepted: from here the message is the turn's. The claim is kept whatever
	// the turn then does — a repeat of this post must not start a second turn.
	finish(true)
	// The operator wrote to the agent: its open asks are answered here — or,
	// for a member on a team agent, once the turn passes its fresh role check
	// and the runtime takes it (addressAsker).
	ctx = s.addressAsker(ctx, a, text, ownerCardParam(r.PostFormValue(ui.OwnerCardField)))
	s.startAgentTurn(withChatAdmitted(ctx), a, session, text, ownerTypedBy(ctx), nil)
	s.logger.Printf("agents: sent a message to %s (session %d)", a.Name, session.ID)
	sent()
}

// agentCanBeSent reports whether an agent whose displayed status is status can
// be handed a message: only a running one.
func agentCanBeSent(status string) bool { return status == agents.StatusRunning }

// takesMessages reports whether a can be handed a message now: it runs, or it
// sleeps (or just fell asleep, or is waking) and gets it once it is up.
func (s *Server) takesMessages(ctx context.Context, a agents.Agent) bool {
	if a.AwaitsWake() || agentCanBeSent(s.liveStatus(ctx, a)) {
		return true
	}
	if s.sleepStore() == nil {
		return false
	}
	now, err := s.ext.Agents.Get(ctx, a.ID)
	return err == nil && now.AwaitsWake()
}

// startAgentTurn runs a turn for text in the background, detached from the
// request that started it: the request's principal (whose rows the turn reads
// and writes), without its cancellation, bounded by agentTurnBudget.
//
// A turn that fails has no socket to say so on, so the failure is stored in the
// conversation where the reply would have been — the chat page shows it — and
// logged.
//
// The caller has entered a's turn gate (s.turns.enter); this leaves it when the
// turn ends. typedBy is runEnteredTurn's: ownerTypedBy(ctx) from the owner's
// composer (handleAgentSend) and the view's chief door (view_chief.go),
// notTyped from every other caller; about is runEnteredTurn's (the view's chief
// door's subject, nil everywhere else).
func (s *Server) startAgentTurn(ctx context.Context, a agents.Agent, session agents.ChatSession, text string, typedBy int64, about *chatSubject) {
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentTurnBudget(a.Kind))
	// Counted NOW, before this request answers: the page this send redirects back
	// to is drawn next, and must already show "working…" (session_turns.go).
	endCount := s.countSessionTurn(a, session.SessionKey)
	safeGo(s.logger, "agent turn (send)", func() {
		defer cancel()
		defer s.turns.leave(a.ID)
		defer endCount() // a panic must not leave the count up (end is idempotent)
		parts, err := s.runEnteredTurn(tctx, a, session, text, typedBy, nil, about)
		endCount()
		if err != nil {
			s.logger.Printf("agents: a turn sent to %s failed: %v", a.Name, err)
			parts = turnFailedParts(err)
		}
		s.persistTurn(tctx, a, session, parts)
	})
}

// AgentTurnFailedPrefix starts the stored line that stands in for a reply when
// a turn started by POST /agents/{name}/send failed.
const AgentTurnFailedPrefix = "⚠ This message was not answered: "

// turnFailedParts is the stored line that stands in for the reply of a turn that
// failed: AgentTurnFailedPrefix and the error's text. 🔴 THE ONE SPELLING of it,
// for every door that stores a failure (the composer POST, the route hand-back,
// chief_ask, the attention deliverer, and the chat socket's give-up after a busy
// wait, chat_busy.go) — two copies are how the socket door came to store none.
func turnFailedParts(err error) []agents.TurnPart {
	return []agents.TurnPart{{Kind: "text", Content: AgentTurnFailedPrefix + err.Error()}}
}

// ownerCardParam is a chat post's ui.OwnerCardField: the ask_owner card the
// message answers, 0 for none or a value that is not an id.
func ownerCardParam(v string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}
