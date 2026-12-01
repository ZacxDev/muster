package db_test

import (
	"strings"
	"testing"
)

// TestMigration0203RouteClosedKeeps0202sRefusalText: at 0202 session_wakes
// refuses a route_closed step-up wake (the control) and takes a
// confirmed_failed wake with the tool's one-line refusal (0202's clause). At
// 0203 a route_closed wake that names its route inserts; one without a route,
// one with text, a route on any other step-up decision, and route_closed on a
// draft wake are refused — and 🔴 0202's refusal-text clause still holds
// whole (text on confirmed_failed only, one line, at most 300 characters).
// Re-applying 0177's body (what --rls-on does) and 0203 again narrows nothing,
// and the header's ROLLBACK block runs as written, restoring 0202's subject
// CHECK (not 0191's: the refusal text still inserts after it), after which
// the file applies again.
func TestMigration0203RouteClosedKeeps0202sRefusalText(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0203_route_closed", 202)
	exec := func(q string) error {
		_, err := pool.Exec(ctx, q)
		return err
	}
	const sid = "5e55a1d0-0000-4000-8000-00000000b203"
	const route = "rt_0123456789abcdef01234567"
	const reason = "body: the text carries a host name; an agent may not send that to a third party"
	wake := func(ask, decision, routeID, text string) string {
		return `INSERT INTO session_wakes (owner_id, kind, ask_id, decision, component, route_id, operator_text, mirror_host, mirror_session)
			VALUES (1, 'stepup_decided', ` + ask + `, '` + decision + `', 'route_reply', '` + routeID + `', '` + text + `', 'tower', '` + sid + `')`
	}
	if err := exec(wake("9001", "route_closed", route, "")); err == nil {
		t.Fatal("control: 0202 accepted a route_closed wake")
	}
	if err := exec(wake("9002", "confirmed_failed", "", reason)); err != nil {
		t.Fatalf("control: 0202 refused a confirmed_failed wake with the tool's refusal: %v", err)
	}

	applyThroughFrom(ctx, t, pool, 203)

	if err := exec(wake("9003", "route_closed", route, "")); err != nil {
		t.Fatalf("0203 refused a route_closed wake naming its route: %v", err)
	}
	// 0202's clause, kept by 0203's restated CHECK.
	if err := exec(wake("9004", "confirmed_failed", "", reason)); err != nil {
		t.Fatalf("0203 dropped 0202's clause: a confirmed_failed wake with the tool's refusal was refused: %v", err)
	}
	if err := exec(wake("9005", "confirmed_failed", "", strings.Repeat("é", 300))); err != nil {
		t.Fatalf("0203 refused a 300-character refusal: %v", err)
	}
	for name, q := range map[string]string{
		"a route_closed wake with no route":  wake("9010", "route_closed", "", ""),
		"a route_closed wake with text":      wake("9011", "route_closed", route, reason),
		"a route on a confirmed_failed wake": wake("9012", "confirmed_failed", route, ""),
		"a route on a refused wake":          wake("9013", "refused", route, ""),
		"text on a confirmed wake":           wake("9014", "confirmed", "", "ok"),
		"text on a refused wake":             wake("9015", "refused", "", reason),
		"a refusal over 300 characters":      wake("9016", "confirmed_failed", "", strings.Repeat("x", 301)),
		"a refusal with a line feed":         wake("9017", "confirmed_failed", "", "one' || chr(10) || 'two"),
		"a refusal with a carriage return":   wake("9018", "confirmed_failed", "", "one' || chr(13) || 'two"),
		"route_closed on a draft wake": `INSERT INTO session_wakes (owner_id, kind, draft_id, decision, route_id, mirror_host, mirror_session)
			VALUES (1, 'draft_decided', 701, 'route_closed', '` + route + `', 'tower', '` + sid + `')`,
	} {
		if err := exec(q); err == nil {
			t.Errorf("0203 accepted %s", name)
		}
	}
	for name, q := range map[string]string{
		"a confirmed wake": wake("9020", "confirmed", "", ""),
		"a plugin's refusal": `INSERT INTO session_wakes (owner_id, kind, draft_id, officer_item_id, decision, operator_text, mirror_host, mirror_session)
			VALUES (1, 'officer_draft_decided', 611, 223, 'plugin_refused', 'posts_per_day', 'tower', '` + sid + `')`,
		"an approved draft": `INSERT INTO session_wakes (owner_id, kind, draft_id, decision, route_id, mirror_host, mirror_session)
			VALUES (1, 'draft_decided', 702, 'approved', '` + route + `', 'tower', '` + sid + `')`,
	} {
		if err := exec(q); err != nil {
			t.Errorf("control: %s no longer inserts at 0203: %v", name, err)
		}
	}

	mustExec(ctx, t, pool, readMigration(t, "0203_session_wakes_route_closed.sql"))
	mustExec(ctx, t, pool, readMigration(t, "0177_session_wakes.sql"))
	if err := exec(wake("9030", "route_closed", route, "")); err != nil {
		t.Fatalf("after 0177's body and 0203's ran again a route_closed wake was refused: %v", err)
	}
	if err := exec(wake("9031", "confirmed_failed", "", reason)); err != nil {
		t.Fatalf("after 0177's body and 0203's ran again a confirmed_failed wake with text was refused: %v", err)
	}

	// The header's ROLLBACK block, as written: its statements, then 0183's
	// decision CHECK and 0202's file (its subject CHECK) as it says.
	stmts := asksRollbackSQL(t, "0203_session_wakes_route_closed.sql")
	if len(stmts) != 3 {
		t.Fatalf("instrument check: the ROLLBACK block has %d statements, want 3: %q", len(stmts), stmts)
	}
	for _, q := range stmts {
		mustExec(ctx, t, pool, q)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM session_wakes WHERE decision = 'route_closed'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("the ROLLBACK block left %d route_closed wakes (%v)", left, err)
	}
	m183 := readMigration(t, "0183_session_wakes_plugin_refused.sql")
	drop := "ALTER TABLE public.session_wakes DROP CONSTRAINT IF EXISTS session_wakes_decision_check;"
	at := strings.LastIndex(m183, drop)
	if at < 0 {
		t.Fatal("0183 has no session_wakes_decision_check statements to restore")
	}
	end := strings.Index(m183[at+len(drop):], ";")
	if end < 0 {
		t.Fatal("0183's session_wakes_decision_check statement does not end")
	}
	mustExec(ctx, t, pool, m183[at:at+len(drop)+end+1])
	mustExec(ctx, t, pool, readMigration(t, "0202_session_wakes_stepup_refusal.sql"))
	if err := exec(wake("9040", "route_closed", route, "")); err == nil {
		t.Fatal("the ROLLBACK block left a route_closed wake insertable")
	}
	if err := exec(wake("9041", "confirmed_failed", "", reason)); err != nil {
		t.Fatalf("the ROLLBACK block restored a CHECK without 0202's refusal-text clause: %v", err)
	}
	applyThroughFrom(ctx, t, pool, 203)
	if err := exec(wake("9042", "route_closed", route, "")); err != nil {
		t.Fatalf("0203 did not re-apply after its ROLLBACK block: %v", err)
	}
}
