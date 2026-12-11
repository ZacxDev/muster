package api

import (
	"testing"

	"github.com/ZacxDev/muster/internal/notes"
)

// TestDecideTaskTriagePinnedCases is the triage rule's table: every case a
// literal, the clear ones muster's and every doubtful one the chief's.
func TestDecideTaskTriagePinnedCases(t *testing.T) {
	claimed := []notes.Claim{{Source: notes.ClaimUpstream, Who: "press-bot"}}
	for _, c := range []struct {
		name string
		f    triageFacts
		want triageDecision
	}{
		{"nothing exact on it: the board", triageFacts{}, triageDecision{kind: triageBoard}},
		{"a gated task, nothing exact on it: the board (its Release buttons)", triageFacts{gated: true}, triageDecision{kind: triageBoard}},
		{"one agent on it, no exact session: forward", triageFacts{forward: 1}, triageDecision{kind: triageForward}},
		{"one exact session: route there", triageFacts{exact: []string{"mirror:ses-a"}}, triageDecision{kind: triageRoute, subject: "mirror:ses-a"}},
		// The chief's, every one:
		{"two agents on it", triageFacts{forward: 2}, triageDecision{kind: triageChief}},
		{"an agent on it that cannot be sent to", triageFacts{stuck: 1}, triageDecision{kind: triageChief}},
		{"one reachable agent and one stuck", triageFacts{forward: 1, stuck: 1}, triageDecision{kind: triageChief}},
		{"one agent AND an exact session", triageFacts{forward: 1, exact: []string{"mirror:ses-e"}}, triageDecision{kind: triageChief}},
		{"one agent on a gated task", triageFacts{forward: 1, gated: true}, triageDecision{kind: triageChief}},
		{"two exact sessions", triageFacts{exact: []string{"mirror:ses-a", "mirror:ses-c"}}, triageDecision{kind: triageChief}},
		{"one exact session on a gated task", triageFacts{gated: true, exact: []string{"mirror:ses-a"}}, triageDecision{kind: triageChief}},
		// A CLAIMED task (notes.Claims): left alone (no card, no chief turn)
		// whatever else is on it, except the clean forward to its agent.
		{"claimed, nothing else on it: left alone (no card)", triageFacts{claims: claimed}, triageDecision{kind: triageClaimed}},
		{"claimed and gated: left alone", triageFacts{gated: true, claims: claimed}, triageDecision{kind: triageClaimed}},
		{"claimed, one exact session: left alone", triageFacts{claims: claimed, exact: []string{"mirror:ses-a"}}, triageDecision{kind: triageClaimed}},
		{"claimed, a stuck agent: left alone", triageFacts{claims: claimed, stuck: 1}, triageDecision{kind: triageClaimed}},
		{"claimed, two agents: left alone", triageFacts{claims: claimed, forward: 2}, triageDecision{kind: triageClaimed}},
		{"claimed, one agent on it: still forwarded", triageFacts{claims: claimed, forward: 1}, triageDecision{kind: triageForward}},
		{"claimed, one agent and an exact session: left alone", triageFacts{claims: claimed, forward: 1, exact: []string{"mirror:ses-a"}}, triageDecision{kind: triageClaimed}},
	} {
		if got := decideTaskTriage(c.f); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestToolRefusedReadsBothRefusalShapes(t *testing.T) {
	for out, want := range map[string]bool{
		toolErr("no such task"):                 true,
		routeRefusal(RefusedWindowGone, "gone"): true,
		`{"task_id":1,"forwarded_to":{"id":2}}`: false,
		`not json`:                              true,
	} {
		if got := toolRefused(out); got != want {
			t.Errorf("toolRefused(%s) = %v, want %v", out, got, want)
		}
	}
}
