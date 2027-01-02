package plugins

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/mirror"
)

// TestALongMessageReachesAChiefOnAHostCutToFit (PR 5b round 1, F1): a valid
// message whose RENDERED turn is over the paste limit — a 16,000-byte body of
// short lines, each line break rendered " ⏎ " — is delivered cut to fit,
// measured on the rendered turn, ending with the truncated note; a paste
// would take it (mirror.SanitizePaste). A short one is not cut.
func TestALongMessageReachesAChiefOnAHostCutToFit(t *testing.T) {
	host := &hostTurns{}
	s, _, _, d, p, chief := hostDeliverFixtureWithin(t, host, mirror.MaxPaste)
	body := strings.Repeat("line of the long mail\n", 727) // 15,994 bytes
	if len(body) < 15900 || len(body) > MaxBodyBytes {
		t.Fatalf("fixture: %d bytes", len(body))
	}
	long, _, err := s.Submit(plugin(2), p.ID, MessageIn{ExternalID: "long-1", Sender: "someone@example.invalid", Subject: "hello", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if full := RenderMessage(p, long, false, Hints{}, Retry{}, nil); len(full) <= mirror.MaxPaste {
		t.Fatalf("instrument check: the whole turn renders %d bytes, within the limit, so nothing here is cut", len(full))
	}
	if r := d.Deliver(plugin(2), p.ID, long.ID, chief); r.Outcome != OutcomeDelivered {
		t.Fatalf("a long message: %+v; want delivered", r)
	}
	turn := host.sent[0]
	note := TruncatedNote(len(body))
	if len(turn) > mirror.MaxPaste || !strings.Contains(turn, note) || !strings.Contains(turn, "line of the long mail") {
		t.Fatalf("the turn is %d bytes (limit %d), its note present %v", len(turn), mirror.MaxPaste, strings.Contains(turn, note))
	}
	if _, err := mirror.SanitizePaste(turn); err != nil {
		t.Fatalf("a paste would refuse the cut turn: %v", err)
	}
	short, _, _ := s.Submit(plugin(2), p.ID, msg("short-1"))
	if r := d.Deliver(plugin(2), p.ID, short.ID, chief); r.Outcome != OutcomeDelivered || strings.Contains(host.sent[1], "[truncated") {
		t.Fatalf("a short message: %+v, cut %v", r, strings.Contains(host.sent[1], "[truncated"))
	}
}

// TestOneStuckMessageNeverHoldsUpTheQueue (PR 5b round 1, F1): DeliverQueued
// goes on past a message refused for good (a turn the window can never take:
// settled, never queued again), and stops only at a reason about the chief
// (busy), leaving the messages behind it queued.
func TestOneStuckMessageNeverHoldsUpTheQueue(t *testing.T) {
	host := &hostTurns{}
	s, ag, _, d, p, chief := hostDeliverFixture(t, host)
	stuck, _, _ := s.Submit(plugin(2), p.ID, msg("q-stuck"))
	next, _, _ := s.Submit(plugin(2), p.ID, msg("q-next"))
	host.errFor = func(m string) error {
		if strings.Contains(m, "body of q-stuck") {
			return fmt.Errorf("%w (refused for good)", ErrTurnRefused)
		}
		return nil
	}
	d.DeliverQueued(plugin(2), []Message{stuck, next}, chief)
	if got, _ := s.Message(plugin(2), next.ID); got.Status != StatusDelivered {
		t.Fatalf("the message behind a refused one: %s; want delivered", got.Status)
	}
	if got, _ := s.Message(plugin(2), stuck.ID); got.Status != StatusRefused {
		t.Fatalf("a message refused for good: %s; want refused (never queued again, and not unconfirmed: nothing was typed)", got.Status)
	}
	// Round 2: a refused turn is no user turn of the chief's chat.
	pp, _ := s.Plugin(plugin(2), p.ID)
	msgs, _ := ag.ListChatMessages(plugin(2), *pp.ChiefSessionID)
	for _, cm := range msgs {
		if strings.Contains(cm.Content, "body of q-stuck") {
			t.Fatalf("the refused turn was recorded in the chief's chat as %s", cm.Role)
		}
	}
	if len(msgs) == 0 {
		t.Fatal("instrument check: the delivered message wrote nothing to the chief's chat, so a refused one's absence proves nothing")
	}
	// A chief-wide refusal (busy) stops the run: the next stays queued.
	busy, _, _ := s.Submit(plugin(2), p.ID, msg("q-busy"))
	after, _, _ := s.Submit(plugin(2), p.ID, msg("q-after"))
	host.errFor = func(string) error { return &agentgateway.NotSent{Reason: agentgateway.UnsentBusy, Why: "busy"} }
	n := len(host.sent)
	d.DeliverQueued(plugin(2), []Message{busy, after}, chief)
	if len(host.sent) != n+1 {
		t.Fatalf("a busy chief was tried %d times, want once", len(host.sent)-n)
	}
	if got, _ := s.Message(plugin(2), after.ID); got.Status != StatusQueued {
		t.Fatalf("the message behind a busy chief: %s; want queued", got.Status)
	}
}

// TestAChiefNotTheOwnersStopsTheQueue (round 2): not_owners_chief is about
// the CHIEF, so the run stops at it instead of counting an attempt on every
// message of the batch.
func TestAChiefNotTheOwnersStopsTheQueue(t *testing.T) {
	host := &hostTurns{}
	s, ag, _, d, p, _ := hostDeliverFixture(t, host)
	other, err := ag.Create(session(3), agents.Agent{Name: "plg-host-chief-3", DisplayName: "chief", Status: agents.StatusStopped,
		Kind: agents.KindGateway, RunsOnHost: "host-juniper"})
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := s.Submit(plugin(2), p.ID, msg("o-1"))
	second, _, _ := s.Submit(plugin(2), p.ID, msg("o-2"))
	d.DeliverQueued(plugin(2), []Message{first, second}, other)
	f, _ := s.Message(plugin(2), first.ID)
	g, _ := s.Message(plugin(2), second.ID)
	if f.Attempts != 1 || g.Attempts != 0 {
		t.Fatalf("attempts %d and %d; want the run stopped at the first (1, 0)", f.Attempts, g.Attempts)
	}
	if len(host.sent) != 0 {
		t.Fatal("another owner's chief was sent a turn")
	}
}

// TestAMessageReasonDoesNotStopTheQueue: a message pending for a reason of
// its own (its plugin revoked) does not stop the ones behind it.
func TestAMessageReasonDoesNotStopTheQueue(t *testing.T) {
	host := &hostTurns{}
	s, _, _, d, p, chief := hostDeliverFixture(t, host)
	_, other := mustCreate(t, s, 2, "example-other-inbox")
	revokedMsg, _, _ := s.Submit(plugin(2), other.ID, msg("r-1"))
	if _, err := s.Revoke(plugin(2), other.ID); err != nil {
		t.Fatal(err)
	}
	live, _, _ := s.Submit(plugin(2), p.ID, msg("r-2"))
	d.DeliverQueued(plugin(2), []Message{revokedMsg, live}, chief)
	if got, _ := s.Message(plugin(2), live.ID); got.Status != StatusDelivered {
		t.Fatalf("the message behind a revoked plugin's: %s; want delivered", got.Status)
	}
}
