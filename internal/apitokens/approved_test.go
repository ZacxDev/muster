package apitokens

import (
	"errors"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
)

// TestPhoneApprovableIsTaskDeliveryAlone pins the allowlist: task-delivery
// may be approved on a phone; full access and every other scope may not.
func TestPhoneApprovableIsTaskDeliveryAlone(t *testing.T) {
	if !PhoneApprovable("task-delivery") {
		t.Fatal("task-delivery is not phone-approvable")
	}
	for _, s := range []string{"full", "", "summary", "agent-create", "account-usage", "content-sets", "Task-Delivery", "task-delivery "} {
		if PhoneApprovable(s) {
			t.Errorf("%q is phone-approvable", s)
		}
	}
}

// TestCreateApprovedMintsOnlyANarrowKey: the store's own wall. A full or any
// other scope is refused ErrNotPhoneApprovable before anything is written,
// whatever the caller checked; a task-delivery key is minted with its machine
// recorded and both audit rows. An approval at or before the session cutoff
// is refused.
func TestCreateApprovedMintsOnlyANarrowKey(t *testing.T) {
	w := newWorld(t)
	ctx := as(w.a, authz.RoleMember)
	now := time.Now()
	for _, scope := range []string{"full", "summary", "agent-create"} {
		if _, _, err := w.s.CreateApproved(ctx, ApprovedMint{Name: "k", Scope: scope, For: "box", Request: 1, ApprovedAt: now}); !errors.Is(err, ErrNotPhoneApprovable) {
			t.Errorf("scope %q: %v, want ErrNotPhoneApprovable", scope, err)
		}
	}
	var n int
	if err := w.pool.QueryRow(sysCtx(), `SELECT count(*) FROM api_tokens WHERE user_id = $1`, w.a).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d keys after refused mints (%v)", n, err)
	}
	tok, rec, err := w.s.CreateApproved(ctx, ApprovedMint{Name: "k", Scope: ScopeTaskDelivery, For: "box", Request: 7, ApprovedAt: now})
	if err != nil || !ShapeOK(tok) || rec.Scope != ScopeTaskDelivery || rec.ApprovedFor != "box" {
		t.Fatalf("the mint: %v %+v", err, rec)
	}
	got, err := w.s.Authenticate(sysCtx(), tok)
	if err != nil || got.ID != rec.ID || got.ApprovedFor != "box" {
		t.Fatalf("authenticate the minted key: %v %+v", err, got)
	}
	var acts int
	if err := w.pool.QueryRow(sysCtx(), `SELECT count(*) FROM audit_log WHERE user_id = $1 AND
		((action = 'api_token.create' AND object = $2) OR (action = 'api_token_request.collected' AND object = 'api_token_request:7'))`,
		w.a, Object(rec.ID)).Scan(&acts); err != nil || acts != 2 {
		t.Fatalf("audit rows: %d (%v), want 2", acts, err)
	}
	// The database's own wall: a full key with approved_for is refused.
	if _, err := w.pool.Exec(sysCtx(), `INSERT INTO api_tokens (user_id, name, token_hash, scope, approved_for) VALUES ($1, 'x', sha256('x'::bytea), 'full', 'box')`, w.a); err == nil {
		t.Error("the database stored a full key approved on a phone")
	}
	if _, err := w.pool.Exec(sysCtx(), `UPDATE users SET sessions_not_before = now() + interval '1 hour' WHERE id = $1`, w.a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.s.CreateApproved(ctx, ApprovedMint{Name: "k2", Scope: ScopeTaskDelivery, For: "box", Request: 8, ApprovedAt: now}); !errors.Is(err, ErrSessionEnded) {
		t.Errorf("an approval before the cutoff: %v, want ErrSessionEnded", err)
	}
}
