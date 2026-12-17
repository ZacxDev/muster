package db_test

import (
	"testing"

	"github.com/ZacxDev/muster/internal/db"
)

// TestAnOfficerItemsReadKeyIsBoundToOneOfficer: 0247's widened
// api_tokens_relay_officers. An officer-items-read key names its read officer
// and NO queue officer; an officer-relay key still names both; no other scope
// names any. CONTROL: a bound key of each kind inserts.
func TestAnOfficerItemsReadKeyIsBoundToOneOfficer(t *testing.T) {
	f := newRLSFixture(t, "ms_0247_bound")
	ins := func(hash, scope string, read, queue any) error {
		_, err := f.pool.Exec(f.mig, `INSERT INTO api_tokens (user_id, name, token_hash, scope, relay_read_officer, relay_queue_officer)
			VALUES (1, 'k', sha256($1::bytea), $2, $3, $4)`, []byte(hash), scope, read, queue)
		return err
	}
	if err := ins("b-ok-items", "officer-items-read", "gtm:a", nil); err != nil {
		t.Fatalf("control: a bound officer-items-read key: %v", err)
	}
	if err := ins("b-ok-relay", "officer-relay", "inbox:a", "inbox-judge:a"); err != nil {
		t.Fatalf("control: a bound officer-relay key: %v", err)
	}
	for name, c := range map[string]struct {
		scope       string
		read, queue any
	}{
		"items-read, no officer":           {"officer-items-read", nil, nil},
		"items-read, a queue officer too":  {"officer-items-read", "gtm:a", "inbox-judge:a"},
		"items-read, a queue officer only": {"officer-items-read", nil, "inbox-judge:a"},
		"relay, no queue officer":          {"officer-relay", "inbox:a", nil},
		"owner-asks, naming an officer":    {"owner-asks", "gtm:a", nil},
		"full, naming an officer":          {"full", "gtm:a", nil},
	} {
		if err := ins("b-"+name, c.scope, c.read, c.queue); err == nil {
			t.Errorf("%s: inserted; want refused by api_tokens_relay_officers", name)
		}
	}
}

// TestRLSOnKeepsTheOfficerItemsReadScope: --rls-on re-applies 0199, whose
// body re-creates api_tokens_scope_check with the five scopes before 0217.
// With an officer-items-read key stored, an rls-off/rls-on round trip must
// neither fail nor narrow the CHECK: the key is still there and a new one
// inserts, and so does an officer-relay one. CONTROL: a scope no migration
// names is still refused.
func TestRLSOnKeepsTheOfficerItemsReadScope(t *testing.T) {
	f := newRLSFixture(t, "ms_0247_rls_on")
	items := func(hash string) error {
		_, err := f.pool.Exec(f.mig, `INSERT INTO api_tokens (user_id, name, token_hash, scope, relay_read_officer)
			VALUES (1, 'items', sha256($1::bytea), 'officer-items-read', 'gtm:a')`, []byte(hash))
		return err
	}
	if err := items("h-0247-a"); err != nil {
		t.Fatalf("control: an officer-items-read key after migrating: %v", err)
	}
	if err := db.RLSOff(f.base, f.pool); err != nil {
		t.Fatal(err)
	}
	if err := db.RLSOn(f.base, f.pool); err != nil {
		t.Fatalf("--rls-on with an officer-items-read key stored: %v", err)
	}
	if err := items("h-0247-b"); err != nil {
		t.Fatalf("after --rls-off and --rls-on an officer-items-read key is refused: %v", err)
	}
	if _, err := f.pool.Exec(f.mig, `INSERT INTO api_tokens (user_id, name, token_hash, scope, relay_read_officer, relay_queue_officer)
		VALUES (1, 'relay', sha256('h-0247-c'::bytea), 'officer-relay', 'inbox:a', 'inbox-judge:a')`); err != nil {
		t.Fatalf("after --rls-off and --rls-on an officer-relay key is refused: %v", err)
	}
	if _, err := f.pool.Exec(f.mig, `INSERT INTO api_tokens (user_id, name, token_hash, scope) VALUES (1, 'k', sha256('h-0247-d'::bytea), 'no-such-scope')`); err == nil {
		t.Error("after --rls-on a key of an unknown scope inserts")
	}
}
