package agentspec

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/provision"
)

// 🔴 EVERY FIXTURE VALUE IN THIS FILE IS PAIRWISE DISTINCT AND DISTINCT FROM EVERY
// CONSTANT THE FILE NAMES. The mutant that hides best is an implementation that
// returns a constant the fixture also happens to produce — expected and wrong are
// then the same bytes and it survives a fully green suite. See
// TestTheStoreFixtureCanSeeAHardcodedConstant, the mechanical control for it.
//
// ⚠ THE TOKEN LITERAL DELIBERATELY CARRIES NO `bearer`/`authorization` NEIGHBOUR.
// tests/leakscan.py's credential rule matches a 20+ character value next to either
// word, so a fixture written as `Authorization: <token>` would trip the repository's
// own gate — which is the gate working, not a false positive.
const (
	// storeURL and storeToken are the configured coordinates. Neither equals the
	// other, neither is a prefix of the other, and neither appears in any constant
	// under test.
	storeURL   = "https://store.example.test:19001"
	storeToken = "fixture-store-credential-c4d17b2e93f6"

	// storeWorkspace is NOT DefaultWorkspacePath, so a mutant that hardcoded the
	// default cannot pass any path assertion here.
	storeWorkspace = "/srv/agent-work"
)

// storeConfig is a Config with the integration fully configured.
func storeConfig() Config {
	cfg := fixtureConfig()
	cfg.WorkspacePath = storeWorkspace
	cfg.CairnURL = storeURL
	cfg.CairnToken = storeToken
	return cfg
}

// storeOpts asks for the integration.
func storeOpts() Options {
	return Options{Instructions: "# supervisor\n\nbody\n", CairnEligible: true}
}

// fileAt returns the spec's file at path, if any.
func fileAt(spec provision.Spec, p string) (provision.File, bool) {
	for _, f := range spec.Files {
		if f.Path == p {
			return f, true
		}
	}
	return provision.File{}, false
}

// specBlob renders a spec as SEARCHABLE text.
//
// 🔴 `json.Marshal` ALONE IS BLIND TO EVERY FILE BODY, AND THAT BLINDNESS WAS
// MEASURED HERE RATHER THAN REASONED ABOUT. [provision.File.Content] is a []byte,
// which encoding/json base64-encodes — so a leak search over the marshalled spec
// finds no plaintext ANYWHERE in a file, including the credential file itself. The
// first draft of TestNoStoreCredentialValueAppearsOutsideItsSecretFile used it and
// its own positive control failed, which is the entire reason that control is
// there: without it the guard would have reported a clean zero over content it
// structurally could not see.
//
// So this walks the struct AND appends every file body verbatim. Anything added to
// [provision.Spec] that is not a []byte is still covered by the marshalled half.
func specBlob(t *testing.T, spec provision.Spec) string {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var b strings.Builder
	b.Write(raw)
	for _, f := range spec.Files {
		b.WriteString("\n")
		b.WriteString(f.Path)
		b.WriteString("\n")
		b.Write(f.Content)
	}
	return b.String()
}

// initEntriesMentioning counts Init entries containing sub.
func initEntriesMentioning(spec provision.Spec, sub string) int {
	n := 0
	for _, e := range spec.Init {
		if strings.Contains(e, sub) {
			n++
		}
	}
	return n
}

// --------------------------------------------------------------------------
// The two paths, pinned by VALUE.
// --------------------------------------------------------------------------

// TestTheTwoCairnPathsArePinnedByValueAndNotByTheirOwnConstants exists because a
// mutation sweep found the hole it fills.
//
// 🔴 EVERY OTHER TEST IN THIS FILE REFERS TO THE PATHS THROUGH THEIR CONSTANTS,
// WHICH MEANS NONE OF THEM CAN SEE THE CONSTANT MOVE. Measured: a sweep whose
// POSITIVE CONTROL was "change CairnConfigPath to another path" reported SURVIVED
// across the whole suite — every assertion moved with the mutant, because expected
// and actual were the same symbol. That is the textbook shape of comparing an
// implementation to itself, and the control is the only reason it was visible.
//
// So the values are written out here, and each one's REASON is a different kind of
// claim:
//
//   - CairnConfigPath is OURS, and the environment variable is what makes an
//     arbitrary path legal. Moving it without moving the variable would leave the
//     client reading its HOME-derived default in an image whose HOME we have never
//     measured.
//   - cairnWrapperPath is a CONTRACT with the runtime image: it must be a directory
//     already on PATH. The autosave daemon is placed in the same one, which is the
//     evidence that this project already relies on it existing.
func TestTheTwoCairnPathsArePinnedByValueAndNotByTheirOwnConstants(t *testing.T) {
	if CairnConfigPath != "/etc/muster/cairn/env" {
		t.Errorf("CairnConfigPath is %q, want \"/etc/muster/cairn/env\".\n"+
			"If the move is intended, retype the literal here AND check that %s still points at "+
			"it — the whole reason the path may be chosen freely is that the variable names it.",
			CairnConfigPath, EnvCairnConfig)
	}
	if cairnWrapperPath != "/usr/local/bin/cairn" {
		t.Errorf("cairnWrapperPath is %q, want \"/usr/local/bin/cairn\".\n"+
			"The file IS the command, so its directory must already be on the image's PATH.",
			cairnWrapperPath)
	}
	if EnvCairnConfig != "CAIRN_CONFIG" {
		t.Errorf("EnvCairnConfig is %q, want \"CAIRN_CONFIG\" — the name the client reads at the "+
			"pinned revision. A rename here leaves the client on its HOME-derived default and the "+
			"credential unread.", EnvCairnConfig)
	}

	// The relationship the first assertion's message names: the variable must
	// actually carry the path into the instance.
	spec := mustBuild(t, fixtureAgent(), storeConfig(), storeOpts())
	got, ok := envValue(spec, "CAIRN_CONFIG")
	if !ok {
		t.Fatal("the instance's environment does not name CAIRN_CONFIG, so the client reads its " +
			"HOME-derived default and never sees the credential")
	}
	if got != "/etc/muster/cairn/env" {
		t.Errorf("CAIRN_CONFIG = %q, want the credential's own path \"/etc/muster/cairn/env\"", got)
	}
	// And the wrapper must be placed at a path spelled here rather than derived.
	if _, ok := fileAt(spec, "/usr/local/bin/cairn"); !ok {
		t.Errorf("no file at /usr/local/bin/cairn; the spec has %v", filePaths(spec))
	}
	// The daemon shares the directory, which is what makes the PATH claim evidenced
	// rather than assumed.
	if !strings.HasPrefix(autosavePath, "/usr/local/bin/") {
		t.Errorf("the autosave daemon is at %q, so /usr/local/bin is no longer a directory this "+
			"project relies on being on PATH and the wrapper's placement needs its own argument",
			autosavePath)
	}
}

// --------------------------------------------------------------------------
// The ledger. An independently-spelled second copy of the revision, the
// package and the toolchain.
// --------------------------------------------------------------------------

// TestCairnRevAndToolchainAreOneLedger is the guard the rev's own comment
// promises.
//
// 🔴 THE PIN IS A CLAIM ABOUT FOUR OTHER THINGS, AND THIS IS WHERE THEY ARE
// WRITTEN DOWN A SECOND TIME. The package path, the toolchain version and its
// archive digests are each a property of the revision or of the Go release, and
// [chiefCairnSection] describes the client AT the revision. A bump made alone
// installs a client the prompt does not describe — which is exactly the state the
// previous pin sat in: 332 commits behind upstream, installing a Python client
// upstream had deleted, under prose that taught neither the bullet kinds nor the
// marker freeze.
//
// The ledger was derived from the AUTHORITATIVE sources rather than from the
// implementation: `git cat-file -t <rev>` in a clone of github.com/ZacxDev/cairn
// answers `commit`; `git show <rev>:go.mod` names the module and its `go 1.25`
// line; `git ls-tree <rev> cmd/` lists `cmd/cairn`; the digests are the Go
// download index's own (go.dev/dl/?mode=json, the `linux` `archive` files of
// go1.25.14). A `go install` of exactly this package at exactly this rev with
// exactly that toolchain was run once, and its `--help` was byte-identical to the
// client the operator's own hosts run at the same rev.
//
// ⚠ IT IS AN INVARIANT GUARD, NOT REGRESSION COVERAGE: it fails on a bump, which
// is a future edit, and its message is what makes that edit re-check the prose.
func TestCairnRevAndToolchainAreOneLedger(t *testing.T) {
	const (
		wantRev       = "710d15c9230c105e29c3aa7e765c9d03f82b8784"
		wantPackage   = "github.com/ZacxDev/cairn/cmd/cairn"
		wantGoVersion = "go1.25.14"
		wantAMD64     = "a21ae5633a269bcd7e90cf767e48225633795e99d831742cbf3397064fee7712"
		wantARM64     = "9bf234ea70ffec9347fdf6b22ce4add51717d3386a38a441e8c8743fceb5eaee"
	)
	if cairnRev != wantRev {
		t.Errorf("cairnRev moved to %q without this ledger moving with it.\n"+
			"🔴 The prose the chief writes by (chiefCairnSection) describes the client AT the pinned "+
			"revision: every verb form, flag and exit code in it. Re-run each against the client at the "+
			"new revision, re-check the `go` line of its go.mod against cairnGoVersion and that "+
			"cmd/cairn is still the client, then update this ledger in the same commit.", cairnRev)
	}
	if cairnPackage != wantPackage {
		t.Errorf("cairnPackage is %q, the ledger says %q", cairnPackage, wantPackage)
	}
	if cairnGoVersion != wantGoVersion {
		t.Errorf("cairnGoVersion is %q, the ledger says %q — and the two archive digests below "+
			"belong to the version, so they move with it", cairnGoVersion, wantGoVersion)
	}
	if cairnGoSHA256AMD64 != wantAMD64 || cairnGoSHA256ARM64 != wantARM64 {
		t.Errorf("the toolchain archive digests are %q/%q, the ledger says %q/%q.\n"+
			"Take them from the Go download index for the version, never from a local download: a "+
			"digest computed over the bytes you fetched verifies nothing about them.",
			cairnGoSHA256AMD64, cairnGoSHA256ARM64, wantAMD64, wantARM64)
	}

	// A revision that is not a full lowercase sha is not an immutable pin.
	if len(cairnRev) != 40 || strings.Trim(cairnRev, "0123456789abcdef") != "" {
		t.Errorf("cairnRev %q is not a full lowercase 40-hex sha", cairnRev)
	}
	if strings.Trim(cairnRev, "0") == "" {
		t.Error("cairnRev is all zeros")
	}
	for name, d := range map[string]string{"amd64": cairnGoSHA256AMD64, "arm64": cairnGoSHA256ARM64} {
		if len(d) != 64 || strings.Trim(d, "0123456789abcdef") != "" {
			t.Errorf("the %s toolchain digest %q is not a lowercase 64-hex sha256", name, d)
		}
	}
	if cairnGoSHA256AMD64 == cairnGoSHA256ARM64 {
		t.Error("both architectures carry the same digest, so at least one archive can never verify")
	}
}

// --------------------------------------------------------------------------
// The build: verified toolchain, pinned package, pinned revision.
// --------------------------------------------------------------------------

// installLineIndex returns the index of the first line of entry containing sub,
// or -1.
func installLineIndex(entry, sub string) int {
	for i, l := range strings.Split(entry, "\n") {
		if strings.Contains(l, sub) {
			return i
		}
	}
	return -1
}

// TestTheInstallVerifiesTheToolchainBeforeBuildingThePinnedPackage pins the order
// of the four steps that make the install a verification rather than a download.
//
// 🔴 AN ORDER, NOT A SET OF CONTAINS. Every one of these lines can be present and
// the install still unsafe: a digest check AFTER `tar` has already unpacked the
// archive verifies nothing that ran, and a probe BEFORE the build probes nothing.
// So it pins: fetch, then `sha256sum -c`, then `tar`, then `go install`, then the
// staged probe, then the swap.
//
// 🔴 AND THE BUILD MUST NAME THE PINNED PACKAGE AT THE PINNED REV, SPELLED HERE.
// `go install <pkg>@latest` or a bare `@main` builds whatever upstream holds today,
// which is the "cannot move under us" property gone; the literal is written out
// rather than assembled from the constants, so a constant that moved alone is
// caught here too.
//
// ⚠ AND BOTH ARCHITECTURES' DIGESTS MUST BE IN THE ENTRY, each beside its own
// architecture. A digest the entry never uses is a pin on nothing.
func TestTheInstallVerifiesTheToolchainBeforeBuildingThePinnedPackage(t *testing.T) {
	cmd, err := cairnInstallCommand(storeWorkspace)
	if err != nil {
		t.Fatalf("cairnInstallCommand: %v", err)
	}

	steps := []struct{ name, sub string }{
		{"the toolchain fetch", "curl "},
		{"the digest check", "sha256sum -c"},
		{"the unpack", "tar -xzf "},
		{"the build", " install "},
		{"the staged probe", storeWorkspace + "/.muster/.cairn.part/cairn --help"},
		{"the swap", "mv " + storeWorkspace + "/.muster/.cairn.part " + storeWorkspace + "/.muster/cairn"},
	}
	prev := -1
	for _, s := range steps {
		i := installLineIndex(cmd, s.sub)
		if i < 0 {
			t.Fatalf("no line for %s (%q) in the install entry, so the order below cannot be "+
				"checked:\n%s", s.name, s.sub, cmd)
		}
		if i <= prev {
			t.Errorf("%s is on line %d, at or before the previous step's line %d. The install "+
				"must fetch, verify, unpack, build, probe and only then swap — a check after the "+
				"thing it checks has already run verifies nothing.\n%s", s.name, i, prev, cmd)
		}
		prev = i
	}

	lines := strings.Split(cmd, "\n")
	build := lines[installLineIndex(cmd, " install ")]
	const want = "github.com/ZacxDev/cairn/cmd/cairn@710d15c9230c105e29c3aa7e765c9d03f82b8784"
	if !strings.Contains(build, " "+want) {
		t.Errorf("the build does not install %q:\n  %s\n\n"+
			"An unpinned or differently-pinned build installs a client the prose was not "+
			"measured against.", want, build)
	}
	// The build's binary must land in the STAGING directory, which is what the
	// staged probe runs and the swap moves.
	if !strings.Contains(build, "GOBIN="+storeWorkspace+"/.muster/.cairn.part ") {
		t.Errorf("the build's GOBIN is not the staging directory, so the probe and the swap are "+
			"about a path the build never wrote:\n  %s", build)
	}
	// It must not be able to fetch a second, unpinned toolchain.
	if !strings.Contains(build, "GOTOOLCHAIN=local") {
		t.Errorf("the build does not pin GOTOOLCHAIN=local, so a module asking for a newer Go "+
			"would make it download an unpinned toolchain:\n  %s", build)
	}

	dispatch := lines[installLineIndex(cmd, "uname -m")]
	for arch, d := range map[string]string{"amd64": cairnGoSHA256AMD64, "arm64": cairnGoSHA256ARM64} {
		if !strings.Contains(dispatch, "a="+arch+" s="+d) {
			t.Errorf("the architecture dispatch does not pair %s with its digest:\n  %s", arch, dispatch)
		}
	}
	// An architecture with no pinned digest must stop the install, not fall through
	// with `$s` unset (which `sh -u` would catch, but as an unexplained error).
	if !strings.Contains(dispatch, "*)") || !strings.Contains(dispatch, "exit 1") {
		t.Errorf("an unknown architecture does not stop the install with its own message:\n  %s", dispatch)
	}
	fetch := lines[installLineIndex(cmd, "curl ")]
	if !strings.Contains(fetch, cairnGoSource+cairnGoVersion+".linux-$a.tar.gz") {
		t.Errorf("the fetch is not of the pinned toolchain archive for the dispatched "+
			"architecture:\n  %s", fetch)
	}
}

// --------------------------------------------------------------------------
// Wall clock.
// --------------------------------------------------------------------------

// cairnWorstCaseSeconds sums every `timeout -k <kill> <wait>` bound in the entry.
//
// It also returns how many bounds it found, so a caller can refuse a ZERO — a
// parser that matched nothing would otherwise report a reassuring 0 seconds.
func cairnWorstCaseSeconds(t *testing.T, entry string) (total, bounds int) {
	t.Helper()
	const marker = "timeout -k "
	rest := entry
	for {
		i := strings.Index(rest, marker)
		if i < 0 {
			return total, bounds
		}
		fields := strings.Fields(rest[i+len(marker):])
		if len(fields) < 2 {
			t.Fatalf("a `timeout -k` has no kill grace and no wait after it: %q", rest[i:])
		}
		kill, err := strconv.Atoi(fields[0])
		if err != nil {
			t.Fatalf("kill grace %q is not an integer", fields[0])
		}
		wait, err := strconv.Atoi(fields[1])
		if err != nil {
			t.Fatalf("wait %q is not an integer", fields[1])
		}
		total += kill + wait
		bounds++
		rest = rest[i+len(marker):]
	}
}

// TestTheCairnInstallIsBoundedInWallClock recomputes the arithmetic in
// cairnInstallCommand's header from the rendered string, so the figure cannot
// drift into prose only.
//
// 🔴 EVERY NETWORK AND PROCESS STEP MUST BE BOUNDED, AND THE UNBOUNDED SHAPE IS
// THE DANGEROUS ONE. `--connect-timeout` bounds only the connect; a host that
// answers 200 and then trickles is what costs real time, and an unbounded probe on
// a process that ignores SIGTERM never returns at all.
//
// ⚠ THE CEILING IS A STATED BUDGET, NOT A MEASURED ONE, AND SAYING SO IS THE POINT.
// muster's kubernetes driver renders no startup probe here and sets no
// activeDeadlineSeconds, so the effective ceiling is a Deployment's
// progressDeadlineSeconds, whose kubernetes default is 600 s and which nothing here
// sets. This pins the arithmetic and a budget inside that; it does not claim to
// have measured a startup envelope.
func TestTheCairnInstallIsBoundedInWallClock(t *testing.T) {
	cmd, err := cairnInstallCommand(storeWorkspace)
	if err != nil {
		t.Fatalf("cairnInstallCommand: %v", err)
	}

	// Written from the header's table, not read back from the code: the toolchain
	// fetch (120 + 5), the build (300 + 5) and two probes (10 + 1 each).
	const wantTotal = 125 + 305 + 11 + 11
	const wantBounds = 4

	total, bounds := cairnWorstCaseSeconds(t, cmd)
	if bounds != wantBounds {
		t.Errorf("found %d `timeout -k` bounds, want %d (the toolchain fetch, the build, the staged "+
			"--help, the on-PATH --help).\n"+
			"A missing bound is an unbounded step at instance startup, and a missing PROBE is an "+
			"unverified install — neither is a cosmetic change.\n%s", bounds, wantBounds, cmd)
	}
	if total != wantTotal {
		t.Errorf("worst-case wall clock is %d s, the header's arithmetic says %d s.\n"+
			"Either a bound moved and the comment did not, or a step was added without one. "+
			"Both halves have to move together.", total, wantTotal)
	}

	// A stated budget, inside the only real ceiling (see the note above).
	const budget = 480
	if total > budget {
		t.Errorf("worst case %d s exceeds the stated budget of %d s", total, budget)
	}

	// Every line that runs the network or a built binary must carry a bound: the
	// fetch, the build, and every `--help` probe.
	//
	// ⚠ A STEP IS IDENTIFIED BY WHAT IT RUNS. The echo at the end names the wrapper
	// path and runs nothing, so it is not a probe.
	runs := 0
	for _, l := range strings.Split(cmd, "\n") {
		if !strings.Contains(l, "--help") && !strings.Contains(l, "curl ") && !strings.Contains(l, " install ") {
			continue
		}
		runs++
		if !strings.HasPrefix(l, "timeout -k ") {
			t.Errorf("a network or probe step does not START with `timeout -k` — the -k is "+
				"load-bearing for a process that ignores SIGTERM:\n  %s", l)
		}
	}
	// A count, so a step DELETED cannot leave the loop matching nothing and
	// reporting a clean zero.
	if runs != 4 {
		t.Errorf("found %d bounded steps, want 4 (fetch, build, staged --help, on-PATH --help)", runs)
	}
}

// --------------------------------------------------------------------------
// The gate. This is the relationship guard for the whole integration.
// --------------------------------------------------------------------------

// cairnSurfaces reports, for one built spec, which of the three surfaces the
// integration touches are present.
//
// 🔴 IT RETURNS ALL THREE SO THE ASSERTION CAN PIN THE RELATIONSHIP RATHER THAN A
// COMPONENT. The failure this exists for is not "the credential is missing" — it
// is one surface moving without the others: an install with no credential, a
// credential with nothing that reads it, an environment variable naming a file
// that was not placed.
type cairnSurfaces struct {
	initEntries int
	wrapper     bool
	credential  bool
	env         bool
}

func readCairnSurfaces(spec provision.Spec) cairnSurfaces {
	var s cairnSurfaces
	s.initEntries = initEntriesMentioning(spec, cairnRev)
	_, s.wrapper = fileAt(spec, cairnWrapperPath)
	_, s.credential = fileAt(spec, CairnConfigPath)
	for _, e := range spec.Env {
		if e.Name == EnvCairnConfig {
			s.env = true
		}
	}
	return s
}

func (s cairnSurfaces) all() bool {
	return s.initEntries == 1 && s.wrapper && s.credential && s.env
}

func (s cairnSurfaces) none() bool {
	return s.initEntries == 0 && !s.wrapper && !s.credential && !s.env
}

// TestNothingCairnIsEmittedUnlessBothCoordinatesAreConfigured is the gate, over
// the whole matrix of ways it can be half-on.
//
// 🔴 BOTH-OR-NEITHER, AND "NEITHER" MEANS *NOTHING*, NOT "A HARMLESS EXTRA". A URL
// with no token is useless in exactly the case a credential file exists for, and a
// token with no URL has nowhere to go — so a half-configured installation must look
// exactly like an unconfigured one. The shipping default is both unset.
//
// 🔴 AND IT ASSERTS THE THREE SURFACES MOVE TOGETHER. Each row checks the install
// step, the two files and the environment variable as ONE answer. A guard that
// checked only the credential would stay green while an install step ran for an
// agent with no credential, which is the shape that spends a startup budget for
// nothing; a guard that checked only the install would stay green while a
// read+write credential was placed for an agent that cannot use it.
//
// ⚠ EVERY ROW ALSO CHECKS THE CREDENTIAL BYTES ARE ABSENT FROM THE WHOLE SPEC, not
// just that the file is missing. The hazard is a value LEAKING to another surface,
// and a path-based check cannot see that.
func TestNothingCairnIsEmittedUnlessBothCoordinatesAreConfigured(t *testing.T) {
	cases := []struct {
		name     string
		eligible bool
		url      string
		token    string
		wantAll  bool
	}{
		{name: "both set and eligible", eligible: true, url: storeURL, token: storeToken, wantAll: true},
		{name: "not eligible", eligible: false, url: storeURL, token: storeToken},
		{name: "no url", eligible: true, url: "", token: storeToken},
		{name: "no token", eligible: true, url: storeURL, token: ""},
		{name: "blank url", eligible: true, url: "   ", token: storeToken},
		{name: "blank token", eligible: true, url: storeURL, token: "\t\n"},
		{name: "nothing configured", eligible: true},
		{name: "the shipping default", eligible: false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := storeConfig()
			cfg.CairnURL, cfg.CairnToken = c.url, c.token
			opts := storeOpts()
			opts.CairnEligible = c.eligible

			spec := mustBuild(t, fixtureAgent(), cfg, opts)
			got := readCairnSurfaces(spec)

			if c.wantAll {
				if !got.all() {
					t.Fatalf("the integration is configured and the agent is eligible, but the spec "+
						"is only partly wired: %+v.\nAll three surfaces must be present together — "+
						"the install step, the wrapper, the credential file and the variable naming "+
						"it.", got)
				}
				return
			}
			if !got.none() {
				t.Fatalf("eligible=%v url=%q token=%q emitted %+v; want NOTHING.\n"+
					"A half-configured installation must be indistinguishable from an unconfigured "+
					"one: the client refuses every store call locally without a credential, so an "+
					"install here spends a startup budget for a command that cannot work.",
					c.eligible, c.url, c.token, got)
			}
			// The values must not have reached ANY surface, including ones this
			// test does not know the names of. Through specBlob, which sees file
			// BODIES — a plain json.Marshal does not (see its note).
			blob := specBlob(t, spec)
			for _, secret := range []string{c.url, c.token} {
				if strings.TrimSpace(secret) == "" {
					continue
				}
				if strings.Contains(blob, secret) {
					t.Errorf("the value %q appears in the built spec even though the integration is "+
						"off", secret)
				}
			}
		})
	}
}

// TestTheStoreCredentialIsAConfidentialFileAtMode0600 pins the credential's
// content, its mode and its confidentiality.
//
// 🔴 THE CONTENT IS AN INDEPENDENTLY-SPELLED LITERAL. Building the expected string
// from the same helper the implementation uses would compare the implementation to
// itself and pass for any implementation, including one that wrote the URL into
// both keys. This is written from the client's own contract: the keys it reads at
// the pinned revision, one `KEY=value` per line, newline-terminated.
func TestTheStoreCredentialIsAConfidentialFileAtMode0600(t *testing.T) {
	spec := mustBuild(t, fixtureAgent(), storeConfig(), storeOpts())

	f, ok := fileAt(spec, CairnConfigPath)
	if !ok {
		t.Fatalf("no credential file at %s; the spec has %v", CairnConfigPath, filePaths(spec))
	}

	const want = "CAIRN_URL=https://store.example.test:19001\n" +
		"CAIRN_TOKEN=fixture-store-credential-c4d17b2e93f6\n"
	if got := string(f.Content); got != want {
		t.Errorf("credential file content is\n%q\nwant\n%q\n"+
			"The keys are the ones the client at the pinned revision reads; one per line, "+
			"newline-terminated, nothing else in the file.", got, want)
	}

	if !f.Secret {
		t.Error("the credential file is not marked Secret, so a driver with no confidential store " +
			"would place a read+write store key in an ordinary ConfigMap instead of refusing the spec")
	}
	if got := f.EffectiveMode(); got != fs.FileMode(0o600) {
		t.Errorf("credential file mode is %v, want 0600", got)
	}

	// 🔴 THE PRE-RENAME ALIASES ARE DELIBERATELY ABSENT — see cairn.go's header. A
	// reintroduction is not a harmless extra: the client emits one deprecation line
	// per old key per process, forever, and this installation cannot produce a
	// client old enough to need them.
	for _, alias := range []string{"SUBSYSTEM_STORE_URL", "SUBSYSTEM_STORE_TOKEN"} {
		if strings.Contains(string(f.Content), alias) {
			t.Errorf("the credential file writes the pre-rename key %q. The pinned revision reads "+
				"the current names and warns on every old one it finds; a compatibility window for "+
				"a client this installation cannot produce is noise, not safety.", alias)
		}
	}
}

// TestNoStoreCredentialValueAppearsOutsideItsSecretFile is the leak guard.
//
// 🔴 IT SEARCHES BY VALUE ACROSS THE WHOLE SPEC, NOT BY KEY IN A LIST IT KNOWS
// ABOUT. The mutant this is built for is a value copied to a NEW surface — an env
// entry, a label, an Init line, an opaque Config key — and a guard enumerating the
// surfaces it already thought of cannot see one it has not. So it marshals
// everything, removes the one file that is allowed to hold the bytes, and searches
// what is left.
//
// ⚠ BOTH VALUES ARE SECRET HERE, NOT JUST THE TOKEN. The URL is the store's address
// and travels in the same confidential file; a guard for the token alone would pass
// a spec that leaked the URL into a label.
func TestNoStoreCredentialValueAppearsOutsideItsSecretFile(t *testing.T) {
	spec := mustBuild(t, fixtureAgent(), storeConfig(), storeOpts())

	// Positive control FIRST: the values must be findable at all, or a green here
	// is a claim about a search that could never match. This control is what
	// caught the first draft searching base64 — see specBlob.
	full := specBlob(t, spec)
	for _, secret := range []string{storeURL, storeToken} {
		if !strings.Contains(full, secret) {
			t.Fatalf("positive control: %q is not findable in the built spec AT ALL, so the search "+
				"below could not have found a leak either", secret)
		}
	}

	// Now the same spec with the one file that legitimately holds them removed.
	stripped := spec
	stripped.Files = nil
	for _, f := range spec.Files {
		if f.Path == CairnConfigPath {
			continue
		}
		stripped.Files = append(stripped.Files, f)
	}
	if len(stripped.Files) != len(spec.Files)-1 {
		t.Fatalf("expected to remove exactly one file, removed %d", len(spec.Files)-len(stripped.Files))
	}

	blob := specBlob(t, stripped)
	for name, secret := range map[string]string{"CairnURL": storeURL, "CairnToken": storeToken} {
		if strings.Contains(blob, secret) {
			t.Errorf("Config.%s's value appears somewhere in the spec other than the confidential "+
				"file at %s.\nEvery other surface — env, labels, Init, the opaque runtime config — is "+
				"handled by a driver that may log, diff or ConfigMap it.", name, CairnConfigPath)
		}
	}
}

// TestADriverWithNoConfidentialStoreRefusesTheCredentialRatherThanPlacingIt is the
// seam between this package's Secret flag and a driver's capabilities.
//
// 🔴 IT GOES THROUGH Create, NOT JUST CheckSpec. CheckSpec going red proves the
// RULE exists; Create going red proves the driver reaches it. A driver that
// declared the rule and forgot to call it would pass the first check and place a
// read+write store key in a non-confidential store.
func TestADriverWithNoConfidentialStoreRefusesTheCredentialRatherThanPlacingIt(t *testing.T) {
	spec := mustBuild(t, fixtureAgent(), storeConfig(), storeOpts())

	// Everything ON except the confidential store, so a refusal is attributable to
	// that capability and not to a spec the driver dislikes for another reason.
	caps := provision.DefaultNoopCapabilities
	caps.Secrets = false
	drv := provision.MustNewNoop(provision.NoopCapabilities(caps))

	// Positive control: with the capability ON, the very same spec is accepted.
	if err := provision.CheckSpec(provision.DefaultNoopCapabilities, spec); err != nil {
		t.Fatalf("positive control: a fully-capable driver refuses the spec (%v), so the refusal "+
			"below would not be attributable to the missing capability", err)
	}

	err := drv.Create(context.Background(), spec)
	if err == nil {
		t.Fatal("a driver with no confidential store CREATED from a spec carrying the store " +
			"credential; want a refusal. Silently downgrading it would put a read+write key to the " +
			"operator's knowledge store into an ordinary, readable object.")
	}
	if direct := provision.CheckSpec(caps, spec); direct == nil {
		t.Error("provision.CheckSpec accepted the same spec under the same capabilities, so " +
			"Create's error came from somewhere else and this test is not measuring what it claims")
	}
}

// --------------------------------------------------------------------------
// The seam that a verbatim port would have got wrong.
// --------------------------------------------------------------------------

// TestTheClientIsInstalledWhereBothContainersCanSeeIt is the guard for the single
// defect a faithful port of the upstream shell would have shipped.
//
// 🔴 AN Init STEP AND THE AGENT PROCESS DO NOT SHARE A FILESYSTEM. The kubernetes
// driver renders Init as an initContainer, so anything it writes outside a shared
// volume is discarded before the agent ever runs — and the only writable surface
// both see is the WORKSPACE. Upstream's entry downloaded the client to /opt and
// linked it into /usr/local/bin; ported verbatim it would have installed nothing,
// with a green suite and a success echo in the log. k8s.workspaceVolumeName's own
// comment calls this "the single most common way an init container is written and
// silently does nothing".
//
// So this pins the RELATIONSHIP: every path the install WRITES is under the
// workspace, and the one path outside it — the command on PATH — is a
// [provision.File], which the driver places into both containers.
//
// ⚠ ONE WRITE OUTSIDE THE WORKSPACE IS DELIBERATE: [cairnBuildDir], the build's
// scratch (toolchain and caches). It is allowed by its exact path and nothing
// else, because its whole point is to be discarded with the init container; the
// binary the agent runs is built into the staging directory, which the
// assertions below pin to the workspace.
func TestTheClientIsInstalledWhereBothContainersCanSeeIt(t *testing.T) {
	cfg := storeConfig()
	spec := mustBuild(t, fixtureAgent(), cfg, storeOpts())

	if len(spec.Init) == 0 {
		t.Fatal("no Init entry, so this guard is measuring nothing")
	}
	entry := spec.Init[0]

	// Every destination the entry writes to. Read off the verbs that create or
	// move something, so a new write with a new verb is a parse failure rather
	// than a silent pass.
	writes, scratch := 0, 0
	for _, l := range strings.Split(entry, "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		var targets []string
		switch f[0] {
		case "mkdir":
			targets = f[len(f)-1:]
		case "rm":
			targets = f[len(f)-1:]
		case "mv":
			targets = f[len(f)-2:]
		default:
			continue
		}
		for _, target := range targets {
			// The build scratch, spelled here rather than read from its constant,
			// and allowed by EXACT path: a prefix match would admit any write
			// under /tmp.
			if target == "/tmp/muster-cairn-build" {
				scratch++
				continue
			}
			writes++
			if !strings.HasPrefix(target, cfg.WorkspacePath+"/") {
				t.Errorf("the install writes to %q, which is OUTSIDE the workspace %q.\n"+
					"🔴 Init runs in a separate container whose own filesystem is discarded when it "+
					"exits. A path outside the shared workspace volume is written and then lost, and "+
					"the install reports success for a client the agent will never see.",
					target, cfg.WorkspacePath)
			}
		}
	}
	// A count, so a parser that stopped matching cannot report a clean zero.
	if writes < 4 {
		t.Errorf("found only %d write targets in the install entry; expected at least 4 (stage "+
			"removal, stage creation, old-install removal, the swap). A parser matching nothing "+
			"would report no violations either.", writes)
	}
	// The scratch is created, and removed again before the swap: three lines
	// (`rm`, `mkdir`, `rm`). A different count means the scratch grew a second
	// use, which is a reason to re-read the paragraph above, not to edit this
	// number.
	if scratch != 3 {
		t.Errorf("found %d writes to the build scratch, want 3 (clear, create, remove):\n%s", scratch, entry)
	}
	if cairnBuildDir != "/tmp/muster-cairn-build" {
		t.Errorf("cairnBuildDir moved to %q; the allowance above is spelled by value and must move "+
			"with it deliberately", cairnBuildDir)
	}

	// The one thing that must be OUTSIDE the workspace is the command on PATH, and
	// it must be a File rather than something the shell writes.
	wrapper, ok := fileAt(spec, cairnWrapperPath)
	if !ok {
		t.Fatalf("no file at %s — the command on PATH cannot be created by the install script, "+
			"because that script's writes do not survive into the agent's container",
			cairnWrapperPath)
	}
	if strings.HasPrefix(cairnWrapperPath, cfg.WorkspacePath+"/") {
		t.Errorf("the wrapper is inside the workspace at %s, so it is not on PATH", cairnWrapperPath)
	}
	if got := wrapper.EffectiveMode(); got&0o111 == 0 {
		t.Errorf("the wrapper's mode is %v, which is not executable — the file IS the command", got)
	}
	if wrapper.Secret {
		t.Error("the wrapper is marked Secret; it holds no credential and marking it one would " +
			"make a driver without a confidential store refuse the whole spec over a shell stub")
	}

	// And it must point at where the install actually put the client, or the two
	// halves each work and the pair does not.
	wantTarget := cairnEntrypoint(cfg.WorkspacePath)
	if !strings.Contains(string(wrapper.Content), wantTarget) {
		t.Errorf("the wrapper does not exec %q:\n%s", wantTarget, wrapper.Content)
	}
	// ⚠ THE ENTRYPOINT PATH IS NOT SPELLED IN THE INSTALL, AND THAT IS CORRECT
	// rather than a gap: the binary is built into the STAGING directory (GOBIN),
	// and the swap renames that directory into place. So what the install must
	// produce is the DIRECTORY the wrapper's target sits in, plus a build into the
	// staging copy. An earlier draft of this assertion looked for the joined path
	// and failed — a finding about the assertion, not the code, and worth
	// recording so the next reader does not "fix" the install to satisfy it.
	wantDir := cairnClientDir(cfg.WorkspacePath)
	if !strings.Contains(entry, "GOBIN="+cairnStageDir(cfg.WorkspacePath)+" ") {
		t.Errorf("the build does not write its binary into the staging directory, so the swap "+
			"moves a directory with no client in it:\n%s", entry)
	}
	if !strings.Contains(entry, "mv "+cairnStageDir(cfg.WorkspacePath)+" "+wantDir) {
		t.Errorf("the install never moves the verified staging copy to %q, so the wrapper execs a "+
			"path nothing creates:\n%s", wantDir, entry)
	}
	if wantTarget != wantDir+"/cairn" {
		t.Errorf("the wrapper's target %q is not the entrypoint inside %q, so the two halves are "+
			"about different paths", wantTarget, wantDir)
	}
	// Behavioural half: the workspace is a Config field, so both sides must MOVE
	// with it. A structural check type-checks past a hardcoded default.
	other := storeConfig()
	other.WorkspacePath = "/opt/other-workspace"
	otherSpec := mustBuild(t, fixtureAgent(), other, storeOpts())
	otherWrapper, ok := fileAt(otherSpec, cairnWrapperPath)
	if !ok {
		t.Fatal("no wrapper in the second spec")
	}
	if strings.Contains(string(otherWrapper.Content), cfg.WorkspacePath) {
		t.Errorf("the wrapper still names the FIRST workspace %q after the config changed to %q — "+
			"the path is hardcoded somewhere", cfg.WorkspacePath, other.WorkspacePath)
	}
	if !strings.Contains(string(otherWrapper.Content), cairnEntrypoint(other.WorkspacePath)) {
		t.Errorf("the wrapper does not follow Config.WorkspacePath:\n%s", otherWrapper.Content)
	}
}

// curlFailsOnHTTPError reports whether the `curl` invocation on `line` passes an
// option that makes an HTTP error response a NON-ZERO exit status.
//
// 🔴 IT MATCHES THE FLAG AS A TOKEN, AND A SUBSTRING CHECK IS WHAT IT REPLACES. The
// previous form was `strings.Contains(line, "-sf") || strings.Contains(line,
// "--fail")` over the whole line, and it accepted two options that are not the one
// it meant plus any path that happened to spell one. Measured against a real 404 on
// the raw-content host:
//
//   - `curl -sf …`               exit 22, no file written — HAS the property.
//   - `curl -s --fail …`         exit 22, no file written — HAS the property.
//   - `curl -s --fail-with-body` exit 22, writes the 14-byte error body — HAS the
//     property. The body does not matter: the non-zero status reaches `|| exit 1`
//     and the install stops before anything reads the file.
//   - `curl -s --fail-early …`   EXIT 0, writes the 14-byte body `404: Not Found`
//     as the module — does NOT have the property. It is about abandoning a run of
//     several transfers early, not about HTTP status, and the old substring check
//     accepted it.
//
// So the accepted set is: a SHORT option bundle in which `f` is one of the OPTION
// LETTERS (`-sf`, `-fs`, `-sfL`, `-sfo./fail`), `--fail` exactly, or
// `--fail-with-body` exactly. A long option that merely starts with `--fail` is
// refused, because `--fail-early` is one.
//
// ⚠ ONLY TOKENS AFTER `curl` ARE CONSIDERED, and that is the second half of the
// same defect. The check ran over the whole line, which also carries `timeout`'s
// flags and both interpolated workspace paths — so a workspace path containing
// `-sf` would have satisfied it with a bare `curl -s`. Not live today
// (storeWorkspace is an ordinary path), and not a property a caller-supplied path
// should be able to decide.
//
// 🔴 AND `f` MUST BE AN OPTION LETTER, NOT A CHARACTER OF AN OPTION'S VALUE — the
// third half, filed as issue #15. This branch was `strings.HasPrefix(tok, "-") &&
// strings.ContainsRune(tok, 'f')`, and its comment read "`-f` anywhere in it is
// curl's fail flag", which is an invariant curl does not have: a short option's
// parameter may ride on the same token (`-K<file>`, `-o<file>`) or be the next one,
// and neither is scanned for option letters. Measured on curl 8.21.0 against the
// same real 404:
//
//   - `curl -so./fail …`   EXIT 0, 14-byte error body written to ./fail — satisfied
//     the old predicate while passing no fail flag at all.
//   - `curl -sK./fail.conf` EXIT 0, same body written as the file. The `f` is in the
//     config path.
//   - `curl -s -o -sf …`   EXIT 0, 14-byte body written to a file named `-sf`. A
//     SEPARATED value may itself start with `-`, so skipping the token is not
//     optional.
//   - `curl -sfo./fail …`  EXIT 22 — an `f` reached BEFORE a value-taking letter is
//     still the fail flag, so the parse must stop at the value, not at the bundle.
//
// ⚠ THE ISSUE'S OWN EXAMPLE, `-sK/dev/null`, IS NOT ONE OF THE CASES THAT CHANGED:
// it contains no `f` at all, so the old predicate refused it too. The rows measured
// RED against the old predicate are the three above.
//
// The parse is therefore curl's: walk the letters left to right, accept on `f`, and
// stop at the first letter that takes a parameter, because from there the token is
// data.
func curlFailsOnHTTPError(line string) bool {
	fields := strings.Fields(line)
	start := -1
	for i, f := range fields {
		if f == "curl" || strings.HasSuffix(f, "/curl") {
			start = i
			break
		}
	}
	if start < 0 {
		return false
	}
	args := fields[start+1:]
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if strings.HasPrefix(tok, "--") {
			if tok == "--fail" || tok == "--fail-with-body" {
				return true
			}
			continue
		}
		if !strings.HasPrefix(tok, "-") {
			continue
		}
		// A short bundle. `f` counts only while we are still reading option
		// letters; the first letter that takes a parameter ends them.
		letters := tok[1:]
		for j := 0; j < len(letters); j++ {
			if letters[j] == 'f' {
				return true
			}
			if strings.IndexByte(curlShortOptionsTakingAValue, letters[j]) < 0 {
				continue
			}
			if j == len(letters)-1 {
				// Nothing bundled after it, so the parameter is the NEXT
				// token — and that token can start with `-` (measured
				// above), so it must be consumed rather than re-parsed.
				i++
			}
			break
		}
	}
	return false
}

// curlShortOptionsTakingAValue is every short option curl prints with a `<…>`
// parameter, and it is the whole class the parse above needs: for those letters and
// only those, what follows in the token is a value rather than more option letters.
//
// 🔴 IT IS ENUMERATED FROM curl's OWN `--help all`, NOT FROM THE TWO EXAMPLES IN THE
// BUG. Issue #15 names `-K` and `-o`; hardcoding that pair would have left the same
// hole under `-b`, `-d`, `-w`, `-H` and twenty others, which is the defect re-filed
// one letter at a time. Taken from curl 8.21.0:
//
//	curl --help all | grep -oE '^ +-[a-zA-Z0-9#:], --[a-z0-9-]+ <'
//
// `-h/--help <subject>` is in the set: its parameter is optional, but when something
// IS bundled onto it curl reads that as the subject, which is the case this parse is
// about. `-f` is deliberately absent — `--fail` is a boolean.
//
// ⚠ TWO NEIGHBOURING CLASSES ARE DELIBERATELY NOT HANDLED, because neither can
// produce a WRONG ANSWER here and both would cost a second option table to track.
// (1) A LONG option's separated value (`--output -sf`) is not skipped; a value
// starting with `--` would have to spell `--fail` or `--fail-with-body` exactly to
// be accepted, and one starting with a single `-` is caught by this same parse. (2)
// `-K <file>` and `--config <file>` can themselves CONTAIN `fail`, and a file's
// contents are not readable from a string check — so this predicate answers about
// the command line, which is what the install ships.
const curlShortOptionsTakingAValue = "AbCcDdEeFHhKmoPQrTtUuwXxYyz"

// TestTheFailFlagCheckAcceptsOnlySpellingsThatActuallyFailOnAnHTTPError is the
// negative control for the guard above.
//
// 🔴 A GUARD IS A CLAIM ABOUT AN INSTRUMENT UNTIL THE INSTRUMENT HAS BEEN WATCHED TO
// GO RED. The predicate it replaces was green for `curl -s --fail-early`, which was
// measured to exit 0 and write a 404 body as the module — i.e. the guard passed in
// exactly the state it exists to refuse. Every row below is a measured invocation,
// not a reading of the man page; `want` is whether curl's exit status was non-zero
// on a real 404.
func TestTheFailFlagCheckAcceptsOnlySpellingsThatActuallyFailOnAnHTTPError(t *testing.T) {
	const url = "\"https://example.invalid/x\""
	for _, c := range []struct {
		name string
		line string
		want bool
	}{
		{"short bundle", "curl -sf " + url + " -o /tmp/x", true},
		{"short bundle reordered", "curl -fs " + url + " -o /tmp/x", true},
		{"short bundle with more flags", "curl -sfL " + url + " -o /tmp/x", true},
		{"long form", "curl -s --fail " + url + " -o /tmp/x", true},
		{"long form keeping the body", "curl -s --fail-with-body " + url + " -o /tmp/x", true},

		// 🔴 THE THIRD HALF (issue #15): THE `f` MUST BE AN OPTION LETTER, NOT A
		// CHARACTER OF AN OPTION'S VALUE. curl lets a short option's parameter ride on
		// the same token (`-K<file>`, `-o<file>`) or be the next one, and neither is
		// scanned for option letters. Measured against the same real 404 as the rows
		// above, on curl 8.21.0, each command exactly as the row spells it:
		//
		//   - `curl -sK./fail.conf …` EXIT 0, wrote the 14-byte body as the file (with
		//     a readable ./fail.conf present; a MISSING one exits 26 for an unrelated
		//     reason, which is why the config file was created before measuring).
		//   - `curl -so./fail …`      EXIT 0, wrote the 14-byte body to ./fail.
		//   - `curl -s -o -sf …`      EXIT 0, wrote the 14-byte body to a file named
		//     `-sf`. A SEPARATED value may itself start with `-`.
		//   - `curl -sfo./fail …`     EXIT 22 — an `f` reached BEFORE a value-taking
		//     letter is still the fail flag, so the fix must not over-refuse.
		//
		// 🔴 EVERY BUNDLED VALUE HERE IS CHOSEN SO THAT NO OTHER VALUE-TAKING LETTER
		// TERMINATES THE BUNDLE BEFORE THE `f`, and that is not cosmetic — it is what
		// makes the rows sensitive to the letter each one is about. The first drafts used
		// `-sK/etc/curl.conf` and `-so/tmp/f`, and a mutation sweep killed them: `/etc/…`
		// hits `-e` and `/tmp/…` hits `-t`, so removing `K` or `o` from
		// [curlShortOptionsTakingAValue] left both rows GREEN — passing for a letter the
		// row was not about. `fail`, `./` and `.conf` contain no value-taking letter.
		//
		// ⚠ `-sK/dev/null` IS THE ISSUE'S OWN EXAMPLE AND IT IS NOT A RED ROW. The issue
		// says it "satisfies the predicate"; it does not — `-sK/dev/null` contains no `f`
		// at all, so the old `ContainsRune(tok, 'f')` refused it too. It is kept as a pin
		// that the parse does not invent a flag, not as evidence of the defect; the rows
		// that were measured RED against the old predicate are the three above it.
		{"a config path bundled onto -K is not the flag", "curl -sK./fail.conf " + url, false},
		{"an output path bundled onto -o is not the flag", "curl -so./fail " + url, false},
		{"a separated value spelling the flag is not the flag", "curl -s -o -sf " + url, false},
		{"a bundled value with no f at all", "curl -sK/dev/null " + url + " -o /tmp/x", false},
		{"the fail flag before a bundled value still counts", "curl -sfo./fail " + url, true},

		{"no fail flag at all", "curl -s " + url + " -o /tmp/x", false},
		// The measured defect: exit 0 on a 404, body written as the file.
		{"fail-early is a different option", "curl -s --fail-early " + url + " -o /tmp/x", false},
		// The second half: the flag must be curl's, not a path's.
		{"a path spelling the flag does not count", "curl -s " + url + " -o /srv/-sf/mod.py", false},
		{"timeout's own flags do not count", "timeout -k 5 60 curl -s " + url, false},
		{"no curl on the line", "python3 -c \"import x\" --fail", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := curlFailsOnHTTPError(c.line); got != c.want {
				t.Errorf("curlFailsOnHTTPError(%q) = %v, want %v.\n\n"+
					"Accepted spellings are the ones MEASURED to exit non-zero on a real 404: a "+
					"short bundle in which `f` is one of the OPTION LETTERS, `--fail`, or "+
					"`--fail-with-body`. Two things are refused because both were measured to exit "+
					"0 and write the error body as the file: `--fail-early`, and an `f` that belongs "+
					"to a bundled or separated option VALUE (`-so./fail`, `-o -sf`) rather than to "+
					"curl's fail flag.", c.line, got, c.want)
			}
		})
	}
}

// TestTheCairnInstallDoesNotSwallowItsOwnFailures pins the deliberate inversion of
// the upstream contract.
//
// 🔴 UPSTREAM'S ENTRY COULD NOT FAIL, AND THAT WAS THE PROBLEM. It was wrapped in
// `{ … } || :` with WARNING echoes, because a bare non-zero exit in that chart's
// startup script was a crash loop rather than a missing file — so nothing in the
// block could ever be OBSERVED to fail. muster's driver runs Init under `sh -eu`
// and states that a failing step should stop the instance. Importing the swallow
// would have imported the workaround without the problem.
//
// ⚠ AND THE COST IS REAL: a transient fetch failure now crash-loops the eligible
// instance. The argument for accepting it is that the prose shipped alongside TELLS
// the agent it has a working client, so a soft failure would ship exactly the
// falsehood the gate exists to prevent, with no channel to report it.
func TestTheCairnInstallDoesNotSwallowItsOwnFailures(t *testing.T) {
	cmd, err := cairnInstallCommand(storeWorkspace)
	if err != nil {
		t.Fatalf("cairnInstallCommand: %v", err)
	}

	for _, swallow := range []string{"|| :", "|| true", "; true", "|| echo", "set +e"} {
		if strings.Contains(cmd, swallow) {
			t.Errorf("the install entry contains %q, which prevents a failure from reaching the "+
				"driver.\nInit runs under `sh -eu` and a failing step is meant to stop the instance "+
				"with a log. A swallowed failure here ships prose claiming a client that is not "+
				"installed — the exact falsehood the configuration gate exists to prevent.", swallow)
		}
	}

	// The positive half: the entry must contain at least one construct whose
	// failure propagates, or the absence above is satisfied by an empty string.
	// The digest check is that construct: `sha256sum -c` exits non-zero on a
	// mismatch, and it is the last command of its pipeline, so `-e` sees it.
	if !strings.Contains(cmd, "| sha256sum -c - >/dev/null\n") {
		t.Error("the install entry has no failing-capable verification step at all, so the absence " +
			"of a swallow proves nothing")
	}

	// 🔴 `curl -f` IS THE LOAD-BEARING HALF. Measured against a real 404 on the
	// raw-content host: `curl -s` exits 0 and writes the error body as the file,
	// `curl -sf` exits 22. Without the flag an HTTP error reaches the digest check
	// as a short file — which the digest check would then refuse, so the install
	// still fails, but as "checksum mismatch" rather than as the HTTP error it was.
	// The flag keeps the failure named for what it is.
	// ⚠ THE FLAG IS ACCEPTED IN EVERY SPELLING THAT HAS THE PROPERTY, AND IN NO
	// OTHER — see [curlFailsOnHTTPError], which is where the accepted set and the
	// measurement behind it live. Re-ordering curl's flags or writing `--fail` in
	// full is not a red test; writing a DIFFERENT option whose name merely starts
	// the same way is.
	var fetch string
	for _, l := range strings.Split(cmd, "\n") {
		if strings.Contains(l, "curl ") {
			fetch = l
			break
		}
	}
	if fetch == "" {
		t.Fatal("no `curl` line in the install entry, so the assertions below would pass " +
			"vacuously over a string that fetches nothing")
	}
	if !curlFailsOnHTTPError(fetch) {
		t.Errorf("the fetch does not pass a curl flag that makes an HTTP error a non-zero exit:\n"+
			"  %s\n\n"+
			"Without one curl exits 0 on an HTTP error and writes the error page as the file — "+
			"measured against a real 404: `curl -s` exits 0 with a 14-byte body, `curl -sf` exits "+
			"22 — so `|| exit 1` never fires and the loop reports success with a module replaced "+
			"by an error page. Accepted spellings are listed on curlFailsOnHTTPError; each was "+
			"measured against a real 404 rather than read off the man page.", fetch)
	}
	// The fetch must run at the top level of the entry, where `sh -e` sees its
	// status. Inside an `sh -c '…'` subshell (the shape the old per-file fetch
	// loop had) a failure only propagates if the subshell carries it out.
	if strings.Contains(fetch, "sh -c") {
		t.Errorf("the fetch runs inside a subshell, so its failure does not reach the outer "+
			"`-e` unless the subshell propagates it:\n  %s", fetch)
	}
}

// TestAWorkspacePathThatWouldBreakTheInterpolationIsRefused covers the one place
// caller data reaches a shell unquoted.
//
// 🔴 THE WORKSPACE PATH IS SPLICED INTO THE INSTALL'S SHELL COMMAND AND INTO THE
// WRAPPER SCRIPT. A quote, a dollar, a backtick or whitespace breaks out of a word
// or splits it, and the failure would appear at container start as a broken image
// rather than at build time as a configuration mistake.
func TestAWorkspacePathThatWouldBreakTheInterpolationIsRefused(t *testing.T) {
	// Positive control: the fixture path must be ACCEPTED, or every row below
	// passes because the function refuses everything.
	if _, err := cairnInstallCommand(storeWorkspace); err != nil {
		t.Fatalf("positive control: the ordinary workspace %q is refused (%v), so the refusals "+
			"below prove nothing", storeWorkspace, err)
	}

	for _, bad := range []string{
		`/srv/a'b`,
		`/srv/a"b`,
		"/srv/a`b",
		`/srv/a$b`,
		`/srv/a b`,
		"/srv/a\tb",
		`/srv/a\b`,
	} {
		t.Run(fmt.Sprintf("%q", bad), func(t *testing.T) {
			if _, err := cairnInstallCommand(bad); err == nil {
				t.Errorf("workspace %q was accepted; it would break the shell command the path "+
					"is spliced into", bad)
			}
			// And through the public door, so the refusal is reachable rather than
			// only true of the helper.
			cfg := storeConfig()
			cfg.WorkspacePath = bad
			if _, err := Build(fixtureAgent(), cfg, storeOpts()); err == nil {
				t.Errorf("Build accepted workspace %q with the integration on", bad)
			}
			// ⚠ THE SAME PATH MUST STILL BUILD WITH THE INTEGRATION OFF. This
			// refusal belongs to the cairn interpolation, not to workspace paths in
			// general, and widening it would break installations that never
			// configured a store.
			off := storeConfig()
			off.WorkspacePath = bad
			off.CairnURL, off.CairnToken = "", ""
			if _, err := Build(fixtureAgent(), off, Options{}); err != nil {
				t.Errorf("Build refused workspace %q with the integration OFF (%v); the refusal "+
					"belongs to the cairn interpolation, not to workspace paths", bad, err)
			}
		})
	}
}

// TestTheInitLedgerIsExactAndTheClientInstallComesFirst pins Init's composition.
//
// 🔴 A COUNT AND AN ORDER, NOT A CONTAINS. Init is a shell contract joined with
// newlines, so an entry appended anywhere is invisible to a check that only asks
// whether the cairn step is present. The ORDER matters in one direction: the
// autosave entry BACKGROUNDS a daemon, so a step after it races the daemon's first
// snapshot while a step before it cannot.
func TestTheInitLedgerIsExactAndTheClientInstallComesFirst(t *testing.T) {
	// A repo-backed agent, so the autosave entry is present too and the ordering
	// claim has two entries to be about.
	a := fixtureAgent()
	if a.Repo == "" {
		t.Fatal("the fixture agent has no repository, so there is no second Init entry and this " +
			"guard cannot see an ordering at all")
	}
	spec := mustBuild(t, a, storeConfig(), storeOpts())

	if len(spec.Init) != 2 {
		t.Fatalf("Init has %d entries, want exactly 2 (the client install, then the autosave "+
			"daemon):\n%#v", len(spec.Init), spec.Init)
	}
	if !strings.Contains(spec.Init[0], cairnRev) {
		t.Errorf("Init[0] is not the client install:\n%s", spec.Init[0])
	}
	if !strings.Contains(spec.Init[1], autosavePath) {
		t.Errorf("Init[1] is not the autosave invocation:\n%s", spec.Init[1])
	}
	if !strings.HasSuffix(strings.TrimSpace(spec.Init[1]), "&") {
		t.Errorf("Init[1] is not backgrounded, so the ordering claim above is about something else:\n%s",
			spec.Init[1])
	}

	// With the integration off, the autosave entry is the ONLY one — i.e. the
	// install did not leave an empty string behind.
	off := storeConfig()
	off.CairnURL, off.CairnToken = "", ""
	offSpec := mustBuild(t, a, off, Options{})
	if len(offSpec.Init) != 1 {
		t.Errorf("with the integration off Init has %d entries, want exactly 1:\n%#v",
			len(offSpec.Init), offSpec.Init)
	}
}

// TestTheStoreFixtureCanSeeAHardcodedConstant is the mechanical control for this
// file's fixture discipline.
//
// 🔴 A FIXTURE THAT CAN ONLY PRODUCE A CONSTANT'S OWN VALUE CANNOT SEE A MUTANT
// THAT HARDCODES THE CONSTANT — it survives a fully green suite. This feeds values
// the constants cannot equal and watches the output move.
func TestTheStoreFixtureCanSeeAHardcodedConstant(t *testing.T) {
	cfg := storeConfig()
	if cfg.WorkspacePath == DefaultWorkspacePath {
		t.Fatalf("storeConfig().WorkspacePath equals DefaultWorkspacePath (%q), so a mutant that "+
			"hardcoded the default would survive every path assertion here", DefaultWorkspacePath)
	}
	if cfg.CairnURL == cfg.CairnToken {
		t.Fatal("the URL and the token are the same bytes, so a mutant writing one into both keys " +
			"would survive the credential-content assertion")
	}
	for _, pair := range [][2]string{
		{cfg.CairnURL, CairnConfigPath},
		{cfg.CairnToken, CairnConfigPath},
		{cfg.CairnURL, cairnWrapperPath},
		{cfg.CairnToken, cairnRev},
	} {
		if strings.Contains(pair[1], pair[0]) || strings.Contains(pair[0], pair[1]) {
			t.Errorf("fixture value %q overlaps the constant %q, so a mutant substituting one for "+
				"the other would survive", pair[0], pair[1])
		}
	}

	// And the output moves with the input, which is what "the fixture can see it"
	// means. Two DIFFERENT credentials, so a mutant that cached the first is caught.
	first := mustBuild(t, fixtureAgent(), cfg, storeOpts())
	second := cfg
	second.CairnToken = "a-different-fixture-credential-7ae0fb14"
	secondSpec := mustBuild(t, fixtureAgent(), second, storeOpts())

	f1, _ := fileAt(first, CairnConfigPath)
	f2, _ := fileAt(secondSpec, CairnConfigPath)
	if string(f1.Content) == string(f2.Content) {
		t.Error("changing Config.CairnToken did not change the credential file, so its value is " +
			"hardcoded somewhere")
	}
	if strings.Contains(string(f2.Content), cfg.CairnToken) {
		t.Errorf("the second credential file still carries the FIRST token:\n%s", f2.Content)
	}
}

// TestTheGoldenViewRedactsAConfidentialFileRatherThanOnlyAConfidentialVariable
// closes a gap this change made reachable.
//
// 🔴 THE GOLDEN IS A CHECKED-IN FILE. goldenView redacted Spec.Secrets — the
// confidential ENVIRONMENT — and that was complete while nothing in this package
// produced a confidential FILE. cairn.go now does, so a store credential added to
// the golden's fixture would have been committed verbatim. The redaction branches on
// the SAME flag a driver branches on, which is what makes a future secret file
// covered without anybody remembering.
//
// ⚠ IT IS AN INVARIANT GUARD. The golden's own fixture does not configure the store,
// so this has never gone red on a committed leak — it is here so that the day
// somebody adds a confidential file to that fixture, the leak does not happen.
func TestTheGoldenViewRedactsAConfidentialFileRatherThanOnlyAConfidentialVariable(t *testing.T) {
	spec := mustBuild(t, fixtureAgent(), storeConfig(), storeOpts())

	// Positive control: the bytes must be present before redaction, or the absence
	// after it proves nothing.
	if !strings.Contains(specBlob(t, spec), storeToken) {
		t.Fatal("positive control: the credential is not in the built spec, so redacting it " +
			"cannot be observed")
	}

	view := goldenView(spec)
	if strings.Contains(specBlob(t, view), storeToken) {
		t.Error("goldenView leaves a confidential file's bytes intact, so a golden regenerated " +
			"from a spec with a store credential would commit it")
	}
	// The PATH must survive — a regression that moved the credential elsewhere is
	// exactly what the golden exists to make loud.
	if _, ok := fileAt(view, CairnConfigPath); !ok {
		t.Errorf("goldenView dropped the confidential file entirely; the golden must still show "+
			"that a file exists at %s", CairnConfigPath)
	}
	// And a NON-secret file's bytes must still be visible, or the redaction is
	// indiscriminate and the golden stops being a useful diff.
	if !strings.Contains(specBlob(t, view), "#!/bin/sh") {
		t.Error("goldenView redacted the non-confidential wrapper too, which would hide the change " +
			"a reviewer most needs to see")
	}
}
