package waitdone

import (
	"context"
	"io"
	"log"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// Users in this package's scratch database: 1 is the seeded operator; 2 and 3
// are members.
func pgPool(t *testing.T) *pgxpool.Pool {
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
	dbtest.OwnerExec(t, dsn, `INSERT INTO users (id, role) OVERRIDING SYSTEM VALUE VALUES (2, 'member'), (3, 'member') ON CONFLICT (id) DO NOTHING`)
	dbtest.OwnerExec(t, dsn, `TRUNCATE asks_wait_done`)
	return pool
}

func as(uid int64) context.Context {
	role := authz.RoleMember
	if uid == authz.OperatorUserID {
		role = authz.RoleAdmin
	}
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: uid, Role: role, Via: authz.ViaSession})
}

func list(t *testing.T, s Store, ctx context.Context, owner int64) map[Window]int64 {
	t.Helper()
	got, err := s.List(ctx, owner)
	if err != nil {
		t.Fatalf("list %d: %v", owner, err)
	}
	return got
}

var win = Window{Host: "laptop", Session: "main", Window: "@7"}

// TestADoneOutlivesItsStore: user 2's Done is read back by a NEW store on a
// NEW pool — what a restarted server builds — with the wait it was Done for;
// a second Done of the same window replaces it (one row, the newer wait).
// RED before the table: the Done was in the server's memory.
func TestADoneOutlivesItsStore(t *testing.T) {
	pool := pgPool(t)
	if err := NewPG(pool).Mark(as(2), win, 1792000001111); err != nil {
		t.Fatal(err)
	}
	pool.Close()
	again := NewPG(pgPool2(t))
	if got := list(t, again, as(2), 2); len(got) != 1 || got[win] != 1792000001111 {
		t.Fatalf("after a new store: %v, want %v at 1792000001111", got, win)
	}
	if err := again.Mark(as(2), win, 1792000009999); err != nil {
		t.Fatal(err)
	}
	if got := list(t, again, as(2), 2); len(got) != 1 || got[win] != 1792000009999 {
		t.Fatalf("a second Done of the window: %v, want the one row at 1792000009999", got)
	}
}

// pgPool2 is a second pool on the same scratch database, the table left as
// it is (a restart, not a fresh database).
func pgPool2(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	pool, err := db.Connect(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// TestADoneIsItsOwnersOnly: user 2's Done is not in user 3's list, even for
// the same window address, and user 3 reading user 2's by naming them gets
// nothing (row-level security). Under the system scope, which reads every
// owner's rows, List still returns only the owner named. The positive
// control is user 2's own list.
func TestADoneIsItsOwnersOnly(t *testing.T) {
	pool := pgPool(t)
	s := NewPG(pool)
	if err := s.Mark(as(2), win, 1792000001111); err != nil {
		t.Fatal(err)
	}
	if err := s.Mark(as(3), win, 1792000002222); err != nil {
		t.Fatal(err)
	}
	if got := list(t, s, as(2), 2); got[win] != 1792000001111 || len(got) != 1 {
		t.Fatalf("control: user 2's own list %v", got)
	}
	if got := list(t, s, as(3), 2); len(got) != 0 {
		t.Fatalf("user 3 read user 2's Dones: %v", got)
	}
	if got := list(t, s, authz.System(context.Background()), 3); len(got) != 1 || got[win] != 1792000002222 {
		t.Fatalf("the system scope's list of user 3: %v, want user 3's own row only", got)
	}
}

// TestAnOldDoneIsDropped: a Mark drops its owner's Dones older than Keep,
// and keeps a recent one.
func TestAnOldDoneIsDropped(t *testing.T) {
	pool := pgPool(t)
	s := NewPG(pool)
	old := Window{Host: "laptop", Session: "main", Window: "@1"}
	if err := s.Mark(as(2), old, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(authz.System(context.Background()), `UPDATE asks_wait_done SET done_at = now() - interval '31 days' WHERE mirror_window = '@1'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Mark(as(2), win, 2); err != nil {
		t.Fatal(err)
	}
	got := list(t, s, as(2), 2)
	if _, ok := got[old]; ok || got[win] != 2 {
		t.Fatalf("after a Mark: %v, want only the recent Done", got)
	}
}

// TestABadAddressIsRefused: an address the mirror wire cannot carry is not
// stored.
func TestABadAddressIsRefused(t *testing.T) {
	s := NewPG(pgPool(t))
	for _, w := range []Window{{Host: "", Session: "main", Window: "@1"}, {Host: "laptop", Session: "main", Window: "7"}} {
		if err := s.Mark(as(2), w, 1); err == nil {
			t.Fatalf("Mark(%+v) stored a bad address", w)
		}
	}
}

// TestAWaitWithNoTimeIsNeverDone: a Done names its wait by the status time,
// so one with no time (0) would match every later untimed wait and hide the
// window for good. The store refuses it, and so does the table's CHECK
// (written past the store); a timed Done is the control.
func TestAWaitWithNoTimeIsNeverDone(t *testing.T) {
	pool := pgPool(t)
	s := NewPG(pool)
	if err := s.Mark(as(2), win, 0); err == nil {
		t.Fatal("Mark stored a Done with no wait time")
	}
	if _, err := pool.Exec(as(2), `INSERT INTO asks_wait_done (mirror_host, mirror_session, mirror_window, wait_since) VALUES ('laptop', 'main', '@7', 0)`); err == nil {
		t.Fatal("the table took a Done with no wait time")
	}
	if err := s.Mark(as(2), win, 1); err != nil {
		t.Fatalf("control: a timed Done: %v", err)
	}
}
