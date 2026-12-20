package officers

import "testing"

// TestOperatorChatStartReadsWhereTheChatBeginsByPosition pins
// OperatorChatStart on literal answers: the chat begins at its first turn (the
// lane's header, then the words); a message before it is not the chat's
// whatever it says — the instance's start-up prompt, and also words a person
// could type; a window without the first turn is wholly the chat's when the
// turn is older than it (whole false), and none of it when the session never
// stored one (whole true).
func TestOperatorChatStartReadsWhereTheChatBeginsByPosition(t *testing.T) {
	o := Officer{ID: "example:main", Owner: 7, MaxInstances: 1}
	kickoff := KickoffText(o, 1)
	first := OperatorChatFirstTurn(o, "What waits on me today?")
	for _, c := range []struct {
		name  string
		texts []string
		whole bool
		want  int
	}{
		{"the start-up prompt, then the first turn", []string{kickoff, first, "And tomorrow?"}, true, 1},
		{"a person-like line before the first turn", []string{"What waits on me today?", first}, true, 1},
		{"the first turn first", []string{first, "And tomorrow?"}, true, 0},
		{"a later turn holding the header's words is not the start", []string{"Hello", first}, false, 1},
		{"no first turn, the window begins inside the chat", []string{"And tomorrow?", "Thanks"}, false, OperatorChatStartsEarlier},
		{"no first turn in the whole session", []string{kickoff}, true, 1},
		{"no user message at all, whole", nil, true, 0},
		{"no user message at all, a window", nil, false, OperatorChatStartsEarlier},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := OperatorChatStart(c.texts, c.whole); got != c.want {
				t.Errorf("OperatorChatStart = %d; want %d", got, c.want)
			}
		})
	}
	if OperatorChatStartsEarlier != -1 {
		t.Errorf("OperatorChatStartsEarlier = %d; want -1 (never an index)", OperatorChatStartsEarlier)
	}
}

// TestOperatorChatHeaderCutKeepsItsAnswers: the cut reads the first turn as
// OperatorChatStart does (operatorChatFirstTurnWords) and its answers are
// unchanged: the words after muster's header, and any other message as it is.
func TestOperatorChatHeaderCutKeepsItsAnswers(t *testing.T) {
	o := Officer{ID: "example:main", Owner: 7}
	for _, c := range []struct{ in, want string }{
		{OperatorChatFirstTurn(o, "What waits on me today?"), "What waits on me today?"},
		{"What waits on me today?", "What waits on me today?"},
		{OperatorChatHeaderStart + " no end marker", OperatorChatHeaderStart + " no end marker"},
	} {
		if got := OperatorChatHeaderCut(c.in); got != c.want {
			t.Errorf("OperatorChatHeaderCut(%.60q) = %q; want %q", c.in, got, c.want)
		}
	}
}
