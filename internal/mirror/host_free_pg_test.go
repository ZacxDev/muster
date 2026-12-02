package mirror

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
)

// TestCreateTokenIfFreeIsOneKeyPerNameAtomically: a second live key for one
// (owner, host) is refused, another owner's key under the name is not in the
// way, a revoked one frees it — and the check and the insert hold
// HostLockSQL, so a mint racing another that is about to take the name waits
// for it and then refuses, rather than minting a second key.
func TestCreateTokenIfFreeIsOneKeyPerNameAtomically(t *testing.T) {
	s, pool, _ := pgStore(t)
	sys := authz.System(context.Background())
	host := fmt.Sprintf("free-%d", time.Now().UnixNano()%1_000_000_000)
	t.Cleanup(func() { _, _ = pool.Exec(sys, `DELETE FROM mirror_tokens WHERE host = $1`, host) })

	_, first, err := s.CreateTokenIfFree(user(1), host)
	if err != nil {
		t.Fatal(err)
	}
	var taken *HostTakenError
	if _, _, err := s.CreateTokenIfFree(user(1), host); !errors.As(err, &taken) || taken.ID != first.ID {
		t.Fatalf("a second key for %s: %v; want HostTakenError naming %d", host, err, first.ID)
	}
	if _, _, err := s.CreateTokenIfFree(user(2), host); err != nil {
		t.Fatalf("another owner's key under the name: %v", err)
	}
	if ok, err := s.RevokeToken(user(1), first.ID); err != nil || !ok {
		t.Fatalf("revoke: %v %v", ok, err)
	}

	// The race: another transaction holds the lock and is about to insert a
	// live key for host. CreateTokenIfFree must wait, then see it.
	ctx := user(1)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, HostLockSQL, host); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := s.CreateTokenIfFree(user(1), host)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the mint did not wait for the lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	var racer int64
	if err := tx.QueryRow(ctx, `INSERT INTO mirror_tokens (host, token_hash) VALUES ($1, $2) RETURNING id`, host, HashToken("mmt_racer-"+host)).Scan(&racer); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.As(err, &taken) || taken.ID != racer {
			t.Fatalf("the racing mint: %v; want HostTakenError naming %d", err, racer)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the racing mint never returned")
	}
}
