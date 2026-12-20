package attention

import (
	"context"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// settledBy reads an ask's 0255 columns, and answered_via, as the system.
func settledBy(t *testing.T, s *PGStore, id int64) (via, channel, by, reason string) {
	t.Helper()
	if err := s.pool.QueryRow(authz.System(context.Background()), `SELECT coalesce(answered_via, ''), coalesce(answered_channel, ''),
		coalesce(cancelled_by, ''), coalesce(cancel_reason, '') FROM attention_asks WHERE id = $1`, id).Scan(&via, &channel, &by, &reason); err != nil {
		t.Fatalf("read ask %d: %v", id, err)
	}
	return
}

func asVia(uid int64, v authz.Via) context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: uid, Role: authz.RoleMember, Via: v})
}

// TestEachAnswerRecordsItsChannel (migration 0255): an answer records where
// it came from — the ask's page in a browser (web), a browser notification's
// button (web_shade), the phone's notification button (shade_button), the
// phone's app (app), attention_answer (mcp), a message to the asker
// (in_session) — and answered_via keeps its old values alongside.
func TestEachAnswerRecordsItsChannel(t *testing.T) {
	s, _, _ := pgStore(t)
	const sid = "1c2d3e4f-5a6b-4c7d-8e9f-0a1b2c3d4e5f"
	ask := func() Ask {
		return mustAsk(t, s, 2, New{Asker: session, Question: "Deploy now?", Options: []string{"now", "wait"}})
	}
	for _, c := range []struct {
		name    string
		answer  func(id int64) error
		via, ch string
	}{
		{"the ask's page", func(id int64) error { _, err := s.Answer(as(2), id, "now"); return err }, ViaBrowser, ChannelWeb},
		{"a browser notification's button", func(id int64) error {
			_, err := s.Answer(WithAnswerChannel(as(2), ChannelWebShade), id, "now")
			return err
		}, ViaBrowser, ChannelWebShade},
		{"the phone's notification button", func(id int64) error {
			_, err := s.Answer(WithAnswerChannel(asVia(2, authz.ViaDevice), ChannelShadeButton), id, "now")
			return err
		}, ViaDevice, ChannelShadeButton},
		{"the phone's app", func(id int64) error { _, err := s.Answer(asVia(2, authz.ViaDevice), id, "now"); return err }, ViaDevice, ChannelApp},
		{"attention_answer", func(id int64) error { _, err := s.AnswerFromSession(as(2), id, "now", "ws", sid); return err }, ViaMCP, ChannelMCP},
	} {
		a := ask()
		if err := c.answer(a.ID); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if via, ch, _, _ := settledBy(t, s, a.ID); via != c.via || ch != c.ch {
			t.Errorf("%s: answered_via %q, answered_channel %q; want %q, %q", c.name, via, ch, c.via, c.ch)
		}
	}
	a := ask()
	got, err := s.AnswerInSession(as(2), session, "go ahead", 0, nil)
	if err != nil || len(got) != 1 || got[0].ID != a.ID {
		t.Fatalf("in session: %v %+v", err, got)
	}
	if _, ch, _, _ := settledBy(t, s, a.ID); ch != ChannelInSession {
		t.Errorf("an answer in session: answered_channel %q, want %q", ch, ChannelInSession)
	}
}

// TestEachCancelRecordsWhoAndWhy (migration 0255): a cancel records who
// withdrew the ask — the owner through their own door, the asker it marks,
// the system for a sweep — and the reason its context names; an answer
// records no canceller.
func TestEachCancelRecordsWhoAndWhy(t *testing.T) {
	s, _, _ := pgStore(t)
	ask := func() Ask {
		return mustAsk(t, s, 2, New{Asker: session, Question: "Deploy now?", Options: []string{"now", "wait"}})
	}
	for _, c := range []struct {
		name       string
		ctx        context.Context
		by, reason string
	}{
		{"the owner's Dismiss", WithCancelActor(as(2), CancelledByOwner, "asks_dismiss"), CancelledByOwner, "asks_dismiss"},
		{"the owner's phone, unmarked", asVia(2, authz.ViaDevice), CancelledByOwner, ""},
		{"the asker's tool", WithCancelActor(asVia(2, authz.ViaMirrorHost), CancelledByAsker, "attention_cancel"), CancelledByAsker, "attention_cancel"},
		{"a sweep acting for the owner", WithCancelActor(asVia(2, authz.ViaAttention), "", "sweepHostJobs.func1"), CancelledBySystem, "sweepHostJobs.func1"},
	} {
		a := ask()
		if _, err := s.Cancel(c.ctx, a.ID); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if _, _, by, reason := settledBy(t, s, a.ID); by != c.by || reason != c.reason {
			t.Errorf("%s: cancelled_by %q, cancel_reason %q; want %q, %q", c.name, by, reason, c.by, c.reason)
		}
	}
	a := ask()
	if _, err := s.Answer(as(2), a.ID, "now"); err != nil {
		t.Fatal(err)
	}
	if _, _, by, _ := settledBy(t, s, a.ID); by != "" {
		t.Errorf("an answered ask records a canceller: %q", by)
	}
}
