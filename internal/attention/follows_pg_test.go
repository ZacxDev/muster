package attention

import (
	"context"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/users"
)

// officerAsk files, as uid, an officer's ask raised from item own that
// references items refs.
func officerAsk(t *testing.T, s *PGStore, uid, own int64, refs ...int64) Ask {
	t.Helper()
	return officerAskAs(t, s, as(uid), own, refs...)
}

// officerAskAs is officerAsk filed as principal ctx (a team's, say).
func officerAskAs(t *testing.T, s *PGStore, ctx context.Context, own int64, refs ...int64) Ask {
	t.Helper()
	var rs []askref.Ref
	for _, id := range refs {
		rs = append(rs, askref.Ref{Kind: askref.KindItem, ID: id})
	}
	a, err := s.Create(ctx, New{Asker: Asker{System: true, Label: "officer marketing:example"}, Question: "Post it?",
		Context: &ItemContext{Officer: "marketing:example", ItemID: own, Kind: "plugin.plan", Subject: "plugin:8:plan"}, Refs: rs})
	if err != nil {
		t.Fatalf("an officer's ask: %v", err)
	}
	return a
}

// TestAnOfficersAskFollowsTheEarlierAskAboutItsItems: the rule
// (follows.go), on the chain an officer leaves — an ask about 748 that
// references 711, then one about 796 that references 748, then one about 800
// that references 796 — each follows the one before it and the first follows
// none. Distractors that must never be named: another owner's ask about 796
// filed between them (row-level security, and the owner check), a plain
// session's ask, and a LATER ask about the same item (only an older ask is
// followed). Red at origin/main: FollowedAsks does not exist there.
func TestAnOfficersAskFollowsTheEarlierAskAboutItsItems(t *testing.T) {
	s, _, _ := pgStore(t)
	first := officerAsk(t, s, 2, 748, 748, 711)
	second := officerAsk(t, s, 2, 796, 796, 748)
	officerAsk(t, s, 3, 796, 796) // another owner's, about the same item
	mustAsk(t, s, 2, New{Asker: session, Question: "Which branch?"})
	third := officerAsk(t, s, 2, 800, 796)
	later := officerAsk(t, s, 2, 711) // newer than first: never what first follows

	got, err := s.FollowedAsks(as(2), []int64{first.ID, second.ID, third.ID})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]FollowedAsk{second.ID: {ID: first.ID, Owner: 2}, third.ID: {ID: second.ID, Owner: 2}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FollowedAsks = %v, want %v (first %d, second %d, third %d, later %d)", got, want, first.ID, second.ID, third.ID, later.ID)
	}
	// The same item asked about again follows the newest earlier ask RAISED
	// from it (second) — not third, which only references 796: the rule
	// matches an earlier ask's own item, never its references.
	again := officerAsk(t, s, 2, 796)
	if got, err := s.FollowedAsks(as(2), []int64{again.ID}); err != nil || got[again.ID] != (FollowedAsk{ID: second.ID, Owner: 2}) {
		t.Fatalf("an ask about 796 again: %v %v; want it to follow %d (the newest earlier ask raised from 796)", got, err, second.ID)
	}
	// Another reader names nothing of owner 2's.
	if got, err := s.FollowedAsks(as(3), []int64{second.ID, third.ID}); err != nil || len(got) != 0 {
		t.Fatalf("user 3 reads %v %v of user 2's chain; want nothing", got, err)
	}
}

// TestAMembersAskNeverFollowsItsTeamsAsk: attention_asks is TEAM-READABLE
// (0127), so a member reads their team's asks — and item ids are only
// unique per table, not per owner's meaning: a team's officer ask about
// item 900 and the member's own later ask about 900 are two owners' work.
// The member's ask must not follow the team's, though row-level security
// shows the member both (the positive control). Red with the query's
// b.owner_id = a.owner_id removed.
func TestAMembersAskNeverFollowsItsTeamsAsk(t *testing.T) {
	s, pool, dsn := pgStore(t)
	ctx := context.Background()
	dbtest.OwnerExec(t, dsn, `SELECT setval(pg_get_serial_sequence('public.users', 'id'), (SELECT max(id) FROM public.users))`)
	var member int64
	if err := pool.QueryRow(authz.System(ctx), `INSERT INTO users (role, display_name) VALUES ('member', 'Mo Member') RETURNING id`).Scan(&member); err != nil {
		t.Fatal(err)
	}
	us := users.NewPG(pool)
	team, err := us.CreateTeam(ctx, users.Actor{UserID: 1, Via: authz.ViaSession}, "Followers "+strconv.FormatInt(time.Now().UnixNano()%1e9, 36), member)
	if err != nil {
		t.Fatal(err)
	}
	acct, err := us.Account(authz.System(ctx), member)
	if err != nil {
		t.Fatal(err)
	}
	asMember := authz.WithPrincipal(ctx, authz.Principal{UserID: member, Role: acct.Role, Via: authz.ViaSession, Teams: acct.Teams})
	asTeam := authz.WithPrincipal(ctx, authz.Principal{UserID: team.ID, Role: authz.RoleMember, Via: authz.ViaAgent, Team: true})

	teams := officerAskAs(t, s, asTeam, 900, 900)
	mine := officerAskAs(t, s, asMember, 900, 900)
	// POSITIVE CONTROL: the member reads the team's ask, so only the query's
	// own owner predicate can keep the two apart.
	if a, err := s.Get(asMember, teams.ID); err != nil || a.Owner != team.ID {
		t.Fatalf("CONTROL: the member cannot read the team's ask %d (%v, owner %d): this test would prove nothing", teams.ID, err, a.Owner)
	}
	got, err := s.FollowedAsks(asMember, []int64{mine.ID, teams.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("FollowedAsks = %v; want nothing — the member's ask %d must not follow the team's %d", got, mine.ID, teams.ID)
	}
	// The member's next ask about 900 does follow their own.
	next := officerAskAs(t, s, asMember, 900)
	if got, err := s.FollowedAsks(asMember, []int64{next.ID}); err != nil || got[next.ID] != (FollowedAsk{ID: mine.ID, Owner: member}) {
		t.Fatalf("the member's next ask: %v %v; want it to follow their own %d", got, err, mine.ID)
	}
}
