package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ZacxDev/muster/internal/fleetstate"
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
// --since and --until are sent AS TYPED: the server reads them with the one
// reader the ask log's routes use (an RFC 3339 time, "36h" or "2d" back from
// now) and answers a 400 naming a value it cannot read. The server returns
// the sessions most recently active first; the lines keep that order.
//
// ⚠ THE ONE VERB WHOSE DEFAULT STDOUT IS NOT JSON: plain lines were chosen so
// a person can read the report in a terminal — sessions grouped by state and
// a coverage line. --json gives the raw report and keeps the discipline every
// other verb keeps: stdout is the server's JSON document and nothing else
// (the ledger's stdout sweep runs it with --json).

const fleetReportRoute = "/api/fleet-report"

// fleetReportDefaultSince is --since's default, sent as typed: the last day.
const fleetReportDefaultSince = "24h"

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

// writeFleetReport writes doc as lines to w: a header naming the window, one
// group per state that has sessions (fleetstate.Groups, the page's order and
// words; each in the server's order, most recently active first), and the
// coverage line with its gaps.
func writeFleetReport(w io.Writer, doc fleetReportDoc) {
	fmt.Fprintf(w, "Fleet report %s to %s\n", doc.Window.Since, doc.Window.Until)
	groups := map[string][]int{}
	var other []int
	known := map[string]bool{}
	for _, st := range fleetstate.Groups {
		known[st.State] = true
	}
	for i, s := range doc.Sessions {
		if known[s.State] {
			groups[s.State] = append(groups[s.State], i)
		} else {
			other = append(other, i)
		}
	}
	section := func(heading string, ix []int) {
		if len(ix) == 0 {
			return
		}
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
	for _, st := range fleetstate.Groups {
		section(st.Heading, groups[st.State])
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
--since defaults to 24h ago, so --until needs a --since of its own. Each takes an RFC 3339 time, a duration ("36h")
or days ("2d", read back from now), sent as typed: the server reads them.

stdout is the report in lines: sessions grouped by state (waiting on you,
working now, finished), most recently active first, each with its host, repo, first
and last seen, focus titles and pull requests; then a coverage line. --json
prints the server's report as JSON instead, and nothing else.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			from := strings.TrimSpace(since)
			if from == "" {
				// The default start is read back from now, so with an --until
				// of its own it would be a window ending before it starts.
				if strings.TrimSpace(until) != "" {
					return failf(exitUsage, "--until needs --since: the default start (24h ago) is read from now, not from --until.")
				}
				from = fleetReportDefaultSince
			}
			q := url.Values{"since": {from}}
			if strings.TrimSpace(until) != "" {
				q.Set("until", strings.TrimSpace(until))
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
	cmd.Flags().StringVar(&until, "until", "", "the window's end: the same forms as --since; default now; needs --since")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the server's report as JSON instead of lines")
	return cmd
}
