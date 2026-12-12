package api

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// DELETING A RETIRED OFFICER WITH ITS HISTORY (officer_delete_history.go,
// builtin.DeleteDefWithHistory), through the real server and store.
//
// The fixtures are pairwise distinct: owner 1's retired officer (dhOld) and a
// second retired officer of theirs on the SAME type (dhKept), and declOther's
// officer of the SAME id as dhOld — so a delete that ignores the officer, the
// owner or the type is seen. Every subject key is distinct too.
//
// 🔴 THIS FILE USES ONLY LITERALS AND IDENTIFIERS THAT EXIST ON main, so it
// compiles there and its first test is shown RED on the pre-change code.

const (
	dhOld  = "scout:retired"
	dhKept = "scout:archived"
)

// dhRig is a page rig (no MUSTER_OFFICERS roster: nothing names the
// officers) with type "scout" for owner 1 and declOther, dhOld and dhKept
// switched off for owner 1, and dhOld switched off for declOther. Each has
// finished items (dhOld: 3, dhKept: 2, declOther's dhOld: 1), and dhOld and
// dhKept a cap raise and a usage row.
func dhRig(t *testing.T, o declRigOpts) *declRig {
	t.Helper()
	r := newPageRig(t, o)
	sys := authz.System(context.Background())
	for _, owner := range []int64{1, declOther} {
		if err := r.store.PutType(sys, owner, builtin.Type{Key: "scout", Name: "", Charter: "Watch the old queue; never post."}); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []struct {
		owner int64
		id    string
	}{{1, dhOld}, {1, dhKept}, {declOther, dhOld}} {
		if err := r.store.PutDef(sys, d.owner, builtin.Def{Officer: d.id, Enabled: false}); err != nil {
			t.Fatal(err)
		}
	}
	dsn := dbtest.DSN(t)
	for _, it := range []struct {
		owner            int64
		id, subj, status string
	}{
		{1, dhOld, "old-alpha", "done"}, {1, dhOld, "old-bravo", "done"}, {1, dhOld, "old-charlie", "escalated"},
		{1, dhKept, "kept-delta", "done"}, {1, dhKept, "kept-echo", "done"},
		{declOther, dhOld, "other-foxtrot", "done"},
	} {
		outcome := "done"
		if it.status == "escalated" {
			outcome = "escalated"
		}
		dbtest.OwnerExec(t, dsn, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, outcome, summary)
			VALUES ($1, $2, 'scan', $3, $4, $5, 'finished')`, it.owner, it.id, it.subj, it.status, outcome)
	}
	for _, id := range []string{dhOld, dhKept} {
		dbtest.OwnerExec(t, dsn, `INSERT INTO officer_cap_raises (owner_id, officer, day, daily_usd, raised_at) VALUES (1, $1, current_date, 7.5, now())`, id)
		dbtest.OwnerExec(t, dsn, `INSERT INTO officer_llm_usage (owner_id, officer, instance, day, requests, cost_usd) VALUES (1, $1, 1, current_date, 4, 0.37)`, id)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM officer_cap_raises WHERE officer IN ('scout:retired', 'scout:archived', 'solo:retired')`,
			`DELETE FROM officer_llm_usage WHERE officer IN ('scout:retired', 'scout:archived', 'solo:retired')`,
			`DELETE FROM audit_log WHERE object IN ('officer_def:scout:retired', 'officer_def:scout:archived', 'officer_def:solo:retired')`,
		} {
			dbtest.OwnerExec(t, dsn, q)
		}
	})
	return r
}

// dhCount is how many rows table has for owner's officer (any table with
// owner_id and officer columns), read as the system.
func dhCount(t *testing.T, r *declRig, table string, owner int64, officer string) int {
	t.Helper()
	var n int
	if err := r.f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM `+table+` WHERE owner_id = $1 AND officer = $2`, owner, officer).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// dhRows is owner 1's and declOther's row counts that every test checks, in
// one comparable value.
type dhRows struct {
	oldItems, oldDef, oldCap, oldUsage    int
	keptItems, keptDef, keptCap, keptUse  int
	otherItems, otherDef, scoutType, solo int
}

func dhSnapshot(t *testing.T, r *declRig) dhRows {
	t.Helper()
	var types, solo int
	sys := authz.System(context.Background())
	if err := r.f.pool.QueryRow(sys, `SELECT count(*) FROM officer_types WHERE owner_id = 1 AND key = 'scout'`).Scan(&types); err != nil {
		t.Fatal(err)
	}
	if err := r.f.pool.QueryRow(sys, `SELECT count(*) FROM officer_types WHERE owner_id = 1 AND key = 'solo'`).Scan(&solo); err != nil {
		t.Fatal(err)
	}
	return dhRows{
		oldItems: dhCount(t, r, "officer_items", 1, dhOld), oldDef: dhCount(t, r, "officer_defs", 1, dhOld),
		oldCap: dhCount(t, r, "officer_cap_raises", 1, dhOld), oldUsage: dhCount(t, r, "officer_llm_usage", 1, dhOld),
		keptItems: dhCount(t, r, "officer_items", 1, dhKept), keptDef: dhCount(t, r, "officer_defs", 1, dhKept),
		keptCap: dhCount(t, r, "officer_cap_raises", 1, dhKept), keptUse: dhCount(t, r, "officer_llm_usage", 1, dhKept),
		otherItems: dhCount(t, r, "officer_items", declOther, dhOld), otherDef: dhCount(t, r, "officer_defs", declOther, dhOld),
		scoutType: types, solo: solo,
	}
}

// dhSeeded is dhRig's rows before any delete.
var dhSeeded = dhRows{oldItems: 3, oldDef: 1, oldCap: 1, oldUsage: 1, keptItems: 2, keptDef: 1, keptCap: 1, keptUse: 1, otherItems: 1, otherDef: 1, scoutType: 1}

// dhForm is the page's "Delete, including its history" for owner 1's id,
// confirmed with its name as the page shows it.
func dhForm(id string) url.Values {
	return url.Values{"with_history": {"1"}, "confirm": {ui.OfficerPlainName("", id)}}
}

// TestARetiredOfficerIsDeletedWithItsHistoryAndNothingElse: owner 1's
// retired dhOld, deleted from its page on a fresh sign-in with
// with_history=1, takes its 3 items, its cap raise and its def — and leaves
// its spending record, owner 1's other retired officer on the same type (its
// 2 items, its cap raise, its def), the type both name, and declOther's
// officer of the SAME id with its item. The delete is in audit_log, once.
// RED on main: the page's Delete refused a def with no runtime (409) and
// erased nothing.
func TestARetiredOfficerIsDeletedWithItsHistoryAndNothingElse(t *testing.T) {
	r := dhRig(t, declRigOpts{})
	if got := dhSnapshot(t, r); got != dhSeeded {
		t.Fatalf("control: the seeded rows are %+v, want %+v", got, dhSeeded)
	}
	page := r.page(t, 1, http.MethodGet, "/officers/"+dhOld, nil).Body.String()
	sec := regexp.MustCompile(`(?s)<details[^>]*id="officer-delete-history".*?</details>`).FindString(page)
	if !strings.Contains(sec, `data-history-items="3"`) || !strings.Contains(sec, "3 past items") || !strings.Contains(sec, "cannot be undone") ||
		!regexp.MustCompile(`<form[^>]*data-history-delete-form[^>]*data-step-up-form`).MatchString(sec) || !strings.Contains(page, "musterStepUp") {
		t.Fatalf("the page does not offer the delete with its 3 past items, a step-up form and the dialog:\n%s", sec)
	}
	rec := r.page(t, 1, http.MethodPost, "/officers/"+dhOld+"/delete", dhForm(dhOld))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/officers?notice=deleted" {
		t.Fatalf("the delete: %d %q\n%.1500s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	want := dhSeeded
	want.oldItems, want.oldDef, want.oldCap = 0, 0, 0
	if got := dhSnapshot(t, r); got != want {
		t.Fatalf("after the delete the rows are %+v, want %+v", got, want)
	}
	var audits int
	var action string
	if err := r.f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*), coalesce(max(action), '') FROM audit_log
		WHERE user_id = 1 AND object = 'officer_def:scout:retired'`).Scan(&audits, &action); err != nil {
		t.Fatal(err)
	}
	if audits != 1 || action != "officer.delete.history" {
		t.Errorf("audit_log: %d row(s), action %q; want one officer.delete.history", audits, action)
	}
	if rec := r.page(t, 1, http.MethodGet, "/officers/"+dhOld, nil); rec.Code != http.StatusNotFound {
		t.Errorf("its page after the delete: %d, want 404", rec.Code)
	}
}
