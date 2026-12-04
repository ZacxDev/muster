package db_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ZacxDev/muster/internal/db"
)

// THE GUEST POLICIES (migration 0212; docs/auth.md "Guest accounts"). A guest
// — users.kind 'guest' — reaches, in Postgres, only what a LIVE full-access
// grant (a session_shares row of kind 'full' redeemed by them) hands them:
// their grants and the asks raised on the granted host (muster narrows those
// to the granted window's own conversation, internal/api sharedAsk). They
// queue nothing, and they INSERT into none of the estate tables.
//
// guestPolicyLedger is EVERY such policy, by table, with its command and
// mode. The other policy ledgers (0007's, 0009's, the share-class ledger) skip
// exactly these (isGuestPolicy) and pin the rest as before; this one pins
// these, both ways: a guest policy added to, or dropped from, any table fails
// here.
var guestPolicyLedger = map[string]map[string]string{
	"api_tokens":     {"guest_none": "INSERT RESTRICTIVE"},
	"devices":        {"guest_none": "INSERT RESTRICTIVE"},
	"mirror_tokens":  {"guest_none": "INSERT RESTRICTIVE"},
	"agents":         {"guest_none": "INSERT RESTRICTIVE"},
	"notes":          {"guest_none": "INSERT RESTRICTIVE"},
	"plugins":        {"guest_none": "INSERT RESTRICTIVE"},
	"pages":          {"guest_none": "INSERT RESTRICTIVE"},
	"session_shares": {"guest_none": "INSERT RESTRICTIVE", "guest_read": "SELECT PERMISSIVE"},
	"attention_asks": {"guest_read": "SELECT PERMISSIVE", "guest_answer": "UPDATE PERMISSIVE"},
}

// isGuestPolicy reports whether table's policy name is one of the ledger's.
func isGuestPolicy(table, name string) bool {
	_, ok := guestPolicyLedger[table][name]
	return ok
}

func TestTheGuestPoliciesAreExactlyThese(t *testing.T) {
	f := newRLSFixture(t, "ms_0212_guest_policies")
	rows, err := f.pool.Query(f.mig, `SELECT tablename::text, policyname::text, cmd, permissive, coalesce(qual,''), coalesce(with_check,'')
		FROM pg_policies WHERE schemaname = 'public' AND policyname LIKE 'guest\_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got, want []string
	for rows.Next() {
		var tbl, name, cmd, permissive, qual, check string
		if err := rows.Scan(&tbl, &name, &cmd, &permissive, &qual, &check); err != nil {
			t.Fatal(err)
		}
		got = append(got, tbl+" "+name+" "+cmd+" "+permissive)
		// Each arm names its function: guest_none refuses a guest's insert,
		// the grant arms read the caller's own live grants.
		expr := qual + " " + check
		switch name {
		case "guest_none":
			if check != "(NOT muster_is_guest())" || qual != "" {
				t.Errorf("%s.guest_none USING %q CHECK %q; want CHECK (NOT muster_is_guest()) only", tbl, qual, check)
			}
		case "guest_read", "guest_answer":
			if tbl == "attention_asks" && qual != "((kind = 'ask'::text) AND muster_grant_asks(owner_id, mirror_host))" {
				t.Errorf("%s.%s: %q", tbl, name, expr)
			}
			if tbl == "session_shares" && !strings.Contains(qual, "redeemed_by = ") {
				t.Errorf("%s.%s: %q", tbl, name, expr)
			}
		}
	}
	for tbl, ps := range guestPolicyLedger {
		for name, mode := range ps {
			want = append(want, tbl+" "+name+" "+mode)
		}
	}
	sort.Strings(got)
	sort.Strings(want)
	// POSITIVE CONTROL: a query that matched nothing would equal an empty want.
	if len(got) < 9 {
		t.Fatalf("found %d guest policies; the query is reading nothing:\n%s", len(got), strings.Join(got, "\n"))
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("guest policies:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestAGuestReachesOnlyWhatALiveGrantHandsThem: as a guest holding a live
// full grant on user 1's window on host-a, Postgres
//   - shows their grant and no other link;
//   - refuses every send they would queue, into the granted window too (there
//     is no queue arm: owner_isolation refuses a row of user 1's);
//   - shows the asks raised on host-a and not host-b's ONLY when the request
//     acts through the grant (muster.grant, db.WithShareGrant) — none
//     without it, none through another link's id, and none once the grant
//     is revoked, or has expired;
//   - refuses every estate insert (an API token, a task).
//
// CONTROLS: a PERSON (not a guest) inserting their own API token is admitted,
// so the guest's refusal is about the kind; and user 1 sees all three asks.
func TestAGuestReachesOnlyWhatALiveGrantHandsThem(t *testing.T) {
	f := newRLSFixture(t, "ms_0212_guest_reach")
	sum := func(s string) string { b := sha256.Sum256([]byte(s)); return strings.ToLower(hexOf(b[:])) }
	guest := scanID(f.mig, t, f.pool, `INSERT INTO users (role, kind, display_name) VALUES ('member', 'guest', 'Example Guest') RETURNING id`)
	grant := scanID(f.mig, t, f.pool, `INSERT INTO session_shares (owner_id, host, session, window_id, tmux_server, kind, token_sha256, created_by, expires_at, redeemed_at, redeemed_by)
		VALUES (1, 'host-a', 'work', '@3', '1:1', 'full', $1, 1, now() + interval '1 hour', now(), $2) RETURNING id`, sum("grant"), guest)
	other := scanID(f.mig, t, f.pool, `INSERT INTO session_shares (owner_id, host, session, window_id, tmux_server, kind, token_sha256, created_by, expires_at)
		VALUES (1, 'host-a', 'work', '@4', '1:1', 'read', $1, 1, now() + interval '1 hour') RETURNING id`, sum("other"))
	ask := func(host, conv string) int64 {
		return scanID(f.mig, t, f.pool, `INSERT INTO attention_asks (owner_id, mirror_host, mirror_session, question, expires_at)
			VALUES (1, $1, $2, 'which way?', now() + interval '1 hour') RETURNING id`, host, conv)
	}
	askOne, askTwo := ask("host-a", "conv-one"), ask("host-a", "conv-two")
	ask("host-b", "conv-three")
	g := asUser(f.base, guest)
	// gg acts THROUGH the grant (db.WithShareGrant), as the shared session's
	// own page does; g is the same person anywhere else.
	gg := db.WithShareGrant(g, grant)
	ids := func(ctx context.Context, q string) []int64 {
		t.Helper()
		rows, err := f.pool.Query(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []int64
		for rows.Next() {
			var id int64
			_ = rows.Scan(&id)
			out = append(out, id)
		}
		return out
	}

	if links := ids(g, `SELECT id FROM session_shares`); len(links) != 1 || links[0] != grant {
		t.Errorf("the guest sees links %v; want only their grant %d", links, grant)
	}

	queue := func(window string) error {
		_, err := f.pool.Exec(g, `INSERT INTO send_queue (owner_id, mirror_host, mirror_session, mirror_window, body, stepup_at)
			VALUES (1, 'host-a', 'work', $1, 'hello', now())`, window)
		return err
	}
	if err := queue("@3"); !refused(err) {
		t.Errorf("the guest queues into the granted window: %v; want 42501 (a grant queues nothing)", err)
	}

	if asks := ids(gg, `SELECT id FROM attention_asks ORDER BY id`); len(asks) != 2 || asks[0] != askOne || asks[1] != askTwo {
		t.Errorf("through the grant, the guest sees asks %v; want host-a's %d and %d only", asks, askOne, askTwo)
	}
	// 🔴 Not through the grant (their own Attention, the MCP tools, any other
	// reader): none. Nor through a grant id that is not theirs.
	if asks := ids(g, `SELECT id FROM attention_asks`); len(asks) != 0 {
		t.Errorf("without acting through the grant, the guest sees asks %v; want none", asks)
	}
	if asks := ids(db.WithShareGrant(g, other), `SELECT id FROM attention_asks`); len(asks) != 0 {
		t.Errorf("through a link that is not theirs, the guest sees asks %v; want none", asks)
	}
	var all int
	if err := f.pool.QueryRow(asUser(f.base, 1), `SELECT count(*) FROM attention_asks WHERE mirror_host IN ('host-a', 'host-b')`).Scan(&all); err != nil || all != 3 {
		t.Errorf("CONTROL: user 1 sees %d of their asks (%v); want 3", all, err)
	}

	if _, err := f.pool.Exec(g, `INSERT INTO api_tokens (user_id, token_hash) VALUES ($1, sha256(convert_to($2, 'UTF8')))`, guest, "guest-token"); !refused(err) {
		t.Errorf("the guest mints an API token: %v; want 42501", err)
	}
	if _, err := f.pool.Exec(g, `INSERT INTO notes (body) VALUES ('a task')`); !refused(err) {
		t.Errorf("the guest files a task: %v; want 42501", err)
	}
	if _, err := f.pool.Exec(asUser(f.base, f.two), `INSERT INTO api_tokens (user_id, token_hash) VALUES ($1, sha256(convert_to($2, 'UTF8')))`, f.two, "person-token"); err != nil {
		t.Errorf("CONTROL: a person mints their own API token: %v", err)
	}

	if _, err := f.pool.Exec(f.mig, `UPDATE session_shares SET revoked_at = now() WHERE id = $1`, grant); err != nil {
		t.Fatal(err)
	}
	if asks := ids(gg, `SELECT id FROM attention_asks`); len(asks) != 0 {
		t.Errorf("the guest sees asks %v after the revoke; want none", asks)
	}
	if _, err := f.pool.Exec(f.mig, `UPDATE session_shares SET revoked_at = NULL, created_at = now() - interval '2 hours', expires_at = now() - interval '1 hour' WHERE id = $1`, grant); err != nil {
		t.Fatal(err)
	}
	if asks := ids(gg, `SELECT id FROM attention_asks`); len(asks) != 0 {
		t.Errorf("the guest sees asks %v after the expiry; want none", asks)
	}
}

// refused reports whether err is row-level security's refusal (42501).
func refused(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "42501"
}

func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&15])
	}
	return string(out)
}
