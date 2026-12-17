package focus

import (
	"path/filepath"
	"strings"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE ONE REPOSITORY RULE (RepoOf): which repository a session works in,
// decided in CODE from what muster already knows — never asked of the
// summarizer. Every surface that names or groups sessions by repository calls
// it: fleet_list / fleet_view and focus_search / fleet_search rows
// (`repository`), and the Work report's sections and its chief and owner rows
// (internal/api fleet_report).
//
// The first of these that names one wins:
//
//  1. githubRepo — the GitHub <owner>/<name> a mirrored window's checkout's
//     origin names (mirror.SessionView.GitHubRepo): the repository itself,
//     even in a worktree or a folder named otherwise;
//  2. repo — a mirrored window's checkout folder name (its repo chip,
//     mirror.SessionView.Repo), or a dispatched agent's repository
//     (agents.Agent.Repo, usually <owner>/<name> already);
//  3. cwd — the base name of the focus row's working directory
//     (agent_focus.cwd, CleanCwd);
//  4. prRepo — the repository of the session's pull requests
//     (<owner>/<name>): the newest one where the caller knows which is newest.
//
// An <owner>/<name> is kept whole (mirror.ValidGitHubRepo); anything else is
// a short name (mirror.CleanRepoName: one line, no '/'). "" when none says.
// RepoKey is the identity to compare and group by.
//
// ⚠ UNTRUSTED, like the focus: each source is a host's, a hook's or an
// agent's word.
func RepoOf(githubRepo, repo, cwd, prRepo string) string {
	if l := repoName(githubRepo); l != "" {
		return l
	}
	if l := repoName(repo); l != "" {
		return l
	}
	if c, ok := CleanCwd(cwd); ok && c != "/" {
		if l := mirror.CleanRepoName(filepath.Base(c)); l != "" {
			return l
		}
	}
	return repoName(prRepo)
}

// RepoKey is a RepoOf label as an identity: lower-cased, since GitHub's names
// are case-insensitive (a host sends them lower-cased, an agent may not). ""
// is "no repository" — the report's Other section.
func RepoKey(label string) string { return strings.ToLower(strings.TrimSpace(label)) }

// repoName is s as RepoOf names a repository: a GitHub <owner>/<name> whole,
// else a clean short name; "" for anything else (a path, an empty string).
func repoName(s string) string {
	s = strings.TrimSpace(s)
	if mirror.ValidGitHubRepo(s) {
		return s
	}
	return mirror.CleanRepoName(s)
}
