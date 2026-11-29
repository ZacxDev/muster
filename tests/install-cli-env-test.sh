#!/usr/bin/env bash
# deploy/install.sh's cli_env() and finish_notes(), alone, against a fake curl
# (no network, Docker or systemd):
#
#   tests/install-cli-env-test.sh [install.sh]        (CI: release-dry-run)
#
# The argument defaults to deploy/install.sh (point it at an older copy to see
# the cases red: `git show <base>:deploy/install.sh > /tmp/old.sh`).
#
#   * a fresh HOME: ~/.muster (mode 700) and muster.env (mode 600) holding
#     exactly MUSTER_API_URL=<hub> and MUSTER_TOKEN=<hook token>;
#   * run again: byte-identical, and the kept token was checked against the
#     hub through a header FILE — POSITIVE CONTROL, the fake curl logged the
#     /api/whoami call — with the token never in curl's argv;
#   * this hub's URL (any spelling the CLI reads) and no token: the token is
#     added, every other line kept (a last line with no newline included);
#   * this hub's URL and a token it refuses (401): the token is replaced, its
#     other spelling dropped, every other line kept;
#   * another server's file, or a token with no URL: left byte-identical, its
#     mode untouched, the hub never asked;
#   * no hook token: nothing written;
#   * finish_notes: the exact PATH line when the CLI's directory is not on
#     PATH (CONTROL: none when it is), and the exact tmux command for
#     muster-mirror when there is no service.
set -uo pipefail

ROOT="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
INSTALL="${1:-$ROOT/deploy/install.sh}"
[ -f "$INSTALL" ] || { echo "harness: no $INSTALL" >&2; exit 2; }
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin"
# The fake curl logs its argv and answers $FAKE_CODE for -w '%{http_code}'.
cat > "$tmp/bin/curl" <<'F'
#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_LOG"
for a in "$@"; do case "$a" in -H) hdr=1 ;; @*) [ -n "${hdr:-}" ] && cat "${a#@}" >> "$FAKE_HDRS"; hdr= ;; *) hdr= ;; esac; done
printf '%s' "${FAKE_CODE:-200}"
F
chmod +x "$tmp/bin/curl"
# install.sh with its last line (`main "$@"`) dropped, so its functions can be called alone.
sed '$d' "$INSTALL" > "$tmp/lib.sh"
for f in cli_env finish_notes; do
  grep -q "^$f() {" "$tmp/lib.sh" || { echo "harness: no $f() in $INSTALL"; exit 2; }
done

HUB=http://localhost:8105
TOK=hook-token-for-the-test-not-a-real-secret
H="$tmp/home"; ENV="$H/.muster/muster.env"
fresh() { rm -rf "$H"; mkdir -p "$H"; }
# run <code>: cli_env "$HUB" "$TOK" in a fresh shell, the hub answering <code>.
run() {
  : > "$tmp/log"; : > "$tmp/hdrs"
  env HOME="$H" PATH="$tmp/bin:$PATH" FAKE_LOG="$tmp/log" FAKE_HDRS="$tmp/hdrs" FAKE_CODE="${1:-200}" TOK="${2-$TOK}" \
    sh -c ". '$tmp/lib.sh'; cli_env '$HUB' \"\$TOK\"" > "$tmp/out" 2>&1 </dev/null
}
mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }
fail=0
check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1: output [$(cat "$tmp/out")] file [$(cat "$ENV" 2>/dev/null)] curl [$(tr '\n' ';' < "$tmp/log")]"; fail=1; fi; }

# --- a fresh HOME -------------------------------------------------------------
fresh; run
check "fresh: muster.env holds exactly the hub's URL and the hook token" \
  '[ "$(cat "$ENV")" = "$(printf "MUSTER_API_URL=%s\nMUSTER_TOKEN=%s" "$HUB" "$TOK")" ]'
check "fresh: ~/.muster is mode 700" '[ "$(mode "$H/.muster")" = 700 ]'
check "fresh: muster.env is mode 600" '[ "$(mode "$ENV")" = 600 ]'
check "fresh: it says what it wrote and which credential it is" 'grep -q "wrote $ENV (mode 600).*machine user.*/account/tokens" "$tmp/out"'
check "fresh: the token is not printed" '! grep -qF "$TOK" "$tmp/out"'

# --- run again: unchanged --------------------------------------------------------
cp "$ENV" "$tmp/before"; run 200
check "again: byte-identical" 'cmp -s "$tmp/before" "$ENV"'
check "again: it says it kept the file" 'grep -q "kept $ENV" "$tmp/out"'
check "POSITIVE CONTROL, again: the kept token was checked on /api/whoami through a header file" \
  'grep -q "/api/whoami" "$tmp/log" && grep -qxF "Authorization: Bearer $TOK" "$tmp/hdrs"'
check "again: the token is never in curl's argv" '! grep -qF "$TOK" "$tmp/log"'
check "again: no header file left behind" '[ -z "$(ls -A "$H/.muster" | grep -v "^muster.env$")" ]'

# --- this hub's URL, no token: the token is added -------------------------------
fresh; mkdir -m 700 "$H/.muster"
printf '# mine\nexport MUSTER_API_URL="%s/"\nMUSTER_AGENT_CREATE_TOKEN=keep-me' "$HUB" > "$ENV"; chmod 644 "$ENV"
run
check "URL only: the token is added and every other line kept (no newline at the end of the old last line)" \
  '[ "$(cat "$ENV")" = "$(printf "# mine\nexport MUSTER_API_URL=\"%s/\"\nMUSTER_AGENT_CREATE_TOKEN=keep-me\nMUSTER_TOKEN=%s" "$HUB" "$TOK")" ]'
check "URL only: the rewritten file is mode 600" '[ "$(mode "$ENV")" = 600 ]'
check "URL only: it says it added the token" 'grep -q "added this hub.s hook token" "$tmp/out"'

# --- this hub's URL, a refused token: replaced -----------------------------------
fresh; mkdir -m 700 "$H/.muster"
printf 'MUSTER_API_URL=%s\nMUSTER_HOOK_TOKEN=old-alias\n  export MUSTER_TOKEN = stale\nOTHER=1\n' "$HUB" > "$ENV"
run 401
check "refused token: replaced, both old spellings dropped, every other line kept" \
  '[ "$(cat "$ENV")" = "$(printf "MUSTER_API_URL=%s\nOTHER=1\nMUSTER_TOKEN=%s" "$HUB" "$TOK")" ]'
check "refused token: it says so" 'grep -q "replaced the token" "$tmp/out"'
# CONTROL: the same file with a token the hub accepts is kept.
printf 'MUSTER_API_URL=%s\nMUSTER_TOKEN=mst_personal\n' "$HUB" > "$ENV"; cp "$ENV" "$tmp/before"; run 200
check "CONTROL, a working token (a personal one) on this hub's URL: kept" 'cmp -s "$tmp/before" "$ENV"'

# --- someone else's file: never touched ------------------------------------------
for c in "another server|MUSTER_API_URL=https://muster.example.test\nMUSTER_TOKEN=mst_theirs\n" \
         "a token with no URL|MUSTER_TOKEN=mst_theirs\n"; do
  why="${c%%|*}"
  fresh; mkdir -m 755 "$H/.muster"
  printf "${c#*|}" > "$ENV"; chmod 640 "$ENV"; cp "$ENV" "$tmp/before"
  run
  check "$why: byte-identical" 'cmp -s "$tmp/before" "$ENV"'
  check "$why: its mode untouched (640) and so is the directory's (755)" '[ "$(mode "$ENV")" = 640 ] && [ "$(mode "$H/.muster")" = 755 ]'
  check "$why: the hub was never asked" '[ ! -s "$tmp/log" ]'
  check "$why: it says it kept it and how to point it here" 'grep -q "kept $ENV as it was" "$tmp/out" && grep -q "MUSTER_API_URL=$HUB" "$tmp/out"'
done

# --- no hook token -------------------------------------------------------------------
fresh; run 200 ""
check "no hook token: nothing written" '[ ! -e "$ENV" ]'
check "no hook token: it says so" 'grep -q "could not read this hub.s hook token" "$tmp/out"'

# --- finish_notes ---------------------------------------------------------------------
notes() { # <PATH> <service> [sd_booted]
  env -i HOME="$H" PATH="$1" BIN="$H/.local/bin" CFG="$H/.config/muster-mirror" service="$2" sd_booted="${3:-}" \
    /bin/sh -c ". '$tmp/lib.sh'; finish_notes" > "$tmp/out" 2>&1
}
notes /usr/bin:/bin systemd
check "PATH: the CLI's directory not on PATH: the full path, and the exact line to add" \
  'grep -q "run the CLI as $H/.local/bin/muster for now" "$tmp/out" && grep -qxF "muster-install:     export PATH=\"$H/.local/bin:\$PATH\"" "$tmp/out"'
check "PATH: it does not mention muster-mirror when a service runs it" '! grep -q tmux "$tmp/out"'
notes "/usr/bin:$H/.local/bin:/bin" systemd
check "CONTROL, PATH: on PATH, no note at all" '[ ! -s "$tmp/out" ]'
notes "/usr/bin:$H/.local/bin:/bin" none
check "no systemd: it points at the doctor's mirror-service fix line, and this-host as the proof" \
  'grep -q "the doctor.s \`mirror-service\` fix line above" "$tmp/out" && grep -q "doctor\` (this-host)" "$tmp/out"'
check "no systemd: it never spells the by-hand command (the doctor's fix line is its one source)" '! grep -q "tmux new" "$tmp/out"'
notes "/usr/bin:$H/.local/bin:/bin" none 1
check "systemd booted, no user session: it says how to get one, not the by-hand command" \
  'grep -q "no systemd user session" "$tmp/out" && grep -q "enable-linger" "$tmp/out" && ! grep -q "fix line" "$tmp/out"'
exit "$fail"
