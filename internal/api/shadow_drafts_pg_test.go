package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
)

// AN OFFICER IN SHADOW MODE SENDS NOTHING (plugins DraftShadow): its drafts
// are stored as status "shadow" — what it would have sent — never listed for
// a plugin's check, never approved by a content set or its owner, never
// claimed; an officer put back in shadow mode after an approval has that
// draft held at its claim. Live officers are unchanged (the controls).

// setMode re-puts the world's officer def in mode.
func (w *outboundWorld) setMode(t *testing.T, mode string) {
	t.Helper()
	if err := w.store.PutDef(w.ctx, 1, builtin.Def{Officer: builtinOfficerID, Enabled: true, Mode: mode}); err != nil {
		t.Fatal(err)
	}
}

// inCheckListing reports whether draft id is in the plugin's check listing.
func (w *outboundWorld) inCheckListing(t *testing.T, id int64) bool {
	t.Helper()
	rec := w.do("GET", "/plugin/v1/drafts/checks", "", bearerTok(w.tok))
	var got struct {
		Drafts []struct {
			DraftID int64 `json:"draft_id"`
		} `json:"drafts"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("the check listing: %d %s", rec.Code, rec.Body)
	}
	for _, d := range got.Drafts {
		if d.DraftID == id {
			return true
		}
	}
	return false
}

// claimedID is the draft the next claim hands out (0 for none).
func (w *outboundWorld) claimedID(t *testing.T) int64 {
	t.Helper()
	rec := w.claim()
	var c struct {
		DraftID int64 `json:"draft_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &c)
	return c.DraftID
}

// TestAShadowOfficersDraftsAreNeverSent: a template DM (its set approved) and
// an exact DM of a shadow officer are stored "shadow", never checked,
// approved or claimed; the feed shows them as would-have-sent. Control: the
// same officer live files a template DM that is checked, approved by its
// set and claimed.
func TestAShadowOfficersDraftsAreNeverSent(t *testing.T) {
	w := newContentWorld(t)
	for _, h := range []string{"sam", "sue", "liv"} {
		w.engagement(h, "reply", "r-"+h, "how does it work?")
	}
	cs := w.approveSet(t, w.createTemplateSet(t, 10, openerTemplate()).ID)
	tm := cs.Templates[0].ID
	w.setMode(t, "shadow")

	tpl, out := w.dmFrom("sam", "r-sam", tm, "Sam")
	if tpl == 0 || !strings.Contains(out, `"status":"shadow"`) || !strings.Contains(out, "SHADOW mode") {
		t.Fatalf("a shadow officer's template DM: %s", out)
	}
	exact, out := w.outreach(map[string]any{"target": map[string]any{"kind": "dm", "handle": "sue"}, "because_ref": "r-sue",
		"body": "Hi Sue, it retries with backoff."})
	if exact == 0 {
		t.Fatalf("a shadow officer's exact DM: %s", out)
	}
	for _, c := range []struct {
		what string
		id   int64
		body string
	}{{"template DM", tpl, "Hi Sam, thanks for asking about sleep."}, {"exact DM", exact, "Hi Sue, it retries with backoff."}} {
		if d := w.draft(c.id); d.Status != "shadow" || d.CheckState != "" {
			t.Errorf("the shadow %s is %q (check %q); want status shadow and no check", c.what, d.Status, d.CheckState)
		}
		if w.inCheckListing(t, c.id) {
			t.Errorf("the shadow %s is in the plugin's check listing", c.what)
		}
		if rec := w.check(w.tok, c.id, true, ""); rec.Code == http.StatusOK {
			t.Errorf("the plugin checked the shadow %s: %s", c.what, rec.Body)
		}
		if rec := w.approve(c.id, bindingForm(c.body)); rec.Code == http.StatusSeeOther {
			t.Errorf("the owner approved the shadow %s", c.what)
		}
		if d := w.draft(c.id); d.Status != "shadow" {
			t.Errorf("after the attempts the shadow %s is %q; want shadow", c.what, d.Status)
		}
	}
	if n := w.templateUses(t, tpl); n != 0 {
		t.Errorf("%d template uses for a shadow draft", n)
	}
	if id := w.claimedID(t); id != 0 {
		t.Fatalf("a claim handed out draft %d of a shadow officer", id)
	}
	// The officer's feed shows what it would have sent.
	feed, err := w.ps.SentByOfficer(w.ctx, 1, builtinOfficerID, time.Now().Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	shown := 0
	for _, d := range feed {
		if d.ID == tpl || d.ID == exact {
			shown++
			if h := sentEntryHTML(d, false, ""); !strings.Contains(h, `data-timeline-entry="shadow"`) || !strings.Contains(h, "Would have sent (shadow mode)") {
				t.Errorf("draft %d's feed entry: %s", d.ID, h)
			}
		}
	}
	if shown != 2 {
		t.Errorf("the feed shows %d of the 2 shadow drafts", shown)
	}

	// Control: live, the same template is checked, approved by its set, claimed.
	w.setMode(t, "live")
	live, _ := w.dmFrom("liv", "r-liv", tm, "Liv")
	if d := w.draft(live); d.Status != "pending" || !w.inCheckListing(t, live) {
		t.Fatalf("control: a live officer's template DM is %q (listed %v); want pending and listed", d.Status, w.inCheckListing(t, live))
	}
	if st := w.checkedStatus(t, live); st != "approved" {
		t.Fatalf("control: checked %s; want approved", st)
	}
	if id := w.claimedID(t); id != live {
		t.Fatalf("control: the claim handed out %d; want %d", id, live)
	}
}

// TestAnOfficerPutBackInShadowSendsNothingAlreadyApproved: a live officer's
// exact DM, checked and approved by its owner, is HELD at its claim once the
// officer is in shadow mode (status shadow, the held detail, audited); and a
// template DM checked while the officer is in shadow mode is not approved by
// its set.
func TestAnOfficerPutBackInShadowSendsNothingAlreadyApproved(t *testing.T) {
	w := newContentWorld(t)
	for _, h := range []string{"ann", "bea"} {
		w.engagement(h, "reply", "r-"+h, "how does it work?")
	}
	cs := w.approveSet(t, w.createTemplateSet(t, 10, openerTemplate()).ID)

	approved, _ := w.outreach(map[string]any{"target": map[string]any{"kind": "dm", "handle": "ann"}, "because_ref": "r-ann",
		"body": "Hi Ann, it retries with backoff."})
	if rec := w.check(w.tok, approved, true, ""); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	if rec := w.approve(approved, bindingForm("Hi Ann, it retries with backoff.")); rec.Code != http.StatusSeeOther {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body)
	}
	pendingTpl, _ := w.dmFrom("bea", "r-bea", cs.Templates[0].ID, "Bea")

	w.setMode(t, "shadow")
	if id := w.claimedID(t); id != 0 {
		t.Fatalf("a claim handed out draft %d after its officer went back to shadow mode", id)
	}
	d := w.draft(approved)
	if d.Status != "shadow" || d.Detail != plugins.ShadowHeldDetail {
		t.Fatalf("the approved draft after the claim: %q %q; want shadow %q", d.Status, d.Detail, plugins.ShadowHeldDetail)
	}
	var audited int
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT count(*) FROM audit_log WHERE action = 'plugin.draft.shadowed' AND object = $1`,
		plugins.DraftObject(approved)).Scan(&audited); err != nil || audited != 1 {
		t.Errorf("%d plugin.draft.shadowed rows (%v); want 1", audited, err)
	}
	// The template DM filed live, checked while shadow: not approved by its set.
	if st := w.checkedStatus(t, pendingTpl); st != "pending" {
		t.Fatalf("a template DM checked while its officer is in shadow mode: %s; want pending", st)
	}
	if n := w.templateUses(t, pendingTpl); n != 0 {
		t.Errorf("%d uses recorded while in shadow mode", n)
	}
}
