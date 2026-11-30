package plugins

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// TestTakeExpiredPairsTakesEachExpiredPendingRequestOnce is the SQL half of
// "a pairing request's notification is withdrawn once" (TakeExpiredPairs,
// push_withdrawn_at, migration 0192): of five requests, only the pending ones
// expired at or before now (one exactly at now: the boundary is inclusive)
// with their notification still out are taken, and taking again returns
// nothing. The server half (what it does with what is taken) is
// internal/api TestADecidedOrExpiredPairingRequestIsWithdrawnOnce, with no
// database.
//
// No sweep and no timer: the store is called twice with one fixed instant.
func TestTakeExpiredPairsTakesEachExpiredPendingRequestOnce(t *testing.T) {
	s, _, dsn := pgStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	hash := strings.Repeat("a", 64)
	dbtest.OwnerExec(t, dsn, `TRUNCATE plugin_pair_requests`)
	// Under scope 'all' so the rows go in whatever the login role's RLS.
	dbtest.OwnerExec(t, dsn, `SELECT set_config('muster.scope', 'all', false);
		INSERT INTO plugin_pair_requests (id, owner_id, public_id, name, label, data_scope, capabilities,
			code_hash, poll_secret_hash, status, created_at, expires_at, decided_at, push_withdrawn_at)
		OVERRIDING SYSTEM VALUE VALUES
		(901, 2, 'take-expired-pending-1', 'expired-pending', 'x', 'example', '{messages}', '`+hash+`', '`+hash+`',
			'pending', '`+now.Add(-time.Hour).Format(time.RFC3339)+`', '`+now.Add(-time.Second).Format(time.RFC3339)+`', NULL, NULL),
		(902, 2, 'take-pending-unexpired', 'pending-live', 'x', 'example', '{messages}', '`+hash+`', '`+hash+`',
			'pending', '`+now.Add(-time.Hour).Format(time.RFC3339)+`', '`+now.Add(time.Hour).Format(time.RFC3339)+`', NULL, NULL),
		(903, 2, 'take-approved-expired0', 'approved', 'x', 'example', '{messages}', '`+hash+`', '`+hash+`',
			'approved', '`+now.Add(-time.Hour).Format(time.RFC3339)+`', '`+now.Add(-time.Second).Format(time.RFC3339)+`',
			'`+now.Add(-time.Minute).Format(time.RFC3339)+`', NULL),
		(904, 2, 'take-expired-withdrawn', 'expired-withdrawn', 'x', 'example', '{messages}', '`+hash+`', '`+hash+`',
			'pending', '`+now.Add(-time.Hour).Format(time.RFC3339)+`', '`+now.Add(-time.Second).Format(time.RFC3339)+`', NULL,
			'`+now.Add(-time.Minute).Format(time.RFC3339)+`'),
		(905, 3, 'take-expires-at-now-00', 'expires-now', 'x', 'example', '{messages}', '`+hash+`', '`+hash+`',
			'pending', '`+now.Add(-time.Hour).Format(time.RFC3339)+`', '`+now.Format(time.RFC3339)+`', NULL, NULL)`)

	ctx := authz.System(context.Background())
	first, err := s.TakeExpiredPairs(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(first, func(a, b ExpiredPair) int { return int(a.ID - b.ID) })
	if want := []ExpiredPair{{ID: 901, OwnerID: 2}, {ID: 905, OwnerID: 3}}; !slices.Equal(first, want) {
		t.Fatalf("the first take = %+v, want exactly the pending requests expired at or before now whose notification is out: %+v", first, want)
	}
	second, err := s.TakeExpiredPairs(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 0 {
		t.Fatalf("the second take = %+v, want none: each expired request is taken once", second)
	}
}
