package api

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// contentWorld is an outbound world with one pending content set of two
// entries ("Hola" with its media later, "Adiós" on another day).
type contentWorld struct {
	*outboundWorld
	set plugins.ContentSet
}

func newContentSetsWorld(t *testing.T) *contentWorld {
	t.Helper()
	w := newOutboundWorld(t, true)
	sys := authz.System(context.Background())
	t.Cleanup(func() {
		_, _ = w.f.pool.Exec(sys, `DELETE FROM plugin_reply_drafts WHERE content_entry_id IS NOT NULL`)
		_, _ = w.f.pool.Exec(sys, `DELETE FROM plugin_content_sets`)
	})
	cs, err := w.ps.CreateContentSet(w.ctx, plugins.NewContentSet{Plugin: outboundPluginName, Officer: builtinOfficerID, Title: "Spring posts",
		Entries: []plugins.NewContentEntry{
			{Key: "d-001", Venue: "example.social", TargetKind: plugins.TargetPost, Body: "Hola, a first post.", PostOn: "2000-01-15", TZ: "UTC"},
			{Key: "d-002", Venue: "example.social", TargetKind: plugins.TargetPost, Body: "Adiós, a second post.", PostOn: "2000-01-16", TZ: "UTC"},
		}})
	if err != nil {
		t.Fatalf("create the content set: %v", err)
	}
	return &contentWorld{outboundWorld: w, set: cs}
}

// form posts values to path as user 1's browser session, fresh or stale.
func (w *contentWorld) form(path string, v url.Values, fresh bool) *http.Response {
	rec := w.do("POST", path, v.Encode(), func(r *http.Request) {
		w.operatorForm(r)
		if !fresh {
			r.Header.Set("Cookie", staleCookieFor(w.srv))
		}
	})
	return rec.Result()
}

func (w *contentWorld) status(t *testing.T) string {
	t.Helper()
	cs, err := w.ps.ContentSet(w.ctx, w.set.ID)
	if err != nil {
		t.Fatal(err)
	}
	return cs.Status
}

// bind binds one PNG to entry i as the owner, stored in the world's objects.
func (w *contentWorld) bind(t *testing.T, i int, data []byte) plugins.ContentEntry {
	t.Helper()
	key, err := contentObjectKey(w.set.Entries[i].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.objects.Put(w.ctx, key, bytes.NewReader(data), int64(len(data)), "image/png"); err != nil {
		t.Fatal(err)
	}
	e, _, err := w.ps.BindContentMedia(w.ctx, w.set.Entries[i].ID,
		[]plugins.ContentMedia{{SHA256: sumHex(data), ContentType: "image/png", Size: int64(len(data)), Key: key}})
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	return e
}

// TestTheContentSetCardDrawsEveryEntryAndItsBinding: the Asks page's Drafts
// tab draws the pending set's card with each entry's day, venue and body,
// "media later" for an entry without media, and a decision form whose
// set_sha256 is the store's binding of exactly that set; the attention queue
// holds one item for it.
func TestTheContentSetCardDrawsEveryEntryAndItsBinding(t *testing.T) {
	w := newContentSetsWorld(t)
	created := w.set.SetSHA256
	// one entry's media bound since the set was created: the card must bind
	// the set as it is NOW, never its creation-time hash
	w.bind(t, 0, outPNGBytes)
	cur, err := w.ps.ContentSet(w.ctx, w.set.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plugins.ContentSetSHA256(cur) == created {
		t.Fatal("control: binding media did not move the set's binding")
	}
	w.set = cur
	rec := w.do("GET", attentionPath+"?"+asksTabParam+"="+asksTabDrafts, "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) })
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("the Asks page: %d", rec.Code)
	}
	for _, want := range []string{`data-content-set="` + strconv.FormatInt(w.set.ID, 10) + `"`, "Spring posts", "2000-01-15", "2000-01-16",
		"Hola, a first post.", "Adiós, a second post.", "data-content-media-later", "data-content-thumb",
		`name="set_sha256" value="` + plugins.ContentSetSHA256(w.set) + `"`, "data-content-approve", "data-content-reject"} {
		if !strings.Contains(body, want) {
			t.Errorf("the Drafts tab lacks %q", want)
		}
	}
	var items []attentionItem
	items, err = w.srv.pendingDraftItems(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, it := range items {
		if it.Key == contentSetKey(w.set.ID) {
			n++
			if !draftsTabItem(it) {
				t.Errorf("the content set's item is not a Drafts tab item: %+v", it)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d attention items for the pending set; want 1", n)
	}
}

// TestTheContentSetDecisionNeedsAFreshSignInAndTheShownSet: a stale sign-in
// approves nothing (403 X-Muster-Step-Up, the set stays pending); a set whose
// media were bound after it was drawn is refused ContentSetChanged; the
// binding of the set as it is now approves it.
func TestTheContentSetDecisionNeedsAFreshSignInAndTheShownSet(t *testing.T) {
	w := newContentSetsWorld(t)
	path := contentSetsDecidePath + "/" + strconv.FormatInt(w.set.ID, 10) + "/decide"
	shown := plugins.ContentSetSHA256(w.set)
	approve := url.Values{"decision": {"approve"}, "set_sha256": {shown}}
	res := w.form(path, approve, false)
	if res.StatusCode != http.StatusForbidden || res.Header.Get("X-Muster-Step-Up") != "required" {
		t.Fatalf("an approval on a stale sign-in: %d %q", res.StatusCode, res.Header.Get("X-Muster-Step-Up"))
	}
	if st := w.status(t); st != plugins.ContentSetPending {
		t.Fatalf("after the stale approval the set is %s; want pending", st)
	}
	w.bind(t, 0, outPNGBytes)
	res = w.form(path, approve, true)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("approving the set as drawn before a binding: %d; want 409", res.StatusCode)
	}
	if b := new(bytes.Buffer); func() bool {
		_, _ = b.ReadFrom(res.Body)
		return !strings.Contains(b.String(), "changed since you looked")
	}() {
		t.Error("the refusal does not say the set changed")
	}
	if st := w.status(t); st != plugins.ContentSetPending {
		t.Fatalf("after the refused approval the set is %s; want pending", st)
	}
	cur, err := w.ps.ContentSet(w.ctx, w.set.ID)
	if err != nil {
		t.Fatal(err)
	}
	res = w.form(path, url.Values{"decision": {"approve"}, "set_sha256": {plugins.ContentSetSHA256(cur)}}, true)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("approving the set as it is now: %d", res.StatusCode)
	}
	if st := w.status(t); st != plugins.ContentSetApproved {
		t.Fatalf("after the approval the set is %s; want approved", st)
	}
}

// TestTheContentStopSwitches: the review card draws an entry in its veto
// window with Veto; the veto route vetoes it; the suspend route suspends the
// approved set; and an officer principal is refused both (nothing changes).
func TestTheContentStopSwitches(t *testing.T) {
	w := newContentSetsWorld(t)
	w.bind(t, 0, outPNGBytes)
	cur, _ := w.ps.ContentSet(w.ctx, w.set.ID)
	if _, err := w.ps.DecideContentSet(w.ctx, w.set.ID, plugins.ContentSetDecision{Approve: true, SetSHA256: plugins.ContentSetSHA256(cur),
		Via: plugins.DraftDecisionSource{Via: plugins.DraftViaBrowser}}); err != nil {
		t.Fatal(err)
	}
	page := w.do("GET", attentionPath+"?"+asksTabParam+"="+asksTabDrafts, "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) }).Body.String()
	for _, want := range []string{`data-content-review="` + strconv.FormatInt(w.set.ID, 10) + `"`, "data-content-veto", "Veto until", "data-content-thumb"} {
		if !strings.Contains(page, want) {
			t.Errorf("the review card lacks %q", want)
		}
	}
	entry := w.set.Entries[0].ID
	officer := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaOfficer})
	if _, refused := w.srv.vetoContentEntryAs(officer, entry, ""); refused == nil || refused.code != http.StatusForbidden {
		t.Errorf("an officer's veto: %+v; want 403", refused)
	}
	if _, refused := w.srv.suspendContentSetAs(officer, w.set.ID); refused == nil || refused.code != http.StatusForbidden {
		t.Errorf("an officer's suspension: %+v; want 403", refused)
	}
	if e, _, _ := w.ps.ContentEntry(w.ctx, entry); e.VetoedAt != nil {
		t.Fatal("an officer's veto changed the entry")
	}
	if res := w.form(contentEntriesPath+"/"+strconv.FormatInt(entry, 10)+"/veto", url.Values{"reason": {"off-brand"}}, true); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("the veto: %d", res.StatusCode)
	}
	if e, _, _ := w.ps.ContentEntry(w.ctx, entry); e.VetoedAt == nil || e.VetoReason == nil || *e.VetoReason != "off-brand" {
		t.Fatalf("after the veto: %+v", e)
	}
	if st := w.status(t); st != plugins.ContentSetApproved {
		t.Fatalf("control: before the suspension the set is %s", st)
	}
	if res := w.form(contentSetsDecidePath+"/"+strconv.FormatInt(w.set.ID, 10)+"/suspend", url.Values{}, false); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("the suspension (no step-up needed): %d", res.StatusCode)
	}
	if st := w.status(t); st != plugins.ContentSetSuspended {
		t.Fatalf("after the suspension the set is %s; want suspended", st)
	}
}

// TestTheContentMediaServeIsTheOwners: an entry's bound medium is served to
// its owner byte for byte; another owner's entry, an index past its media and
// an entry with none are 404.
func TestTheContentMediaServeIsTheOwners(t *testing.T) {
	w := newContentSetsWorld(t)
	e := w.bind(t, 0, outPNGBytes)
	get := func(id int64, n int) *http.Response {
		return w.do("GET", contentMediaLink(id, n), "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) }).Result()
	}
	res := get(e.ID, 0)
	got := new(bytes.Buffer)
	_, _ = got.ReadFrom(res.Body)
	if res.StatusCode != http.StatusOK || !bytes.Equal(got.Bytes(), outPNGBytes) {
		t.Fatalf("the owner's medium: %d, %d bytes", res.StatusCode, got.Len())
	}
	if res := get(e.ID, 1); res.StatusCode != http.StatusNotFound {
		t.Errorf("an index past its media: %d", res.StatusCode)
	}
	if res := get(w.set.Entries[1].ID, 0); res.StatusCode != http.StatusNotFound {
		t.Errorf("an entry with no media: %d", res.StatusCode)
	}
	// user 2's entry, its medium in the same object store
	sys := authz.System(context.Background())
	var plugin, set, other int64
	if err := w.f.pool.QueryRow(sys, `SELECT id FROM plugins WHERE owner_id = $1 AND name = 'example-other'`, w.other).Scan(&plugin); err != nil {
		t.Fatal(err)
	}
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugin_content_sets (owner_id, plugin_id, officer, title, set_sha256, expires_at)
		VALUES ($1, $2, 'marketing:other', 'Theirs', repeat('a', 64), now() + interval '1 day') RETURNING id`, w.other, plugin).Scan(&set); err != nil {
		t.Fatal(err)
	}
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugin_content_entries (owner_id, set_id, key, venue, target_kind, body, body_sha256, post_on, tz,
		media_sha256, media, media_bound_at)
		VALUES ($1, $2, 'd-1', 'example.social', 'post', 'x', encode(sha256('x'), 'hex'), '2000-01-01', 'UTC', ARRAY[$3],
		        jsonb_build_array(jsonb_build_object('sha256', $3::text, 'content_type', 'image/png', 'size', 1, 'key', $4::text)), now())
		RETURNING id`, w.other, set, sumHex(outPNGBytes), e.Media[0].Key).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if res := get(other, 0); res.StatusCode != http.StatusNotFound {
		t.Fatalf("another owner's entry's medium: %d; want 404", res.StatusCode)
	}
}

// TestTheOfficerPageListsItsContent: the officer's page has a Content section
// with each entry's state and Suspend on an approved set.
func TestTheOfficerPageListsItsContent(t *testing.T) {
	w := newContentSetsWorld(t)
	cur, _ := w.ps.ContentSet(w.ctx, w.set.ID)
	if _, err := w.ps.DecideContentSet(w.ctx, w.set.ID, plugins.ContentSetDecision{Approve: true, SetSHA256: plugins.ContentSetSHA256(cur),
		Via: plugins.DraftDecisionSource{Via: plugins.DraftViaBrowser}}); err != nil {
		t.Fatal(err)
	}
	rec := w.do("GET", officersPagePath+"/"+builtinOfficerID, "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) })
	body := rec.Body.String()
	for _, want := range []string{`id="` + officerContentID + `"`, `data-officer-content-set="` + strconv.FormatInt(w.set.ID, 10) + `"`,
		`data-content-state="` + plugins.ContentStateWaitingMedia + `"`, "waiting for media", "data-content-suspend"} {
		if !strings.Contains(body, want) {
			t.Errorf("the officer page (%d) lacks %q", rec.Code, want)
		}
	}
}

// TestTheContentSetFormsConfirmInPlace: both decision forms of a content-set
// card are marked data-step-up-form, so on the Asks page (which always draws
// the confirm dialog, renderAsksPage) a stale sign-in confirms in place and
// resubmits, rather than landing on a 403 page with no confirm.
func TestTheContentSetFormsConfirmInPlace(t *testing.T) {
	cs := plugins.ContentSet{ID: 9, Officer: "marketing:example", Title: "T", Status: plugins.ContentSetPending, VetoHours: 72, MaxPerDayPerVenue: 1,
		Entries: []plugins.ContentEntry{{ID: 1, SetID: 9, Key: "d-1", Venue: "example.social", TargetKind: plugins.TargetPost, Body: "x", TZ: "UTC"}}}
	body := contentSetCardHTML(cs, cardPlace{})
	if n := strings.Count(body, `action="`+contentSetsDecidePath+`/9/decide" data-step-up-form`); n != 2 {
		t.Fatalf("%d of the card's 2 decision forms are marked data-step-up-form:\n%s", n, body)
	}
}

// TestThePendingSetIsDecidedOnTheOfficersPage: a PENDING set is listed on its
// officer's page WITH its Approve all and Reject card bound to the set as it
// is, returning to that page, and the page draws the confirm dialog's script.
func TestThePendingSetIsDecidedOnTheOfficersPage(t *testing.T) {
	w := newContentSetsWorld(t)
	rec := w.do("GET", officersPagePath+"/"+builtinOfficerID, "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) })
	body := rec.Body.String()
	for _, want := range []string{`data-content-status="` + plugins.ContentSetPending + `"`, "data-content-approve", "data-content-reject",
		`name="set_sha256" value="` + plugins.ContentSetSHA256(w.set) + `"`,
		`name="return" value="` + officersPagePath + `/` + builtinOfficerID + `"`, "data-step-up-form"} {
		if !strings.Contains(body, want) {
			t.Errorf("the officer page (%d) lacks %q", rec.Code, want)
		}
	}
	if !strings.Contains(body, ui.StepUpFormScript) {
		t.Errorf("the officer page draws no confirm dialog for the pending set's forms")
	}
}

// TestThePendingSetCountsOnTheDraftsTab: with no reply draft, one pending set
// reads "Drafts (1)", on the page and in the live refresh's label.
func TestThePendingSetCountsOnTheDraftsTab(t *testing.T) {
	w := newContentSetsWorld(t)
	rec := w.do("GET", attentionPath, "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) })
	if !strings.Contains(rec.Body.String(), "Drafts (1)") {
		t.Errorf("the Asks page (%d) does not read Drafts (1) for one pending set", rec.Code)
	}
	rec = w.do("GET", "/attention/drafts", "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) })
	if !strings.Contains(rec.Body.String(), `"label":"Drafts (1)"`) {
		t.Errorf("the live refresh (%d) does not label the tab Drafts (1): %s", rec.Code, rec.Body.String())
	}
}
