package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// A TYPE MANAGED IN GIT through the server (officer_admin.go,
// officer_page_charter.go; builtin managed.go): every route that writes an
// officer type refuses a managed one's change 423, naming its source, unless
// the request is the reconciler's — a personal token of scope
// officer-reconcile. Officer defs (switch, mode, pause/resume) stay unlocked.

// The fixture's values: no constant the code writes.
const (
	tmSource  = "example-org/charters:officers/scout.md"
	tmCharter = "Scout the queue from git; never post."
)

// tmRig is rdRig (user 1's env officers scout:alpha and scout:beta on type
// scout) with personal tokens: user 1's full token and their
// officer-reconcile token.
type tmRig struct {
	*declRig
	full, reconcile string
}

func newTMRig(t *testing.T) *tmRig {
	t.Helper()
	r := rdRig(t)
	ts := apitokens.NewPG(r.f.pool)
	r.s.ext.APITokens = ts
	dsn := dbtest.DSN(t)
	clean := func() {
		dbtest.OwnerExec(t, dsn, `DELETE FROM audit_log WHERE object LIKE 'officer_type:%' OR action LIKE 'api_token.%' OR team_id = 987302`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM api_tokens WHERE user_id = 1 AND name LIKE 'tm-%'`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM team_members WHERE team_id = 987302`)
	}
	clean()
	t.Cleanup(clean)
	m := &tmRig{declRig: r}
	var err error
	if m.full, _, err = ts.Create(memberCtx(1), "tm-full", 0, apitokens.ScopeFull); err != nil {
		t.Fatal(err)
	}
	if m.reconcile, _, err = ts.Create(memberCtx(1), "tm-reconcile", 0, apitokens.ScopeOfficerReconcile); err != nil {
		t.Fatal(err)
	}
	return m
}

// bearer is a request through the real handler presenting tok.
func (m *tmRig) bearer(t *testing.T, tok, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	m.h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out == nil {
		out = map[string]any{"raw": rec.Body.String()}
	}
	return rec.Code, out
}

// put is PUT /api/officers/types/{key} as tok.
func (m *tmRig) put(t *testing.T, tok, key string, body map[string]any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	return m.bearer(t, tok, http.MethodPut, "/api/officers/types/"+key, string(b))
}

// manage marks key managed at tmSource with the reconciler's token.
func (m *tmRig) manage(t *testing.T, key, name, charter string) map[string]any {
	t.Helper()
	code, out := m.put(t, m.reconcile, key, map[string]any{"name": name, "charter": charter, "managed_source": tmSource})
	if code != http.StatusOK || out["managed"] != true || out["managed_source"] != tmSource {
		t.Fatalf("control: the reconciler marks %s managed: %d %v", key, code, out)
	}
	return out
}

// typeOf is user 1's type key, read back as the full token.
func (m *tmRig) typeOf(t *testing.T, key string) map[string]any {
	t.Helper()
	code, out := m.bearer(t, m.full, http.MethodGet, "/api/officers/types/"+key, "")
	if code != http.StatusOK {
		t.Fatalf("GET type %s: %d %v", key, code, out)
	}
	return out
}

// wantLocked fails unless (code, out) is the 423 naming key and tmSource.
func wantLocked(t *testing.T, what string, code int, out map[string]any, key string) {
	t.Helper()
	want := "officer type " + key + " is managed in git at " + tmSource + "; change it there"
	if code != http.StatusLocked || out["error"] != want || out["managed_source"] != tmSource || out["key"] != key || out["code"] != "managed" {
		t.Errorf("%s: %d %v; want 423 %q", what, code, out, want)
	}
}

// TestEveryTypeWritePathRefusesAManagedType is the table over every route
// that writes an officer type (the PR's enumerated set): each is refused a
// managed type's change with the lock's 423 (or, on a page, the same sentence
// drawn), and the type is unchanged after all of them.
func TestEveryTypeWritePathRefusesAManagedType(t *testing.T) {
	m := newTMRig(t)
	m.manage(t, "scout", "Scout", tmCharter)
	// A DB-declared officer, whose own type (its slug, scout-main) is managed.
	rec := m.hook(t, http.MethodPost, "/api/officers/declared", declPodBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create the declared officer: %d %s", rec.Code, rec.Body.String())
	}
	own := decodeView(t, rec).InstanceSlug // its own type's key
	if own == "" || own == "scout" {
		t.Fatalf("the declared officer's own type is %q", own)
	}
	m.manage(t, own, "Scout", tmCharter)
	// A team type, of a team user 1 manages.
	dsn := dbtest.DSN(t)
	dbtest.OwnerExec(t, dsn, `INSERT INTO team_members (team_id, user_id, role, added_by) VALUES (987302, 1, 'manager', 1) ON CONFLICT DO NOTHING`)
	team := strconv.FormatInt(declTeam, 10)
	if rec := m.page(t, 1, http.MethodPost, "/teams/"+team+"/officers/types/new", url.Values{"key": {"crew"}, "name": {"Crew"}, "charter": {tmCharter}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("control: the team's type put: %d %.400s", rec.Code, rec.Body.String())
	}
	dbtest.OwnerExec(t, dsn, `BEGIN; SET LOCAL muster.officer_type_unlock = 'on';
		UPDATE officer_types SET managed_source = '`+tmSource+`', managed_at = now(), managed_by = 1 WHERE owner_id = 987302 AND key = 'crew'; COMMIT`)

	for _, c := range []struct {
		what string
		key  string
		do   func() (int, map[string]any)
	}{
		{"PUT /api/officers/types/{key}, a full token (muster officer type put)", "scout", func() (int, map[string]any) {
			return m.put(t, m.full, "scout", map[string]any{"name": "Scout", "charter": "A hand edit."})
		}},
		{"PUT /api/officers/types/{key}, a full token, the name only", "scout", func() (int, map[string]any) {
			return m.put(t, m.full, "scout", map[string]any{"name": "Renamed", "charter": tmCharter})
		}},
		{"PUT /api/officers/types/{key}, the shared hook token", "scout", func() (int, map[string]any) {
			return m.put(t, connTestHookToken, "scout", map[string]any{"name": "Scout", "charter": "A hand edit."})
		}},
		{"DELETE /api/officers/types/{key} (muster officer type delete)", "scout", func() (int, map[string]any) {
			return m.bearer(t, m.full, http.MethodDelete, "/api/officers/types/scout", "")
		}},
		{"PUT /api/officers/declared/{officer} (a declared officer's edit)", own, func() (int, map[string]any) {
			return m.bearer(t, m.full, http.MethodPut, "/api/officers/declared/"+declID, `{"charter":"A hand edit.","runtime":"pod","mode":"shadow","paused":false}`)
		}},
	} {
		code, out := c.do()
		wantLocked(t, c.what, code, out, c.key)
	}
	// The browser's writes: the same sentence, drawn.
	for _, c := range []struct {
		what, path, key string
		form            url.Values
	}{
		{"POST /officers/{officer}/charter (the page's Save)", "/officers/" + rdA + "/charter", "scout", url.Values{"charter": {"A hand edit."}}},
		{"POST /officers/{officer}/edit (the page's Edit)", "/officers/" + declID + "/edit", own, func() url.Values {
			f := wizardForm()
			f.Set("charter", "A hand edit.")
			return f
		}()},
		{"POST /teams/{id}/officers/types/{key} (a team's type form)", "/teams/" + team + "/officers/types/crew", "crew", url.Values{"name": {"Crew"}, "charter": {"A hand edit."}}},
	} {
		rec := m.page(t, 1, http.MethodPost, c.path, c.form)
		want := "fficer type " + c.key + " is managed in git at " + tmSource + "; change it there."
		if rec.Code != http.StatusLocked || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d; want 423 drawing %q\n%.600s", c.what, rec.Code, want, rec.Body.String())
		}
	}
	for _, c := range []struct {
		key     string
		version float64
	}{{"scout", 2}, {own, 2}} {
		if got := m.typeOf(t, c.key); got["charter"] != tmCharter || got["name"] != "Scout" || got["charter_version"] != c.version {
			t.Errorf("type %s after the refused writes: %v", c.key, got)
		}
	}
	var crew string
	if err := m.f.pool.QueryRow(authz.System(context.Background()), `SELECT charter FROM officer_types WHERE owner_id = 987302 AND key = 'crew'`).Scan(&crew); err != nil || crew != tmCharter {
		t.Errorf("the team type after the refused write: %q, %v", crew, err)
	}
	// 🔴 THE DEFS STAY UNLOCKED: a managed type's officer pauses, resumes and
	// changes mode as before.
	for _, p := range []string{"/pause", "/resume"} {
		if code, out := m.bearer(t, m.full, http.MethodPost, "/api/officers/declared/"+declID+p, ""); code != http.StatusOK {
			t.Errorf("POST %s of an officer on a managed type: %d %v", p, code, out)
		}
	}
	if code, out := m.bearer(t, m.full, http.MethodPut, "/api/officers/defs/"+rdA, `{"enabled":true,"mode":"shadow"}`); code != http.StatusOK || out["mode"] != "shadow" {
		t.Errorf("PUT def of an officer on a managed type: %d %v", code, out)
	}
	// Deleting the declared officer keeps its managed type.
	if code, out := m.bearer(t, m.full, http.MethodDelete, "/api/officers/declared/"+declID, ""); code != http.StatusOK {
		t.Fatalf("delete the declared officer: %d %v", code, out)
	}
	if got := m.typeOf(t, own); got["managed"] != true {
		t.Errorf("the declared officer's managed type after its delete: %v", got)
	}
}

// TestOnlyTheReconcilerMarksOrUnmarks: managed_source with a full token or
// the hook token is 403 and marks nothing; DELETE …/managed with either is
// 403 and unmarks nothing; the reconciler's token does both, and its token
// reaches no def route.
func TestOnlyTheReconcilerMarksOrUnmarks(t *testing.T) {
	m := newTMRig(t)
	for _, tok := range []string{m.full, connTestHookToken} {
		code, out := m.put(t, tok, "scout", map[string]any{"name": "Scout", "charter": tmCharter, "managed_source": tmSource})
		if code != http.StatusForbidden || out["error"] != ManageNeedsReconcilerRefusal {
			t.Errorf("a mark with a non-reconcile token: %d %v; want 403", code, out)
		}
	}
	if got := m.typeOf(t, "scout"); got["managed"] != false || got["charter"] != rdCharter1 {
		t.Fatalf("a refused mark wrote: %v", got)
	}
	m.manage(t, "scout", "Scout", tmCharter)
	for _, tok := range []string{m.full, connTestHookToken} {
		code, out := m.bearer(t, tok, http.MethodDelete, "/api/officers/types/scout/managed", "")
		if code != http.StatusForbidden || out["error"] != ManageNeedsReconcilerRefusal {
			t.Errorf("an unmark with a non-reconcile token: %d %v; want 403", code, out)
		}
	}
	if got := m.typeOf(t, "scout"); got["managed"] != true {
		t.Fatalf("a refused unmark unmarked: %v", got)
	}
	if code, out := m.bearer(t, m.reconcile, http.MethodPut, "/api/officers/defs/"+rdA, `{"enabled":false}`); code != http.StatusForbidden || out["error"] != OfficerReconcileTokenRefusal {
		t.Errorf("the reconcile token on a def route: %d %v; want 403", code, out)
	}
	code, out := m.bearer(t, m.reconcile, http.MethodDelete, "/api/officers/types/scout/managed", "")
	if code != http.StatusOK || out["managed"] != false || out["managed_source"] != nil {
		t.Fatalf("the reconciler's unmark: %d %v", code, out)
	}
	if code, out := m.put(t, m.full, "scout", map[string]any{"name": "Scout", "charter": "Edited by hand."}); code != http.StatusOK || out["charter_version"] != float64(3) {
		t.Fatalf("a full token's put after the unmark: %d %v", code, out)
	}
}

// TestTheReconcilerWritesAndTheVersionMovesOnlyOnChange (the positive
// controls): the reconciler's token writes a managed type (version up by one
// on a changed charter), an identical put keeps the version, an unmanaged
// type stays writable by a full token, and type ls carries managed,
// managed_source and the charter's sha256, no charter.
func TestTheReconcilerWritesAndTheVersionMovesOnlyOnChange(t *testing.T) {
	m := newTMRig(t)
	got := m.manage(t, "scout", "Scout", tmCharter)
	v := got["charter_version"].(float64)
	code, out := m.put(t, m.reconcile, "scout", map[string]any{"name": "Scout", "charter": tmCharter + " v2"})
	if code != http.StatusOK || out["charter_version"] != v+1 || out["managed"] != true {
		t.Fatalf("the reconciler's change: %d %v; want version %v", code, out, v+1)
	}
	for _, tok := range []string{m.reconcile, m.full} {
		code, out = m.put(t, tok, "scout", map[string]any{"name": "Scout", "charter": tmCharter + " v2"})
		if code != http.StatusOK || out["charter_version"] != v+1 {
			t.Fatalf("an identical put: %d %v; want version %v kept", code, out, v+1)
		}
	}
	if code, out := m.put(t, m.full, "plain", map[string]any{"name": "Plain", "charter": "one"}); code != http.StatusOK || out["managed"] != false {
		t.Fatalf("a full token's put of an unmanaged type: %d %v", code, out)
	}
	if code, out := m.put(t, m.full, "plain", map[string]any{"name": "Plain", "charter": "two"}); code != http.StatusOK || out["charter_version"] != float64(2) {
		t.Fatalf("a full token's change of an unmanaged type: %d %v", code, out)
	}
	code, out = m.bearer(t, m.reconcile, http.MethodGet, "/api/officers/types", "")
	if code != http.StatusOK {
		t.Fatalf("the reconciler's type ls: %d %v", code, out)
	}
	list, _ := out["types"].([]any)
	var scout map[string]any
	for _, x := range list {
		if row, _ := x.(map[string]any); row["key"] == "scout" {
			scout = row
		}
	}
	// The sha256 of the bytes a charter file holds, computed here, not by
	// the database.
	sum := sha256.Sum256([]byte(tmCharter + " v2"))
	wantSHA := hex.EncodeToString(sum[:])
	if scout == nil || scout["managed"] != true || scout["managed_source"] != tmSource || scout["charter"] != nil || scout["charter_sha256"] != wantSHA {
		t.Fatalf("type ls's scout: %v; want managed at %s, sha %s, no charter", scout, tmSource, wantSHA)
	}
	if got := m.typeOf(t, "scout"); got["charter_sha256"] != wantSHA {
		t.Fatalf("type get's sha %v; want %s", got["charter_sha256"], wantSHA)
	}
}

// TestASignedInOwnerCannotUnmanage (operator decision: no owner-page hatch):
// the officer's page shows a managed type's instructions READ-ONLY — the
// source, how to change them (in git) and how to stop managing them (an
// officer-reconcile key) — with no form or button in the section; and the
// owner's own signed-in, same-origin session reaches no way out: every
// registered write route that names an officer's charter, a type or
// "manage", and the removed hatch's path, leaves the type managed.
func TestASignedInOwnerCannotUnmanage(t *testing.T) {
	m := newTMRig(t)
	m.manage(t, "scout", "Scout", tmCharter)
	sec := charterSection(t, m.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String())
	if !strings.Contains(sec, `data-charter-managed="`+tmSource+`"`) {
		t.Errorf("the managed section is not marked managed at %s:\n%s", tmSource, sec)
	}
	for _, want := range []string{
		"These instructions are managed in git at " + tmSource + ". To change them, edit them there.",
		"To stop managing them in git, run `muster officer type unmanage scout` with an officer-reconcile key.",
		tmCharter} {
		if !strings.Contains(sec, html.EscapeString(want)) {
			t.Errorf("the managed section lacks %q:\n%s", want, sec)
		}
	}
	// (The section's ⓘ is a <button> that opens a details sheet: not an
	// edit control, so the check is for a form, a submit and an editor.)
	for _, gone := range []string{"<form", `type="submit"`, "<textarea", "data-charter-form", "/charter/unmanage"} {
		if strings.Contains(sec, gone) {
			t.Errorf("the managed section draws an edit control (%s):\n%s", gone, sec)
		}
	}

	// Every write route that could be a way out, as the registered mux has
	// them, plus the removed hatch by its old path.
	var probes []string
	for _, route := range recordRoutes(t) {
		method, path, _ := strings.Cut(route, " ")
		if method == http.MethodGet || method == http.MethodHead {
			continue
		}
		if strings.Contains(path, "/charter") || strings.Contains(path, "/officers/types") || strings.Contains(path, "manage") && !strings.Contains(path, "managers") {
			probes = append(probes, method+" "+strings.NewReplacer("{officer}", rdA, "{key}", "scout", "{id}", strconv.FormatInt(declTeam, 10)).Replace(path))
		}
	}
	probes = append(probes, http.MethodPost+" /officers/"+rdA+"/charter/unmanage")
	if !slices.Contains(probes, http.MethodDelete+" /api/officers/types/scout/managed") || !slices.Contains(probes, http.MethodPost+" /officers/"+rdA+"/charter") {
		t.Fatalf("the probe set misses the unmark or the Save route: %v", probes)
	}
	for _, p := range probes {
		method, path, _ := strings.Cut(p, " ")
		rec := m.page(t, 1, method, path, url.Values{"confirm": {rdA}})
		if got := m.typeOf(t, "scout"); got["managed"] != true || got["managed_source"] != tmSource || got["charter"] != tmCharter {
			t.Fatalf("the owner's session unmanaged or changed the type by %s (%d): %v", p, rec.Code, got)
		}
	}
	t.Logf("probed %d routes as the owner's session", len(probes))
}

// managedDeclared is the rig with the declared officer declID (created in
// Shadow) whose own type the reconciler has put with the stored policy
// {"capabilities":["contacts","outbound_drafts"]} and marked managed. It
// answers that type's key.
func (m *tmRig) managedDeclared(t *testing.T) string {
	t.Helper()
	rec := m.hook(t, http.MethodPost, "/api/officers/declared", declPodBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create the declared officer: %d %s", rec.Code, rec.Body.String())
	}
	own := decodeView(t, rec).InstanceSlug
	code, out := m.put(t, m.reconcile, own, map[string]any{"name": "Scout", "charter": "Scan the queue; never post.",
		"policy": json.RawMessage(`{"capabilities":["contacts","outbound_drafts"]}`), "managed_source": tmSource})
	if code != http.StatusOK || out["managed"] != true {
		t.Fatalf("control: the reconciler marks %s managed: %d %v", own, code, out)
	}
	return own
}

// managedEdit is the edit page's form re-sending the managed type's stored
// name, charter and capabilities — which the form writes in ITS order,
// outbound_drafts first — with mode set to live.
func managedEdit() url.Values {
	return url.Values{"name": {"Scout"}, "charter": {"Scan the queue; never post."}, "runtime": {"pod"}, "mode": {"live"},
		"cap": {"contacts", "outbound_drafts"}}
}

// TestADefEditOfAManagedTypeIsNotRefused (round 1's 🟡, the audit's repro):
// the edit page's save of a def change (mode) on an officer whose type is
// managed, its capabilities re-sent in another order, saves (303), the mode
// change lands, and the type is not written.
func TestADefEditOfAManagedTypeIsNotRefused(t *testing.T) {
	m := newTMRig(t)
	own := m.managedDeclared(t)
	before := m.typeOf(t, own)
	rec := m.page(t, 1, http.MethodPost, "/officers/"+declID+"/edit", managedEdit())
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("the edit page's save of a def change: %d; want 303\n%.600s", rec.Code, rec.Body.String())
	}
	row, err := m.store.GetDeclared(authz.System(context.Background()), 1, declID)
	if err != nil || row.Mode != "live" {
		t.Fatalf("after the edit: mode %q (%v); want live", row.Mode, err)
	}
	after := m.typeOf(t, own)
	if after["charter_version"] != before["charter_version"] || after["updated_at"] != before["updated_at"] || after["name"] != "Scout" {
		t.Fatalf("the def edit wrote the managed type: before %v after %v", before, after)
	}
}

// TestADeclaredPutWithNoNameKeepsAManagedType (round 1's 🟡): PUT
// /api/officers/declared/{id} naming no name — which a create fills with the
// id — is 200 on an officer whose type is managed, and leaves the type's name
// and row as they were.
func TestADeclaredPutWithNoNameKeepsAManagedType(t *testing.T) {
	m := newTMRig(t)
	own := m.managedDeclared(t)
	before := m.typeOf(t, own)
	code, out := m.bearer(t, m.full, http.MethodPut, "/api/officers/declared/"+declID, `{"runtime":"pod","mode":"live","paused":false}`)
	if code != http.StatusOK || out["mode"] != "live" {
		t.Fatalf("PUT declared with no name: %d %v; want 200, mode live", code, out)
	}
	if got := m.typeOf(t, own); got["name"] != "Scout" || got["updated_at"] != before["updated_at"] {
		t.Fatalf("PUT declared with no name renamed or wrote the type: %v", got)
	}
}

// TestAManagedTypesCharterChangeThroughTheEditIsStillRefused is the
// positive control of the two above (an invariant guard: 7d14209a refused
// it too): a REAL charter change through the same edit page is the lock's
// 423, and nothing is written.
func TestAManagedTypesCharterChangeThroughTheEditIsStillRefused(t *testing.T) {
	m := newTMRig(t)
	own := m.managedDeclared(t)
	edit := managedEdit()
	edit.Set("charter", "A hand edit.")
	rec := m.page(t, 1, http.MethodPost, "/officers/"+declID+"/edit", edit)
	if want := "fficer type " + own + " is managed in git at " + tmSource + "; change it there."; rec.Code != http.StatusLocked || !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("a charter change through the edit page: %d; want 423 drawing %q", rec.Code, want)
	}
	if got := m.typeOf(t, own); got["charter"] != "Scan the queue; never post." {
		t.Fatalf("the refused charter change wrote: %v", got)
	}
}
