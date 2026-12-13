package api

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// ---------------------------------------------------------------------------
// A BUILTIN OFFICER'S ESCALATION ASKS ONE QUESTION (officers.EscalationAsk),
// with a why, answer buttons and LIVE reference cards (ask_refs.go).
//
// The case behind it: an escalation read "Officer marketing:… escalated item
// 746 (plugin.note …) to you: <1,500 characters> Answer to send the item back
// …", had no options, cut off on the phone after its preamble — and was moot:
// the draft it was about had already been sent, and nothing on the card said
// so. These pin the fix end to end, through the officer's own tool, the
// sweep, the ask page and the push.
// ---------------------------------------------------------------------------

// escalationNeedsQuestionText is THE refusal of an escalation without its
// question or why, pinned as a literal (never read from the implementation).
const escalationNeedsQuestionText = "outcome escalated needs question and why. " +
	"question: ONE plain-language question your owner answers, at most 200 characters — it is the card's headline and the phone notification, so write it for a person who has not read the item (no ids, no item kinds). " +
	"why: one line, at most 200 characters, on why you cannot decide it yourself. " +
	"Optional: options (2-4 short answer labels, when the answer is a choice) and refs (every draft, item, post or content entry you mention: " +
	`[{"kind":"draft","id":576},{"kind":"item","id":740},{"kind":"post","url":"https://…"},{"kind":"content_entry","id":12}]). ` +
	"Check a referenced draft's current state first: do not escalate about one that is already sent. Call officer_complete again with them."

// escalationClaim enqueues one item for the world's builtin officer and
// claims it, returning its id.
func escalationClaim(t *testing.T, w *outboundWorld, subject string) string {
	t.Helper()
	id, _, err := w.store.Enqueue(w.ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "plugin.note", SubjectKey: subject}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	item := strconv.FormatInt(id, 10)
	if out := w.call("officer_claim", `{"item_id":"`+item+`"}`); isToolErr(out) {
		t.Fatalf("claim: %s", out)
	}
	return item
}

// sentDraftOf files a SENT outbound post for owner (a draft row as the
// plugin's result leaves it), returning its id.
func sentDraftOf(t *testing.T, w *outboundWorld, owner int64, body string) int64 {
	t.Helper()
	sys := authz.System(context.Background())
	var plugin, id int64
	name := "esc-ref-" + strconv.FormatInt(owner, 10) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope) VALUES ($1, $2, 'X', md5($2) || md5($2), $2) RETURNING id`,
		owner, name).Scan(&plugin); err != nil {
		t.Fatal(err)
	}
	// A draft names an agent of its own owner (0015's trigger).
	var agent int64
	if err := w.f.pool.QueryRow(sys, `INSERT INTO agents (owner_id, name, namespace, hooks_token, display_name) VALUES ($1, $2, $2, $2, 'drafter') RETURNING id`,
		owner, name).Scan(&agent); err != nil {
		t.Fatal(err)
	}
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugin_reply_drafts (owner_id, agent_id, agent_name, body, expires_at, plugin_id, venue, target_kind, officer,
			status, decided_at, approved_at, claimed_at, lease_until, finished_at, external_ref, approved_body_sha256, approved_media_sha256)
		VALUES ($1, $5, 'officer', $2, now() + interval '1 day', $3, 'x', 'post', $4, 'sent', now(), now(), now(), now(), now(), '1865000000000000001',
			encode(sha256(convert_to($2, 'UTF8')), 'hex'), '{}') RETURNING id`,
		owner, body, plugin, builtinOfficerID, agent).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = w.f.pool.Exec(sys, `DELETE FROM plugin_reply_drafts WHERE id = $1`, id)
		_, _ = w.f.pool.Exec(sys, `DELETE FROM plugins WHERE id = $1`, plugin)
		_, _ = w.f.pool.Exec(sys, `DELETE FROM agents WHERE id = $1`, agent)
	})
	return id
}

// askPageOf is ask id's page as user 1 reads it in the browser.
func askPageOf(t *testing.T, w *outboundWorld, id int64) string {
	t.Helper()
	rec := w.do(http.MethodGet, "/attention/asks/"+strconv.FormatInt(id, 10), "", func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("ask page %d: %d %s", id, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// (a) An escalation without a question or a why is REFUSED with the one
// fixed message, and nothing is escalated; with them, the ask raised is
// headed by the officer's question, why and options — nothing else.
func TestAnEscalationWithoutAQuestionIsRefusedWithTheExactMessage(t *testing.T) {
	w := newOutboundWorld(t, true)
	item := escalationClaim(t, w, "esc-a")
	for name, args := range map[string]string{
		"summary only": `{"item_id":"` + item + `","headline":"Finished the item","outcome":"escalated","summary":"draft 576 may be a duplicate of item 740"}`,
		"no why":       `{"item_id":"` + item + `","headline":"Finished the item","outcome":"escalated","summary":"s","question":"Post the launch thread again?"}`,
		"no question":  `{"item_id":"` + item + `","headline":"Finished the item","outcome":"escalated","summary":"s","why":"It may be a duplicate."}`,
		"blank":        `{"item_id":"` + item + `","headline":"Finished the item","outcome":"escalated","summary":"s","question":"  ","why":"\n"}`,
	} {
		out := w.call("officer_complete", args)
		if got := toolError(out); got != escalationNeedsQuestionText {
			t.Fatalf("%s: officer_complete answered %s\nwant the refusal %q", name, out, escalationNeedsQuestionText)
		}
	}
	var status string
	_ = w.f.pool.QueryRow(w.ctx, `SELECT status FROM officer_items WHERE id = $1`, item).Scan(&status)
	if status != "claimed" {
		t.Fatalf("after the refusals the item is %q, want still claimed (nothing escalated)", status)
	}
	out := w.call("officer_complete", `{"item_id":"`+item+`","headline":"Finished the item","outcome":"escalated","summary":"A long account of drafts and items.",`+
		`"question":"Post the launch thread again?","why":"The first attempt may not have gone out.","options":["Post it again","Leave it"]}`)
	if isToolErr(out) {
		t.Fatalf("complete with question and why: %s", out)
	}
	w.srv.SweepOfficerAttention(context.Background())
	asks := officerAsks(t, w.srv)
	if len(asks) != 1 {
		t.Fatalf("%d officer asks after the escalation, want 1", len(asks))
	}
	a := asks[0]
	if a.Question != "Post the launch thread again?" || a.Why == nil || a.Why.Text != "The first attempt may not have gone out." ||
		strings.Join(a.Options, "|") != "Post it again|Leave it" {
		t.Fatalf("the escalation's ask: question %q, why %+v, options %q; want the officer's question, why and options exactly", a.Question, a.Why, a.Options)
	}
}

// (c) A draft reference renders LIVE on the ask's page: the draft's current
// state, read when the page is drawn. The draft here is already SENT — the
// case of the moot escalation — and the card says so plainly.
func TestADraftReferenceRendersLiveAndSaysSentWhenTheDraftIsSent(t *testing.T) {
	w := newOutboundWorld(t, true)
	draft := sentDraftOf(t, w, 1, "We shipped the launch thread.")
	item := escalationClaim(t, w, "esc-c")
	out := w.call("officer_complete", `{"item_id":"`+item+`","headline":"Finished the item","outcome":"escalated","summary":"About the launch thread.",`+
		`"question":"Send the launch thread again?","why":"I could not confirm it went out.","refs":[{"kind":"draft","id":`+strconv.FormatInt(draft, 10)+`}]}`)
	if isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}
	w.srv.SweepOfficerAttention(context.Background())
	asks := officerAsks(t, w.srv)
	if len(asks) != 1 {
		t.Fatalf("%d officer asks, want 1", len(asks))
	}
	page := askPageOf(t, w, asks[0].ID)
	card := regexp.MustCompile(`(?s)<li [^>]*data-ask-ref="draft"[^>]*>.*?</li>`).FindString(page)
	if card == "" {
		t.Fatalf("the ask page draws no draft reference card:\n%s", page)
	}
	if !strings.Contains(card, "data-ask-ref-final") || !strings.Contains(card, "Sent — posted") || !strings.Contains(card, "This has already happened") ||
		!strings.Contains(card, "We shipped the launch thread.") || !strings.Contains(card, `href="https://x.com/i/web/status/1865000000000000001"`) {
		t.Fatalf("the draft's card does not say it was sent (with its post's link):\n%s", card)
	}
	// LIVE: the same ask, its draft's row moved to another state (by hand,
	// as the system scope), reads that state — nothing was copied at filing.
	sys := authz.System(context.Background())
	if _, err := w.f.pool.Exec(sys, `UPDATE plugin_reply_drafts SET status = 'pending', finished_at = NULL, claimed_at = NULL, lease_until = NULL,
		approved_at = NULL, decided_at = NULL, external_ref = '', approved_body_sha256 = NULL, approved_media_sha256 = NULL WHERE id = $1`, draft); err != nil {
		t.Fatal(err)
	}
	again := regexp.MustCompile(`(?s)<li [^>]*data-ask-ref="draft"[^>]*>.*?</li>`).FindString(askPageOf(t, w, asks[0].ID))
	if !strings.Contains(again, "Waiting for your decision") || strings.Contains(again, "data-ask-ref-final") {
		t.Fatalf("the card did not follow the draft's state (pending now):\n%s", again)
	}
}

// (e) The escalation's notification: its title names who asks, and its body
// is the question then its options — never a preamble naming the officer's
// id, the item or its kind.
func TestAnEscalationsPushIsItsQuestionAndOptions(t *testing.T) {
	w := newOutboundWorld(t, true)
	item := escalationClaim(t, w, "esc-e")
	out := w.call("officer_complete", `{"item_id":"`+item+`","headline":"Finished the item","outcome":"escalated","summary":"A long account that must not reach the lock screen.",`+
		`"question":"Post the launch thread again?","why":"It may not have gone out.","options":["Post it again","Leave it"]}`)
	if isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}
	w.srv.SweepOfficerAttention(context.Background())
	asks := officerAsks(t, w.srv)
	if len(asks) != 1 {
		t.Fatalf("%d officer asks, want 1", len(asks))
	}
	it := askItem(asks[0])
	if title := attentionPushTitle(it); title != "Marketing officer (Example) asks" {
		t.Fatalf("push title %q, want %q", title, "Marketing officer (Example) asks")
	}
	if body := attentionPushBody(it); body != "Post the launch thread again?\nOptions: Post it again · Leave it" {
		t.Fatalf("push body %q, want the question then its options", body)
	}
}
