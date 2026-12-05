package mirror

import (
	"context"
	"errors"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// TestAGrantReachesItsWindowsAndNothingElse drives the chokepoint's grant arm
// (accessWindow) directly — no route gate in front of it — so each refusal
// below is the plugin's own:
//   - the person a grant names reaches its window, to watch, and to type only
//     where the window grants typing;
//   - another session, another window of the same session, another host, the
//     session's "active window" ("") on a per-window grant, another owner,
//     and another person holding the same grant are each ErrNoPrincipal;
//   - plain access (the owner-wide check every other method takes) refuses a
//     grant outright.
func TestAGrantReachesItsWindowsAndNothingElse(t *testing.T) {
	const owner, person, stranger = 11, 22, 33
	as := func(uid int64) context.Context {
		return authz.WithPrincipal(context.Background(), authz.Principal{UserID: uid, Role: authz.RoleMember, Via: authz.ViaSession})
	}
	g := Grant{Owner: owner, Person: person, Windows: []GrantWindow{
		{Host: "host-a", Session: "work", Window: "@3", Operate: true},
		{Host: "host-a", Session: "notes", Window: "@7", Operate: false},
	}}
	aim := func(ctx context.Context) context.Context { return ForGrant(ctx, g) }

	ok := func(what string, ctx context.Context, need authz.TeamRole, host, session, window string) {
		t.Helper()
		if o, err := accessWindow(ctx, need, host, session, window); err != nil || o != owner {
			t.Errorf("%s: %d, %v; want owner %d", what, o, err, owner)
		}
	}
	refused := func(what string, ctx context.Context, need authz.TeamRole, host, session, window string) {
		t.Helper()
		if o, err := accessWindow(ctx, need, host, session, window); !errors.Is(err, ErrNoPrincipal) {
			t.Errorf("%s: %d, %v; want ErrNoPrincipal", what, o, err)
		}
	}
	p := aim(as(person))
	ok("watch the granted window", p, authz.TeamViewer, "host-a", "work", "@3")
	ok("type into the granted window", p, authz.TeamOperator, "host-a", "work", "@3")
	ok("watch the read-only window", p, authz.TeamViewer, "host-a", "notes", "@7")
	refused("type into the read-only window", p, authz.TeamOperator, "host-a", "notes", "@7")
	refused("another session on the same host", p, authz.TeamViewer, "host-a", "other", "@3")
	refused("another window of the granted session", p, authz.TeamViewer, "host-a", "work", "@4")
	refused("the granted session's active window", p, authz.TeamViewer, "host-a", "work", "")
	refused("another host", p, authz.TeamViewer, "host-b", "work", "@3")
	refused("another person with the same grant", aim(as(stranger)), authz.TeamViewer, "host-a", "work", "@3")
	other := Grant{Owner: 44, Person: person, Windows: g.Windows}
	refused("a grant aimed elsewhere than its owner", context.WithValue(ForOwner(as(person), owner), grantKey{}, other), authz.TeamViewer, "host-a", "work", "@3")
	if _, err := access(p, authz.TeamViewer); !errors.Is(err, ErrNoPrincipal) {
		t.Errorf("owner-wide access through a grant: %v; want ErrNoPrincipal", err)
	}
	// CONTROL: the owner's own request is access's, untouched by the arm.
	ok("the owner's own window", as(owner), authz.TeamOperator, "host-a", "other", "@9")
}
