package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ZacxDev/muster/internal/pages"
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
// 3), as any process holding it acts as user 1. Quiet by default and always
// rolling, as the route is.

const pageVersionsRoute = "/api/pages/{id}/versions"

// pageAssetsRoute is `page asset add`'s route (docs/pages.md "Assets").
const pageAssetsRoute = "/api/pages/{id}/assets"

func newPageCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "page",
		Short: "Publish a new version of one of your pages, or attach a file to one (shareable pages)",
	}
	asset := &cobra.Command{Use: "asset", Short: "A page's assets: files its blocks and script use"}
	asset.AddCommand(newPageAssetAddCmd(a))
	cmd.AddCommand(newPagePublishCmd(a), asset)
	return cmd
}

// newPageAssetAddCmd wraps POST /api/pages/{id}/assets: attach one file to
// one of your pages, from a script or an agent holding your personal token.
func newPageAssetAddCmd(a *app) *cobra.Command {
	var name, typ string
	cmd := &cobra.Command{
		Use:   "add <page-id> <file>",
		Short: "POST " + pageAssetsRoute + " — attach a file to your page (your own personal token)",
		Long: `Attach one file to one of your pages, and print its ref (asset:<id>): an
image, video or audio file, a 3D model, a script, stylesheet, font,
WebAssembly module or data file. Its type is read from its bytes; --type (or,
without it, the file's extension) says which it is when the bytes alone
cannot (a .js, .css, .json or .csv is text either way), and a type the bytes
do not allow is refused. A version that uses the ref shows it: publish one
with ` + "`muster page publish`" + `.

MUSTER_TOKEN must be your own personal API token (mst_…); the shared hook
token is refused (exit 3). Another person's page, or a team's, is not found
(exit 4). A file over the server's cap, or one that does not fit in the
page's room, is refused (exit 2).`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(strings.TrimSpace(args[0]), 10, 64)
			if err != nil || id <= 0 {
				return failf(exitUsage, "page id %q is not a positive whole number", args[0])
			}
			data, err := os.ReadFile(args[1])
			if err != nil {
				return wrapf(exitUsage, err, "reading %s", args[1])
			}
			if len(data) == 0 {
				return failf(exitUsage, "%s is empty", args[1])
			}
			filename := strings.TrimSpace(name)
			if filename == "" {
				filename = filepath.Base(args[1])
			}
			ct := pages.DeclaredAssetType(args[1], typ)
			if ct == "" {
				ct = "application/octet-stream"
			}
			path, err := expandPath(pageAssetsRoute, map[string]string{"id": strconv.FormatInt(id, 10)})
			if err != nil {
				return err
			}
			out, err := a.call(cmd.Context(), request{method: http.MethodPost, path: path, query: url.Values{"filename": {filename}},
				raw: data, contentType: ct, cred: credHook})
			if err != nil {
				return err
			}
			return a.emit(out)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "the name to store the file under (default: the file's own name)")
	cmd.Flags().StringVar(&typ, "type", "", "the file's type, e.g. text/javascript (default: from its extension, else its bytes)")
	return cmd
}

func newPagePublishCmd(a *app) *cobra.Command {
	var blocksFile, title, summary, cover, preview, previewVideo string
	var notify bool
	var ifVersion int
	cmd := &cobra.Command{
		Use:   "publish <page-id> [--blocks <file.json|->]",
		Short: "POST " + pageVersionsRoute + " — publish the next version of your page and make it current",
		Long: `Publish the next version of one of your pages: the blocks are a JSON list,
checked as page_update checks them, and the new version is current at once —
every link of the page shows it. Without --blocks the page keeps its current
blocks, and only what the other flags name changes: at least one of --summary,
--cover, --preview and --preview-video, and --title beside them.

Posted in a chat, a shared page's link shows a picture from the page: its
cover, or the first image it shows. --preview title keeps every image out of
it; --preview-video names a short MP4 (H.264) an app may play there. Chat apps
keep their copy, even after you revoke the link.

Quiet by default: --notify sends "Page updated" to your devices (under its
toggle and this token's own rate cap). Always rolling: a page at the version
cap drops its oldest version nothing references. --if-version N publishes only
if version N is current, else exit 5 naming the current one, writing nothing.

MUSTER_TOKEN must be your own personal API token (mst_…); the shared hook
token is refused (exit 3). Another person's page, or a team's, is not found
(exit 4).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(strings.TrimSpace(args[0]), 10, 64)
			if err != nil || id <= 0 {
				return failf(exitUsage, "page id %q is not a positive whole number", args[0])
			}
			body, extras := map[string]any{}, false
			for flag, value := range map[string]string{"title": title, "summary": summary, "cover": cover, "preview": preview, "preview-video": previewVideo} {
				if cmd.Flags().Changed(flag) {
					body[strings.ReplaceAll(flag, "-", "_")] = value
					extras = extras || flag != "title"
				}
			}
			if blocksFile == "" && (cmd.Flags().Changed("blocks") || !extras) {
				return failf(exitUsage, "--blocks is required: a JSON file of the page's blocks (- reads stdin), unless --summary, --cover, --preview or --preview-video says what to change")
			}
			if blocksFile != "" {
				data, err := readBodyFile(blocksFile, cmd.InOrStdin())
				if err != nil {
					return err
				}
				raw := json.RawMessage(strings.TrimSpace(data))
				if !json.Valid(raw) {
					return failf(exitUsage, "--blocks %s is not JSON: give a JSON list of blocks", blocksFile)
				}
				body["blocks"] = raw
			}
			if notify {
				body["notify"] = true
			}
			if cmd.Flags().Changed("if-version") {
				body["if_version"] = ifVersion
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
	cmd.Flags().StringVar(&blocksFile, "blocks", "", "the version's blocks, a JSON list (- reads stdin; default: the page's current ones)")
	cmd.Flags().StringVar(&title, "title", "", "a new title (default: the page's own)")
	cmd.Flags().StringVar(&summary, "summary", "", "one plain line saying what the page is, shown wherever it is linked (default: the page's own; \"\" removes it)")
	cmd.Flags().StringVar(&cover, "cover", "", "the picture that stands for the page, in a chat's preview of its link and where another page links it: one of its image assets, asset:<id> (default: the page's own; \"\" removes it)")
	cmd.Flags().StringVar(&preview, "preview", "", "\"title\": the link's preview is a plain card with the title and nothing from the page (default: as it is; \"\" shows a picture from the page)")
	cmd.Flags().StringVar(&previewVideo, "preview-video", "", "a short video the link's preview may play: one of the page's MP4 assets, asset:<id> (default: the page's own; \"\" removes it)")
	cmd.Flags().BoolVar(&notify, "notify", false, "push \"Page updated\" to your devices (default: quiet)")
	cmd.Flags().IntVar(&ifVersion, "if-version", 0, "publish only if this version is current (else exit 5)")
	return cmd
}
