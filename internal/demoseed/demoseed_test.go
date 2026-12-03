package demoseed

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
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

const testKey = "a-test-seed-key-of-some-length"

// --- the guard (no database) ---

func TestCheckRefusesAnythingButADemoDatabaseWithAKey(t *testing.T) {
	// pgconn fills an unnamed database from the environment; keep the cases
	// about the DSN alone.
	for _, k := range []string{"PGDATABASE", "PGSERVICE", "PGSERVICEFILE"} {
		t.Setenv(k, "")
	}
	for _, c := range []struct {
		dsn, key string
		want     string // "" = accepted; else a word the refusal must contain
	}{
		{"postgres://u:p@db/muster_demo", testKey, ""},
		{"host=db user=u dbname=shop_demo", testKey, ""},
		{"postgres://u:p@db/muster", testKey, "ends in _demo"},
		{"postgres://u:p@db/muster_e2e", testKey, "ends in _demo"},
		{"postgres://u:p@db/muster_demo_old", testKey, "ends in _demo"},
		// pgx connects to the QUERY's database, not the path's.
		{"postgres://u:p@db/x_demo?dbname=muster", testKey, "ends in _demo"},
		{"", testKey, "DATABASE_URL is not set"},
		{"postgres://u:p@db/muster_demo", "", EnvSeedKey + " is not set"},
		{"postgres://u:p@db/muster_demo", "   ", EnvSeedKey + " is not set"},
		{"postgres://u:p@db/muster_demo", "short", EnvSeedKey + " is not set"},
	} {
		err := Check(c.dsn, c.key)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("Check(%q, key %d chars) = %v, want accepted", c.dsn, len(c.key), err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("Check(%q, key %d chars) = %v, want a refusal naming %q", c.dsn, len(c.key), err, c.want)
		}
	}
}

// TestMainRefusesWithoutAKeyBeforeConnecting: a _demo database at an address
// nothing listens on, and no key. The answer must be the key refusal — not a
// connection error, which would mean the guard ran after the connect.
func TestMainRefusesWithoutAKeyBeforeConnecting(t *testing.T) {
	for _, sub := range []string{"reset", "ensure", "ask"} {
		env := map[string]string{"DATABASE_URL": "postgres://u:p@127.0.0.1:1/muster_demo?connect_timeout=1"}
		var out, errOut bytes.Buffer
		args := []string{sub}
		if sub == "ask" {
			args = append(args, "-server", "http://127.0.0.1:1")
		}
		rc := Main(args, func(k string) string { return env[k] }, &out, &errOut)
		if rc != 1 || !strings.Contains(errOut.String(), "refusing to run: "+EnvSeedKey+" is not set") {
			t.Errorf("%s with no key: rc=%d stderr=%q, want rc=1 and the key refusal", sub, rc, errOut.String())
		}
	}
}

// TestAgentTokenIsPerKeyUserAndAgent: ask recomputes the token ensure stored,
// so the derivation must be a pure function of the three, and no two of
// them may share a token.
func TestAgentTokenIsPerKeyUserAndAgent(t *testing.T) {
	base := AgentToken(testKey, 2, "docs-sweeper-2")
	if base != AgentToken(testKey, 2, "docs-sweeper-2") {
		t.Fatal("AgentToken is not deterministic")
	}
	if !strings.HasPrefix(base, "demo_") || len(base) != len("demo_")+64 {
		t.Errorf("AgentToken = %d chars, want demo_ + 64 hex", len(base))
	}
	for _, other := range []string{
		AgentToken(testKey+"x", 2, "docs-sweeper-2"),
		AgentToken(testKey, 3, "docs-sweeper-2"),
		AgentToken(testKey, 2, "inbox-triage-2"),
		// The same characters split differently between user and name.
		AgentToken(testKey, 22, "docs-sweeper-"),
	} {
		if other == base {
			t.Errorf("two different (key, user, agent) triples share a token")
		}
	}
}

// --- the database-backed behaviour ---

// fixture is a migrated database with: user 1 (admin), user 2 (member), user
// 3 (a team) and user 4 (a disabled member); no tasks, agents, questions,
// devices or audit rows.
func fixture(t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()
	dsn := dbtest.DSN(t)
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
	return dsn, pool
}

func seeder(dsn string, pool *pgxpool.Pool, out io.Writer) *Seeder {
	return &Seeder{DSN: dsn, Key: testKey, Out: out, Pool: pool, HTTP: http.DefaultClient,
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
	dsn, pool := fixture(t)
	if _, err := seeder(dsn, pool, io.Discard).Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	before := count(t, dsn, `SELECT count(*) FROM agents`)
	if before == 0 {
		t.Fatal("positive control: the fixture seeded no agents")
	}
	env := map[string]string{"DATABASE_URL": dsn, EnvSeedKey: testKey}
	var out, errOut bytes.Buffer
	rc := Main([]string{"reset"}, func(k string) string { return env[k] }, &out, &errOut)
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
		"agent_secrets":    `SELECT count(*) FROM agent_secrets`,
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
	// The askers' tokens are the derived ones; the others have none.
	for _, c := range []struct {
		name  string
		token string
	}{
		{"docs-sweeper-2", AgentToken(testKey, 2, "docs-sweeper-2")},
		{"inbox-triage-1", AgentToken(testKey, 1, "inbox-triage-1")},
	} {
		if got := count(t, dsn, `SELECT count(*) FROM agent_secrets s JOIN agents a ON a.id = s.agent_id WHERE a.name = $1 AND s.hooks_token = $2`, c.name, c.token); got != 1 {
			t.Errorf("%s: the stored token is not AgentToken(key, owner, name)", c.name)
		}
	}
	if got := count(t, dsn, `SELECT count(*) FROM agent_secrets s JOIN agents a ON a.id = s.agent_id WHERE a.name LIKE 'release-helper-%' AND s.hooks_token <> ''`); got != 0 {
		t.Errorf("a non-asking agent got a token")
	}
	if strings.Contains(out.String(), "demo_") {
		t.Errorf("ensure printed a token: %q", out.String())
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

// mcpCall is one request the fake server saw.
type mcpCall struct {
	path, token, tool string
	args              map[string]any
}

// fakeMCP answers every tools/call with a tool result, or with reply when set.
func fakeMCP(t *testing.T, reply string) (*httptest.Server, func() []mcpCall) {
	var mu sync.Mutex
	var calls []mcpCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		calls = append(calls, mcpCall{path: r.URL.Path, token: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
			tool: req.Params.Name, args: req.Params.Arguments})
		mu.Unlock()
		if reply == "" {
			reply = `{"id":7,"status":"pending"}`
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1,
			"result": map[string]any{"content": []map[string]any{{"type": "text", "text": reply}}}})
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []mcpCall { mu.Lock(); defer mu.Unlock(); return append([]mcpCall(nil), calls...) }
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

	srv, calls := fakeMCP(t, "")
	n, err := s.Ask(ctx, srv.URL+"/")
	if err != nil || n != 1 {
		t.Fatalf("ask = %d, %v; want one question (user 2's)", n, err)
	}
	got := calls()
	if len(got) != 1 {
		t.Fatalf("the server saw %d calls, want 1: %+v", len(got), got)
	}
	c := got[0]
	okToken := c.token == AgentToken(testKey, 2, "docs-sweeper-2") || c.token == AgentToken(testKey, 2, "inbox-triage-2")
	if c.path != "/mcp" || c.tool != "attention_ask" || !okToken {
		t.Errorf("call = path %q tool %q (token one of user 2's askers: %v); want POST /mcp attention_ask as user 2's agent", c.path, c.tool, okToken)
	}
	opts, _ := c.args["options"].([]any)
	if q, _ := c.args["question"].(string); q == "" || len(opts) < 2 || len(opts) > 3 {
		t.Errorf("attention_ask arguments = %v, want a question and 2-3 options", c.args)
	}
	if strings.Contains(out.String(), c.token) {
		t.Errorf("ask printed the agent's token: %q", out.String())
	}

	// Once user 2's question is open too, nobody is asked.
	dbtest.OwnerExec(t, dsn, `INSERT INTO attention_asks (owner_id, agent_id, question, expires_at)
		SELECT 2, id, 'now open', now() + interval '1 hour' FROM agents WHERE name = 'inbox-triage-2'`)
	if n, err := s.Ask(ctx, srv.URL); err != nil || n != 0 || len(calls()) != 1 {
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
	srv, calls := fakeMCP(t, "")
	if n, err := s.Ask(ctx, srv.URL); err != nil || n != 1 {
		t.Fatalf("ask = %d, %v; want one question", n, err)
	}
	if got := calls(); len(got) != 2 || got[0].tool != "attention_ask" || got[1].tool != "notify_owner" || got[1].token != got[0].token {
		t.Fatalf("calls = %+v; want attention_ask then notify_owner from the same agent", got)
	}

	// A tool-level refusal is an error, named, and the token is not in it.
	bad, _ := fakeMCP(t, `{"error":"the question could not be filed"}`)
	s.NotifyChance = 0
	var out bytes.Buffer
	s.Out = &out
	if _, err := s.Ask(ctx, bad.URL); err == nil || !strings.Contains(out.String(), "the question could not be filed") {
		t.Fatalf("ask against a refusing server: err=%v out=%q; want an error naming the refusal", err, out.String())
	}
	if strings.Contains(out.String(), "demo_") {
		t.Errorf("a refusal printed a token: %q", out.String())
	}
}
