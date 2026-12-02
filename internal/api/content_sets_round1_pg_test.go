package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/users"
)

// multipartMedia is one "media" part of b, and its Content-Type.
func multipartMedia(b []byte) (string, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, _ := mw.CreateFormFile("media", "m")
	_, _ = part.Write(b)
	_ = mw.Close()
	return buf.String(), mw.FormDataContentType()
}

// TestOnlyThePersonalTokenCreatesAndBinds (round 1, R1): the shared hook
// token acts as user 1 for any process that holds it (the chief, a host
// officer, an agent on that machine), so it neither creates a set nor binds
// — or replaces — an entry's media: 403, nothing stored. CONTROL: the
// owner's own personal token does both.
func TestOnlyThePersonalTokenCreatesAndBinds(t *testing.T) {
	w := newContentWorld(t)
	body, _ := json.Marshal(map[string]any{"officer": builtinOfficerID, "title": "Posts", "veto_hours": 24, "entries": []contentEntryIn{entry("d-001", "Hello.")}})
	create := func(tok string) *http.Response {
		return w.do("POST", "/api/plugins/"+outboundPluginName+"/content-sets", string(body), bearerTok(tok)).Result()
	}
	if res := create(connTestHookToken); res.StatusCode != http.StatusForbidden {
		t.Fatalf("the hook token creating a set: %d; want 403", res.StatusCode)
	}
	var n int
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT count(*) FROM plugin_content_sets`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d sets after the hook token's attempt (%v); want 0", n, err)
	}
	cs := w.createSet(t, 24, 1, entry("d-001", "Hello.")) // the control: the personal token
	id := strconv.FormatInt(cs.Entries[0].ID, 10)
	bind := func(tok string) int {
		data, ct := multipartMedia(webp(7))
		return w.do("POST", "/api/content-entries/"+id+"/media", data, func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+tok)
			r.Header.Set("Content-Type", ct)
		}).Code
	}
	if code := bind(connTestHookToken); code != http.StatusForbidden {
		t.Fatalf("the hook token binding media: %d; want 403", code)
	}
	if got, _, _ := w.ps.ContentEntry(w.ctx, cs.Entries[0].ID); got.MediaBoundAt != nil {
		t.Fatal("the hook token's binding reached the entry")
	}
	if code := bind(w.ownerToken(t)); code != http.StatusOK {
		t.Fatalf("control: the owner's personal token binding media: %d; want 200", code)
	}
	// and the hook token cannot REPLACE the owner's media either
	if code := bind(connTestHookToken); code != http.StatusForbidden {
		t.Fatalf("the hook token replacing media: %d; want 403", code)
	}
}

// TestNewMediaInTheVetoWindowIsAnAttentionItem (round 1, R2): an approved
// set whose entry's media are bound is an attention item — so a badge and a
// push — naming the entry, when its veto window ends and where to veto;
// re-binding the media makes a NEW item (a new key), so it pushes again.
// CONTROL: before any binding there is no such item.
func TestNewMediaInTheVetoWindowIsAnAttentionItem(t *testing.T) {
	w := newContentWorld(t)
	cs := w.createSet(t, 24, 1, entry("d-001", "Hello."))
	w.approveSet(t, cs.ID)
	review := func() []attentionItem {
		t.Helper()
		items, err := w.srv.pendingDraftItems(w.ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []attentionItem
		for _, it := range items {
			if strings.HasPrefix(it.Key, "content-review-"+strconv.FormatInt(cs.ID, 10)+"-") {
				out = append(out, it)
			}
		}
		return out
	}
	if got := review(); len(got) != 0 {
		t.Fatalf("control: %d review items before any media; want 0", len(got))
	}
	w.bindMedia(t, cs.Entries[0].ID, 0, webp(8))
	first := review()
	if len(first) != 1 {
		t.Fatalf("%d review items after the binding; want 1", len(first))
	}
	it := first[0]
	e, _, _ := w.ps.ContentEntry(w.ctx, cs.Entries[0].ID)
	got, _ := w.ps.ContentSet(w.ctx, cs.ID)
	end := plugins.VetoEndsAt(got, e).UTC().Format("2006-01-02 15:04 UTC")
	for _, want := range []string{"d-001", "veto until " + end, "Veto on the Asks page"} {
		if !strings.Contains(it.pushText, want) {
			t.Errorf("the push text %q lacks %q", it.pushText, want)
		}
	}
	if !strings.Contains(it.Detail, "d-001") || !strings.Contains(it.Link, "#content-review-") || !draftsTabItem(it) {
		t.Errorf("the review item: %+v", it)
	}
	time.Sleep(2 * time.Millisecond)
	w.bindMedia(t, cs.Entries[0].ID, 0, webp(9))
	second := review()
	if len(second) != 1 || second[0].Key == it.Key {
		t.Fatalf("after a re-binding: %v; want one item with a NEW key (was %s)", second, it.Key)
	}
}

// TestMediaLaterNeedsADayToVeto (round 1, Y1): a set with any entry whose
// media are bound later takes veto_hours of at least 24 (0 and 23 are
// refused); one whose every entry names its media may have 0.
func TestMediaLaterNeedsADayToVeto(t *testing.T) {
	w := newContentWorld(t)
	post := func(veto int, e contentEntryIn) *http.Response {
		b, _ := json.Marshal(map[string]any{"officer": builtinOfficerID, "title": "Posts", "veto_hours": veto, "entries": []contentEntryIn{e}})
		return w.do("POST", "/api/plugins/"+outboundPluginName+"/content-sets", string(b), bearerTok(w.ownerToken(t))).Result()
	}
	for _, veto := range []int{0, 23} {
		if res := post(veto, entry("later", "Hello.")); res.StatusCode != http.StatusBadRequest {
			t.Errorf("media later with veto_hours %d: %d; want 400", veto, res.StatusCode)
		}
	}
	if res := post(24, entry("later", "Hello.")); res.StatusCode != http.StatusCreated {
		t.Errorf("control: media later with veto_hours 24: %d; want 201", res.StatusCode)
	}
	pinned := entry("pinned", "Hello.")
	pinned.Media = []string{sumHex(webp(1))}
	if res := post(0, pinned); res.StatusCode != http.StatusCreated {
		t.Errorf("control: pinned media with veto_hours 0: %d; want 201", res.StatusCode)
	}
}

// TestNoTeamMemberBindsATeamsEntry (round 1, Y2): binding takes a personal
// token, which carries no team scope, so it reaches its owner's own sets
// only. A team's entry is "no such content entry" even to a manager of the
// team (here the one who would have requested it), before or after another
// manager approves the set; nothing is bound.
func TestNoTeamMemberBindsATeamsEntry(t *testing.T) {
	w := newContentWorld(t)
	sys := authz.System(context.Background())
	team, err := users.NewPG(w.f.pool).CreateTeam(sys, users.Actor{UserID: 1, Via: authz.ViaSession}, "content-team-"+strconv.FormatInt(time.Now().UnixNano(), 36), 1)
	if err != nil {
		t.Fatal(err)
	}
	dsn := dbtest.DSN(t)
	var plugin, set, ent int64
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope, capabilities)
		VALUES ($1, 'team-relay', 'Relay', 'h-team-content', 'example', '{messages,draft_checks}') RETURNING id`, team.ID).Scan(&plugin); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dbtest.OwnerExec(t, dsn, `DELETE FROM plugins WHERE id = `+strconv.FormatInt(plugin, 10)) })
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugin_content_sets (owner_id, plugin_id, officer, title, set_sha256, expires_at, status, decided_at)
		VALUES ($1, $2, 'marketing:team', 'Team posts', repeat('a', 64), now() + interval '30 days', 'approved', now()) RETURNING id`, team.ID, plugin).Scan(&set); err != nil {
		t.Fatal(err)
	}
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugin_content_entries (owner_id, set_id, key, venue, target_kind, body, body_sha256, post_on, tz)
		VALUES ($1, $2, 'd-001', 'example.forum', 'post', 'Hi.', encode(sha256(convert_to('Hi.', 'UTF8')), 'hex'), current_date, 'UTC') RETURNING id`,
		team.ID, set).Scan(&ent); err != nil {
		t.Fatal(err)
	}
	data, ct := multipartMedia(webp(5))
	code := w.do("POST", "/api/content-entries/"+strconv.FormatInt(ent, 10)+"/media", data, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+w.ownerToken(t))
		r.Header.Set("Content-Type", ct)
	}).Code
	if code != http.StatusNotFound {
		t.Fatalf("the team's manager binding the team's entry with their personal token: %d; want 404", code)
	}
	var bound bool
	if err := w.f.pool.QueryRow(sys, `SELECT media_bound_at IS NOT NULL FROM plugin_content_entries WHERE id = $1`, ent).Scan(&bound); err != nil || bound {
		t.Fatalf("the team's entry was bound (%v)", err)
	}
}

// TestTheContentSetCardDrawsEveryEntryWhole (round 1, Y3): a card of more
// entries than it draws open still draws EVERY entry (the rest in one
// collapsible list) and every body WHOLE — no "and N more", no "…".
func TestTheContentSetCardDrawsEveryEntryWhole(t *testing.T) {
	long := strings.Repeat("a long sentence of the owner's own. ", 20) + "THE END"
	cs := plugins.ContentSet{ID: 9, Officer: "marketing:example", Title: "T", Status: plugins.ContentSetPending, VetoHours: 72, MaxPerDayPerVenue: 1}
	for i := range contentCardShown + 5 {
		cs.Entries = append(cs.Entries, plugins.ContentEntry{ID: int64(i + 1), SetID: 9, Key: "d-" + strconv.Itoa(1000+i), Venue: "example.social",
			TargetKind: plugins.TargetPost, Body: long + " " + strconv.Itoa(i), TZ: "UTC"})
	}
	body := contentSetCardHTML(cs, cardPlace{})
	for _, e := range cs.Entries {
		if !strings.Contains(body, e.Key) || !strings.Contains(body, "THE END "+strconv.Itoa(int(e.ID-1))+"</pre>") {
			t.Errorf("the card does not draw entry %s whole", e.Key)
		}
	}
	if strings.Contains(body, "more entries (all in the approval)</li>") || strings.Contains(body, "…") {
		t.Error("the card still cuts or counts entries instead of drawing them")
	}
	if !strings.Contains(body, "data-content-more") {
		t.Error("the entries past the first are not in the collapsible list")
	}
}

// TestTheStepUpCardNamesTheSetsTerms (round 1, Y4): on a host officer's
// machine the phone card for plugin_content_set_decide says what the
// standing approval covers: the title, the officer, how many entries, the
// veto window and the expiry.
func TestTheStepUpCardNamesTheSetsTerms(t *testing.T) {
	w := newContentWorld(t)
	cs := w.createSet(t, 48, 1, entry("d-001", "Hello."), entry("d-002", "Again."))
	card := w.srv.stepUpCardFor(w.ctx, "host-a", toolCaller{}, pluginContentSetDecideTool,
		`{"set_id":`+strconv.FormatInt(cs.ID, 10)+`,"set_sha256":"x","decision":"approve"}`, hostStepUpTools[pluginContentSetDecideTool], "", "")
	for _, want := range []string{`"This month's posts"`, builtinOfficerID, "2 scheduled posts", "48-hour veto window", cs.ExpiresAt.UTC().Format(time.DateOnly)} {
		if !strings.Contains(card.Preview, want) {
			t.Errorf("the step-up card's preview %q lacks %q", card.Preview, want)
		}
	}
	var _ *attention.StepUpCard = card
}

// TestAnEntryWhoseDraftDidNotGoShowsIt (round 1, Y5): an entry whose draft
// was approved and then failed (or was withdrawn, expired, or left
// unconfirmed) shows that, not "approved, not sent yet"; the officer's
// Content section says so.
func TestAnEntryWhoseDraftDidNotGoShowsIt(t *testing.T) {
	w := newContentWorld(t)
	const body = "One post."
	img := webp(3)
	cs := w.createSet(t, 24, 1, entry("d-001", body))
	w.bindMedia(t, cs.Entries[0].ID, 25*time.Hour, img)
	w.approveSet(t, cs.ID)
	id, out := w.fileEntry(cs.Entries[0], body, 1)
	if id == 0 {
		t.Fatal(out)
	}
	if st := w.uploadAndCheck(t, id, img); st != "approved" {
		t.Fatalf("the draft: %s", st)
	}
	state := func() string {
		got, _ := w.ps.ContentSet(w.ctx, cs.ID)
		return plugins.EntryState(got, got.Entries[0], time.Now())
	}
	if st := state(); st != plugins.ContentStateApproved {
		t.Fatalf("control: approved and unsent is %s", st)
	}
	if rec := w.claim(); rec.Code != http.StatusOK {
		t.Fatalf("claim: %d", rec.Code)
	}
	if rec := w.do("POST", "/plugin/v1/drafts/"+strconv.FormatInt(id, 10)+"/result", `{"ok":false,"detail":"the venue refused it"}`, bearerTok(w.tok)); rec.Code != http.StatusOK {
		t.Fatalf("result: %d %s", rec.Code, rec.Body.String())
	}
	if st := state(); st != plugins.ContentStateFailed {
		t.Fatalf("after its draft failed the entry is %s; want %s", st, plugins.ContentStateFailed)
	}
	page := w.do("GET", officersPagePath+"/"+builtinOfficerID, "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) }).Body.String()
	if !strings.Contains(page, `data-content-state="`+plugins.ContentStateFailed+`"`) || !strings.Contains(page, "Approved, then failed: not sent") {
		t.Error("the officer's Content section does not say the entry's draft failed")
	}
}

// TestThePluginReadsItsOwnEntrysMediaOnly (the posting plugin's media): the
// set's own plugin reads each bound medium of a due entry from the path
// officer_content_due lists, byte for byte, and uploads them to the draft,
// which is then approved at its check; its check listing and its claim both
// name the draft's content_entry (id and key). Refused: another plugin (404), the
// hook token (never a plugin door), a medium past the entry's (404), an
// entry of a pending, suspended or expired set, a vetoed entry and an
// unbound one (409). The route never binds anything.
func TestThePluginReadsItsOwnEntrysMediaOnly(t *testing.T) {
	w := newContentWorld(t)
	const body = "A carousel post."
	cover, slide := webp(11), webp(12)
	cs := w.createSet(t, 24, 5, entry("d-001", body), entry("d-002", "Unbound."), entry("d-003", "Vetoed."))
	byKey := map[string]plugins.ContentEntry{}
	for _, e := range cs.Entries {
		byKey[e.Key] = e
	}
	w.bindMedia(t, byKey["d-001"].ID, 25*time.Hour, cover, slide)
	w.bindMedia(t, byKey["d-003"].ID, 25*time.Hour, webp(13))
	get := func(tok string, id int64, n int) *http.Response {
		return w.do("GET", plugins.ContentMediaPath(id, n), "", bearerTok(tok)).Result()
	}
	if res := get(w.tok, byKey["d-001"].ID, 1); res.StatusCode != http.StatusConflict {
		t.Fatalf("a medium of a PENDING set: %d; want 409", res.StatusCode)
	}
	w.approveSet(t, cs.ID)
	if _, err := w.ps.VetoContentEntry(w.ctx, byKey["d-003"].ID, ""); err != nil {
		t.Fatal(err)
	}
	// officer_content_due names the refs, hashes and paths, in order
	var due struct {
		Entries []plugins.DueContentEntry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(w.call("officer_content_due", `{}`)), &due); err != nil {
		t.Fatal(err)
	}
	var listed plugins.DueContentEntry
	for _, d := range due.Entries {
		if d.Key == "d-001" {
			listed = d
		}
	}
	if len(listed.Media) != 2 || listed.Media[0].Ref != "d-001/1" || listed.Media[1].Ref != "d-001/2" ||
		listed.Media[0].SHA256 != sumHex(cover) || listed.Media[1].SHA256 != sumHex(slide) ||
		listed.Media[0].Path != plugins.ContentMediaPath(byKey["d-001"].ID, 1) {
		t.Fatalf("officer_content_due's media for d-001: %+v", listed.Media)
	}
	var fetched [][]byte
	for i, m := range listed.Media {
		res := w.do("GET", m.Path, "", bearerTok(w.tok)).Result()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/webp" || sumHex(b) != m.SHA256 {
			t.Fatalf("medium %d: %d %s, %d bytes hashing %s; want 200 image/webp hashing %s", i+1, res.StatusCode,
				res.Header.Get("Content-Type"), len(b), sumHex(b), m.SHA256)
		}
		fetched = append(fetched, b)
	}
	// a second plugin of the SAME owner (row-level security lets it see the
	// entry): only the set's own plugin is served
	sess1 := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession})
	sibling, _, err := w.ps.CreatePlugin(sess1, plugins.NewPlugin{Name: "example-late", Label: "Sibling", DataScope: "example",
		Capabilities: []plugins.Capability{plugins.CapMessages, plugins.CapDraftChecks}})
	if err != nil {
		t.Fatal(err)
	}
	for name, res := range map[string]*http.Response{
		"the owner's other plugin": get(sibling, byKey["d-001"].ID, 1),
		"medium 3 of 2":            get(w.tok, byKey["d-001"].ID, 3),
		"medium 0":                 get(w.tok, byKey["d-001"].ID, 0),
		"another plugin's":         get(w.outTok, byKey["d-001"].ID, 1),
	} {
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d; want 404", name, res.StatusCode)
		}
	}
	if res := get(connTestHookToken, byKey["d-001"].ID, 1); res.StatusCode == http.StatusOK {
		t.Error("the hook token read an entry's medium")
	}
	for name, id := range map[string]int64{"an unbound entry": byKey["d-002"].ID, "a vetoed entry": byKey["d-003"].ID} {
		if res := get(w.tok, id, 1); res.StatusCode != http.StatusConflict {
			t.Errorf("%s: %d; want 409", name, res.StatusCode)
		}
	}
	// the posting path: file with the listed refs, upload the fetched bytes
	refs := []string{listed.Media[0].Ref, listed.Media[1].Ref}
	b, _ := json.Marshal(map[string]any{"plugin": outboundPluginName, "venue": contentVenue, "target": map[string]string{"kind": "post"},
		"body": body, "media": refs, "content_entry": byKey["d-001"].ID})
	id, out := w.postDraft(string(b))
	if id == 0 {
		t.Fatal(out)
	}
	wantRef := `"content_entry":{"id":` + strconv.FormatInt(byKey["d-001"].ID, 10) + `,"key":"d-001"}`
	if rec := w.do("GET", "/plugin/v1/drafts/checks", "", bearerTok(w.tok)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), wantRef) {
		t.Fatalf("the check listing: %d %s; want it to name %s", rec.Code, rec.Body.String(), wantRef)
	}
	for i, ref := range refs {
		if rec := w.upload(w.tok, id, ref, "image/webp", fetched[i], sumHex(fetched[i])); rec.Code != http.StatusCreated {
			t.Fatalf("upload %s: %d %s", ref, rec.Code, rec.Body.String())
		}
	}
	if rec := w.check(w.tok, id, true, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"approved"`) {
		t.Fatalf("the check of the draft with the fetched media: %d %s; want approved", rec.Code, rec.Body.String())
	}
	if rec := w.claim(); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), wantRef) {
		t.Fatalf("the claim: %d %s; want it to name %s", rec.Code, rec.Body.String(), wantRef)
	}
	if _, err := w.ps.SuspendContentSet(w.ctx, cs.ID); err != nil {
		t.Fatal(err)
	}
	if res := get(w.tok, byKey["d-001"].ID, 1); res.StatusCode != http.StatusConflict {
		t.Errorf("a medium of a SUSPENDED set: %d; want 409", res.StatusCode)
	}
	// an expired set: created to expire in 2 seconds, approved, waited out
	raw, _ := json.Marshal(map[string]any{"officer": builtinOfficerID, "title": "Short", "veto_hours": 24,
		"expires_at": time.Now().Add(2 * time.Second).UTC().Format(time.RFC3339Nano), "entries": []contentEntryIn{entry("x-001", "Soon.")}})
	rec := w.do("POST", "/api/plugins/"+outboundPluginName+"/content-sets", string(raw), bearerTok(w.ownerToken(t)))
	var short plugins.ContentSet
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &short) != nil {
		t.Fatalf("create the short set: %d %s", rec.Code, rec.Body.String())
	}
	short, _ = w.ps.ContentSet(w.ctx, short.ID)
	w.bindMedia(t, short.Entries[0].ID, 0, webp(14))
	w.approveSet(t, short.ID)
	time.Sleep(time.Until(short.ExpiresAt) + 50*time.Millisecond)
	if res := get(w.tok, short.Entries[0].ID, 1); res.StatusCode != http.StatusConflict {
		t.Errorf("a medium of an EXPIRED set: %d; want 409", res.StatusCode)
	}
}

// TestTheVetoWindowIsPushed (round 2): binding an approved set's entry's
// media DELIVERS a push to the owner's device — tagged by the review item's
// key, naming the entry and its window — and a re-binding delivers another
// under the set's one tag (it replaces the first on the device); the same
// media bound again (no new binding) delivers nothing more. CONTROL: approving the set before any media pushes no review.
func TestTheVetoWindowIsPushed(t *testing.T) {
	w := newContentWorldWith(t, outboundFixture{pushes: true})
	reviews := func() []push.Payload {
		w.srv.WaitForPushes()
		var out []push.Payload
		for _, p := range w.pusher.to(retryEP) {
			if strings.HasPrefix(p.Tag, attentionTag("content-review-")) && p.Type != push.TypeResolved {
				out = append(out, p)
			}
		}
		return out
	}
	cs := w.createSet(t, 24, 1, entry("d-001", "Hello."))
	w.approveSet(t, cs.ID)
	if got := reviews(); len(got) != 0 {
		t.Fatalf("control: %d review pushes before any media; want 0", len(got))
	}
	first, second := webp(21), webp(22)
	w.bindMedia(t, cs.Entries[0].ID, 0, first)
	got := reviews()
	if len(got) != 1 || !strings.Contains(got[0].Body, "d-001") || !strings.Contains(got[0].Body, "veto until") {
		t.Fatalf("after the binding: %d review pushes %+v; want 1 naming d-001 and its window", len(got), got)
	}
	w.bindMedia(t, cs.Entries[0].ID, 0, first) // the same media: no new binding
	if n := len(reviews()); n != 1 {
		t.Fatalf("the same media bound again: %d review pushes; want still 1", n)
	}
	time.Sleep(2 * time.Millisecond)
	w.bindMedia(t, cs.Entries[0].ID, 0, second)
	got = reviews()
	if len(got) != 2 || got[1].Tag != got[0].Tag || got[0].Tag != contentReviewTag(cs.ID) {
		t.Fatalf("after a re-binding: %d review pushes %+v; want 2 under the set's one tag", len(got), got)
	}
}

// TestAContentSetsTokenDoesOnlyThat (round 2): a personal token of scope
// content-sets creates a set, binds an entry's media and reads the sets back
// — and nothing else (403 naming its scope on any other route). CONTROL: the
// full personal token still does all three (every other content-set test
// uses it).
func TestAContentSetsTokenDoesOnlyThat(t *testing.T) {
	w := newContentWorld(t)
	tok, _, err := apitokens.NewPG(w.f.pool).Create(asUser(1), "content-job", 0, apitokens.ScopeContentSets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = w.f.pool.Exec(authz.System(context.Background()), `DELETE FROM api_tokens WHERE name = 'content-job'`)
	})
	body, _ := json.Marshal(map[string]any{"officer": builtinOfficerID, "title": "Posts", "veto_hours": 24, "entries": []contentEntryIn{entry("d-001", "Hello.")}})
	rec := w.do("POST", "/api/plugins/"+outboundPluginName+"/content-sets", string(body), bearerTok(tok))
	var cs plugins.ContentSet
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &cs) != nil {
		t.Fatalf("a content-sets token creating a set: %d %s; want 201", rec.Code, rec.Body.String())
	}
	cs, _ = w.ps.ContentSet(w.ctx, cs.ID)
	data, ct := multipartMedia(webp(31))
	if code := w.do("POST", "/api/content-entries/"+strconv.FormatInt(cs.Entries[0].ID, 10)+"/media", data, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", ct)
	}).Code; code != http.StatusOK {
		t.Fatalf("a content-sets token binding media: %d; want 200", code)
	}
	if rec := w.do("GET", "/api/content-sets", "", bearerTok(tok)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":`+strconv.FormatInt(cs.ID, 10)) {
		t.Fatalf("a content-sets token reading the sets: %d", rec.Code)
	}
	for _, path := range []string{"/api/tasks", "/api/whoami", "/api/agents"} {
		if rec := w.do("GET", path, "", bearerTok(tok)); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "content-sets token reaches only") {
			t.Errorf("a content-sets token on GET %s: %d %s; want 403 naming its scope", path, rec.Code, rec.Body.String())
		}
	}
}

// reviewPushes is the review pushes w's owner's device received.
func reviewPushes(w *outboundWorld) []push.Payload {
	w.srv.WaitForPushes()
	var out []push.Payload
	for _, p := range w.pusher.to(retryEP) {
		if strings.HasPrefix(p.Tag, attentionTag("content-review-")) {
			out = append(out, p)
		}
	}
	return out
}

// TestARebindFloodCannotSpendTheSharedPushCap (round 3, Y1): 40 re-bindings
// of one entry push at most contentReviewBurst times (each under the set's
// one tag), so the owner's shared cap (pushOwnerBurst) is not spent: an
// unrelated notification sent after the flood is still delivered.
func TestARebindFloodCannotSpendTheSharedPushCap(t *testing.T) {
	w := newContentWorldWith(t, outboundFixture{pushes: true})
	cs := w.createSet(t, 24, 1, entry("d-001", "Hello."))
	w.approveSet(t, cs.ID)
	for i := range 40 {
		w.bindMedia(t, cs.Entries[0].ID, 0, webp(byte(100+i)))
	}
	got := reviewPushes(w)
	if len(got) == 0 || len(got) > contentReviewBurst {
		t.Fatalf("40 re-bindings pushed %d times; want 1-%d", len(got), contentReviewBurst)
	}
	for _, p := range got {
		if p.Tag != contentReviewTag(cs.ID) {
			t.Errorf("a review push under tag %q; want the set's one tag %q", p.Tag, contentReviewTag(cs.ID))
		}
	}
	w.srv.goNotify(1, push.EventAttention, RouterNotification{Type: attentionNotificationType, ID: "probe", Title: "Probe", Body: "after the flood",
		Tag: "probe-after-flood"}, nil)
	w.srv.WaitForPushes()
	delivered := false
	for _, p := range w.pusher.to(retryEP) {
		if p.Tag == "probe-after-flood" {
			delivered = true
		}
	}
	if !delivered {
		t.Fatal("after 40 re-bindings an unrelated notification was not delivered: the flood spent the shared cap")
	}
}

// TestTheApprovalPushesTheReviewOnce (round 3, Y3): media bound while the set
// is PENDING, then the owner's approval through decideContentSetAs (the
// Asks page's and the MCP tool's one path), delivers exactly one review push.
func TestTheApprovalPushesTheReviewOnce(t *testing.T) {
	w := newContentWorldWith(t, outboundFixture{pushes: true})
	cs := w.createSet(t, 24, 1, entry("d-001", "Hello."))
	w.bindMedia(t, cs.Entries[0].ID, 0, webp(41))
	if n := len(reviewPushes(w)); n != 0 {
		t.Fatalf("control: %d review pushes while the set is pending; want 0", n)
	}
	cur, _ := w.ps.ContentSet(w.ctx, cs.ID)
	if _, refused := w.srv.decideContentSetAs(w.ctx, cs.ID, plugins.ContentSetDecision{Approve: true, SetSHA256: plugins.ContentSetSHA256(cur),
		Via: plugins.DraftDecisionSource{Via: plugins.DraftViaBrowser}}); refused != nil {
		t.Fatalf("approve: %+v", refused)
	}
	if got := reviewPushes(w); len(got) != 1 || !strings.Contains(got[0].Body, "d-001") {
		t.Fatalf("after the approval: %d review pushes %+v; want exactly 1 naming d-001", len(got), got)
	}
}

// TestTappingTheReviewPushOpensTheReview (round 4, Y1): the veto window's push
// opens the review card on the Asks page — its url answers 200 for the owner
// with the set's review card on it, and its fragment is that card's id. Red
// before: the push opened attentionOpenURL(<review key>), which the tap route
// refuses (it resolves only asks and sessions): a 404.
func TestTappingTheReviewPushOpensTheReview(t *testing.T) {
	w := newContentWorldWith(t, outboundFixture{pushes: true})
	cs := w.createSet(t, 24, 1, entry("d-001", "Hello."))
	w.approveSet(t, cs.ID)
	w.bindMedia(t, cs.Entries[0].ID, 0, webp(51))
	got := reviewPushes(w)
	if len(got) != 1 {
		t.Fatalf("after the binding: %d review pushes; want 1", len(got))
	}
	card := "content-review-" + strconv.FormatInt(cs.ID, 10)
	path := got[0].Data["url"]
	var rec *httptest.ResponseRecorder
	for hop := 0; ; hop++ {
		rec = w.do("GET", path, "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) })
		if rec.Code != http.StatusSeeOther && rec.Code != http.StatusFound || hop == 3 {
			break
		}
		path = rec.Header().Get("Location")
	}
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="`+card+`"`) {
		t.Fatalf("tapping the review push (%q, last %q): %d; want 200 with the set's review card", got[0].Data["url"], path, rec.Code)
	}
	if u, err := url.Parse(path); err != nil || u.Fragment != card {
		t.Fatalf("the review push opens %q; want the fragment %q (the card)", path, card)
	}
}

// TestHeldBackBindingsArePushedWhenTheWindowRolls (round 4, Y2): six
// media-later entries of an approved set, all bound in one window, push
// contentReviewBurst times at once and arm ONE trailing push; when the window
// rolls it names all six — so the owner's lock screen never says fewer posts
// than are waiting. Red before: nothing was armed, and the last push named
// d-001..d-003 only.
func TestHeldBackBindingsArePushedWhenTheWindowRolls(t *testing.T) {
	w := newContentWorldWith(t, outboundFixture{pushes: true})
	var trailing []func()
	var delays []time.Duration
	w.srv.contentReviewAfter = func(d time.Duration, f func()) { delays, trailing = append(delays, d), append(trailing, f) }
	keys := []string{"d-001", "d-002", "d-003", "d-004", "d-005", "d-006"}
	var ins []contentEntryIn
	for _, k := range keys {
		ins = append(ins, entry(k, "Post "+k+"."))
	}
	cs := w.createSet(t, 24, 6, ins...)
	w.approveSet(t, cs.ID)
	for i, e := range cs.Entries {
		w.bindMedia(t, e.ID, 0, webp(byte(60+i)))
	}
	got := reviewPushes(w)
	if len(got) != contentReviewBurst {
		t.Fatalf("six bindings in one window: %d review pushes; want %d at once", len(got), contentReviewBurst)
	}
	if strings.Contains(got[len(got)-1].Body, "d-004") {
		t.Fatalf("control: the burst's last push already names d-004 (%q): the hold-back did not hold", got[len(got)-1].Body)
	}
	if len(trailing) != 1 || delays[0] <= 0 || delays[0] > pushOwnerWindow {
		t.Fatalf("three held-back bindings armed %d trailing pushes (delays %v); want exactly 1 within %s", len(trailing), delays, pushOwnerWindow)
	}
	start := time.Now()
	w.srv.now = func() time.Time { return start.Add(pushOwnerWindow + time.Second) }
	trailing[0]()
	got = reviewPushes(w)
	if len(got) != contentReviewBurst+1 {
		t.Fatalf("after the window rolled: %d review pushes; want %d", len(got), contentReviewBurst+1)
	}
	last := got[len(got)-1]
	if !strings.Contains(last.Body, "6 scheduled posts") || last.Tag != contentReviewTag(cs.ID) {
		t.Fatalf("the trailing push %q (tag %q); want it to count 6 posts under the set's one tag", last.Body, last.Tag)
	}
	for _, k := range keys {
		if !strings.Contains(last.Body, k) {
			t.Errorf("the trailing push does not name %s: %q", k, last.Body)
		}
	}
}
