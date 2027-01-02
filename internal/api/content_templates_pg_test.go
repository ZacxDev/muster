package api

import (
	"encoding/json"
	"net/http"
	"net/url"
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
		"any of: sleep | focus", "at most 20 characters", "1 opening DM templates by " + builtinOfficerID, "step 1 as the person's first DM", "Opening DM, step 1"} {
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

// followupTemplate is a step-2 template.
func followupTemplate() map[string]any {
	return map[string]any{"key": "followup", "venue": outVenue, "target_kind": "dm", "step": 2,
		"body": "Thanks {{name}}, here is more on {{topic}}.",
		"slots": map[string]any{"name": map[string]any{"max_len": 20}, "topic": map[string]any{"one_of": []string{"sleep", "focus"}}}}
}

// sendApproved claims approved draft id and reports it sent.
func (w *outboundWorld) sendApproved(t *testing.T, id int64) {
	t.Helper()
	if rec := w.claim(); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"draft_id":`+strconv.FormatInt(id, 10)) {
		t.Fatalf("claim draft %d: %d %s", id, rec.Code, rec.Body)
	}
	if rec := w.result(id, `{"ok":true,"external_ref":"dm-`+strconv.FormatInt(id, 10)+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("result of draft %d: %d %s", id, rec.Code, rec.Body)
	}
}

// rejectDraft is the owner's rejection of pending draft id.
func (w *outboundWorld) rejectDraft(t *testing.T, id int64) {
	t.Helper()
	if rec := w.do("POST", "/plugins/drafts/"+strconv.FormatInt(id, 10)+"/reject", url.Values{"reason": {"not now"}}.Encode(), w.operatorForm); rec.Code != http.StatusSeeOther {
		t.Fatalf("reject draft %d: %d %s", id, rec.Code, rec.Body)
	}
}

// TestAScriptedOpeningApprovesEachStepOnlyAfterAnAnswer: step 2 of a set is
// approved with no click only after its step 1 went out to that person and
// they answered it with a DM; never by skipping step 1, never on a public
// reply, and never twice.
func TestAScriptedOpeningApprovesEachStepOnlyAfterAnAnswer(t *testing.T) {
	w := newContentWorld(t)
	// Ada DMs first (so an inbound DM from BEFORE step 1 exists: it never
	// counts as an answer to it); zed replies in public.
	w.engagement("ada", "dm_in", "d-ada-0", "how does it work?")
	w.engagement("zed", "reply", "r-zed", "how does it work?")
	cs := w.approveSet(t, w.createTemplateSet(t, 10, openerTemplate(), followupTemplate()).ID)
	var opener, followup int64
	for _, tm := range cs.Templates {
		switch tm.Key {
		case "opener":
			opener = tm.ID
		case "followup":
			followup = tm.ID
			if tm.Step != 2 {
				t.Fatalf("the followup template is step %d; want 2", tm.Step)
			}
		}
	}

	// Skipping step 1: zed has had no DM; step 2 waits for the owner.
	skip, out := w.dmFrom("zed", "r-zed", followup, "Zed")
	if skip == 0 {
		t.Fatalf("file step 2 to zed: %s", out)
	}
	if st := w.checkedStatus(t, skip); st != "pending" {
		t.Fatalf("step 2 with no step 1 before it, checked: %s; want pending", st)
	}

	// Step 1 to ada: approved and sent.
	first, _ := w.dmFrom("ada", "d-ada-0", opener, "Ada")
	if st := w.checkedStatus(t, first); st != "approved" {
		t.Fatalf("step 1 to ada: %s; want approved", st)
	}
	w.sendApproved(t, first)

	// No DM answer yet (a public reply only): step 2 waits for the owner.
	w.engagement("ada", "reply", "r-ada-2", "public: interesting")
	noAnswer, out := w.dmFrom("ada", "r-ada-2", followup, "Ada")
	if noAnswer == 0 {
		t.Fatalf("file step 2 to ada after a public reply: %s", out)
	}
	if st := w.checkedStatus(t, noAnswer); st != "pending" {
		t.Fatalf("step 2 before ada answered step 1 by DM, checked: %s; want pending", st)
	}
	w.rejectDraft(t, noAnswer)

	// Ada answers by DM: step 2 is approved with no click.
	w.engagement("ada", "dm_in", "d-ada-1", "tell me more")
	second, out := w.dmFrom("ada", "d-ada-1", followup, "Ada")
	if second == 0 {
		t.Fatalf("file step 2 to ada after her DM: %s", out)
	}
	if st := w.checkedStatus(t, second); st != "approved" {
		t.Fatalf("step 2 after ada answered step 1, checked: %s; want approved", st)
	}
	if d := w.draft(second); d.Body != "Thanks Ada, here is more on sleep." {
		t.Fatalf("step 2's body: %q", d.Body)
	}
	if n := w.auditCount(t, "plugin.content_template.used", plugins.ContentTemplateObject(followup), `"step": 2`); n != 1 {
		t.Errorf("%d plugin.content_template.used rows for step 2; want 1", n)
	}
	w.sendApproved(t, second)

	// The same step again, after another answer: never twice.
	w.engagement("ada", "dm_in", "d-ada-2", "and one more thing")
	again, out := w.dmFrom("ada", "d-ada-2", followup, "Ada")
	if again == 0 {
		t.Fatalf("file step 2 to ada a second time: %s", out)
	}
	if st := w.checkedStatus(t, again); st != "pending" {
		t.Fatalf("step 2 to ada a second time, checked: %s; want pending", st)
	}
	if n := w.templateUses(t, again); n != 0 {
		t.Errorf("%d uses recorded for a repeated step", n)
	}
}

// TestOneTemplateIsSuspendedAndResumedWhileTheSetStaysLive: the owner's
// switch for one template stops its DMs at once (and officer_content_due
// stops listing it) while another template of the same set is still
// approved; resuming it approves again.
func TestOneTemplateIsSuspendedAndResumedWhileTheSetStaysLive(t *testing.T) {
	w := newContentWorld(t)
	for _, h := range []string{"p1", "p2", "p3"} {
		w.engagement(h, "reply", "r-"+h, "how does it work?")
	}
	other := openerTemplate()
	other["key"] = "opener-b"
	cs := w.approveSet(t, w.createTemplateSet(t, 10, openerTemplate(), other).ID)
	ids := map[string]int64{}
	for _, tm := range cs.Templates {
		ids[tm.Key] = tm.ID
	}
	suspend := func(id int64, verb string) {
		t.Helper()
		rec := w.do("POST", "/plugins/content-templates/"+strconv.FormatInt(id, 10)+"/"+verb, "", w.operatorForm)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("%s template %d: %d %s", verb, id, rec.Code, rec.Body)
		}
	}
	suspend(ids["opener"], "suspend")
	if got, _ := w.ps.ContentSet(w.ctx, cs.ID); got.Status != plugins.ContentSetApproved {
		t.Fatalf("suspending one template moved the set to %s", got.Status)
	}
	if n := w.auditCount(t, "plugin.content_template.suspended", plugins.ContentTemplateObject(ids["opener"]), ""); n != 1 {
		t.Errorf("%d plugin.content_template.suspended rows; want 1", n)
	}
	due := w.call("officer_content_due", `{}`)
	if strings.Contains(due, `"template":`+strconv.FormatInt(ids["opener"], 10)+`,`) ||
		!strings.Contains(due, `"template":`+strconv.FormatInt(ids["opener-b"], 10)+`,`) {
		t.Errorf("officer_content_due with opener suspended: %s", due)
	}
	held, _ := w.dmFrom("p1", "r-p1", ids["opener"], "Pat")
	if st := w.checkedStatus(t, held); st != "pending" {
		t.Fatalf("a DM from a SUSPENDED template: %s; want pending", st)
	}
	live, _ := w.dmFrom("p2", "r-p2", ids["opener-b"], "Sam")
	if st := w.checkedStatus(t, live); st != "approved" {
		t.Fatalf("a DM from the set's other, live template: %s; want approved", st)
	}
	suspend(ids["opener"], "resume")
	back, _ := w.dmFrom("p3", "r-p3", ids["opener"], "Kim")
	if st := w.checkedStatus(t, back); st != "approved" {
		t.Fatalf("a DM from the RESUMED template: %s; want approved", st)
	}
}
