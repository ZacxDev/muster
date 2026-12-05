package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
)

// Approved message templates (internal/plugins content_templates.go) end to
// end: the owner's API creates a set carrying an opening DM template, the
// owner approves it, the officer files DMs from it with officer_post_draft
// {template}, and the bound plugin's check approves one with no click ONLY
// when it is the person's first DM, the set is approved and its cap allows.
// Everything else is an ordinary pending draft, approved on its exact text.

const openerBody = "Hi {{name}}, thanks for asking about {{topic}}."

// openerTemplate is the fixture template as the API takes it.
func openerTemplate() map[string]any {
	return map[string]any{"key": "opener", "venue": outVenue, "target_kind": "dm", "body": openerBody,
		"slots": map[string]any{"name": map[string]any{"max_len": 20}, "topic": map[string]any{"one_of": []string{"sleep", "focus"}}}}
}

// createTemplateSet is POST /api/plugins/{plugin}/content-sets with the
// owner's personal token: a set of templates only, the set as stored.
func (w *outboundWorld) createTemplateSet(t *testing.T, perDay int, templates ...map[string]any) plugins.ContentSet {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"officer": builtinOfficerID, "title": "Openers", "max_per_day_per_venue": perDay,
		"templates": templates})
	rec := w.do("POST", "/api/plugins/"+outboundPluginName+"/content-sets", string(body), bearerTok(w.ownerToken(t)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create the template set: %d %s", rec.Code, rec.Body.String())
	}
	var cs plugins.ContentSet
	if err := json.Unmarshal(rec.Body.Bytes(), &cs); err != nil {
		t.Fatal(err)
	}
	got, err := w.ps.ContentSet(w.ctx, cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cs.SetSHA256 != plugins.ContentSetSHA256(got) || len(got.Templates) != len(templates) {
		t.Fatalf("the create answer's set_sha256 %q (want %q), %d templates stored", cs.SetSHA256, plugins.ContentSetSHA256(got), len(got.Templates))
	}
	return got
}

// dmFrom files the instance's DM to handle from template id with vars, citing
// because: the draft id (0 when refused) and the tool's answer.
func (w *outboundWorld) dmFrom(handle, because string, id int64, name string) (int64, string) {
	return w.outreach(map[string]any{"target": map[string]any{"kind": "dm", "handle": handle}, "because_ref": because,
		"template": map[string]any{"id": id, "vars": map[string]string{"name": name, "topic": "sleep"}}})
}

// checkedStatus is the plugin's sendable check of draft id: its answered status.
func (w *outboundWorld) checkedStatus(t *testing.T, id int64) string {
	t.Helper()
	rec := w.check(w.tok, id, true, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("check draft %d: %d %s", id, rec.Code, rec.Body.String())
	}
	var got struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	return got.Status
}

// templateUses is how many plugin_content_template_uses rows name draft id.
func (w *outboundWorld) templateUses(t *testing.T, id int64) int {
	t.Helper()
	var n int
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT count(*) FROM plugin_content_template_uses WHERE draft_id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestATemplateDMIsApprovedWithNoClickOnlyAsAnOpener: the whole path.
func TestATemplateDMIsApprovedWithNoClickOnlyAsAnOpener(t *testing.T) {
	w := newContentWorld(t)
	for _, h := range []string{"ada", "ben", "cat", "dan", "eve"} {
		w.engagement(h, "reply", "r-"+h, "how does it work?")
	}
	w.flags("dan", `{"dnc":true}`)
	cs := w.createTemplateSet(t, 5, openerTemplate())
	if cs.Status != plugins.ContentSetPending || len(cs.Entries) != 0 || len(cs.Templates) != 1 {
		t.Fatalf("the created set: %+v", cs)
	}
	tm := cs.Templates[0]
	// The owner's card shows the template's whole body and every slot's rule.
	card := contentSetCardHTML(cs, cardPlace{})
	for _, want := range []string{`data-content-template="` + strconv.FormatInt(tm.ID, 10) + `"`, "Hi {{name}}, thanks for asking about {{topic}}.",
		"any of: sleep | focus", "at most 20 characters", "1 opening DM templates by " + builtinOfficerID, "FIRST DM"} {
		if !strings.Contains(card, want) {
			t.Errorf("the pending set's card does not show %q:\n%s", want, card)
		}
	}

	// Control: the set is still pending, so a DM from its template waits for the owner.
	early, out := w.dmFrom("cat", "r-cat", tm.ID, "Cat")
	if early == 0 {
		t.Fatalf("file a DM from a PENDING set's template: %s", out)
	}
	if st := w.checkedStatus(t, early); st != "pending" {
		t.Fatalf("a DM from a pending set's template, checked: %s; want pending", st)
	}

	cs = w.approveSet(t, cs.ID)
	due := w.call("officer_content_due", `{}`)
	if !strings.Contains(due, `"template":`+strconv.FormatInt(tm.ID, 10)) || !strings.Contains(due, `{{name}}`) {
		t.Fatalf("officer_content_due does not list the approved template: %s", due)
	}

	// The opener: approved at its check with no click, body rendered by muster.
	id, out := w.dmFrom("ada", "r-ada", tm.ID, "Ada")
	if id == 0 {
		t.Fatalf("file the opener: %s", out)
	}
	if !strings.Contains(out, `"body":"Hi Ada, thanks for asking about sleep."`) {
		t.Errorf("the filing's answer does not carry the rendered body: %s", out)
	}
	if st := w.checkedStatus(t, id); st != "approved" {
		t.Fatalf("the opener, checked: %s; want approved", st)
	}
	d := w.draft(id)
	if d.Body != "Hi Ada, thanks for asking about sleep." || d.ApprovedBodySHA256 == nil || *d.ApprovedBodySHA256 != sumHex([]byte(d.Body)) {
		t.Fatalf("the opener's body %q and approval binding %v", d.Body, d.ApprovedBodySHA256)
	}
	if n := w.templateUses(t, id); n != 1 {
		t.Errorf("%d template uses recorded for the opener; want 1", n)
	}
	if n := w.auditCount(t, "plugin.draft.approved", plugins.DraftObject(id), plugins.TemplateVia(cs.ID, "opener")); n != 1 {
		t.Errorf("%d plugin.draft.approved rows via the template; want 1", n)
	}
	if n := w.auditCount(t, "plugin.content_template.used", plugins.ContentTemplateObject(tm.ID), `"draft_id": `+strconv.FormatInt(id, 10)); n != 1 {
		t.Errorf("%d plugin.content_template.used rows; want 1", n)
	}
	// It goes out like any approved DM.
	if rec := w.claim(); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"draft_id":`+strconv.FormatInt(id, 10)) {
		t.Fatalf("claim: %d %s", rec.Code, rec.Body)
	}
	if rec := w.result(id, `{"ok":true,"external_ref":"dm-ada"}`); rec.Code != http.StatusOK {
		t.Fatalf("result: %d %s", rec.Code, rec.Body)
	}

	// Past the opening: Ada answered, and a template DM answering her is
	// filed (the outreach guards allow answering a newer engagement) but is
	// NOT approved with no click: it is the owner's.
	w.engagement("ada", "dm_in", "d-ada", "tell me more")
	second, out := w.dmFrom("ada", "d-ada", tm.ID, "Ada")
	if second == 0 {
		t.Fatalf("file a second template DM to Ada after her answer: %s", out)
	}
	if st := w.checkedStatus(t, second); st != "pending" {
		t.Fatalf("a template DM to a person already DMed, checked: %s; want pending", st)
	}
	if n := w.templateUses(t, second); n != 0 {
		t.Errorf("%d template uses recorded for a DM past the opening", n)
	}

	// Text of the officer's own is never approved by the set.
	own, out := w.outreach(map[string]any{"target": map[string]any{"kind": "dm", "handle": "ben"}, "because_ref": "r-ben",
		"body": "Hi Ben, thanks for asking about sleep."})
	if own == 0 {
		t.Fatalf("file a plain DM: %s", out)
	}
	if st := w.checkedStatus(t, own); st != "pending" {
		t.Fatalf("a DM with the officer's own text (the template's very words), checked: %s; want pending", st)
	}

	// Refused at the filing, nothing filed: the outreach guards, a value that
	// breaks its slot's rule, a body beside a template, an unknown template.
	if id, out := w.dmFrom("dan", "r-dan", tm.ID, "Dan"); id != 0 || outreachRefused(out) != "do_not_contact" {
		t.Errorf("a template DM to a do-not-contact person: %d %s", id, out)
	}
	if id, out := w.dmFrom("eve", "r-eve", tm.ID, "see example.com"); id != 0 || !strings.Contains(out, "reads as a web address") {
		t.Errorf("a template DM with a link in a slot: %d %s", id, out)
	}
	if id, out := w.outreach(map[string]any{"target": map[string]any{"kind": "dm", "handle": "eve"}, "because_ref": "r-eve",
		"body": "Buy now", "template": map[string]any{"id": tm.ID, "vars": map[string]string{"name": "Eve", "topic": "sleep"}}}); id != 0 ||
		!strings.Contains(out, "carries no body") {
		t.Errorf("a template DM with a body of its own: %d %s", id, out)
	}
	if id, out := w.dmFrom("eve", "r-eve", tm.ID+1000, "Eve"); id != 0 || !strings.Contains(out, "is not a template of a content set") {
		t.Errorf("a DM from an unknown template: %d %s", id, out)
	}
}

// TestTemplateAutoApprovalStopsAtTheCapAndOnSuspension: a set's daily cap
// approves exactly that many openers a day; suspending a set stops it at
// once (and officer_content_due stops listing it).
func TestTemplateAutoApprovalStopsAtTheCapAndOnSuspension(t *testing.T) {
	w := newContentWorld(t)
	for _, h := range []string{"p1", "p2", "p3", "p4"} {
		w.engagement(h, "reply", "r-"+h, "how does it work?")
	}
	capped := w.approveSet(t, w.createTemplateSet(t, 1, openerTemplate()).ID)
	first, _ := w.dmFrom("p1", "r-p1", capped.Templates[0].ID, "Pat")
	if st := w.checkedStatus(t, first); st != "approved" {
		t.Fatalf("the day's first opener under a cap of 1: %s; want approved", st)
	}
	over, _ := w.dmFrom("p2", "r-p2", capped.Templates[0].ID, "Sam")
	if st := w.checkedStatus(t, over); st != "pending" {
		t.Fatalf("the day's second opener under a cap of 1: %s; want pending", st)
	}

	other := w.approveSet(t, w.createTemplateSet(t, 5, openerTemplate()).ID)
	ok, _ := w.dmFrom("p4", "r-p4", other.Templates[0].ID, "Lee")
	if st := w.checkedStatus(t, ok); st != "approved" {
		t.Fatalf("control: an opener from the second set before its suspension: %s; want approved", st)
	}
	if _, err := w.ps.SuspendContentSet(w.ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	after, out := w.dmFrom("p3", "r-p3", other.Templates[0].ID, "Kim")
	if after == 0 {
		t.Fatalf("file an opener from a suspended set's template: %s", out)
	}
	if st := w.checkedStatus(t, after); st != "pending" {
		t.Fatalf("an opener from a SUSPENDED set: %s; want pending", st)
	}
	if due := w.call("officer_content_due", `{}`); strings.Contains(due, `"set_id":`+strconv.FormatInt(other.ID, 10)) {
		t.Errorf("officer_content_due still lists the suspended set's template: %s", due)
	}
}
