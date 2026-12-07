package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/push"
)

// pushPress posts option to ask id's answer route exactly as the service
// worker's answer button does (sw.js answerFromShade): the owner's session
// cookie, a same-origin fetch's headers, the form, and pushAnswerHeader. It
// returns the status and the state the route reports.
func (f *attnFixture) pushPress(t *testing.T, id int64, option string, headers map[string]string) (int, string) {
	t.Helper()
	rd, ct := form(url.Values{"option": {option}})
	h := merge(map[string]string{"Cookie": sessionCookieFor(f.srv), "Origin": "http://example.com", "Sec-Fetch-Site": "same-origin",
		pushAnswerHeader: "1", "Accept": "application/json"}, ct)
	w := f.call(t, http.MethodPost, "/attention/asks/"+strconv.FormatInt(id, 10)+"/answer", rd, merge(h, headers))
	var out struct{ State string }
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out.State
}

// TestAnAskIsAnsweredOnceFromItsNotificationsButton, over a real Postgres and
// the real route: an agent's plain ask reaches the owner's browser with its two
// options as buttons; pressing one answers it through the Attention view's own
// route — the asker reads that answer — and a second press says it is already
// answered and changes nothing. An expired ask, a dismissed one, another
// owner's, one that needs its own page (an owner card), and an answer that is
// not one of its options are each refused with their own state, the ask left
// as it was. A cross-site post is refused by the route's origin check.
func TestAnAskIsAnsweredOnceFromItsNotificationsButton(t *testing.T) {
	f := newAttnFixture(t)
	id := f.ask(t, f.opTok, "Ship the shade answer?", "ship", "hold")

	// The notification as it reached the owner's browser: its kind, badge and
	// one button per option, each naming the ask and its exact option.
	f.srv.WaitForPushes()
	var got *push.Payload
	for _, p := range f.pusher.to(ep("attn-operator")) {
		if p.Tag == attentionTag(attentionAskKey(id)) {
			p := p
			got = &p
		}
	}
	if got == nil || got.Kind != push.KindAsk || got.Badge != "/static/badges/ask-96.png" || len(got.WebActions) != 2 ||
		got.WebActions[0] != (push.WebAction{Action: "answer-0", Title: "ship", Ask: id, Answer: "ship"}) ||
		got.WebActions[1] != (push.WebAction{Action: "answer-1", Title: "hold", Ask: id, Answer: "hold"}) {
		t.Fatalf("the ask's browser notification: %+v", got)
	}

	if code, st := f.pushPress(t, id, "ship", nil); code != http.StatusOK || st != pushAnswerAnswered {
		t.Fatalf("the first press: %d %q", code, st)
	}
	if a := f.askStatus(t, id); a.Status != attention.Answered || a.Answer != "ship" {
		t.Fatalf("the press was not recorded: %+v", a)
	}
	text, isErr, rpc := f.tool(t, f.opTok, attentionWaitTool, map[string]any{"id": id, "wait_seconds": 0})
	var waited struct{ Status, Answer string }
	if rpc != nil || isErr || json.Unmarshal([]byte(text), &waited) != nil || waited.Status != "answered" || waited.Answer != "ship" {
		t.Fatalf("the asker does not read the answer: %v %s", rpc, text)
	}
	// The second press — the other button — changes nothing.
	if code, st := f.pushPress(t, id, "hold", nil); code != http.StatusConflict || st != pushAnswerAlready {
		t.Fatalf("a second press: %d %q", code, st)
	}
	if a := f.askStatus(t, id); a.Answer != "ship" {
		t.Fatalf("the second press changed the answer: %+v", a)
	}

	// Expired.
	expired := f.ask(t, f.opTok, "Old shade question?", "x", "y")
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 minute' WHERE id = $1`, expired); err != nil {
		t.Fatal(err)
	}
	if code, st := f.pushPress(t, expired, "x", nil); code != http.StatusConflict || st != pushAnswerExpired {
		t.Fatalf("an expired ask: %d %q", code, st)
	}

	// Dismissed on the Attention view.
	dismissed := f.ask(t, f.opTok, "Dismissed shade question?", "x", "y")
	rd, ct := form(url.Values{"x": {""}})
	if w := f.call(t, http.MethodPost, "/attention/asks/"+strconv.FormatInt(dismissed, 10)+"/cancel", rd, merge(f.operator(), ct)); w.Code != http.StatusSeeOther {
		t.Fatalf("dismiss: %d %s", w.Code, w.Body)
	}
	if code, st := f.pushPress(t, dismissed, "x", nil); code != http.StatusConflict || st != pushAnswerClosed {
		t.Fatalf("a dismissed ask: %d %q", code, st)
	}

	// Another owner's ask: told as one that does not exist, and left open.
	theirs := f.ask(t, f.workerTok, "Their shade question?", "a", "b")
	if code, st := f.pushPress(t, theirs, "a", nil); code != http.StatusNotFound || st != pushAnswerGone {
		t.Fatalf("another owner's ask: %d %q", code, st)
	}
	if a, err := f.attn.Get(asUser(f.member), theirs); err != nil || a.Status != attention.Open {
		t.Fatalf("another owner's ask was answered: %+v", a)
	}

	// One of the owner's own asks that is the chief's to answer (put to the
	// chief): no page of theirs, so told exactly as one that is not there.
	toChief := f.ask(t, f.opTok, "For the chief?", "a", "b")
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET to_chief = true WHERE id = $1`, toChief); err != nil {
		t.Fatal(err)
	}
	if code, st := f.pushPress(t, toChief, "a", nil); code != http.StatusNotFound || st != pushAnswerGone {
		t.Fatalf("an ask put to the chief: %d %q", code, st)
	}

	// An owner card (a proposal, a dispatch approval) is never answered from
	// a notification, whatever the worker posts.
	card := f.ask(t, f.opTok, "Approve the proposal?", "Approve", "Reject")
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET owner_card = true WHERE id = $1`, card); err != nil {
		t.Fatal(err)
	}
	if code, st := f.pushPress(t, card, "Approve", nil); code != http.StatusConflict || st != pushAnswerOpenIt {
		t.Fatalf("an owner card: %d %q", code, st)
	}
	if a := f.askStatus(t, card); a.Status != attention.Open {
		t.Fatalf("the owner card was answered: %+v", a)
	}

	// Not one of its options, word for word.
	plain := f.ask(t, f.opTok, "Pick one?", "left", "right")
	if code, st := f.pushPress(t, plain, "Left", nil); code != http.StatusBadRequest || st != pushAnswerInvalid {
		t.Fatalf("an answer that is no option: %d %q", code, st)
	}
	if a := f.askStatus(t, plain); a.Status != attention.Open {
		t.Fatalf("an answer that is no option was recorded: %+v", a)
	}
	// A cross-site post is refused by the origin check before any of this.
	if code, _ := f.pushPress(t, plain, "left", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}); code != http.StatusForbidden {
		t.Fatalf("a cross-site press: %d", code)
	}
	if a := f.askStatus(t, plain); a.Status != attention.Open {
		t.Fatalf("a cross-site press answered it: %+v", a)
	}
	// Control: the same press from the worker's own origin answers it.
	if code, st := f.pushPress(t, plain, "left", nil); code != http.StatusOK || st != pushAnswerAnswered {
		t.Fatalf("CONTROL: the plain press: %d %q", code, st)
	}
}
