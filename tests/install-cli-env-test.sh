#!/usr/bin/env bash
# deploy/install.sh's cli_env() and finish_notes(), alone (no network, Docker
# or systemd):
#
#   tests/install-cli-env-test.sh [install.sh]        (CI: test, shard 0, "release tooling")
#
# The argument defaults to deploy/install.sh (point it at an older copy to see
# the cases red: `git show <base>:deploy/install.sh > /tmp/old.sh`).
#
#   * a fresh HOME: ~/.muster (mode 700) and muster.env (mode 600) holding
#     exactly MUSTER_API_URL=<hub> and MUSTER_TOKEN=<hook token>, the token
#     never printed;
#   * an existing muster.env — this script's from an earlier run, or anyone
#     else's — is left byte-identical, its and its directory's modes untouched;
#     the two lines to set are printed, the token as the command that shows it
#     (never its value);
#   * no hook token: nothing written;
#   * finish_notes: when a NEW login shell does not find the CLI, the full
#     path, the exact PATH line, and the file THAT shell reads (~/.zprofile for
#     zsh; ~/.bash_profile when it exists, else ~/.profile) — whatever the
#     caller's PATH holds. The fake login shells read only the files a real
#     one reads and print a motd first (CONTROLS: none when the login shell
#     finds it); with no systemd it points at the doctor's mirror-service
#     fix line (the by-hand command's one source) and never spells the
#     command; with systemd but no user session it says how to get one.
set -uo pipefail

ROOT="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
INSTALL="${1:-$ROOT/deploy/install.sh}"
[ -f "$INSTALL" ] || { echo "harness: no $INSTALL" >&2; exit 2; }
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
# install.sh with its last line (`main "$@"`) dropped, so its functions can be called alone.
sed '$d' "$INSTALL" > "$tmp/lib.sh"
for f in cli_env finish_notes; do
  grep -q "^$f() {" "$tmp/lib.sh" || { echo "harness: no $f() in $INSTALL"; exit 2; }
done

HUB=http://localhost:8105
TOK=hook-token-for-the-test-not-a-real-secret
SHOW="docker compose -f /srv/muster/docker-compose.yml -p muster exec -T muster /muster-server show-secret hook-token"
H="$tmp/home"; ENV="$H/.muster/muster.env"
fresh() { rm -rf "$H"; mkdir -p "$H"; }
# run [token]: cli_env "$HUB" <token> "$SHOW" in a fresh shell.
run() {
  env HOME="$H" PATH="$PATH" TOK="${1-$TOK}" SHOW="$SHOW" \
    sh -c ". '$tmp/lib.sh'; cli_env '$HUB' \"\$TOK\" \"\$SHOW\"" > "$tmp/out" 2>&1 </dev/null
}
mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }
fail=0
check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1: output [$(cat "$tmp/out")] file [$(cat "$ENV" 2>/dev/null)]"; fail=1; fi; }

# --- a fresh HOME -------------------------------------------------------------
fresh; run
check "fresh: muster.env holds exactly the hub's URL and the hook token" \
  '[ "$(cat "$ENV")" = "$(printf "MUSTER_API_URL=%s\nMUSTER_TOKEN=%s" "$HUB" "$TOK")" ]'
check "fresh: ~/.muster is mode 700" '[ "$(mode "$H/.muster")" = 700 ]'
check "fresh: muster.env is mode 600" '[ "$(mode "$ENV")" = 600 ]'
check "fresh: it says what it wrote and which credential it is" 'grep -q "wrote $ENV (mode 600).*machine user.*/account/tokens" "$tmp/out"'
check "fresh: the token is not printed" '! grep -qF "$TOK" "$tmp/out"'
check "fresh: no temporary file left behind" '[ "$(ls -A "$H/.muster")" = muster.env ]'

# --- an existing file: never changed --------------------------------------------
cp "$ENV" "$tmp/before"; run
check "run again: byte-identical" 'cmp -s "$tmp/before" "$ENV"'
for c in "another server|MUSTER_API_URL=https://muster.example.test\nMUSTER_TOKEN=mst_theirs\n" \
         "this hub's URL, no token|# mine\nMUSTER_API_URL=http://localhost:8105" \
         "a token with no URL|MUSTER_TOKEN=mst_theirs\n"; do
  why="${c%%|*}"
  fresh; mkdir -m 755 "$H/.muster"
  printf "${c#*|}" > "$ENV"; chmod 640 "$ENV"; cp "$ENV" "$tmp/before"
  run
  check "$why: byte-identical" 'cmp -s "$tmp/before" "$ENV"'
  check "$why: its mode untouched (640) and so is the directory's (755)" '[ "$(mode "$ENV")" = 640 ] && [ "$(mode "$H/.muster")" = 755 ]'
  check "$why: it prints the two lines to set, the token as the command that shows it" \
    'grep -q "kept $ENV as it is" "$tmp/out" && grep -qxF "muster-install:     MUSTER_API_URL=$HUB" "$tmp/out" &&
     grep -qxF "muster-install:     MUSTER_TOKEN=<this hub'"'"'s hook token: $SHOW>" "$tmp/out"'
  check "$why: the token value is never printed" '! grep -qF "$TOK" "$tmp/out"'
done

# --- no hook token -------------------------------------------------------------------
fresh; run ""
check "no hook token: nothing written" '[ ! -e "$ENV" ]'
check "no hook token: it says so" 'grep -q "could not read this hub.s hook token" "$tmp/out"'

# --- finish_notes ---------------------------------------------------------------------
# Login shells, `"$SHELL" -lc CMD`, as real ones behave: PATH from the
# profile files THAT shell reads at login and nothing else (never the
# caller's), and a profile that prints (a motd) on stdout first.
#   bash: the first of ~/.bash_profile, ~/.bash_login, ~/.profile;
#   zsh:  ~/.zprofile (a login zsh never reads ~/.zshrc for `-c`);
#   sh:   ~/.profile.
mkdir -p "$tmp/shells"
for sh_name in bash zsh sh; do
  cat > "$tmp/shells/$sh_name" <<F
#!/bin/sh
PATH=/usr/bin:/bin; export PATH
echo "Welcome to the test host (a motd a profile prints)"
case $sh_name in
  bash) for f in .bash_profile .bash_login .profile; do [ -e "\$HOME/\$f" ] && { . "\$HOME/\$f"; break; }; done ;;
  zsh) [ -e "\$HOME/.zprofile" ] && . "\$HOME/.zprofile" ;;
  sh) [ -e "\$HOME/.profile" ] && . "\$HOME/.profile" ;;
esac
[ "\$1" = -lc ] && shift
exec /bin/sh -c "\$1"
F
  chmod +x "$tmp/shells/$sh_name"
done
LINE='export PATH="$HOME/.local/bin:$PATH"'
# The caller's PATH: the tools install.sh uses (this machine's), never $H's bin.
SYSPATH="$PATH"
# notes <PATH> <service> [sd_booted] [shell]
# Under `set -eu`, as install.sh's main() runs it; SHELL only when a shell is
# named (empty: unset, as under cron, a systemd unit or `env -i`). The exit
# status goes to $tmp/rc. `unset SHELL` inside: bash as /bin/sh (NixOS) SETS
# SHELL from passwd when it starts without one; dash (Debian, Ubuntu: CI) does
# not, and that unset SHELL is what install.sh then meets.
notes() {
  env -i HOME="$H" PATH="$1" ${4:+SHELL="$tmp/shells/$4"} WANT_SHELL="${4:-}" BIN="$H/.local/bin" CFG="$H/.config/muster-mirror" service="$2" sd_booted="${3:-}" \
    /bin/sh -c "[ -n \"\$WANT_SHELL\" ] || unset SHELL; unset WANT_SHELL; set -eu; . '$tmp/lib.sh'; finish_notes" > "$tmp/out" 2>&1
  echo $? > "$tmp/rc"
}
cli() { fresh; mkdir -p "$H/.local/bin"; printf '#!/bin/sh\n' > "$H/.local/bin/muster"; chmod +x "$H/.local/bin/muster"; }
said() { # <profile shown as ~/…>: the NOTE, naming that file, and the exact line
  grep -q "NOTE: a new login shell does not find $H/.local/bin/muster: run it as $H/.local/bin/muster for now" "$tmp/out" &&
    grep -qF "add this line to $1 (the file your login shell reads)" "$tmp/out" &&
    grep -qxF "muster-install:     export PATH=\"$H/.local/bin:\$PATH\"" "$tmp/out"
}
# The caller's PATH HAS the directory each time; only the login shell decides.
for sh_name in bash zsh sh; do
  cli; notes "$H/.local/bin:$SYSPATH" systemd "" "$sh_name"
  want="~/.profile"; [ "$sh_name" = zsh ] && want="~/.zprofile"
  check "PATH, $sh_name, no profile line: the full path, the exact line, and $want" 'said "$want"'
done
cli; echo "$LINE" > "$H/.profile"; notes "$SYSPATH" systemd "" bash
check "CONTROL, bash reads ~/.profile (which prints a motd first): found, no note" '[ ! -s "$tmp/out" ]'
cli; echo "$LINE" > "$H/.profile"; echo "# mine" > "$H/.bash_profile"; notes "$SYSPATH" systemd "" bash
check "PATH, bash with a ~/.bash_profile: ~/.profile is not read, so the NOTE names ~/.bash_profile" 'said "~/.bash_profile"'
cli; echo "$LINE" > "$H/.zshrc"; notes "$SYSPATH" systemd "" zsh
check "PATH, zsh with the line in ~/.zshrc only: a login zsh does not read it, so the NOTE names ~/.zprofile" 'said "~/.zprofile"'
cli; echo "$LINE" > "$H/.zprofile"; notes "$SYSPATH" systemd "" zsh
check "CONTROL, zsh with the line in ~/.zprofile: found, no note" '[ ! -s "$tmp/out" ]'
# SHELL unset (cron, a systemd unit, `env -i`, many containers): never fatal.
# With no passwd entry to ask (a fake getent that knows nobody), /bin/sh.
mkdir -p "$tmp/nobody" "$tmp/passwd"
printf '#!/bin/sh\nexit 2\n' > "$tmp/nobody/getent"; chmod +x "$tmp/nobody/getent"
cli; notes "$tmp/nobody:$H/.local/bin:$SYSPATH" systemd
check "SHELL unset, no passwd entry: finish_notes exits 0 under set -eu" '[ "$(cat "$tmp/rc")" = 0 ]'
check "SHELL unset, no passwd entry: /bin/sh's login is probed, the NOTE names ~/.profile" 'said "~/.profile"'
# ...and this user's passwd shell when there is one: a zsh, so ~/.zprofile.
printf '#!/bin/sh\necho "tester:x:1000:1000::/home/tester:%s"\n' "$tmp/shells/zsh" > "$tmp/passwd/getent"; chmod +x "$tmp/passwd/getent"
cli; notes "$tmp/passwd:$H/.local/bin:$SYSPATH" systemd
check "SHELL unset, passwd says zsh: exits 0, and the NOTE names ~/.zprofile" '[ "$(cat "$tmp/rc")" = 0 ] && said "~/.zprofile"'
cli; echo "$LINE" > "$H/.zprofile"; notes "$tmp/passwd:$SYSPATH" systemd
check "CONTROL, SHELL unset, passwd says zsh, ~/.zprofile has the line: found, no note" '[ "$(cat "$tmp/rc")" = 0 ] && [ ! -s "$tmp/out" ]'
cli; echo "$LINE" > "$H/.profile"
notes "$H/.local/bin:$SYSPATH" none
check "no systemd: it points at the doctor's mirror-service fix line, and this-host as the proof" \
  'grep -q "the doctor.s \`mirror-service\` fix line above" "$tmp/out" && grep -q "doctor\` (this-host)" "$tmp/out"'
check "no systemd: it never spells the by-hand command (the doctor's fix line is its one source)" '! grep -q "tmux new" "$tmp/out"'
notes "$H/.local/bin:$SYSPATH" none 1
check "systemd booted, no user session: it says how to get one, not the by-hand command" \
  'grep -q "no systemd user session" "$tmp/out" && grep -q "enable-linger" "$tmp/out" && ! grep -q "fix line" "$tmp/out"'
exit "$fail"
