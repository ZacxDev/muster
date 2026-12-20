package api

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// AN OFFICER'S MODEL, CHANGED ON ITS PAGE (officer_model.go; officer_defs.
// model_set, 0256), through the real server and store: the owner chooses a
// model for an officer this server's settings declare; it is stored on its
// def, read back by the page, carried by the roster its pods are built from
// (the session settings of its next start), audited, and the officer is
// restarted through Save and refresh's path. A model not offered is refused;
// Go back clears it; another person cannot reach it; a team member who does
// not manage the team is refused in plain words; a database-declared
// officer's own declared model is what is written.

// storedModelSet is owner's officer id's model_set ("NULL" for none).
func storedModelSet(t *testing.T, r *declRig, owner int64, id string) string {
	t.Helper()
	var v *string
	if err := r.f.pool.QueryRow(authz.System(context.Background()), `SELECT model_set FROM officer_defs WHERE owner_id = $1 AND officer = $2`, owner, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v == nil {
		return "NULL"
	}
	return *v
}

// sessionModel is the model the next start of owner's officer id's first
// instance runs: what the provisioner's session source answers for it.
func sessionModel(t *testing.T, r *declRig, owner int64, id string) string {
	t.Helper()
	o, ok := r.s.officerRT.reg.ForOwner(owner, id)
	if !ok {
		t.Fatalf("%s is not in the roster", id)
	}
	sess, ok := r.s.OfficerClaudeCodeSession(agents.Agent{Name: o.InstanceName(1), OwnerID: owner})
	if !ok {
		t.Fatalf("no session settings for %s", o.InstanceName(1))
	}
	return sess.Model
}

var modelSavedNotice = regexp.MustCompile(`notice=model-saved(-idle)?$`)

// TestTheModelIsChosenOnThePageAndItsNextStartRunsIt.
func TestTheModelIsChosenOnThePageAndItsNextStartRunsIt(t *testing.T) {
	r := rdRig(t)
	path := "/officers/" + rdA + "/model"
	t.Cleanup(func() {
		dbtest.OwnerExec(t, dbtest.DSN(t), `DELETE FROM audit_log WHERE action = '`+builtin.ModelAuditAction+`'`)
	})
	page := r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String()
	if !strings.Contains(page, `data-officer-model>Your account&#39;s default</dd>`) || !strings.Contains(page, `action="`+path+`"`) {
		t.Fatalf("control: the page does not show the declared model with Change model:\n%.3000s", page)
	}
	if got := sessionModel(t, r, 1, rdA); got != "" {
		t.Fatalf("control: the declared model is %q, want the account's default", got)
	}
	briefed(t, rdA, map[string]int{"officer-scout-alpha-1": 1})

	// Saved: stored on the def, read back, carried by the roster (its next
	// pod's model), audited, and restarted through Save and refresh's path
	// (which forgets every brief).
	rec := r.page(t, 1, http.MethodPost, path, url.Values{"model": {"haiku"}})
	if rec.Code != http.StatusSeeOther || !modelSavedNotice.MatchString(rec.Header().Get("Location")) {
		t.Fatalf("save haiku: %d %q\n%.1500s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if got := storedModelSet(t, r, 1, rdA); got != "haiku" {
		t.Fatalf("stored %s, want haiku", got)
	}
	if got := storedModelSet(t, r, 1, rdB); got != "NULL" {
		t.Errorf("saving %s's model wrote %s's: %s", rdA, rdB, got)
	}
	if got := sessionModel(t, r, 1, rdA); got != "haiku" {
		t.Errorf("its next start runs %q, want haiku", got)
	}
	if got := sessionModel(t, r, 1, rdB); got != "" {
		t.Errorf("%s's next start runs %q, want its declared default", rdB, got)
	}
	var raw string
	if err := r.f.pool.QueryRow(authz.System(context.Background()), `SELECT charter_briefed::text FROM officer_defs WHERE owner_id = 1 AND officer = $1`, rdA).Scan(&raw); err != nil || raw != "{}" {
		t.Errorf("after the save charter_briefed = %q (%v); want {} (restarted)", raw, err)
	}
	var audits int
	if err := r.f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM audit_log WHERE action = $1 AND object = $2 AND detail->>'new_model' = 'haiku'`,
		builtin.ModelAuditAction, "officer_def:"+rdA).Scan(&audits); err != nil || audits != 1 {
		t.Errorf("audit rows for the change: %d (%v), want 1", audits, err)
	}
	page = r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String()
	if !strings.Contains(page, `data-officer-model>Haiku (you chose it here; this server&#39;s settings say your account&#39;s default)</dd>`) || !strings.Contains(page, "Go back to your account&#39;s default") {
		t.Errorf("the page does not show the chosen model and Go back:\n%.3000s", page)
	}

	// Refused, each storing nothing.
	for _, bad := range []string{"gpt-unknown-9", "not a model", "opus; drop"} {
		if rec := r.page(t, 1, http.MethodPost, path, url.Values{"model": {bad}}); rec.Code != http.StatusBadRequest {
			t.Errorf("%q: %d, want 400", bad, rec.Code)
		}
		if got := storedModelSet(t, r, 1, rdA); got != "haiku" {
			t.Fatalf("%q was refused but stored %s", bad, got)
		}
	}
	// Another person: the officer-not-found answer, nothing stored.
	if rec := r.page(t, declOther, http.MethodPost, path, url.Values{"model": {"opus"}}); rec.Code != http.StatusNotFound {
		t.Errorf("another user's POST: %d, want 404", rec.Code)
	}
	if got := storedModelSet(t, r, 1, rdA); got != "haiku" {
		t.Fatalf("another user's POST stored %s", got)
	}
	// Go back: cleared, and the roster runs the declared model again.
	if rec := r.page(t, 1, http.MethodPost, path, url.Values{"clear": {"1"}}); rec.Code != http.StatusSeeOther || !modelSavedNotice.MatchString(rec.Header().Get("Location")) {
		t.Fatalf("clear: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if got := storedModelSet(t, r, 1, rdA); got != "NULL" {
		t.Fatalf("clear stored %s, want NULL", got)
	}
	if got := sessionModel(t, r, 1, rdA); got != "" {
		t.Errorf("after Go back its next start runs %q, want the declared default", got)
	}
	// Choosing the model the server's settings declare (the account's
	// default here) is Go back too: the page's choice is cleared, not stored
	// as an override that would hide a later edit of those settings.
	if rec := r.page(t, 1, http.MethodPost, path, url.Values{"model": {"opus"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("save opus: %d", rec.Code)
	}
	if got := storedModelSet(t, r, 1, rdA); got != "opus" {
		t.Fatalf("stored %s, want opus", got)
	}
	if rec := r.page(t, 1, http.MethodPost, path, url.Values{"model": {""}}); rec.Code != http.StatusSeeOther || !modelSavedNotice.MatchString(rec.Header().Get("Location")) {
		t.Fatalf("choose the declared model: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if got := storedModelSet(t, r, 1, rdA); got != "NULL" {
		t.Errorf("choosing the declared model stored %s, want NULL (cleared)", got)
	}
	if got := sessionModel(t, r, 1, rdA); got != "" {
		t.Errorf("after choosing the declared model its next start runs %q", got)
	}
}

// TestADeclaredOfficersModelIsItsOwnDeclaration: an officer declared in the
// database has one model, its declaration's: chosen on the page, that is what
// is written (its edit form reads it back), never model_set.
func TestADeclaredOfficersModelIsItsOwnDeclaration(t *testing.T) {
	r := newPageRig(t, declRigOpts{pods: true})
	if rec := r.hook(t, http.MethodPost, "/api/officers/declared", `{"policy":{"starter_prompts":`+tStartersJSON+`},"id":"`+declID+`","charter":"c","runtime":"pod","model":"sonnet"}`); rec.Code != http.StatusCreated {
		t.Fatalf("declare: %d %s", rec.Code, rec.Body.String())
	}
	rec := r.page(t, 1, http.MethodPost, "/officers/"+declID+"/model", url.Values{"model": {"opus"}})
	if rec.Code != http.StatusSeeOther || !modelSavedNotice.MatchString(rec.Header().Get("Location")) {
		t.Fatalf("save opus: %d %q\n%.1500s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	var model string
	var set *string
	if err := r.f.pool.QueryRow(authz.System(context.Background()), `SELECT model, model_set FROM officer_defs WHERE owner_id = 1 AND officer = $1`, declID).Scan(&model, &set); err != nil {
		t.Fatal(err)
	}
	if model != "opus" || set != nil {
		t.Fatalf("stored model %q, model_set %v; want opus and none", model, set)
	}
	if got := sessionModel(t, r, 1, declID); got != "opus" {
		t.Errorf("its next start runs %q, want opus", got)
	}
	edit := r.page(t, 1, http.MethodGet, "/officers/"+declID+"/edit", nil).Body.String()
	if !regexp.MustCompile(`<option value="opus" selected>`).MatchString(edit) {
		t.Errorf("its edit form does not read back opus")
	}
}

// TestANonManagerIsRefusedTheModel: team 987302's officer (capRig: user 1 its
// manager, declOther its viewer, then its operator) — the model's POST is
// refused in plain words and stores nothing. Control: the manager's is saved.
func TestANonManagerIsRefusedTheModel(t *testing.T) {
	c := newCapRig(t)
	dsn := dbtest.DSN(t)
	post := "/officers/" + capTeamOfficer + "/model"
	form := url.Values{"owner": {strconv.FormatInt(declTeam, 10)}, "model": {"haiku"}}
	for _, role := range []string{"viewer", "operator"} {
		dbtest.OwnerExec(t, dsn, `UPDATE team_members SET role = $1 WHERE team_id = $2 AND user_id = $3`, role, declTeam, declOther)
		rec := c.page(t, declOther, http.MethodPost, post, form)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Only its owner, or a manager of its team, changes its model.") {
			t.Errorf("a team %s's model POST: %d, want 403 saying who may\n%.800s", role, rec.Code, rec.Body.String())
		}
		if got := storedModelSet(t, c.declRig, declTeam, capTeamOfficer); got != "NULL" {
			t.Fatalf("a team %s's refused POST stored %s", role, got)
		}
	}
	if rec := c.page(t, 1, http.MethodPost, post, form); rec.Code != http.StatusSeeOther {
		t.Fatalf("control: the manager's model POST: %d\n%.800s", rec.Code, rec.Body.String())
	}
	if got := storedModelSet(t, c.declRig, declTeam, capTeamOfficer); got != "haiku" {
		t.Fatalf("control: the manager's POST stored %s, want haiku", got)
	}
}
