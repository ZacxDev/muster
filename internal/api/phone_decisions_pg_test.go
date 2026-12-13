package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/plugins"
)

// BUTTONS ON THE PHONE FOR AN OFFICER'S DECISIONS (phone_decisions.go), over
// real Postgres: the outbound world (a builtin officer of user 1's, its
// bound plugin, its instance) with user 1's paired phone recording payload v2.
//
// The texts are fixture-neutral and pairwise distinct; no assertion's
// expected value is read back from the code under test.

// openCards is user 1's open asks whose push carries subject's buttons: read
// raw from the table (the column under test is not read back through the
// code that writes it), by their options' text.
func (w *outboundWorld) openCardsOn(subject string) []attention.Ask {
	w.t.Helper()
	rows, err := w.f.pool.Query(authz.System(w.ctx), `SELECT id FROM attention_asks WHERE owner_id = 1 AND status = 'open'
		AND phone_decision->>'subject' = $1 ORDER BY id`, subject)
	if err != nil {
		w.t.Fatal(err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			w.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	var out []attention.Ask
	for _, id := range ids {
		a, err := w.srv.ext.Attention.Get(w.ownerCtx(), id)
		if err != nil {
			w.t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

// oneCard is the one open card on subject.
func (w *outboundWorld) oneCard(subject string) attention.Ask {
	w.t.Helper()
	cs := w.openCardsOn(subject)
	if len(cs) != 1 {
		w.t.Fatalf("%d open phone cards on %s; want exactly 1", len(cs), subject)
	}
	return cs[0]
}

// approvals is how many plugin.draft.approved audit rows draft id has.
func (w *outboundWorld) approvals(id int64) int {
	w.t.Helper()
	var n int
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT count(*) FROM audit_log WHERE action = 'plugin.draft.approved' AND object = $1`,
		plugins.DraftObject(id)).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

const (
	phonePostA = "Muster puts the decision on your phone.\n\nTap Approve where you read it."
	phonePostB = "A second post, approved on its card in muster."
	phonePostC = "A third post, whose notification went stale."
)

// TestAnOfficersDraftOnThePhoneShowsItsTextAndApprovesIt: an officer's post
// is pushed to the phone with its EXACT text and two signed buttons, Approve
// and Reject, opening its card; the phone's Approve makes the SAME state
// change as the card's own Approve (CONTROL, the same world: a twin post
// approved through the card's route) — approved, bound to its text, no
// media — and the card is answered through the device door.
func TestAnOfficersDraftOnThePhoneShowsItsTextAndApprovesIt(t *testing.T) {
	w := newPhoneWorld(t, outboundFixture{})
	id := w.readyPost(phonePostA)
	card := w.oneCard(strconv.FormatInt(id, 10))
	p := pushFor(t, w.phone, card.ID)
	if got := strings.Join(buttonsOf(t, p), "|"); got != "Approve|Reject" {
		t.Fatalf("the draft's buttons: %q; want Approve|Reject", got)
	}
	if strings.Join(strings.Fields(p.Body), " ") != strings.Join(strings.Fields(phonePostA), " ") {
		t.Fatalf("the draft's notification body %q; want its exact text %q", p.Body, phonePostA)
	}
	if p.URL != "/attention?tab=drafts#draft-"+strconv.FormatInt(id, 10) {
		t.Fatalf("the draft's notification opens %q; want its card", p.URL)
	}
	rec, err := w.srv.answerAskFrom(w.phoneOf(1), card.ID, "Approve", attention.AnswerSource{})
	if err != nil {
		t.Fatalf("the phone's Approve: %v", err)
	}
	if rec.Status != attention.Answered || rec.AnsweredVia.Via != attention.ViaDevice {
		t.Fatalf("the card after the phone's Approve: %s via %q; want answered through the device door", rec.Status, rec.AnsweredVia.Via)
	}
	phone := w.draft(id)

	twin := w.readyPost(phonePostB)
	if r := w.approve(twin, bindingForm(phonePostB)); r.Code != http.StatusSeeOther {
		t.Fatalf("control: the card's Approve: %d %s", r.Code, r.Body.String())
	}
	card2 := w.draft(twin)
	for _, c := range []struct {
		what       string
		got, wantd plugins.Draft
		body       string
	}{{"the phone's", phone, card2, phonePostA}, {"the card's", card2, phone, phonePostB}} {
		if c.got.Status != plugins.DraftApproved || c.got.ApprovedBodySHA256 == nil || *c.got.ApprovedBodySHA256 != sumHex([]byte(c.body)) ||
			c.got.ApprovedMediaSHA256 == nil || len(c.got.ApprovedMediaSHA256) != 0 {
			t.Fatalf("%s approval: %s, body %v, media %v; want approved, bound to its text and no media", c.what, c.got.Status, c.got.ApprovedBodySHA256, c.got.ApprovedMediaSHA256)
		}
	}
	if left := w.openCardsOn(strconv.FormatInt(twin, 10)); len(left) != 0 {
		t.Fatalf("the twin decided on its card left %d phone card(s) open; want its phone card withdrawn", len(left))
	}
}

// TestAPhoneDecisionCardIsDecidedOnlyByTheOwnersSignedPhone: the card's
// Approve is refused — nothing recorded, the card open, the draft pending —
// from a signed-in browser, from the device principal WITHOUT a verified
// signature, from an MCP answer, and from another person's signed phone;
// then the owner's signed phone approves it ONCE: a second tap (the double
// tap) is refused not open, and the draft has exactly one approval.
func TestAPhoneDecisionCardIsDecidedOnlyByTheOwnersSignedPhone(t *testing.T) {
	w := newPhoneWorld(t, outboundFixture{})
	id := w.readyPost(phonePostA)
	card := w.oneCard(strconv.FormatInt(id, 10))
	unsigned := authz.WithPrincipal(context.Background(), w.srv.principalFor(context.Background(), 1, authz.ViaDevice))
	for _, c := range []struct {
		name string
		ctx  context.Context
		src  attention.AnswerSource
	}{
		{"a signed-in browser", w.ownerCtx(), attention.AnswerSource{}},
		{"the device principal, unsigned", unsigned, attention.AnswerSource{}},
		{"an MCP answer from a session", w.phoneOf(1), attention.AnswerSource{Via: attention.ViaMCP, Host: "ws", Session: "11111111-2222-3333-4444-555555555555"}},
		{"another person's signed phone", w.phoneOf(w.other), attention.AnswerSource{}},
	} {
		if _, err := w.srv.answerAskFrom(c.ctx, card.ID, "Approve", c.src); err == nil {
			t.Fatalf("%s approved the card", c.name)
		}
		if a, _ := w.srv.ext.Attention.Get(w.ownerCtx(), card.ID); a.Status != attention.Open {
			t.Fatalf("after %s's refused answer the card is %s; want open", c.name, a.Status)
		}
		if d := w.draft(id); d.Status != plugins.DraftPending {
			t.Fatalf("after %s's refused answer the draft is %s; want pending", c.name, d.Status)
		}
	}
	if _, err := w.srv.answerAskFrom(w.ownerCtx(), card.ID, "Approve", attention.AnswerSource{}); err == nil || !strings.Contains(err.Error(), PhoneDecisionPhoneOnly) {
		t.Fatalf("the browser's refusal: %v; want %q", err, PhoneDecisionPhoneOnly)
	}
	if _, err := w.srv.answerAskFrom(w.phoneOf(1), card.ID, "Approve", attention.AnswerSource{}); err != nil {
		t.Fatalf("the owner's signed Approve: %v", err)
	}
	if _, err := w.srv.answerAskFrom(w.phoneOf(1), card.ID, "Approve", attention.AnswerSource{}); !errors.Is(err, attention.ErrNotOpen) {
		t.Fatalf("the double tap: %v; want refused as not open", err)
	}
	if d, n := w.draft(id), w.approvals(id); d.Status != plugins.DraftApproved || n != 1 {
		t.Fatalf("after the double tap: %s with %d approval(s); want approved once", d.Status, n)
	}
}

// TestAStaleNotificationCannotApproveADraft: the card's Approve binds the text
// its notification showed. A card whose binding names another text (a
// notification built from a stale read) is refused by the store — the draft
// stays pending, nothing approved — with the store's own sentence on the
// phone. CONTROL, the same world: an untouched card approves.
func TestAStaleNotificationCannotApproveADraft(t *testing.T) {
	w := newPhoneWorld(t, outboundFixture{})
	stale := w.readyPost(phonePostC)
	card := w.oneCard(strconv.FormatInt(stale, 10))
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE attention_asks SET phone_decision = jsonb_set(phone_decision, '{body_sha256}', to_jsonb('`+
		sumHex([]byte("An earlier text of the post."))+`'::text)) WHERE id = `+strconv.FormatInt(card.ID, 10))
	_, err := w.srv.answerAskFrom(w.phoneOf(1), card.ID, "Approve", attention.AnswerSource{})
	var refused phoneRefusal
	if !errors.As(err, &refused) || !strings.Contains(refused.msg, "body_sha256 is not the SHA-256 of that draft's text") {
		t.Fatalf("a stale card's Approve: %v; want the store's body-mismatch refusal", err)
	}
	if d := w.draft(stale); d.Status != plugins.DraftPending || w.approvals(stale) != 0 {
		t.Fatalf("after a stale card's Approve the draft is %s with %d approval(s); want pending, none", d.Status, w.approvals(stale))
	}
	fresh := w.readyPost(phonePostA)
	if _, err := w.srv.answerAskFrom(w.phoneOf(1), w.oneCard(strconv.FormatInt(fresh, 10)).ID, "Approve", attention.AnswerSource{}); err != nil {
		t.Fatalf("control: an untouched card's Approve: %v", err)
	}
	if d := w.draft(fresh); d.Status != plugins.DraftApproved {
		t.Fatalf("control: the untouched card's draft is %s; want approved", d.Status)
	}
}

// TestADraftThePhoneCannotShowWholeGetsTheReviewFallback: today's phone shows
// no image and cuts a body past its limit, so a post with one image, a post
// with an image and a video, and a text-only post too long to show are pushed
// with NO button (owner decision 2026-12-12: the review fallback, never a
// Reject-only card) — no phone decision card is left open on them, and the
// notification's own tap opens the draft's card, its body saying why to
// review it. CONTROL, the same world and instrument: a short text-only post
// gets Approve|Reject on a card.
func TestADraftThePhoneCannotShowWholeGetsTheReviewFallback(t *testing.T) {
	w := newPhoneWorld(t, outboundFixture{})
	type m = struct {
		ref, ct string
		b       []byte
	}
	one := w.readyPost("A post with one image.", m{"launch/hero-1", "image/webp", outWebPBytes})
	both := w.readyPost("A post with an image and a video.", m{"launch/hero-2", "image/png", outPNGBytes}, m{"launch/demo-3", "video/mp4", outMP4Bytes})
	long := w.readyPost(strings.Repeat("A long post that goes on and on. ", 8))
	plain := w.readyPost(phonePostB)
	for _, c := range []struct {
		id      int64
		buttons string
		body    string
	}{
		{one, "", "Tap to review it: it has 1 image. Officer marketing:example drafted it."},
		{both, "", "Tap to review it: it has 1 image and 1 video. Officer marketing:example drafted it."},
		{long, "", "Tap to review it: it is longer than your phone shows. Officer marketing:example drafted it."},
	} {
		p := newestOpening(t, w.phone, draftLink(c.id))
		if got := strings.Join(buttonsOf(t, p), "|"); got != c.buttons || p.Ask != nil || len(p.Actions) != 0 {
			t.Fatalf("draft %d's notification: buttons %q, ask %+v, %d action(s); want no button and no card (the review fallback)", c.id, got, p.Ask, len(p.Actions))
		}
		if p.Body != c.body {
			t.Fatalf("draft %d's notification body %q; want %q", c.id, p.Body, c.body)
		}
		if left := w.openCardsOn(strconv.FormatInt(c.id, 10)); len(left) != 0 {
			t.Fatalf("draft %d left %d phone card(s) open; want none (no Reject-only card)", c.id, len(left))
		}
		if d := w.draft(c.id); d.Status != plugins.DraftPending {
			t.Fatalf("draft %d is %s; want pending, to be decided on its card", c.id, d.Status)
		}
	}
	card := w.oneCard(strconv.FormatInt(plain, 10))
	if got := strings.Join(buttonsOf(t, pushFor(t, w.phone, card.ID)), "|"); got != "Approve|Reject" {
		t.Fatalf("control: the short text-only post's buttons %q; want Approve|Reject", got)
	}
	// The newest push decides: a re-push of the same draft that falls back
	// to review withdraws the card it had, so its Approve cannot outlive it.
	again := w.draft(plain)
	again.Body = strings.Repeat("A long post that goes on and on. ", 8)
	if w.srv.fileDraftCard(1, again, "", w.srv.ownerPhoneView(1)) {
		t.Fatal("a draft the phone cannot show whole filed a card")
	}
	if left := w.openCardsOn(strconv.FormatInt(plain, 10)); len(left) != 0 {
		t.Fatalf("after the review fallback's re-push %d card(s) are still open on the draft; want its card withdrawn", len(left))
	}
}

// TestAnOutreachBatchOnThePhoneApprovesAll: the day's follows push ONE card
// (the newest replaces the last) with "Approve all", bound to the batch;
// the phone's tap approves every entry — what the card's form does with every
// box ticked.
func TestAnOutreachBatchOnThePhoneApprovesAll(t *testing.T) {
	w := newPhoneWorld(t, outboundFixture{})
	ids, _ := w.followsFor("ada", "bea")
	w.srv.WaitForPushes()
	d := w.draft(ids[0])
	batch := plugins.BatchID(1, builtinOfficerID, d.CreatedAt.UTC().Format("2006-01-02"))
	card := w.oneCard(batch)
	if got := strings.Join(buttonsOf(t, pushFor(t, w.phone, card.ID)), "|"); got != "Approve all" {
		t.Fatalf("the batch's buttons: %q; want Approve all", got)
	}
	if _, err := w.srv.answerAskFrom(w.phoneOf(1), card.ID, "Approve all", attention.AnswerSource{}); err != nil {
		t.Fatalf("the phone's Approve all: %v", err)
	}
	for _, id := range ids {
		if got := w.draft(id); got.Status != plugins.DraftApproved {
			t.Fatalf("entry %d after Approve all: %s; want approved", id, got.Status)
		}
	}
}

// TestADailyBudgetReachedOnThePhoneRaisesItByHalf: the budget-reached card
// offers "+50% today" and "Keep paused"; "+50% today" raises today's budget
// from $10 to $15 (the page's raise mechanism, by half a day's worth), audited
// as the owner's from the device; "Keep paused" on the next day's card
// changes nothing.
func TestADailyBudgetReachedOnThePhoneRaisesItByHalf(t *testing.T) {
	w := newPhoneWorld(t, outboundFixture{officerExtra: `,"daily_budget_usd":10`})
	wipe := func() {
		dbtest.OwnerExec(t, dbtest.DSN(t), `DELETE FROM officer_cap_raises WHERE owner_id = 1 AND officer = '`+builtinOfficerID+`'`)
	}
	wipe()
	t.Cleanup(wipe)
	o, err := w.srv.officerRT.reg.Get(builtinOfficerID)
	if err != nil {
		t.Fatal(err)
	}
	reset := officers.CapResetAt(time.Now())
	w.srv.officerBudgetNotice(o, officers.BudgetAlert{Spent: 10.02, Budget: 10, Waiting: 2, ResetAt: reset})
	w.srv.WaitForPushes()
	card := w.oneCard(builtinOfficerID)
	if got := strings.Join(buttonsOf(t, pushFor(t, w.phone, card.ID)), "|"); got != "+50% today|Keep paused" {
		t.Fatalf("the budget card's buttons: %q", got)
	}
	if _, err := w.srv.answerAskFrom(w.phoneOf(1), card.ID, "+50% today", attention.AnswerSource{}); err != nil {
		t.Fatalf("the phone's +50%%: %v", err)
	}
	c, err := w.store.DailyCapOf(w.ctx, 1, builtinOfficerID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := o.DailyBudget(c); got < 14.99 || got > 15.01 {
		t.Fatalf("today's budget after +50%%: $%.2f; want $15.00", got)
	}
	w.srv.officerBudgetNotice(o, officers.BudgetAlert{Spent: 15.01, Budget: 15, Waiting: 1, ResetAt: reset})
	w.srv.WaitForPushes()
	if _, err := w.srv.answerAskFrom(w.phoneOf(1), w.oneCard(builtinOfficerID).ID, "Keep paused", attention.AnswerSource{}); err != nil {
		t.Fatalf("the phone's Keep paused: %v", err)
	}
	c, _ = w.store.DailyCapOf(w.ctx, 1, builtinOfficerID, time.Now())
	if got := o.DailyBudget(c); got < 14.99 || got > 15.01 {
		t.Fatalf("today's budget after Keep paused: $%.2f; want still $15.00", got)
	}
}

// TestAHeldRestartOnThePhoneContinues: the held instance's card offers
// Continue and Keep held; Continue stops and starts it (the agent page's
// restart); the instance leaving error withdraws an open card.
func TestAHeldRestartOnThePhoneContinues(t *testing.T) {
	prov := &recordingProvisioner{}
	w := newPhoneWorld(t, outboundFixture{provisioner: prov})
	o, err := w.srv.officerRT.reg.Get(builtinOfficerID)
	if err != nil {
		t.Fatal(err)
	}
	held := officers.AutoRestartEvent{Instance: "1", Name: w.agent.Name, Class: "config", InError: 41 * time.Minute, Held: true, HeldWhy: "its error is not one a restart fixes"}
	w.srv.officerAutoRestartNotice(o, held)
	w.srv.WaitForPushes()
	card := w.oneCard(w.agent.Name)
	if got := strings.Join(buttonsOf(t, pushFor(t, w.phone, card.ID)), "|"); got != "Continue|Keep held" {
		t.Fatalf("the held restart's buttons: %q", got)
	}
	prov.mu.Lock()
	before := len(prov.starts)
	prov.mu.Unlock()
	if _, err := w.srv.answerAskFrom(w.phoneOf(1), card.ID, "Continue", attention.AnswerSource{}); err != nil {
		t.Fatalf("the phone's Continue: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		prov.mu.Lock()
		started := prov.starts[before:]
		prov.mu.Unlock()
		if len(started) == 1 && started[0] == w.agent.ID {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("starts after Continue: %v; want the instance %d started once", started, w.agent.ID)
		}
		time.Sleep(10 * time.Millisecond)
	}
	w.srv.officerAutoRestartNotice(o, held)
	w.srv.WaitForPushes()
	again := w.oneCard(w.agent.Name)
	w.srv.officerAutoRestartNotice(o, officers.AutoRestartEvent{Instance: "1", Name: w.agent.Name, Recovered: true})
	if a, _ := w.srv.ext.Attention.Get(w.ownerCtx(), again.ID); a.Status == attention.Open {
		t.Fatal("the instance left error and its card is still open")
	}
}
