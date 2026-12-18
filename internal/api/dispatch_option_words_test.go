package api

import (
	"strings"
	"testing"
)

// 🔴 A TASK CARD'S START BUTTONS ARE IN THE OWNER'S WORDS: no tool name, no
// raw pod/ target (they read "agent_dispatch on pod/gateway: start a new agent
// on it"). Each still reads back to exactly its target — and so does an answer
// in the OLD words, which an ask filed before the change still offers.
func TestDispatchOptionsAreInTheOwnersWords(t *testing.T) {
	for target, want := range map[string]string{
		"pod/claude-code": "Start a new agent with Claude Code",
		"pod/gateway":     "Start a new agent on an OpenRouter model",
		"pod/other-kind":  "Start a new agent on pod/other-kind",
	} {
		l := dispatchOptionLabel(target)
		if l != want {
			t.Errorf("%s: %q, want %q", target, l, want)
		}
		if target != "pod/other-kind" && (strings.Contains(l, "agent_dispatch") || strings.Contains(l, "pod/")) {
			t.Errorf("%s: %q shows the tool or the raw target", target, l)
		}
		if c, ok := choiceOf(l); !ok || c.target != target {
			t.Errorf("%q reads back as %+v %v, want %s", l, c, ok, target)
		}
		legacy := "agent_dispatch on " + target + ": start a new agent on it"
		if c, ok := choiceOf(legacy); !ok || c.target != target {
			t.Errorf("the old words %q read back as %+v %v, want %s", legacy, c, ok, target)
		}
	}
	for _, none := range []string{"Start a new agent", "Start a new agent on host/box/claude", "start a new agent with claude code please"} {
		if c, ok := choiceOf(none); ok && c.target != "" {
			t.Errorf("%q reads back as a target: %+v", none, c)
		}
	}
}

// The pod model card marks ONE option recommended: the deployment's first
// model, in its order.
func TestThePodModelCardMarksTheFirstModelRecommended(t *testing.T) {
	if got := podModelLabel("vendor-a/model-1", true); got != "vendor-a/model-1 (OpenRouter, recommended)" {
		t.Errorf("recommended: %q", got)
	}
	if got := podModelLabel("vendor-b/model-2", false); got != "vendor-b/model-2 (OpenRouter)" {
		t.Errorf("not recommended: %q", got)
	}
}
