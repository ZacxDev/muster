package landreview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/landverdict"
)

const (
	changeDir  = "change"
	filesFile  = "files.txt"
	baseDir    = "base"
	schemaFile = "answer.schema.json"
	// fetchLimit bounds the fetch and the checkout.
	fetchLimit = 10 * time.Minute
)

// Git prepares reviews from a repository anyone can read, with a clone of its
// own that it keeps under Cache.
type Git struct {
	Cache string
	// URL is where repo (owner/name) is fetched from.
	URL func(repo string) string
}

var (
	repoRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
	shaRE  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	refRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
)

// Prepare makes the directory a reviewer reads: the whole change as text
// (shown.go; a *landverdict.Cannot when it cannot be), and the code it applies
// to. 🔴 NOTHING IN IT SAYS WHOSE IT IS: no history, no commit
// message, author, branch or pull request. The caller removes it.
func (g Git) Prepare(ctx context.Context, c landverdict.Claim) (dir string, err error) {
	if !repoRE.MatchString(c.Repo) || !shaRE.MatchString(c.HeadSHA) || !refRE.MatchString(c.Base) || strings.Contains(c.Base, "..") {
		return "", errors.New("the review names no repository, branch or commit muster can read")
	}
	ctx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	clone := filepath.Join(g.Cache, strings.ReplaceAll(c.Repo, "/", "--")+".git")
	if err := os.MkdirAll(g.Cache, 0o700); err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(clone, "HEAD")); err != nil {
		if _, err := g.git(ctx, "", "init", "--quiet", "--bare", clone); err != nil {
			return "", err
		}
	}
	// A ref of its own per review: the two reviewers fetch side by side.
	ref := fmt.Sprintf("refs/review/%s-%d", c.Vendor, c.ID)
	if _, err := g.git(ctx, clone, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-auto-gc", g.URL(c.Repo),
		"+refs/heads/"+c.Base+":"+ref+"/base", "+"+c.HeadSHA+":"+ref+"/head"); err != nil {
		return "", err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		_, _ = g.git(cctx, clone, "update-ref", "-d", ref+"/base")
		_, _ = g.git(cctx, clone, "update-ref", "-d", ref+"/head")
	}()
	out, err := g.git(ctx, clone, "merge-base", ref+"/base", c.HeadSHA)
	if err != nil {
		return "", err
	}
	base := strings.TrimSpace(string(out))
	if !shaRE.MatchString(base) {
		return "", errors.New("the change has no common ancestor with the main version")
	}
	if dir, err = os.MkdirTemp("", "muster-review-"); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
			dir = ""
		}
	}()
	if err := g.shown(ctx, clone, base, c.HeadSHA, dir, c.OwnerSaw, c.Checks); err != nil {
		return dir, err
	}
	if err := os.WriteFile(filepath.Join(dir, schemaFile), []byte(landverdict.Schema), 0o600); err != nil {
		return dir, err
	}
	tree := filepath.Join(dir, baseDir)
	if err := os.Mkdir(tree, 0o700); err != nil {
		return dir, err
	}
	// Not `git archive`, which leaves out what the repository marks
	// export-ignore.
	index := filepath.Join(dir, "index")
	defer os.Remove(index)
	for _, args := range [][]string{{"read-tree", base}, {"checkout-index", "--all", "--force"}} {
		if _, err := g.git(ctx, clone, append([]string{"--index", index, "--tree", tree}, args...)...); err != nil {
			return dir, err
		}
	}
	return dir, nil
}

// git runs one git command on the clone, reading no configuration but the
// clone's own and asking nobody for a password. "--index FILE --tree DIR" in
// front of args set the index and work tree.
func (g Git) git(ctx context.Context, clone string, args ...string) ([]byte, error) {
	bin, err := exec.LookPath("git")
	if err != nil {
		return nil, errors.New("git is not installed here")
	}
	env := []string{"PATH=" + filepath.Dir(bin), "HOME=" + g.Cache, "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/bin/false", "GIT_LFS_SKIP_SMUDGE=1"}
	if clone != "" {
		env = append(env, "GIT_DIR="+clone)
	}
	if len(args) > 4 && args[0] == "--index" {
		env = append(env, "GIT_INDEX_FILE="+args[1], "GIT_WORK_TREE="+args[3])
		args = args[4:]
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &limited{w: &stderr, left: 8 << 10}
	if err := cmd.Run(); err != nil {
		msg := strings.Join(strings.Fields(stderr.String()), " ")
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("git %s: %v: %s", args[0], err, msg)
	}
	return stdout.Bytes(), nil
}
