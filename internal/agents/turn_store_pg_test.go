package agents

import (
	"context"
	"errors"
	"fmt"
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

// turnStoreFixture is a store on a real Postgres with an agent, and new
// sessions of it.
func turnStoreFixture(t *testing.T) (ctx context.Context, pg *PGStore, a Agent, session func() int64) {
	t.Helper()
	dsn := dbtest.DSN(t)
	ctx, cancel := context.WithTimeout(dbtest.AsOperator(context.Background()), 60*time.Second)
	t.Cleanup(cancel)
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool, nil); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	pg = NewPG(pool)
	tag := time.Now().Format("150405.000000")
	a, err = pg.Create(ctx, Agent{Name: "tsr-" + tag, Namespace: "devpod-tsr-" + tag, Status: StatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupAgent(ctx, pool, a.ID) })
	return ctx, pg, a, func() int64 {
		s, err := pg.CreateSession(ctx, a.ID, a.Name)
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
}

// storedOnce fails unless session holds exactly want's rows, in order, and
// (id, err) name them.
func storedOnce(t *testing.T, ctx context.Context, pg *PGStore, session int64, want []TurnPart, id int64, err error) {
	t.Helper()
	if err != nil {
		t.Errorf("the turn is reported not stored: %v", err)
	}
	msgs, lerr := pg.ListChatMessages(ctx, session)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if len(msgs) != len(want) {
		t.Fatalf("%d rows are stored, want the turn's %d, once", len(msgs), len(want))
	}
	for i, m := range msgs {
		if m.Content != want[i].Content {
			t.Fatalf("row %d is %q, want %q", i, m.Content, want[i].Content)
		}
	}
	if last := msgs[len(msgs)-1].ID; id != last {
		t.Errorf("the last id is %d, want %d", id, last)
	}
}

// cancelsAfter ends the caller's context once n rows are written.
type cancelsAfter struct {
	*PGStore
	n      int
	cancel context.CancelFunc
}

func (c *cancelsAfter) AddChatMessage(ctx context.Context, m ChatMessage) (ChatMessage, error) {
	got, err := c.PGStore.AddChatMessage(ctx, m)
	if c.n--; c.n == 0 {
		c.cancel()
	}
	return got, err
}

// TestATurnWhoseContextEndsWhileItIsStoredIsStoredWhole: the caller's context
// ending half-way rolls the transaction back; the turn is stored all the same,
// whole and once. Red when the further tries ran on that same context: 0 rows.
func TestATurnWhoseContextEndsWhileItIsStoredIsStoredWhole(t *testing.T) {
	ctx, pg, a, session := turnStoreFixture(t)
	var parts []TurnPart
	for i := range 20 {
		parts = append(parts, TurnPart{Kind: "text", Content: fmt.Sprintf("part %d", i)})
	}
	s := session()
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	id, err := StoreTurnParts(cctx, &cancelsAfter{PGStore: pg, n: 10, cancel: cancel}, a.ID, s, parts)
	if cctx.Err() == nil {
		t.Fatal("the context never ended: this test covers nothing")
	}
	storedOnce(t, ctx, pg, s, parts, id, err)
}

// lostCommit is a store whose FIRST transaction's commit answers an error that
// does not say what became of it; how decides what did.
type lostCommit struct {
	*PGStore
	tries int
	how   string        // "committed", "rolled back" or "still committing"
	again chan struct{} // closed when the next transaction has begun
	ended chan error    // the "still committing" transaction's end
}

func (l *lostCommit) InChatTx(ctx context.Context, fn func(ctx context.Context) error) error {
	l.tries++
	if l.tries > 1 {
		return l.PGStore.InChatTx(ctx, func(ctx context.Context) error {
			if l.tries == 2 {
				close(l.again)
			}
			return fn(ctx)
		})
	}
	lost := errors.New("the connection was lost at the commit")
	switch l.how {
	case "committed":
		if err := l.PGStore.InChatTx(ctx, fn); err != nil {
			return err
		}
	case "rolled back":
		_ = l.PGStore.InChatTx(ctx, func(ctx context.Context) error {
			if err := fn(ctx); err != nil {
				return err
			}
			return lost
		})
	case "still committing":
		written := make(chan struct{})
		go func() {
			l.ended <- l.PGStore.InChatTx(ctx, func(ctx context.Context) error {
				err := fn(ctx)
				close(written)
				<-l.again // it commits only once the next try is under way
				return err
			})
		}()
		<-written
	}
	return lost
}

// TestATurnWhoseCommitIsLostIsStoredOnce: a commit whose outcome is not known
// neither loses the turn nor stores it twice, whatever became of it — and also
// when it lands only after the next try has begun, where a look BEFORE that try
// would have found nothing and doubled the turn.
func TestATurnWhoseCommitIsLostIsStoredOnce(t *testing.T) {
	ctx, pg, a, session := turnStoreFixture(t)
	parts := []TurnPart{
		{Kind: "tool_call", ToolID: "c1", ToolName: "ask_owner", Content: "args"},
		{Kind: "tool_result", ToolID: "c1", ToolName: "ask_owner", ToolOK: true, Content: "result"},
		{Kind: "text", Content: "said"},
	}
	for _, how := range []string{"committed", "rolled back", "still committing"} {
		t.Run(how, func(t *testing.T) {
			s := session()
			l := &lostCommit{PGStore: pg, how: how, again: make(chan struct{}), ended: make(chan error, 1)}
			id, err := StoreTurnParts(ctx, l, a.ID, s, parts)
			if l.tries < 2 {
				t.Errorf("the turn was tried %d times, want a second look", l.tries)
				if how == "still committing" {
					close(l.again)
				}
			}
			if how == "still committing" {
				if err := <-l.ended; err != nil {
					t.Fatalf("the first transaction did not commit: %v", err)
				}
			}
			storedOnce(t, ctx, pg, s, parts, id, err)
		})
	}
}
