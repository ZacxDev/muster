package api

import (
	"context"
	"errors"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
)

// ---------------------------------------------------------------------------
// PUSHES THAT DECIDE NOTHING ARE NOT SENT (docs/push.md "What is not pushed").
//
// A push is for a decision only the owner can make. Two kinds of ask are
// filed and listed as before, but reach the owner's devices differently:
//
//   - MUSTER'S OWN ROUTING ASK about a plugin message nothing routed
//     (raiseMessageAsk: a direct message or agent mail muster could not
//     place in a session) is listed on the Asks page and counted in the badge,
//     and never pushed — not when filed (askFiled), not when its suggested
//     replies arrive (repushAsk). Its answer settles the message and sends
//     nothing to anybody, so nothing waits on the owner's phone.
//   - A QUESTION A SESSION PUT TO THE CHIEF (chief_ask) is the chief's to
//     answer, and it usually does within a minute. It is never pushed when
//     filed (as before); it is pushed to the owner only once it has been open
//     for chiefQuestionGrace (escalateChiefQuestions, on the attention sweep),
//     and never once the chief answered it or it closed.
//
// 🔴 A WITHDRAWAL IS SENT ONLY FOR A NOTIFICATION THAT CAN HAVE BEEN SHOWN
// (askWithdrawalOwed): settling one of these asks sent a withdrawal to every
// device for a notification that never existed. The rule is the push's own
// rule turned round, read from the ask's own row, so it holds across a
// restart: a question to the chief settled inside its grace was never pushed;
// a routing ask filed by this process was never pushed. Anything else — and an
// ask whose creation time is unknown — is withdrawn as before.
// ---------------------------------------------------------------------------

// chiefQuestionGrace is how long a question a session put to the chief waits
// for the chief before its owner is told. The chief answers in under a minute
// as a rule; five covers a busy chief's turn.
const chiefQuestionGrace = 5 * time.Minute

// mustersRoutingAsk reports whether a is muster's own open question about a
// plugin message nothing routed (raiseMessageAsk, the only path that files a
// system ask with a plugin message). Its noted twin (noteMessage) is a notice
// filed closed, and pushes nothing already.
func mustersRoutingAsk(a attention.Ask) bool {
	return a.Asker.System && a.Asker.AgentID <= 0 && a.PluginMessageID > 0 && a.Kind == attention.KindAsk
}

// askPushedWhenFiled reports whether filing ask a pushes it: every ask but
// muster's own routing ask and a question put to the chief.
func askPushedWhenFiled(a attention.Ask) bool {
	return !mustersRoutingAsk(a) && !a.ToChief
}

// askWithdrawalOwed reports whether settling ask a at now must withdraw its
// notification from the owner's devices: false only when no notification can
// have been shown — a question to the chief settled before its grace ran out
// (escalateChiefQuestions pushes none sooner), or a routing ask this process
// filed (an earlier process, an earlier release, did push them).
func (s *Server) askWithdrawalOwed(a attention.Ask, now time.Time) bool {
	if a.CreatedAt.IsZero() {
		return true
	}
	switch {
	case a.ToChief:
		return !now.Before(a.CreatedAt.Add(chiefQuestionGrace))
	case mustersRoutingAsk(a):
		return a.CreatedAt.Before(s.startedAt)
	}
	return true
}

// chiefQuestionTitleSuffix follows the asking session's name in the title of
// an unanswered question to the chief.
const chiefQuestionTitleSuffix = " asked your chief, still unanswered"

// escalateChiefQuestions pushes each owner every question a session put to
// their chief that is still open chiefQuestionGrace after it was asked: once
// per question in this process, re-read as its owner just before the push (a
// question the chief answered meanwhile pushes nothing). A question whose
// grace ran out before this process started is not pushed (an earlier process
// was due to, and a restart never re-notifies). The push opens the asking
// session's page when muster can name it, else the Asks page. On the
// attention sweep.
func (s *Server) escalateChiefQuestions(ctx context.Context) {
	if s.ext.Attention == nil {
		return
	}
	now := s.now()
	due, err := s.ext.Attention.ChiefQuestionsOverdue(ctx, now.Add(-chiefQuestionGrace), attentionDeliveryBatch)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			s.logger.Printf("chief_ask: overdue questions: %v", err)
		}
		return
	}
	open := make(map[int64]bool, len(due))
	for _, q := range due {
		open[q.ID] = true
		if q.CreatedAt.Add(chiefQuestionGrace).Before(s.startedAt) || s.chiefEscalated(q.ID) {
			continue
		}
		octx := s.attentionPrincipal(ctx, q.Owner)
		cur, err := s.ext.Attention.Get(octx, q.ID)
		if err != nil || !cur.ToChief || cur.Status != attention.Open || !s.claimChiefEscalation(q.ID) {
			continue
		}
		it := s.askPushItem(octx, cur)
		// The owner answers it where the session waits, never with a chip:
		// the question is the chief's, and its page is the session's.
		it.noActions = true
		it.pushTitle = capSenderWho(it, itemWho(it)) + chiefQuestionTitleSuffix
		if p := s.attentionSessionPath(octx, cur.Owner, it); p != "" {
			it.pushURL = p
		} else {
			it.pushURL = attentionPath
		}
		s.attentionNotify(cur.Owner, it)
		s.logger.Printf("chief_ask: question %d unanswered by the chief after %s: pushed to its owner", cur.ID, chiefQuestionGrace)
	}
	if len(due) < attentionDeliveryBatch {
		s.forgetChiefEscalations(open)
	}
}

// chiefEscalated reports whether question id was escalated in this process.
func (s *Server) chiefEscalated(id int64) bool {
	s.attention.mu.Lock()
	defer s.attention.mu.Unlock()
	return s.attention.chiefEscalated[id]
}

// claimChiefEscalation reports whether this call is the first to escalate
// question id in this process.
func (s *Server) claimChiefEscalation(id int64) bool {
	s.attention.mu.Lock()
	defer s.attention.mu.Unlock()
	if s.attention.chiefEscalated == nil {
		s.attention.chiefEscalated = map[int64]bool{}
	}
	if s.attention.chiefEscalated[id] {
		return false
	}
	s.attention.chiefEscalated[id] = true
	return true
}

// forgetChiefEscalations drops every escalated question not in open (it
// closed): the set never outgrows the questions still open.
func (s *Server) forgetChiefEscalations(open map[int64]bool) {
	s.attention.mu.Lock()
	defer s.attention.mu.Unlock()
	for id := range s.attention.chiefEscalated {
		if !open[id] {
			delete(s.attention.chiefEscalated, id)
		}
	}
}
