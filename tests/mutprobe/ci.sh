#!/usr/bin/env bash
# ci.sh — the mutation probe as CI runs it (.github/workflows/advisory.yml).
#
#     tests/mutprobe/ci.sh BASE_COMMIT
#
# Three test processes at once, each with a Postgres server of its own: two runs
# of one package's tests would otherwise share that package's database
# (internal/dbtest). The servers are throwaway containers on ports 5432 to 5434.
set -euo pipefail

base=${1:?usage: tests/mutprobe/ci.sh BASE_COMMIT}
workers=3
# The image CI's own test job uses.
image=mirror.gcr.io/library/postgres:16-alpine

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.."
dsn() { echo "postgres://muster:muster@127.0.0.1:$((5431 + $1))/muster_test?sslmode=disable"; }

for k in $(seq "$workers"); do
  docker run -d --name "mutprobe-pg$k" -p "127.0.0.1:$((5431 + k)):5432" \
    -e POSTGRES_USER=muster -e POSTGRES_PASSWORD=muster -e POSTGRES_DB=muster_test "$image" >/dev/null
done
trap 'for k in $(seq "$workers"); do docker rm -f "mutprobe-pg$k" >/dev/null 2>&1 || true; done' EXIT

tools=$(mktemp -d)
go build -o "$tools/" ./cmd/muster-migrate ./tests/mutprobe
args=()
for k in $(seq "$workers"); do
  # Over TCP: the server that sets the container up listens on its socket only.
  for _ in $(seq 60); do
    docker exec "mutprobe-pg$k" pg_isready -U muster -d muster_test -h 127.0.0.1 >/dev/null 2>&1 && break
    sleep 1
  done
  DATABASE_URL="$(dsn "$k")" "$tools/muster-migrate"
  args+=(-worker "MUSTER_TEST_DATABASE_URL=$(dsn "$k")")
done

export MUSTER_TEST_REQUIRE_DB=1
"$tools/mutprobe" -base "$base" -budget 9m -max 150 "${args[@]}" -annotate ${GITHUB_STEP_SUMMARY:+-summary "$GITHUB_STEP_SUMMARY"}
