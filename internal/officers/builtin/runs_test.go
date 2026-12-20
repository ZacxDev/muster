package builtin

import (
	"encoding/json"
	"testing"
)

// TestSchedulePromptReadsTheFirstPromptField: the prompt a schedule's payload
// carries is the first of its prompt fields that holds text, trimmed; a
// payload with none — empty, other fields only, a non-string, blank, not an
// object — carries none.
//
// 🔴 RED at origin/main: SchedulePrompt does not exist.
func TestSchedulePromptReadsTheFirstPromptField(t *testing.T) {
	for _, c := range []struct {
		payload, want string
	}{
		{`{"prompt":"  Count the new ad sets.  "}`, "Count the new ad sets."},
		{`{"message":"Check the register."}`, "Check the register."},
		{`{"instructions":"Weekly digest, please."}`, "Weekly digest, please."},
		{`{"text":"Text field."}`, "Text field."},
		{`{"note":"A note."}`, "A note."},
		{`{"note":"later","prompt":"first"}`, "first"},
		{`{"prompt":"   ","message":"the message"}`, "the message"},
		{`{"prompt":3,"text":"a string"}`, "a string"},
		{`{"venue":"instagram"}`, ""},
		{`{}`, ""},
		{``, ""},
		{`["prompt"]`, ""},
		{`"prompt"`, ""},
	} {
		if got := SchedulePrompt(json.RawMessage(c.payload)); got != c.want {
			t.Errorf("SchedulePrompt(%s) = %q, want %q", c.payload, got, c.want)
		}
	}
}
