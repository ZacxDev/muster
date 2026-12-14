package api

import (
	"context"
	"encoding/json"
	"html"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE OWNER'S ANSWER TO A CARD THAT PROPOSED A ROUTE: MUSTER MAKES THE ROUTE
// (migration 0230; docs/chief.md#an-answer-that-approves-a-route).
//
// Before this, a chief that asked "send this to session X?" with ask_owner got
// the owner's "Yes" from the Attention view as muster's note of the answer —
// a turn the owner did not type — and its route_to_session with owner_asked:
// true was refused, so the owner had to type the approval again.
//
// Now the card itself carries the route: ask_owner's proposes names the
// session and the EXACT text, stored (attention_asks.proposes) with what
// muster reads for the session — its name (which the chief can set with
// session_rename) and its host's place ("tmux work:1 @ tower", which it
// cannot) — and the card's two option labels, muster's own ("Send this
// text", "Don't send"). Every surface that answers the card draws the
// proposal as muster's own block, open and ABOVE the question, outside the
// markdown the chief's question is drawn with (ui.AskProposalHTML,
// askProposalHTML); every other surface gets a link (see WHERE). When the
// owner's approving answer is RECORDED, muster sends that text to that session
// as the owner's request — itself, at once, in the answer path
// (routeApprovedProposal). The chief's owner_asked is untouched: it still
// passes only in a turn the owner typed.
//
// 🔴 WHAT MAKES IT THE OWNER'S, each its own check:
//
//  1. WHO: the approving answer is the owner's, or on a team's chief a
//     person's who is an operator or a manager of the team now and whose
//     sign-in is fresh (proposalAnswerer, and the typed line's rule:
//     typerSpeaksForOwner marks a member's line only on a fresh sign-in),
//     checked on the request before the answer is recorded and on the stored
//     row after.
//  2. WHERE: the card itself, in a signed-in browser, on a surface that draws
//     the proposal open above the question: today the asks queue and the ask
//     page. THE answer form refuses to draw itself for a proposing card
//     whose caller did not draw the block (askAnswerFormHTML, askFormPlace.
//     drawnProposal): every other surface that shows the card — the morning
//     report, any future one — shows a link to the ask page instead.
//     NEVER the phone's notification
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
	proposalRoutingOff   = "session routing is off on this server, so a question cannot propose a route; ask without proposes"
	proposalTargetDown   = "proposes.subject cannot take a routed request now: "
)

// The proposing card's two buttons: muster's words, never the chief's — and
// naming nothing the chief can set (the session is named in the block, by
// the host's place beside its name).
const (
	proposalApprove  = "Send this text"
	proposalDontSend = "Don't send"
)

// proposalRefusedRoutingOff is the outcome of a card approved while routing is
// off (one raised while it was on): settled, routed nothing.
const proposalRefusedRoutingOff = "refused:session routing is off on this server"

// The proposal's refusals at the answer, as the owner reads them. Each is
// returned before the answer is recorded: the card stays open.
const (
	proposalAnswerOnTheCard = "Not sent: approve this route on the card itself, in muster or the phone app, where its " +
		"text is shown whole; a notification's button cannot approve it."
	proposalAnswerNotOwners = "Not sent: only the chief's owner (or an operator or a manager of its team) can approve this route."
)

// proposalFor checks ask_owner's proposes and returns it as stored — with
// muster's name for the session and muster's approve label — or the refusal.
// Its target and text are checked again by the route itself when muster makes
// it.
func (s *Server) proposalFor(ctx context.Context, p *ui.OwnerAskProposal) (*attention.Proposal, string) {
	if p == nil {
		return nil, ""
	}
	out := attention.Proposal{Tool: strings.TrimSpace(p.Tool)}
	if out.Tool != routeToSessionToolName {
		return nil, proposalToolRefusal
	}
	if !routesOn(s.ext) {
		return nil, proposalRoutingOff
	}
	sub, err := focus.ParseSubject(strings.TrimSpace(p.Subject))
	text, ok := cleanPrompt(p.Text)
	if err != nil || sub.Kind != focus.KindMirror || !ok || text == "" || len(text) > maxRequestBytes {
		return nil, proposalRouteRefusal
	}
	if utf8.RuneCountInString(text) > attention.MaxProposalTextRunes {
		return nil, proposalTextTooLong
	}
	// The session as muster names it, read now: a target that cannot take a
	// route now is refused before anything is asked.
	t, refused := s.resolveRouteTarget(ctx, sub)
	if refused != "" {
		var why struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal([]byte(refused), &why)
		return nil, proposalTargetDown + firstNonBlank(why.Error, "it is not one of your owner's sessions")
	}
	out.Subject, out.Text, out.SubjectName = sub.String(), text, t.label
	out.SubjectWhere = t.window.WhereTarget()
	out.Approve = proposalApprove
	return &out, ""
}

// proposalOptions is a proposing card's two stored options, in order.
func proposalOptions(p *attention.Proposal) []string {
	return []string{p.Approve, proposalDecline(p)}
}

// proposalDecline is a proposing card's declining option: muster's words for
// its kind (a call-invite card's, call_invite.go, or a route's).
func proposalDecline(p *attention.Proposal) string {
	if p.Tool == callInviteToolName {
		return callInviteDecline
	}
	return proposalDontSend
}

// askProposalHTML is the proposal block of ask it (ui.AskProposalHTML), ""
// for an ask with none: drawn from the STORED proposal, never from the
// question. A surface that answers the card draws it ABOVE the question and
// hands the same string to its answer form (askFormPlace.drawnProposal).
func askProposalHTML(it attentionItem) string {
	if it.ask == nil || it.ask.Proposes == nil {
		return ""
	}
	p := it.ask.Proposes
	return ui.AskProposalHTML(ui.AskProposal{Approve: p.Approve, Decline: proposalDecline(p), SubjectName: p.SubjectName,
		SubjectWhere: p.SubjectWhere, Subject: p.Subject, Text: p.Text, CallInvite: p.Tool == callInviteToolName}) + "\n"
}

// proposalFormRefused reports whether the answer form of ask it must not be drawn
// with p: it is a proposing card and p's caller did not draw its block.
// THE one rule behind "no approval without the text on the same card".
func proposalFormRefused(it attentionItem, p askFormPlace) bool {
	want := askProposalHTML(it)
	return want != "" && p.drawnProposal != want
}

// proposalOpenItHTML stands in for a proposing card's answer form where the
// block is not drawn: a link to the ask page, which draws it, and the row's
// Dismiss.
func proposalOpenItHTML(it attentionItem, dismiss string) string {
	return `<div class="flex min-w-0 items-center gap-2" data-ask-proposal-elsewhere><p class="min-w-0 flex-1 break-words text-sm text-fg2">` +
		`This question proposes sending a text to one of your sessions. <a class="font-semibold text-accent" href="` +
		html.EscapeString(askPagePath(it.AskID)) + `">Open it to see the text and decide</a></p>` + dismiss + "</div>\n"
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
	case p.UserID != a.Owner && !stepup.Admit(ctx, s.stepUpNow()):
		// A team member's approval needs a fresh sign-in, as a member's typed
		// line does (typerSpeaksForOwner). The route is made on this same
		// request (routeApprovedProposal), so the check stands for it.
		return errStepUpRefused(proposalAnswerStale)
	}
	return nil
}

// proposalAnswerStale refuses a team member's approval on a stale sign-in.
const proposalAnswerStale = "Not sent: confirm it's you, then approve this route again."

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
	// 🔴 ROUTING CAN BE OFF NOW for a card raised while it was on: the one
	// use is claimed and settled refused, routing nothing (no routes store
	// to call), and the delivered answer tells the chief.
	outcome := proposalRefusedRoutingOff
	if routesOn(s.ext) {
		outcome = s.makeProposedRoute(pctx, *a)
	}
	if err := st.SettleProposal(pctx, a.ID, outcome); err != nil {
		s.logger.Printf("attention: ask %d: record its route (%s): %v", a.ID, outcome, err)
	}
	a.ProposalOutcome = outcome
	s.logger.Printf("attention: ask %d: the owner's approved route: %s", a.ID, outcome)
}

// routeProposalStore is the attention store's one-use record of a proposal
// (migration 0230); found by assertion. A store without it routes nothing.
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
	if p.Tool == callInviteToolName {
		// A call-invite card (call_invite.go): muster's own call-invite
		// prompt is routed, never the card's text; HQ is asked at the paste.
		return s.makeApprovedCallInvite(ctx, chief, a)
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
	if a.Proposes.Tool == callInviteToolName {
		return callInviteDeliveryLine(a)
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
