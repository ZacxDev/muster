package agentspec

import (
	"fmt"
	"path"
	"strings"

	"github.com/ZacxDev/muster/internal/provision"
)

// The subsystem-store ("cairn") integration: the client, its credential, and the
// one gate that decides whether either exists.
//
// # What this is
//
// cairn is the client for a hosted, curated knowledge store about how an
// operator's subsystems actually work — durable notes that outlive an instance.
// The store itself is not part of muster; this file builds its PUBLIC client
// (github.com/ZacxDev/cairn, pinned by sha) into one eligible instance and places
// the credential that client reads.
//
// # 🔴 IT SHIPS OFF, AND "OFF" MEANS NOTHING IS EMITTED AT ALL
//
// [Config.CairnURL] and [Config.CairnToken] are BOTH-OR-NEITHER, and with either
// one empty this file contributes no Init entry, no file and no environment
// variable. That is not a courtesy default: a store URL without a token is
// useless in exactly the case a credential exists for, and a token without a URL
// has nowhere to go. [Config.CairnConfigured] is the ONE predicate for that
// question and every branch below reads it — including the caller's, which uses
// the same method to decide whether the instruction prose may claim the
// capability. Two separately-spelled gates is how a prompt comes to describe a
// credential the instance does not hold.
//
// # 🔴 IT IS SCOPED TO ONE AGENT BY THE CALLER, NOT BY THIS PACKAGE
//
// The credential is READ+WRITE across ALL scopes of the store. A dispatched
// worker is a short-lived agent running a model over somebody's repository
// contents; handing every one of them a write key widens the blast radius of a
// bad turn or a prompt injection from "one branch on one repo" to "the operator's
// curated knowledge base", which nothing here would notice and no test could
// restore. So eligibility is [Options.CairnEligible] — an explicit input — and
// the policy that sets it lives with the caller that knows which agent is the
// supervisor. This package deliberately does not compare an agent name against a
// constant; [Options.SeedFiles] makes the same argument for the same reason.
//
// Widening it later is a one-line change at that caller. Un-polluting a store a
// fleet of agents wrote to is not, which is the asymmetry that sets the default.
//
// # 🔴 THE CLIENT IS A GO PROGRAM, BUILT FROM SOURCE IN THE INIT CONTAINER
//
// The client this file used to install was a Python script plus nine `lib/*.py`
// modules, fetched file by file from the raw-content host and import-probed. That
// client was DELETED upstream; at [cairnRev] the repository's only client is the
// Go program `cmd/cairn` (its README: "one Go binary"). The repository publishes
// no release binaries, so the install builds it: it downloads a pinned Go
// toolchain, verifies the archive against a pinned sha256, and runs
// `go install <cairnPackage>@<cairnRev>`. The module proxy resolves a full sha to
// a pseudo-version and the checksum database verifies the module, so the pin is
// as immutable as the raw-content fetch it replaces.
//
// ⚠ THE COST IS A TOOLCHAIN DOWNLOAD AND A BUILD ON EVERY START OF THE ELIGIBLE
// INSTANCE, and a reviewer should weigh it rather than wave it through. MEASURED
// at [cairnRev], amd64, two points: the whole rendered entry took 14 s of wall
// clock run under `sh -eu -c` in the gateway agent runtime image capped at 2 CPUs,
// and the same steps took 26 s directly on a workstation; the toolchain plus
// module and build caches were 385 MB, and the binary is 11 MB. The caches live in [cairnBuildDir], under the init
// container's OWN filesystem, which the driver discards when that container exits
// — so the 385 MB never reaches the workspace volume. Only the binary does.
//
// # 🔴 WHAT CHANGED ON THE WAY ACROSS FROM UPSTREAM, AND WHY EACH CHANGE IS FORCED
//
// Upstream this was one shell entry appended to a Helm chart's
// extraInitCommands, which ran in the APPLICATION container under `set -e`. Three
// properties of that environment do not hold here, and a verbatim port would have
// been broken in a way no test of the string could see:
//
//  1. 🔴 [provision.Spec.Init] RUNS IN A SEPARATE CONTAINER. The kubernetes
//     driver renders it as an initContainer (internal/provision/k8s/render.go),
//     and that container's own filesystem is discarded when it exits. Upstream's
//     entry installed the client to /opt and linked it into /usr/local/bin —
//     both of which would vanish before the agent ever ran. The only writable
//     surface both containers see is the WORKSPACE volume, which is why the
//     binary lands under the workspace and the wrapper that reaches it is a
//     [provision.File] (placed by the driver into both containers) rather than
//     something the shell writes. k8s.workspaceVolumeName's own comment names
//     this as "the single most common way an init container is written and
//     silently does nothing". The same property is what [cairnBuildDir] RELIES
//     on: the build's scratch is meant to be discarded.
//  2. 🔴 FAILURE IS HARD HERE, AND UPSTREAM'S WAS SOFT. Upstream wrapped the
//     whole entry in `{ … } || :` and echoed WARNING lines, because a bare
//     non-zero exit in that chart's startup script was a crash loop rather than
//     a missing file — so nothing in that block could ever be observed to fail.
//     muster's driver runs Init under `sh -eu` and states that a failing step
//     SHOULD stop the pod. Importing the swallow would have imported the
//     workaround without the problem, which is the specific mistake autosave.go's
//     header warns about.
//     ⚠ THE COST IS REAL AND A REVIEWER SHOULD WEIGH IT RATHER THAN WAVE IT
//     THROUGH: a transient failure fetching the toolchain or the module now
//     crash-loops the eligible instance instead of degrading it. The argument for
//     accepting that is the gate above — the install exists only because an
//     operator supplied a store credential, and the prose that ships with it
//     TELLS the agent it has a working client. A soft failure would ship exactly
//     the falsehood the gate exists to prevent, with no channel to report it; a
//     crash loop is a log.
//  3. THE CREDENTIAL IS DATA, NOT A SHELL WRITE. Upstream read two env vars in
//     the init script, tested them with `[ -n … ]`, and printf'd a file under a
//     umask. Here it is a [provision.File] with Secret set, so the driver places
//     it at mode 0600 and a driver whose Capabilities.Secrets is false REFUSES
//     the spec instead of downgrading it. The `[ -n … ]` arm disappears with the
//     shell that needed it — the Go gate above is the only gate, and it is
//     type-checked.
//
// # ⚠ WHAT WAS DROPPED
//
//   - THE `SUBSYSTEM_STORE_*` COMPATIBILITY SPELLINGS. Upstream wrote four keys
//     into the credential file — the current `CAIRN_*` pair and the pre-rename
//     `SUBSYSTEM_STORE_*` pair — because its live pods could be running a client
//     older than the rename. muster has no such pod: [cairnRev] and this file
//     ship in one commit, so the only client an installation can get is the one
//     pinned here, which reads the current names. MEASURED at [cairnRev]: with
//     [EnvCairnConfig] naming a file that holds only `CAIRN_URL` and
//     `CAIRN_TOKEN`, a read verb reaches the named URL; with it naming a missing
//     file, the client refuses at exit 3 naming `CAIRN_URL, CAIRN_TOKEN` and the
//     file it looked in.
//   - THE WARNING ECHOES. They belonged to the soft-failure arms, which are gone
//     with item 2 above.
const (
	// cairnRev pins the github.com/ZacxDev/cairn revision the client is built
	// from.
	//
	// 🔴 PINNED BY SHA, AND NOT VENDORED. The store deliberately has ONE reader
	// implementation, so a vendored copy in this repository would be a second one
	// with nothing to keep it honest. A full sha in a PUBLIC repository needs no
	// credential and cannot move under us.
	//
	// 🔴 BUMPING THIS MEANS RE-MEASURING [chiefCairnSection] IN THE SAME COMMIT.
	// Every verb form, flag and exit code that prose names is a property of THIS
	// revision, and the prose is what tells the agent how to write. The previous
	// pin sat 332 commits behind upstream while the prose described a client that
	// no longer existed. TestCairnRevAndToolchainAreOneLedger fails on this moving
	// alone, and its message says what to re-check.
	cairnRev = "710d15c9230c105e29c3aa7e765c9d03f82b8784"

	// cairnPackage is the client's Go package at [cairnRev]: `cmd/cairn` of the
	// one module, github.com/ZacxDev/cairn. The repository also builds
	// cairn-server, cairn-ui and cairn-capture; an agent host needs only this one
	// (the README's own words).
	cairnPackage = "github.com/ZacxDev/cairn/cmd/cairn"

	// cairnGoVersion is the toolchain the install builds with.
	//
	// 🔴 IT MUST SATISFY THE `go` LINE OF THE MODULE AT [cairnRev], which reads
	// `go 1.25` with no `toolchain` line. The build runs with GOTOOLCHAIN=local, so
	// a module that later asks for a newer Go fails the build LOUDLY instead of
	// silently downloading a second, unpinned toolchain. The upstream flake builds
	// the client with its Go 1.25 builder, so this is the same minor version.
	cairnGoVersion = "go1.25.14"

	// cairnGoSHA256AMD64 and cairnGoSHA256ARM64 are the published sha256 of the
	// `<cairnGoVersion>.linux-<arch>.tar.gz` archives, read from the Go download
	// index (go.dev/dl/?mode=json). The install refuses an archive that does not
	// match, so a tampered or truncated download never reaches `tar`.
	cairnGoSHA256AMD64 = "a21ae5633a269bcd7e90cf767e48225633795e99d831742cbf3397064fee7712"
	cairnGoSHA256ARM64 = "9bf234ea70ffec9347fdf6b22ce4add51717d3386a38a441e8c8743fceb5eaee"

	// cairnGoSource is the base the toolchain archive is fetched from.
	cairnGoSource = "https://dl.google.com/go/"

	// cairnBuildDir is the build's scratch: the toolchain, GOPATH and GOCACHE.
	//
	// 🔴 IT IS DELIBERATELY OUTSIDE THE WORKSPACE. Item 1 of this file's header is
	// the reason every OTHER write lands in the workspace — an init container's own
	// filesystem is discarded when it exits — and that is exactly the property
	// wanted here: ~385 MB of toolchain and caches that nothing after the build
	// needs. Putting it in the workspace would leave it on a persistent volume, in
	// somebody's repository checkout.
	cairnBuildDir = "/tmp/muster-cairn-build"

	// cairnWrapperPath is where the on-PATH entrypoint is placed. It is a
	// [provision.File], so it exists in BOTH the init container and the
	// application container — which is what lets the install's last probe run the
	// very command the agent will invoke.
	cairnWrapperPath = "/usr/local/bin/cairn"

	// cairnWrapperMode must be executable: the file IS the command on PATH.
	cairnWrapperMode = 0o755

	// CairnConfigPath is where the store credential is placed.
	//
	// 🔴 IT IS AN ABSOLUTE PATH OF OUR CHOOSING, AND [EnvCairnConfig] IS WHAT
	// MAKES THAT LEGAL. MEASURED at [cairnRev]: with the variable set, the client
	// reads the named file (and names it in its refusal when the file is missing);
	// unset, it reads a file under the user's home directory. Relying on the
	// default would mean asserting what HOME is inside an image this package has
	// never seen; naming the file explicitly removes that assumption FOR THE
	// CREDENTIAL.
	//
	// 🔴 FOR THE CREDENTIAL, AND NOT FOR THE CACHE. The client's `--help` states
	// its cache root defaults to `~/.cache/subsystem-store`, so every read verb
	// still writes a home-derived cache and [EnvCairnConfig] cannot move it. The
	// global `--cache PATH` option CAN move it, and is not passed: some verbs
	// refuse an explicit `--cache` when more than one store instance is
	// configured (it would make them share a directory), so the flag is only
	// unconditionally safe while a spec places exactly one credential. THE
	// CLOSING CONDITION is a change to [cairnWrapperFile] that passes `--cache`
	// under the workspace, checked by that change's reviewer against one
	// mechanical run: a read verb succeeding with an unwritable home.
	//
	// 🔴 CONSEQUENCE: THE INSTALL CAN REPORT SUCCESS OVER A CLIENT THAT CANNOT
	// FUNCTION, AND THESE ARE THE CASES. Both probes are `--help` — the staged
	// binary and then the command on PATH. MEASURED at [cairnRev]: with a
	// READ-ONLY home and no credential configured, `cairn --help` exits 0. So
	// neither of the following is observable at install time — each surfaces
	// later, when the agent runs a verb:
	//   - A HOME THE PROCESS CANNOT WRITE. Every read verb wants a cache beneath
	//     it; nothing in the install ever tries to create one.
	//   - A CREDENTIAL THE PROCESS CANNOT READ. The file lands 0600 (see
	//     [cairnCredentialMode]), and NOTHING in internal/provision sets a
	//     SecurityContext, RunAsUser, RunAsGroup or FSGroup for this kind, so
	//     under an image whose user is not the mount's owner the credential is
	//     unreadable. The client then refuses at exit 3 naming the two variables
	//     it wanted and the file it looked in: loud, but only once a verb runs.
	//
	// ⚠ AND THE RUNTIME IMAGE MUST PROVIDE `uname`, `curl`, `sha256sum`, `tar`
	// WITH gzip, AND A `timeout` THAT ACCEPTS `-k`, plus egress on 443 to the Go
	// download host, the Go module proxy and the checksum database. It no longer
	// needs `python3`. The install uses each and checks for none of them; a
	// missing one fails the INSTALL rather than the agent, which is the better of
	// the two failures and still not a diagnosed one. docs/provisioner.md
	// repeats the list for whoever configures the store.
	CairnConfigPath = "/etc/muster/cairn/env"

	// cairnCredentialMode is stated rather than left to [provision.File]'s
	// Secret default.
	//
	// ⚠ IT IS THE SAME VALUE THAT DEFAULT WOULD PRODUCE, AND WRITING IT IS STILL
	// WORTH IT: a reader asking "what mode does the store token land at" should
	// not have to resolve a zero value through another package to find out.
	cairnCredentialMode = 0o600

	// cairnDirName is the workspace-relative directory the client is installed
	// into. The leading dot keeps it out of the way of an agent's `ls`, and it
	// sits under one parent so a future second artefact has somewhere to go
	// without another top-level dotfile in somebody's repository checkout.
	cairnDirName = ".muster/cairn"

	// cairnStageDirName is where a build is staged before it replaces a previous
	// install.
	//
	// ⚠ THE SWAP IS DESTRUCTIVE AND ORDERED, WHICH ONLY MATTERS FOR A PERSISTENT
	// WORKSPACE. `mv` needs its destination gone or it nests the staging
	// directory inside it, so the old install is removed first. Under `sh -eu`
	// that line is unreachable unless the staged binary has already been built
	// AND probed, so a failed build leaves a previous good install alone.
	cairnStageDirName = ".muster/.cairn.part"
)

// CairnConfigured reports whether a USABLE store credential exists: BOTH
// coordinates, non-blank.
//
// 🔴 IT IS EXPORTED BECAUSE THE CALLER NEEDS THE SAME ANSWER. The instance's spec
// and the instance's PROSE are built in two places, and they must not be able to
// disagree about whether the agent holds a credential — a prompt that describes a
// read+write key the pod does not carry makes the agent report a working
// subsystem as broken. One predicate, read by both, is what makes that
// impossible rather than merely unlikely.
func (c Config) CairnConfigured() bool {
	return strings.TrimSpace(c.CairnURL) != "" && strings.TrimSpace(c.CairnToken) != ""
}

// cairnEnabled is the whole gate: the caller declared this agent eligible AND the
// installation has a usable credential.
func cairnEnabled(cfg Config, opts Options) bool {
	return opts.CairnEligible && cfg.CairnConfigured()
}

// cairnClientDir is where the client's binary lives inside the instance.
func cairnClientDir(workspace string) string { return path.Join(workspace, cairnDirName) }

// cairnStageDir is where a build is staged.
func cairnStageDir(workspace string) string { return path.Join(workspace, cairnStageDirName) }

// cairnEntrypoint is the binary the wrapper execs. `go install` names it after the
// package's last path element, `cairn`.
func cairnEntrypoint(workspace string) string { return path.Join(cairnClientDir(workspace), "cairn") }

// checkCairnWorkspace refuses a workspace path this file cannot safely
// interpolate.
//
// 🔴 THE PATH REACHES A SHELL. The install entry is a [provision.Spec.Init]
// string — the least portable field in the spec by its own doc — and the wrapper
// is a shell script. A quote, a dollar, a backtick or whitespace would break out
// of a word or split it, so it is refused at build time where the caller can see
// it rather than at container start where it reads as a broken image.
//
// ⚠ IT IS NOT A GENERAL PATH VALIDATOR and must not grow into one. It refuses the
// characters THIS interpolation cannot survive; everything else about a legal
// absolute path is the driver's business.
func checkCairnWorkspace(workspace string) error {
	const unsafe = "'\"`$\\ \t\n"
	if i := strings.IndexAny(workspace, unsafe); i >= 0 {
		return fmt.Errorf("agentspec: the cairn install cannot be built for workspace %q: it contains %q, "+
			"which this package interpolates unquoted into a shell command "+
			"(set Config.WorkspacePath to a path without quotes, whitespace, `$`, a backslash or a backtick, "+
			"or leave Config.CairnURL/CairnToken empty)", workspace, workspace[i:i+1])
	}
	return nil
}

// cairnWrapperFile is the on-PATH entrypoint, as data.
//
// 🔴 IT IS A FILE AND NOT A SHELL WRITE, AND THAT IS WHAT MAKES THE WHOLE
// INSTALL WORK AT ALL. See item 1 of this file's header: an Init step's writes to
// the container filesystem do not survive into the application container, so the
// command on PATH cannot be created by the install script. Placed as a file, the
// driver puts it in both containers — which also means the install's last probe
// exercises the real wrapper rather than a staged copy.
func cairnWrapperFile(workspace string) provision.File {
	return provision.File{
		Path:    cairnWrapperPath,
		Mode:    cairnWrapperMode,
		Content: []byte("#!/bin/sh\nexec " + cairnEntrypoint(workspace) + " \"$@\"\n"),
	}
}

// cairnCredentialFile is the store credential, as a confidential file.
//
// The two keys are the spellings the client at [cairnRev] reads; see this file's
// header for why the pre-rename aliases are not written.
func cairnCredentialFile(cfg Config) provision.File {
	return provision.File{
		Path:    CairnConfigPath,
		Mode:    cairnCredentialMode,
		Secret:  true,
		Content: []byte("CAIRN_URL=" + strings.TrimSpace(cfg.CairnURL) + "\nCAIRN_TOKEN=" + strings.TrimSpace(cfg.CairnToken) + "\n"),
	}
}

// cairnInstallCommand is the single [provision.Spec.Init] entry that installs the
// client.
//
// It is a function rather than an inline append so a guard can assert on the
// ENTRY: entries are joined with "\n" before a shell sees them, which makes a
// line appended after this one indistinguishable from a line inside it when you
// only look at the joined string.
//
// # FETCH TOOLCHAIN -> VERIFY -> BUILD -> PROBE -> MOVE -> RE-PROBE ON PATH
//
// The archive's sha256 is checked BEFORE `tar` reads it, so a truncated body or an
// HTTP error page (curl's `-f` already makes the latter a non-zero exit) never
// becomes a toolchain. The build writes its binary straight into the staging
// directory (GOBIN), and nothing else of the build leaves [cairnBuildDir].
// MEASURED in the agent runtime image: one changed digest character stops the
// entry at `sha256sum` (exit 1), one changed rev character stops it at
// `go install` ("unknown revision", exit 1), and in both a previous install in
// the workspace is left as it was.
//
// The build pins its own environment rather than inheriting the image's:
// GOTOOLCHAIN=local (never fetch a second toolchain), GOENV=off and an empty
// GOFLAGS (an image's Go settings cannot change the build), CGO_ENABLED=0 (no C
// toolchain in the image is assumed). `-modcacherw` leaves the module cache
// deletable, so the scratch can be removed with a plain `rm -rf` — Go otherwise
// writes it read-only and the removal would fail under `sh -eu`.
//
// # 🔴 EVERY NETWORK AND PROCESS STEP IS UNDER A WALL-CLOCK BOUND
//
// `--connect-timeout` bounds only the CONNECT; a server that answers 200 and then
// trickles is the dangerous regime. A blackholed host and an HTTP error are both
// fast, which is exactly why the slow case hides. Worst case, ARITHMETIC —
// TestTheCairnInstallIsBoundedInWallClock recomputes it from the rendered string
// so it cannot drift into prose only:
//
//	toolchain fetch    timeout -k 5 120  ->  120 + 5 = 125 s
//	go install         timeout -k 5 300  ->  300 + 5 = 305 s
//	staged --help      timeout -k 1 10   ->   10 + 1 =  11 s
//	on-PATH --help     timeout -k 1 10   ->   10 + 1 =  11 s
//	                                         ------------
//	                                              452 s
//
// `sha256sum` and `tar` run over a local file and are not bounded.
//
// ⚠ THERE IS NO PROBE BUDGET TO MEASURE THAT AGAINST. muster's kubernetes driver
// renders no startup probe for this container and sets no activeDeadlineSeconds,
// so the only real ceiling is a Deployment's progressDeadlineSeconds, whose
// kubernetes default is 600 s and which nothing here sets. The guard therefore
// pins a STATED budget inside that, and says so rather than dressing it as a
// measurement. The measured cases are far below it (see this file's header:
// 14 s and 26 s).
//
// # NO HEREDOC, AND NO MULTI-LINE COMMAND
//
// ⚠ A STYLE PREFERENCE HERE, NOT A CONSTRAINT. muster's driver joins entries with
// "\n" and hands them to `sh -eu -c`, where either would survive. The entry is
// still written without them because HOW Init is rendered belongs to the driver
// and [provision.Spec.Init]'s own doc calls itself a shell contract and the least
// portable field in the spec. THE CLOSING CONDITION for making it a guarded
// constraint is the first driver that renders [provision.Spec.Init] BY A
// DIFFERENT JOINING RULE than "\n" into `sh -eu -c`; the person who checks it is
// the reviewer of whichever change adds that driver.
//
// # 🔴 BOTH PROBES ARE `--help`, AND THAT IS ENOUGH FOR A STATIC BINARY
//
// MEASURED at [cairnRev]: `cairn --help` exits 0, and both an unknown global
// option (`--version`) and an unknown verb exit 2. A `go install` that exits 0
// has linked the whole program, so the staged probe answers "does the binary
// run on this kernel and architecture". The second probe is NOT redundant: it
// runs the real command on PATH, which is the only one that covers the wrapper,
// its mode bit and the moved directory together. Upstream added it after a run
// that printed "installed" while the wrapper write had failed — a success echo
// that was a claim about the DOWNLOAD, not about the command the agent would
// invoke.
func cairnInstallCommand(workspace string) (string, error) {
	if err := checkCairnWorkspace(workspace); err != nil {
		return "", err
	}

	stage := cairnStageDir(workspace)
	dir := cairnClientDir(workspace)
	b := cairnBuildDir
	archive := b + "/go.tgz"
	return "rm -rf " + stage + "\n" +
		"mkdir -p " + stage + "\n" +
		"rm -rf " + b + "\n" +
		"mkdir -p " + b + "\n" +
		"case \"$(uname -m)\" in x86_64|amd64) a=amd64 s=" + cairnGoSHA256AMD64 + " ;; aarch64|arm64) a=arm64 s=" + cairnGoSHA256ARM64 + " ;; *) echo \"cairn install: no pinned Go toolchain for architecture $(uname -m)\" >&2; exit 1 ;; esac\n" +
		"timeout -k 5 120 curl -sfL --connect-timeout 5 -o " + archive + " \"" + cairnGoSource + cairnGoVersion + ".linux-$a.tar.gz\"\n" +
		"echo \"$s  " + archive + "\" | sha256sum -c - >/dev/null\n" +
		"tar -xzf " + archive + " -C " + b + "\n" +
		"timeout -k 5 300 env GOTOOLCHAIN=local GOENV=off GOFLAGS= CGO_ENABLED=0 GOPATH=" + b + "/gopath GOCACHE=" + b + "/gocache GOBIN=" + stage + " " + b + "/go/bin/go install -trimpath -modcacherw " + cairnPackage + "@" + cairnRev + "\n" +
		"timeout -k 1 10 " + stage + "/cairn --help >/dev/null 2>&1\n" +
		"rm -rf " + b + "\n" +
		"rm -rf " + dir + "\n" +
		"mv " + stage + " " + dir + "\n" +
		"timeout -k 1 10 " + cairnWrapperPath + " --help >/dev/null 2>&1\n" +
		"echo \"cairn installed: " + cairnWrapperPath + " -> " + dir + " @ " + cairnRev + "\"", nil
}
