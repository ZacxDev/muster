package main

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// `content-set` — an owner's APPROVED CONTENT SETS (docs/plugins.md
// "Approved content sets"): scheduled posts the owner approves once, which the
// officer bound to the set's plugin then posts on their days.
//
//	muster content-set put example-relay --file set.json
//	muster content-set media 412 cover.jpg slide-1.jpg slide-2.jpg
//
// `put` posts the file, unchanged, to POST /api/plugins/{plugin}/content-sets:
// the set is created PENDING, and nothing is posted until the owner approves
// it on the Asks page (or relays the approval from a mirrored session).
// `media` binds an entry's media, in order, through POST
// /api/content-entries/{id}/media; each binding starts the entry's veto
// window. Both present the ordinary credential, which must be the owner's OWN
// personal API token (mst_…): the server refuses the shared hook token here,
// since any process holding it acts as user 1.

const (
	contentSetsRoute     = "/api/plugins/{plugin}/content-sets"
	contentEntryMediaRte = "/api/content-entries/{id}/media"
)

func newContentSetCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "content-set",
		Short: "Create an approved content set, and bind its entries' media",
	}
	cmd.AddCommand(newContentSetPutCmd(a), newContentSetMediaCmd(a))
	return cmd
}

func newContentSetPutCmd(a *app) *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "put <plugin> --file <set.json>",
		Short: "POST /api/plugins/{plugin}/content-sets — create a content set (pending until you approve it)",
		Long: `Create a content set of the plugin's scheduled posts, from a JSON file:

  {"officer": "marketing:main", "title": "…", "veto_hours": 72,
   "max_per_day_per_venue": 1, "expires_at": "<RFC 3339, at most 180 days>",
   "entries": [{"key": "d-001", "venue": "instagram", "target_kind": "post",
                "body": "…", "post_on": "YYYY-MM-DD", "tz": "<IANA zone>",
                "media_sha256": ["…"]}]}

Leave media_sha256 out of an entry for media bound later (content-set media).
The set is PENDING: nothing is posted until you approve it on the Asks page, Drafts tab (or the officer's page).
MUSTER_TOKEN must be your own personal API token (mst_…); the shared hook
token is refused.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if file == "" {
				return failf(exitUsage, "--file is required (- reads stdin)")
			}
			data, err := readBodyFile(file, cmd.InOrStdin())
			if err != nil {
				return err
			}
			path, err := expandPath(contentSetsRoute, map[string]string{"plugin": strings.TrimSpace(args[0])})
			if err != nil {
				return err
			}
			raw, err := a.call(cmd.Context(), request{method: http.MethodPost, path: path, raw: []byte(data),
				contentType: "application/json", cred: credHook})
			if err != nil {
				return err
			}
			return a.emit(raw)
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "the set's JSON, or - for stdin")
	return cmd
}

func newContentSetMediaCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "media <entry_id> <file>...",
		Short: "POST /api/content-entries/{id}/media — bind an entry's media, in order",
		Long: `Bind the media of one content entry, in the order given (a carousel's order).
Each file is a PNG, JPEG or WebP image (up to 5 MiB) or an MP4 (up to 16 MiB).
Binding again replaces the media and starts the entry's veto window again; an
entry that is vetoed or whose post was already approved keeps its media.
MUSTER_TOKEN must be your own personal API token (mst_…); the shared hook
token is refused.`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(strings.TrimSpace(args[0]), 10, 64)
			if err != nil || id <= 0 {
				return failf(exitUsage, "entry id %q is not a positive whole number", args[0])
			}
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			for _, f := range args[1:] {
				data, err := os.ReadFile(f)
				if err != nil {
					return wrapf(exitUsage, err, "reading %s", f)
				}
				part, err := mw.CreateFormFile("media", filepath.Base(f))
				if err != nil {
					return wrapf(exitUsage, err, "encoding %s", f)
				}
				if _, err := part.Write(data); err != nil {
					return wrapf(exitUsage, err, "encoding %s", f)
				}
			}
			if err := mw.Close(); err != nil {
				return wrapf(exitUsage, err, "encoding the upload")
			}
			path, err := expandPath(contentEntryMediaRte, map[string]string{"id": strconv.FormatInt(id, 10)})
			if err != nil {
				return err
			}
			raw, err := a.call(cmd.Context(), request{method: http.MethodPost, path: path, raw: buf.Bytes(),
				contentType: mw.FormDataContentType(), cred: credHook})
			if err != nil {
				return err
			}
			return a.emit(raw)
		},
	}
}
