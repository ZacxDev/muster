package apitokens

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
	mt := mirrorTokenFor(t, w, w.a, "box")
	for _, scope := range []string{"full", "summary", "agent-create"} {
		if _, _, err := w.s.CreateApproved(ctx, ApprovedMint{Name: "k", Scope: scope, For: "box", MirrorToken: mt, Via: ApprovedViaPhone, Request: 1, ApprovedAt: now}); !errors.Is(err, ErrNotPhoneApprovable) {
			t.Errorf("scope %q: %v, want ErrNotPhoneApprovable", scope, err)
		}
	}
	var n int
	if err := w.pool.QueryRow(sysCtx(), `SELECT count(*) FROM api_tokens WHERE user_id = $1`, w.a).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d keys after refused mints (%v)", n, err)
	}
	tok, rec, err := w.s.CreateApproved(ctx, ApprovedMint{Name: "k", Scope: ScopeTaskDelivery, For: "box", MirrorToken: mt, Via: ApprovedViaPhone, Request: 7, ApprovedAt: now})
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
	if _, err := w.pool.Exec(sysCtx(), `INSERT INTO api_tokens (user_id, name, token_hash, scope, approved_for, approved_via) VALUES ($1, 'x', sha256('x'::bytea), 'full', 'box', 'phone')`, w.a); err == nil {
		t.Error("the database stored a full key approved on a phone")
	}
	if _, err := w.pool.Exec(sysCtx(), `UPDATE users SET sessions_not_before = now() + interval '1 hour' WHERE id = $1`, w.a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.s.CreateApproved(ctx, ApprovedMint{Name: "k2", Scope: ScopeTaskDelivery, For: "box", MirrorToken: mt, Via: ApprovedViaPhone, Request: 8, ApprovedAt: now}); !errors.Is(err, ErrSessionEnded) {
		t.Errorf("an approval before the cutoff: %v, want ErrSessionEnded", err)
	}
}

// mirrorTokenFor inserts a live mirror token row of owner for host and
// returns its id.
func mirrorTokenFor(t *testing.T, w world, owner int64, host string) int64 {
	t.Helper()
	sum := sha256.Sum256([]byte(fmt.Sprintf("mt-%d-%s-%d", owner, host, time.Now().UnixNano())))
	var id int64
	if err := w.pool.QueryRow(sysCtx(), `INSERT INTO mirror_tokens (owner_id, host, token_hash) VALUES ($1, $2, $3) RETURNING id`,
		owner, host, hex.EncodeToString(sum[:])).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = w.pool.Exec(sysCtx(), `DELETE FROM api_tokens WHERE approved_mirror_token_id = $1`, id)
		_, _ = w.pool.Exec(sysCtx(), `DELETE FROM mirror_tokens WHERE id = $1`, id)
	})
	return id
}

// TestAnApprovedKeyDiesWithItsMachine: the trigger (0219). Revoking the
// requesting mirror token revokes its keys in the same statement and marks
// them; another machine's key is untouched; a mint for a revoked machine, or
// for another owner's machine, is refused ErrMachineRevoked.
func TestAnApprovedKeyDiesWithItsMachine(t *testing.T) {
	w := newWorld(t)
	ctx := as(w.a, authz.RoleMember)
	now := time.Now()
	mtA, mtB := mirrorTokenFor(t, w, w.a, "box-a"), mirrorTokenFor(t, w, w.a, "box-b")
	mint := func(mt int64, host string) (string, error) {
		tok, _, err := w.s.CreateApproved(ctx, ApprovedMint{Name: "k", Scope: ScopeTaskDelivery, For: host, MirrorToken: mt, Via: ApprovedViaPhone, Request: 1, ApprovedAt: now})
		return tok, err
	}
	keyA, err := mint(mtA, "box-a")
	if err != nil {
		t.Fatal(err)
	}
	keyB, err := mint(mtB, "box-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(ctx, `UPDATE mirror_tokens SET revoked_at = now() WHERE id = $1`, mtA); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Authenticate(sysCtx(), keyA); !errors.Is(err, ErrBadToken) {
		t.Fatalf("machine A's key after its revoke: %v", err)
	}
	if got, err := w.s.Authenticate(sysCtx(), keyB); err != nil || got.RevokedWithMachine {
		t.Fatalf("machine B's key: %v %+v", err, got)
	}
	var marked bool
	if err := w.pool.QueryRow(sysCtx(), `SELECT revoked_with_machine FROM api_tokens WHERE token_hash = $1`, Hash(keyA)).Scan(&marked); err != nil || !marked {
		t.Fatalf("machine A's key is not marked revoked with its machine: %v %v", marked, err)
	}
	if _, err := mint(mtA, "box-a"); !errors.Is(err, ErrMachineRevoked) {
		t.Fatalf("a mint for a revoked machine: %v", err)
	}
	mtOther := mirrorTokenFor(t, w, w.b, "box-c")
	if _, err := mint(mtOther, "box-c"); !errors.Is(err, ErrMachineRevoked) {
		t.Fatalf("a mint naming another owner's machine: %v", err)
	}
}
