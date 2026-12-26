#!/usr/bin/env bash
# deploy/install.sh's error_reports(): the offer to send this server's error
# log to an intake (docs/errors.md), OFF unless the answer is yes:
#
#   tests/install-error-reports-test.sh        (CI: release-dry-run)
#
#   * no answer and no terminal: nothing is written to .env (off);
#   * MUSTER_ERROR_REPORTS=no: nothing is written, and it says so;
#   * CONTROL, MUSTER_ERROR_REPORTS=yes: BOTH lines ARE written (so the "not
#     written" above is not a harness that never writes), .env stays 600;
#   * an answer on the terminal (MUSTER_TTY): "y" writes, "" (Enter) does not,
#     and the question printed there names what is sent;
#   * a release that names no intake: no question, nothing written, even with
#     a yes.
set -euo pipefail

ROOT="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
# install.sh with its last line (`main "$@"`) dropped, so error_reports() can be called alone.
sed '$d' "$ROOT/deploy/install.sh" > "$tmp/lib.sh"
grep -q '^error_reports() {' "$tmp/lib.sh" || { echo "harness: no error_reports() in install.sh"; exit 2; }
run() { # <MUSTER_ERROR_REPORTS or -> <tty answer or -> [no-intake]
  rm -rf "$tmp/dir"; mkdir "$tmp/dir"; (umask 077; echo "MUSTER_PUBLIC_URL=http://localhost:8105" > "$tmp/dir/.env")
  tty=/nonexistent/tty
  if [ "$2" != - ]; then printf '%s\n' "$2" > "$tmp/tty"; tty="$tmp/tty"; fi
  url=https://intake.example.test/api/error-reports tok=mst_example
  if [ "${3:-}" = no-intake ]; then url="" tok=""; fi
  env DIR="$tmp/dir" MUSTER_TTY="$tty" MUSTER_ERROR_REPORT_URL="$url" MUSTER_ERROR_REPORT_TOKEN="$tok" ${1:+MUSTER_ERROR_REPORTS="$1"} \
    sh -c ". '$tmp/lib.sh'; error_reports" > "$tmp/out" 2>&1 </dev/null
}
fail=0
check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1: .env [$(tr '\n' ';' < "$tmp/dir/.env")] output: $(cat "$tmp/out")"; fail=1; fi; }
on() { grep -q '^MUSTER_ERROR_REPORT_URL=https://intake.example.test/api/error-reports$' "$tmp/dir/.env" && grep -q '^MUSTER_ERROR_REPORT_TOKEN=mst_example$' "$tmp/dir/.env"; }
off() { ! grep -q MUSTER_ERROR_REPORT "$tmp/dir/.env"; }

run "" -
check "no answer, no terminal: off" 'off'
run no -
check "MUSTER_ERROR_REPORTS=no: off" 'off'
check "MUSTER_ERROR_REPORTS=no: it says so" 'grep -q "error reports left OFF" "$tmp/out"'
run yes -
check "CONTROL, MUSTER_ERROR_REPORTS=yes: both lines are written" 'on'
check "CONTROL: .env is still mode 600" '[ "$(stat -c %a "$tmp/dir/.env" 2>/dev/null || stat -f %Lp "$tmp/dir/.env")" = 600 ]'
run "" y
check "a terminal's y: on" 'on'
check "the question names what is sent" 'grep -q "with ids, paths and addresses removed, and a random install id" "$tmp/tty"'
run "" ""
check "a terminal's Enter: off" 'off'
# The sentence of what is sent is the doctor's (cmd/muster ErrorReportsOffer):
# the installer's question prints it verbatim.
sent="each new error's kind, where in muster's code, how many times and when, the muster, muster-mirror and Claude Code versions, its message with ids, paths and addresses removed, and a random install id — never names, addresses, prompts, messages or keys"
check "CONTROL: the doctor's offer carries the sentence" 'grep -qF "$sent" "$ROOT/cmd/muster/doctor.go"'
check "the installer prints the doctor's sentence of what is sent" 'grep -qF "$sent" "$ROOT/deploy/install.sh"'
run yes - no-intake
check "no intake named: nothing is written, even with yes" 'off'
check "no intake named: nothing is said" '[ ! -s "$tmp/out" ]'
exit "$fail"
