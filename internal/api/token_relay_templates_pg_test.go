package api

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestAnOfficerRelayKeyReadsItsOfficersTemplatesWithTodaysUse: GET
// /api/token-relay/templates is the READ officer's approved templates exactly
// as officer_content_due lists them, each with used_today — how many drafts
// its set's templates on its venue approved today (the count the cap is
// checked against). Two openers approved with no click: used_today is 2.
// A key bound the other way round (its read officer has no templates) reads
// none.
func TestAnOfficerRelayKeyReadsItsOfficersTemplatesWithTodaysUse(t *testing.T) {
	w := newContentWorld(t)
	const judge = "marketing:relayjudge"
	if err := w.store.PutDef(w.ctx, 1, builtin.Def{Officer: judge, Enabled: true, Mode: "shadow"}); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"ada", "ben"} {
		w.engagement(h, "reply", "r-"+h, "how does it work?")
	}
	cs := w.approveSet(t, w.createTemplateSet(t, 5, openerTemplate()).ID)
	tm := cs.Templates[0]
	for _, h := range []string{"ada", "ben"} {
		id, out := w.dmFrom(h, "r-"+h, tm.ID, "Name")
		if id == 0 {
			t.Fatalf("file the opener to %s: %s", h, out)
		}
		if st := w.checkedStatus(t, id); st != "approved" {
			t.Fatalf("the opener to %s, checked: %s; want approved", h, st)
		}
	}
	mint := func(read, queue string) string {
		tok, err := apitokens.New()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.f.pool.Exec(authz.System(context.Background()), `INSERT INTO api_tokens (user_id, name, token_hash, scope, relay_read_officer, relay_queue_officer)
			VALUES (1, 'relay', $1, 'officer-relay', $2, $3)`, apitokens.Hash(tok), read, queue); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = w.f.pool.Exec(authz.System(context.Background()), `DELETE FROM api_tokens WHERE token_hash = $1`, apitokens.Hash(tok))
		})
		return tok
	}
	key := mint(builtinOfficerID, judge)
	rec := w.do(http.MethodGet, "/api/token-relay/templates", "", bearerTok(key))
	if rec.Code != http.StatusOK {
		t.Fatalf("templates: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		Templates []map[string]any `json:"templates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Templates) != 1 {
		t.Fatalf("templates: %s (%v); want one", rec.Body, err)
	}
	if u, ok := got.Templates[0]["used_today"].(float64); !ok || u != 2 {
		t.Fatalf("used_today: %v; want 2 (two openers approved today)", got.Templates[0]["used_today"])
	}
	// Everything else is officer_content_due's template, field for field.
	var due struct {
		Templates []map[string]any `json:"templates"`
	}
	if err := json.Unmarshal([]byte(w.call("officer_content_due", `{}`)), &due); err != nil || len(due.Templates) != 1 {
		t.Fatalf("officer_content_due: %v", err)
	}
	delete(got.Templates[0], "used_today")
	if !reflect.DeepEqual(got.Templates[0], due.Templates[0]) {
		t.Fatalf("the key's template differs from officer_content_due's:\n key: %v\n due: %v", got.Templates[0], due.Templates[0])
	}
	// Bound the other way round: its read officer has no approved templates.
	back := mint(judge, builtinOfficerID)
	if rec := w.do(http.MethodGet, "/api/token-relay/templates", "", bearerTok(back)); rec.Code != http.StatusOK || rec.Body.String() != `{"templates":[]}`+"\n" {
		t.Fatalf("a key reading the judge officer: %d %q; want no templates", rec.Code, rec.Body.String())
	}
}
