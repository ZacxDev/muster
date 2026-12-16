package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
)

// Auto-approval policies (content_policies.go, internal/plugins
// content_policies.go) end to end: the owner proposes a policy with their
// token, enables it in their browser under the step-up rule, and an agent
// working a task the AUTHORING officer handed off files a set through the
// agent door — approved when every term holds, pending otherwise.

// authorOfficerID is the fixture's authoring officer: of the world's
// officer type, defined for user 1, never the plugin's posting officer.
const authorOfficerID = "marketing:author"

// policyWorld is a content world with the authoring officer defined.
type policyWorld struct {
	*outboundWorld
}

func newPolicyWorld(t *testing.T) *policyWorld {
	t.Helper()
	w := newContentWorldWith(t, outboundFixture{pushes: true, moreOfficers: func(*testing.T, *connFixture) string {
		return `,{"id":"` + authorOfficerID + `","backend":"builtin"}`
	}})
	if err := w.store.PutDef(w.ctx, 1, builtin.Def{Officer: authorOfficerID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		dsn := dbtest.DSN(t)
		dbtest.OwnerExec(t, dsn, `DELETE FROM plugin_content_sets`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM plugin_content_policies`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM officer_task_handoffs`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM notes WHERE title LIKE 'policy fixture %'`)
	})
	return &policyWorld{w}
}

// handedOffAgent is a pod agent bound to a task officer filed and handed
// off (when handoff), its own token returned.
func (w *policyWorld) handedOffAgent(t *testing.T, name, officer string, handoff bool) (int64, string) {
	t.Helper()
	sys := authz.System(context.Background())
	var task int64
	if err := w.f.pool.QueryRow(sys, `INSERT INTO notes (owner_id, title, body, created_by) VALUES (1, $1, 'body', $2) RETURNING id`,
		"policy fixture "+name, *notes.CreatedByOfficer(officer)).Scan(&task); err != nil {
		t.Fatal(err)
	}
	if handoff {
		if _, err := w.f.pool.Exec(sys, `INSERT INTO officer_task_handoffs (owner_id, officer, task_id, instance, why) VALUES (1, $1, $2, $3, 'needs a shell')`,
			officer, task, "officer-"+strings.ReplaceAll(officer, ":", "-")+"-1"); err != nil {
			t.Fatal(err)
		}
	}
	tok := "fixture-policy-agent-" + name
	id := w.f.seedAgent(t, "policy-"+name, tok)
	if _, err := w.f.pool.Exec(sys, `UPDATE agents SET note_id = $2, owner_id = 1 WHERE id = $1`, id, task); err != nil {
		t.Fatal(err)
	}
	return id, tok
}

// putPolicy proposes user 1's policy through the owner's API.
func (w *policyWorld) putPolicy(t *testing.T, terms map[string]any) plugins.ContentPolicy {
	t.Helper()
	body := map[string]any{"posting_officer": builtinOfficerID, "author_officer": authorOfficerID, "max_entries_per_set": 3,
		"max_sets_per_day": 2, "max_sets_per_week": 5, "venues": []string{contentVenue}, "min_veto_hours": 2,
		"expires_at": time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)}
	for k, v := range terms {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	rec := w.do("POST", "/api/plugins/"+outboundPluginName+"/content-policies", string(b), bearerTok(w.ownerToken(t)))
	if rec.Code != http.StatusOK {
		t.Fatalf("put the policy: %d %s", rec.Code, rec.Body.String())
	}
	var p plugins.ContentPolicy
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// enable is user 1's browser Enable of policy p, fresh or stale, naming sha.
func (w *policyWorld) enable(p plugins.ContentPolicy, sha string, fresh bool) int {
	return w.do("POST", "/plugins/content-policies/"+strconv.FormatInt(p.ID, 10)+"/enable", url.Values{"policy_sha256": {sha}}.Encode(),
		func(r *http.Request) {
			w.operatorForm(r)
			if !fresh {
				r.Header.Set("Cookie", staleCookieFor(w.srv))
			}
		}).Code
}

func (w *policyWorld) policy(t *testing.T, id int64) plugins.ContentPolicy {
	t.Helper()
	p, err := w.ps.ContentPolicy(w.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// enabledPolicy is a policy put and enabled, with terms.
func (w *policyWorld) enabledPolicy(t *testing.T, terms map[string]any) plugins.ContentPolicy {
	t.Helper()
	p := w.putPolicy(t, terms)
	if code := w.enable(p, p.PolicySHA256, true); code != http.StatusSeeOther {
		t.Fatalf("enable the policy: %d", code)
	}
	if got := w.policy(t, p.ID); got.Status != plugins.ContentPolicyEnabled {
		t.Fatalf("the policy after Enable: %s", got.Status)
	}
	return w.policy(t, p.ID)
}

// pinned is an entry naming its one medium's hash.
func pinned(key string, img []byte) contentEntryIn {
	e := entry(key, "Post "+key+".")
	e.Media = []string{sumHex(img)}
	return e
}

// agentFile is POST /agent/content-sets/{plugin} with the agent's token.
func (w *policyWorld) agentFile(tok string, veto int, entries ...contentEntryIn) (int, plugins.ContentSet, string) {
	b, _ := json.Marshal(map[string]any{"officer": builtinOfficerID, "title": "An experiment", "veto_hours": veto,
		"expires_at": time.Now().Add(10 * 24 * time.Hour).UTC().Format(time.RFC3339), "entries": entries})
	rec := w.do("POST", "/agent/content-sets/"+outboundPluginName, string(b), bearerTok(tok))
	var out struct {
		Set            plugins.ContentSet `json:"set"`
		PendingBecause string             `json:"pending_because"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusCreated {
		return rec.Code, out.Set, rec.Body.String()
	}
	return rec.Code, out.Set, out.PendingBecause
}

func (w *policyWorld) setCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT count(*) FROM plugin_content_sets`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// agentBind is POST /agent/content-entries/{id}/media with the agent's token.
func (w *policyWorld) agentBind(tok string, entryID int64, files ...[]byte) int {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for i, f := range files {
		part, _ := mw.CreateFormFile("media", "m"+strconv.Itoa(i))
		_, _ = part.Write(f)
	}
	_ = mw.Close()
	return w.do("POST", "/agent/content-entries/"+strconv.FormatInt(entryID, 10)+"/media", buf.String(), func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", mw.FormDataContentType())
	}).Code
}

// TestWithNoPolicyNothingChanges: with no policy, the owner's own token
// still files a PENDING set (unchanged), and the agent door stores nothing —
// even for an agent whose task the authoring officer handed off.
func TestWithNoPolicyNothingChanges(t *testing.T) {
	w := newPolicyWorld(t)
	img := webp(31)
	cs := w.createSet(t, 24, 1, pinned("d-001", img))
	if cs.Status != plugins.ContentSetPending || cs.PolicyID != nil || cs.AuthorOfficer != nil {
		t.Fatalf("the owner's set: %s policy %v author %v; want pending, none, none", cs.Status, cs.PolicyID, cs.AuthorOfficer)
	}
	_, tok := w.handedOffAgent(t, "nopolicy", authorOfficerID, true)
	code, _, body := w.agentFile(tok, 2, pinned("d-001", img))
	if code != http.StatusForbidden || !strings.Contains(body, "no auto-approval policy") {
		t.Fatalf("the agent door with no policy: %d %s; want 403 naming the missing policy", code, body)
	}
	if n := w.setCount(t); n != 1 {
		t.Fatalf("%d sets; want only the owner's 1", n)
	}
}

// TestAnEnabledPolicyApprovesAQualifyingSet: the whole path. A PROPOSED
// policy approves nothing (the set is pending, saying why); enabled under the
// step-up rule, the next qualifying set is APPROVED with no tap, recorded as
// the policy's with an audit row and an FYI push; the agent binds the pinned
// media; the officer's draft waits out the veto window, and only then is it
// approved with no click.
func TestAnEnabledPolicyApprovesAQualifyingSet(t *testing.T) {
	w := newPolicyWorld(t)
	img := webp(32)
	agentID, tok := w.handedOffAgent(t, "ok", authorOfficerID, true)

	p := w.putPolicy(t, nil)
	if p.Status != plugins.ContentPolicyProposed {
		t.Fatalf("a put policy is %s; want proposed", p.Status)
	}
	code, early, why := w.agentFile(tok, 2, pinned("d-001", img))
	if code != http.StatusCreated || early.Status != plugins.ContentSetPending || !strings.Contains(why, "is proposed, not enabled") {
		t.Fatalf("a set under a PROPOSED policy: %d %s (%s); want 201 pending, naming the proposed policy", code, early.Status, why)
	}

	p = w.enabledPolicy(t, nil)
	w.pusher.reset()
	code, cs, why := w.agentFile(tok, 2, pinned("d-001", img))
	if code != http.StatusCreated || cs.Status != plugins.ContentSetApproved || why != "" {
		t.Fatalf("a qualifying set: %d %s (%s); want 201 approved", code, cs.Status, why)
	}
	got, err := w.ps.ContentSet(w.ctx, cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PolicyID == nil || *got.PolicyID != p.ID || got.DecidedVia == nil || *got.DecidedVia != plugins.ContentPolicyVia(p.ID) ||
		got.AuthorOfficer == nil || *got.AuthorOfficer != authorOfficerID || got.AuthorAgentID == nil || *got.AuthorAgentID != agentID {
		t.Fatalf("the approved set's record: policy %v via %v author %v agent %v", got.PolicyID, got.DecidedVia, got.AuthorOfficer, got.AuthorAgentID)
	}
	if n := w.auditCount(t, "plugin.content_set.auto_approved", plugins.ContentObject(cs.ID), `"policy_id": `+strconv.FormatInt(p.ID, 10)); n != 1 {
		t.Errorf("%d plugin.content_set.auto_approved audit rows naming the policy; want 1", n)
	}
	w.srv.WaitForPushes()
	var fyi []push.Payload
	for _, pl := range w.pusher.to(retryEP) {
		if pl.Tag == attentionTag("content-auto-"+strconv.FormatInt(cs.ID, 10)) {
			fyi = append(fyi, pl)
		}
	}
	if len(fyi) != 1 || !strings.Contains(fyi[0].Body, "suspend the set") {
		t.Fatalf("the owner's FYI pushes: %+v; want one naming the stop switches", fyi)
	}

	// The agent binds the entry's pinned media; its veto window opens.
	e := got.Entries[0]
	if c := w.agentBind(tok, e.ID, img); c != http.StatusOK {
		t.Fatalf("the agent binding its set's pinned media: %d", c)
	}
	id, out := w.fileEntry(e, e.Body, 1)
	if id == 0 {
		t.Fatalf("file the entry: %s", out)
	}
	if st := w.uploadAndCheck(t, id, img); st != "pending" {
		t.Fatalf("a draft filed inside the veto window: %s; want pending", st)
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_content_entries SET media_bound_at = media_bound_at - interval '3 hours' WHERE id = `+
		strconv.FormatInt(e.ID, 10))
	id2, out := w.fileEntry(e, e.Body, 1)
	if id2 == 0 {
		t.Fatalf("file the entry after its window: %s", out)
	}
	if st := w.uploadAndCheck(t, id2, img); st != "approved" {
		t.Fatalf("a draft filed after the veto window: %s; want approved", st)
	}
}

// TestOnlyTheHandOffChainQualifies: with an enabled policy, every other
// principal is refused or left pending — an agent whose task no officer
// handed off (403, nothing stored), one whose task ANOTHER officer handed off
// (403: no policy names that officer), the posting officer's own instance
// (403: no task), and the owner's own token (pending: no chain) — and the
// store refuses a forged chain on its own. CONTROL: the chain's agent is
// approved.
func TestOnlyTheHandOffChainQualifies(t *testing.T) {
	w := newPolicyWorld(t)
	img := webp(33)
	w.enabledPolicy(t, nil)
	_, plain := w.handedOffAgent(t, "plain", authorOfficerID, false)
	_, other := w.handedOffAgent(t, "other", builtinOfficerID, true)
	before := w.setCount(t)
	for name, tok := range map[string]string{"no hand-off": plain, "another officer's hand-off": other,
		"the posting officer's instance": "fixture-outbound-hooks-token"} {
		if code, _, body := w.agentFile(tok, 2, pinned("d-001", img)); code != http.StatusForbidden {
			t.Errorf("%s: %d %s; want 403", name, code, body)
		}
	}
	// 🔴 THE AUTHORING OFFICER'S OWN INSTANCE, even bound to the very task the
	// officer handed off: a hand-off is to ANOTHER agent the owner approved.
	inst := startPoolInstance(t, w.f, w.srv, authorOfficerID, "", 1, "fixture-policy-author-instance")
	var handed int64
	_, otherTok := w.handedOffAgent(t, "for-instance", authorOfficerID, true)
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT note_id FROM agents WHERE hooks_token = $1`, otherTok).Scan(&handed); err != nil {
		t.Fatal(err)
	}
	if _, err := w.f.pool.Exec(authz.System(w.ctx), `UPDATE agents SET note_id = $2 WHERE id = $1`, inst.ID, handed); err != nil {
		t.Fatal(err)
	}
	if code, _, body := w.agentFile("fixture-policy-author-instance", 2, pinned("d-001", img)); code != http.StatusForbidden ||
		!strings.Contains(body, "this agent cannot file a content set") {
		t.Errorf("the authoring officer's own instance on its handed-off task: %d %s; want 403", code, body)
	}
	if n := w.setCount(t); n != before {
		t.Fatalf("%d sets after the refused filings; want %d", n, before)
	}
	if cs := w.createSet(t, 2, 1, pinned("d-001", img)); cs.Status != plugins.ContentSetPending {
		t.Fatalf("the owner's own token under an enabled policy: %s; want pending", cs.Status)
	}
	// 🔴 THE STORE'S OWN WALL: a chain naming the policy's officer but an
	// agent and task it never handed off is refused in the transaction.
	plainID, _ := w.handedOffAgent(t, "forged", authorOfficerID, false)
	var task int64
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT note_id FROM agents WHERE id = $1`, plainID).Scan(&task); err != nil {
		t.Fatal(err)
	}
	_, err := w.ps.CreateContentSet(w.ctx, plugins.NewContentSet{Plugin: outboundPluginName, Officer: builtinOfficerID, Title: "Forged",
		VetoHours: new(2), Entries: []plugins.NewContentEntry{{Key: "d-001", Venue: contentVenue, TargetKind: plugins.TargetPost, Body: "Forged.",
			PostOn: dayFromToday(1), TZ: "UTC", Media: []string{sumHex(img)}}},
		Author: &plugins.ContentAuthor{Officer: authorOfficerID, AgentID: plainID, TaskID: task}})
	if !errors.Is(err, plugins.ErrNotAttributable) {
		t.Fatalf("a forged chain at the store: %v; want ErrNotAttributable", err)
	}
	_, ok := w.handedOffAgent(t, "control", authorOfficerID, true)
	if code, cs, why := w.agentFile(ok, 2, pinned("d-001", img)); code != http.StatusCreated || cs.Status != plugins.ContentSetApproved {
		t.Fatalf("control: the chain's agent: %d %s (%s); want approved", code, cs.Status, why)
	}
}

// TestATermNotMetLeavesTheSetPending: each broken term STORES the set,
// pending for the owner, saying which term — never a silent refusal.
func TestATermNotMetLeavesTheSetPending(t *testing.T) {
	w := newPolicyWorld(t)
	img := webp(34)
	w.enabledPolicy(t, map[string]any{"max_sets_per_day": 1, "max_sets_per_week": 1, "min_veto_hours": 3})
	_, tok := w.handedOffAgent(t, "terms", authorOfficerID, true)
	other := pinned("d-002", img)
	other.Venue = "example.elsewhere"
	for name, c := range map[string]struct {
		veto    int
		entries []contentEntryIn
		want    string
	}{
		"veto window under the policy's": {2, []contentEntryIn{pinned("d-001", img)}, "veto window is 2 hours"},
		"too many entries":               {3, []contentEntryIn{pinned("d-001", img), pinned("d-002", img), pinned("d-003", img), pinned("d-004", img)}, "has 4 entries"},
		"a venue it does not cover":      {3, []contentEntryIn{pinned("d-001", img), other}, "is not one of content policy"},
		"media later":                    {24, []contentEntryIn{entry("d-001", "Later.")}, "media later"},
	} {
		code, cs, why := w.agentFile(tok, c.veto, c.entries...)
		if code != http.StatusCreated || cs.Status != plugins.ContentSetPending || !strings.Contains(why, c.want) {
			t.Errorf("%s: %d %s (%s); want 201 pending naming %q", name, code, cs.Status, why, c.want)
		}
	}
	// The caps: the first qualifying set is approved, the next is pending.
	if code, cs, why := w.agentFile(tok, 3, pinned("d-001", img)); code != http.StatusCreated || cs.Status != plugins.ContentSetApproved {
		t.Fatalf("the first qualifying set: %d %s (%s); want approved", code, cs.Status, why)
	}
	code, cs, why := w.agentFile(tok, 3, pinned("d-001", img))
	if code != http.StatusCreated || cs.Status != plugins.ContentSetPending || !strings.Contains(why, "last 24 hours") {
		t.Fatalf("a set past the day's cap: %d %s (%s); want pending naming the cap", code, cs.Status, why)
	}
}

// TestDisablingAPolicyStopsTheNextApproval: a set approved before the owner
// disables the policy stays approved (their Suspend still stops it); the next
// qualifying set is pending at once. New terms put an enabled policy back to
// proposed: they too approve nothing until the owner enables them again.
func TestDisablingAPolicyStopsTheNextApproval(t *testing.T) {
	w := newPolicyWorld(t)
	img := webp(35)
	p := w.enabledPolicy(t, nil)
	_, tok := w.handedOffAgent(t, "disable", authorOfficerID, true)
	_, first, _ := w.agentFile(tok, 2, pinned("d-001", img))
	if first.Status != plugins.ContentSetApproved {
		t.Fatalf("before the disable: %s; want approved", first.Status)
	}
	rec := w.do("POST", "/api/content-policies/"+strconv.FormatInt(p.ID, 10)+"/disable", "", bearerTok(w.ownerToken(t)))
	if rec.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body.String())
	}
	if _, cs, why := w.agentFile(tok, 2, pinned("d-001", img)); cs.Status != plugins.ContentSetPending || !strings.Contains(why, "is disabled") {
		t.Fatalf("after the disable: %s (%s); want pending, naming the disabled policy", cs.Status, why)
	}
	if got, _ := w.ps.ContentSet(w.ctx, first.ID); got.Status != plugins.ContentSetApproved {
		t.Fatalf("the set approved before the disable: %s; want still approved", got.Status)
	}
	if _, refused := w.srv.suspendContentSetAs(w.ctx, first.ID); refused != nil {
		t.Fatalf("suspend the auto-approved set: %s", refused.msg)
	}
	// re-enabled, then given new terms: proposed again
	if code := w.enable(p, p.PolicySHA256, true); code != http.StatusSeeOther {
		t.Fatalf("re-enable: %d", code)
	}
	if np := w.putPolicy(t, map[string]any{"max_entries_per_set": 2}); np.ID != p.ID || np.Status != plugins.ContentPolicyProposed {
		t.Fatalf("new terms: policy %d %s; want %d proposed", np.ID, np.Status, p.ID)
	}
	if _, cs, why := w.agentFile(tok, 2, pinned("d-001", img)); cs.Status != plugins.ContentSetPending || !strings.Contains(why, "is proposed") {
		t.Fatalf("under new, unconfirmed terms: %s (%s); want pending", cs.Status, why)
	}
}

// TestEnablingNeedsAFreshSignInAndTheShownTerms: a stale session is refused
// (403, still proposed); a policy_sha256 that is not the policy's is refused
// (409); a fresh one naming the shown terms enables it.
func TestEnablingNeedsAFreshSignInAndTheShownTerms(t *testing.T) {
	w := newPolicyWorld(t)
	p := w.putPolicy(t, nil)
	if code := w.enable(p, p.PolicySHA256, false); code != http.StatusForbidden {
		t.Errorf("a stale session's Enable: %d; want 403", code)
	}
	if got := w.policy(t, p.ID); got.Status != plugins.ContentPolicyProposed {
		t.Fatalf("after a stale Enable: %s; want proposed", got.Status)
	}
	if code := w.enable(p, strings.Repeat("0", 64), true); code != http.StatusConflict {
		t.Errorf("an Enable naming other terms: %d; want 409", code)
	}
	if got := w.policy(t, p.ID); got.Status != plugins.ContentPolicyProposed {
		t.Fatalf("after a mismatched Enable: %s; want proposed", got.Status)
	}
	if code := w.enable(p, p.PolicySHA256, true); code != http.StatusSeeOther {
		t.Fatalf("control: a fresh Enable: %d", code)
	}
	if got := w.policy(t, p.ID); got.Status != plugins.ContentPolicyEnabled {
		t.Fatalf("after a fresh Enable: %s; want enabled", got.Status)
	}
}

// TestTheContentPolicyEnableConfirmsInPlace: the policies page draws the
// confirm dialog and marks a proposed policy's Enable data-step-up-form, so a
// stale Enable is confirmed in place (stepUpChannels' proof). CONTROL: an
// enabled policy offers no Enable form.
func TestTheContentPolicyEnableConfirmsInPlace(t *testing.T) {
	w := newPolicyWorld(t)
	p := w.putPolicy(t, nil)
	page := func() string {
		rec := w.do("GET", "/plugins/content-policies", "", func(r *http.Request) { r.Header.Set("Cookie", staleCookieFor(w.srv)) })
		if rec.Code != http.StatusOK {
			t.Fatalf("the policies page: %d", rec.Code)
		}
		return rec.Body.String()
	}
	form := `action="/plugins/content-policies/` + strconv.FormatInt(p.ID, 10) + `/enable" data-step-up-form`
	body := page()
	if !strings.Contains(body, form) || !strings.Contains(body, "musterStepUp") || !strings.Contains(body, p.PolicySHA256) {
		t.Fatalf("the page lacks the step-up Enable form, the dialog or the shown terms:\n%s", body)
	}
	if code := w.enable(p, p.PolicySHA256, true); code != http.StatusSeeOther {
		t.Fatalf("enable: %d", code)
	}
	if strings.Contains(page(), form) {
		t.Error("control: an enabled policy still offers Enable")
	}
}

// TestOnlyTheAuthoringAgentBindsItsPinnedMedia: another agent's token (even
// one with its own chain) cannot bind an entry of a set it did not file
// (404); the authoring agent cannot bind an entry whose media are later (403).
// CONTROL: the authoring agent binds its own pinned entry.
func TestOnlyTheAuthoringAgentBindsItsPinnedMedia(t *testing.T) {
	w := newPolicyWorld(t)
	img := webp(36)
	w.enabledPolicy(t, nil)
	_, tok := w.handedOffAgent(t, "binder", authorOfficerID, true)
	_, rival := w.handedOffAgent(t, "rival", authorOfficerID, true)
	_, cs, _ := w.agentFile(tok, 24, pinned("d-001", img), entry("d-002", "Later."))
	if len(cs.Entries) != 2 {
		t.Fatalf("the set: %+v", cs)
	}
	if c := w.agentBind(rival, cs.Entries[0].ID, img); c != http.StatusNotFound {
		t.Errorf("another agent binding: %d; want 404", c)
	}
	// another OWNER's agent: the same 404, and it files nothing on A's plugin
	stranger := w.f.seedAgent(t, "policy-stranger", "fixture-policy-agent-stranger")
	if _, err := w.f.pool.Exec(authz.System(w.ctx), `UPDATE agents SET owner_id = $2 WHERE id = $1`, stranger, w.other); err != nil {
		t.Fatal(err)
	}
	if c := w.agentBind("fixture-policy-agent-stranger", cs.Entries[0].ID, img); c != http.StatusNotFound {
		t.Errorf("another owner's agent binding: %d; want 404", c)
	}
	if code, _, body := w.agentFile("fixture-policy-agent-stranger", 24, pinned("d-001", img)); code != http.StatusForbidden {
		t.Errorf("another owner's agent filing: %d %s; want 403", code, body)
	}
	if c := w.agentBind(tok, cs.Entries[1].ID, img); c != http.StatusForbidden {
		t.Errorf("the author binding a media-later entry: %d; want 403", c)
	}
	if c := w.agentBind(tok, cs.Entries[0].ID, img); c != http.StatusOK {
		t.Fatalf("control: the author binding its pinned entry: %d", c)
	}
}

// TestAPolicyIsItsOwnersAlone: user 2 neither reads user 1's policy (an
// empty list), disables it (404), nor enables it from their own session.
func TestAPolicyIsItsOwnersAlone(t *testing.T) {
	w := newPolicyWorld(t)
	p := w.putPolicy(t, nil)
	tok2 := mintPersonalToken(t, w.f, w.other)
	rec := w.do("GET", "/api/content-policies", "", bearerTok(tok2))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), p.PolicySHA256) {
		t.Fatalf("user 2's list: %d %s; want 200 without user 1's policy", rec.Code, rec.Body.String())
	}
	if rec := w.do("POST", "/api/content-policies/"+strconv.FormatInt(p.ID, 10)+"/disable", "", bearerTok(tok2)); rec.Code != http.StatusNotFound {
		t.Fatalf("user 2 disabling user 1's policy: %d; want 404", rec.Code)
	}
	b, _ := json.Marshal(map[string]any{"posting_officer": builtinOfficerID, "author_officer": authorOfficerID, "max_entries_per_set": 1,
		"max_sets_per_day": 1, "max_sets_per_week": 1, "venues": []string{contentVenue}, "min_veto_hours": 2,
		"expires_at": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)})
	if rec := w.do("POST", "/api/plugins/"+outboundPluginName+"/content-policies", string(b), bearerTok(tok2)); rec.Code != http.StatusNotFound {
		t.Fatalf("user 2 proposing on user 1's plugin: %d %s; want 404", rec.Code, rec.Body.String())
	}
	ctx2 := authz.WithPrincipal(context.Background(), authz.Principal{UserID: w.other, Role: authz.RoleMember, Via: authz.ViaSession})
	if _, err := w.ps.EnableContentPolicy(ctx2, p.ID, p.PolicySHA256, plugins.DraftViaBrowser); !errors.Is(err, plugins.ErrNotFound) {
		t.Fatalf("user 2 enabling user 1's policy: %v; want ErrNotFound", err)
	}
	// the browser door's disable (disableContentPolicyAs, both doors' one
	// function) as user 2's session
	if _, code, _ := w.srv.disableContentPolicyAs(ctx2, strconv.FormatInt(p.ID, 10)); code != http.StatusNotFound {
		t.Fatalf("user 2's session disabling user 1's policy: %d; want 404", code)
	}
	if got := w.policy(t, p.ID); got.Status != plugins.ContentPolicyProposed {
		t.Fatalf("user 1's policy after user 2's attempts: %s", got.Status)
	}
	// control: the owner's own list shows it
	if rec := w.do("GET", "/api/content-policies", "", bearerTok(w.ownerToken(t))); !strings.Contains(rec.Body.String(), p.PolicySHA256) {
		t.Fatalf("control: the owner's list: %s", rec.Body.String())
	}
}
