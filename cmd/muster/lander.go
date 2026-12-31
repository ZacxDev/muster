package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ZacxDev/muster/internal/landreview"
	"github.com/ZacxDev/muster/internal/landverdict"
)

// `lander …` — the merge queue (docs/lander.md): ask for a pull request to be
// landed, read the queue, hold a change, stop everything, and do the reviews
// that are due on this machine.
//
// 🔴 NO VERB HERE LETS ANYTHING THROUGH. Starting the Lander, letting a held
// change go on and overruling a reviewer are its owner's page's alone.

const (
	landerRoute        = "/api/lander"
	landerChangesRoute = "/api/lander/changes"
	landerChangeRoute  = "/api/lander/changes/{pr}"
	landerHoldRoute    = "/api/lander/changes/{pr}/hold"
	landerStopRoute    = "/api/lander/stop"
	landerClaimRoute   = "/api/lander/reviews/claim"
	landerVerdictRoute = "/api/lander/reviews/{id}/verdict"
)

// exitWaitingOnSetup is EX_TEMPFAIL: what a scheduled host job exits with when
// it waits on setup, which is not a failure (docs/host-jobs.md).
const exitWaitingOnSetup = 75

func newLanderCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "lander",
		Short: "The merge queue: ask for a pull request to be landed, read the queue, hold a change, stop it, do its reviews",
		Long: `The Lander is the one way a change reaches the main branch: it tests a pull
request on top of main, has two independent reviewers read it, and lands exactly
the commit that was tested (docs/lander.md).

Nothing here can start it, let a held change go on, or overrule a reviewer: that
is its owner's, on the Lander's page.`,
	}
	cmd.AddCommand(newLanderAskCmd(a), newLanderStatusCmd(a), newLanderHoldCmd(a), newLanderStopCmd(a), newLanderReviewCmd(a))
	return cmd
}

func (a *app) landerCall(cmd *cobra.Command, method, tmpl string, params map[string]string, body any) error {
	path, err := expandPath(tmpl, params)
	if err != nil {
		return err
	}
	raw, err := a.call(cmd.Context(), request{method: method, path: path, body: body, cred: credHook})
	if err != nil {
		return err
	}
	return a.emit(raw)
}

func landerPRArg(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(s, "#"))
	if err != nil || n <= 0 {
		return 0, wrapf(exitUsage, nil, "%q is not a pull request's number", s)
	}
	return n, nil
}

func newLanderAskCmd(a *app) *cobra.Command {
	var sha string
	cmd := &cobra.Command{
		Use:   "ask <pr>",
		Short: "POST " + landerChangesRoute + " — ask for a pull request to be landed, at the commit it is at now",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := landerPRArg(args[0])
			if err != nil {
				return err
			}
			body := map[string]any{"pr": n}
			if sha != "" {
				body["sha"] = sha
			}
			return a.landerCall(cmd, http.MethodPost, landerChangesRoute, nil, body)
		},
	}
	cmd.Flags().StringVar(&sha, "sha", "", "the full commit you believe it is at: another one is refused")
	return cmd
}

func newLanderStatusCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "status [pr]",
		Short: "GET " + landerRoute + " — the queue; with a number, that pull request's newest request and its reviews",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return a.landerCall(cmd, http.MethodGet, landerRoute, nil, nil)
			}
			n, err := landerPRArg(args[0])
			if err != nil {
				return err
			}
			return a.landerCall(cmd, http.MethodGet, landerChangeRoute, map[string]string{"pr": strconv.Itoa(n)}, nil)
		},
	}
}

func newLanderHoldCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "hold <pr>",
		Short: "POST " + landerHoldRoute + " — hold a change; only its owner lets it go on, on the Lander's page",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := landerPRArg(args[0])
			if err != nil {
				return err
			}
			return a.landerCall(cmd, http.MethodPost, landerHoldRoute, map[string]string{"pr": strconv.Itoa(n)}, nil)
		},
	}
}

func newLanderStopCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "POST " + landerStopRoute + " — stop the Lander: nothing is tested and nothing lands until its owner starts it on its page",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.landerCall(cmd, http.MethodPost, landerStopRoute, nil, nil)
		},
	}
}

// --- the reviews ----------------------------------------------------------------

func newLanderReviewCmd(a *app) *cobra.Command {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".muster", "reviewers")
	claude := landreview.Reviewer{Vendor: landverdict.Claude}
	codex := landreview.Reviewer{Vendor: landverdict.Codex}
	var keyFile, cache string
	var readOnly []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "review",
		Short: "POST " + landerClaimRoute + " — do the reviews that are due, with this machine's Claude and Codex, and exit",
		Long: `Does every review the Lander has due, then exits: run it as a scheduled host job
(docs/lander.md, "The reviewers"). Each review is a fresh run of the vendor's
command line on its own subscription sign-in, in a sandbox that shows it the
change and the code it applies to and nothing else of this machine. It needs
bubblewrap (bwrap) and git.

stdout is one Markdown block for the job's page; --json gives the result as
JSON instead. Exit 75 when a
reviewer is not set up here yet.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			b, err := os.ReadFile(keyFile)
			key := strings.TrimSpace(string(b))
			if err != nil || key == "" {
				fmt.Fprintf(a.stderr, "muster-reason: the reviewers' key is not on this machine yet (%s)\n", keyFile)
				return wrapf(exitWaitingOnSetup, nil, "no reviewers' key in %s", keyFile)
			}
			// Resolved here, once: the two reviewers call the server side by side,
			// and the first call is what reads the configuration.
			if _, err := a.api(); err != nil {
				return err
			}
			claude.ReadOnly, codex.ReadOnly = readOnly, readOnly
			res := landreview.Run(cmd.Context(), landerQueue{a, key}, landreview.Git{Cache: cache,
				URL: func(repo string) string { return "https://github.com/" + repo + ".git" }}, []landreview.Reviewer{claude, codex})
			if asJSON {
				raw, err := json.Marshal(res)
				if err != nil {
					return wrapf(exitServerError, err, "encoding the result")
				}
				if err := a.emit(raw); err != nil {
					return err
				}
			} else if _, err := fmt.Fprint(a.stdout, res.Text()); err != nil {
				return wrapf(exitServerError, err, "writing stdout")
			}
			if len(res.NotReady) > 0 {
				fmt.Fprintf(a.stderr, "muster-reason: %s\n", strings.Join(res.NotReady, "; "))
				return wrapf(exitWaitingOnSetup, nil, "a reviewer is not set up on this machine")
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&asJSON, "json", false, "print the result as JSON, not as the job page's text")
	f.StringVar(&keyFile, "key-file", filepath.Join(dir, "key"), "the file holding the reviewers' key (the server's MUSTER_LANDER_REVIEW_KEY)")
	f.StringVar(&cache, "cache", filepath.Join(home, ".cache", "muster", "lander-review"), "where the repository's own clone is kept")
	f.StringVar(&claude.Program, "claude", "claude", "the Claude Code program")
	f.StringVar(&claude.Login, "claude-login", filepath.Join(dir, "claude"), "a directory of its own holding Claude's sign-in for reviews (CLAUDE_CONFIG_DIR)")
	f.StringVar(&claude.Model, "claude-model", "", "Claude's model (default: the program's)")
	f.StringVar(&claude.Effort, "claude-effort", "high", "Claude's effort")
	f.StringVar(&codex.Program, "codex", "codex", "the Codex program")
	f.StringVar(&codex.Login, "codex-login", filepath.Join(dir, "codex"), "a directory of its own holding Codex's sign-in for reviews (CODEX_HOME)")
	f.StringVar(&codex.Model, "codex-model", "", "Codex's model (default: the program's)")
	f.StringVar(&codex.Effort, "codex-effort", "high", "Codex's effort")
	f.StringArrayVar(&readOnly, "show", nil, "one more path the programs need to run, shown to them read-only (repeatable)")
	return cmd
}

// landerQueue is the server's side of the reviews, over the API.
type landerQueue struct {
	a   *app
	key string
}

func (q landerQueue) Claim(ctx context.Context, vendor string) (landverdict.Claim, bool, error) {
	raw, err := q.a.call(ctx, request{method: http.MethodPost, path: landerClaimRoute, body: map[string]string{"key": q.key, "vendor": vendor}, cred: credHook})
	if err != nil {
		return landverdict.Claim{}, false, err
	}
	var out struct {
		Review *landverdict.Claim `json:"review"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return landverdict.Claim{}, false, wrapf(exitNonJSON, err, "the server's answer is not a review")
	}
	if out.Review == nil {
		return landverdict.Claim{}, false, nil
	}
	return *out.Review, true, nil
}

func (q landerQueue) Finish(ctx context.Context, c landverdict.Claim, a landverdict.Answer) error {
	path, err := expandPath(landerVerdictRoute, map[string]string{"id": strconv.FormatInt(c.ID, 10)})
	if err != nil {
		return err
	}
	body := map[string]any{"key": q.key, "lease": c.Lease, "why": a.Why}
	if a.Cannot != nil {
		body["cannot"] = a.Cannot
	}
	if a.Verdict != nil {
		b, err := json.Marshal(a.Verdict)
		if err != nil {
			return err
		}
		body["verdict"] = string(b)
	}
	_, err = q.a.call(ctx, request{method: http.MethodPost, path: path, body: body, cred: credHook})
	return err
}
