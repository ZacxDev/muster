package builtin

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// starters is a policy carrying n starter prompts, each "Prompt <i>".
func starters(n int) json.RawMessage {
	list := make([]string, n)
	for i := range list {
		list[i] = "Prompt " + string(rune('A'+i))
	}
	b, _ := json.Marshal(map[string]any{PolicyStarterPrompts: list, "capabilities": []string{"contacts"}})
	return b
}

// TestStarterPromptsAreThreeToFivePlainShortLines: the bounds, both sides of
// each: 2 and 6 refused, 3 and 5 accepted; a line of exactly the limit
// accepted and one over refused; a missing key, an empty line and a line with
// a newline refused. Every refusal is ErrStarterPrompts and says so by name.
func TestStarterPromptsAreThreeToFivePlainShortLines(t *testing.T) {
	long := func(n int) json.RawMessage {
		b, _ := json.Marshal(map[string]any{PolicyStarterPrompts: []string{"one", "two", strings.Repeat("é", n)}})
		return b
	}
	for _, c := range []struct {
		name   string
		policy json.RawMessage
		ok     bool
	}{
		{"two", starters(2), false},
		{"three", starters(3), true},
		{"four", starters(4), true},
		{"five", starters(5), true},
		{"six", starters(6), false},
		{"exactly the limit", long(MaxStarterPromptRunes), true},
		{"one over the limit", long(MaxStarterPromptRunes + 1), false},
		{"none", nil, false},
		{"an empty policy", json.RawMessage(`{}`), false},
		{"null", json.RawMessage(`{"starter_prompts":null}`), false},
		{"not a list", json.RawMessage(`{"starter_prompts":"a, b, c"}`), false},
		{"an empty line", json.RawMessage(`{"starter_prompts":["a","  ","c"]}`), false},
		{"two lines in one", json.RawMessage(`{"starter_prompts":["a","b\nc","d"]}`), false},
		{"not an object", json.RawMessage(`[1,2,3]`), false},
	} {
		err := CheckStarterPrompts(c.policy)
		if c.ok != (err == nil) {
			t.Errorf("%s: CheckStarterPrompts = %v; want ok %v", c.name, err, c.ok)
			continue
		}
		if err != nil && (!errors.Is(err, ErrStarterPrompts) || !strings.HasPrefix(err.Error(), "starter_prompts: ")) {
			t.Errorf("%s: the refusal %q is not the named starter_prompts error", c.name, err)
		}
		if got := StarterPrompts(c.policy); (got != nil) != c.ok {
			t.Errorf("%s: StarterPrompts = %v; want some only when they pass", c.name, got)
		}
	}
}

// TestPolicyWithStarterPromptsKeepsEveryOtherKey: setting the prompts keeps
// the policy's other keys, and an empty list removes them.
func TestPolicyWithStarterPromptsKeepsEveryOtherKey(t *testing.T) {
	base := json.RawMessage(`{"capabilities":["contacts"],"outreach":{"cooldown_days":7}}`)
	got, err := PolicyWithStarterPrompts(base, []string{"x", "y", "z"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(got, &m); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m["capabilities"], []any{"contacts"}) || m["outreach"] == nil {
		t.Fatalf("the other keys were not kept: %s", got)
	}
	if !reflect.DeepEqual(StarterPrompts(got), []string{"x", "y", "z"}) {
		t.Fatalf("the prompts were not set: %s", got)
	}
	cleared, err := PolicyWithStarterPrompts(got, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cleared), PolicyStarterPrompts) || !strings.Contains(string(cleared), "cooldown_days") {
		t.Fatalf("an empty list does not remove only the prompts: %s", cleared)
	}
}
