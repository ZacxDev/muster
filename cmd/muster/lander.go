package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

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
	claudeB := landreview.Reviewer{Vendor: landverdict.ClaudeB}
	codex := landreview.Reviewer{Vendor: landverdict.Codex}
	var keyFile, cache, claudeProgram string
	var readOnly []string
	var asJSON, sameModel bool
	cmd := &cobra.Command{
		Use:   "review",
		Short: "POST " + landerClaimRoute + " — do the reviews that are due, with this machine's Claude or Codex, and exit",
		Long: `Does every review the Lander has due, then exits: run it as a scheduled host job
(docs/lander.md, "The reviewers"). Each review is a fresh run of the vendor's
command line on its own subscription sign-in, in a sandbox that shows it the
change and the code it applies to and nothing else of this machine. It needs
bubblewrap (bwrap) and git.

The server says which two reviewers it wants (MUSTER_LANDER's "reviewers"), and
only those are run: claude, codex, or claude-b, a second Claude with a sign-in
and a model of its own. Two Claudes with one sign-in are refused, and so are two
with one model unless you pass --same-model.

stdout is one Markdown block for the job's page; --json gives the result as
JSON instead. Exit 0 when reviews were done, when none was due or wanted any
more, and when a reviewer's allowance is used up; 75 when a reviewer is not set up
here yet; another code when nothing was reviewed because something went wrong (a
wrong key, the server not reached, a sign-in refused). Stopped by a signal, it gives
the review it is doing back to the server.`,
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
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGTERM, os.Interrupt)
			defer stop()
			q := &landerQueue{a: a, key: key}
			names, err := q.Reviewers(ctx)
			if exitCodeFor(err) == exitAuth {
				return wrapf(exitAuth, nil, "the server refused this machine: the reviewers' key in %s is not its MUSTER_LANDER_REVIEW_KEY, or %s is not an access key of the Lander's owner", keyFile, envToken)
			}
			if err != nil {
				return err
			}
			claude.Program, claudeB.Program = claudeProgram, claudeProgram
			if landverdict.IsClaude(names[0]) && landverdict.IsClaude(names[1]) {
				claude.Model, claudeB.Model = cmp.Or(claude.Model, "opus"), cmp.Or(claudeB.Model, "fable")
			}
			var reviewers []landreview.Reviewer
			for _, r := range []landreview.Reviewer{claude, claudeB, codex} {
				if slices.Contains(names, r.Vendor) {
					r.ReadOnly = readOnly
					reviewers = append(reviewers, r)
				}
			}
			if err := landreview.Together(reviewers, sameModel); err != nil {
				return wrapf(exitUsage, nil, "%v", err)
			}
			res := landreview.Run(ctx, q, landreview.Git{Cache: cache,
				URL: func(repo string) string { return "https://github.com/" + repo + ".git" }}, reviewers)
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
			if res.Failed() {
				return wrapf(exitServerError, nil, "nothing was reviewed: %s", strings.Join(res.Problems, "; "))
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
	f.BoolVar(&sameModel, "same-model", false, "let two Claude reviewers use the same model, which makes them less than two opinions")
	f.StringVar(&claude.Login, "claude-login", filepath.Join(dir, "claude"), "a directory of its own holding Claude's sign-in for reviews (CLAUDE_CONFIG_DIR)")
	f.StringVar(&claude.Model, "claude-model", "", "Claude's model (default: the program's; opus beside claude-b)")
	f.StringVar(&claude.Effort, "claude-effort", "high", "Claude's effort")
	f.StringVar(&claudeB.Login, "claude-b-login", filepath.Join(dir, "claude-b"), "a directory of its own holding the second Claude's sign-in for reviews (CLAUDE_CONFIG_DIR)")
	f.StringVar(&claudeB.Model, "claude-b-model", "", "the second Claude's model (default: fable beside claude, else the program's)")
	f.StringVar(&claudeB.Effort, "claude-b-effort", "high", "the second Claude's effort")
	f.StringVar(&claudeProgram, "claude", "claude", "the Claude Code program, for either Claude")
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
	// old: the server is from before it said who its reviewers are, and refuses
	// a field it does not know.
	old bool
}

// landerClaimed is the claim route's answer.
type landerClaimed struct {
	Review    *landverdict.Claim `json:"review"`
	Reviewers []string           `json:"reviewers"`
}

func (q *landerQueue) claim(ctx context.Context, vendor string) (out landerClaimed, err error) {
	raw, err := q.a.call(ctx, request{method: http.MethodPost, path: landerClaimRoute, body: map[string]string{"key": q.key, "vendor": vendor}, cred: credHook})
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, wrapf(exitNonJSON, err, "the server's answer is not a review")
	}
	return out, nil
}

// Reviewers is the two the server wants. It is asked with no reviewer's name,
// for which there is never a review.
func (q *landerQueue) Reviewers(ctx context.Context) ([]string, error) {
	out, err := q.claim(ctx, "")
	if err != nil {
		return nil, err
	}
	if q.old = len(out.Reviewers) == 0; q.old {
		return landverdict.Default(), nil
	}
	if err := landverdict.CheckPair(out.Reviewers); err != nil {
		return nil, wrapf(exitServerError, nil, "the server wants the reviewers %s, which this muster does not know: update it", strings.Join(out.Reviewers, " and "))
	}
	return out.Reviewers, nil
}

func (q *landerQueue) Claim(ctx context.Context, vendor string) (landverdict.Claim, bool, error) {
	out, err := q.claim(ctx, vendor)
	if err != nil {
		return landverdict.Claim{}, false, err
	}
	if out.Review == nil {
		return landverdict.Claim{}, false, nil
	}
	return *out.Review, true, nil
}

func (q *landerQueue) Finish(ctx context.Context, c landverdict.Claim, a landverdict.Answer) error {
	path, err := expandPath(landerVerdictRoute, map[string]string{"id": strconv.FormatInt(c.ID, 10)})
	if err != nil {
		return err
	}
	body := map[string]any{"key": q.key, "lease": c.Lease, "why": a.Why}
	if a.Trouble != "" && !q.old {
		body["trouble"] = a.Trouble
	}
	if a.Stopped && !q.old {
		body["stopped"] = true
	}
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
	if exitCodeFor(err) == exitConflict { // handleLanderVerdict: lander.ErrStale
		return landreview.ErrNotWanted
	}
	return err
}
