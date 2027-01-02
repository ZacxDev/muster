# syntax=docker/dockerfile:1

# muster's server image.
#
# 🔴 THREE STAGES, AND THE FIRST ONE EXISTS ENTIRELY TO MAKE A SILENT FAILURE
# LOUD. web/static/app.css is `go:embed`ed, so the Go build cannot start without
# it — and Tailwind CANNOT FAIL THE WAY YOU NEED IT TO. A content entry that
# matches nothing is not an error and not a non-zero exit: Tailwind emits a
# smaller, perfectly valid stylesheet and exits 0. Measured on this tree with a
# glob deliberately pointed at a directory that does not exist: 5,594 valid bytes
# instead of the real ~38,000, exit code 0, no warning. The page then renders
# unstyled wherever that stylesheet is SERVED — a container, typically — while
# looking correct on the machine the build ran on. The first report is "it looks
# broken in prod".

# ⚠ MULTI-ARCH: the css and build stages run on the BUILD platform
# (`--platform=$BUILDPLATFORM`) and the Go binaries are cross-compiled for
# TARGETARCH, so `docker buildx build --platform linux/amd64,linux/arm64`
# emulates nothing — the runtime stage only COPYs. A plain `docker build` sets
# both to the host's platform, so it is unchanged.

# --- Stage 1: build and VERIFY the Tailwind stylesheet ----------------------
FROM --platform=$BUILDPLATFORM node:20-alpine AS css
WORKDIR /app
# ⚠ bash IS NOT OPTIONAL. The Makefile sets `SHELL := /usr/bin/env bash` and
# css-check's recipe is a bash script; alpine ships busybox ash and no bash, so
# without this the stage fails with a shell error that says nothing about CSS.
RUN apk add --no-cache make bash
COPY package.json ./
RUN npm install --no-audit --no-fund

# 🔴 EVERY PATH IN tailwind.config.js's `content` ARRAY MUST BE COPIED INTO THIS
# STAGE, AND A MISSING COPY IS EXACTLY THE SILENT CASE ABOVE. The globs scan
# internal/ui/**/*.go (where essentially every class is written) and
# internal/api/login.go (the one document rendered outside internal/ui — the
# sign-in page, which nothing else would notice losing).
COPY tailwind.config.js tailwind.pages.config.js Makefile ./
COPY web/ ./web/
# The pages content document's committed stylesheet, which css-check compares
# against a fresh build (its one content entry, markdown.go, is in internal/ui).
COPY internal/pages/content_theme.css ./internal/pages/content_theme.css
COPY internal/ui/ ./internal/ui/
COPY internal/api/login.go ./internal/api/login.go
# The gotrue-mode sign-in, claim and account pages (accounts PR 4).
COPY internal/api/login_gotrue.go ./internal/api/login_gotrue.go
# The invite/reset pages and the admin pages (accounts PR 5).
COPY internal/api/login_invite.go ./internal/api/login_invite.go
COPY internal/api/admin.go ./internal/api/admin.go
COPY internal/api/api_tokens.go ./internal/api/api_tokens.go
COPY internal/api/flows.go ./internal/api/flows.go
COPY internal/api/attention_ask_page.go ./internal/api/attention_ask_page.go

# 🔴 `make css-check`, NOT A HAND-ROLLED `test -s` PLUS A grep. That target
# already owns this verification, and it checks TWO things this Dockerfile must
# not restate:
#
#   1. the build still REACHES the views — it rebuilds into a scratch file and
#      asserts every class in CSS_REQUIRED_CLASSES is present. Each of those
#      classes is written in exactly one place and is reachable through exactly
#      one content entry, so each is a positive control for one glob rather than
#      a sample of the whole. A zero on any of them is the silent case.
#   2. the COMMITTED web/static/app.css is byte-identical to what those views
#      produce (`cmp`, not a parsed diff summary — parsing another tool's output
#      makes its format a dependency). A stale committed stylesheet would embed
#      cleanly and serve last month's classes.
#
# Restating either check here would be a second copy of a predicate, which this
# project's own notes record as wrong at N-1 of N sites. The copy that would rot
# is this one: the Makefile is what contributors run.
#
# ⚠ TAILWIND IS PINNED BY package.json AND INVOKED THROUGH IT. The Makefile's
# TAILWIND defaults to `npx --yes tailwindcss@3`, which would fetch from the
# network mid-build; overriding it to the installed binary keeps this stage
# hermetic and keeps the version the same one `npm install` resolved.
RUN make css-check TAILWIND=./node_modules/.bin/tailwindcss

# --- Stage 2: build the static Go binaries ----------------------------------
FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine AS build
WORKDIR /src
RUN apk add --no-cache git
COPY go.mod go.sum ./
# Again when the module proxy fails (bounded): one 502 of its failed whole CI runs.
RUN for try in 1 2 3 4; do \
      go mod download && exit 0; \
      echo "go mod download failed (try $try of 4)" >&2; sleep $((try * 5)); \
    done; exit 1
COPY . .
# The verified stylesheet, so //go:embed web/static succeeds against the file
# stage 1 proved rather than the one that happened to be in the context.
COPY --from=css /app/web/static/app.css ./web/static/app.css
ARG VERSION=dev
# Set by BuildKit to the platform being built (linux/amd64, linux/arm64).
ARG TARGETOS
ARG TARGETARCH

# The one binary (docs/design/three-components.md): the client, `muster
# server` and `muster host`, from cmd/muster. The image runs its server role.
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags="-s -w -X github.com/ZacxDev/muster/internal/api.BuildVersion=${VERSION}" \
    -o /muster ./cmd/muster

# 🔴 THE OLD PATHS ARE SYMLINKS TO IT, AND LIVE DEPLOYMENTS USE BOTH. A binary
# invoked as muster-server runs the server role and one invoked as
# muster-migrate runs the migrator, arguments untouched (cmd/muster/roles.go,
# argv[0] dispatch), so every `exec … /muster-server show-secret …` line, the
# Compose file's healthcheck and the Kubernetes migrate init containers that
# run `/muster-migrate` keep working. The runtime image is distroless (no
# shell, no ln), so the links are made here; COPY of a directory keeps them.
RUN mkdir -p /out/links && ln -s muster /out/links/muster-server && ln -s muster /out/links/muster-migrate

# The agent-side CLI, served to dispatched agents over GET /agent/muster so they
# can work their task with `muster agent task …` instead of hand-rolled curl.
#
# 🔴 BUILT HERE, FROM THE SAME SOURCE TREE — BUT NOT STAMPED WITH ${VERSION},
# AND THE DIFFERENCE IS VISIBLE TO AN OPERATOR. The `ldflags` below carry no
# `-X`, so this binary keeps `main.buildVersion`'s in-source default and
# `muster --version` inside an agent answers `dev` while the server it talks to
# answers ${VERSION} from /health. The two are the same SOURCE by construction;
# they are not the same reported version, and `GET /agent/muster` advertises
# `X-Muster-Version: api.BuildVersion` — the SERVER's value, which describes the
# serving process and not these bytes (see internal/api/agent_cli.go).
#
# The practical consequence: every agent that fetches this CLI gets warnSkew's
# version note on every command, because the client says `dev` and the server
# says a release. Closing that means adding
# `-X main.buildVersion=${VERSION}` here, with a CI step asserting the in-image
# binary reports it; that is deliberately a separate change, because the
# assertion is red until the stamp lands.
#
# CGO_ENABLED=0 is load-bearing: the target is the agent's own image, not this
# Alpine builder, so the binary must carry no dynamic loader dependency.
#
# 🔴 -tags muster_client_only: the CLIENT ALONE, without the server and host
# roles (cmd/muster/roles_full.go is left out), so every dispatched agent
# downloads about 8 MB rather than the one binary's ~100. `server` and `host`
# answer that they are not in this build.
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -tags muster_client_only \
    -ldflags="-s -w" \
    -o /muster-client ./cmd/muster

# The preview gateway (docs/configuration.md, "muster-preview"): a separate
# process, run from this same image with the container command
# `/muster-preview` (and its host-token subcommands through `kubectl exec`/
# `docker exec`). It never runs inside muster-server.
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags="-s -w" -o /muster-preview ./cmd/muster-preview

# The usage ping's collector (docs/usage-ping.md#the-collector): like the
# preview gateway, a separate service run from this same image with the
# container command `/muster-ping-collector`. muster-server never runs it.
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags="-s -w" -o /muster-ping-collector ./cmd/muster-ping-collector

# The server's state directory (MUSTER_STATE_DIR in the Compose stack: its
# generated secrets, internal/cmd/server/bootsecrets.go). Made here because the
# runtime image has no shell; copied below owned by nonroot.
# 🔴 THE OWNER IS THE POINT. Docker initialises an EMPTY named volume from the
# image's directory at its mount path, ownership and mode included, so a fresh
# `secrets` volume is born writable by the server (uid 65532). 0755, not 0700:
# an older docker-compose.yml on a fresh volume has Postgres (uid 70) read its
# password file from this same directory.
RUN mkdir -p /out/state && chmod 0755 /out/state
# Where the Compose stack mounts Postgres's socket volume (DATABASE_URL's
# host=/run/postgresql). Postgres's own image makes that volume (its directory
# is mode 3777) when Postgres's container is created first, as Compose does;
# this one, sticky and world-writable as well, makes the same volume usable by
# Postgres (uid 70) if this image's container ever populates it first.
RUN mkdir -p /out/pgsocket && chmod 1777 /out/pgsocket

# --- Stage 3: minimal runtime ------------------------------------------------
# distroless/static includes CA certificates, which the GitHub calls need.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /muster /muster
# /muster-server and /muster-migrate -> muster (see the build stage).
COPY --from=build /out/links/ /
COPY --from=build /muster-preview /muster-preview
COPY --from=build /muster-ping-collector /muster-ping-collector
# 🔴 THE PATH IS api.defaultAgentCLIPath, AND THE CONSTANT'S COMMENT SAYS THE
# LAYOUT IS SET "IN THE SAME REPO AS THIS CONSTANT". This line is what makes
# that sentence true. Read at request time by GET /agent/muster; never executed
# in this image.
COPY --from=build /muster-client /agent-cli/muster
COPY --from=build --chown=65532:65532 /out/state /run/muster-secrets
COPY --from=build /out/pgsocket /run/postgresql
# MUSTER_PORT's default. See internal/cmd/server/config.go.
EXPOSE 8105
USER nonroot:nonroot
# The image is distroless (no shell, no curl), so the probe is the server's own
# `healthcheck` subcommand: exit 0 only when /readyz answers 200. See
# internal/cmd/server/selfcmds.go.
HEALTHCHECK --interval=10s --timeout=6s --start-period=20s --retries=6 \
    CMD ["/muster", "server", "healthcheck"]
# The server role. A container command (Compose's `command:`, Kubernetes'
# `args:`) is appended as before: `compose-init`, `show-secret …`. One that
# replaces the entrypoint with /muster-server reaches the same role.
ENTRYPOINT ["/muster", "server"]
