package api

import (
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/notes"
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

// 🔴 NO PLACEHOLDER REACHES THE OWNER. The approval card names the target by
// its one name (dispatchTargetLabel, which holds no slot for the chief to
// fill — the gateway's "<model>" was drawn raw on the card) and the model
// after it, once.
func TestTheApprovalCardNamesTheGatewayModel(t *testing.T) {
	q, _ := approvalQuestionFor(approvalRequest{target: "pod/gateway", model: "openrouter/vendor-x/model-y-2", prompt: "reply hello"}, false, false)
	if strings.Contains(q, "<model>") {
		t.Fatalf("the card shows the placeholder:\n%s", q)
	}
	if !strings.Contains(q, "On: OpenRouter (pod/gateway), model vendor-x/model-y-2\n") {
		t.Errorf("the card's On line:\n%s", q)
	}
	if strings.Count(q, "model-y-2") != 1 {
		t.Errorf("the model is named %d times:\n%s", strings.Count(q, "model-y-2"), q)
	}
	q, _ = approvalQuestionFor(approvalRequest{target: "pod/claude-code", model: "claude-opus-5-5", prompt: "x"}, false, false)
	if !strings.Contains(q, "On: Claude Code (pod/claude-code), model claude-opus-5-5\n") {
		t.Errorf("a claude-code card:\n%s", q)
	}
	for _, target := range []string{"pod/gateway", "pod/claude-code"} {
		if l := dispatchTargetLabel(target); strings.ContainsAny(l, "<>") {
			t.Errorf("%s: its name %q holds a placeholder", target, l)
		}
	}
}

// 🔴 THE PHONE'S SUMMARY NAMES THE GATEWAY MODEL: the target by its one name
// and the model beside it, without the route's "openrouter/" prefix (the
// gateway's name says no model, so the summary lost it when the label's
// placeholder went).
func TestThePhoneSummaryNamesTheGatewayModel(t *testing.T) {
	r := approvalRequest{task: notes.Note{ID: 7, Title: "Fix the loader"}, onTask: true, target: "pod/gateway",
		model: "openrouter/vendor-s/model-s-3", prompt: "brief"}
	lines := strings.Split(officerCardSummary(r, handoffCard{}, false), "\n")
	if len(lines) < 2 || lines[1] != "On: OpenRouter, vendor-s/model-s-3" {
		t.Errorf("the On line: %q", lines)
	}
	r.target, r.model = "pod/claude-code", ""
	if lines := strings.Split(officerCardSummary(r, handoffCard{}, false), "\n"); lines[1] != "On: Claude Code" {
		t.Errorf("no model: %q", lines[1])
	}
}
