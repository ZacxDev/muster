package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"regexp"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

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
	var out bytes.Buffer
	s.Out = &out
	n, err := s.Ask(ctx)
	done()
	if err != nil || n != 2 {
		t.Fatalf("ask = %d, %v; want users 1 and 7 asked\n%s", n, err, out.String())
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for _, uid := range []int64{1, 7} {
		var id int64
		var life float64
		if err := conn.QueryRow(ctx, `SELECT q.id, extract(epoch FROM q.expires_at - q.created_at) FROM attention_asks q JOIN agents a ON a.id = q.agent_id
			WHERE q.owner_id = $1 AND a.owner_id = $1 AND q.status = 'open'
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
