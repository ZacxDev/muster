package lander

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/landverdict"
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
		if errors.Is(err, officership.ErrTooLong) {
			return Change{}, refusef(tooLarge, r.PR)
		}
		return Change{}, fmt.Errorf("list the files of #%d: %w", r.PR, err)
	}
	size := 0
	for _, f := range files {
		size += len(f.Patch)
	}
	if size > landverdict.MaxDiff {
		return Change{}, refusef(tooLarge, r.PR)
	}
	commits, err := gh.PRCommits(ctx, r.PR)
	if err != nil {
		return Change{}, fmt.Errorf("read the commits of #%d: %w", r.PR, err)
	}
	var msgs []string
	shas := []string{pr.HeadSHA}
	for _, c := range commits {
		msgs = append(msgs, c.Message)
		if fullSHA.MatchString(c.SHA) && c.SHA != pr.HeadSHA {
			shas = append(shas, c.SHA)
		}
	}
	c := Change{PR: r.PR, HeadSHA: pr.HeadSHA, Title: clean(strings.ReplaceAll(pr.Title, "\n", " "), 300), AskedBy: clean(r.AskedBy, 200),
		AskHost: r.AskHost, AskSession: r.AskSession, State: Waiting, WaitingOn: "The Lander has not looked at it yet.", Files: len(files), AskedAt: now}
	if c.Title == "" {
		c.Title = fmt.Sprintf("Change %d", r.PR)
	}
	c.Diff, c.Paths, c.Content = diffKey(files), pathsOf(files), contentOf(files)
	c.Tokens = tokensOf(shas, c.Diff, clean(pr.HeadRef, 300))
	if c.Comments, err = readComments(ctx, gh, r.PR); err != nil {
		return Change{}, fmt.Errorf("read the comments of #%d: %w", r.PR, err)
	}
	c.GateFiles = officership.SensitiveFiles(cfg.GatePaths, files)
	for _, f := range officership.SensitiveFiles(cfg.WatchedPaths, files) {
		if !slices.Contains(c.GateFiles, f) {
			c.WatchedFiles = append(c.WatchedFiles, f)
		}
	}
	c.Core = len(c.GateFiles) > 0 || len(c.WatchedFiles) > 0 || len(officership.SensitiveFiles(cfg.CorePaths, files)) > 0
	if len(c.GateFiles) > 0 {
		say := sayTooMany // more than GitHub lists in one comparison
		if len(files) < 300 && len(commits) < 250 {
			if say, err = gateRule(ctx, cfg, gh, pr.HeadSHA); err != nil {
				return Change{}, fmt.Errorf("read what #%d does to the checks: %w", r.PR, err)
			}
		}
		c.GateRule = &say
	}
	for _, f := range files {
		c.HasTests = c.HasTests || (f.Status != "removed" && isTest(f.Path))
	}
	c.RevertsPRs, c.RevertsSHAs = Reverts(pr.Title, pr.Body, msgs)
	return c, nil
}

// readComments is what GitHub shows of pull request n's comments: those there
// are, what they said before they were edited, and that some were deleted. 🔴
// THE DELETIONS ARE READ FIRST: a comment deleted between the two is then missing
// from the second and told by the next look, never missed.
func readComments(ctx context.Context, gh GitHub, n int) (Comments, error) {
	past, err := gh.CommentTrail(ctx, n)
	if err != nil {
		return Comments{}, err
	}
	all, err := gh.PRComments(ctx, n)
	if err != nil {
		return Comments{}, err
	}
	return commentsOf(all, past), nil
}

// commentsOf is what comments and what became of others say about holding.
func commentsOf(all []officership.Comment, past officership.CommentTrail) (cs Comments) {
	for _, c := range all {
		cs.Keys = append(cs.Keys, c.Key)
	}
	for _, c := range officership.HoldComments(all) {
		cs.Marks = append(cs.Marks, Mark{Key: c.Key, By: ByComment})
	}
	for _, k := range past.EditedHolds {
		if !slices.ContainsFunc(cs.Marks, func(m Mark) bool { return m.Key == k }) {
			cs.Marks = append(cs.Marks, Mark{Key: k, By: ByComment, Was: true})
		}
	}
	for _, id := range past.Deleted {
		cs.Marks = append(cs.Marks, Mark{Key: "deleted/" + id, By: ByDeleted})
	}
	return cs
}

// pathsOf is every file a change touches, a moved one under both names.
func pathsOf(files []officership.File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Path)
		if f.Previous != "" {
			out = append(out, f.Previous)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

const tooLarge = "#%d is too large to be reviewed: split it into smaller pull requests, and ask for each"

// diffKey names a whole diff by its content: the same change under other
// commits (a rebase, a new branch) has the same key. A file GitHub shows no
// diff of (a binary, a very long one) counts by its content's id, so one such
// file does not take the whole key away; "" only when there is no such id.
func diffKey(files []officership.File) string {
	var lines []string
	for _, f := range files {
		what := f.Patch
		if what == "" {
			if f.SHA == "" {
				return ""
			}
			what = "content " + f.SHA
		}
		lines = append(lines, fmt.Sprintf("%q %q %q %q", f.Status, f.Previous, f.Path, what))
	}
	if len(lines) == 0 {
		return ""
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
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
