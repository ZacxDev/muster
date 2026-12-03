package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"strings"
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
// User 1 has no push device and user 7 has one whose push service cannot
// answer, so the assertion is the push sender's own log verdict per owner and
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
		// An allowed push host that does not resolve: user 7's pushes are tried
		// and fail, and the subscription is kept (an unlisted host would be
		// pruned by whichever push came first).
		envPushExtraHosts: "push.example.invalid",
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
	// User 7 has one push subscription, so its push is SENT (to an address
	// that cannot answer: the send fails, and the sender logs that it tried).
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
		if err := conn.QueryRow(ctx, `SELECT q.id FROM attention_asks q JOIN agents a ON a.id = q.agent_id
			WHERE q.owner_id = $1 AND a.owner_id = $1 AND q.status = 'open'
			  AND (a.name = 'docs-sweeper-' || $1::text OR a.name = 'inbox-triage-' || $1::text)
			  AND jsonb_array_length(q.options) BETWEEN 2 AND 3`, uid).Scan(&id); err != nil {
			t.Errorf("user %d: no open question from their own seeded agent: %v", uid, err)
			continue
		}
		// The push sender's own verdict: user 1 has no device; user 7's one
		// subscription was READ and tried (an unreachable push service, so
		// 0 of 1). A sender that could not read the devices (its pool already
		// closed) says "no device is subscribed" for user 7 instead.
		want := fmt.Sprintf("push: dropped tag=attention-ask-%d event=attention owner=1: no device is subscribed", id)
		if uid == 7 {
			want = fmt.Sprintf("push: delivered tag=attention-ask-%d owner=7 to 0/1 device(s)", id)
		}
		if !strings.Contains(logs.String(), want) {
			t.Errorf("user %d: the server's push sender did not log %q for ask %d; log:\n%s", uid, want, id, logs.String())
		}
		var notices int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = $1 AND user_id = $2`, users.NotifyAuditAction, uid).Scan(&notices); err != nil || notices != 1 {
			t.Errorf("user %d: %d notify_owner audit rows (%v), want 1", uid, notices, err)
		}
	}
	if strings.Contains(logs.String(), "web push: ENABLED") {
		t.Errorf("the boot banner leaked into ask's log:\n%s", logs.String())
	}
}
