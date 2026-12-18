package api

import (
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
)

// The chief's approval card says what muster KNOWS. A card raised in a turn
// muster could not count says so — never "a turn you did not type": the
// owner may well have typed it (a typed turn ccd never confirmed raises this
// card too) — and the answer that started the turn is placed only where muster
// knows the door (the phone's notification); a browser answer, given on the
// Attention view or on the card in the chief's chat alike, is not placed.
func TestTheApprovalCardSaysWhatMusterKnows(t *testing.T) {
	q, why := approvalQuestionFor(approvalRequest{target: "pod/claude-code", prompt: "reply hello"}, false, false)
	if why != "" {
		t.Fatal(why)
	}
	lead, _, _ := strings.Cut(q, "\n")
	if lead != "Start this agent? Your chief asked for it in a turn muster could not confirm you typed in its chat, "+
		"so nothing starts unless you approve it here." {
		t.Errorf("the card's first line: %q", lead)
	}
	if strings.Contains(q, "did not type") {
		t.Errorf("the card says the owner did not type it:\n%s", q)
	}
	quote := strconv.Quote
	for _, c := range []struct {
		via, want string
	}{
		{attention.ViaBrowser, `your answer to its question "Which model should the new agent run?"`},
		{attention.ViaDevice, `your answer from your phone's notification to its question "Which model should the new agent run?"`},
		{"", `your answer to its question "Which model should the new agent run?"`},
	} {
		a := attention.Ask{Question: "Which model should the new agent run?"}
		a.AnsweredVia.Via = c.via
		if got := answerTriggerWords(a, quote); got != c.want {
			t.Errorf("via %q: %q, want %q", c.via, got, c.want)
		}
		if strings.Contains(answerTriggerWords(a, quote), "Attention view") {
			t.Errorf("via %q: an answer muster cannot place is placed on the Attention view", c.via)
		}
	}
}

// 🔴 THE GATEWAY LABEL'S <model> PLACEHOLDER NEVER REACHES THE OWNER. It is
// the chief's to fill when it offers the choice (the refusal's choices keep
// it); the approval card and the phone's summary fill it with the model, or
// say none is chosen yet — and do not name the model twice.
func TestTheApprovalCardNamesTheGatewayModel(t *testing.T) {
	q, _ := approvalQuestionFor(approvalRequest{target: "pod/gateway", model: "openrouter/vendor-x/model-y-2", prompt: "reply hello"}, false, false)
	if strings.Contains(q, dispatchModelSlot) {
		t.Fatalf("the card shows the placeholder:\n%s", q)
	}
	if !strings.Contains(q, "On: Gateway (OpenRouter model: vendor-x/model-y-2) (pod/gateway)\n") {
		t.Errorf("the card's On line does not name the model:\n%s", q)
	}
	if strings.Count(q, "model-y-2") != 1 {
		t.Errorf("the model is named %d times:\n%s", strings.Count(q, "model-y-2"), q)
	}
	q, _ = approvalQuestionFor(approvalRequest{target: "pod/gateway", prompt: "reply hello"}, false, false)
	if strings.Contains(q, dispatchModelSlot) || !strings.Contains(q, "OpenRouter model: not chosen yet") {
		t.Errorf("a gateway card with no model:\n%s", q)
	}
	// Claude Code's label has no slot: its model follows it, as before.
	q, _ = approvalQuestionFor(approvalRequest{target: "pod/claude-code", model: "claude-opus-5-5", prompt: "x"}, false, false)
	if !strings.Contains(q, "On: Claude Code (your Claude account) (pod/claude-code), model claude-opus-5-5\n") {
		t.Errorf("a claude-code card:\n%s", q)
	}
	// The chief's own choices keep the slot (it fills it when it asks).
	if dispatchTargetLabel("pod/gateway") != "Gateway (OpenRouter model: <model>)" {
		t.Errorf("the chief's choice label changed: %q", dispatchTargetLabel("pod/gateway"))
	}
}
