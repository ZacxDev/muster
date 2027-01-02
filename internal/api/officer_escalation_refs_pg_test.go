package api

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
)

// (d) A reference to ANOTHER user's draft renders nothing: the card is read
// under the viewer's own principal, and row-level security hides the row —
// no card, no error, no hint one exists. The viewer's own draft beside it is
// the positive control.
func TestAnotherUsersDraftReferenceRendersNothing(t *testing.T) {
	w := newOutboundWorld(t, true)
	theirs := sentDraftOf(t, w, w.other, "THEIR-PRIVATE-POST")
	mine := sentDraftOf(t, w, 1, "MY-OWN-POST")
	item := escalationClaim(t, w, "esc-d")
	out := w.call("officer_complete", `{"item_id":"`+item+`","headline":"Finished the item","outcome":"escalated","summary":"s","question":"Which post goes first?","why":"Two drafts compete.",`+
		`"refs":[{"kind":"draft","id":`+strconv.FormatInt(theirs, 10)+`},{"kind":"draft","id":`+strconv.FormatInt(mine, 10)+`}]}`)
	if isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}
	w.srv.SweepOfficerAttention(context.Background())
	asks := officerAsks(t, w.srv)
	if len(asks) != 1 || len(asks[0].Refs) != 2 {
		t.Fatalf("asks %+v, want one carrying both references", asks)
	}
	page := askPageOf(t, w, asks[0].ID)
	if n := strings.Count(page, `data-ask-ref="draft"`); n != 1 || !strings.Contains(page, "MY-OWN-POST") {
		t.Fatalf("%d draft cards (want 1: the viewer's own, the positive control):\n%s", n, page)
	}
	if strings.Contains(page, "THEIR-PRIVATE-POST") || strings.Contains(page, "draft "+strconv.FormatInt(theirs, 10)) {
		t.Fatal("another user's draft leaked onto the ask page")
	}
}

// (f) An ask the officer put to its owner that EXPIRES unanswered escalates
// the item — and that escalation's ask is well-formed: headed by the
// expired ask's own question, with its options, and a why.
func TestAnExpiredOfficerAskEscalatesWithItsOwnQuestion(t *testing.T) {
	w := newOutboundWorld(t, true)
	item := escalationClaim(t, w, "esc-f")
	if out := w.call("officer_ask_person", `{"item_id":"`+item+`","to":"owner","question":"Use the blue banner?","options":["Blue","Red"]}`); isToolErr(out) {
		t.Fatalf("ask: %s", out)
	}
	asks := officerAsks(t, w.srv)
	if len(asks) != 1 || asks[0].Question != "Use the blue banner?" {
		t.Fatalf("asks %+v, want the officer's question alone, no preamble", asks)
	}
	sys := authz.System(context.Background())
	if _, err := w.f.pool.Exec(sys, `UPDATE attention_asks SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 second' WHERE id = $1`, asks[0].ID); err != nil {
		t.Fatal(err)
	}
	w.srv.SweepOfficerAttention(context.Background())
	w.srv.SweepOfficerAttention(context.Background())
	var esc *attention.Ask
	for _, a := range officerAsks(t, w.srv) {
		if a.ID != asks[0].ID {
			a := a
			esc = &a
		}
	}
	if esc == nil {
		t.Fatal("the expired ask raised no escalation")
	}
	if esc.Question != "Use the blue banner?" || strings.Join(esc.Options, "|") != "Blue|Red" || esc.Why == nil ||
		esc.Why.Text != "Your officer asked you this and the deadline passed without an answer, so the item is waiting on you." {
		t.Fatalf("the expiry's escalation: question %q, options %q, why %+v; want the expired ask's own question and options, and a why", esc.Question, esc.Options, esc.Why)
	}
	if esc.Context == nil || !esc.Context.Escalated {
		t.Fatalf("the expiry's escalation carries no escalation context: %+v", esc.Context)
	}
}
