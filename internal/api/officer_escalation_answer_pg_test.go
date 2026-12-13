package api

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// ---------------------------------------------------------------------------
// AN ESCALATION'S ANSWER, END TO END (builtin.SettleEscalation): the officer
// reads the question beside the answer; the wall-time cap's "Drop it" closes
// the item; an item escalated before 0206 asks the fallback; an expired
// multi-select ask stays multi-select; and the reference cards render on the
// Asks feed and the officer's page, under the viewer's row-level security.
// ---------------------------------------------------------------------------

// onlyEscalationAsk is owner 1's one open officer ask after a sweep.
func onlyEscalationAsk(t *testing.T, w *outboundWorld) attention.Ask {
	t.Helper()
	w.srv.SweepOfficerAttention(context.Background())
	asks := officerAsks(t, w.srv)
	if len(asks) != 1 {
		t.Fatalf("%d officer asks, want 1: %+v", len(asks), asks)
	}
	return asks[0]
}

// answerAsk answers owner 1's ask id and sweeps the answer back.
func answerAsk(t *testing.T, w *outboundWorld, id int64, answer string) {
	t.Helper()
	if _, err := w.srv.ext.Attention.Answer(w.srv.attentionPrincipal(context.Background(), 1), id, answer); err != nil {
		t.Fatal(err)
	}
	w.srv.SweepOfficerAttention(context.Background())
}

// itemStatus is item id's status and outcome.
func itemStatus(t *testing.T, w *outboundWorld, item string) (string, string) {
	t.Helper()
	var st string
	var outcome *string
	if err := w.f.pool.QueryRow(authz.System(context.Background()), `SELECT status, outcome FROM officer_items WHERE id = $1`, item).Scan(&st, &outcome); err != nil {
		t.Fatal(err)
	}
	if outcome == nil {
		return st, ""
	}
	return st, *outcome
}

// Y1: the officer's next claim reads "Q: <its question> / A: <the answer>".
func TestTheOfficerReadsTheEscalationsQuestionBesideItsAnswer(t *testing.T) {
	w := newOutboundWorld(t, true)
	item := escalationClaim(t, w, "esc-y1")
	if out := w.call("officer_complete", `{"item_id":"`+item+`","headline":"Finished the item","outcome":"escalated","summary":"About the launch thread.",`+
		`"question":"Post the launch thread again?","why":"It may not have gone out.","options":["Post it again","Leave it"]}`); isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}
	answerAsk(t, w, onlyEscalationAsk(t, w).ID, "Leave it")
	claim := w.call("officer_claim", `{"item_id":"`+item+`"}`)
	if isToolErr(claim) || !strings.Contains(claim, `"question":"Post the launch thread again?"`) || !strings.Contains(claim, `"answer":"Leave it"`) ||
		strings.Contains(claim, `"question":"escalation"`) {
		t.Fatalf("the officer's claim after the answer: %s\nwant the escalation's question beside the answer", claim)
	}
}

// Y4: an item escalated before 0206 (no stored question) asks the fallback,
// with its summary's first line as the why; its answer reaches the officer
// under that question.
func TestAnItemEscalatedBeforeTheQuestionAsksTheFallback(t *testing.T) {
	w := newOutboundWorld(t, true)
	item := escalationClaim(t, w, "esc-old")
	if out := w.call("officer_complete", `{"item_id":"`+item+`","headline":"Finished the item","outcome":"escalated","summary":"Two drafts compete for Monday.\nThe detail.",`+
		`"question":"Q?","why":"W."}`); isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}
	// As an item escalated before migration 0206 reads: no escalation.
	if _, err := w.f.pool.Exec(authz.System(context.Background()), `UPDATE officer_items SET escalation = NULL WHERE id = $1`, item); err != nil {
		t.Fatal(err)
	}
	a := onlyEscalationAsk(t, w)
	const fallback = "Your officer handed this item to you. What should it do next?"
	if a.Question != fallback || a.Why == nil || a.Why.Text != "Two drafts compete for Monday." || len(a.Options) != 0 {
		t.Fatalf("the old item's ask: question %q why %+v options %q; want the fallback, the summary's first line", a.Question, a.Why, a.Options)
	}
	answerAsk(t, w, a.ID, "Monday's first")
	if claim := w.call("officer_claim", `{"item_id":"`+item+`"}`); !strings.Contains(claim, `"question":"`+fallback+`"`) || !strings.Contains(claim, `"answer":"Monday's first"`) {
		t.Fatalf("the officer's claim: %s; want the fallback question beside the answer", claim)
	}
}

// G1: an expired MULTI-SELECT ask escalates as a multi-select ask, its
// options its own.
func TestAnExpiredMultiSelectAskEscalatesMultiSelect(t *testing.T) {
	w := newOutboundWorld(t, true)
	item := escalationClaim(t, w, "esc-multi")
	if out := w.call("officer_ask_person", `{"item_id":"`+item+`","to":"owner","question":"Which banners?","options":["Blue","Red","Green"],"multi":true}`); isToolErr(out) {
		t.Fatalf("ask: %s", out)
	}
	asks := officerAsks(t, w.srv)
	if len(asks) != 1 || !asks[0].Multi {
		t.Fatalf("the officer's ask: %+v, want one multi-select ask", asks)
	}
	if _, err := w.f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 second' WHERE id = $1`, asks[0].ID); err != nil {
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
	if esc == nil || esc.Question != "Which banners?" || strings.Join(esc.Options, "|") != "Blue|Red|Green" || !esc.Multi {
		t.Fatalf("the expiry's escalation: %+v; want its question and options, multi-select kept", esc)
	}
}

// overrunEscalationJSON is the wall-time cap's escalation as the store keeps
// it (officers.OverrunEscalation), as a literal.
const overrunEscalationJSON = `{"question":"Marketing officer (Example) ran out of time on a note from its plugin. What should happen?",` +
	`"why":"muster stopped it after 30 minutes, before it finished. Try again sends the work back to it; Drop it closes it with nothing done.",` +
	`"options":["Try again","Drop it"],"drop_on":["Drop it"]}`

// Y2: the cap's ask offers Try again and Drop it; Drop it closes the item
// (done, no_action: nothing goes back to the officer), Try again sends it
// back with the cap's question beside the answer.
func TestTheWallTimeCapsAnswersEndToEnd(t *testing.T) {
	w := newOutboundWorld(t, true)
	capped := func(subject string) (string, attention.Ask) {
		t.Helper()
		item := escalationClaim(t, w, subject)
		if out := w.call("officer_complete", `{"item_id":"`+item+`","headline":"Finished the item","outcome":"escalated","summary":"Stopped by muster at the wall-time cap.","question":"Q?","why":"W."}`); isToolErr(out) {
			t.Fatalf("complete: %s", out)
		}
		// As the wake loop completes a capped item (Completion.Escalation).
		if _, err := w.f.pool.Exec(authz.System(context.Background()), `UPDATE officer_items SET escalation = $2::jsonb WHERE id = $1`, item, overrunEscalationJSON); err != nil {
			t.Fatal(err)
		}
		a := onlyEscalationAsk(t, w)
		if a.Question != "Marketing officer (Example) ran out of time on a note from its plugin. What should happen?" || strings.Join(a.Options, "|") != "Try again|Drop it" {
			t.Fatalf("the cap's ask: %q %q", a.Question, a.Options)
		}
		return item, a
	}
	drop, a := capped("cap-drop")
	answerAsk(t, w, a.ID, "Drop it")
	if st, outcome := itemStatus(t, w, drop); st != "done" || outcome != "no_action" {
		t.Fatalf("Drop it left the item %s/%s, want done/no_action", st, outcome)
	}
	if out := w.call("officer_claim", `{"item_id":"`+drop+`"}`); !isToolErr(out) {
		t.Fatalf("a dropped item could be claimed again: %s", out)
	}
	retry, a := capped("cap-retry")
	answerAsk(t, w, a.ID, "Try again")
	if st, _ := itemStatus(t, w, retry); st != "open" {
		t.Fatalf("Try again left the item %s, want open", st)
	}
	if claim := w.call("officer_claim", `{"item_id":"`+retry+`"}`); !strings.Contains(claim, `"answer":"Try again"`) ||
		!strings.Contains(claim, `ran out of time on a note from its plugin. What should happen?`) {
		t.Fatalf("Try again: the officer's claim %s; want the cap's question beside the answer", claim)
	}
}

// Y4: an escalation's reference cards render on the Asks feed's card and on
// the officer's page (its "Needs you" card), not only on the ask's page.
func TestReferenceCardsRenderOnTheAsksFeedAndTheOfficersPage(t *testing.T) {
	w := newOutboundWorld(t, true)
	draft := sentDraftOf(t, w, 1, "FEED-REF-POST")
	item := escalationClaim(t, w, "esc-feed")
	if out := w.call("officer_complete", `{"item_id":"`+item+`","headline":"Finished the item","outcome":"escalated","summary":"s","question":"Send it again?","why":"Unsure it went out.",`+
		`"refs":[{"kind":"draft","id":`+strconv.FormatInt(draft, 10)+`}]}`); isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}
	onlyEscalationAsk(t, w)
	cookie := func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) }
	card := regexp.MustCompile(`(?s)<li [^>]*data-ask-ref="draft"[^>]*>.*?</li>`)
	for name, path := range map[string]string{"the Asks feed": "/attention", "the officer's page": officersPagePath + "/" + builtinOfficerID} {
		rec := w.do(http.MethodGet, path, "", cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", name, rec.Code)
		}
		c := card.FindString(rec.Body.String())
		if !strings.Contains(c, "FEED-REF-POST") || !strings.Contains(c, "Sent — posted") || !strings.Contains(c, "data-ask-ref-final") {
			t.Fatalf("%s draws no live draft reference card:\n%s", name, c)
		}
	}
}

// Y4 + G2: an item and a content entry reference render for their owner (the
// positive control) and as NOTHING for another user, the same refs read
// under each viewer's principal; the item's card says what it is in words,
// its subject key only behind the ⓘ.
func TestItemAndContentEntryRefsFollowTheViewer(t *testing.T) {
	w := newOutboundWorld(t, true)
	id, _, err := w.store.Enqueue(w.ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "plugin.reply", SubjectKey: "x:reply:1865000000000000777"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	set := w.createSet(t, 24, 3, entry("ref-entry", "ENTRY-BODY"))
	if len(set.Entries) != 1 {
		t.Fatalf("the set has %d entries", len(set.Entries))
	}
	refs := []askref.Ref{{Kind: askref.KindItem, ID: id}, {Kind: askref.KindContentEntry, ID: set.Entries[0].ID}}
	mine := w.srv.askRefCards(w.srv.attentionPrincipal(context.Background(), 1), refs)
	if len(mine) != 2 || mine[0].Kind != askref.KindItem || mine[1].Kind != askref.KindContentEntry || !strings.Contains(mine[1].Excerpt, "ENTRY-BODY") {
		t.Fatalf("the owner's cards: %+v; want the item's and the entry's", mine)
	}
	it := mine[0]
	if it.Title != "A reply to one of your posts" || it.Excerpt != "For Marketing officer (Example)" || it.State != "In the queue" ||
		strings.Contains(it.Title+it.Excerpt+it.State, "1865000000000000777") || !strings.Contains(it.Code, "x:reply:1865000000000000777") {
		t.Fatalf("the item's card: %+v; want plain words on top, the subject key only in its ⓘ", it)
	}
	if theirs := w.srv.askRefCards(w.srv.attentionPrincipal(context.Background(), w.other), refs); len(theirs) != 0 {
		t.Fatalf("another user reads %d of owner 1's references: %+v; want none", len(theirs), theirs)
	}
	html := askRefsHTML("k", w.srv.askRefCards(w.srv.attentionPrincipal(context.Background(), w.other), refs))
	if html != "" {
		t.Fatalf("another user's render of the references: %q, want nothing", html)
	}
}
