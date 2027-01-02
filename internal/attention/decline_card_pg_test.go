package attention

import (
	"errors"
	"testing"
)

// TestDeclineCardFromSessionMovesOnlyAnOwnerCardsOwnOption pins the store's
// half of attention_answer's decline (declineCardSQL): it records an MCP
// answer on an OPEN OWNER CARD only when the answer is one of the card's own
// stored options — never another text, never on an ask that is not an owner
// card — with the same provenance as AnswerFromSession, and only once. The
// CONTROL: AnswerFromSession still refuses the very same answer on the card
// (ErrNotOwnerDoor).
func TestDeclineCardFromSessionMovesOnlyAnOwnerCardsOwnOption(t *testing.T) {
	s, _, _ := pgStore(t)
	const sid = "1c2d3e4f-5a6b-4c7d-8e9f-0a1b2c3d4e5f"
	card := mustAsk(t, s, 2, New{Asker: session, Question: "Start this agent?", Options: []string{"Approve and start", "Don't start"}, OwnerCard: true})
	plain := mustAsk(t, s, 2, New{Asker: session, Question: "Deploy now?", Options: []string{"now", "Don't start"}})

	if _, err := s.AnswerFromSession(as(2), card.ID, "Don't start", "ws", sid); !errors.Is(err, ErrNotOwnerDoor) {
		t.Fatalf("CONTROL: AnswerFromSession on the owner card: %v; want ErrNotOwnerDoor", err)
	}
	if _, err := s.DeclineCardFromSession(as(2), card.ID, "do not start it", "ws", sid); !errors.Is(err, ErrNotOwnerDoor) {
		t.Fatalf("a text that is not one of the card's options: %v; want ErrNotOwnerDoor (left open)", err)
	}
	if a, err := s.DeclineCardFromSession(as(2), plain.ID, "Don't start", "ws", sid); !errors.Is(err, ErrNotOpen) || a.Status != Open {
		t.Fatalf("an ask that is not an owner card: %v (%s); want ErrNotOpen, left open", err, a.Status)
	}
	a, err := s.DeclineCardFromSession(as(2), card.ID, " Don't start ", "ws", sid)
	if err != nil || a.Status != Answered || a.Answer != "Don't start" || a.AnsweredBy != ByOperator ||
		a.AnsweredVia.Via != ViaMCP || a.AnsweredVia.Host != "ws" || a.AnsweredVia.Session != sid {
		t.Fatalf("the decline: %v %+v", err, a)
	}
	if _, err := s.DeclineCardFromSession(as(2), card.ID, "Don't start", "ws", sid); !errors.Is(err, ErrNotOpen) {
		t.Fatalf("a second decline: %v; want ErrNotOpen", err)
	}
}
