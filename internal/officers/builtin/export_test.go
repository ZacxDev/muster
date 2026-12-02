package builtin

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// FaultDoubleClaim turns on the conformance suite's fault: a claim of an
// item another instance holds under a live lease succeeds. Test-only.
func (b *Backend) FaultDoubleClaim() { b.faultDoubleClaim = true }

// FaultSpendRead makes the daily budget's spend read fail. Test-only.
func (b *Backend) FaultSpendRead() { b.faultSpendRead = true }

// FaultCapRead makes the stored daily limit and raise read fail. Test-only.
func (b *Backend) FaultCapRead() { b.faultCapRead = true }

// Pool is the store's pool. Test-only.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// InheritRequesterTx is inheritRequesterTx. Test-only.
func InheritRequesterTx(ctx context.Context, tx pgx.Tx, owner int64, officer string, from, to int64) error {
	return inheritRequesterTx(ctx, tx, owner, officer, from, to)
}
