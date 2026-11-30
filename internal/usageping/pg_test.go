package usageping

import (
	"context"
	"io"
	"log"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
)

func pgPool(t *testing.T) (*pgxpool.Pool, string) {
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
	dbtest.OwnerExec(t, dsn, `TRUNCATE usage_ping`)
	return pool, dsn
}

// TestPGKeepsOneIDAcrossRestarts: the first Load writes an id; a new PG over
// a new pool (a restart) reads the same one, with the attempt MarkSent
// recorded; emptying the table (another database) gives another id.
func TestPGKeepsOneIDAcrossRestarts(t *testing.T) {
	pool, dsn := pgPool(t)
	ctx := context.Background()
	first, err := NewPG(pool).Load(ctx)
	if err != nil || !ValidInstallID(first.InstallID) || !first.LastSent.IsZero() {
		t.Fatalf("first load: %+v %v", first, err)
	}
	when := time.Date(2030, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := NewPG(pool).MarkSent(ctx, when); err != nil {
		t.Fatal(err)
	}
	pool2, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool2.Close()
	again, err := NewPG(pool2).Load(ctx)
	if err != nil || again.InstallID != first.InstallID || !again.LastSent.Equal(when) {
		t.Fatalf("after a restart: %+v %v; want id %s, last sent %s", again, err, first.InstallID, when)
	}
	dbtest.OwnerExec(t, dsn, `TRUNCATE usage_ping`)
	other, err := NewPG(pool2).Load(ctx)
	if err != nil || !ValidInstallID(other.InstallID) || other.InstallID == first.InstallID {
		t.Fatalf("a new database: %+v %v; want a different id than %s", other, err, first.InstallID)
	}
}

// TestPGIsInvisibleToAUser: the row is under forced row-level security with
// a system-only policy, so a user's principal reads nothing.
func TestPGIsInvisibleToAUser(t *testing.T) {
	pool, dsn := pgPool(t)
	ctx := context.Background()
	if _, err := NewPG(pool).Load(ctx); err != nil {
		t.Fatal(err)
	}
	// Positive control: the row exists (read as the table's owner).
	var owner int
	if err := mustConnectOwner(t, dsn).QueryRow(ctx, `SELECT count(*) FROM usage_ping`).Scan(&owner); err != nil || owner != 1 {
		t.Fatalf("owner sees %d rows (%v), want 1", owner, err)
	}
	var n int
	if err := pool.QueryRow(dbtest.AsOperator(ctx), `SELECT count(*) FROM usage_ping`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("the operator's principal sees %d rows, want 0", n)
	}
}

// mustConnectOwner is a plain pool as the DSN's login role, with none of
// db.Connect's role switching: the test server's superuser, which row-level
// security does not apply to.
func mustConnectOwner(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	p, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}
