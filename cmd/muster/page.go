package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// `page publish` — publish the next version of one of your pages from a
// script (docs/pages.md "Publishing a version over the API"): a cron job that
// keeps a dashboard current.
//
//	muster page publish 412 --blocks report.json
//	render-report | muster page publish 412 --blocks - --if-version 7
//
// It presents the ordinary credential, which must be the page owner's OWN
// personal API token (mst_…): the server refuses the shared hook token (exit
// 3), as any process holding it acts as user 1. Quiet and rolling by default,
// as the route is.

const pageVersionsRoute = "/api/pages/{id}/versions"

func newPageCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "page",
		Short: "Publish a new version of one of your pages (shareable pages)",
	}
	cmd.AddCommand(newPagePublishCmd(a))
	return cmd
}

func newPagePublishCmd(a *app) *cobra.Command {
	var blocksFile, title string
	var notify, noRolling bool
	var ifVersion int
	cmd := &cobra.Command{
		Use:   "publish <page-id> --blocks <file.json|->",
		Short: "POST " + pageVersionsRoute + " — publish the next version of your page and make it current",
		Long: `Publish the next version of one of your pages: the blocks are a JSON list,
checked as page_update checks them, and the new version is current at once —
every link of the page shows it.

Quiet by default: --notify sends "Page updated" to your devices (under its
toggle and this token's own rate cap). Rolling by default: a page at the
version cap drops its oldest version nothing references; --no-rolling refuses
instead (exit 5). --if-version N publishes only if version N is current, else
exit 5 naming the current one, writing nothing.

MUSTER_TOKEN must be your own personal API token (mst_…); the shared hook
token is refused (exit 3). Another person's page, or a team's, is not found
(exit 4).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(strings.TrimSpace(args[0]), 10, 64)
			if err != nil || id <= 0 {
				return failf(exitUsage, "page id %q is not a positive whole number", args[0])
			}
			if blocksFile == "" {
				return failf(exitUsage, "--blocks is required: a JSON file of the page's blocks (- reads stdin)")
			}
			data, err := readBodyFile(blocksFile, cmd.InOrStdin())
			if err != nil {
				return err
			}
			raw := json.RawMessage(strings.TrimSpace(data))
			if !json.Valid(raw) {
				return failf(exitUsage, "--blocks %s is not JSON: give a JSON list of blocks", blocksFile)
			}
			body := map[string]any{"blocks": raw}
			if cmd.Flags().Changed("title") {
				body["title"] = title
			}
			if notify {
				body["notify"] = true
			}
			if cmd.Flags().Changed("if-version") {
				body["if_version"] = ifVersion
			}
			if noRolling {
				body["rolling"] = false
			}
			enc, err := json.Marshal(body)
			if err != nil {
				return wrapf(exitUsage, err, "encoding the request")
			}
			path, err := expandPath(pageVersionsRoute, map[string]string{"id": strconv.FormatInt(id, 10)})
			if err != nil {
				return err
			}
			out, err := a.call(cmd.Context(), request{method: http.MethodPost, path: path, raw: enc,
				contentType: "application/json", cred: credHook})
			if err != nil {
				return err
			}
			return a.emit(out)
		},
	}
	cmd.Flags().StringVar(&blocksFile, "blocks", "", "the version's blocks, a JSON list (- reads stdin)")
	cmd.Flags().StringVar(&title, "title", "", "a new title (default: the page's own)")
	cmd.Flags().BoolVar(&notify, "notify", false, "push \"Page updated\" to your devices (default: quiet)")
	cmd.Flags().IntVar(&ifVersion, "if-version", 0, "publish only if this version is current (else exit 5)")
	cmd.Flags().BoolVar(&noRolling, "no-rolling", false, "at the version cap, refuse (exit 5) instead of dropping the oldest unreferenced version")
	return cmd
}
