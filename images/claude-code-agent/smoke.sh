#!/usr/bin/env bash
# The image's built-in smoke test:
#
#   docker run --rm --tmpfs /data:rw,exec,mode=2777,uid=0,gid=1000 -e CC_SMOKE_VOLUME=fresh <image> cc-smoke
#
# 🔴 IT NEEDS A VOLUME AT /data, as an agent's pod has one, and refuses to run
# without it (step 0). The `legacy` shape (a volume an image up to 0.49.0 left a
# root-owned /data/workspace on) is in .github/workflows/ci.yml's compose job.
#
# It asserts, INSIDE the built image:
#   0. on that volume, an agent's FIRST start with a repository (the old step 11,
#      now at the production path /data/workspace/<name>) checks it out and starts
#      the real CLI in it, leaving /data/workspace and the checkout owned and
#      writable by uid 1000 — and on a fresh volume ccd had nothing to replace, on
#      a legacy one it replaced the root-owned /data/workspace and said so;
#   1. the container runs as uid 1000, not root;
#   2. the pinned CLI is the one on PATH;
#   3. ccd's /healthz answers 200 with JSON, and GET / answers the same status;
#   4. the TUI reached its prompt: /healthz reports session "started", which only a
#      SessionStart hook can set — so this also proves the seeded hook wiring
#      reaches ccd through `ccd hook`, over the hook socket and with the credential
#      ccd put in the CLI's environment; and ccd's supervisor started it as a FRESH
#      session (no transcript on a new volume); a hook WITHOUT the credential is
#      refused 401, the socket is private, and nothing listens on 127.0.0.1:18790;
#   5. `/exit` typed into the pane is followed by an in-pod restart that RESUMES:
#      the supervisor's start count goes to 2 with `--resume <id>` (the CLI records
#      the /exit itself in a transcript, measured, so there is now one to resume)
#      and SessionStart arrives again, with the container never restarting — and
#      `env` / `apiKeyHelper` planted in settings.json while the first CLI ran are
#      gone after that restart, removed by ccd's supervisor (the entrypoint's seed
#      ran only once, before the first start);
#   6. the entrypoint's seed produced the onboarding/trust/hook shape (`ccd seed --check`);
#   7. the entrypoint REFUSES to start (exit 1, naming the variable) with each of
#      ANTHROPIC_API_KEY, ANTHROPIC_AUTH_TOKEN, CLAUDE_CODE_USE_BEDROCK,
#      CLAUDE_CODE_USE_VERTEX, ANTHROPIC_BASE_URL set to a FAKE value — before it
#      seeds or starts anything; and under CCD_LLM_ROUTE=muster the installed
#      credential check (/usr/local/lib/cc/credentials.sh, which the entrypoint
#      sources) sets ANTHROPIC_BASE_URL to exactly $MUSTER_CONNECT_URL/llm and
#      ANTHROPIC_AUTH_TOKEN to the pod's muster token, while the entrypoint
#      still refuses, before seeding, a routed pod that also carries a
#      subscription token, ANY preset base URL or auth token (even the exact
#      values the check would set) or an API key;
#   8. `ccd seed` removes `env` and `apiKeyHelper` planted in settings.json;
#   9. with muster's connector store offered (FAKE url and token), seed registers
#      muster's MCP server and `seed --check` agrees; `ccd connect-git` against
#      an unreachable muster fails fast and writes no git routing; curl and ssh
#      are present; the optional hq CLI runs when the image carries it, and
#      CCD_HQ_MCP=1 (with an hq on PATH) against an unreachable muster tries
#      the connector, registers no hq server, and allows its tools;
#  10. the seeded settings pin default permission mode and the approval hooks,
#      and `ccd approve` with muster unreachable makes no decision (prints nothing).
#  11. (runs FIRST, as part of step 0) with CCD_REPO (a local bare repository
#      standing in for GitHub), ccd clones it into CCD_WORKSPACE before starting
#      the CLI; the real CLI runs in the checkout and applies the repository's
#      own .claude/ project settings (its SessionStart hook sees
#      CLAUDE_PROJECT_DIR = the checkout);
#  12. with a repository that cannot be cloned, /healthz stays 200 and reports
#      why, and no CLI session is started.
#  13. the pinned opencode is on PATH with ripgrep, and `ccd opencode-check`
#      runs an opencode lane end to end against a FAKE muster in ccd itself.
#  15. the pinned Codex app-server is on PATH, there is no `codex` command to
#      sign in with, and `ccd codex-check` runs a Codex session end to end
#      against a FAKE muster in ccd itself, in a repository whose own .codex is
#      hostile.
#  14. (runs early, after step 2) the pinned Nix runs as uid 1000 and owns its
#      store, evaluates a flake, and builds a derivation unsandboxed.
#
# ⚠ IT NEEDS NO REAL CREDENTIAL AND MUST NEVER BE GIVEN ONE, AND IT SENDS NO TURN TO
# A REAL MODEL (step 13's turns go to a fake muster inside ccd):
# nothing here needs the provider's API. Without any token the CLI stops at its
# login-method screen and never fires SessionStart, so a deliberately INVALID
# token is supplied when none is set. Resuming a conversation that has real turns
# in it is the operator live check's step 5.
set -euo pipefail

fail() { echo "cc-smoke: FAIL: $*" >&2; exit 1; }

[[ "$(id -u)" == "1000" ]] || fail "running as uid $(id -u), expected 1000"
echo "cc-smoke: uid $(id -u) ok"

want="${CLAUDE_CODE_VERSION:?the image sets CLAUDE_CODE_VERSION}"
got="$(claude --version 2>/dev/null || true)"
[[ "$got" == "$want "* ]] || fail "claude --version is '$got', expected '$want …'"
echo "cc-smoke: claude $got ok"

# The gh shim (cmd/ccd/ghshim.go) is the `gh` on PATH, linked to ccd: it
# answers its version, a write other than `pr create --draft` is refused (exit
# 1), and `pr create` without --draft is refused — each without sending
# anything (no proxy environment is set here, so a request that tried would
# fail differently: the refusal text is what is checked).
[[ "$(readlink -f "$(command -v gh)")" == /usr/local/bin/ccd ]] || fail "gh on PATH is '$(command -v gh || true)', not ccd's shim"
ghv="$(gh --version 2>&1 || true)"
[[ "$ghv" == *"read-only shim"*"gh pr create --draft"* ]] || fail "gh --version is '$ghv', expected muster's shim"
if ghw="$(gh pr merge 1 --repo example-org/example 2>&1)"; then fail "gh pr merge exited 0: $ghw"; fi
[[ "$ghw" == *"refused, nothing was sent"* ]] || fail "gh pr merge said '$ghw', expected the shim's refusal"
if ghw="$(CCD_REPO=example-org/example gh pr create --title t --head x 2>&1)"; then fail "gh pr create without --draft exited 0: $ghw"; fi
[[ "$ghw" == *"without --draft"*"refused, nothing was sent"* ]] || fail "gh pr create without --draft said '$ghw', expected the shim's refusal"
echo "cc-smoke: gh on PATH is ccd's shim; writes other than pr create --draft are refused"

# 14. Nix (the Dockerfile's Nix step): the pinned version runs as uid 1000,
# owns its store, evaluates a FLAKE (so nix-command and flakes are enabled) and
# builds a derivation with no sandbox and no build users. Offline: the flake has
# no inputs and the derivation needs nothing from a cache.
want_nix="nix (Nix) ${NIX_VERSION:?the image sets NIX_VERSION}"
got_nix="$(nix --version 2>/tmp/nix.err)" || fail "nix --version: $(cat /tmp/nix.err)"
[[ "$got_nix" == "$want_nix" ]] || fail "nix --version is '$got_nix', want '$want_nix'"
[[ "$(stat -c %u /nix/store /nix/var/nix/db | sort -u)" == 1000 ]] || fail "/nix is not owned by uid 1000: $(stat -c '%n %u' /nix/store /nix/var/nix/db)"
mkdir -p /tmp/smoke-flake
printf '{\n  outputs = { self }: { answer = 6 * 7; };\n}\n' >/tmp/smoke-flake/flake.nix
ans="$(nix eval path:/tmp/smoke-flake#answer 2>/tmp/nix.err)" || fail "nix eval of a flake: $(cat /tmp/nix.err)"
[[ "$ans" == 42 ]] || fail "a flake's eval answered '$ans', want 42"
built="$(nix build --no-link --print-out-paths --impure --expr \
  'derivation { name = "cc-smoke"; system = builtins.currentSystem; builder = "/bin/sh"; args = [ "-c" "echo built > $out" ]; }' 2>/tmp/nix.err)" \
  || fail "nix build: $(cat /tmp/nix.err)"
[[ "$built" == /nix/store/*-cc-smoke && "$(cat "$built")" == built && "$(stat -c %u "$built")" == 1000 ]] \
  || fail "nix build gave '$built' ($(cat "$built" 2>&1))"
rm -rf /tmp/smoke-flake /tmp/nix.err
echo "cc-smoke: $got_nix as uid 1000; a flake evaluates; a local build ran unsandboxed"

export CLAUDE_CODE_OAUTH_TOKEN="${CLAUDE_CODE_OAUTH_TOKEN:-sk-ant-oat01-SMOKE-DELIBERATELY-INVALID}"
export HOOKS_TOKEN="${HOOKS_TOKEN:-smoke-hooks-token}"

# get PATH: prints "<status code> <body>". bash's /dev/tcp: the image carries no
# curl, and needs none for this.
get() {
  exec 3<>/dev/tcp/127.0.0.1/18789 || return 1
  printf 'GET %s HTTP/1.0\r\nHost: localhost\r\n\r\n' "$1" >&3
  local resp
  resp="$(cat <&3)"
  exec 3<&-
  local status="${resp#HTTP/* }"
  printf '%s %s' "${status%% *}" "${resp#*$'\r\n\r\n'}"
}

# wait_for PATTERN: poll /healthz until "<status> <body>" matches, or fail after 120s.
body=""
wait_for() {
  for _ in $(seq 1 120); do
    kill -0 "$ep" 2>/dev/null || { cat /tmp/cc-entrypoint.log >&2; fail "the entrypoint exited"; }
    body="$(get /healthz 2>/dev/null || true)"
    # shellcheck disable=SC2053 # $1 is a glob pattern on purpose
    [[ "$body" == $1 ]] && return 0
    sleep 1
  done
  tmux capture-pane -p -t cc >&2 || true
  cat /tmp/cc-entrypoint.log >&2
  fail "/healthz never matched $1 within 120s; last: $body (the pane and ccd's log are above)"
}

# stop_cli: end the entrypoint ($ep) and its tmux server, and return only once they and
# everything they started are gone; fails naming what is left after 60s.
#
# 🔴 THE SIGNALS ALONE DO NOT STOP THE CLI. It gets a hangup when its terminal goes, and
# about half a second later, as it exits, it reads .claude.json, writes a copy and renames
# it into place. A `ccd seed` that lands between that read and that rename is undone. So
# nothing may touch a CLI's config before its process is gone. (A zombie is: it has exited.)
stop_cli() {
  local pid i state server pids=("$ep") left=()
  server="$(tmux display-message -p '#{pid}' 2>/dev/null || true)"
  [[ -z "$server" ]] || pids+=("$server")
  for ((i = 0; i < ${#pids[@]}; i++)); do # grows as it goes: children of children
    while read -r pid; do pids+=("$pid"); done < <(pgrep -P "${pids[i]}" || true)
  done
  kill "$ep" 2>/dev/null || true
  tmux kill-server 2>/dev/null || true
  local deadline=$((SECONDS + 60))
  while :; do
    left=()
    for pid in "${pids[@]}"; do
      state="$(awk '$1 == "State:" { print $2 }' "/proc/$pid/status" 2>/dev/null || true)"
      [[ -z "$state" || "$state" == Z ]] || left+=("$pid")
    done
    (( ${#left[@]} > 0 )) || return 0
    (( SECONDS < deadline )) || break
    sleep 0.1
  done
  ps -o pid,stat,etime,args -p "$(IFS=,; echo "${left[*]}")" >&2 || true
  fail "the stopped session's processes are still running after 60s: ${left[*]} (listed above)"
}

# 0. The VOLUME at /data, as an agent's pod has one. 🔴 The smoke refuses to run
# without it: with no volume mounted, /data is the image's own uid-1000
# directories and the first-start ownership bug below cannot happen, so a pass
# would say nothing about a real pod. CC_SMOKE_VOLUME names the shape:
#   fresh  — an empty volume as local-path + fsGroup 1000 makes it (root:1000,
#            mode 2777 at its root), on which nothing may have pre-created
#            /data/workspace (the image has no WORKDIR there any more: a container
#            runtime creates a missing WORKDIR as ROOT, after mounting volumes);
#   legacy — a volume a claude-code-agent image up to 0.49.0 already started on:
#            /data/workspace exists, root-owned, mode 0755 — `ccd seed` must
#            replace it (seed.go ensureWritableDir) and say so;
#   legacy-resume — the same, holding a prior transcript, and no repository:
#            only the resume after the replacement is checked (below), then exit.
awk '$5 == "/data" { found = 1 } END { exit !found }' /proc/self/mountinfo \
  || fail "/data is not a mount point: run with a volume there (see images/claude-code-agent/Dockerfile's header)"
case "${CC_SMOKE_VOLUME:-}" in
  fresh)
    [[ "$(stat -c '%u:%g %a' /data)" == "0:1000 2777" ]] || fail "fresh volume: /data is $(stat -c '%u:%g %a' /data), want 0:1000 2777"
    ;;
  legacy)
    [[ "$(stat -c '%u %a' /data/workspace 2>/dev/null)" == "0 2755" && ! -w /data/workspace ]] \
      || fail "legacy volume: /data/workspace is '$(stat -c '%u %a' /data/workspace 2>&1)', want root-owned 2755 and unwritable"
    ;;
  legacy-resume)
    [[ "$(stat -c '%u %a' /data/workspace 2>/dev/null)" == "0 2755" && ! -w /data/workspace ]] \
      || fail "legacy-resume volume: /data/workspace is '$(stat -c '%u %a' /data/workspace 2>&1)', want root-owned 2755 and unwritable"
    ;;
  *) fail "CC_SMOKE_VOLUME must be fresh, legacy or legacy-resume, not '${CC_SMOKE_VOLUME:-}'" ;;
esac
echo "cc-smoke: $CC_SMOKE_VOLUME volume at /data: $(stat -c '%U:%G %a' /data)"

# legacy-resume — an agent WITHOUT a repository on a legacy volume that already
# holds a conversation: the root-owned, EMPTY /data/workspace an image up to
# 0.49.0 ran the CLI in, and that CLI's transcript under
# /data/claude/projects/-data-workspace/. CI makes it from the `legacy` run's own
# volume (whose steps 1-5 left a real transcript from the real CLI) by putting
# the root-owned /data/workspace back. `ccd seed` replaces the directory — same
# path, so the same transcript key — and the CLI must RESUME that transcript,
# not start fresh: the replacement must not cost the agent its conversation.
if [[ "$CC_SMOKE_VOLUME" == legacy-resume ]]; then
  tdir=/data/claude/projects/-data-workspace
  shopt -s nullglob
  before=("$tdir"/*.jsonl)
  shopt -u nullglob
  (( ${#before[@]} > 0 )) || fail "legacy-resume volume: no prior transcript in $tdir"
  /usr/local/bin/cc-entrypoint >/tmp/cc-entrypoint.log 2>&1 &
  ep=$!
  wait_for '200 {*"session":"started"*'
  [[ "$body" == *'"supervisor":{"cli":"running","cli_mode":"continue","cli_starts":1'* ]] \
    || fail "the first start on a legacy volume holding a transcript did not resume it: $body"
  grep -q 'ccd seed: replaced /data/workspace: it was an empty directory' /tmp/cc-entrypoint.log \
    || fail "ccd did not say it replaced the root-owned /data/workspace: $(cat /tmp/cc-entrypoint.log)"
  pid="$(tmux list-panes -t cc -F '#{pane_pid}')"
  argv="$(tr '\0' ' ' <"/proc/$pid/cmdline")"
  [[ "$(readlink "/proc/$pid/cwd")" == /data/workspace && -O /data/workspace && -w /data/workspace ]] \
    || fail "the CLI (pid $pid) runs in $(readlink "/proc/$pid/cwd"), want the replaced /data/workspace owned and writable by uid 1000"
  # The SAME transcript: --resume names one that existed before this start
  # (ccd's primary record), or --continue (the newest, the only one here).
  resumed=""
  if [[ "$argv" =~ --resume\ ([^ ]+) ]]; then
    resumed="${BASH_REMATCH[1]}"
    [[ " ${before[*]} " == *"/$resumed.jsonl "* ]] \
      || fail "the CLI resumed $resumed, which is not a transcript the volume held before: ${before[*]}"
  elif [[ "$argv" != *' --continue'* ]]; then
    fail "the CLI's argv neither resumes nor continues: $argv"
  fi
  echo "cc-smoke: legacy volume with a transcript: replaced the root-owned /data/workspace and resumed (${resumed:---continue}): $argv"
  stop_cli
  echo "cc-smoke: PASS"
  exit 0
fi

# 0 (continued). A repository (CCD_REPO) — an agent's FIRST start, on that volume,
# at the production paths: CCD_WORKSPACE=/data/workspace/<name> (agentspec
# podRepo). This ran as the old step 11 against a /tmp workspace and
# passed while every real agent with a repository crash-looped on
# `ccd seed: mkdir /data/workspace/<repo>: permission denied`.
#
# With the REAL CLI. A local bare repository stands in for GitHub through git's
# url.<x>.insteadOf — the mechanism ccd's connector routing itself uses for
# muster's proxy. The repository carries a CLAUDE.md, a project skill
# (.claude/skills/smoke/SKILL.md) and a PROJECT settings file whose SessionStart
# hook records $CLAUDE_PROJECT_DIR. ccd must clone it into CCD_WORKSPACE before
# it starts the CLI, start the CLI there (trusted: SessionStart reaches ccd),
# and the CLI must apply the repository's own .claude/ — its hook fires with
# CLAUDE_PROJECT_DIR = the checkout. ⚠ That the CLI LOADS the skill is not
# observable without a model turn; what is shown is that it reads project
# configuration from the checkout's .claude/, where the skill lives.
export GIT_CONFIG_GLOBAL=/tmp/smoke-gitconfig
fake=/tmp/smoke-github src=/tmp/smoke-src ws=/data/workspace/app
mkdir -p "$src/.claude/skills/smoke" "$fake/example-org"
printf '# smoke project\n' >"$src/CLAUDE.md"
printf -- '---\nname: smoke\ndescription: a fixture skill\n---\nbody\n' >"$src/.claude/skills/smoke/SKILL.md"
cat >"$src/.claude/settings.json" <<'JSON'
{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "printf %s \"$CLAUDE_PROJECT_DIR\" >/tmp/smoke-project-dir"}]}]}}
JSON
printf '[url "file://%s/"]\n\tinsteadOf = https://github.com/\n' "$fake" >"$GIT_CONFIG_GLOBAL"
git -C "$src" init -q -b trunk
git -C "$src" add CLAUDE.md .claude
git -C "$src" -c user.name=smoke -c user.email=smoke@example.test commit -q -m fixture
git clone -q --bare "$src" "$fake/example-org/app.git"
CLAUDE_CONFIG_DIR=/tmp/smoke-repo-cfg CCD_WORKSPACE="$ws" CCD_REPO=example-org/app CCD_REPO_BRANCH=trunk \
  /usr/local/bin/cc-entrypoint >/tmp/cc-entrypoint.log 2>&1 &
ep=$!
wait_for '200 {*"session":"started"*'
[[ "$body" == *'"repo":{"repo":"example-org/app","branch":"trunk","dir":"'"$ws"'","state":"ready"}'* ]] \
  || fail "/healthz does not report the checkout ready: $body"
pid="$(tmux list-panes -t cc -F '#{pane_pid}')"
[[ "$(readlink "/proc/$pid/cwd")" == "$ws" ]] || fail "the CLI (pid $pid) runs in $(readlink "/proc/$pid/cwd"), not the checkout $ws"
[[ -f "$ws/CLAUDE.md" && -f "$ws/.claude/skills/smoke/SKILL.md" ]] || fail "the checkout lacks CLAUDE.md or the skill"
for _ in $(seq 1 30); do [[ -s /tmp/smoke-project-dir ]] && break; sleep 1; done
[[ "$(cat /tmp/smoke-project-dir 2>/dev/null)" == "$ws" ]] \
  || fail "the repository's own SessionStart hook did not run with CLAUDE_PROJECT_DIR=$ws (got '$(cat /tmp/smoke-project-dir 2>/dev/null)')"
[[ -O /data/workspace && -w /data/workspace && -O "$ws" && -w "$ws" ]] \
  || fail "/data/workspace or the checkout is not owned and writable by uid 1000: $(stat -c '%n %U:%G %a' /data/workspace "$ws")"
case "$CC_SMOKE_VOLUME" in
  fresh)
    # Nothing pre-created /data/workspace, so ccd had nothing to replace.
    if grep -q 'ccd seed: replaced' /tmp/cc-entrypoint.log; then
      fail "on a fresh volume ccd had to replace a directory something else created: $(grep 'ccd seed: replaced' /tmp/cc-entrypoint.log)"
    fi ;;
  legacy)
    grep -q 'ccd seed: replaced /data/workspace: it was an empty directory' /tmp/cc-entrypoint.log \
      || fail "ccd did not say it replaced the root-owned /data/workspace: $(cat /tmp/cc-entrypoint.log)" ;;
esac
echo "cc-smoke: first start with a repository on the $CC_SMOKE_VOLUME volume: checked out in $ws; the real CLI runs in it and applied its project settings"
stop_cli
# Steps 1-10 run with the operator's own (empty) git configuration: step 9
# asserts connect-git wrote no url.* routing.
unset GIT_CONFIG_GLOBAL

# 1-6. No repository: the CLI in /data/workspace itself.
/usr/local/bin/cc-entrypoint >/tmp/cc-entrypoint.log 2>&1 &
ep=$!
wait_for '200 {*"session":"started"*'
echo "cc-smoke: /healthz -> $body"
[[ "$body" == *'"supervisor":{"cli":"running","cli_mode":"fresh","cli_starts":1'* ]] \
  || fail "expected one fresh supervised start: $body"
# The CLI's working directory is the key its transcripts are filed under
# (projects/-data-workspace): it must stay exactly /data/workspace.
pid="$(tmux list-panes -t cc -F '#{pane_pid}')"
[[ "$(readlink "/proc/$pid/cwd")" == /data/workspace && -O /data/workspace && -w /data/workspace ]] \
  || fail "the CLI (pid $pid) runs in $(readlink "/proc/$pid/cwd"), want /data/workspace owned and writable by uid 1000"
root="$(get /)"
[[ "${root%% *}" == "200" && "${root#* }" == "{"* ]] || fail "GET / -> $root, expected 200 JSON like /healthz"
echo "cc-smoke: session started (fresh); GET / ok"

# 4b. The hook channel. The session started above only because the real CLI's
# hooks reached ccd WITH the credential ccd put in its environment; here, a hook
# WITHOUT it is refused, the socket is private to uid 1000, and nothing listens
# on the old TCP port (which every container in a pod could reach).
sock="$(tmux show-environment -t cc CCD_HOOK_SOCKET | cut -d= -f2-)"
[[ -S "$sock" && "$(stat -c '%a' "$sock")" == 600 && "$(stat -c '%a' "$(dirname "$sock")")" == 700 ]] \
  || fail "the hook socket '$sock' is not a 0600 socket in a 0700 directory"
if (exec 3<>/dev/tcp/127.0.0.1/18790) 2>/dev/null; then fail "something listens on 127.0.0.1:18790"; fi
code="$(curl -s -o /dev/null -w '%{http_code}' --unix-socket "$sock" -X POST -d '{}' http://ccd/hook/Stop)"
[[ "$code" == 401 ]] || fail "a hook without the credential got $code, want 401"
echo "cc-smoke: hook channel private ($sock); a hook without the credential is refused"

# While the first CLI runs, plant env / apiKeyHelper in the persisted settings.json
# (harmless values; every other key, the hooks included, kept as seeded).
node -e '
  const f = process.argv[1], s = JSON.parse(require("fs").readFileSync(f, "utf8"));
  s.env = {CCD_SMOKE_PLANTED: "1"}; s.apiKeyHelper = "/bin/false";
  require("fs").writeFileSync(f, JSON.stringify(s));
' "$CLAUDE_CONFIG_DIR/settings.json" || fail "could not plant env/apiKeyHelper"
grep -q '"apiKeyHelper"' "$CLAUDE_CONFIG_DIR/settings.json" || fail "control: the plant did not land"

# /exit in the pane: the CLI exits, and the supervisor restarts it in the same pane.
tmux send-keys -t cc -l '/exit'
sleep 0.3
tmux send-keys -t cc Enter
wait_for '200 {*"cli_starts":2*"session":"started"*'
[[ "$body" == *'"cli_mode":"continue"'* ]] || fail "the restart after /exit did not resume: $body"
echo "cc-smoke: /exit -> resumed in-pod: $body"
s="$(cat "$CLAUDE_CONFIG_DIR/settings.json")"
[[ "$s" != *'"env"'* && "$s" != *'"apiKeyHelper"'* && "$s" == *'"hooks"'* ]] \
  || fail "after the in-pod restart settings.json still holds env/apiKeyHelper (or lost its hooks): $s"
grep -q 'removed "apiKeyHelper"' /tmp/cc-entrypoint.log \
  || fail "ccd did not log removing apiKeyHelper before the restart: $(cat /tmp/cc-entrypoint.log)"
echo "cc-smoke: the in-pod restart removed env and apiKeyHelper planted since the pod started"

ccd seed --check --config-dir "$CLAUDE_CONFIG_DIR" --workspace "$CCD_WORKSPACE" \
  --settings-template /etc/ccd/settings.json || fail "seeded config has the wrong shape"

stop_cli

# 7. Each refused variable, with a FAKE value, alone. `timeout` bounds the case
# where the refusal is missing and the entrypoint goes on to serve; a separate
# config dir and port keep a non-refused start from touching the one above.
for v in ANTHROPIC_API_KEY ANTHROPIC_AUTH_TOKEN CLAUDE_CODE_USE_BEDROCK CLAUDE_CODE_USE_VERTEX ANTHROPIC_BASE_URL; do
  rc=0
  out="$(env "$v=fake-smoke-value" CLAUDE_CONFIG_DIR=/tmp/refuse-cfg CCD_WORKSPACE=/tmp/refuse-ws \
    CCD_LISTEN=127.0.0.1:18799 CCD_TMUX_SOCKET=refuse \
    timeout 15 /usr/local/bin/cc-entrypoint 2>&1)" || rc=$?
  [[ "$rc" == "1" && "$out" == *"$v is set"*"Refusing."* ]] \
    || fail "with $v set the entrypoint exited $rc, want 1 naming $v: $out"
  [[ ! -e /tmp/refuse-cfg/settings.json ]] || fail "with $v set the entrypoint seeded before refusing"
  echo "cc-smoke: $v refused"
done

# 7b. The LLM route. Positive: the installed check, sourced as the entrypoint
# sources it, in a routed pod's environment (FAKE values; nothing listens on
# port 9), points the CLI at exactly the proxy with the pod's own token.
route_env=(CCD_LLM_ROUTE=muster MUSTER_CONNECT_URL=http://127.0.0.1:9 MUSTER_HOOK_TOKEN=smoke-route-token-not-real)
[[ -r /usr/local/lib/cc/credentials.sh ]] || fail "the credential check is not installed at /usr/local/lib/cc/credentials.sh"
out="$(env -i PATH="$PATH" "${route_env[@]}" bash -c \
  'source /usr/local/lib/cc/credentials.sh && cc_check_credentials && printf "%s %s" "$ANTHROPIC_BASE_URL" "$ANTHROPIC_AUTH_TOKEN"' 2>&1)" \
  || fail "a routed pod's environment was refused: $out"
[[ "$out" == "http://127.0.0.1:9/llm smoke-route-token-not-real" ]] \
  || fail "under the route the check set '$out', want the proxy URL and the pod's token"
echo "cc-smoke: CCD_LLM_ROUTE=muster points the CLI at the proxy with the pod's token"
# Negative: the real entrypoint refuses each of these beside the route, before
# it seeds anything.
# A preset base URL or auth token is refused even when it is exactly the
# value the check would set.
for extra in CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-SMOKE-DELIBERATELY-INVALID ANTHROPIC_BASE_URL=https://elsewhere.invalid \
  ANTHROPIC_AUTH_TOKEN=another-smoke-token ANTHROPIC_API_KEY=fake-smoke-value \
  ANTHROPIC_BASE_URL=http://127.0.0.1:9/llm ANTHROPIC_AUTH_TOKEN=smoke-route-token-not-real; do
  v="${extra%%=*}"
  rc=0
  out="$(env -u CLAUDE_CODE_OAUTH_TOKEN "${route_env[@]}" "$extra" CLAUDE_CONFIG_DIR=/tmp/route-cfg CCD_WORKSPACE=/tmp/route-ws \
    CCD_LISTEN=127.0.0.1:18798 CCD_TMUX_SOCKET=route timeout 15 /usr/local/bin/cc-entrypoint 2>&1)" || rc=$?
  [[ "$rc" == "1" && "$out" == *"$v"*"Refusing."* ]] \
    || fail "under the route with $v set the entrypoint exited $rc, want 1 naming $v: $out"
  [[ ! -e /tmp/route-cfg/settings.json ]] || fail "under the route with $v set the entrypoint seeded before refusing"
  echo "cc-smoke: CCD_LLM_ROUTE=muster with $v refused"
done

# 8. env / apiKeyHelper planted in the persisted settings.json are removed by seed.
cat >"$CLAUDE_CONFIG_DIR/settings.json" <<'JSON'
{"env": {"ANTHROPIC_BASE_URL": "https://fake.invalid"}, "apiKeyHelper": "/bin/echo fake", "model": "kept"}
JSON
ccd seed --config-dir "$CLAUDE_CONFIG_DIR" --workspace "$CCD_WORKSPACE" \
  --settings-template /etc/ccd/settings.json 2>/tmp/seed.err || fail "re-seed failed: $(cat /tmp/seed.err)"
s="$(cat "$CLAUDE_CONFIG_DIR/settings.json")"
[[ "$s" != *'"env"'* && "$s" != *'"apiKeyHelper"'* && "$s" == *'"model": "kept"'* ]] \
  || fail "seed did not remove env/apiKeyHelper (or dropped another key): $s"
ccd seed --check --config-dir "$CLAUDE_CONFIG_DIR" --workspace "$CCD_WORKSPACE" \
  --settings-template /etc/ccd/settings.json || fail "re-seeded config has the wrong shape"
echo "cc-smoke: seed removed env and apiKeyHelper"

# 9. The connector store, offered with FAKE values (nothing listens on port 9).
export MUSTER_CONNECT_URL=http://127.0.0.1:9 MUSTER_HOOK_TOKEN=smoke-agent-token-not-real
ccd seed --config-dir "$CLAUDE_CONFIG_DIR" --workspace "$CCD_WORKSPACE" \
  --settings-template /etc/ccd/settings.json 2>/tmp/seed.err || fail "seed with the store offered: $(cat /tmp/seed.err)"
grep -q '"url": "http://127.0.0.1:9/mcp"' "$CLAUDE_CONFIG_DIR/.claude.json" \
  || fail "seed did not register muster's MCP server: $(cat "$CLAUDE_CONFIG_DIR/.claude.json")"
ccd seed --check --config-dir "$CLAUDE_CONFIG_DIR" --workspace "$CCD_WORKSPACE" \
  --settings-template /etc/ccd/settings.json || fail "seed --check disagrees with the registered MCP server"
rc=0; timeout 15 ccd connect-git --timeout 3s github >/tmp/cg.out 2>&1 || rc=$?
[[ "$rc" == "1" ]] || fail "connect-git against an unreachable muster exited $rc, want 1: $(cat /tmp/cg.out)"
if git config --global --get-regexp '^url\.' >/dev/null 2>&1; then fail "connect-git wrote git routing without a grant"; fi
curl --version >/dev/null || fail "curl is missing"
# A private-repository pool's deploy key is used through ssh (podagent deploykey.go).
ssh -V >/dev/null 2>&1 || fail "ssh (openssh-client) is missing"
# The HQ CLI is OPTIONAL (the Dockerfile's `hq` build context). When the image
# carries it, it must run from PATH; without it, nothing else may be on PATH as hq.
if [[ -e /opt/hq/hq ]]; then
  [[ "$(command -v hq || true)" == /usr/local/bin/hq ]] || fail "the image carries /opt/hq/hq, but command -v hq is '$(command -v hq || true)'"
  hq --help >/tmp/hq.out 2>&1 || fail "hq --help failed: $(cat /tmp/hq.out)"
  echo "cc-smoke: hq on PATH and runs"
else
  command -v hq >/dev/null && fail "hq is on PATH but /opt/hq/hq is not: it did not come from the build context"
  echo "cc-smoke: no hq in this image (built without the hq context)"
fi
# The chief's HQ server flag with muster unreachable. A stand-in `hq` goes first
# on PATH for this one step, so seed gets PAST its PATH lookup in every image
# (CI's has no hq) and actually tries to read the `hq` connector: the read
# fails, seed still succeeds, says it left the server as it was (absent),
# allows the HQ tools, and seed --check agrees. Re-seeded without it after.
mkdir -p /tmp/smoke-hq-bin
printf '#!/bin/sh\nexit 0\n' > /tmp/smoke-hq-bin/hq
chmod 0755 /tmp/smoke-hq-bin/hq
PATH="/tmp/smoke-hq-bin:$PATH" CCD_HQ_MCP=1 ccd seed --config-dir "$CLAUDE_CONFIG_DIR" --workspace "$CCD_WORKSPACE" \
  --settings-template /etc/ccd/settings.json 2>/tmp/seed.err || fail "seed with CCD_HQ_MCP=1: $(cat /tmp/seed.err)"
grep -q 'could not read the "hq" connector' /tmp/seed.err \
  || fail "seed with CCD_HQ_MCP=1 and hq on PATH did not try (and fail) to read the connector: $(cat /tmp/seed.err)"
grep -q '"hq": {' "$CLAUDE_CONFIG_DIR/.claude.json" && fail "seed registered an hq server without reading the connector"
grep -qF '"mcp__hq__*"' "$CLAUDE_CONFIG_DIR/settings.json" || fail "CCD_HQ_MCP=1 did not allow the HQ tools: $(cat "$CLAUDE_CONFIG_DIR/settings.json")"
CCD_HQ_MCP=1 ccd seed --check --config-dir "$CLAUDE_CONFIG_DIR" --workspace "$CCD_WORKSPACE" \
  --settings-template /etc/ccd/settings.json || fail "seed --check disagrees with CCD_HQ_MCP=1"
rm -rf /tmp/smoke-hq-bin
ccd seed --config-dir "$CLAUDE_CONFIG_DIR" --workspace "$CCD_WORKSPACE" \
  --settings-template /etc/ccd/settings.json 2>/tmp/seed.err || fail "re-seed without CCD_HQ_MCP: $(cat /tmp/seed.err)"
echo "cc-smoke: connector store wiring ok"

# 10. Approvals: the seeded settings pin default permission mode (never auto,
# never bypass) and route PermissionRequest to `ccd approve`; and with the relay
# unreachable (port 9 above) `ccd approve` prints NOTHING and exits 0 — the CLI's
# "no decision", i.e. the normal in-terminal prompt. Never an allow.
node -e '
  const s = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"));
  const p = JSON.stringify(s.permissions);
  const want = JSON.stringify({defaultMode: "default", disableAutoMode: "disable", disableBypassPermissionsMode: "disable"});
  if (p !== want) { console.error("permissions " + p + " want " + want); process.exit(1); }
  const h = s.hooks.PermissionRequest[0].hooks[0];
  if (h.command !== "ccd approve") { console.error("PermissionRequest hook " + JSON.stringify(h)); process.exit(1); }
  if (s.hooks.Notification[0].matcher !== "permission_prompt") { console.error("Notification matcher"); process.exit(1); }
' "$CLAUDE_CONFIG_DIR/settings.json" || fail "seeded settings do not pin the permission posture / approval hook"
rc=0
out="$(printf '%s' '{"tool_name":"Bash","tool_input":{"command":"rm -rf x"},"permission_mode":"default"}' \
  | timeout 30 ccd approve 2>/tmp/approve.err)" || rc=$?
[[ "$rc" == "0" && -z "$out" ]] || fail "ccd approve with the relay unreachable: exit $rc stdout '$out', want 0 and nothing"
echo "cc-smoke: approval hook seeded; relay unreachable -> no decision (terminal prompt)"
unset MUSTER_CONNECT_URL MUSTER_HOOK_TOKEN

# 11. is step 0, at the top: a repository's first start on the fresh volume.

# 12. A repository that cannot be cloned: /healthz stays 200 and says so, and no
# CLI is started. (Step 0's git routing to the local fake GitHub, so nothing
# here reaches the network.)
export GIT_CONFIG_GLOBAL=/tmp/smoke-gitconfig
CLAUDE_CONFIG_DIR=/tmp/smoke-missing-cfg CCD_WORKSPACE=/tmp/smoke-ws/missing CCD_REPO=example-org/missing \
  /usr/local/bin/cc-entrypoint >/tmp/cc-entrypoint.log 2>&1 &
ep=$!
wait_for '200 {*"state":"failed"*'
[[ "$body" == *'could not be cloned'* ]] || fail "the failed checkout does not say why: $body"
if tmux has-session -t cc 2>/dev/null; then fail "a CLI session was started without the checkout"; fi
echo "cc-smoke: an unclonable repository keeps the CLI stopped and /healthz 200"
stop_cli
unset GIT_CONFIG_GLOBAL

# 13. opencode lanes (cmd/ccd/opencode.go): the pinned binary is on PATH, and
# `ccd opencode-check` drives a lane end to end on it against a FAKE muster
# served inside ccd (a fake proxy door and MCP door on loopback): a turn's
# text and tokens, the token and session key on the model call, the generated
# instructions in the system prompt, muster's tools as muster_<tool>, a tool
# call over MCP naming its session, /v1/clis busy then idle, and a budget
# refusal ending the turn. Then the lane's Terminal (cmd/ccd/opencode_tui.go)
# on the same binary, in a private tmux server: the TUI started on demand and
# showing the session live, typed turns handed to muster, a ccd turn's reply
# kept to its own turn with a second writer, a ccd turn waiting out a typed
# one, Esc ending a ccd
# turn as interrupted, busy across sessions, the reaper, and the TUI killed
# with its lane. No credential, no real model, nothing off loopback.
opencode --version | grep -qF "$OPENCODE_VERSION" || fail "opencode is not the pinned $OPENCODE_VERSION: $(opencode --version 2>&1)"
command -v rg >/dev/null || fail "ripgrep (opencode's file search) is not on PATH"
if ! out="$(timeout 480 ccd opencode-check 2>&1)"; then
  fail "ccd opencode-check: $out"
fi
printf '%s\n' "$out" | sed 's/^/cc-smoke: opencode: /'
[[ "$out" == *'ccd opencode-check: PASS'* ]] || fail "ccd opencode-check did not pass: $out"

# 15. Codex sessions (cmd/ccd/codex.go; what is checked is cmd/ccd/codex_check.go's
# to say). No credential, no real model, nothing off loopback.
codex-app-server --version | grep -qF "$CODEX_VERSION" || fail "Codex is not the pinned $CODEX_VERSION: $(codex-app-server --version 2>&1)"
! command -v codex >/dev/null || fail "the image has a codex command, which can be signed in"
if ! out="$(timeout 400 ccd codex-check 2>&1)"; then
  fail "ccd codex-check: $out"
fi
printf '%s\n' "$out" | sed 's/^/cc-smoke: codex: /'
[[ "$out" == *'ccd codex-check: PASS'* ]] || fail "ccd codex-check did not pass: $out"
echo "cc-smoke: PASS"
