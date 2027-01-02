package api

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/plugins"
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

// TestTheWorkReportGroupsByTheOneRepositoryRule: the page's sections and the
// rows' `repository` come from focus.RepoOf, so a session with no github_repo
// and no repo is NOT "Other" when its pull requests name a repository: it
// groups under it — with an agent of that repository, case-insensitively.
// Pull requests naming two repositories once each, in a row built without
// their order, tie and fall to the first name (the report lists them in name
// order). A working directory alone names none (a worktree or home folder is
// not a repository): Other.
func TestTheWorkReportGroupsByTheOneRepositoryRule(t *testing.T) {
	str := func(v string) *string { return &v }
	rep := fleetReport{Sessions: []fleetSession{
		{ID: "agent:3", Name: "Folder-only agent", State: "active",
			FirstSeen: "2000-01-02T08:00:00Z", LastSeen: "2000-01-02T09:00:00Z"},
		{ID: "mirror:prs", Name: "PR window", State: "ended", PRs: []string{"acme/sprocket#4", "Acme/Sprocket#9"},
			FirstSeen: "2000-01-02T06:00:00Z", LastSeen: "2000-01-02T08:00:00Z"},
		{ID: "agent:4", Name: "Sprocket agent", Repo: str("ACME/sprocket"), State: "ended",
			FirstSeen: "2000-01-02T05:00:00Z", LastSeen: "2000-01-02T07:00:00Z"},
		{ID: "mirror:mixed", Name: "Mixed PRs", State: "ended", PRs: []string{"acme/one#1", "acme/two#2"},
			FirstSeen: "2000-01-02T01:00:00Z", LastSeen: "2000-01-02T02:00:00Z"},
	}}
	v := fleetReportPageView(rep, ui.FleetReportView{})
	var got []string
	for _, r := range v.Repos {
		var names []string
		for _, c := range r.Sessions {
			names = append(names, c.Name)
		}
		got = append(got, r.Key+"="+r.Name+": "+strings.Join(names, ", "))
	}
	want := "acme/sprocket=acme/sprocket: PR window, Sprocket agent | acme/one=acme/one: Mixed PRs | =Other: Folder-only agent"
	if strings.Join(got, " | ") != want {
		t.Fatalf("sections\n  %q\nwant\n  %q", strings.Join(got, " | "), want)
	}
}

// TestTheWorkReportPageGroupsTheReportByRepository: the page's view of a
// report is one section per REPOSITORY, not per checkout folder — a window
// in a worktree (folder "gizmo-fix-export") and the main checkout (folder
// "gizmo"), both of whose origins name acme/gizmo, fold into one acme/gizmo
// section together with an agent whose repo is Acme/Gizmo; a window whose
// host named no GitHub repository and that has no pull requests sits in a
// plain folder ("2026", "home"), which is no repository: it goes to "Other",
// last, with a session that has neither — no section headed by a folder. The section holding a waiting session comes
// first. Each card keeps where it ran (the window's place, else its host),
// its state, its pull requests in words and its current focus.
func TestTheWorkReportPageGroupsTheReportByRepository(t *testing.T) {
	str := func(v string) *string { return &v }
	rep := fleetReport{Coverage: fleetCoverage{Omitted: 3, Gaps: []string{"a gap"}}, Sessions: []fleetSession{
		{ID: "mirror:wt", Name: "Worktree one", Host: "hostbeta", Repo: str("gizmo-fix-export"), GitHubRepo: str("acme/gizmo"),
			State: "active", FirstSeen: "2000-01-02T08:00:00Z", LastSeen: "2000-01-02T09:00:00Z",
			Current: &fleetCurrentFocus{Title: "Fixing the export", Description: "Two sentences. About the export.", At: "2000-01-02T08:30:00Z"},
			Focus:   []fleetFocus{{Title: "Reading the export code"}, {Title: "Fixing the export"}}},
		{ID: "mirror:loose", Name: "Loose one", Repo: str("home"), State: "ended", FirstSeen: "2000-01-02T06:00:00Z", LastSeen: "2000-01-02T08:30:00Z"},
		{ID: "mirror:old", Name: "Old host one", Repo: str("2026"), State: "waiting",
			FirstSeen: "2000-01-01T01:00:00Z", LastSeen: "2000-01-01T02:00:00Z"},
		{ID: "agent:7", Name: "Agent one", Repo: str("Acme/Gizmo"), State: "ended",
			FirstSeen: "2000-01-01T03:00:00Z", LastSeen: "2000-01-01T04:00:00Z"},
		{ID: "mirror:main", Name: "Main checkout one", Host: "hostalpha", Where: "work:2 @ hostalpha", Repo: str("gizmo"),
			GitHubRepo: str("acme/gizmo"), State: "waiting", FirstSeen: "2000-01-01T00:00:00Z", LastSeen: "2000-01-01T00:30:00Z",
			PRs: []string{"acme/gizmo#12", "not-a-ref"}},
	}}
	v := fleetReportPageView(rep, ui.FleetReportView{})
	var got []string
	for _, r := range v.Repos {
		var names []string
		for _, c := range r.Sessions {
			names = append(names, c.Name+"/"+c.State+"@"+c.Where)
		}
		got = append(got, r.Key+"="+r.Name+": "+strings.Join(names, ", "))
	}
	want := strings.Join([]string{
		"acme/gizmo=acme/gizmo: Main checkout one/waiting@work:2 @ hostalpha, Worktree one/active@hostbeta, Agent one/ended@",
		"=Other: Old host one/waiting@, Loose one/ended@",
	}, " | ")
	if strings.Join(got, " | ") != want {
		t.Fatalf("sections\n  %q\nwant\n  %q", strings.Join(got, " | "), want)
	}
	m := v.Repos[0].Sessions[0]
	if strings.Join(m.PRs, "; ") != "Pull request #12 in acme/gizmo; not-a-ref" || m.Current != nil {
		t.Fatalf("the main checkout's card %+v", m)
	}
	w := v.Repos[0].Sessions[1]
	if w.Current == nil || w.Current.Title != "Fixing the export" || w.Current.Description != "Two sentences. About the export." ||
		!w.Current.At.Equal(time.Date(2000, 1, 2, 8, 30, 0, 0, time.UTC)) ||
		strings.Join(w.Worked, "; ") != "Reading the export code; Fixing the export" || w.Last.Hour() != 9 {
		t.Fatalf("the worktree's card %+v (current %+v)", w, w.Current)
	}
	if v.Count != 5 || v.Omitted != 3 || len(v.Gaps) != 1 {
		t.Fatalf("coverage %d %d %v", v.Count, v.Omitted, v.Gaps)
	}
}

// TestTheWorkReportWeighsTheWindowsPullRequests: the report's `repository`
// (the tool's and the owner's reads, and so the page's sections) is the
// repository most of the session's pull requests in the window target, ahead
// of the checkout its window sits in; a tie goes to the checkout's repository
// when it is one of the tied, else to the newest pull request's (the
// collector's newest-first order, not the names'); with no pull requests the
// window's GitHub repository, else none — a plain folder ("home") is no
// repository: no `repository`, the page's Other section, last, and no section
// headed by the folder. Every <owner>/<name> comes out
// in ONE spelling — an agent's Example-Org/Report-Builder and a window's
// example-org/report-builder are both example-org/report-builder.
//
// Red before: the hub window was example-org/infra-hub, the tie windows
// were their checkouts' or none (a list naming two repositories named
// none), and the agent's row kept its capitals. Red at the commit before the
// plain-folder rule: mirror:folder was "home", and its section was "home".
func TestTheWorkReportWeighsTheWindowsPullRequests(t *testing.T) {
	at := time.Date(2000, 1, 2, 3, 0, 0, 0, time.UTC)
	fact := func(id, gh, repo string, prs, newest []string) fleetFact {
		sub, err := focus.ParseSubject(id)
		if err != nil {
			t.Fatal(err)
		}
		return fleetFact{Subject: sub, Name: id, State: "ended", FirstAt: at, LastAt: at, GitHubRepo: gh, Repo: repo,
			PRs: prs, PRRepos: newest}
	}
	c := fleetCollected{Facts: []fleetFact{
		fact("mirror:hub", "example-org/infra-hub", "infra-hub",
			[]string{"example-org/billing#3", "example-org/billing#7", "example-org/ledger-api#5"},
			[]string{"example-org/ledger-api", "example-org/billing", "example-org/billing"}),
		fact("mirror:tie-checkout", "example-org/ledger-api", "ledger-api",
			[]string{"example-org/ledger-api#2", "example-org/report-builder#9"},
			[]string{"example-org/report-builder", "example-org/ledger-api"}),
		fact("mirror:tie-newest", "", "scratch-folder",
			[]string{"example-org/alpha-tool#1", "example-org/zeta-tool#4"},
			[]string{"example-org/zeta-tool", "example-org/alpha-tool"}),
		fact("mirror:no-prs", "example-org/report-builder", "report-builder-wt", nil, nil),
		fact("agent:9", "", "Example-Org/Report-Builder", nil, nil),
		fact("mirror:folder", "", "home", nil, nil),
	}}
	out, err := encodeFleetReport(c, fleetWindow{}, nil, at, nil, fleetReportReadMaxBytes, fleetEncodeOpts{Current: true})
	if err != nil {
		t.Fatal(err)
	}
	var rep fleetReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range rep.Sessions {
		r := "<none>"
		if f.Repository != nil {
			r = *f.Repository
		}
		got = append(got, f.ID+"="+r)
	}
	want := strings.Join([]string{
		"mirror:hub=example-org/billing",
		"mirror:tie-checkout=example-org/ledger-api",
		"mirror:tie-newest=example-org/zeta-tool",
		"mirror:no-prs=example-org/report-builder",
		"agent:9=example-org/report-builder",
		"mirror:folder=<none>",
	}, " | ")
	if strings.Join(got, " | ") != want {
		t.Fatalf("repositories\n  %q\nwant\n  %q", strings.Join(got, " | "), want)
	}
	// The page: one section for the two spellings, under the one spelling.
	v := fleetReportPageView(rep, ui.FleetReportView{})
	var sections []string
	for _, r := range v.Repos {
		sections = append(sections, r.Name)
	}
	if strings.Join(sections, ", ") != "example-org/billing, example-org/ledger-api, example-org/zeta-tool, example-org/report-builder, Other" {
		t.Fatalf("sections %q", sections)
	}
}

// windowFocus is memFocus whose WindowHistory answers report.
type windowFocus struct {
	*memFocus
	report focus.WindowReport
}

func (w windowFocus) WindowHistory(context.Context, time.Time, time.Time, int) (focus.WindowReport, error) {
	return w.report, nil
}

// prStoreFake answers SessionPRs from a fixed list (in the store's own name
// order); every other store method is the nil interface's (none is called).
type prStoreFake struct {
	plugins.PRSessionStore
	by map[string][]plugins.PRSession
}

func (f prStoreFake) SessionPRs(_ context.Context, keys []string, _ time.Time) (map[string][]plugins.PRSession, error) {
	out := map[string][]plugins.PRSession{}
	for _, k := range keys {
		out[k] = f.by[k]
	}
	return out, nil
}

// TestTheReportsTieGoesToTheMostRecentlySeenPullRequest: the collector
// orders a session's pull requests for the repository rule by when each was
// last seen (SessionPRs' LastSeen), NOT by the store's name order — so of
// two repositories with one pull request each, the one seen LATER wins, in
// either name order: zeta-tool for the session whose zeta-tool pull request
// is newer, alpha-tool for the one whose alpha-tool pull request is. The
// report still lists each session's pull requests in name order.
//
// Red under a mutant ordering them by name (prReposNewest): both name
// alpha-tool.
func TestTheReportsTieGoesToTheMostRecentlySeenPullRequest(t *testing.T) {
	t0 := time.Date(2000, 1, 2, 3, 0, 0, 0, time.UTC)
	alpha := func(sid string, at time.Time) plugins.PRSession {
		return plugins.PRSession{ClaudeSession: sid, Repo: "example-org/alpha-tool", PR: 1, LastSeen: at}
	}
	zeta := func(sid string, at time.Time) plugins.PRSession {
		return plugins.PRSession{ClaudeSession: sid, Repo: "example-org/zeta-tool", PR: 4, LastSeen: at}
	}
	const zetaNewer, alphaNewer = "5e55a1d0-0000-4000-8000-000000002e7a", "5e55a1d0-0000-4000-8000-0000000a1fa0"
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{
		Focus: windowFocus{memFocus: &memFocus{rows: map[focus.Subject]focus.Focus{}}, report: focus.WindowReport{Subjects: []focus.WindowSubject{
			{Subject: focus.MirrorSubject(zetaNewer), FirstAt: t0, LastAt: t0.Add(2 * time.Hour)},
			{Subject: focus.MirrorSubject(alphaNewer), FirstAt: t0, LastAt: t0.Add(time.Hour)},
		}}},
		PRSessions: prStoreFake{by: map[string][]plugins.PRSession{
			zetaNewer:  {alpha(zetaNewer, t0), zeta(zetaNewer, t0.Add(30*time.Minute))},
			alphaNewer: {alpha(alphaNewer, t0.Add(45*time.Minute)), zeta(alphaNewer, t0.Add(10*time.Minute))},
		}},
	})
	c, err := s.collectFleet(context.Background(), 0, t0, t0.Add(3*time.Hour), focus.MaxWindowSubjects, false)
	if err != nil {
		t.Fatal(err)
	}
	out, err := encodeFleetReport(c, fleetWindow{}, nil, t0.Add(3*time.Hour), nil, fleetReportReadMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	var rep fleetReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range rep.Sessions {
		r := "<none>"
		if f.Repository != nil {
			r = *f.Repository
		}
		got = append(got, f.ID+"="+r+" "+strings.Join(f.PRs, ","))
	}
	want := "mirror:" + zetaNewer + "=example-org/zeta-tool example-org/alpha-tool#1,example-org/zeta-tool#4 | " +
		"mirror:" + alphaNewer + "=example-org/alpha-tool example-org/alpha-tool#1,example-org/zeta-tool#4"
	if strings.Join(got, " | ") != want {
		t.Fatalf("sessions\n  %q\nwant\n  %q", strings.Join(got, " | "), want)
	}
}
