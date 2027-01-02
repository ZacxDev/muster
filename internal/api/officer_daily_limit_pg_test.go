package api

import (
	"context"
	"database/sql"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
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
	body := `{"policy":{"starter_prompts":` + tStartersJSON + `},"id":"` + declID + `","charter":"c","runtime":"host","host":"` + hostOffHost + `","repo":"` + hostOffRepo + `"}`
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

// stalePage is declRig.page on a STALE sign-in (older than stepup.Window).
func (r *declRig) stalePage(t *testing.T, uid int64, method, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Host = "muster.test"
	req.Header.Set("Cookie", staleCookieFor(r.s))
	req.Header.Set("Origin", "http://muster.test")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set(pageUserHeader, strconv.FormatInt(uid, 10))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	return rec
}

// TestRaisingTheDailyLimitNeedsAFreshSignIn: declared $10, set to $4.25. On a
// STALE sign-in, lowering it to $3.10 is saved; raising it to $7.60, setting
// 0 (no limit) and clearing it (back to the declared $10) are each refused
// 403 with the step-up header, on the officer's own page, in plain words,
// and store nothing. On a fresh sign-in the raise to $7.60 is saved. The page
// draws the confirm dialog, marks Clear (a raise from $7.60 to $10) as a
// step-up form, and gives the amount form today's limit to compare against.
func TestRaisingTheDailyLimitNeedsAFreshSignIn(t *testing.T) {
	r := rdRig(t)
	path := "/officers/" + rdA + "/daily-limit"
	if rec := r.page(t, 1, http.MethodPost, path, url.Values{"daily_usd": {"4.25"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("seed $4.25: %d", rec.Code)
	}
	if rec := r.stalePage(t, 1, http.MethodPost, path, url.Values{"daily_usd": {"3.10"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("a stale LOWER to $3.10: %d, want 303 (lowering needs no fresh sign-in)\n%.1500s", rec.Code, rec.Body.String())
	}
	if got := storedLimit(t, r, rdA); got != "3.1" {
		t.Fatalf("the stale lower stored %s, want 3.1", got)
	}
	for name, form := range map[string]url.Values{
		"raise to $7.60": {"daily_usd": {"7.60"}},
		"no limit (0)":   {"daily_usd": {"0"}},
		"clear to $10":   {"clear": {"1"}},
	} {
		rec := r.stalePage(t, 1, http.MethodPost, path, form)
		body := rec.Body.String()
		if rec.Code != http.StatusForbidden || rec.Header().Get("X-Muster-Step-Up") != "required" {
			t.Errorf("a stale %s: %d (step-up header %q), want 403 asking for a fresh sign-in", name, rec.Code, rec.Header().Get("X-Muster-Step-Up"))
		}
		if !strings.Contains(body, html.EscapeString(DailyLimitStepUp)) || !strings.Contains(body, `id="officer-daily-limit"`) {
			t.Errorf("a stale %s is not refused on the officer's page in plain words:\n%.1500s", name, body)
		}
		if got := storedLimit(t, r, rdA); got != "3.1" {
			t.Fatalf("a refused stale %s stored %s", name, got)
		}
	}
	if rec := r.page(t, 1, http.MethodPost, path, url.Values{"daily_usd": {"7.60"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("a fresh raise to $7.60: %d", rec.Code)
	}
	if got := storedLimit(t, r, rdA); got != "7.6" {
		t.Fatalf("the fresh raise stored %s, want 7.6", got)
	}
	page := r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String()
	clear := regexp.MustCompile(`<form[^>]*data-daily-limit-clear[^>]*>`).FindString(page)
	amount := regexp.MustCompile(`<form[^>]*data-daily-limit-form[^>]*>`).FindString(page)
	if !strings.Contains(page, "musterStepUp") || !strings.Contains(clear, "data-step-up-form") || !strings.Contains(amount, `data-daily-limit-now="7.6"`) {
		t.Errorf("the page lacks the dialog, a step-up Clear or the amount form's current limit:\nclear %q\namount %q", clear, amount)
	}
}

// TestAStoppedOfficerShowsItsStoredLimit: an officer that is not running
// (a pod officer on a server with no pods) still says the limit stored on
// its page — never "No daily limit" because nothing runs.
func TestAStoppedOfficerShowsItsStoredLimit(t *testing.T) {
	r := newPageRig(t, declRigOpts{})
	if rec := r.hook(t, http.MethodPost, "/api/officers/declared", `{"policy":{"starter_prompts":`+tStartersJSON+`},"id":"`+declID+`","charter":"c","runtime":"pod","mode":"shadow"}`); rec.Code != http.StatusCreated {
		t.Fatalf("declare: %d %s", rec.Code, rec.Body.String())
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE officer_defs SET daily_limit_usd = 6.40 WHERE owner_id = 1 AND officer = $1`, declID)
	page := r.page(t, 1, http.MethodGet, "/officers/"+declID, nil).Body.String()
	if !strings.Contains(page, `id="officer-reason"`) {
		t.Fatalf("control: the officer runs (no Not running line)")
	}
	sec := regexp.MustCompile(`(?s)<details[^>]*id="officer-daily-limit".*?</p>`).FindString(page)
	if !strings.Contains(sec, `data-daily-limit="6.4"`) || !strings.Contains(sec, "Daily limit: $6.40") {
		t.Fatalf("a stopped officer's limit line does not say its stored $6.40:\n%s", sec)
	}
}
