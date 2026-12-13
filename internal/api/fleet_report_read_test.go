package api

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE FLEET REPORT WITH NO CHIEF TURN (fleet_report_read.go), without a
// database: the door, the window's refusals and the page's mapping. The
// report's content and its owner scoping are fleet_report_read_pg_test.go's.

// fleetReadServer is a server with session focus on (a store no test here
// reaches: every case below is refused or mapped before a read).
func fleetReadServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Focus: stubFocus{}})
	return s, s.Handler()
}

// TestTheFleetReportRouteTakesOnlyAPersonalToken: no credential and a
// session cookie are 401, the shared hook token is 403 — each the route's
// own sentence, and none reaches the handler (the stub focus store would
// panic if it did).
func TestTheFleetReportRouteTakesOnlyAPersonalToken(t *testing.T) {
	s, h := fleetReadServer(t)
	for _, c := range []struct {
		name string
		hdr  map[string]string
		code int
	}{
		{"no credential", nil, http.StatusUnauthorized},
		{"a session cookie", map[string]string{"Cookie": sessionCookieFor(s)}, http.StatusUnauthorized},
		{"the shared hook token", map[string]string{"Authorization": "Bearer " + testHookToken}, http.StatusForbidden},
		{"the shared hook token as X-Muster-Token", map[string]string{"X-Muster-Token": testHookToken}, http.StatusForbidden},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/fleet-report?since=2000-01-01T00:00:00Z", nil)
		for k, v := range c.hdr {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var body map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != c.code || body["error"] != FleetReportNeedPersonalToken {
			t.Errorf("%s: %d %s; want %d and the route's refusal", c.name, w.Code, w.Body, c.code)
		}
	}
}

// TestTheFleetReportRouteRefusesABadWindow: a personal token's request whose
// window the report would not read is a 400 naming why — a value parseWhen
// cannot read (the ask log's reader), or the tool's window rule — before any
// read.
func TestTheFleetReportRouteRefusesABadWindow(t *testing.T) {
	s, _ := fleetReadServer(t)
	ctx := authz.WithPrincipal(t.Context(), authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaToken})
	for query, want := range map[string]string{
		"":                                       fleetReportQueryBadRequest,
		"?until=2000-01-02T00:00:00Z":            fleetReportQueryBadRequest,
		"?since=yesterday":                       `since: want an RFC 3339 time, a duration ("36h") or days ("7d")`,
		"?since=2000-01-01T00:00:00Z&until=soon": `until: want an RFC 3339 time, a duration ("36h") or days ("7d")`,
		"?since=2000-01-01T00:00:00Z&until=2000-01-05T00:00:01Z": "the window is longer than 4 days",
		"?since=2000-01-02T00:00:00Z&until=2000-01-01T00:00:00Z": "the window is empty: since must be before until",
		"?since=2000-01-02T00:00:00Z&until=2000-01-02T00:00:00Z": "the window is empty: since must be before until",
		"?since=5d":  "the window is longer than 4 days",
		"?since=all": "the window is longer than 4 days",
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/fleet-report"+query, nil).WithContext(ctx)
		w := httptest.NewRecorder()
		s.handleAPIFleetReport(w, req)
		var body map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != http.StatusBadRequest || body["error"] != want {
			t.Errorf("%q: %d %s; want 400 %q", query, w.Code, w.Body, want)
		}
	}
}

// TestATeamPrincipalReadsNoFleetReport: the fleet report is a person's own
// sessions, so a team principal never reads one — the decision the page
// responses, page publish, owner-asks and officer-relay routes made, now ONE
// predicate (ownPersonalToken) all five share.
//
// Two halves, because the team case is reachable only one way each:
//   - the predicate itself, fed a team principal AT THE TOKEN DOOR — a shape
//     authz.WithPrincipal refuses to put on a request (a team never holds a
//     token), so only a direct call can show the team clause decides it;
//   - through the handler, a team ACTING principal on a door that may act as
//     a team (an agent's): refused 403 before the window is read, while the
//     person's own token gets past the guard (the missing window's 400).
func TestATeamPrincipalReadsNoFleetReport(t *testing.T) {
	for _, c := range []struct {
		name string
		p    authz.Principal
		want bool
	}{
		{"the person's own token", authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaToken}, true},
		{"a team at the token door", authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaToken, Team: true}, false},
		{"no user", authz.Principal{UserID: 0, Role: authz.RoleMember, Via: authz.ViaToken}, false},
		{"a session", authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaSession}, false},
		{"the hook token", authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaHook}, false},
	} {
		if got := ownPersonalToken(c.p); got != c.want {
			t.Errorf("ownPersonalToken(%s) = %v; want %v", c.name, got, c.want)
		}
	}

	s, _ := fleetReadServer(t)
	for _, c := range []struct {
		name string
		p    authz.Principal
		code int
	}{
		{"a team acting through an agent", authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaAgent, Team: true}, http.StatusForbidden},
		{"the person's own token", authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaToken}, http.StatusBadRequest},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/fleet-report", nil).WithContext(authz.WithPrincipal(t.Context(), c.p))
		w := httptest.NewRecorder()
		s.handleAPIFleetReport(w, req)
		var body map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != c.code || (c.code == http.StatusForbidden && body["error"] != FleetReportNeedPersonalToken) {
			t.Errorf("%s: %d %s; want %d", c.name, w.Code, w.Body, c.code)
		}
	}
}

// TestTheWorkReportPageRedirectsAnUnknownWindow: a window the picker does not
// offer is sent back to the page's default, never read.
func TestTheWorkReportPageRedirectsAnUnknownWindow(t *testing.T) {
	s, h := fleetReadServer(t)
	req := httptest.NewRequest(http.MethodGet, "/fleet-report?window=500h", nil)
	req.Header.Set("Cookie", sessionCookieFor(s))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/fleet-report" {
		t.Fatalf("%d Location=%q; want 303 to /fleet-report", w.Code, w.Header().Get("Location"))
	}
}

// TestTheWorkReportPageGroupsTheReportByState: the page's view of a report
// is its sessions grouped waiting, working, finished — each group in the
// report's order — with where each ran (the window's place, else its host)
// and its pull requests in words; empty groups are not drawn.
func TestTheWorkReportPageGroupsTheReportByState(t *testing.T) {
	repo := "acme/gizmo"
	rep := fleetReport{Coverage: fleetCoverage{Omitted: 3, Gaps: []string{"a gap"}}, Sessions: []fleetSession{
		{ID: "mirror:e1", Name: "Ended one", Host: "hostbeta", State: "ended", FirstSeen: "2000-01-01T01:00:00Z", LastSeen: "2000-01-01T02:00:00Z"},
		{ID: "mirror:w1", Name: "Waiting one", Host: "hostalpha", Where: "work:2 @ hostalpha", Repo: &repo, State: "waiting",
			FirstSeen: "2000-01-02T01:00:00Z", LastSeen: "2000-01-02T05:00:00Z",
			Focus: []fleetFocus{{Title: "Wiring the gizmo export button"}}, PRs: []string{"acme/gizmo#12", "not-a-ref"}},
		{ID: "mirror:e2", Name: "Older ended one", State: "ended", FirstSeen: "2000-01-01T00:00:00Z", LastSeen: "2000-01-01T00:30:00Z"},
	}}
	v := fleetReportPageView(rep, ui.FleetReportView{})
	var got []string
	for _, g := range v.Groups {
		var names []string
		for _, c := range g.Sessions {
			names = append(names, c.Name+"@"+c.Where)
		}
		got = append(got, g.Key+"/"+g.Heading+": "+strings.Join(names, ", "))
	}
	want := "waiting/Waiting on you: Waiting one@work:2 @ hostalpha | ended/Finished: Ended one@hostbeta, Older ended one@"
	if strings.Join(got, " | ") != want {
		t.Fatalf("groups %q; want %q", strings.Join(got, " | "), want)
	}
	w := v.Groups[0].Sessions[0]
	if w.Project != "acme/gizmo" || len(w.Worked) != 1 || w.Worked[0] != "Wiring the gizmo export button" ||
		strings.Join(w.PRs, "; ") != "Pull request #12 in acme/gizmo; not-a-ref" || w.Last.Hour() != 5 {
		t.Fatalf("the waiting card %+v", w)
	}
	if v.Count != 3 || v.Omitted != 3 || len(v.Gaps) != 1 {
		t.Fatalf("coverage %d %d %v", v.Count, v.Omitted, v.Gaps)
	}
}
