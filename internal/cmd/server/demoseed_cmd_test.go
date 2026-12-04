package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/demoseed"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/users"
)

// TestDemoSeedAskRaisesQuestionsInProcessWithNoConnectorStore: `demo-seed ask`
// with the server's own configuration and NO connector store (so no POST /mcp
// door exists) files each seeded person's question as their seeded agent,
// through the server's real tool dispatch, and sends its push through the
// server's push sender: the server's log line names the question's tag and its
// owner. Its notify_owner is audited for the right owner too.
//
// User 1 has no push device and user 7 has one on a push service muster will
// not send to, so the assertion is the push sender's own log verdict per owner and
// tag; the delivery to a paired phone is the PR's local proof.
func TestDemoSeedAskRaisesQuestionsInProcessWithNoConnectorStore(t *testing.T) {
	dsn := dbtest.DSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	priv, pub, err := push.GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		envDatabase: dsn, envUIPassword: "a-synthetic-operator-password", envHookToken: "a-synthetic-hook-token-0123456789",
		envStandalone: "1", envVAPIDPublicKey: pub, envVAPIDPrivateKey: priv, envVAPIDSubject: "mailto:demo@example.invalid",
	}
	getenv := func(k string) string { return env[k] }

	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(dbtest.AsOperator(ctx), pool, log.New(io.Discard, "", 0)); err != nil {
		t.Fatal(err)
	}
	clear := func() {
		dbtest.OwnerExec(t, dsn, `TRUNCATE notes, agents, attention_asks CASCADE`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM audit_log WHERE action = $1`, users.NotifyAuditAction)
		dbtest.OwnerExec(t, dsn, `DELETE FROM push_subscriptions WHERE owner_id = 7`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM users WHERE id = 7`)
	}
	clear()
	t.Cleanup(clear)
	dbtest.OwnerExec(t, dsn, `INSERT INTO users (id, role, kind, display_name, email) OVERRIDING SYSTEM VALUE
		VALUES (7, 'member', 'person', 'Member Seven', 'seven@example.invalid')`)
	// User 7 has one push subscription, on a push service that is not an
	// allowed one: the sender reads it, counts it (0 of 1) and prunes it.
	dbtest.OwnerExec(t, dsn, `INSERT INTO push_subscriptions (owner_id, endpoint, p256dh, auth)
		VALUES (7, 'https://push.example.invalid/demo-seed-test', 'BStubClientKey', 'stubauth')`)
	// Only users 1 and 7 are asked: any other enabled person a sibling test
	// left is disabled for this test, and enabled again after it.
	dbtest.OwnerExec(t, dsn, `UPDATE users SET disabled_at = '2000-01-01' WHERE id NOT IN (1, 7) AND kind = 'person' AND disabled_at IS NULL`)
	t.Cleanup(func() {
		dbtest.OwnerExec(t, dsn, `UPDATE users SET disabled_at = NULL WHERE disabled_at = '2000-01-01'`)
	})

	s := &demoseed.Seeder{DSN: dsn, Out: io.Discard, Pool: pool, Rand: rand.New(rand.NewPCG(3, 4)), NotifyChance: 1}
	if _, err := s.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	run, done, err := demoSeedTools(getenv, &logs)(ctx)
	if err != nil {
		t.Fatalf("demoSeedTools: %v", err)
	}
	s.Tools = run
	s.Watch = true
	var out bytes.Buffer
	s.Out = &out
	type result struct {
		n   int
		err error
	}
	asked := make(chan result, 1)
	go func() {
		n, err := s.Ask(ctx)
		asked <- result{n, err}
	}()

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	// The owner answers each question as soon as it is open, as the Asks page
	// would; ask, waiting as each question's agent, must READ the answer
	// before the server's own delivery (attentionDeliveryGrace after the
	// answer) would mark it undeliverable on a demo with no agent gateway.
	answered := map[int64]time.Time{}
	for deadline := time.Now().Add(time.Minute); len(answered) < 2 && time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		rows, err := conn.Query(ctx, `SELECT id, owner_id FROM attention_asks WHERE status = 'open' AND owner_id IN (1, 7)`)
		if err != nil {
			t.Fatal(err)
		}
		type open struct{ id, owner int64 }
		qs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (open, error) {
			var o open
			return o, r.Scan(&o.id, &o.owner)
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range qs {
			role := authz.RoleMember
			if q.owner == 1 {
				role = authz.RoleAdmin
			}
			as := authz.WithPrincipal(ctx, authz.Principal{UserID: q.owner, Role: role, Via: authz.ViaSession})
			if _, err := attention.NewPG(pool).Answer(as, q.id, "Fix them here"); err != nil {
				t.Fatalf("answer %d: %v", q.id, err)
			}
			answered[q.id] = time.Now()
		}
	}
	var r result
	select {
	case r = <-asked:
	case <-time.After(time.Minute):
		t.Fatal("ask did not return within a minute of its questions being answered")
	}
	done()
	if r.err != nil || r.n != 2 || len(answered) != 2 {
		t.Fatalf("ask = %d, %v (answered %d); want users 1 and 7 asked and answered\n%s", r.n, r.err, len(answered), out.String())
	}
	for id, at := range answered {
		var delivery string
		var detail string
		if err := conn.QueryRow(ctx, `SELECT coalesce(delivery, ''), delivery_detail FROM attention_asks WHERE id = $1`, id).Scan(&delivery, &detail); err != nil {
			t.Fatal(err)
		}
		if delivery != "waited" || time.Since(at) > time.Minute {
			t.Errorf("ask %d: delivery %q (%q); want waited: its agent read the answer", id, delivery, detail)
		}
	}
	for _, uid := range []int64{1, 7} {
		var id int64
		var life float64
		if err := conn.QueryRow(ctx, `SELECT q.id, extract(epoch FROM q.expires_at - q.created_at) FROM attention_asks q JOIN agents a ON a.id = q.agent_id
			WHERE q.owner_id = $1 AND a.owner_id = $1 AND q.status = 'answered'
			  AND (a.name = 'docs-sweeper-' || $1::text OR a.name = 'inbox-triage-' || $1::text)
			  AND jsonb_array_length(q.options) BETWEEN 2 AND 3`, uid).Scan(&id, &life); err != nil {
			t.Errorf("user %d: no open question from their own seeded agent: %v", uid, err)
			continue
		}
		// The question expires after 15 minutes (timeout_seconds 900), as the
		// server stored it, so an ignored one gives way to a new one.
		if life < 899 || life > 901 {
			t.Errorf("user %d: ask %d is open for %.0fs, want 900", uid, id, life)
		}
		// The push sender handled this question's push for this owner (its
		// own log line names the tag and the owner) ...
		if !regexp.MustCompile(fmt.Sprintf(`push: (dropped|delivered) tag=attention-ask-%d (event=attention )?owner=%d\b`, id, uid)).MatchString(logs.String()) {
			t.Errorf("user %d: the server's push sender logged nothing for ask %d; log:\n%s", uid, id, logs.String())
		}
		// ... and READ the owner's devices: user 1 has none; user 7's one
		// subscription was tried by whichever of its two pushes (the question,
		// the notice) ran first, and then pruned (the push service
		// is not allowed). A sender that could not read devices (its pool already
		// closed) says "no device is subscribed" for both of user 7's.
		want := `push: dropped tag=attention-ask-\d+ event=attention owner=1: no device is subscribed`
		if uid == 7 {
			want = `push: delivered tag=\S+ owner=7 to 0/1 device\(s\)`
		}
		if !regexp.MustCompile(want).MatchString(logs.String()) {
			t.Errorf("user %d: the push sender's log does not match %q; log:\n%s", uid, want, logs.String())
		}
		var notices int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = $1 AND user_id = $2`, users.NotifyAuditAction, uid).Scan(&notices); err != nil || notices != 1 {
			t.Errorf("user %d: %d notify_owner audit rows (%v), want 1", uid, notices, err)
		}
	}
}

// TestDemoSeedAskReadsAnAnswerThatLandedBeforeItsWatchStarted: the owner can
// answer a demo question before ask's watch lists it (the race that made the
// test above fail now and then with delivery "queued"). Made certain here: the
// questions are raised with Watch off and answered, so both are already
// answered and unread when a second ask (Watch on) starts its watch. Its agent
// must still read each answer, so the delivery is "waited", not left queued
// for a demo server with no agent gateway to fail.
func TestDemoSeedAskReadsAnAnswerThatLandedBeforeItsWatchStarted(t *testing.T) {
	dsn := dbtest.DSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	env := map[string]string{envDatabase: dsn, envUIPassword: "a-synthetic-operator-password",
		envHookToken: "a-synthetic-hook-token-0123456789", envStandalone: "1"}
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(dbtest.AsOperator(ctx), pool, log.New(io.Discard, "", 0)); err != nil {
		t.Fatal(err)
	}
	clear := func() {
		dbtest.OwnerExec(t, dsn, `TRUNCATE notes, agents, attention_asks CASCADE`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM users WHERE id = 7`)
	}
	clear()
	t.Cleanup(clear)
	dbtest.OwnerExec(t, dsn, `INSERT INTO users (id, role, kind, display_name, email) OVERRIDING SYSTEM VALUE
		VALUES (7, 'member', 'person', 'Member Seven', 'seven@example.invalid')`)
	dbtest.OwnerExec(t, dsn, `UPDATE users SET disabled_at = '2000-01-01' WHERE id NOT IN (1, 7) AND kind = 'person' AND disabled_at IS NULL`)
	t.Cleanup(func() {
		dbtest.OwnerExec(t, dsn, `UPDATE users SET disabled_at = NULL WHERE disabled_at = '2000-01-01'`)
	})

	var out bytes.Buffer
	s := &demoseed.Seeder{DSN: dsn, Out: &out, Pool: pool, Rand: rand.New(rand.NewPCG(5, 6))}
	run, done, err := demoSeedTools(func(k string) string { return env[k] }, io.Discard)(ctx)
	if err != nil {
		t.Fatalf("demoSeedTools: %v", err)
	}
	defer done()
	s.Tools = run
	if n, err := s.Ask(ctx); err != nil || n != 2 {
		t.Fatalf("ask (no watch) = %d, %v; want users 1 and 7 asked\n%s", n, err, out.String())
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `SELECT id, owner_id FROM attention_asks WHERE status = 'open' AND owner_id IN (1, 7) ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	type open struct{ id, owner int64 }
	qs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (open, error) {
		var o open
		return o, r.Scan(&o.id, &o.owner)
	})
	if err != nil || len(qs) != 2 {
		t.Fatalf("open questions = %v, %v; want 2", qs, err)
	}
	delivery := func(id int64) (string, string) {
		var d, detail string
		if err := conn.QueryRow(ctx, `SELECT coalesce(delivery, ''), delivery_detail FROM attention_asks WHERE id = $1`, id).Scan(&d, &detail); err != nil {
			t.Fatal(err)
		}
		return d, detail
	}
	for _, q := range qs {
		role := authz.RoleMember
		if q.owner == 1 {
			role = authz.RoleAdmin
		}
		as := authz.WithPrincipal(ctx, authz.Principal{UserID: q.owner, Role: role, Via: authz.ViaSession})
		if _, err := attention.NewPG(pool).Answer(as, q.id, "Fix them here"); err != nil {
			t.Fatalf("answer %d: %v", q.id, err)
		}
		// The state the race leaves: answered, and nobody has read it.
		if d, detail := delivery(q.id); d != "queued" {
			t.Fatalf("ask %d after its answer: delivery %q (%q); want queued (unread)", q.id, d, detail)
		}
	}
	// Each user also has an open question from a seeded agent that does not
	// ask, so the second ask raises nothing new and its watch has only the
	// two answered questions to read (it does not wait on this one).
	dbtest.OwnerExec(t, dsn, `INSERT INTO attention_asks (owner_id, agent_id, question, expires_at)
		SELECT owner_id, id, 'blocker', now() + interval '1 hour' FROM agents WHERE name IN ('notes-tidy-1', 'notes-tidy-7')`)

	s.Watch = true
	finished := make(chan error, 1)
	var n int
	go func() {
		var err error
		n, err = s.Ask(ctx)
		finished <- err
	}()
	select {
	case err := <-finished:
		if err != nil || n != 0 {
			t.Fatalf("ask (watch) = %d, %v; want nothing new raised\n%s", n, err, out.String())
		}
	case <-time.After(time.Minute):
		t.Fatalf("ask (watch) did not return within a minute\n%s", out.String())
	}
	for _, q := range qs {
		if d, detail := delivery(q.id); d != "waited" {
			t.Errorf("ask %d: delivery %q (%q); want waited: its agent read the answer\n%s", q.id, d, detail, out.String())
		}
	}
}

// TestDemoSeedToolsNeverMigrate: the application ask builds checks the schema
// and never migrates it. One migration behind, it refuses, naming both
// versions, and the migration is still not applied: a CronJob on a newer image
// than the server cannot move the schema under the running server.
func TestDemoSeedToolsNeverMigrate(t *testing.T) {
	dsn := dbtest.DSN(t)
	ctx := context.Background()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(dbtest.AsOperator(ctx), pool, log.New(io.Discard, "", 0)); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var version int
	var name string
	if err := conn.QueryRow(ctx, `SELECT version, name FROM schema_migrations ORDER BY version DESC LIMIT 1`).Scan(&version, &name); err != nil {
		t.Fatal(err)
	}
	dbtest.OwnerExec(t, dsn, `DELETE FROM schema_migrations WHERE version = $1`, version)
	t.Cleanup(func() {
		dbtest.OwnerExec(t, dsn, `INSERT INTO schema_migrations (version, name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, version, name)
	})
	env := map[string]string{envDatabase: dsn, envUIPassword: "a-synthetic-operator-password",
		envHookToken: "a-synthetic-hook-token-0123456789", envStandalone: "1"}
	_, _, err = demoSeedTools(func(k string) string { return env[k] }, io.Discard)(ctx)
	if !errors.Is(err, db.ErrSchemaNotCurrent) || !strings.Contains(fmt.Sprint(err), fmt.Sprintf("schema version %d and this binary's is %d", version-1, version)) {
		t.Fatalf("demoSeedTools one migration behind = %v, want the schema refusal", err)
	}
	var applied int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM schema_migrations WHERE version = $1`, version).Scan(&applied); err != nil || applied != 0 {
		t.Fatalf("migration %d was applied (%d, %v): demo-seed must never migrate", version, applied, err)
	}
}
