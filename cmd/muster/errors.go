package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"
)

// `errors list` and `errors export` — reading this install's error log
// (docs/errors.md): what went wrong, grouped, with how often and on which
// versions.
//
//	muster errors list --since 7d
//	muster errors export --since 30d > muster-errors.json
//
// Both are an ADMIN's, with a personal token (mst_…): the log belongs to the
// install. OUTPUT DISCIPLINE HOLDS: stdout is the server's JSON and nothing
// else (there is no --json flag because there is no other stdout); stderr
// has the groups as lines a person reads.

const (
	errorsListRoute   = "/api/errors"
	errorsExportRoute = "/api/errors/export"
)

func newErrorsCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "errors",
		Short: "Read this server's error log (admins): what went wrong, grouped and counted",
	}
	cmd.AddCommand(newErrorsListCmd(a), newErrorsExportCmd(a))
	return cmd
}

// errorsQuery is --since as the routes read it.
func errorsQuery(since string) url.Values {
	q := url.Values{}
	if since = strings.TrimSpace(since); since != "" {
		q.Set("since", since)
	}
	return q
}

const errorsSinceUsage = `seen at or after: an RFC 3339 time, a duration ("36h") or days ("7d"); the server's default is 7d`

func newErrorsListCmd(a *app) *cobra.Command {
	var since string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "GET " + errorsListRoute + " — the error log's groups, the most recently seen first",
		Long: `Print the error log's groups seen since --since, the most recently seen first:
each one's kind, how many times, when first and last seen, the versions it was
seen on, its latest message (secrets removed) and its rows (one per set of
versions, and per connected computer for a mirror's errors).

stdout is JSON; stderr repeats the groups as lines.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := a.call(cmd.Context(), request{method: http.MethodGet, path: errorsListRoute, query: errorsQuery(since), cred: credHook})
			if err != nil {
				return err
			}
			var out struct {
				Groups []struct {
					Kind     string   `json:"kind"`
					Source   string   `json:"source"`
					Count    int64    `json:"count"`
					LastSeen string   `json:"last_seen"`
					Versions []string `json:"versions"`
					Message  string   `json:"message"`
				} `json:"groups"`
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				return wrapf(exitNonJSON, err, "server response was not the error log's shape")
			}
			for _, g := range out.Groups {
				fmt.Fprintf(a.stderr, "%5d× %s (%s) last %s on %s\n  %s\n", g.Count, g.Kind, g.Source, g.LastSeen,
					strings.Join(g.Versions, ", "), askLine(g.Message, 160))
			}
			if len(out.Groups) == 0 {
				fmt.Fprintln(a.stderr, "no errors in this window")
			}
			return a.emit(raw)
		},
	}
	cmd.Flags().StringVar(&since, "since", "", errorsSinceUsage)
	return cmd
}

func newErrorsExportCmd(a *app) *cobra.Command {
	var since string
	cmd := &cobra.Command{
		Use:   "export",
		Short: "GET " + errorsExportRoute + " — the error log as a redacted bundle to send on by hand",
		Long: `Print the error log's groups seen since --since as one JSON bundle
("format": "muster-errors/1"): each group's kind, source, code location, latest
message scrubbed of names, addresses and paths (docs/errors.md, "What leaves
the server"), counts, first and last seen, and the muster, muster-mirror and
Claude Code versions it was seen on. A connected computer's name is not in it.
Read it before you send it anywhere.

stdout is the bundle; stderr says how many groups it holds.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := a.call(cmd.Context(), request{method: http.MethodGet, path: errorsExportRoute, query: errorsQuery(since), cred: credHook})
			if err != nil {
				return err
			}
			var out struct {
				Format string            `json:"format"`
				Groups []json.RawMessage `json:"groups"`
			}
			if err := json.Unmarshal(raw, &out); err != nil || out.Format == "" {
				return wrapf(exitNonJSON, err, "server response was not an error log export")
			}
			fmt.Fprintf(a.stderr, "%d error group(s) in a %s bundle\n", len(out.Groups), out.Format)
			return a.emit(raw)
		},
	}
	cmd.Flags().StringVar(&since, "since", "", errorsSinceUsage)
	return cmd
}
