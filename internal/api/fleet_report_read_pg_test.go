package api

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// GET /api/fleet-report (fleet_report_read.go) through the real server
// against a real Postgres, on the fleet report's own fixture
// (fleet_report_pg_test.go): the owner's personal token reads exactly the
// report the chief's fleet_report tool answers — hosts included, unfiltered,
// the chief left out — and another owner's token reads that owner's sessions
// and never the first's.

// fleetReadQuery is a window around the fixture's writes: the last hour to a
// minute from now (the fixture's out-of-window title is three days old).
func fleetReadQuery() (since, until string) {
	now := time.Now().UTC()
	return now.Add(-time.Hour).Format(time.RFC3339), now.Add(time.Minute).Format(time.RFC3339)
}

func (f *frFixture) readFleet(t *testing.T, hdr map[string]string, since, until string) (int, string) {
	t.Helper()
	q := url.Values{"since": {since}, "until": {until}}
	w := f.call(t, http.MethodGet, "/api/fleet-report?"+q.Encode(), nil, hdr)
	return w.Code, w.Body.String()
}

// 🔴 TestTheFleetReportRouteIsTheOwnersOwnToolReport: the owner's token reads
// every session of theirs in the window — the ones the mail door would leave
// out included, hosts named — and not the chief, not the other owner's
// session, title or pull request; its sessions and coverage are the tool's,
// byte for byte, for the same window, but for each session's current focus,
// which only the owner's reads carry. The other owner's token reads their
// own session and nothing of the first owner's. The shared hook token is
// refused 403 and no credential 401.
func TestTheFleetReportRouteIsTheOwnersOwnToolReport(t *testing.T) {
	f := newFleetReportFixture(t)
	since, until := fleetReadQuery()

	code, body := f.readFleet(t, pageBearer(f.token), since, until)
	if code != http.StatusOK {
		t.Fatalf("the owner's token: %d %s", code, body)
	}
	for _, want := range []string{"mirror:" + routeSID, "mirror:" + frEndedSID, frSiblingSID, frOutsideSID, frUnknownSID,
		"agent:" + strconv.FormatInt(f.stopped.ID, 10), frLiveTitle, frEndTitle, `"host":"tower"`, prRepo + "#" + strconv.Itoa(prNumber),
		"host lab-2 has been offline since 2000-01-02T03:04:05Z", `"untrusted"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the owner's report lacks %q: %s", want, body)
		}
	}
	for _, never := range []string{frForeignSID, frForeign, frChiefTitle, frOldTitle, prRepo + "#" + strconv.Itoa(prNumber+1),
		"agent:" + strconv.FormatInt(f.chief.ID, 10)} {
		if strings.Contains(body, never) {
			t.Errorf("the owner's report carries %q: %s", never, body)
		}
	}

	// The same report the chief's tool answers for this window.
	tool := f.srv.AgentToolDispatch(f.asOwner, f.chief)("fleet_report", `{"since":"`+since+`","until":"`+until+`"}`)
	var fromRoute, fromTool struct {
		Window, Coverage, Sessions, Untrusted json.RawMessage
	}
	if err := json.Unmarshal([]byte(body), &fromRoute); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(tool), &fromTool); err != nil {
		t.Fatalf("the tool's answer: %v %s", err, tool)
	}
	// The route's sessions are the tool's plus each one's current focus
	// (fleetEncodeOpts.Current), which the tool leaves out: with that key
	// taken off every route session, the two are equal; the route carries it
	// for at least one session (each fixture session has a stored focus) and
	// the tool for none.
	routeSessions, withCurrent := withoutCurrent(t, fromRoute.Sessions)
	toolSessions, toolCurrent := withoutCurrent(t, fromTool.Sessions)
	if withCurrent == 0 || toolCurrent != 0 {
		t.Errorf("sessions with a current focus: route %d (want some), tool %d (want none)", withCurrent, toolCurrent)
	}
	for name, pair := range map[string][2]json.RawMessage{"window": {fromRoute.Window, fromTool.Window},
		"coverage": {fromRoute.Coverage, fromTool.Coverage}, "sessions": {routeSessions, toolSessions},
		"untrusted": {fromRoute.Untrusted, fromTool.Untrusted}} {
		if len(pair[1]) == 0 || string(pair[0]) != string(pair[1]) {
			t.Errorf("the route's %s is not the tool's:\n route %s\n  tool %s", name, pair[0], pair[1])
		}
	}

	// Another owner's token: their session, never the first owner's.
	code, other := f.readFleet(t, pageBearer(mintPersonalToken(t, f.connFixture, f.other)), since, until)
	if code != http.StatusOK || !strings.Contains(other, frForeignSID) || !strings.Contains(other, frForeign) {
		t.Fatalf("the other owner's token: %d %s; want their own session", code, other)
	}
	for _, never := range []string{routeSID, frEndedSID, frSiblingSID, frOutsideSID, frUnknownSID, frLiveTitle, frEndTitle, frSibTitle,
		frOutTitle, frUnkTitle, frStopTitle, frChiefTitle, prRepo + "#" + strconv.Itoa(prNumber) + `"`} {
		if strings.Contains(other, never) {
			t.Errorf("the other owner's report carries the first owner's %q: %s", never, other)
		}
	}

	// The doors that are refused: the shared hook token, and nothing at all.
	for name, c := range map[string]struct {
		hdr  map[string]string
		code int
	}{
		"the shared hook token": {map[string]string{"Authorization": "Bearer " + connTestHookToken}, http.StatusForbidden},
		"no credential":         {nil, http.StatusUnauthorized},
	} {
		if code, body := f.readFleet(t, c.hdr, since, until); code != c.code || strings.Contains(body, routeSID) {
			t.Errorf("%s: %d %s; want %d and no report", name, code, body, c.code)
		}
	}
}

// withoutCurrent is sessions (a report's JSON array) with every session's
// "current" key taken off, re-encoded, and how many carried one.
func withoutCurrent(t *testing.T, sessions json.RawMessage) (json.RawMessage, int) {
	t.Helper()
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(sessions, &rows); err != nil {
		t.Fatalf("sessions: %v %s", err, sessions)
	}
	n := 0
	for _, r := range rows {
		if _, ok := r["current"]; ok {
			n++
			delete(r, "current")
		}
	}
	out, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	return out, n
}

// TestTheFleetReportRouteRefusesAWindowOverTheCap: through the real door, a
// window longer than the report reads is a 400 naming the limit, and an
// unparseable since a 400 naming it — the owner's token, so the refusal is
// the window's, not the door's.
func TestTheFleetReportRouteRefusesAWindowOverTheCap(t *testing.T) {
	f := newFleetReportFixture(t)
	now := time.Now().UTC()
	for _, c := range []struct{ since, until, want string }{
		{now.Add(-97 * time.Hour).Format(time.RFC3339), now.Format(time.RFC3339), "the window is longer than 4 days"},
		{"last-tuesday", "", `since: want an RFC 3339 time, a duration ("36h") or days ("7d")`},
	} {
		q := url.Values{"since": {c.since}}
		if c.until != "" {
			q.Set("until", c.until)
		}
		w := f.call(t, http.MethodGet, "/api/fleet-report?"+q.Encode(), nil, pageBearer(f.token))
		var b map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &b)
		if w.Code != http.StatusBadRequest || b["error"] != c.want {
			t.Errorf("%s..%s: %d %s; want 400 %q", c.since, c.until, w.Code, w.Body, c.want)
		}
	}
}

// TestTheFleetReportRouteReadsARelativeWindow: since may be an age before
// now ("2h", "1d") as the ask log's routes read it (parseWhen, the one reader
// the CLI's flags reach): the window is echoed as RFC 3339 times, the right
// span back from now, and the owner's session is in it.
func TestTheFleetReportRouteReadsARelativeWindow(t *testing.T) {
	f := newFleetReportFixture(t)
	for since, span := range map[string]time.Duration{"2h": 2 * time.Hour, "1d": 24 * time.Hour} {
		before := time.Now().UTC().Truncate(time.Second)
		w := f.call(t, http.MethodGet, "/api/fleet-report?since="+since, nil, pageBearer(f.token))
		var rep struct {
			Window struct{ Since, Until string } `json:"window"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &rep)
		from, err1 := time.Parse(time.RFC3339, rep.Window.Since)
		to, err2 := time.Parse(time.RFC3339, rep.Window.Until)
		if w.Code != http.StatusOK || err1 != nil || err2 != nil || to.Sub(from) != span || to.Before(before) ||
			!strings.Contains(w.Body.String(), "mirror:"+routeSID) {
			t.Errorf("since=%s: %d window %+v; want %v back from now with the owner's session\n%.600s", since, w.Code, rep.Window, span, w.Body)
		}
	}
}

// TestTheWorkReportPageIsTheSignedInOwnersOwn: the page, as each owner's
// signed-in session (its principal on the request, as requireSession leaves
// it), draws that owner's sessions' focus titles and never the other's — and
// no session id anywhere in the document.
func TestTheWorkReportPageIsTheSignedInOwnersOwn(t *testing.T) {
	f := newFleetReportFixture(t)
	page := func(owner int64) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/fleet-report?window=24h", nil).WithContext(f.as(owner))
		w := httptest.NewRecorder()
		f.srv.handleFleetReportPage(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("owner %d: %d %s", owner, w.Code, w.Body)
		}
		// The report's own section: the nav around it draws the owner's
		// live sessions for its own reasons.
		return fleetReportMain(t, w.Body.String())
	}
	esc := html.EscapeString
	mine, theirs := page(f.owner), page(f.other)
	for _, want := range []string{frLiveTitle, frEndTitle, frSibTitle, "Pull request #" + strconv.Itoa(prNumber) + " in " + prRepo} {
		if !strings.Contains(mine, esc(want)) {
			t.Errorf("the owner's page lacks %q", want)
		}
	}
	if !strings.Contains(theirs, esc(frForeign)) {
		t.Errorf("the other owner's page lacks their own session's %q", frForeign)
	}
	for who, c := range map[string]struct {
		page  string
		never []string
	}{
		"the owner's page":       {mine, []string{frForeign, frChiefTitle, frOldTitle, routeSID, frEndedSID, "mirror:"}},
		"the other owner's page": {theirs, []string{frLiveTitle, frEndTitle, frSibTitle, frForeignSID, "mirror:"}},
	} {
		for _, never := range c.never {
			if strings.Contains(c.page, esc(never)) {
				t.Errorf("%s carries %q", who, never)
			}
		}
	}
}

// fleetReportMain is page's report section (ui.FleetReportTestID) to the end
// of the document's <main>.
func fleetReportMain(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `data-testid="fleet-report"`)
	if i < 0 {
		t.Fatalf("no report section:\n%.2000s", page)
	}
	j := strings.Index(page[i:], "</main>")
	if j < 0 {
		t.Fatalf("the report section is not in a <main>")
	}
	return page[i : i+j]
}
