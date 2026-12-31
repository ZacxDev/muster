package agents

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// countingStore reads the session, on a connection of its own, after every row
// written through it: what another reader sees while a turn is stored.
type countingStore struct {
	*PGStore
	session int64
	seen    []int
}

func (c *countingStore) AddChatMessage(ctx context.Context, m ChatMessage) (ChatMessage, error) {
	got, err := c.PGStore.AddChatMessage(ctx, m)
	if err == nil {
		msgs, lerr := c.PGStore.ListChatMessages(ctx, c.session)
		if lerr != nil {
			return got, lerr
		}
		c.seen = append(c.seen, len(msgs))
	}
	return got, err
}

// TestStoreTurnPartsIsSeenWholeOrNotAtAll: no reader sees some of a turn's
// rows; and a turn with a part Postgres refuses still keeps its other parts.
func TestStoreTurnPartsIsSeenWholeOrNotAtAll(t *testing.T) {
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
	pg := NewPG(pool)
	tag := time.Now().Format("150405.000000")
	a, err := pg.Create(ctx, Agent{Name: "tsp-" + tag, Namespace: "devpod-tsp-" + tag, Status: StatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanupAgent(ctx, pool, a.ID)
	stored := func(session int64) (string, int64) {
		msgs, err := pg.ListChatMessages(ctx, session)
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		var last int64
		for _, m := range msgs {
			kinds, last = append(kinds, m.Kind+":"+m.Content), m.ID
		}
		return strings.Join(kinds, " | "), last
	}

	s1, err := pg.CreateSession(ctx, a.ID, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	c := &countingStore{PGStore: pg, session: s1.ID}
	id, err := StoreTurnParts(ctx, c, a.ID, s1.ID, []TurnPart{
		{Kind: "tool_call", ToolID: "c1", ToolName: "ask_owner", Content: "args"},
		{Kind: "tool_result", ToolID: "c1", ToolName: "ask_owner", ToolOK: true, Content: "result"},
		{Kind: "text", Content: "said"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.seen) != 3 || c.seen[0] != 0 || c.seen[1] != 0 || c.seen[2] != 0 {
		t.Errorf("another reader saw %v rows after each write, want none until the turn is whole", c.seen)
	}
	got, last := stored(s1.ID)
	if want := "tool_call:args | tool_result:result | text:said"; got != want {
		t.Errorf("stored %q, want %q", got, want)
	}
	if id == 0 || id != last {
		t.Errorf("the last id is %d, want %d", id, last)
	}

	// A NUL byte is the row Postgres refuses.
	s2, err := pg.CreateSession(ctx, a.ID, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	id, err = StoreTurnParts(ctx, pg, a.ID, s2.ID, []TurnPart{
		{Kind: "text", Content: "before"},
		{Kind: "tool_result", ToolID: "c2", ToolName: "Bash", ToolOK: true, Content: "bad\x00output"},
		{Kind: "text", Content: "after"},
	})
	if err == nil {
		t.Error("the refused part was not reported")
	}
	got, last = stored(s2.ID)
	if want := "text:before | text:after"; got != want {
		t.Errorf("with one part refused, stored %q, want %q (each other part once)", got, want)
	}
	if id == 0 || id != last {
		t.Errorf("with one part refused, the last id is %d, want %d", id, last)
	}
}
