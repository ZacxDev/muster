package agents

import (
	"context"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/dbtest"
)

// TestAPersonsOfficerChatIsNeverAnAgentsLatest: on an officer's instance whose
// NEWEST session is a person's chat with the officer (its key under
// PersonOfficerChatKeyPrefix), the instance's latest conversation — where a
// delivery goes and its page opens (LatestOrCreateSession) and the
// notifications link (LatestSessionIDs) — is its own session, never the
// person's chat; the person's chat's unread replies are not counted
// (UnreadByAgent); and a tool row is never an unread reply, by the ONE rule
// the notifications and a chat's unread dot share (ListChats).
//
// RED at 96b6295e1: LatestOrCreateSession and LatestSessionIDs answered the
// person's chat, UnreadByAgent counted its reply, and ListChats' dot counted a
// tool row.
func TestAPersonsOfficerChatIsNeverAnAgentsLatest(t *testing.T) {
	ctx, cancel := context.WithTimeout(dbtest.AsOperator(context.Background()), 30*time.Second)
	defer cancel()
	store := requirePGStore(t, ctx)
	name := "pocl-" + time.Now().Format("150405.000000")
	ag, err := store.Create(ctx, Agent{Name: name, Namespace: "devpod-" + name, DisplayName: "plan 1", Status: StatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupAgent(ctx, store.pool, ag.ID) })
	own, err := store.LatestOrCreateSession(ctx, ag.ID, ag.Name)
	if err != nil {
		t.Fatal(err)
	}
	var person int64
	if err := store.pool.QueryRow(ctx, `INSERT INTO chat_sessions (agent_id, owner_id, session_key, title)
		VALUES ($1, (SELECT owner_id FROM agents WHERE id = $1), $2, '') RETURNING id`,
		ag.ID, PersonOfficerChatKeyPrefix+"7-00112233aabbccdd").Scan(&person); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddChatMessage(ctx, ChatMessage{AgentID: ag.ID, SessionID: person, Role: "assistant", Kind: "text", Content: "a reply to the person"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE chat_sessions SET updated_at = now() + interval '1 minute' WHERE id = $1`, person); err != nil {
		t.Fatal(err)
	}
	// The instance's own session: a tool row only (never a reply).
	if _, err := store.AddChatMessage(ctx, ChatMessage{AgentID: ag.ID, SessionID: own.ID, Role: "assistant", Kind: "tool_call", ToolID: "x", ToolName: "Bash", Content: "{}"}); err != nil {
		t.Fatal(err)
	}

	if got, err := store.LatestOrCreateSession(ctx, ag.ID, ag.Name); err != nil || got.ID != own.ID {
		t.Errorf("LatestOrCreateSession = %d (%v); want the instance's own %d, not the person's chat %d", got.ID, err, own.ID, person)
	}
	if ids, err := store.LatestSessionIDs(ctx, []int64{ag.ID}); err != nil || ids[ag.ID] != own.ID {
		t.Errorf("LatestSessionIDs = %v (%v); want %d", ids, err, own.ID)
	}
	unread, err := store.UnreadByAgent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range unread {
		if u.AgentID == ag.ID {
			t.Errorf("UnreadByAgent counts %d for the instance (session %d); want none: the person's chat is not counted and a tool row is no reply", u.Count, u.SessionID)
		}
	}
	chats, err := store.ListChats(ctx, ag.ID)
	if err != nil {
		t.Fatal(err)
	}
	dots := map[int64]bool{}
	for _, c := range chats {
		dots[c.ID] = c.Unread
	}
	// CONTROL: the person's chat's text reply IS an unread reply (the dot's
	// rule sees text), so the instance's dot being off is the tool row's.
	if !dots[person] || dots[own.ID] {
		t.Errorf("ListChats' unread dots: person's chat %v (want true), own %v (want false: a tool row is no reply)", dots[person], dots[own.ID])
	}
}
