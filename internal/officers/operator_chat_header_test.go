package officers

import "testing"

// TestOperatorChatStartReadsWhereTheChatBeginsByPosition pins
// OperatorChatStart on literal answers: the chat begins at its first turn (the
// lane's header, then the words); a message before it is not the chat's
// whatever it says — the instance's start-up prompt, and also words a person
// could type; and with no first turn among the messages it FAILS OPEN — all
// of them are the chat's (the first turn may be older than the window, or
// deleted by the retention sweep), a lone start-up prompt included.
func TestOperatorChatStartReadsWhereTheChatBeginsByPosition(t *testing.T) {
	o := Officer{ID: "example:main", Owner: 7, MaxInstances: 1}
	kickoff := KickoffText(o, 1)
	first := OperatorChatFirstTurn(o, "What waits on me today?")
	for _, c := range []struct {
		name  string
		texts []string
		want  int
	}{
		{"the start-up prompt, then the first turn", []string{kickoff, first, "And tomorrow?"}, 1},
		{"a person-like line before the first turn", []string{"What waits on me today?", first}, 1},
		{"the first turn first", []string{first, "And tomorrow?"}, 0},
		{"a later turn holding the header's words is not the start", []string{"Hello", first}, 1},
		{"no first turn: the window begins inside the chat", []string{"And tomorrow?", "Thanks"}, OperatorChatStartsEarlier},
		{"no first turn, a lone start-up prompt: fails open", []string{kickoff}, OperatorChatStartsEarlier},
		{"no user message at all", nil, OperatorChatStartsEarlier},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := OperatorChatStart(c.texts); got != c.want {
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
