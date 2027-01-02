package main

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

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
	cmd.AddCommand(newContentSetPutCmd(a), newContentSetMediaCmd(a), newContentPolicyCmd(a))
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
The set is PENDING: nothing is posted until you approve it on the Asks page.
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
			return postEntryMedia(cmd, a, contentEntryMediaRte, args)
		},
	}
}

// postEntryMedia uploads args[1:], in order, as the media of entry args[0]
// through route (a template naming {id}).
func postEntryMedia(cmd *cobra.Command, a *app, route string, args []string) error {
	return postEntryMediaAs(cmd, a, route, args, credHook)
}

// postEntryMediaAs is postEntryMedia presenting credential cred.
func postEntryMediaAs(cmd *cobra.Command, a *app, route string, args []string, cred credential) error {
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
	path, err := expandPath(route, map[string]string{"id": strconv.FormatInt(id, 10)})
	if err != nil {
		return err
	}
	raw, err := a.call(cmd.Context(), request{method: http.MethodPost, path: path, raw: buf.Bytes(),
		contentType: mw.FormDataContentType(), cred: cred})
	if err != nil {
		return err
	}
	return a.emit(raw)
}

// --- auto-approval policies (docs/plugins.md "Auto-approval policies") -------

const (
	contentPoliciesRoute    = "/api/plugins/{plugin}/content-policies"
	contentPoliciesListRte  = "/api/content-policies"
	contentPolicyDisableRte = "/api/content-policies/{id}/disable"
	agentContentSetsRoute   = "/agent/content-sets/{plugin}"
	agentContentMediaRoute  = "/agent/content-entries/{id}/media"
	// defaultPolicyVetoHours is `policy put`'s --veto-hours default: a day,
	// well above the server's floor of 2.
	defaultPolicyVetoHours = 24
)

func newContentPolicyCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "policy",
		Short: "Auto-approval policies: propose, list and disable (you enable one in your browser)",
		Long: `An auto-approval policy lets ONE authoring officer's content sets for one plugin
and posting officer be approved with no tap from you, within its terms. A set
qualifies only when an agent working a task that officer handed off files it
(muster agent content-set put); every post still waits out the veto window.

  muster content-set policy put <plugin> --posting-officer social:main \
      --author-officer content:main --venue instagram --max-entries 5 \
      --max-per-day 1 --max-per-week 5 --veto-hours 24 --days 30

--trust-host <host> lets sessions muster launched on that host for the author's
hand-offs file qualifying sets (any process of your user there could then file
one); --auto-start-repo owner/name (with --trust-host) starts the author's
hand-offs to that host in that repository with no tap, at most
--max-starts-per-week in any 7 days.

put stores the policy as PROPOSED: it approves nothing until you enable it on
the page it names (/plugins/content-policies), which asks for a recent
sign-in. Putting new terms stops the old ones until you enable it again.
disable stops new auto-approvals at once.`,
	}
	cmd.AddCommand(newContentPolicyPutCmd(a), newContentPolicyLsCmd(a), newContentPolicyDisableCmd(a))
	return cmd
}

func newContentPolicyPutCmd(a *app) *cobra.Command {
	var (
		posting, author                 string
		venues                          []string
		maxEntries, perDay, perWeek, vh int
		days                            int
		trustHost, autoRepo             string
		maxStarts                       int
	)
	cmd := &cobra.Command{
		Use:   "put <plugin>",
		Short: "POST /api/plugins/{plugin}/content-policies — propose a policy (you enable it in your browser)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if posting == "" || author == "" || len(venues) == 0 {
				return failf(exitUsage, "--posting-officer, --author-officer and at least one --venue are required")
			}
			if days < 1 {
				return failf(exitUsage, "--days is at least 1")
			}
			path, err := expandPath(contentPoliciesRoute, map[string]string{"plugin": strings.TrimSpace(args[0])})
			if err != nil {
				return err
			}
			body := map[string]any{"posting_officer": posting, "author_officer": author, "venues": venues,
				"max_entries_per_set": maxEntries, "max_sets_per_day": perDay, "max_sets_per_week": perWeek, "min_veto_hours": vh,
				"expires_at": time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour).Format(time.RFC3339)}
			if trustHost != "" {
				body["trusted_host"] = trustHost
			}
			if autoRepo != "" {
				body["auto_start"], body["auto_start_repo"], body["max_starts_per_week"] = true, autoRepo, maxStarts
			}
			raw, err := a.call(cmd.Context(), request{method: http.MethodPost, path: path, body: body, cred: credHook})
			if err != nil {
				return err
			}
			return a.emit(raw)
		},
	}
	f := cmd.Flags()
	f.StringVar(&posting, "posting-officer", "", "the officer the plugin is bound to, which posts the sets")
	f.StringVar(&author, "author-officer", "", "the officer whose handed-off tasks' sets this policy approves")
	f.StringSliceVar(&venues, "venue", nil, "a venue the sets may post to (repeat, or comma-separate)")
	f.IntVar(&maxEntries, "max-entries", 5, "the most posts one set may carry")
	f.IntVar(&perDay, "max-per-day", 1, "the most sets it approves in any 24 hours")
	f.IntVar(&perWeek, "max-per-week", 5, "the most sets it approves in any 7 days")
	f.IntVar(&vh, "veto-hours", defaultPolicyVetoHours, "the shortest veto window a set may carry (at least 2)")
	f.IntVar(&days, "days", 30, "how many days from now the policy expires (at most 180)")
	f.StringVar(&trustHost, "trust-host", "", "ONE host whose hand-off sessions muster launched may file sets this policy approves "+
		"(any process of your user on it could then file one)")
	f.StringVar(&autoRepo, "auto-start-repo", "", "with --trust-host: the author's hand-offs to that host in this repository (owner/name) "+
		"start with no tap")
	f.IntVar(&maxStarts, "max-starts-per-week", 5, "with --auto-start-repo: the most hand-offs it starts in any 7 days")
	return cmd
}

func newContentPolicyLsCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "ls",
		Short: "GET /api/content-policies — your auto-approval policies",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := a.call(cmd.Context(), request{method: http.MethodGet, path: contentPoliciesListRte, cred: credHook})
			if err != nil {
				return err
			}
			return a.emit(raw)
		},
	}
}

func newContentPolicyDisableCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "disable <id>",
		Short: "POST /api/content-policies/{id}/disable — stop a policy's auto-approvals now",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(strings.TrimSpace(args[0]), 10, 64)
			if err != nil || id <= 0 {
				return failf(exitUsage, "policy id %q is not a positive whole number", args[0])
			}
			path, err := expandPath(contentPolicyDisableRte, map[string]string{"id": strconv.FormatInt(id, 10)})
			if err != nil {
				return err
			}
			raw, err := a.call(cmd.Context(), request{method: http.MethodPost, path: path, cred: credHook})
			if err != nil {
				return err
			}
			return a.emit(raw)
		},
	}
}

// newAgentContentSetCmd is `muster agent content-set`: the AGENT DOOR, for an
// agent working a task an officer handed off. Its own token (the instance's
// MUSTER_TOKEN) is the identity: muster attributes the set to that officer
// from its own records, and approves it when its owner's policy holds.
func newAgentContentSetCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "content-set",
		Short: "File a content set as the calling agent (/agent/content-sets), under its officer's hand-off",
		Long: `For an agent working a task an officer handed off (officer_task_handoff).
put files the set; when your owner's auto-approval policy names that officer,
this plugin and the set's officer, and every term holds, it is approved at
once, and otherwise it waits for your owner. media binds the media of an
entry of a set this agent filed that named its media's hashes.

The token is MUSTER_AGENT_TOKEN when set (a session muster launched on a host
your owner's policy trusts, for an officer's hand-off), else the agent's own
MUSTER_HOOK_TOKEN (a pod agent).`,
	}
	put := &cobra.Command{
		Use:   "put <plugin> --file <set.json>",
		Short: "POST /agent/content-sets/{plugin} — file a content set under this agent's hand-off chain",
		Args:  cobra.ExactArgs(1),
	}
	var file string
	put.Flags().StringVar(&file, "file", "", "the set's JSON (as content-set put takes it), or - for stdin")
	put.RunE = func(cmd *cobra.Command, args []string) error {
		if file == "" {
			return failf(exitUsage, "--file is required (- reads stdin)")
		}
		data, err := readBodyFile(file, cmd.InOrStdin())
		if err != nil {
			return err
		}
		path, err := expandPath(agentContentSetsRoute, map[string]string{"plugin": strings.TrimSpace(args[0])})
		if err != nil {
			return err
		}
		raw, err := a.call(cmd.Context(), request{method: http.MethodPost, path: path, raw: []byte(data),
			contentType: "application/json", cred: credContentAuthor})
		if err != nil {
			return err
		}
		return a.emit(raw)
	}
	media := &cobra.Command{
		Use:   "media <entry_id> <file>...",
		Short: "POST /agent/content-entries/{id}/media — bind the named media of an entry of a set this agent filed",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return postEntryMediaAs(cmd, a, agentContentMediaRoute, args, credContentAuthor)
		},
	}
	cmd.AddCommand(put, media)
	return cmd
}
