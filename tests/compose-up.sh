#!/usr/bin/env bash
# Bring the production compose stack up for real and prove muster serves.
#
#   tests/compose-up.sh <image-repo> <tag>     e.g. muster-local 1.2.3
#   make compose-up-test IMAGE=muster-local VERSION=1.2.3
#   COMPOSE_UP_PROFILES="s3" tests/compose-up.sh …   (which optional phases run;
#                                                     default "s3 stt chief", "" for none)
#
# Uses deploy/docker-compose.yml UNCHANGED, with MUSTER_IMAGE pointing at a
# locally built image (`make image IMAGE=… VERSION=…`), a unique project name
# and a free host port, so it never touches another stack. The default stack
# first, with NO optional variable set; then each optional profile with exactly
# the .env lines docs/features.md gives for it. (stt-cohere needs a GPU and is
# not brought up here.)
#
# FIRST, THE ZERO-CONFIG STACK (the local quickstart): the compose file with NO
# .env at all — only MUSTER_IMAGE/MUSTER_VERSION/MUSTER_HTTP_PORT in the
# process environment, which point it at the local image and a free port.
# Asserts:
#   * VALIDATE BEFORE WRITE: on the fresh volume, first a setting the server
#     refuses (an http push subject) fails `up --wait` within the fail-fast
#     bound, muster's log names it, and the secrets volume is left EMPTY (no
#     secret, no lock file); then the same volume, the setting gone, comes up;
#   * `up --wait` returns 0 and /readyz is 200;
#   * muster generated the password, token and push keys: the secrets volume
#     holds exactly those four files and the lock, each owned by muster's uid
#     65532 (the image's directory makes the fresh volume writable); muster's
#     log says what it generated and names show-secret, and NEVER carries the
#     password, which `exec muster /muster-server show-secret ui-password`
#     shows; it signs in (a wrong one does not); the generated hook token
#     opens /api/doctor; push is ON with the generated keypair and the
#     subject mailto:muster@localhost (never the http URL);
#   * THE DATABASE HAS NO NETWORK: muster connected with DATABASE_URL (the
#     socket); a container on the stack's network cannot reach postgres:5432,
#     while Postgres answers on its own 127.0.0.1 (the control); and only
#     the socket is trusted: a WRONG password over TCP inside Postgres's
#     container is refused, and every pg_hba host rule is scram-sha-256;
#   * the session cookie of a sign-in from the http://localhost page (its
#     Origin) is NOT Secure, and one without an Origin (curl) IS (the
#     MUSTER_SECURE_COOKIES=1 default);
#   * `down` + `up` (the volume kept) keeps the password, and muster then
#     generates nothing;
#   * a POSTGRES_PASSWORD in .env changes nothing (the database has none):
#     `up --wait` succeeds, every file on the secrets volume is byte-identical
#     (sha256, read straight off the volume), and the password still signs in;
#   * with COMPOSE_UP_MIRROR=<muster-mirror binary> (and tmux): a mirror
#     pointed at http://localhost:<port> with NO -allow-http connects, the
#     server sees the host online, and a tmux session named with a fresh
#     marker appears in the signed-in sidebar; NEGATIVE CONTROL: the same
#     binary refuses http to a non-loopback address, naming cleartext;
#   * with COMPOSE_UP_BROWSERS=1: e2e/localhost's Playwright projects
#     (Chromium and WebKit) sign in on http://localhost:<port>, and each
#     browser sends its session cookie back (a session-tier route opens).
# THEN THE UPGRADES (COMPOSE_UP_UPGRADE=0 skips them; they need the network).
# FIRST THE muster-init TRANSITION: release 0.306.0's docker-compose.yml, the
# LAST with muster-init (pinned: see PREV below; COMPOSE_UP_PREV_VERSION
# overrides), with its own image
# and no .env, as a user has it; then this file and this image over the same
# volumes with `up -d --wait --remove-orphans`, as install.sh updates. Asserts:
#   * the SAME sign-in password and hook token before and after, and the
#     password still signs in; nothing is generated on the upgraded volume;
#   * the old muster-init container is there before (the control) and gone
#     after (--remove-orphans);
#   * muster reaches the database the OLD stack created with a password over
#     the password-less socket (DATABASE_URL);
#   * THE FALLBACK: with that database's pg_hba.conf changed to ask the
#     socket for a password and muster restarted, muster still comes up, logs
#     that it used DATABASE_URL_FILE's user and password, and /api/doctor
#     says "DATABASE_URL_FILE (fallback)" (it said DATABASE_URL before: the
#     control);
#   * A GENERATION ON THE UPGRADED VOLUME: muster-init left the directory
#     root's (the control); after the upgrade it and the lock are muster's
#     (secrets-owner), and with ui_password removed muster generates a new
#     one, boots, and it signs in.
# AND THE OLD FILE ON THE NEW IMAGE (the compose-init alias): that 0.306.0
# file, this image, fresh volumes: `up --wait` succeeds, muster-init
# exited 0, /readyz is 200, and the password it generated signs in.
# THEN THE PLAIN UPGRADE: the release this file defaults to (COMPOSE_UP_LATEST_VERSION
# overrides), its own file and image, no .env → this file and image over the
# same volumes: the SAME sign-in password and hook token (the check is first
# shown to refuse a changed one), /readyz 200, and the password signs in. It
# needs no muster-init; skipped, saying so, only when this build IS that
# release's own image.
# Then the .env stack below, which is an install from BEFORE generated
# secrets: it must boot exactly as it did (its .env's password, token and push
# keys; muster generates nothing for it).
#
# Asserts, after `docker compose up -d --wait` returned 0:
#   * both containers report health "healthy";
#   * GET /health is 200 and reports the image's version;
#   * GET /readyz is 200 (database reachable, wiring sound);
#   * GET /login serves the sign-in page;
#   * the shared password signs in (POST /login sets a session cookie);
#   * NEGATIVE CONTROL: a wrong password does not;
#   * NEGATIVE CONTROL: a second stack whose MUSTER_UI_PASSWORD is an unedited
#     placeholder (CHANGE-ME, under 12 characters) must FAIL `up --wait`,
#     muster's log naming MUSTER_UI_PASSWORD (the server checks the sign-in
#     password's floor at boot, as muster-init did; its healthcheck's /login
#     probe stays as the second line of defence);
#   * NEGATIVE CONTROL: MUSTER_HOOK_TOKEN=CHANGE-ME (a public admin bearer)
#     must make muster refuse to boot, naming it;
#   * FAIL FAST: a setting the server refuses at boot (an http push subject)
#     makes `up --wait` fail within COMPOSE_UP_FAIL_FAST_BOUND seconds (45),
#     and muster's log ends with the server's `config:` refusal naming the
#     variable (Compose restarts it, so the refusal may repeat);
#   * muster did not restart on the fresh volume (the Postgres init race);
#   * the .env install gets NO generated secret (the secrets volume is
#     empty), and muster says it generated nothing;
#   * Web Push keys minted with `docker compose run … vapid generate` reach
#     muster: the signed-in key route serves the generated public key;
#   * with no optional variable, dictation and attachments log plain OFF (not
#     MISCONFIGURED): the conditional defaults stay out of the default stack;
#   * session state is ON by default (`session state: ON`), and
#     MUSTER_SESSION_STATE=0 or an EMPTY value in .env turns it OFF;
#   * profile s3 (COMPOSE_PROFILES=s3 + S3_STORE_SECRET_KEY +
#     MUSTER_UPLOAD_SIGNING_KEY + MUSTER_PUBLIC_URL): `up --wait` succeeds,
#     muster logs `file attachments: ON` naming the bundled store, a file
#     uploaded through POST /uploads comes back byte for byte through the
#     agent's signed link, and (NEGATIVE CONTROL) a tampered signature is 404;
#   * profile stt (COMPOSE_PROFILES=stt + MUSTER_STT_TOKEN only): `up --wait`
#     succeeds once the model is on disk, muster logs `dictation: ON` naming
#     the stt-whisper service, and two SPOKEN clips (espeak-ng) sent to
#     muster's own POST /transcribe come back as their words — each clip's
#     transcript has its own words and not the other's, so an empty or fixed
#     answer cannot pass; NEGATIVE CONTROL: the STT service refuses a wrong
#     bearer token and accepts muster's.
#   * phase chief (the chief-container add-on, deploy/addons/chief-container.yml,
#     with no MUSTER_CHIEF_RUNTIME line: the add-on sets compose; the
#     connector key and an OpenRouter key; the model is a fake behind muster's
#     LLM proxy, tests/compose-chief.override.yml): `up --wait` succeeds with
#     the chief off and its supervisor awaiting its spec; the chief reaches
#     muster and NEITHER Postgres NOR the model directly; Account → Chief names
#     the credential, the model and the key's credit-limit link; turned on, the
#     supervisor runs it; uid 1000 (the agent) cannot read spec.json and can
#     read its CLAUDE.md, the supervisor can read the spec; a chat turn's reply
#     carries a marker that only a task on the board held — so the CLI called
#     the model, the model called muster's tool over MCP, and the REAL tool
#     result came back (the check is first shown to refuse a marker nobody
#     wrote); the model is offered exactly the chief's pre-allowed muster
#     tools (no task_comment); a call to task_comment anyway is refused and
#     leaves no comment; an offered tool the chief does not pre-allow (Bash
#     `touch`) is DENIED, the file is not created, and the turn ends instead of
#     hanging; every model request is pinned to deepseek/deepseek-v4.1-flash and
#     carries the owner's key and nothing else; turned off, the supervisor
#     reads off, no claude process runs, the model hears nothing for 15s, and
#     the container stays up; then it is removed exactly as docs/chief.md says
#     (rm -sf chief chief-init, down, the three chief volumes) and nothing of it
#     is left. COMPOSE_UP_CHIEF_BREAK=marker skips the task, and the phase must
#     then fail.
# Always tears down (`down -v`, every profile), including on failure.
set -euo pipefail

[ $# -eq 2 ] || { echo "usage: $0 <image-repo> <tag>" >&2; exit 2; }
IMAGE="$1"; TAG="$2"
# No stack or muster-mirror this script starts sends a usage ping
# (docs/usage-ping.md), in CI or on a laptop: every `dc` stack and mirror
# inherits this; `dz` (env -i) passes it by hand.
export DO_NOT_TRACK=1
# CDPATH unset: with it exported, `cd` to a relative path PRINTS the directory,
# and ROOT became two lines (measured: every `make` target here broke).
ROOT="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
docker image inspect "$IMAGE:$TAG" >/dev/null 2>&1 || { echo "no local image $IMAGE:$TAG" >&2; exit 2; }
PHASES="${COMPOSE_UP_PROFILES-s3 stt chief}"
case " $PHASES " in *" stt "*)
  command -v espeak-ng >/dev/null 2>&1 || { echo "the stt phase needs espeak-ng (it speaks the test clips)" >&2; exit 2; } ;;
esac

PROJECT="muster-compose-test-$$-$RANDOM"
# PORT: the main port's host port; BPORT: the browser listener's.
read -r PORT BPORT <<<"$(python3 -c 'import socket
a, b = socket.socket(), socket.socket()
a.bind(("127.0.0.1", 0)); b.bind(("127.0.0.1", 0))
print(a.getsockname()[1], b.getsockname()[1])')"
tmp="$(mktemp -d)"
# sha256 of an empty file: the lock file on the secrets volume.
EMPTY_SHA256=e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
PASSWORD="ui-pass-fixture-$RANDOM"  # >= 12 characters, whatever $RANDOM is
cat > "$tmp/env" <<EOF
MUSTER_IMAGE=$IMAGE
MUSTER_VERSION=$TAG
MUSTER_HTTP_PORT=$PORT
MUSTER_BROWSER_HOST_PORT=$BPORT
POSTGRES_PASSWORD=pg-$RANDOM$RANDOM
MUSTER_UI_PASSWORD=$PASSWORD
MUSTER_HOOK_TOKEN=hook-token-fixture-$RANDOM
MUSTER_SECURE_COOKIES=0
EOF
dc() { docker compose -f "$ROOT/deploy/docker-compose.yml" --env-file "$tmp/env" -p "$PROJECT" "$@"; }
# Every profile, so the teardown also removes the optional services and volumes.
cleanup() {
  dc --profile stt --profile s3 down -v --remove-orphans >/dev/null 2>&1 || true
  FAKE_LLM_DIR="$ROOT/tests/fake-llm" docker compose -f "$ROOT/deploy/docker-compose.yml" -f "$ROOT/deploy/addons/chief-container.yml" \
    -f "$ROOT/tests/compose-chief.override.yml" --env-file "$tmp/env" -p "$PROJECT" down -v --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap 'zero_cleanup; cleanup' EXIT

fail() { echo "FAIL: $1"; dc ps -a || true; dc logs --no-color --tail 40 muster || true; exit 1; }

echo "compose-up: project $PROJECT, port $PORT, browser port $BPORT, image $IMAGE:$TAG"

# --- the zero-config stack: no .env at all -----------------------------------
# dz: the compose file as a clone runs it. `env -i` so nothing of this shell
# reaches it but the three test-harness lines, DO_NOT_TRACK=1 (env -i drops
# the workflow's, and a test stack sends no usage ping: docs/usage-ping.md),
# and docker's own variables;
# --env-file /dev/null so no deploy/.env, even one a developer has, is read
# (ZENV names another, for the database-password phase).
dz() {
  env -i PATH="$PATH" HOME="$HOME" ${DOCKER_HOST:+DOCKER_HOST="$DOCKER_HOST"} \
    MUSTER_IMAGE="$IMAGE" MUSTER_VERSION="$TAG" MUSTER_HTTP_PORT="$PORT" MUSTER_BROWSER_HOST_PORT="$BPORT" DO_NOT_TRACK=1 \
    docker compose -f "$ROOT/deploy/docker-compose.yml" --env-file "${ZENV:-/dev/null}" -p "$PROJECT-zero" "$@"
}
# Every file on the zero-config stack's secrets volume with its sha256, read
# straight off the volume (whatever state the stack's containers are in).
zvolume() {
  docker run --rm --network none -v "$PROJECT-zero_secrets:/s:ro" --entrypoint sh postgres:16-alpine \
    -c 'cd /s && ls -A | LC_ALL=C sort | while read -r f; do sha256sum "$f"; done'
}
zfail() { echo "FAIL [zero-config]: $1"; dz ps -a || true; dz logs --no-color --tail 40 muster || true; exit 1; }
zero_cleanup() { dz down -v --remove-orphans >/dev/null 2>&1 || true; }
phase_zero() {
  local base="http://localhost:$PORT" start took
  # VALIDATE BEFORE WRITE, on the fresh volume: a refused setting fails the
  # start, and the volume is left exactly as Docker made it (empty).
  printf 'MUSTER_VAPID_SUBJECT=http://127.0.0.1:8105\n' > "$tmp/zero-bad.env"
  start=$(date +%s)
  if ZENV="$tmp/zero-bad.env" dz up -d --wait --wait-timeout 120 >/dev/null 2>&1; then
    zfail "up --wait SUCCEEDED with an http push subject (muster refuses it at boot)"
  fi
  took=$(( $(date +%s) - start ))
  local refused
  refused="$(ZENV="$tmp/zero-bad.env" dz logs --no-color muster 2>&1 | tail -n 5)"
  grep -q 'config: .*MUSTER_VAPID_SUBJECT.*must be mailto.*nothing was generated or written' <<<"$refused" ||
    zfail "muster's last lines are not its refusal naming MUSTER_VAPID_SUBJECT and saying nothing was written: $refused"
  [ "$(zvolume)" = "" ] || zfail "the refused first start WROTE to the fresh secrets volume: $(zvolume)"
  [ "$took" -le "${COMPOSE_UP_FAIL_FAST_BOUND:-45}" ] || zfail "the refusal took ${took}s to fail up --wait"
  echo "ok   [zero-config] validate before write: a refused setting fails up --wait in ${took}s, names itself, and the fresh secrets volume stays empty"
  ZENV="$tmp/zero-bad.env" dz down --remove-orphans >/dev/null 2>&1
  rm -f "$tmp/zero-bad.env"

  start=$(date +%s)
  dz up -d --wait --wait-timeout 180 || zfail "docker compose up -d --wait with no .env did not succeed"
  echo "compose-up: [zero-config] --wait returned 0 after $(( $(date +%s) - start ))s, no .env"
  [ "$(curl -sS -o /dev/null -w '%{http_code}' "$base/readyz")" = 200 ] || zfail "/readyz is not 200"
  echo "ok   [zero-config] /readyz: 200"
  local boot pw held owners
  boot="$(dz logs --no-color muster 2>&1)"
  pw="$(dz exec -T muster /muster-server show-secret ui-password)" || zfail "show-secret ui-password failed"
  [ "${#pw}" -ge 12 ] || zfail "the generated password is ${#pw} characters"
  if grep -qF -- "$pw" <<<"$boot"; then zfail "muster's log carries the generated sign-in password"; fi
  grep -q 'secrets: generated the sign-in password, the hook token, the Web Push keys into /run/muster-secrets' <<<"$boot" &&
    grep -q 'show-secret ui-password' <<<"$boot" ||
    zfail "muster's log does not say what it generated and how to show the password: $(grep 'secrets:' <<<"$boot")"
  held="$(zvolume | awk '{print $2}' | tr '\n' ' ')"
  [ "$held" = ".lock hook_token ui_password vapid_private_key vapid_public_key " ] ||
    zfail "the secrets volume holds '$held', want the lock and the four generated files"
  owners="$(docker run --rm --network none -v "$PROJECT-zero_secrets:/s:ro" --entrypoint sh postgres:16-alpine \
    -c 'stat -c %u /s /s/ui_password /s/hook_token /s/vapid_public_key /s/vapid_private_key | sort -u')"
  [ "$owners" = 65532 ] || zfail "the secrets volume and its files are owned by '$owners', want muster's uid 65532"
  echo "ok   [zero-config] muster generated the password, token and push keys (owned by uid 65532), names show-secret, and never logs the password"
  # The database: reached over the socket, and on no network.
  grep -q 'db: connected with DATABASE_URL$' <<<"$boot" || zfail "muster does not log connecting with DATABASE_URL: $(grep 'db:' <<<"$boot")"
  dz exec -T postgres pg_isready -h 127.0.0.1 -U muster -d muster >/dev/null || zfail "control: Postgres does not answer on its own 127.0.0.1"
  if docker run --rm --network "$PROJECT-zero_default" postgres:16-alpine pg_isready -h postgres -t 3 >/dev/null 2>&1; then
    zfail "a container on the stack's network reaches postgres:5432 (the database has no password)"
  fi
  echo "ok   [zero-config] muster reached Postgres over the socket (DATABASE_URL); postgres:5432 is unreachable on the stack's network"
  # TRUST ON THE SOCKET ONLY: inside Postgres's own container, a login over
  # TCP with a WRONG password is refused (an older file on rollback listens on
  # every address, and then this is all that guards the database), while the
  # socket still lets muster in (above). Each pg_hba host rule is scram-sha-256.
  local tcp hba
  if tcp="$(dz exec -T postgres psql 'postgres://muster:not-the-password@127.0.0.1/muster' -Atc 'select 1' 2>&1)"; then
    zfail "a WRONG password logs in over TCP on a fresh volume (a trust host rule): $tcp"
  fi
  grep -q 'password authentication failed' <<<"$tcp" || zfail "the wrong TCP login failed, but not as a refused password: $tcp"
  hba="$(dz exec -T postgres grep -E '^host' /var/lib/postgresql/data/pg_hba.conf)"
  [ -n "$hba" ] && ! grep -qv 'scram-sha-256$' <<<"$hba" || zfail "a fresh volume's pg_hba.conf host rules are not all scram-sha-256: $hba"
  echo "ok   [zero-config] a wrong password over TCP is refused (every host rule is scram-sha-256); only the socket is trusted"
  local login
  login="$(curl -sS -o /dev/null -D - -X POST -H "Origin: $base" --data-urlencode "password=$pw" "$base/login" | tr -d '\r')"
  grep -qi '^set-cookie: muster_session=' <<<"$login" || zfail "the generated password does not sign in: $login"
  if grep -i '^set-cookie: muster_session=' <<<"$login" | grep -qi '; *secure'; then
    zfail "a sign-in from the http://localhost page got a Secure cookie (WebKit drops it): $login"
  fi
  local curlish
  curlish="$(curl -sS -o /dev/null -D - -X POST --data-urlencode "password=$pw" "$base/login" | tr -d '\r')"
  grep -i '^set-cookie: muster_session=' <<<"$curlish" | grep -qi '; *secure' ||
    zfail "a sign-in with no Origin got a cookie that is not Secure (the MUSTER_SECURE_COOKIES=1 default): $curlish"
  if curl -sS -o /dev/null -D - -X POST -H "Origin: $base" --data-urlencode "password=not-$pw" "$base/login" | grep -qi '^set-cookie: muster_session='; then
    zfail "a WRONG password signed in"
  fi
  echo "ok   [zero-config] it signs in (a wrong one does not); the localhost page's cookie is not Secure, curl's is"
  local hook
  hook="$(dz exec -T muster /muster-server show-secret hook-token)" || zfail "show-secret hook-token failed"
  [ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $hook" "$base/api/doctor")" = 200 ] ||
    zfail "the generated hook token does not open /api/doctor"
  [ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer not-$hook" "$base/api/doctor")" != 200 ] ||
    zfail "a WRONG hook token opens /api/doctor"
  echo "ok   [zero-config] the generated hook token opens /api/doctor (a wrong one does not)"
  # The one binary (docs/design/three-components.md, PR 2): the image runs
  # /muster, and /muster-server and /muster-migrate are symlinks that reach
  # the same roles by argv[0]. Every path a deployment invokes must answer:
  # the new spelling, the old one, the migrate init container's, and the
  # client-only copy agents download, which must refuse the server role.
  local pw_new roles_out
  pw_new="$(dz exec -T muster /muster server show-secret ui-password)" || zfail "/muster server show-secret ui-password failed"
  [ "$pw_new" = "$pw" ] || zfail "/muster server show-secret ui-password does not print what /muster-server show-secret ui-password does"
  dz exec -T muster /muster-server healthcheck >/dev/null || zfail "/muster-server healthcheck did not answer 0 against the running server"
  dz exec -T muster /muster server healthcheck >/dev/null || zfail "/muster server healthcheck did not answer 0 against the running server"
  roles_out="$(dz exec -T muster /muster-migrate 2>&1)" || zfail "/muster-migrate (the migrate init container's command) failed: $roles_out"
  grep -q 'nothing to apply' <<<"$roles_out" || zfail "/muster-migrate on a migrated database did not say it had nothing to apply: $roles_out"
  roles_out="$(dz exec -T muster /agent-cli/muster --version 2>&1)" || zfail "/agent-cli/muster --version failed: $roles_out"
  grep -q '^muster version ' <<<"$roles_out" || zfail "/agent-cli/muster --version printed: $roles_out"
  if roles_out="$(dz exec -T muster /agent-cli/muster server healthcheck 2>&1)"; then
    zfail "the client-only /agent-cli/muster ran the server role: $roles_out"
  fi
  grep -q 'not in this build' <<<"$roles_out" || zfail "the client-only /agent-cli/muster did not say the server role is absent: $roles_out"
  echo "ok   [zero-config] /muster server and /muster-server show the same password and both healthchecks answer; /muster-migrate migrates; /agent-cli/muster is the client only"
  local boot cookie key
  boot="$(dz logs --no-color muster 2>&1)"
  grep -q 'web push: ENABLED .*(subject "mailto:muster@localhost")' <<<"$boot" ||
    zfail "push is not ON with the mailto: subject: $(grep 'web push:' <<<"$boot")"
  cookie="$(grep -i '^set-cookie: muster_session=' <<<"$login" | head -1 | sed -E 's/^[Ss]et-[Cc]ookie: ([^;]*).*/\1/')"
  key="$(curl -fsS -H "Cookie: $cookie" "$base/api/push/vapid-public-key")" || zfail "the push key route did not answer"
  grep -q '"key":"B' <<<"$key" || zfail "the push key route served $key"
  echo "ok   [zero-config] push is ON with the generated keypair, subject mailto:muster@localhost"
  # The test stack sends no usage ping: DO_NOT_TRACK reaches muster through
  # the compose file, as a person's .env line would.
  grep -qF 'usage ping: OFF (DO_NOT_TRACK is set)' <<<"$boot" ||
    zfail "the zero-config stack's usage ping is not OFF by DO_NOT_TRACK: $(grep 'usage ping' <<<"$boot")"
  echo "ok   [zero-config] usage ping: OFF (DO_NOT_TRACK is set)"

  # The mirror, on loopback http with no flag.
  if [ -n "${COMPOSE_UP_MIRROR:-}" ]; then
    command -v tmux >/dev/null 2>&1 || zfail "COMPOSE_UP_MIRROR is set but tmux is not installed"
    local sock="cu-$$-$RANDOM" marker="cu-mark-$RANDOM$RANDOM" mtok="$tmp/mirror-token" mpid i nav out
    (umask 077; dz exec -T muster /muster-server mirror token create cu-host > "$mtok") || zfail "could not mint a mirror token"
    tmux -L "$sock" new-session -d -s "$marker" 'sleep 600'
    env -u MUSTER_MIRROR_ALLOW_HTTP "$COMPOSE_UP_MIRROR" -url "$base" -token-file "$mtok" -host cu-host -tmux-socket "$sock" \
      > "$tmp/mirror.log" 2>&1 &
    mpid=$!
    i=0
    until curl -fsS -H "Authorization: Bearer $(cat "$mtok")" "$base/mirror/host" 2>/dev/null | grep -q '"online":true'; do
      i=$((i + 1))
      if [ "$i" -gt 30 ] || ! kill -0 "$mpid" 2>/dev/null; then
        cat "$tmp/mirror.log"; kill "$mpid" 2>/dev/null; tmux -L "$sock" kill-server 2>/dev/null
        zfail "muster-mirror on $base (no -allow-http) did not connect"
      fi
      sleep 1
    done
    i=0
    until nav="$(curl -fsS -H "Cookie: $cookie" "$base/ui/nav/agents")" && grep -q -- "$marker" <<<"$nav"; do
      i=$((i + 1))
      if [ "$i" -gt 20 ]; then
        kill "$mpid" 2>/dev/null; tmux -L "$sock" kill-server 2>/dev/null
        zfail "the mirrored tmux session $marker never appeared in the sidebar"
      fi
      sleep 1
    done
    kill "$mpid" 2>/dev/null; wait "$mpid" 2>/dev/null || true; tmux -L "$sock" kill-server 2>/dev/null || true
    echo "ok   [zero-config] muster-mirror on $base with no -allow-http connected; tmux session $marker is in the sidebar"
    # NEGATIVE CONTROL: plain http to another machine (TEST-NET-1) is refused.
    out="$(env -u MUSTER_MIRROR_ALLOW_HTTP timeout 10 "$COMPOSE_UP_MIRROR" -url http://192.0.2.10:8105 -token-file "$mtok" -host cu-host 2>&1)" &&
      zfail "muster-mirror ran against http://192.0.2.10 with no -allow-http"
    grep -q cleartext <<<"$out" || zfail "muster-mirror's refusal of http://192.0.2.10 does not say cleartext: $out"
    echo "ok   [zero-config] NEGATIVE CONTROL: muster-mirror refuses http to a non-loopback address, naming cleartext"
  else
    echo "note [zero-config] the mirror check did not run (set COMPOSE_UP_MIRROR to a muster-mirror binary; CI does)"
  fi

  # Real browsers: Chromium AND WebKit sign in on http://localhost.
  if [ "${COMPOSE_UP_BROWSERS:-}" = 1 ]; then
    MUSTER_LOCAL_URL="$base" MUSTER_LOCAL_PASSWORD="$pw" \
      npx --prefix "$ROOT/e2e" playwright test -c "$ROOT/e2e/localhost/playwright.config.ts" --reporter=list ||
      zfail "the Playwright sign-in on $base failed (Chromium or WebKit; output above)"
    echo "ok   [zero-config] Chromium and WebKit sign in on $base, and each browser sends its session cookie back"
  else
    echo "note [zero-config] the browser check did not run (COMPOSE_UP_BROWSERS=1; CI does)"
  fi

  # Kept across a restart: the same password, and nothing generated again.
  dz down --remove-orphans >/dev/null 2>&1
  dz up -d --wait --wait-timeout 180 >/dev/null 2>&1 || zfail "the second up --wait (volumes kept) failed"
  [ "$(dz exec -T muster /muster-server show-secret ui-password)" = "$pw" ] || zfail "the password changed across a restart"
  if dz logs --no-color muster 2>&1 | grep -q 'secrets: generated'; then zfail "muster generated something on the second start"; fi
  curl -fsS -o /dev/null -X POST -H "Origin: $base" --data-urlencode "password=$pw" "$base/login" || zfail "the kept password no longer signs in"
  echo "ok   [zero-config] down + up keeps the password, and muster generates nothing"

  # A POSTGRES_PASSWORD in .env changes nothing: the database has no password.
  local before
  before="$(zvolume)"
  # Positive control: 4 secrets and the lock file, which is always empty.
  [ "$(grep -vc '  \.lock$' <<<"$before")" = 4 ] && grep -qx "$EMPTY_SHA256  .lock" <<<"$before" ||
    zfail "positive control: the secrets volume read as: $before"
  printf 'POSTGRES_PASSWORD=pg-from-an-env-%s\n' "$RANDOM$RANDOM" > "$tmp/zero.env"
  ZENV="$tmp/zero.env" dz up -d --wait --wait-timeout 180 >/dev/null 2>&1 ||
    zfail "up --wait FAILED with a POSTGRES_PASSWORD in .env (the database has none, so it must change nothing)"
  [ "$(zvolume)" = "$before" ] || zfail "a POSTGRES_PASSWORD in .env CHANGED the secrets volume:
before: $before
after:  $(zvolume)"
  curl -fsS -o /dev/null -X POST -H "Origin: $base" --data-urlencode "password=$pw" "$base/login" ||
    zfail "the password no longer signs in with POSTGRES_PASSWORD in .env"
  echo "ok   [zero-config] a POSTGRES_PASSWORD in .env changes nothing: healthy, every secret file byte-identical, the password signs in"
  rm -f "$tmp/zero.env"
  zero_cleanup
}
phase_zero

# --- the upgrades, and the old file on this image -----------------------------
# Two upgrades, each from a release's own docker-compose.yml (the release
# asset, stamped with that release) and image, as a user has them:
#
# 🔴 PREV IS PINNED: 0.306.0, THE LAST RELEASE THAT RUNS muster-init. The
# muster-init → self-initialising transition (0.307.0) happens once, but every
# install still on 0.306.0 or older makes it whenever it upgrades, so it stays
# tested from the one release that has it, never from "the previous release",
# which from 0.307.0 on has no muster-init to upgrade from.
# COMPOSE_UP_PREV_VERSION overrides it (another release with muster-init).
PREV="${COMPOSE_UP_PREV_VERSION:-0.306.0}"
# LATEST: the release this file defaults to (the newest one), for the plain
# release-to-this-build upgrade, which asserts only what every upgrade keeps.
# COMPOSE_UP_LATEST_VERSION overrides it.
LATEST="${COMPOSE_UP_LATEST_VERSION:-$("$ROOT/scripts/stamp-compose-version.sh" --current < "$ROOT/deploy/docker-compose.yml")}"
# kept BEFORE AFTER: AFTER is BEFORE, and BEFORE is a real secret (12+
# characters), so an empty read on both sides cannot pass.
kept() { [ "${#1}" -ge 12 ] && [ "$1" = "$2" ]; }
# dprev FILE IMAGE_REPO TAG ARGS…: a compose file as a clone runs it (no .env),
# on the upgrade project. DO_NOT_TRACK=1 as dz passes it (env -i drops the
# workflow's; a test stack sends no usage ping: docs/usage-ping.md). This
# file forwards it to muster; a release's file from before the usage ping does
# not, and this image would then ping, so any other FILE gets no-ping.yml, one
# environment line on muster and nothing else.
dprev() {
  local file="$1" repo="$2" tag="$3" over=(); shift 3
  [ "$file" = "$ROOT/deploy/docker-compose.yml" ] || over=(-f "$tmp/no-ping.yml")
  env -i PATH="$PATH" HOME="$HOME" ${DOCKER_HOST:+DOCKER_HOST="$DOCKER_HOST"} \
    MUSTER_IMAGE="$repo" MUSTER_VERSION="$tag" MUSTER_HTTP_PORT="$PORT" MUSTER_BROWSER_HOST_PORT="$BPORT" DO_NOT_TRACK=1 \
    docker compose -f "$file" "${over[@]}" --env-file /dev/null -p "$PROJECT-up" "$@"
}
printf 'services:\n  muster:\n    environment:\n      DO_NOT_TRACK: "1"\n' > "$tmp/no-ping.yml"
ufail() { echo "FAIL [upgrade]: $1"; dprev "$ROOT/deploy/docker-compose.yml" "$IMAGE" "$TAG" ps -a || true
  dprev "$ROOT/deploy/docker-compose.yml" "$IMAGE" "$TAG" logs --no-color --tail 40 muster || true; exit 1; }
upgrade_cleanup() {
  dprev "$ROOT/deploy/docker-compose.yml" "$IMAGE" "$TAG" down -v --remove-orphans >/dev/null 2>&1 || true
  [ -s "$tmp/prev.yml" ] && dprev "$tmp/prev.yml" "$IMAGE" "$TAG" down -v --remove-orphans >/dev/null 2>&1 || true
  [ -s "$tmp/latest.yml" ] && dprev "$tmp/latest.yml" "$IMAGE" "$TAG" down -v --remove-orphans >/dev/null 2>&1 || true
}
trap 'zero_cleanup; upgrade_cleanup; cleanup' EXIT
# doctor_db TOKEN: what GET /api/doctor says about the database login.
doctor_db() {
  curl -fsS -H "Authorization: Bearer $1" "http://127.0.0.1:$PORT/api/doctor" |
    python3 -c 'import json,sys; print(json.load(sys.stdin).get("database", ""))'
}
phase_upgrade() {
  local base="http://localhost:$PORT" new="$ROOT/deploy/docker-compose.yml" pw1 hook1 pw2 hook2 boot n
  curl -fsSL -o "$tmp/prev.yml" "https://github.com/ZacxDev/muster/releases/download/v$PREV/docker-compose.yml" ||
    ufail "could not download release $PREV's docker-compose.yml"
  grep -q 'compose-init' "$tmp/prev.yml" || ufail "release $PREV's docker-compose.yml runs no muster-init: not the file this phase upgrades from"
  # 1. The previous release, its own image, no .env.
  dprev "$tmp/prev.yml" ghcr.io/zacxdev/muster "$PREV" up -d --wait --quiet-pull --wait-timeout 240 >/dev/null 2>&1 ||
    ufail "release $PREV's own stack did not come up"
  pw1="$(dprev "$tmp/prev.yml" ghcr.io/zacxdev/muster "$PREV" exec -T muster /muster-server show-secret ui-password)" &&
    hook1="$(dprev "$tmp/prev.yml" ghcr.io/zacxdev/muster "$PREV" exec -T muster /muster-server show-secret hook-token)" ||
    ufail "release $PREV's show-secret failed"
  [ "${#pw1}" -ge 12 ] && [ "${#hook1}" -ge 12 ] || ufail "release $PREV generated a ${#pw1}-character password, ${#hook1}-character token"
  [ -n "$(docker ps -a -q --filter "label=com.docker.compose.project=$PROJECT-up" --filter label=com.docker.compose.service=muster-init)" ] ||
    ufail "control: release $PREV's stack has no muster-init container to leave behind"
  echo "ok   [upgrade] release $PREV's own stack is up, with its muster-init"
  # Control for the generation below: muster-init left the directory root's.
  local owner
  owner="$(docker run --rm --network none -v "$PROJECT-up_secrets:/s:ro" --entrypoint stat postgres:16-alpine -c %u /s)"
  [ "$owner" = 0 ] || ufail "control: release $PREV's secrets directory is owned by uid $owner, not root (nothing to hand over)"
  # 2. This file and this image over the same volumes, as install.sh updates.
  dprev "$new" "$IMAGE" "$TAG" up -d --wait --wait-timeout 180 --remove-orphans >/dev/null 2>&1 ||
    ufail "the upgrade to this file and image did not come up"
  pw2="$(dprev "$new" "$IMAGE" "$TAG" exec -T muster /muster-server show-secret ui-password)" &&
    hook2="$(dprev "$new" "$IMAGE" "$TAG" exec -T muster /muster-server show-secret hook-token)" || ufail "show-secret failed after the upgrade"
  kept "$pw1" "$pw2" || ufail "the sign-in password CHANGED across the upgrade"
  kept "$hook1" "$hook2" || ufail "the hook token CHANGED across the upgrade"
  curl -fsS -o /dev/null -X POST -H "Origin: $base" --data-urlencode "password=$pw1" "$base/login" ||
    ufail "the old sign-in password does not sign in after the upgrade"
  [ -z "$(docker ps -a -q --filter "label=com.docker.compose.project=$PROJECT-up" --filter label=com.docker.compose.service=muster-init)" ] ||
    ufail "the old muster-init container is still there after up --remove-orphans"
  boot="$(dprev "$new" "$IMAGE" "$TAG" logs --no-color muster 2>&1)"
  if grep -q 'secrets: generated' <<<"$boot"; then ufail "muster generated something on an upgraded volume: $(grep 'secrets:' <<<"$boot")"; fi
  grep -q 'db: connected with DATABASE_URL$' <<<"$boot" ||
    ufail "muster did not reach the old database over the password-less socket: $(grep 'db:' <<<"$boot")"
  [ "$(doctor_db "$hook1")" = DATABASE_URL ] || ufail "control: /api/doctor does not say DATABASE_URL before the fallback: $(doctor_db "$hook1")"
  echo "ok   [upgrade] $PREV -> this image: the same password and hook token, the password signs in, muster-init removed, nothing generated, the old database reached over the socket"
  # 3. THE FALLBACK: the socket asks for a password; muster uses the kept URL.
  dprev "$new" "$IMAGE" "$TAG" exec -T postgres sed -i \
    's/^local[[:space:]]\{1,\}all[[:space:]]\{1,\}all[[:space:]]\{1,\}trust$/local all all scram-sha-256/' \
    /var/lib/postgresql/data/pg_hba.conf || ufail "could not edit pg_hba.conf"
  dprev "$new" "$IMAGE" "$TAG" exec -T postgres grep -qx 'local all all scram-sha-256' /var/lib/postgresql/data/pg_hba.conf ||
    ufail "control: pg_hba.conf has no password rule for the socket after the edit"
  dprev "$new" "$IMAGE" "$TAG" exec -T postgres psql -h 127.0.0.1 -U muster -d muster -Atc 'select pg_reload_conf()' >/dev/null ||
    ufail "could not reload Postgres's configuration"
  dprev "$new" "$IMAGE" "$TAG" restart muster >/dev/null 2>&1 || ufail "could not restart muster"
  n=0
  until [ "$(curl -sS -o /dev/null -w '%{http_code}' "$base/readyz" 2>/dev/null)" = 200 ]; do
    n=$((n + 1)); [ "$n" -lt 60 ] || ufail "muster did not come back on the fallback login"
    sleep 2
  done
  boot="$(dprev "$new" "$IMAGE" "$TAG" logs --no-color --since 2m muster 2>&1)"
  grep -q "db: connected with DATABASE_URL_FILE's user and password" <<<"$boot" ||
    ufail "muster does not log the fallback login: $(grep 'db:' <<<"$boot")"
  [ "$(doctor_db "$hook1")" = "DATABASE_URL_FILE (fallback)" ] || ufail "/api/doctor does not name the fallback: $(doctor_db "$hook1")"
  curl -fsS -o /dev/null -X POST -H "Origin: $base" --data-urlencode "password=$pw1" "$base/login" ||
    ufail "the password does not sign in on the fallback login"
  echo "ok   [upgrade] a socket that asks for a password: muster falls back to the kept DATABASE_URL's login, logs it, and the doctor names it"
  # 4. A GENERATION ON THE UPGRADED VOLUME: the directory muster-init made
  # root-owned is muster's now (secrets-owner), so a secret missing later (a
  # removed .env line, here a removed file) is generated, and the boot works.
  owner="$(docker run --rm --network none -v "$PROJECT-up_secrets:/s:ro" --entrypoint stat postgres:16-alpine -c '%u %n' /s /s/.lock)"
  [ "$owner" = "65532 /s
65532 /s/.lock" ] || ufail "the upgraded secrets directory and lock are not muster's (uid 65532): $owner"
  dprev "$new" "$IMAGE" "$TAG" stop muster >/dev/null 2>&1 || ufail "could not stop muster"
  docker run --rm --network none -v "$PROJECT-up_secrets:/s" --entrypoint rm postgres:16-alpine /s/ui_password ||
    ufail "could not remove ui_password"
  dprev "$new" "$IMAGE" "$TAG" up -d --wait --wait-timeout 180 >/dev/null 2>&1 ||
    ufail "the upgraded stack did not come up when it had to generate a sign-in password"
  boot="$(dprev "$new" "$IMAGE" "$TAG" logs --no-color --since 2m muster 2>&1)"
  grep -q 'secrets: generated the sign-in password into /run/muster-secrets' <<<"$boot" ||
    ufail "muster did not generate the missing sign-in password on the upgraded volume: $(grep -E 'secrets:|config:' <<<"$boot")"
  pw2="$(dprev "$new" "$IMAGE" "$TAG" exec -T muster /muster-server show-secret ui-password)" || ufail "show-secret after the generation failed"
  [ "${#pw2}" -ge 12 ] && [ "$pw2" != "$pw1" ] || ufail "no new sign-in password after the generation"
  curl -fsS -o /dev/null -X POST -H "Origin: $base" --data-urlencode "password=$pw2" "$base/login" ||
    ufail "the sign-in password generated on the upgraded volume does not sign in"
  echo "ok   [upgrade] the upgraded volume's directory is muster's (it was root's): a missing secret is generated and the boot succeeds"
  upgrade_cleanup

  # THE OLD FILE ON THIS IMAGE (the compose-init alias), on fresh volumes.
  dprev "$tmp/prev.yml" "$IMAGE" "$TAG" up -d --wait --wait-timeout 180 >/dev/null 2>&1 ||
    ufail "release $PREV's docker-compose.yml does not come up on this image"
  [ "$(docker inspect -f '{{.State.ExitCode}}' "$(dprev "$tmp/prev.yml" "$IMAGE" "$TAG" ps -a -q muster-init)")" = 0 ] ||
    ufail "the old file's muster-init (compose-init) did not exit 0 on this image"
  [ "$(curl -sS -o /dev/null -w '%{http_code}' "$base/readyz")" = 200 ] || ufail "/readyz is not 200 with the old file on this image"
  pw1="$(dprev "$tmp/prev.yml" "$IMAGE" "$TAG" exec -T muster /muster-server show-secret ui-password)" || ufail "show-secret failed with the old file"
  curl -fsS -o /dev/null -X POST -H "Origin: $base" --data-urlencode "password=$pw1" "$base/login" ||
    ufail "the old file's generated password does not sign in on this image"
  boot="$(dprev "$tmp/prev.yml" "$IMAGE" "$TAG" logs --no-color muster 2>&1)"
  grep -qF 'usage ping: OFF (DO_NOT_TRACK is set)' <<<"$boot" ||
    ufail "the old file's stack on this image does not log its usage ping OFF: $(grep 'usage ping' <<<"$boot" || echo 'no usage ping line')"
  echo "ok   [old file] release $PREV's docker-compose.yml runs this image: muster-init (compose-init) exit 0, /readyz 200, its password signs in, usage ping OFF"
  upgrade_cleanup
}

# THE PLAIN UPGRADE: the release this file defaults to (its own file and
# image, no .env) → this file and this image over the same volumes, as
# install.sh updates. It needs no muster-init: what every upgrade must keep is
# the sign-in password and the hook token, and that the password still signs
# in. Skipped only when "this build" IS that release's own image.
phase_upgrade_latest() {
  local base="http://localhost:$PORT" new="$ROOT/deploy/docker-compose.yml" pw1 hook1 pw2 hook2
  if [ "$IMAGE:$TAG" = "ghcr.io/zacxdev/muster:$LATEST" ]; then
    echo "note [upgrade $LATEST] skipped: this build is release $LATEST's own image, so there is nothing to upgrade to"
    return 0
  fi
  # NEGATIVE CONTROL of the check below: it refuses a changed secret, and an
  # empty read on both sides.
  if kept "upgrade-control-0123456789" "upgrade-control-0123456789x" || kept "" ""; then
    ufail "control: the kept check accepts a changed or an empty secret"
  fi
  curl -fsSL -o "$tmp/latest.yml" "https://github.com/ZacxDev/muster/releases/download/v$LATEST/docker-compose.yml" ||
    ufail "could not download release $LATEST's docker-compose.yml"
  dprev "$tmp/latest.yml" ghcr.io/zacxdev/muster "$LATEST" up -d --wait --quiet-pull --wait-timeout 240 >/dev/null 2>&1 ||
    ufail "release $LATEST's own stack did not come up"
  pw1="$(dprev "$tmp/latest.yml" ghcr.io/zacxdev/muster "$LATEST" exec -T muster /muster-server show-secret ui-password)" &&
    hook1="$(dprev "$tmp/latest.yml" ghcr.io/zacxdev/muster "$LATEST" exec -T muster /muster-server show-secret hook-token)" ||
    ufail "release $LATEST's show-secret failed"
  dprev "$new" "$IMAGE" "$TAG" up -d --wait --wait-timeout 180 --remove-orphans >/dev/null 2>&1 ||
    ufail "the upgrade from $LATEST to this file and image did not come up"
  pw2="$(dprev "$new" "$IMAGE" "$TAG" exec -T muster /muster-server show-secret ui-password)" &&
    hook2="$(dprev "$new" "$IMAGE" "$TAG" exec -T muster /muster-server show-secret hook-token)" ||
    ufail "show-secret failed after the upgrade from $LATEST"
  kept "$pw1" "$pw2" || ufail "the sign-in password CHANGED across the upgrade from $LATEST"
  kept "$hook1" "$hook2" || ufail "the hook token CHANGED across the upgrade from $LATEST"
  [ "$(curl -sS -o /dev/null -w '%{http_code}' "$base/readyz")" = 200 ] || ufail "/readyz is not 200 after the upgrade from $LATEST"
  curl -fsS -o /dev/null -X POST -H "Origin: $base" --data-urlencode "password=$pw1" "$base/login" ||
    ufail "the sign-in password does not sign in after the upgrade from $LATEST"
  echo "ok   [upgrade $LATEST] release $LATEST -> this image: the same password and hook token, /readyz 200, the password signs in"
  upgrade_cleanup
}
if [ "${COMPOSE_UP_UPGRADE:-1}" = 1 ]; then
  phase_upgrade
  phase_upgrade_latest
else
  echo "note [upgrade] the upgrade and old-file phases did not run (COMPOSE_UP_UPGRADE=0; CI runs them)"
fi

# --- the .env stack: an install from before generated secrets ---------------
# Web Push keys, minted the way .env.example tells a user to: the image's own
# generator through compose, appended to the env file.
dc run --rm --no-deps muster vapid generate >> "$tmp/env" 2>/dev/null || fail "vapid generate through compose failed"
echo "MUSTER_VAPID_SUBJECT=mailto:ops@example.com" >> "$tmp/env"
VAPID_PUB="$(sed -n 's/^MUSTER_VAPID_PUBLIC_KEY=//p' "$tmp/env")"
[ -n "$VAPID_PUB" ] || fail "vapid generate printed no MUSTER_VAPID_PUBLIC_KEY"
start=$(date +%s)
dc up -d --wait --wait-timeout 180 || fail "docker compose up -d --wait did not succeed"
echo "compose-up: --wait returned 0 after $(( $(date +%s) - start ))s"

for svc in postgres muster; do
  h="$(docker inspect -f '{{.State.Health.Status}}' "$(dc ps -q "$svc")")"
  [ "$h" = healthy ] || fail "$svc health is '$h'"
  echo "ok   $svc: healthy"
done
# A fresh volume must not cost muster a crash: before the TCP healthcheck and
# the boot connect retry, muster's first connect could lose the race with
# Postgres's init and the container restarted.
rc="$(docker inspect -f '{{.RestartCount}}' "$(dc ps -q muster)")"
[ "$rc" = 0 ] || fail "muster restarted $rc time(s) during a fresh bring-up"
echo "ok   muster: 0 restarts on a fresh volume"
# An .env install from before generated secrets: nothing is generated for it.
held="$(docker run --rm --network none -v "${PROJECT}_secrets:/s:ro" --entrypoint sh postgres:16-alpine -c 'ls -A /s | LC_ALL=C sort | tr "\n" " "')"
[ -z "$held" ] || fail "the .env install's secrets volume holds '$held', want nothing (every secret is .env's)"
if dc logs --no-color muster 2>&1 | grep -q 'secrets: generated'; then fail "muster generated something for an .env install"; fi
echo "ok   .env install: muster generated nothing (the secrets volume is empty)"

base="http://127.0.0.1:$PORT"
body="$(curl -fsS "$base/health")" || fail "/health"
python3 -c 'import json,sys; d=json.loads(sys.argv[1]); assert d["status"]=="ok" and d["version"]==sys.argv[2], d' "$body" "$TAG" ||
  fail "/health body $body does not report version $TAG"
echo "ok   /health: $body"
code="$(curl -sS -o /dev/null -w '%{http_code}' "$base/readyz")"
[ "$code" = 200 ] || fail "/readyz answered $code"
echo "ok   /readyz: 200"
# ⚠ EVERY CHECK BELOW CAPTURES, THEN GREPS — never `cmd | grep -q`. Under
# pipefail, grep -q exits at the first match and a writer still writing dies of
# SIGPIPE (141), so the pipeline reports a match as a FAILURE. It did: the
# placeholder-hook-token check failed with that very line in the dumped log
# (muster restart-loops, so `dc logs` writes one line per restart, and how many
# it has to write is timing).
login="$(curl -fsS "$base/login")" || fail "/login did not answer 200"
grep -q '>Sign in</h1>' <<<"$login" || fail "/login is not the sign-in page"
echo "ok   /login: sign-in page"

# The browser listener, the one port the file publishes beyond loopback
# (tests/compose_ports_test.py pins the ledger): it serves the sign-in page and
# refuses a machine route with its marker, while the main port serves it.
blogin="$(curl -fsS "http://127.0.0.1:$BPORT/login")" || fail "the browser listener's /login did not answer 200"
grep -q '>Sign in</h1>' <<<"$blogin" || fail "the browser listener's /login is not the sign-in page"
bready="$(curl -sS -w '\n%{http_code}' "http://127.0.0.1:$BPORT/readyz")"
[ "$(tail -n 1 <<<"$bready")" = 403 ] && grep -q '"browser_listener_refused":true' <<<"$bready" ||
  fail "the browser listener's /readyz answered $(tr '\n' ' ' <<<"$bready"); want 403 with browser_listener_refused"
echo "ok   browser listener (host port $BPORT): /login serves the sign-in page, /readyz is refused 403 (the main port served it 200)"

# Sign in with the shared password; a wrong one is the negative control.
signin() {
  curl -sS -o /dev/null -D - -X POST --data-urlencode "password=$1" "$base/login" | tr -d '\r'
}
good="$(signin "$PASSWORD")"; bad="$(signin "not-$PASSWORD")"
grep -qi '^set-cookie:' <<<"$good" || fail "the right password set no cookie: $good"
if grep -qi '^set-cookie:' <<<"$bad"; then fail "a WRONG password set a cookie: $bad"; fi
echo "ok   sign-in: the password sets a session cookie, a wrong one does not"

# The push keys reached muster: the signed-in key route serves the generated key.
cookie="$(grep -i '^set-cookie: muster_session=' <<<"$good" | head -1 | sed -E 's/^[Ss]et-[Cc]ookie: ([^;]*).*/\1/')"
key="$(curl -fsS -H "Cookie: $cookie" "$base/api/push/vapid-public-key")" || fail "/api/push/vapid-public-key did not answer 200"
grep -qF "$VAPID_PUB" <<<"$key" || fail "the push key route served '$key', not the generated key"
echo "ok   web push: the generated VAPID key is served"

# No optional variable: the optional features are plain OFF. A conditional
# default that leaked into the default stack (an endpoint with no secret) would
# say OFF (MISCONFIGURED) here.
boot="$(dc logs --no-color muster 2>&1)"
grep -q 'dictation: OFF — MUSTER_STT_TOKEN is unset (MUSTER_STT_URL: unset' <<<"$boot" ||
  fail "with no optional variable, the dictation line is not plain OFF with MUSTER_STT_URL unset: $(grep 'dictation:' <<<"$boot")"
grep -q 'file attachments: OFF — none of the required variables is set' <<<"$boot" ||
  fail "with no optional variable, attachments are not plain OFF: $(grep 'file attachments:' <<<"$boot")"
echo "ok   default stack: dictation and attachments are plain OFF"
grep -q 'session state: ON (MUSTER_SESSION_STATE=1)' <<<"$boot" ||
  fail "the default stack does not log session state ON: $(grep 'session state:' <<<"$boot")"
echo "ok   default stack: session state: ON (the compose default)"

# Session state off from .env: 0, and an EMPTY value (the compose default must
# not turn an empty value back into 1).
for v in 0 ""; do
  dc down -v --remove-orphans >/dev/null 2>&1
  cp "$tmp/env" "$tmp/env.ss"; echo "MUSTER_SESSION_STATE=$v" >> "$tmp/env"
  dc up -d --wait --wait-timeout 180 >/dev/null 2>&1 || fail "up --wait failed with MUSTER_SESSION_STATE='$v'"
  ss="$(dc logs --no-color muster 2>&1)"
  grep -q 'session state: OFF — MUSTER_SESSION_STATE is unset' <<<"$ss" ||
    fail "MUSTER_SESSION_STATE='$v' does not log session state OFF: $(grep 'session state:' <<<"$ss")"
  mv "$tmp/env.ss" "$tmp/env"
  echo "ok   MUSTER_SESSION_STATE='$v' in .env: session state: OFF"
done

# Negative control: the placeholder password, same file, the stack brought up
# again. muster refuses it at boot (the sign-in password's floor, which the
# server checks before anything else, as muster-init did).
dc down -v --remove-orphans >/dev/null 2>&1
sed -i "s/^MUSTER_UI_PASSWORD=.*/MUSTER_UI_PASSWORD=CHANGE-ME/" "$tmp/env"
if dc up -d --wait --wait-timeout 180 >/dev/null 2>&1; then
  fail "up --wait SUCCEEDED with MUSTER_UI_PASSWORD=CHANGE-ME (the sign-in page is refused)"
fi
last="$(dc logs --no-color muster 2>&1 | tail -n 3)"
grep -q 'config: MUSTER_UI_PASSWORD is shorter than 12 characters' <<<"$last" ||
  fail "muster's last lines do not name MUSTER_UI_PASSWORD: $last"
echo "ok   placeholder password: up --wait fails, muster's log naming MUSTER_UI_PASSWORD"

# Negative control: the placeholder HOOK token (the admin bearer), with a good
# UI password. muster must refuse to boot, naming the variable.
dc down -v --remove-orphans >/dev/null 2>&1
sed -i -e "s/^MUSTER_UI_PASSWORD=.*/MUSTER_UI_PASSWORD=$PASSWORD/" -e "s/^MUSTER_HOOK_TOKEN=.*/MUSTER_HOOK_TOKEN=CHANGE-ME/" "$tmp/env"
if dc up -d --wait --wait-timeout 90 >/dev/null 2>&1; then
  fail "up --wait SUCCEEDED with MUSTER_HOOK_TOKEN=CHANGE-ME (a public admin bearer)"
fi
logs="$(dc logs --no-color muster 2>&1)"
grep -q 'MUSTER_HOOK_TOKEN is the placeholder' <<<"$logs" ||
  fail "muster's log does not say MUSTER_HOOK_TOKEN is the placeholder"
echo "ok   placeholder hook token: muster refuses to boot, naming MUSTER_HOOK_TOKEN"

# FAIL FAST: a boot refusal fails `up --wait` in seconds, not after a timeout.
# (Before the boot check, muster restart-looped and `up --wait` sat until the
# healthcheck gave up: at least start_period 20s + 6 x 10s, and 8 minutes
# measured on a blind install.) With muster-init gone the refusal is muster's
# own exit, which Compose restarts; `up --wait` sees the container fail.
dc down -v --remove-orphans >/dev/null 2>&1
sed -i "s/^MUSTER_HOOK_TOKEN=.*/MUSTER_HOOK_TOKEN=hook-token-fixture-$RANDOM/" "$tmp/env"
cp "$tmp/env" "$tmp/env.ff"; echo "MUSTER_VAPID_SUBJECT=http://127.0.0.1:8105" >> "$tmp/env"
bound="${COMPOSE_UP_FAIL_FAST_BOUND:-45}"
start=$(date +%s)
if dc up -d --wait --wait-timeout 300 >/dev/null 2>&1; then
  fail "up --wait SUCCEEDED with an http push subject (muster refuses it at boot)"
fi
took=$(( $(date +%s) - start ))
[ "$took" -le "$bound" ] || fail "up --wait took ${took}s to fail on a boot refusal, over the ${bound}s bound"
last="$(dc logs --no-color muster 2>&1 | tail -n 3)"
grep -q 'config: .*MUSTER_VAPID_SUBJECT.*must be mailto' <<<"$last" ||
  fail "muster's last lines are not the server's refusal naming MUSTER_VAPID_SUBJECT: $last"
echo "ok   fail fast: a boot refusal fails up --wait in ${took}s (bound ${bound}s), muster's last line names MUSTER_VAPID_SUBJECT"
mv "$tmp/env.ff" "$tmp/env"

# The optional phases start from the good settings again, with a public URL
# this machine can open (the agent links are written on it).
dc down -v --remove-orphans >/dev/null 2>&1
echo "MUSTER_PUBLIC_URL=$base" >> "$tmp/env"
cp "$tmp/env" "$tmp/env.core"

signin_cookie() {
  signin "$PASSWORD" | grep -i '^set-cookie: muster_session=' | head -1 | sed -E 's/^[Ss]et-[Cc]ookie: ([^;]*).*/\1/'
}

phase_s3() {
  cp "$tmp/env.core" "$tmp/env"
  # Exactly the lines docs/features.md#attachments gives.
  { echo "COMPOSE_PROFILES=s3"
    echo "S3_STORE_SECRET_KEY=s3-secret-$RANDOM$RANDOM"
    echo "MUSTER_UPLOAD_SIGNING_KEY=signing-key-fixture-$RANDOM$RANDOM-0123456789abcdef"; } >> "$tmp/env"
  start=$(date +%s)
  dc up -d --wait --wait-timeout 300 || fail "[s3] docker compose up -d --wait did not succeed"
  echo "compose-up: [s3] --wait returned 0 after $(( $(date +%s) - start ))s"
  h="$(docker inspect -f '{{.State.Health.Status}}' "$(dc ps -q s3)")"
  [ "$h" = healthy ] || fail "[s3] the store's health is '$h'"
  logs="$(dc logs --no-color muster 2>&1)"
  grep -q 'file attachments: ON — files go to MUSTER_S3_ENDPOINT=http://s3:9000 bucket MUSTER_S3_BUCKET=muster-uploads' <<<"$logs" ||
    fail "[s3] muster does not log attachments ON on the bundled store: $(grep 'file attachments:' <<<"$logs")"
  echo "ok   [s3] file attachments: ON, on http://s3:9000 bucket muster-uploads"
  # muster reads the bucket's lifecycle once at boot. On MinIO the
  # incomplete-upload warning always appears (docs/uploads.md); the EXPIRY one
  # must not: the store's start script installed that rule. muster starts
  # only once the store is healthy (depends_on s3, service_healthy), so a boot
  # that lost the race with the store is a failure, not a note.
  if grep -q 'the bucket could not be reached at boot' <<<"$logs"; then
    fail "[s3] muster booted before the store had made its bucket: $(grep 'could not be reached at boot' <<<"$logs" | head -2)"
  elif grep -q 'NO lifecycle rule expiring uploads/' <<<"$logs"; then
    fail "[s3] the bundled store's bucket has no expiry rule for uploads/"
  else
    grep -q 'NO lifecycle rule aborting incomplete multipart' <<<"$logs" ||
      fail "[s3] muster logged no lifecycle verdict at boot: $(grep 'uploads:' <<<"$logs" | head -3)"
    echo "ok   [s3] muster read the bucket at boot: its uploads/ expiry rule is in place"
  fi
  cookie="$(signin_cookie)"
  [ -n "$cookie" ] || fail "[s3] could not sign in"
  head -c 3000 /dev/urandom | base64 > "$tmp/upload.txt"
  reply="$(curl -fsS -H "Cookie: $cookie" -H "Origin: $base" -F "file=@$tmp/upload.txt;filename=notes.txt" "$base/uploads")" ||
    fail "[s3] POST /uploads failed"
  link="$(python3 -c 'import json,re,sys; m=re.search(r"(https?://\S+/f/[^ \x27\]]+)", json.loads(sys.argv[1])["line"]); print(m.group(1) if m else "")' "$reply")"
  case "$link" in "$base"/f/*) ;; *) fail "[s3] the upload's line has no signed link on $base: $reply" ;; esac
  curl -fsS -o "$tmp/download.txt" "$link" || fail "[s3] the signed link did not answer: $link"
  cmp -s "$tmp/upload.txt" "$tmp/download.txt" || fail "[s3] the file that came back through the link differs from the upload"
  echo "ok   [s3] a file uploaded through POST /uploads comes back byte for byte through the agent's signed link"
  bad="$(printf '%s' "$link" | sed -E 's/sig=([0-9A-Za-z_-])/sig=X\1/')"
  [ "$bad" != "$link" ] || fail "[s3] could not tamper with the link's signature: $link"
  code="$(curl -sS -o /dev/null -w '%{http_code}' "$bad")"
  [ "$code" = 404 ] || fail "[s3] a tampered signature answered $code, want 404"
  echo "ok   [s3] NEGATIVE CONTROL: a tampered signature is 404"
  dc --profile s3 down -v --remove-orphans >/dev/null 2>&1
}

phase_stt() {
  cp "$tmp/env.core" "$tmp/env"
  token="stt-token-$RANDOM$RANDOM"
  # Exactly the lines docs/features.md#dictation gives for the stt profile.
  { echo "COMPOSE_PROFILES=stt"; echo "MUSTER_STT_TOKEN=$token"; } >> "$tmp/env"
  start=$(date +%s)
  # The first start downloads the model (about 0.5 GB) before it is healthy.
  dc up -d --wait --wait-timeout 1500 || fail "[stt] docker compose up -d --wait did not succeed"
  echo "compose-up: [stt] --wait returned 0 after $(( $(date +%s) - start ))s"
  logs="$(dc logs --no-color muster 2>&1)"
  grep -q 'dictation: ON — MUSTER_STT_TOKEN is set; .*MUSTER_STT_URL=http://stt-whisper:8000, MUSTER_STT_MODEL: Systran/faster-whisper-small' <<<"$logs" ||
    fail "[stt] muster does not log dictation ON on the stt service: $(grep 'dictation:' <<<"$logs")"
  echo "ok   [stt] dictation: ON, on http://stt-whisper:8000 with Systran/faster-whisper-small"
  # The service checks the token muster presents: a wrong one is refused,
  # muster's is accepted.
  probe='import sys,urllib.request
try: print(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:8000/v1/models", headers={"Authorization": "Bearer " + sys.argv[1]}), timeout=30).status)
except urllib.error.HTTPError as e: print(e.code)'
  wrong="$(dc exec -T stt-whisper python -c "$probe" "not-$token")"; right="$(dc exec -T stt-whisper python -c "$probe" "$token")"
  case "$wrong" in 401|403) ;; *) fail "[stt] the STT service answered $wrong to a WRONG token" ;; esac
  [ "$right" = 200 ] || fail "[stt] the STT service answered $right to muster's token"
  echo "ok   [stt] NEGATIVE CONTROL: the STT service refuses a wrong token ($wrong) and accepts muster's (200)"
  cookie="$(signin_cookie)"
  [ -n "$cookie" ] || fail "[stt] could not sign in"
  espeak-ng -s 140 -w "$tmp/fox.wav" "The quick brown fox jumps over the lazy dog."
  espeak-ng -s 140 -w "$tmp/apples.wav" "Seven green apples are sitting on the kitchen table."
  transcribe() {
    curl -sS -w '\n%{http_code}' -H "Cookie: $cookie" -H "Origin: $base" -H 'Content-Type: audio/wav' \
      --data-binary "@$1" "$base/transcribe"
  }
  norm() { tr 'A-Z' 'a-z' | tr -c 'a-z\n' ' ' | tr -s ' '; }
  fox="$(transcribe "$tmp/fox.wav")"; apples="$(transcribe "$tmp/apples.wav")"
  [ "$(tail -n 1 <<<"$fox")" = 200 ] || fail "[stt] POST /transcribe answered: $fox"
  [ "$(tail -n 1 <<<"$apples")" = 200 ] || fail "[stt] POST /transcribe answered: $apples"
  fox_t="$(sed '$d' <<<"$fox" | norm)"; apples_t="$(sed '$d' <<<"$apples" | norm)"
  echo "compose-up: [stt] heard \"$fox_t\" and \"$apples_t\""
  grep -q 'quick brown fox' <<<"$fox_t" && grep -q 'lazy dog' <<<"$fox_t" ||
    fail "[stt] the fox clip was not transcribed as its words: \"$fox_t\""
  grep -q 'apples' <<<"$apples_t" && grep -q 'kitchen table' <<<"$apples_t" ||
    fail "[stt] the apples clip was not transcribed as its words: \"$apples_t\""
  if grep -q 'fox' <<<"$apples_t" || grep -q 'apples' <<<"$fox_t"; then
    fail "[stt] the two clips' transcripts share words: the answer does not follow the audio"
  fi
  echo "ok   [stt] two spoken clips come back through muster's POST /transcribe as their own words"
  dc --profile stt down -v --remove-orphans >/dev/null 2>&1
}

# --- the chief (the chief-container add-on) -----------------------------------
# docs/features.md#chief's lines, on the OpenRouter credential, with muster's
# LLM proxy pointed at a fake model (tests/compose-chief.override.yml) so the
# chief's real Claude Code CLI runs real turns and real muster tool calls with
# no key. CHIEF_IMAGE is a locally built claude-code-agent image
# (COMPOSE_UP_CHIEF_IMAGE, default claude-code-agent-local, tagged $TAG).
#
# COMPOSE_UP_CHIEF_BREAK=marker is the POSITIVE CONTROL OF THIS PHASE: it skips
# writing the task whose marker the tool result must carry, and the phase must
# then FAIL at the reply check. Run it by hand; it is how the check was seen to
# go red.
dcc() {
  FAKE_LLM_DIR="$ROOT/tests/fake-llm" docker compose -f "$ROOT/deploy/docker-compose.yml" -f "$ROOT/deploy/addons/chief-container.yml" \
    -f "$ROOT/tests/compose-chief.override.yml" --env-file "$tmp/env" -p "$PROJECT" "$@"
}
hook() { sed -n 's/^MUSTER_HOOK_TOKEN=//p' "$tmp/env"; }
supervisor_status() { dcc exec -T chief curl -fsS http://127.0.0.1:18789/compose/status 2>/dev/null; }
status_field() { python3 -c 'import json,sys; print(json.loads(sys.stdin.read() or "{}").get(sys.argv[1], ""))' "$1"; }
fake_ledger() { dcc exec -T fake-llm python -c 'import urllib.request; print(urllib.request.urlopen("http://127.0.0.1:8080/ledger").read().decode())'; }

# What the chief's container shows when a turn does not end: its log, the
# CLI's screen, the hook's environment and the settings the CLI runs with.
chief_diagnostics() {
  echo "---- chief diagnostics ----"
  dcc logs --no-color --tail 60 chief 2>&1 || true
  echo "---- the CLI's screen (tmux cc) ----"
  dcc exec -T -u 1000:1000 chief tmux capture-pane -p -t cc 2>&1 | tail -40 || true
  echo "---- CCD_APPROVE_UNANSWERED / CCD_ALLOW_MCP_TOOLS in the claude process ----"
  dcc exec -T -u 1000:1000 chief sh -c 'for p in $(pgrep -u 1000 -x claude); do tr "\0" "\n" < /proc/$p/environ | grep -E "^CCD_(APPROVE_UNANSWERED|ALLOW_MCP_TOOLS)=" ; done' 2>&1 || true
  echo "---- permissions in the CLI's settings ----"
  dcc exec -T -u 1000:1000 chief sh -c 'grep -A12 "\"permissions\"" /data/claude/settings.json' 2>&1 | head -20 || true
  echo "---- fake model ledger ----"
  fake_ledger 2>&1 | tail -c 3000 || true
}

phase_chief() {
  local chief_image="${COMPOSE_UP_CHIEF_IMAGE:-claude-code-agent-local}"
  docker image inspect "$chief_image:$TAG" >/dev/null 2>&1 || fail "[chief] no local image $chief_image:$TAG (docker build -f images/claude-code-agent/Dockerfile -t $chief_image:$TAG .)"
  cp "$tmp/env.core" "$tmp/env"
  local orkey="sk-or-v1-FAKE-compose-smoke-$RANDOM$RANDOM"
  # Exactly the lines docs/features.md#chief gives (the OpenRouter credential),
  # and the local image. No MUSTER_CHIEF_RUNTIME line: the add-on sets it (dcc
  # names the add-on file as COMPOSE_FILE would).
  { echo "CHIEF_IMAGE=$chief_image"
    echo "MUSTER_CONNECTOR_ENCRYPTION_KEY=$(python3 -c 'import base64,os; print(base64.b64encode(os.urandom(32)).decode())')"
    echo "MUSTER_AGENT_OPENROUTER_KEY=$orkey"; } >> "$tmp/env"
  dcc up -d --wait --wait-timeout 240 || fail "[chief] up --wait did not succeed"
  for svc in chief fake-llm; do
    h="$(docker inspect -f '{{.State.Health.Status}}' "$(dcc ps -q "$svc")")"
    [ "$h" = healthy ] || fail "[chief] $svc health is '$h'"
  done
  local st; st="$(supervisor_status)"
  [ "$(status_field state <<<"$st")" = awaiting_spec ] || fail "[chief] before it is turned on the supervisor reads $st, want awaiting_spec"
  echo "ok   [chief] up --wait succeeds with the chief off: its container is healthy and awaiting its spec"
  boot="$(dcc logs --no-color muster 2>&1)"
  grep -q 'chief runtime: COMPOSE (MUSTER_CHIEF_RUNTIME=compose)' <<<"$boot" || fail "[chief] muster logged no chief runtime line"

  # Its network: muster yes; Postgres and the fake model no (the model only
  # through muster's proxy).
  dcc exec -T chief timeout 5 bash -c '</dev/tcp/muster/8105' 2>/dev/null || fail "[chief] the chief cannot reach muster:8105 (positive control)"
  if dcc exec -T chief timeout 5 bash -c '</dev/tcp/postgres/5432' 2>/dev/null; then fail "[chief] the chief reaches postgres:5432"; fi
  if dcc exec -T chief timeout 5 bash -c '</dev/tcp/fake-llm/8080' 2>/dev/null; then fail "[chief] the chief reaches the model directly, not through muster"; fi
  echo "ok   [chief] the chief reaches muster, and neither Postgres nor the model directly"

  cookie="$(signin_cookie)"
  [ -n "$cookie" ] || fail "[chief] could not sign in"
  account="$(curl -fsS -H "Cookie: $cookie" "$base/account")" || fail "[chief] /account"
  grep -q 'id="chief-toggle"' <<<"$account" || fail "[chief] the admin's Account page draws no chief switch"
  grep -qF "Runs on your OpenRouter key, on deepseek/deepseek-v4.1-flash" <<<"$account" ||
    fail "[chief] the Account page does not name the OpenRouter credential and model"
  grep -qF "https://openrouter.ai/settings/keys" <<<"$account" || fail "[chief] the Account page does not link the key's credit limit"
  echo "ok   [chief] Account → Chief: a switch, the OpenRouter credential, its model, and the key's limit"

  # The board holds a task whose title carries a marker nothing else holds.
  local marker="MARK-$RANDOM$RANDOM$RANDOM"
  if [ "${COMPOSE_UP_CHIEF_BREAK:-}" != marker ]; then
    task="$(curl -fsS -H "Authorization: Bearer $(hook)" -H 'Content-Type: application/json' \
      -d "{\"title\":\"$marker is on the compose smoke\",\"body\":\"the chief smoke test\"}" "$base/api/tasks")" ||
      fail "[chief] could not file the marker task"
    task_id="$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); print(d.get("id") or d.get("task", {}).get("id") or "")' "$task")"
    [ -n "$task_id" ] || fail "[chief] the task API answered no id: $task"
  fi

  # The admin turns the chief on.
  loc="$(curl -sS -o /dev/null -D - -H "Cookie: $cookie" -H "Origin: $base" --data 'on=1' "$base/account/chief" | tr -d '\r' | sed -n 's/^[Ll]ocation: //p')"
  case "$loc" in *chief=saved*) ;; *) fail "[chief] turning the chief on answered Location: $loc" ;; esac
  local deadline=$(( $(date +%s) + 300 ))
  until st="$(supervisor_status)" && [ "$(status_field state <<<"$st")" = running ] && [ "$(status_field ready <<<"$st")" = True ]; do
    [ "$(date +%s)" -lt "$deadline" ] || fail "[chief] the chief never became running and ready: $st"
    sleep 3
  done
  echo "ok   [chief] turned on: the supervisor runs the chief, ready ($(status_field generation <<<"$st"))"

  # The session cannot read its spec (its turn bearer); its instructions it can.
  if dcc exec -T -u 1000:1000 chief cat /run/muster-spec/chief/spec.json >/dev/null 2>&1; then
    fail "[chief] uid 1000 (the agent) reads spec.json"
  fi
  dcc exec -T -u 1000:1000 chief cat /etc/claude-code/CLAUDE.md 2>/dev/null | grep -q '^# muster supervisor' ||
    fail "[chief] uid 1000 cannot read the managed CLAUDE.md"
  dcc exec -T chief cat /run/muster-spec/chief/spec.json >/dev/null 2>&1 || fail "[chief] the supervisor cannot read spec.json (positive control)"
  echo "ok   [chief] the agent reads its CLAUDE.md and not its spec; the supervisor reads the spec"

  # The loop: muster → the chief → the CLI → muster's proxy → the fake model →
  # a tool call over MCP to muster → real board data → the model → the reply.
  local reply="" tries=0
  while :; do
    reply="$(curl -sS -m 180 -H "Authorization: Bearer $(hook)" -H 'Content-Type: application/json' \
      -d '{"message":"Who is on what right now?"}' "$base/api/agents/chief/messages")"
    grep -q '"reply"' <<<"$reply" && break
    tries=$((tries + 1)); [ "$tries" -lt 6 ] || fail "[chief] the chief never answered: $reply"
    sleep 10
  done
  # ⚠ THE CHECK, AND ITS OWN CONTROL. reply_names prints whether the reply
  # carries a marker; it is shown to say no for one nobody wrote, so a check
  # that matched anything could not pass here.
  reply_names() { python3 -c 'import json,sys; r=json.loads(sys.argv[1]).get("reply",""); sys.exit(0 if ("SEEN:" in r and sys.argv[2] in r) else 1)' "$1" "$2"; }
  if reply_names "$reply" "MARK-nobodywrotethis"; then fail "[chief] the reply check matches a marker nobody wrote"; fi
  reply_names "$reply" "$marker" || fail "[chief] the chief's reply does not carry the marker from the real tool result: $reply"
  echo "ok   [chief] the chief's reply carries $marker, which only the board held: muster's tool result went through"

  # The muster tools the model is offered are exactly the chief's pre-allowed
  # ones (agentspec.ComposeChiefAllowedMCPTools, as muster serves them here):
  # never task_comment, task_set_status, … — tools it could not run.
  local led
  led="$(fake_ledger)" || fail "[chief] could not read the fake model's ledger"
  # EQUAL, not a subset: an allowed tool that stopped being served is red too.
  # This stack sets no MUSTER_SESSION_ROUTING, so route_to_session is not
  # served; it is expected exactly when the env file turns routing on.
  local routing=0
  grep -qx 'MUSTER_SESSION_ROUTING=1' "$tmp/env" && routing=1
  python3 - "$led" "$routing" <<'PY' || fail "[chief] the chief's offered muster tools are not exactly its pre-allowed set: $led"
import json, sys
expected = {"sessions_overview", "fleet_list", "fleet_find", "focus_search", "fleet_report", "tasks_list", "task_get", "attention_list",
            "ask_owner"}
if sys.argv[2] == "1":
    expected.add("route_to_session")
offered = {n[len("mcp__muster__"):] for r in json.loads(sys.argv[1]) for n in r.get("tool_names") or []
           if n.startswith("mcp__muster__")}
assert offered == expected, f"offered {sorted(offered)}, want exactly {sorted(expected)} (extra {sorted(offered - expected)}, missing {sorted(expected - offered)})"
print(f"ok   [chief] the model is offered exactly the pre-allowed muster tools this stack serves: {sorted(offered)}")
PY

  # task_comment, which it is not offered, named anyway (the fake does): the
  # CLI refuses it, the turn ends, and it does not run.
  # chief_say sends one chat turn and prints the reply. A "busy" answer means
  # the session was still finishing the previous turn and this one never ran
  # (nothing was sent to the model), so it is sent again, for up to 60s; any
  # other answer is returned as it is.
  chief_say() {
    local out n=0
    while :; do
      out="$(curl -sS -m 150 -H "Authorization: Bearer $(hook)" -H 'Content-Type: application/json' \
        -d "$1" "$base/api/agents/chief/messages")" || { printf '%s' "$out"; return 1; }
      grep -q '"type\\":\\"busy\\"\|another turn is already being driven' <<<"$out" || { printf '%s' "$out"; return 0; }
      n=$((n + 1)); [ "$n" -lt 12 ] || { printf '%s' "$out"; return 0; }
      sleep 5
    done
  }
  reply="$(chief_say "{\"message\":\"Now comment on it, please. TASK-${task_id:-0}\"}")" || {
    chief_diagnostics
    fail "[chief] a turn naming an unoffered tool did not end within 150s: ${reply:-no reply}"
  }
  python3 -c 'import json,sys; r=json.loads(sys.argv[1]).get("reply",""); sys.exit(0 if r.startswith("COMMENT-RESULT:error:") else 1)' "$reply" ||
    fail "[chief] a call to the unoffered task_comment did not end in an error: $reply"
  # And it did not run: the task holds no comment from it. (The call was a
  # valid task_comment on the marker task, so a run would have left one.)
  if [ -n "${task_id:-}" ]; then
    got="$(curl -fsS -H "Authorization: Bearer $(hook)" "$base/api/tasks/$task_id")" || fail "[chief] GET /api/tasks/$task_id"
    if grep -q 'fake-llm comment that must never land' <<<"$got"; then fail "[chief] the unoffered task_comment ran: $got"; fi
  fi
  echo "ok   [chief] the unoffered task_comment, called anyway, is refused and leaves no comment"

  # An offered tool the chief does NOT pre-allow: its prompt is denied at once
  # (nobody can answer one in this container), so the turn ends, saying so,
  # instead of hanging. The reply is the fake's report of the error tool result.
  reply="$(chief_say '{"message":"Now touch the file, please."}')" || {
    chief_diagnostics
    fail "[chief] an un-allowed tool's turn did not end within 150s (a prompt left hanging?): ${reply:-no reply}"
  }
  python3 -c 'import json,sys; r=json.loads(sys.argv[1]).get("reply",""); sys.exit(0 if r.startswith("BASH-RESULT:error:") and "deni" in r.lower() else 1)' "$reply" ||
    fail "[chief] an un-allowed tool's turn did not end denied: $reply"
  if dcc exec -T chief test -e /tmp/fake-llm-touch-must-never-land; then fail "[chief] the denied Bash touch ran"; fi
  echo "ok   [chief] an un-allowed tool (Bash touch) is denied and the turn ends, not hangs"

  # The provider saw only the pinned model and the owner's key.
  led="$(fake_ledger)" || fail "[chief] could not read the fake model's ledger"
  python3 - "$led" "$orkey" <<'PY' || fail "[chief] the fake model's ledger: $led"
import json, sys
led, key = json.loads(sys.argv[1]), sys.argv[2]
msgs = [r for r in led if r.get("path", "").startswith("/v1/messages")]
assert msgs, "no /v1/messages request reached the provider"
assert not [r for r in led if r.get("unexpected")], f"unexpected paths: {[r['path'] for r in led if r.get('unexpected')]}"
assert all(r["model"] == "deepseek/deepseek-v4.1-flash" for r in msgs), sorted({r["model"] for r in msgs})
assert all(r["authorization"] == "Bearer " + key and not r["x_api_key"] for r in msgs), "a request carried another credential"
assert any(r["tool_result"] and r["answered"].startswith("text:SEEN:") for r in msgs), "no request carried the tool result"
print(f"ok   [chief] {len(msgs)} model request(s), each pinned to deepseek/deepseek-v4.1-flash and carrying the owner's key only")
PY

  # Off idles it: the CLI stops, the container stays, and the model hears nothing more.
  loc="$(curl -sS -o /dev/null -D - -H "Cookie: $cookie" -H "Origin: $base" --data 'on=0' "$base/account/chief" | tr -d '\r' | sed -n 's/^[Ll]ocation: //p')"
  case "$loc" in *chief=saved*) ;; *) fail "[chief] turning the chief off answered Location: $loc" ;; esac
  deadline=$(( $(date +%s) + 90 ))
  until st="$(supervisor_status)" && [ "$(status_field state <<<"$st")" = off ]; do
    [ "$(date +%s)" -lt "$deadline" ] || fail "[chief] the chief did not stop: $st"
    sleep 2
  done
  if left="$(dcc exec -T chief pgrep -a -u 1000 -f claude 2>/dev/null)"; then
    # What is left, whose child it is, what the supervisor and muster say.
    echo "---- uid 1000 processes matching claude ----"; echo "$left"
    echo "---- every process (pid ppid user args) ----"; dcc exec -T chief ps -eo pid=,ppid=,user=,args= 2>&1 || true
    echo "---- supervisor status ----"; supervisor_status || true
    echo "---- spec.json generation/replicas ----"
    # Those three fields only: the spec also holds the turn bearer.
    dcc exec -T chief grep -oE '"(generation|replicas|epoch)":[^,]*' /run/muster-spec/chief/spec.json 2>&1 || true
    chief_diagnostics
    fail "[chief] a claude process is still running after Off: $left"
  fi
  local n1 n2
  n1="$(fake_ledger | python3 -c 'import json,sys; print(len(json.load(sys.stdin)))')"
  sleep 15
  n2="$(fake_ledger | python3 -c 'import json,sys; print(len(json.load(sys.stdin)))')"
  [ "$n1" = "$n2" ] || fail "[chief] the model was sent $((n2 - n1)) request(s) after Off"
  [ "$(docker inspect -f '{{.State.Running}}' "$(dcc ps -q chief)")" = true ] || fail "[chief] Off stopped the container"
  echo "ok   [chief] Off: the supervisor reads off, no claude process, no model request in 15s, the container still up"

  # Removing it, exactly as docs/chief.md "Removing it" says (step 3, the .env
  # edit, is this script's next phase starting from env.core).
  dcc rm -sf chief chief-init >/dev/null 2>&1 || fail "[chief] docker compose (with the add-on) rm -sf chief chief-init failed"
  [ -z "$(dcc ps -a -q chief chief-init 2>/dev/null)" ] || fail "[chief] the chief's containers are still there after rm -sf"
  dcc down >/dev/null 2>&1
  local v
  for v in chief-spec chief-instructions chief-data; do
    docker volume inspect "${PROJECT}_$v" >/dev/null 2>&1 || fail "[chief] there is no volume ${PROJECT}_$v to remove (the docs name it)"
  done
  docker volume rm "${PROJECT}_chief-spec" "${PROJECT}_chief-instructions" "${PROJECT}_chief-data" >/dev/null ||
    fail "[chief] the documented docker volume rm failed"
  for v in chief-spec chief-instructions chief-data; do
    if docker volume inspect "${PROJECT}_$v" >/dev/null 2>&1; then fail "[chief] ${PROJECT}_$v survived its removal"; fi
  done
  echo "ok   [chief] removed as docs/chief.md says: rm -sf chief chief-init, then down and the three volumes"
  dcc down -v --remove-orphans >/dev/null 2>&1
}

for phase in $PHASES; do
  case "$phase" in
    s3) phase_s3 ;;
    stt) phase_stt ;;
    chief) phase_chief ;;
    *) echo "unknown phase '$phase' in COMPOSE_UP_PROFILES (s3, stt, chief)" >&2; exit 2 ;;
  esac
done
echo "compose-up: PASS (optional phases: ${PHASES:-none})"
