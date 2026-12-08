package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/fleet"
	"github.com/ZacxDev/muster/internal/push"
)

func buttons(a []push.WebAction) string {
	var out []string
	for _, x := range a {
		out = append(out, x.Action+"="+x.Title)
	}
	return strings.Join(out, ",")
}

// pushAskFixture is a plain open single-choice ask of owner 7's, from an
// agent: the one askAnswersInline passes.
func pushAskFixture() attention.Ask {
	return attention.Ask{ID: 31, Owner: 7, Status: attention.Open, Kind: attention.KindAsk, Question: "Ship it?",
		Options: []string{"Ship", "Hold"}, Asker: attention.Asker{AgentID: 3}}
}

// TestAnAsksNotificationDrawsItsOptionsOnlyForItsOwnerAndOnlyWhenPlain goes
// through the real attention notification (askItem → attentionNotification)
// and the one presentation goNotify stamps on each recipient's payload
// (webPresentation): a plain ask's owner gets its two options as buttons;
// anyone else, and every ask askAnswersInline refuses, gets Open — and a
// step-up card, a content set, a proposal or another owner card, and an
// officer's dispatch card are KindConfirm with Open alone.
func TestAnAsksNotificationDrawsItsOptionsOnlyForItsOwnerAndOnlyWhenPlain(t *testing.T) {
	present := func(a attention.Ask, to int64) (push.Kind, string, string) {
		k, badge, acts := webPresentation(push.EventAttention, attentionNotification(askItem(a), false), to)
		return k, badge, buttons(acts)
	}
	a := pushAskFixture()
	if k, badge, b := present(a, 7); k != push.KindAsk || b != "answer-0=Ship,answer-1=Hold" || badge != "/static/badges/ask-96.png" {
		t.Fatalf("the owner's plain ask: %q %q %q", k, badge, b)
	}
	_, _, acts := webPresentation(push.EventAttention, attentionNotification(askItem(a), false), 7)
	if acts[0].Ask != 31 || acts[0].Answer != "Ship" || acts[1].Answer != "Hold" {
		t.Fatalf("the answer buttons: %+v", acts)
	}
	// Another recipient (a team member, a different person): Open.
	if k, _, b := present(a, 8); k != push.KindAsk || b != "open=Open" {
		t.Fatalf("another recipient: %q %q", k, b)
	}
	open := func(name string, k push.Kind, mut func(*attention.Ask)) {
		t.Helper()
		x := pushAskFixture()
		mut(&x)
		gk, _, b := present(x, 7)
		if gk != k || b != "open=Open" {
			t.Errorf("%s: kind %q buttons %q, want %q and Open alone", name, gk, b, k)
		}
	}
	open("three options", push.KindAsk, func(x *attention.Ask) { x.Options = []string{"a", "b", "c"} })
	open("multi-select", push.KindAsk, func(x *attention.Ask) { x.Multi = true })
	open("a task's ask", push.KindAsk, func(x *attention.Ask) { x.TaskID = 4 })
	open("to the chief", push.KindAsk, func(x *attention.Ask) { x.ToChief = true })
	open("muster's own", push.KindAsk, func(x *attention.Ask) { x.Asker = attention.Asker{System: true} })
	open("a secret-shaped option", push.KindAsk, func(x *attention.Ask) { x.Options = []string{"Ship", "ghp_" + strings.Repeat("A", 36)} })
	open("a step-up card", push.KindConfirm, func(x *attention.Ask) {
		x.Asker = attention.Asker{System: true}
		x.StepUp = &attention.StepUpCard{Title: "Post to X?", Why: "the plan"}
		x.Options = []string{"Confirm", "Refuse"}
	})
	open("an owner card (a proposal, a dispatch approval)", push.KindConfirm, func(x *attention.Ask) { x.OwnerCard = true })

	// An officer's task's dispatch card: two signed buttons on a phone, Open
	// in a browser.
	it := askItem(pushAskFixture())
	it.optionsOnly = true
	if k, _, acts := webPresentation(push.EventAttention, attentionNotification(it, false), 7); k != push.KindConfirm || buttons(acts) != "open=Open" {
		t.Fatalf("the dispatch card: %q %q", k, buttons(acts))
	}
	// noActions: no buttons that act.
	it = askItem(pushAskFixture())
	it.noActions = true
	if _, _, acts := webPresentation(push.EventAttention, attentionNotification(it, false), 7); buttons(acts) != "open=Open" {
		t.Fatalf("noActions: %q", buttons(acts))
	}
}

// TestEveryOtherKindOfNotificationOpensOnly: the attention queue's other
// items and the other events get their kind's badge and Open.
func TestEveryOtherKindOfNotificationOpensOnly(t *testing.T) {
	for _, c := range []struct {
		name  string
		event string
		n     RouterNotification
		want  push.Kind
	}{
		{"a waiting session", push.EventAttention, attentionNotification(attentionItem{Key: "session-x", Kind: attentionKindSession}, false), push.KindSession},
		{"a held question", push.EventAttention, attentionNotification(attentionItem{Key: "q-x", Kind: attentionKindQuestion}, false), push.KindAsk},
		{"a notice", push.EventAttention, attentionNotification(attentionItem{Key: "n-x", Kind: attentionKindNotice}, false), push.KindSession},
		{"fleet proposals", push.EventAttention, fleetPushNotification(2, fleet.Action{}), push.KindFleet},
		{"a task in review", push.EventReview, RouterNotification{Type: taskNotificationType}, push.KindTask},
		{"the chief replied", push.EventChiefReply, RouterNotification{Type: taskNotificationType}, push.KindChief},
		{"a connector request", push.EventConnector, RouterNotification{Type: taskNotificationType}, push.KindConnector},
	} {
		k, badge, acts := webPresentation(c.event, c.n, 7)
		if k != c.want || badge != "/static/badges/"+string(c.want)+"-96.png" || buttons(acts) != "open=Open" {
			t.Errorf("%s: %q %q %q, want %q with Open", c.name, k, badge, buttons(acts), c.want)
		}
	}
	// A withdrawal shows nothing.
	if k, badge, acts := webPresentation(push.EventResolved, RouterNotification{Type: push.TypeResolved}, 7); k != push.KindWithdraw || badge != "" || acts != nil {
		t.Fatalf("a withdrawal: %q %q %+v", k, badge, acts)
	}
}
