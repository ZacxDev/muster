package ui

import (
	"strings"
	"testing"
)

// prodNotSubmitted is a failed chief turn's stored reason (internal/api
// agent_outcome.go: "a turn failed: " + the RuntimeError's text), with ccd's
// own not_submitted body. The notice no longer reads it: the kind is stored.
const prodNotSubmitted = `a turn failed: responses HTTP 504: {"error":{"type":"not_submitted","message":"no UserPromptSubmit matching ` +
	`the pasted prompt within 20s of the paste — attach to the pane"}}`

// 🔴 THE CHIEF'S FAILED-TURN NOTICE SAYS A FAILURE IN WORDS FROM ITS STORED
// KIND (migration 0249), never by reading its reason's text, and the words are
// TRUE of the kind: a text ccd took back out "did not run"; an unconfirmed one
// "may still have run". A legacy row (no kind stored) is the generic words; an
// untyped failure, or a type with no words, keeps its own sentence; a STUCK
// outcome's reason is the watchdog's, untouched.
func TestTheFailedTurnNoticeSaysTheStoredKindInWords(t *testing.T) {
	notice := func(a AgentCardView) string {
		a.ID, a.Name, a.IsChief, a.ViewerOwns, a.OutcomeAt = 5, "chief", true, true, 1
		if a.Outcome == "" {
			a.Outcome = outcomeFailed
		}
		return renderString(t, outcomeNotice(a)) + renderString(t, outcomeBadge(a))
	}
	for _, c := range []struct {
		name   string
		kind   *TurnFailureKind
		reason string
		want   string
		banned []string
	}{
		{"cleared", &TurnFailureKind{Type: "not_submitted", Code: "input_cleared"}, prodNotSubmitted,
			turnFailedCleared + TurnFailedSendAgainMove, []string{"HTTP 504", "attach to the pane", "may still have run"}},
		{"unconfirmed", &TurnFailureKind{Type: "not_submitted", Code: "unconfirmed"}, prodNotSubmitted,
			turnFailedUnconfirmed, []string{"HTTP 504", "did not run", "Send it again"}},
		{"legacy", nil, prodNotSubmitted, TurnFailedGeneric, []string{"HTTP 504", "attach to the pane"}},
		{"rate limited", &TurnFailureKind{Type: "rate_limited"}, "a turn failed: limit resets 9:45pm", "a turn failed: limit resets 9:45pm", nil},
		{"untyped", &TurnFailureKind{}, "a turn failed: provider said no", "a turn failed: provider said no", nil},
	} {
		html := notice(AgentCardView{OutcomeReason: c.reason, OutcomeFailure: c.kind})
		if !strings.Contains(html, htmlEscape(c.want)) {
			t.Errorf("%s: the notice lacks %q:\n%s", c.name, c.want, html)
		}
		for _, b := range c.banned {
			if strings.Contains(html, htmlEscape(b)) {
				t.Errorf("%s: the notice shows %q:\n%s", c.name, b, html)
			}
		}
	}
	// Stuck: the watchdog's reason, whatever kind a past failure left.
	stuck := notice(AgentCardView{Outcome: outcomeStuck, OutcomeReason: "no activity for 30m",
		OutcomeFailure: &TurnFailureKind{Type: "not_submitted"}})
	if !strings.Contains(stuck, "no activity for 30m") || strings.Contains(stuck, TurnFailedGeneric) {
		t.Errorf("a stuck notice:\n%s", stuck)
	}
	// The chat's words: Retry only where it did not run.
	for k, want := range map[TurnFailureKind]bool{
		{Type: "not_submitted", Code: "input_cleared"}: true, {Type: "not_submitted", Code: "unconfirmed"}: false,
		{Type: "not_submitted"}: false, {Type: "not_ready"}: true, {Type: "capacity"}: true,
		{Type: "not_ready", Code: "input_not_empty"}: true, {Type: "not_ready", Code: "tools_not_connected"}: true,
	} {
		if _, retry := TurnFailureWords(k); retry != want {
			t.Errorf("%+v: retry %v, want %v", k, retry, want)
		}
	}
	// A draft in the box: said as such (nothing was sent), not as "not ready".
	if w, _ := TurnFailureWords(TurnFailureKind{Type: "not_ready", Code: "input_not_empty"}); !strings.HasPrefix(w, turnFailedDraft) {
		t.Errorf("a draft in the box: %q", w)
	}
	// No connection to muster yet: said in plain words, and that nothing was sent.
	if w, _ := TurnFailureWords(TurnFailureKind{Type: "not_ready", Code: "tools_not_connected"}); w != "The agent could not connect to muster in time, "+
		"so your message was not sent. It is trying again, which usually takes less than a minute. Retry sends the same message again." {
		t.Errorf("no connection to muster: %q", w)
	}
	if w, _ := TurnFailureWords(TurnFailureKind{Type: "turn_timeout"}); w != "" {
		t.Errorf("turn_timeout has words: %q", w)
	}
}

// htmlEscape is s as the renderer writes text.
func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;", "'", "&#39;").Replace(s)
}
