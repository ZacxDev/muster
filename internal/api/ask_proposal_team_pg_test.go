package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
)

// A TEAM chief's proposing card (ask_answer_authority.go proposalAnswerRefusal):
// a member approves it only as an operator or a manager of the team, and only
// on a fresh sign-in — a member's typed line's rule (typerSpeaksForOwner). A
// refused approval records nothing: the card stays open.
func TestATeamMembersApprovalNeedsAnOperatorOnAFreshSignIn(t *testing.T) {
	td := newTeamDispatchWorld(t)
	srv := td.w.srv
	if srv.ext.Attention == nil {
		t.Fatal("control: the team world has no attention store")
	}
	const approve = "Send this to work:1 @ tower"
	card, err := srv.ext.Attention.Create(td.teamCtx, attention.New{Asker: callerOfAgent(td.chief).asker, Question: "Send it?",
		Options: []string{approve, "Don't send"}, OwnerCard: true, Proposes: &attention.Proposal{Approve: approve,
			Tool: "route_to_session", Subject: "mirror:" + routeSID, SubjectName: "work:1 @ tower", Text: proposedText}})
	if err != nil {
		t.Fatal(err)
	}
	// The member's card asks for a fresh sign-in in place: its answer form is
	// the confirm dialog's (data-step-up-form, with its sentence).
	bctx := td.personCtx(td.w.b.uid, authz.ViaSession, false)
	it := srv.askItemNow(bctx, card)
	it.stepUpWhy = srv.cardStepUpWhy(bctx, card)
	feed := askFeedCardHTML(it, time.Now())
	if !strings.Contains(feed, ` data-step-up-form data-step-up-why="Sending a text to one of your team&#39;s sessions needs a sign-in from the last `) {
		t.Errorf("the member's card does not confirm in place:\n%s", feed)
	}
	open := func(what string) {
		t.Helper()
		a, err := srv.ext.Attention.Get(td.teamCtx, card.ID)
		if err != nil || a.Status != attention.Open || a.ProposalOutcome != "" {
			t.Fatalf("%s: the card is %s, outcome %q (%v); want still open and unused", what, a.Status, a.ProposalOutcome, err)
		}
	}
	// The operator, on a stale sign-in: asked to confirm, nothing recorded.
	_, err = srv.answerAskFrom(td.personCtx(td.w.b.uid, authz.ViaSession, false), card.ID, approve, attention.AnswerSource{})
	if !isStepUpRefusal(err) || !strings.Contains(err.Error(), "Not sent: confirm it's you, then approve this route again.") {
		t.Fatalf("the operator's stale approval: %v; want the step-up refusal", err)
	}
	open("after the stale approval")
	// A viewer, on a fresh sign-in: not one who may approve.
	_, err = srv.answerAskFrom(td.personCtx(td.v.uid, authz.ViaSession, true), card.ID, approve, attention.AnswerSource{})
	if err == nil || !strings.Contains(err.Error(), "Not sent: only the chief's owner (or an operator or a manager of its team) can approve this route.") {
		t.Fatalf("a viewer's approval: %v; want refused as not one who may approve", err)
	}
	open("after the viewer's approval")
	// The operator, on a fresh sign-in: taken (routing is off in this world,
	// so the card's one use is settled refused).
	if _, err := srv.answerAskFrom(td.personCtx(td.w.b.uid, authz.ViaSession, true), card.ID, approve, attention.AnswerSource{}); err != nil {
		t.Fatalf("the operator's fresh approval: %v", err)
	}
	a, err := srv.ext.Attention.Get(td.teamCtx, card.ID)
	if err != nil || a.Status != attention.Answered || a.AnsweredByUser != td.w.b.uid {
		t.Fatalf("after the fresh approval: %+v (%v)", a, err)
	}
}
