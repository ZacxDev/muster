package db_test

import (
	"context"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// TestConnectAppliesThePoolDefaults pins the Connect -> poolConfig seam: a pool
// opened through db.Connect with a DSN that names no pool_* key gets muster's
// size and idle timeout. poolConfig's own tests cannot see Connect going back
// to pgxpool.ParseConfig(dsn); this one can.
func TestConnectAppliesThePoolDefaults(t *testing.T) {
	dsn := dbtest.DSN(t) // skips, or fails, per MUSTER_TEST_REQUIRE_DB
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse test DSN: %v", err)
	}
	for k := range u.Query() {
		if strings.HasPrefix(k, "pool_") {
			t.Fatalf("test DSN sets %s; this test needs a DSN with no pool params", k)
		}
	}

	ctx, cancel := context.WithTimeout(db.AsMigratorForTest(context.Background()), time.Minute)
	defer cancel()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	if got := pool.Config().MaxConns; got != 8 {
		t.Errorf("MaxConns = %d, want 8", got)
	}
	if got := pool.Config().MaxConnIdleTime; got != 5*time.Minute {
		t.Errorf("MaxConnIdleTime = %s, want 5m", got)
	}
}

// TestConnectTurnsJITOffUnlessTheDSNSetsIt: what the server itself says jit is on a
// connection from Connect. Postgres's own default is on, so the first case is red without
// Connect's.
func TestConnectTurnsJITOffUnlessTheDSNSetsIt(t *testing.T) {
	dsn := dbtest.DSN(t) // skips, or fails, per MUSTER_TEST_REQUIRE_DB
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse test DSN: %v", err)
	}
	if q := u.Query(); q.Has("jit") || q.Has("options") {
		t.Fatal("test DSN sets jit or options; this test needs one that does not")
	}
	with := func(key, value string) string {
		q, u := u.Query(), *u
		q.Set(key, value)
		u.RawQuery = q.Encode()
		return u.String()
	}

	for _, c := range []struct{ name, dsn, want string }{
		{"the DSN says nothing", dsn, "off"},
		{"the DSN says on", with("jit", "on"), "on"},
		{"the DSN says on in options", with("options", "-c jit=on"), "on"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(db.AsMigratorForTest(context.Background()), time.Minute)
			defer cancel()
			pool, err := db.Connect(ctx, c.dsn)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			defer pool.Close()
			var got string
			if err := pool.QueryRow(ctx, `SHOW jit`).Scan(&got); err != nil {
				t.Fatalf("show jit: %v", err)
			}
			if got != c.want {
				t.Errorf("jit = %s, want %s", got, c.want)
			}
		})
	}
}

// TestJITStaysOffWhenAConnectionIsReused: jit is set once per connection, so the release
// hook's reset and the next acquire's role switch must both leave it. One connection, and
// its backend's pid, show that the second acquire had the same one.
func TestJITStaysOffWhenAConnectionIsReused(t *testing.T) {
	u, err := url.Parse(dbtest.DSN(t)) // skips, or fails, per MUSTER_TEST_REQUIRE_DB
	if err != nil {
		t.Fatalf("parse test DSN: %v", err)
	}
	q := u.Query()
	q.Set("pool_max_conns", "1")
	u.RawQuery = q.Encode()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := db.Connect(ctx, u.String())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	read := func(ctx context.Context) (pid int, role, jit string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT pg_backend_pid(), current_user::text, current_setting('jit')`).Scan(&pid, &role, &jit); err != nil {
			t.Fatalf("read the connection: %v", err)
		}
		return pid, role, jit
	}
	pid1, role1, jit1 := read(db.AsMigratorForTest(ctx)) // the login role
	pid2, role2, jit2 := read(dbtest.AsOperator(ctx))    // released, then the application role
	if pid1 != pid2 || role1 == role2 || role2 != db.AppRole {
		t.Fatalf("backend %d as %s, then %d as %s: want one connection and a role switch to %s", pid1, role1, pid2, role2, db.AppRole)
	}
	if jit1 != "off" || jit2 != "off" {
		t.Errorf("jit = %s, then %s once reused; want off both times", jit1, jit2)
	}
}

// jitTracer counts the statements its pool's tracer sees, and those that set jit.
type jitTracer struct{ all, jit atomic.Int64 }

func (c *jitTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	c.all.Add(1)
	if strings.HasPrefix(d.SQL, "SET jit") {
		c.jit.Add(1)
	}
	return ctx
}
func (c *jitTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestTheTracerDoesNotSeeJITTurnedOff: the statement that sets a new connection up is in
// no caller's trace or count, though it ran: jit is off on the connection a traced, empty
// pool opened.
func TestTheTracerDoesNotSeeJITTurnedOff(t *testing.T) {
	ctx, cancel := context.WithTimeout(db.AsMigratorForTest(context.Background()), time.Minute)
	defer cancel()
	base, err := db.Connect(ctx, dbtest.DSN(t)) // skips, or fails, per MUSTER_TEST_REQUIRE_DB
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer base.Close()
	tr := &jitTracer{}
	cfg := base.Config()
	cfg.ConnConfig.Tracer = tr
	traced, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open the traced pool: %v", err)
	}
	defer traced.Close()
	var jit string
	if err := traced.QueryRow(ctx, `SELECT current_setting('jit')`).Scan(&jit); err != nil {
		t.Fatalf("read jit: %v", err)
	}
	if jit != "off" || tr.all.Load() == 0 {
		t.Fatalf("control: jit = %s, want off; the tracer saw %d statements, want some", jit, tr.all.Load())
	}
	if n := tr.jit.Load(); n != 0 {
		t.Errorf("the tracer saw jit being set %d times, want none", n)
	}
}
