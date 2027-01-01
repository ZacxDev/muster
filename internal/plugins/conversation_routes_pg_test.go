package plugins

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/users"
)

// WHAT THE STORE HOLDS ABOUT A MESSAGE THAT WENT STRAIGHT TO A SESSION
// (conversation_routes.go), against a real Postgres.

// straight stores a message and routes it by its conversation.
func (w draftWorld) straight(t *testing.T, ext string) (Message, Route) {
	t.Helper()
	m, _, err := w.s.Submit(plugin(2), w.p.ID, msg(ext))
	if err != nil {
		t.Fatal(err)
	}
	r, err := w.s.CreateRouteFrom(plugin(2), w.chief.ID, 2, m.ID, target, time.Hour, RouteOrigin{Via: RouteViaConversation, Session: target.Key, How: PlacedByReply})
	if err != nil || !r.ByConversation {
		t.Fatalf("route %s by conversation: %+v %v", ext, r, err)
	}
	return m, r
}

// TestAStraightMessageIsNoTurnOfTheChiefs: a chief on a machine is dealing with the last
// message it was GIVEN, never with one that went past it to a session.
func TestAStraightMessageIsNoTurnOfTheChiefs(t *testing.T) {
	w := newDraftWorld(t)
	w.straight(t, "past")
	if id, err := w.s.MessageOfTurn(session(2), w.chief.ID, true); err != nil || id != w.m.ID {
		t.Errorf("the chief's message is %d (%v), want %d", id, err, w.m.ID)
	}
}

// TestAStraightMessageIsQueuedOnceAndOnlyWhenItIsNobodysNow: an open route, one that owes
// nothing, and a message that has another route by then are left alone.
func TestAStraightMessageIsQueuedOnceAndOnlyWhenItIsNobodysNow(t *testing.T) {
	w := newDraftWorld(t)
	ctx := session(2)
	returned := func(when, route string, want bool) {
		t.Helper()
		if got, err := w.s.ReturnStraight(ctx, route, false); err != nil || got != want {
			t.Fatalf("%s: returned %v (%v), want %v", when, got, err, want)
		}
	}
	fail := func(r Route, handBack string) {
		t.Helper()
		if _, err := w.s.FailRoute(ctx, r.RouteID, "gone", handBack); err != nil {
			t.Fatal(err)
		}
	}
	m, r := w.straight(t, "one")
	returned("an open route", r.RouteID, false)
	fail(r, "")
	returned("one that owes no hand-back", r.RouteID, false)

	m2, r2 := w.straight(t, "two")
	fail(r2, "gone")
	second, err := w.s.CreateRoute(ctx, w.chief.ID, 2, m2.ID, target, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	returned("a message another session has", r2.RouteID, false)
	fail(second, "")
	returned("a message nobody has", r2.RouteID, true)
	returned("again", r2.RouteID, false)
	if got, _ := w.s.Message(ctx, m2.ID); got.Status != StatusQueued || got.AgentID != nil {
		t.Errorf("the message: %+v", got)
	}
	if acts := auditActions(t, w, MessageObject(m2.ID)); acts[len(acts)-1] != ActionReturned {
		t.Errorf("its trail: %v", acts)
	}
	if got, _ := w.s.Message(ctx, m.ID); got.Status != StatusDelivered {
		t.Errorf("the first message: %+v", got.Status)
	}
	m3, r3 := w.straight(t, "three")
	fail(r3, "gone")
	d := w.file(t, m3, "A reply the chief drafted.")
	returned("a message with a reply waiting for its owner", r3.RouteID, false)
	if _, err := w.s.DecideDraftFrom(ctx, d.ID, DraftDecision{}); err != nil {
		t.Fatal(err)
	}
	returned("once the reply is refused", r3.RouteID, true)
	// One the chief had in a turn is its own to deal with: the ordinary hand-back.
	turn := w.route(t, w.m)
	fail(turn, "gone")
	returned("a message the chief had", turn.RouteID, false)
}

// TestAnOlderServerHoldsAStraightRoutesAnswer: a server from before 0277 knows no straight
// route. What it asks of a message before it lets an allowlisted sender's answer out unread is
// whether one of its routes has a judged_why, spelled here as that server spells it. This
// server reads no judgement there: the chief may still choose once.
func TestAnOlderServerHoldsAStraightRoutesAnswer(t *testing.T) {
	w := newDraftWorld(t)
	ctx := session(2)
	older := func(m Message) (judged bool) {
		t.Helper()
		if err := w.s.pool.QueryRow(ctx, `SELECT coalesce(bool_or(coalesce(a.detail->>'judged_why', '') <> ''), false)
			FROM (SELECT * FROM session_routes WHERE plugin_message_id = $1) r
			LEFT JOIN LATERAL (SELECT detail FROM audit_log WHERE user_id = r.owner_id AND at >= r.created_at
				AND action = 'session_route.routed' AND object = 'session_route:' || r.route_id ORDER BY at LIMIT 1) a ON true`, m.ID).Scan(&judged); err != nil {
			t.Fatal(err)
		}
		return judged
	}
	m, r := w.straight(t, "held")
	if !older(m) {
		t.Error("an older server would send this answer out unread")
	}
	w.route(t, w.m)
	if older(w.m) {
		t.Error("CONTROL: an ordinary route reads as judged")
	}
	rs, err := w.s.MessageRoutes(ctx, m.ID)
	if err != nil || len(rs) != 1 || rs[0].Judged() || rs[0].Why != "" {
		t.Fatalf("this server's own reading: %+v %v", rs, err)
	}
	if _, err := w.s.FailRoute(ctx, r.RouteID, "gone", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.CreateRouteFrom(ctx, w.chief.ID, 2, m.ID, target, time.Hour, RouteOrigin{Judged: "It is on that."}); err != nil {
		t.Errorf("the chief's own choice after it: %v", err)
	}
}

// TestAReplyLetOutUnreadIsNobodysDecision (REGRESSION: red before, when every approval counted
// as the owner's): an allowlisted sender's answer is approved by the server itself, so it does
// not restart the count of messages that went past everybody. The owner's own approval does.
func TestAReplyLetOutUnreadIsNobodysDecision(t *testing.T) {
	w := newDraftWorld(t)
	ctx := session(2)
	say := func(ext string) Message {
		t.Helper()
		in := msg(ext)
		in.Thread, in.Messages = "room-1", MessageRefs{{ExternalID: ext}}
		m, _, err := w.s.Submit(plugin(2), w.p.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	for name, unread := range map[string]bool{"let out unread": true, "approved by the owner": false} {
		ext := strings.ReplaceAll(name, " ", "-")
		m := say(ext)
		if ok, err := w.s.BeginDelivery(ctx, m.ID, w.chief.ID); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if ok, err := w.s.RecordDelivery(ctx, m.ID, w.chief.ID, StatusDelivered); err != nil || !ok {
			t.Fatal(ok, err)
		}
		r, err := w.s.CreateRouteFrom(ctx, w.chief.ID, 2, m.ID, target, time.Hour, RouteOrigin{})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.s.AnswerRoute(ctx, r.RouteID, "Noon."); err != nil {
			t.Fatal(err)
		}
		_, d, err := w.s.RelayRoute(ctx, r.RouteID, w.chief.Name, unread)
		if err != nil {
			t.Fatal(err)
		}
		if !unread {
			w.approve(t, d)
		}
		th, err := w.s.ConversationThread(ctx, say(ext+"-next"), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, a := range th.Acts {
			if a.MessageID != m.ID || a.Route {
				continue
			}
			found = true
			if decided := a.DecidedAt != nil; decided == unread {
				t.Errorf("%s: the owner decided it: %v", name, decided)
			}
		}
		if !found {
			t.Errorf("CONTROL: %s: the reply is not among %+v", name, th.Acts)
		}
	}
}

// TestAReplysCheckAndClaimNameWhatItAnswersAndWhoWroteIt: both listings of a reply carry the
// newest message of theirs in the delivery and the writer's mark, so that a plugin can check
// the very text it will send.
func TestAReplysCheckAndClaimNameWhatItAnswersAndWhoWroteIt(t *testing.T) {
	w := newDraftWorld(t)
	ctx := session(2)
	if _, _, _, err := w.s.SetDraftChecks(ctx, w.p.ID, true); err != nil {
		t.Fatal(err)
	}
	in := msg("parts")
	in.Messages = MessageRefs{{ExternalID: "m1"}, {ExternalID: "m2"}, {ExternalID: "o1", Own: true}}
	m, _, err := w.s.Submit(plugin(2), w.p.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	r, err := w.s.CreateRouteFrom(plugin(2), w.chief.ID, 2, m.ID, target, time.Hour, RouteOrigin{Via: RouteViaConversation, Session: target.Key})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.s.AnswerRoute(ctx, r.RouteID, "Noon."); err != nil {
		t.Fatal(err)
	}
	_, d, err := w.s.RelayRoute(ctx, r.RouteID, w.chief.Name, false)
	if err != nil {
		t.Fatal(err)
	}
	mark := SessionCode(target.Key)
	list, err := w.s.DraftsAwaitingCheck(plugin(2), w.p.ID, 9)
	if err != nil || len(list) != 1 || list[0].ReplyTo != "m2" || list[0].AgentCode != mark {
		t.Fatalf("the check listing: %+v %v", list, err)
	}
	if b, _ := json.Marshal(list[0]); !strings.Contains(string(b), `"reply_to":"m2"`) || !strings.Contains(string(b), `"agent_code":"`+mark+`"`) {
		t.Errorf("as the plugin reads it: %s", b)
	}
	if _, _, err := w.s.CheckDraft(plugin(2), w.p.ID, d.ID, DraftCheck{Sendable: true}); err != nil {
		t.Fatal(err)
	}
	w.approve(t, d)
	if c, ok, err := w.s.ClaimDraft(plugin(2), w.p.ID); err != nil || !ok || c.ReplyTo != "m2" || c.AgentCode != mark {
		t.Errorf("the claim: %+v %v %v", c, ok, err)
	}
}

// TestAMembersMarksAndNewsAreTheirOwn: a member of a team reads the team's agents and
// messages, and neither counts as their own.
func TestAMembersMarksAndNewsAreTheirOwn(t *testing.T) {
	w := newDraftWorld(t)
	ctx := context.Background()
	dbtest.OwnerExec(t, w.dsn, `SELECT setval(pg_get_serial_sequence('public.users', 'id'), (SELECT max(id) FROM public.users))`)
	us := users.NewPG(w.s.pool)
	team, err := us.CreateTeam(ctx, users.Actor{UserID: 1, Via: authz.ViaSession}, "Readers "+strconv.FormatInt(time.Now().UnixNano()%1e9, 36), 3)
	if err != nil {
		t.Fatal(err)
	}
	acct, err := us.Account(authz.System(ctx), 3)
	if err != nil {
		t.Fatal(err)
	}
	me := authz.WithPrincipal(ctx, authz.Principal{UserID: 3, Role: acct.Role, Via: authz.ViaSession, Teams: acct.Teams})
	asTeam := authz.WithPrincipal(ctx, authz.Principal{UserID: team.ID, Role: authz.RoleMember, Via: authz.ViaAgent, Team: true})
	mine := mustAgentAs(t, w.dsn, me, "marks-mine")
	w.straight(t, "teams")
	to, owned := strconv.FormatInt(team.ID, 10), strconv.FormatInt(w.chief.ID, 10)
	dbtest.OwnerExec(t, w.dsn, `SET session_replication_role = replica;
		UPDATE plugins SET owner_id = `+to+` WHERE id = `+strconv.FormatInt(w.p.ID, 10)+`;
		UPDATE plugin_messages SET owner_id = `+to+` WHERE plugin_id = `+strconv.FormatInt(w.p.ID, 10)+`;
		UPDATE session_routes SET owner_id = `+to+` WHERE agent_id = `+owned+`;
		UPDATE agents SET owner_id = `+to+` WHERE id = `+owned)
	t.Cleanup(func() { // the chief is another test's by name
		dbtest.OwnerExec(t, w.dsn, `SET session_replication_role = replica; DELETE FROM agent_secrets WHERE agent_id = `+owned+`;
			UPDATE agents SET name = 'plg-was-'||id WHERE id = `+owned)
	})
	for _, c := range []struct {
		who   string
		ctx   context.Context
		agent int64
		news  int
	}{{"the team", asTeam, w.chief.ID, 1}, {"the member", me, mine.ID, 0}} {
		marks, err := w.s.AgentMarks(c.ctx)
		if err != nil || !slices.Equal(slices.Collect(maps.Values(marks)), []int64{c.agent}) {
			t.Errorf("%s has marks %v (%v), want agent %d's alone", c.who, marks, err, c.agent)
		}
		if news, err := w.s.StraightUntold(c.ctx); err != nil || len(news) != c.news {
			t.Errorf("%s is told of %+v (%v), want %d", c.who, news, err, c.news)
		}
	}
}
