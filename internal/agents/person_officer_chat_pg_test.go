package agents

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/dbtest"
)

// TestAnOfficerChatLaneIsNeverAnAgentsLatest: on an officer's instance whose
// newer sessions are officer chat lanes — a person's chat SET ASIDE by a move
// (the real EnsureClaudeCodeSession, then SetAsideOfficerChat), a person's
// chat where it is, and an HQ chat's lane, each newer than the instance's own
// session — the instance's latest conversation (where a delivery goes and its
// page opens: LatestOrCreateSession; the notifications' link:
// LatestSessionIDs) is its own session, never a lane; no lane's unread reply
// is counted (UnreadByAgent); and a tool row is never an unread reply, by the
// ONE rule the notifications and a chat's unread dot share (ListChats).
//
// RED at 792c9b045: LatestOrCreateSession and LatestSessionIDs answered the
// moved person's chat (its key escaped the original-shape filter) and
// UnreadByAgent counted it. (At 96b6295e1 the unfiltered person's chat too,
// and ListChats' dot counted a tool row.)
func TestAnOfficerChatLaneIsNeverAnAgentsLatest(t *testing.T) {
	ctx, cancel := context.WithTimeout(dbtest.AsOperator(context.Background()), 30*time.Second)
	defer cancel()
	store := requirePGStore(t, ctx)
	stamp := time.Now().Format("150405.000000")
	name := "pocl-" + stamp
	ag, err := store.Create(ctx, Agent{Name: name, Namespace: "devpod-" + name, DisplayName: "plan 1", Status: StatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupAgent(ctx, store.pool, ag.ID) })
	own, err := store.LatestOrCreateSession(ctx, ag.ID, ag.Name)
	if err != nil {
		t.Fatal(err)
	}
	// The instance's own session: a tool row only (never a reply).
	if _, err := store.AddChatMessage(ctx, ChatMessage{AgentID: ag.ID, SessionID: own.ID, Role: "assistant", Kind: "tool_call", ToolID: "x", ToolName: "Bash", Content: "{}"}); err != nil {
		t.Fatal(err)
	}
	newer := func(id int64, minutes int) {
		t.Helper()
		if _, err := store.pool.Exec(ctx, `UPDATE chat_sessions SET updated_at = now() + make_interval(mins => $2) WHERE id = $1`, id, minutes); err != nil {
			t.Fatal(err)
		}
	}
	reply := func(id int64) {
		t.Helper()
		if _, err := store.AddChatMessage(ctx, ChatMessage{AgentID: ag.ID, SessionID: id, Role: "assistant", Kind: "text", Content: "a reply"}); err != nil {
			t.Fatal(err)
		}
	}
	// A person's chat, moved away: its key set aside, as a re-home does.
	personKey := PersonOfficerChatKeyPrefix + "7-" + fmt.Sprintf("%016x", time.Now().UnixNano())
	moved, err := store.EnsureClaudeCodeSession(ctx, ag.ID, personKey, "Chat")
	if err != nil {
		t.Fatal(err)
	}
	reply(moved.ID)
	if ok, err := store.SetAsideOfficerChat(ctx, ag.ID, personKey); err != nil || !ok {
		t.Fatalf("set aside: %v %v", ok, err)
	}
	var movedKey string
	if err := store.pool.QueryRow(ctx, `SELECT session_key FROM chat_sessions WHERE id = $1`, moved.ID).Scan(&movedKey); err != nil {
		t.Fatal(err)
	}
	if l := ClassifySessionKey(movedKey); !l.Lane || !l.Moved || l.PersonUID != 7 {
		t.Fatalf("CONTROL: the moved key %q reads %+v; want a moved lane of person 7", movedKey, l)
	}
	newer(moved.ID, 3)
	// The person's chat again, on the same instance (its new session), and an
	// HQ chat's lane.
	person, err := store.EnsureClaudeCodeSession(ctx, ag.ID, personKey, "Chat")
	if err != nil {
		t.Fatal(err)
	}
	reply(person.ID)
	newer(person.ID, 2)
	hq, err := store.EnsureClaudeCodeSession(ctx, ag.ID, OfficerChatKeyPrefix+"c-"+stamp, "Chat")
	if err != nil {
		t.Fatal(err)
	}
	reply(hq.ID)
	newer(hq.ID, 1)
	t.Cleanup(func() {
		_, _ = store.pool.Exec(context.WithoutCancel(ctx), `DELETE FROM chat_sessions WHERE id = ANY($1)`, []int64{moved.ID, person.ID, hq.ID})
	})

	if got, err := store.LatestOrCreateSession(ctx, ag.ID, ag.Name); err != nil || got.ID != own.ID {
		t.Errorf("LatestOrCreateSession = %d %q (%v); want the instance's own %d", got.ID, got.SessionKey, err, own.ID)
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
			t.Errorf("UnreadByAgent counts %d for the instance (session %d); want none: no lane is counted and a tool row is no reply", u.Count, u.SessionID)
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
	// CONTROL: a lane's text reply IS an unread reply (the dot's rule sees
	// text: the officer Chat tab's dot reads it), so the instance's dot being
	// off is the tool row's.
	if !dots[person.ID] || dots[own.ID] {
		t.Errorf("ListChats' unread dots: person's chat %v (want true), own %v (want false: a tool row is no reply)", dots[person.ID], dots[own.ID])
	}
}

// TestTheLaneSQLReadsKeysAsClassifySessionKeyDoes: the store's SQL reading of
// an officer chat lane (notAnOfficerChatLane) agrees with ClassifySessionKey
// on every shape of key — original and moved, a person's and an HQ chat's,
// and keys that only look like them.
func TestTheLaneSQLReadsKeysAsClassifySessionKeyDoes(t *testing.T) {
	ctx, cancel := context.WithTimeout(dbtest.AsOperator(context.Background()), 30*time.Second)
	defer cancel()
	store := requirePGStore(t, ctx)
	lanes := 0
	for _, key := range []string{
		"officer-chat:operator-7-00112233aabbccdd",
		"officer-chat:c-41",
		"officer-chat-moved:12:officer-chat:operator-7-00112233aabbccdd",
		"officer-chat-moved:9:officer-chat:c-41",
		"agent:plan-1:webchat",
		"session-0a1b2c",
		"officer-chatter",
		"xofficer-chat:c-41",
		"officer-chat",
		// Malformed and nested moved keys, and a person-shaped id that does
		// not parse: lanes all the same (fail closed).
		"officer-chat-moved:x",
		"officer-chat-moved:5:garbage",
		"officer-chat-moved:5:officer-chat-moved:6:officer-chat:operator-7-00112233aabbccdd",
		"officer-chat:operator-xyz",
	} {
		var notLane bool
		if err := store.pool.QueryRow(ctx, `SELECT `+notAnOfficerChatLane("$1::text"), key).Scan(&notLane); err != nil {
			t.Fatal(err)
		}
		lane := ClassifySessionKey(key).Lane
		if notLane == lane {
			t.Errorf("key %q: SQL says lane %v, ClassifySessionKey says %v", key, !notLane, lane)
		}
		if lane {
			lanes++
		}
	}
	if lanes != 8 {
		t.Errorf("CONTROL: %d of the corpus read as lanes; want the 8 lane keys", lanes)
	}
}

// TestAnOfficerChatLaneIsNeverElectedPrimary: an agent whose OLDEST session
// is a person's chat with an officer (the real EnsureClaudeCodeSession), with
// a side session after it and no legacy-key session, elects the side session
// its primary (DefaultSession) — never the lane, where every delivery to the
// agent would land.
//
// RED at bc39fc425: the election took the oldest session, the person's chat.
func TestAnOfficerChatLaneIsNeverElectedPrimary(t *testing.T) {
	ctx, cancel := context.WithTimeout(dbtest.AsOperator(context.Background()), 30*time.Second)
	defer cancel()
	store := requirePGStore(t, ctx)
	name := "pocp-" + time.Now().Format("150405.000000")
	ag, err := store.Create(ctx, Agent{Name: name, Namespace: "devpod-" + name, DisplayName: "plan 1", Status: StatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupAgent(ctx, store.pool, ag.ID) })
	lane, err := store.EnsureClaudeCodeSession(ctx, ag.ID, PersonOfficerChatKeyPrefix+"7-"+fmt.Sprintf("%016x", time.Now().UnixNano()), "Chat")
	if err != nil {
		t.Fatal(err)
	}
	side, err := store.CreateSession(ctx, ag.ID, ag.Name)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.DefaultSession(ctx, ag.ID, ag.Name)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == lane.ID || ClassifySessionKey(got.SessionKey).Lane {
		t.Fatalf("DefaultSession elected the person's chat %d (%q); want a session of the agent's own", got.ID, got.SessionKey)
	}
	if got.ID != side.ID {
		t.Errorf("DefaultSession = %d; want the side session %d (the oldest that is not a lane)", got.ID, side.ID)
	}
}
