package api

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/podagent"
	"github.com/ZacxDev/muster/internal/ui"
)

// 🔴 RETRY ONLY WHERE THE MESSAGE PROVABLY DID NOT RUN. A not_submitted whose
// text ccd took back out of the input line (input_cleared), a not_ready and a
// capacity refusal reach the page in words, with Retry and the text exactly as
// it was sent (attachment lines included). An UNCONFIRMED not_submitted — the
// CLI may have run it, and a chief's turn can start an agent — gets words
// saying it may have run, and NO Retry and no text: a resend could run it
// twice. A failure with no words (turn_timeout, rate_limited, untyped) keeps
// its text.
func TestAFailedTurnIsSaidInWordsAndRetriedOnlyWhenItDidNotRun(t *testing.T) {
	sent := "start one throwaway agent\n" + "📎 shot.png (image/png) https://files.example.test/a"
	for _, c := range []struct{ typ, code string }{
		{"not_submitted", podagent.CodeInputCleared}, {"not_ready", ""}, {"capacity", ""},
	} {
		err := fmt.Errorf("a turn: %w", &agents.RuntimeError{Status: 504, Type: c.typ, Code: c.code, Message: "attach to the pane"})
		m := wsTurnError(err, sent)
		content, _ := m["content"].(string)
		if m["type"] != "error" || m["retry"] != true || m["text"] != sent {
			t.Errorf("%s/%s: %v, want an error with Retry and the sent text", c.typ, c.code, m)
		}
		if content == "" || strings.Contains(content, "HTTP") || strings.Contains(content, "attach to the pane") ||
			!strings.HasSuffix(content, ui.TurnFailedRetryMove) || strings.Contains(content, "may still have run") {
			t.Errorf("%s/%s: content %q", c.typ, c.code, content)
		}
	}
	for _, code := range []string{podagent.CodeUnconfirmed, ""} {
		m := wsTurnError(&agents.RuntimeError{Status: 504, Type: "not_submitted", Code: code}, sent)
		content, _ := m["content"].(string)
		if m["retry"] != nil || m["text"] != nil || m["worded"] != true {
			t.Errorf("unconfirmed %q: %v, want words and no Retry", code, m)
		}
		if !strings.Contains(content, "may still have run") || strings.Contains(content, "did not run") || strings.Contains(content, "Retry") {
			t.Errorf("unconfirmed %q: content %q does not say it may have run", code, content)
		}
	}
	for _, err := range []error{
		&agents.RuntimeError{Status: 504, Type: "turn_timeout"},
		&agents.RuntimeError{Status: 429, Type: "rate_limited"},
		errors.New("the runtime's /v1/responses request timed out"),
	} {
		m := wsTurnError(err, sent)
		if m["retry"] != nil || m["text"] != nil || m["content"] != err.Error() {
			t.Errorf("%v: %v, want its own text and no Retry", err, m)
		}
	}
}

// The failure's kind is the runtime's type and code, read from the error
// (never from its text), for the outcome to store.
func TestAFailuresKindIsReadFromTheError(t *testing.T) {
	err := fmt.Errorf("x: %w", &agents.RuntimeError{Status: 504, Type: "not_submitted", Code: podagent.CodeInputCleared})
	if got := failureKindOf(err); got != (agentoutcome.FailureKind{Type: "not_submitted", Code: podagent.CodeInputCleared}) {
		t.Errorf("kind %+v", got)
	}
	// A text that merely LOOKS like one is untyped.
	if got := failureKindOf(errors.New(`responses HTTP 504: {"error":{"type":"not_submitted"}}`)); got != (agentoutcome.FailureKind{}) {
		t.Errorf("an untyped error's kind %+v", got)
	}
	// The card reads the stored columns: nil type is a failure recorded before.
	typ := "not_submitted"
	if k := outcomeFailureView(agents.Agent{OutcomeFailureType: &typ, OutcomeFailureCode: "input_cleared"}); k == nil ||
		*k != (ui.TurnFailureKind{Type: "not_submitted", Code: "input_cleared"}) {
		t.Errorf("view %+v", k)
	}
	if k := outcomeFailureView(agents.Agent{}); k != nil {
		t.Errorf("a legacy row's view %+v, want nil", k)
	}
}
