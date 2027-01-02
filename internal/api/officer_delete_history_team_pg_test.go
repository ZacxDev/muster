package api

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// A TEAM officer's delete with history, and the declared delete's narrower
// table set (officer_delete_history.go, builtin.officerOwnRows).

// dhOwnTables is every table a delete with history empties for its officer
// (builtin.officerOwnRows), pinned as literals: the contract, not read from
// the list it tests.
var dhOwnTables = []string{"officer_items", "officer_schedules", "officer_contacts", "officer_judgement_sessions",
	"officer_cap_raises", "officer_auto_restarts", "officer_connector_blocks", "officer_task_handoffs", "officer_defs"}

// dhSeedOwn puts one row of owner's officer into every dhOwnTables table but
// officer_defs (and officer_cap_raises when withCap is false: dhRig already
// gave owner 1's officers one), each keyed by tag so no two owners' rows
// share a value.
func dhSeedOwn(t *testing.T, r *declRig, owner int64, officer, tag string, withCap bool) {
	t.Helper()
	dsn := dbtest.DSN(t)
	exec := func(q string, args ...any) { dbtest.OwnerExec(t, dsn, q, args...) }
	exec(`INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, outcome, summary) VALUES ($1, $2, 'scan', $3, 'done', 'done', 'finished')`, owner, officer, "item-"+tag)
	exec(`INSERT INTO officer_schedules (owner_id, officer, name, cron, kind, subject_key, enabled) VALUES ($1, $2, $3, '0 3 * * *', 'scan', $4, false)`, owner, officer, "nightly-"+tag, "sched-"+tag)
	exec(`INSERT INTO officer_contacts (owner_id, officer, venue, handle) VALUES ($1, $2, 'forum', $3)`, owner, officer, "person-"+tag)
	exec(`INSERT INTO officer_judgement_sessions (owner_id, officer, day, items) VALUES ($1, $2, current_date, ARRAY[$3])`, owner, officer, "j-"+tag)
	if withCap {
		exec(`INSERT INTO officer_cap_raises (owner_id, officer, day, daily_usd, raised_at) VALUES ($1, $2, current_date, 6.25, now())`, owner, officer)
	}
	exec(`INSERT INTO officer_auto_restarts (owner_id, officer, day, instance, restarts) VALUES ($1, $2, current_date, $3, 2)`, owner, officer, "inst-"+tag)
	exec(`INSERT INTO officer_connector_blocks (owner_id, officer, grant_id, item) VALUES ($1, $2, 41, $3)`, owner, officer, "blk-"+tag)
	var note int64
	if err := r.f.pool.QueryRow(authz.System(context.Background()), `INSERT INTO notes (owner_id, title, body, created_by)
		VALUES ($1::bigint, $2, 'b', $3::bigint) RETURNING id`, owner, "task-"+tag, owner).Scan(&note); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO officer_task_handoffs (owner_id, officer, task_id, instance, why) VALUES ($1, $2, $3, $4, 'needs a shell')`, owner, officer, note, "inst-"+tag)
}

// dhCleanTeams removes what dhSeedOwn wrote outside declRig's own wipe.
func dhCleanTeams(t *testing.T) {
	dsn := dbtest.DSN(t)
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM officer_judgement_sessions WHERE officer IN ('scout:retired', 'scout:main')`,
			`DELETE FROM officer_auto_restarts WHERE officer = 'scout:retired'`,
			`DELETE FROM officer_connector_blocks WHERE officer = 'scout:retired'`,
			`DELETE FROM officer_task_handoffs WHERE officer = 'scout:retired'`,
			`DELETE FROM officer_cap_raises WHERE officer IN ('scout:retired', 'scout:main')`,
			`DELETE FROM notes WHERE title LIKE 'task-dh%'`,
			// before seedReach's cleanup removes the teams these rows name
			`TRUNCATE officer_contact_events, officer_contacts, officer_schedules, officer_items, officer_defs, officer_types RESTART IDENTITY`,
		} {
			dbtest.OwnerExec(t, dsn, q)
		}
	})
}

// dhCounts is owner's officer's row count in every dhOwnTables table.
func dhCounts(t *testing.T, r *declRig, owner int64, officer string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, tb := range dhOwnTables {
		out[tb] = dhCount(t, r, tb, owner, officer)
	}
	return out
}

// TestATeamManagerDeletesATeamOfficerWithAllItsRows: owner 1, a MANAGER of
// declTeam, deletes the team's retired dhOld from its page. Every table a
// delete with history empties is 0 for it — the team's cap raise, session
// counts, restart counts and hand-offs included, which row-level security
// hides from a manager's own principal — while reachTeam2's officer of the
// same id (another team owner 1 manages) and owner 1's personal one keep
// every row. RED before the fix: the four owner-only/no-team-write tables
// kept their row and the delete still answered success.
func TestATeamManagerDeletesATeamOfficerWithAllItsRows(t *testing.T) {
	r := dhRig(t, declRigOpts{})
	seedReach(t)
	dhCleanTeams(t)
	sys := authz.System(context.Background())
	for _, team := range []int64{declTeam, reachTeam2} {
		if err := r.store.PutType(sys, team, builtin.Type{Key: "scout", Charter: "Watch the old queue; never post."}); err != nil {
			t.Fatal(err)
		}
		if err := r.store.PutDef(sys, team, builtin.Def{Officer: dhOld, Enabled: false}); err != nil {
			t.Fatal(err)
		}
	}
	dhSeedOwn(t, r, declTeam, dhOld, "dh-team-one", true)
	dhSeedOwn(t, r, reachTeam2, dhOld, "dh-team-two", true)
	dhSeedOwn(t, r, 1, dhOld, "dh-person", false)
	keepTwo, keepMine := dhCounts(t, r, reachTeam2, dhOld), dhCounts(t, r, 1, dhOld)
	for tb, n := range dhCounts(t, r, declTeam, dhOld) {
		if n != 1 || keepTwo[tb] != 1 || keepMine[tb] < 1 {
			t.Fatalf("control: %s seeded %d / %d / %d, want a row for each officer", tb, n, keepTwo[tb], keepMine[tb])
		}
	}
	form := dhForm(dhOld)
	form.Set("owner", strconv.FormatInt(declTeam, 10))
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+dhOld+"/delete", form); rec.Code != http.StatusSeeOther {
		t.Fatalf("the manager's delete: %d\n%.1500s", rec.Code, rec.Body.String())
	}
	for tb, n := range dhCounts(t, r, declTeam, dhOld) {
		if n != 0 {
			t.Errorf("%s still has %d row(s) of the deleted team officer", tb, n)
		}
	}
	for name, c := range map[string]struct {
		owner int64
		want  map[string]int
	}{"the other team's": {reachTeam2, keepTwo}, "owner 1's own": {1, keepMine}} {
		if got := dhCounts(t, r, c.owner, dhOld); !mapsEqual(got, c.want) {
			t.Errorf("%s officer of the same id lost rows: %v, want %v", name, got, c.want)
		}
	}
	var audits int
	if err := r.f.pool.QueryRow(sys, `SELECT count(*) FROM audit_log WHERE team_id = $1 AND action = 'officer.delete.history'
		AND object = 'officer_def:scout:retired'`, declTeam).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 1 {
		t.Errorf("the team's audit log has %d officer.delete.history row(s), want 1", audits)
	}
}

func mapsEqual(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// TestADeclaredDeleteAndRecreateKeepsTheDaysCounts: the EXISTING declared
// delete (DELETE /api/officers/declared/{officer}) and a re-create of the
// same id keep today's judgement-session row and cap raise — a delete and
// re-create must not reset the persisted daily caps (0082, 0127) — while it
// still removes its items. Only the delete with history clears them.
func TestADeclaredDeleteAndRecreateKeepsTheDaysCounts(t *testing.T) {
	r := newPageRig(t, declRigOpts{pods: true})
	dhCleanTeams(t)
	body := `{"policy":{"starter_prompts":` + tStartersJSON + `},"id":"` + declID + `","charter":"c","runtime":"pod","mode":"shadow"}`
	if rec := r.hook(t, http.MethodPost, "/api/officers/declared", body); rec.Code != http.StatusCreated {
		t.Fatalf("declare: %d %s", rec.Code, rec.Body.String())
	}
	dsn := dbtest.DSN(t)
	dbtest.OwnerExec(t, dsn, `INSERT INTO officer_judgement_sessions (owner_id, officer, day, items) VALUES (1, $1, current_date, ARRAY['i-1', 'i-2', 'i-3'])`, declID)
	dbtest.OwnerExec(t, dsn, `INSERT INTO officer_cap_raises (owner_id, officer, day, daily_usd, raised_at) VALUES (1, $1, current_date, 8.5, now())`, declID)
	r.enqueue(t, 1, declID, "declared-item")
	if rec := r.hook(t, http.MethodDelete, "/api/officers/declared/"+declID, ""); rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	if rec := r.hook(t, http.MethodPost, "/api/officers/declared", body); rec.Code != http.StatusCreated {
		t.Fatalf("re-create: %d %s", rec.Code, rec.Body.String())
	}
	if n := dhCount(t, r, "officer_items", 1, declID); n != 0 {
		t.Errorf("the declared delete left %d item(s)", n)
	}
	for _, tb := range []string{"officer_judgement_sessions", "officer_cap_raises"} {
		if n := dhCount(t, r, tb, 1, declID); n != 1 {
			t.Errorf("after a declared delete and re-create %s has %d row(s), want today's 1 kept", tb, n)
		}
	}
	var sessions int
	if err := r.f.pool.QueryRow(authz.System(context.Background()), `SELECT cardinality(items) FROM officer_judgement_sessions WHERE owner_id = 1 AND officer = $1 AND day = current_date`, declID).Scan(&sessions); err != nil || sessions != 3 {
		t.Errorf("today's session count after a re-create: %d (%v), want 3", sessions, err)
	}
}
