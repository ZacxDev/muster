# claude-code-agent: an interactive Claude Code session in tmux, driven by ccd.
#
#   docker build -f images/claude-code-agent/Dockerfile -t claude-code-agent .
#   docker run --rm --tmpfs /data:rw,exec,mode=2777,uid=0,gid=1000 \
#     -e CC_SMOKE_VOLUME=fresh claude-code-agent cc-smoke
#
# (a tmpfs, not a named volume: docker copies an image's /data into an empty
# named volume, uid 1000 ownership included, which would hide what a fresh
# Kubernetes volume looks like)
#
# The build context is the REPOSITORY ROOT: ccd is built from this module
# (cmd/ccd), which is the point — its /v1/responses wire is tested against
# muster's own client in the same module, so the two cannot drift.

# The OPTIONAL named build context `hq`: a directory holding a statically
# linked `hq` CLI, the program ccd runs as the chief's HQ MCP server
# (cmd/ccd/hqmcp.go). A build that wants it passes
#
#   docker build --build-context hq=<dir holding only the hq binary> …
#
# and a build that does not (CI's smoke build, any plain `docker build`) gets
# this EMPTY stage instead: a named build context replaces the stage of the
# same name, and copying the root of an empty stage copies nothing. ccd then
# finds no `hq` on PATH and registers no HQ server.
#
# 🔴 THE DEFAULT STAGE IS NOT EMPTY, AND THAT IS LOAD-BEARING. With an EMPTY
# scratch stage, BuildKit served a plain build the cached `COPY --from=hq` layer
# of an earlier build that HAD the context (measured, docker 29.8): the "plain"
# image carried hq; `--no-cache` did not. The marker file gives the default
# stage content of its own, so its COPY can never share a cache key with a
# context's. It lands in /opt/hq inert (only a file named `hq` is linked).
FROM scratch AS hq
COPY images/claude-code-agent/hq-absent /hq-absent

FROM golang:1.26.12-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
# Again when the module proxy fails (bounded): one 502 of its failed whole CI runs.
RUN for try in 1 2 3 4; do \
      go mod download && exit 0; \
      echo "go mod download failed (try $try of 4)" >&2; sleep $((try * 5)); \
    done; exit 1
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /ccd ./cmd/ccd

# 🔴 node:22-slim + the npm package, NOT the curl-pipe native installer. The npm
# package ships the same native binary, the version is an exact registry pin
# resolved at build time (the native installer fetches from a URL at build time
# with nothing in this file to pin), and this is the combination the scoping
# experiments ran. Debian (not alpine) because the shipped binary is glibc-linked.
FROM node:22-bookworm-slim

# curl is for muster's connector proxy: an agent calls a platform's HTTP API as
# `curl -H "Authorization: Bearer $MUSTER_HOOK_TOKEN" "$MUSTER_CONNECT_URL/connect/<connector>/<host>/<path>"`,
# and muster replaces it with the credential (see cmd/ccd/connect.go). git goes
# through the proxy by routing `ccd serve` keeps in step with the agent's grants
# (`ccd connect-git` applies it at once). The real `gh` is NOT installed: it only speaks
# HTTPS to a fixed host, so it cannot be pointed at the plain-HTTP in-cluster proxy.
# 🔴 THE `gh` ON PATH IS ccd's SHIM (cmd/ccd/ghshim.go), linked below: the reads a
# script needs (`gh pr view --json`, `gh pr diff`, `gh api` GET) and ONE write, a task
# agent's `gh pr create --draft` on its own repository, all through the proxy with the
# pod's own token. Every other write is refused before anything is sent. A task agent
# that was told to open a draft pull request reached for gh and found none; an officer
# pod has it too, and its creates are refused (its row carries no repository of its
# own). cc-smoke checks.
#
# openssh-client is for a PRIVATE-repository worker pool's read-only deploy key
# (MUSTER_AGENT_CC_POOL_DEPLOY_KEYS): the pod's KEY HOLDER — this image, run as
# a second container under uid 1001, the only one the key is mounted into —
# reaches ssh.github.com:443 with it to mirror the repository and fetch each
# job's commits (internal/podagent deploykey.go). Nothing in the agent's own
# container is configured to use ssh.
#
# 🔴 PINNED. A floating CLI is a different program on every rebuild, and ccd parses
# that program's transcript and hook payloads. Bump deliberately, re-record the
# fixtures in cmd/ccd/testdata, and re-run the operator live check.
ARG CLAUDE_CODE_VERSION=2.1.296
ENV CLAUDE_CODE_VERSION=${CLAUDE_CODE_VERSION}

RUN apt-get update \
 && apt-get install -y --no-install-recommends tmux git ca-certificates procps curl openssh-client ripgrep \
 && rm -rf /var/lib/apt/lists/* \
 && npm install -g --no-audit --no-fund "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
 && npm cache clean --force \
 && claude --version | grep -F "${CLAUDE_CODE_VERSION}"

# opencode: the runtime of the chief's OpenRouter side chats, which ccd runs as
# a server per session beside the Claude Code CLIs (cmd/ccd/opencode.go).
#
# 🔴 PINNED BY VERSION AND DIGEST, like the CLI above: ccd drives its HTTP API
# (session create, prompt, messages, MCP status, interrupt) and generates its
# config, so a floating binary is a different program on every rebuild. Bump
# deliberately: the version, both digests (sha256 of upstream's release asset
# opencode-linux-<arch>.tar.gz, github.com/anomalyco/opencode), then
# `ccd opencode-check` (cc-smoke step 13) on the new binary. It is upstream's
# single bun-compiled, glibc-linked executable; it is not npm's opencode-ai,
# whose latest is still the archived v1 line. ripgrep (above) is on PATH
# because opencode's file tools use it.
ARG OPENCODE_VERSION=2.3.2
ARG OPENCODE_SHA256_AMD64=563b5d663637226b6e3bb4bb6803281bc39b0d2cd88db06d674b6420aab009b0
ARG OPENCODE_SHA256_ARM64=9d10185acdb72336e086e699ca363a6065f410fd3c1caed0dc8046e95ac06ccb
ARG TARGETARCH
ENV OPENCODE_VERSION=${OPENCODE_VERSION} \
    OPENCODE_DISABLE_AUTOUPDATE=1 \
    OPENCODE_DISABLE_MODELS_FETCH=1
RUN set -eu; \
    case "${TARGETARCH:-amd64}" in \
      amd64) asset=x64; sum="${OPENCODE_SHA256_AMD64}" ;; \
      arm64) asset=arm64; sum="${OPENCODE_SHA256_ARM64}" ;; \
      *) echo "no opencode release for ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    curl -fsSL -o /tmp/opencode.tgz "https://github.com/anomalyco/opencode/releases/download/v${OPENCODE_VERSION}/opencode-linux-${asset}.tar.gz"; \
    echo "${sum}  /tmp/opencode.tgz" | sha256sum -c -; \
    tar -xzf /tmp/opencode.tgz -C /usr/local/bin opencode; \
    rm -f /tmp/opencode.tgz; \
    chmod 0755 /usr/local/bin/opencode; \
    HOME=/tmp/opencode-version opencode --version | grep -F "${OPENCODE_VERSION}"; \
    rm -rf /tmp/opencode-version

# Codex: the runtime of a chat that its owner opened on it, which ccd starts for each turn
# (cmd/ccd/codex.go, docs/codex-containers.md). It is upstream's app-server package, a
# directory of static binaries that find each other by their places in it, and not the
# `codex` command: it cannot be signed in, and nothing here holds a login for it.
#
# 🔴 PINNED BY VERSION AND DIGEST, like opencode above: ccd speaks its JSON-RPC and writes
# its config. Bump deliberately: the version and both digests (of upstream's release asset
# codex-app-server-package-<target>.tar.gz, github.com/openai/codex), then
# `ccd codex-check` (cc-smoke) on the new binary, which also proves that a repository's own
# .codex still changes nothing.
ARG CODEX_VERSION=0.180.0
ARG CODEX_SHA256_AMD64=16c2e25259ffa3d225efabef97df62222e121c37f0c14e25e08d98d0c1ef6351
ARG CODEX_SHA256_ARM64=0b32b8f991453c5fd558e357eead3db600e8933c17d62c206a40e3c7cdcfae88
ENV CODEX_VERSION=${CODEX_VERSION}
RUN set -eu; \
    case "${TARGETARCH:-amd64}" in \
      amd64) target=x86_64; sum="${CODEX_SHA256_AMD64}" ;; \
      arm64) target=aarch64; sum="${CODEX_SHA256_ARM64}" ;; \
      *) echo "no Codex release for ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    curl -fsSL -o /tmp/codex.tgz "https://github.com/openai/codex/releases/download/rust-v${CODEX_VERSION}/codex-app-server-package-${target}-unknown-linux-musl.tar.gz"; \
    echo "${sum}  /tmp/codex.tgz" | sha256sum -c -; \
    mkdir -p /opt/codex; \
    tar -xzf /tmp/codex.tgz --no-same-owner -C /opt/codex; \
    rm -f /tmp/codex.tgz; \
    ln -s /opt/codex/bin/codex-app-server /usr/local/bin/codex-app-server; \
    codex-app-server --version | grep -F "${CODEX_VERSION}"

# Nix: an agent's toolchain, fetched on demand. The image carries no Go, make,
# python3 or compiler, and an agent cannot apt-get (uid 1000, no root); with Nix
# it runs `nix develop` in a repository that has a flake, or
# `nix shell nixpkgs#go nixpkgs#gnumake …` in one that does not, and the
# packages come from the public binary cache over HTTPS. That needs public
# egress (DNS and TCP 443), which a task agent's pod has and an EGRESS-LOCKED
# pod does not: an officer instance, or a worker of a locked or deploy-key
# pool. Only agents with public egress are told to use it (internal/api
# mcpToolchainNote); in a locked pod nix runs but cannot fetch.
#
# 🔴 SINGLE-USER, OWNED BY uid 1000. There is no daemon and no root at run
# time, so /nix belongs to the agent's own user. `sandbox = false` and no
# build-users-group: the pod has no user namespaces and no build users; a build
# runs as uid 1000 in the open, like any other process the agent starts.
# filter-syscalls is off because installing its seccomp filter is not
# guaranteed inside a container's own seccomp profile.
#
# 🔴 THE STORE IS IN THE IMAGE, NOT ON THE /data VOLUME: a pod restart
# downloads again what the last one fetched. Nix refuses a /nix that is a
# symlink, the binary cache only serves paths under /nix/store, and a bind or
# subPath mount at /nix is a provisioner change (both drivers) — so persisting
# the store is its own change. What a restart costs is the download, not
# correctness.
#
# 🔴 PINNED BY VERSION AND DIGEST, like opencode above: upstream's release
# tarball (releases.nixos.org), its sha256 checked before it is unpacked. Bump
# deliberately: the version and both digests, then cc-smoke's Nix step.
ARG NIX_VERSION=2.35.6
ARG NIX_SHA256_AMD64=b12ab64a291e41846b9da37b7f56eafa7683deaa267bafb2ed43440ab2f45f13
ARG NIX_SHA256_ARM64=1f177b572baadf8c09750028f047fe943a3615a34f3e4a43927367a1e0120801
ENV NIX_VERSION=${NIX_VERSION}
COPY images/claude-code-agent/nix.conf /etc/nix/nix.conf
RUN set -eu; \
    case "${TARGETARCH:-amd64}" in \
      amd64) sys=x86_64-linux; sum="${NIX_SHA256_AMD64}" ;; \
      arm64) sys=aarch64-linux; sum="${NIX_SHA256_ARM64}" ;; \
      *) echo "no Nix release for ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    apt-get update; \
    apt-get install -y --no-install-recommends xz-utils; \
    rm -rf /var/lib/apt/lists/*; \
    curl -fsSL -o /tmp/nix.tar.xz "https://releases.nixos.org/nix/nix-${NIX_VERSION}/nix-${NIX_VERSION}-${sys}.tar.xz"; \
    echo "${sum}  /tmp/nix.tar.xz" | sha256sum -c -; \
    mkdir -p /tmp/nix-unpack; \
    tar -xJf /tmp/nix.tar.xz -C /tmp/nix-unpack; \
    src="/tmp/nix-unpack/nix-${NIX_VERSION}-${sys}"; \
    nix="$(sed -n 's/^nix="\(\/nix\/store\/[a-z0-9]*-nix-[^"]*\)"$/\1/p' "$src/install")"; \
    [ -n "$nix" ] && [ -x "$src/store/${nix#/nix/store/}/bin/nix" ] || { echo "no nix store path in the installer" >&2; exit 1; }; \
    mkdir -p /nix/store /nix/var/nix; \
    cp -a "$src/store/." /nix/store/; \
    "$nix/bin/nix-store" --load-db < "$src/.reginfo"; \
    for b in "$nix"/bin/*; do ln -s "$b" "/usr/local/bin/$(basename "$b")"; done; \
    chown -R 1000:1000 /nix; \
    rm -rf /tmp/nix.tar.xz /tmp/nix-unpack; \
    nix --version | grep -F "${NIX_VERSION}"

# The `hq` context (above) lands in its own directory, and ONLY a file named
# `hq` is linked onto PATH: anything else a context carries stays inert, and
# nothing in it can replace ccd or the entrypoint. Absent, /opt/hq is empty.
COPY --from=hq / /opt/hq/
RUN if [ -e /opt/hq/hq ]; then chmod 0755 /opt/hq/hq && ln -s /opt/hq/hq /usr/local/bin/hq; fi
COPY --from=build /ccd /usr/local/bin/ccd
RUN ln -s /usr/local/bin/ccd /usr/local/bin/gh
COPY images/claude-code-agent/settings.json /etc/ccd/settings.json
COPY images/claude-code-agent/credentials.sh /usr/local/lib/cc/credentials.sh
COPY --chmod=0755 images/claude-code-agent/entrypoint.sh /usr/local/bin/cc-entrypoint
COPY --chmod=0755 images/claude-code-agent/smoke.sh /usr/local/bin/cc-smoke
COPY --chmod=0755 images/claude-code-agent/deploykey-smoke.sh /usr/local/bin/cc-deploykey-smoke

# /data is the persistent volume's mount point: the CLI's config (credentials from
# /login, settings, and the session transcripts `--resume <id>` resumes) and the
# workspace both live under it. Kept as two sibling directories so the config
# never sits inside a repository a session might commit.
#
# DISABLE_AUTOUPDATER: the version is pinned above, and the global npm prefix is
# not writable by uid 1000 anyway.
ENV CLAUDE_CONFIG_DIR=/data/claude \
    CCD_WORKSPACE=/data/workspace \
    DISABLE_AUTOUPDATER=1 \
    HOME=/home/node
RUN install -d -o 1000 -g 1000 -m 0700 /data /data/claude /data/workspace

# uid/gid 1001 is a deploy-key pool's KEY HOLDER (internal/agentspec
# DeployKeyHolderUID): the second container that alone mounts the key. It
# needs a passwd entry because OpenSSH refuses to run for a uid without one
# ("No user exists for uid 1001", exit 255). No login shell and no home: the
# holder's ssh reads no ~/.ssh (-F /dev/null, explicit UserKnownHostsFile and
# IdentityFile, StrictHostKeyChecking=yes, so it never writes known_hosts).
# cc-deploykey-smoke checks it on this image.
RUN groupadd -g 1001 muster-keyholder \
 && useradd -u 1001 -g 1001 -M -d /nonexistent -s /usr/sbin/nologin muster-keyholder

# uid 1000 is the base image's `node` user.
USER 1000:1000
# 🔴 NOT /data/workspace. A container runtime creates a missing WORKDIR as ROOT,
# AFTER mounting volumes: on a fresh volume at /data that made /data/workspace
# root-owned, mode 0755 (fsGroup sets only its group), and every agent with a
# repository crash-looped on `ccd seed: mkdir /data/workspace/<repo>: permission
# denied` (0.49.0). `ccd seed` creates the workspace as uid 1000 and replaces
# such a root-owned EMPTY directory on volumes those images already started on
# (cmd/ccd/seed.go ensureWritableDir); the entrypoint then cd's into
# CCD_WORKSPACE, and ccd starts the CLI there, so the CLI's working directory —
# the key its transcripts are filed under — is unchanged.
WORKDIR /
EXPOSE 18789
ENTRYPOINT ["/usr/local/bin/cc-entrypoint"]
