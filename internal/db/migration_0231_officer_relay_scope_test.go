package db_test

import (
	"testing"

	"github.com/ZacxDev/muster/internal/db"
)

// TestRLSOnKeepsTheOfficerRelayScope: --rls-on re-applies 0199, whose body
// re-creates api_tokens_scope_check with the five scopes before 0217, 0226
// and 0231. With an officer-relay key stored, that re-application must
// neither fail (its ADD CONSTRAINT would not validate) nor narrow the CHECK:
// after an rls-off/rls-on round trip the key is still there and a new one
// inserts — and an owner-asks one too (0226's widening is kept). CONTROL: a
// scope no migration names is still refused.
func TestRLSOnKeepsTheOfficerRelayScope(t *testing.T) {
	f := newRLSFixture(t, "ms_0231_rls_on")
	relay := func(hash string) error {
		_, err := f.pool.Exec(f.mig, `INSERT INTO api_tokens (user_id, name, token_hash, scope, relay_read_officer, relay_queue_officer)
			VALUES (1, 'relay', sha256($1::bytea), 'officer-relay', 'inbox:a', 'inbox-judge:a')`, []byte(hash))
		return err
	}
	insert := func(hash, scope string) error {
		_, err := f.pool.Exec(f.mig, `INSERT INTO api_tokens (user_id, name, token_hash, scope) VALUES (1, 'k', sha256($1::bytea), $2)`, []byte(hash), scope)
		return err
	}
	if err := relay("h-0231-a"); err != nil {
		t.Fatalf("control: an officer-relay key after migrating: %v", err)
	}
	if err := db.RLSOff(f.base, f.pool); err != nil {
		t.Fatal(err)
	}
	if err := db.RLSOn(f.base, f.pool); err != nil {
		t.Fatalf("--rls-on with an officer-relay key stored: %v", err)
	}
	if err := relay("h-0231-b"); err != nil {
		t.Fatalf("after --rls-off and --rls-on an officer-relay key is refused: %v", err)
	}
	if err := insert("h-0231-c", "owner-asks"); err != nil {
		t.Fatalf("after --rls-off and --rls-on an owner-asks key is refused: %v", err)
	}
	if err := insert("h-0231-d", "no-such-scope"); err == nil {
		t.Error("after --rls-on a key of an unknown scope inserts")
	}
}

// TestAnOfficerRelayKeyIsBoundToTwoDifferentOfficers: 0231's
// api_tokens_relay_officers. An officer-relay key names both officers and
// never the same one twice; no other scope names any. CONTROL: a bound key
// of two different officers inserts.
func TestAnOfficerRelayKeyIsBoundToTwoDifferentOfficers(t *testing.T) {
	f := newRLSFixture(t, "ms_0231_bound")
	ins := func(hash, scope string, read, queue any) error {
		_, err := f.pool.Exec(f.mig, `INSERT INTO api_tokens (user_id, name, token_hash, scope, relay_read_officer, relay_queue_officer)
			VALUES (1, 'k', sha256($1::bytea), $2, $3, $4)`, []byte(hash), scope, read, queue)
		return err
	}
	if err := ins("b-ok", "officer-relay", "inbox:a", "inbox-judge:a"); err != nil {
		t.Fatalf("control: a bound officer-relay key: %v", err)
	}
	for name, c := range map[string]struct {
		scope       string
		read, queue any
	}{
		"relay, no officers":         {"officer-relay", nil, nil},
		"relay, no queue officer":    {"officer-relay", "inbox:a", nil},
		"relay, no read officer":     {"officer-relay", nil, "inbox-judge:a"},
		"relay, one officer twice":   {"officer-relay", "inbox:a", "inbox:a"},
		"full, naming officers":      {"full", "inbox:a", "inbox-judge:a"},
		"owner-asks, naming officer": {"owner-asks", "inbox:a", nil},
	} {
		if err := ins("b-"+name, c.scope, c.read, c.queue); err == nil {
			t.Errorf("%s: inserted; want refused by api_tokens_relay_officers", name)
		}
	}
}
