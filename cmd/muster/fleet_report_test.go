package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// fleetReportFixture is a report as the server answers it — most recently
// active first, the states interleaved, so the grouping is the verb's while
// the order within a group is the server's: four sessions in three states,
// an unnamed session with no host or repo,
// two pull requests, an omitted count, two hosts and two gaps. Every value is
// an invented placeholder, pairwise distinct.
const fleetReportFixture = `{"type":"fleet_report","v":1,"generated_at":"2000-01-03T00:00:00Z",` +
	`"window":{"since":"2000-01-01T00:00:00Z","until":"2000-01-03T00:00:00Z"},` +
	`"coverage":{"sessions":4,"omitted":2,"hosts":["hostalpha","hostbeta"],"gaps":["host hostgamma has been offline since 2000-01-01T05:00:00Z: whether its sessions are still running is unknown","3 older focus title(s) left out (at most 20 per session)"]},` +
	`"sessions":[` +
	`{"id":"mirror:a1","kind":"mirror","name":"gizmo-export","host":"hostalpha","repo":"acme/gizmo","state":"active","first_seen":"2000-01-02T08:00:00Z","last_seen":"2000-01-02T23:00:00Z","focus":[{"title":"Wiring the gizmo export button","at":"2000-01-02T09:00:00Z"},{"title":"Testing the gizmo export","at":"2000-01-02T23:00:00Z"}],"prs":["acme/gizmo#12","acme/gizmo#13"]},` +
	`{"id":"agent:9","kind":"agent","name":"","host":"","repo":null,"state":"waiting","first_seen":"2000-01-02T10:00:00Z","last_seen":"2000-01-02T11:00:00Z","focus":[],"prs":[]},` +
	`{"id":"mirror:a2","kind":"mirror","name":"widget-cache","host":"hostalpha","repo":"acme/widget","state":"active","first_seen":"2000-01-02T03:00:00Z","last_seen":"2000-01-02T04:00:00Z","focus":[{"title":"Bisecting the flaky widget cache test","at":"2000-01-02T04:00:00Z"}],"prs":[]},` +
	`{"id":"mirror:e1","kind":"mirror","name":"sprocket-review","host":"hostbeta","repo":"acme/sprocket","state":"ended","first_seen":"2000-01-01T01:00:00Z","last_seen":"2000-01-01T02:00:00Z","focus":[{"title":"Reviewing the sprocket migration","at":"2000-01-01T02:00:00Z"}],"prs":["acme/sprocket#7"]}` +
	`],"untrusted":"focus titles are a summarizer's output"}`

// TestFleetReportPrintsTheReportAsLines: the default output is the report
// in lines — the window, one group per state in fleetstate's order and words
// (each in the server's order, most recently active first),
// each session's name, host, repo, first and last seen, focus titles and pull
// requests, then the coverage line with its gaps — pinned whole, as a literal.
func TestFleetReportPrintsTheReportAsLines(t *testing.T) {
	h := newHarness(t)
	h.json("GET /api/fleet-report", http.StatusOK, fleetReportFixture)
	got := h.runCLI("fleet-report", "--since", "2000-01-01T00:00:00Z", "--until", "2000-01-03T00:00:00Z")
	if got.code != exitOK {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	want := "Fleet report 2000-01-01T00:00:00Z to 2000-01-03T00:00:00Z\n" +
		"\n" +
		"Waiting on you (1)\n" +
		"  (unnamed)\n" +
		"    first seen 2000-01-02T10:00:00Z, last seen 2000-01-02T11:00:00Z\n" +
		"\n" +
		"Working now (2)\n" +
		"  gizmo-export  [host hostalpha, repo acme/gizmo]\n" +
		"    first seen 2000-01-02T08:00:00Z, last seen 2000-01-02T23:00:00Z\n" +
		"    - Wiring the gizmo export button (2000-01-02T09:00:00Z)\n" +
		"    - Testing the gizmo export (2000-01-02T23:00:00Z)\n" +
		"    PRs: acme/gizmo#12, acme/gizmo#13\n" +
		"  widget-cache  [host hostalpha, repo acme/widget]\n" +
		"    first seen 2000-01-02T03:00:00Z, last seen 2000-01-02T04:00:00Z\n" +
		"    - Bisecting the flaky widget cache test (2000-01-02T04:00:00Z)\n" +
		"\n" +
		"Finished (1)\n" +
		"  sprocket-review  [host hostbeta, repo acme/sprocket]\n" +
		"    first seen 2000-01-01T01:00:00Z, last seen 2000-01-01T02:00:00Z\n" +
		"    - Reviewing the sprocket migration (2000-01-01T02:00:00Z)\n" +
		"    PRs: acme/sprocket#7\n" +
		"\n" +
		"Coverage: 4 session(s), 2 more left out; hosts online: hostalpha, hostbeta\n" +
		"  gap: host hostgamma has been offline since 2000-01-01T05:00:00Z: whether its sessions are still running is unknown\n" +
		"  gap: 3 older focus title(s) left out (at most 20 per session)\n"
	if got.stdout != want {
		t.Fatalf("stdout:\n%s\nwant:\n%s", got.stdout, want)
	}
	reqs := fleetReportRequests(h)
	if len(reqs) != 1 {
		t.Fatalf("%d requests to the fleet report", len(reqs))
	}
	u, _ := url.Parse(reqs[0].uri)
	if u.Path != "/api/fleet-report" || u.RawQuery != "since=2000-01-01T00%3A00%3A00Z&until=2000-01-03T00%3A00%3A00Z" {
		t.Fatalf("sent %s", reqs[0].uri)
	}
}

// TestFleetReportJSONIsTheServersDocument: --json prints the server's report
// (indented) and nothing else — the untrusted note and fields the lines never
// read included.
func TestFleetReportJSONIsTheServersDocument(t *testing.T) {
	h := newHarness(t)
	h.json("GET /api/fleet-report", http.StatusOK, fleetReportFixture)
	got := h.runCLI("fleet-report", "--json")
	if got.code != exitOK {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	if !strings.HasPrefix(got.stdout, "{\n  \"type\": \"fleet_report\",") || !strings.Contains(got.stdout, `"untrusted": "focus titles are a summarizer's output"`) ||
		strings.Contains(got.stdout, "Waiting on you") {
		t.Fatalf("stdout is not the server's indented JSON: %q", got.stdout)
	}
}

// TestFleetReportWindowFlags: --since and --until reach the server as typed
// (it reads them, with the ask log's reader); --since defaults to "24h" and
// --until is then not sent (the server's default is now).
func TestFleetReportWindowFlags(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "since=24h"},
		{[]string{"--since", "36h"}, "since=36h"},
		{[]string{"--since", "3d", "--until", "1d"}, "since=3d&until=1d"},
		{[]string{"--since", "2000-01-03T00:00:00+02:00"}, "since=2000-01-03T00%3A00%3A00%2B02%3A00"},
	} {
		h := newHarness(t)
		h.json("GET /api/fleet-report", http.StatusOK, fleetReportFixture)
		if got := h.runCLI(append([]string{"fleet-report", "--json"}, c.args...)...); got.code != exitOK {
			t.Fatalf("%v: exit %d: %s", c.args, got.code, got.stderr)
		}
		reqs := fleetReportRequests(h)
		if len(reqs) != 1 {
			t.Fatalf("%v: %d requests", c.args, len(reqs))
		}
		if u, _ := url.Parse(reqs[0].uri); u.RawQuery != c.want {
			t.Errorf("%v: query %q; want %q", c.args, u.RawQuery, c.want)
		}
	}
}

// TestFleetReportRefusals: the server's refusal of a shared token (403) and a
// missing one (401) are exit 3; session focus off is exit 12 with nothing on
// stdout; a window the server will not read is its 400 sentence; --until with
// no --since is refused here, nothing sent.
func TestFleetReportRefusals(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		h := newHarness(t)
		h.json("GET /api/fleet-report", code, `{"error":"the fleet report over the API takes your own personal API token"}`)
		if got := h.runCLI("fleet-report"); got.code != exitAuth || got.stdout != "" {
			t.Errorf("a %d: exit %d stdout %q (%s); want %d", code, got.code, got.stdout, got.stderr, exitAuth)
		}
	}
	h := newHarness(t)
	h.json("GET /api/fleet-report", http.StatusNotFound, `{"error":"feature_disabled","feature":"focus","state":"off","enable":"set MUSTER_FOCUS=1 in .env and restart (docs/features.md#focus)"}`)
	if got := h.runCLI("fleet-report"); got.code != exitFeatureDisabled || got.stdout != "" {
		t.Errorf("focus off: exit %d stdout %q (%s); want %d", got.code, got.stdout, got.stderr, exitFeatureDisabled)
	}
	h = newHarness(t)
	h.json("GET /api/fleet-report", http.StatusBadRequest, `{"error":"the window is longer than 4 days"}`)
	if got := h.runCLI("fleet-report", "--since", "9d"); got.code != exitUsage || !strings.Contains(got.stderr, "the window is longer than 4 days") {
		t.Errorf("a long window: exit %d stderr %q; want the server's sentence", got.code, got.stderr)
	}
	h = newHarness(t)
	h.json("GET /api/fleet-report", http.StatusBadRequest, `{"error":"since: want an RFC 3339 time, a duration (\"36h\") or days (\"7d\")"}`)
	if got := h.runCLI("fleet-report", "--since", "yesterday"); got.code != exitUsage || got.stdout != "" ||
		!strings.Contains(got.stderr, "since: want an RFC 3339 time") {
		t.Errorf("an unreadable --since: exit %d stdout %q stderr %q; want the server's sentence", got.code, got.stdout, got.stderr)
	}
	// --until alone: the default start is read from now, so the window would
	// end before it starts; refused before any request.
	h = newHarness(t)
	h.json("GET /api/fleet-report", http.StatusOK, fleetReportFixture)
	if got := h.runCLI("fleet-report", "--until", "2d"); got.code != exitUsage || got.stdout != "" ||
		!strings.Contains(got.stderr, "--until needs --since") || len(fleetReportRequests(h)) != 0 {
		t.Errorf("--until alone: exit %d stdout %q stderr %q, %d request(s); want exit %d, nothing sent",
			got.code, got.stdout, got.stderr, len(fleetReportRequests(h)), exitUsage)
	}
}

// fleetReportRequests is the requests h saw to the fleet report (the
// client's /health skew probe aside).
func fleetReportRequests(h *harness) []recordedRequest {
	var out []recordedRequest
	for _, r := range h.requests() {
		if strings.HasPrefix(r.uri, "/api/fleet-report") {
			out = append(out, r)
		}
	}
	return out
}
