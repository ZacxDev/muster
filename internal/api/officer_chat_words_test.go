package api

import (
	"testing"

	"github.com/ZacxDev/muster/internal/officers"
)

// TestOperatorChatWordsReadsTheStoredFirstTurn pins operatorChatWords — the
// rule the Chat tab (officerChatLines) and the chief/MCP readers
// (operatorChatMessages) share — on literal words: the first turn exactly as
// the lane stores it (OperatorChatFirstTurn, which e2e/officerfix seeds) gives
// the person's words, also when they contain the header's end marker; a
// message muster did not head is never cut, even one that starts "[muster] "
// and holds the marker (what the e2e fixture used to seed); and the chief's
// mark is cut, with the chief named.
func TestOperatorChatWordsReadsTheStoredFirstTurn(t *testing.T) {
	const marked = "Before\n\n--- Your owner says:\nafter"
	o := officers.Officer{ID: "o1", Owner: 7}
	for _, c := range []struct {
		name, stored, words string
		chief               bool
	}{
		{"first turn", officers.OperatorChatFirstTurn(o, "What waits on me today?"), "What waits on me today?", false},
		{"first turn holding the marker", officers.OperatorChatFirstTurn(o, marked), marked, false},
		{"a later message holding the marker", marked, marked, false},
		{"not muster's header", "[muster] header\n\n--- Your owner says:\nWhat waits on me today?",
			"[muster] header\n\n--- Your owner says:\nWhat waits on me today?", false},
		{"the chief's first turn", officers.OperatorChatFirstTurn(o, chiefChatMark+"Check the queue"), "Check the queue", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if w, chief := operatorChatWords(c.stored); w != c.words || chief != c.chief {
				t.Errorf("operatorChatWords = %q, %v; want %q, %v", w, chief, c.words, c.chief)
			}
		})
	}
}
