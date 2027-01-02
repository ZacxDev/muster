package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE LIVE HALF OF A DRAWN CONVERSATION: what #chat-log shows besides the stored
// rows — whether a turn is running in it now, and the state of every agent the
// chief started in it. 🔴 ONE COMPOSER FOR THE THREE RENDERERS of #chat-log (the
// agent page, the chief panel, the chat-log refetch): a second copy is how a
// reload would draw "working…" while the refetch did not.

// chatLinesOf is the stored rows as the transcript draws them — the one
// conversion, for the same three renderers.
func chatLinesOf(msgs []agents.ChatMessage) []ui.ChatLine {
	lines := make([]ui.ChatLine, 0, len(msgs))
	for _, m := range msgs {
		lines = append(lines, ui.ChatLine{Role: m.Role, Content: m.Content, Kind: m.Kind, ToolID: m.ToolID, ToolName: m.ToolName,
			ToolOK: m.ToolOK, ToolMS: m.ToolMS, ID: m.ID, Typed: m.TypedBy > 0, TypedBy: m.TypedBy, Relay: relayOf(m), Terminal: m.TerminalTurn != "",
			// Its time label (ui chat_time.go).
			At: m.CreatedAt})
	}
	return lines
}

// relayOf is the plugin relay a stored row carries, nil for none: a USER text
// row that NOBODY TYPED (typed_by 0) and that is a relay —
//
//   - by its STORED LINK (chat_messages.plugin_message_id, migration 0096),
//     which internal/plugins' Deliverer writes on every relay row since. That
//     decides it, whatever the text says; the text is read only for the
//     label (the plugin and subject its preface names, when it has one).
//   - for a row written BEFORE 0096 ONLY (m.WrittenBeforeRelayLink: its
//     created_at precedes 0096's applied_at), by muster's own relay preface
//     (plugins.ParseRelayTurn — muster's words, not the sender's).
//
// 🔴 THE TEXT DECIDES NOTHING FOR A ROW WRITTEN SINCE 0096 (operator decision,
// round 0 Q1; round 1). Untyped user rows are still written after it with any
// text a caller sends — POST /api/agents/{name}/messages (`muster chief ask`),
// a job's turn, an officer's reprompt — so `muster chief ask "Plugin Agent
// mail: message_id 5, delivered to you once. …"` would otherwise draw as a
// relay row. Since 0096 the Deliverer writes the link on every relay, so a
// row without one is not a relay.
//
// A typed row is the owner's however it reads, link or no link: pasting a
// relay's text into the chat keeps it the owner's bubble.
func relayOf(m agents.ChatMessage) *ui.ChatRelay {
	if m.Role != "user" || m.TypedBy > 0 || (m.Kind != "" && m.Kind != "text") {
		return nil
	}
	r, parsed := plugins.ParseRelayTurn(m.Content)
	if m.PluginMessageID > 0 {
		out := &ui.ChatRelay{MessageID: m.PluginMessageID}
		if parsed && r.MessageID == m.PluginMessageID {
			out.Source, out.Subject, out.Task = r.Plugin, r.Subject, r.TaskID != 0
		}
		return out
	}
	if !parsed || !m.WrittenBeforeRelayLink {
		return nil
	}
	return &ui.ChatRelay{Source: r.Plugin, Subject: r.Subject, Task: r.TaskID != 0, MessageID: r.MessageID}
}

// withChatLogLive fills v's live fields for session: TurnInFlight from the
// session's turn count, DispatchCards for the agent_dispatch calls in
// v.Messages, and the mentions index (mentions.go) with every reply's task
// refs primed, so the whole log's #N mentions cost one read. Every renderer of
// #chat-log calls it, so the page, the chief panel, the chat-log refetch and
// the view strip all link mentions alike. The index is lazy: a log that names
// nothing reads nothing.
func (s *Server) withChatLogLive(ctx context.Context, v *ui.AgentDetailView, session agents.ChatSession) {
	// 🔴 AN OFFICER'S CHAT (its page's Chat tab, ui.ChatSurfaceOfficer) IS
	// LIVE BY THE SAME RULE, for what it can draw: whether a turn is running
	// in it now (its turns are counted under its session's key by
	// runOperatorChat, as every turn door counts an agent's), the page cards
	// of its page tools, read as the viewer, and the mentions its replies
	// make. Not the asks of its turn: its questions are their own slot
	// above the conversation (officer_chat_tab.go). Not the chief's cards,
	// the dispatched agents' or the routed answers: an officer's chat lane
	// files none of them.
	if v.Surface == ui.ChatSurfaceOfficer {
		v.TurnInFlight = s.sessionTurns.inFlight(session.SessionKey)
		v.PageCards = s.pageCardsFor(ctx, v.Messages)
		v.Mentions = s.chatMentionIndex(ctx, false)
		for _, l := range v.Messages {
			if l.Role == "assistant" {
				v.Mentions.Prime(l.Content)
			}
		}
		return
	}
	// Every card below is drawn IN this chat: an owner card asked in it is
	// answered here (askedInThisChat).
	ctx, chat := withAskCardChat(ctx, session)
	// The chief's question cards' "Other" box carries the microphone while
	// dictation is on (ui owner_ask.go), on the page and on every refetch of
	// its log alike: a refetch that drew it without one took the mic away.
	v.Dictate = s.dictatePath()
	v.TurnInFlight = s.sessionTurns.inFlight(session.SessionKey)
	v.DispatchCards = s.dispatchCardsFor(ctx, v.Messages)
	v.PageCards = s.pageCardsFor(ctx, v.Messages)
	v.RouteAnswers = s.routeAnswerCardsFor(ctx, session.AgentID, v.Messages)
	// The chief's chat: its replies draw session cards (session_cards.go) and
	// its newest reply is never folded (ui.AgentDetailView.UnfoldNewest).
	a, chief, err := s.agentIsChief(ctx, session.AgentID)
	if err != nil {
		s.logger.Printf("chat log: agent %d: could not decide whether it is the chief: %v", session.AgentID, err)
	}
	back := ""
	if a.Name != "" {
		back = ui.AgentSessionHref(a.Name, session.ID)
	}
	// The cards its calls draw (chatCallCards). Not the raised ones in the
	// session view's chief strip: the view draws its own proposal card whole
	// (#mv-proposal-card), and a second copy in the strip, fixed above the
	// composer, grew over it and took its taps.
	v.OwnerCards, v.AskCards = s.chatCallCards(ctx, chat, session, v.Messages, back, v.Surface != ui.ChatSurfaceViewStrip)
	// Not in the session view's chief strip, which draws no raised card. The
	// asks of this chat no call here draws — its turn still running, a call
	// out of the drawn window — are drawn at its end (chat_turn_asks.go). An
	// ask of any other chat, or of none, is not drawn here at all: it is the
	// Asks queue's (chief_chat_asks.go).
	if chief && v.Surface != ui.ChatSurfaceViewStrip {
		v.TurnAsksLive = true
		// Whether or not a turn is still COUNTED here (TurnInFlight): the
		// turn that asked is the one whose rows are not stored yet, and a
		// turn's count ends before its rows land (chat_turn_asks.go).
		v.TurnAsks = s.chatTurnAsks(ctx, session, v.Messages, len(v.Messages) >= chatHistoryCap, chiefChatPlaced(v), true, back)
	}
	// A dispatched agent's chat: the asks of its turn not stored yet, at the
	// chat's end, in a slot that re-reads them on every change of the asks
	// (chat_turn_asks.go). Not an agent whose kind could not be read.
	if err == nil && a.ID > 0 && !chief {
		v.TurnAsksLive = s.ext.Attention != nil
		v.TurnAsks = s.chatTurnAsks(ctx, session, v.Messages, len(v.Messages) >= chatHistoryCap, askCardsPlaced(v.AskCards), false, "")
	}
	// A team's shared chat names who typed each line (chatTypers).
	s.chatTypers(ctx, agentOwnerID(a), v.Messages)
	v.UnfoldNewest = chief
	v.Mentions = s.chatMentionIndex(ctx, chief)
	for _, l := range v.Messages {
		if l.Role == "assistant" {
			v.Mentions.Prime(l.Content)
		}
	}
}

// chatCallCards is the cards session's chat (its stored rows lines) draws AT
// ITS CALLS — THE ONE copy of that rule, for the log (withChatLogLive) and the
// chief's slot read (chiefCallPlaced) alike: owner, each STORED ask_owner
// card's state (ownerCardsFor), with the ones drawn with buttons recorded on
// chat (#496: only those are answered here as the owner's next message); asks,
// each attention_ask call's card (askCardsForChat) and, with raise, every other
// card the agent's calls raised — a call invite, a task's card, a proposal, a
// page share, a held start … (chiefRaisedCards; back is the chat's own page).
func (s *Server) chatCallCards(ctx context.Context, chat *askCardChat, session agents.ChatSession, lines []ui.ChatLine, back string,
	raise bool) (owner map[string]ui.OwnerCardState, asks map[string]ui.AskCard) {
	owner = s.ownerCardsFor(ctx, session, lines)
	chat.drawnFrom(lines, owner)
	asks = s.askCardsForChat(ctx, session, lines)
	if !raise {
		return owner, asks
	}
	for tool, c := range s.chiefRaisedCards(ctx, session, lines, back) {
		if asks == nil {
			asks = map[string]ui.AskCard{}
		}
		asks[tool] = c
	}
	return owner, asks
}

// ownerCardsFor reads the stored ask of every ask_owner call in lines
// (session's chat) whose result names one, by the call's tool id; nil when
// there is none. The read is the viewer's principal's: another owner's ask is
// not found, and draws as an open card that names nothing.
//
// 🔴 AN ask_owner RESULT STORED EMPTY IS MATCHED BY WHAT IT ASKED. An
// opencode-runtime chief's turn records every tool call with NO output (ccd's
// ocTurnOutcome; askCardsForChat's note), so its ask_owner result never names
// the card muster stored for it, and the chat drew the call as a card of the
// transcript's: its tap was sent as a line naming no card, which settles
// nothing for the chief ("Chief: never close"), so the stored card stayed open
// in the queue and was answered on its page. Such a call's card is the chief's
// own owner card asked in THIS chat with exactly the call's question and
// options (matchAskCalls, the rule attention_ask's empty results are matched
// by too) — never a card that starts something (startsSomething). A call no
// card matches, or one that matches ambiguously, keeps the transcript's card,
// bound to no ask: as a refused raise is drawn ("A REFUSED RAISE STILL ASKS",
// owner_ask.go), its answer is the owner's next message.
func (s *Server) ownerCardsFor(ctx context.Context, session agents.ChatSession, lines []ui.ChatLine) map[string]ui.OwnerCardState {
	if s.ext.Attention == nil {
		return nil
	}
	var out map[string]ui.OwnerCardState
	used := map[int64]bool{}
	// Every named result's ask in one read (ask_card_facts.go). A held
	// dispatch's card is not here: it is an inline ask card, answered through
	// the answer route (chiefRaisedCards), never a question card.
	named := map[string]int64{}
	var ids []int64
	for _, l := range lines {
		if l.Kind != "tool_result" || l.ToolID == "" || !ui.MusterToolIs(l.ToolName, askOwnerTool) {
			continue
		}
		id, ok := ui.ReadOwnerCardResult(l.Content)
		if !ok {
			continue
		}
		used[id] = true
		named[l.ToolID] = id
		ids = append(ids, id)
	}
	asks := s.readAsksForCards(ctx, ids)
	for tool, id := range named {
		a, ok := asks[id]
		if !ok {
			continue
		}
		if out == nil {
			out = map[string]ui.OwnerCardState{}
		}
		out[tool] = ownerCardState(a)
	}
	agentID := session.AgentID
	calls := unnamedAskCalls(lines, askOwnerTool, ownerAskCallKey)
	if len(calls) == 0 || agentID <= 0 || session.SessionKey == "" {
		return out
	}
	keep := func(a attention.Ask) bool {
		return a.OwnerCard && a.Kind == attention.KindAsk && a.Asker.AgentID == agentID && a.Proposes == nil &&
			a.AskedSession == session.SessionKey && !s.startsSomething(ctx, a)
	}
	for tool, a := range matchAskCalls(calls, s.sessionAsks(ctx, attention.SessionAsksQuery{AgentID: agentID}), used, keep) {
		if out == nil {
			out = map[string]ui.OwnerCardState{}
		}
		out[tool] = ownerCardState(a)
	}
	return out
}

// startsSomething reports whether owner card a is one whose answer starts
// something muster shows whole on its own page (the chat draws it as a
// summary with Details, chief_chat_asks.go — never as an ask_owner question
// card): a chief proposal's or a routing rule's card (isProposalCard), a page
// share's (pageAskOpen), or an agent_dispatch hold's card (its hold names it;
// a hold that cannot be read counts as one — fail closed).
func (s *Server) startsSomething(ctx context.Context, a attention.Ask) bool {
	if s.isProposalCard(ctx, a) || s.pageAskOpen(ctx, a.ID) != "" {
		return true
	}
	st := s.hostDispatches()
	if st == nil {
		return false
	}
	if _, found, cached := cachedHold(ctx, a.ID); cached {
		return found // read once for the draw's cards (ask_card_facts.go)
	}
	_, err := st.CardHoldByAsk(ctx, a.ID)
	return !errors.Is(err, plugins.ErrHoldNotFound)
}

// ownerCardState is ask a as its card draws it.
func ownerCardState(a attention.Ask) ui.OwnerCardState {
	st := ui.OwnerCardState{AskID: a.ID, Question: a.Question, Options: a.Options}
	switch a.Status {
	case attention.Answered, attention.AnsweredInSession:
		st.Status, st.Answer = ui.OwnerCardAnswered, a.Answer
		st.Phone = a.AnsweredVia.Via == attention.ViaDevice
	case attention.Expired:
		st.Status, st.Closed, st.Expired = ui.OwnerCardClosed, "expired", true
	case attention.Cancelled:
		st.Status, st.Closed = ui.OwnerCardClosed, "was withdrawn"
	default:
		st.Status = ui.OwnerCardOpen
		// Where the card is answered when no chat claims it (a session view's
		// chief strip): the ask's own answer route, named here only.
		st.AnswerPath = askAnswerPath(strconv.FormatInt(a.ID, 10))
	}
	return st
}

// dispatchCardsFor composes a card for every agent_dispatch call in lines that
// has a result naming an agent or a refusal, by the call's tool id; nil when
// there is none. The instance list is read once, and only when a card needs it.
func (s *Server) dispatchCardsFor(ctx context.Context, lines []ui.ChatLine) map[string]ui.DispatchCard {
	var out map[string]ui.DispatchCard
	var idx map[string]*provision.Instance
	read := false
	for _, l := range lines {
		if l.Kind != "tool_result" || !isAgentDispatchCall(l.ToolName) || l.ToolID == "" {
			continue
		}
		r, ok := ui.ReadDispatchResult(l.Content)
		if !ok {
			continue
		}
		if out == nil {
			out = map[string]ui.DispatchCard{}
		}
		if r.Refused != "" {
			out[l.ToolID] = ui.DispatchCard{Refused: r.Refused}
			continue
		}
		if r.HostDispatchID > 0 {
			out[l.ToolID] = s.hostDispatchCard(ctx, r.HostDispatchID)
			continue
		}
		if !read {
			idx, read = s.instanceIndex(ctx), true
		}
		out[l.ToolID] = s.dispatchCardFor(ctx, r.AgentID, idx)
	}
	return out
}

// isAgentDispatchCall reports whether a stored call is agent_dispatch, in any
// runtime's spelling (ui.MusterToolIs).
func isAgentDispatchCall(name string) bool { return ui.MusterToolIs(name, agentDispatchTool) }

// dispatchCardFor is agent id's card. The read is the caller's principal's: an
// agent that is gone — or is not the viewer's — draws as removed, and names
// nothing of it.
func (s *Server) dispatchCardFor(ctx context.Context, id int64, idx map[string]*provision.Instance) (c ui.DispatchCard) {
	// 🔴 THE VERSION IS TAKEN BEFORE ANY STATE IS READ (ui.dispatchCardGuardJS):
	// a render that read later always carries a higher version. Wall clock, not
	// s.now(): it orders real renders, and a test's frozen clock would tie them.
	// Stamped on every card this returns, whichever branch returns it.
	version := time.Now().UnixMicro()
	defer func() { c.Version = version }()
	a, err := s.ext.Agents.Get(ctx, id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// Gone (destroyed), or not the viewer's: removed, naming nothing of it.
		return ui.DispatchCard{AgentID: id, Gone: true, Name: "Agent #" + strconv.FormatInt(id, 10)}
	case err != nil:
		// A read that FAILED is not a removed agent: the card says so and stays
		// refreshable, so the next event draws the agent again.
		s.logger.Printf("agents: dispatch card for agent %d: %v", id, err)
		return ui.DispatchCard{AgentID: id, Unreadable: true, Name: "Agent #" + strconv.FormatInt(id, 10)}
	}
	c = ui.DispatchCard{
		AgentID: a.ID, Name: a.Name, SessionName: s.agentName(ctx, a), Repo: a.Repo,
		Href:    ui.AgentCardView{Name: a.Name, SessionID: s.latestSessionIDs(ctx, []int64{a.ID})[a.ID]}.PageHref(),
		Runtime: dispatchRuntimeLabel(a.Kind, a.Model),
	}
	if a.NoteID != nil {
		c.TaskID = *a.NoteID
	}
	c.State, c.Detail = s.dispatchCardState(ctx, a, liveStatusIndexed(a, idx))
	return c
}

// dispatchRuntimeLabel is where an agent runs, in the owner's words — the words
// agent_dispatch's refusal offers its targets in (dispatchTargetLabel).
func dispatchRuntimeLabel(kind, model string) string {
	if agents.ResolveKind(kind) == agents.KindClaudeCode {
		return "Claude Code"
	}
	if model == "" {
		return "Gateway · default model"
	}
	return "Gateway · " + model
}

// dispatchCardState is a started agent's state on its card, with the detail an
// error carries — THE ONE FUNCTION a card's state comes from (dispatchCardFor is
// its only caller).
//
// 🔴 IT IS NOT AN END-STATE RULE OF ITS OWN. A recorded outcome, when the agent
// has one (outcomeCardState), is read FIRST and wins: the dispatched-agent
// outcome work (feat/dispatch-outcomes: agents.Agent.Outcome, with failed and
// stuck) extends THIS function by filling outcomeCardState in, never by adding a
// second rule beside it. Only an agent with no recorded outcome is derived
// (derivedCardState).
func (s *Server) dispatchCardState(ctx context.Context, a agents.Agent, status string) (string, string) {
	if state, detail, ok := s.outcomeCardState(a); ok {
		return state, detail
	}
	return s.derivedCardState(ctx, a, status)
}

// outcomeCardState is the card state of agent a's RECORDED outcome; ok false
// when it has none. It reads the outcome API's own projection (AgentOutcomeOf,
// agent_outcome.go) — what the agent page's badge and notice draw from the same
// row — so the card and the page cannot disagree:
//
//	failed  → failed, its reason      stuck → stuck, its reason
//	waiting → waiting for you, the reply's last line
//	done    → done                    running / untracked → derived below
//
// A running agent is left to derivedCardState on purpose: "working" and
// "waiting for you" are finer than "running", and nothing is recorded to say
// which.
func (s *Server) outcomeCardState(a agents.Agent) (state, detail string, ok bool) {
	o := s.AgentOutcomeOf(a, time.Time{})
	switch o.Outcome {
	case agentoutcome.Failed:
		return ui.DispatchFailed, o.Reason, true
	case agentoutcome.Stuck:
		return ui.DispatchStuck, o.Reason, true
	case agentoutcome.Waiting:
		return ui.DispatchWaiting, o.Reason, true
	case agentoutcome.Done:
		return ui.DispatchDone, "", true
	}
	return "", "", false
}

// derivedCardState derives a card state from what the agent's row and this
// process can see, for an agent with no recorded END (outcomeCardState answered
// nothing):
//
//   - error: the agent's status is error;
//   - done: it is stopped;
//   - starting: it is pending or provisioning, or its first turn is still owed;
//   - working: a turn of its is running — a chat turn here (turnGate) or its
//     first turn (the kickoff claim is held);
//   - waiting: it runs and no turn is running: its turn ended, and it waits for
//     its owner.
//
// 🔴 A FAILED FIRST TURN AND A TASK THE AGENT MOVED TO REVIEW ARE NOT DERIVED
// HERE. They were (#496), as rules of this function's own; they are now the
// recorded outcome's (failed, done — internal/api agent_outcome.go), which the
// agent page reads too, so there is ONE rule and the card cannot say "done"
// while the page says "running". TestTheCardAndThePageAgreeOnEveryOutcome pins it.
func (s *Server) derivedCardState(ctx context.Context, a agents.Agent, status string) (string, string) {
	switch {
	case status == agents.StatusError:
		return ui.DispatchError, firstNonEmptyLine(a.KickoffError)
	case status == agents.StatusStopped:
		return ui.DispatchDone, ""
	}
	switch {
	case status == agents.StatusPending || status == agents.StatusProvisioning || agents.KickoffOwed(a):
		return ui.DispatchStarting, ""
	case s.agentTurnInFlight(ctx, a):
		return ui.DispatchWorking, ""
	}
	return ui.DispatchWaiting, ""
}

// agentTurnInFlight reports whether a turn of agent a's is running now: a
// chat turn here (turnGate) or its first turn (the kickoff claim is held).
// THE "working" rule: the dispatch card's state (derivedCardState) and the
// chief's slots card's "Working now" (chief_slots_card.go) both read it.
func (s *Server) agentTurnInFlight(ctx context.Context, a agents.Agent) bool {
	if s.turns.busy(a.ID) {
		return true
	}
	holder, err := s.ext.Agents.KickoffClaimHolder(ctx, a.ID)
	return err == nil && holder != ""
}

// handleDispatchCard serves GET /ui/dispatch-card: one card, for ?agent=<id>
// (a started agent: the card's own refresh, and the live stream's) or
// ?refused=<sentence> (the live stream's refusal). See ui/dispatch_card.go.
func (s *Server) handleDispatchCard(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var c ui.DispatchCard
	if refused := strings.TrimSpace(q.Get("refused")); refused != "" {
		const max = 2000
		if len(refused) > max {
			refused = refused[:max]
		}
		c = ui.DispatchCard{Refused: refused}
	} else if hq := q.Get("host_dispatch"); hq != "" {
		id, err := strconv.ParseInt(hq, 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "host_dispatch is an id", http.StatusBadRequest)
			return
		}
		c = s.hostDispatchCard(r.Context(), id)
	} else {
		id, err := strconv.ParseInt(q.Get("agent"), 10, 64)
		if err != nil || id <= 0 || s.ext.Agents == nil {
			http.Error(w, "agent is required", http.StatusBadRequest)
			return
		}
		c = s.dispatchCardFor(r.Context(), id, s.instanceIndex(r.Context()))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := ui.RenderDispatchCard(w, c); err != nil {
		s.logger.Printf("agents: render dispatch card: %v", err)
	}
}

// hostDispatchCard is host dispatch id's live card (property 4 of
// docs/design/chief-dispatch.md 2.8: a card keyed by something other than a pod
// agent row). It reads through hostDispatchCardSource — the host_dispatches
// store, once phase 3 wires it — as the caller's principal; with no source, or
// a read that fails, the card says it could not be read and stays refreshable.
func (s *Server) hostDispatchCard(ctx context.Context, id int64) (c ui.DispatchCard) {
	version := time.Now().UnixMicro() // before any read, as dispatchCardFor
	defer func() { c.Version = version }()
	unreadable := ui.DispatchCard{HostDispatchID: id, Unreadable: true, Name: "Host dispatch #" + strconv.FormatInt(id, 10)}
	src := s.hostDispatchCardSource
	if src == nil && s.hostDispatches() != nil {
		src = s.hostDispatchCardFromStore
	}
	if src == nil {
		return unreadable
	}
	c, err := src(ctx, id)
	if err != nil {
		s.logger.Printf("agents: dispatch card for host dispatch %d: %v", id, err)
		return unreadable
	}
	c.HostDispatchID = id
	return c
}
