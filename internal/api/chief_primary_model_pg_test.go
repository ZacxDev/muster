package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/llmproxy"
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

// primaryJustUnderTheCap is a sessPG on a $20 day with spent booked to side
// chat X, the owner's choice the primary's model, and the chief and the
// primary's id. It uses only what the door and the store had before round 1.
func primaryJustUnderTheCap(t *testing.T, spent float64) (*sessPG, agents.Agent, agents.PrimaryModel, int64) {
	t.Helper()
	p := newSessPG(t, 20, 0)
	ctx := asAdmin(context.Background())
	pm := agents.PrimaryModel{Runtime: agents.SessionRuntimeOpencode, Model: "openrouter/vendor-p/model-p3"}
	if err := p.f.srv.ext.Agents.(agents.PrimaryModelStore).SetChiefPrimaryModel(ctx, p.adminChief, pm); err != nil {
		t.Fatal(err)
	}
	if err := chiefusage.NewPG(p.f.pool).Settle(ctx, 0, chiefusage.SessionLLMUsage{SessionID: p.idX,
		Model: "openrouter/vendor-x/model-x1", Day: llmproxy.Day(time.Now()), CostUSD: spent}); err != nil {
		t.Fatalf("book $%.2f: %v", spent, err)
	}
	chief, err := p.f.srv.ext.Agents.Get(ctx, p.adminChief)
	if err != nil {
		t.Fatal(err)
	}
	var primaryID int64
	if err := p.f.pool.QueryRow(p.sys, `SELECT id FROM chat_sessions WHERE session_key = $1`, p.keyPrimary).Scan(&primaryID); err != nil {
		t.Fatal(err)
	}
	return p, chief, pm, primaryID
}

// TestThePrimaryCheckSeesTheDoorsRefusalJustUnderTheCap — PR #1420 round 1 F1,
// through the REAL door: at $19.90 of $20, the door refuses the primary's
// 200 KB request (400, nothing sent), and the primary's check then reports it
// unserved. Red at 9836a0d43: that check asked whether a 0-byte request at
// the floor rates fits ($0.0003 < $0.10: yes), so every delivery went on
// being sent into the refusal until 00:00 UTC.
func TestThePrimaryCheckSeesTheDoorsRefusalJustUnderTheCap(t *testing.T) {
	p, chief, pm, primaryID := primaryJustUnderTheCap(t, 19.90)
	ctx := asAdmin(context.Background())
	if why := p.f.srv.openRouterPrimaryUnserved(ctx, chief, pm, primaryID); why != "" {
		t.Fatalf("control: before any request the check says %q, want served (room for a small request)", why)
	}
	body := fmt.Sprintf(`{"model":"x","stream":true,"max_tokens":1024,"messages":[{"role":"user","content":%q}]}`, strings.Repeat("a", 200<<10))
	w := serveCall(t, p.f.h, http.MethodPost, "/llm/v1/messages?beta=true", strings.NewReader(body), map[string]string{
		"Content-Type": "application/json", "Anthropic-Version": "2023-06-01",
		"Authorization": "Bearer " + tokSessAdminChief, "X-Muster-Token": tokSessAdminChief, ChiefSessionHeader: p.keyPrimary})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "cap") {
		t.Fatalf("precondition: the door on a 200 KB primary request at $19.90: %d %s, want the budget's 400", w.Code, w.Body)
	}
	if n := p.up.calls(); n != 0 {
		t.Fatalf("the refused request reached the provider (%d calls)", n)
	}
	if why := p.f.srv.openRouterPrimaryUnserved(ctx, chief, pm, primaryID); why == "" {
		t.Fatal("after the door refused the primary's request, the primary's check still says served: every delivery " +
			"would be sent into the refusal")
	}
}

// TestThePrimaryCheckPricesARealRequestWithNoRefusalYet — the estimate half
// (another replica's door, whose refusal this process never saw): at $19.97
// the room cannot pay for a primary's request of the floor size, so the check
// refuses with no request seen; and a primary not opened yet (the rollover's
// move back) is priced at no less than the floor either, so $19.95 does not
// move it back.
// Red at 9836a0d43 for both (a 0-byte request at the floor rates fits).
func TestThePrimaryCheckPricesARealRequestWithNoRefusalYet(t *testing.T) {
	t.Run("the primary at $19.97", func(t *testing.T) {
		p, chief, pm, primaryID := primaryJustUnderTheCap(t, 19.97)
		if why := p.f.srv.openRouterPrimaryUnserved(asAdmin(context.Background()), chief, pm, primaryID); why == "" {
			t.Error("at $19.97 of $20 the primary's check says served with no room for a real request")
		}
	})
	t.Run("a new primary at $19.95", func(t *testing.T) {
		p, chief, pm, _ := primaryJustUnderTheCap(t, 19.95)
		if why := p.f.srv.openRouterPrimaryUnserved(asAdmin(context.Background()), chief, pm, 0); why == "" {
			t.Error("at $19.95 of $20 a new primary (the move back) is said servable with no room for a request of the floor size")
		}
	})
}
