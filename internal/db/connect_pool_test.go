package db_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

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
	q := u.Query()
	if q.Has("jit") {
		t.Fatal("test DSN sets jit; this test needs one that does not")
	}
	q.Set("jit", "on")
	u.RawQuery = q.Encode()

	for _, c := range []struct{ name, dsn, want string }{
		{"the DSN says nothing", dsn, "off"},
		{"the DSN says on", u.String(), "on"},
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
