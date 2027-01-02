package plugins

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// pmWorld is owner 2 with a messages + post_metrics plugin bound to officer
// social:example, a second post_metrics plugin, a messages-only plugin, and
// an agent to file drafts as.
type pmWorld struct {
	s                  *PGStore
	pool               *pgxpool.Pool
	dsn                string
	p, other, noMetric Plugin
	agent              int64
}

func newPMWorld(t *testing.T) pmWorld {
	t.Helper()
	s, pool, dsn := pgStore(t)
	w := pmWorld{s: s, pool: pool, dsn: dsn}
	_, w.p = mustCreate(t, s, 2, "example-social")
	_, w.other = mustCreate(t, s, 2, "example-other")
	_, w.noMetric = mustCreate(t, s, 2, "example-plain")
	for _, p := range []*Plugin{&w.p, &w.other} {
		got, changed, err := s.SetThreadCapability(session(2), p.ID, CapPostMetrics, true)
		if err != nil || !changed || !got.Has(CapPostMetrics) {
			t.Fatalf("turn post_metrics on for %s: %+v %v %v", p.Name, got.Capabilities, changed, err)
		}
		*p = got
	}
	w.agent = mustAgent(t, dsn, 2, "plg-pm").ID
	return w
}

// draft stores an outbound draft of plugin p on venue with ref, finished
// `ago` before now (a Postgres interval), as officer, and returns its id.
// status other than sent stores the draft approved-and-unsent shape. A SENT
// draft is given a post_id (the venue's id, as a plugin reports it on send)
// unless noID; noPostID is draft with none.
func (w pmWorld) draft(t *testing.T, p Plugin, officer, venue, kind, ref, ago, status string) int64 {
	return w.draftID(t, p, officer, venue, kind, ref, ago, status, status == "sent")
}

func (w pmWorld) draftID(t *testing.T, p Plugin, officer, venue, kind, ref, ago, status string, withID bool) int64 {
	t.Helper()
	targetRef := "NULL"
	if kind != "post" {
		targetRef = "'r1'"
	}
	finished, claimed := "now() - interval '"+ago+"'", "now() - interval '"+ago+"'"
	if status != "sent" {
		finished, claimed = "NULL", "NULL"
	}
	var id int64
	err := w.pool.QueryRow(authz.System(context.Background()), `INSERT INTO plugin_reply_drafts (owner_id, agent_id, agent_name, body, expires_at, plugin_id,
			officer, venue, target_kind, target_ref, status, decided_at, approved_at, claimed_at, lease_until, finished_at, external_ref,
			approved_body_sha256, approved_media_sha256)
		VALUES (2, $1, 'a', 'hello', now() + interval '7 days', $2, $3, $4, $5, `+targetRef+`, $6, now(), now(), `+claimed+`, `+claimed+`, `+finished+`, $7,
			encode(sha256('hello'), 'hex'), '{}') RETURNING id`,
		w.agent, p.ID, officer, venue, kind, status, ref).Scan(&id)
	if err != nil {
		t.Fatalf("draft %s %s %s: %v", venue, kind, status, err)
	}
	if withID {
		dbtest.OwnerExec(t, w.dsn, `UPDATE plugin_reply_drafts SET post_id = '1790' || lpad(id::text, 12, '0') WHERE id = $1`, id)
	}
	return id
}

// sent is a post of w.p sent NOW whose reads muster files at once (the
// timer's sweep), and then `ago` passes: the draft's send and its reads'
// times all move back by it, as if filed at the send and read `ago` later.
func (w pmWorld) sent(t *testing.T, venue, ref, ago string) int64 {
	t.Helper()
	id := w.draft(t, w.p, "social:example", venue, "post", ref, "0 seconds", "sent")
	// Filed only (the sweep's first half): settling stays with the test's own sweeps.
	if err := w.s.inTx(owner2(), func(tx pgx.Tx) error { _, err := schedulePostMetricsTx(owner2(), tx, w.p.ID); return err }); err != nil {
		t.Fatalf("file the reads of draft %d: %v", id, err)
	}
	w.age(t, id, ago)
	return id
}

// age moves draft id's send and its reads back by ago (time passing).
func (w pmWorld) age(t *testing.T, id int64, ago string) {
	t.Helper()
	dbtest.OwnerExec(t, w.dsn, `UPDATE plugin_reply_drafts SET finished_at = finished_at - $2::interval WHERE id = $1`, id, ago)
	dbtest.OwnerExec(t, w.dsn, `UPDATE plugin_post_metrics SET sent_at = sent_at - $2::interval, due_at = due_at - $2::interval,
		lease_until = lease_until - $2::interval WHERE draft_id = $1`, id, ago)
}

// offsets is draft id's rows as "label=seconds after send" in due order.
func (w pmWorld) offsets(t *testing.T, id int64) string {
	t.Helper()
	rows, err := w.pool.Query(authz.System(context.Background()), `SELECT offset_label || '=' || extract(epoch FROM due_at - sent_at)::bigint
		FROM plugin_post_metrics WHERE draft_id = $1 ORDER BY due_at`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

// owner is the owner's principal, as the timer sweeps (officerPrincipal).
func owner2() context.Context { return as(2, authz.ViaOfficer) }

// TestReadsAreScheduledAtTheirOffsetsForSentPostsOnly: a feed post sent by a
// post_metrics plugin with a post_id gets three reads at + 86400 / 259200 /
// 604800 s, carrying that post_id; nothing is filed for a plugin without the
// capability, a draft not sent, a reply, a sent post with NO post_id (sent
// before its plugin reported one, or a story, whose send reports none), a
// post whose every read is already past due (sent 7 days 1 hour ago), or a
// revoked plugin's post. A second
// pass files nothing (one row per draft and offset). Literal seconds, not
// derived from the offsets table.
func TestReadsAreScheduledAtTheirOffsetsForSentPostsOnly(t *testing.T) {
	w := newPMWorld(t)
	feed := w.draft(t, w.p, "social:example", "instagram", "post", "https://social.example/p/AAA/", "1 hour", "sent")
	skip := map[string]int64{
		"no capability": w.draft(t, w.noMetric, "social:example", "instagram", "post", "https://social.example/p/BBB/", "1 hour", "sent"),
		"not sent":      w.draft(t, w.p, "social:example", "instagram", "post", "", "1 hour", "approved"),
		"a reply":       w.draft(t, w.p, "social:example", "instagram", "reply", "https://social.example/p/CCC/", "1 hour", "sent"),
		"no post_id":    w.draftID(t, w.p, "social:example", "facebook", "post", "https://social.example/posts/0/", "1 hour", "sent", false),
		"a story":       w.draftID(t, w.p, "social:example", "instagram_story", "post", "1790000000000001", "1 hour", "sent", false),
		"too old":       w.draft(t, w.p, "social:example", "facebook", "post", "https://social.example/posts/1/", "7 days 1 hour", "sent"),
	}
	filed, missing, err := w.s.SweepPostMetrics(owner2())
	if err != nil || filed != 3 || missing != 0 {
		t.Fatalf("sweep: filed %d missing %d %v; want 3 filed (the one post with a post_id), 0 missing", filed, missing, err)
	}
	if got := w.offsets(t, feed); got != "24h=86400,72h=259200,7d=604800" {
		t.Errorf("the feed post's reads: %q", got)
	}
	var postIDs string
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT string_agg(DISTINCT m.post_id || '=' || (m.post_id = d.post_id)::text, ',')
		FROM plugin_post_metrics m JOIN plugin_reply_drafts d ON d.id = m.draft_id WHERE m.draft_id = $1`, feed).Scan(&postIDs); err != nil ||
		postIDs != "1790"+fmt.Sprintf("%012d", feed)+"=true" {
		t.Errorf("the reads' post_id: %q %v; want the draft's own, on every read", postIDs, err)
	}
	for why, id := range skip {
		if got := w.offsets(t, id); got != "" {
			t.Errorf("%s: reads %q filed; want none", why, got)
		}
	}
	if filed, _, err := w.s.SweepPostMetrics(owner2()); err != nil || filed != 0 {
		t.Fatalf("a second sweep filed %d %v; want 0", filed, err)
	}
	// A revoked plugin's new post is not scheduled.
	dbtest.OwnerExec(t, w.dsn, `UPDATE plugins SET revoked_at = now() WHERE id = $1`, w.other.ID)
	revoked := w.draft(t, w.other, "social:example", "instagram", "post", "https://social.example/p/DDD/", "1 hour", "sent")
	if _, _, err := w.s.SweepPostMetrics(owner2()); err != nil || w.offsets(t, revoked) != "" {
		t.Fatalf("a revoked plugin's post: %q %v; want no reads", w.offsets(t, revoked), err)
	}
	// The owners the timer visits: owner 2 (a live post_metrics plugin).
	owners, err := w.s.PostMetricOwners(authz.System(context.Background()))
	if err != nil || len(owners) != 1 || owners[0] != 2 {
		t.Fatalf("PostMetricOwners: %v %v; want [2]", owners, err)
	}
}

// TestAReadAlreadyPastDueIsNeverFiled: a post that becomes readable late
// (its plugin turned post_metrics on after the send) gets only the offsets
// still to come — sent 25 hours ago: 72h and 7d; 4 days ago: 7d; 7 days 1
// hour ago: nothing — never a read already past due, which could only be
// late or missing. CONTROL: a post sent 1 hour ago gets all three.
func TestAReadAlreadyPastDueIsNeverFiled(t *testing.T) {
	w := newPMWorld(t)
	fresh := w.draft(t, w.p, "social:example", "instagram", "post", "https://social.example/p/A/", "1 hour", "sent")
	day := w.draft(t, w.p, "social:example", "instagram", "post", "https://social.example/p/B/", "25 hours", "sent")
	four := w.draft(t, w.p, "social:example", "facebook", "post", "https://social.example/p/C/", "4 days", "sent")
	week := w.draft(t, w.p, "social:example", "facebook", "post", "https://social.example/p/D/", "7 days 1 hour", "sent")
	if filed, _, err := w.s.SweepPostMetrics(owner2()); err != nil || filed != 6 {
		t.Fatalf("sweep: filed %d %v; want 6 (3 + 2 + 1 + 0)", filed, err)
	}
	for id, want := range map[int64]string{fresh: "24h=86400,72h=259200,7d=604800", day: "72h=259200,7d=604800", four: "7d=604800", week: ""} {
		if got := w.offsets(t, id); got != want {
			t.Errorf("draft %d: reads %q; want %q", id, got, want)
		}
	}
	var pastDue int
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM plugin_post_metrics WHERE due_at <= now()`).Scan(&pastDue); err != nil || pastDue != 0 {
		t.Fatalf("%d reads filed already past due (%v); want 0", pastDue, err)
	}
}

// TestATeamsPostsAreNotFiledByAMembersSweep: user 2 is an OPERATOR of team
// 9132, whose post_metrics plugin sent a post; user 2's own plugin sent one
// too. Swept as a user-2 principal that CARRIES its team reads (a session's;
// today's sweep and plugin doors carry none, so this is the filter's own
// guard against any caller that does: row-level security alone would let it
// read the team's drafts and plugin), only user 2's own post is filed — the
// team's would be a row owned by the team, refused by its RLS, rolling the
// whole sweep back — and user 2's overdue read is settled missing in the same
// pass. CONTROL: swept as the team, the team's post is filed.
func TestATeamsPostsAreNotFiledByAMembersSweep(t *testing.T) {
	w := newPMWorld(t)
	const team = int64(9132)
	dbtest.OwnerExec(t, w.dsn, `INSERT INTO users (id, role, kind, display_name) OVERRIDING SYSTEM VALUE VALUES (9132, 'member', 'team', 'metrics-team')
		ON CONFLICT (id) DO NOTHING`)
	dbtest.OwnerExec(t, w.dsn, `INSERT INTO team_members (team_id, user_id, role, added_by) VALUES (9132, 2, 'operator', 1) ON CONFLICT DO NOTHING`)
	t.Cleanup(func() {
		dbtest.OwnerExec(t, w.dsn, `DELETE FROM plugin_post_metrics WHERE owner_id = 9132`)
		dbtest.OwnerExec(t, w.dsn, `DELETE FROM plugin_reply_drafts WHERE owner_id = 9132`)
		dbtest.OwnerExec(t, w.dsn, `DELETE FROM plugins WHERE owner_id = 9132`)
		dbtest.OwnerExec(t, w.dsn, `DELETE FROM agents WHERE owner_id = 9132`)
		dbtest.OwnerExec(t, w.dsn, `DELETE FROM team_members WHERE team_id = 9132`)
		dbtest.OwnerExec(t, w.dsn, `DELETE FROM audit_log WHERE user_id = 9132 OR team_id = 9132`)
		dbtest.OwnerExec(t, w.dsn, `DELETE FROM users WHERE id = 9132`)
	})
	teamCtx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: team, Team: true, Role: authz.RoleMember, Via: authz.ViaPlugin})
	_, tp, err := w.s.CreatePlugin(teamCtx, NewPlugin{Name: "metrics-team-social", Label: "Team social", DataScope: "team",
		Capabilities: []Capability{CapMessages, CapPostMetrics}})
	if err != nil {
		t.Fatalf("the team's plugin: %v", err)
	}
	var teamAgent, teamDraft int64
	if err := w.pool.QueryRow(authz.System(context.Background()), `INSERT INTO agents (owner_id, name, namespace) VALUES ($1, 'plg-pm-team', 'devpod-plg-pm-team') RETURNING id`, team).Scan(&teamAgent); err != nil {
		t.Fatalf("the team's agent: %v", err)
	}
	if err := w.pool.QueryRow(authz.System(context.Background()), `INSERT INTO plugin_reply_drafts (owner_id, agent_id, agent_name, body, expires_at, plugin_id,
			officer, venue, target_kind, status, decided_at, approved_at, claimed_at, lease_until, finished_at, external_ref,
			approved_body_sha256, approved_media_sha256, post_id)
		VALUES ($1, $2, 'a', 'hello', now() + interval '7 days', $3, 'social:team', 'instagram', 'post', 'sent', now(), now(), now(), now(),
			now() - interval '1 hour', 'https://social.example/p/TEAM/', encode(sha256('hello'), 'hex'), '{}', '17900000000009132') RETURNING id`,
		team, teamAgent, tp.ID).Scan(&teamDraft); err != nil {
		t.Fatalf("the team's sent post: %v", err)
	}
	own := w.sent(t, "instagram", "https://social.example/p/OWN/", "50 hours") // its 24h read is a day overdue
	ms, err := authz.NewMemberships([]authz.Membership{{Team: team, Role: authz.TeamOperator}})
	if err != nil {
		t.Fatal(err)
	}
	member := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 2, Role: authz.RoleMember, Via: authz.ViaSession, Teams: ms})
	var seen int
	if err := w.pool.QueryRow(member, `SELECT count(*) FROM plugin_reply_drafts WHERE id = $1`, teamDraft).Scan(&seen); err != nil || seen != 1 {
		t.Fatalf("CONTROL: the member's principal reads the team's draft: %d %v; want 1 (else this test proves nothing)", seen, err)
	}
	filed, missing, err := w.s.SweepPostMetrics(member)
	if err != nil || filed != 0 || missing != 1 {
		t.Fatalf("the member's sweep: filed %d missing %d %v; want no error, nothing new filed, user 2's overdue read settled", filed, missing, err)
	}
	if got := w.offsets(t, teamDraft); got != "" {
		t.Fatalf("the team's post filed by a member's sweep: %q", got)
	}
	if got := w.offsets(t, own); got != "24h=86400,72h=259200,7d=604800" {
		t.Fatalf("user 2's own post: %q", got)
	}
	if filed, _, err := w.s.SweepPostMetrics(teamCtx); err != nil || filed != 3 || w.offsets(t, teamDraft) != "24h=86400,72h=259200,7d=604800" {
		t.Fatalf("CONTROL: the team's sweep: filed %d %v, reads %q; want its post's three", filed, err, w.offsets(t, teamDraft))
	}
}

// TestOnlyDueReadsAreClaimedLeasedAndHandedOutAgain: a post sent 25 hours ago
// has its 24h read due and its 72h/7d reads not; the claim hands out only the
// due one, leases it (a second claim gets nothing), honours the limit, and
// hands it out again with attempts 2 once the lease lapses. Another plugin of
// the same owner is never handed this plugin's reads.
func TestOnlyDueReadsAreClaimedLeasedAndHandedOutAgain(t *testing.T) {
	w := newPMWorld(t)
	a := w.sent(t, "instagram", "https://social.example/p/AAA/", "25 hours")
	b := w.sent(t, "facebook", "https://social.example/posts/2/", "26 hours")
	if cs, err := w.s.ClaimPostMetrics(plugin(2), w.other, 20); err != nil || len(cs) != 0 {
		t.Fatalf("the other plugin's claim: %+v %v; want none", cs, err)
	}
	cs, err := w.s.ClaimPostMetrics(plugin(2), w.p, 1)
	if err != nil || len(cs) != 1 || cs[0].DraftID != b || cs[0].Offset != "24h" || cs[0].Attempts != 1 ||
		cs[0].PostRef != "https://social.example/posts/2/" || cs[0].PostID != fmt.Sprintf("1790%012d", b) || cs[0].Venue != "facebook" {
		t.Fatalf("limit-1 claim: %+v %v; want draft %d's 24h read (due first)", cs, err, b)
	}
	cs, err = w.s.ClaimPostMetrics(plugin(2), w.p, 20)
	if err != nil || len(cs) != 1 || cs[0].DraftID != a || cs[0].Offset != "24h" {
		t.Fatalf("second claim: %+v %v; want only draft %d's 24h read (the 72h and 7d are not due, b's is leased)", cs, err, a)
	}
	if cs, err := w.s.ClaimPostMetrics(plugin(2), w.p, 20); err != nil || len(cs) != 0 {
		t.Fatalf("a claim under live leases: %+v %v; want none", cs, err)
	}
	dbtest.OwnerExec(t, w.dsn, `UPDATE plugin_post_metrics SET lease_until = now() - interval '1 second' WHERE draft_id = $1 AND state = 'claimed'`, a)
	cs, err = w.s.ClaimPostMetrics(plugin(2), w.p, 20)
	if err != nil || len(cs) != 1 || cs[0].DraftID != a || cs[0].Attempts != 2 {
		t.Fatalf("after the lease lapsed: %+v %v; want draft %d's read again at attempts 2", cs, err, a)
	}
	if _, err := w.s.ClaimPostMetrics(plugin(2), w.noMetric, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a plugin without post_metrics: %v; want ErrNotFound", err)
	}
}

// TestAnAnswerIsStoredOnceAndOnlyByItsPlugin: a pending read cannot be
// answered (claim first), another plugin's answer is not found, a measured
// answer stores the whole key set with nulls, a repeat is the stored row
// unchanged, and an unavailable answer stores no counters.
func TestAnAnswerIsStoredOnceAndOnlyByItsPlugin(t *testing.T) {
	w := newPMWorld(t)
	w.sent(t, "facebook", "https://social.example/reel/9/", "25 hours")
	w.sent(t, "instagram", "https://social.example/p/ZZZ/", "25 hours")
	if _, _, err := w.s.SweepPostMetrics(owner2()); err != nil {
		t.Fatal(err)
	}
	var pending int64
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT min(id) FROM plugin_post_metrics WHERE offset_label = '24h'`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	reach := answer(t, `{"status":"measured","counters":{"reach":167,"likes":0},"source":"graph_insights"}`)
	if _, _, err := w.s.AnswerPostMetric(plugin(2), w.p, pending, reach); !errors.Is(err, ErrPostMetricNotClaimed) {
		t.Fatalf("answering a pending read: %v; want ErrPostMetricNotClaimed", err)
	}
	cs, err := w.s.ClaimPostMetrics(plugin(2), w.p, 20)
	if err != nil || len(cs) != 2 {
		t.Fatalf("claim: %+v %v", cs, err)
	}
	if _, _, err := w.s.AnswerPostMetric(plugin(2), w.other, cs[0].ReadID, reach); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another plugin answering: %v; want ErrNotFound", err)
	}
	pm, created, err := w.s.AnswerPostMetric(plugin(2), w.p, cs[0].ReadID, reach)
	if err != nil || !created || pm.State != PostMetricAnswered || pm.ObservedAt == nil || *pm.Source != "graph_insights" {
		t.Fatalf("measured answer: %+v %v %v", pm, created, err)
	}
	var stored string
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT counters::text FROM plugin_post_metrics WHERE id = $1`, cs[0].ReadID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if want := `{"likes": 0, "reach": 167, "saves": null, "views": null, "shares": null, "replies": null, "comments": null, "interactions": null}`; stored != want {
		t.Fatalf("stored counters\n%s\nwant\n%s", stored, want)
	}
	again, created, err := w.s.AnswerPostMetric(plugin(2), w.p, cs[0].ReadID, answer(t, `{"status":"unavailable","detail":"changed my mind"}`))
	if err != nil || created || again.State != PostMetricAnswered || *again.Counters["reach"] != 167 {
		t.Fatalf("a repeat answer: %+v %v %v; want the stored answered row, not created", again, created, err)
	}
	un, created, err := w.s.AnswerPostMetric(plugin(2), w.p, cs[1].ReadID, answer(t, `{"status":"unavailable","detail":"no such media"}`))
	if err != nil || !created || un.State != PostMetricUnavailable || un.Counters != nil || un.ObservedAt != nil || un.Detail != "no such media" {
		t.Fatalf("unavailable answer: %+v %v %v; want unavailable with no counters", un, created, err)
	}
}

// TestTheTableRefusesCountersOffAnAnsweredRow is the database's half of the
// negative control: whatever the Go says, an unavailable or missing row with
// counters, an answered row without them, a zero-only-null object and an
// unknown key are each refused by 0248's CHECK. The answered row with a
// valid object is the control.
func TestTheTableRefusesCountersOffAnAnsweredRow(t *testing.T) {
	w := newPMWorld(t)
	w.sent(t, "instagram", "https://social.example/p/AAA/", "25 hours")
	if _, _, err := w.s.SweepPostMetrics(owner2()); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT id FROM plugin_post_metrics WHERE offset_label = '24h'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	set := func(sql string) error {
		return ownerExecErr(t, w.dsn, `UPDATE plugin_post_metrics SET `+sql+` WHERE id = `+strconv.FormatInt(id, 10))
	}
	if err := set(`state = 'answered', settled_at = now(), observed_at = now(), counters = '{"likes": 1, "reach": null}'`); err != nil {
		t.Fatalf("CONTROL: an answered row with counters: %v", err)
	}
	for _, bad := range []string{
		`state = 'unavailable', observed_at = NULL, counters = '{"likes": 0}'`,
		`state = 'missing', observed_at = NULL, counters = '{"reach": 0}'`,
		`counters = NULL`,
		`counters = '{"likes": null}'`,
		`counters = '{"impressions": 4}'`,
		`counters = '{"likes": -1}'`,
		`counters = '{"likes": 1.5}'`,
		`counters = '{"likes": "1"}'`,
	} {
		if err := set(bad); err == nil || !strings.Contains(err.Error(), "plugin_post_metrics_counters") {
			t.Errorf("%s: %v; want refused by plugin_post_metrics_counters", bad, err)
		}
	}
}

// TestAnUnansweredReadIsSettledMissingADayPastDue: a post sent 50 hours ago
// has a 24h read due 26 hours ago (overdue) and a 72h read not yet due. The
// sweep settles the 24h read missing — no counters, muster's detail — and
// leaves the 72h pending; a claimed overdue read under a LIVE lease is left
// until the lease lapses; a claim never hands out an overdue read; and an
// answer to a missing read is refused.
func TestAnUnansweredReadIsSettledMissingADayPastDue(t *testing.T) {
	w := newPMWorld(t)
	old := w.sent(t, "instagram", "https://social.example/p/OLD/", "50 hours")
	leased := w.sent(t, "facebook", "https://social.example/posts/7/", "50 hours")
	if _, missing, err := w.s.SweepPostMetrics(owner2()); err != nil || missing != 2 {
		t.Fatalf("first sweep: %d missing %v; want 2 (both 24h reads are 26h past due)", missing, err)
	}
	// The leased one's 24h read is put back as being read right now: a live
	// lease keeps it from being settled, overdue as it is.
	dbtest.OwnerExec(t, w.dsn, `UPDATE plugin_post_metrics SET state = 'claimed', attempts = 1, settled_at = NULL, detail = '',
		lease_until = now() + interval '10 minutes' WHERE draft_id = $1 AND offset_label = '24h'`, leased)
	if _, missing, err := w.s.SweepPostMetrics(owner2()); err != nil || missing != 0 {
		t.Fatalf("sweep under a live lease: %d missing %v; want 0", missing, err)
	}
	state := func(draft int64, label string) (st string, hasCounters bool, detail string) {
		t.Helper()
		if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT state, counters IS NOT NULL, detail FROM plugin_post_metrics
			WHERE draft_id = $1 AND offset_label = $2`, draft, label).Scan(&st, &hasCounters, &detail); err != nil {
			t.Fatal(err)
		}
		return
	}
	if st, c, d := state(old, "24h"); st != PostMetricMissing || c || d != PostMetricMissingDetail {
		t.Fatalf("the overdue 24h read: %s counters %v %q; want missing with no counters", st, c, d)
	}
	if st, _, _ := state(old, "72h"); st != PostMetricPending {
		t.Fatalf("the 72h read (due in 22h): %s; want pending", st)
	}
	if st, _, _ := state(leased, "24h"); st != PostMetricClaimed {
		t.Fatalf("the overdue read under a live lease: %s; want still claimed", st)
	}
	// The lease lapses: the next claim settles it rather than handing it out.
	dbtest.OwnerExec(t, w.dsn, `UPDATE plugin_post_metrics SET lease_until = now() - interval '1 second' WHERE draft_id = $1 AND offset_label = '24h'`, leased)
	if cs, err := w.s.ClaimPostMetrics(plugin(2), w.p, 20); err != nil || len(cs) != 0 {
		t.Fatalf("claim after the lease lapsed: %+v %v; want nothing handed out", cs, err)
	}
	if st, _, _ := state(leased, "24h"); st != PostMetricMissing {
		t.Fatalf("the lapsed overdue read: %s; want missing", st)
	}
	var id int64
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT id FROM plugin_post_metrics WHERE draft_id = $1 AND offset_label = '24h'`, old).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.s.AnswerPostMetric(plugin(2), w.p, id, answer(t, `{"status":"measured","counters":{"likes":1}}`)); !errors.Is(err, ErrPostMetricGivenUp) {
		t.Fatalf("answering a missing read: %v; want ErrPostMetricGivenUp", err)
	}
}

// TestTheOfficerReadsOnlyItsOwnDraftsReads: ListPostMetrics returns officer
// social:example's reads (a pending read with null counters, never zeros),
// filters by venue and draft, joins the content entry its draft consumed,
// and never another officer's.
func TestTheOfficerReadsOnlyItsOwnDraftsReads(t *testing.T) {
	w := newPMWorld(t)
	mine := w.sent(t, "instagram", "https://social.example/p/MINE/", "25 hours")
	fb := w.sent(t, "facebook", "https://social.example/posts/3/", "2 hours")
	theirs := w.draft(t, w.p, "social:another", "instagram", "post", "https://social.example/p/THEIRS/", "25 hours", "sent")
	if _, _, err := w.s.SweepPostMetrics(owner2()); err != nil {
		t.Fatal(err)
	}
	// mine came from a content-set entry.
	var entry int64
	if err := w.pool.QueryRow(authz.System(context.Background()), `WITH cs AS (
			INSERT INTO plugin_content_sets (owner_id, plugin_id, officer, title, set_sha256, expires_at, status, decided_at)
			VALUES (2, $1, 'social:example', 'Week', repeat('e', 64), now() + interval '1 day', 'approved', now()) RETURNING id)
		INSERT INTO plugin_content_entries (owner_id, set_id, key, venue, target_kind, body, body_sha256, post_on, tz, consumed_draft_id, consumed_at, external_ref)
		SELECT 2, cs.id, 'd-1', 'instagram', 'post', 'hello', encode(sha256('hello'), 'hex'), current_date, 'UTC', $2, now(), 'https://social.example/p/MINE/'
		  FROM cs RETURNING id`, w.p.ID, mine).Scan(&entry); err != nil {
		t.Fatalf("content entry: %v", err)
	}
	all, err := w.s.ListPostMetrics(owner2(), 2, PostMetricsQuery{Officer: "social:example"})
	if err != nil || len(all) != 6 {
		t.Fatalf("the officer's reads: %d %v; want 6 (two posts x three offsets)", len(all), err)
	}
	if all[0].DraftID != fb || all[0].Offset != "24h" || all[3].DraftID != mine || all[3].Offset != "24h" {
		t.Fatalf("order: %d/%s, %d/%s; want the newest post first, each in due order", all[0].DraftID, all[0].Offset, all[3].DraftID, all[3].Offset)
	}
	for _, pm := range all {
		if pm.DraftID == theirs {
			t.Fatalf("another officer's read listed: %+v", pm)
		}
		if pm.State != PostMetricPending || pm.Counters != nil {
			t.Fatalf("an unread read: %+v; want pending with null counters", pm)
		}
		if (pm.DraftID == mine) != (pm.ContentEntryID != nil && *pm.ContentEntryID == entry) {
			t.Fatalf("content entry join: draft %d entry %v; want %d only on draft %d", pm.DraftID, pm.ContentEntryID, entry, mine)
		}
	}
	if fbOnly, err := w.s.ListPostMetrics(owner2(), 2, PostMetricsQuery{Officer: "social:example", Venue: "facebook"}); err != nil || len(fbOnly) != 3 || fbOnly[0].DraftID != fb {
		t.Fatalf("venue facebook: %d %v; want 3 of draft %d", len(fbOnly), err, fb)
	}
	if one, err := w.s.ListPostMetrics(owner2(), 2, PostMetricsQuery{Officer: "social:example", DraftID: mine}); err != nil || len(one) != 3 {
		t.Fatalf("draft %d: %d %v; want 3", mine, len(one), err)
	}
}

// acceptanceSQL is the operator's acceptance query exactly as docs/plugins.md
// prints it, its plugin name replaced: THE DOCUMENTED QUERY IS THE TESTED ONE.
func acceptanceSQL(t *testing.T, pluginName string) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/plugins.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```sql\n(-- post-metrics acceptance.*?)```").FindSubmatch(b)
	if m == nil {
		t.Fatal("docs/plugins.md has no ```sql block starting -- post-metrics acceptance")
	}
	q := string(m[1])
	if strings.Count(q, "'your-plugin'") != 1 {
		t.Fatalf("the documented query names 'your-plugin' %d times; want once", strings.Count(q, "'your-plugin'"))
	}
	return strings.Replace(q, "'your-plugin'", "'"+pluginName+"'", 1)
}

// TestTheDocumentedAcceptanceQuery: ten sent feed posts whose 7d read fell
// due in the window. Nine answered within 12 h of due and one missing is 90%
// coverage — pass, with the non-zero reach as the positive control. Then:
// one more answered 13 h late drops it to 80% (fail); and with every counter
// zero or null the positive control fails it though coverage is back to
// 90%. Another plugin's post is outside the denominator.
func TestTheDocumentedAcceptanceQuery(t *testing.T) {
	w := newPMWorld(t)
	var drafts []int64
	for i := range 10 {
		drafts = append(drafts, w.sent(t, []string{"instagram", "facebook"}[i%2], "https://social.example/p/"+strconv.Itoa(i)+"/",
			strconv.Itoa(7*24+2+i)+" hours"))
	}
	w.draft(t, w.other, "social:example", "instagram", "post", "https://social.example/p/other/", "7 days 3 hours", "sent")
	if _, _, err := w.s.SweepPostMetrics(owner2()); err != nil {
		t.Fatal(err)
	}
	answerAt := func(draft int64, late string, counters string) {
		dbtest.OwnerExec(t, w.dsn, `UPDATE plugin_post_metrics SET state = 'answered', settled_at = now(),
			observed_at = due_at + interval '`+late+`', counters = $2 WHERE draft_id = $1 AND offset_label = '7d'`, draft, counters)
	}
	for i, d := range drafts[:9] {
		answerAt(d, strconv.Itoa(i-4)+" hours", `{"likes": 0, "reach": `+strconv.Itoa(i*10)+`}`)
	}
	dbtest.OwnerExec(t, w.dsn, `UPDATE plugin_post_metrics SET state = 'missing', settled_at = now() WHERE draft_id = $1 AND offset_label = '7d'`, drafts[9])
	type verdict struct {
		sent, onTime, answered, unavailable, missing, never, nonzero int64
		pct                                                          *float64
		pass                                                         bool
	}
	run := func() verdict {
		t.Helper()
		var v verdict
		if err := w.pool.QueryRow(authz.System(context.Background()), acceptanceSQL(t, w.p.Name)).Scan(&v.sent, &v.onTime, &v.answered,
			&v.unavailable, &v.missing, &v.never, &v.nonzero, &v.pct, &v.pass); err != nil {
			t.Fatalf("the documented query: %v", err)
		}
		return v
	}
	v := run()
	if v.sent != 10 || v.onTime != 9 || v.answered != 9 || v.missing != 1 || v.never != 0 || v.nonzero != 8 || v.pct == nil || *v.pct != 90 || !v.pass {
		t.Fatalf("nine on time of ten: %+v (pct %v); want sent 10, on time 9, missing 1, nonzero 8, 90%%, pass", v, v.pct)
	}
	answerAt(drafts[8], "13 hours", `{"likes": 0, "reach": 80}`)
	if v := run(); v.onTime != 8 || v.answered != 9 || v.pass {
		t.Fatalf("one answered 13 h late: %+v; want on time 8, answered 9, fail", v)
	}
	answerAt(drafts[8], "12 hours", `{"likes": 0, "reach": 80}`)
	dbtest.OwnerExec(t, w.dsn, `UPDATE plugin_post_metrics SET counters = '{"likes": 0, "reach": 0, "views": 5}' WHERE state = 'answered'`)
	if v := run(); v.onTime != 9 || v.nonzero != 0 || v.pass {
		t.Fatalf("90%% on time but every likes/reach zero: %+v; want nonzero 0, fail (the positive control)", v)
	}
}

// TestTheOwnerReadsEveryOfficersReads: with AllOfficers (the owner's route)
// ListPostMetrics returns every officer's reads of the owner's, narrowed by
// Officer when it is set too; WITHOUT it an empty Officer is still refused,
// so an officer's read can never widen to its owner's other officers.
func TestTheOwnerReadsEveryOfficersReads(t *testing.T) {
	w := newPMWorld(t)
	mine := w.sent(t, "instagram", "https://social.example/p/MINE/", "25 hours")
	theirs := w.draft(t, w.p, "social:another", "instagram", "post", "https://social.example/p/THEIRS/", "2 hours", "sent")
	if _, _, err := w.s.SweepPostMetrics(owner2()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.ListPostMetrics(owner2(), 2, PostMetricsQuery{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no officer, not AllOfficers: %v; want ErrInvalid", err)
	}
	count := func(q PostMetricsQuery) map[int64]int {
		t.Helper()
		rows, err := w.s.ListPostMetrics(owner2(), 2, q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		out := map[int64]int{}
		for _, pm := range rows {
			out[pm.DraftID]++
			if pm.Officer == nil {
				t.Fatalf("a row without its officer: %+v", pm)
			}
		}
		return out
	}
	if got := count(PostMetricsQuery{AllOfficers: true}); len(got) != 2 || got[mine] != 3 || got[theirs] != 3 {
		t.Fatalf("every officer's: %v; want three reads each of drafts %d and %d", got, mine, theirs)
	}
	if got := count(PostMetricsQuery{AllOfficers: true, Officer: "social:another"}); len(got) != 1 || got[theirs] != 3 {
		t.Fatalf("narrowed to social:another: %v; want draft %d's three", got, theirs)
	}
	if got := count(PostMetricsQuery{Officer: "social:example"}); len(got) != 1 || got[mine] != 3 {
		t.Fatalf("CONTROL: the officer's own read: %v; want draft %d's three", got, mine)
	}
	// Until is an exclusive bound on sent_at: 10 hours ago keeps only mine
	// (sent 25 hours ago); mine's own sent_at keeps neither.
	if got := count(PostMetricsQuery{AllOfficers: true, Until: time.Now().Add(-10 * time.Hour)}); len(got) != 1 || got[mine] != 3 {
		t.Fatalf("until 10 hours ago: %v; want draft %d's three", got, mine)
	}
	var mineSent time.Time
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT sent_at FROM plugin_post_metrics WHERE draft_id = $1 LIMIT 1`, mine).Scan(&mineSent); err != nil {
		t.Fatal(err)
	}
	if got := count(PostMetricsQuery{AllOfficers: true, Until: mineSent}); len(got) != 0 {
		t.Fatalf("until = mine's sent_at: %v; want none (exclusive)", got)
	}
	// Limit: one past the cap is honoured; more is the cap.
	for limit, want := range map[int]int{1: 1, MaxPostMetricsList + 1: 6, MaxPostMetricsList + 2: 6} {
		rows, err := w.s.ListPostMetrics(owner2(), 2, PostMetricsQuery{AllOfficers: true, Limit: limit})
		if err != nil || len(rows) != want {
			t.Fatalf("limit %d: %d rows %v; want %d", limit, len(rows), err, want)
		}
	}
}
