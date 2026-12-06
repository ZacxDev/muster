package agentprovision

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/provision"
)

// TestRetireInstanceRemovesTheInstanceAndKeepsTheRow (three components PR
// 5c, the chief's move from its pod to a machine): the instance is removed
// and the row is NEVER deleted — the caller replaces it in one transaction —
// and is marked stopped once nothing is left (removed, or already absent on a
// retry). A teardown that removed nothing keeps the row unmarked-stopped and
// says so, wrapping the driver's error. A host row is refused before the
// driver is asked.
func TestRetireInstanceRemovesTheInstanceAndKeepsTheRow(t *testing.T) {
	for _, tc := range []struct {
		name        string
		destroyErr  error
		wantStopped bool
	}{
		{"removed", nil, true},
		{"already absent (a retry)", fmt.Errorf("gone: %w", provision.ErrNotFound), true},
		{"backend unreachable", fmt.Errorf("dial tcp: %w", provision.ErrBlind), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, store, driver := newAdapter(t, nil)
			seedInstance(t, a, store, driver)
			driver.destroyErr = tc.destroyErr
			err := a.RetireInstance(context.Background(), fixtureAgentID)
			if driver.destroys != 1 {
				t.Fatalf("positive control FAILED: the driver's Destroy ran %d times, want 1", driver.destroys)
			}
			if store.called("Delete") {
				t.Fatalf("RetireInstance deleted the row; it must keep it.\n  store calls: %s", store.transcript())
			}
			stopped := strings.Contains(store.transcript(), "UpdateStatus(4291,stopped,")
			if stopped != tc.wantStopped {
				t.Fatalf("marked stopped = %v, want %v.\n  store calls: %s", stopped, tc.wantStopped, store.transcript())
			}
			if tc.wantStopped && err != nil {
				t.Fatalf("RetireInstance: %v", err)
			}
			if !tc.wantStopped && !errors.Is(err, tc.destroyErr) {
				t.Fatalf("a failed teardown: %v, want it to wrap %v", err, tc.destroyErr)
			}
		})
	}
	// A host row: refused, the driver never asked.
	a, store, driver := newAdapter(t, nil)
	seedInstance(t, a, store, driver)
	store.agent.RunsOnHost = "host-retire"
	if err := a.RetireInstance(context.Background(), fixtureAgentID); !errors.Is(err, agents.ErrHostRow) || driver.destroys != 0 {
		t.Fatalf("a host row: %v (driver destroys %d), want ErrHostRow and no driver call", err, driver.destroys)
	}
}
