package db_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestMigration0251OfficerAskContract: at 0250 attention_asks has no contract
// column (the control). At 0251 a row with no contract inserts as before; a
// contract row that meets the rules inserts; each rule the validator holds is
// refused by its CHECK on its own (23514): a recommendation or a no-answer
// default that is not an option, a decision with no default, effects that
// do not line up with the options, no headline, no why, one option, an info
// ask with no no-answer line or with a default, an opinion with no used_for
// or with a recommendation, an unknown kind, a contract on a notice.
// officer_defs gains the rollout's mode (warn by default; warn or refuse
// only), the first contract ask's time and the no-answer override (no
// default: NULL is automatic). The body re-applies, and the header's
// ROLLBACK block runs as written and the file applies again after it.
func TestMigration0251OfficerAskContract(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0251_officer_ask_contract", 250)
	column := func(table, col string) (def string, n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT coalesce(column_default, '') FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = $1 AND column_name = $2`, table, col).Scan(&def); err != nil {
			return "", 0
		}
		return def, 1
	}
	if _, n := column("attention_asks", "contract"); n != 0 {
		t.Fatal("control: attention_asks already has a contract column before 0251")
	}
	applyThroughFrom(ctx, t, pool, 251)

	const ok = `{"kind":"decision","recommend":"Move it","recommend_why":"It is right.","on_expiry":"Keep it","option_effects":["I move it.","It stays."]}`
	insert := func(kind, headline, why, options, contract string) error {
		_, err := pool.Exec(ctx, `INSERT INTO attention_asks (owner_id, system_asker, asker_label, question, options, expires_at, kind, headline, why, contract)
			VALUES (1, true, 'officer content:main', 'q', $2::jsonb, now() + interval '1 day', $1, $3, $4::jsonb, $5::jsonb)`,
			kind, options, headline, nilIfEmpty(why), nilIfEmpty(contract))
		return err
	}
	if err := insert("ask", "", "", `["a","b"]`, ""); err != nil {
		t.Fatalf("a row with no contract: %v", err)
	}
	if err := insert("ask", "Move it to Friday?", `{"text":"It moved."}`, `["Move it","Keep it"]`, ok); err != nil {
		t.Fatalf("a contract row: %v", err)
	}
	if err := insert("ask", "Worth a reply?", `{"text":"It spreads."}`, `[]`, `{"kind":"opinion","used_for":"u","if_no_answer":"y"}`); err != nil {
		t.Fatalf("an opinion row: %v", err)
	}
	const two, moved = `["Move it","Keep it"]`, `{"text":"It moved."}`
	for name, c := range map[string][5]string{
		"recommend not an option":  {"ask", "Move it to Friday?", moved, two, `{"kind":"decision","recommend":"Wait","recommend_why":"x","on_expiry":"Keep it"}`},
		"default not an option":    {"ask", "Move it to Friday?", moved, two, `{"kind":"decision","recommend":"Move it","recommend_why":"x","on_expiry":"wait"}`},
		"decision without default": {"ask", "Move it to Friday?", moved, two, `{"kind":"decision","recommend":"Move it","recommend_why":"x","if_no_answer":"y"}`},
		"effects out of line":      {"ask", "Move it to Friday?", moved, two, `{"kind":"decision","recommend":"Move it","recommend_why":"x","on_expiry":"Keep it","option_effects":["one"]}`},
		"no headline":              {"ask", "", moved, two, ok},
		"no why":                   {"ask", "Move it to Friday?", "", two, ok},
		"one option":               {"ask", "Move it to Friday?", moved, `["Move it"]`, `{"kind":"decision","recommend":"Move it","recommend_why":"x","on_expiry":"Move it"}`},
		"info without no-answer":   {"ask", "Which address?", `{"text":"It is due."}`, `[]`, `{"kind":"info"}`},
		"info with a default":      {"ask", "Which address?", `{"text":"It is due."}`, `["Main","Other"]`, `{"kind":"info","if_no_answer":"y","on_expiry":"Main"}`},
		"opinion without used_for": {"ask", "Worth a reply?", `{"text":"It spreads."}`, `[]`, `{"kind":"opinion","if_no_answer":"y"}`},
		"opinion with recommend":   {"ask", "Worth a reply?", `{"text":"It spreads."}`, `["Yes","No"]`, `{"kind":"opinion","used_for":"u","if_no_answer":"y","recommend":"Yes"}`},
		"unknown kind":             {"ask", "Worth a reply?", `{"text":"It spreads."}`, `[]`, `{"kind":"poll","if_no_answer":"y"}`},
		"a notice":                 {"notice", "Worth a reply?", `{"text":"It spreads."}`, `[]`, `{"kind":"info","if_no_answer":"y"}`},
	} {
		err := insert(c[0], c[1], c[2], c[3], c[4])
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "23514" {
			t.Errorf("%s: %v; want a CHECK violation (23514)", name, err)
		}
	}
	if def, n := column("officer_defs", "ask_contract"); n != 1 || def != "'warn'::text" {
		t.Fatalf("officer_defs.ask_contract default %q (present %d), want 'warn'", def, n)
	}
	for _, col := range []string{"apply_no_answer_default", "ask_contract_first_shown"} {
		if def, n := column("officer_defs", col); n != 1 || def != "" {
			t.Fatalf("officer_defs.%s default %q (present %d), want none (NULL)", col, def, n)
		}
	}
	var check string
	if err := pool.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = 'officer_defs_ask_contract_check'`).Scan(&check); err != nil ||
		check != "CHECK ((ask_contract = ANY (ARRAY['warn'::text, 'refuse'::text])))" {
		t.Fatalf("officer_defs_ask_contract_check = %q, %v", check, err)
	}

	mustExec(ctx, t, pool, readMigration(t, "0251_officer_ask_contract.sql"))
	if _, n := column("attention_asks", "contract"); n != 1 {
		t.Fatal("re-applying 0251 dropped the contract column")
	}
	for _, stmt := range []string{
		`ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS contract`,
		`ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS apply_no_answer_default`,
		`ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_first_shown`,
		`ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_day_dirty`,
		`ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_day`,
		`ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_clean_days`,
		`ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract_warn_until`,
		`ALTER TABLE public.officer_defs DROP COLUMN IF EXISTS ask_contract`,
		`DELETE FROM schema_migrations WHERE version = 251`,
	} {
		mustExec(ctx, t, pool, stmt)
	}
	if _, n := column("attention_asks", "contract"); n != 0 {
		t.Fatal("the ROLLBACK block did not drop the contract column")
	}
	applyThroughFrom(ctx, t, pool, 251)
	if _, n := column("officer_defs", "ask_contract"); n != 1 {
		t.Fatal("0251 did not re-apply after its ROLLBACK block")
	}
}
