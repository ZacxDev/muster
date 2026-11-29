package api

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/plugins"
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
	if !strings.Contains(page, `data-content-state="`+plugins.ContentStateFailed+`"`) || !strings.Contains(page, "approved, then failed: not sent") {
		t.Error("the officer's Content section does not say the entry's draft failed")
	}
}
