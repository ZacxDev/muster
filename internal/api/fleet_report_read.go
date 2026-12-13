package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE FLEET REPORT WITH NO CHIEF TURN (docs/chief.md "Fleet report"): the
// report the chief's fleet_report tool answers (fleet_report.go), read by the
// owner directly, with no model in between. Three readers, one report:
//
//	GET /api/fleet-report?since=&until=   the owner's personal token (the CLI's
//	                                      `muster fleet-report`) ──▶ the JSON
//	GET /fleet-report?window=             the owner's signed-in browser ──▶ a
//	                                      page in plain words
//
// 🔴 THE TOOL'S VIEW, BUILT THE TOOL'S WAY. Both call fleetReportView, which
// the tool calls too: collectFleet → encodeFleetReport with no mail narrowing
// (hosts included, unfiltered — the mail door's filtered view is the mail's
// only), the owner's chief left out exactly as the tool leaves itself out, and
// the same untrusted note. Nothing here re-reads a row the tool does not.
//
// 🔴 OWNERSHIP IS THE REQUEST'S PRINCIPAL, AS FOR THE TOOL. The door admits a
// personal token and attaches its owner's principal (admitAPIToken); every
// read then runs under it on tables under FORCE row-level security — the
// tool's path, unchanged. No query parameter names an owner.
//
// 🔴 THE SIZE CAP IS NOT THE TOOL'S. The tool's 32 KiB (overviewMaxBytes) is
// a model-context budget; no model reads these answers. They keep a cap so a
// report stays a bounded answer — fleetReportReadMaxBytes, sized above what
// the collector's own bounds normally produce (focus.MaxWindowSubjects
// sessions of at most focus.MaxWindowTitles titles each) — and past it the
// encoder drops the oldest-active sessions and counts them in
// coverage.omitted, as it does for the tool.
// ---------------------------------------------------------------------------

const (
	// fleetReportAPIPath is the owner's JSON read; fleetReportPagePath the
	// page.
	fleetReportAPIPath  = "/api/fleet-report"
	fleetReportPagePath = ui.FleetReportPath
	// fleetReportReadMaxBytes bounds the route's and the page's report (the
	// file comment says why it is not the tool's).
	fleetReportReadMaxBytes = 4 << 20
)

// FleetReportNeedPersonalToken is the route's refusal for any credential but
// a personal token: 403 for another bearer, 401 for none.
const FleetReportNeedPersonalToken = "the fleet report over the API takes your own personal API token (mst_…, minted at " +
	accountTokensPath + "); the shared hook token, a session and agent, officer, mirror and plugin credentials are refused"

func (s *Server) registerFleetReportReadRoutes(mux Mux) {
	mux.HandleFunc("GET "+fleetReportAPIPath, s.requirePersonalTokenForFleetReport(s.handleAPIFleetReport))
	mux.HandleFunc("GET "+fleetReportPagePath, s.requireSession(s.handleFleetReportPage))
}

// requirePersonalTokenForFleetReport is requirePersonalTokenOnly's door (the
// page responses API's, exactly), refusing in the route's own words: a
// personal token is admitted as its owner; the shared hook token and any
// other bearer are refused 403 before any lookup, no credential (a session
// cookie included) 401.
func (s *Server) requirePersonalTokenForFleetReport(next http.HandlerFunc) http.HandlerFunc {
	return s.requirePersonalTokenOnlySaying(FleetReportNeedPersonalToken, next)
}

// parseFleetWindow reads a report's window as the tool's arguments spell it:
// since an RFC 3339 time (required), until one too or "" for now. problem is
// why the window is refused ("" when it is not); its words are the tool's.
func parseFleetWindow(sinceArg, untilArg string, now time.Time) (since, until time.Time, problem string) {
	sinceArg, untilArg = strings.TrimSpace(sinceArg), strings.TrimSpace(untilArg)
	var err error
	if since, err = time.Parse(time.RFC3339, sinceArg); err != nil {
		return since, until, "since is not an RFC 3339 time"
	}
	until = now
	if untilArg != "" {
		if until, err = time.Parse(time.RFC3339, untilArg); err != nil {
			return since, until, "until is not an RFC 3339 time"
		}
	}
	return since, until, fleetWindowProblem(since, until)
}

// fleetReportView is the chief's tool's report of ctx's principal's sessions
// in [since, until], exclude (the chief) left out, within maxBytes: the
// tool's view, hosts included, with the untrusted note. The tool and both
// readers here answer it.
func (s *Server) fleetReportView(ctx context.Context, exclude int64, since, until time.Time, maxBytes int) (string, error) {
	w := fleetWindow{Since: since.UTC().Format(time.RFC3339), Until: until.UTC().Format(time.RFC3339)}
	out, err := s.buildFleetReport(ctx, exclude, since, until, w, nil, nil, maxBytes)
	if err != nil {
		return "", err
	}
	// The tool's answer says what the mail's does not need to: focus is data.
	var rep map[string]any
	if json.Unmarshal([]byte(out), &rep) == nil {
		rep["untrusted"] = focus.UntrustedNote
		return toolJSON(rep), nil
	}
	return out, nil
}

// ownerFleetReport is fleetReportView for the request's own owner, their
// chief left out as the tool leaves itself out (none: nothing is).
func (s *Server) ownerFleetReport(ctx context.Context, since, until time.Time) (string, error) {
	var exclude int64
	if chief, err := s.resolveOwnChief(ctx); err == nil {
		exclude = chief.ID
	}
	return s.fleetReportView(ctx, exclude, since, until, fleetReportReadMaxBytes)
}

// handleAPIFleetReport is GET /api/fleet-report?since=<RFC 3339>[&until=<RFC
// 3339>]: the report as JSON, exactly the tool's shape.
func (s *Server) handleAPIFleetReport(w http.ResponseWriter, r *http.Request) {
	if s.ext.Focus == nil {
		s.writeFeatureDisabled(w, r, features.Focus)
		return
	}
	ctx := r.Context()
	if p, ok := authz.From(ctx); !ok || p.UserID <= 0 || p.Via != authz.ViaToken {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": FleetReportNeedPersonalToken})
		return
	}
	q := r.URL.Query()
	if strings.TrimSpace(q.Get("since")) == "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the query is ?since=<RFC 3339>[&until=<RFC 3339>]"})
		return
	}
	since, until, why := parseFleetWindow(q.Get("since"), q.Get("until"), s.now())
	if why != "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": why})
		return
	}
	out, err := s.ownerFleetReport(ctx, since, until)
	if err != nil {
		var why errFleetReport
		if errors.As(err, &why) {
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": string(why)})
			return
		}
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the report could not be built"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(out + "\n"))
}

// handleFleetReportPage is GET /fleet-report?window=<a picker value>: the
// signed-in owner's report for that window (the last day by default), in
// plain words (internal/ui fleet_report.go).
func (s *Server) handleFleetReportPage(w http.ResponseWriter, r *http.Request) {
	if s.ext.Focus == nil {
		s.writeFeatureDisabledFor(w, r, features.Focus, "Work report")
		return
	}
	ctx := r.Context()
	choice, ok := ui.FleetReportWindowFor(r.URL.Query().Get(ui.FleetReportWindowParam))
	if !ok {
		http.Redirect(w, r, fleetReportPagePath, http.StatusSeeOther)
		return
	}
	now := s.now()
	v := ui.FleetReportView{Window: choice.Value, Now: now}
	out, err := s.ownerFleetReport(ctx, now.Add(-choice.Span), now)
	var rep fleetReport
	if err == nil {
		err = json.Unmarshal([]byte(out), &rep)
	}
	if err != nil {
		s.logger.Printf("fleet report page: %v", err)
		v.Unavailable = "The report could not be read just now. Try again in a minute."
	} else {
		v = fleetReportPageView(rep, v)
	}
	var b strings.Builder
	if err := ui.RenderFleetReport(&b, v); err != nil {
		s.logger.Printf("fleet report page: render: %v", err)
	}
	s.writeNavDocument(w, r, http.StatusOK, "Work report", ui.NavFleetReport, false, b.String())
}

// fleetReportStates are the report's states in the page's order, with each
// group's heading.
var fleetReportStates = []struct{ state, heading string }{
	{"waiting", "Waiting on you"},
	{"active", "Working now"},
	{"ended", "Finished"},
}

// fleetReportPageView is rep as its page draws it into v: the sessions
// grouped by state, each group in the report's order (most recently active
// first), every free-text field as the report carries it.
func fleetReportPageView(rep fleetReport, v ui.FleetReportView) ui.FleetReportView {
	by := map[string][]ui.FleetReportSession{}
	for _, f := range rep.Sessions {
		card := ui.FleetReportSession{Name: f.Name, Where: f.Where}
		if card.Where == "" {
			card.Where = f.Host
		}
		if f.Repo != nil {
			card.Project = *f.Repo
		}
		card.First, _ = time.Parse(time.RFC3339, f.FirstSeen)
		card.Last, _ = time.Parse(time.RFC3339, f.LastSeen)
		for _, t := range f.Focus {
			card.Worked = append(card.Worked, t.Title)
		}
		for _, p := range f.PRs {
			card.PRs = append(card.PRs, prInWords(p))
		}
		by[f.State] = append(by[f.State], card)
	}
	for _, st := range fleetReportStates {
		if len(by[st.state]) > 0 {
			v.Groups = append(v.Groups, ui.FleetReportGroup{Key: st.state, Heading: st.heading, Sessions: by[st.state]})
		}
	}
	v.Count, v.Omitted, v.Gaps = len(rep.Sessions), rep.Coverage.Omitted, rep.Coverage.Gaps
	return v
}

// prInWords is "owner/repo#12" as "Pull request #12 in owner/repo" (as
// written when it is not that shape).
func prInWords(ref string) string {
	i := strings.LastIndexByte(ref, '#')
	if i <= 0 || i == len(ref)-1 {
		return ref
	}
	return "Pull request #" + ref[i+1:] + " in " + ref[:i]
}
