package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE OWNER'S ANSWER TO A CARD THAT PROPOSED A ROUTE: MUSTER MAKES THE ROUTE
// (migration 0229; docs/chief.md#an-answer-that-approves-a-route).
//
// Before this, a chief that asked "send this to session X?" with ask_owner got
// the owner's "Yes" from the Attention view as muster's note of the answer —
// a turn the owner did not type — and its route_to_session with owner_asked:
// true was refused, so the owner had to type the approval again.
//
// Now the card itself carries the route: ask_owner's proposes names the
// session, the EXACT text and the option that approves it, all stored
// (attention_asks.proposes). muster heads the card with its own line, the
// session and the text in full. When the owner's approving answer is
// RECORDED, muster sends that text to that session as the owner's request —
// itself, at once, in the answer path (routeApprovedProposal). The chief's
// owner_asked is untouched: it still passes only in a turn the owner typed.
//
// 🔴 WHAT MAKES IT THE OWNER'S, each its own check:
//
//  1. WHO: the approving answer is the owner's, or on a team's chief a
//     person's who is an operator or a manager of the team now
//     (proposalAnswerer, the typed line's rule), checked on the request
//     before the answer is recorded and on the stored row after.
//  2. WHERE: the card itself, in a signed-in browser (the Attention view,
//     the ask page, the phone app's page). NEVER the phone's notification
//     action, whose lock screen may cut the text (approvalSurfaceRefusal's
//     precedent, #546) — and a proposing card's push carries no answer chips
//     at all (proposalCardFiled). Never a mirrored session's attention_answer.
//  3. WHAT: exactly the stored session and text: nothing at answer time is
//     read from the chief, the question or any turn.
//  4. ONCE: one conditional UPDATE claims the card's one use
//     (attention.ClaimProposal) before anything is routed; an ask is answered
//     once besides.
//
// A refused route (the window gone, a host offline) is recorded, and the
// answer still reaches the chief, saying so, to tell the owner.
// ---------------------------------------------------------------------------

// The proposal's refusals, at ask_owner.
const (
	proposalToolRefusal  = "proposes.tool is route_to_session: a question can propose one route"
	proposalRouteRefusal = "a proposal names subject (\"mirror:<claude session id>\") and text, the exact text to send"
	proposalTextTooLong  = "proposes.text is over 2000 characters: shorten it (the card shows it whole)"
)

// The proposal's refusals at the answer, as the owner reads them. Each is
// returned before the answer is recorded: the card stays open.
const (
	proposalAnswerOnTheCard = "Not sent: approve this route on the card itself, in muster or the phone app, where its " +
		"text is shown whole; a notification's button cannot approve it."
	proposalAnswerNotOwners = "Not sent: only the chief's owner (or an operator or a manager of its team) can approve this route."
)

// proposalOf checks ask_owner's proposes and returns it as stored, or the
// refusal. Its target and text are checked again by the route itself when
// muster makes it.
func proposalOf(p *ui.OwnerAskProposal) (*attention.Proposal, string) {
	if p == nil {
		return nil, ""
	}
	out := attention.Proposal{Approve: strings.TrimSpace(p.Approve), Tool: strings.TrimSpace(p.Tool)}
	if out.Tool != routeToSessionToolName {
		return nil, proposalToolRefusal
	}
	sub, err := focus.ParseSubject(strings.TrimSpace(p.Subject))
	text, ok := cleanPrompt(p.Text)
	if err != nil || sub.Kind != focus.KindMirror || !ok || text == "" || len(text) > maxRequestBytes {
		return nil, proposalRouteRefusal
	}
	if utf8.RuneCountInString(text) > attention.MaxProposalTextRunes {
		return nil, proposalTextTooLong
	}
	out.Subject, out.Text = sub.String(), text
	return &out, ""
}

// proposalCardQuestion is a proposing card's stored question: muster's own
// line naming the option, the session and the text IN FULL, then the
// chief's question. Built from the stored proposal, never from the question.
func proposalCardQuestion(p *attention.Proposal, question string) string {
	lines := strings.Split(strings.ReplaceAll(p.Text, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return "muster: answering " + strconv.Quote(p.Approve) + " sends the text below to session " + p.Subject +
		" as your request, once, the moment you answer. Any other answer sends nothing.\n\n" +
		strings.Join(lines, "\n") + "\n\n" + question
}

// proposalAnswerer reports whether person speaks for owner on a proposing
// card: they ARE the owner, or owner is a team and they are an operator or a
// manager of it now (teamOperatorNow: a fresh read). THE one test, for the
// request (proposalAnswerRefusal) and the stored row (routeApprovedProposal).
func (s *Server) proposalAnswerer(ctx context.Context, owner, person int64) bool {
	switch {
	case person <= 0 || owner <= 0:
		return false
	case person == owner:
		return true
	}
	return s.ownerIsTeam(ctx, owner) && s.teamOperatorNow(ctx, person, owner)
}

// proposalAnswerRefusal is why answer to card id cannot approve its route
// from this request, nil when it can (or when it approves nothing). Checked
// BEFORE the answer is recorded, so a refusal leaves the card open.
func (s *Server) proposalAnswerRefusal(ctx context.Context, id int64, answer string, src attention.AnswerSource) error {
	if s.ext.Attention == nil {
		return nil
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || a.Proposes == nil || a.Status != attention.Open || strings.TrimSpace(answer) != a.Proposes.Approve {
		return nil // not an approving answer to an open proposing card: the answer path decides
	}
	p, ok := authz.From(ctx)
	switch {
	case !ok || p.Via == authz.ViaDevice || src.ViaSession():
		return errReleaseRefused(proposalAnswerOnTheCard)
	case p.Via != authz.ViaSession || !s.proposalAnswerer(ctx, a.Owner, p.UserID):
		return errReleaseRefused(proposalAnswerNotOwners)
	}
	return nil
}

// routeApprovedProposal makes the route card a proposed, once, when a — just
// recorded — is its approving answer from the card's own surface by its
// owner (see the header). It records what it did on the card
// (ProposalOutcome), which the delivered answer tells the chief.
func (s *Server) routeApprovedProposal(ctx context.Context, a *attention.Ask) {
	if a.Proposes == nil || !a.Approved() || a.AnsweredVia.Via != attention.ViaBrowser ||
		!s.proposalAnswerer(ctx, a.Owner, a.AnsweredByUser) || s.ext.Agents == nil {
		return
	}
	st, ok := s.ext.Attention.(routeProposalStore)
	if !ok {
		return
	}
	pctx := s.attentionPrincipal(ctx, a.Owner)
	if won, err := st.ClaimProposal(pctx, a.ID); err != nil || !won {
		if err != nil {
			s.logger.Printf("attention: ask %d: claim its proposal: %v", a.ID, err)
		}
		return
	}
	outcome := s.makeProposedRoute(pctx, *a)
	if err := st.SettleProposal(pctx, a.ID, outcome); err != nil {
		s.logger.Printf("attention: ask %d: record its route (%s): %v", a.ID, outcome, err)
	}
	a.ProposalOutcome = outcome
	s.logger.Printf("attention: ask %d: the owner's approved route: %s", a.ID, outcome)
}

// routeProposalStore is the attention store's one-use record of a proposal
// (migration 0229); found by assertion. A store without it routes nothing.
type routeProposalStore interface {
	ClaimProposal(ctx context.Context, id int64) (bool, error)
	SettleProposal(ctx context.Context, id int64, outcome string) error
}

// makeProposedRoute sends a's proposed text to its session as the owner's
// request, from the chief that asked: "routed:<route id>", or
// "refused:<why>". The route's owner row is muster's note of the approval,
// in the chat the chief asked in; the route's answer comes back there.
func (s *Server) makeProposedRoute(ctx context.Context, a attention.Ask) string {
	p := a.Proposes
	chief, err := s.ext.Agents.Get(ctx, a.Asker.AgentID)
	if err != nil || chief.OwnerID != a.Owner {
		return "refused:the chief that asked could not be read"
	}
	sub, err := focus.ParseSubject(p.Subject)
	if err != nil {
		return "refused:" + p.Subject + " is not a session"
	}
	sess, err := s.answerSession(ctx, chief, a.AskedSession)
	if err != nil {
		return "refused:the chief's chat could not be opened"
	}
	note, err := s.ext.Agents.AddChatMessage(ctx, agents.ChatMessage{AgentID: chief.ID, SessionID: sess.ID, Role: "user",
		Content: "muster: your owner approved the route attention #" + strconv.FormatInt(a.ID, 10) + " proposed: muster sends " +
			"the text it showed them to " + p.Subject + " as their request."})
	if err != nil {
		return "refused:the approval could not be recorded in the chief's chat"
	}
	it := routedItem{req: &routedRequest{text: p.Text, owner: note, answer: &a}}
	r, _, refused := s.routeItem(ctx, chief.ID, a.Owner, it, sub, plugins.RouteOrigin{})
	if refused != "" {
		if err := s.ext.Agents.DeleteChatMessage(ctx, chief.ID, note.ID); err != nil {
			s.logger.Printf("attention: ask %d: remove the note of a refused route: %v", a.ID, err)
		}
		var why struct {
			Error string `json:"error"`
		}
		if json.Unmarshal([]byte(refused), &why) != nil || why.Error == "" {
			why.Error = "the session could not take it"
		}
		return "refused:" + why.Error
	}
	return "routed:" + r.RouteID
}

// proposalDeliveryLine is muster's sentence, in the delivered answer's
// preface, on what became of a proposing card's route: "" for a card with no
// proposal. Its words are muster's own and the ids are checked shapes.
func proposalDeliveryLine(a attention.Ask) string {
	if a.Proposes == nil {
		return ""
	}
	switch out := a.ProposalOutcome; {
	case strings.HasPrefix(out, "routed:") && plugins.ValidRouteID(strings.TrimPrefix(out, "routed:")):
		return " Your owner approved the route your question proposed, so muster has ALREADY sent its text to " + a.Proposes.Subject +
			" as their request (route_id " + strings.TrimPrefix(out, "routed:") + "); its answer comes back to you here. Do not route it again."
	case strings.HasPrefix(out, "refused:"):
		return " Your owner approved the route your question proposed, but muster could not send it to " + a.Proposes.Subject +
			", so nothing was sent; tell your owner."
	}
	return " muster sent nothing for the route your question proposed."
}
