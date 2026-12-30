package api

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/stepup"
)

// ---------------------------------------------------------------------------
// YOUR ANSWER COUNTS AS YOUR SAY-SO, CHAINED FROM YOUR TYPED MESSAGE (operator
// decision: "Chain from your typed message"). The owner typed "dispatch an
// agent … ask clarifying questions first"; the chief asked; the owner answered
// both questions — and the chief still refused to start the agent until the
// owner typed "Dispatch now.", because only the turn the owner's TYPED message
// started counted (ownerTurnFor). Now the owner's answer to an ask counts too,
// when ALL of these hold — checked here, in dispatchTurnFor, the one say-so
// that starts an agent (agent_dispatch, its gate release, a host dispatch):
//
//  1. THE TURN IS THAT ANSWER'S DELIVERY: what started the chief's running
//     turn (currentTurn — the door's own trigger, never a stored row) is the
//     delivery of the owner's answer to ask X.
//  2. X IS THIS CHIEF'S OWN QUESTION, ASKED IN THIS CHAT: its asker is the
//     chief, and the chat it was asked in (X.AskedSession) is the chat this
//     turn runs in.
//  3. X WAS FILED DURING A TURN THAT COUNTED (its say-so stamp, recordAskSaySo,
//     written when X was filed by this same check): the owner's own typed
//     message in this chat — a turn ownerTurnFor and the fresh sign-in passed,
//     started by the owner's chat door — or an earlier answer of this very
//     chain. The stamp names the typed message, which must be the chief's own
//     user row in THIS chat, typed by someone who speaks for its owner. The
//     chain cannot loop: each stamp copies its parent's root, so the check
//     reads one stamp and one message, never a walk.
//  4. THE OWNER ANSWERED X THEMSELVES: X.AnsweredByUser is the chief's owner —
//     on a team's chief, the member who typed the root message, an operator
//     of the team now and not signed out since they answered (the team rules
//     a typed turn follows).
//  5. ON A FRESH SIGN-IN, as an approval card's answer must be
//     (approvalSurfaceRefusal): the answer came from a signed-in browser
//     whose sign-in was inside the step-up window when it was given
//     (freshAnswers, noted by answerAskFrom). A phone's notification action, a
//     session's attention_answer, an API token prove no fresh sign-in and
//     never count.
//  6. NOTHING ELSE IS RUNNING: the session claim is this delivery's own, and,
//     of the pod's CLIs, only the delivery's lane works (the lane ccd's 103
//     named for it: answerLanes) — ownerTurnFor's checks 2 and 3.
//
// 🔴 A RELAYED MESSAGE NEVER STARTS A CHAIN. A turn a plugin, mail, Discord or
// route relay started is no typed turn and no answer delivery, so an ask filed
// in it is never stamped (recordAskSaySo refuses any other trigger first), and
// an answer to such an ask never counts: an outside sender cannot start
// agents through the owner by getting the chief to ask them something.
// ---------------------------------------------------------------------------

// The chain's refusals, each its own sentence.
const (
	chiefReleaseAnswerNotChained = "owner_asked: you are acting on your owner's answer to a question you did not ask in this " +
		"chat while handling their own typed message (or an earlier answer of theirs that counted), so muster cannot treat " +
		"it as their say-so; ask them in the chat, or use task_route_attention"
	chiefReleaseAnswerNotOwners = "owner_asked: the answer you are acting on was not given by your owner themselves (on a " +
		"team, by the member who typed the message it follows from), so muster cannot treat it as their say-so; ask them " +
		"in the chat, or use task_route_attention"
	chiefReleaseAnswerNotFresh = "owner_asked: your owner's answer came from a place that cannot prove a fresh sign-in (a " +
		"phone notification, another session, a sign-in older than the step-up window), and starting an agent needs one, " +
		"so muster cannot treat it as their say-so; ask them to confirm in the chat, or use task_route_attention"
)

// saySoStore is the attention store's say-so stamp (migration 0244); found
// by assertion. A store without it stamps nothing, and no answer counts.
type saySoStore interface {
	RecordSaySo(ctx context.Context, id int64, so attention.SaySo) error
}

var _ saySoStore = (*attention.PGStore)(nil)

// saySo is a turn's say-so: the owner's typed message it rests on, and — a
// chained answer's — the ask whose answer authorised it (zero for the typed
// turn itself), so the start's record names both.
type saySo struct {
	msg agents.ChatMessage
	ask attention.Ask
}

// ownerSaySo is the owner's say-so the chief's running turn carries to start
// an agent, or the refusal: the owner's own typed turn (ownerTurnFor, on a
// fresh sign-in), or — when no typed turn is in flight — the delivery of
// their answer to a question chained from one (answerSaySo).
func (s *Server) ownerSaySo(ctx context.Context, chief agents.Agent) (saySo, string) {
	if ownersCardOnly(ctx) {
		return saySo{}, chiefReleaseCardOnly
	}
	msg, why := s.ownerTurnFor(ctx, chief)
	switch {
	case why == "":
		if !s.freshTurns.fresh(msg.ID, time.Now()) {
			return saySo{}, chiefReleaseStaleSignIn
		}
		return saySo{msg: msg}, ""
	case why != chiefReleaseNoOwnerTurn:
		return saySo{}, why
	}
	if so, handled, cwhy := s.answerSaySo(ctx, chief); handled {
		return so, cwhy
	}
	return saySo{}, why
}

// answerSaySo is the chain (the header's 1–6): handled false when the running
// turn is no delivery of an owner's answer (the caller keeps its own refusal).
func (s *Server) answerSaySo(ctx context.Context, chief agents.Agent) (saySo, bool, string) {
	r, ok := s.currentTurn(ctx, chief.ID)
	if !ok || r.trigger.Kind != chiefusage.TriggerAnswer || r.trigger.AskID <= 0 {
		return saySo{}, false, ""
	}
	turns, ok2 := s.ext.Agents.(ownerTurnStore)
	rt, ok3 := s.sessionRuntimeStore()
	if !ok2 || !ok3 || s.ext.Attention == nil {
		return saySo{}, true, chiefReleaseUnverifiable
	}
	owner := agentOwnerID(chief)
	a, err := s.ext.Attention.Get(ctx, r.trigger.AskID)
	if err != nil {
		if !errors.Is(err, attention.ErrNotFound) {
			s.logger.Printf("task routing: read ask %d whose answer %s acts on: %v", r.trigger.AskID, chief.Name, err)
			return saySo{}, true, chiefReleaseUnverifiable
		}
		return saySo{}, true, chiefReleaseAnswerNotChained
	}
	// 2. The chief's own question, asked in the chat this turn runs in.
	// 🔴 A RUNNING turn's chat: a call's CLI names its own chat even with no
	// turn running in it (laneSession), and such a call is not this delivery's.
	key := s.turnSessionOf(ctx, chief.ID)
	if !slices.Contains(s.turnSessions.open(chief.ID), key) {
		return saySo{}, true, chiefReleaseAnswerNotChained
	}
	if a.ID != r.trigger.AskID || a.Asker.AgentID != chief.ID || owner <= 0 || a.Owner != owner || a.Kind != attention.KindAsk ||
		a.ToChief || a.Status != attention.Answered || a.AskedSession == "" || a.AskedSession != key {
		return saySo{}, true, chiefReleaseAnswerNotChained
	}
	// 3. Filed during a turn that counted: its stamp, rooted in the owner's
	// typed message in THIS chat.
	if a.SaySoMessageID <= 0 {
		return saySo{}, true, chiefReleaseAnswerNotChained
	}
	sess, err := rt.SessionByKey(ctx, chief.ID, key)
	if err != nil {
		return saySo{}, true, chiefReleaseAnswerNotChained
	}
	root, err := turns.ChatMessage(ctx, a.SaySoMessageID)
	if err != nil || root.AgentID != chief.ID || root.SessionID != sess.ID || root.Role != "user" || root.TypedBy <= 0 ||
		!s.typerSpeaksForOwner(ctx, chief, root.TypedBy, false) {
		return saySo{}, true, chiefReleaseAnswerNotChained
	}
	// 4. Answered by the owner themselves (a team's: the root's typer).
	if why := s.chainAnswererRefusal(ctx, chief, a, root); why != "" {
		return saySo{}, true, why
	}
	// 5. On a fresh sign-in.
	if !s.freshAnswers.fresh(a.ID, time.Now()) {
		return saySo{}, true, chiefReleaseAnswerNotFresh
	}
	// 6. Nothing else is running: the claim is this delivery's own, and only
	// its lane works.
	holder, err := s.ext.Agents.KickoffClaimHolder(ctx, chief.ID)
	if err != nil {
		s.logger.Printf("task routing: read %s's session claim: %v", chief.Name, err)
		return saySo{}, true, chiefReleaseUnverifiable
	}
	if holder != "" && holder != s.deliveryOwner() {
		return saySo{}, true, chiefReleaseOutsideTurn
	}
	lane, ok := s.answerLanes.get(a.ID)
	if !ok {
		return saySo{}, true, chiefReleaseCLIsUnknown
	}
	rd, ok := s.ext.Gateway.(cliActivityReader)
	if !ok {
		return saySo{}, true, chiefReleaseCLIsUnknown
	}
	act, err := rd.CLIActivity(ctx, chief)
	if err != nil {
		s.logger.Printf("task routing: read %s's CLIs: %v", chief.Name, err)
		return saySo{}, true, chiefReleaseCLIsUnknown
	}
	if why := onlyTheOwnersLaneWorks(act, lane); why != "" {
		return saySo{}, true, why
	}
	return saySo{msg: root, ask: a}, true, ""
}

// The detail keys naming a chained start's authorising answer (beside
// owner_message / gate_released_by_owner_message, the typed message it
// followed from): the ask, and the answer, verbatim and capped.
const (
	DetailOwnerAnswerAsk = "owner_answer_ask"
	DetailOwnerAnswer    = "owner_answer"
	ownerAnswerDetailMax = 500
)

// saySoDetail adds so's authorising answer to a start's record (detail, a
// result): nothing for the owner's typed turn itself.
func saySoDetail(detail map[string]any, so saySo) {
	if so.ask.ID <= 0 {
		return
	}
	detail[DetailOwnerAnswerAsk] = so.ask.ID
	detail[DetailOwnerAnswer] = cutRunes(so.ask.Answer, ownerAnswerDetailMax)
}

// chainAnswererRefusal is "" when ask a's answer was given by the person whose
// say-so the chain carries: the chief's owner, or — a team's chief — the
// member who typed root, an operator of the team now (teamOperatorNow) and
// not signed out since they answered (signedOutSince).
func (s *Server) chainAnswererRefusal(ctx context.Context, chief agents.Agent, a attention.Ask, root agents.ChatMessage) string {
	owner, by := agentOwnerID(chief), a.AnsweredByUser
	switch {
	case by <= 0:
		return chiefReleaseAnswerNotOwners
	case !s.ownerIsTeam(ctx, owner):
		// A person's chief: the person themselves, and nobody else.
		if by == owner {
			return ""
		}
		return chiefReleaseAnswerNotOwners
	case by != root.TypedBy || !s.teamOperatorNow(ctx, by, owner):
		return chiefReleaseAnswerNotOwners
	case a.ResolvedAt.IsZero():
		return chiefReleaseUnverifiable
	}
	switch cut, err := s.signedOutSince(ctx, by, a.ResolvedAt); {
	case err != nil:
		s.logger.Printf("task routing: read the answerer %d of ask %d: %v", by, a.ID, err)
		return chiefReleaseUnverifiable
	case cut:
		return chiefReleaseTyperSignedOut
	}
	return ""
}

// recordAskSaySo stamps chief's question a, just filed (attention_ask,
// ask_owner), with the say-so of the turn that filed it — when that turn
// counts (ownerSaySo) and was started by the owner's chat door or by the
// delivery of an owner's answer. A turn any relay started (a plugin, mail or
// Discord message, a route's hand-back, a nudge) stamps nothing, and neither
// does one that does not count: the ask's answer will not be the owner's
// say-so. Best effort: a stamp that fails to write only costs the chain.
func (s *Server) recordAskSaySo(ctx context.Context, chief agents.Agent, a attention.Ask) {
	st, ok := s.ext.Attention.(saySoStore)
	if !ok || a.ID <= 0 || a.Asker.AgentID != chief.ID || a.AskedSession == "" || a.Kind != attention.KindAsk || a.ToChief {
		return
	}
	r, ok := s.currentTurn(ctx, chief.ID)
	if !ok {
		return
	}
	switch r.trigger.Kind {
	case chiefusage.TriggerOwnerChat, chiefusage.TriggerAnswer:
	default:
		return // 🔴 a relayed message's turn never starts or carries a chain
	}
	so, why := s.ownerSaySo(ctx, chief)
	if why != "" || so.msg.ID <= 0 {
		return
	}
	if r.trigger.Kind == chiefusage.TriggerOwnerChat && so.ask.ID != 0 {
		return // an owner's typed turn carries its own message, never a chain
	}
	if err := st.RecordSaySo(ctx, a.ID, attention.SaySo{RootMessageID: so.msg.ID}); err != nil {
		s.logger.Printf("chief: stamp ask %d with its say-so: %v", a.ID, err)
	}
}

// SaySoAskStepUp refuses, from a signed-in browser on a STALE sign-in, the
// answer to an ask that would carry the owner's say-so (its stamp: the chain
// from their typed message), before anything is recorded; SaySoAskStepUpWhy
// is the confirm dialog's sentence. Operator decision ("Prompt on say-so asks
// only"): only such an ask prompts "Confirm it's you"; once confirmed, the
// answer is recorded on a fresh sign-in and counts. Every other ask stays one
// tap, and a fresh sign-in sees nothing new.
const SaySoAskStepUp = "Your answer to this question can start work as your say-so, which needs a recent sign-in. " +
	"Confirm it's you, then answer again."

func SaySoAskStepUpWhy() string {
	return "Your answer to this question can start work as your say-so, which needs a sign-in from the last " +
		stepup.WindowText() + "."
}

// saySoAsk reports whether ask a, still open, would carry its owner's say-so
// when answered (its stamp, recordAskSaySo).
func saySoAsk(a attention.Ask) bool {
	return a.SaySoMessageID > 0 && a.Status == attention.Open && a.Kind == attention.KindAsk
}

// saySoSurfaceRefusal is answerAskFrom's gate for a say-so ask (SaySoAskStepUp):
// a signed-in browser (authz.ViaSession) on a stale sign-in is refused with
// the step-up — the approval card's rule (approvalSurfaceRefusal,
// stepup.Admit), so a confirmed sign-in answers it fresh. Every other door
// (a phone's action, a token, a session's attention_answer) answers as before:
// it cannot step up, and its answer simply never counts (noteFreshAnswer). An
// ask that cannot be read is left to the answer path's own refusal.
func (s *Server) saySoSurfaceRefusal(ctx context.Context, id int64) error {
	p, ok := authz.From(ctx)
	if !ok || p.Via != authz.ViaSession || s.ext.Attention == nil {
		return nil
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || !saySoAsk(a) {
		return nil
	}
	if !stepup.Admit(ctx, s.stepUpNow()) {
		return errStepUpRefused(SaySoAskStepUp)
	}
	return nil
}

// saySoStepUpWhy is SaySoAskStepUpWhy when the viewer's own say-so ask a is
// answered from a sign-in that is stale NOW, "" otherwise: the card and the
// ask page then draw "Confirm it's you" before the answer, instead of
// answering into saySoSurfaceRefusal. A fresh sign-in draws nothing new.
func (s *Server) saySoStepUpWhy(ctx context.Context, a attention.Ask) string {
	if !saySoAsk(a) || a.Owner != requestOwner(ctx) || !s.staleBrowserSignIn(ctx) {
		return ""
	}
	return SaySoAskStepUpWhy()
}

// staleBrowserSignIn reports whether ctx is a signed-in browser whose sign-in
// is outside the step-up window now: the one case a say-so ask's form asks
// "Confirm it's you" first (saySoStepUpWhy, the Asks list's rows).
func (s *Server) staleBrowserSignIn(ctx context.Context) bool {
	p, ok := authz.From(ctx)
	return ok && p.Via == authz.ViaSession && !stepup.Fresh(ctx, s.stepUpNow())
}

// freshAnswerTTL is how long an answer given on a fresh sign-in counts as
// one: its delivery's grace and turn, with room for a busy chief.
func (s *Server) freshAnswerTTL() time.Duration {
	return s.deliveryGrace() + agentTurnBudget(agents.KindClaudeCode) + 5*time.Minute
}

// noteFreshAnswer records ask a, just answered on ctx's request, as answered
// on a fresh sign-in when it was: a signed-in browser (authz.ViaSession) of
// the very person recorded as answering it, whose sign-in is inside the
// step-up window now (stepup.Fresh, the approval card's rule).
func (s *Server) noteFreshAnswer(ctx context.Context, a attention.Ask) {
	p, ok := authz.From(ctx)
	if !ok || p.All() || p.Via != authz.ViaSession || p.UserID <= 0 || p.UserID != a.AnsweredByUser {
		return
	}
	if !stepup.Fresh(ctx, s.stepUpNow()) {
		return
	}
	s.freshAnswers.note(a.ID, time.Now().Add(s.freshAnswerTTL()))
}

// answerLaneRegistry is ask id -> the ccd lane its answer's delivery turn
// runs in (ccd's 103 for that turn: deliverAnswer), while it runs.
type answerLaneRegistry struct {
	mu    sync.Mutex
	lanes map[int64]string
}

func (r *answerLaneRegistry) set(id int64, lane string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lanes == nil {
		r.lanes = map[int64]string{}
	}
	r.lanes[id] = lane
}

func (r *answerLaneRegistry) clear(id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.lanes, id)
}

func (r *answerLaneRegistry) get(id int64) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.lanes[id]
	return l, ok
}
