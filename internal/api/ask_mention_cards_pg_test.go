package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestAnAskCardAnswersOnceThroughTheAttentionViewsOwnRoute, over a real
// Postgres: an agent asks with options; the owner's ask card for it carries
// the options and the Attention view's own answer route; posting it exactly as
// the card's script does (askMentionJS: the option, HX-Request and the Asks
// card header, the owner's session and origin) answers it — the asker reads
// the answer — and a SECOND press is refused by the route with nothing
// changed. The card then says answered and draws no control. Another owner's
// ask is no card for the owner; an expired and a dismissed one say so.
func TestAnAskCardAnswersOnceThroughTheAttentionViewsOwnRoute(t *testing.T) {
	f := newAttnFixture(t)
	owner := asUser(1)
	id := f.ask(t, f.opTok, "Ship the card fix?", "ship", "hold")

	c, ok := f.srv.askMentionCard(owner, id)
	if !ok || c.Status != ui.AskMentionOpen || strings.Join(c.Options, ",") != "ship,hold" ||
		c.AnswerPath != "/attention/asks/"+strconv.FormatInt(id, 10)+"/answer" || c.Href != attentionOpenURL(attentionAskKey(id)) ||
		c.Title != "Ship the card fix?" {
		t.Fatalf("the open ask's card: %v %+v", ok, c)
	}

	press := func(option string) (int, string) {
		t.Helper()
		rd, ct := form(url.Values{"option": {option}})
		w := f.call(t, http.MethodPost, c.AnswerPath, rd, merge(merge(f.operator(), ct), map[string]string{asksCardHeader: "1"}))
		return w.Code, w.Body.String()
	}
	if code, body := press("ship"); code != http.StatusOK {
		t.Fatalf("the card's first press: %d %s", code, body)
	}
	if got := f.askStatus(t, id); got.Status != attention.Answered || got.Answer != "ship" {
		t.Fatalf("the press was not recorded: %+v", got)
	}
	// The asker reads it: one answer, the option pressed.
	text, isErr, rpc := f.tool(t, f.opTok, attentionWaitTool, map[string]any{"id": id, "wait_seconds": 0})
	var waited struct{ Status, Answer string }
	if rpc != nil || isErr || json.Unmarshal([]byte(text), &waited) != nil || waited.Status != "answered" || waited.Answer != "ship" {
		t.Fatalf("the asker does not read the answer: %v %s", rpc, text)
	}
	// A second press — the other option — is refused, and nothing changes.
	if code, body := press("hold"); code != http.StatusConflict || !strings.Contains(body, "no longer open") {
		t.Fatalf("a second press: %d %s, want 409", code, body)
	}
	if got := f.askStatus(t, id); got.Answer != "ship" {
		t.Fatalf("the second press changed the answer: %+v", got)
	}
	if c, ok := f.srv.askMentionCard(owner, id); !ok || c.Status != ui.AskMentionAnswered || len(c.Options) != 0 || c.AnswerPath != "" {
		t.Fatalf("the answered ask's card: %v %+v", ok, c)
	}

	// Another owner's ask: no card for owner 1; its own owner's card.
	theirs := f.ask(t, f.workerTok, "Their card question?", "a", "b")
	if c, ok := f.srv.askMentionCard(owner, theirs); ok {
		t.Fatalf("another owner's ask is a card for owner 1: %+v", c)
	}
	if _, ok := f.srv.askMentionCard(asUser(f.member), theirs); !ok {
		t.Fatal("the member's own ask is no card for them (the control)")
	}

	// Expired, and dismissed on the Attention view.
	expired := f.ask(t, f.opTok, "Old card question?", "x")
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 minute' WHERE id = $1`, expired); err != nil {
		t.Fatal(err)
	}
	if c, ok := f.srv.askMentionCard(owner, expired); !ok || c.Status != ui.AskMentionExpired || c.AnswerPath != "" {
		t.Fatalf("the expired ask's card: %v %+v", ok, c)
	}
	dismissed := f.ask(t, f.opTok, "Dismissed card question?", "y")
	rd, ct := form(url.Values{"x": {""}})
	if w := f.call(t, http.MethodPost, "/attention/asks/"+strconv.FormatInt(dismissed, 10)+"/cancel", rd, merge(f.operator(), ct)); w.Code != http.StatusSeeOther {
		t.Fatalf("dismiss: %d %s", w.Code, w.Body)
	}
	if c, ok := f.srv.askMentionCard(owner, dismissed); !ok || c.Status != ui.AskMentionCancelled || c.AnswerPath != "" {
		t.Fatalf("the dismissed ask's card: %v %+v", ok, c)
	}
}
