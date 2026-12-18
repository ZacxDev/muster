package focus

import (
	"strings"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE ONE REPOSITORY RULE (RepoOf): which repository a session works in,
// decided in CODE from what muster already knows — never asked of the
// summarizer. Every surface that names or groups sessions by repository calls
// it: fleet_list / fleet_view and focus_search / fleet_search rows
// (`repository`), the Work report's sections and its chief and owner rows
// (internal/api fleet_report), and the switcher dock's and the search
// palette's repo chip (internal/ui switcherItems: the checkout plus the
// session's newest pull requests' repositories as fleet_list reads them, kept
// in internal/api's cache, session_repo_cache.go, so a page render reads
// none; the checkout alone on a cache miss or with the fleet digest off).
//
// The first of these that names one wins:
//
//  1. a vote (repoOfPRs) among prRepos — the repositories (<owner>/<name>)
//     of the session's pull requests, one entry per pull request, NEWEST
//     FIRST — with ONE more vote for its checkout's repository (githubRepo,
//     else repo, when that is an <owner>/<name>): the repository with the
//     most votes. The PRs are where the work lands, so a session whose
//     window sits in one checkout but opens its pull requests in other
//     repositories (a hub or infra checkout driving work elsewhere) is
//     grouped with the work, not with the folder it sits in. The checkout's
//     vote is for the work no pull request records — a repository deployed
//     by committing straight to its trunk opens none — so ONE pull request
//     elsewhere only ties it, and the tie is the checkout's; two outvote
//     it. The report passes every PR in its window; fleet_list and
//     fleet_search pass the session's newest RepoRecentPRs;
//  2. githubRepo — the GitHub <owner>/<name> a mirrored window's checkout's
//     origin names (mirror.SessionView.GitHubRepo): the repository itself,
//     even in a worktree or a folder named otherwise;
//  3. repo — when it is an <owner>/<name> (mirror.ValidGitHubRepo): a
//     dispatched agent's repository (agents.Agent.Repo).
//
// 🔴 NOT A FOLDER'S NAME: a mirrored window's repo (mirror.SessionView.Repo)
// is its checkout FOLDER's base name — or, outside any repository, its
// working directory's ("2026", a home directory). With no GitHub repository
// from the origin and no pull request's, that names a folder, not a
// repository, so RepoOf names NONE ("") and every surface draws no
// repository: no chip in the dock or the palette, no `repository` on a
// fleet_list / fleet_search row, the Work report's Other section. A
// repository whose origin is not GitHub's has no <owner>/<name> to name
// (mirrorhost reads GitHub's only), so it is none too.
//
// 🔴 NOT the focus working directory: its base name is a worktree folder or
// a home directory as often as a repository, and grouping by it splits one
// repository's sessions into sections named after folders.
//
// 🔴 ONE SPELLING: an <owner>/<name> (mirror.ValidGitHubRepo) is returned
// LOWER-CASED. GitHub's names are case-insensitive, so lower case loses
// nothing, and it is the spelling hosts (the origin's owner/name) and the
// pull-request store already use; an agent's repository is the one source
// that may arrive in another case, and without this one listing could name
// one repository two ways. Per value, so every surface and every call agrees
// without seeing the others' rows. "" when none says. RepoKey is the identity
// to compare and group by.
//
// ⚠ UNTRUSTED, like the focus: each source is a host's, a hook's or an
// agent's word.
func RepoOf(githubRepo, repo string, prRepos []string) string {
	checkout := repoName(githubRepo)
	if checkout == "" {
		checkout = repoName(repo)
	}
	if l := repoOfPRs(prRepos, checkout); l != "" {
		return l
	}
	return checkout
}

// RepoRecentPRs bounds the pull requests fleet_list and fleet_search weigh
// (RepoOf's prRepos) when they have no report window: a session's newest 10.
// Recent enough to follow where its work moved; and since the checkout's
// one vote wins a tie, one stray pull request elsewhere does not move it.
const RepoRecentPRs = 10

// repoOfPRs is the repository with the most votes, lower cased: one per
// entry of prRepos (newest first), plus one for checkout (RepoOf's
// githubRepo, else repo) when it is an <owner>/<name>; "" when there are no
// pull requests (RepoOf then falls back to the checkout's <owner>/<name>). A tie goes
// to checkout when it is one of the tied, then to the repository with the
// most recent pull request (the earliest in prRepos). A caller that does
// not know which pull request is newest passes them in name order, so its
// ties fall to the first name.
func repoOfPRs(prRepos []string, checkout string) string {
	at := map[string]int{}
	var order []string
	for _, p := range prRepos {
		p = strings.TrimSpace(p)
		if !mirror.ValidGitHubRepo(p) {
			continue
		}
		k := strings.ToLower(p)
		if at[k] == 0 {
			order = append(order, k)
		}
		at[k]++
	}
	if len(order) == 0 {
		return ""
	}
	// The checkout's one vote: work no pull request records.
	home := RepoKey(checkout)
	if checkout != "" {
		if at[home] == 0 {
			order = append(order, home)
		}
		at[home]++
	}
	// order is newest first (the checkout's own entry, when it has no pull
	// request, last), so a repository later in it replaces the best only by
	// beating it: more votes, or as many and the checkout's.
	best := ""
	for _, k := range order {
		if best == "" {
			best = k
			continue
		}
		if c, b := at[k], at[best]; c > b || (c == b && k == home) {
			best = k
		}
	}
	return best
}

// RepoKey is a RepoOf label as an identity: lower-cased, since GitHub's names
// are case-insensitive (RepoOf already lower-cases them; this lower-cases a
// label from elsewhere). "" is "no repository" — the report's Other section.
func RepoKey(label string) string { return strings.ToLower(strings.TrimSpace(label)) }

// repoName is s as RepoOf names a repository: a GitHub <owner>/<name> whole
// and lower-cased; "" for anything else — a folder's short name, a path, an
// empty string.
func repoName(s string) string {
	s = strings.TrimSpace(s)
	if mirror.ValidGitHubRepo(s) {
		return strings.ToLower(s)
	}
	return ""
}
