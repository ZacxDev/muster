package api

import (
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// 🔴 THE SEAM: the turn muster delivers an answer as (renderAttentionAnswer)
// is the row the transcript hides (ui.IsAttentionAnswerDelivery) — a change
// to either side's shape that the other did not follow would put the fenced
// block back in the person's bubbles, or hide nothing. Both renders: a browser
// answer and a session's attention_answer (answeredViaLine), with a multi-line
// question and answer.
func TestTheAnswerDeliveryIsHiddenFromTheTranscript(t *testing.T) {
	for _, a := range []attention.Ask{
		{ID: 41, Question: "Which model should the new agent run?", Answer: "model-q (OpenRouter)"},
		{ID: 77, Question: "Two lines\nof question", Answer: "and two\nof answer",
			AnsweredVia: attention.AnswerSource{Via: attention.ViaMCP, Host: "host-a", Session: "abc-123"}},
	} {
		turn := renderAttentionAnswer(a)
		if !ui.IsAttentionAnswerDelivery("user", false, turn) {
			t.Errorf("ask %d's delivery is not recognised by the transcript:\n%s", a.ID, turn)
		}
		if ui.IsAttentionAnswerDelivery("user", true, turn) {
			t.Errorf("ask %d: a TYPED row is hidden", a.ID)
		}
	}
}
