// Command slotsfix is the chief's slots card's browser fixture
// (e2e/tests/chief-slots-card.spec.ts): one owner's chief holding three live
// slots, and the slots card, written through the real stores where there is
// one (the chief-dispatch ledger, internal/plugins; the attention store,
// internal/attention) and as plain rows where the e2e harness has no door
// (the agents, the tasks).
//
//	DATABASE_URL=…_e2e go run ./e2e/slotsfix seed <owner> <prefix>   prints JSON
//	DATABASE_URL=…_e2e go run ./e2e/slotsfix status <owner> <agent-id>
//	DATABASE_URL=…_e2e go run ./e2e/slotsfix clear <owner> <prefix>
//	DATABASE_URL=…_e2e go run ./e2e/slotsfix asleep <owner> <prefix>  prints JSON: one
//	    agent <prefix>-z muster put to sleep (internal/api agent_sleep.go)
//
// The rows (all synthetic): three running agents <prefix>-a, -b, -c, each
// started by the chief on its own task ("slots: …"), recorded in the ledger as
// the chief's starts; the first task in review and its agent last active three
// days ago; and the owner's open slots card, listing the three.
//
// 🔴 IT REFUSES ANY DATABASE WHOSE NAME DOES NOT END IN "_e2e" (e2edb.Check).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/e2e/internal/e2edb"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/plugins"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "slotsfix:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	dsn := os.Getenv("DATABASE_URL")
	if err := e2edb.Check(dsn); err != nil {
		return err
	}
	if len(args) != 3 {
		return fmt.Errorf("usage: slotsfix seed|status|clear|asleep <owner> <prefix|agent-id>")
	}
	owner, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || owner <= 0 {
		return fmt.Errorf("owner %q is not a user id", args[1])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	role := authz.RoleMember
	if owner == authz.OperatorUserID {
		role = authz.RoleAdmin
	}
	// AS the owner: row-level security confines every write to their rows.
	as := authz.WithPrincipal(ctx, authz.Principal{UserID: owner, Role: role, Via: authz.ViaSession})
	switch args[0] {
	case "clear":
		return clear(as, pool, owner, args[2])
	case "status":
		var st string
		if err := pool.QueryRow(as, `SELECT status FROM agents WHERE owner_id = $1 AND id = $2`, owner, args[2]).Scan(&st); err != nil {
			return err
		}
		fmt.Println(st)
		return nil
	case "asleep":
		return asleep(as, pool, owner, args[2])
	case "seed":
		if err := clear(as, pool, owner, args[2]); err != nil {
			return err
		}
		return seed(as, pool, owner, args[2])
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func clear(ctx context.Context, pool *pgxpool.Pool, owner int64, prefix string) error {
	for _, q := range []string{
		`DELETE FROM attention_asks WHERE owner_id = $1 AND chief_slots AND $2 <> ''`,
		`DELETE FROM agents WHERE owner_id = $1 AND name LIKE $2 || '-%'`,
		`DELETE FROM notes WHERE owner_id = $1 AND title LIKE 'slots: %' AND $2 <> ''`,
	} {
		if _, err := pool.Exec(ctx, q, owner, prefix); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	return nil
}

// asleep inserts the row a sleep leaves: stopped, and by muster.
func asleep(ctx context.Context, pool *pgxpool.Pool, owner int64, prefix string) error {
	name := prefix + "-z"
	var out struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	out.Name = name
	if _, err := pool.Exec(ctx, `DELETE FROM agents WHERE owner_id = $1 AND name = $2`, owner, name); err != nil {
		return err
	}
	if err := pool.QueryRow(ctx, `INSERT INTO agents (owner_id, name, namespace, display_name, status, kicked_off, asleep_at)
		VALUES ($1, $2, $3, 'Sleeping fixture', 'stopped', true, now()) RETURNING id`, owner, name, "devpod-"+name).Scan(&out.ID); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}

type seeded struct {
	Card   int64    `json:"card"`
	Agents []int64  `json:"agents"`
	Tasks  []int64  `json:"tasks"`
	Names  []string `json:"names"`
}

func seed(ctx context.Context, pool *pgxpool.Pool, owner int64, prefix string) error {
	ledger := plugins.NewPG(pool)
	var out seeded
	for i, suffix := range []string{"a", "b", "c"} {
		name := prefix + "-" + suffix
		title := "slots: fixture task " + suffix
		status := "in_progress"
		if i == 0 {
			status = "ready_for_review"
		}
		var task int64
		if err := pool.QueryRow(ctx, `INSERT INTO notes (directory, title, body, status, owner_id) VALUES ('', $1, $1, $2, $3) RETURNING id`,
			title, status, owner).Scan(&task); err != nil {
			return fmt.Errorf("task: %w", err)
		}
		var agent int64
		if err := pool.QueryRow(ctx, `INSERT INTO agents (owner_id, name, namespace, display_name, status, kicked_off, note_id, activity_at)
			VALUES ($1, $2, $3, $4, 'running', true, $5, now() - make_interval(days => $6)) RETURNING id`,
			owner, name, "devpod-"+name, "Slots fixture "+suffix, task, 3-i).Scan(&agent); err != nil {
			return fmt.Errorf("agent: %w", err)
		}
		// The chief's start, through the ledger: what the live count reads.
		object := plugins.NoteObject(task)
		if _, err := ledger.ReserveChiefDispatch(ctx, object, map[string]any{"target": "pod/claude-code"}, nil); err != nil {
			return fmt.Errorf("reserve: %w", err)
		}
		if err := ledger.RecordChiefDispatchAgent(ctx, object, agent); err != nil {
			return fmt.Errorf("record: %w", err)
		}
		out.Agents, out.Tasks, out.Names = append(out.Agents, agent), append(out.Tasks, task), append(out.Names, name)
	}
	a, err := attention.NewPG(pool).Create(ctx, attention.New{Asker: attention.Asker{System: true, Label: "Chief's slots"},
		Question: "All your agents are busy\nThe next one starts by itself as soon as one of these finishes.", Notice: true, ChiefSlots: true, ChiefSlotsAgents: out.Agents})
	if err != nil {
		return fmt.Errorf("card: %w", err)
	}
	out.Card = a.ID
	return json.NewEncoder(os.Stdout).Encode(out)
}
