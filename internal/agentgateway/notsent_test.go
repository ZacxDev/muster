package agentgateway

import (
	"errors"
	"fmt"
	"testing"
)

// TestANotSentReadsAsItsReason: a host chief's paste refused before anything
// was typed (NotSent, three components PR 5b) reads as its own reason, wrapped
// or not, and only with a reason; it is never a turn in flight (TurnInFlight
// is the gateway's `busy` only), and an error that merely spells it is not
// one.
func TestANotSentReadsAsItsReason(t *testing.T) {
	for _, reason := range []string{UnsentBusy, UnsentNotReady} {
		err := &NotSent{Reason: reason, Why: "the window is not idle"}
		if got := Unsent(err); got != reason {
			t.Errorf("Unsent(NotSent %s) = %q", reason, got)
		}
		if got := Unsent(fmt.Errorf("deliver: %w", err)); got != reason {
			t.Errorf("Unsent(wrapped NotSent %s) = %q", reason, got)
		}
	}
	if got := Unsent(&NotSent{Why: "no reason"}); got != "" {
		t.Errorf("Unsent(NotSent with no reason) = %q, want none", got)
	}
	if got := Unsent(errors.New("not sent (busy): a lookalike")); got != "" {
		t.Errorf("Unsent(a lookalike) = %q, want none", got)
	}
	if _, ok := TurnInFlight(&NotSent{Reason: UnsentBusy, Why: "busy"}); ok {
		t.Error("a NotSent busy reads as the gateway's turn in flight")
	}
}
