package api

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/errlog"
)

// The error-report intake (error_reports.go): its one door, its checks and
// its admin page.

// intakeRig is the real route set with an error-report key, a full key and a
// bar-summary key of user 1, over a MemIntake.
func intakeRig(t *testing.T) (h http.Handler, s *Server, intake *errlog.MemIntake, report, full, summary string) {
	t.Helper()
	f := newScopedTokens()
	report, full, summary = f.addScoped(t, 1, apitokens.ScopeErrorReport), f.addScoped(t, 1, apitokens.ScopeFull), f.addScoped(t, 1, apitokens.ScopeSummary)
	intake = &errlog.MemIntake{}
	s = New(nil, AuthConfig{HookToken: tokTestHook}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{APITokens: f, Users: stubUsers{}, ErrorIntake: intake})
	mux := http.NewServeMux()
	s.registerAll(mux)
	return mux, s, intake, report, full, summary
}

// aReport is one valid report from install id, its message carrying a token
// and a path the intake must not keep.
func aReport(install, version string) string {
	b, _ := json.Marshal(errlog.Batch{Format: errlog.ReportFormat, InstallID: install, Version: version, SentAt: time.Now(),
		Errors: []errlog.ReportedError{{Fingerprint: "0123456789abcdef", Source: errlog.SourceServer, Kind: "http.500",
			Location: "GET /x/{id}", Message: "open /srv/project/notes.txt: token=" + "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789",
			Count: 3, FirstSeen: time.Date(2000, 1, 2, 3, 4, 5, 0, time.UTC), LastSeen: time.Date(2000, 1, 2, 4, 4, 5, 0, time.UTC), Version: version}}})
	return string(b)
}

func intakePost(h http.Handler, tok, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, apiErrorReportsPath, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

const (
	installA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	installB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// TestOnlyAnErrorReportKeyReachesTheIntake: a full key and a bar-summary key
// are refused 403 with nothing stored; the error-report key is taken (202)
// and its error stored REDACTED and NORMALISED; that key reaches nothing
// else. Red with the intake's route left out of explicitScopeRoutes
// (mutation-checked: a full key is then admitted).
func TestOnlyAnErrorReportKeyReachesTheIntake(t *testing.T) {
	h, _, intake, report, full, summary := intakeRig(t)
	for name, tok := range map[string]string{"full": full, "summary": summary} {
		rec := intakePost(h, tok, aReport(installA, "v1"))
		if rec.Code != http.StatusForbidden {
			t.Errorf("a %s key answered %d: %s", name, rec.Code, rec.Body.String())
		}
	}
	if rows, _ := intake.Rows(t.Context(), time.Time{}); len(rows) != 0 {
		t.Fatalf("a refused key stored %d rows", len(rows))
	}
	rec := intakePost(h, report, aReport(installA, "v1"))
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"kept":1`) {
		t.Fatalf("POSITIVE CONTROL: the error-report key answered %d: %s", rec.Code, rec.Body.String())
	}
	rows, _ := intake.Rows(t.Context(), time.Time{})
	if len(rows) != 1 {
		t.Fatalf("%d rows", len(rows))
	}
	if m := rows[0].Message; strings.Contains(m, "AbCdEf") || strings.Contains(m, "project/notes") || m != "open <path>: <x>" {
		t.Errorf("stored message %q", m)
	}
	if code, _ := bearerReach(h, http.MethodGet, "/api/tasks", report); code != http.StatusForbidden {
		t.Errorf("the error-report key reached GET /api/tasks: %d", code)
	}
}

// TestTheIntakeRefusesABadReport: not JSON, the wrong format, a bad install
// id, too many errors, too large a body; and past the per-install burst, 429.
func TestTheIntakeRefusesABadReport(t *testing.T) {
	h, _, _, report, _, _ := intakeRig(t)
	many := errlog.Batch{Format: errlog.ReportFormat, InstallID: installA}
	for range errlog.ReportBatchMax + 1 {
		many.Errors = append(many.Errors, errlog.ReportedError{Fingerprint: "0123456789abcdef", Source: "server", Kind: "x"})
	}
	mb, _ := json.Marshal(many)
	for name, c := range map[string]struct {
		body string
		want int
	}{
		"not json":       {"{", http.StatusBadRequest},
		"wrong format":   {strings.Replace(aReport(installA, "v1"), errlog.ReportFormat, "other/1", 1), http.StatusBadRequest},
		"bad install id": {aReport("not-an-id", "v1"), http.StatusBadRequest},
		"too many":       {string(mb), http.StatusBadRequest},
		"too large":      {`{"format":"` + strings.Repeat("x", errlog.ReportMaxBody) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		if rec := intakePost(h, report, c.body); rec.Code != c.want {
			t.Errorf("%s: %d, want %d (%s)", name, rec.Code, c.want, rec.Body.String())
		}
	}
	limited := false
	for range errorReportBurst + 1 {
		if intakePost(h, report, aReport(installB, "v1")).Code == http.StatusTooManyRequests {
			limited = true
		}
	}
	if !limited {
		t.Error("no 429 past the per-install burst")
	}
}

// TestTheIntakePageSaysHowManyInstallsHitAnError: two installs on v2 and one
// on v1 report the same error; the page's line says "2 installs hit this on
// v2", and its details list each version's installs. A re-sent report is the
// same row (its count replaced, never added).
func TestTheIntakePageSaysHowManyInstallsHitAnError(t *testing.T) {
	h, s, intake, report, _, _ := intakeRig(t)
	const installC = "cccccccccccccccccccccccccccccccc"
	for _, r := range []struct{ install, version string }{{installA, "v1"}, {installB, "v2"}, {installC, "v2"}, {installC, "v2"}} {
		if rec := intakePost(h, report, aReport(r.install, r.version)); rec.Code != http.StatusAccepted {
			t.Fatalf("%s: %d", r.install, rec.Code)
		}
	}
	gs := errlog.GroupIntake(must(intake.Rows(t.Context(), time.Time{})))
	if len(gs) != 1 || gs[0].Installs != 3 || gs[0].Count != 9 {
		t.Fatalf("groups %+v (want one: 3 installs, 9 errors — the re-sent report counted once)", gs)
	}
	s.now = func() time.Time { return time.Date(2000, 1, 3, 0, 0, 0, 0, time.UTC) }
	page := pageAs(t, s.handleErrorReportsPage, errorReportsAdminPath, authz.RoleAdmin)
	for _, want := range []string{`data-installs="3"`, `data-report-version="v2" data-installs="2"`, `data-report-version="v1" data-installs="1"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if !strings.Contains(page, "hit this on v") {
		t.Errorf("the page has no installs line:\n%.3000s", page)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// TestAFullIntakeAnswers507: a report whose new rows find no room is answered
// 507 (not delivered, so the reporter sends it again), its existing rows still
// updated; the CONTROL, a report with room, is 202.
func TestAFullIntakeAnswers507(t *testing.T) {
	h, _, intake, report, _, _ := intakeRig(t)
	for i := range errlog.IntakeInstallRows {
		b, _ := json.Marshal(errlog.Batch{Format: errlog.ReportFormat, InstallID: installA, Errors: []errlog.ReportedError{{
			Fingerprint: fmt.Sprintf("%016x", i), Source: errlog.SourceServer, Kind: "k", Count: 1}}})
		if i < 3 {
			if rec := intakePost(h, report, string(b)); rec.Code != http.StatusAccepted {
				t.Fatalf("CONTROL: a report with room answered %d", rec.Code)
			}
			continue
		}
		// Fill the install's share directly (the per-install rate would refuse
		// a thousand posts).
		var rep errlog.Batch
		_ = json.Unmarshal(b, &rep)
		if _, err := intake.Take(t.Context(), rep, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(errlog.Batch{Format: errlog.ReportFormat, InstallID: installA, Errors: []errlog.ReportedError{
		{Fingerprint: fmt.Sprintf("%016x", 0), Source: errlog.SourceServer, Kind: "k", Count: 7},
		{Fingerprint: "ffffffffffffffff", Source: errlog.SourceServer, Kind: "k", Count: 1}}})
	rec := intakePost(h, report, string(b))
	if rec.Code != http.StatusInsufficientStorage || !strings.Contains(rec.Body.String(), `"kept":1`) {
		t.Errorf("a full install's report answered %d: %s", rec.Code, rec.Body.String())
	}
}

// TestOnlyAnAdminMintsAnErrorReportKey: a member is not offered the scope and
// is refused it (the store never asked); an admin is offered it.
func TestOnlyAnAdminMintsAnErrorReportKey(t *testing.T) {
	var got []string
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Users: stubUsers{}, APITokens: mintScopeTokens{Store: newFakeAPITokens(), got: &got}})
	choice := `value="` + apitokens.ScopeErrorReport + `"`
	if page := pageAs(t, s.handleAccountTokens, accountTokensPath, authz.RoleMember); strings.Contains(page, choice) {
		t.Error("a member is offered the error-report scope")
	}
	if page := pageAs(t, s.handleAccountTokens, accountTokensPath, authz.RoleAdmin); !strings.Contains(page, choice) {
		t.Error("CONTROL: an admin is not offered the error-report scope")
	}
	mint := func(role authz.Role) int {
		r := httptest.NewRequest(http.MethodPost, accountTokensPath, strings.NewReader("name=k&scope="+apitokens.ScopeErrorReport)).WithContext(asRole(role))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.handleAccountTokenCreate(w, r)
		return w.Code
	}
	if code := mint(authz.RoleMember); code != http.StatusForbidden || len(got) != 0 {
		t.Errorf("a member's mint answered %d, the store asked %v", code, got)
	}
	if code := mint(authz.RoleAdmin); code >= 400 || len(got) != 1 || got[0] != apitokens.ScopeErrorReport {
		t.Errorf("CONTROL: an admin's mint answered %d, the store asked %v", code, got)
	}
}
