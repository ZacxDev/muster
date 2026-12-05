package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

// A plugin's two listings of an outbound draft — the check listing and the
// claim — say where its text came from (origin) and how it is approved
// (approval), so a plugin applies an opening-stage check to a template DM
// and never to text its owner approved word for word. The expected payloads
// are literal JSON (only a set's id is filled in).

// originOf is the {approval, origin} of a listing entry, as compact JSON with
// its keys in wire order.
func originOf(t *testing.T, raw []byte) string {
	t.Helper()
	var e struct {
		Origin   json.RawMessage `json:"origin"`
		Approval json.RawMessage `json:"approval"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatalf("listing entry %s: %v", raw, err)
	}
	return `{"approval":` + string(e.Approval) + `,"origin":` + string(e.Origin) + `}`
}

// claimOf claims the one approved draft and returns its raw claim.
func (w *outboundWorld) claimOf(t *testing.T, id int64) []byte {
	t.Helper()
	rec := w.claim()
	var c struct {
		DraftID int64 `json:"draft_id"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &c) != nil || c.DraftID != id {
		t.Fatalf("claim: %d %s; want draft %d", rec.Code, rec.Body.String(), id)
	}
	return rec.Body.Bytes()
}

// TestEachListingSaysADraftsOriginAndApproval: an exact-text DM, a template
// DM approved with no click, and a template DM its set's rules did not
// approve (step 2 before any answer), each in the check listing and then in
// its claim.
func TestEachListingSaysADraftsOriginAndApproval(t *testing.T) {
	w := newContentWorld(t)
	for _, h := range []string{"ann", "bob", "cy"} {
		w.engagement(h, "reply", "r-"+h, "how does it work?")
	}
	cs := w.approveSet(t, w.createTemplateSet(t, 10, openerTemplate(), followupTemplate()).ID)
	ids := map[string]int64{}
	for _, tm := range cs.Templates {
		ids[tm.Key] = tm.ID
	}

	// 1. The officer's exact text: checked as such, then the owner's.
	exact, out := w.outreach(map[string]any{"target": map[string]any{"kind": "dm", "handle": "ann"}, "because_ref": "r-ann",
		"body": "Hi Ann, it retries with backoff."})
	if exact == 0 {
		t.Fatal(out)
	}
	if got, want := originOf(t, w.checksRaw(exact)), `{"approval":"pending","origin":{"kind":"exact"}}`; got != want {
		t.Errorf("exact DM in the check listing: %s\nwant %s", got, want)
	}
	// It cannot be approved before its check (ordering).
	if rec := w.approve(exact, bindingForm("Hi Ann, it retries with backoff.")); rec.Code == http.StatusSeeOther {
		t.Fatalf("the owner approved a draft before its plugin's check")
	}
	if got, want := originOf(t, w.claimRaw(exact, "Hi Ann, it retries with backoff.")), `{"approval":"owner","origin":{"kind":"exact"}}`; got != want {
		t.Errorf("exact DM's claim: %s\nwant %s", got, want)
	}
	if rec := w.result(exact, `{"ok":true,"external_ref":"dm-ann"}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}

	// 2. A step-1 template DM: pending at its check, approved by the set.
	auto, _ := w.dmFrom("bob", "r-bob", ids["opener"], "Bob")
	want := fmt.Sprintf(`{"approval":"pending","origin":{"kind":"template","set_id":%d,"template_key":"opener","step":1}}`, cs.ID)
	if got := originOf(t, w.checksRaw(auto)); got != want {
		t.Errorf("template DM in the check listing: %s\nwant %s", got, want)
	}
	if st := w.checkedStatus(t, auto); st != "approved" {
		t.Fatalf("the step-1 DM, checked: %s", st)
	}
	want = fmt.Sprintf(`{"approval":"auto","origin":{"kind":"template","set_id":%d,"template_key":"opener","step":1}}`, cs.ID)
	if got := originOf(t, w.claimOf(t, auto)); got != want {
		t.Errorf("auto-approved template DM's claim: %s\nwant %s", got, want)
	}
	if rec := w.result(auto, `{"ok":true,"external_ref":"dm-bob"}`); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}

	// 3. A step-2 template DM to someone with no step 1: its set does not
	// approve it, so the owner does — and the claim says so.
	held, _ := w.dmFrom("cy", "r-cy", ids["followup"], "Cy")
	want = fmt.Sprintf(`{"approval":"pending","origin":{"kind":"template","set_id":%d,"template_key":"followup","step":2}}`, cs.ID)
	if got := originOf(t, w.checksRaw(held)); got != want {
		t.Errorf("step-2 DM in the check listing: %s\nwant %s", got, want)
	}
	want = fmt.Sprintf(`{"approval":"owner","origin":{"kind":"template","set_id":%d,"template_key":"followup","step":2}}`, cs.ID)
	if got := originOf(t, w.claimRaw(held, "Thanks Cy, here is more on sleep.")); got != want {
		t.Errorf("owner-approved template DM's claim: %s\nwant %s", got, want)
	}
}

// TestAPluginsVetoStopsATemplateAutoApproval: the check runs BEFORE a set
// approves a template DM, so a refusal at the check is final — the draft is
// rejected, no use is recorded and nothing is claimable — while the same DM
// checked sendable would have been approved (control: the next person).
func TestAPluginsVetoStopsATemplateAutoApproval(t *testing.T) {
	w := newContentWorld(t)
	for _, h := range []string{"vee", "wes"} {
		w.engagement(h, "reply", "r-"+h, "how does it work?")
	}
	cs := w.approveSet(t, w.createTemplateSet(t, 10, openerTemplate()).ID)
	tm := cs.Templates[0].ID
	vetoed, _ := w.dmFrom("vee", "r-vee", tm, "Vee")
	if rec := w.check(w.tok, vetoed, false, "not eligible upstream"); rec.Code != http.StatusOK {
		t.Fatalf("veto: %d %s", rec.Code, rec.Body)
	}
	if d := w.draft(vetoed); d.Status != "rejected" {
		t.Fatalf("a vetoed template DM is %s; want rejected", d.Status)
	}
	if n := w.templateUses(t, vetoed); n != 0 {
		t.Fatalf("%d template uses recorded for a vetoed DM", n)
	}
	if rec := w.claim(); rec.Code == http.StatusOK && len(rec.Body.Bytes()) > 0 && string(rec.Body.Bytes()) != "{}" {
		var c struct {
			DraftID int64 `json:"draft_id"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &c) == nil && c.DraftID == vetoed {
			t.Fatalf("the vetoed DM was claimable: %s", rec.Body)
		}
	}
	control, _ := w.dmFrom("wes", "r-wes", tm, "Wes")
	if st := w.checkedStatus(t, control); st != "approved" {
		t.Fatalf("control: the same template, checked sendable: %s; want approved", st)
	}
}
