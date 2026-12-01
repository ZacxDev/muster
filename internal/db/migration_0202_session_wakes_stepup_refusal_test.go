package db_test

import (
	"strings"
	"testing"
)

// TestMigration0202StepUpRefusalText: at 0201 session_wakes refuses a
// stepup_decided wake with text, a confirmed_failed one included (the
// control). At 0202 a confirmed_failed wake inserts with the tool's one-line
// refusal; text on any other step-up decision, a line break, or more than 300
// characters is still refused, a step-up wake without text still inserts, and
// 0191's other shapes still hold. Re-applying 0177's body (what --rls-on does)
// narrows nothing, and the header's ROLLBACK block runs as written and the
// file applies again after it.
func TestMigration0202StepUpRefusalText(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0202_stepup_refusal", 201)
	exec := func(q string) error {
		_, err := pool.Exec(ctx, q)
		return err
	}
	const sid = "5e55a1d0-0000-4000-8000-00000000b202"
	const reason = "body: the text carries a host name; an agent may not send that to a third party"
	wake := func(ask, decision, text string) string {
		return `INSERT INTO session_wakes (owner_id, kind, ask_id, decision, component, operator_text, mirror_host, mirror_session)
			VALUES (1, 'stepup_decided', ` + ask + `, '` + decision + `', 'route_reply', '` + text + `', 'tower', '` + sid + `')`
	}
	if err := exec(wake("8001", "confirmed_failed", reason)); err == nil {
		t.Fatal("control: 0201 accepted a step-up wake with text")
	}

	applyThroughFrom(ctx, t, pool, 202)

	if err := exec(wake("8001", "confirmed_failed", reason)); err != nil {
		t.Fatalf("0202 refused a confirmed_failed wake with the tool's refusal: %v", err)
	}
	if err := exec(wake("8002", "confirmed_failed", strings.Repeat("é", 300))); err != nil {
		t.Fatalf("0202 refused a 300-character refusal: %v", err)
	}
	for name, q := range map[string]string{
		"text on a confirmed wake (the tool's output on success)": wake("8003", "confirmed", "ok"),
		"text on a refused wake":                                  wake("8004", "refused", reason),
		"text on a dismissed wake":                                wake("8005", "dismissed", reason),
		"text on a settled wake":                                  wake("8006", "settled_approved", reason),
		"a refusal over 300 characters":                           wake("8007", "confirmed_failed", strings.Repeat("x", 301)),
		"a refusal with a line feed":                              wake("8008", "confirmed_failed", "one' || chr(10) || 'two"),
		"a refusal with a carriage return":                        wake("8009", "confirmed_failed", "one' || chr(13) || 'two"),
	} {
		if err := exec(q); err == nil {
			t.Errorf("0202 accepted %s", name)
		}
	}
	for name, q := range map[string]string{
		"a confirmed_failed wake with no text": wake("8010", "confirmed_failed", ""),
		"a confirmed wake":                     wake("8011", "confirmed", ""),
		"a plugin's refusal": `INSERT INTO session_wakes (owner_id, kind, draft_id, officer_item_id, decision, operator_text, mirror_host, mirror_session)
			VALUES (1, 'officer_draft_decided', 601, 223, 'plugin_refused', 'posts_per_day', 'tower', '` + sid + `')`,
		"an officer draft's outcome": `INSERT INTO session_wakes (owner_id, kind, draft_id, officer_item_id, decision, response_count, mirror_host, mirror_session)
			VALUES (1, 'officer_draft_outcome', 602, 223, 'sent', 1, 'tower', '` + sid + `')`,
	} {
		if err := exec(q); err != nil {
			t.Errorf("control: %s no longer inserts at 0202: %v", name, err)
		}
	}
	if err := exec(`INSERT INTO session_wakes (owner_id, kind, draft_id, officer_item_id, decision, operator_text, response_count, mirror_host, mirror_session)
		VALUES (1, 'officer_draft_outcome', 603, 223, 'sent', 'words', 1, 'tower', '` + sid + `')`); err == nil {
		t.Error("0202 accepted text on an officer draft's outcome")
	}

	mustExec(ctx, t, pool, readMigration(t, "0202_session_wakes_stepup_refusal.sql"))
	mustExec(ctx, t, pool, readMigration(t, "0177_session_wakes.sql"))
	if err := exec(wake("8012", "confirmed_failed", reason)); err != nil {
		t.Fatalf("after 0177's body and 0202's ran again a confirmed_failed wake with text was refused: %v", err)
	}

	// The header's ROLLBACK block, as written.
	mustExec(ctx, t, pool, `UPDATE public.session_wakes SET operator_text = '' WHERE kind = 'stepup_decided' AND operator_text <> ''`)
	// 0191's statement carries a line comment with a ";" in it: dropped here
	// (psql, and a person pasting it, skip comments too).
	var kept []string
	for _, l := range strings.Split(readMigration(t, "0191_page_feedback.sql"), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "--") {
			kept = append(kept, l)
		}
	}
	m191 := strings.Join(kept, "\n")
	drop := "ALTER TABLE public.session_wakes DROP CONSTRAINT IF EXISTS session_wakes_subject;"
	at := strings.LastIndex(m191, drop)
	if at < 0 {
		t.Fatal("0191 has no session_wakes_subject statements to restore")
	}
	end := strings.Index(m191[at+len(drop):], ";")
	if end < 0 {
		t.Fatal("0191's session_wakes_subject statement does not end")
	}
	mustExec(ctx, t, pool, m191[at:at+len(drop)+end+1])
	mustExec(ctx, t, pool, `DELETE FROM schema_migrations WHERE version = 202`)
	if err := exec(wake("8013", "confirmed_failed", reason)); err == nil {
		t.Fatal("the ROLLBACK block left a step-up wake with text insertable")
	}
	applyThroughFrom(ctx, t, pool, 202)
	if err := exec(wake("8014", "confirmed_failed", reason)); err != nil {
		t.Fatalf("0202 did not re-apply after its ROLLBACK block: %v", err)
	}
}
