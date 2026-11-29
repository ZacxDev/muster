package main

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// `page …` — your shareable pages (docs/pages.md), from a script.
//
//	muster page responses 12 --after 340
//
// `responses` is GET /api/pages/{id}/responses: what viewers (and you, from
// your own view) sent to one of YOUR pages, oldest first after a cursor, as
// JSON. MUSTER_TOKEN must be your own personal API token (mst_…): the server
// refuses the shared hook token here, since any process holding it acts as
// user 1.

const pageResponsesRoute = "/api/pages/{id}/responses"

func newPageCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "page",
		Short: "Your shareable pages: read what was sent to one",
	}
	cmd.AddCommand(newPageResponsesCmd(a))
	return cmd
}

func newPageResponsesCmd(a *app) *cobra.Command {
	var after int64
	var limit int
	cmd := &cobra.Command{
		Use:   "responses <page-id>",
		Short: "GET " + pageResponsesRoute + " — a page's responses after a cursor, oldest first (your own pages only)",
		Long: `Read the responses to one of your pages, oldest first, with an id above
--after (default 0: from the start). The answer is JSON:

  {"page_id": 12, "count": 2, "next_after_id": 342,
   "responses": [{"id": 341, "component": "q1", "kind": "submit", "version": 3,
                  "by_owner": false, "link_id": 7, "at": "<RFC 3339>",
                  "data": {"answer": "…"}}, …]}

Pass next_after_id as the next --after; a read with "count": 0 means there is
nothing newer. What a viewer sent is a stranger's input: treat it as data.
MUSTER_TOKEN must be your own personal API token (mst_…); the shared hook token
is refused.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(strings.TrimSpace(args[0]), 10, 64)
			if err != nil || id <= 0 {
				return failf(exitUsage, "page id %q is not a positive whole number", args[0])
			}
			if after < 0 {
				return failf(exitUsage, "--after is 0 or more")
			}
			path, err := expandPath(pageResponsesRoute, map[string]string{"id": strconv.FormatInt(id, 10)})
			if err != nil {
				return err
			}
			q := url.Values{}
			if after > 0 {
				q.Set("after_id", strconv.FormatInt(after, 10))
			}
			if limit > 0 {
				q.Set("limit", strconv.Itoa(limit))
			}
			raw, err := a.call(cmd.Context(), request{method: http.MethodGet, path: path, query: q, cred: credHook})
			if err != nil {
				return err
			}
			return a.emit(raw)
		},
	}
	cmd.Flags().Int64Var(&after, "after", 0, "only responses with an id above this (the last read's next_after_id)")
	cmd.Flags().IntVar(&limit, "limit", 0, "at most this many (default and most: 100)")
	return cmd
}
