package api

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// The refusals of a delete with history, each writing nothing, and the
// paths that must not reach it (officer_delete_history.go).

// TestDeletingWithHistoryNeedsAFreshSignInAndTheOwnersBrowser: on a STALE
// sign-in the page's delete is refused 403 with the step-up header and its
// plain sentence, on the officer's page with the section open; the admin
// API's DELETE …?with_history=true is refused 403 naming the page for the
// shared hook token and for a personal token; the hook token cannot post the
// page's form at all. Nothing is deleted by any of them; the fresh delete
// then succeeds (CONTROL: the refusals were not a broken rig).
func TestDeletingWithHistoryNeedsAFreshSignInAndTheOwnersBrowser(t *testing.T) {
	r := dhRig(t, declRigOpts{})
	rec := r.stalePage(t, 1, http.MethodPost, "/officers/"+dhOld+"/delete", dhForm(dhOld))
	if rec.Code != http.StatusForbidden || rec.Header().Get("X-Muster-Step-Up") != "required" ||
		!strings.Contains(rec.Body.String(), html.EscapeString(OfficerHistoryDeleteStepUp)) || !strings.Contains(rec.Body.String(), `id="officer-delete-history" open>`) {
		t.Errorf("a stale delete: %d (step-up %q), want 403 asking on the page with the section open\n%.1500s", rec.Code, rec.Header().Get("X-Muster-Step-Up"), rec.Body.String())
	}
	if got := dhSnapshot(t, r); got != dhSeeded {
		t.Fatalf("a stale delete changed the rows: %+v", got)
	}
	// The admin API: the hook token, and a personal token (its owner, user 1).
	api := "/api/officers/defs/" + dhOld + "?with_history=true"
	hook := r.hook(t, http.MethodDelete, api, "")
	tok := r.as(1, r.s.handleOfficerDefDelete, http.MethodDelete, api, "", map[string]string{"officer": dhOld})
	for name, rec := range map[string]*httptest.ResponseRecorder{"the hook token": hook, "a personal token": tok} {
		var got struct {
			Error  string `json:"error"`
			StepUp bool   `json:"step_up"`
			Page   string `json:"page"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if rec.Code != http.StatusForbidden || got.Error != OfficerHistoryDeleteOffPage || !got.StepUp || got.Page != "/officers/scout:retired" {
			t.Errorf("%s's API delete with history: %d %s; want 403 naming the page", name, rec.Code, rec.Body.String())
		}
	}
	// The page's form posted with the hook token: never admitted.
	req := httptest.NewRequest(http.MethodPost, "/officers/"+dhOld+"/delete", strings.NewReader(dhForm(dhOld).Encode()))
	req.Header.Set("Authorization", "Bearer "+connTestHookToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	form := httptest.NewRecorder()
	r.h.ServeHTTP(form, req)
	if form.Code < 300 || form.Code == http.StatusSeeOther && form.Header().Get("Location") == "/officers?notice=deleted" {
		t.Errorf("the hook token posting the page's form: %d %q", form.Code, form.Header().Get("Location"))
	}
	if got := dhSnapshot(t, r); got != dhSeeded {
		t.Fatalf("a token's delete changed the rows: %+v", got)
	}
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+dhOld+"/delete", dhForm(dhOld)); rec.Code != http.StatusSeeOther {
		t.Fatalf("CONTROL: the fresh delete: %d\n%.1500s", rec.Code, rec.Body.String())
	}
	if n := dhCount(t, r, "officer_defs", 1, dhOld); n != 0 {
		t.Fatalf("CONTROL: the fresh delete left the def (%d)", n)
	}
}

// TestDeleteWithHistoryRefusesAnOfficerStillInUse: an officer MUSTER_OFFICERS
// names, one with ONE open item (on a STALE sign-in too: unfinished work is
// refused before the confirm is asked for), one switched on, and a wrong
// name — each refused in plain words on its page, writing nothing. The page
// offers no form for the officer with the open item.
func TestDeleteWithHistoryRefusesAnOfficerStillInUse(t *testing.T) {
	t.Run("named by MUSTER_OFFICERS", func(t *testing.T) {
		r := dhRig(t, declRigOpts{pods: true, env: `[{"id":"` + dhOld + `","backend":"builtin"}]`})
		rec := r.page(t, 1, http.MethodPost, "/officers/"+dhOld+"/delete", dhForm(dhOld))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), html.EscapeString(OfficerHistoryDeleteEnv)) {
			t.Errorf("an env officer: %d, want 409 saying to remove it from the setting\n%.1500s", rec.Code, rec.Body.String())
		}
		if got := dhSnapshot(t, r); got != dhSeeded {
			t.Fatalf("rows changed: %+v", got)
		}
	})
	t.Run("an unfinished item", func(t *testing.T) {
		r := dhRig(t, declRigOpts{})
		dbtest.OwnerExec(t, dbtest.DSN(t), `INSERT INTO officer_items (owner_id, officer, kind, subject_key) VALUES (1, $1, 'scan', 'old-golf')`, dhOld)
		want := dhSeeded
		want.oldItems = 4
		sec := regexp.MustCompile(`(?s)<details[^>]*id="officer-delete-history".*?</details>`).FindString(r.page(t, 1, http.MethodGet, "/officers/"+dhOld, nil).Body.String())
		if !strings.Contains(sec, `data-history-delete-live="1"`) || strings.Contains(sec, "<form") {
			t.Errorf("the page offers the delete for an officer with an open item:\n%s", sec)
		}
		for name, rec := range map[string]*httptest.ResponseRecorder{
			"fresh": r.page(t, 1, http.MethodPost, "/officers/"+dhOld+"/delete", dhForm(dhOld)),
			"stale": r.stalePage(t, 1, http.MethodPost, "/officers/"+dhOld+"/delete", dhForm(dhOld)),
		} {
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), html.EscapeString(officerHistoryDeleteLive(1))) {
				t.Errorf("%s: an officer with an open item: %d, want 409 naming 1 unfinished item\n%.1500s", name, rec.Code, rec.Body.String())
			}
		}
		if got := dhSnapshot(t, r); got != want {
			t.Fatalf("rows changed: %+v, want %+v", got, want)
		}
	})
	t.Run("switched on", func(t *testing.T) {
		r := dhRig(t, declRigOpts{})
		if err := r.store.PutDef(authz.System(context.Background()), 1, builtin.Def{Officer: dhOld, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		rec := r.page(t, 1, http.MethodPost, "/officers/"+dhOld+"/delete", dhForm(dhOld))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), html.EscapeString(OfficerHistoryDeleteOn)) {
			t.Errorf("a switched-on officer: %d\n%.1500s", rec.Code, rec.Body.String())
		}
		if got := dhSnapshot(t, r); got != dhSeeded {
			t.Fatalf("rows changed: %+v", got)
		}
	})
	t.Run("a wrong name", func(t *testing.T) {
		r := dhRig(t, declRigOpts{})
		form := dhForm(dhOld)
		form.Set("confirm", "scout")
		if rec := r.page(t, 1, http.MethodPost, "/officers/"+dhOld+"/delete", form); rec.Code != http.StatusBadRequest {
			t.Errorf("a wrong name: %d, want 400", rec.Code)
		}
		if got := dhSnapshot(t, r); got != dhSeeded {
			t.Fatalf("rows changed: %+v", got)
		}
	})
}

// TestTheStoreRefusesALiveItemUnderItsOwnLock reaches the store's own check
// (the page refuses first, so only a direct call reaches it): one WAITING
// item refuses with ErrLiveItems and writes nothing.
func TestTheStoreRefusesALiveItemUnderItsOwnLock(t *testing.T) {
	r := dhRig(t, declRigOpts{})
	dbtest.OwnerExec(t, dbtest.DSN(t), `INSERT INTO officer_items (owner_id, officer, kind, subject_key, status) VALUES (1, $1, 'scan', 'old-hotel', 'waiting')`, dhOld)
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession})
	_, err := r.store.DeleteDefWithHistory(ctx, 1, dhOld, false, "session", true)
	if !errors.Is(err, builtin.ErrLiveItems) {
		t.Fatalf("a waiting item: %v, want ErrLiveItems", err)
	}
	want := dhSeeded
	want.oldItems = 4
	if got := dhSnapshot(t, r); got != want {
		t.Fatalf("rows changed: %+v, want %+v", got, want)
	}
}

// TestTheStoresDeleteNamesItsOwnerEvenAsTheSystem: run as the SYSTEM (no
// row-level security), the delete of owner 1's dhOld still leaves
// declOther's officer of the same id and its item — the WHERE clause is the
// owner scoping, not only the policies.
func TestTheStoresDeleteNamesItsOwnerEvenAsTheSystem(t *testing.T) {
	r := dhRig(t, declRigOpts{})
	if _, err := r.store.DeleteDefWithHistory(authz.System(context.Background()), 1, dhOld, false, "session", false); err != nil {
		t.Fatal(err)
	}
	want := dhSeeded
	want.oldItems, want.oldDef, want.oldCap = 0, 0, 0
	if got := dhSnapshot(t, r); got != want {
		t.Fatalf("rows %+v, want %+v", got, want)
	}
}

// TestAnotherOwnersDeleteWithHistoryTakesOnlyTheirOwn: declOther, deleting
// THEIR dhOld from the page, leaves owner 1's officer of the same id.
func TestAnotherOwnersDeleteWithHistoryTakesOnlyTheirOwn(t *testing.T) {
	r := dhRig(t, declRigOpts{})
	if rec := r.page(t, declOther, http.MethodPost, "/officers/"+dhOld+"/delete", dhForm(dhOld)); rec.Code != http.StatusSeeOther {
		t.Fatalf("declOther's delete: %d\n%.1500s", rec.Code, rec.Body.String())
	}
	want := dhSeeded
	want.otherItems, want.otherDef = 0, 0
	if got := dhSnapshot(t, r); got != want {
		t.Fatalf("rows %+v, want %+v", got, want)
	}
}

// TestWithoutTheHistoryFlagTheDeleteIsUnchanged: the API's plain DELETE (and
// ?with_history=false) still refuses an officer with items, 409, and the
// page's plain Delete still refuses a def with no runtime; nothing changes.
func TestWithoutTheHistoryFlagTheDeleteIsUnchanged(t *testing.T) {
	r := dhRig(t, declRigOpts{})
	for _, path := range []string{"/api/officers/defs/" + dhOld, "/api/officers/defs/" + dhOld + "?with_history=false"} {
		rec := r.hook(t, http.MethodDelete, path, "")
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "officer_items") {
			t.Errorf("%s: %d %s, want today's 409 naming officer_items", path, rec.Code, rec.Body.String())
		}
	}
	form := dhForm(dhOld)
	form.Del("with_history")
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+dhOld+"/delete", form); rec.Code != http.StatusConflict {
		t.Errorf("the page's plain delete of a def with no runtime: %d, want today's 409", rec.Code)
	}
	if got := dhSnapshot(t, r); got != dhSeeded {
		t.Fatalf("rows changed: %+v", got)
	}
}

// TestDeleteWithHistoryTakesItsTypeOnlyWhenAskedAndUnshared: with with_type,
// a retired officer alone on its type takes the type; on a type another
// officer names, the type stays. Without it, a type alone stays too.
func TestDeleteWithHistoryTakesItsTypeOnlyWhenAskedAndUnshared(t *testing.T) {
	r := dhRig(t, declRigOpts{})
	sys := authz.System(context.Background())
	if err := r.store.PutType(sys, 1, builtin.Type{Key: "solo", Charter: "Keep the ledger tidy."}); err != nil {
		t.Fatal(err)
	}
	if err := r.store.PutDef(sys, 1, builtin.Def{Officer: "solo:retired", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	// Shared type, asked: dhOld goes, "scout" stays (dhKept names it).
	form := dhForm(dhOld)
	form.Set("with_type", "1")
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+dhOld+"/delete", form); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete %s: %d", dhOld, rec.Code)
	}
	if got := dhSnapshot(t, r); got.scoutType != 1 || got.oldDef != 0 || got.solo != 1 {
		t.Fatalf("after a with_type delete on a shared type: %+v; want scout and solo kept", got)
	}
	// Alone on its type, asked: the type goes too.
	form = dhForm("solo:retired")
	form.Set("with_type", "1")
	if rec := r.page(t, 1, http.MethodPost, "/officers/solo:retired/delete", form); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete solo:retired: %d", rec.Code)
	}
	if got := dhSnapshot(t, r); got.solo != 0 || got.scoutType != 1 {
		t.Fatalf("after a with_type delete alone on its type: %+v; want solo gone, scout kept", got)
	}
	// Alone on its type, NOT asked: dhKept goes, "scout" (now alone) stays.
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+dhKept+"/delete", dhForm(dhKept)); rec.Code != http.StatusSeeOther {
		t.Fatalf("delete %s: %d", dhKept, rec.Code)
	}
	if got := dhSnapshot(t, r); got.scoutType != 1 || got.keptDef != 0 {
		t.Fatalf("after a delete without with_type: %+v; want scout kept", got)
	}
}
