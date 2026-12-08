package notifypref

import (
	"context"
	"errors"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// TestRouteReplyNoConfirmIsOnUntilTurnedOffAndIsPerUser: "Let sessions answer
// routed requests without confirming" reads ON for a person who never chose
// (no row, and a row another switch wrote: migration 0222's default); off is
// that user's alone and leaves their other switches as they were; another
// user can neither read nor write it.
func TestRouteReplyNoConfirmIsOnUntilTurnedOffAndIsPerUser(t *testing.T) {
	p := pgStore(t)
	for _, uid := range []int64{2, 3} {
		if on, err := p.RouteReplyNoConfirm(asUser(uid), uid); err != nil || !on {
			t.Fatalf("user %d by default (no row): on=%v err=%v, want on", uid, on, err)
		}
	}
	if err := p.SetPagesAgentShare(asUser(2), 2, false); err != nil {
		t.Fatal(err)
	}
	if on, err := p.RouteReplyNoConfirm(asUser(2), 2); err != nil || !on {
		t.Fatalf("a row written by the pages switch: on=%v err=%v, want on (the column default)", on, err)
	}
	if err := p.SetRouteReplyNoConfirm(asUser(2), 2, false); err != nil {
		t.Fatal(err)
	}
	if on, err := p.RouteReplyNoConfirm(asUser(2), 2); err != nil || on {
		t.Fatalf("user 2 turned it off: on=%v err=%v", on, err)
	}
	if on, _ := p.PagesAgentShare(asUser(2), 2); on {
		t.Fatal("the routed-reply switch changed the pages switch")
	}
	if on, _ := p.RouteReplyNoConfirm(asUser(3), 3); !on {
		t.Fatal("user 2's off reached user 3")
	}
	if _, err := p.RouteReplyNoConfirm(asUser(3), 2); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("user 3 read user 2's switch: err=%v", err)
	}
	if err := p.SetRouteReplyNoConfirm(asUser(3), 2, true); err == nil {
		t.Fatal("user 3 wrote user 2's switch")
	}
	if on, _ := p.RouteReplyNoConfirm(asUser(2), 2); on {
		t.Fatal("user 3's write changed user 2's switch")
	}
	if err := p.SetRouteReplyNoConfirm(asUser(2), 2, true); err != nil {
		t.Fatal(err)
	}
	if on, err := p.RouteReplyNoConfirm(asUser(2), 2); err != nil || !on {
		t.Fatalf("user 2 turned it back on: on=%v err=%v", on, err)
	}
}

// TestRouteReplyNoConfirmIsAlwaysOffForATeam: a TEAM owner reads OFF with no
// row and with a row forced TRUE, as the team and as the system; a person
// beside it reads on in both cases (the control).
func TestRouteReplyNoConfirmIsAlwaysOffForATeam(t *testing.T) {
	p := pgStore(t)
	dbtest.OwnerExec(t, dbtest.DSN(t), `INSERT INTO users (id, role, kind, display_name) OVERRIDING SYSTEM VALUE
		VALUES (9002, 'member', 'team', 'routed reply default team') ON CONFLICT (id) DO NOTHING`)
	team := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 9002, Team: true, Role: authz.RoleMember, Via: authz.ViaMirrorHost})
	sys := authz.System(context.Background())
	check := func(when string) {
		t.Helper()
		if on, err := p.RouteReplyNoConfirm(team, 9002); err != nil || on {
			t.Fatalf("a team %s, as the team: on=%v err=%v, want off", when, on, err)
		}
		if on, err := p.RouteReplyNoConfirm(sys, 9002); err != nil || on {
			t.Fatalf("a team %s, as the system: on=%v err=%v, want off", when, on, err)
		}
		if on, err := p.RouteReplyNoConfirm(asUser(3), 3); err != nil || !on {
			t.Fatalf("control: a person %s: on=%v err=%v, want on", when, on, err)
		}
	}
	check("with no row")
	dbtest.OwnerExec(t, dbtest.DSN(t), `INSERT INTO notify_preferences (owner_id, route_reply_no_confirm) VALUES (9002, true), (3, true)`)
	check("whose row is forced true")
}
