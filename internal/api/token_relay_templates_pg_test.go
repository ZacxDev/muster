package api

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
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
	other := openerTemplate()
	other["key"], other["venue"] = "opener-elsewhere", "example.elsewhere"
	cs := w.approveSet(t, w.createTemplateSet(t, 5, openerTemplate(), other).ID)
	var tm, tmOther = cs.Templates[0], cs.Templates[1]
	if tm.Venue != outVenue {
		tm, tmOther = tmOther, tm
	}
	for _, h := range []string{"ada", "ben"} {
		id, out := w.dmFrom(h, "r-"+h, tm.ID, "Name")
		if id == 0 {
			t.Fatalf("file the opener to %s: %s", h, out)
		}
		if st := w.checkedStatus(t, id); st != "approved" {
			t.Fatalf("the opener to %s, checked: %s; want approved", h, st)
		}
	}
	// Two uses that must NOT count toward the opener's used_today: one of
	// the same template YESTERDAY (UTC), one today of the set's template on
	// ANOTHER venue. Written past the use guard (session_replication_role),
	// which is what lets a fixture place a use in the past.
	dbtest.OwnerExec(t, dbtest.DSN(t), `SET session_replication_role = replica;
		INSERT INTO plugin_content_template_uses (owner_id, template_id, draft_id, used_at, set_id, step, contact_id) VALUES
			(1, `+strconv.FormatInt(tm.ID, 10)+`, 990000001, now() - interval '1 day', `+strconv.FormatInt(cs.ID, 10)+`, 1, 990000001),
			(1, `+strconv.FormatInt(tmOther.ID, 10)+`, 990000002, now(), `+strconv.FormatInt(cs.ID, 10)+`, 1, 990000002);
		SET session_replication_role = origin`)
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
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Templates) != 2 {
		t.Fatalf("templates: %s (%v); want two", rec.Body, err)
	}
	used := map[float64]any{}
	for _, g := range got.Templates {
		used[g["template"].(float64)] = g["used_today"]
	}
	if u := used[float64(tm.ID)]; u != float64(2) {
		t.Fatalf("the opener's used_today: %v; want 2 (two openers approved today; yesterday's and the other venue's do not count)", u)
	}
	if u := used[float64(tmOther.ID)]; u != float64(1) {
		t.Fatalf("the other venue's used_today: %v; want 1", u)
	}
	// Everything else is officer_content_due's template, field for field.
	var due struct {
		Templates []map[string]any `json:"templates"`
	}
	if err := json.Unmarshal([]byte(w.call("officer_content_due", `{}`)), &due); err != nil || len(due.Templates) != 2 {
		t.Fatalf("officer_content_due: %v", err)
	}
	for i := range got.Templates {
		delete(got.Templates[i], "used_today")
	}
	if !reflect.DeepEqual(got.Templates, due.Templates) {
		t.Fatalf("the key's templates differ from officer_content_due's:\n key: %v\n due: %v", got.Templates, due.Templates)
	}
	// Bound the other way round: its read officer has no approved templates.
	back := mint(judge, builtinOfficerID)
	if rec := w.do(http.MethodGet, "/api/token-relay/templates", "", bearerTok(back)); rec.Code != http.StatusOK || rec.Body.String() != `{"templates":[]}`+"\n" {
		t.Fatalf("a key reading the judge officer: %d %q; want no templates", rec.Code, rec.Body.String())
	}
}
