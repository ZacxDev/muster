package api

import (
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
)

// TestAChatRowIsNeverDrawnInsideATurn (audit round 1): a row whose moment
// falls inside a turn — after its tool result, before its closing words — is
// drawn after the whole turn, before the next one; a row before any turn
// goes first, and one after the last turn goes last. RED at 5816b10, which
// put the mid-turn row before the turn's closing words.
func TestAChatRowIsNeverDrawnInsideATurn(t *testing.T) {
	t0 := time.Date(2000, 1, 1, 12, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	msgs := []agents.ChatMessage{
		{Role: "user", Kind: "text", CreatedAt: at(10)},           // 0: a turn starts
		{Role: "assistant", Kind: "tool_call", CreatedAt: at(20)}, // 1
		{Role: "user", Kind: "tool_result", CreatedAt: at(30)},    // 2
		{Role: "assistant", Kind: "text", CreatedAt: at(50)},      // 3: its closing words
		{Role: "user", Kind: "text", CreatedAt: at(70)},           // 4: the next turn
		{Role: "assistant", Kind: "text", CreatedAt: at(80)},      // 5
	}
	rows := []chatTrailRow{{at: at(5), html: "a"}, {at: at(40), html: "b"}, {at: at(90), html: "c"}}
	got := chatInserts(msgs, rows)
	want := []int{0, 4, 6}
	if len(got) != len(want) {
		t.Fatalf("got %d inserts, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Before != w || got[i].HTML != rows[i].html {
			t.Errorf("row %q drawn before message %d, want %d", rows[i].html, got[i].Before, w)
		}
	}
}
