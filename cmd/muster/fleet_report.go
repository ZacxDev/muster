package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// `fleet-report` — the fleet report the chief's fleet_report tool answers,
// read with NO chief turn (GET /api/fleet-report, docs/cli.md):
//
//	muster fleet-report                      the last 24 hours
//	muster fleet-report --since 2d           the last two days
//	muster fleet-report --since 2000-01-01T08:00:00Z --until 2000-01-02T08:00:00Z
//	muster fleet-report --json               the server's report as it is
//
// With a PERSONAL token (mst_…): the server answers the token owner's sessions
// only, under row-level security; the shared hook token is refused (exit 3).
// With session focus off on the server it exits 12 (feature disabled).
//
// ⚠ THE ONE VERB WHOSE DEFAULT STDOUT IS NOT JSON (owner decision): a person
// reads this report, so stdout is the report in lines — sessions grouped by
// state, most recently active first, and a coverage line. --json restores the
// discipline every other verb keeps: stdout is the server's JSON document and
// nothing else (the ledger's stdout sweep runs it with --json).

const fleetReportRoute = "/api/fleet-report"

// fleetReportDefaultSince is --since's default: the last day.
const fleetReportDefaultSince = 24 * time.Hour

// fleetReportNow is the clock --since and --until are read against (a test
// pins it).
var fleetReportNow = time.Now

// parseFleetWhen reads a --since or --until value: an RFC 3339 time, or an age
// before now — a Go duration ("36h") or whole days ("2d").
func parseFleetWhen(v string, now time.Time) (time.Time, error) {
	v = strings.TrimSpace(v)
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	if n, ok := strings.CutSuffix(v, "d"); ok {
		if d, err := strconv.Atoi(n); err == nil && d > 0 && d <= 3650 {
			return now.Add(-time.Duration(d) * 24 * time.Hour), nil
		}
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf(`%q is not an RFC 3339 time, a duration ("36h") or days ("2d")`, v)
}

// fleetReportDoc is the part of the report the lines read; --json passes the
// server's whole document through.
type fleetReportDoc struct {
	Window struct {
		Since string `json:"since"`
		Until string `json:"until"`
	} `json:"window"`
	Coverage struct {
		Sessions int      `json:"sessions"`
		Omitted  int      `json:"omitted"`
		Hosts    []string `json:"hosts"`
		Gaps     []string `json:"gaps"`
	} `json:"coverage"`
	Sessions []struct {
		Name      string  `json:"name"`
		Host      string  `json:"host"`
		Repo      *string `json:"repo"`
		State     string  `json:"state"`
		FirstSeen string  `json:"first_seen"`
		LastSeen  string  `json:"last_seen"`
		Focus     []struct {
			Title string `json:"title"`
			At    string `json:"at"`
		} `json:"focus"`
		PRs []string `json:"prs"`
	} `json:"sessions"`
}

// fleetReportStates are the report's states in the order the lines group
// them, with each group's heading.
var fleetReportStates = []struct{ state, heading string }{
	{"waiting", "Waiting on you"},
	{"active", "Active"},
	{"ended", "Ended"},
}

// writeFleetReport writes doc as lines to w: a header naming the window, one
// group per state that has sessions (most recently active first), and the
// coverage line with its gaps.
func writeFleetReport(w io.Writer, doc fleetReportDoc) {
	fmt.Fprintf(w, "Fleet report %s to %s\n", doc.Window.Since, doc.Window.Until)
	groups := map[string][]int{}
	var other []int
	known := map[string]bool{}
	for _, st := range fleetReportStates {
		known[st.state] = true
	}
	for i, s := range doc.Sessions {
		if known[s.State] {
			groups[s.State] = append(groups[s.State], i)
		} else {
			other = append(other, i)
		}
	}
	// Most recently active first, whatever order the server sent (RFC 3339
	// in UTC sorts as text; the server's own order breaks ties).
	byLast := func(ix []int) {
		sort.SliceStable(ix, func(a, b int) bool { return doc.Sessions[ix[a]].LastSeen > doc.Sessions[ix[b]].LastSeen })
	}
	section := func(heading string, ix []int) {
		if len(ix) == 0 {
			return
		}
		byLast(ix)
		fmt.Fprintf(w, "\n%s (%d)\n", heading, len(ix))
		for _, i := range ix {
			s := doc.Sessions[i]
			name := s.Name
			if name == "" {
				name = "(unnamed)"
			}
			var where []string
			if s.Host != "" {
				where = append(where, "host "+s.Host)
			}
			if s.Repo != nil && *s.Repo != "" {
				where = append(where, "repo "+*s.Repo)
			}
			line := "  " + name
			if len(where) > 0 {
				line += "  [" + strings.Join(where, ", ") + "]"
			}
			fmt.Fprintln(w, line)
			fmt.Fprintf(w, "    first seen %s, last seen %s\n", s.FirstSeen, s.LastSeen)
			for _, f := range s.Focus {
				fmt.Fprintf(w, "    - %s (%s)\n", f.Title, f.At)
			}
			if len(s.PRs) > 0 {
				fmt.Fprintf(w, "    PRs: %s\n", strings.Join(s.PRs, ", "))
			}
		}
	}
	for _, st := range fleetReportStates {
		section(st.heading, groups[st.state])
	}
	section("Other", other)
	if len(doc.Sessions) == 0 {
		fmt.Fprintln(w, "\nNo session had focus activity in this window.")
	}
	cov := fmt.Sprintf("\nCoverage: %d session(s)", doc.Coverage.Sessions)
	if doc.Coverage.Omitted > 0 {
		cov += fmt.Sprintf(", %d more left out", doc.Coverage.Omitted)
	}
	if len(doc.Coverage.Hosts) > 0 {
		cov += "; hosts online: " + strings.Join(doc.Coverage.Hosts, ", ")
	}
	fmt.Fprintln(w, cov)
	for _, g := range doc.Coverage.Gaps {
		fmt.Fprintf(w, "  gap: %s\n", g)
	}
}

func newFleetReportCmd(a *app) *cobra.Command {
	var since, until string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "fleet-report",
		Short: "GET " + fleetReportRoute + " — what each of your sessions worked on, with no chief turn",
		Long: `Print the fleet report the chief's fleet_report tool answers — every session of
yours with focus activity in the window, ended ones included — read straight
from muster with no chief turn and no model. Your own sessions only (a personal
API token; the shared hook token is refused).

The window is --since to --until (until defaults to now), at most 4 days.
--since defaults to 24h ago. Each takes an RFC 3339 time, a duration ("36h")
or days ("2d", read back from now).

stdout is the report in lines: sessions grouped by state (waiting on you,
active, ended), most recently active first, each with its host, repo, first
and last seen, focus titles and pull requests; then a coverage line. --json
prints the server's report as JSON instead, and nothing else.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			now := fleetReportNow()
			from := now.Add(-fleetReportDefaultSince)
			if strings.TrimSpace(since) != "" {
				t, err := parseFleetWhen(since, now)
				if err != nil {
					return failf(exitUsage, "--since: %v", err)
				}
				from = t
			}
			q := url.Values{"since": {from.UTC().Format(time.RFC3339)}}
			if strings.TrimSpace(until) != "" {
				t, err := parseFleetWhen(until, now)
				if err != nil {
					return failf(exitUsage, "--until: %v", err)
				}
				q.Set("until", t.UTC().Format(time.RFC3339))
			}
			raw, err := a.call(cmd.Context(), request{method: http.MethodGet, path: fleetReportRoute, query: q, cred: credHook})
			if err != nil {
				return err
			}
			if asJSON {
				return a.emit(raw)
			}
			var doc fleetReportDoc
			if err := json.Unmarshal(raw, &doc); err != nil {
				return wrapf(exitNonJSON, err, "server response was not the fleet report's shape")
			}
			if doc.Window.Since == "" {
				return wrapf(exitNonJSON, errors.New("no window"), "server response was not the fleet report's shape")
			}
			writeFleetReport(a.stdout, doc)
			return nil
		},
	}
	cmd.Flags().StringVar(&since, "since", "", `the window's start: an RFC 3339 time, a duration ("36h") or days ("2d"); default 24h ago`)
	cmd.Flags().StringVar(&until, "until", "", "the window's end: the same forms as --since; default now")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the server's report as JSON instead of lines")
	return cmd
}
