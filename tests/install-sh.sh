#!/usr/bin/env bash
# deploy/install.sh end to end, as a person runs it: `curl -fsSL
# <release>/install.sh | sh`, as a FRESH user of this machine.
#
#   tests/install-sh.sh <dist-dir> <image-repo>      e.g. dist muster-local
#
# <dist-dir> holds the release assets scripts/release-build.sh built (0.0.0);
# they are served on loopback as the "release" (MUSTER_RELEASE_BASE), so the
# script downloads and checksum-verifies them exactly as from GitHub.
# <image-repo>:0.0.0 is the muster image (MUSTER_IMAGE).
#
# 🔴 CI ONLY. It creates system users, enables linger and runs real systemd
# user services: it refuses to run unless CI=true (GitHub Actions sets it).
#
# Asserts:
#   * the first run exits 0 (its doctor passed); muster-mirror's user service
#     is active; this machine's mirror is connected; the stack answers on the
#     compose file's own port (8105);
#   * the one binary (docs/design/three-components.md, PR 3): ~/.local/bin/
#     muster-mirror is a symlink to muster, the unit's ExecStart is `muster
#     host`, and the process it started is exactly that;
#   * an UPGRADE from the two-binary layout (release 0.310.0's own
#     muster-mirror as its own file, the unit running it): a re-run swaps in
#     the symlink, rewrites ExecStart, restarts and connects, keeping the
#     settings and the token;
#   * release 0.310.0's own install.sh, JOINING this hub, installs the legacy
#     muster-mirror archive (the one binary under the old name), and it runs
#     and connects;
#   * the muster CLI works with no flags (`muster whoami`): the run wrote
#     ~/.muster/muster.env, mode 600;
#   * a second run exits 0 and changes nothing: the same sign-in password,
#     the same mirror token, the same CLI settings, and a line added by hand to muster-mirror's
#     settings is still there (only the lines it owns are rewritten);
#   * the mirror token never appears in curl's argv (which every user can read
#     in `ps`): the second run's curl goes through a shim that logs its
#     arguments; POSITIVE CONTROL, the log holds the token-authenticated
#     /mirror/host calls (so the shim saw them), and none carries the token;
#   * REFUSALS, each changing nothing: a second install under the same compose
#     project from another directory; a ~/muster this script did not make (a
#     second fresh user with an INSTALL.md-style directory); and this
#     machine's muster-mirror settings written by someone else;
#   * JOIN (MUSTER_JOIN_URL, a third fresh user): refused over settings it did
#     not write, then with MUSTER_MIRROR_ADOPT=1 they are MERGED (a hand line
#     kept, owned lines once), the machine connects and this-host passes;
#   * a crash-looping muster-mirror (a setting it rejects) is named with its
#     own reason line, and the run exits non-zero without waiting 30s.
set -euo pipefail

[ $# -eq 2 ] || { echo "usage: $0 <dist-dir> <image-repo>" >&2; exit 2; }
[ "${CI:-}" = true ] || { echo "install-sh: CI only (it creates users and services); CI=true is not set" >&2; exit 2; }
DIST="$(cd "$1" && pwd)"; IMAGE="$2"
[ -f "$DIST/install.sh" ] || { echo "install-sh: no $DIST/install.sh" >&2; exit 2; }
docker image inspect "$IMAGE:0.0.0" >/dev/null || { echo "install-sh: no image $IMAGE:0.0.0" >&2; exit 2; }

HTTP_PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')"
(cd "$DIST" && exec python3 -m http.server "$HTTP_PORT" --bind 127.0.0.1 >/dev/null 2>&1) &
http_pid=$!
REL="http://127.0.0.1:$HTTP_PORT"
for _ in $(seq 20); do curl -fsS -o /dev/null "$REL/checksums.txt" && break; sleep 0.5; done

fresh_user() {
  local u="$1"
  sudo useradd -m -s /bin/bash "$u"
  sudo usermod -aG docker "$u"
  sudo loginctl enable-linger "$u"
  local uid; uid="$(id -u "$u")"
  # systemd's own socket, not the D-Bus one: `systemctl --user` talks to the
  # manager over $XDG_RUNTIME_DIR/systemd/private, and the runner has no
  # D-Bus user session (on the runner /run/user/<uid>/bus did not appear in 30s).
  # sudo: the runtime dir is the user's own, mode 0700.
  # DO_NOT_TRACK=1 in the user MANAGER's environment, which every unit it
  # starts inherits (EnvironmentFile only adds to it): the muster-mirror
  # service this test installs sends no usage ping (docs/usage-ping.md). The
  # runner's own env never reaches a user unit. Checked below on its log.
  for _ in $(seq 60); do
    sudo test -S "/run/user/$uid/systemd/private" && { as "$u" 'systemctl --user set-environment DO_NOT_TRACK=1'; return; }
    sleep 1
  done
  echo "install-sh: $u's user manager did not start: $(sudo ls -la "/run/user/$uid" 2>&1); $(systemctl status "user@$uid.service" --no-pager 2>&1 | head -5)" >&2; return 1
}
# as <user> <command>: a login-like shell of that user with its user manager.
as() {
  local u="$1"; shift
  local uid; uid="$(id -u "$u")"
  # `sudo … env` resets the environment, so the workflow's DO_NOT_TRACK is
  # passed on by hand: the compose stack install.sh starts forwards it to
  # muster (deploy/docker-compose.yml), which then sends no usage ping.
  sudo -u "$u" -H env XDG_RUNTIME_DIR="/run/user/$uid" DO_NOT_TRACK=1 \
    MUSTER_RELEASE_BASE="$REL" MUSTER_IMAGE="$IMAGE" PATH="/usr/local/bin:/usr/bin:/bin" \
    bash -c "cd ~ && $*"
}
U=muster-install-test; U2=muster-install-other
cleanup() {
  as "$U" 'docker compose -f ~/muster/docker-compose.yml -p muster down -v --remove-orphans' >/dev/null 2>&1 || true
  kill "$http_pid" 2>/dev/null || true
}
trap cleanup EXIT
fail() { echo "FAIL: $1"; as "$U" 'systemctl --user status muster-mirror.service --no-pager; journalctl --user -u muster-mirror.service -n 30 --no-pager' 2>&1 || true; exit 1; }
one_liner() { as "$1" "curl -fsSL $REL/install.sh | ${2:-} sh"; }

fresh_user "$U"
as "$U" 'tmux new-session -d -s install-test-session "sleep 3600"'

# --- the first run --------------------------------------------------------------
start=$(date +%s)
one_liner "$U" > /tmp/install-1.log 2>&1 || { cat /tmp/install-1.log; fail "the first run exited non-zero"; }
cat /tmp/install-1.log
echo "install-sh: the first run took $(( $(date +%s) - start ))s"
[ "$(as "$U" 'systemctl --user is-active muster-mirror.service')" = active ] || fail "muster-mirror.service is not active"
curl -fsS http://127.0.0.1:8105/health | grep -q '"status":"ok"' || fail "nothing answers on the compose file's port 8105"
tok="$(as "$U" 'cat ~/.config/muster-mirror/token')"
curl -fsS -H "Authorization: Bearer $tok" http://127.0.0.1:8105/mirror/host | grep -q '"online":true' || fail "this machine's mirror is not connected"
grep -q 'PASS  this-host' /tmp/install-1.log || fail "the doctor did not PASS this-host"
grep -q 'PASS  sign-in' /tmp/install-1.log || fail "the doctor did not PASS sign-in"
pw1="$(as "$U" 'docker compose -f ~/muster/docker-compose.yml -p muster exec -T muster /muster-server show-secret ui-password')"
grep -qF -- "$pw1" /tmp/install-1.log || fail "the first run did not print the sign-in password"
echo "ok   first run: exit 0, doctor passed, muster-mirror.service active and connected, password shown"
# The one binary (docs/design/three-components.md, PR 3): muster-mirror is a
# symlink to muster, and the unit runs `muster host` — the process the unit
# started is muster with argv[1] host.
[ "$(as "$U" 'readlink ~/.local/bin/muster-mirror')" = muster ] || fail "~/.local/bin/muster-mirror is not a symlink to muster"
exec_start() { as "$1" 'sed -n "s/^ExecStart=//p" ~/.config/systemd/user/muster-mirror.service'; }
[ "$(exec_start "$U")" = "/home/$U/.local/bin/muster host" ] || fail "the unit's ExecStart is '$(exec_start "$U")', want ~/.local/bin/muster host"
main_cmdline() { local p; p="$(as "$1" 'systemctl --user show -p MainPID --value muster-mirror.service')"; [ -n "$p" ] && [ "$p" != 0 ] && sudo cat "/proc/$p/cmdline" | tr '\0' ' '; }
[ "$(main_cmdline "$U")" = "/home/$U/.local/bin/muster host " ] || fail "the service's process is '$(main_cmdline "$U")', want muster host"
as "$U" '~/.local/bin/muster-mirror -version' | grep -q '^muster-mirror 0\.0\.0 ' || fail "muster-mirror -version (the symlink) is not the host role at 0.0.0"
echo "ok   one binary: muster-mirror is a symlink to muster; the service runs \`muster host\`"
# Neither the server nor the mirror this test started sends a usage ping:
# each says so in its own log (the line its own decision prints).
# 🔴 CAPTURED, THEN GREPPED: under pipefail, `logs | grep -q` fails whenever
# grep exits on its first match while the log is still being written (SIGPIPE,
# rc 141), so a server that IS off read as "not off" (CI, the first run).
slog="$(as "$U" 'docker compose -f ~/muster/docker-compose.yml -p muster logs --no-color muster' 2>&1)" ||
  fail "could not read the installed server's log"
grep -qF 'usage ping: OFF (DO_NOT_TRACK is set)' <<<"$slog" ||
  fail "the installed server's usage ping is not OFF by DO_NOT_TRACK: $(grep -F 'usage ping' <<<"$slog" || echo 'no usage ping line')"
# The mirror's: its own startup line, and the process environment that
# decided it (a user unit gets the user manager's environment).
mlog="$(as "$U" 'journalctl --user -u muster-mirror.service --no-pager' 2>&1)" || true
grep -qF 'usage ping OFF (DO_NOT_TRACK is set)' <<<"$mlog" ||
  fail "the installed muster-mirror's usage ping is not OFF by DO_NOT_TRACK: $(grep -F 'usage ping' <<<"$mlog" || echo 'no usage ping line in its journal')"
mpid="$(as "$U" 'systemctl --user show -p MainPID --value muster-mirror.service')"
menv=""
[ -n "$mpid" ] && [ "$mpid" != 0 ] && menv="$(sudo cat "/proc/$mpid/environ" | tr '\0' '\n')"
grep -qx 'DO_NOT_TRACK=1' <<<"$menv" ||
  fail "the installed muster-mirror (pid ${mpid:-none}) does not run with DO_NOT_TRACK=1"
echo "ok   usage ping: the installed server and muster-mirror each log OFF (DO_NOT_TRACK is set)"
# The CLI works with no flags and nothing exported: install.sh wrote its
# ~/.muster/muster.env (mode 600) for this hub.
[ "$(as "$U" 'stat -c %a ~/.muster/muster.env')" = 600 ] || fail "~/.muster/muster.env is missing or not mode 600"
as "$U" 'env -u MUSTER_API_URL -u MUSTER_TOKEN -u MUSTER_HOOK_TOKEN ~/.local/bin/muster whoami' >/dev/null || fail "\`muster whoami\` does not work after the install"
cli1="$(as "$U" 'cat ~/.muster/muster.env')"
echo "ok   the muster CLI is configured: whoami answers, its settings file is mode 600"

# --- the second run: idempotent --------------------------------------------------
as "$U" 'echo MUSTER_MIRROR_INTERACTIVE=0 >> ~/.config/muster-mirror/env'
# curl's argv, logged by a shim first on the install's PATH.
shim=/tmp/install-curl-shim; argv=/tmp/install-curl-argv.log
mkdir -p "$shim"; : > "$argv"; chmod 666 "$argv"
printf '#!/bin/sh\nprintf "%%s\\n" "$*" >> %s\nexec %s "$@"\n' "$argv" "$(command -v curl)" > "$shim/curl"; chmod 755 "$shim/curl"
one_liner "$U" "PATH=$shim:\$PATH" > /tmp/install-2.log 2>&1 || { cat /tmp/install-2.log; fail "the second run exited non-zero"; }
pw2="$(as "$U" 'docker compose -f ~/muster/docker-compose.yml -p muster exec -T muster /muster-server show-secret ui-password')"
[ "$pw1" = "$pw2" ] || fail "the second run changed the sign-in password"
[ "$(as "$U" 'cat ~/.config/muster-mirror/token')" = "$tok" ] || fail "the second run replaced the mirror token"
as "$U" 'grep -qx MUSTER_MIRROR_INTERACTIVE=0 ~/.config/muster-mirror/env' || fail "the second run dropped a hand-added settings line"
[ "$(as "$U" 'grep -c ^MUSTER_MIRROR_URL= ~/.config/muster-mirror/env')" = 1 ] || fail "the second run duplicated a line it owns"
if grep -q 'minted' /tmp/install-2.log; then fail "the second run minted a token"; fi
[ "$(as "$U" 'cat ~/.muster/muster.env')" = "$cli1" ] || fail "the second run changed ~/.muster/muster.env"
echo "ok   second run: exit 0, same password, same token, the hand-added line kept"
calls="$(grep -c '/mirror/host' "$argv" || true)"
[ "$calls" -ge 2 ] || fail "positive control: the curl shim logged $calls /mirror/host call(s), want the token check and the connect wait"
if grep -qF -- "$tok" "$argv"; then fail "the mirror token is on curl's command line: $(grep -F -- "$tok" "$argv" | head -1 | sed "s/$tok/<token>/")"; fi
echo "ok   the mirror token is never in curl's argv ($calls token-authenticated calls logged, none carries it)"

# --- an upgrade from the TWO-BINARY layout ----------------------------------------
# What a host installed before the one binary has: release OLD_RELEASE's own
# muster-mirror program (downloaded, checked against that release's
# checksums.txt) as ~/.local/bin/muster-mirror, and a unit whose ExecStart runs
# it. A re-run must swap in the symlink, rewrite ExecStart to `muster host`,
# restart it and connect, keeping every settings line and the token.
OLD_RELEASE=0.310.0
old="$(mktemp -d)"; chmod 755 "$old"
curl -fsSL -o "$old/checksums.txt" "https://github.com/ZacxDev/muster/releases/download/v$OLD_RELEASE/checksums.txt"
curl -fsSL -o "$old/muster-mirror_linux_amd64.tar.gz" "https://github.com/ZacxDev/muster/releases/download/v$OLD_RELEASE/muster-mirror_linux_amd64.tar.gz"
(cd "$old" && sha256sum --check --ignore-missing --quiet checksums.txt) || fail "release $OLD_RELEASE's muster-mirror archive does not match its checksums.txt"
tar -xzf "$old/muster-mirror_linux_amd64.tar.gz" -C "$old" muster-mirror && chmod 755 "$old/muster-mirror"
as "$U" "cp --remove-destination $old/muster-mirror ~/.local/bin/muster-mirror &&
  sed -i 's#^ExecStart=.*#ExecStart=/home/$U/.local/bin/muster-mirror#' ~/.config/systemd/user/muster-mirror.service &&
  systemctl --user daemon-reload && systemctl --user restart muster-mirror.service"
as "$U" 'test -f ~/.local/bin/muster-mirror && ! test -L ~/.local/bin/muster-mirror' || fail "could not set up the two-binary layout"
[ "$(main_cmdline "$U")" = "/home/$U/.local/bin/muster-mirror " ] || fail "the old layout's service runs '$(main_cmdline "$U")', want ~/.local/bin/muster-mirror"
as "$U" '~/.local/bin/muster-mirror -version' | grep -q "^muster-mirror $OLD_RELEASE" || fail "the old layout's muster-mirror is not release $OLD_RELEASE's"
one_liner "$U" > /tmp/install-up.log 2>&1 || { cat /tmp/install-up.log; fail "the upgrade from two binaries exited non-zero"; }
[ "$(as "$U" 'readlink ~/.local/bin/muster-mirror')" = muster ] || fail "after the upgrade ~/.local/bin/muster-mirror is not a symlink to muster"
[ "$(exec_start "$U")" = "/home/$U/.local/bin/muster host" ] || fail "after the upgrade ExecStart is '$(exec_start "$U")'"
[ "$(as "$U" 'systemctl --user is-active muster-mirror.service')" = active ] || fail "after the upgrade muster-mirror.service is not active"
[ "$(main_cmdline "$U")" = "/home/$U/.local/bin/muster host " ] || fail "after the upgrade the service runs '$(main_cmdline "$U")', want muster host"
curl -fsS -H "Authorization: Bearer $tok" http://127.0.0.1:8105/mirror/host | grep -q '"online":true' || fail "after the upgrade this machine is not connected"
[ "$(as "$U" 'cat ~/.config/muster-mirror/token')" = "$tok" ] || fail "the upgrade replaced the mirror token"
as "$U" 'grep -qx MUSTER_MIRROR_INTERACTIVE=0 ~/.config/muster-mirror/env' || fail "the upgrade dropped a hand-added settings line"
grep -q 'PASS  this-host' /tmp/install-up.log || fail "after the upgrade the doctor did not PASS this-host"
echo "ok   upgrade from two binaries (release $OLD_RELEASE's muster-mirror): the symlink, ExecStart=muster host, restarted, connected, settings and token kept"

# --- refusals, each changing nothing ----------------------------------------------
# The containers by id, name and state: a recreated or restarted one differs.
# (Not .Status, whose "Exited (0) 4 seconds ago" changes by itself.)
before="$(docker ps -a --format '{{.ID}} {{.Names}} {{.State}} {{.CreatedAt}}' | sort)"
if one_liner "$U" 'MUSTER_DIR=$HOME/elsewhere' > /tmp/install-3.log 2>&1; then fail "a second install under the same project was NOT refused"; fi
grep -q 'compose project named muster already runs from' /tmp/install-3.log || { cat /tmp/install-3.log; fail "the same-project refusal does not say why"; }
as "$U" 'test ! -e ~/elsewhere' || fail "the refused run created ~/elsewhere"
echo "ok   refused: a second install under the same compose project, nothing created"

fresh_user "$U2"
as "$U2" 'mkdir -p ~/muster && printf "services: {}\n" > ~/muster/docker-compose.yml'
if one_liner "$U2" 'MUSTER_PROJECT=other' > /tmp/install-4.log 2>&1; then fail "a ~/muster this script did not make was NOT refused"; fi
grep -q 'did not install' /tmp/install-4.log || { cat /tmp/install-4.log; fail "the foreign-directory refusal does not say why"; }
as "$U2" 'rm -rf ~/muster && mkdir -p ~/.config/muster-mirror && echo MUSTER_MIRROR_URL=https://elsewhere.example > ~/.config/muster-mirror/env'
if one_liner "$U2" 'MUSTER_PROJECT=other' > /tmp/install-5.log 2>&1; then fail "muster-mirror settings someone else wrote were NOT refused"; fi
grep -q 'already set up' /tmp/install-5.log || { cat /tmp/install-5.log; fail "the foreign-mirror refusal does not say why"; }
as "$U2" 'test ! -e ~/muster' || fail "the refused run created ~/muster"
[ "$(docker ps -a --format '{{.ID}} {{.Names}} {{.State}} {{.CreatedAt}}' | sort)" = "$before" ] ||
  fail "a refused run changed the containers"
echo "ok   refused: a ~/muster and muster-mirror settings it did not make, nothing changed"

# --- joining: another machine's muster-mirror (a fresh user) --------------------
# MUSTER_JOIN_URL: no stack, the hub's release, the token minted on the hub.
# Its muster-mirror settings were written by someone else (an earlier
# INSTALL.md): refused until MUSTER_MIRROR_ADOPT=1, then MERGED, the hand line kept.
U3=muster-install-join
fresh_user "$U3"
as "$U3" 'tmux new-session -d -s join-session "sleep 3600"'
jtok="$(as "$U" 'docker compose -f ~/muster/docker-compose.yml -p muster exec -T muster /muster-server mirror token create joiner')"
[ -n "$jtok" ] || fail "could not mint the joining machine's token"
printf '%s\n' "$jtok" | as "$U3" 'mkdir -p ~/.config/muster-mirror && chmod 700 ~/.config/muster-mirror && umask 077 && cat > ~/.config/muster-mirror/token'
as "$U3" 'printf "MUSTER_MIRROR_URL=https://old-hub.example\nMUSTER_MIRROR_INTERACTIVE=0\nMY_HAND_ADDED_LINE=kept\n" > ~/.config/muster-mirror/env'
join="MUSTER_JOIN_URL=http://localhost:8105 MUSTER_MIRROR_HOST=joiner MUSTER_MIRROR_INTERACTIVE=1"
if one_liner "$U3" "$join" > /tmp/install-6.log 2>&1; then cat /tmp/install-6.log; fail "joining over settings it did not write was NOT refused"; fi
grep -q 'MUSTER_MIRROR_ADOPT=1' /tmp/install-6.log || { cat /tmp/install-6.log; fail "the refusal does not say how to allow it"; }
as "$U3" 'grep -qx MUSTER_MIRROR_URL=https://old-hub.example ~/.config/muster-mirror/env' || fail "the refused join changed the settings"
one_liner "$U3" "$join MUSTER_MIRROR_ADOPT=1" > /tmp/install-7.log 2>&1 || { cat /tmp/install-7.log; fail "the join exited non-zero"; }
cat /tmp/install-7.log
[ "$(as "$U3" 'systemctl --user is-active muster-mirror.service')" = active ] || fail "the joining machine's muster-mirror.service is not active"
curl -fsS -H "Authorization: Bearer $jtok" http://127.0.0.1:8105/mirror/host | grep -q '"online":true' || fail "the joining machine is not connected"
grep -q 'PASS  this-host' /tmp/install-7.log || fail "the joining machine's doctor did not PASS this-host"
for want in MY_HAND_ADDED_LINE=kept MUSTER_MIRROR_INTERACTIVE=1 MUSTER_MIRROR_URL=http://localhost:8105; do
  [ "$(as "$U3" "grep -cx '$want' ~/.config/muster-mirror/env")" = 1 ] || fail "after the join the settings do not hold $want exactly once"
done
if as "$U3" 'grep -q old-hub ~/.config/muster-mirror/env'; then fail "the join kept the old hub's URL"; fi
echo "ok   joined: refused unasked, then merged (the hand line kept), connected, this-host passed"

# --- a crash-looping muster-mirror is named, with its own reason ------------------
# A setting muster-mirror rejects makes it exit at start; systemd restarts it
# and it reads `activating`. The installer must say so, with the line
# muster-mirror printed, and exit non-zero — not wait out its 30 seconds.
journal_lines="$(as "$U3" 'journalctl --user -u muster-mirror.service -o cat --no-pager 2>/dev/null; journalctl --user-unit muster-mirror.service -o cat --no-pager 2>/dev/null' | grep -c . || true)"
as "$U3" 'echo MUSTER_MIRROR_AGENT_SPAWN_SKIP_PERMISSIONS=maybe >> ~/.config/muster-mirror/env'
start=$(date +%s)
if one_liner "$U3" "$join" > /tmp/install-8.log 2>&1; then cat /tmp/install-8.log; fail "a crash-looping muster-mirror exited 0"; fi
took=$(( $(date +%s) - start ))
cat /tmp/install-8.log
grep -q 'exits as it starts' /tmp/install-8.log || fail "the crash loop was not named"
if grep -q 'has not connected after 30s' /tmp/install-8.log; then fail "it waited out 30s on a crash loop (${took}s)"; fi
if [ "$journal_lines" -gt 0 ]; then
  grep -q 'muster-mirror: MUSTER_MIRROR_AGENT_SPAWN_SKIP_PERMISSIONS="maybe" is not a bool' /tmp/install-8.log ||
    fail "the crash loop's reason line was not printed (the journal holds $journal_lines line(s) for the unit)"
  echo "ok   crash loop: named with muster-mirror's own reason line, in ${took}s"
else
  echo "SKIP crash-loop reason line: this runner keeps no journal for user units (positive control found 0 lines); named in ${took}s"
fi
as "$U3" 'systemctl --user disable --now muster-mirror.service' >/dev/null 2>&1 || true

# --- an OLDER install.sh joining this hub (the legacy archive) -------------------
# Release OLD_RELEASE's own install.sh (checked against its checksums.txt),
# joining: it asks the hub for its release (0.0.0, served here) and downloads
# muster-mirror_<os>_<arch>.tar.gz, which now holds the one binary under the
# old name. It must install, run as muster-mirror (the host role, by argv[0])
# and connect.
U4=muster-install-oldjoin
fresh_user "$U4"
curl -fsSL -o "$old/install.sh" "https://github.com/ZacxDev/muster/releases/download/v$OLD_RELEASE/install.sh"
(cd "$old" && sha256sum --check --ignore-missing --quiet checksums.txt) || fail "release $OLD_RELEASE's install.sh does not match its checksums.txt"
chmod 644 "$old/install.sh"
otok="$(as "$U" 'docker compose -f ~/muster/docker-compose.yml -p muster exec -T muster /muster-server mirror token create oldjoiner')"
[ -n "$otok" ] || fail "could not mint the old installer's token"
printf '%s\n' "$otok" | as "$U4" 'mkdir -p ~/.config/muster-mirror && chmod 700 ~/.config/muster-mirror && umask 077 && cat > ~/.config/muster-mirror/token'
as "$U4" "MUSTER_JOIN_URL=http://localhost:8105 MUSTER_MIRROR_HOST=oldjoiner sh $old/install.sh" > /tmp/install-9.log 2>&1 ||
  { cat /tmp/install-9.log; fail "release $OLD_RELEASE's install.sh, joining this hub, exited non-zero"; }
[ "$(as "$U4" 'systemctl --user is-active muster-mirror.service')" = active ] || fail "the old installer's muster-mirror.service is not active"
[ "$(main_cmdline "$U4")" = "/home/$U4/.local/bin/muster-mirror " ] || fail "the old installer's service runs '$(main_cmdline "$U4")'"
as "$U4" '~/.local/bin/muster-mirror -version' | grep -q '^muster-mirror 0\.0\.0 ' || fail "the legacy archive's muster-mirror is not the one binary at 0.0.0"
curl -fsS -H "Authorization: Bearer $otok" http://127.0.0.1:8105/mirror/host | grep -q '"online":true' || fail "the old installer's machine is not connected"
as "$U4" 'systemctl --user disable --now muster-mirror.service' >/dev/null 2>&1 || true
echo "ok   release $OLD_RELEASE's install.sh joins this hub: the legacy archive's one binary runs as muster-mirror and connects"

# --- joining FROM THE BROWSER (docs/design/three-components.md, PR 4) -----------
# No token on the machine: install.sh runs `muster host join`, which prints a
# code and waits. The shared hook token cannot approve it (401, nothing
# minted); the hub's operator, signed in with the password, approves the code
# on Account → Hosts under another name; the token arrives, the service runs
# under the approved name, and it connects.
U5=muster-install-browserjoin
fresh_user "$U5"
as "$U5" 'tmux new-session -d -s browser-join-session "sleep 3600"'
one_liner "$U5" "MUSTER_JOIN_URL=http://localhost:8105 MUSTER_MIRROR_HOST=proposed MUSTER_MIRROR_INTERACTIVE=0" > /tmp/install-10.log 2>&1 &
jpid=$!
code=""
for _ in $(seq 120); do
  code="$(grep -Eo '\b[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}\b' /tmp/install-10.log | head -n 1 || true)"
  [ -n "$code" ] && break
  kill -0 "$jpid" 2>/dev/null || break
  sleep 1
done
[ -n "$code" ] || { cat /tmp/install-10.log; fail "the joining install.sh printed no code"; }
grep -qF 'http://localhost:8105/account/hosts' /tmp/install-10.log || { cat /tmp/install-10.log; fail "the joining install.sh did not say where to approve"; }
secrets="$(mktemp -d)"; chmod 700 "$secrets"
# No trailing newline: curl's --data-urlencode name@file sends the file's
# bytes as they are, so show-secret's newline would be sent as %0A and the
# sign-in refused (401) as a wrong password.
as "$U" 'docker compose -f ~/muster/docker-compose.yml -p muster exec -T muster /muster-server show-secret ui-password' | tr -d '\n' > "$secrets/pw"
[ -s "$secrets/pw" ] || fail "could not read the operator's sign-in password"
as "$U" 'docker compose -f ~/muster/docker-compose.yml -p muster exec -T muster /muster-server show-secret hook-token' |
  sed 's/^/Authorization: Bearer /' > "$secrets/hook"
approve() { curl -s -o "$secrets/approve.html" -w '%{http_code}' -H 'Origin: http://localhost:8105' "$@" \
  --data-urlencode "code=$code" --data-urlencode "host=browser-joiner" http://localhost:8105/account/hosts/add/approve; }
rc="$(approve -H @"$secrets/hook")"
[ "$rc" = 401 ] || fail "the hook token's approval answered $rc, want 401"
curl -fsS -o /dev/null -c "$secrets/jar" -H 'Origin: http://localhost:8105' --data-urlencode "password@$secrets/pw" http://localhost:8105/login ||
  fail "the operator could not sign in"
rc="$(approve -b "$secrets/jar")"
[ "$rc" = 200 ] || { cat "$secrets/approve.html"; fail "the operator's approval answered $rc, want 200"; }
wait "$jpid" || { cat /tmp/install-10.log; fail "the browser join's install.sh exited non-zero"; }
cat /tmp/install-10.log
rm -rf "$secrets"
[ "$(as "$U5" 'systemctl --user is-active muster-mirror.service')" = active ] || fail "the browser-joined machine's muster-mirror.service is not active"
[ "$(as "$U5" "grep -cx 'MUSTER_MIRROR_HOST=browser-joiner' ~/.config/muster-mirror/env")" = 1 ] || fail "the settings do not name the approved host"
[ "$(as "$U5" 'stat -c %a ~/.config/muster-mirror/token')" = 600 ] || fail "the joined token file is not mode 600"
btok="$(as "$U5" 'cat ~/.config/muster-mirror/token')"
curl -fsS -H "Authorization: Bearer $btok" http://127.0.0.1:8105/mirror/host | grep -q '"online":true' || fail "the browser-joined machine is not connected"
grep -q 'PASS  this-host' /tmp/install-10.log || fail "the browser-joined machine's doctor did not PASS this-host"
as "$U5" 'systemctl --user disable --now muster-mirror.service' >/dev/null 2>&1 || true
echo "ok   joined from the browser: the hook token refused, the operator's approval delivered the token, connected as the approved name"
echo "install-sh: PASS"
