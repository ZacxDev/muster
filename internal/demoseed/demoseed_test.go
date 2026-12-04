package demoseed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/users"
)

// --- the guard (no database) ---

func TestCheckRefusesAnythingButADemoDatabase(t *testing.T) {
	// pgconn fills an unnamed database from the environment; keep the cases
	// about the DSN alone.
	for _, k := range []string{"PGDATABASE", "PGSERVICE", "PGSERVICEFILE"} {
		t.Setenv(k, "")
	}
	for _, c := range []struct {
		dsn  string
		want string // "" = accepted; else a word the refusal must contain
	}{
		{"postgres://u:p@db/muster_demo", ""},
		{"host=db user=u dbname=shop_demo", ""},
		{"postgres://u:p@db/muster", "ends in _demo"},
		{"postgres://u:p@db/muster_e2e", "ends in _demo"},
		{"postgres://u:p@db/muster_demo_old", "ends in _demo"},
		// pgx connects to the QUERY's database, not the path's.
		{"postgres://u:p@db/x_demo?dbname=muster", "ends in _demo"},
		{"", "DATABASE_URL is not set"},
	} {
		err := Check(c.dsn)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("Check(%q) = %v, want accepted", c.dsn, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("Check(%q) = %v, want a refusal naming %q", c.dsn, err, c.want)
		}
	}
}

// TestMainRefusesANonDemoDatabaseBeforeConnecting: a database not named
// …_demo at an address nothing listens on. The answer must be the name
// refusal, not a connection error (which would mean the guard ran after the
// connect), for every subcommand, and ask builds no tool dispatch.
func TestMainRefusesANonDemoDatabaseBeforeConnecting(t *testing.T) {
	for _, sub := range []string{"reset", "ensure", "ask"} {
		env := map[string]string{"DATABASE_URL": "postgres://u:p@127.0.0.1:1/muster?connect_timeout=1"}
		var out, errOut bytes.Buffer
		rc := Main([]string{sub}, func(k string) string { return env[k] }, &out, &errOut, refuseTools(t))
		if rc != 1 || !strings.Contains(errOut.String(), `refusing database "muster"`) {
			t.Errorf("%s on a non-demo database: rc=%d stderr=%q, want rc=1 and the database refusal", sub, rc, errOut.String())
		}
	}
}

// refuseTools is a ToolsFactory that fails the test if it is ever called:
// the guard must refuse before ask builds anything.
func refuseTools(t *testing.T) ToolsFactory {
	return func(context.Context) (ToolRunner, func(), error) {
		t.Error("the tool dispatch was built before the guard refused")
		return nil, func() {}, nil
	}
}

// --- the database-backed behaviour ---

// demoDSN is a database beside this package's dbtest one whose NAME ends in
// _demo, made once: the guard refuses every other name, in Check and again in
// reset's transaction (current_database()), so the behaviour runs on a
// database named as a demo's is.
func demoDSN(t *testing.T) string {
	t.Helper()
	base := dbtest.DSN(t)
	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse %s: %v", base, err)
	}
	name := strings.TrimPrefix(u.Path, "/")
	name = name[:min(len(name), 58)] + DatabaseSuffix
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		if _, err := conn.Exec(ctx, `CREATE DATABASE "`+name+`" TEMPLATE template0`); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	u.Path = "/" + name
	return u.String()
}

// prepare migrates dsn's database and leaves user 1 (admin), user 2
// (member), user 3 (a team) and user 4 (a disabled member); no tasks,
// agents, questions, devices or audit rows.
func prepare(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(dbtest.AsOperator(ctx), pool, log.New(io.Discard, "", 0)); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// Its own list, not contentTables: a fixture that shared the code's list
	// would hide a mutation of it.
	dbtest.OwnerExec(t, dsn, `TRUNCATE notes, agents, attention_asks, audit_log, devices, push_subscriptions, push_preferences, api_tokens, user_identities CASCADE`)
	dbtest.OwnerExec(t, dsn, `DELETE FROM users WHERE id <> 1`)
	dbtest.OwnerExec(t, dsn, `UPDATE users SET disabled_at = NULL WHERE id = 1`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO users (id, role, kind, display_name, email, disabled_at) OVERRIDING SYSTEM VALUE VALUES
		(2, 'member', 'person', 'Member Two', 'two@example.com', NULL),
		(3, 'member', 'team', 'Team Three', NULL, NULL),
		(4, 'member', 'person', 'Member Four', 'four@example.com', now())`)
	return pool
}

// fixture is prepare on the demo-named database.
func fixture(t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()
	dsn := demoDSN(t)
	return dsn, prepare(t, dsn)
}

func seeder(dsn string, pool *pgxpool.Pool, out io.Writer) *Seeder {
	return &Seeder{DSN: dsn, Out: out, Pool: pool,
		Rand: rand.New(rand.NewPCG(1, 2))}
}

// count is one scope-all count, as the login role.
func count(t *testing.T, dsn, q string, args ...any) int {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	var n int
	if err := conn.QueryRow(ctx, q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// TestMainRefusesANonDemoDatabaseAndTouchesNothing: with a key, against a
// real, seeded database whose name does not end in _demo, reset refuses and
// every row is still there.
func TestMainRefusesANonDemoDatabaseAndTouchesNothing(t *testing.T) {
	dsn := dbtest.DSN(t) // NOT named …_demo
	pool := prepare(t, dsn)
	if _, err := seeder(dsn, pool, io.Discard).Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	before := count(t, dsn, `SELECT count(*) FROM agents`)
	if before == 0 {
		t.Fatal("positive control: the fixture seeded no agents")
	}
	env := map[string]string{"DATABASE_URL": dsn}
	var out, errOut bytes.Buffer
	rc := Main([]string{"reset"}, func(k string) string { return env[k] }, &out, &errOut, refuseTools(t))
	if rc != 1 || !strings.Contains(errOut.String(), "refusing database") || !strings.Contains(errOut.String(), "ends in _demo") {
		t.Fatalf("reset on a non-demo database: rc=%d stderr=%q, want rc=1 and the database refusal", rc, errOut.String())
	}
	if after := count(t, dsn, `SELECT count(*) FROM agents`); after != before {
		t.Fatalf("the refused reset changed the agents: %d -> %d", before, after)
	}
}

func TestResetKeepsAccountsDevicesAndPush(t *testing.T) {
	dsn, pool := fixture(t)
	ctx := context.Background()
	s := seeder(dsn, pool, io.Discard)
	if _, err := s.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	// A paired phone with its push registration, a browser subscription, push
	// preferences, a personal token and a linked identity, for user 2; one
	// notify_owner audit row (content) and one sign-in audit row (not).
	dbtest.OwnerExec(t, dsn, `INSERT INTO devices (owner_id, name, token_sha256, paired_signin_at) VALUES (2, 'Phone', sha256('x'), now())`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO push_subscriptions (owner_id, endpoint, p256dh, auth, kind, device_id)
		SELECT 2, 'https://push.example.test/up/a', 'k', 'a', 'android', id FROM devices WHERE owner_id = 2`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO push_subscriptions (owner_id, endpoint, p256dh, auth) VALUES (2, 'https://push.example.test/b', 'k', 'a')`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO push_preferences (owner_id) VALUES (2)`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO api_tokens (user_id, token_hash) VALUES (2, sha256('t'))`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO user_identities (user_id, issuer, subject, refresh_sealed) VALUES (2, 'https://id.example.test', 'sub-2', '\x00')`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO audit_log (user_id, via, action, object) VALUES (2, 'agent', $1, 'x'), (2, 'session', 'login', 'x')`, users.NotifyAuditAction)
	dbtest.OwnerExec(t, dsn, `INSERT INTO attention_asks (owner_id, agent_id, question, expires_at)
		SELECT 2, id, 'q?', now() + interval '1 hour' FROM agents WHERE name = 'inbox-triage-2'`)

	kept := map[string]string{
		"users":              `SELECT count(*) FROM users`,
		"devices":            `SELECT count(*) FROM devices`,
		"push_subscriptions": `SELECT count(*) FROM push_subscriptions`,
		"push_preferences":   `SELECT count(*) FROM push_preferences`,
		"api_tokens":         `SELECT count(*) FROM api_tokens`,
		"user_identities":    `SELECT count(*) FROM user_identities`,
		"audit_log (other)":  `SELECT count(*) FROM audit_log WHERE action <> '` + users.NotifyAuditAction + `'`,
	}
	emptied := map[string]string{
		"notes":            `SELECT count(*) FROM notes`,
		"agents":           `SELECT count(*) FROM agents`,
		"chat_messages":    `SELECT count(*) FROM chat_messages`,
		"attention_asks":   `SELECT count(*) FROM attention_asks`,
		"audit_log notify": `SELECT count(*) FROM audit_log WHERE action = '` + users.NotifyAuditAction + `'`,
	}
	keptBefore := map[string]int{}
	for k, q := range kept {
		if keptBefore[k] = count(t, dsn, q); keptBefore[k] == 0 {
			t.Fatalf("positive control: %s is empty before the reset", k)
		}
	}
	for k, q := range emptied {
		if count(t, dsn, q) == 0 {
			t.Fatalf("positive control: %s is empty before the reset", k)
		}
	}
	if err := s.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	for k, q := range kept {
		if n := count(t, dsn, q); n != keptBefore[k] {
			t.Errorf("reset changed %s: %d -> %d rows, want it kept", k, keptBefore[k], n)
		}
	}
	for k, q := range emptied {
		if n := count(t, dsn, q); n != 0 {
			t.Errorf("after reset %s has %d rows, want 0", k, n)
		}
	}
	// And the board can be seeded again (agent names are free again).
	if n, err := s.Ensure(ctx); err != nil || n != 2 {
		t.Fatalf("ensure after reset = %d, %v; want 2 users seeded", n, err)
	}
}

// ownerCounts is user uid's task and agent counts.
func ownerCounts(t *testing.T, dsn string, uid int64) (tasks, agentsN int) {
	t.Helper()
	return count(t, dsn, `SELECT count(*) FROM notes WHERE owner_id = $1`, uid),
		count(t, dsn, `SELECT count(*) FROM agents WHERE owner_id = $1`, uid)
}

func TestEnsureSeedsEachPersonOnceAsThatPerson(t *testing.T) {
	dsn, pool := fixture(t)
	ctx := context.Background()
	var out bytes.Buffer
	s := seeder(dsn, pool, &out)
	n, err := s.Ensure(ctx)
	if err != nil || n != 2 {
		t.Fatalf("first ensure = %d, %v; want users 1 and 2 seeded", n, err)
	}
	for _, uid := range []int64{1, 2} {
		if tk, ag := ownerCounts(t, dsn, uid); tk != 5 || ag != 4 {
			t.Errorf("user %d owns %d tasks and %d agents, want 5 and 4", uid, tk, ag)
		}
	}
	// Neither the team nor the disabled member is seeded.
	for _, uid := range []int64{3, 4} {
		if tk, ag := ownerCounts(t, dsn, uid); tk != 0 || ag != 0 {
			t.Errorf("user %d owns %d tasks and %d agents, want none", uid, tk, ag)
		}
	}
	// Row-level security: user 2 sees exactly their own four agents.
	as2 := authz.WithPrincipal(ctx, authz.Principal{UserID: 2, Role: authz.RoleMember, Via: authz.ViaSession})
	list, err := agents.NewPG(pool).List(as2)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range list {
		names = append(names, a.Name)
	}
	if len(list) != 4 || !strings.Contains(strings.Join(names, ","), "docs-sweeper-2") {
		t.Errorf("user 2 sees agents %v, want their own four", names)
	}
	// Every seeded agent is a gateway agent (the kind whose tools the server
	// runs in-process) and none holds a token: nothing outside can act as one.
	if got := count(t, dsn, `SELECT count(*) FROM agents WHERE kind <> 'gateway'`); got != 0 {
		t.Errorf("%d seeded agents are not gateway agents", got)
	}
	if got := count(t, dsn, `SELECT count(*) FROM agents a LEFT JOIN agent_secrets s ON s.agent_id = a.id
		WHERE a.hooks_token <> '' OR coalesce(s.hooks_token, '') <> ''`); got != 0 {
		t.Errorf("%d seeded agents hold a token", got)
	}

	// Idempotent: a second run seeds nobody and changes nothing.
	if n, err := s.Ensure(ctx); err != nil || n != 0 {
		t.Fatalf("second ensure = %d, %v; want nobody seeded", n, err)
	}
	for _, uid := range []int64{1, 2} {
		if tk, ag := ownerCounts(t, dsn, uid); tk != 5 || ag != 4 {
			t.Errorf("after the second ensure user %d owns %d tasks and %d agents, want 5 and 4", uid, tk, ag)
		}
	}

	// A user whose demo content was removed (their anchor agent deleted) is
	// completed, not duplicated: the anchor comes back, nothing else doubles.
	dbtest.OwnerExec(t, dsn, `DELETE FROM agents WHERE name = 'docs-sweeper-1'`)
	if n, err := s.Ensure(ctx); err != nil || n != 1 {
		t.Fatalf("ensure after removing user 1's anchor = %d, %v; want user 1 re-seeded", n, err)
	}
	if tk, ag := ownerCounts(t, dsn, 1); tk != 5 || ag != 4 {
		t.Errorf("after re-seeding user 1 owns %d tasks and %d agents, want 5 and 4", tk, ag)
	}
	if tk, ag := ownerCounts(t, dsn, 2); tk != 5 || ag != 4 {
		t.Errorf("re-seeding user 1 changed user 2: %d tasks and %d agents, want 5 and 4", tk, ag)
	}
}

// toolCall is one call the fake dispatch saw.
type toolCall struct {
	agent string
	owner int64
	tool  string
	args  map[string]any
}

// fakeTools is a ToolRunner recording every call, answering reply (a
// successful ask's result when empty).
func fakeTools(reply string) (ToolRunner, func() []toolCall) {
	var mu sync.Mutex
	var calls []toolCall
	if reply == "" {
		reply = `{"id":7,"status":"pending"}`
	}
	run := func(_ context.Context, a agents.Agent) (func(name, args string) string, bool) {
		return func(name, args string) string {
			var m map[string]any
			_ = json.Unmarshal([]byte(args), &m)
			mu.Lock()
			calls = append(calls, toolCall{agent: a.Name, owner: a.OwnerID, tool: name, args: m})
			mu.Unlock()
			if name == "attention_wait" {
				return `{"status":"answered"}`
			}
			return reply
		}, true
	}
	return run, func() []toolCall { mu.Lock(); defer mu.Unlock(); return append([]toolCall(nil), calls...) }
}

func TestAskOnlyForUsersWithNoOpenQuestion(t *testing.T) {
	dsn, pool := fixture(t)
	ctx := context.Background()
	var out bytes.Buffer
	s := seeder(dsn, pool, &out)
	if _, err := s.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	// User 1 has an open question from one of their agents; user 2 has only
	// an answered one and an open one already past its expiry.
	dbtest.OwnerExec(t, dsn, `INSERT INTO attention_asks (owner_id, agent_id, question, expires_at)
		SELECT 1, id, 'open?', now() + interval '1 hour' FROM agents WHERE name = 'docs-sweeper-1'`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO attention_asks (owner_id, agent_id, question, expires_at, status, answer, answered_by, resolved_at)
		SELECT 2, id, 'answered?', now() + interval '1 hour', 'answered', 'yes', 'operator', now() FROM agents WHERE name = 'docs-sweeper-2'`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO attention_asks (owner_id, agent_id, question, created_at, expires_at)
		SELECT 2, id, 'stale?', now() - interval '2 hours', now() - interval '1 minute' FROM agents WHERE name = 'docs-sweeper-2'`)

	var calls func() []toolCall
	s.Tools, calls = fakeTools("")
	n, err := s.Ask(ctx)
	if err != nil || n != 1 {
		t.Fatalf("ask = %d, %v; want one question (user 2's)", n, err)
	}
	got := calls()
	if len(got) != 1 {
		t.Fatalf("the server saw %d calls, want 1: %+v", len(got), got)
	}
	c := got[0]
	asker := c.agent == "docs-sweeper-2" || c.agent == "inbox-triage-2"
	if c.tool != "attention_ask" || !asker || c.owner != 2 {
		t.Errorf("call = %s as %s (owner %d); want attention_ask as one of user 2's running agents", c.tool, c.agent, c.owner)
	}
	opts, _ := c.args["options"].([]any)
	if q, _ := c.args["question"].(string); q == "" || len(opts) < 2 || len(opts) > 3 {
		t.Errorf("attention_ask arguments = %v, want a question and 2-3 options", c.args)
	}
	// An ignored question expires after 15 minutes, so a later run (every
	// 10 minutes) asks again rather than leaving one stale question forever.
	if to, _ := c.args["timeout_seconds"].(float64); to != 900 {
		t.Errorf("attention_ask timeout_seconds = %v, want 900", c.args["timeout_seconds"])
	}

	// Once user 2's question is open too, nobody is asked.
	dbtest.OwnerExec(t, dsn, `INSERT INTO attention_asks (owner_id, agent_id, question, expires_at)
		SELECT 2, id, 'now open', now() + interval '1 hour' FROM agents WHERE name = 'inbox-triage-2'`)
	if n, err := s.Ask(ctx); err != nil || n != 0 || len(calls()) != 1 {
		t.Fatalf("ask with every question open = %d, %v, %d calls; want nothing sent", n, err, len(calls()))
	}
}

func TestAskSendsANoticeAtChanceOneAndReportsAToolRefusal(t *testing.T) {
	dsn, pool := fixture(t)
	ctx := context.Background()
	s := seeder(dsn, pool, io.Discard)
	if _, err := s.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	dbtest.OwnerExec(t, dsn, `UPDATE users SET disabled_at = now() WHERE id = 1`)
	s.NotifyChance = 1
	var calls func() []toolCall
	s.Tools, calls = fakeTools("")
	if n, err := s.Ask(ctx); err != nil || n != 1 {
		t.Fatalf("ask = %d, %v; want one question", n, err)
	}
	if got := calls(); len(got) != 2 || got[0].tool != "attention_ask" || got[1].tool != "notify_owner" || got[1].agent != got[0].agent {
		t.Fatalf("calls = %+v; want attention_ask then notify_owner from the same agent", got)
	}

	// A tool-level refusal is an error, and names the refusal.
	s.Tools, _ = fakeTools(`{"error":"the question could not be filed"}`)
	s.NotifyChance = 0
	var out bytes.Buffer
	s.Out = &out
	if _, err := s.Ask(ctx); err == nil || !strings.Contains(out.String(), "the question could not be filed") {
		t.Fatalf("ask against a refusing server: err=%v out=%q; want an error naming the refusal", err, out.String())
	}
}

// TestAskSeedsAPersonWithNoBoardFirst: ask runs ensure, so a person invited
// since the last run gets their board and a question in the same run (there
// is no separate ensure schedule).
func TestAskSeedsAPersonWithNoBoardFirst(t *testing.T) {
	dsn, pool := fixture(t)
	ctx := context.Background()
	s := seeder(dsn, pool, io.Discard)
	var calls func() []toolCall
	s.Tools, calls = fakeTools("")
	n, err := s.Ask(ctx)
	if err != nil || n != 2 {
		t.Fatalf("ask on an unseeded database = %d, %v; want users 1 and 2 seeded and asked", n, err)
	}
	for _, uid := range []int64{1, 2} {
		if tk, ag := ownerCounts(t, dsn, uid); tk != 5 || ag != 4 {
			t.Errorf("after ask user %d owns %d tasks and %d agents, want 5 and 4", uid, tk, ag)
		}
	}
	if got := calls(); len(got) != 2 || got[0].owner != 1 || got[1].owner != 2 {
		t.Errorf("calls = %+v; want one attention_ask each for users 1 and 2", got)
	}
}

// TestResetRefusesAConnectedNonDemoDatabaseInsideItsTransaction: the guard's
// second half. Reset called directly (Main's Check bypassed) on a database
// not named …_demo refuses, from inside its transaction, and empties nothing.
func TestResetRefusesAConnectedNonDemoDatabaseInsideItsTransaction(t *testing.T) {
	dsn := dbtest.DSN(t)
	pool := prepare(t, dsn)
	ctx := context.Background()
	if _, err := seeder(dsn, pool, io.Discard).Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	before := count(t, dsn, `SELECT count(*) FROM agents`)
	err := seeder(dsn, pool, io.Discard).Reset(ctx)
	if err == nil || !strings.Contains(err.Error(), "does not end in _demo") {
		t.Fatalf("Reset on a non-demo database = %v, want the current_database() refusal", err)
	}
	if after := count(t, dsn, `SELECT count(*) FROM agents`); after != before || before == 0 {
		t.Fatalf("the refused reset changed the agents: %d -> %d", before, after)
	}
}

// TestMainRefusesASchemaThatIsNotThisBinarys: demo-seed never migrates. On a
// demo database one migration behind this binary, every subcommand refuses
// before writing, and the schema is left as it was.
func TestMainRefusesASchemaThatIsNotThisBinarys(t *testing.T) {
	dsn, _ := fixture(t)
	var version int
	var name string
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if err := conn.QueryRow(ctx, `SELECT version, name FROM schema_migrations ORDER BY version DESC LIMIT 1`).Scan(&version, &name); err != nil {
		t.Fatal(err)
	}
	dbtest.OwnerExec(t, dsn, `DELETE FROM schema_migrations WHERE version = $1`, version)
	t.Cleanup(func() {
		dbtest.OwnerExec(t, dsn, `INSERT INTO schema_migrations (version, name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, version, name)
	})
	env := map[string]string{"DATABASE_URL": dsn}
	for _, sub := range []string{"reset", "ensure", "ask"} {
		var out, errOut bytes.Buffer
		rc := Main([]string{sub}, func(k string) string { return env[k] }, &out, &errOut, refuseTools(t))
		if rc != 1 || !strings.Contains(errOut.String(), fmt.Sprintf("schema version %d and this binary's is %d", version-1, version)) {
			t.Errorf("%s one migration behind: rc=%d stderr=%q, want rc=1 and the schema refusal", sub, rc, errOut.String())
		}
	}
	if got := count(t, dsn, `SELECT count(*) FROM schema_migrations WHERE version = $1`, version); got != 0 {
		t.Errorf("demo-seed applied migration %d", version)
	}
	if got := count(t, dsn, `SELECT count(*) FROM agents`); got != 0 {
		t.Errorf("a refused run wrote %d agents", got)
	}
}

// TestEnsureContinuesPastAUserItCannotSeed: one person's failure is reported,
// the others are still seeded, and the run fails at the end.
func TestEnsureContinuesPastAUserItCannotSeed(t *testing.T) {
	dsn, pool := fixture(t)
	// User 1's notes-tidy-1 cannot be created: the name is taken (agent names
	// are unique server-wide) by an agent of user 2's.
	dbtest.OwnerExec(t, dsn, `INSERT INTO agents (owner_id, name, namespace, status) VALUES (2, 'notes-tidy-1', 'agents', 'pending')`)
	var out bytes.Buffer
	n, err := seeder(dsn, pool, &out).Ensure(context.Background())
	if err == nil || n != 1 {
		t.Fatalf("ensure = %d, %v; want user 2 seeded and an error for user 1", n, err)
	}
	if !strings.Contains(out.String(), "demo-seed: ensure: user 1:") || !strings.Contains(out.String(), "demo-seed: ensure: user 2 seeded") {
		t.Errorf("ensure's report = %q; want user 1's failure and user 2 seeded", out.String())
	}
	if _, ag := ownerCounts(t, dsn, 2); ag != 5 {
		t.Errorf("user 2 owns %d agents, want their 4 plus the blocker", ag)
	}
	// ask, whose ensure fails the same way, still asks everyone it can
	// (user 1's running agents were created before the failure) and fails at
	// the end.
	s := seeder(dsn, pool, io.Discard)
	s.Tools, _ = fakeTools("")
	if n, err := s.Ask(context.Background()); err == nil || n != 2 {
		t.Errorf("ask after a failing ensure = %d, %v; want users 1 and 2 asked and an error", n, err)
	}
}

// TestAskWatchesEveryOpenDemoQuestionAsItsAgent: with Watch, every open demo
// question (one left by an earlier run included) is waited on by the agent
// that asked it, until it is answered; an expired one is not.
func TestAskWatchesEveryOpenDemoQuestionAsItsAgent(t *testing.T) {
	dsn, pool := fixture(t)
	ctx := context.Background()
	s := seeder(dsn, pool, io.Discard)
	if _, err := s.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	// Raised five minutes ago, by an earlier run: this run must watch them too.
	dbtest.OwnerExec(t, dsn, `INSERT INTO attention_asks (owner_id, agent_id, question, created_at, expires_at)
		SELECT owner_id, id, 'open?', now() - interval '5 minutes', now() + interval '10 minutes' FROM agents WHERE name IN ('docs-sweeper-1', 'inbox-triage-2')`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO attention_asks (owner_id, agent_id, question, created_at, expires_at)
		SELECT 2, id, 'stale?', now() - interval '1 hour', now() - interval '1 minute' FROM agents WHERE name = 'docs-sweeper-2'`)
	var calls func() []toolCall
	s.Tools, calls = fakeTools("")
	s.Watch = true
	if _, err := s.Ask(ctx); err != nil {
		t.Fatal(err)
	}
	waits := map[string]float64{}
	for _, c := range calls() {
		if c.tool == "attention_wait" {
			id, _ := c.args["id"].(float64)
			waits[c.agent] = id
		}
	}
	want := map[string]float64{}
	for _, name := range []string{"docs-sweeper-1", "inbox-triage-2"} {
		want[name] = float64(count(t, dsn, `SELECT q.id::int FROM attention_asks q JOIN agents a ON a.id = q.agent_id WHERE a.name = $1 AND q.status = 'open' AND q.expires_at > now()`, name))
	}
	if len(waits) != 2 || waits["docs-sweeper-1"] != want["docs-sweeper-1"] || waits["inbox-triage-2"] != want["inbox-triage-2"] {
		t.Errorf("attention_wait calls by agent = %v, want %v", waits, want)
	}
}
