package db_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/db"
)

// TestMigration0282RouteClosedKeepsWhatItRestates: before 0282 session_wakes
// refuses a route_closed step-up wake (the control) and takes a
// confirmed_failed wake with the tool's one-line refusal (0202's clause). At
// 0282 a route_closed wake that names its route inserts; one without a route,
// one with text, a route on any other step-up decision, and route_closed on a
// draft wake are refused — and 🔴 0202's refusal-text clause still holds
// whole (text on confirmed_failed only, one line, at most 300 characters).
// Re-applying 0177's body (what --rls-on does) and 0282 again narrows nothing,
// and the header's ROLLBACK block runs as written, restoring 0273's subject
// CHECK (not 0202's: a change's outcome still inserts after it), after which
// the file applies again.
func TestMigration0282RouteClosedKeepsWhatItRestates(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0282_route_closed", 281)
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
	outcome := func(pr int) string {
		return `INSERT INTO session_wakes (owner_id, kind, component, response_count, mirror_host, mirror_session)
			VALUES (1, 'change_outcome', 'landed', ` + strconv.Itoa(pr) + `, 'tower', '` + sid + `')`
	}
	if err := exec(wake("9001", "route_closed", route, "")); err == nil {
		t.Fatal("control: the schema before 0282 accepted a route_closed wake")
	}
	if err := exec(wake("9002", "confirmed_failed", "", reason)); err != nil {
		t.Fatalf("control: the schema before 0282 refused a confirmed_failed wake with the tool's refusal: %v", err)
	}

	applyThroughFrom(ctx, t, pool, 282)

	if err := exec(wake("9003", "route_closed", route, "")); err != nil {
		t.Fatalf("0282 refused a route_closed wake naming its route: %v", err)
	}
	// 0202's clause, kept by 0282's restated CHECK.
	if err := exec(wake("9004", "confirmed_failed", "", reason)); err != nil {
		t.Fatalf("0282 dropped 0202's clause: a confirmed_failed wake with the tool's refusal was refused: %v", err)
	}
	if err := exec(wake("9005", "confirmed_failed", "", strings.Repeat("é", 300))); err != nil {
		t.Fatalf("0282 refused a 300-character refusal: %v", err)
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
			t.Errorf("0282 accepted %s", name)
		}
	}
	for name, q := range map[string]string{
		"a confirmed wake": wake("9020", "confirmed", "", ""),
		"a plugin's refusal": `INSERT INTO session_wakes (owner_id, kind, draft_id, officer_item_id, decision, operator_text, mirror_host, mirror_session)
			VALUES (1, 'officer_draft_decided', 611, 223, 'plugin_refused', 'posts_per_day', 'tower', '` + sid + `')`,
		"an approved draft": `INSERT INTO session_wakes (owner_id, kind, draft_id, decision, route_id, mirror_host, mirror_session)
			VALUES (1, 'draft_decided', 702, 'approved', '` + route + `', 'tower', '` + sid + `')`,
		"a change's outcome (0273)": outcome(7),
	} {
		if err := exec(q); err != nil {
			t.Errorf("control: %s no longer inserts at 0282: %v", name, err)
		}
	}

	mustExec(ctx, t, pool, readMigration(t, "0282_session_wakes_route_closed.sql"))
	mustExec(ctx, t, pool, readMigration(t, "0177_session_wakes.sql"))
	if err := exec(wake("9030", "route_closed", route, "")); err != nil {
		t.Fatalf("after 0177's body and 0282's ran again a route_closed wake was refused: %v", err)
	}
	if err := exec(wake("9031", "confirmed_failed", "", reason)); err != nil {
		t.Fatalf("after 0177's body and 0282's ran again a confirmed_failed wake with text was refused: %v", err)
	}

	// The header's ROLLBACK block, as written: its statements, then 0183's
	// decision CHECK and 0273's subject CHECK as it says.
	stmts := asksRollbackSQL(t, "0282_session_wakes_route_closed.sql")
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
	restore := func(file, constraint string) {
		t.Helper()
		mustExec(ctx, t, pool, constraintStatements(t, readMigration(t, file), constraint))
	}
	restore("0183_session_wakes_plugin_refused.sql", "session_wakes_decision_check")
	restore("0273_lander.sql", "session_wakes_subject")
	if err := exec(wake("9040", "route_closed", route, "")); err == nil {
		t.Fatal("the ROLLBACK block left a route_closed wake insertable")
	}
	if err := exec(wake("9041", "confirmed_failed", "", reason)); err != nil {
		t.Fatalf("the ROLLBACK block restored a CHECK without 0202's refusal-text clause: %v", err)
	}
	if err := exec(outcome(8)); err != nil {
		t.Fatalf("the ROLLBACK block restored a CHECK without 0273's change_outcome: %v", err)
	}
	applyThroughFrom(ctx, t, pool, 282)
	if err := exec(wake("9042", "route_closed", route, "")); err != nil {
		t.Fatalf("0282 did not re-apply after its ROLLBACK block: %v", err)
	}
}

// constraintStatements is sql's last DROP CONSTRAINT … ; ADD CONSTRAINT … ; pair
// for session_wakes' constraint.
func constraintStatements(t *testing.T, sql, constraint string) string {
	t.Helper()
	drop := "ALTER TABLE public.session_wakes DROP CONSTRAINT IF EXISTS " + constraint + ";"
	at := strings.LastIndex(sql, drop)
	if at < 0 {
		t.Fatalf("no %s statements", constraint)
	}
	end := strings.Index(sql[at+len(drop):], ";")
	if end < 0 {
		t.Fatalf("the %s statement does not end", constraint)
	}
	return sql[at : at+len(drop)+end+1]
}

// TestRLSOnKeepsTheRouteClosedWake: --rls-on re-applies 0273, whose body restates
// session_wakes_subject without route_closed. With such a wake already stored the
// re-application must neither fail nor leave the next one refused, and 0273's own
// kind must still insert.
func TestRLSOnKeepsTheRouteClosedWake(t *testing.T) {
	f := newRLSFixture(t, "ms_0282_rls_on")
	wake := func(ask int, decision, route string) error {
		_, err := f.pool.Exec(f.mig, `INSERT INTO session_wakes (owner_id, kind, ask_id, decision, component, route_id, mirror_host, mirror_session)
			VALUES (1, 'stepup_decided', $1, $2, 'route_reply', $3, 'tower', '5e55a1d0-0000-4000-8000-00000000b282')`, ask, decision, route)
		return err
	}
	const route = "rt_0123456789abcdef01234567"
	if err := wake(9101, "route_closed", route); err != nil {
		t.Fatalf("control: a route_closed wake after migrating: %v", err)
	}
	if err := db.RLSOff(f.base, f.pool); err != nil {
		t.Fatal(err)
	}
	if err := db.RLSOn(f.base, f.pool); err != nil {
		t.Fatalf("--rls-on with a route_closed wake stored: %v", err)
	}
	if err := wake(9102, "route_closed", route); err != nil {
		t.Errorf("after --rls-off and --rls-on a route_closed wake is refused: %v", err)
	}
	if err := wake(9103, "confirmed", route); err == nil {
		t.Error("after --rls-on a confirmed wake may name a route")
	}
	if _, err := f.pool.Exec(f.mig, `INSERT INTO session_wakes (owner_id, kind, component, response_count, mirror_host, mirror_session)
		VALUES (1, 'change_outcome', 'landed', 9, 'tower', '5e55a1d0-0000-4000-8000-00000000b282')`); err != nil {
		t.Errorf("after --rls-on a change's outcome is refused: %v", err)
	}
}
