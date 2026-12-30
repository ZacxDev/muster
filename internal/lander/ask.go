package lander

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/officership"
)

// Request is a request to land a pull request.
type Request struct {
	PR int
	// SHA, when given, must be the pull request's commit now: what the asker
	// believes it is asking for.
	SHA        string
	AskedBy    string
	AskHost    string
	AskSession string
}

// Refusal is a request the Lander did not take, in words for whoever asked.
type Refusal struct{ Why string }

func (r *Refusal) Error() string { return r.Why }

func refusef(format string, args ...any) error { return &Refusal{Why: fmt.Sprintf(format, args...)} }

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Prepare reads the pull request a request names and makes the change to
// queue, or a *Refusal. It decides nothing for later: every reading is made
// again before the change is tested, and again before it lands.
func Prepare(ctx context.Context, cfg Config, gh GitHub, r Request, now time.Time) (Change, error) {
	if r.PR <= 0 {
		return Change{}, refusef("name the pull request by its number")
	}
	if r.SHA != "" && !fullSHA.MatchString(r.SHA) {
		return Change{}, refusef("sha is the pull request's full 40-character commit")
	}
	pr, err := gh.PR(ctx, r.PR)
	if err != nil {
		return Change{}, fmt.Errorf("read pull request #%d: %w", r.PR, err)
	}
	switch {
	case pr.Merged:
		return Change{}, refusef("#%d is already merged", r.PR)
	case pr.State != "open":
		return Change{}, refusef("#%d is not open", r.PR)
	case pr.Draft:
		return Change{}, refusef("#%d is a draft: mark it ready for review first", r.PR)
	case !connectors.SameRepo(pr.BaseRepo, cfg.Repo) || pr.BaseRef != cfg.Base:
		return Change{}, refusef("#%d is not into %s", r.PR, cfg.Base)
	case !connectors.SameRepo(pr.HeadRepo, cfg.Repo):
		// 🔴 A FORK'S CODE NEVER RUNS on a branch of this repository.
		return Change{}, refusef("#%d comes from a fork: the Lander lands only branches of %s", r.PR, cfg.Repo)
	case !fullSHA.MatchString(pr.HeadSHA):
		return Change{}, fmt.Errorf("GitHub gave no commit for #%d", r.PR)
	case r.SHA != "" && r.SHA != pr.HeadSHA:
		return Change{}, refusef("#%d is at %s now, not %s: push or fetch first, then ask again", r.PR, short(pr.HeadSHA), short(r.SHA))
	}
	files, err := gh.PRFiles(ctx, r.PR)
	if err != nil {
		return Change{}, fmt.Errorf("list the files of #%d: %w", r.PR, err)
	}
	msgs, err := gh.PRCommitMessages(ctx, r.PR)
	if err != nil {
		return Change{}, fmt.Errorf("read the commits of #%d: %w", r.PR, err)
	}
	c := Change{PR: r.PR, HeadSHA: pr.HeadSHA, Title: clean(strings.ReplaceAll(pr.Title, "\n", " "), 300), AskedBy: clean(r.AskedBy, 200),
		AskHost: r.AskHost, AskSession: r.AskSession, State: Waiting, WaitingOn: "The Lander has not looked at it yet.", Files: len(files), AskedAt: now}
	if c.Title == "" {
		c.Title = fmt.Sprintf("Change %d", r.PR)
	}
	c.Core = len(officership.SensitiveFiles(cfg.CorePaths, files)) > 0
	for _, f := range files {
		c.HasTests = c.HasTests || (f.Status != "removed" && isTest(f.Path))
	}
	c.RevertsPRs, c.RevertsSHAs = Reverts(pr.Title, pr.Body, msgs)
	return c, nil
}

// isTest reports whether a path is a test, by the names this kind of
// repository gives them.
func isTest(p string) bool {
	b := path.Base(p)
	for _, suf := range []string{"_test.go", "_test.py", "-test.sh", "_test.sh"} {
		if strings.HasSuffix(b, suf) {
			return true
		}
	}
	if strings.HasPrefix(b, "test_") || strings.Contains(b, ".spec.") || strings.Contains(b, ".test.") {
		return true
	}
	for _, seg := range strings.Split(path.Dir(p), "/") {
		if seg == "tests" || seg == "test" || seg == "e2e" || seg == "testdata" {
			return true
		}
	}
	return false
}
