package api

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// WHICH LIVE SESSIONS ARE ON A REPOSITORY (route_exact_target.go's banner,
// its repository rule; fleet_find's repo).
//
// A session is on repository R ("<owner>/<name>", lower-cased) when:
//
//   - its window's checkout's origin is R, as its host reports it
//     (mirror.SessionView.GitHubRepo), or
//   - muster recorded it creating a pull request of R, still inside
//     plugins.PRSessionRetention (session_prs: PRSessionStore.SessionPRs; a push
//     counts only through its pull request, so a branch merely pushed to R does
//     not put a session on R).
//
// The checkout FOLDER's name (SessionView.Repo) is never matched: it is a
// folder, not a repository, and the same word can name both.
//
// A repository is read out of a text STRUCTURALLY only (textRepos): an
// "<owner>/<name>" token, or a github.com/<owner>/<name> URL. A bare word
// ("HQ", "ledger") names none, and a token that names no repository one of the
// owner's live sessions is on finds nothing.
// ---------------------------------------------------------------------------

var (
	// repoURL is a GitHub repository's URL, any path after it.
	repoURL = regexp.MustCompile(`(?i)\bgithub\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)`)
	// repoToken is an "<owner>/<name>" token standing alone: not part of a
	// longer path or URL on either side, and not a pull request mention
	// ("<owner>/<repo>#N", which prroute.Mentions reads).
	repoToken = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.\-/:@])([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)(?:$|[^A-Za-z0-9_.\-/#@])`)
)

// maxTextRepos bounds how many repositories textRepos reads from one text: a
// message is bounded work however many paths it spells.
const maxTextRepos = 20

// textRepos is the repositories text names structurally, lower-cased and
// distinct, in order (URLs first), at most maxTextRepos. A trailing '.' ends a
// sentence, not the name.
func textRepos(text string) []string {
	var out []string
	add := func(owner, name string) {
		out = appendRepo(out, owner+"/"+strings.TrimRight(name, "."))
	}
	for _, g := range repoURL.FindAllStringSubmatch(text, -1) {
		if len(out) >= maxTextRepos {
			break
		}
		add(g[1], strings.TrimSuffix(g[2], ".git"))
	}
	// Word by word: the token pattern takes the character on each side, so
	// over the whole text two tokens one character apart would hide the second.
	for _, w := range strings.FieldsFunc(text, isRepoWordBreak) {
		if len(out) >= maxTextRepos {
			break
		}
		if g := repoToken.FindStringSubmatch(w); g != nil {
			add(g[1], g[2])
		}
	}
	return out
}

// isRepoWordBreak is what separates textRepos' words: space, and the
// punctuation prose puts around a name.
func isRepoWordBreak(r rune) bool {
	return strings.ContainsRune(" \t\r\n,;()[]<>`\"'", r)
}

// appendRepo is out with repo appended, lower-cased, when it is a GitHub
// repository's name (mirror.ValidGitHubRepo) and not already in out.
func appendRepo(out []string, repo string) []string {
	r := strings.ToLower(strings.TrimSpace(repo))
	if !mirror.ValidGitHubRepo(r) || slices.Contains(out, r) || len(out) >= maxTextRepos {
		return out
	}
	return append(out, r)
}

// addRepoTargets adds to x every one of the owner's online mirrored Claude
// Code sessions on one of repos (the rule above), with why: "repo <R>: its
// checkout's origin" and "repo <R>: created pull request <R>#N". A failed read
// of the sessions' pull requests fails x (failed, failedRepos): nothing is
// known, never a partial answer that could read as exactly one. ctx acts as
// the owner.
func (s *Server) addRepoTargets(ctx context.Context, repos []string, x *exactTargets) {
	var keys []string
	origin := map[string]string{}
	for _, e := range s.mirrorClaudeEntries(ctx) {
		if _, seen := origin[e.ClaudeSession]; seen {
			continue
		}
		origin[e.ClaudeSession] = strings.ToLower(e.GitHubRepo)
		keys = append(keys, e.ClaudeSession)
	}
	if len(keys) == 0 {
		return
	}
	var prs map[string][]string
	if s.ext.PRSessions != nil {
		var err error
		if prs, err = s.ext.PRSessions.SessionPRs(ctx, keys, s.now().Add(-plugins.PRSessionRetention)); err != nil {
			s.logger.Printf("routes: the sessions' pull requests, for a repository: %v", err)
			x.failed, x.failedRepos = true, true
			return
		}
	}
	for _, repo := range repos {
		for _, sid := range keys {
			sub := focus.MirrorSubject(sid).String()
			if origin[sid] == repo {
				x.add(sub, "repo "+repo+": its checkout's origin")
			}
			for _, ref := range prs[sid] {
				if strings.HasPrefix(ref, repo+"#") {
					x.add(sub, "repo "+repo+": created pull request "+ref)
				}
			}
		}
	}
}
