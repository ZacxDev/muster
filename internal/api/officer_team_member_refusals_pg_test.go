package api

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/users"
)

// A TEAM MEMBER WHO DOES NOT MANAGE THE TEAM — a viewer, then an operator —
// is refused each of the officer page's manager-only doors, through the real
// mux and a real team membership: the daily limit's POST (nothing stored),
// the Chat tab's log GET, and a team content entry's detail GET (nothing of
// its text). Each has its control: the team's manager passes the same door.
// INVARIANT GUARDS: these doors refused a non-manager before this test; it
// pins that they still do (each was mutation-checked by removing its guard).

// TestANonManagerIsRefusedTheDailyLimitAndTheChatLog: team 987302's officer
// (capRig: user 1 its manager, declOther its viewer).
func TestANonManagerIsRefusedTheDailyLimitAndTheChatLog(t *testing.T) {
	c := newCapRig(t)
	dsn := dbtest.DSN(t)
	limit := func() string {
		t.Helper()
		var v *float64
		if err := c.f.pool.QueryRow(authz.System(context.Background()), `SELECT daily_limit_usd FROM officer_defs WHERE owner_id = $1 AND officer = $2`, declTeam, capTeamOfficer).Scan(&v); err != nil {
			t.Fatal(err)
		}
		if v == nil {
			return "NULL"
		}
		return strconv.FormatFloat(*v, 'f', -1, 64)
	}
	post := "/officers/" + capTeamOfficer + "/daily-limit"
	logPath := "/officers/" + capTeamOfficer + "/chat-log?owner=" + strconv.FormatInt(declTeam, 10)
	form := url.Values{"owner": {strconv.FormatInt(declTeam, 10)}, "daily_usd": {"3.70"}}
	for _, role := range []string{"viewer", "operator"} {
		dbtest.OwnerExec(t, dsn, `UPDATE team_members SET role = $1 WHERE team_id = $2 AND user_id = $3`, role, declTeam, declOther)
		rec := c.page(t, declOther, http.MethodPost, post, form)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Only its owner, or a manager of its team, changes its daily limit.") {
			t.Errorf("a team %s's daily-limit POST: %d, want 403 saying who may\n%.800s", role, rec.Code, rec.Body.String())
		}
		if got := limit(); got != "NULL" {
			t.Fatalf("a team %s's refused POST stored %s", role, got)
		}
		if rec := c.page(t, declOther, http.MethodGet, logPath, nil); rec.Code != http.StatusNotFound {
			t.Errorf("a team %s's chat-log GET: %d, want the officer-not-found 404", role, rec.Code)
		}
	}
	// Controls: the team's manager passes both doors.
	if rec := c.page(t, 1, http.MethodGet, logPath, nil); rec.Code != http.StatusOK {
		t.Errorf("control: the manager's chat-log GET: %d", rec.Code)
	}
	if rec := c.page(t, 1, http.MethodPost, post, form); rec.Code != http.StatusSeeOther {
		t.Fatalf("control: the manager's daily-limit POST: %d\n%.800s", rec.Code, rec.Body.String())
	}
	if got := limit(); got != "3.7" {
		t.Fatalf("control: the manager's POST stored %s, want 3.7", got)
	}
}

// TestANonManagerIsRefusedATeamsContentEntryDetail: a team (user 1 its
// manager) owns an approved set with one entry; a person who is the team's
// viewer, then its operator, reads the entry's detail as the same 404 as no
// entry, and nothing of its text. Control: the manager reads it.
func TestANonManagerIsRefusedATeamsContentEntryDetail(t *testing.T) {
	w := newContentSetsWorld(t)
	sys := authz.System(context.Background())
	dsn := dbtest.DSN(t)
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	team, err := users.NewPG(w.f.pool).CreateTeam(sys, users.Actor{UserID: 1, Via: authz.ViaSession}, "detail-team-"+suffix, 1)
	if err != nil {
		t.Fatal(err)
	}
	var member, plugin, set, ent int64
	if err := w.f.pool.QueryRow(sys, `INSERT INTO users (role, display_name, email) VALUES ('member', 'Detail Member', $1) RETURNING id`,
		"detail.member."+suffix+"@mail.example.test").Scan(&member); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dbtest.OwnerExec(t, dsn, `DELETE FROM plugins WHERE owner_id = $1`, team.ID)
		dbtest.OwnerExec(t, dsn, `DELETE FROM team_members WHERE team_id = $1`, team.ID)
		dbtest.OwnerExec(t, dsn, `DELETE FROM users WHERE id = $1`, member)
	})
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope, capabilities)
		VALUES ($1, 'team-detail', 'Relay', $2, 'example', '{messages,draft_checks}') RETURNING id`, team.ID, "h-team-detail-"+suffix).Scan(&plugin); err != nil {
		t.Fatal(err)
	}
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugin_content_sets (owner_id, plugin_id, officer, title, set_sha256, expires_at, status, decided_at)
		VALUES ($1, $2, 'marketing:team', 'Team posts', repeat('b', 64), now() + interval '30 days', 'approved', now()) RETURNING id`, team.ID, plugin).Scan(&set); err != nil {
		t.Fatal(err)
	}
	const words = "The team keeps these unpublished words."
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugin_content_entries (owner_id, set_id, key, venue, target_kind, body, body_sha256, post_on, tz)
		VALUES ($1, $2, 'd-001', 'example.forum', 'post', $3, encode(sha256(convert_to($3, 'UTF8')), 'hex'), current_date, 'UTC') RETURNING id`,
		team.ID, set, words).Scan(&ent); err != nil {
		t.Fatal(err)
	}
	const asUser = "X-Detail-Test-User"
	w.srv.sessionUserOverride = func(r *http.Request) int64 {
		if v, err := strconv.ParseInt(r.Header.Get(asUser), 10, 64); err == nil && v > 0 {
			return v
		}
		return authz.OperatorUserID
	}
	get := func(uid int64) (int, string) {
		rec := w.do("GET", contentEntriesPath+"/"+strconv.FormatInt(ent, 10), "", func(r *http.Request) {
			r.Header.Set("Cookie", sessionCookieFor(w.srv))
			r.Header.Set(asUser, strconv.FormatInt(uid, 10))
		})
		b, _ := io.ReadAll(rec.Result().Body)
		return rec.Code, string(b)
	}
	for _, role := range []string{"viewer", "operator"} {
		dbtest.OwnerExec(t, dsn, `INSERT INTO team_members (team_id, user_id, role, added_by) VALUES ($1, $2, $3, 1)
			ON CONFLICT (team_id, user_id) DO UPDATE SET role = EXCLUDED.role`, team.ID, member, role)
		if code, body := get(member); code != http.StatusNotFound || strings.Contains(body, words) {
			t.Errorf("a team %s's entry detail GET: %d, its text drawn %v; want 404 and nothing of it", role, code, strings.Contains(body, words))
		}
	}
	if code, body := get(1); code != http.StatusOK || !strings.Contains(body, words) {
		t.Fatalf("control: the team's manager reads the detail: %d\n%.1500s", code, body)
	}
}
