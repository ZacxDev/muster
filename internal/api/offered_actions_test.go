package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// offeredTools is task_route_attention's actions_offered read as the TOOLS
// offered, one per run of buttons of the same tool (what the field held before
// its entries carried a label and a target): the tests that judge which tools
// are offered read it so.
type offeredTools []string

func (o *offeredTools) UnmarshalJSON(b []byte) error {
	var acts []offeredAction
	if err := json.Unmarshal(b, &acts); err != nil {
		return err
	}
	*o = (*o)[:0]
	for _, a := range acts {
		if len(*o) == 0 || (*o)[len(*o)-1] != a.Tool {
			*o = append(*o, a.Tool)
		}
	}
	if *o == nil {
		*o = offeredTools{}
	}
	return nil
}

// 🔴 THE CHIEF IS HANDED EACH START BUTTON'S TARGET, never left to read it out
// of the button's words: actions_offered is one entry per button, in order,
// {tool, label, target}, a Release & dispatch and an agent_dispatch button
// carrying the target their answer binds (and Release only, a forward, none).
// And the label, answered, reads back to that same target (choiceOf) — the
// new words and the old.
func TestActionsOfferedCarryEachButtonsTarget(t *testing.T) {
	acts := []chiefTaskAction{
		{Tool: agentDispatchTool, Label: releaseDispatchLabel("pod/gateway", "example/app"), Target: "pod/gateway"},
		{Tool: releaseOnlyAction, Label: releaseOnlyLabel},
		{Tool: agentDispatchTool, Label: dispatchOptionLabel("pod/claude-code"), Target: "pod/claude-code"},
		{Tool: taskForwardTool, Label: "task_forward: pass it to fox, already working it"},
	}
	b, err := json.Marshal(offeredActions(acts))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"tool":"agent_dispatch","label":"Release ` + "\\u0026" + ` dispatch on OpenRouter, repo example/app","target":"pod/gateway"},` +
		`{"tool":"release_only","label":"Release only: release the gate, start nothing"},` +
		`{"tool":"agent_dispatch","label":"Start a new agent on Claude Code","target":"pod/claude-code"},` +
		`{"tool":"task_forward","label":"task_forward: pass it to fox, already working it"}]`
	if string(b) != want {
		t.Errorf("actions_offered:\n%s\nwant\n%s", b, want)
	}
	for _, a := range offeredActions(acts) {
		if a.Target == "" {
			continue
		}
		if c, ok := choiceOf(a.Label); !ok || c.target != a.Target {
			t.Errorf("%q reads back as %+v, not its entry's target %s", a.Label, c, a.Target)
		}
	}
	for answer, target := range map[string]string{
		"agent_dispatch on pod/gateway: start a new agent on it": "pod/gateway",
		"Release & dispatch on pod/claude-code, no repository":   "pod/claude-code",
	} {
		if c, ok := choiceOf(answer); !ok || c.target != target {
			t.Errorf("an old-words answer %q reads back as %+v", answer, c)
		}
	}
	// The chief's own instructions name the entry's target, not the words.
	var tools offeredTools
	if err := json.Unmarshal(b, &tools); err != nil || strings.Join(tools, ",") != "agent_dispatch,release_only,agent_dispatch,task_forward" {
		t.Errorf("offeredTools %q %v", tools, err)
	}
}

// The chief's `next` maps an answer to its entry's TARGET: it names the
// entry's target field, and no longer teaches reading the target out of an
// "agent_dispatch on <target>" answer as the way (the old words are named as
// older words only).
func TestTheChiefIsToldToUseTheEntrysTarget(t *testing.T) {
	next := taskRouteNext(42)
	for _, want := range []string{"{tool, label, target}", "exactly that entry's target", "attention_wait{id: 42}"} {
		if !strings.Contains(next, want) {
			t.Errorf("next lacks %q:\n%s", want, next)
		}
	}
	if strings.Contains(next, `an "agent_dispatch on <target>" answer means`) {
		t.Errorf("next still describes the old answer as the way:\n%s", next)
	}
}
