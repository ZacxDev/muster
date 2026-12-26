package updatelock

import (
	"context"
	"errors"
	"io"
	"log"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/users"
)

func pgLock(t *testing.T) *PG {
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
	dbtest.OwnerExec(t, dsn, `INSERT INTO users (id, role) OVERRIDING SYSTEM VALUE VALUES (2, 'admin'), (3, 'admin') ON CONFLICT (id) DO NOTHING`)
	wipe := func() { dbtest.OwnerExec(t, dsn, `DELETE FROM audit_log WHERE object = '`+Object+`'`) }
	wipe()
	t.Cleanup(wipe)
	return NewPG(pool)
}

var (
	adminA = users.Actor{UserID: 2, Via: authz.ViaSession}
	adminB = users.Actor{UserID: 3, Via: authz.ViaSession}
	live   = func(Run) bool { return false }
	gone   = func(Run) bool { return true }
)

func run(via, version string) Run {
	now := time.Now().UTC().Truncate(time.Second)
	return Run{Via: via, Host: "host-bravo", Version: version, From: "0.413.0", StartedAt: now, Until: now.Add(5 * time.Minute)}
}

// TestOneUpdateAtATimeAcrossAdminsAndRoutes: admin A's host run holds the
// lock; admin B's chief run is refused with A's run named (ErrRunning: who,
// which release); once A's run is stale, B's Begin ends it ("expired") and
// starts; Confirm's dispatch and deadline are read back; End frees it.
func TestOneUpdateAtATimeAcrossAdminsAndRoutes(t *testing.T) {
	s := pgLock(t)
	ctx := context.Background()
	a, err := s.Begin(ctx, adminA, run(ViaHost, "0.414.0"), live)
	if err != nil || a.ID <= 0 || a.By != adminA.UserID || a.Via != ViaHost || a.Version != "0.414.0" {
		t.Fatalf("A's start: %+v, %v", a, err)
	}
	_, err = s.Begin(ctx, adminB, run(ViaChief, "0.414.0"), live)
	var running ErrRunning
	if !errors.As(err, &running) || running.Run.ID != a.ID || running.Run.By != adminA.UserID {
		t.Fatalf("B's start beside A's: %v; want ErrRunning naming A's run %d", err, a.ID)
	}
	until := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	if err := s.Confirm(ctx, adminA, a.ID, 42, until); err != nil {
		t.Fatal(err)
	}
	cur, ok, err := s.Current(ctx)
	if err != nil || !ok || cur.ID != a.ID || cur.Dispatch != 42 || !cur.Until.Equal(until) {
		t.Fatalf("current after Confirm: %+v %v %v", cur, ok, err)
	}
	b, err := s.Begin(ctx, adminB, run(ViaChief, "0.414.0"), gone)
	if err != nil || b.ID == a.ID || b.By != adminB.UserID {
		t.Fatalf("B's start after A's went stale: %+v, %v", b, err)
	}
	if err := s.End(ctx, adminB, b.ID, "cancelled"); err != nil {
		t.Fatal(err)
	}
	if err := s.End(ctx, adminB, b.ID, "cancelled"); err != nil {
		t.Fatalf("ending twice: %v", err)
	}
	if _, ok, _ := s.Current(ctx); ok {
		t.Fatal("a run is current after the last one ended")
	}
}

// TestTwoStartsAtOnceTakeOneLock: two admins start at once over a run both
// find stale. The holder rule is slow (300 ms) and calls only that first run
// stale, so without the lock both would read it, both end it and both start;
// with it the second waits, finds the first's new run (live) and is refused.
func TestTwoStartsAtOnceTakeOneLock(t *testing.T) {
	s := pgLock(t)
	ctx := context.Background()
	old, err := s.Begin(ctx, adminA, run(ViaHost, "0.413.5"), live)
	if err != nil {
		t.Fatal(err)
	}
	onlyOld := func(r Run) bool { time.Sleep(300 * time.Millisecond); return r.ID == old.ID }
	var wg sync.WaitGroup
	var mu sync.Mutex
	started, refused := 0, 0
	for _, by := range []users.Actor{adminA, adminB} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Begin(ctx, by, run(ViaHost, "0.414.0"), onlyOld)
			mu.Lock()
			defer mu.Unlock()
			var r ErrRunning
			switch {
			case err == nil:
				started++
			case errors.As(err, &r):
				refused++
			default:
				t.Errorf("begin: %v", err)
			}
		}()
	}
	wg.Wait()
	if started != 1 || refused != 1 {
		t.Fatalf("%d started, %d refused; want 1 and 1", started, refused)
	}
}
