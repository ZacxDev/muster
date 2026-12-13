package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// The starter prompts the tests' officer types carry: every create or replace
// of a type's policy needs them (builtin.CheckStarterPrompts). tStarterLines
// is the forms' field, tStartersJSON the list, tPolicyStarters a create body's
// "policy" member.
const (
	tStarterLines   = "What are you working on?\nWhat is waiting on me?\nWhat did you do today?"
	tStartersJSON   = `["What are you working on?","What is waiting on me?","What did you do today?"]`
	tPolicyStarters = `"policy":{"starter_prompts":` + tStartersJSON + `}`
)

// TestStarterPromptsRefusalIsTheNamedFieldError: a declared officer's create
// without starter prompts is refused as the starter_prompts field; a replace
// is refused only when it writes a policy (one without keeps the stored one).
func TestStarterPromptsRefusalIsTheNamedFieldError(t *testing.T) {
	err := starterPromptsRefusal(nil, true)
	fs := officersFieldsOf(err)
	if len(fs) != 1 || fs[0] != builtin.PolicyStarterPrompts || !strings.Contains(err.Error(), "starter_prompts") {
		t.Fatalf("a create with no policy: %v (fields %v); want the starter_prompts field", err, fs)
	}
	if err := starterPromptsRefusal(nil, false); err != nil {
		t.Fatalf("a replace that writes no policy was refused: %v", err)
	}
	if err := starterPromptsRefusal([]byte(`{"capabilities":["contacts"]}`), false); err == nil {
		t.Fatal("a replace whose policy has no starter prompts was taken")
	}
	if err := starterPromptsRefusal([]byte(`{"starter_prompts":`+tStartersJSON+`}`), true); err != nil {
		t.Fatalf("a create with three starter prompts was refused: %v", err)
	}
}

// TestStarterPromptLinesAreTheFieldsNonBlankLines: the forms' field is read
// one prompt per line, trimmed, blank lines dropped, a comma kept.
func TestStarterPromptLinesAreTheFieldsNonBlankLines(t *testing.T) {
	got := starterPromptLines("  One, two \r\n\n three\n   \nfour  ")
	if strings.Join(got, "|") != "One, two|three|four" {
		t.Fatalf("lines %q", got)
	}
	if starterPromptsWords(builtin.CheckStarterPrompts(nil)) != StarterPromptsRefused {
		t.Fatal("a starter prompts refusal is not the form's sentence")
	}
	if starterPromptsWords(errors.New("x")) == StarterPromptsRefused {
		t.Fatal("any error is worded as a starter prompts refusal")
	}
}

// officersFieldsOf is err's refused field names.
func officersFieldsOf(err error) []string {
	var out []string
	for _, f := range officers.Fields(err) {
		out = append(out, f.Field)
	}
	return out
}
