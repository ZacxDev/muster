package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
)

// AN OUTBOUND DRAFT'S PROJECT (migration 0195, plugins NewOutbound.Project):
// officer_post_draft's optional `project` is stored on the draft and handed to
// the plugin with it — its check listing and its claim — and shown in
// plugin_drafts_list; a draft filed without one carries no `project` key on
// any of them; a retry successor carries its root's.

// draftProject is the fixture project: distinct from every other fixture
// field (plugin, venue, ref, body), so no other field can produce it.
const draftProject = "example-launch-7"

// postWithProject is an officer_post_draft post naming project p (raw JSON).
func postWithProject(body, p string) string {
	b, _ := json.Marshal(body)
	out := `{"plugin":"` + outboundPluginName + `","venue":"example.forum","target":{"kind":"post"},"body":` + string(b)
	if p != "" {
		out += `,"project":` + p
	}
	return out + `}`
}

// checksRaw is draft id's raw entry in the plugin's check listing.
func (w *outboundWorld) checksRaw(id int64) json.RawMessage {
	w.t.Helper()
	rec := w.do("GET", "/plugin/v1/drafts/checks", "", bearerTok(w.tok))
	var got struct {
		Drafts []json.RawMessage `json:"drafts"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		w.t.Fatalf("the check listing: %d %s", rec.Code, rec.Body.String())
	}
	for _, e := range got.Drafts {
		var d struct {
			DraftID int64 `json:"draft_id"`
		}
		if json.Unmarshal(e, &d) == nil && d.DraftID == id {
			return e
		}
	}
	w.t.Fatalf("draft %d is not in the check listing: %s", id, rec.Body.String())
	return nil
}

// claimRaw approves draft id (checked sendable, no media) and claims it: the
// claim's raw body.
func (w *outboundWorld) claimRaw(id int64, body string) []byte {
	w.t.Helper()
	if rec := w.check(w.tok, id, true, ""); rec.Code != http.StatusOK {
		w.t.Fatalf("check sendable: %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.approve(id, bindingForm(body)); rec.Code != http.StatusSeeOther {
		w.t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	rec := w.claim()
	var c struct {
		DraftID int64 `json:"draft_id"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &c) != nil || c.DraftID != id {
		w.t.Fatalf("claim: %d %s; want draft %d", rec.Code, rec.Body.String(), id)
	}
	return rec.Body.Bytes()
}

// TestAnOutboundDraftsProjectReachesItsPlugin: a project given to
// officer_post_draft is stored on the draft and is `project` in the plugin's
// check listing and in its claim; a draft filed without one (or with "") has
// NO `project` key in either — byte-level, so a null or an empty string
// would fail too.
func TestAnOutboundDraftsProjectReachesItsPlugin(t *testing.T) {
	w := newOutboundWorld(t, true)
	const body = "A launch post that names its project."
	id, out := w.postDraft(postWithProject(body, `"`+draftProject+`"`))
	if id == 0 {
		t.Fatalf("officer_post_draft with a project: %s", out)
	}
	if d := w.draft(id); d.Project == nil || *d.Project != draftProject {
		t.Fatalf("the stored project: %v; want %q", d.Project, draftProject)
	}
	var stored string
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT project FROM plugin_reply_drafts WHERE id = $1`, id).Scan(&stored); err != nil ||
		stored != draftProject {
		t.Fatalf("the project column: %q (%v); want %q", stored, err, draftProject)
	}
	var entry struct {
		Project string `json:"project"`
	}
	if raw := w.checksRaw(id); json.Unmarshal(raw, &entry) != nil || entry.Project != draftProject {
		t.Fatalf("the check listing's entry: %s; want project %q", raw, draftProject)
	}
	var claim struct {
		Project string `json:"project"`
		Venue   string `json:"venue"`
	}
	if raw := w.claimRaw(id, body); json.Unmarshal(raw, &claim) != nil || claim.Project != draftProject || claim.Venue != "example.forum" {
		t.Fatalf("the claim: %s; want project %q", raw, draftProject)
	}

	for _, absent := range []struct{ why, arg string }{{"no project", ""}, {"an empty project", `""`}} {
		const plain = "A post that names no project."
		id, out := w.postDraft(postWithProject(plain, absent.arg))
		if id == 0 {
			t.Fatalf("%s: officer_post_draft: %s", absent.why, out)
		}
		if d := w.draft(id); d.Project != nil {
			t.Errorf("%s: stored project %q; want none", absent.why, *d.Project)
		}
		if raw := w.checksRaw(id); bytes.Contains(raw, []byte(`"project"`)) {
			t.Errorf("%s: the check listing carries a project key: %s", absent.why, raw)
		}
		raw := w.claimRaw(id, plain)
		if bytes.Contains(raw, []byte(`"project"`)) {
			t.Errorf("%s: the claim carries a project key: %s", absent.why, raw)
		}
		// Positive control on the same bytes: the claim is the outbound one.
		if !bytes.Contains(raw, []byte(`"venue":"example.forum"`)) {
			t.Errorf("%s: the claim is not the outbound draft's: %s", absent.why, raw)
		}
		if code, res := w.postResult(id, `{"ok":true,"external_ref":"post-`+strconv.FormatInt(id, 10)+`"}`); code != http.StatusOK || res["status"] != "sent" {
			t.Fatalf("%s: result: %d %v", absent.why, code, res)
		}
	}
}

// TestAnInvalidProjectIsRefused: a project that is not 1-64 lower-case
// letters, digits and '-' starting with a letter or digit is refused with an
// error naming project, and nothing is filed; the 64-character boundary
// files (positive control), one past it does not. The database refuses the
// shape too (0195's plugin_reply_drafts_project_shape).
func TestAnInvalidProjectIsRefused(t *testing.T) {
	w := newOutboundWorld(t, true)
	count := func() int {
		var n int
		if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT count(*) FROM plugin_reply_drafts WHERE message_id IS NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	for _, bad := range []string{`"Example"`, `"-lead"`, `"a_b"`, `"a b"`, `"a.b"`, `" x"`, `"x\n"`, `"ünï"`,
		`"` + strings.Repeat("a", 65) + `"`, `42`, `["x"]`} {
		if id, out := w.postDraft(postWithProject("A post.", bad)); id != 0 || !strings.Contains(out, "project") {
			t.Errorf("project %s: filed %d (%s); want a refusal naming project", bad, id, out)
		}
	}
	if n := count(); n != before {
		t.Fatalf("%d outbound drafts filed by refused projects", n-before)
	}
	edge := "a" + strings.Repeat("0-", 31) + "z"
	if len(edge) != 64 {
		t.Fatalf("the boundary fixture is %d characters", len(edge))
	}
	id, out := w.postDraft(postWithProject("A post.", `"`+edge+`"`))
	if id == 0 {
		t.Fatalf("a 64-character project: %s", out)
	}
	if d := w.draft(id); d.Project == nil || *d.Project != edge {
		t.Fatalf("the stored boundary project: %v", d.Project)
	}
	// The CHECK is reached through an INSERT (a copy of the stored row naming
	// an invalid project): an UPDATE never reaches it, the project being
	// write-once (TestAProjectCannotBeChangedOnceFiled).
	if err := w.copyDraftRow(id, `'project', 'Not-Valid'`); err == nil || !strings.Contains(err.Error(), "plugin_reply_drafts_project_shape") {
		t.Fatalf("the database took an invalid project: %v", err)
	}
}

// copyDraftRow inserts a copy of draft id's row with the jsonb pairs set
// (`'key', value, …`) over it and the id negated (so the copy needs no
// sequence value): the database's own checks on an insert, reached whatever
// the application does. The insert's error, nil if it was taken (the caller
// then sees the row).
func (w *outboundWorld) copyDraftRow(id int64, set string) error {
	w.t.Helper()
	_, err := w.f.pool.Exec(authz.System(w.ctx), `INSERT INTO plugin_reply_drafts OVERRIDING SYSTEM VALUE
		SELECT (jsonb_populate_record(NULL::plugin_reply_drafts, to_jsonb(d) || jsonb_build_object('id', -d.id, `+set+`))).*
		FROM plugin_reply_drafts d WHERE d.id = $1`, id)
	if err == nil {
		dbtest.OwnerExec(w.t, dbtest.DSN(w.t), `DELETE FROM plugin_reply_drafts WHERE id = `+strconv.FormatInt(-id, 10))
	}
	return err
}

// TestAProjectCannotBeChangedOnceFiled: the project is WRITE-ONCE (0195's
// header): an UPDATE that changes it — to another project, to none, or from
// none to one — is refused by the database, whoever runs it, and still is
// after a row-level security cycle (db.RLSOff then db.RLSOn re-applies 0132,
// whose own body of the immutability trigger names no project: RLSOn must
// re-apply 0195 after it). CONTROL: an UPDATE naming the same project is
// taken, so the refusals are the change, not the statement.
func TestAProjectCannotBeChangedOnceFiled(t *testing.T) {
	w := newOutboundWorld(t, true)
	with, out := w.postDraft(postWithProject("A post for a project.", `"`+draftProject+`"`))
	if with == 0 {
		t.Fatalf("officer_post_draft with a project: %s", out)
	}
	without, out := w.postDraft(postWithProject("A post for none.", ""))
	if without == 0 {
		t.Fatalf("officer_post_draft without one: %s", out)
	}
	sys := authz.System(w.ctx)
	refused := func(when string) {
		t.Helper()
		for _, c := range []struct {
			why string
			id  int64
			set string
		}{{"another project", with, `'other-project'`}, {"no project", with, `NULL`}, {"a project where there was none", without, `'other-project'`}} {
			_, err := w.f.pool.Exec(sys, `UPDATE plugin_reply_drafts SET project = `+c.set+` WHERE id = $1`, c.id)
			if err == nil || !strings.Contains(err.Error(), "project are immutable") {
				t.Errorf("%s: an UPDATE to %s: %v; want the immutability refusal", when, c.why, err)
			}
		}
		if d := w.draft(with); d.Project == nil || *d.Project != draftProject {
			t.Fatalf("%s: the stored project after the refused updates: %v; want %q", when, d.Project, draftProject)
		}
		if d := w.draft(without); d.Project != nil {
			t.Fatalf("%s: the draft filed without a project now has %q", when, *d.Project)
		}
		if _, err := w.f.pool.Exec(sys, `UPDATE plugin_reply_drafts SET project = $2 WHERE id = $1`, with, draftProject); err != nil {
			t.Fatalf("%s: control: an UPDATE naming the same project: %v", when, err)
		}
	}
	refused("as migrated")
	if err := db.RLSOff(context.Background(), w.f.pool); err != nil {
		t.Fatal(err)
	}
	if err := db.RLSOn(context.Background(), w.f.pool); err != nil {
		t.Fatal(err)
	}
	refused("after an RLS cycle")
}

// TestPluginDraftsListShowsAnOutboundDraftsProject: plugin_drafts_list shows
// an outbound draft's project as `project`, and a draft filed without one has
// no such key.
func TestPluginDraftsListShowsAnOutboundDraftsProject(t *testing.T) {
	f := newDraftToolFixture(t)
	dsn := dbtest.DSN(t)
	dbtest.OwnerExec(t, dsn, `UPDATE plugins SET deliver_to = 'officer:example:main', capabilities = '{messages,draft_checks}' WHERE id = `+
		strconv.FormatInt(f.plugin.ID, 10))
	t.Cleanup(func() {
		dbtest.OwnerExec(t, dsn, `UPDATE plugins SET deliver_to = NULL WHERE id = `+strconv.FormatInt(f.plugin.ID, 10))
	})
	file := func(body, project string) int64 {
		t.Helper()
		d, err := f.plugins.FileOutbound(f.asOwner, f.chief.ID, f.owner, f.chief.Name, plugins.NewOutbound{Officer: "example:main",
			Plugin: f.plugin.Name, Venue: "example.forum", Target: plugins.OutboundTarget{Kind: plugins.TargetPost}, Body: body, Project: project})
		if err != nil {
			t.Fatalf("file an outbound draft: %v", err)
		}
		if _, _, err := f.plugins.CheckDraft(f.asOwner, f.plugin.ID, d.ID, plugins.DraftCheck{Sendable: true}); err != nil {
			t.Fatalf("check: %v", err)
		}
		return d.ID
	}
	with := file("A post for a project.", draftProject)
	without := file("A post for none.", "")
	listed := f.listed(t, f.tok, otherRouteSID)
	got := listedByID(listed, with)
	if got == nil || got["project"] != draftProject || got["kind"] != "outbound" {
		t.Fatalf("the listed draft with a project: %v", got)
	}
	none := listedByID(listed, without)
	if none == nil {
		t.Fatalf("draft %d is not listed: %v", without, listed)
	}
	if p, has := none["project"]; has {
		t.Errorf("a draft without a project is listed with project %v", p)
	}
}

// TestARetrySuccessorCarriesItsRootsProject: a transient, nothing-sent
// failure's successor carries its root's project, and its claim hands it out.
func TestARetrySuccessorCarriesItsRootsProject(t *testing.T) {
	w := newOutboundWorld(t, true)
	const body = "A post that is retried."
	root, out := w.postDraft(postWithProject(body, `"`+draftProject+`"`))
	if root == 0 {
		t.Fatalf("officer_post_draft: %s", out)
	}
	w.claimRaw(root, body)
	if code, res := w.postResult(root, transientFail); code != http.StatusOK || res["status"] != "failed" {
		t.Fatalf("result: %d %v", code, res)
	}
	succ := w.successors(root)
	if len(succ) != 1 {
		t.Fatalf("%d successors, want 1", len(succ))
	}
	if p := succ[0].Project; p == nil || *p != draftProject {
		t.Fatalf("the successor's project: %v; want its root's %q", p, draftProject)
	}
	w.due(succ[0].ID)
	rec := w.claim()
	var c struct {
		DraftID int64  `json:"draft_id"`
		Project string `json:"project"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &c) != nil || c.DraftID != succ[0].ID || c.Project != draftProject {
		t.Fatalf("the successor's claim: %d %s; want draft %d with project %q", rec.Code, rec.Body.String(), succ[0].ID, draftProject)
	}
}

// TestTheDatabaseRefusesARetryUnderAnotherProject: 0175's successor check,
// restated by 0195, compares the project with the root's — so no insert can
// file a retry of approved bytes under another project's account, whatever
// the application does. CONTROL: the same copy naming the root's project
// passes the check and is stopped only by the one-successor-per-attempt index,
// so the refusal is the project.
func TestTheDatabaseRefusesARetryUnderAnotherProject(t *testing.T) {
	w := newOutboundWorld(t, true)
	const body = "A post whose retry is moved."
	root, out := w.postDraft(postWithProject(body, `"`+draftProject+`"`))
	if root == 0 {
		t.Fatalf("officer_post_draft: %s", out)
	}
	w.claimRaw(root, body)
	if code, res := w.postResult(root, transientFail); code != http.StatusOK || res["status"] != "failed" {
		t.Fatalf("result: %d %v", code, res)
	}
	succ := w.successors(root)
	if len(succ) != 1 {
		t.Fatalf("%d successors, want 1", len(succ))
	}
	for _, other := range []string{`'other-project'`, `NULL`} {
		err := w.copyDraftRow(succ[0].ID, `'project', `+other)
		if err == nil || !strings.Contains(err.Error(), "a retry is its root's approved bytes") {
			t.Errorf("a successor of %d naming project %s: %v; want the retry check's refusal", root, other, err)
		}
	}
	err := w.copyDraftRow(succ[0].ID, `'project', '`+draftProject+`'`)
	if err == nil || strings.Contains(err.Error(), "a retry is its root's approved bytes") || !strings.Contains(err.Error(), "plugin_reply_drafts_retry_") {
		t.Fatalf("control: the same copy under the root's project: %v; want only the one-per-attempt index's refusal", err)
	}
}

// fileForItemWithProject is fileForItem, the draft naming project p.
func (w *outboundWorld) fileForItemWithProject(subject, body, p string) (int64, int64) {
	w.t.Helper()
	item, _, err := w.store.Enqueue(w.ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "plugin.reply", SubjectKey: subject}, time.Now())
	if err != nil {
		w.t.Fatal(err)
	}
	if out := w.srv.dispatchAgentTool(w.ctx, w.agent, officers.ToolClaim, `{"item_id":"`+strconv.FormatInt(item, 10)+`"}`); isToolErr(out) {
		w.t.Fatalf("claim: %s", out)
	}
	args := strings.TrimSuffix(postWithProject(body, `"`+p+`"`), "}") + `,"item_id":"` + strconv.FormatInt(item, 10) + `"}`
	id, out := w.postDraft(args)
	if id == 0 {
		w.t.Fatalf("file: %s", out)
	}
	if rec := w.check(w.tok, id, true, ""); rec.Code != http.StatusOK {
		w.t.Fatalf("check: %d %s", rec.Code, rec.Body.String())
	}
	return item, id
}

// TestTheOfficerIsToldTheProjectOfItsDraft: what the officer reads back about
// a draft names its project — officer_my_state's pending draft, the
// draft.refused item an owner's rejection queues, and the summary of the item
// a sent draft completes — and a draft filed without one has no project key
// (CONTROL: the same reads of it are there, so the absence is the key's).
func TestTheOfficerIsToldTheProjectOfItsDraft(t *testing.T) {
	w := newOutboundWorld(t, true)
	pending, out := w.postDraft(postWithProject("A pending post for a project.", `"`+draftProject+`"`))
	if pending == 0 {
		t.Fatalf("officer_post_draft: %s", out)
	}
	plain, out := w.postDraft(postWithProject("A pending post for none.", ""))
	if plain == 0 {
		t.Fatalf("officer_post_draft: %s", out)
	}
	var st struct {
		Drafts []map[string]any `json:"drafts"`
	}
	if out := w.call(officers.ToolMyState, `{"section":"drafts"}`); isToolErr(out) || json.Unmarshal([]byte(out), &st) != nil {
		t.Fatalf("officer_my_state: %s", out)
	}
	byID := map[int64]map[string]any{}
	for _, d := range st.Drafts {
		if id, ok := d["draft_id"].(float64); ok {
			byID[int64(id)] = d
		}
	}
	if d := byID[pending]; d == nil || d["project"] != draftProject {
		t.Errorf("officer_my_state's draft %d: %v; want project %q", pending, d, draftProject)
	}
	if d := byID[plain]; d == nil {
		t.Errorf("control: officer_my_state does not list draft %d: %v", plain, st.Drafts)
	} else if p, has := d["project"]; has {
		t.Errorf("officer_my_state's draft without a project has project %v", p)
	}

	_, rejected := w.fileForItemWithProject("x:project-rejected", "A post for a project, rejected.", draftProject)
	if rec := w.rejectForm(rejected, "not this week"); rec.Code != http.StatusSeeOther {
		t.Fatalf("reject: %d %s", rec.Code, rec.Body.String())
	}
	if _, p, ok := w.refusedItemOf(rejected); !ok || p["project"] != draftProject {
		t.Errorf("the draft.refused item of draft %d: %v (found %v); want project %q", rejected, p, ok, draftProject)
	}
	_, plainRejected := w.fileForItem("x:plain-rejected", "A post for none, rejected.")
	if rec := w.rejectForm(plainRejected, "not this week"); rec.Code != http.StatusSeeOther {
		t.Fatalf("reject: %d %s", rec.Code, rec.Body.String())
	}
	if _, p, ok := w.refusedItemOf(plainRejected); !ok {
		t.Errorf("control: no draft.refused item for draft %d", plainRejected)
	} else if v, has := p["project"]; has {
		t.Errorf("the draft.refused item of a draft without a project has project %v", v)
	}

	const sentBody = "A post for a project, sent."
	item, sent := w.fileForItemWithProject("x:project-sent", sentBody, draftProject)
	if rec := w.approve(sent, bindingForm(sentBody)); rec.Code != http.StatusSeeOther {
		t.Fatalf("approve: %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.claim(); rec.Code != http.StatusOK {
		t.Fatalf("claim: %d %s", rec.Code, rec.Body.String())
	}
	if code, res := w.postResult(sent, `{"ok":true,"external_ref":"post-proj-1"}`); code != http.StatusOK || res["status"] != "sent" {
		t.Fatalf("result: %d %v", code, res)
	}
	if _, _, summary, _ := w.itemRow(item); summary != "posted post-proj-1 (draft "+strconv.FormatInt(sent, 10)+", project "+draftProject+")" {
		t.Errorf("the sent draft's item summary: %q; want it to name project %q", summary, draftProject)
	}
}
