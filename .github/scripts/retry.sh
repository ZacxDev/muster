#!/usr/bin/env bash
# Run a DOWNLOAD again when it fails: 4 tries, 10, 20 and 30 seconds apart.
#
#   retry.sh go mod download
#   retry.sh docker compose -f e2e/gotrue/compose.yml pull --quiet
#
# 🔴 FOR DOWNLOADS ONLY, NEVER A TEST OR A CHECK. A 502 of Docker Hub's or of the
# Go module proxy's turned whole runs red with nothing wrong in the commit; a
# test that passes on its second try is a finding, and here it would be lost.
# So a step fetches what it needs through this first, and then runs, once.
#
# Exit: 0, or the last try's own status. RETRY_WAIT: the seconds between tries
# are multiples of it (default 10; the test sets 0).
set -uo pipefail

[ $# -gt 0 ] || { echo "usage: $0 <command> [<argument>…]" >&2; exit 2; }
rc=0
for try in 1 2 3 4; do
  rc=0
  "$@" || rc=$?
  [ "$rc" -ne 0 ] || exit 0
  echo "retry: '$*' exited $rc (try $try of 4)" >&2
  [ "$try" -eq 4 ] || sleep $((try * ${RETRY_WAIT:-10}))
done
exit "$rc"
