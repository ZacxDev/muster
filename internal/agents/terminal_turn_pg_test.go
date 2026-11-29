package agents

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// TestATerminalTurnIsStoredOncePerSession (migration 0196): a turn typed in an
// opencode chat's Terminal keeps its id on every row (read back by the one
// column list), its user row is refused a second time in the same session —
// ErrTerminalTurnStored, nothing written — while the same id in ANOTHER session,
// its answer rows, and ordinary rows are not; LatestTerminalTurn is the newest
// user row's id, "" for none.
func TestATerminalTurnIsStoredOncePerSession(t *testing.T) {
	dsn := dbtest.DSN(t)
	ctx, cancel := context.WithTimeout(dbtest.AsOperator(context.Background()), 30*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool, nil); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store := NewPG(pool)
	tag := time.Now().Format("150405.000000")
	a, err := store.Create(ctx, Agent{Name: "ttu-" + tag, Namespace: "devpod-ttu-" + tag, Status: StatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupAgent(ctx, pool, a.ID)
	s1, err := store.CreateSession(ctx, a.ID, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := store.CreateSession(ctx, a.ID, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.LatestTerminalTurn(ctx, s1.ID); err != nil || got != "" {
		t.Fatalf("LatestTerminalTurn with none: %q, %v", got, err)
	}
	add := func(s ChatSession, m ChatMessage) (ChatMessage, error) {
		m.AgentID, m.SessionID = a.ID, s.ID
		return store.AddChatMessage(ctx, m)
	}
	u, err := add(s1, ChatMessage{Role: "user", Content: "typed in the TUI", TerminalTurn: "msg_100"})
	if err != nil || u.TerminalTurn != "msg_100" || u.ID == 0 {
		t.Fatalf("the turn's user row: %+v, %v", u, err)
	}
	r, err := add(s1, ChatMessage{Role: "assistant", Content: "its answer", TerminalTurn: "msg_100"})
	if err != nil || r.TerminalTurn != "msg_100" {
		t.Fatalf("the turn's answer row: %+v, %v", r, err)
	}
	if _, err := add(s1, ChatMessage{Role: "assistant", Content: "a second answer row", TerminalTurn: "msg_100"}); err != nil {
		t.Fatalf("a second answer row of the turn: %v", err)
	}
	if _, err := add(s1, ChatMessage{Role: "user", Content: "typed in the TUI", TerminalTurn: "msg_100"}); !errors.Is(err, ErrTerminalTurnStored) {
		t.Fatalf("the turn's user row again: %v, want ErrTerminalTurnStored", err)
	}
	if _, err := add(s2, ChatMessage{Role: "user", Content: "same id, other chat", TerminalTurn: "msg_100"}); err != nil {
		t.Fatalf("the same id in another session: %v", err)
	}
	if _, err := add(s1, ChatMessage{Role: "user", Content: "an ordinary row"}); err != nil {
		t.Fatal(err)
	}
	if _, err := add(s1, ChatMessage{Role: "user", Content: "a later typed turn", TerminalTurn: "msg_200"}); err != nil {
		t.Fatal(err)
	}
	msgs, err := store.ListChatMessages(ctx, s1.ID)
	if err != nil {
		t.Fatal(err)
	}
	var turns []string
	for _, m := range msgs {
		turns = append(turns, m.Role+":"+m.TerminalTurn)
	}
	want := []string{"user:msg_100", "assistant:msg_100", "assistant:msg_100", "user:", "user:msg_200"}
	if len(turns) != len(want) {
		t.Fatalf("session 1 rows %q, want %q (the refused copy wrote nothing)", turns, want)
	}
	for i := range want {
		if turns[i] != want[i] {
			t.Fatalf("session 1 rows %q, want %q", turns, want)
		}
	}
	if got, err := store.LatestTerminalTurn(ctx, s1.ID); err != nil || got != "msg_200" {
		t.Fatalf("LatestTerminalTurn: %q, %v; want msg_200", got, err)
	}
	// The newest by the row's order, not the id's text: "msg_0990" sorts
	// before "msg_200" as text and is the later turn.
	if _, err := add(s1, ChatMessage{Role: "user", Content: "a still later turn", TerminalTurn: "msg_0990"}); err != nil {
		t.Fatal(err)
	}
	if got, err := store.LatestTerminalTurn(ctx, s1.ID); err != nil || got != "msg_0990" {
		t.Fatalf("LatestTerminalTurn: %q, %v; want msg_0990 (the newest row)", got, err)
	}
}

// TestInChatTxStoresATurnWholeOrNotAtAll: rows added in InChatTx's function
// are rolled back together when one fails — here Postgres itself refusing a
// NUL byte in the second — and committed together when none does.
func TestInChatTxStoresATurnWholeOrNotAtAll(t *testing.T) {
	dsn := dbtest.DSN(t)
	ctx, cancel := context.WithTimeout(dbtest.AsOperator(context.Background()), 30*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool, nil); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store := NewPG(pool)
	tag := time.Now().Format("150405.000000")
	a, err := store.Create(ctx, Agent{Name: "ttx-" + tag, Namespace: "devpod-ttx-" + tag, Status: StatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupAgent(ctx, pool, a.ID)
	sess, err := store.CreateSession(ctx, a.ID, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	turn := func(answer string) error {
		return store.InChatTx(ctx, func(ctx context.Context) error {
			if _, err := store.AddChatMessage(ctx, ChatMessage{AgentID: a.ID, SessionID: sess.ID, Role: "user", Content: "typed", TerminalTurn: "msg_1"}); err != nil {
				return err
			}
			_, err := store.AddChatMessage(ctx, ChatMessage{AgentID: a.ID, SessionID: sess.ID, Role: "assistant", Content: answer, TerminalTurn: "msg_1"})
			return err
		})
	}
	if err := turn("bad\x00answer"); err == nil {
		t.Fatal("Postgres took a NUL byte: the failure this test needs did not happen")
	}
	if msgs, err := store.ListChatMessages(ctx, sess.ID); err != nil || len(msgs) != 0 {
		t.Fatalf("after a failed turn: %d rows, %v; want none (rolled back)", len(msgs), err)
	}
	if got, err := store.LatestTerminalTurn(ctx, sess.ID); err != nil || got != "" {
		t.Fatalf("after a failed turn the cursor is %q, %v; want none", got, err)
	}
	if err := turn("good answer"); err != nil {
		t.Fatal(err)
	}
	if msgs, err := store.ListChatMessages(ctx, sess.ID); err != nil || len(msgs) != 2 {
		t.Fatalf("after a whole turn: %d rows, %v; want 2", len(msgs), err)
	}
}
