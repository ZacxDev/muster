package focus

import (
	"path/filepath"
	"strings"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE REPO LABEL shown beside a session's focus: which repository the work is
// in, decided in CODE from what muster already knows — never asked of the
// summarizer, whose titles rarely named it. The first of these that names
// one wins:
//
//  1. githubRepo — the GitHub <owner>/<name> the window's checkout's origin
//     names (mirror.SessionView.GitHubRepo): its <name>, the repository's
//     real name even in a worktree or a folder named otherwise;
//  2. hostRepo — the checkout folder's name its host reports
//     (mirror.SessionView.Repo, git's top level);
//  3. cwd — the focus row's working directory (agent_focus.cwd, CleanCwd):
//     its base name;
//  4. prRepo — the repository of the session's newest recorded pull request
//     (<owner>/<name> or <name>): its <name>.
//
// Every candidate goes through mirror.CleanRepoName (the chip's own rule), so
// a label is one short line with no '/', or "".
//
// ⚠ UNTRUSTED, like the focus: each source is a host's or a hook's word.
func RepoLabel(githubRepo, hostRepo, cwd, prRepo string) string {
	if l := repoNamePart(githubRepo); l != "" {
		return l
	}
	if l := mirror.CleanRepoName(hostRepo); l != "" {
		return l
	}
	if c, ok := CleanCwd(cwd); ok && c != "/" {
		if l := mirror.CleanRepoName(filepath.Base(c)); l != "" {
			return l
		}
	}
	return repoNamePart(prRepo)
}

// repoNamePart is the <name> of "<owner>/<name>" (or of a bare "<name>"),
// cleaned; "" for anything else.
func repoNamePart(repo string) string {
	repo = strings.TrimSpace(repo)
	if i := strings.LastIndexByte(repo, '/'); i >= 0 {
		repo = repo[i+1:]
	}
	return mirror.CleanRepoName(repo)
}
