package agents

import (
	"errors"
	"testing"
)

// THE CHIEF'S MOVE FROM ITS CONTAINER TO A MACHINE, AND BACK (three components
// PR 5c), at the store: SwapForHostRow and DeleteHostRow on a real Postgres.

// TestSwappingAProvisionedRowForAHostRowIsOneTransaction: the provisioned row
// is replaced by a host row of the same name, its chat history going with it;
// an insert the table refuses (a host name its CHECK rejects) keeps the OLD
// row — never neither; and a row that is not that provisioned row (already a
// host row: a retry, or gone) is ErrSwapGone with nothing written.
func TestSwappingAProvisionedRowForAHostRowIsOneTransaction(t *testing.T) {
	f := newReapFixture(t)
	old := f.agent(t, "swap-old", StatusRunning, "")
	sess, err := f.store.CreateSession(f.ctx, old.ID, old.Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.AddChatMessage(f.ctx, ChatMessage{AgentID: old.ID, SessionID: sess.ID, Role: "user", Content: "a turn the pod chief took"}); err != nil {
		t.Fatal(err)
	}
	want := Agent{Name: old.Name, DisplayName: "chief", DisplayNameSource: NameSystem, Status: StatusStopped, Kind: KindGateway,
		RunsOnHost: "host-swap", OwnerID: old.OwnerID}
	// 1. Refused by the table (an uppercase host name): the old row stays.
	bad := want
	bad.RunsOnHost = "Host_Swap"
	if _, err := f.store.SwapForHostRow(f.ctx, old.ID, bad); err == nil {
		t.Fatal("a host row the table refuses was inserted")
	}
	if got, err := f.store.Get(f.ctx, old.ID); err != nil || got.RunsOnHost != "" || got.Name != old.Name {
		t.Fatalf("after a refused insert the old row is %+v (%v); want it kept", got, err)
	}
	// 2. The swap.
	got, err := f.store.SwapForHostRow(f.ctx, old.ID, want)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupAgent(f.ctx, f.store.pool, got.ID) })
	if got.ID == old.ID || got.Name != old.Name || got.RunsOnHost != "host-swap" || got.Provisioned() || got.Namespace != "" {
		t.Fatalf("the new row is %+v", got)
	}
	if _, err := f.store.Get(f.ctx, old.ID); err == nil {
		t.Fatal("the old row is still there")
	}
	if byName, err := f.store.GetByName(f.ctx, old.Name); err != nil || byName.ID != got.ID {
		t.Fatalf("the name reads %+v (%v); want the new row", byName, err)
	}
	if ss, _ := f.store.ListSessions(f.ctx, old.ID); len(ss) != 0 {
		t.Fatalf("the old row's chat sessions survived: %d", len(ss))
	}
	// 3. A retry: the row named is no longer that provisioned row.
	if _, err := f.store.SwapForHostRow(f.ctx, old.ID, want); !errors.Is(err, ErrSwapGone) {
		t.Fatalf("a second swap of the same row: %v, want ErrSwapGone", err)
	}
	if _, err := f.store.SwapForHostRow(f.ctx, got.ID, want); !errors.Is(err, ErrSwapGone) {
		t.Fatalf("a swap of the HOST row: %v, want ErrSwapGone", err)
	}
	// A provisioned row is never inserted by the swap.
	other := f.agent(t, "swap-other", StatusRunning, "")
	if _, err := f.store.SwapForHostRow(f.ctx, other.ID, Agent{Name: other.Name, OwnerID: other.OwnerID}); err == nil {
		t.Fatal("a swap inserted a provisioned row")
	}
	if g, err := f.store.Get(f.ctx, other.ID); err != nil || g.ID != other.ID {
		t.Fatalf("a refused swap removed the row: %v", err)
	}
}

// TestDeleteHostRowDeletesOnlyAHostRow: a host row goes; a provisioned row
// (which only its provisioner removes) is never deleted by it.
func TestDeleteHostRowDeletesOnlyAHostRow(t *testing.T) {
	f := newReapFixture(t)
	pod := f.agent(t, "delhost-pod", StatusRunning, "")
	host, err := f.store.Create(f.ctx, Agent{Name: "delhost-host-" + f.stamp, Status: StatusStopped, RunsOnHost: "host-del"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupAgent(f.ctx, f.store.pool, host.ID) })
	if gone, err := f.store.DeleteHostRow(f.ctx, pod.ID); err != nil || gone {
		t.Fatalf("a provisioned row: gone %v (%v)", gone, err)
	}
	if _, err := f.store.Get(f.ctx, pod.ID); err != nil {
		t.Fatal("the provisioned row was deleted")
	}
	if gone, err := f.store.DeleteHostRow(f.ctx, host.ID); err != nil || !gone {
		t.Fatalf("the host row: gone %v (%v)", gone, err)
	}
	if _, err := f.store.Get(f.ctx, host.ID); err == nil {
		t.Fatal("the host row is still there")
	}
}
