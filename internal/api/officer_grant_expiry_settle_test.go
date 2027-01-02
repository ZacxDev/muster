package api

import (
	"context"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/connectors"
)

// TestTheSweepSettlesAnExpiredGrantsBlocksWithoutReRunning: an expired grant
// (migration 0229) can never serve the item again — renewing it is a NEW
// request, whose own approval re-runs what blocks on it — so the sweep
// (settleGrantBlocks) settles its blocks and re-runs none, for a row marked
// 'expired' and for an approval past its expiry not yet marked. CONTROL: the
// same blocks while the grant is still pending are left alone.
func TestTheSweepSettlesAnExpiredGrantsBlocksWithoutReRunning(t *testing.T) {
	for _, shape := range []string{"marked expired", "approved past its expiry"} {
		t.Run(shape, func(t *testing.T) {
			r := newRerunRig(t)
			item := r.held("example-org/example-infra#6401")
			r.refuse(rrDriverC)
			r.hq.Escalate(item)
			before := r.blocks(rrDriver)
			if before == 0 {
				t.Fatal("fixture: no block on the driver grant")
			}
			r.s.sweepConnectorBlocks(context.Background())
			if n := r.blocks(rrDriver); n != before {
				t.Fatalf("control: the sweep changed the pending grant's blocks %d -> %d", before, n)
			}
			past := time.Now().Add(-time.Minute)
			r.conn.mu.Lock()
			r.conn.grants[rrDriver].ExpiresAt = &past
			if shape == "marked expired" {
				r.conn.grants[rrDriver].Status = connectors.StatusExpired
			} else {
				r.conn.grants[rrDriver].Status = connectors.StatusApproved
			}
			r.conn.mu.Unlock()
			r.s.sweepConnectorBlocks(context.Background())
			if n := r.blocks(rrDriver); n != 0 {
				t.Fatalf("%d blocks on the %s grant after the sweep, want 0; log:\n%s", n, shape, r.logs.String())
			}
			if got := r.hq.Reruns(); len(got) != 0 {
				t.Fatalf("the sweep re-ran %+v for a %s grant; want nothing", got, shape)
			}
		})
	}
}
