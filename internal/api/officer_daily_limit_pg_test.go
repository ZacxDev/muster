package api

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
)

// AN OFFICER'S DAILY SPENDING LIMIT, EDITED ON ITS PAGE (officer_daily_limit.go;
// officer_defs.daily_limit_usd, 0205), through the real server and store: the
// owner saves one and the page reads it back; a value outside 0-1000 or not a
// number is refused and writes nothing; Clear goes back to the declared value;
// another user's POST is the officer-not-found 404; a host officer is refused
// with a plain reason.

// storedLimit is owner 1's officer id's daily_limit_usd ("NULL" for none).
func storedLimit(t *testing.T, r *declRig, id string) string {
	t.Helper()
	var v sql.NullFloat64
	if err := r.f.pool.QueryRow(authz.System(context.Background()), `SELECT daily_limit_usd FROM officer_defs WHERE owner_id = 1 AND officer = $1`, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if !v.Valid {
		return "NULL"
	}
	return strconv.FormatFloat(v.Float64, 'f', -1, 64)
}

// TestTheDailyLimitIsSavedValidatedAndTheOwnersOwn (b).
func TestTheDailyLimitIsSavedValidatedAndTheOwnersOwn(t *testing.T) {
	r := rdRig(t)
	path := "/officers/" + rdA + "/daily-limit"
	if got := storedLimit(t, r, rdA); got != "NULL" {
		t.Fatalf("control: a fresh def has a limit %s", got)
	}
	// Saved: the page reads it back as today's limit ($4.25: no constant the
	// code writes, and not the declared $10).
	rec := r.page(t, 1, http.MethodPost, path, url.Values{"daily_usd": {"4.25"}})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=limit-saved") {
		t.Fatalf("save: %d %q\n%.1500s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if got := storedLimit(t, r, rdA); got != "4.25" {
		t.Fatalf("stored %s, want 4.25", got)
	}
	page := r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String()
	if !strings.Contains(page, `data-daily-limit="4.25"`) || !strings.Contains(page, "$4.25") {
		t.Errorf("the page does not show the saved limit:\n%.3000s", page)
	}
	// The other officer on the same type keeps its own (declared $10).
	if got := storedLimit(t, r, rdB); got != "NULL" {
		t.Errorf("saving %s's limit wrote %s's: %s", rdA, rdB, got)
	}
	// Refused, each writing nothing.
	for _, bad := range []string{"1000.01", "-1", "abc", "", "NaN", "Inf"} {
		rec := r.page(t, 1, http.MethodPost, path, url.Values{"daily_usd": {bad}})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%q: %d, want 400", bad, rec.Code)
		}
		if got := storedLimit(t, r, rdA); got != "4.25" {
			t.Fatalf("%q was refused but stored %s", bad, got)
		}
	}
	// Another user: the officer-not-found answer, nothing written.
	if rec := r.page(t, declOther, http.MethodPost, path, url.Values{"daily_usd": {"9"}}); rec.Code != http.StatusNotFound {
		t.Errorf("another user's POST: %d, want 404", rec.Code)
	}
	if got := storedLimit(t, r, rdA); got != "4.25" {
		t.Fatalf("another user's POST stored %s", got)
	}
	// 0 is "no limit", kept as 0 (not cleared).
	if rec := r.page(t, 1, http.MethodPost, path, url.Values{"daily_usd": {"0"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("0: %d", rec.Code)
	}
	if got := storedLimit(t, r, rdA); got != "0" {
		t.Fatalf("0 stored %s", got)
	}
	// Clear: back to the declared value.
	if rec := r.page(t, 1, http.MethodPost, path, url.Values{"clear": {"1"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("clear: %d", rec.Code)
	}
	if got := storedLimit(t, r, rdA); got != "NULL" {
		t.Fatalf("clear stored %s, want NULL", got)
	}
}

// TestAHostOfficerHasNoDailyLimitToSet (b): its spend is not booked, so a
// limit would never be reached; the POST is refused in plain words and stores
// nothing.
func TestAHostOfficerHasNoDailyLimitToSet(t *testing.T) {
	r := newPageRig(t, declRigOpts{hosts: []mirror.HostView{spawnableHost(hostOffHost, true)}})
	body := `{"id":"` + declID + `","charter":"c","runtime":"host","host":"` + hostOffHost + `","repo":"` + hostOffRepo + `"}`
	if rec := r.hook(t, http.MethodPost, "/api/officers/declared", body); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	rec := r.page(t, 1, http.MethodPost, "/officers/"+declID+"/daily-limit", url.Values{"daily_usd": {"3"}})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "runs on one of your machines") {
		t.Fatalf("a host officer's limit: %d\n%.2000s", rec.Code, rec.Body.String())
	}
	if got := storedLimit(t, r, declID); got != "NULL" {
		t.Fatalf("the refused limit was stored: %s", got)
	}
}
