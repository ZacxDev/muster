// Package demoseed fills a public DEMO muster with invented content, for app
// store reviewers, testers and screenshots: per-user tasks, agents in running,
// error and pending states, tool-call transcripts, and, on a schedule,
// questions from those agents. No real agent runs; every row is fixture text.
// docs/demo.md is the operator's guide.
//
//	muster server demo-seed reset                 empty the demo content
//	muster server demo-seed ensure                seed every user who has none
//	muster server demo-seed ask                   ensure, then a question for every user with none open
//
// 🔴 IT REFUSES ANY DATABASE WHOSE NAME DOES NOT END IN "_demo". reset
// truncates every task, agent and question on the server, so pointing it at a
// real deployment by accident would empty everyone's board. Check is the
// guard; there is no override flag. It is modelled on e2e/seed (and its "_e2e"
// guard, e2edb).
//
// 🔴 THE SEEDED AGENTS HOLD NO TOKEN, SO NOTHING OUTSIDE CAN ACT AS THEM. ask
// raises their questions IN-PROCESS: it builds the server's own application
// from the server's configuration (internal/cmd/server, demoSeedTools) and runs
// attention_ask and notify_owner through the same tool dispatch a gateway
// agent's turn uses (api.Server.KickoffTurnTools), so the Attention item and
// the push go through muster's real code and its own VAPID keys. The agent
// door (POST /mcp), and with it the connector store, is not needed.
package demoseed

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"sync"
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
	// DatabaseSuffix is what a demo database's name ends in.
	DatabaseSuffix = "_demo"
	// askTimeoutSeconds is how long a demo question stays open: an ignored
	// one expires, so a later ask run (every 10 minutes) raises a new one.
	// One open question per person at most: ask skips anyone with one.
	askTimeoutSeconds = 900
)

// Check is nil only when dsn names a database whose name ends in
// DatabaseSuffix, as pgx resolves the name.
//
// 🔴 IT ASKS PGX WHICH DATABASE THE DSN NAMES, NEVER THE URL'S PATH: pgx
// honours `?dbname=` over the path, and a key=value DSN has no path (the same
// reasoning as e2edb.Check).
func Check(dsn string) error {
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
	return nil
}

// checkConnected is the guard's second half: the database the connection is
// actually on (current_database()) ends in DatabaseSuffix. Check reads the
// DSN; this reads the server, inside the transaction or before the writes it
// protects.
func checkConnected(row pgx.Row) error {
	var name string
	if err := row.Scan(&name); err != nil {
		return fmt.Errorf("read current_database(): %w", err)
	}
	if !strings.HasSuffix(name, DatabaseSuffix) {
		return fmt.Errorf("refusing database %q: connected to a database whose name does not end in %s", name, DatabaseSuffix)
	}
	return nil
}

// agentName is a seeded agent's name for user uid: agent names are unique
// across the server, so each user's copy carries the user's id.
func agentName(base string, uid int64) string { return fmt.Sprintf("%s-%d", base, uid) }

// Seeder runs the three subcommands against one database.
type Seeder struct {
	DSN string
	Out io.Writer
	// Pool is the application pool (row-level security applies to it).
	Pool *pgxpool.Pool
	// Tools is ask's in-process tool dispatch (ToolRunner); Rand picks
	// questions; NotifyChance is the probability of a notify_owner push
	// alongside a question.
	Tools        ToolRunner
	Rand         *rand.Rand
	NotifyChance float64
	// Watch: after raising questions, ask keeps every open demo question's
	// agent waiting for its answer (attention_wait) until it is answered or
	// expires, so an answer is READ by the agent and never left queued for a
	// delivery this server cannot make (no agent gateway). Main sets it.
	Watch bool

	outMu sync.Mutex
}

// ToolRunner is the server's own tool dispatch for agent a: the function that
// runs one of a's muster tools in-process, acting as a's owner, or ok false
// when the server runs no tools for a. internal/cmd/server builds it from
// api.Server.KickoffTurnTools, the path a gateway agent's turn takes.
type ToolRunner func(ctx context.Context, a agents.Agent) (dispatch func(name, args string) string, ok bool)

// ToolsFactory builds a ToolRunner from the server's configuration, and the
// cleanup that waits for its pushes and closes what it opened. Main calls it
// for ask only, after the guard.
type ToolsFactory func(ctx context.Context) (ToolRunner, func(), error)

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
	if err := checkConnected(tx.QueryRow(ctx, `SELECT current_database()`)); err != nil {
		return err
	}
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
	// Enabled persons only (the EnabledPersonIDs filter): a team owns no demo
	// board, and a disabled account is not seeded.
	rows, err := s.Pool.Query(sys(ctx), `SELECT u.id, u.role FROM users u
		WHERE u.id IN (`+users.EnabledPersonIDs+`)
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
	seeded, failed := 0, 0
	for _, p := range people {
		// One person's failure is reported and the rest are still seeded;
		// the run fails at the end.
		if err := s.seedUser(ctx, p); err != nil {
			failed++
			fmt.Fprintf(s.Out, "demo-seed: ensure: user %d: %v\n", p.id, err)
			continue
		}
		seeded++
		fmt.Fprintf(s.Out, "demo-seed: ensure: user %d seeded\n", p.id)
	}
	if len(people) == 0 {
		fmt.Fprintln(s.Out, "demo-seed: ensure: every user already has demo content")
	}
	if failed > 0 {
		return seeded, fmt.Errorf("%d of %d users could not be seeded", failed, len(people))
	}
	return seeded, nil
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
		// A GATEWAY agent: the kind whose tools the server runs in-process
		// (ask). It holds no token; no pod or runtime ever exists for it.
		a := agents.Agent{Name: name, Namespace: "agents", DisplayName: d.display, DisplayNameSource: "manual",
			Repo: d.repo, Status: d.status, Kind: agents.KindGateway}
		if d.task >= 0 && taskIDs[d.task] != 0 {
			id := taskIDs[d.task]
			a.NoteID = &id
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

// Ask first runs Ensure (so a person invited since the last run gets a board),
// then raises one invented question for every person who has a seeded running
// agent and no open question from any agent: attention_ask, run IN-PROCESS as
// one of those agents through the server's own tool dispatch (Tools), so the
// Attention item, its push and its log line are exactly a real agent's. Now and
// then (NotifyChance) the same agent also sends a notify_owner push. It returns
// how many questions it raised; a person whose call fails is reported and
// skipped.
func (s *Seeder) Ask(ctx context.Context) (int, error) {
	if s.Tools == nil {
		return 0, errors.New("ask needs the server's tool dispatch, and none was given")
	}
	_, ensureErr := s.Ensure(ctx)
	// Enabled persons only, as ensure.
	rows, err := s.Pool.Query(sys(ctx), `SELECT u.id, u.role, a.name FROM users u JOIN agents a ON a.owner_id = u.id
		WHERE u.id IN (`+users.EnabledPersonIDs+`) AND a.status = 'running'
		  AND a.name IN (SELECT b || '-' || u.id::text FROM unnest($1::text[]) b)
		  AND NOT EXISTS (SELECT 1 FROM attention_asks q
		                  WHERE q.owner_id = u.id AND q.agent_id IS NOT NULL
		                    AND q.status = 'open' AND q.expires_at > now())
		ORDER BY u.id, a.name`, askerBases())
	if err != nil {
		return 0, fmt.Errorf("list users to ask: %w", err)
	}
	type asker struct {
		p    person
		name string
	}
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (asker, error) {
		var a asker
		return a, r.Scan(&a.p.id, &a.p.role, &a.name)
	})
	if err != nil {
		return 0, fmt.Errorf("list users to ask: %w", err)
	}
	byUser := map[int64][]asker{}
	var order []int64
	for _, a := range found {
		if _, ok := byUser[a.p.id]; !ok {
			order = append(order, a.p.id)
		}
		byUser[a.p.id] = append(byUser[a.p.id], a)
	}
	as := agents.NewPG(s.Pool)
	asked, failed := 0, 0
	for _, uid := range order {
		pick := byUser[uid][s.Rand.IntN(len(byUser[uid]))]
		err := func() error {
			ag, err := as.GetByName(asUser(ctx, pick.p.id, pick.p.role), pick.name)
			if err != nil {
				return fmt.Errorf("read agent: %w", err)
			}
			dispatch, ok := s.Tools(ctx, ag)
			if !ok {
				return errors.New("the server runs no tools for this agent (not a gateway agent, or no owner)")
			}
			q := demoQuestions[s.Rand.IntN(len(demoQuestions))]
			if err := callTool(dispatch, "attention_ask", map[string]any{
				"question": q.question, "options": q.options, "context": q.context,
				"timeout_seconds": askTimeoutSeconds,
			}); err != nil {
				return err
			}
			fmt.Fprintf(s.Out, "demo-seed: ask: user %d asked by %s\n", uid, pick.name)
			if s.NotifyChance > 0 && s.Rand.Float64() < s.NotifyChance {
				n := demoNotices[s.Rand.IntN(len(demoNotices))]
				if err := callTool(dispatch, "notify_owner", map[string]any{"title": n.title, "body": n.body}); err != nil {
					fmt.Fprintf(s.Out, "demo-seed: ask: user %d notify: %v\n", uid, err)
				} else {
					fmt.Fprintf(s.Out, "demo-seed: ask: user %d notified by %s\n", uid, pick.name)
				}
			}
			return nil
		}()
		if err != nil {
			failed++
			fmt.Fprintf(s.Out, "demo-seed: ask: user %d (%s): %v\n", uid, pick.name, err)
			continue
		}
		asked++
	}
	if asked == 0 && failed == 0 {
		fmt.Fprintln(s.Out, "demo-seed: ask: every user already has an open question (or no seeded agent)")
	}
	if s.Watch {
		s.watch(ctx)
	}
	var errs []error
	if ensureErr != nil {
		errs = append(errs, fmt.Errorf("ensure: %w", ensureErr))
	}
	if failed > 0 {
		errs = append(errs, fmt.Errorf("%d of %d questions could not be raised", failed, len(order)))
	}
	return asked, errors.Join(errs...)
}

// watch keeps the asking agent of every open demo question waiting for its
// answer (attention_wait, in-process, as that agent) until the question is
// answered, cancelled or past its expiry, or ctx ends. A demo question that
// is ALREADY answered but whose answer nobody has read yet (its delivery is
// still in a state attention_wait's MarkWaited takes) is waited on too: that
// attention_wait returns at once and reads it.
//
// 🔴 WHY: an agent's answered question is queued for delivery into the agent's
// session, and a demo server has no agent gateway, so the server would mark
// it "Not delivered: … no agent gateway" on the Asks page. An asker blocked in
// attention_wait reads the answer first (the server waits
// attentionDeliveryGrace before it delivers, for exactly such a waiter, in
// any process), records it read (delivery "waited") and the page says the
// agent read it. It is the real mechanism, with nothing hidden.
//
// 🔴 WHY THE ANSWERED ONES TOO: the owner can answer between ask raising a
// question and this listing it — a fast owner on the Asks page, or a test
// answering as soon as the question is open. Listing only open questions
// then starts no waiter for it, nobody reads the answer, and its delivery
// stays "queued" for the server to fail. Reading an answer that landed first
// is exactly what a real agent's attention_wait does.
func (s *Seeder) watch(ctx context.Context) {
	rows, err := s.Pool.Query(sys(ctx), `SELECT q.id, q.owner_id, u.role, a.name, q.expires_at
		FROM attention_asks q JOIN agents a ON a.id = q.agent_id JOIN users u ON u.id = q.owner_id
		WHERE (q.status = 'open'
		       OR (q.status = 'answered' AND q.delivery IN ('queued', 'pull', 'delivering', 'unconfirmed')))
		  AND q.expires_at > now() AND u.id IN (`+users.EnabledPersonIDs+`)
		  AND a.name IN (SELECT b || '-' || q.owner_id::text FROM unnest($1::text[]) b)
		ORDER BY q.id`, askerBases())
	if err != nil {
		s.printf("demo-seed: ask: list open questions to watch: %v\n", err)
		return
	}
	type open struct {
		id      int64
		p       person
		name    string
		expires time.Time
	}
	qs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (open, error) {
		var o open
		return o, r.Scan(&o.id, &o.p.id, &o.p.role, &o.name, &o.expires)
	})
	if err != nil {
		s.printf("demo-seed: ask: list open questions to watch: %v\n", err)
		return
	}
	as := agents.NewPG(s.Pool)
	var wg sync.WaitGroup
	for _, q := range qs {
		ag, err := as.GetByName(asUser(ctx, q.p.id, q.p.role), q.name)
		if err != nil {
			s.printf("demo-seed: ask: watch question %d: read agent: %v\n", q.id, err)
			continue
		}
		dispatch, ok := s.Tools(ctx, ag)
		if !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			qctx, cancel := context.WithDeadline(ctx, q.expires.Add(5*time.Second))
			defer cancel()
			s.printf("demo-seed: ask: %s waits for question %d (user %d)\n", q.name, q.id, q.p.id)
			for qctx.Err() == nil {
				wait := int(min(time.Until(q.expires)+5*time.Second, 5*time.Minute) / time.Second)
				if wait < 1 {
					return
				}
				b, _ := json.Marshal(map[string]any{"id": q.id, "wait_seconds": wait})
				var res struct {
					Status string `json:"status"`
					Error  string `json:"error"`
				}
				if err := json.Unmarshal([]byte(dispatch("attention_wait", string(b))), &res); err != nil || res.Error != "" {
					s.printf("demo-seed: ask: question %d: attention_wait: %s\n", q.id, firstNonEmpty(res.Error, fmt.Sprint(err)))
					return
				}
				if res.Status != "pending" {
					s.printf("demo-seed: ask: question %d (user %d): %s\n", q.id, q.p.id, res.Status)
					return
				}
			}
		}()
	}
	wg.Wait()
}

// printf writes one report line; the watchers write from their goroutines.
func (s *Seeder) printf(format string, args ...any) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	fmt.Fprintf(s.Out, format, args...)
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// askerBases are the seeded agents that ask, by base name.
func askerBases() []string {
	var bases []string
	for _, d := range demoAgents {
		if d.asker {
			bases = append(bases, d.base)
		}
	}
	return bases
}

// callTool runs one tool call through dispatch: an error when the result is
// muster's tool-result spelling of a refusal ({"error": …}).
func callTool(dispatch func(name, args string) string, tool string, args map[string]any) error {
	b, err := json.Marshal(args)
	if err != nil {
		return err
	}
	out := dispatch(tool, string(b))
	var res struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return fmt.Errorf("%s: not a tool result: %.200s", tool, out)
	}
	if res.Error != "" {
		return fmt.Errorf("%s: %s", tool, res.Error)
	}
	return nil
}

// Main is `muster server demo-seed …`: it returns the process's exit code.
// The guard runs before anything connects.
//
// tools builds ask's in-process tool dispatch from the server's configuration
// (internal/cmd/server passes it); it is called only for ask.
func Main(args []string, getenv func(string) string, stdout, stderr io.Writer, tools ToolsFactory) int {
	usage := func() int {
		fmt.Fprintln(stderr, "usage: muster server demo-seed reset\n"+
			"       muster server demo-seed ensure\n"+
			"       muster server demo-seed ask [-notify-chance 0.2]\n"+
			"needs DATABASE_URL (a database named …"+DatabaseSuffix+"); ask also needs the "+
			"server's own configuration (its VAPID keys for the push); see docs/demo.md")
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	sub := args[0]
	fs := flag.NewFlagSet("demo-seed "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	chance := fs.Float64("notify-chance", 0.2, "ask: the probability of a notify_owner push with a question")
	switch sub {
	case "reset", "ensure", "ask":
	default:
		return usage()
	}
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return usage()
	}
	dsn := getenv("DATABASE_URL")
	if err := Check(dsn); err != nil {
		fmt.Fprintf(stderr, "demo-seed: %v\n", err)
		return 1
	}
	// ask lives as long as its questions do (it waits for their answers).
	budget := 5 * time.Minute
	if sub == "ask" {
		budget += askTimeoutSeconds * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	s := &Seeder{DSN: dsn, Out: stdout,
		Rand:         rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0)),
		NotifyChance: *chance, Watch: true}
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		fmt.Fprintf(stderr, "demo-seed: %v\n", err)
		return 1
	}
	defer pool.Close()
	s.Pool = pool
	// Before any write: the database actually connected to is a demo one,
	// and its schema is exactly this binary's. demo-seed never migrates: the
	// running server owns the schema.
	if err := checkConnected(pool.QueryRow(sys(ctx), `SELECT current_database()`)); err != nil {
		fmt.Fprintf(stderr, "demo-seed: %v\n", err)
		return 1
	}
	if err := db.CheckCurrent(ctx, pool); err != nil {
		fmt.Fprintf(stderr, "demo-seed: %v\n", err)
		return 1
	}
	switch sub {
	case "reset":
		err = s.Reset(ctx)
	case "ensure":
		_, err = s.Ensure(ctx)
	default:
		var done func()
		if tools == nil {
			err = errors.New("this build has no in-process tool dispatch for ask")
		} else if s.Tools, done, err = tools(ctx); err == nil {
			_, err = s.Ask(ctx)
			done()
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "demo-seed: %s: %v\n", sub, err)
		return 1
	}
	return 0
}
