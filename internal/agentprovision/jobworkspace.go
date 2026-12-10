package agentprovision

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/agentspec"
	"github.com/ZacxDev/muster/internal/github"
	"github.com/ZacxDev/muster/internal/jobs"
	"github.com/ZacxDev/muster/internal/podagent"
	"github.com/ZacxDev/muster/internal/provision"
)

// THE MACHINE JOB API'S WORKSPACE OPERATIONS (internal/api jobs.go): give a
// commit job a git worktree of its own, isolated from that commit's agent
// configuration; read a file back out of the job's directory after its turn;
// delete that file once read; remove the worktree after the job. Each runs a
// command inside the agent's live instance through the driver's exec, exactly
// as the terminal does, so a driver that cannot exec refuses them with
// provision.ErrUnsupported.
//
// 🔴 NO COMMAND INTERPOLATES A VALUE INTO SHELL TEXT. The script is a
// constant and every caller-supplied value travels as a positional argument
// ($1, $2, …), so a sha or a path cannot become shell syntax. Every value is
// also validated here (jobs.ValidSHA, jobs.ValidResultPath — the same
// predicates the HTTP handler applies — and a positive job id), before any
// exec.

// JobOverlayRootFiles are the files at a job worktree's root that are replaced
// by the repository's default branch's (or removed, when the default branch
// has none). Together with every `.claude` directory (jobOverlayScript) they
// are what the overlay covers, and nothing else is.
//
//   - CLAUDE.md, CLAUDE.local.md, AGENTS.md: the instructions the CLI loads at
//     launch from the project root (CLAUDE.local.md is its personal memory
//     file, loaded beside CLAUDE.md).
//   - .mcp.json: the project's MCP servers. The CLI STARTS each server's
//     command, so it is code the commit would otherwise run.
var JobOverlayRootFiles = []string{"CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", ".mcp.json"}

// gitRunsNoRepoCommands opens every script here that runs git in the agent's
// workspace. That workspace is the SESSION's: a tool call can write its .git
// (and its $HOME/.gitconfig), and git runs commands that config names. The
// overrides are exported as GIT_CONFIG_* — git's command-line-config channel,
// which outranks the repository's own config and reaches every git the script's
// git starts — rather than as `-c` per call, so a git added to a script later
// cannot miss them.
//
// WHAT IS NEUTRALISED BY NAME (gitNeutralised; each row measured by
// TestTheJobScriptsRunNoPlantedCommandAndShowNoneATurnCredential):
//   - core.fsmonitor=false — status / checkout / ls-files run it.
//   - core.hooksPath=/dev/null — every hook in a hooks directory.
//   - hook.<event>.enabled=false, for every githooks(5) event — config-based
//     hooks (hook.<name>.command / .event, newer git), which a hooks path does
//     not govern. The image's git (2.39) predates them and ignores the keys.
//   - core.alternateRefsCommand= — a fetch from a repository with alternates
//     runs it.
//   - protocol.ext.allow=never — an ext:: remote URL runs a command on fetch.
//   - core.sshCommand=ssh — a repository-set ssh command runs on an ssh fetch.
//   - remote.origin.uploadpack=git-upload-pack — for a local-path origin the
//     upload-pack command runs LOCALLY (set-head --auto contacts origin).
//   - credential.helper= — an empty value resets the helper list; a "!cmd"
//     helper would run when origin asks for credentials.
//   - core.askPass= — the askpass program the same request could run.
//   - submodule.recurse=false, fetch.recurseSubmodules=false.
//
// And one by ENVIRONMENT, because config cannot do it: GIT_PROXY_COMMAND= (set,
// empty). core.gitProxy is multi-valued and "the first match wins", so a value
// planted in the repository's config would beat any override appended after it;
// the environment variable replaces the config lookup entirely, and an empty one
// means no proxy. (A git:// origin is reached by `git remote set-head --auto`.)
//
// 🔴 WHAT STILL RUNS, AND THE ONE THING STANDING BETWEEN IT AND THE CREDENTIALS:
//   - filter drivers (filter.<any name>.smudge / .process, selected by
//     .gitattributes or .git/info/attributes) — `git worktree add` and the
//     overlay's checkouts run them; their names are the session's to choose, so
//     no override can name them;
//   - anything else git runs from config that this list does not name.
//
// They run as the agent's own user (which the session already is), and they see
// no turn credential ONLY because every exec into the container is stripped of
// them (the adapter's scrubexec driver). That prefix is THE credential guard for
// these; weakening it re-opens the route this list cannot close.
//
// ⚠ uploadpack.packObjectsHook (honoured only from protected config: global,
// system, command line) is NOT in the list: the pull-request fetch runs with
// GIT_CONFIG_GLOBAL=/dev/null, which its upload-pack inherits, so a global hook
// is not read there (measured: it does not fire), and an empty override would
// make upload-pack run an empty command instead of pack-objects.
var gitNeutralised = append([][2]string{
	{"core.fsmonitor", "false"},
	{"core.hooksPath", "/dev/null"},
	{"core.alternateRefsCommand", ""},
	{"protocol.ext.allow", "never"},
	{"core.sshCommand", "ssh"},
	{"remote.origin.uploadpack", "git-upload-pack"},
	{"credential.helper", ""},
	{"core.askPass", ""},
	{"submodule.recurse", "false"},
	{"fetch.recurseSubmodules", "false"},
}, hookEventsDisabled()...)

// gitHookEvents is githooks(5)'s list of hook events (git 2.55).
var gitHookEvents = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit", "pre-merge-commit",
	"prepare-commit-msg", "commit-msg", "post-commit", "pre-rebase", "post-checkout", "post-merge",
	"pre-push", "pre-receive", "update", "proc-receive", "post-receive", "post-update",
	"reference-transaction", "push-to-checkout", "pre-auto-gc", "post-rewrite", "sendemail-validate",
	"fsmonitor-watchman", "post-index-change",
}

func hookEventsDisabled() [][2]string {
	out := make([][2]string, 0, len(gitHookEvents))
	for _, e := range gitHookEvents {
		out = append(out, [2]string{"hook." + e + ".enabled", "false"})
	}
	return out
}

// gitRunsNoRepoCommands is gitNeutralised as a shell prelude (values are
// literals without spaces or quotes, so they need no quoting).
var gitRunsNoRepoCommands = func() string {
	var b strings.Builder
	b.WriteString("export GIT_PROXY_COMMAND= GIT_CONFIG_COUNT=" + strconv.Itoa(len(gitNeutralised)))
	for i, kv := range gitNeutralised {
		n := strconv.Itoa(i)
		b.WriteString(" GIT_CONFIG_KEY_" + n + "=" + kv[0] + " GIT_CONFIG_VALUE_" + n + "=" + kv[1])
	}
	b.WriteString("\n")
	return b.String()
}()

// jobOverlayScript prepares job worktree $2 of the checkout $1 at commit $3,
// of pull request $5 of the repository at the URL $4, taking the agent
// configuration from commit $6 ("" = the default branch's tip). $7 is "" for
// an ANONYMOUS fetch of an https URL, or — for a worker pool with a deploy key,
// whose $4 is then the path of the KEY HOLDER's mirror — the --upload-pack
// command every fetch from it runs (podagent.MirrorUploadPack; see "THE DEPLOY
// KEY" below). $8 is 1 to overlay the repository's agent configuration, 0 to
// strip it and restore none (a deploy-key pool's job:
// agentspec.StripsRepoConfig). $9 is a BASE commit to fetch ("" = none; see
// "THE BASE" below). ${10} is how many seconds the one-time unshallow may take
// ("0" = do not unshallow; see "THE UNSHALLOW" below). ${11} is "" or the ref
// on $4 holding the pull request's BRANCH, and ${12} the head commit GitHub's
// API names for the pull request (see "THE LAGGING PULL REF" below). The
// remaining arguments are JobOverlayRootFiles:
//
//  1. with $8 = 1 (an overlay to take from it), resolve the default branch,
//     refs/remotes/origin/HEAD (asking origin with `git remote set-head --auto`
//     only when the ref is missing), and fail with NoDefaultBranchMessage when
//     it cannot be resolved: there is then
//     no trusted configuration to give the job;
//  2. fetch refs/pull/$5/head ANONYMOUSLY from $4 into refs/muster-jobs/<job
//     id> (see below), and refuse (NotOnPullRequestMessage, exit 6) unless $3
//     is that head or an ancestor of it — or, with ${11} set, unless the
//     pull request's branch, fetched from ${11} into refs/muster-jobs/<job
//     id>-branch, has its tip EXACTLY at ${12} (else PullBranchMovedMessage,
//     exit 15; a failed fetch is PullBranchFetchMessage, exit 14) and $3 is
//     that tip or an ancestor of it;
//  3. with a config ref $6, refuse (ConfigRefNotOnDefaultBranchMessage)
//     unless it is reachable from the default branch: from the checkout's
//     origin/HEAD, or else from the default branch's tip as fetched — the same
//     anonymous fetch as the pull request's, of $4's HEAD, into
//     refs/muster-jobs/<job id>-config. The overlay's SOURCE is then $6, not
//     the default branch's tip;
//  4. refuse (SymlinkOverlayMessage) when the source carries a symlink among
//     the overlaid paths: a symlink restored from it could point at a file the
//     commit controls;
//  5. `git worktree add --detach` the commit at $2 — the agent's own checkout,
//     its HEAD, branch and working tree, is not touched;
//  6. THE OVERLAY: remove every `.claude` directory (or file) anywhere in the
//     worktree, then restore every `.claude` the source has, at the same
//     paths; remove each root file in JobOverlayRootFiles, then restore the
//     source's copy where it has one.
//
// 🔴 WITH $8 = 0 THE REMOVAL STILL RUNS AND NOTHING IS RESTORED: none of the
// repository's agent configuration — the commit's or the default branch's —
// is in the worktree, so the turn has the job's prompt and muster's own
// configuration (the managed-policy CLAUDE.md, the pod's user settings) only.
// Skipping the overlay never means "leave the commit's configuration in place".
// Steps 3 and 4 (the source) are skipped: there is no source.
//
// 🔴 THE BASE ($9 set). The commit is fetched from $4 — the same URL, the same
// anonymity or deploy key, the same refusals as the pull request's head — into
// refs/muster-jobs/<job id>-base, BEFORE the worktree is made, so the turn can
// `git diff <base>...HEAD` with no credential of its own (the worktree shares
// the checkout's objects and refs). A base that cannot be fetched fails the job
// (BaseFetchMessage, naming it) and nothing is made. The ref is deleted with
// the worktree (jobRemoveScript).
//
// 🔴 THE UNSHALLOW (${10} > 0). A SHALLOW checkout (`git rev-parse
// --is-shallow-repository`; muster's own clone, internal/podagent checkout.go,
// never makes one — a session or an operator did) is made complete ONCE,
// before the pull request's fetch: `git fetch --unshallow` of $4's HEAD, with
// the same anonymity (or the same --upload-pack from the mirror) as the fetches
// below. WHY: a fetch of a pull request whose merge-base with what the
// checkout has lies BELOW the shallow boundary downloads that history again —
// the job's ref is deleted afterwards, so the next such fetch cannot offer it
// as common ground either. Measured: a depth-1 clone gained ~18,500 objects
// per such pull-request fetch, a complete one 1; one worker held 1,389 packs
// (161 GiB) this way. The unshallow runs under `timeout` (${10} seconds, a
// share of the job's own budget: unshallowBudget) with pack.threads=1 on BOTH
// sides: on the fetch's own command line, and — from a mirror, whose
// upload-pack and pack-objects run in this container too, and to which git
// does not pass the fetch's -c — inside the --upload-pack command itself
// ("git -c pack.threads=1 -c safe.directory=… upload-pack"). Measured on a
// ~700,000-object repository: the serving pack-objects peaked at 25 threads
// and 710 MiB without it, 1 thread and 312 MiB with it.
//
// ITS FAILING — a timeout, the network, no `timeout` binary — never fails the
// job: UnshallowFailedNote goes to stderr and the job proceeds on the shallow
// checkout. What a failed attempt costs is then contained:
//   - the tmp_pack_* / tmp_idx_* / tmp_rev_* files a cut-off transfer leaves in
//     objects/pack are removed — only those newer than the attempt's start, so
//     a pack another process had in flight BEFORE it is left (one that another
//     git started during the attempt is not told apart);
//   - the failure is counted in UnshallowFailedFile, and the next attempt waits
//     1 h after one failure, doubling up to 16 h, instead of costing every
//     later job a third of its deadline; a success removes the count.
//
// A complete checkout skips all of it (one rev-parse).
//
// 🔴 THE DEFAULT BRANCH'S TIP, KEPT (before the pull request's fetch). $4's
// HEAD is fetched into DefaultBranchTipRef, a ref no job owns: the removal and
// the sweep delete refs/muster-jobs/* only. WHY: a COMPLETE checkout whose
// origin/main is old (nothing fetches it after the clone) has the same hole as
// a shallow one. A pull request's fetch can offer only what refs reach as
// common ground, so it downloads every default-branch commit since the clone
// — and the job's ref is deleted afterwards, so the next job downloads them
// again, each time into a new pack that nothing references. Measured on a
// review worker weeks past its clone: a ~110 MB pack per job, hundreds a day.
// With the tip kept, that fetch is incremental and the pull request's brings
// its own commits only. It is the same anonymous fetch (or the same
// --upload-pack from the mirror) as the ones below. ITS FAILING never fails
// the job (DefaultBranchTipFetchFailedNote to stderr): the pull request's fetch
// then simply has less common ground. The ref is never a source of trust — the
// overlay's source is origin/HEAD or a config ref checked against it, as
// before.
//
// 🔴 THE LAGGING PULL REF (${11} set). GitHub's refs/pull/<n>/head can lag the
// pull request's real head for an hour or more after a push (seen: a public
// pull request whose API head was a newer commit while its pull ref still
// named the previous one, over an hour after the push), and every job for the
// new head was refused at step 2. So when step 2 refuses with exit 6 and no
// ${11}, PrepareJobWorktree asks GitHub's API for the pull request's head
// (Adapter.UsePullHeads) and, for a pull request from a branch of the SAME
// repository, runs this script once more with ${11} = refs/heads/<branch>
// (from a deploy-key mirror: podagent.MirrorPullBranchRef, which the key
// holder fetched first) and ${12} = the API's head commit. The job's commit is
// then accepted only when the branch's fetched tip IS the API's head — a
// branch that moved again since is refused, naming both — and the commit is
// that tip or an ancestor of it. What a job may run therefore stays "a commit
// of the pull request as GitHub reports it", checked on fetched history.
//   - 🔴 NEVER A BARE COMMIT FETCH. GitHub serves any commit of a repository's
//     whole fork network by id, so fetching the job's sha by id would let a job
//     run code that is in no pull request; only named refs are fetched here.
//   - A pull request from a FORK (the API's head repository is not the base
//     repository, or is gone) gets no fallback: it is refused as before, with
//     PullFromForkNote.
//   - With no API reader wired, or an API that cannot answer (an App with no
//     installation for the owner and a private repository, rate limits, no
//     network), the job is refused as before, with PullHeadUnavailableNote.
//   - The branch name comes from the API: PrepareJobWorktree checks it
//     (validBranchName) and this script refuses any ${11} `git check-ref-format`
//     refuses, or outside refs/heads/ and the mirror's prefix, before it is a
//     refspec.
//   - The normal path is unchanged: a job whose commit the pull ref reaches
//     never asks the API.
//
// 🔴 THE DEPLOY KEY ($7 set). This script never sees the key, and nothing it
// runs can use it: it runs in the AGENT's container, as the session's uid,
// where the key is not mounted. Before it runs, PrepareJobWorktree has had the
// pod's KEY HOLDER (another container, another uid) probe the key for write
// access and fetch the pull request's head and the base INTO ITS MIRROR
// (podagent.MirrorScript); $4 is that mirror's path, mounted read-only here,
// and the fetches below are local ones from it, each with --upload-pack=$7. The
// mirror is owned by the holder's uid, and git refuses another user's
// repository ("detected dubious ownership"). 🔴 safe.directory as `-c` or
// GIT_CONFIG_* on THIS git does not help: for a local path git clears the
// config environment before it spawns upload-pack, and git 2.39's upload-pack
// checks ownership itself (measured on the image's git, 2.39.5). $7 puts the
// `-c safe.directory=<mirror>` on upload-pack's own command line. A newer git
// (2.55) fetches without it, so this side's tests cannot show the failure; the
// image's cc-deploykey-smoke does. No default branch is resolved here ($8 is 0
// on such a pool), so origin — the mirror — is never asked.
// (Whatever this side runs, it runs as the session's uid with the turn
// credentials scrubbed — the class "WHAT STILL RUNS" above names — and the
// key is not in this container to be reached.)
//
// 🔴 WHY A CONFIG REF MUST BE ON THE DEFAULT BRANCH. Its purpose is to pin
// WHICH trusted configuration a job runs with (the caller recorded a version of
// it before submitting, and the default branch may have moved since). Any
// other commit would let a caller name the pull request's own commit — fetched
// into this very checkout a step earlier — and so give the commit under review
// its own configuration back: exactly what the overlay exists to prevent.
//
// 🔴 WHY `.claude` AT EVERY DEPTH, NOT ONLY AT THE ROOT. The root `.claude/`
// holds the project settings (hooks: commands the CLI runs), agents and
// skills; and the CLI also discovers `.claude/skills` in SUBDIRECTORIES as a
// session works in them (measured in the CLI bundle: its own guidance names
// "a subproject directory (e.g. `ios/.claude/skills/…`)"), and a skill's or
// an agent's frontmatter can declare hooks. Replacing only the root would let
// a commit add `sub/.claude/…` and have it loaded.
//
// 🔴 EVERY PATH LIST IS READ NUL-SEPARATED (ls-tree -z, grep -z, sed -z, sort
// -z, xargs -0). Without -z, git C-quotes a path with a byte outside ASCII
// under the default core.quotePath ("…\303\251…", with a leading quote), so a
// symlink at .claude/skills/é/… slipped past the symlink check and was
// restored, and a non-ASCII file in a nested .claude/ made the restore check
// out a quoted path that does not exist — failing every sha job on the
// repository.
//
// 🔴 AND IN THE C LOCALE, WITH grep -a. Under a UTF-8 locale GNU grep treats a
// record whose name is not valid UTF-8 as binary and DROPS it from -z output
// (exit 0, "binary file matches"), so a symlink at .claude/x<0xE9> passed the
// check and a nested sub<0xE9>/.claude/ was not restored. LC_ALL=C makes every
// tool here work on bytes, whatever locale the instance's exec carries.
//
// 🔴 THE FETCH IS ANONYMOUS, AND THE SCRIPT ENFORCES IT RATHER THAN ASSUMING IT.
// An agent holding an approved grant on a connector that reaches github.com has
// git's GLOBAL config routing every https://github.com/ URL through muster's
// credentialed proxy (internal/podagent gitroute.go: url.<proxy>.insteadOf and
// http.<proxy>.extraHeader, written with `git config --global`). The fetch runs
// with GIT_CONFIG_GLOBAL=/dev/null and GIT_CONFIG_NOSYSTEM=1, so that routing is
// not read, with `credential.helper=` (no helper) and `http.extraHeader=` (no
// header), and it refuses (AnonymousFetchMessage) when what git would still use
// differs: the URL `git ls-remote --get-url` resolves is not $4 (an insteadOf
// in the checkout's own config), or that config names an extra header or a
// credential setting. So the bytes come from $4 itself, with no credential.
// Pool workers hold no GitHub grant at all (internal/api createPoolJob) — this is
// what makes the fetch anonymous for any agent.
//
// ⚠ NOT OVERLAID, AND SO THE COMMIT'S: every other file — including
// CLAUDE.md / AGENTS.md files below the root (instructions the CLI reads as it
// works in those directories; text, not commands) and anything the turn
// chooses to run from the tree (a build script, a test). The overlay keeps the
// COMMIT's configuration from configuring the reviewer; it does not make the
// commit's code safe to execute.
//
// 🔴 THE CHECKOUT'S gc IS BOUNDED (CheckoutGCConfig, written to the checkout's
// own config before anything else, each key only when it differs). The
// fetches below run git's auto-gc, which repacks the whole checkout; see
// CheckoutGCConfig for why and for what was measured.
var jobOverlayScript = gitRunsNoRepoCommands + `export LC_ALL=C
main=$1 wt=$2 sha=$3 url=$4 pr=$5 cfg=$6 up=$7 overlay=$8 base=$9 unshallow=${10} bref=${11} apihead=${12}
shift 12
unset GIT_SSH_COMMAND
cd "$main" || exit 1
` + checkoutGCConfigScript + `def=
if [ "$overlay" = 1 ]; then
	def=$(git rev-parse --verify --quiet 'refs/remotes/origin/HEAD^{commit}') ||
		{ git remote set-head origin --auto >/dev/null 2>&1 &&
			def=$(git rev-parse --verify --quiet 'refs/remotes/origin/HEAD^{commit}'); } ||
		{ echo "` + NoDefaultBranchMessage + `" >&2; exit 4; }
fi
ref=refs/muster-jobs/${wt##*/}
got=$(GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git ls-remote --get-url "$url") || exit 1
creds=$(GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git config --show-scope --get-regexp '^(http\..*extraheader|credential\..*)$' |
	grep -v '^command')
if [ "$got" != "$url" ] || [ -n "$creds" ]; then
	echo "` + AnonymousFetchMessage + ` (git would fetch $got)" >&2
	exit 7
fi
gd=
if [ "$unshallow" -gt 0 ] 2>/dev/null && [ "$(git rev-parse --is-shallow-repository 2>/dev/null)" = true ]; then
	gd=$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null) || gd=
fi
if [ -n "$gd" ]; then
	mark=$gd/` + UnshallowFailedFile + ` n=0 age=0 hold=0
	if [ -f "$mark" ]; then
		n=$(head -c 16 "$mark" | tr -cd 0-9)
		n=${n:-1}
		k=$n
		[ "$k" -gt ` + unshallowBackoffDoublings + ` ] && k=` + unshallowBackoffDoublings + `
		hold=$(( ` + unshallowBackoffBaseSeconds + ` << (k - 1) ))
		age=$(( $(date +%s) - $(stat -c %Y "$mark") ))
	fi
	if [ "$n" -gt 0 ] && [ "$age" -lt "$hold" ]; then
		echo "` + UnshallowBackoffNote + ` ($n failed attempt(s), the last ${age}s ago; next try after ${hold}s)" >&2
	else
		upu=$up
		case $up in
		git\ *) upu="git -c pack.threads=1 ${up#git }" ;;
		esac
		start=$gd/muster-unshallow-start
		: > "$start"
		if GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0 \
			timeout -s TERM "$unshallow" git -c credential.helper= -c http.extraHeader= -c pack.threads=1 \
			fetch --quiet --no-tags --unshallow ${upu:+"--upload-pack=$upu"} "$url"; then
			rm -f "$mark"
		else
			echo "` + UnshallowFailedNote + `" >&2
			find "$gd/objects/pack" -maxdepth 1 -type f \( -name 'tmp_pack_*' -o -name 'tmp_idx_*' -o -name 'tmp_rev_*' \) \
				-newer "$start" -exec rm -f {} + 2>/dev/null
			echo $((n + 1)) > "$mark"
		fi
		rm -f "$start"
	fi
fi
GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0 \
	git -c credential.helper= -c http.extraHeader= fetch --quiet --no-tags ${up:+"--upload-pack=$up"} "$url" "+HEAD:` + DefaultBranchTipRef + `" ||
	echo "` + DefaultBranchTipFetchFailedNote + `" >&2
GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0 \
	git -c credential.helper= -c http.extraHeader= fetch --quiet --no-tags ${up:+"--upload-pack=$up"} "$url" "+refs/pull/$pr/head:$ref" ||
	{ echo "` + PullFetchMessage + `" >&2; exit 8; }
head=$(git rev-parse --verify --quiet "$ref^{commit}") || exit 1
if [ "$sha" != "$head" ] && ! git merge-base --is-ancestor "$sha" "$head" 2>/dev/null; then
	if [ -z "$bref" ]; then
		echo "` + NotOnPullRequestMessage + ` (pull request $pr's head is $head)" >&2
		exit 6
	fi
	case $bref in
	refs/heads/*|` + podagent.MirrorPullBranchRefPrefix + `*) ;;
	*) echo "` + PullBranchFetchMessage + ` (not a branch ref: $bref)" >&2; exit 14 ;;
	esac
	case $apihead in
	*[!0-9a-f]*|'') echo "` + PullBranchFetchMessage + ` (no head commit: $apihead)" >&2; exit 14 ;;
	esac
	git check-ref-format "$bref" ||
		{ echo "` + PullBranchFetchMessage + ` (an invalid ref: $bref)" >&2; exit 14; }
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0 \
		git -c credential.helper= -c http.extraHeader= fetch --quiet --no-tags ${up:+"--upload-pack=$up"} "$url" "+$bref:$ref-branch" ||
		{ echo "` + PullBranchFetchMessage + ` ($bref)" >&2; exit 14; }
	tip=$(git rev-parse --verify --quiet "$ref-branch^{commit}") || exit 1
	if [ "$tip" != "$apihead" ]; then
		echo "` + PullBranchMovedMessage + ` (GitHub's API names $apihead, the branch's tip is $tip, the pull ref's head is $head)" >&2
		exit 15
	fi
	if [ "$sha" != "$tip" ] && ! git merge-base --is-ancestor "$sha" "$tip" 2>/dev/null; then
		echo "` + NotOnPullRequestMessage + ` (pull request $pr's head is $tip by GitHub's API and its branch; its pull ref's is $head)" >&2
		exit 6
	fi
fi
if [ -n "$base" ]; then
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0 \
		git -c credential.helper= -c http.extraHeader= fetch --quiet --no-tags ${up:+"--upload-pack=$up"} "$url" "+$base:$ref-base" ||
		{ echo "` + BaseFetchMessage + ` (base_sha $base)" >&2; exit 12; }
	got=$(git rev-parse --verify --quiet "$ref-base^{commit}") && [ "$got" = "$base" ] ||
		{ echo "` + BaseFetchMessage + ` (base_sha $base: the fetched ref names ${got:-nothing})" >&2; exit 12; }
fi
src=$def
if [ "$overlay" != 1 ]; then
	src=
elif [ -n "$cfg" ]; then
	if ! git merge-base --is-ancestor "$cfg" "$def" 2>/dev/null; then
		GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0 \
			git -c credential.helper= -c http.extraHeader= fetch --quiet --no-tags ${up:+"--upload-pack=$up"} "$url" "+HEAD:$ref-config" ||
			{ echo "` + DefaultBranchFetchMessage + `" >&2; exit 10; }
		tip=$(git rev-parse --verify --quiet "$ref-config^{commit}") || exit 1
		if ! git merge-base --is-ancestor "$cfg" "$tip" 2>/dev/null; then
			echo "` + ConfigRefNotOnDefaultBranchMessage + ` (the default branch is at $tip)" >&2
			exit 9
		fi
	fi
	src=$cfg
fi
if [ -n "$src" ]; then
	tab=$(printf '\t')
	links=$(git ls-tree -r -z "$src" | grep -azE "^120000 [^$tab]*$tab(.*/)?\.claude(/|\$)" | tr '\0' '\n')
	for p in "$@"; do
		case $(git ls-tree "$src" -- "$p") in
		120000\ *) links="$links
$p" ;;
		esac
	done
	if [ -n "$links" ]; then
		echo "` + SymlinkOverlayMessage + `" >&2
		printf '%s\n' "$links" | head -n 20 >&2
		exit 5
	fi
fi
mkdir -p "${wt%/*}" || exit 1
git worktree add --quiet --detach "$wt" "$sha" || exit 1
cd "$wt" || exit 1
find . -name .git -prune -o -name .claude -prune -exec rm -rf {} + || exit 1
for p in "$@"; do
	rm -rf ./"$p" || exit 1
done
[ -n "$src" ] || exit 0
git ls-tree -r -z --name-only "$src" | grep -azE '(^|/)\.claude(/|$)' |
	sed -zE 's#^((.*/)?\.claude)(/.*)?$#\1#' | sort -zu |
	xargs -0r -n1 sh -c 'git --literal-pathspecs checkout --quiet "$1" -- "$2" || exit 255' sh "$src" || exit 1
for p in "$@"; do
	if git cat-file -e "$src:$p" 2>/dev/null; then
		git --literal-pathspecs checkout --quiet "$src" -- "$p" || exit 1
	fi
done`

// UnshallowFailedNote is what the worktree script prints (to stderr) when the
// one-time unshallow of a shallow checkout failed; the job proceeds.
const UnshallowFailedNote = "muster: could not unshallow the checkout (git fetch --unshallow failed or ran out of time); the job proceeds on the shallow checkout"

// DefaultBranchTipRef is the ref the worktree script keeps the repository's
// default-branch tip in, as fetched by the latest job (jobOverlayScript, "THE
// DEFAULT BRANCH'S TIP, KEPT"). Outside refs/muster-jobs/, so no job's removal
// or sweep deletes it.
const DefaultBranchTipRef = "refs/muster-cache/default-branch"

// DefaultBranchTipFetchFailedNote is what the worktree script prints (to
// stderr) when the default branch's tip could not be fetched; the job proceeds.
const DefaultBranchTipFetchFailedNote = "muster: could not fetch the default branch's tip to keep as common ground for later fetches; the job proceeds"

// UnshallowFailedFile is the file in the checkout's git directory counting the
// unshallow's consecutive failures (its mtime is the last one's time). While it
// exists the unshallow is skipped for unshallowBackoffBaseSeconds × 2^(n−1)
// seconds (n capped at unshallowBackoffDoublings + 1: 1 h, 2 h, … 16 h); a
// success removes it.
const UnshallowFailedFile = "muster-unshallow-failed"

// UnshallowBackoffNote is what the worktree script prints (to stderr) when it
// skips the unshallow because the last attempts failed.
const UnshallowBackoffNote = "muster: not unshallowing the checkout yet: it failed recently"

const (
	unshallowBackoffBaseSeconds = "3600"
	unshallowBackoffDoublings   = "5"
)

// UnshallowMaxBudget bounds the one-time unshallow of a shallow checkout
// (jobOverlayScript, "THE UNSHALLOW"); unshallowBudget also caps it at a third
// of what is left of the job's own deadline.
const UnshallowMaxBudget = 10 * time.Minute

// unshallowMinBudget: with less than this the unshallow is not tried at all.
const unshallowMinBudget = 30 * time.Second

// unshallowBudget is how many seconds the unshallow may take within ctx: the
// lesser of UnshallowMaxBudget and a third of the time left before ctx's
// deadline, 0 (not tried) below unshallowMinBudget. A third leaves the rest of
// the job's deadline for its fetch, its turn and its read-back: an unshallow
// that runs out of time is killed and the job proceeds, never times out.
func unshallowBudget(ctx context.Context) int {
	d := UnshallowMaxBudget
	if dl, ok := ctx.Deadline(); ok {
		if r := time.Until(dl) / 3; r < d {
			d = r
		}
	}
	if d < unshallowMinBudget {
		return 0
	}
	return int(d / time.Second)
}

// NoDefaultBranchMessage opens the error of a job whose repository's default
// branch could not be resolved.
const NoDefaultBranchMessage = "the repository's default branch (origin/HEAD) could not be resolved, so there is no trusted agent configuration to give the job's worktree; nothing was run"

// AnonymousFetchMessage opens the error of a job whose checkout's own git
// configuration would rewrite the anonymous fetch URL or add a header or a
// credential to it.
const AnonymousFetchMessage = "the checkout's git configuration rewrites the anonymous fetch URL or adds a header or credential to it, so the pull request was not fetched; nothing was run"

// PullFetchMessage opens the error of a job whose pull request could not be
// fetched (podagent's, which the key holder's script fails with too).
const PullFetchMessage = podagent.PullFetchMessage

// BaseFetchMessage opens the error of a job whose base_sha could not be
// fetched; the base follows it.
const BaseFetchMessage = podagent.BaseFetchMessage

// BaseRefSuffix is what a job's base ref adds to its pull-request ref:
// refs/muster-jobs/<job id>-base.
const BaseRefSuffix = "-base"

// DeployKeyWritableMessage opens the error of a job whose worker pool's deploy
// key could open GitHub's receive-pack: it can push, so it was not used.
const DeployKeyWritableMessage = podagent.DeployKeyWritableMessage

// ConfigRefStrippedMessage opens the error of a job with a config_ref on an
// agent whose jobs get none of the repository's configuration
// (agentspec.StripsRepoConfig). The job API refuses such a job when it is
// submitted; this holds when the configuration moved since.
const ConfigRefStrippedMessage = "the job names a config_ref, but its worker pool's jobs get none of the repository's agent configuration (a pool with a deploy key), so there is nothing to overlay; nothing was run"

// DeployKeyRepoMismatchMessage opens the error of a job whose repository is
// not the one its worker pool's deploy key is configured for.
const DeployKeyRepoMismatchMessage = "the job's repository is not the one its worker pool's deploy key is configured for (MUSTER_AGENT_CC_POOL_DEPLOY_KEYS), so the key was not used; nothing was run"

// NotOnPullRequestMessage opens the error of a job whose sha is not on its pull
// request; the pull request's head follows it. The worktree script exits
// notOnPullRequestExit with it.
const NotOnPullRequestMessage = "the job's sha is neither the pull request's head nor an ancestor of it, so it was not checked out; nothing was run"

// notOnPullRequestExit is the worktree script's exit status with
// NotOnPullRequestMessage: the one refusal "THE LAGGING PULL REF" retries.
const notOnPullRequestExit = 6

// PullBranchFetchMessage opens the error of a job whose pull ref did not reach
// its sha and whose pull request's branch, named by GitHub's API, could not be
// fetched (podagent's, which the key holder's script fails with too).
const PullBranchFetchMessage = podagent.PullBranchFetchMessage

// PullBranchMovedMessage opens the error of a job whose pull ref did not reach
// its sha and whose pull request's branch, as fetched, is not at the head
// GitHub's API named: the branch moved between the two reads, or one of them
// is stale. Both commits and the pull ref's head follow it.
const PullBranchMovedMessage = "the pull request's pull ref does not reach the job's sha, and its branch's fetched tip is not the head GitHub's API names for the pull request, so neither can vouch for the sha; nothing was run"

// PullHeadUnavailableNote follows NotOnPullRequestMessage's refusal when
// GitHub's API could not be asked for the pull request's head (none wired, or
// it failed), so the pull request's branch was not tried.
const PullHeadUnavailableNote = "GitHub's API could not be asked for the pull request's head, so its branch was not tried (the pull ref may lag the pull request)"

// PullFromForkNote follows NotOnPullRequestMessage's refusal when GitHub's API
// says the pull request's head is on another repository (a fork): its branch
// is not fetched, so a lagging pull ref is not worked around. The API's head
// follows it.
const PullFromForkNote = "the pull request's head is on a fork, whose branch is not fetched, so a lagging pull ref is not worked around"

// ConfigRefNotOnDefaultBranchMessage opens the error of a job whose
// config_ref is not reachable from the repository's default branch; the
// default branch's tip follows it.
const ConfigRefNotOnDefaultBranchMessage = "the job's config_ref is not reachable from the repository's default branch, so its agent configuration is not trusted; nothing was run"

// DefaultBranchFetchMessage opens the error of a job whose config_ref is not
// on the checkout's origin/HEAD and whose default branch could then not be
// fetched anonymously to look for it there.
const DefaultBranchFetchMessage = "the job's config_ref is not on the checkout's origin/HEAD, and the repository's default branch could not be fetched anonymously to look for it; nothing was run"

// DefaultAnonymousGitBase is the anonymous fetch base: the public GitHub.
const DefaultAnonymousGitBase = "https://github.com/"

// SymlinkOverlayMessage opens the error of a job refused because the default
// branch carries a symlink among the overlaid paths; the paths follow it.
const SymlinkOverlayMessage = "the repository's default branch has a symlink among the agent-configuration paths a job's worktree takes from it, which could point at a file the job's commit controls; nothing was run"

// jobRemoveScript removes job worktree $2 of the checkout $1: `git worktree
// remove --force --force` (twice: a locked worktree too), then the directory
// itself if git left it (it was not a registered worktree, or git refused),
// then `git worktree prune`, and the job's fetched pull-request, config,
// base and branch refs. It fails only when the directory is still there.
var jobRemoveScript = gitRunsNoRepoCommands + `cd "$1" 2>/dev/null && git worktree remove --force --force "$2" >/dev/null 2>&1
rm -rf "$2"
cd "$1" 2>/dev/null && git worktree prune >/dev/null 2>&1
cd "$1" 2>/dev/null && git update-ref -d "refs/muster-jobs/${2##*/}" >/dev/null 2>&1
cd "$1" 2>/dev/null && git update-ref -d "refs/muster-jobs/${2##*/}-config" >/dev/null 2>&1
cd "$1" 2>/dev/null && git update-ref -d "refs/muster-jobs/${2##*/}-base" >/dev/null 2>&1
cd "$1" 2>/dev/null && git update-ref -d "refs/muster-jobs/${2##*/}-branch" >/dev/null 2>&1
if [ -e "$2" ] || [ -L "$2" ]; then
	echo "the job's worktree $2 could not be removed" >&2
	exit 1
fi`

// 🔴 jobTranscriptPruneScript PRUNES OLD JOB TRANSCRIPTS. Every job's lane is
// a fresh CLI session in the job's own worktree, so the CLI keeps its
// transcript in a project directory of its own under $2
// (<CLAUDE_CONFIG_DIR>/projects): the worktree's path with every byte that is
// not an ASCII letter or digit made '-'. Nothing removed those: the CLI's own
// clean-up keeps 30 days, and a review worker runs hundreds of jobs a day
// (measured: ~35,000 directories, ~14 GB, on one worker). Removed here: the
// directories named <the job worktrees directory $1, so mangled>-<digits> —
// every earlier job's, never the agent's own checkout's — that are real
// directories (not symlinks) where NOTHING, the directory or anything at any
// depth in it (a subagent's transcript is under <session>/subagents/), was
// modified in the last $3 minutes (JobTranscriptRetention). The directory's
// own mtime is not enough: it moves only when an entry is added, and a lane
// can append to its transcript for more than a day after (measured: a file
// written 32 h after its directory), so that alone would delete a transcript
// ccd's usage read-back still counts. At most $4 old directories are looked at
// per run (jobTranscriptPruneBatch: a backlog is worked off over several
// jobs). The names are <prefix><digits> by the -name tests, so reading them a
// line at a time is exact.
//
// It is its OWN exec, after the removal's (RemoveJobWorktree), under its own
// bound: run inside the removal, a slow prune would turn a removed worktree
// into a failed removal.
var jobTranscriptPruneScript = `[ -n "$2" ] && [ -d "$2" ] && [ "$3" -gt 0 ] 2>/dev/null && [ "$4" -gt 0 ] 2>/dev/null || exit 0
pfx=$(printf '%s' "$1" | LC_ALL=C tr -c 'A-Za-z0-9' '-')-
find "$2" -mindepth 1 -maxdepth 1 -type d -name "$pfx[0-9]*" ! -name "$pfx*[!0-9]*" -mmin +"$3" 2>/dev/null |
	head -n "$4" | while IFS= read -r d; do
		[ -z "$(find "$d" -mmin -"$3" -print -quit 2>/dev/null)" ] && rm -rf -- "$d" 2>/dev/null
	done
exit 0`

// readScript prints at most $2 bytes of the file $1. It follows symlinks: the
// path is checked lexically (jobs.ValidResultPath), not resolved, so a symlink
// in the workspace can point the read elsewhere in the instance.
const readScript = `head -c "$2" -- "$1"`

// jobDirs is ag's working directory and, for a positive jobID, that job's
// worktree, refusing an agent with no repository when a worktree is asked for.
func jobDirs(ag agents.Agent, jobID int64) (main, wt string, err error) {
	if strings.TrimSpace(ag.Repo) == "" {
		return "", "", fmt.Errorf("agentprovision: agent %q has no repository, so a job cannot have a worktree of it", ag.Name)
	}
	if jobID <= 0 {
		return "", "", fmt.Errorf("agentprovision: job id %d is not positive", jobID)
	}
	main, err = agentspec.ClaudeCodeWorkingDir(ag)
	if err != nil {
		return "", "", err
	}
	return main, agents.JobWorktreeDir(main, jobID), nil
}

// AnonymousFetchURL is the URL a commit job's pull request is fetched from for
// repository owner/name: base + owner/name (base empty: DefaultAnonymousGitBase).
func AnonymousFetchURL(base, repo string) string {
	if base == "" {
		base = DefaultAnonymousGitBase
	}
	return base + repo
}

// PrepareJobWorktree creates job jobID's worktree of ag's repository at sha,
// which must be pull request pr's head of repo (owner/name) or an ancestor of
// it — fetched anonymously, or, for an agent of a pool with a deploy key,
// through the pod's key holder (jobFetchWithKey) — with the overlay taken from
// configRef ("" = the default branch's tip; else a full commit id the default
// branch must reach), and returns its absolute path in the instance. On a pool
// with a deploy key the repository's agent configuration is removed and none
// restored (agentspec.StripsRepoConfig), and a configRef is refused. With
// baseSHA that commit is fetched the same way into
// refs/muster-jobs/<jobID>-base. ag's own checkout is not moved. On an error a
// partly made worktree may be left; RemoveJobWorktree removes it either way.
//
// When the pull request's pull ref does not reach sha, GitHub's API is asked
// for the pull request's head and, for a same-repository pull request, the
// script runs once more against its branch (jobOverlayScript, "THE LAGGING
// PULL REF").
func (a *Adapter) PrepareJobWorktree(ctx context.Context, ag agents.Agent, jobID int64, repo string, pr int, sha, configRef, baseSHA string) (string, error) {
	if !jobs.ValidSHA(sha) {
		return "", fmt.Errorf("agentprovision: %q is not a full commit id (40 lowercase hex)", sha)
	}
	if configRef != "" && !jobs.ValidSHA(configRef) {
		return "", fmt.Errorf("agentprovision: config ref %q is not a full commit id (40 lowercase hex)", configRef)
	}
	if baseSHA != "" && !jobs.ValidSHA(baseSHA) {
		return "", fmt.Errorf("agentprovision: base %q is not a full commit id (40 lowercase hex)", baseSHA)
	}
	if pr <= 0 {
		return "", fmt.Errorf("agentprovision: pull request %d is not positive", pr)
	}
	if !jobs.ValidRepo(repo) {
		return "", fmt.Errorf("agentprovision: %q is not a repository owner/name", repo)
	}
	strip := a.StripsRepoConfig(ag)
	if strip && configRef != "" {
		return "", fmt.Errorf("%s (pool %q, config_ref %s)", ConfigRefStrippedMessage, ag.WorkerPool, configRef)
	}
	main, wt, err := jobDirs(ag, jobID)
	if err != nil {
		return "", err
	}
	url, uploadPack := AnonymousFetchURL(a.anonGitBase, repo), ""
	k, keyed := agentspec.PoolDeployKeyFor(ag, a.spec)
	if keyed {
		if err := a.jobFetchWithKey(ctx, ag, k, repo, pr, baseSHA, ""); err != nil {
			return "", err
		}
		if uploadPack, err = podagent.MirrorUploadPack(agentspec.MirrorPath); err != nil {
			return "", err
		}
		url = agentspec.MirrorPath
	}
	overlay := "1"
	if strip {
		overlay = "0"
	}
	run := func(branchRef, apiHead string) error {
		var out bytes.Buffer
		cmd := append([]string{"sh", "-c", jobOverlayScript, "muster-job-worktree", main, wt, sha,
			url, strconv.Itoa(pr), configRef, uploadPack, overlay, baseSHA, strconv.Itoa(unshallowBudget(ctx)),
			branchRef, apiHead}, JobOverlayRootFiles...)
		if err := provision.Exec(ctx, a.driver, agents.RefOf(ag), cmd, nil, &out, &out); err != nil {
			return fmt.Errorf("create the worktree %s at %s: %w: %s", wt, sha, err, strings.TrimSpace(capString(out.String(), 1024)))
		}
		return nil
	}
	err = run("", "")
	if err == nil {
		return wt, nil
	}
	if st, ok := execExitStatus(err); !ok || st != notOnPullRequestExit {
		return "", err
	}
	// THE LAGGING PULL REF: the pull ref does not reach sha. The script exited
	// before `git worktree add`, so nothing was made.
	h, why := a.laggingPullHead(ctx, repo, pr)
	if why != "" {
		return "", fmt.Errorf("%w; %s", err, why)
	}
	branchRef := "refs/heads/" + h.Ref
	if keyed {
		if err := a.jobFetchWithKey(ctx, ag, k, repo, pr, baseSHA, h.Ref); err != nil {
			return "", err
		}
		branchRef = podagent.MirrorPullBranchRef(pr)
	}
	if err := run(branchRef, h.SHA); err != nil {
		return "", err
	}
	return wt, nil
}

// pullHeadTimeout bounds the GitHub API read of THE LAGGING PULL REF.
const pullHeadTimeout = 20 * time.Second

// PullHeadReader reads pull request pr of repo (owner/name)'s head from
// GitHub's API.
type PullHeadReader func(ctx context.Context, repo string, pr int) (github.PullHead, error)

// laggingPullHead asks GitHub's API (a.pullHeads) for pull request pr's head
// when its pull ref did not reach the job's commit, and returns it when its
// branch may be fetched instead: a valid head commit and branch name on the
// pull request's OWN repository. Otherwise why is the note the job's refusal
// carries (PullHeadUnavailableNote, PullFromForkNote, or an invalid answer).
func (a *Adapter) laggingPullHead(ctx context.Context, repo string, pr int) (h github.PullHead, why string) {
	if a.pullHeads == nil {
		return h, PullHeadUnavailableNote + ": no GitHub API reader is configured"
	}
	rctx, cancel := context.WithTimeout(ctx, pullHeadTimeout)
	defer cancel()
	h, err := a.pullHeads(rctx, repo, pr)
	switch {
	case err != nil:
		return github.PullHead{}, fmt.Sprintf("%s: %v", PullHeadUnavailableNote, err)
	case !jobs.ValidSHA(h.SHA):
		return github.PullHead{}, fmt.Sprintf("%s: its answer names no full commit id (%q)", PullHeadUnavailableNote, h.SHA)
	case h.Repo == "" || !strings.EqualFold(h.Repo, h.BaseRepo):
		return github.PullHead{}, fmt.Sprintf("%s (GitHub's API names head %s on %q, the pull request is on %q)", PullFromForkNote, h.SHA, h.Repo, h.BaseRepo)
	case !validBranchName(h.Ref):
		return github.PullHead{}, fmt.Sprintf("%s: its answer names a branch that is not a valid branch name (%q)", PullHeadUnavailableNote, h.Ref)
	}
	return h, ""
}

// validBranchName reports whether name is safe to fetch as refs/heads/<name>:
// git check-ref-format's rules (the worktree and mirror scripts also run it),
// plus nothing outside printable ASCII and no leading '-'. It comes from
// GitHub's API, and becomes part of a refspec.
func validBranchName(name string) bool {
	if name == "" || len(name) > 255 || name[0] == '-' || name[0] == '/' || name == "@" ||
		strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, ".lock") ||
		strings.Contains(name, "..") || strings.Contains(name, "//") || strings.Contains(name, "@{") {
		return false
	}
	for _, c := range []byte(name) {
		if c <= ' ' || c >= 0x7f || strings.IndexByte("~^:?*[\\", c) >= 0 {
			return false
		}
	}
	for _, comp := range strings.Split(name, "/") {
		if strings.HasPrefix(comp, ".") || strings.HasSuffix(comp, ".lock") {
			return false
		}
	}
	return true
}

// execExitStatus is the exit status of the command a failed exec ran, when
// the driver reports one: client-go's CodeExitError (ExitStatus, the
// kubernetes driver) or os/exec's ExitError (ExitCode, a local exec). false
// when it reports none — then nothing is retried.
func execExitStatus(err error) (int, bool) {
	var k interface{ ExitStatus() int }
	if errors.As(err, &k) {
		return k.ExitStatus(), true
	}
	var l interface{ ExitCode() int }
	if errors.As(err, &l) {
		return l.ExitCode(), true
	}
	return 0, false
}

// StripsRepoConfig reports whether ag's jobs get none of the repository's
// agent configuration (agentspec.StripsRepoConfig, with this adapter's
// configuration). The job API asks it before recording a job with a
// config_ref.
func (a *Adapter) StripsRepoConfig(ag agents.Agent) bool {
	return agentspec.StripsRepoConfig(ag, a.spec)
}

// PoolRepoRefusal is agentspec.PoolRepoRefusal with this adapter's
// configuration: why ag's spec would be refused for working on a repository
// other than its pool's deploy key's, or nil.
func (a *Adapter) PoolRepoRefusal(ag agents.Agent) error {
	return agentspec.PoolRepoRefusal(ag, a.spec)
}

// jobFetchWithKey has ag's KEY HOLDER — the container of its pod that alone
// holds the pool's deploy key k, under its own uid — probe the key for write
// access and fetch pull request pr's head (and baseSHA, and with branch the
// pull request's branch: "THE LAGGING PULL REF") of repo into its mirror
// (podagent.MirrorScript), for the worktree script to fetch from with no
// credential.
//
// 🔴 THE KEY IS ONE REPOSITORY'S. A job naming any other repository is refused
// here, before any exec (DeployKeyRepoMismatchMessage) — never fetched
// anonymously instead, which would hide a misconfigured pool behind a
// public-repository fallback. (agentspec refuses a worker on another repository
// too; this holds when the configuration moved after the worker was built.)
func (a *Adapter) jobFetchWithKey(ctx context.Context, ag agents.Agent, k agentspec.PoolDeployKey, repo string, pr int, baseSHA, branch string) error {
	if !agentspec.SameRepo(repo, k.Repo) {
		return fmt.Errorf("%s (job repository %q, pool %q's deploy key: %q)", DeployKeyRepoMismatchMessage, repo, ag.WorkerPool, k.Repo)
	}
	ssh, err := podagent.DeployKeySSHCommand(agentspec.DeployKeyPath, agentspec.KnownHostsPath)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	cmd := []string{"sh", "-c", podagent.MirrorScript, "muster-deploy-key-fetch",
		podagent.DeployKeyURL(repo), agentspec.MirrorPath, ssh, strconv.Itoa(pr), baseSHA, branch}
	if err := provision.ExecIn(ctx, a.driver, agents.RefOf(ag), agentspec.DeployKeyHolderName, cmd, nil, &out, &out); err != nil {
		return fmt.Errorf("fetch pull request %d with the deploy key (container %s): %w: %s", pr, agentspec.DeployKeyHolderName, err,
			strings.TrimSpace(capString(out.String(), 1024)))
	}
	return nil
}

// RemoveJobWorktree removes job jobID's worktree of ag's repository
// (jobRemoveScript). A worktree that is not there is not an error.
func (a *Adapter) RemoveJobWorktree(ctx context.Context, ag agents.Agent, jobID int64) error {
	main, wt, err := jobDirs(ag, jobID)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	cmd := []string{"sh", "-c", jobRemoveScript, "muster-job-worktree-remove", main, wt}
	err = provision.Exec(ctx, a.driver, agents.RefOf(ag), cmd, nil, &out, &out)
	a.pruneJobTranscripts(ctx, ag, main)
	if err != nil {
		return fmt.Errorf("remove the worktree %s: %w: %s", wt, err, strings.TrimSpace(capString(out.String(), 1024)))
	}
	return nil
}

// jobTranscriptPruneTimeout bounds one run of jobTranscriptPruneScript. A
// variable so a test can shorten it.
var jobTranscriptPruneTimeout = time.Minute

// pruneJobTranscripts runs jobTranscriptPruneScript for ag's job worktrees
// under main, on a context of its own (detached from ctx's cancellation,
// bounded by jobTranscriptPruneTimeout). Its outcome is nobody's: a prune that
// fails or runs out of time leaves the rest for the next job.
func (a *Adapter) pruneJobTranscripts(ctx context.Context, ag agents.Agent, main string) {
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobTranscriptPruneTimeout)
	defer cancel()
	cmd := []string{"sh", "-c", jobTranscriptPruneScript, "muster-job-transcript-prune", agents.JobWorktreesDir(main),
		path.Join(agentspec.ClaudeCodeConfigPath, "projects"),
		strconv.Itoa(int(JobTranscriptRetention / time.Minute)), strconv.Itoa(jobTranscriptPruneBatch)}
	_ = provision.Exec(pctx, a.driver, agents.RefOf(ag), cmd, nil, io.Discard, io.Discard)
}

// CheckoutGCConfig is the configuration the worktree script writes into an
// agent's checkout so git's auto-gc, which the job fetches run, can finish in
// the agent's container. WHY: a worker's checkout can hold hundreds of packs
// (one per job, before the kept default-branch tip), and a gc of it with git's
// defaults was killed for its memory. MEASURED at 29c3acf (git 2.55, a bare
// copy of a ~800,000-object repository with 60 extra overlapping packs, 3.9
// GiB, `git gc`): peak anonymous memory ~320 MiB in every configuration; what
// grew was the packs MAPPED into memory, ~2.7 GiB with the defaults (with or
// without pack.threads=1 and pack.windowMemory) and 275 MiB with
// core.packedGitLimit=256m and core.packedGitWindowSize=32m. Same result, one
// pack, 76-94 s either way. So:
//   - core.packedGitLimit / core.packedGitWindowSize bound the mapped packs —
//     the measured cost;
//   - pack.threads=1 / pack.windowMemory bound a repack that must compute
//     deltas (threads multiply the window), as the unshallow's serving side
//     does with pack.threads=1;
//   - gc.cruftPacks=true keeps a repack's unreachable objects in one cruft
//     pack instead of exploding them into loose files (git 2.39's default is
//     false).
//
// They apply to every git command in the checkout, the session's too: the
// mapped-pack bound costs re-mapping on large reads, nothing else.
var CheckoutGCConfig = [][2]string{
	{"core.packedGitLimit", "256m"},
	{"core.packedGitWindowSize", "32m"},
	{"pack.threads", "1"},
	{"pack.windowMemory", "256m"},
	{"gc.cruftPacks", "true"},
}

// checkoutGCConfigScript writes CheckoutGCConfig into the repository in the
// current directory, a key only when its local value differs; a failed write
// is not the job's.
var checkoutGCConfigScript = func() string {
	var b strings.Builder
	for _, kv := range CheckoutGCConfig {
		b.WriteString(`[ "$(git config --local --get ` + kv[0] + `)" = ` + kv[1] + ` ] || git config --local ` + kv[0] + ` ` + kv[1] + " 2>/dev/null\n")
	}
	return b.String()
}()

// JobTranscriptRetention is how long a job lane's CLI transcripts are kept
// after they were last written (jobRemoveScript). Longer than ccd's usage
// read-back (cmd/ccd usageMaxLookback, 48 h), which counts a pod's usage from
// them, with a day to spare for reading a recent job's session by hand.
const JobTranscriptRetention = 72 * time.Hour

// jobTranscriptPruneBatch bounds how many old job transcript directories one
// job's removal deletes.
const jobTranscriptPruneBatch = 500

// ErrFileTooLarge is ReadWorkspaceFile's answer for a file over its limit.
var ErrFileTooLarge = errors.New("the file is larger than the limit")

// ReadWorkspaceFile returns the contents of rel byte for byte, refusing a file
// over max bytes with ErrFileTooLarge rather than truncating it. rel is
// relative to job jobID's worktree for a positive jobID (PrepareJobWorktree),
// and to the directory ag's CLI works in (agentspec.ClaudeCodeWorkingDir) for
// zero.
func (a *Adapter) ReadWorkspaceFile(ctx context.Context, ag agents.Agent, jobID int64, rel string, max int) ([]byte, error) {
	if !jobs.ValidResultPath(rel) {
		return nil, fmt.Errorf("agentprovision: %q is not a relative path inside the workspace", rel)
	}
	if max <= 0 {
		return nil, fmt.Errorf("agentprovision: a read limit of %d bytes", max)
	}
	dir, err := agentspec.ClaudeCodeWorkingDir(ag)
	if err != nil {
		return nil, err
	}
	if jobID != 0 {
		if _, dir, err = jobDirs(ag, jobID); err != nil {
			return nil, err
		}
	}
	full := path.Join(dir, rel)
	var out, errb bytes.Buffer
	// One byte past the limit: present means the file is over it.
	cmd := []string{"sh", "-c", readScript, "muster-job-read", full, strconv.Itoa(max + 1)}
	if err := provision.Exec(ctx, a.driver, agents.RefOf(ag), cmd, nil, &out, &errb); err != nil {
		return nil, fmt.Errorf("read %s: %w: %s", full, err, strings.TrimSpace(capString(errb.String(), 1024)))
	}
	if out.Len() > max {
		return nil, fmt.Errorf("read %s: %w (%d bytes)", full, ErrFileTooLarge, max)
	}
	return out.Bytes(), nil
}

// removeScript deletes the file $1 — the same file as $3, relative to the
// checkout in $2 — only when it is certain the repository does not track it.
// A missing file is not an error; rm removes a symlink itself, never its target.
//
// 🔴 FAIL CLOSED: ONLY `ls-files --error-unmatch` EXITING EXACTLY 1 ("did not
// match") MEANS UNTRACKED. Exit 0 means tracked: it prints RemoveTrackedMarker
// and deletes nothing. ANY other status — git missing (127), a refusal such as
// "dubious ownership" or another fatal error (128) — leaves the file in place
// and fails with a message, which the runner records as a note: treating "git
// could not answer" as "untracked" would delete a tracked file. The one case
// that skips git is a working directory with no .git at all (an agent with no
// repository), where nothing can be tracked.
//
// 🔴 --literal-pathspecs: a result_path is a file name, and without it a name
// such as ":(top)…" or "*.md" would be read as pathspec magic or a glob and
// could match a DIFFERENT, tracked file — or none.
var removeScript = gitRunsNoRepoCommands + `if [ -e "$2/.git" ]; then
	git --literal-pathspecs -C "$2" ls-files --error-unmatch -- "$3" >/dev/null 2>&1
	rc=$?
	if [ "$rc" -eq 0 ]; then
		echo ` + RemoveTrackedMarker + `
		exit 0
	fi
	if [ "$rc" -ne 1 ]; then
		echo "could not tell whether $3 is tracked (git ls-files exited $rc), so it was left in place" >&2
		exit 3
	fi
fi
rm -f -- "$1"`

// RemoveTrackedMarker is what removeScript prints when it leaves a tracked file.
const RemoveTrackedMarker = "muster-job-remove:tracked"

// RemoveUntrackedWorkspaceFile deletes rel — a path relative to the directory
// ag's CLI works in, validated as ReadWorkspaceFile validates it — unless the
// repository checked out there tracks it. removed reports whether it deleted
// (or found nothing to delete); false with a nil error means the file is
// tracked and was left in place. It is for a job WITHOUT a commit, whose turn
// ran in the agent's own working directory; a commit job's whole worktree is
// removed instead (RemoveJobWorktree).
func (a *Adapter) RemoveUntrackedWorkspaceFile(ctx context.Context, ag agents.Agent, rel string) (removed bool, err error) {
	if !jobs.ValidResultPath(rel) {
		return false, fmt.Errorf("agentprovision: %q is not a relative path inside the workspace", rel)
	}
	dir, err := agentspec.ClaudeCodeWorkingDir(ag)
	if err != nil {
		return false, err
	}
	full := path.Join(dir, rel)
	var out bytes.Buffer
	cmd := []string{"sh", "-c", removeScript, "muster-job-remove", full, dir, rel}
	if err := provision.Exec(ctx, a.driver, agents.RefOf(ag), cmd, nil, &out, &out); err != nil {
		return false, fmt.Errorf("remove %s: %w: %s", full, err, strings.TrimSpace(capString(out.String(), 1024)))
	}
	return strings.TrimSpace(out.String()) != RemoveTrackedMarker, nil
}

func capString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
