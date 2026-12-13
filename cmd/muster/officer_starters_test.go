package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestStarterFlagsBecomeThePolicysStarterPrompts: --starter's lines (a comma
// in one is not a split) are set under starter_prompts in --policy's object,
// every other key kept; naming them in both is a usage error; neither flag
// sends no policy (the server then refuses the write by name).
func TestStarterFlagsBecomeThePolicysStarterPrompts(t *testing.T) {
	got, err := policyWithStarters(`{"capabilities":["contacts"]}`, []string{"What now?", "Draft one, then stop.", "Why?"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(got, &m); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m[starterPromptsKey], []any{"What now?", "Draft one, then stop.", "Why?"}) || !reflect.DeepEqual(m["capabilities"], []any{"contacts"}) {
		t.Fatalf("policy %s", got)
	}
	if _, err := policyWithStarters(`{"starter_prompts":["a","b","c"]}`, []string{"x"}); err == nil {
		t.Fatal("starters in both --policy and --starter were taken")
	}
	if _, err := policyWithStarters(`not json`, nil); err == nil {
		t.Fatal("a --policy that is not JSON was taken")
	}
	if p, err := policyWithStarters("", nil); err != nil || p != nil {
		t.Fatalf("neither flag: %s, %v; want no policy", p, err)
	}
	if p, err := policyWithStarters("", []string{"a", "b", "c"}); err != nil || string(p) != `{"starter_prompts":["a","b","c"]}` {
		t.Fatalf("--starter alone: %s, %v", p, err)
	}
}
