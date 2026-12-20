package api

import (
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestWithTurnShownDrawsTheTurnUntilTheLaneStoresIt pins withTurnShown's
// rule, case by case, on literal lines: the person's message of the latest
// turn is added at the end unless a stored user line OF THAT TURN (dated from
// its start on, less turnShownSkew) says the same words — so an earlier
// message of the same words never hides it, a different message stored after
// the start does not either, and a chief's turn is drawn as the stored one
// would be (its mark cut off, "Your chief").
func TestWithTurnShownDrawsTheTurnUntilTheLaneStoresIt(t *testing.T) {
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	earlier := []ui.ChatLine{
		{Role: "user", Kind: "text", Content: "yes", At: start.Add(-10 * time.Minute)},
		{Role: "assistant", Kind: "text", Content: "Posted.", At: start.Add(-9 * time.Minute)},
	}
	turn := func(text string) operatorChatTurn { return operatorChatTurn{text: text, started: start, running: true} }
	user := func(text string, at time.Time) ui.ChatLine { return ui.ChatLine{Role: "user", Kind: "text", Content: text, At: at} }
	// markedWords: a person's message holding the first turn's header end
	// (officers.OperatorChatHeaderEnd, as a literal) — RED at ff801cc72: the stored
	// first turn and the in-flight one were cut differently, so the bubble
	// was drawn twice, and a later message lost "Before".
	const markedWords = "Before\n\n--- Your owner says:\nafter"
	for _, c := range []struct {
		name  string
		lines []ui.ChatLine
		t     operatorChatTurn
		want  []ui.ChatLine
	}{
		{"not stored yet: drawn at the end", earlier, turn("Post the next one"),
			append(append([]ui.ChatLine{}, earlier...), user("Post the next one", start))},
		{"the same words said BEFORE the turn are another message", earlier, turn("yes"),
			append(append([]ui.ChatLine{}, earlier...), user("yes", start))},
		{"stored by the lane after the start: not drawn twice",
			append(append([]ui.ChatLine{}, earlier...), user("Post the next one", start.Add(40*time.Second))), turn("Post the next one"),
			append(append([]ui.ChatLine{}, earlier...), user("Post the next one", start.Add(40*time.Second)))},
		{"stored a little before the start (clock skew): still the turn's",
			[]ui.ChatLine{user("Post the next one", start.Add(-time.Second))}, turn("Post the next one"),
			[]ui.ChatLine{user("Post the next one", start.Add(-time.Second))}},
		{"another message stored after the start does not hide it",
			[]ui.ChatLine{user("something else", start.Add(time.Second))}, turn("Post the next one"),
			[]ui.ChatLine{user("something else", start.Add(time.Second)), user("Post the next one", start)}},
		{"a failed turn is drawn too (its reason goes under it)", nil, operatorChatTurn{text: "Post it", started: start, failed: "It did not answer just now."},
			[]ui.ChatLine{user("Post it", start)}},
		{"a chief's turn is drawn as the stored one is", nil, turn(chiefChatMark + "Check the queue"),
			[]ui.ChatLine{{Role: "user", Kind: "text", Content: "Check the queue", At: start, Typer: "Your chief"}}},
		{"no text: nothing", earlier, turn("  "), earlier},
		// The person's own words may contain the header's end marker: the
		// first turn (stored with muster's header) and a later one (stored
		// without) are each drawn whole, and once.
		{"a first message holding the header's marker: stored, not drawn twice",
			officerChatLines([]ui.ChatLine{user(officers.OperatorChatHeader(officers.Officer{}) + markedWords, start.Add(40*time.Second))}), turn(markedWords),
			[]ui.ChatLine{user(markedWords, start.Add(40*time.Second))}},
		{"a later message holding the header's marker: drawn whole, once",
			officerChatLines([]ui.ChatLine{user(markedWords, start.Add(40*time.Second))}), turn(markedWords),
			[]ui.ChatLine{user(markedWords, start.Add(40*time.Second))}},
		{"a first message holding the header's marker, not stored yet: drawn whole", nil, turn(markedWords),
			[]ui.ChatLine{user(markedWords, start)}},
		// The exact first message the e2e fixture seeds (e2e/officerfix: the
		// lane's own builder, OperatorChatFirstTurn) is drawn as its words.
		{"the stored first turn as the lane writes it: its words, once",
			officerChatLines([]ui.ChatLine{user(officers.OperatorChatFirstTurn(officers.Officer{ID: "o1", Owner: 7}, "What waits on me today?"), start.Add(40*time.Second))}),
			turn("What waits on me today?"),
			[]ui.ChatLine{user("What waits on me today?", start.Add(40*time.Second))}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := withTurnShown(append([]ui.ChatLine(nil), c.lines...), c.t)
			if len(got) != len(c.want) {
				t.Fatalf("got %d lines %+v; want %+v", len(got), got, c.want)
			}
			for i := range got {
				g, w := got[i], c.want[i]
				if g.Role != w.Role || g.Content != w.Content || !g.At.Equal(w.At) || g.Typer != w.Typer {
					t.Errorf("line %d: %+v; want %+v", i, g, w)
				}
			}
		})
	}
}
