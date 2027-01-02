package api

import (
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
)

// TestAnOpenOwnerCardCarriesTheAnswerRoute: the answer route a session view's
// chief strip posts a stored question card's answer to is drawn from the card
// state the server composes — the Attention view's answer route (POST
// /asks/asks/{id}/answer), pinned as a literal — and only while it is open.
func TestAnOpenOwnerCardCarriesTheAnswerRoute(t *testing.T) {
	for id, want := range map[int64]string{42: "/asks/asks/42/answer", 90210: "/asks/asks/90210/answer"} {
		if got := ownerCardState(attention.Ask{ID: id, Status: attention.Open}).AnswerPath; got != want {
			t.Errorf("open card %d: AnswerPath %q, want %q", id, got, want)
		}
	}
	for _, st := range []attention.Status{attention.Answered, attention.Expired, attention.Cancelled} {
		if got := ownerCardState(attention.Ask{ID: 42, Status: st}).AnswerPath; got != "" {
			t.Errorf("a %v card carries an answer route %q", st, got)
		}
	}
}
