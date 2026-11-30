//go:build !muster_client_only && !windows

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// The OUT-OF-PROCESS half of the roles (roles.go): real binaries, a real
// kernel exec through real symlinks, compared with the programs the roles
// replace. roles_test.go proves the arguments reach the role untouched; these
// prove the role then behaves as the old binary did, and that a symlink's
// argv[0] is what selects it.
//
// It uses only the standard library and exec, so it also runs against a
// tree from before the roles existed, where it is red.

type builtBins struct {
	dir    string
	muster string // ./cmd/muster, the one binary
	client string // ./cmd/muster -tags muster_client_only
	mirror string // ./cmd/muster-mirror, the shim (the old binary's build)
	server string // ./cmd/muster-server, the shim
	err    error
}

var (
	binsOnce sync.Once
	bins     builtBins
)

// probeRelease is the release the built binaries are stamped with.
const probeRelease = "0.0.0-roles-probe"

// roleBinaries builds the four binaries once per test process.
func roleBinaries(t *testing.T) builtBins {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("no go toolchain on PATH to build the binaries: %v", err)
	}
	binsOnce.Do(func() {
		dir, err := os.MkdirTemp("", "muster-roles-")
		if err != nil {
			bins.err = err
			return
		}
		afterAllTests = append(afterAllTests, func() { _ = os.RemoveAll(dir) })
		bins = builtBins{dir: dir,
			muster: filepath.Join(dir, "muster"), client: filepath.Join(dir, "client", "muster"),
			mirror: filepath.Join(dir, "shim", "muster-mirror"), server: filepath.Join(dir, "shim", "muster-server")}
		// Each stamped with a release, as release-build.sh stamps them
		// (main.buildVersion and internal/api.BuildVersion on muster,
		// main.buildRevision on muster-mirror),
		// and NOT the "dev" every unstamped build reports: a host role that
		// lost its version would still say "dev" and match an unstamped shim.
		for _, b := range [][]string{
			{"-ldflags", "-X main.buildVersion=" + probeRelease + " -X github.com/ZacxDev/muster/internal/api.BuildVersion=" + probeRelease, "-o", bins.muster, "."},
			{"-tags", "muster_client_only", "-o", bins.client, "."},
			{"-ldflags", "-X main.buildRevision=" + probeRelease, "-o", bins.mirror, "../muster-mirror"},
			{"-o", bins.server, "../muster-server"},
		} {
			out, err := exec.Command("go", append([]string{"build"}, b...)...).CombinedOutput()
			if err != nil {
				bins.err = errors.New("go build " + strings.Join(b, " ") + ": " + err.Error() + "\n" + string(out))
				return
			}
		}
	})
	if bins.err != nil {
		t.Fatal(bins.err)
	}
	return bins
}

// symlinkAs makes <dir>/<name> -> target and returns its path.
func symlinkAs(t *testing.T, target, name string) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), name)
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	return link
}

type execResult struct {
	code           int
	stdout, stderr string
}

// execIn runs bin with args in a fixed, minimal environment, so two
// invocations differ only in how they were invoked.
func execIn(t *testing.T, env []string, bin string, args ...string) execResult {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("running %s %v: %v", bin, args, err)
		}
		code = ee.ExitCode()
	}
	return execResult{code: code, stdout: out.String(), stderr: errb.String()}
}

func roleEnv(t *testing.T, extra ...string) []string {
	home := t.TempDir()
	return append([]string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".state"), "TMUX_TMPDIR=" + home}, extra...)
}

// mirrorFlagLine is one flag in Go's flag usage: two spaces, a dash, the name.
var mirrorFlagLine = regexp.MustCompile(`(?m)^  -([a-z0-9-]+)`)

// TestEveryMusterMirrorFlagParsesTheSameUnderMusterHost is the golden test the
// design asks for (docs/design/three-components.md, "Test strategy"): every
// flag muster-mirror has parses identically under `muster host` and under the
// muster binary invoked as muster-mirror.
//
//   - The flag set is read from the old binary's own -h and pinned to
//     testdata/muster-mirror-flags.golden, so a flag added, renamed or
//     dropped has to change that file on purpose.
//   - Each flag is then given as `-<flag>=0 -version` (0 is a valid value of
//     every flag type here: bool, string, int, duration) to all three; the
//     daemon parses every flag before it answers -version, so a flag that did
//     not reach its parser, or parsed differently, changes the answer.
//   - The whole -h text, a double-dash spelling, an unknown flag, an unknown
//     subcommand and the spawn-log subcommand are compared byte for byte too.
func TestEveryMusterMirrorFlagParsesTheSameUnderMusterHost(t *testing.T) {
	b := roleBinaries(t)
	env := roleEnv(t)
	alias := symlinkAs(t, b.muster, "muster-mirror")

	help := execIn(t, env, b.mirror, "-h")
	var flags []string
	for _, m := range mirrorFlagLine.FindAllStringSubmatch(help.stderr, -1) {
		flags = append(flags, m[1])
	}
	golden, err := os.ReadFile("testdata/muster-mirror-flags.golden")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(flags, "\n")+"\n", string(golden); got != want {
		t.Fatalf("muster-mirror's flags are not the golden set (testdata/muster-mirror-flags.golden).\n"+
			"got:\n%s\nwant:\n%s\nA flag was added, renamed or dropped: change the golden file on purpose.", got, want)
	}
	if len(flags) < 40 {
		t.Fatalf("instrument check: parsed %d flags from muster-mirror -h; the daemon has over 40", len(flags))
	}

	same := func(label string, args ...string) execResult {
		t.Helper()
		old := execIn(t, env, b.mirror, args...)
		viaHost := execIn(t, env, b.muster, append([]string{"host"}, args...)...)
		viaAlias := execIn(t, env, alias, args...)
		if viaHost != old {
			t.Errorf("%s: `muster host %s` = %+v\nmuster-mirror %s = %+v", label, strings.Join(args, " "), viaHost, strings.Join(args, " "), old)
		}
		if viaAlias != old {
			t.Errorf("%s: muster invoked as muster-mirror %s = %+v\nmuster-mirror = %+v", label, strings.Join(args, " "), viaAlias, old)
		}
		return old
	}

	for _, f := range flags {
		if f == "version" {
			continue
		}
		got := same("-"+f, "-"+f+"=0", "-version")
		if got.code != 0 || !strings.HasPrefix(got.stdout, "muster-mirror "+probeRelease+" ") {
			t.Errorf("-%s=0 -version: the old binary itself answered %+v; the comparison is not measuring a parse", f, got)
		}
	}
	if got := same("-h", "-h"); got.code != 0 || !strings.Contains(got.stderr, "-interactive") {
		t.Errorf("-h: %+v", got)
	}
	if got := same("--url", "--url=https://muster.example.com", "--interactive", "--version"); got.code != 0 {
		t.Errorf("--url … --version: %+v", got)
	}
	if got := same("unknown flag", "-no-such-flag"); got.code != 2 || !strings.Contains(got.stderr, "no-such-flag") {
		t.Errorf("an unknown flag: %+v; want exit 2 naming it", got)
	}
	if got := same("unknown subcommand", "no-such-command"); got.code != 2 || !strings.Contains(got.stderr, "no-such-command") {
		t.Errorf("an unknown subcommand: %+v; want exit 2 naming it", got)
	}
	logFile := filepath.Join(t.TempDir(), "spawn.jsonl")
	if err := os.WriteFile(logFile, []byte(`{"at":"2000-01-02T03:04:05Z","dispatch":7,"result":"spawned"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := same("agent-spawn-log", "agent-spawn-log", "-log", logFile)
	if old.code != 0 || old.stdout == "" {
		t.Errorf("agent-spawn-log: %+v; want it to print the entry", old)
	}
	// `muster host spawn-log` is the same command under its new name.
	if got := execIn(t, env, b.muster, "host", "spawn-log", "-log", logFile); got != old {
		t.Errorf("`muster host spawn-log` = %+v, want what agent-spawn-log printed: %+v", got, old)
	}
}

// TestTheServerRoleAnswersTheSameUnderEveryName: `muster server …`, the
// muster-server shim and the muster binary invoked as muster-server (the
// image's /muster-server symlink) give the same answer to the commands that
// need no database: healthcheck, show-secret, the token and push-key admin's
// refusals and the account commands' refusal. `host-token` answers as
// `mirror token` does, and the migrator answers the same as muster-migrate,
// `muster server db` and the image's /muster-migrate.
func TestTheServerRoleAnswersTheSameUnderEveryName(t *testing.T) {
	b := roleBinaries(t)
	// A port nothing listens on (the healthcheck is refused), a password the
	// show-secret case must print, and no database.
	env := roleEnv(t, "MUSTER_PORT=1", "MUSTER_UI_PASSWORD=probe-password-not-a-secret", "DATABASE_URL=")
	alias := symlinkAs(t, b.muster, "muster-server")

	same := func(args ...string) execResult {
		t.Helper()
		old := execIn(t, env, b.server, args...)
		viaServer := execIn(t, env, b.muster, append([]string{"server"}, args...)...)
		viaAlias := execIn(t, env, alias, args...)
		if viaServer != old {
			t.Errorf("`muster server %s` = %+v\nmuster-server %s = %+v", strings.Join(args, " "), viaServer, strings.Join(args, " "), old)
		}
		if viaAlias != old {
			t.Errorf("muster invoked as muster-server %s = %+v\nmuster-server = %+v", strings.Join(args, " "), viaAlias, old)
		}
		return old
	}
	if got := same("show-secret", "ui-password"); got.code != 0 || strings.TrimSpace(got.stdout) != "probe-password-not-a-secret" {
		t.Errorf("show-secret ui-password: %+v; want the password the environment set", got)
	}
	// The server role reports the release its build stamped (what /health
	// says), under either name; the unstamped shim says dev.
	for _, bin := range []string{b.muster, alias} {
		args := []string{"version"}
		if bin == b.muster {
			args = []string{"server", "version"}
		}
		if got := execIn(t, env, bin, args...); got.code != 0 || got.stdout != "muster-server "+probeRelease+"\n" {
			t.Errorf("%s %v: %+v; want muster-server %s", filepath.Base(bin), args, got, probeRelease)
		}
	}
	if got := execIn(t, env, b.server, "version"); got.stdout != "muster-server dev\n" {
		t.Errorf("control: the unstamped muster-server shim's version: %+v", got)
	}
	if got := same("healthcheck"); got.code == 0 || !strings.Contains(got.stderr, "readyz") {
		t.Errorf("healthcheck with nothing listening: %+v; want a refusal naming /readyz", got)
	}
	tokenUsage := same("mirror", "token")
	if tokenUsage.code != 2 || tokenUsage.stderr == "" {
		t.Errorf("mirror token (no verb): %+v; want its usage and exit 2", tokenUsage)
	}
	same("mirror", "token", "ls")
	same("vapid")
	same("show-secret")
	same("--help")

	// host-token is mirror token under the one binary's name.
	for _, args := range [][]string{{}, {"ls"}, {"create", "box"}} {
		viaNew := execIn(t, env, b.muster, append([]string{"server", "host-token"}, args...)...)
		viaOld := execIn(t, env, b.server, append([]string{"mirror", "token"}, args...)...)
		if viaNew != viaOld {
			t.Errorf("`muster server host-token %v` = %+v\n`muster-server mirror token %v` = %+v", args, viaNew, args, viaOld)
		}
	}

	// The migrator, without a database: every spelling reaches it and gets
	// its refusal; --rls-off with --rls-on its mutual-exclusion refusal.
	migrate := symlinkAs(t, b.muster, "muster-migrate")
	unset := execIn(t, env, migrate)
	if unset.code != 1 || !strings.Contains(unset.stderr, "DATABASE_URL is unset") {
		t.Fatalf("muster invoked as muster-migrate, no DATABASE_URL: %+v; want its refusal", unset)
	}
	for _, args := range [][]string{{"server", "db", "rls-off"}, {"server", "db", "rls-on"}} {
		if got := execIn(t, env, b.muster, args...); got != unset {
			t.Errorf("muster %v = %+v, want what /muster-migrate answered: %+v", args, got, unset)
		}
	}
	both := execIn(t, env, migrate, "--rls-off", "--rls-on")
	if both.code != 1 || !strings.Contains(both.stderr, "mutually exclusive") {
		t.Errorf("muster-migrate --rls-off --rls-on: %+v", both)
	}
	for _, verb := range []string{"nonsense", "migrate"} {
		if got := execIn(t, env, b.muster, "server", "db", verb); got.code != 2 || !strings.Contains(got.stderr, "db rls-off") {
			t.Errorf("muster server db %s: %+v; want the usage and exit 2", verb, got)
		}
	}
}

// TestTheClientOnlyBuildHasNoServerOrHostRole: the copy at /agent-cli/muster
// (-tags muster_client_only) answers --version and the client's verbs, lists
// no role, and refuses `server`, `host` and the argv[0] names with a reason.
// The positive control is the full binary, which does list them.
func TestTheClientOnlyBuildHasNoServerOrHostRole(t *testing.T) {
	b := roleBinaries(t)
	env := roleEnv(t)
	if got := execIn(t, env, b.client, "--version"); got.code != 0 || !strings.HasPrefix(got.stdout, "muster version ") {
		t.Fatalf("client-only --version: %+v", got)
	}
	listed := func(bin string) bool {
		out := execIn(t, env, bin, "--help").stdout
		return regexp.MustCompile(`(?m)^  server `).MatchString(out) && regexp.MustCompile(`(?m)^  host `).MatchString(out)
	}
	if !listed(b.muster) {
		t.Fatal("positive control FAILED: the full binary's --help does not list `server` and `host`")
	}
	if listed(b.client) {
		t.Error("the client-only build's --help lists the roles")
	}
	for _, c := range []struct {
		bin  string
		args []string
	}{
		{b.client, []string{"server", "healthcheck"}},
		{b.client, []string{"host", "-version"}},
		{symlinkAs(t, b.client, "muster-server"), []string{"healthcheck"}},
		{symlinkAs(t, b.client, "muster-mirror"), []string{"-version"}},
		{symlinkAs(t, b.client, "muster-migrate"), nil},
	} {
		got := execIn(t, env, c.bin, c.args...)
		if got.code != exitUsage || !strings.Contains(got.stderr, "not in this build") || got.stdout != "" {
			t.Errorf("client-only %s %v: %+v; want exit %d and the refusal", filepath.Base(c.bin), c.args, got, exitUsage)
		}
	}
	// The size is the reason this build exists: the client alone is a
	// fraction of the one binary.
	full, err1 := os.Stat(b.muster)
	client, err2 := os.Stat(b.client)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	if client.Size()*3 > full.Size() {
		t.Errorf("the client-only build is %d bytes and the full one %d: the roles are not left out", client.Size(), full.Size())
	}
}
