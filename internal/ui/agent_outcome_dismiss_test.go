package ui

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
	g "maragu.dev/gomponents"
)

// failedChief is the chief's card after a failed turn (a provider's 429), as
// internal/api cardViewIndexed composes it. Its key and id are distinct from
// every other number the assertions name.
func failedChief() AgentCardView {
	return AgentCardView{ID: 41, Name: "chief-41", IsChief: true, ViewerOwns: true, Status: "running", Outcome: outcomeFailed,
		OutcomeReason: "a turn failed: runtime turn failed (rate_limit): API Error: 429 rate limited", OutcomeAt: 1765000000123456,
		// A row recorded with its kind (migration 0247): untyped, so its own words.
		OutcomeFailure: &TurnFailureKind{}}
}

// outcomeSurfaces renders every place an outcome is drawn: the strip (badge),
// the notices and the sidebar marker.
func outcomeSurfaces(t *testing.T, a AgentCardView) *html.Node {
	t.Helper()
	return pinParse(t, renderRaw(t, g.Group{agentStripBody(a), agentNoticesBody(a), navOutcome(&a)}))
}

// TestTheChiefsFailedNoticeHasAKeyboardDismissThatPostsItsFailure: the
// chief's failed-turn notice carries a × — a real form (no script needed)
// posting the failure's key to the dismiss route, its button a submit with an
// accessible name, reachable by Tab (a <button>, not a styled span). hx-boost
// is off: the route answers a plain navigation.
func TestTheChiefsFailedNoticeHasAKeyboardDismissThatPostsItsFailure(t *testing.T) {
	a := failedChief()
	doc := outcomeSurfaces(t, a)
	notices := pinFind(doc, pinHas("data-agent-outcome-notice"))
	if len(notices) != 1 {
		t.Fatalf("%d failed notices; want 1", len(notices))
	}
	if !strings.Contains(nodeText(notices[0]), "API Error: 429") {
		t.Fatalf("the notice does not say the reason: %q", nodeText(notices[0]))
	}
	forms := pinFind(notices[0], func(n *html.Node) bool { return n.Data == "form" })
	if len(forms) != 1 {
		t.Fatalf("%d forms in the chief's failed notice; want the one ×", len(forms))
	}
	f := forms[0]
	for k, want := range map[string]string{"method": "post", "action": "/agents/41/outcome/dismiss", "hx-boost": "false"} {
		if got, _ := pinAttr(f, k); got != want {
			t.Errorf("the × form's %s = %q; want %q", k, got, want)
		}
	}
	at := pinFind(f, func(n *html.Node) bool { v, _ := pinAttr(n, "name"); return n.Data == "input" && v == "at" })
	if len(at) != 1 {
		t.Fatalf("%d `at` inputs; want 1", len(at))
	}
	if v, _ := pinAttr(at[0], "value"); v != "1765000000123456" {
		t.Errorf("the × posts at=%q; want the failure's key 1765000000123456", v)
	}
	btn := pinFind(f, func(n *html.Node) bool { return n.Data == "button" })
	if len(btn) != 1 {
		t.Fatalf("%d buttons in the × form; want 1", len(btn))
	}
	if typ, _ := pinAttr(btn[0], "type"); typ != "submit" {
		t.Errorf("the × is type %q; want submit", typ)
	}
	if l, _ := pinAttr(btn[0], "aria-label"); l != "Dismiss this notice" {
		t.Errorf("the × is named %q; want %q", l, "Dismiss this notice")
	}
	if _, ok := pinAttr(btn[0], "tabindex"); ok {
		t.Error("the × sets a tabindex; a button is in the tab order as it is")
	}
}

// TestADismissedChiefFailureIsDrawnNowhere: the owner dismissed the failure —
// no notice, no strip badge and no sidebar marker. The same card undismissed
// draws all three (the control, so the zero is not an empty render).
func TestADismissedChiefFailureIsDrawnNowhere(t *testing.T) {
	a := failedChief()
	count := func(a AgentCardView) (notice, badge, nav int) {
		doc := outcomeSurfaces(t, a)
		return len(pinFind(doc, pinHas("data-agent-outcome-notice"))), len(pinFind(doc, pinHas("data-agent-outcome"))),
			len(pinFind(doc, pinHas("data-nav-outcome")))
	}
	if n, b, v := count(a); n != 1 || b != 1 || v != 1 {
		t.Fatalf("control: undismissed failure drew notice %d badge %d marker %d; want 1 each", n, b, v)
	}
	a.OutcomeDismissed = true
	if n, b, v := count(a); n+b+v != 0 {
		t.Fatalf("a dismissed failure drew notice %d badge %d marker %d; want none", n, b, v)
	}
}

// TestOnlyTheChiefsFailedNoticeIsDismissible: a dispatched agent's failure is
// the end of its work, with its own remedy — no ×; nor is a stuck chief's (it
// recovers by its own activity); nor is a chief the viewer does not own — a
// team's chief, which has no person-owner, so nobody's × could work.
func TestOnlyTheChiefsFailedNoticeIsDismissible(t *testing.T) {
	worker := failedChief()
	worker.IsChief = false
	stuck := failedChief()
	stuck.Outcome = outcomeStuck
	team := failedChief()
	team.ViewerOwns = false
	for name, a := range map[string]AgentCardView{"worker": worker, "stuck chief": stuck, "team chief": team} {
		doc := outcomeSurfaces(t, a)
		if len(pinFind(doc, pinHas("data-agent-outcome-notice"))) != 1 {
			t.Fatalf("%s: control: no notice drawn", name)
		}
		if n := len(pinFind(doc, pinHas("data-agent-outcome-dismiss"))); n != 0 {
			t.Errorf("%s: %d dismiss controls; want none", name, n)
		}
	}
}
