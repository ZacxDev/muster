#!/usr/bin/env bash
# deploy/install.sh's cli_env() and finish_notes(), alone (no network, Docker
# or systemd):
#
#   tests/install-cli-env-test.sh [install.sh]        (CI: release-dry-run)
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
#   * finish_notes: when a NEW login shell (PATH from the profile alone, a
#     fake one here) does not find the CLI, the full path and the exact
#     PATH line — whatever the caller's PATH holds (CONTROL: none when the
#     login shell finds it); with no systemd it points at the doctor's mirror-service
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
# A login shell, `"$SHELL" -lc CMD`, as a real one behaves: PATH from its
# profile alone (here ~/.profile-path's one directory), never the caller's.
cat > "$tmp/login-shell" <<'F'
#!/bin/sh
PATH=/usr/bin:/bin
[ -f "$HOME/.profile-path" ] && { read -r d < "$HOME/.profile-path"; PATH="$d:$PATH"; }
export PATH
[ "$1" = -lc ] && shift
exec /bin/sh -c "$1"
F
chmod +x "$tmp/login-shell"
fresh; mkdir -p "$H/.local/bin"; printf '#!/bin/sh\n' > "$H/.local/bin/muster"; chmod +x "$H/.local/bin/muster"
notes() { # <PATH> <service> [sd_booted]
  env -i HOME="$H" PATH="$1" SHELL="$tmp/login-shell" BIN="$H/.local/bin" CFG="$H/.config/muster-mirror" service="$2" sd_booted="${3:-}" \
    /bin/sh -c ". '$tmp/lib.sh'; finish_notes" > "$tmp/out" 2>&1
}
# The caller's PATH HAS the directory; a new login shell (no profile line) does not.
notes "$H/.local/bin:/usr/bin:/bin" systemd
check "PATH: a new login shell does not find the CLI: the full path, and the exact line to add" \
  'grep -q "NOTE: a new login shell does not find $H/.local/bin/muster: run it as $H/.local/bin/muster for now" "$tmp/out" &&
   grep -qxF "muster-install:     export PATH=\"$H/.local/bin:\$PATH\"" "$tmp/out"'
echo "$H/.local/bin" > "$H/.profile-path"
notes "/usr/bin:/bin" systemd
check "CONTROL, a new login shell finds it (the caller's PATH does not matter), a service runs muster-mirror: no note at all" '[ ! -s "$tmp/out" ]'
notes "/usr/bin:$H/.local/bin:/bin" none
check "no systemd: it points at the doctor's mirror-service fix line, and this-host as the proof" \
  'grep -q "the doctor.s \`mirror-service\` fix line above" "$tmp/out" && grep -q "doctor\` (this-host)" "$tmp/out"'
check "no systemd: it never spells the by-hand command (the doctor's fix line is its one source)" '! grep -q "tmux new" "$tmp/out"'
notes "/usr/bin:$H/.local/bin:/bin" none 1
check "systemd booted, no user session: it says how to get one, not the by-hand command" \
  'grep -q "no systemd user session" "$tmp/out" && grep -q "enable-linger" "$tmp/out" && ! grep -q "fix line" "$tmp/out"'
exit "$fail"
