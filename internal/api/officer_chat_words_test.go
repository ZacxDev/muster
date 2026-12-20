package api

import (
	"reflect"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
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

// TestOperatorChatRowsBeginAtThePersonsFirstTurn pins operatorChatRows — the
// rows every reader of a person's chat draws (the Chat tab and the chief/MCP
// readers) — on literal row ids: an instance start-up prompt stored before
// the chat's first turn is left out (with any reply stored before that turn);
// a chat whose first turn is first keeps every row; a window read short of the
// session's start (limit rows came back) without the first turn keeps every
// row, a leading reply included; and a whole session that never stored a first
// turn shows nothing.
func TestOperatorChatRowsBeginAtThePersonsFirstTurn(t *testing.T) {
	o := officers.Officer{ID: "example:main", Owner: 7, MaxInstances: 1}
	kickoff := officers.KickoffText(o, 1)
	first := officers.OperatorChatFirstTurn(o, "What waits on me today?")
	row := func(id int64, role, kind, text string) agents.ChatMessage {
		return agents.ChatMessage{ID: id, Role: role, Kind: kind, Content: text}
	}
	ids := func(ms []agents.ChatMessage) []int64 {
		out := []int64{}
		for _, m := range ms {
			out = append(out, m.ID)
		}
		return out
	}
	for _, c := range []struct {
		name  string
		msgs  []agents.ChatMessage
		limit int
		want  []int64
	}{
		{"start-up prompt first", []agents.ChatMessage{
			row(11, "user", "text", kickoff), row(12, "assistant", "text", "Nothing to claim."),
			row(13, "user", "text", first), row(14, "assistant", "tool_call", "{}"), row(15, "assistant", "text", "Two drafts."),
		}, 200, []int64{13, 14, 15}},
		{"first turn first", []agents.ChatMessage{
			row(21, "user", "text", first), row(22, "assistant", "text", "Two drafts."), row(23, "user", "text", "And tomorrow?"),
		}, 200, []int64{21, 22, 23}},
		{"a window inside the chat", []agents.ChatMessage{
			row(31, "assistant", "text", "Earlier reply."), row(32, "user", "", "And tomorrow?"), row(33, "assistant", "text", "One."),
		}, 3, []int64{31, 32, 33}},
		{"a whole session with no first turn", []agents.ChatMessage{
			row(41, "user", "text", kickoff), row(42, "assistant", "text", "Nothing to claim."),
		}, 200, []int64{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ids(operatorChatRows(c.msgs, c.limit)); !reflect.DeepEqual(got, c.want) {
				t.Errorf("operatorChatRows ids = %v; want %v", got, c.want)
			}
		})
	}
}
