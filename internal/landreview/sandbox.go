package landreview

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/landverdict"
)

// Paths inside the sandbox.
const (
	workDir       = "/work"
	homeDir       = "/home/reviewer"
	loginDir      = homeDir + "/login"
	insideProgram = "/run/reviewer/program"
)

// sandbox is one run's bubblewrap command line.
type sandbox struct {
	argv []string
	etc  string // the made-up /etc files' directory
	// files are the program's file descriptors from 3 on: what the command
	// line says by number, because anybody may read a command line.
	files []*os.File
}

func (s sandbox) close() {
	_ = os.RemoveAll(s.etc)
	for _, f := range s.files {
		_ = f.Close()
	}
}

// systemDirs are read-only in the sandbox when the machine has them: programs
// and libraries. 🔴 /etc, /home, /root, /var, /run and /tmp are not here: only
// the few files below are.
var systemDirs = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/nix/store", "/run/current-system"}

// etcFiles are what a program needs of /etc to reach its vendor.
var etcFiles = []string{"/etc/resolv.conf", "/etc/hosts", "/etc/nsswitch.conf", "/etc/ssl", "/etc/pki", "/etc/ca-certificates", "/etc/static/ssl", "/etc/localtime"}

// newSandbox builds the command line that runs a program seeing only work
// (read-only), r's login (writable: a CLI renews its own sign-in there), and
// the system's programs. The network stays, because the CLI has to reach its
// vendor; what the model may do with it is the CLI's own part (command).
//
// 🔴 NO BUBBLEWRAP, NO REVIEW. There is no weaker fallback.
func newSandbox(r Reviewer, work string) (sandbox, error) {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return sandbox{}, errors.New("bubblewrap (bwrap) is not installed here, and a reviewer never runs without it")
	}
	prog, err := exec.LookPath(r.Program)
	if err != nil {
		return sandbox{}, err
	}
	if prog, err = filepath.EvalSymlinks(prog); err != nil {
		return sandbox{}, err
	}
	login, err := filepath.EvalSymlinks(r.Login)
	if err != nil {
		return sandbox{}, fmt.Errorf("the reviewer's login directory: %w", err)
	}
	if err := Together([]Reviewer{r}, false); err != nil {
		return sandbox{}, err
	}
	cred, err := r.longLived()
	if err != nil {
		return sandbox{}, err
	}
	etc, err := os.MkdirTemp("", "muster-review-etc-")
	if err != nil {
		return sandbox{}, err
	}
	s := sandbox{etc: etc}
	passwd := fmt.Sprintf("reviewer:x:%d:%d::%s:/bin/sh\n", os.Getuid(), os.Getgid(), homeDir)
	group := fmt.Sprintf("reviewer:x:%d:\n", os.Getgid())
	for f, body := range map[string]string{"passwd": passwd, "group": group} {
		if err := os.WriteFile(filepath.Join(etc, f), []byte(body), 0o644); err != nil {
			s.close()
			return sandbox{}, err
		}
	}
	a := []string{bwrap, "--unshare-all", "--share-net", "--die-with-parent", "--new-session", "--clearenv", "--cap-drop", "ALL",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--dir", homeDir}
	for _, d := range systemDirs {
		a = append(a, "--ro-bind-try", d, d)
	}
	for _, f := range etcFiles {
		// The file itself, not a link into a directory that is not here.
		if real, err := filepath.EvalSymlinks(f); err == nil {
			a = append(a, "--ro-bind", real, f)
		}
	}
	a = append(a, "--ro-bind", filepath.Join(etc, "passwd"), "/etc/passwd", "--ro-bind", filepath.Join(etc, "group"), "/etc/group")
	for _, p := range r.ReadOnly {
		if !filepath.IsAbs(p) {
			s.close()
			return sandbox{}, fmt.Errorf("%q is not an absolute path", p)
		}
		a = append(a, "--ro-bind", p, p)
	}
	link := "CLAUDE_CONFIG_DIR"
	if r.Vendor == landverdict.Codex {
		link = "CODEX_HOME"
	}
	a = append(a, "--bind", login, loginDir, "--ro-bind", work, workDir, "--chdir", workDir)
	if cred != nil {
		f, err := given(cred)
		if err != nil {
			s.close()
			return sandbox{}, err
		}
		s.files = append(s.files, f)
		a = append(a, "--ro-bind-data", strconv.Itoa(2+len(s.files)), loginDir+"/"+credentialsFile)
	}
	// A link to where it is: a program finds its own files beside its real
	// path. One outside the directories above is bound there by itself.
	if !within(prog, append(systemDirs, r.ReadOnly...)) {
		a = append(a, "--ro-bind", prog, prog)
	}
	a = append(a, "--symlink", prog, insideProgram,
		"--setenv", "HOME", homeDir, "--setenv", link, loginDir, "--setenv", "USER", "reviewer", "--setenv", "LANG", "C.UTF-8",
		"--setenv", "PATH", "/usr/local/bin:/usr/bin:/bin:/run/current-system/sw/bin",
		"--setenv", "DISABLE_AUTOUPDATER", "1", "--setenv", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1",
		// No other model in place of the one that was asked for (model.go):
		// https://code.claude.com/docs/en/env-vars
		"--setenv", "CLAUDE_CODE_DISABLE_REFUSAL_FALLBACK", "1", "--setenv", "CLAUDE_CODE_DISABLE_MODEL_ACCESS_FALLBACK", "1", "--")
	s.argv = a
	return s, nil
}

// given is b to be read once from a file descriptor, never written to a disk.
func given(b []byte) (*os.File, error) {
	if len(b) > 32<<10 { // more than a pipe surely holds
		return nil, errors.New("the reviewer's sign-in is too long")
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	_, err = w.Write(b)
	if err = errors.Join(err, w.Close()); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

func within(p string, dirs []string) bool {
	for _, d := range dirs {
		if strings.HasPrefix(p, strings.TrimSuffix(d, "/")+"/") {
			return true
		}
	}
	return false
}
