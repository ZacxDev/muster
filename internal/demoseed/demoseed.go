// Package demoseed fills a public DEMO muster with invented content, for app
// store reviewers, testers and screenshots: per-user tasks, agents in running,
// error and pending states, tool-call transcripts, and, on a schedule,
// questions from those agents. No real agent runs; every row is fixture text.
// docs/demo.md is the operator's guide.
//
//	muster server demo-seed reset                 empty the demo content
//	muster server demo-seed ensure                seed every user who has none
//	muster server demo-seed ask -server <url>     a question for every user with none open
//
// 🔴 IT REFUSES ANY DATABASE WHOSE NAME DOES NOT END IN "_demo", AND ANY RUN
// WITHOUT A SEED KEY (MUSTER_DEMO_SEED_KEY). reset truncates every task,
// agent and question on the server, so pointing it at a real deployment by
// accident would empty everyone's board. Check is the guard; there is no
// override flag. It is modelled on e2e/seed (and its "_e2e" guard, e2edb).
//
// 🔴 THE SEEDED AGENTS' TOKENS ARE DERIVED FROM THE SEED KEY (AgentToken), so
// `ask` can recompute each one rather than store it. They are agent
// credentials, so they are never printed; anyone holding the key can act as
// every seeded agent, which is why the key is a secret like any other.
package demoseed

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/users"
)

const (
	// EnvSeedKey is the seed key's environment variable.
	EnvSeedKey = "MUSTER_DEMO_SEED_KEY"
	// DatabaseSuffix is what a demo database's name ends in.
	DatabaseSuffix = "_demo"
	// MinKeyLength is the shortest seed key accepted: the key is what every
	// seeded agent's token is derived from.
	MinKeyLength = 16
)

// Check is nil only when dsn names a database whose name ends in
// DatabaseSuffix, as pgx resolves the name, and key is at least MinKeyLength
// long.
//
// 🔴 IT ASKS PGX WHICH DATABASE THE DSN NAMES, NEVER THE URL'S PATH: pgx
// honours `?dbname=` over the path, and a key=value DSN has no path (the same
// reasoning as e2edb.Check).
func Check(dsn, key string) error {
	if dsn == "" {
		return errors.New("refusing to run: DATABASE_URL is not set")
	}
	cfg, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("refusing to run: DATABASE_URL does not parse: %w", err)
	}
	if !strings.HasSuffix(cfg.Database, DatabaseSuffix) {
		return fmt.Errorf("refusing database %q: demo-seed only touches a database whose name ends in %s "+
			"(it empties every task, agent and question on the server)", cfg.Database, DatabaseSuffix)
	}
	if len(strings.TrimSpace(key)) < MinKeyLength {
		return fmt.Errorf("refusing to run: %s is not set (or is shorter than %d characters); "+
			"it is the secret every seeded agent's token is derived from", EnvSeedKey, MinKeyLength)
	}
	return nil
}

// AgentToken is the token of seeded agent name, owned by user uid: an HMAC of
// both under the seed key, so ensure and ask compute the same value and no
// two agents share one.
func AgentToken(key string, uid int64, name string) string {
	m := hmac.New(sha256.New, []byte(key))
	fmt.Fprintf(m, "muster-demo-agent\x00%d\x00%s", uid, name)
	return "demo_" + hex.EncodeToString(m.Sum(nil))
}

// agentName is a seeded agent's name for user uid: agent names are unique
// across the server, so each user's copy carries the user's id.
func agentName(base string, uid int64) string { return fmt.Sprintf("%s-%d", base, uid) }

// Seeder runs the three subcommands against one database.
type Seeder struct {
	DSN string
	Key string
	Out io.Writer
	// Pool is the application pool (row-level security applies to it).
	Pool *pgxpool.Pool
	// HTTP is ask's client; Rand picks questions; NotifyChance is the
	// probability of a notify_owner push alongside a question.
	HTTP         *http.Client
	Rand         *rand.Rand
	NotifyChance float64
}

// sys is the system scope, for the reads that span every user (which users
// exist, which have content, which have a question open). Writes are never
// made under it: each user's rows are written as that user (asUser).
func sys(ctx context.Context) context.Context { return authz.System(ctx) }

// asUser is user uid acting on their own rows, so row-level security files
// every seeded row under them exactly as their own session would.
func asUser(ctx context.Context, uid int64, role string) context.Context {
	r := authz.RoleMember
	if role == string(authz.RoleAdmin) {
		r = authz.RoleAdmin
	}
	return authz.WithPrincipal(ctx, authz.Principal{UserID: uid, Role: r, Via: authz.ViaSession})
}

// contentTables are the tables reset empties: the demo's CONTENT. CASCADE
// also empties every table that references one of them (comments,
// attachments, transcripts, agent secrets, pins), without this file naming
// them.
//
// 🔴 ACCOUNTS, DEVICES AND PUSH ARE NOT HERE, AND NO TABLE HERE IS REFERENCED
// BY ONE OF THEM: users, user_identities, the GoTrue schema, devices,
// push_subscriptions, push_preferences and the rest stay, so a paired phone
// stays paired across the nightly reset. TestResetKeepsAccountsDevicesAndPush
// pins that against the migrated schema, CASCADE included.
var contentTables = []string{
	"notes", "agents", "agent_retired_names", "attention_asks", "asks", "ask_attempts",
	"recents", "pins", "session_routes", "session_tags", "session_episodes", "session_prs",
	"session_wakes", "send_queue", "fleet_actions", "chief_nudges", "morning_reports",
	"mail_resumes", "host_dispatches", "jobs", "flow_requests", "plugin_messages",
}

// Reset empties the demo content. It runs on its own connection as the
// login role (the database owner), as e2e/seed's truncate does: TRUNCATE
// ignores row-level security, so the application role is not granted it.
func (s *Seeder) Reset(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, s.DSN)
	if err != nil {
		return fmt.Errorf("connect for reset: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `TRUNCATE `+strings.Join(contentTables, ", ")+` CASCADE`); err != nil {
		return fmt.Errorf("truncate: %w", err)
	}
	// The notify_owner pushes' record (Account → Notifications): content too.
	if _, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE action = $1`, users.NotifyAuditAction); err != nil {
		return fmt.Errorf("clear notifications: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	fmt.Fprintln(s.Out, "demo-seed: reset: demo content emptied; users, devices and push subscriptions kept")
	return nil
}

// person is one user ensure or ask acts for.
type person struct {
	id   int64
	role string
}

// Ensure seeds every enabled person who has no demo content (no anchor
// agent). It returns how many it seeded.
func (s *Seeder) Ensure(ctx context.Context) (int, error) {
	rows, err := s.Pool.Query(sys(ctx), `SELECT u.id, u.role FROM users u
		WHERE u.kind = 'person' AND u.disabled_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM agents a WHERE a.owner_id = u.id AND a.name = $1 || '-' || u.id::text)
		ORDER BY u.id`, anchorBase)
	if err != nil {
		return 0, fmt.Errorf("list users: %w", err)
	}
	people, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (person, error) {
		var p person
		return p, r.Scan(&p.id, &p.role)
	})
	if err != nil {
		return 0, fmt.Errorf("list users: %w", err)
	}
	for _, p := range people {
		if err := s.seedUser(ctx, p); err != nil {
			return 0, fmt.Errorf("user %d: %w", p.id, err)
		}
		fmt.Fprintf(s.Out, "demo-seed: ensure: user %d seeded\n", p.id)
	}
	if len(people) == 0 {
		fmt.Fprintln(s.Out, "demo-seed: ensure: every user already has demo content")
	}
	return len(people), nil
}

// seedUser writes one user's board. Anything already there (a task with the
// same title, an agent with the same name) is kept, not duplicated, so a run
// that failed half way is completed by the next; the anchor agent goes last.
func (s *Seeder) seedUser(ctx context.Context, p person) error {
	titles, err := s.strings(sys(ctx), `SELECT title FROM notes WHERE owner_id = $1`, p.id)
	if err != nil {
		return fmt.Errorf("read tasks: %w", err)
	}
	names, err := s.strings(sys(ctx), `SELECT name FROM agents WHERE owner_id = $1`, p.id)
	if err != nil {
		return fmt.Errorf("read agents: %w", err)
	}
	uctx := asUser(ctx, p.id, p.role)

	ns := notes.NewPG(s.Pool)
	taskIDs := make([]int64, len(demoTasks))
	haveTitle := map[string]bool{}
	for _, t := range titles {
		haveTitle[t] = true
	}
	for i, t := range demoTasks {
		if haveTitle[t.title] {
			continue
		}
		n, err := ns.Create(uctx, notes.Note{Title: t.title, Body: t.body, Tags: t.tags, Status: notes.StatusOpen})
		if err != nil {
			return fmt.Errorf("create task %q: %w", t.title, err)
		}
		taskIDs[i] = n.ID
		if t.status != notes.StatusOpen {
			if _, err := ns.SetStatus(uctx, n.ID, t.status); err != nil {
				return fmt.Errorf("task %q status: %w", t.title, err)
			}
		}
	}

	as := agents.NewPG(s.Pool)
	haveName := map[string]bool{}
	for _, n := range names {
		haveName[n] = true
	}
	for _, d := range demoAgents {
		name := agentName(d.base, p.id)
		if haveName[name] {
			continue
		}
		a := agents.Agent{Name: name, Namespace: "agents", DisplayName: d.display, DisplayNameSource: "manual",
			Repo: d.repo, Status: d.status}
		if d.task >= 0 && taskIDs[d.task] != 0 {
			id := taskIDs[d.task]
			a.NoteID = &id
		}
		if d.asker {
			a.HooksToken = AgentToken(s.Key, p.id, name)
		}
		created, err := as.Create(uctx, a)
		if err != nil {
			return fmt.Errorf("create agent %s: %w", name, err)
		}
		switch d.status {
		case "running":
			if err := as.SetKickedOff(uctx, created.ID, true); err != nil {
				return fmt.Errorf("agent %s: %w", name, err)
			}
		case "error":
			if err := as.SetKickoffError(uctx, created.ID, d.kickoffError); err != nil {
				return fmt.Errorf("agent %s: %w", name, err)
			}
			if err := as.UpdateStatus(uctx, created.ID, "error", "", d.kickoffError); err != nil {
				return fmt.Errorf("agent %s: %w", name, err)
			}
		}
		if len(d.transcript) == 0 {
			continue
		}
		sess, err := as.LatestOrCreateSession(uctx, created.ID, created.Name)
		if err != nil {
			return fmt.Errorf("agent %s chat: %w", name, err)
		}
		for _, t := range d.transcript {
			m := agents.ChatMessage{AgentID: created.ID, SessionID: sess.ID, Role: t.role, Kind: t.kind,
				ToolID: t.toolID, ToolName: t.toolName, ToolOK: t.ok, Content: t.content}
			if m.Kind == "" && m.Role == "assistant" {
				m.Kind = "text"
			}
			if _, err := as.AddChatMessage(uctx, m); err != nil {
				return fmt.Errorf("agent %s chat: %w", name, err)
			}
		}
	}
	return nil
}

func (s *Seeder) strings(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// asker is one seeded running agent that may raise a question.
type asker struct {
	uid  int64
	name string
}

// Ask raises one invented question for every user who has a seeded running
// agent and no open question from any agent: attention_ask through the
// server's own POST /mcp, with the agent's token, as a real agent would. Now
// and then (NotifyChance) it also sends a notify_owner push. It returns how
// many questions it raised; a user whose call fails is reported and skipped.
func (s *Seeder) Ask(ctx context.Context, server string) (int, error) {
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	if server == "" {
		return 0, errors.New("ask needs -server: the muster server's in-cluster URL, e.g. http://muster:8105")
	}
	var bases []string
	for _, d := range demoAgents {
		if d.asker {
			bases = append(bases, d.base)
		}
	}
	rows, err := s.Pool.Query(sys(ctx), `SELECT u.id, a.name FROM users u JOIN agents a ON a.owner_id = u.id
		WHERE u.kind = 'person' AND u.disabled_at IS NULL AND a.status = 'running'
		  AND a.name IN (SELECT b || '-' || u.id::text FROM unnest($1::text[]) b)
		  AND NOT EXISTS (SELECT 1 FROM attention_asks q
		                  WHERE q.owner_id = u.id AND q.agent_id IS NOT NULL
		                    AND q.status = 'open' AND q.expires_at > now())
		ORDER BY u.id, a.name`, bases)
	if err != nil {
		return 0, fmt.Errorf("list users to ask: %w", err)
	}
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (asker, error) {
		var a asker
		return a, r.Scan(&a.uid, &a.name)
	})
	if err != nil {
		return 0, fmt.Errorf("list users to ask: %w", err)
	}
	byUser := map[int64][]string{}
	var order []int64
	for _, a := range found {
		if _, ok := byUser[a.uid]; !ok {
			order = append(order, a.uid)
		}
		byUser[a.uid] = append(byUser[a.uid], a.name)
	}
	asked, failed := 0, 0
	for _, uid := range order {
		names := byUser[uid]
		name := names[s.Rand.IntN(len(names))]
		token := AgentToken(s.Key, uid, name)
		q := demoQuestions[s.Rand.IntN(len(demoQuestions))]
		if err := s.callTool(ctx, server, token, "attention_ask", map[string]any{
			"question": q.question, "options": q.options, "context": q.context,
		}); err != nil {
			failed++
			fmt.Fprintf(s.Out, "demo-seed: ask: user %d (%s): %v\n", uid, name, err)
			continue
		}
		asked++
		fmt.Fprintf(s.Out, "demo-seed: ask: user %d asked by %s\n", uid, name)
		if s.NotifyChance > 0 && s.Rand.Float64() < s.NotifyChance {
			n := demoNotices[s.Rand.IntN(len(demoNotices))]
			if err := s.callTool(ctx, server, token, "notify_owner", map[string]any{"title": n.title, "body": n.body}); err != nil {
				fmt.Fprintf(s.Out, "demo-seed: ask: user %d notify: %v\n", uid, err)
			} else {
				fmt.Fprintf(s.Out, "demo-seed: ask: user %d notified by %s\n", uid, name)
			}
		}
	}
	if asked == 0 && failed == 0 {
		fmt.Fprintln(s.Out, "demo-seed: ask: every user already has an open question (or no seeded agent)")
	}
	if failed > 0 {
		return asked, fmt.Errorf("%d of %d questions could not be raised", failed, len(order))
	}
	return asked, nil
}

// callTool is one MCP tools/call on POST <server>/mcp as the agent holding
// token. A refusal (HTTP, JSON-RPC or the tool's own error) is an error; the
// token is never part of one.
func (s *Seeder) callTool(ctx context.Context, server, token, tool string, args map[string]any) error {
	body, err := jsonMarshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server+"/mcp", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%s: read reply: %w", tool, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d: %s", tool, resp.StatusCode, oneLine(raw))
	}
	return toolOutcome(tool, raw)
}

// Main is `muster server demo-seed …`: it returns the process's exit code.
// The guard runs before anything connects.
func Main(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	usage := func() int {
		fmt.Fprintln(stderr, "usage: muster server demo-seed reset\n"+
			"       muster server demo-seed ensure\n"+
			"       muster server demo-seed ask -server <url> [-notify-chance 0.2]\n"+
			"needs DATABASE_URL (a database named …"+DatabaseSuffix+") and "+EnvSeedKey+"; see docs/demo.md")
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	sub := args[0]
	fs := flag.NewFlagSet("demo-seed "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	server := fs.String("server", "", "ask: the muster server's URL, e.g. http://muster:8105")
	chance := fs.Float64("notify-chance", 0.2, "ask: the probability of a notify_owner push with a question")
	switch sub {
	case "reset", "ensure", "ask":
	default:
		return usage()
	}
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return usage()
	}
	if sub != "ask" && (*server != "") {
		return usage()
	}
	dsn, key := getenv("DATABASE_URL"), getenv(EnvSeedKey)
	if err := Check(dsn, key); err != nil {
		fmt.Fprintf(stderr, "demo-seed: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	s := &Seeder{DSN: dsn, Key: strings.TrimSpace(key), Out: stdout,
		HTTP: &http.Client{Timeout: 30 * time.Second}, Rand: rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0)),
		NotifyChance: *chance}
	if sub == "reset" {
		if err := s.Reset(ctx); err != nil {
			fmt.Fprintf(stderr, "demo-seed: reset: %v\n", err)
			return 1
		}
		return 0
	}
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		fmt.Fprintf(stderr, "demo-seed: %v\n", err)
		return 1
	}
	defer pool.Close()
	s.Pool = pool
	if sub == "ensure" {
		_, err = s.Ensure(ctx)
	} else {
		_, err = s.Ask(ctx, *server)
	}
	if err != nil {
		fmt.Fprintf(stderr, "demo-seed: %s: %v\n", sub, err)
		return 1
	}
	return 0
}
