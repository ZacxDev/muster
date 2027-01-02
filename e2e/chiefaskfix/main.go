// Command chiefaskfix is the chief-chat-asks browser spec's fixture
// (e2e/tests/chief-chat-asks.spec.ts): the chief's chat as a turn leaves it
// once the chief has raised a call invite's approval card (call_invite) and a
// "Task #N needs you" card (task_route_attention), each call stored with the
// result naming its ask — and an archived earlier primary that asked a
// question still open, the chat a fresh primary replaced — and a live side
// chat that raised nothing and draws none of them. The asks are the
// rows those tools write (internal/api call_invite.go raiseCallInviteCard,
// task_routing.go askOwnerAboutTask, owner_ask.go raiseCard); what the chat
// draws of them, and the answer, are muster-server's own.
//
//	DATABASE_URL=…_e2e go run ./e2e/chiefaskfix seed <owner> <chief-name>
//	DATABASE_URL=…_e2e go run ./e2e/chiefaskfix clear <owner> <chief-name>
//	DATABASE_URL=…_e2e go run ./e2e/chiefaskfix ask <owner> <ask-id>
//
// seed clears the chief's chats and asks first, then prints the ids as JSON;
// ask prints one ask's status and answer.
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
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "chiefaskfix:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	dsn := os.Getenv("DATABASE_URL")
	if err := e2edb.Check(dsn); err != nil {
		return err
	}
	if len(args) != 3 {
		return fmt.Errorf("usage: chiefaskfix seed|clear <owner> <chief-name> | ask <owner> <ask-id>")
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
	as := authz.WithPrincipal(ctx, authz.Principal{UserID: owner, Role: role, Via: authz.ViaSession})
	switch args[0] {
	case "ask":
		id, err := strconv.ParseInt(args[2], 10, 64)
		if err != nil {
			return err
		}
		a, err := attention.NewPG(pool).Get(as, id)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"status": a.Status, "answer": a.Answer, "via": a.AnsweredVia.Via})
	case "clear":
		chief, err := agents.NewPG(pool).GetByName(as, args[2])
		if err != nil {
			return err
		}
		return clear(as, pool, chief.ID)
	case "seed":
		st := agents.NewPG(pool)
		chief, err := st.GetByName(as, args[2])
		if err != nil {
			return err
		}
		if err := clear(as, pool, chief.ID); err != nil {
			return err
		}
		return seed(as, pool, st, chief, owner)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

// clear removes the chief's asks, chats (their rows cascade) and the
// fixture's tasks.
func clear(ctx context.Context, pool *pgxpool.Pool, chief int64) error {
	for _, q := range []string{
		`DELETE FROM attention_asks WHERE agent_id = $1`,
		`DELETE FROM chat_sessions WHERE agent_id = $1`,
		`DELETE FROM notes WHERE title LIKE 'chief-asks: %' AND $1 > 0`,
	} {
		if _, err := pool.Exec(ctx, q, chief); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	return nil
}

type seeded struct {
	Primary int64 `json:"primary"`
	Invite  int64 `json:"invite"`
	Task    int64 `json:"task"`
	TaskID  int64 `json:"task_id"`
	Old     int64 `json:"old"`     // the earlier primary's chat
	OldAsk  int64 `json:"old_ask"` // and its open question
	Side    int64 `json:"side"`
}

func seed(ctx context.Context, pool *pgxpool.Pool, st *agents.PGStore, chief agents.Agent, owner int64) error {
	att := attention.NewPG(pool)
	asker := attention.Asker{AgentID: chief.ID, Label: chief.Name}
	// The earlier primary, archived by a fresh primary (FreshPrimary's own
	// update), with its open question.
	old, err := st.CreateSession(ctx, chief.ID, chief.Name)
	if err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `UPDATE chat_sessions SET is_default = false, archived_at = now() - interval '1 hour' WHERE id = $1`, old.ID); err != nil {
		return err
	}
	primary, err := st.CreateSession(ctx, chief.ID, chief.Name)
	if err != nil {
		return err
	}
	if err := st.SetDefaultSession(ctx, chief.ID, primary.ID); err != nil {
		return err
	}
	var out seeded
	out.Primary = primary.ID
	// A live side chat that raised nothing, so draws no ask.
	side, err := st.CreateSession(ctx, chief.ID, chief.Name)
	if err != nil {
		return err
	}
	out.Side = side.ID
	for _, m := range []agents.ChatMessage{
		{Role: "user", Content: "When does the ferry leave?"},
		{Role: "assistant", Content: "The ferry leaves on the hour."},
	} {
		m.AgentID, m.SessionID = chief.ID, side.ID
		if _, err := st.AddChatMessage(ctx, m); err != nil {
			return fmt.Errorf("side row: %w", err)
		}
	}
	oldAsk, err := att.Create(ctx, attention.New{Asker: asker, Question: "Keep the night build on?", Options: []string{"Keep it", "Turn it off"},
		OwnerCard: true, AskedSession: old.SessionKey})
	if err != nil {
		return fmt.Errorf("the earlier primary's ask: %w", err)
	}
	out.Old, out.OldAsk = old.ID, oldAsk.ID
	// The call invite's approval card (raiseCallInviteCard's row).
	inv, err := att.Create(ctx, attention.New{Asker: asker,
		Question: "Not confirmed as asked by you: your chief wants to pull one of your sessions into the HQ call. Invite it?",
		Options:  []string{"Invite to the call", "Don't invite"}, OwnerCard: true, AskedSession: primary.SessionKey,
		Proposes: &attention.Proposal{Approve: "Invite to the call", Tool: "call_invite", Subject: "mirror:0f6c2a51-6b0e-4c55-9f7e-1d2c3b4a5e60",
			SubjectName: "harbor-lights", Text: "it wrote the export job", InviteID: 4411, InviteCode: "cai_" + fill('Q', 43),
			InviteRecordingID: 8812, InviteExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}})
	if err != nil {
		return fmt.Errorf("invite: %w", err)
	}
	out.Invite = inv.ID
	// The task and its card (askOwnerAboutTask's row).
	if err := pool.QueryRow(ctx, `INSERT INTO notes (directory, title, body, status, owner_id) VALUES ('', $1, $1, 'in_progress', $2) RETURNING id`,
		"chief-asks: Lantern queue stalls", owner).Scan(&out.TaskID); err != nil {
		return fmt.Errorf("task: %w", err)
	}
	task, err := att.Create(ctx, attention.New{Asker: asker, TaskID: out.TaskID,
		Question: "Task #" + strconv.FormatInt(out.TaskID, 10) + " needs you: chief-asks: Lantern queue stalls\n\nYour chief's note: which runtime?",
		Options:  []string{"agent_dispatch on pod/gateway: start a new agent on it", "agent_dispatch on pod/claude-code: start a new agent on it"}})
	if err != nil {
		return fmt.Errorf("task card: %w", err)
	}
	out.Task = task.ID
	rows := []agents.ChatMessage{
		{Role: "user", Content: "Pull the export session into the call, and look at the lantern task."},
		{Role: "assistant", Content: "Asking HQ for an invite."},
		{Role: "assistant", Kind: "tool_call", ToolID: "call_e2e_inv", ToolName: "mcp__muster__call_invite",
			Content: `{"session":"mirror:0f6c2a51-6b0e-4c55-9f7e-1d2c3b4a5e60","invite_id":4411,"invite_code":"cai_x","reason":"it wrote the export job"}`},
		{Role: "assistant", Kind: "tool_result", ToolID: "call_e2e_inv", ToolName: "mcp__muster__call_invite", ToolOK: true,
			Content: `{"status":"awaiting_approval","ask_id":` + strconv.FormatInt(inv.ID, 10) + `}`},
		{Role: "assistant", Kind: "tool_call", ToolID: "call_e2e_task", ToolName: "mcp__muster__task_route_attention",
			Content: `{"task_id":` + strconv.FormatInt(out.TaskID, 10) + `,"note":"which runtime?"}`},
		{Role: "assistant", Kind: "tool_result", ToolID: "call_e2e_task", ToolName: "mcp__muster__task_route_attention", ToolOK: true,
			Content: `{"id":` + strconv.FormatInt(task.ID, 10) + `,"status":"pending"}`},
		{Role: "assistant", Content: "Muster is waiting for your approval."},
	}
	for _, m := range rows {
		m.AgentID, m.SessionID = chief.ID, primary.ID
		if _, err := st.AddChatMessage(ctx, m); err != nil {
			return fmt.Errorf("row: %w", err)
		}
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}

func fill(c byte, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = c
	}
	return string(b)
}
