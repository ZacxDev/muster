package api

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE OWNER'S ANSWER TO A CARD THAT PROPOSED AN ACTION COUNTS AS THEIR SAY-SO
// — for exactly that action, in exactly the turn that delivers it (migration
// 0229; docs/chief.md#an-answer-that-approves-an-action).
//
// Before this, owner_asked passed only in a turn the owner TYPED. A chief that
// asked "route this to session X?" with ask_owner got the owner's "Yes" from
// the Attention view or their phone as muster's note of the answer — a turn
// the owner did not type — and its route_to_session / agent_dispatch with
// owner_asked: true was refused, so the owner had to type the approval again.
//
// 🔴 ownerSayFor IS THE ONE owner_asked PREDICATE. Every site that honours
// owner_asked (a text route, route_many, end_session_propose, agent_dispatch
// with or without a task, its gate release, a host start) calls it with the
// ACTION it is about to take. It answers with the owner's typed turn
// (ownerTurnFor, unchanged) when there is one; otherwise, and only for an
// action a card can propose (a text route, or a pod start that is not a gate
// release), with the delivered answer — when ALL of these hold:
//
//  1. THE ANSWER TURN IS IN FLIGHT: the agents.answer_turn_* marker, which
//     only deliverAnswer sets (markAnswerTurn), for an answer that passed
//     answerGrantRefusal, once ccd ACCEPTED the delivered text, in the lane ccd
//     names; cleared when the delivery's turn call returns, whatever it
//     returns, and lapsing after the turn budget. It names the ASK, the
//     delivered chat row, the delivery's session claim and the lane.
//  2. THE ASK IS THIS CHIEF'S OWNER CARD AND ITS PROPOSAL IS APPROVED: the
//     stored answer is exactly the stored option the stored proposal names
//     (attention.Ask.Approved) — never text that spells it.
//  3. THE OWNER GAVE IT, through their own door: answered_via browser or
//     device (an attention_answer from a mirrored session is not), by the
//     owner — or, on a TEAM's chief, by a person who is an operator or a
//     manager of the team NOW and has not been signed out since (the typed
//     turn's rule: teamOperatorNow, signedOutSince).
//  4. THE CALL IS EXACTLY THE PROPOSED ACTION: the same tool and the same
//     session (a route), or target, task and repository (a start), with
//     nothing a proposal cannot name (a model, a base, a worker pool, a
//     clone). An answer never releases a gate and never starts on a host.
//  5. AN AGENT START NEEDS A FRESH ANSWER: given on a fresh sign-in or the
//     paired phone (answered_fresh), as a typed start needs a fresh typer.
//  6. NOTHING ELSE RUNS BESIDE IT: the session claim is still the delivery's
//     own (the marker's), and every other CLI in the pod is idle (the typed
//     turn's onlyTheOwnersLaneWorks); the call came over MCP.
//
// 🔴 NO REPLAY. The marker exists only while the delivery's turn runs; a
// later turn — a typed one, another delivery, a plugin message, a route's
// answer — finds none (or another ask's), and a second answer to the same
// card does not exist (an ask is answered once). WHAT IT CANNOT TELL, as for
// a typed turn: whether the chief's relayed text or prompt says what the owner
// meant. The proposal binds the action; the text is the chief's relay, quoted
// beside the owner's answer wherever it lands.
// ---------------------------------------------------------------------------

// The refusals only an answer turn has (each worded for every use: a
// person's and a team's chief alike).
const (
	// chiefReleaseAnswerOtherAction: the answer approved a different action.
	chiefReleaseAnswerOtherAction = "owner_asked: the answer this turn delivers approved a different action (the proposes " +
		"of your ask_owner question names another tool, session, target, task or repository, or this call adds a model, " +
		"base, worker pool or clone), so muster cannot take this call on it; ask again with ask_owner, proposing exactly this call"
	// chiefReleaseAnswererNotOwner: the answer was not the owner's own.
	chiefReleaseAnswererNotOwner = "owner_asked: the answer this turn delivers was not given by your owner in muster or on " +
		"their phone (or by an operator or a manager of your team who is still one and still signed in), so muster cannot " +
		"act on it; ask again"
	// chiefReleaseAnswerStale: an agent start on an answer given on a stale
	// sign-in.
	chiefReleaseAnswerStale = "owner_asked: the answer this turn delivers was given on a sign-in older than the step-up " +
		"window, and starting an agent needs a recent one, so muster cannot take it as the request; call again with a " +
		"request_key to put an approval card in front of your owner"
)

// ownerAction is the action an owner_asked call is about to take: what an
// answer's proposal is compared with (proposalMatches).
type ownerAction struct {
	// tool names the action. Only route_to_session and agent_dispatch can
	// be proposed; every other value (route_many, end_session_propose, a
	// gate release, a host start) is the typed turn's alone.
	tool    string
	subject string
	target  string
	taskID  int64
	repo    string
	// extra: the call carries something a proposal cannot name.
	extra bool
	// startsAgent: the say-so starts an agent, so it must be fresh.
	startsAgent bool
}

// The owner_asked actions no card can propose.
const (
	actGateRelease  = "gate_release"
	actHostDispatch = "host_dispatch"
)

// routeAction is a text route's action into sub.
func routeAction(sub focus.Subject) ownerAction {
	return ownerAction{tool: routeToSessionToolName, subject: sub.String()}
}

// dispatchAction is a pod start's action (agent_dispatch, no gate released).
func dispatchAction(in agentDispatchIn) ownerAction {
	return ownerAction{tool: agentDispatchTool, target: in.Target, taskID: in.TaskID, repo: strings.ToLower(strings.TrimSpace(in.Repo)),
		extra: in.Model != "" || in.Base != "" || in.WorkerPool != "" || in.Clone != "", startsAgent: true}
}

// proposable reports whether a card's answer can ever authorise act.
func (act ownerAction) proposable() bool {
	return !act.extra && (act.tool == routeToSessionToolName || act.tool == agentDispatchTool)
}

// proposalMatches reports whether p proposed exactly act.
func proposalMatches(p *attention.Proposal, act ownerAction) bool {
	if p == nil || !act.proposable() || p.Tool != act.tool {
		return false
	}
	switch act.tool {
	case routeToSessionToolName:
		return p.Subject == act.subject && p.Target == "" && p.TaskID == 0 && p.Repo == ""
	case agentDispatchTool:
		return p.Subject == "" && p.Target == act.target && p.TaskID == act.taskID && strings.EqualFold(p.Repo, act.repo)
	}
	return false
}

// ownerSay is the owner's say-so an owner_asked call rests on: their typed
// turn's chat row (msg), or — ask set — muster's delivered row of their
// answer to card ask, which proposed this action.
type ownerSay struct {
	msg agents.ChatMessage
	ask *attention.Ask
}

// requestedBy is the PERSON whose say-so it is: the typer of a typed turn
// (0 when the row names none), or the answerer of an answer.
func (say ownerSay) requestedBy() int64 {
	if say.ask != nil {
		return say.ask.AnsweredByUser
	}
	return say.msg.TypedBy
}

// ownerSayFor is THE owner_asked check (see the header): the say-so act rests
// on, or the refusal saying which condition failed.
func (s *Server) ownerSayFor(ctx context.Context, chief agents.Agent, act ownerAction) (ownerSay, string) {
	msg, why := s.ownerTurnFor(ctx, chief)
	switch {
	case why == "":
		// 🔴 A TYPED START NEEDS A FRESH TYPER: markOwnerTurn's record.
		// Operator decision, "Gate dispatch only": a route and an end card
		// stay on the turn alone.
		if act.startsAgent && !s.freshTurns.fresh(msg.ID, time.Now()) {
			return ownerSay{}, chiefReleaseStaleSignIn
		}
		return ownerSay{msg: msg}, ""
	case why != chiefReleaseNoOwnerTurn || !act.proposable():
		return ownerSay{}, why
	}
	return s.answerSayFor(ctx, chief, act)
}

// answerTurnStore is the agents store's answer-turn marker (migration 0229)
// and its chat-row read; found by assertion. A store without it marks nothing
// and authorises nothing.
type answerTurnStore interface {
	SetAnswerTurn(ctx context.Context, agentID, askID, messageID int64, claim, lane string, ttl time.Duration) error
	ClearAnswerTurn(ctx context.Context, agentID, askID int64) error
	AnswerTurnInFlight(ctx context.Context, agentID int64) (agents.AnswerTurn, error)
	ChatMessage(ctx context.Context, id int64) (agents.ChatMessage, error)
}

var _ answerTurnStore = (*agents.PGStore)(nil)

// answerSayFor is ownerSayFor when no typed turn is in flight: the answer
// turn's say-so for act, or the refusal. With no answer turn it is the typed
// turn's own refusal, unchanged.
func (s *Server) answerSayFor(ctx context.Context, chief agents.Agent, act ownerAction) (ownerSay, string) {
	st, ok := s.ext.Agents.(answerTurnStore)
	if !ok || s.ext.Attention == nil {
		return ownerSay{}, chiefReleaseNoOwnerTurn
	}
	turn, err := st.AnswerTurnInFlight(ctx, chief.ID)
	if err != nil {
		s.logger.Printf("owner_asked: read %s's answer turn: %v", chief.Name, err)
		return ownerSay{}, chiefReleaseUnverifiable
	}
	if turn.AskID <= 0 {
		return ownerSay{}, chiefReleaseNoOwnerTurn
	}
	a, err := s.ext.Attention.Get(s.attentionPrincipal(ctx, agentOwnerID(chief)), turn.AskID)
	if err != nil {
		s.logger.Printf("owner_asked: read ask %d of %s's answer turn: %v", turn.AskID, chief.Name, err)
		return ownerSay{}, chiefReleaseUnverifiable
	}
	if why := s.answerGrantRefusal(ctx, chief, a); why != "" {
		return ownerSay{}, why
	}
	if !proposalMatches(a.Proposes, act) {
		return ownerSay{}, chiefReleaseAnswerOtherAction
	}
	if act.startsAgent && !a.AnsweredFresh {
		return ownerSay{}, chiefReleaseAnswerStale
	}
	msg, err := st.ChatMessage(ctx, turn.MessageID)
	if err != nil || msg.AgentID != chief.ID || msg.Role != "user" {
		s.logger.Printf("owner_asked: %s's answer turn names message %d, which is not its own user row (%v)", chief.Name, turn.MessageID, err)
		return ownerSay{}, chiefReleaseUnverifiable
	}
	holder, err := s.ext.Agents.KickoffClaimHolder(ctx, chief.ID)
	if err != nil {
		s.logger.Printf("owner_asked: read %s's session claim: %v", chief.Name, err)
		return ownerSay{}, chiefReleaseUnverifiable
	}
	if holder == "" || holder != turn.Claim {
		return ownerSay{}, chiefReleaseOutsideTurn
	}
	rd, ok := s.ext.Gateway.(cliActivityReader)
	if !ok {
		return ownerSay{}, chiefReleaseCLIsUnknown
	}
	cli, err := rd.CLIActivity(ctx, chief)
	if err != nil {
		s.logger.Printf("owner_asked: read %s's CLIs: %v", chief.Name, err)
		return ownerSay{}, chiefReleaseCLIsUnknown
	}
	if why := onlyTheOwnersLaneWorks(cli, turn.Lane); why != "" {
		return ownerSay{}, why
	}
	return ownerSay{msg: msg, ask: &a}, ""
}

// answerGrantRefusal is "" when card a's answer is the owner's approval of
// its proposal, for chief: THE one test, made when the delivery decides to
// mark its turn and again when the chief calls (answerSayFor).
func (s *Server) answerGrantRefusal(ctx context.Context, chief agents.Agent, a attention.Ask) string {
	owner := agentOwnerID(chief)
	switch {
	case owner <= 0 || a.Asker.AgentID != chief.ID || a.Owner != owner || !a.OwnerCard:
		return chiefReleaseUnverifiable
	case !a.Approved():
		return chiefReleaseNoOwnerTurn
	case !a.AnsweredVia.OwnerDoor() || !s.answererSpeaksForOwner(ctx, owner, a):
		return chiefReleaseAnswererNotOwner
	}
	return ""
}

// answererSpeaksForOwner reports whether the person who answered a speaks
// for owner: they ARE the owner, or owner is a team and they are an operator
// or a manager of it now (fresh read) who has not been signed out since they
// answered — typerSpeaksForOwner's rule for a typed line.
func (s *Server) answererSpeaksForOwner(ctx context.Context, owner int64, a attention.Ask) bool {
	by := a.AnsweredByUser
	switch {
	case by <= 0:
		return false
	case by == owner:
		return true
	case !s.ownerIsTeam(ctx, owner) || !s.teamOperatorNow(ctx, by, owner):
		return false
	}
	out, err := s.signedOutSince(ctx, by, a.ResolvedAt)
	return err == nil && !out
}

// markAnswerTurn returns ctx carrying the answer-turn marker for the delivery
// of ask askID's approving answer to agent a (stored as chat row messageID,
// under session claim claim), and the function that clears it — to be called
// when the turn call returns. The marker is set only once ccd accepts the
// text (agents.WithTurnAccepted), in the lane it names. markOwnerTurn's
// ordering rule: the clear wins, whatever the order.
func (s *Server) markAnswerTurn(ctx context.Context, a agents.Agent, askID, messageID int64, claim string) (context.Context, func()) {
	st, ok := s.ext.Agents.(answerTurnStore)
	if !ok || askID <= 0 || messageID <= 0 || claim == "" {
		return ctx, func() {}
	}
	bctx := context.WithoutCancel(ctx)
	ttl := agentTurnBudget(a.Kind)
	var mu sync.Mutex
	done := false
	ctx = agents.WithTurnAccepted(ctx, func(acc agents.TurnAcceptance) {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return
		}
		wctx, cancel := context.WithTimeout(bctx, ownerTurnWriteTimeout)
		defer cancel()
		if err := st.SetAnswerTurn(wctx, a.ID, askID, messageID, claim, acc.Lane, ttl); err != nil {
			s.logger.Printf("attention: mark %s's answer turn (ask %d): %v", a.Name, askID, err)
		}
	})
	return ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		done = true
		var err error
		for attempt := 0; attempt < 2; attempt++ {
			wctx, cancel := context.WithTimeout(bctx, ownerTurnWriteTimeout)
			err = st.ClearAnswerTurn(wctx, a.ID, askID)
			cancel()
			if err == nil {
				return
			}
		}
		s.logger.Printf("🔴 attention: could NOT clear %s's answer-turn marker (ask %d) after a retry: it stays live until "+
			"the turn budget (%s) runs out, but only for the action that ask proposed: %v", a.Name, askID, ttl, err)
	}
}

// deliveredRowKey carries the chat row deliverAnswer stored BEFORE the turn
// (an approving answer's: the answer turn's marker names it), so
// runDeliveredTurn does not store the text a second time.
type deliveredRowKey struct{}

func withDeliveredRow(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, deliveredRowKey{}, id)
}

func deliveredRowOf(ctx context.Context) int64 {
	v, _ := ctx.Value(deliveredRowKey{}).(int64)
	return v
}

// answeredFreshMarker is the attention store's MarkAnsweredFresh; found by
// assertion. A store without it marks nothing, so no answer starts an agent.
type answeredFreshMarker interface {
	MarkAnsweredFresh(ctx context.Context, id int64) error
}

// noteFreshAnswer records, for card a just answered on ctx's request, that the
// answer approving its proposal was given on a fresh sign-in or the owner's
// paired phone (the device door's signed answer): what an agent start on it
// needs (chiefReleaseAnswerStale). Anything else records nothing.
func (s *Server) noteFreshAnswer(ctx context.Context, a *attention.Ask) {
	if a.Proposes == nil || !a.Approved() {
		return
	}
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 || p.UserID != a.AnsweredByUser {
		return
	}
	fresh := p.Via == authz.ViaDevice || (p.Via == authz.ViaSession && stepup.Fresh(ctx, s.stepUpNow()))
	m, ok := s.ext.Attention.(answeredFreshMarker)
	if !fresh || !ok {
		return
	}
	if err := m.MarkAnsweredFresh(ctx, a.ID); err != nil {
		s.logger.Printf("attention: record ask %d's answer as fresh: %v", a.ID, err)
		return
	}
	a.AnsweredFresh = true
}

// The ask_owner proposal's refusals.
const (
	proposalToolRefusal    = "proposes.tool is route_to_session or agent_dispatch"
	proposalRouteRefusal   = "a route_to_session proposal names subject (\"mirror:<claude session id>\") and nothing else"
	proposalDispatchNeeds  = "an agent_dispatch proposal names target (pod/<kind>), and may name task_id and repo; no subject"
	proposalDispatchOnHost = "an agent_dispatch proposal starts a pod agent only (pod/<kind>): a host start needs your owner's typed message or its own card"
)

// proposalOf checks ask_owner's proposes and returns it as stored, or the
// refusal. Only its shape is checked here: the action itself is judged, with
// every rule it always has, when the chief calls it.
func proposalOf(p *ui.OwnerAskProposal) (*attention.Proposal, string) {
	if p == nil {
		return nil, ""
	}
	out := attention.Proposal{Approve: strings.TrimSpace(p.Approve), Tool: strings.TrimSpace(p.Tool)}
	subject, target, repo := strings.TrimSpace(p.Subject), strings.TrimSpace(p.Target), strings.TrimSpace(p.Repo)
	switch out.Tool {
	case routeToSessionToolName:
		sub, err := focus.ParseSubject(subject)
		if err != nil || sub.Kind != focus.KindMirror || target != "" || p.TaskID != 0 || repo != "" {
			return nil, proposalRouteRefusal
		}
		out.Subject = sub.String()
	case agentDispatchTool:
		if target == "" || subject != "" || p.TaskID < 0 {
			return nil, proposalDispatchNeeds
		}
		if _, host := parseHostTarget(target); host || !strings.HasPrefix(target, "pod/") {
			return nil, proposalDispatchOnHost
		}
		out.Target, out.TaskID, out.Repo = target, p.TaskID, strings.ToLower(repo)
	default:
		return nil, proposalToolRefusal
	}
	return &out, ""
}

// proposalLine is muster's own line at the head of a proposing card's stored
// question — what the Attention view, the ask page and the phone show — saying
// what the approving option lets the chief do. Built from the stored proposal,
// never from the question.
func proposalLine(p *attention.Proposal) string {
	what := ""
	switch p.Tool {
	case routeToSessionToolName:
		what = "send your request to session " + p.Subject + " (route_to_session)"
	case agentDispatchTool:
		what = "start an agent on " + p.Target
		if p.TaskID > 0 {
			what += " for task #" + strconv.FormatInt(p.TaskID, 10)
		}
		if p.Repo != "" {
			what += " in " + p.Repo
		}
		what += " (agent_dispatch)"
	}
	return "muster: answering " + strconv.Quote(p.Approve) + " lets your chief " + what +
		", once, in the turn that delivers your answer; any other answer lets it do nothing."
}
