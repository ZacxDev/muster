#!/bin/sh
# capabilities: join adopt approve spawn
# muster on this machine, in one line:
#
#   curl -fsSL https://github.com/ZacxDev/muster/releases/latest/download/install.sh | sh
#
# What it does, every step safe to run again:
#   1. checks Docker (with Compose v2) is here and usable;
#   2. refuses, changing nothing, if a muster it did not make is already here
#      (another compose project, the directory, the port, this machine's
#      muster-mirror settings);
#   3. downloads the release's docker-compose.yml into ~/muster, checks it
#      against the release's checksums.txt, and starts the stack with
#      `docker compose up -d --wait --remove-orphans` (muster generates its
#      secrets itself, docs/quickstart-local.md; --remove-orphans drops the
#      exited muster-init an older release's file left behind; a fresh
#      install's .env holds one line,
#      MUSTER_PUBLIC_URL=http://localhost:<port>, and an update never writes
#      it); a Compose override beside it that this release and .env cannot
#      run is refused before anything changes;
#   4. installs the one muster binary (checksum-verified) into ~/.local/bin,
#      with a muster-mirror symlink to it (a binary invoked as muster-mirror
#      runs `muster host`; hooks that run `muster-mirror ask` rely on it, so
#      it is never removed) — or, only when asked (MUSTER_PACKAGE=deb|rpm,
#      Linux), as the release's system package in /usr/bin, asking before it
#      uses sudo (it replaces an older release's muster-mirror package); for a
#      release from before the one binary (a hub that old, joined), its two
#      binaries or packages as they were; mints this machine's mirror token,
#      and runs `muster host` (an older release: muster-mirror) as a user
#      service, muster-mirror.service (systemd on Linux, launchd on macOS),
#      against
#      http://localhost:<port>; on Linux it turns on linger for this user
#      (`loginctl enable-linger`, asking before it uses sudo) so the mirror
#      survives logout and reboot, and says plainly when it could not; with
#      no systemd, the doctor's mirror-service fix line is how to start
#      muster-mirror by hand;
#   5. points the muster CLI at this hub when it has no settings yet
#      (~/.muster/muster.env, mode 600, with the hub's hook token: cli_env;
#      an existing file is never changed), runs `muster doctor`, and exits
#      with its verdict,
#      after the PATH line to add when the CLI's directory is not on PATH.
#
# JOINING ANOTHER MACHINE'S muster (MUSTER_JOIN_URL=https://<hub>): 2's
# stack checks and 3 above are skipped (no Docker needed); 4 installs the
# binaries of the release the hub runs and uses the mirror token in
# ~/.config/muster-mirror/token — or, with none there, runs `muster host
# join`: it prints a code, an owner approves it on the hub's Account → Hosts
# in a browser, and the token arrives (a hub older than that: minted on the
# hub, INSTALL.md "Another machine") — and points muster host at the hub; 5's
# doctor checks the hub from here.
#
# The mirror token never goes on a command line (other users can read argv in
# `ps`): curl reads its Authorization header from a 0600 file (`-H @file`).
#
# WINDOWS (Git Bash, MSYS2, Cygwin): refused before anything is checked or
# changed, with where to get the Windows CLI (the release's
# muster_windows_<arch>.zip, or its Scoop manifest muster.json): muster-mirror
# drives tmux, which Windows does not have. Inside WSL this script runs as on
# Linux.
#
# Facts it does not keep: the version is the release this file came from (a
# release stamps it; an unstamped copy asks GitHub for the newest release),
# and the port is whatever that release's docker-compose.yml publishes.
#
# Settings (environment): MUSTER_DIR (default ~/muster), MUSTER_PROJECT
# (compose project, default muster), MUSTER_BIN (default ~/.local/bin),
# MUSTER_PACKAGE (tarball, the default: the archives into MUSTER_BIN; deb or
# rpm: the release's package instead, for every user of this machine — as
# root, or with sudo after asking first; MUSTER_PACKAGE_SUDO=yes/no answers
# that without asking; a package OLDER than the one installed is refused
# unless MUSTER_PACKAGE_DOWNGRADE=1),
# MUSTER_MIRROR_HOST (default this machine's short hostname), MUSTER_LINGER
# (yes/no: answer the linger question without asking), MUSTER_JOIN_URL (join
# that hub instead of starting a server here; with no token here, an owner
# approves this machine's code in the browser), MUSTER_JOIN_WAIT (seconds:
# stop waiting for that approval after this long, exit non-zero with "JOIN
# PENDING", and resume the same code on the next run), MUSTER_MIRROR_INTERACTIVE (0/1:
# write it into muster-mirror's settings; unset keeps what is there),
# MUSTER_MIRROR_AGENT_SPAWN (0/1, the same way: may muster start agents here,
# the chief included; 1 needs MUSTER_MIRROR_INTERACTIVE=1, and also writes
# MUSTER_MIRROR_MCP_LISTEN=127.0.0.1:47823 unless the settings name one, as the
# spawned agents' tools come through it), MUSTER_MIRROR_AGENT_SPAWN_REPOS
# (owner/name[,owner/name…]: the repositories agents may be started in; written
# when given),
# MUSTER_ERROR_REPORTS (yes/no: answer the error-reports offer without asking;
# off by default), MUSTER_MIRROR_ADOPT=1 (take over muster-mirror settings this script did not
# write, keeping every line it does not own), MUSTER_PRINT_PASSWORD=no (print
# the command that shows the sign-in password, not the password: for an agent,
# whose output is read by its provider). For testing only: MUSTER_RELEASE_BASE
# (where the assets are), MUSTER_IMAGE (a local image), MUSTER_PACKAGE_BIN
# (where an installed package puts its programs, default /usr/bin), MUSTER_TTY
# (the terminal the sudo question for a package is asked on, default /dev/tty).
#
# The capabilities line at the top names the settings above a guide may rely
# on (join: MUSTER_JOIN_URL; adopt: MUSTER_MIRROR_ADOPT; approve: a join with
# no token asks for an owner's approval, MUSTER_JOIN_WAIT; spawn:
# MUSTER_MIRROR_AGENT_SPAWN and MUSTER_MIRROR_AGENT_SPAWN_REPOS): INSTALL.md's
# "Install muster on this machine" reads it, without running this file, and
# refuses an installer without them.
set -eu

# 🔴 EVERYTHING IS IN main(), CALLED ON THE LAST LINE. Under `curl … | sh` the
# shell reads the script as it runs it; a function body is read whole before
# any of it runs, so a command that reads stdin, or a download cut short,
# cannot run half a script.
main() {
RELEASE="@MUSTER_RELEASE@"            # scripts/release-build.sh stamps X.Y.Z here
REPO="https://github.com/ZacxDev/muster"
DIR="${MUSTER_DIR:-$HOME/muster}"
PROJECT="${MUSTER_PROJECT:-muster}"
BIN="${MUSTER_BIN:-$HOME/.local/bin}"
PKG_BIN="${MUSTER_PACKAGE_BIN:-/usr/bin}"
CFG="$HOME/.config/muster-mirror"
MARK="# written by muster's install.sh; edit freely, lines it does not own are kept"
PHONE_DOC="$REPO/blob/main/docs/quickstart-local.md#add-your-phone"
JOIN="${MUSTER_JOIN_URL:-}"; JOIN="${JOIN%/}"
case "${MUSTER_MIRROR_INTERACTIVE:-}" in ""|0|1) ;; *) die "MUSTER_MIRROR_INTERACTIVE must be 0 or 1" ;; esac
case "${MUSTER_MIRROR_AGENT_SPAWN:-}" in ""|0|1) ;; *) die "MUSTER_MIRROR_AGENT_SPAWN must be 0 or 1" ;; esac
case "${MUSTER_MIRROR_AGENT_SPAWN_REPOS:-}" in *[!A-Za-z0-9._/,-]*) die "MUSTER_MIRROR_AGENT_SPAWN_REPOS is owner/name[,owner/name…]" ;; esac
[ "${MUSTER_MIRROR_AGENT_SPAWN:-}" != 1 ] || [ "${MUSTER_MIRROR_INTERACTIVE:-}" = 1 ] ||
  die "MUSTER_MIRROR_AGENT_SPAWN=1 needs MUSTER_MIRROR_INTERACTIVE=1: muster starts agents only on a machine it may type into"

# --- 1. preflight -------------------------------------------------------------
for t in curl tar uname sed grep; do have "$t" || die "this needs $t; install it and run again"; done
case "${MUSTER_PACKAGE:-tarball}" in deb|rpm|tarball) ;; *) die "MUSTER_PACKAGE must be tarball (the default), deb or rpm" ;; esac
case "${MUSTER_PACKAGE_SUDO:-}" in ""|yes|no) ;; *) die "MUSTER_PACKAGE_SUDO must be yes or no" ;; esac
# The platform first: on Windows nothing below applies, so nothing below runs.
platform
case "$OS" in
  linux|darwin) ;;
  windows) die "$(windows_note)" ;;
  *) die "unsupported OS $(uname -s): Linux and macOS only (Windows: the muster CLI only, see $REPO/blob/main/docs/releases.md)" ;;
esac
[ -n "$ARCH" ] || die "unsupported CPU $(uname -m): amd64 and arm64 only"
if [ -n "$JOIN" ]; then
  case "$JOIN" in
    https://*|http://localhost:*|http://127.0.0.1:*|http://\[::1\]:*) ;;
    *) die "MUSTER_JOIN_URL must be the hub's https:// address (muster-mirror sends its token over https only)" ;;
  esac
else
have docker || die "Docker is not installed. Install Docker Engine (Linux) or Docker Desktop (macOS): https://docs.docker.com/engine/install/"
docker compose version >/dev/null 2>&1 || die "Docker Compose v2 is missing (\`docker compose version\` failed): install the docker-compose-plugin package"
docker info >/dev/null 2>&1 || die "Docker is installed but this user cannot use it. Start Docker, or on Linux add yourself to the docker group (sudo usermod -aG docker \"\$USER\", then log in again)"
fi
if have sha256sum; then sha() { sha256sum "$@"; }; elif have shasum; then sha() { shasum -a 256 "$@"; }; else die "this needs sha256sum or shasum"; fi
have tmux || say "note: tmux is not installed; muster shows tmux windows, so install it to see your sessions"

if [ -n "$JOIN" ]; then
  # The hub's own release, so this machine's muster-mirror matches its server.
  v=$(curl -fsS -m 10 "$JOIN/health" 2>/dev/null | sed -n 's/.*"version": *"\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)".*/\1/p')
  [ -n "$v" ] || die "$JOIN/health did not answer with muster's version: is this machine on the tailnet (\`tailscale status\`), and is the address right?"
  RELEASE="$v"
fi
case "$RELEASE" in
  @*) # Not a release's copy: the newest release (GitHub's redirect).
    RELEASE=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$REPO/releases/latest" | sed -n 's#.*/tag/v\([0-9][0-9.]*\)$#\1#p')
    [ -n "$RELEASE" ] || die "could not find the newest release on $REPO/releases; download install.sh from a release instead" ;;
esac
BASE="${MUSTER_RELEASE_BASE:-$REPO/releases/download/v$RELEASE}"
# </dev/null: under `curl … | sh` stdin IS this script, and `docker compose
# exec` would read (and eat) the rest of it.
# The person's Compose override beside it, when there is one: an explicit -f
# turns Compose's automatic override off, and a re-run that dropped it would
# drop what it adds (accounts mode's browser port). override prints the file
# Compose itself would read: the first of its four names, in its own order.
override() {
  for f in compose.override.yml compose.override.yaml docker-compose.override.yml docker-compose.override.yaml; do
    [ -e "$DIR/$f" ] && { echo "$DIR/$f"; return 0; }
  done
  return 0
}
dc() {
  dc_ov=$(override)
  dc_cf=$(env_value COMPOSE_FILE)
  if [ -n "$dc_cf" ]; then
    # .env names the Compose files (an add-on, addons/<name>.yml, beside
    # docker-compose.yml): exactly what `docker compose` run in $DIR reads,
    # plus the person's override as below. An explicit -f would drop them.
    (cd "$DIR" && COMPOSE_FILE="$dc_cf${dc_ov:+:$dc_ov}" docker compose -p "$PROJECT" "$@" </dev/null)
  elif [ -n "$dc_ov" ]; then
    docker compose -f "$DIR/docker-compose.yml" -f "$dc_ov" -p "$PROJECT" "$@" </dev/null
  else
    docker compose -f "$DIR/docker-compose.yml" -p "$PROJECT" "$@" </dev/null
  fi
}
# The sign-in password is never in muster's log (it names show-secret
# instead). The marker is the line an older release's muster-init printed it
# on (internal/cmd/server/secretfiles.go, secretLineMarker): every log this
# script shows still drops it, so a password can never reach an agent's
# output.
SECRET_MARK='[muster-secret]'

# --- 2. refuse a muster this script did not make ------------------------------
if [ -z "$JOIN" ]; then
if [ -e "$DIR/docker-compose.yml" ] && [ ! -e "$DIR/.muster-install" ]; then
  die "$DIR already holds a muster this script did not install (an earlier INSTALL.md's, or your own). Nothing was changed. Update it the way it was installed, or install beside it: MUSTER_DIR=<dir> MUSTER_PROJECT=<name>"
fi
others=$(docker ps -a --filter "label=com.docker.compose.project=$PROJECT" --format '{{.Label "com.docker.compose.project.working_dir"}}' | sort -u | grep -vx "$DIR" || true)
[ -z "$others" ] || die "a compose project named $PROJECT already runs from $(echo "$others" | head -n 1), not $DIR. Nothing was changed. Pick another name: MUSTER_PROJECT=<name>"
fi
if [ -e "$CFG/env" ] && ! grep -qxF "$MARK" "$CFG/env" && [ "${MUSTER_MIRROR_ADOPT:-}" != 1 ]; then
  die "this machine's muster-mirror is already set up ($CFG/env, not written by this script: an earlier INSTALL.md's, or your own). Nothing was changed. To keep its extra lines and let this script manage the rest, run again with MUSTER_MIRROR_ADOPT=1."
fi

# --- 3. the stack -----------------------------------------------------------------
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM
fetch() { curl -fsSL -o "$tmp/$1" "$BASE/$1" || die "could not download $BASE/$1"; }
verify() { (cd "$tmp" && grep "  $1\$" checksums.txt | sha -c - >/dev/null 2>&1) || die "$1 does not match the release's checksums.txt; nothing was installed"; }
fetch checksums.txt
if [ -n "$JOIN" ]; then
  URL="$JOIN"
else
fetch docker-compose.yml; verify docker-compose.yml
chief_addon_fetch
# Every host port the release's file publishes; the FIRST is the main port
# (the file keeps its line first), the address this machine's CLI and
# muster-mirror dial.
ports=$(docker compose -f "$tmp/docker-compose.yml" -p "$PROJECT" config 2>/dev/null | published_ports)
port=$(printf '%s\n' "$ports" | head -n 1)
[ -n "$port" ] || die "the release's docker-compose.yml publishes no port"
URL="http://localhost:$port"
if [ -z "$(docker ps -a -q --filter "label=com.docker.compose.project=$PROJECT")" ]; then
  for p in $ports; do
    if curl -fsS -m 3 -o /dev/null "http://127.0.0.1:$p/health" 2>/dev/null; then
      die "something already answers on 127.0.0.1:$p, and it is not this install. Nothing was changed."
    fi
  done
fi
# An override that no longer works with this release and .env (accounts mode
# turned off by deleting its .env lines, the override left behind): `up`
# would refuse it AFTER the new docker-compose.yml is in place, stranding the
# stack half-updated. Refuse now, changing nothing.
ov=$(override)
if [ -n "$ov" ] && ! err=$(docker compose --project-directory "$DIR" -f "$tmp/docker-compose.yml" -f "$ov" -p "$PROJECT" config -q 2>&1 </dev/null); then
  die "$ov does not work with release $RELEASE and $DIR/.env: $(printf '%s\n' "$err" | head -n 1). Nothing was changed. If you turned accounts mode off, delete $ov as well (docs/auth.md, \"Turn it off\"); else put back the .env lines it needs, and run this again."
fi
# A host port published twice in what `up` will run (this file, .env and an
# override together): Docker refuses the second binding ("port is already
# allocated") AFTER the new docker-compose.yml is in place. The usual cause is
# an accounts-mode override from before the file published the browser
# listener itself. `config -q` above passes it, so count the ports. Refuse now,
# changing nothing.
dup=$(docker compose --project-directory "$DIR" -f "$tmp/docker-compose.yml" ${ov:+-f "$ov"} -p "$PROJECT" config 2>/dev/null </dev/null |
  published_ports | sort | uniq -d | head -n 1)
if [ -n "$dup" ]; then
  die "host port $dup would be published twice (release $RELEASE's docker-compose.yml${ov:+ and $ov}, with $DIR/.env), and Docker refuses the second. Nothing was changed. The release's file publishes muster's browser listener itself now (docs/features.md#reaching-muster): delete that port's line from ${ov:-the override}, or move one with MUSTER_HTTP_PORT / MUSTER_BROWSER_HOST_PORT in $DIR/.env, and run this again."
fi
upgrade_notes
# A fresh install (this script never ran here, and no .env) gets muster's own
# address, the base of every link it writes (attachments, pages). Never on an
# update: a .env without it may be on purpose (a reverse proxy, relative links).
fresh=""
[ -e "$DIR/.muster-install" ] || [ -e "$DIR/.env" ] || fresh=1
mkdir -p "$DIR"
cp "$tmp/docker-compose.yml" "$DIR/docker-compose.yml"
if [ -n "$fresh" ]; then
  (umask 077; printf 'MUSTER_PUBLIC_URL=%s\n' "$URL" > "$DIR/.env")
  say "wrote MUSTER_PUBLIC_URL=$URL to $DIR/.env (muster's own address; with HTTPS, set it to that address)"
  error_reports
fi
printf 'installed-by: install.sh\nrelease: %s\n' "$RELEASE" > "$DIR/.muster-install"
chief_addon
say "starting muster $RELEASE in $DIR (compose project $PROJECT)"
# --quiet-pull: the image downloads' progress bars are hundreds of KB that
# bury this script's report (onboarding round 3); a failed pull still says why.
# --remove-orphans: only containers of THIS project whose service the file no
# longer has (an older release's exited muster-init).
if ! dc up -d --wait --quiet-pull --wait-timeout 300 --remove-orphans; then
  { dc logs --no-color --tail 15 muster 2>&1 || true; } | grep -vF "$SECRET_MARK" >&2 || true
  die "the stack did not come up; the reason is in the lines above (\`docker compose -f $DIR/docker-compose.yml -p $PROJECT logs muster | grep -vF '$SECRET_MARK'\`)"
fi
curl -fsS -m 5 -o /dev/null "$URL/readyz" || die "muster is up but $URL/readyz does not answer"
fi

# --- 4. this machine: the muster binary (muster host, and the CLI) ---------------
# LAYOUT: "one" — the one muster binary (docs/design/three-components.md,
# PR 3): `muster host` is the daemon, and $BIN/muster-mirror is a symlink to
# muster (a binary invoked as muster-mirror runs `muster host`, so Claude Code
# hooks that run `muster-mirror ask` keep working: 🔴 that symlink is never
# removed). "two" — an older release (a hub that old, joined): one whose
# muster is the client only, or, for packages, one that still publishes a
# muster-mirror package; muster-mirror is then its own program, as before.
how=$(install_method "$tmp/checksums.txt") || exit 1
case "$how" in
  deb|rpm)
    # A release that still publishes a muster-mirror package is the old
    # layout: both packages, muster first (so going back to it from the one
    # package, which conflicts with muster-mirror, replaces muster before
    # muster-mirror arrives). Else the one package, which replaces an
    # installed muster-mirror package. Every package is downloaded and
    # verified, and the versions checked, before the first is installed.
    if grep -q "  muster-mirror_${OS}_${ARCH}\.$how\$" "$tmp/checksums.txt"; then
      layout=two; pkgs="muster muster-mirror"
    else
      layout=one; pkgs="muster"
    fi
    for name in $pkgs; do fetch "${name}_${OS}_${ARCH}.$how"; verify "${name}_${OS}_${ARCH}.$how"; done
    pkg_downgrade_check "$how" $pkgs
    for name in $pkgs; do
      asset="${name}_${OS}_${ARCH}.$how"
      pkg_install "$how" "$tmp/$asset" || die "could not install $asset; run again without MUSTER_PACKAGE to install into $BIN instead"
    done
    for name in muster muster-mirror; do
      [ -x "$PKG_BIN/$name" ] || die "the $how package is installed but $PKG_BIN/$name is not there"
    done
    for name in muster-mirror muster; do
      [ ! -e "$BIN/$name" ] && [ ! -L "$BIN/$name" ] || say "note: an earlier $BIN/$name is still there and may come first on PATH: remove it (rm $BIN/$name)"
    done
    BIN="$PKG_BIN"
    say "installed muster (and its muster-mirror) as $how packages ($BIN)" ;;
  *)
    mkdir -p "$BIN"
    install_tarball muster
    # Which layout this release is, asked of the binary itself: the one binary
    # answers `muster host -version` as muster-mirror does; an older muster
    # (the client only) refuses the unknown command.
    if "$BIN/muster" host -version </dev/null 2>/dev/null | grep -q '^muster-mirror '; then
      layout=one
      rm -f "$BIN/muster-mirror.new"
      ln -s muster "$BIN/muster-mirror.new" && mv -f "$BIN/muster-mirror.new" "$BIN/muster-mirror" ||
        die "could not link $BIN/muster-mirror to muster"
    else
      layout=two
      install_tarball muster-mirror
    fi ;;
esac
# What the user service runs: `muster host`, or an older release's muster-mirror.
if [ "$layout" = one ]; then daemon_bin="$BIN/muster"; daemon_arg=host; else daemon_bin="$BIN/muster-mirror"; daemon_arg=""; fi
mkdir -p "$CFG" && chmod 700 "$CFG"
host="${MUSTER_MIRROR_HOST:-$(hostname 2>/dev/null | cut -d. -f1)}"
[ -n "$host" ] || host=this-machine
tok="$CFG/token"
# The token's Authorization header, in a 0600 file curl reads (`-H @file`):
# never in curl's argv, which every user of this machine can read in `ps`.
auth="$tmp/auth-header"
authfile() { (umask 077; printf 'Authorization: Bearer %s\n' "$(cat "$tok")" > "$auth"); }
# Joining from the browser (docs/design/three-components.md, PR 4): the
# installed binary is the hub's own release, so when it has `muster host
# join`, so does the hub. An older release's binary refuses the unknown
# command (or, in the two-binary layout, has no host role at all).
can_join=""
if [ -n "$JOIN" ] && [ "$layout" = one ] && "$BIN/muster" host join -h </dev/null >/dev/null 2>&1; then can_join=1; fi
mint_by_hand="On the hub, mint one for this machine: docker compose -f ~/muster/docker-compose.yml exec -T muster /muster-server mirror token create $host; write it to $tok (mode 600) and run this again"
# A kept token must still be live (a `down -v` starts a new database).
[ -s "$tok" ] && authfile
if [ -s "$tok" ] && [ "$(curl -s -o /dev/null -w '%{http_code}' -H @"$auth" "$URL/mirror/host")" = 401 ]; then
  if [ -n "$JOIN" ] && [ -z "$can_join" ]; then
    die "$URL refused this machine's mirror token ($tok): mint a new one on the hub for host $host (INSTALL.md), write it there, and run this again"
  fi
  if [ -n "$JOIN" ]; then
    say "$URL refused this machine's mirror token ($tok); asking the hub for a new one"
  else
    say "this machine's mirror token is not known to this server any more; minting a new one"
  fi
  rm -f "$tok"
fi
if [ ! -s "$tok" ] && [ -n "$JOIN" ]; then
  [ -n "$can_join" ] || die "no mirror token in $tok. $mint_by_hand"
  # `muster host join` prints the code and where to approve it on stderr
  # (shown as it runs), waits for an owner's approval in the browser, writes
  # the token, and prints the approved name as `host=<name>` on stdout. With
  # MUSTER_JOIN_WAIT (seconds; INSTALL.md sets it, so an agent's block
  # returns and it can pass the code on) it stops waiting after that long and
  # keeps the code: running this again resumes the same one.
  case "${MUSTER_JOIN_WAIT:-}" in ""|*[!0-9]*) jwait="" ;; *) jwait="${MUSTER_JOIN_WAIT}s" ;; esac
  say "this machine needs an owner's approval in the browser: open the address below, signed in to muster, and enter the code"
  jrc=0
  jout=$("$BIN/muster" host join -host "$host" -token-file "$tok" ${jwait:+-wait "$jwait"} "$URL" </dev/null) || jrc=$?
  case "$jrc" in
    0) ;;
    3) die "$URL cannot add machines from the browser. $mint_by_hand" ;;
    4) die "JOIN PENDING: nobody has approved the code above yet. Once an owner has entered it at the address above and approved it, run this again: it resumes the same code" ;;
    *) die "this machine did not join (the reason is above); nothing was changed. Run this again for a new code" ;;
  esac
  approved=$(printf '%s\n' "$jout" | sed -n 's/^host=//p' | tail -n 1)
  [ -z "$approved" ] || host="$approved"
  say "joined muster at $URL as $host"
fi
if [ ! -s "$tok" ]; then
  (umask 077; dc exec -T muster /muster-server mirror token create "$host" > "$tok.tmp") && [ -s "$tok.tmp" ] && mv "$tok.tmp" "$tok" ||
    die "could not mint a mirror token for $host"
  say "minted this machine's mirror token ($host)"
fi
chmod 600 "$tok"
authfile
# The settings: the lines this script owns are rewritten, every other line kept.
# MUSTER_MIRROR_INTERACTIVE is owned only when it is given; unset, the line
# already there (or its absence: read-only) is kept.
owned='MUSTER_MIRROR_URL|MUSTER_MIRROR_TOKEN_FILE|MUSTER_MIRROR_HOST|MUSTER_MIRROR_WRITE_HOOK_CONFIG|PATH'
[ -z "${MUSTER_MIRROR_INTERACTIVE:-}" ] || owned="$owned|MUSTER_MIRROR_INTERACTIVE"
# The same for starting agents and its repositories (INSTALL.md's question 4).
# Its MCP endpoint is never owned: written only when the settings name none,
# so a port the person chose is kept.
[ -z "${MUSTER_MIRROR_AGENT_SPAWN:-}" ] || owned="$owned|MUSTER_MIRROR_AGENT_SPAWN"
[ -z "${MUSTER_MIRROR_AGENT_SPAWN_REPOS:-}" ] || owned="$owned|MUSTER_MIRROR_AGENT_SPAWN_REPOS"
mcp_listen=""
if [ "${MUSTER_MIRROR_AGENT_SPAWN:-}" = 1 ] && ! grep -Eq '^[[:space:]]*(export[[:space:]]+)?MUSTER_MIRROR_MCP_LISTEN[[:space:]]*=' "$CFG/env" 2>/dev/null; then
  mcp_listen=127.0.0.1:47823
fi
tmux_dir=$(dirname "$(command -v tmux 2>/dev/null || echo /usr/bin/tmux)")
{
  echo "$MARK"
  # An owned key in any spelling a shell or systemd reads is owned: indented,
  # after `export`, or with spaces before its `=`.
  [ -e "$CFG/env" ] && grep -vxF "$MARK" "$CFG/env" | grep -Ev "^[[:space:]]*(export[[:space:]]+)?($owned)[[:space:]]*=" || true
  echo "MUSTER_MIRROR_URL=$URL"
  echo "MUSTER_MIRROR_TOKEN_FILE=$tok"
  echo "MUSTER_MIRROR_HOST=$host"
  echo "MUSTER_MIRROR_WRITE_HOOK_CONFIG=1"
  [ -z "${MUSTER_MIRROR_INTERACTIVE:-}" ] || echo "MUSTER_MIRROR_INTERACTIVE=$MUSTER_MIRROR_INTERACTIVE"
  [ -z "${MUSTER_MIRROR_AGENT_SPAWN:-}" ] || echo "MUSTER_MIRROR_AGENT_SPAWN=$MUSTER_MIRROR_AGENT_SPAWN"
  [ -z "${MUSTER_MIRROR_AGENT_SPAWN_REPOS:-}" ] || echo "MUSTER_MIRROR_AGENT_SPAWN_REPOS=$MUSTER_MIRROR_AGENT_SPAWN_REPOS"
  [ -z "$mcp_listen" ] || echo "MUSTER_MIRROR_MCP_LISTEN=$mcp_listen"
  echo "PATH=$tmux_dir:$BIN:/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin"
} > "$tmp/mirror-env"
(umask 077; cp "$tmp/mirror-env" "$CFG/env")

service=none
# sd_booted: systemd is PID 1 here (sd_booted(3)'s /run/systemd/system). With
# no service below, it tells "no systemd at all" (start muster-mirror by hand)
# from "systemd, but no user session for this user" (get one).
sd_booted=""
[ "$OS" = linux ] && have systemctl && [ -d /run/systemd/system ] && sd_booted=1
if [ "$OS" = linux ] && systemctl --user show-environment >/dev/null 2>&1; then
  mkdir -p "$HOME/.config/systemd/user"
  # The unit keeps its NAME (muster-mirror.service: the doctor's check,
  # journalctl lines and tenant setups name it); a re-run rewrites ExecStart,
  # so an install from before the one binary moves to `muster host` here.
  cat > "$HOME/.config/systemd/user/muster-mirror.service" <<UNIT
[Unit]
Description=muster host (muster-mirror): show this machine's tmux sessions in muster
After=network-online.target

[Service]
EnvironmentFile=$CFG/env
ExecStart=$daemon_bin${daemon_arg:+ $daemon_arg}
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
UNIT
  systemctl --user daemon-reload
  systemctl --user enable muster-mirror.service >/dev/null 2>&1
  # mirror_reason reads the journal from here on: an earlier run's reason is not this one's.
  since=$(date '+%Y-%m-%d %H:%M:%S')
  systemctl --user restart muster-mirror.service
  restarts0=$(systemctl --user show muster-mirror.service -p NRestarts --value 2>/dev/null || echo 0)
  case "$restarts0" in ''|*[!0-9]*) restarts0=0 ;; esac
  service=systemd
  linger
elif [ "$OS" = darwin ]; then
  label=io.github.zacxdev.muster-mirror
  plist="$HOME/Library/LaunchAgents/$label.plist"
  mkdir -p "$HOME/Library/LaunchAgents" "$HOME/Library/Logs"
  {
    echo '<?xml version="1.0" encoding="UTF-8"?>'
    echo '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">'
    echo '<plist version="1.0"><dict>'
    echo "<key>Label</key><string>$label</string>"
    echo "<key>ProgramArguments</key><array><string>$daemon_bin</string>${daemon_arg:+<string>$daemon_arg</string>}</array>"
    echo '<key>EnvironmentVariables</key><dict>'
    grep -E '^[A-Z_]+=' "$CFG/env" | while IFS='=' read -r k v; do echo "<key>$k</key><string>$v</string>"; done
    echo '</dict>'
    echo '<key>RunAtLoad</key><true/><key>KeepAlive</key><true/>'
    echo "<key>StandardErrorPath</key><string>$HOME/Library/Logs/muster-mirror.log</string>"
    echo '</dict></plist>'
  } > "$plist"
  launchctl bootout "gui/$(id -u)/$label" 2>/dev/null || true
  launchctl bootstrap "gui/$(id -u)" "$plist"
  service=launchd
else
  if [ -n "$sd_booted" ]; then
    say "systemd runs here, but this user has no systemd user session: muster-mirror is installed but not started"
  else
    say "no systemd here (a container, or WSL without systemd): muster-mirror is installed but not started"
  fi
fi

# Wait for this machine to connect before the doctor looks. A muster-mirror
# that exits at once (a bad setting, a refused URL) is restarted every few
# seconds and reads `activating`, never `failed`: say so, with ITS reason line,
# instead of waiting the whole 30s.
if [ "$service" != none ]; then
  i=0
  until curl -fsS -H @"$auth" "$URL/mirror/host" 2>/dev/null | grep -q '"online": *true'; do
    if crashloop; then
      say "muster-mirror is not running: it exits as it starts and is restarted (it shows as \`activating\`). Its reason:"
      say "    $(mirror_reason)"
      break
    fi
    i=$((i + 1)); [ "$i" -le 30 ] || { say "muster-mirror has not connected after 30s; the doctor below says why"; break; }
    sleep 1
  done
fi

# --- 5. the doctor -------------------------------------------------------------------
# Dictation and the other optional features are not skipped here: the doctor
# reports a feature the server has off as SKIP, never as a failure.
skip=""
# No service: this machine is not connected yet, so this-host and
# mirror-hosts are skipped. mirror-service is NOT, where systemd is absent:
# its SKIP's fix line is the one place the by-hand command for muster-mirror
# is printed (doctor.go, mirrorByHand). Where systemd runs but this user has
# no user session, the doctor would FAIL it; finish_notes says what to do.
if [ "$service" = none ]; then
  skip="this-host,mirror-hosts"
  [ -z "$sd_booted" ] && [ "$OS" = linux ] || skip="mirror-service,$skip"
fi
rc=0
if [ -n "$JOIN" ]; then
  # No server credential on a joining machine: the server-side checks SKIP,
  # and this-host asks the hub, with this machine's own token, if it is seen.
  "$BIN/muster" doctor --api-url "$URL" --mirror-env "$CFG/env" ${skip:+--skip "$skip"} >/dev/null || rc=$?
  echo
  if [ "$service" = none ]; then
    say "this machine joins muster at $URL once muster-mirror runs"
  else
    say "this machine's sessions now show in muster at $URL"
  fi
  finish_notes
  [ "$rc" = 0 ] || say "the doctor found a problem (above); fix it and run this again — it is safe to"
  exit "$rc"
fi
pw=$(dc exec -T muster /muster-server show-secret ui-password)
hook=$(dc exec -T muster /muster-server show-secret hook-token) || hook=""
# The muster CLI's own settings, so `muster whoami` works from here on.
cli_env "$URL" "$hook" "docker compose -f $DIR/docker-compose.yml -p $PROJECT exec -T muster /muster-server show-secret hook-token"
deploy="$tmp/doctor.env"
(umask 077; {
  echo "MUSTER_PUBLIC_URL=$URL"
  echo "MUSTER_HOOK_TOKEN=$hook"
  echo "MUSTER_UI_PASSWORD=$pw"
} > "$deploy")
"$BIN/muster" doctor --deploy-env "$deploy" --mirror-env "$CFG/env" ${skip:+--skip "$skip"} >/dev/null || rc=$?
rm -f "$deploy"

echo
show="docker compose -f $DIR/docker-compose.yml -p $PROJECT exec muster /muster-server show-secret ui-password"
# Accounts mode (MUSTER_AUTH_MODE=gotrue): $URL is the machine-token port,
# which refuses a browser; a person signs in on the browser listener, at the
# host port that publishes it (docs/guides/gotrue.md).
browser_port=$(dc config 2>/dev/null | sed -n 's/^ *MUSTER_BROWSER_PORT: *"\{0,1\}\([0-9][0-9]*\)"\{0,1\}$/\1/p' | head -n 1)
if dc config 2>/dev/null | grep -Eq '^ *MUSTER_AUTH_MODE: *"?gotrue"?$'; then
  hp=""
  [ -z "$browser_port" ] || hp=$(dc port muster "$browser_port" 2>/dev/null | sed -n 's/.*:\([0-9][0-9]*\)$/\1/p' | head -n 1)
  if [ -n "$hp" ]; then
    say "muster is at http://localhost:$hp (accounts mode: browsers sign in on the browser listener; $URL serves machine tokens only and refuses a browser)"
  else
    say "accounts mode: browsers sign in only on the browser listener (MUSTER_BROWSER_PORT${browser_port:+=$browser_port}), which no host port publishes:"
    say "    add it to $DIR/docker-compose.override.yml (docs/guides/gotrue.md) and run this again. $URL serves machine tokens only"
  fi
  say "sign in with your own account (\`docker compose -f $DIR/docker-compose.yml -p $PROJECT exec muster /muster-server invite --claim-admin\` makes the first)"
  finish_notes
  [ "$rc" = 0 ] || say "the doctor found a problem (above); fix it and run this again — it is safe to"
  exit "$rc"
fi
case "${MUSTER_PRINT_PASSWORD:-yes}" in
  no|0)
    say "muster is at $URL — open it in this machine's browser. The sign-in password is not printed here; show it with:"
    say "    $show" ;;
  *)
    say "muster is at $URL — open it in this machine's browser and sign in with:"
    say "    $pw"
    say "show the password again: $show" ;;
esac
say "on your phone: add HTTPS with Tailscale, $PHONE_DOC"
finish_notes
[ "$rc" = 0 ] || say "the doctor found a problem (above); fix it and run this again — it is safe to"
exit "$rc"
}

# finish_notes: what is left for the person, at the end where it is read.
#   * muster-mirror installed but not started. With no systemd (a container,
#     WSL without systemd) the doctor's mirror-service SKIP printed the
#     command that starts it by hand — the ONE place that command is spelled
#     (doctor.go, mirrorByHand) — so this points at it rather than repeating
#     it. With systemd running but no user session for this user, it says
#     how to get one. The doctor's this-host check is what shows it runs.
#   * a new login shell does not find the CLI: the full path works now; the
#     exact line that puts it on PATH. A profile is never edited here: it is
#     the person's.
finish_notes() {
  if [ "$service" = none ] && [ -n "$sd_booted" ]; then
    say "muster-mirror is not running: systemd runs here, but $(id -un) has no systemd user session (\`systemctl --user\` cannot reach one)."
    say "    log in to a normal session (or \`loginctl enable-linger $(id -un)\`), then run this again"
  elif [ "$service" = none ]; then
    say "muster-mirror is not running: start it with the command on the doctor's \`mirror-service\` fix line above, then \`$BIN/muster doctor\` (this-host) shows it connected"
  fi
  # Does a NEW login shell find the CLI? Not this shell's PATH, which may
  # predate $BIN existing (many profiles add ~/.local/bin only once it
  # exists): `env -i` makes the login shell build PATH from the profile
  # alone. This is the one PATH check; INSTALL.md's guide reads its line.
  # Only the LAST line is the answer: a profile may print (a motd, a banner).
  # The advice names the file that login shell itself reads — a login zsh
  # reads ~/.zprofile, never ~/.zshrc; a login bash the first of
  # ~/.bash_profile, ~/.bash_login, ~/.profile — so the line added is one the
  # probe would then see.
  # 🔴 BEST-EFFORT, NEVER FATAL: this runs under `set -eu`, and SHELL is often
  # unset (cron, a systemd unit, `env -i`, many containers). The login shell
  # is $SHELL, else this user's passwd entry, else /bin/sh.
  login_sh="${SHELL:-}"
  [ -n "$login_sh" ] || login_sh=$(getent passwd "$(id -un 2>/dev/null)" 2>/dev/null | cut -d: -f7) || login_sh=""
  [ -n "$login_sh" ] && [ -x "$login_sh" ] || login_sh=/bin/sh
  if [ "$(env -i HOME="$HOME" USER="${USER:-}" "$login_sh" -lc 'command -v muster' 2>/dev/null | tail -n 1)" != "$BIN/muster" ]; then
    case "${login_sh##*/}" in
      zsh) prof="~/.zprofile" ;;
      bash) prof="~/.profile"
            for f in .bash_profile .bash_login; do [ -e "$HOME/$f" ] && { prof="~/$f"; break; }; done ;;
      *) prof="~/.profile" ;;
    esac
    say "NOTE: a new login shell does not find $BIN/muster: run it as $BIN/muster for now (it works as is). For \`muster\` in new shells, add this line to $prof (the file your login shell reads):"
    say "    export PATH=\"$BIN:\$PATH\""
  fi
}

# cli_env URL TOKEN SHOW: the muster CLI's settings file, ~/.muster/muster.env,
# pointing at this hub: MUSTER_API_URL=URL and MUSTER_TOKEN=TOKEN, the hub's
# hook token. That token acts as the machine user (docs/cli.md); a person who
# wants the CLI to act as themselves puts a personal token from /account/tokens
# there instead. SHOW is the command that prints the hook token.
#
# Written ONLY when the file is absent (directory 700 when this creates it,
# file 600). An existing file is never changed, whoever wrote it — this
# script on an earlier run included: it prints the two lines to set, the
# token as the command that shows it, never its value. The CLI sends that
# file's token only to that file's own URL (cmd/muster/config.go,
# bindFileTokens), so a file left pointing elsewhere cannot leak it here.
cli_env() {
  ce_dir="$HOME/.muster"; ce="$ce_dir/muster.env"
  if [ -e "$ce" ] || [ -L "$ce" ]; then
    say "kept $ce as it is. For the muster CLI to use this hub, it needs these two lines:"
    say "    MUSTER_API_URL=$1"
    say "    MUSTER_TOKEN=<this hub's hook token: $3>"
    return 0
  fi
  [ -n "$2" ] || { say "could not read this hub's hook token: $ce not written"; return 0; }
  [ -d "$ce_dir" ] || (umask 077; mkdir -p "$ce_dir") || { say "could not create $ce_dir: $ce not written"; return 0; }
  (umask 077; printf 'MUSTER_API_URL=%s\nMUSTER_TOKEN=%s\n' "$1" "$2" > "$ce.tmp") && chmod 600 "$ce.tmp" && mv "$ce.tmp" "$ce" ||
    { rm -f "$ce.tmp"; say "could not write $ce"; return 0; }
  say "wrote $ce (mode 600): the muster CLI now talks to $1 with this hub's hook token, acting as the machine user. To act as yourself, put a personal token from $1/account/tokens in its MUSTER_TOKEN"
}

# install_tarball <name>: the release's <name>_<os>_<arch>.tar.gz, verified,
# its program installed as $BIN/<name> (replacing a symlink there with the
# file, atomically: a rename).
install_tarball() {
  asset="${1}_${OS}_${ARCH}.tar.gz"
  fetch "$asset"; verify "$asset"
  mkdir -p "$tmp/x-$1" && tar -xzf "$tmp/$asset" -C "$tmp/x-$1" "$1" || die "$asset does not hold $1"
  # A leftover <name>.new (an interrupted run) may be a symlink: cp would
  # write through it. Remove it first.
  rm -f "$BIN/$1.new"
  cp "$tmp/x-$1/$1" "$BIN/$1.new" && chmod 755 "$BIN/$1.new" && mv -f "$BIN/$1.new" "$BIN/$1"
}

say() { printf 'muster-install: %s\n' "$*"; }
# published_ports: the host ports in `docker compose config` output (stdin), one per line.
published_ports() { sed -n 's/^ *published: "\{0,1\}\([0-9][0-9]*\)"\{0,1\}$/\1/p'; }
# env_value NAME: NAME's value in $DIR/.env (the last line that sets it), or "".
env_value() { sed -n "s/^$1=//p" "$DIR/.env" 2>/dev/null | tail -n 1 | sed 's/^"\(.*\)"$/\1/'; }
# upgrade_notes: what an .env written for an older file loses now that the main
# port (8105) is published on loopback only (docs/features.md#reaching-muster).
# Warnings, not refusals: the setting may be deliberate.
upgrade_notes() {
  [ -e "$DIR/.env" ] || return 0
  un_bind=$(env_value MUSTER_BIND); un_mbind=$(env_value MUSTER_MACHINE_BIND); un_pub=$(env_value MUSTER_PUBLIC_URL)
  if [ -n "$un_bind" ] && [ "$un_bind" != 127.0.0.1 ] && [ -z "$un_mbind" ]; then
    say "WARNING: $DIR/.env sets MUSTER_BIND=$un_bind, which now publishes only the browser listener (MUSTER_BROWSER_HOST_PORT, 8107); the main port stays on 127.0.0.1. Machine clients on other hosts (muster-mirror, hooks, the CLI with the machine token) that dialled $un_bind's main port lose it: set MUSTER_MACHINE_BIND to a private (VPN or mesh) address for them (docs/features.md#reaching-muster)."
  fi
  case "$un_pub" in
    *://localhost:*|*://127.0.0.1:*|"") ;;
    *:"${port:-8105}"|*:"${port:-8105}"/*)
      [ -n "$un_mbind" ] ||
        say "WARNING: MUSTER_PUBLIC_URL=$un_pub in $DIR/.env names the main port, which is no longer published beyond this machine: links muster writes there will not open. Point it at the browser listener (MUSTER_BROWSER_HOST_PORT, 8107) or the HTTPS address in front of it (docs/features.md#reaching-muster)." ;;
  esac
}
# chief_addon_fetch, then chief_addon: THE CHIEF'S CONTAINER IS AN ADD-ON
# (three components PR 5c, addons/chief-container.yml). An install whose .env
# runs the Compose chief (MUSTER_CHIEF_RUNTIME=compose), or already names the
# add-on in COMPOSE_FILE, gets this release's copy of it and the COMPOSE_FILE
# line that turns it on, so its chief keeps running across the update. Every
# other install is left alone: its chief runs on a machine (docs/chief.md). A
# release without the asset (older than the add-on) changes nothing.
# chief_addon_fetch downloads and verifies it BEFORE anything in $DIR is
# replaced, so a failed download or checksum really has installed nothing;
# chief_addon, after the core file is copied, puts it in place.
chief_addon_fetch() {
  ca_get=""
  [ -e "$DIR/.env" ] || return 0
  ca_cf=$(env_value COMPOSE_FILE); ca_on=""
  case ":$ca_cf:" in *:addons/chief-container.yml:*) ca_on=1 ;; esac
  [ -n "$ca_on" ] || [ "$(env_value MUSTER_CHIEF_RUNTIME)" = compose ] || return 0
  grep -q "  chief-container.yml\$" "$tmp/checksums.txt" || return 0
  fetch chief-container.yml; verify chief-container.yml
  ca_get=1
}
chief_addon() {
  [ -n "$ca_get" ] || return 0
  mkdir -p "$DIR/addons"
  cp "$tmp/chief-container.yml" "$DIR/addons/chief-container.yml"
  [ -z "$ca_on" ] || return 0
  ca_new="${ca_cf:-docker-compose.yml}:addons/chief-container.yml"
  (umask 077; { grep -v '^COMPOSE_FILE=' "$DIR/.env" || true; echo "COMPOSE_FILE=$ca_new"; } > "$DIR/.env.new") &&
    cat "$DIR/.env.new" > "$DIR/.env" && rm -f "$DIR/.env.new" || die "could not add COMPOSE_FILE to $DIR/.env"
  say "your chief runs in its Compose container (MUSTER_CHIEF_RUNTIME=compose), which is an add-on now: wrote $DIR/addons/chief-container.yml and COMPOSE_FILE=$ca_new to $DIR/.env (docs/chief.md)"
}
die() { printf 'muster-install: %s\n' "$*" >&2; exit 1; }
have() { command -v "$1" >/dev/null 2>&1; }

# platform: this machine's OS (linux, darwin, windows; empty when none of
# those) and ARCH (amd64, arm64; empty when neither), from uname. Git Bash,
# MSYS2 and Cygwin all run on Windows and name it in `uname -s`.
platform() {
  case "$(uname -s)" in
    Linux) OS=linux ;;
    Darwin) OS=darwin ;;
    MINGW*|MSYS*|CYGWIN*|Windows_NT) OS=windows ;;
    *) OS="" ;;
  esac
  case "$(uname -m)" in
    x86_64|amd64|AMD64) ARCH=amd64 ;;
    aarch64|arm64|ARM64) ARCH=arm64 ;;
    *) ARCH="" ;;
  esac
}

# windows_note: what to do on Windows instead (this script refuses there).
windows_note() {
  case "$RELEASE" in @*) dl="$REPO/releases/latest/download" ;; *) dl="$REPO/releases/download/v$RELEASE" ;; esac
  a="${ARCH:-amd64}"
  printf '%s\n' "this installer runs on Linux and macOS. On Windows only the muster CLI is available: muster-mirror drives tmux, which Windows does not have."
  printf '%s\n' "  Scoop:  scoop install $dl/muster.json"
  printf '%s\n' "  or download $dl/muster_windows_$a.zip and check it against $dl/checksums.txt (Get-FileHash muster_windows_$a.zip)."
  printf '%s\n' "To show this machine's sessions in muster, run this installer inside WSL (Linux), where tmux runs. Nothing was changed."
}

# install_method <checksums.txt>: how step 4 installs the programs — tarball
# (the default: the archives into MUSTER_BIN), or deb/rpm, ONLY when
# MUSTER_PACKAGE asks for it. A package is refused on anything but Linux, when
# this release publishes none, without dpkg/rpm, and — not being root — when
# this user declines sudo (pkg_consent), so a `curl | sh` never changes system
# packages it was not asked to.
install_method() {
  im="${MUSTER_PACKAGE:-tarball}"
  [ "$im" != tarball ] || { echo tarball; return 0; }
  [ "$OS" = linux ] || die "MUSTER_PACKAGE=$im: packages are for Linux; this is $OS"
  grep -q "  muster_${OS}_${ARCH}\.$im\$" "$1" || die "MUSTER_PACKAGE=$im: release $RELEASE publishes no .$im packages (run again without MUSTER_PACKAGE)"
  case "$im" in deb) have dpkg ;; rpm) have rpm ;; esac || die "MUSTER_PACKAGE=$im: there is no $([ "$im" = deb ] && echo dpkg || echo rpm) on this machine"
  pkg_consent "$im" || exit 1
  echo "$im"
}

# pkg_consent deb|rpm: may this run use sudo to install the packages? Root
# needs no sudo. Else MUSTER_PACKAGE_SUDO=yes/no answers; else it asks on the
# terminal, as linger() does; with no terminal to ask on it refuses.
pkg_consent() {
  [ "$(id -u)" != 0 ] || return 0
  have sudo || { say "MUSTER_PACKAGE=$1 needs root or sudo, and there is no sudo: run as root, or without MUSTER_PACKAGE" >&2; return 1; }
  ans="${MUSTER_PACKAGE_SUDO:-}"; t="${MUSTER_TTY:-/dev/tty}"
  if [ -z "$ans" ] && (: <"$t") 2>/dev/null; then
    say "MUSTER_PACKAGE=$1 installs muster's .$1 package in $PKG_BIN for every user of this machine. That takes sudo." >>"$t"
    printf 'muster-install: use sudo to install them (sudo may ask for your password)? [y/N] ' >>"$t"
    read -r ans <"$t" || ans=
  fi
  case "$ans" in
    y|Y|yes|YES) return 0 ;;
    "") say "MUSTER_PACKAGE=$1 needs sudo, and there is no terminal to ask on: set MUSTER_PACKAGE_SUDO=yes to allow it, or run without MUSTER_PACKAGE. Nothing was changed." >&2; return 1 ;;
    *) say "MUSTER_PACKAGE=$1: sudo declined, nothing was installed. Run without MUSTER_PACKAGE to install into $BIN instead." >&2; return 1 ;;
  esac
}

# pkg_installed deb|rpm <name>: the installed package's version (X.Y.Z), or nothing.
pkg_installed() {
  case "$1" in
    deb) v=$(dpkg-query -W -f='${Version}' "$2" 2>/dev/null) || v="" ;;
    rpm) v=$(rpm -q --qf '%{VERSION}' "$2" 2>/dev/null) || v="" ;;
  esac
  v="${v%%-*}"
  case "$v" in [0-9]*.[0-9]*.[0-9]*) echo "$v" ;; esac
}

# pkg_downgrade_check deb|rpm <name>...: refuse a package OLDER than the
# installed one (one copy in /usr/bin serves every user of this machine, and
# each one's muster-mirror service) unless MUSTER_PACKAGE_DOWNGRADE=1.
pkg_downgrade_check() {
  pdc_fmt="$1"; shift
  for n in "$@"; do
    cur=$(pkg_installed "$pdc_fmt" "$n")
    [ -n "$cur" ] && [ "$cur" != "$RELEASE" ] || continue
    [ "$(printf '%s\n%s\n' "$cur" "$RELEASE" | sort -V | tail -n 1)" = "$cur" ] || continue
    [ "${MUSTER_PACKAGE_DOWNGRADE:-}" = 1 ] ||
      die "the installed $n package is $cur, newer than this release ($RELEASE); it serves every user of this machine. Nothing was changed. To install $RELEASE anyway: MUSTER_PACKAGE_DOWNGRADE=1"
    say "downgrading the $n package from $cur to $RELEASE (MUSTER_PACKAGE_DOWNGRADE=1)"
  done
}

# pkg_install deb|rpm <file>: install a package, as root (sudo, already agreed
# to, when this user is not). A downgrade only after pkg_downgrade_check.
pkg_install() {
  as=""; [ "$(id -u)" = 0 ] || as=sudo
  old=""; [ "${MUSTER_PACKAGE_DOWNGRADE:-}" = 1 ] && old=--oldpackage
  case "$1" in
    deb) $as dpkg -i "$2" </dev/null ;;
    rpm) $as rpm -U --replacepkgs $old "$2" </dev/null ;;
  esac
}

# crashloop: muster-mirror's systemd service is restarting over and over since
# this run started it: NRestarts grew by two or more, or it sat in
# auto-restart on two polls in a row. One restart is not a loop (a mirror that
# lost its first connection). Its fatal reason is the last line it printed
# starting "muster-mirror: " since then (mirror_reason); its ordinary log
# lines carry a timestamp instead. launchd (macOS) is not watched: no Mac
# measurement backs a reading of `launchctl print`, so the wait there is the
# plain 30 seconds and the doctor says why.
crashloop() {
  [ "$service" = systemd ] || return 1
  n=$(systemctl --user show muster-mirror.service -p NRestarts --value 2>/dev/null || echo 0)
  sub=$(systemctl --user show muster-mirror.service -p SubState --value 2>/dev/null || echo)
  if [ "$sub" = auto-restart ]; then held=$((${held:-0} + 1)); else held=0; fi
  [ "${n:-0}" -ge $((restarts0 + 2)) ] 2>/dev/null || [ "$held" -ge 2 ]
}
mirror_reason() {
  r=$(journalctl --user -u muster-mirror.service --since "$since" -o cat --no-pager 2>/dev/null | grep '^muster-mirror: ' | tail -n 1)
  # Without a per-user journal (volatile storage), the user unit's lines are
  # in the system journal, which --user-unit reads.
  [ -n "$r" ] || r=$(journalctl --user-unit muster-mirror.service --since "$since" -o cat --no-pager 2>/dev/null | grep '^muster-mirror: ' | tail -n 1)
  printf '%s\n' "${r:-(it printed no reason; journalctl --user -u muster-mirror.service -n 30)}"
}

# The muster project's error-report intake (docs/errors.md): what
# error_reports offers to send this server's error log to. Empty in a release
# that names none, and then nothing is offered. MUSTER_ERROR_REPORT_URL and
# MUSTER_ERROR_REPORT_TOKEN in the environment name another intake.
ERROR_REPORT_URL=""
ERROR_REPORT_TOKEN=""

# error_reports: on a FRESH install, OFFER to send this server's error log to
# the intake above. OFF unless the answer is yes: MUSTER_ERROR_REPORTS=yes/no
# answers without asking; with no terminal to ask on it stays off. A yes
# appends MUSTER_ERROR_REPORT_URL and MUSTER_ERROR_REPORT_TOKEN to .env (mode
# 600); removing those two lines turns it off again. The sentence of what is
# sent is `muster doctor`'s (cmd/muster ErrorReportsOffer; a test pins it).
error_reports() {
  er_url="${MUSTER_ERROR_REPORT_URL:-$ERROR_REPORT_URL}"; er_tok="${MUSTER_ERROR_REPORT_TOKEN:-$ERROR_REPORT_TOKEN}"
  [ -n "$er_url" ] && [ -n "$er_tok" ] || return 0
  ans="${MUSTER_ERROR_REPORTS:-}"; t="${MUSTER_TTY:-/dev/tty}"
  if [ -z "$ans" ] && (: <"$t") 2>/dev/null; then
    say "muster keeps a log of the errors it runs into, on this machine only. It can also send them to the muster project, to help fix them:" >>"$t"
    say "every 15 minutes, each new error's kind, where in muster's code, how many times and when, the muster, muster-mirror and Claude Code versions, its message with ids, paths and addresses removed, and a random install id — never names, addresses, prompts, messages or keys (docs/errors.md)." >>"$t"
    printf 'muster-install: send error reports? [y/N] ' >>"$t"
    read -r ans <"$t" || ans=
  fi
  case "$ans" in
    y|Y|yes|YES)
      (umask 077; printf 'MUSTER_ERROR_REPORT_URL=%s\nMUSTER_ERROR_REPORT_TOKEN=%s\n' "$er_url" "$er_tok" >> "$DIR/.env")
      say "error reports ON: wrote MUSTER_ERROR_REPORT_URL and MUSTER_ERROR_REPORT_TOKEN to $DIR/.env (remove both lines to turn them off)" ;;
    *) say "error reports left OFF: the error log stays on this machine (muster doctor offers them again)" ;;
  esac
}

# linger: muster-mirror is a systemd USER service, which runs only while this
# user is logged in unless the user has linger on: without it the mirror stops
# at logout and does not start at boot, so this machine's sessions go missing
# from muster until someone logs in. Already on: nothing to do. Else
# `loginctl enable-linger` as this user (polkit often allows it for oneself),
# else sudo — asked first, on the terminal (MUSTER_LINGER=yes/no answers
# without asking). MUSTER_LINGER=no changes nothing at all: not the sudo
# step, and not the polkit one either. Never fatal: when it stays off, it says
# what that means.
linger() {
  u=$(id -un)
  if ! have loginctl; then
    say "no loginctl here: muster-mirror runs while you are logged in, and may not start at boot"; return 0
  fi
  [ "$(loginctl show-user "$u" -p Linger --value 2>/dev/null)" = yes ] && return 0
  ans="${MUSTER_LINGER:-}"
  case "$ans" in
    n|N|no|NO)
      say "linger left OFF for $u (MUSTER_LINGER=$ans): muster-mirror stops when you log out and does not start at boot."
      say "Turn it on any time: loginctl enable-linger $u (or with sudo)"; return 0 ;;
  esac
  if loginctl enable-linger "$u" >/dev/null 2>&1; then
    say "turned on linger for $u: muster-mirror keeps running after logout and starts at boot"; return 0
  fi
  tty=/dev/null; (: </dev/tty) 2>/dev/null && tty=/dev/tty
  if [ -z "$ans" ] && [ "$tty" = /dev/tty ] && have sudo; then
    say "muster-mirror needs linger to keep running after you log out and to start at boot."
    say "that takes: sudo loginctl enable-linger $u"
    printf 'muster-install: run it now (sudo may ask for your password)? [y/N] ' >/dev/tty
    read -r ans </dev/tty || ans=
  fi
  case "$ans" in
    y|Y|yes|YES)
      if have sudo && sudo loginctl enable-linger "$u" <"$tty"; then
        say "turned on linger for $u: muster-mirror keeps running after logout and starts at boot"; return 0
      fi ;;
  esac
  say "linger is OFF for $u: muster-mirror stops when you log out and does not start at boot, so this machine's"
  say "sessions are missing from muster until you log in again. Turn it on any time: sudo loginctl enable-linger $u"
}

main "$@"
