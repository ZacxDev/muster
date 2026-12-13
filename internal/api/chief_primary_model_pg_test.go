package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// TestTheSpendDoorServesThePrimaryOnlyOnTheOwnersChoice — the door's one
// change (chief_primary_model.go): the admin's chief's PRIMARY chat on
// OpenRouter is served, on the sessions' key and booked to it, exactly while
// its model is the owner's stored choice for the primary (migration 0238, the
// real column under the owner's row security), and refused (400, nothing
// sent) with no choice, with a choice of another model, and after the choice
// is cleared. Every other refusal stands with the choice set: another owner's
// session, another agent's of the same owner, a member's chief.
func TestTheSpendDoorServesThePrimaryOnlyOnTheOwnersChoice(t *testing.T) {
	p := newSessPG(t, 0.5, 0)
	st, ok := p.f.srv.ext.Agents.(agents.PrimaryModelStore)
	if !ok {
		t.Fatal("the Postgres agents store has no primary-model half")
	}
	ctx := asAdmin(context.Background())
	set := func(m agents.PrimaryModel) {
		t.Helper()
		if err := st.SetChiefPrimaryModel(ctx, p.adminChief, m); err != nil {
			t.Fatal(err)
		}
		if got, err := st.ChiefPrimaryModel(ctx, p.adminChief); err != nil || got != m {
			t.Fatalf("the choice read back %+v (%v), want %+v", got, err, m)
		}
	}
	refused := func(name, tok, key string) {
		t.Helper()
		if w := p.post(t, tok, key); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, w.Code, w.Body)
		}
	}
	refused("the primary, no choice", tokSessAdminChief, p.keyPrimary)
	set(agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: "openrouter/vendor-x/model-x1"})
	refused("the primary, a choice of another model", tokSessAdminChief, p.keyPrimary)
	if n := p.up.calls(); n != 0 {
		t.Fatalf("%d refused requests reached the provider", n)
	}

	set(agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: "openrouter/vendor-p/model-p3"})
	w := p.post(t, tokSessAdminChief, p.keyPrimary)
	if w.Code != http.StatusOK {
		t.Fatalf("the primary on the owner's choice: %d %s, want served", w.Code, w.Body)
	}
	p.up.mu.Lock()
	auth, model := p.up.auth[0], p.up.model[0]
	p.up.mu.Unlock()
	if auth != "Bearer "+chiefSessionsKey || model != "vendor-p/model-p3" {
		t.Errorf("served on key match %v, model %q; want the sessions' key, the primary's pin", auth == "Bearer "+chiefSessionsKey, model)
	}
	var primaryID int64
	if err := p.f.pool.QueryRow(p.sys, `SELECT id FROM chat_sessions WHERE session_key = $1`, p.keyPrimary).Scan(&primaryID); err != nil {
		t.Fatal(err)
	}
	if n, _, _, _, _, m := p.booked(t, primaryID); n != 1 || m != "openrouter/vendor-p/model-p3" {
		t.Errorf("booked %d requests on %q to the primary, want 1", n, m)
	}

	// Every other refusal stands while the choice is set.
	set(agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: "openrouter/vendor-m/model-m5"})
	refused("another owner's session on the chosen model", tokSessAdminChief, p.keyMember)
	set(agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: "openrouter/vendor-w/model-w4"})
	refused("another agent's session on the chosen model", tokSessAdminChief, p.keyWorker)
	refused("a member's chief", tokSessMemberChief, p.keyMember)

	set(agents.PrimaryModel{})
	refused("the primary, the choice cleared", tokSessAdminChief, p.keyPrimary)
	if n := p.up.calls(); n != 1 {
		t.Fatalf("upstream calls = %d, want 1 (only the served one)", n)
	}
}

// TestThePrimaryModelColumnsKeepTheirShape: the store refuses a runtime muster
// does not name and a runtime with no model before writing, and the 0238 CHECK
// refuses a half-written pair written past the store (a runtime alone, a
// model alone, an empty model, a runtime muster does not name); a whole pair
// passes (the control).
func TestThePrimaryModelColumnsKeepTheirShape(t *testing.T) {
	p := newSessPG(t, 0.5, 0)
	st := p.f.srv.ext.Agents.(agents.PrimaryModelStore)
	ctx := asAdmin(context.Background())
	for _, bad := range []agents.PrimaryModel{{Runtime: "legacy", Model: "x"}, {Runtime: agents.SessionRuntimeClaudeCode}, {Model: "opus"}} {
		if err := st.SetChiefPrimaryModel(ctx, p.adminChief, bad); err == nil {
			t.Errorf("the store took %+v", bad)
		}
	}
	for _, q := range []string{
		`UPDATE agents SET chief_primary_runtime = 'opencode' WHERE id = $1`,
		`UPDATE agents SET chief_primary_model = 'opus' WHERE id = $1`,
		`UPDATE agents SET chief_primary_runtime = 'opencode', chief_primary_model = '' WHERE id = $1`,
		`UPDATE agents SET chief_primary_runtime = 'legacy', chief_primary_model = 'opus' WHERE id = $1`,
	} {
		if _, err := p.f.pool.Exec(p.sys, q, p.adminChief); err == nil {
			t.Errorf("the CHECK took %s", q)
		}
	}
	if _, err := p.f.pool.Exec(p.sys, `UPDATE agents SET chief_primary_runtime = 'claude-code', chief_primary_model = 'opus' WHERE id = $1`, p.adminChief); err != nil {
		t.Errorf("control: the CHECK refused a whole pair: %v", err)
	}
	if _, err := p.f.pool.Exec(p.sys, `UPDATE agents SET chief_primary_runtime = NULL, chief_primary_model = NULL WHERE id = $1`, p.adminChief); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ChiefPrimaryModel(ctx, p.adminChief); err != nil || got.Set() {
		t.Errorf("after the refusals the choice is %+v (%v), want none", got, err)
	}
}
