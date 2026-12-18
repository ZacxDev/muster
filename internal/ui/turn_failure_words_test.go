package ui

import (
	"strings"
	"testing"
)

// prodNotSubmitted is a failed chief turn's reason as the outcome stores it
// (internal/api agent_outcome.go: "a turn failed: " + the RuntimeError's text),
// with ccd's own not_submitted body.
const prodNotSubmitted = `a turn failed: responses HTTP 504: {"error":{"type":"not_submitted","message":"no UserPromptSubmit matching ` +
	`the pasted prompt within 20s of the paste: the prompt is sitting unsent in the input box, a dialog has focus, or the CLI ` +
	`reported a different prompt (an operator's own submit is never taken for this turn's) — attach to the pane"}}`

// 🔴 THE CHIEF'S FAILED-TURN NOTICE SAYS A TYPED FAILURE IN WORDS: no HTTP
// status, no JSON, no "attach to the pane" (a pane the person never sees). A
// reason muster cannot read as a typed failure — another type, a body that is
// not ccd's JSON, a cut snippet — is drawn as it is.
func TestTheFailedTurnNoticeSaysATypedFailureInWords(t *testing.T) {
	a := AgentCardView{ID: 5, Name: "chief", IsChief: true, ViewerOwns: true, Outcome: outcomeFailed, OutcomeAt: 1,
		OutcomeReason: prodNotSubmitted}
	html := renderString(t, outcomeNotice(a)) + renderString(t, outcomeBadge(a))
	for _, raw := range []string{"HTTP 504", "not_submitted", "attach to the pane", "UserPromptSubmit", "{&#34;error"} {
		if strings.Contains(html, raw) {
			t.Errorf("the notice shows %q:\n%s", raw, html)
		}
	}
	if !strings.Contains(html, turnFailedNotSubmitted+TurnFailedSendAgainMove) {
		t.Errorf("the notice does not say it in words:\n%s", html)
	}
	for _, keep := range []string{
		`a turn failed: responses HTTP 429: {"error":{"type":"rate_limited","message":"limit"}}`,
		`a turn failed: responses HTTP 502: <html>bad gateway</html>`,
		`a turn failed: responses HTTP 504: {"error":{"type":"not_submitted","message":"cut her`,
		"the runtime's /v1/responses request timed out",
	} {
		if got := PlainTurnFailure(keep); got != keep {
			t.Errorf("%q rewritten to %q", keep, got)
		}
	}
	for typ, base := range map[string]string{"not_ready": turnFailedNotReady, "capacity": turnFailedCapacity} {
		r := `a turn failed: responses HTTP 503: {"error":{"type":"` + typ + `","message":"x"}}`
		if got := PlainTurnFailure(r); got != base+TurnFailedSendAgainMove {
			t.Errorf("%s: %q", typ, got)
		}
	}
}
