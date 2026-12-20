package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/plugins"
)

// Approved content sets (content_sets.go, internal/plugins content_sets.go)
// end to end: the owner's API creates a set, the owner decides it, media are
// bound through the owner's API, the officer files the entry with
// officer_post_draft, the plugin uploads the bytes and checks it — and only
// then is it approved with no click, when every rule holds.

const contentVenue = "example.forum" // a venue with no venue rules

// contentEntryIn is one entry of a set as the API takes it.
type contentEntryIn struct {
	Key        string   `json:"key"`
	Venue      string   `json:"venue"`
	TargetKind string   `json:"target_kind"`
	Body       string   `json:"body"`
	PostOn     string   `json:"post_on"`
	TZ         string   `json:"tz"`
	Media      []string `json:"media_sha256,omitempty"`
}

// dayFromToday is today (UTC) moved by days, YYYY-MM-DD.
func dayFromToday(days int) string {
	return time.Now().UTC().AddDate(0, 0, days).Format(time.DateOnly)
}

// entry is a due entry (yesterday, UTC) with media later.
func entry(key, body string) contentEntryIn {
	return contentEntryIn{Key: key, Venue: contentVenue, TargetKind: plugins.TargetPost, Body: body, PostOn: dayFromToday(-1), TZ: "UTC"}
}

// createSet is POST /api/plugins/{plugin}/content-sets with the hook token
// (user 1), the set as the API answers it.
func (w *outboundWorld) createSet(t *testing.T, vetoHours, perDay int, entries ...contentEntryIn) plugins.ContentSet {
	t.Helper()
	return w.createSetTitled(t, "This month's posts", vetoHours, perDay, entries...)
}

// createSetTitled is createSet with the set's title.
func (w *outboundWorld) createSetTitled(t *testing.T, title string, vetoHours, perDay int, entries ...contentEntryIn) plugins.ContentSet {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"officer": builtinOfficerID, "title": title, "veto_hours": vetoHours,
		"max_per_day_per_venue": perDay, "entries": entries})
	rec := w.do("POST", "/api/plugins/"+outboundPluginName+"/content-sets", string(body), bearerTok(w.ownerToken(t)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create the set: %d %s", rec.Code, rec.Body.String())
	}
	var cs plugins.ContentSet
	if err := json.Unmarshal(rec.Body.Bytes(), &cs); err != nil {
		t.Fatal(err)
	}
	got, err := w.ps.ContentSet(w.ctx, cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The create answer carries the binding and each entry's body hash, so a
	// client reads them back rather than computing its own (round 0, Q2).
	var echo struct {
		SetSHA256 string `json:"set_sha256"`
		Entries   []struct {
			Key        string `json:"key"`
			BodySHA256 string `json:"body_sha256"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &echo); err != nil {
		t.Fatal(err)
	}
	if echo.SetSHA256 == "" || echo.SetSHA256 != plugins.ContentSetSHA256(got) || len(echo.Entries) != len(entries) {
		t.Fatalf("the create answer's set_sha256 %q / %d entries; want %q / %d", echo.SetSHA256, len(echo.Entries), plugins.ContentSetSHA256(got), len(entries))
	}
	for _, e := range echo.Entries {
		for _, in := range entries {
			if in.Key == e.Key && e.BodySHA256 != sumHex([]byte(in.Body)) {
				t.Fatalf("entry %s's echoed body_sha256 %q; want %q", e.Key, e.BodySHA256, sumHex([]byte(in.Body)))
			}
		}
	}
	return got
}

// approveSet is the owner's approval of set id, naming its binding now.
func (w *outboundWorld) approveSet(t *testing.T, id int64) plugins.ContentSet {
	t.Helper()
	cur, err := w.ps.ContentSet(w.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := w.ps.DecideContentSet(w.ctx, id, plugins.ContentSetDecision{Approve: true, SetSHA256: plugins.ContentSetSHA256(cur),
		Via: plugins.DraftDecisionSource{Via: plugins.DraftViaBrowser}})
	if err != nil {
		t.Fatalf("approve set %d: %v", id, err)
	}
	return cs
}

// bindMedia is POST /api/content-entries/{id}/media (the owner's API) with
// files, then moves the binding back by ago so a veto window can have passed.
func (w *outboundWorld) bindMedia(t *testing.T, entryID int64, ago time.Duration, files ...[]byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for i, f := range files {
		part, _ := mw.CreateFormFile("media", "m"+strconv.Itoa(i))
		_, _ = part.Write(f)
	}
	_ = mw.Close()
	rec := w.do("POST", "/api/content-entries/"+strconv.FormatInt(entryID, 10)+"/media", buf.String(), func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+w.ownerToken(t))
		r.Header.Set("Content-Type", mw.FormDataContentType())
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("bind media to entry %d: %d %s", entryID, rec.Code, rec.Body.String())
	}
	if ago > 0 {
		dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_content_entries SET media_bound_at = media_bound_at - make_interval(secs => `+
			strconv.Itoa(int(ago.Seconds()))+`) WHERE id = `+strconv.FormatInt(entryID, 10))
	}
}

// fileEntry is the officer's officer_post_draft for entry e with body and n
// media refs, the draft id (0 and the tool's answer when refused).
func (w *outboundWorld) fileEntry(e plugins.ContentEntry, body string, n int) (int64, string) {
	return w.fileEntryProject(e, body, n, nil)
}

// fileEntryProject is fileEntry naming project p (no `project` key when nil).
func (w *outboundWorld) fileEntryProject(e plugins.ContentEntry, body string, n int, p *string) (int64, string) {
	refs := []string{}
	for i := range n {
		refs = append(refs, "img/"+strconv.Itoa(i+1))
	}
	post := map[string]any{"plugin": outboundPluginName, "venue": e.Venue, "target": map[string]string{"kind": "post"},
		"body": body, "media": refs, "content_entry": e.ID}
	if p != nil {
		post["project"] = *p
	}
	b, _ := json.Marshal(post)
	return w.postDraft(string(b))
}

// uploadAndCheck is the plugin's check of draft id: it uploads media (one per
// ref, in order) and says it is sendable; the check's answered status.
func (w *outboundWorld) uploadAndCheck(t *testing.T, id int64, media ...[]byte) string {
	t.Helper()
	for i, m := range media {
		if rec := w.upload(w.tok, id, "img/"+strconv.Itoa(i+1), "image/webp", m, sumHex(m)); rec.Code != http.StatusCreated {
			t.Fatalf("upload img/%d of draft %d: %d %s", i+1, id, rec.Code, rec.Body.String())
		}
	}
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

// ownerToken is user 1's own personal API token, minted once per world: the
// one credential that creates a set and binds its media.
func (w *outboundWorld) ownerToken(t *testing.T) string {
	t.Helper()
	if w.personal == "" {
		w.personal = mintPersonalToken(t, w.f, 1)
	}
	return w.personal
}

// webp is a distinct sniffable WebP for n.
func webp(n byte) []byte { return append(append([]byte(nil), outWebPBytes...), n) }

// contentWorld is an outbound world with the content tables wiped after.
func newContentWorld(t *testing.T) *outboundWorld {
	t.Helper()
	return newContentWorldWith(t, outboundFixture{})
}

// newContentWorldWith is newContentWorld with fixture fx (pushes, …).
func newContentWorldWith(t *testing.T, fx outboundFixture) *outboundWorld {
	t.Helper()
	w := newOutboundWorldWith(t, true, fx)
	t.Cleanup(func() {
		dsn := dbtest.DSN(t)
		dbtest.OwnerExec(t, dsn, `DELETE FROM plugin_reply_drafts WHERE content_entry_id IS NOT NULL`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM plugin_content_sets`)
	})
	return w
}

// auditCount is how many audit rows of action name object.
func (w *outboundWorld) auditCount(t *testing.T, action, object, detailLike string) int {
	t.Helper()
	var n int
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT count(*) FROM audit_log WHERE action = $1 AND object = $2 AND detail::text LIKE $3`,
		action, object, "%"+detailLike+"%").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestAContentEntryIsApprovedWithNoClick: the whole path. A set created
// through the owner's API is PENDING (and a draft filed for it then stays
// pending: the control); approved, with the entry's media bound and its veto
// window passed, the officer's draft of exactly the entry is APPROVED at its
// plugin's check, the entry consumed by it, the approval audited as the
// content set's; the claim hands it out, and its sent result records the
// post's reference on the entry.
func TestAContentEntryIsApprovedWithNoClick(t *testing.T) {
	w := newContentWorld(t)
	const body = "Five minutes a day: today, the breath count."
	cs := w.createSet(t, 24, 1, entry("d-001", body))
	if cs.Status != plugins.ContentSetPending || len(cs.Entries) != 1 {
		t.Fatalf("the created set: %+v", cs)
	}
	if w.auditCount(t, "plugin.content_set.created", plugins.ContentObject(cs.ID), cs.SetSHA256) != 1 {
		t.Error("no plugin.content_set.created audit row naming its binding")
	}
	e := cs.Entries[0]
	img := webp(1)

	// The control: the set is still pending, so the draft waits for the owner.
	w.bindMedia(t, e.ID, 25*time.Hour, img)
	early, out := w.fileEntry(e, body, 1)
	if early == 0 {
		t.Fatalf("file the entry while its set is pending: %s", out)
	}
	if st := w.uploadAndCheck(t, early, img); st != "pending" {
		t.Fatalf("a draft of a PENDING set's entry, checked: %s; want pending", st)
	}

	cs = w.approveSet(t, cs.ID)
	if w.auditCount(t, "plugin.content_set.approved", plugins.ContentObject(cs.ID), cs.SetSHA256) != 1 {
		t.Error("no plugin.content_set.approved audit row naming its binding")
	}
	if w.auditCount(t, "plugin.content_entry.media_bound", plugins.ContentEntryObject(e.ID), sumHex(img)) != 1 {
		t.Error("no plugin.content_entry.media_bound audit row naming the bytes")
	}
	// officer_content_due lists it, with the draft already filed for it.
	due := w.call("officer_content_due", `{}`)
	if !strings.Contains(due, `"content_entry":`+strconv.FormatInt(e.ID, 10)) || !strings.Contains(due, `"state":"due"`) ||
		!strings.Contains(due, "draft "+strconv.FormatInt(early, 10)+" is already filed") {
		t.Errorf("officer_content_due: %s", due)
	}
	id, out := w.fileEntry(e, body, 1)
	if id == 0 {
		t.Fatalf("file the entry: %s", out)
	}
	if st := w.uploadAndCheck(t, id, img); st != "approved" {
		t.Fatalf("the entry's draft, checked: %s; want approved", st)
	}
	d := w.draft(id)
	if d.ApprovedBodySHA256 == nil || *d.ApprovedBodySHA256 != sumHex([]byte(body)) || len(d.ApprovedMediaSHA256) != 1 || d.ApprovedMediaSHA256[0] != sumHex(img) {
		t.Fatalf("the approval's binding: %v %v", d.ApprovedBodySHA256, d.ApprovedMediaSHA256)
	}
	got, _, err := w.ps.ContentEntry(w.ctx, e.ID)
	if err != nil || got.ConsumedDraftID == nil || *got.ConsumedDraftID != id {
		t.Fatalf("the entry's consumption: %v (%v); want draft %d", got.ConsumedDraftID, err, id)
	}
	if n := w.auditCount(t, "plugin.draft.approved", plugins.DraftObject(id), plugins.ContentVia(cs.ID, "d-001")); n != 1 {
		t.Errorf("%d plugin.draft.approved rows via the content set; want 1", n)
	}
	// The early draft can no longer be approved by the set (consumed), and stays the owner's.
	if w.draft(early).Status != plugins.DraftPending {
		t.Errorf("the early draft is %s; want pending", w.draft(early).Status)
	}
	rec := w.claim()
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"draft_id":`+strconv.FormatInt(id, 10)) {
		t.Fatalf("claim: %d %s; want draft %d", rec.Code, rec.Body.String(), id)
	}
	res := w.do("POST", "/plugin/v1/drafts/"+strconv.FormatInt(id, 10)+"/result", `{"ok":true,"external_ref":"post-77"}`, bearerTok(w.tok))
	if res.Code != http.StatusOK {
		t.Fatalf("result: %d %s", res.Code, res.Body.String())
	}
	if got, _, _ = w.ps.ContentEntry(w.ctx, e.ID); got.ExternalRef == nil || *got.ExternalRef != "post-77" {
		t.Errorf("the entry's external_ref: %v; want post-77", got.ExternalRef)
	}
}

// TestContentAutoApprovalIsRefusedUnlessEveryRuleHolds: each case breaks ONE
// rule and its draft stays an ordinary PENDING draft (nothing approved, the
// entry not consumed). The control at the end meets every rule and is
// approved.
func TestContentAutoApprovalIsRefusedUnlessEveryRuleHolds(t *testing.T) {
	w := newContentWorld(t)
	const body = "A post the owner approved."
	img := webp(2)
	// ready approves a fresh set of one entry e (edited by mod) with its media
	// bound 25 hours ago under a 24-hour veto window.
	ready := func(key string, mod func(*contentEntryIn)) (plugins.ContentSet, plugins.ContentEntry) {
		in := entry(key, body)
		if mod != nil {
			mod(&in)
		}
		cs := w.createSet(t, 24, 5, in)
		w.bindMedia(t, cs.Entries[0].ID, 25*time.Hour, img)
		cs = w.approveSet(t, cs.ID)
		return cs, cs.Entries[0]
	}
	pending := func(name string, id int64, e plugins.ContentEntry, status string) {
		t.Helper()
		if status != "pending" {
			t.Errorf("%s: the draft was %s; want pending", name, status)
		}
		if got, _, _ := w.ps.ContentEntry(w.ctx, e.ID); got.ConsumedDraftID != nil {
			t.Errorf("%s: the entry was consumed by draft %d", name, *got.ConsumedDraftID)
		}
		if n := w.auditCount(t, "plugin.draft.approved", plugins.DraftObject(id), ""); n != 0 {
			t.Errorf("%s: %d approval audit rows; want 0", name, n)
		}
	}

	_, e := ready("body-mismatch", nil)
	id, _ := w.fileEntry(e, body+" Edited.", 1)
	pending("a body mismatch", id, e, w.uploadAndCheck(t, id, img))

	_, e = ready("before-post-on", func(in *contentEntryIn) { in.PostOn = dayFromToday(2) })
	id, _ = w.fileEntry(e, body, 1)
	pending("before post_on", id, e, w.uploadAndCheck(t, id, img))

	cs := w.createSet(t, 24, 5, entry("in-veto", body))
	e = cs.Entries[0]
	w.bindMedia(t, e.ID, 23*time.Hour, img) // 1 hour left of a 24-hour window
	w.approveSet(t, cs.ID)
	id, _ = w.fileEntry(e, body, 1)
	pending("inside the veto window", id, e, w.uploadAndCheck(t, id, img))

	_, e = ready("vetoed", nil)
	if _, err := w.ps.VetoContentEntry(w.ctx, e.ID, "not this one"); err != nil {
		t.Fatal(err)
	}
	id, _ = w.fileEntry(e, body, 1)
	pending("a vetoed entry", id, e, w.uploadAndCheck(t, id, img))

	cs, e = ready("suspended", nil)
	if _, err := w.ps.SuspendContentSet(w.ctx, cs.ID); err != nil {
		t.Fatal(err)
	}
	id, _ = w.fileEntry(e, body, 1)
	pending("a suspended set", id, e, w.uploadAndCheck(t, id, img))

	_, e = ready("media-mismatch", nil)
	id, _ = w.fileEntry(e, body, 1)
	pending("a media hash mismatch", id, e, w.uploadAndCheck(t, id, webp(3)))

	// an expired set: created to expire in 2 seconds, approved, then waited out
	exp := time.Now().Add(2 * time.Second).UTC().Format(time.RFC3339Nano)
	raw, _ := json.Marshal(map[string]any{"officer": builtinOfficerID, "title": "Short", "veto_hours": 24, "expires_at": exp,
		"entries": []contentEntryIn{entry("expired", body)}})
	rec := w.do("POST", "/api/plugins/"+outboundPluginName+"/content-sets", string(raw), bearerTok(w.ownerToken(t)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create the short set: %d %s", rec.Code, rec.Body.String())
	}
	var short plugins.ContentSet
	_ = json.Unmarshal(rec.Body.Bytes(), &short)
	short, _ = w.ps.ContentSet(w.ctx, short.ID)
	w.bindMedia(t, short.Entries[0].ID, 25*time.Hour, img)
	w.approveSet(t, short.ID)
	time.Sleep(time.Until(short.ExpiresAt) + 50*time.Millisecond)
	id, _ = w.fileEntry(short.Entries[0], body, 1)
	pending("an expired set", id, short.Entries[0], w.uploadAndCheck(t, id, img))

	// a draft naming a project: an entry names none, so it is the owner's
	_, e = ready("names-project", nil)
	proj := draftProject
	id, out := w.fileEntryProject(e, body, 1, &proj)
	if id == 0 {
		t.Fatalf("file the entry naming a project: %s", out)
	}
	pending("a draft naming a project", id, e, w.uploadAndCheck(t, id, img))

	// the control: every rule holds
	_, e = ready("control", nil)
	id, _ = w.fileEntry(e, body, 1)
	if st := w.uploadAndCheck(t, id, img); st != "approved" {
		t.Fatalf("control: a draft meeting every rule was %s; want approved", st)
	}
	// and a draft naming the empty project names none: still approved
	_, e = ready("empty-project", nil)
	empty := ""
	id, out = w.fileEntryProject(e, body, 1, &empty)
	if id == 0 {
		t.Fatalf("file the entry naming the empty project: %s", out)
	}
	if st := w.uploadAndCheck(t, id, img); st != "approved" {
		t.Fatalf("a draft naming the empty project was %s; want approved", st)
	}
}

// TestAContentEntryIsFiledOnlyByItsOfficerAndPlugin: a draft naming another
// owner's entry, or an entry of a set of another officer, is refused at the
// filing (nothing filed); a reply cannot name one.
func TestAContentEntryIsFiledOnlyByItsOfficerAndPlugin(t *testing.T) {
	w := newContentWorld(t)
	cs := w.createSet(t, 24, 1, entry("d-001", "Hello."))
	e := cs.Entries[0]
	// an entry of a set whose officer is not the filer's
	dsn := dbtest.DSN(t)
	dbtest.OwnerExec(t, dsn, `INSERT INTO plugin_content_sets (owner_id, plugin_id, officer, title, set_sha256, expires_at)
		VALUES (1, `+strconv.FormatInt(w.plugin.ID, 10)+`, 'marketing:other', 'Other', repeat('a', 64), now() + interval '1 day')`)
	var otherSet int64
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT id FROM plugin_content_sets WHERE officer = 'marketing:other'`).Scan(&otherSet); err != nil {
		t.Fatal(err)
	}
	dbtest.OwnerExec(t, dsn, `INSERT INTO plugin_content_entries (owner_id, set_id, key, venue, target_kind, body, body_sha256, post_on, tz)
		VALUES (1, `+strconv.FormatInt(otherSet, 10)+`, 'd-001', 'example.forum', 'post', 'Hello.', encode(sha256(convert_to('Hello.', 'UTF8')), 'hex'), current_date, 'UTC')`)
	var otherEntry int64
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT id FROM plugin_content_entries WHERE set_id = $1`, otherSet).Scan(&otherEntry); err != nil {
		t.Fatal(err)
	}
	wrong := e
	wrong.ID = otherEntry
	if id, out := w.fileEntry(wrong, "Hello.", 0); id != 0 || !strings.Contains(out, "is not an entry of a content set of this plugin and officer") {
		t.Errorf("filing another officer's entry: %d %s; want refused", id, out)
	}
	reply, _ := json.Marshal(map[string]any{"plugin": outboundPluginName, "venue": contentVenue, "target": map[string]string{"kind": "reply", "ref": "t1"},
		"body": "Hello.", "content_entry": e.ID})
	if id, out := w.postDraft(string(reply)); id != 0 || !strings.Contains(out, "only a post names a content_entry") {
		t.Errorf("a reply naming an entry: %d %s; want refused", id, out)
	}
	if id, out := w.fileEntry(e, "Hello.", 0); id == 0 {
		t.Errorf("control: filing its own officer's entry: %s", out)
	}
}

// TestTwoDraftsForOneEntryAreApprovedOnce: two drafts of the same entry,
// checked at the same moment, are approved ONCE — one approved, the other
// left pending — whichever wins.
func TestTwoDraftsForOneEntryAreApprovedOnce(t *testing.T) {
	w := newContentWorld(t)
	const body = "One post, filed twice."
	img := webp(4)
	cs := w.createSet(t, 24, 5, entry("d-001", body))
	e := cs.Entries[0]
	w.bindMedia(t, e.ID, 25*time.Hour, img)
	w.approveSet(t, cs.ID)
	var ids []int64
	for range 2 {
		id, out := w.fileEntry(e, body, 1)
		if id == 0 {
			t.Fatalf("file: %s", out)
		}
		if rec := w.upload(w.tok, id, "img/1", "image/webp", img, sumHex(img)); rec.Code != http.StatusCreated {
			t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
		}
		ids = append(ids, id)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	statuses := make([]string, 2)
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			d, _, err := w.ps.CheckDraft(w.ctx, w.plugin.ID, id, plugins.DraftCheck{Sendable: true})
			if err != nil {
				statuses[i] = "error: " + err.Error()
				return
			}
			statuses[i] = string(d.Status)
		}()
	}
	close(start)
	wg.Wait()
	approved := 0
	for i, st := range statuses {
		switch st {
		case "approved":
			approved++
		case "pending":
		default:
			t.Errorf("draft %d: %s", ids[i], st)
		}
	}
	if approved != 1 {
		t.Fatalf("%d of the two drafts approved (%v); want exactly 1", approved, statuses)
	}
	got, _, _ := w.ps.ContentEntry(w.ctx, e.ID)
	if got.ConsumedDraftID == nil || (*got.ConsumedDraftID != ids[0] && *got.ConsumedDraftID != ids[1]) {
		t.Fatalf("the entry is consumed by %v; want one of %v", got.ConsumedDraftID, ids)
	}
	if w.draft(*got.ConsumedDraftID).Status != plugins.DraftApproved {
		t.Error("the entry names a draft that is not the approved one")
	}
}

// TestTheDailyCapHolds: a set capped at 1 a day per venue approves its first
// due entry of the day and leaves the second pending; an entry on another
// venue is not counted against it.
func TestTheDailyCapHolds(t *testing.T) {
	w := newContentWorld(t)
	img := webp(5)
	other := entry("c-other-venue", "Third.")
	other.Venue = "example.other"
	cs := w.createSet(t, 24, 1, entry("a-first", "First."), entry("b-second", "Second."), other)
	for _, e := range cs.Entries {
		w.bindMedia(t, e.ID, 25*time.Hour, img)
	}
	cs = w.approveSet(t, cs.ID)
	want := map[string]string{"a-first": "approved", "b-second": "pending", "c-other-venue": "approved"}
	for _, e := range cs.Entries {
		id, out := w.fileEntry(e, e.Body, 1)
		if id == 0 {
			t.Fatalf("file %s: %s", e.Key, out)
		}
		if st := w.uploadAndCheck(t, id, img); st != want[e.Key] {
			t.Errorf("%s: %s; want %s", e.Key, st, want[e.Key])
		}
	}
}

// TestAChangedSetIsNotApproved: binding an entry's media changes the set's
// binding, so a decision naming the binding the owner saw BEFORE is refused
// (ErrContentSetChanged) and the set stays pending; the decision naming the
// binding now goes through. Through the MCP relay too.
func TestAChangedSetIsNotApproved(t *testing.T) {
	w := newContentWorld(t)
	cs := w.createSet(t, 24, 1, entry("d-001", "Hello."))
	shown := plugins.ContentSetSHA256(cs)
	w.bindMedia(t, cs.Entries[0].ID, 0, webp(6))
	_, err := w.ps.DecideContentSet(w.ctx, cs.ID, plugins.ContentSetDecision{Approve: true, SetSHA256: shown,
		Via: plugins.DraftDecisionSource{Via: plugins.DraftViaBrowser}})
	if !errors.Is(err, plugins.ErrContentSetChanged) {
		t.Fatalf("approving the binding shown before the media were bound: %v; want ErrContentSetChanged", err)
	}
	if got, _ := w.ps.ContentSet(w.ctx, cs.ID); got.Status != plugins.ContentSetPending {
		t.Fatalf("after the refusal the set is %s", got.Status)
	}
	if got := w.approveSet(t, cs.ID); got.Status != plugins.ContentSetApproved {
		t.Fatalf("control: approving the binding now: %s", got.Status)
	}
}

// TestAnOfficerCannotDecideOrCreateAContentSet: the officer's own principal
// cannot approve a set (officerDeciderRefusal), and an agent's door cannot
// create one.
func TestAnOfficerCannotDecideOrCreateAContentSet(t *testing.T) {
	w := newContentWorld(t)
	cs := w.createSet(t, 24, 1, entry("d-001", "Hello."))
	asOfficer := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaOfficer})
	if _, refused := w.srv.decideContentSetAs(asOfficer, cs.ID, plugins.ContentSetDecision{Approve: true, SetSHA256: plugins.ContentSetSHA256(cs),
		Via: plugins.DraftDecisionSource{Via: plugins.DraftViaBrowser}}); refused == nil || refused.code != http.StatusForbidden {
		t.Fatalf("an officer approving a content set: %+v; want 403", refused)
	}
	if got, _ := w.ps.ContentSet(w.ctx, cs.ID); got.Status != plugins.ContentSetPending {
		t.Fatalf("after the officer's attempt the set is %s", got.Status)
	}
}

// TestContentDeciderRefusal pins the team rule's Go half: a team never
// decides its own set; a non-manager never decides a team's; the manager who
// requested it does not approve it (but may reject it); another manager may.
func TestContentDeciderRefusal(t *testing.T) {
	requester := int64(41)
	cs := plugins.ContentSet{OwnerID: 9, RequestedByUser: &requester}
	team := authz.Principal{UserID: 9, Team: true, Role: authz.RoleMember, Via: authz.ViaOfficer}
	if contentDeciderRefusal(team, cs, true) != DraftTeamSelfDecide {
		t.Error("the team approving its own set was not refused")
	}
	mgr := func(uid int64, role authz.TeamRole) authz.Principal {
		return authz.Principal{UserID: uid, Role: authz.RoleMember, Via: authz.ViaSession, Teams: authz.Memberships("9:" + string(role))}
	}
	if contentDeciderRefusal(mgr(42, authz.TeamOperator), cs, true) != DraftTeamNotManager {
		t.Error("an operator approving the team's set was not refused")
	}
	if got := contentDeciderRefusal(mgr(41, authz.TeamManager), cs, true); !strings.Contains(got, "requested this content set") {
		t.Errorf("the requester approving: %q; want refused", got)
	}
	if got := contentDeciderRefusal(mgr(41, authz.TeamManager), cs, false); got != "" {
		t.Errorf("the requester rejecting: %q; want allowed", got)
	}
	if got := contentDeciderRefusal(mgr(43, authz.TeamManager), cs, true); got != "" {
		t.Errorf("another manager approving: %q; want allowed", got)
	}
	own := plugins.ContentSet{OwnerID: 7, RequestedByUser: &[]int64{7}[0]}
	if got := contentDeciderRefusal(authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaSession}, own, true); got != "" {
		t.Errorf("a person approving their own set: %q; want allowed", got)
	}
}

// TestTheContentRoutesAreOwnerScoped: user 2's personal token cannot create
// a set on user 1's plugin (no such plugin of theirs), does not see user 1's
// sets, and cannot bind media to user 1's entry — each the answer a ghost
// gets. And NO plugin binds an entry's media (round 0, D1): there is no
// plugin route for it, so even the set's own plugin's token is answered 404.
// CONTROLS: user 1's token lists the set and binds its entry.
func TestTheContentRoutesAreOwnerScoped(t *testing.T) {
	w := newContentWorld(t)
	cs := w.createSet(t, 24, 1, entry("d-001", "Hello."))
	e := cs.Entries[0]
	two := mintPersonalToken(t, w.f, w.other)
	body, _ := json.Marshal(map[string]any{"officer": builtinOfficerID, "title": "Theirs", "entries": []contentEntryIn{entry("x-1", "Hi.")}})
	if rec := w.do("POST", "/api/plugins/"+outboundPluginName+"/content-sets", string(body), bearerTok(two)); rec.Code != http.StatusNotFound {
		t.Errorf("user 2 creating a set on user 1's plugin: %d %s; want 404", rec.Code, rec.Body.String())
	}
	list := func(tok string) string {
		rec := w.do("GET", "/api/content-sets", "", bearerTok(tok))
		if rec.Code != http.StatusOK {
			t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if got := list(two); strings.Contains(got, `"id":`+strconv.FormatInt(cs.ID, 10)) || !strings.Contains(got, `"sets":[]`) {
		t.Errorf("user 2's list: %s; want none of user 1's", got)
	}
	if got := list(connTestHookToken); !strings.Contains(got, `"id":`+strconv.FormatInt(cs.ID, 10)) {
		t.Errorf("control: user 1's list lacks set %d: %s", cs.ID, got)
	}
	multipartOf := func(b []byte) (string, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		part, _ := mw.CreateFormFile("media", "m")
		_, _ = part.Write(b)
		_ = mw.Close()
		return buf.String(), mw.FormDataContentType()
	}
	bind := func(path, tok string) int {
		data, ct := multipartOf(webp(9))
		return w.do("POST", path, data, func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+tok)
			r.Header.Set("Content-Type", ct)
		}).Code
	}
	id := strconv.FormatInt(e.ID, 10)
	if code := bind("/api/content-entries/"+id+"/media", two); code != http.StatusNotFound {
		t.Errorf("user 2's token binding user 1's entry: %d; want 404", code)
	}
	if code := bind("/plugin/v1/content/"+id+"/media", w.tok); code != http.StatusNotFound {
		t.Errorf("the set's own plugin binding its entry: %d; want 404 (media binding is the owner's alone)", code)
	}
	if got, _, _ := w.ps.ContentEntry(w.ctx, e.ID); got.MediaBoundAt != nil {
		t.Fatal("an outsider's binding reached the entry")
	}
	if code := bind("/api/content-entries/"+id+"/media", w.ownerToken(t)); code != http.StatusOK {
		t.Errorf("control: the owner binding its entry: %d; want 200", code)
	}
	if got, _, _ := w.ps.ContentEntry(w.ctx, e.ID); got.MediaBoundAt == nil || got.MediaBoundBy == nil || *got.MediaBoundBy != 1 {
		t.Errorf("the owner's binding: bound_at %v by %v; want bound by user 1", got.MediaBoundAt, got.MediaBoundBy)
	}
}
