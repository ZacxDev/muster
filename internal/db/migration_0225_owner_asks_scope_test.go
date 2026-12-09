package db_test

import (
	"testing"

	"github.com/ZacxDev/muster/internal/db"
)

// TestRLSOnKeepsTheOwnerAsksScope: --rls-on re-applies 0199, whose body
// re-creates api_tokens_scope_check with the five scopes before 0217 and
// 0225. With an owner-asks key stored, that re-application must neither fail
// (its ADD CONSTRAINT would not validate) nor narrow the CHECK: after an
// rls-off/rls-on round trip the key is still there and a new one inserts —
// and a task-delivery one too (0217's widening is kept). CONTROL: a scope no
// migration names is still refused.
func TestRLSOnKeepsTheOwnerAsksScope(t *testing.T) {
	f := newRLSFixture(t, "ms_0225_rls_on")
	insert := func(hash, scope string) error {
		_, err := f.pool.Exec(f.mig, `INSERT INTO api_tokens (user_id, name, token_hash, scope) VALUES (1, 'asks', sha256($1::bytea), $2)`, []byte(hash), scope)
		return err
	}
	if err := insert("h-0225-a", "owner-asks"); err != nil {
		t.Fatalf("control: an owner-asks key after migrating: %v", err)
	}
	if err := db.RLSOff(f.base, f.pool); err != nil {
		t.Fatal(err)
	}
	if err := db.RLSOn(f.base, f.pool); err != nil {
		t.Fatalf("--rls-on with an owner-asks key stored: %v", err)
	}
	if err := insert("h-0225-b", "owner-asks"); err != nil {
		t.Fatalf("after --rls-off and --rls-on an owner-asks key is refused: %v", err)
	}
	if err := insert("h-0225-c", "task-delivery"); err != nil {
		t.Fatalf("after --rls-off and --rls-on a task-delivery key is refused: %v", err)
	}
	if err := insert("h-0225-d", "no-such-scope"); err == nil {
		t.Error("after --rls-on a key of an unknown scope inserts")
	}
}
