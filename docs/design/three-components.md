# Design: three components — server, host, client

**Status: in progress.** PRs 1 to 4 of [the plan](#sequenced-pull-requests)
are built: the server initialises itself (PR 1, #1123), one binary with the
`server` and `host` roles (PR 2, #1146), releases and the host install use
it (PR 3, #1157), and a machine joins by an owner's approval in the browser
(PR 4, [mirroring.md](../mirroring.md#join-a-machine-from-the-browser)). PRs
5a and 5b, the chief on a host behind `MUSTER_CHIEF_RUNTIME=host`, are built
([5a](#as-built-pr-5a), [5b](#as-built-pr-5b)). The rest is proposed. The operator set the goal and four decisions
([below](#the-goal-and-the-decisions-already-made)); the rest is the
recommended design, with the questions still open listed at the end, each with
a recommendation.

Where this page says how muster works today, it cites files at commit
`0e3971985`, and the code is the authority ([decisions.md](../decisions.md)).
A claim nothing here confirmed is marked **UNVERIFIED**. Sizes were measured
on that commit with `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"`
(the flags the Dockerfile uses) on linux/amd64; compressed sizes are
`gzip -9`.

## Summary

- **Today a first deploy touches 6 binaries, 6 images, 11 compose services,
  8 volumes and 27 release assets.** The default install uses fewer of them,
  but it still runs 3 containers (one of them a one-shot), pulls 2 images and
  puts 2 binaries on every machine. Turning the chief on adds a 914 MB image,
  2 containers, 3 volumes, a network and 4 `.env` lines.
- **The target is three roles in one binary, `muster`:** `muster server`
  (the web UI, phone app and API, served from the container image),
  `muster host` (today's `muster-mirror`) and the client commands (today's
  `muster` CLI). Postgres is the one dependency. The default Compose file is
  two services, `muster` and `postgres`; the default Helm install is already
  that ([kubernetes.md](../kubernetes.md#install)).
- **The server already migrates itself** at every boot, under a Postgres
  advisory lock (`cmd/muster-server/main.go`, `buildApp` → `db.Migrate`;
  `internal/db/migrate.go`, `MigrationLockKey`). `muster-migrate` is already
  a development fixture (its own header says so). What is left is moving
  `muster-init`'s secret generation into the server's boot and removing the
  Postgres password from the Compose stack ([below](#postgres-auto-managed)).
- **The chief becomes a session on a host**, started and bound by muster the
  way host officers already are ([officers-on-hosts.md](officers-on-hosts.md)).
  The `claude-code-agent` container stays as an optional mode.
- **Extras leave the default** (speech-to-text, S3, GoTrue, the preview
  gateway, Kubernetes dispatch, Tailscale). Each becomes an add-on with its
  own doc. For each one this page marks it as **add-on**, **plugin candidate**
  or **drop candidate**, for the operator to choose.
- **Size:** one binary with all three roles is **97.3 MB** (29.3 MB
  compressed), measured with a throwaway probe. Today's server is 93.7 MB
  (27.9 MB), so the combined binary is about 3.6 MB bigger than the server
  alone. A host today downloads 27.3 MB (10.7 MB compressed) for its two
  binaries. With one binary it downloads the full 97.3 MB, which is 18.6 MB
  more compressed. Build tags are recommended for one copy only: the CLI
  muster serves to dispatched agents ([below](#binary-size)).
- **Seven pull requests**, each shippable and reversible on its own
  ([the plan](#sequenced-pull-requests)).

## The goal and the decisions already made

The operator's goal: an inventory and audit of every component it takes to
run muster, reduced to **the server, the daemon that connects a host to the
server, and the client**, so that a deployment is as simple as possible to
get online.

Decisions (binding on this design):

1. **One `muster` binary, three roles:** `muster server`, `muster host`
   (today's muster-mirror) and the client commands (today's `muster` CLI).
   The server serves the web UI and the phone app. Every machine downloads
   the same file.
2. **Postgres stays, auto-managed.** It is the one dependency. The server
   migrates itself and generates its own secrets on first start, so
   `muster-init` and `muster-migrate` are no longer separate steps. The
   default Compose file is the server plus Postgres.
3. **The chief runs on a host.** It becomes a session on a machine running
   the host daemon (Claude Code or opencode in tmux, like any agent), and the
   server knows which session is the chief. By default no chief container or
   image is needed. The container stays available as an optional mode.
4. **Extras are optional add-ons, outside the default:** the speech-to-text
   images (stt-cohere, stt-whisper), S3 (Silo), GoTrue, the preview gateway
   (muster-preview), ccd with Kubernetes dispatch, and Tailscale. None of
   them is in the default Compose file or the default install, and each has
   its own doc. For each one, this page says whether it could become a plugin
   or be dropped, and the operator chooses.

Out of scope: work already in flight elsewhere, which this page references
rather than repeats ([below](#related-work-in-flight)).

## Inventory

"Survives" says what happens to each item under the target: **kept** (as
it is), **merged** (into the one binary), **add-on** (out of the default,
with its own doc), **gone**, or **operator's choice** (see
[Extras](#extras-one-by-one)).

### Binaries (`cmd/`)

| binary | what it is | who runs it | required? | stripped size (gzip) | survives |
|---|---|---|---|---|---|
| `muster-server` | The API, the web UI and the phone app (embedded, `web/static.go`), the mirror hub and the background loops. It migrates the database at boot. Subcommands: `compose-init`, `show-secret`, `healthcheck`, `mirror token …`, `vapid generate`, the account commands (`invite`, `user …`, `app …`) (`cmd/muster-server/main.go`, `main()`). | the deployment (container image only; no release binary, by decision: `scripts/release-build.sh`, "NO SERVER BINARY") | yes | 93.7 MB (27.9 MB) | merged: `muster server` |
| `muster-mirror` | The host daemon. It lists tmux windows, keeps an outbound WebSocket to muster, serves the loopback MCP endpoint, and handles agent spawn, previews, jobs and opencode. Subcommands: `ask`, `opencode-pair`, `opencode`, `agent-spawn-log`. | every machine whose sessions you want to see | yes, per host | 19.7 MB (7.5 MB) | merged: `muster host` |
| `muster` | The CLI client for the JSON API (cobra): `task`, `agent`, `chief`, `token`, `whoami`, `flow`, `route`, `plugins`, `officer`, `job`, `doctor`, `tenant`, `nudge`, `pr-session`, `asks`. The image also carries a copy at `/agent-cli/muster` for dispatched agents (`GET /agent/muster`). | operators, scripts, agents | yes (`muster doctor` is the install's check) | 7.6 MB (3.2 MB) | kept: the root of the one binary |
| `muster-migrate` | Applies the schema; holds the row-level-security rollback flags `--rls-off` and `--rls-on`. Its header calls it "a CI and development fixture, not a deploy step". | CI, developers, the RLS runbook ([schema.md](../schema.md)) | no | 10.5 MB (3.6 MB) | the binary leaves the image (`/muster-migrate` stays as a symlink to `/muster`); the RLS flags are also `muster server db rls-off`/`rls-on` |
| `muster-preview` | The preview gateway ([previews.md](../previews.md)). The image carries it, but neither the Compose file nor the Helm chart runs it ([configuration.md](../configuration.md#muster-preview-the-preview-gateway): "nothing runs it yet"). | an operator who sets up previews | no | 17.1 MB (6.5 MB) | operator's choice |
| `ccd` | The supervisor inside the `claude-code-agent` image: Claude Code in tmux, exposed as an agent runtime (`serve`, `hook`, `seed`, `approve`, `compose`, `compose-epoch`). | Kubernetes agent pods; the Compose chief container | no | 15.8 MB (6.1 MB) | add-on (stays in its image) |
| `muster-suggest-eval`, `muster-toolctx-calibrate` | Developer tools: the suggested-replies eval and a token-estimate calibrator. | developers | no; not shipped | not measured | kept, not shipped |
| `muster-ping-collector` | The usage ping's collector, added by [#1082](https://github.com/ZacxDev/muster/pull/1082) (not on `main` yet). The operator chose to keep it in the image. It is the project's own service, not something a deployer runs. | the project | no | not measured | kept in the image; not counted as a deployment component |

### Container images

| image | built from | contents | in default compose? | size | survives |
|---|---|---|---|---|---|
| `ghcr.io/zacxdev/muster` | `Dockerfile` (distroless/static, nonroot), amd64 and arm64 | `/muster-server` (entrypoint), `/muster-migrate`, `/muster-preview`, `/agent-cli/muster` | yes (`muster`, `muster-init`) | about 131 MB uncompressed (a locally pulled 0.298.0) | kept, as `/muster` with `ENTRYPOINT ["/muster","server"]`, plus a `/muster-server` symlink |
| `ghcr.io/zacxdev/claude-code-agent` | `images/claude-code-agent/Dockerfile` (node:22-bookworm-slim), amd64 only | `ccd`, Claude Code, opencode, tmux, git, ripgrep, ssh | no (`chief` profile) | about 914 MB uncompressed (a locally pulled recent build) | add-on (the optional chief container; Kubernetes agents) |
| `ghcr.io/zacxdev/muster-stt-cohere` | `images/stt-cohere/Dockerfile` (pytorch CUDA runtime), amd64, tags only | a GPU speech-to-text server | no (`stt-cohere` profile) | not measured (the base image alone is several GB, UNVERIFIED) | operator's choice |
| `ghcr.io/zacxdev/muster-stt-nemotron` | `images/stt-nemotron/Dockerfile`, amd64, tags only | a NeMo speech-to-text server | no (not referenced by compose, the chart or the user docs; only [meetings.md](meetings.md)) | not measured | operator's choice (drop candidate from the release) |
| `postgres:16-alpine` | third party | the database | yes | not measured | kept: the one dependency |
| `ghcr.io/speaches-ai/speaches:0.8.3-cpu` | third party, pinned by digest | CPU faster-whisper | no (`stt` profile) | not measured | add-on |
| `pgsty/silo` | third party, pinned by digest | S3 store for attachments | no (`s3` profile) | not measured | operator's choice |
| GoTrue | third party (Helm `gotrue.yaml`; Compose uses an override, [auth.md](../auth.md)) | per-user accounts | no | not measured | add-on |

### Compose services, profiles, volumes and networks (`deploy/docker-compose.yml`)

| item | default? | what it is | survives |
|---|---|---|---|
| `postgres` | yes | The database. Its password comes from `muster-init`'s file. | kept |
| `muster` | yes | The server. It migrates on every boot. | kept |
| `muster-init` | yes (one-shot, runs as root, no network) | `muster-server compose-init`: writes the secrets and checks the server's configuration before anything starts ([below](#what-muster-init-does-today-and-where-each-duty-goes)) | **gone** (its work moves into the server's boot) |
| `stt-whisper-init`, `stt-whisper` | profile `stt`/`stt-whisper` | CPU dictation (speaches) and its volume chown | add-on |
| `stt-cohere` | profile `stt-cohere` | GPU dictation | operator's choice |
| `s3` | profile `s3` | Silo plus bucket creation | operator's choice |
| `chief-init`, `chief` | profile `chief` | the chief container and its volume setup | add-on (optional chief mode) |
| volume `secrets` | yes | `muster-init`'s generated files | kept, written by the server |
| volume `pgdata` | yes | Postgres data | kept |
| volumes `hf-cache`, `whisper-cache`, `s3-data` | with their profiles | model caches, the store's data | go with their add-on |
| volumes `chief-spec`, `chief-instructions`, `chief-data` | with `chief` | the chief's spec, instructions and home | go with the chief add-on |
| network `chief` | always declared | the chief's own network, which muster joins | goes with the chief add-on |

The `muster` service mounts the two chief spec volumes and adds groups 1000
and 1001 **even when the chief is off** (`deploy/docker-compose.yml`, the
`muster` service's `volumes` and `group_add`). Under the target that wiring
moves to the chief add-on.

### Helm chart (`charts/muster/templates`)

| template | default? | survives |
|---|---|---|
| `deployment.yaml`, `service.yaml`, `serviceaccount.yaml`, `secret.yaml` (generated once, kept by `lookup`) | yes | kept |
| `postgres.yaml` | yes (`postgres.enabled: true`) | kept |
| `ingress.yaml` (and `httpRoute`) | no | kept (exposure is the chart's job) |
| `gotrue.yaml`, `s3.yaml`, `stt.yaml` | no | add-on (see [open question 6](#open-questions)) |
| `rbac.yaml`, `admission-policy.yaml`, `agent-runtime-configmap.yaml` | no (`agents.enabled: false`) | add-on (Kubernetes dispatch) |

With no values file the chart already renders the target: the server (one
replica, Recreate; the schema pins `replicas` to 1) and Postgres
([kubernetes.md](../kubernetes.md#install)). The chart changes only where the
image does (the entrypoint; `/muster-migrate` stays, as a symlink, below).

### Host prerequisites

| prerequisite | needed on | required? | survives |
|---|---|---|---|
| `curl`, `tar`, `uname`, `sed`, `grep`, `sha256sum`/`shasum` | every machine (install.sh) | yes | kept |
| `tmux` | every host | yes (muster shows tmux windows) | kept |
| Docker Engine and Compose v2, with the user able to run it | the hub | yes | kept (hub only) |
| systemd user session with linger (Linux), or launchd (macOS) | every host | yes, so the host daemon survives logout | kept; the unit runs `muster host` |
| Tailscale, MagicDNS, HTTPS certificates, `tailscale set --operator` | the hub, the phone, other machines | no (only to reach muster from other devices) | add-on doc |
| `qrencode` | the hub | no (the doctor's QR code) | kept, optional |
| Claude Code, opencode 2+, Codex or Gemini CLI | every host the person runs agents on | the person's own tools | kept; the host chief needs Claude Code or opencode |

### Environment variable families

| family | read by | count (approx.) | survives |
|---|---|---|---|
| `DATABASE_URL`, `MUSTER_*` server settings (plus `_FILE` twins of five secrets) | the server | about 280 names in [configuration.md](../configuration.md), most of them optional features | kept, unchanged |
| `MUSTER_MIRROR_*`, plus `TMUX`, `TMUX_TMPDIR`, `XDG_*`, `CLAUDE_CONFIG_DIR` | the host daemon | about 45 | kept, unchanged (see [open question 3](#open-questions)) |
| `MUSTER_API_URL`, `MUSTER_TOKEN`, `MUSTER_TENANT`, `MUSTER_AGENT_CREATE_TOKEN` (and `~/.muster/muster.env`) | the client | 4 | kept |
| `CCD_*` | ccd | 28 | add-on |
| `MUSTER_URL`, `PREVIEW_*`, `STATE_DIR`, `PLUGIN_TOKENS_FILE` | muster-preview | about 12 | operator's choice |
| `OTEL_*`, `MUSTER_FARO_*`, `MUSTER_TRACE_SAMPLE_RATIO` | server, host | about 13 | kept, optional |
| Compose-only: `MUSTER_VERSION`, `MUSTER_IMAGE`, `MUSTER_BIND`, `MUSTER_HTTP_PORT`, `COMPOSE_PROFILES`, `POSTGRES_PASSWORD`, `S3_STORE_SECRET_KEY`, `HF_TOKEN`, `STT_COHERE_IMAGE`, `CHIEF_IMAGE` | `docker-compose.yml` | 10 | `POSTGRES_PASSWORD` gone from the default; the add-on ones move to their add-on files |
| install.sh: `MUSTER_DIR`, `MUSTER_BIN`, `MUSTER_PACKAGE(_SUDO, _DOWNGRADE)`, `MUSTER_MIRROR_HOST`, `MUSTER_LINGER`, `MUSTER_JOIN_URL`, `MUSTER_MIRROR_INTERACTIVE`, `MUSTER_MIRROR_ADOPT`, `MUSTER_PRINT_PASSWORD`, and test-only ones | `deploy/install.sh` | about 15 | kept |

### Published artifacts (one release)

`scripts/release-build.sh` checks the asset set against a literal list of
**27 files**:

| artifact | count | survives |
|---|---|---|
| `muster-mirror_{linux,darwin}_{amd64,arm64}.tar.gz` | 4 | kept during the deprecation period, now holding the one binary under the old name ([compatibility](#backwards-compatibility)); then gone |
| `muster_{linux,darwin}_{amd64,arm64}.tar.gz` | 4 | kept; the one binary |
| `muster_windows_{amd64,arm64}.zip` (`muster.exe`) | 2 | kept; the one binary (`host` refuses on Windows, as `muster-mirror` cannot run there today) |
| `muster_linux_{amd64,arm64}.{deb,rpm}` | 4 | kept; the one package |
| `muster-mirror_linux_{amd64,arm64}.{deb,rpm}` | 4 | gone (the `muster` package `Provides`/`Replaces` it) |
| `muster.rb`, `muster-mirror.rb` (Homebrew tap), `muster.json` (Scoop) | 3 | `muster.rb` gains `depends_on "tmux"`; `muster-mirror.rb` becomes a deprecated alias, then gone |
| `docker-compose.yml`, `env.example`, `install.sh`, `INSTALL.md`, `checksums.txt` | 5 | kept |
| `muster-<version>.tgz` (Helm chart) | 1 | kept |
| **total** | **27** | **18** after the deprecation period (22 during it) |

Images are published too (four of our own, above). The flake builds
`muster-cli`, `muster-migrate`, `muster-mirror` and a migrator image
([cli.md](../cli.md#other-binaries)); under the target it builds `muster`,
with `muster-mirror` as a compatibility symlink.

### Counts: today and the target

| | today: everything | today: default install | target: default install |
|---|---|---|---|
| binaries we ship | 6 (+1 in #1082) | 2 on each host, 1 in the server container (the image carries 4) | **1** everywhere (the image carries 1, plus the collector) |
| images we publish | 4 | 1 pulled (`muster`) | 1 |
| images pulled at install | up to 6 | 2 (`muster`, `postgres`) | 2 |
| containers in Compose | 11 services | 3 (one is a one-shot running as root) | **2** |
| volumes | 8 | 2 (`secrets`, `pgdata`) | 2 |
| secrets generated | 6 files | 6 files (Postgres password, `database_url`, UI password, hook token, VAPID pair) | 4 (UI password, hook token, VAPID pair); no database password ([below](#the-postgres-password)) |
| release assets | 27 | | 18 |
| things to install on another machine | 2 binaries + a token minted on the hub's terminal | | 1 binary + an approval in the browser (with [PR 4](#sequenced-pull-requests)) |
| turning the chief on | profile, 4 `.env` lines, a 914 MB image, 2 containers, 3 volumes, a network | | pick a machine in Account → Chief |

## Audit: what makes the first deploy harder than it needs to be

Measured from `INSTALL.md`, `deploy/install.sh`, `deploy/docker-compose.yml`
and the chart at the commit above.

### The hub, through INSTALL.md

| | today |
|---|---|
| shell blocks the agent runs, required path | 3 (Step 0 preflight, Step 2 install, Step 5 doctor) |
| more for the phone and other machines (Step 3) | 2, plus a 7-item checklist for the phone |
| questions in Step 1 | 5, plus every `ASK UP FRONT` line Step 0 prints: up to 9 kinds (curl/tar/tmux, Docker install, the docker group, Tailscale install, Tailscale sign-in, MagicDNS and HTTPS, the Tailscale operator, `qrencode`, linger) |
| actions only the person can do | answer, approve `sudo`, log out and in again after joining the docker group, open the Tailscale sign-in link, change two admin-console settings, run `show-secret` in their own terminal |
| install.sh's own steps | 5 (preflight, refuse foreign installs, start the stack, install two binaries and the user service, run the doctor); at most 2 `[y/N]` prompts, usually none |
| images pulled | 2 |
| containers started | 3 (`muster-init` runs as root and exits) |
| ports | 8105 published on loopback; Postgres 5432 and the chief's 8106 stay on Compose networks |

### Another machine

Today a joining machine needs a token minted **on the hub**:
`docker compose … exec muster /muster-server mirror token create <host>`,
run over `ssh` or pasted in by the person, then written to
`~/.config/muster-mirror/token`. Only after that does Step 2 run. This is the
one place where the guide makes the person work in a terminal on a second
machine. Minting has no HTTP route **on purpose**
(`cmd/muster-server/mirror_cli.go`): a token minted with the shared hook
token would let anything holding that token reach the operator's terminals.
Team hosts can already be minted in the browser (`/teams/<id>/hosts`).

**Built (PR 4):** `muster host join <url>` prints a code, an owner approves it
on Account → Hosts in a browser session with a fresh sign-in (never the hook
token, an access key or any other bearer credential), and the token is minted
as that owner and handed only to the waiting command. Minting on the hub's
terminal still works. As built:
[mirroring.md](../mirroring.md#join-a-machine-from-the-browser).

### By hand ([quickstart-local.md](../quickstart-local.md#by-hand-from-a-clone))

6 commands: clone, `compose up`, `show-secret`, download the
`muster-mirror` tarball, mint the token through `docker compose exec`, run
`muster-mirror` with three flags.

### The chief ([features.md](../features.md#chief))

Today: add `chief` to `COMPOSE_PROFILES`, set `MUSTER_CHIEF_RUNTIME=compose`,
`MUSTER_CONNECTOR_ENCRYPTION_KEY` and a credential (a `claude setup-token`
or the OpenRouter key), `up -d --wait` (which pulls a 914 MB amd64-only
image), then **Account → Chief → Turn the chief on**. Removing it takes four
more steps, because taking the profile out does not stop the container.
Limits: admin only, no Terminal view, no `muster chief replace`, amd64 only.

### What is harder than necessary, in order of cost

1. **Joining a machine needs the hub's terminal** (ssh or a paste). This is
   the only cross-machine manual step.
2. **The chief is a separate image and 4 settings.** It is the largest
   download by far, and the only feature that needs the connector key in
   Compose.
3. **Three containers where two would do.** `muster-init` is the step whose
   failure people see first ("the stack did not come up … logs muster-init"),
   and the Postgres password is the source of the one refusal the guide spends
   a whole section on ([quickstart-local.md](../quickstart-local.md#the-database-password)).
4. **Two binaries on every machine, each with its own flag style, config
   directory and release assets.** Single-dash Go flags for the mirror,
   cobra for the CLI.
5. **Tailscale is part of the main path.** Up to 4 of the 9 `ASK UP FRONT`
   kinds are for Tailscale. Step 1 always asks question 2 (phone and other
   machines) and drops those lines only when the answer is no. Step 0 probes
   Tailscale on every run.
6. **The Compose file is 667 lines**, about 240 of them for profiles and
   their comments, and Compose interpolates every service whether or not its
   profile is on (`deploy/docker-compose.yml`, the comment on `stt-cohere`).

What is **not** a problem: install.sh already automates the hub end to end,
every secret is already generated, the server already migrates itself, and
the chart's default is already server plus Postgres. The target removes
moving parts. It does not rescue a broken install.

### Current and target step counts

| path | today | target |
|---|---|---|
| hub, agent shell blocks (required) | 3 | 3 (Step 0, Step 2, Step 5) |
| hub, Step 1 questions (localhost only) | 5 + up to 9 `ASK UP FRONT` kinds | 5 (the Tailscale question replaced by "may muster start agents here?", which the host chief needs) + up to 5 kinds (no Tailscale on the main path) |
| hub, containers / images / one-shots | 3 / 2 / 1 | 2 / 2 / 0 |
| joining machine, blocks | 4 (Step 0, Step 1, mint on the hub, Step 2) + Step 5 | 3 (Step 0, Step 2 prints a code, Step 5); the person approves in the browser |
| joining machine, actions on the hub's terminal | 1 (ssh or paste) | 0 |
| by hand | 6 commands | 4: `compose up`, `show-secret`, download `muster`, `muster host --url …` (with the browser approval) |
| chief on | profile + 4 lines + 914 MB + toggle | choose a machine + toggle |

## Target architecture

### One binary, three roles

```text
muster                         the client (today's CLI), unchanged
muster server                  run the server (today's muster-server)
muster server show-secret …    today's  muster-server show-secret …
muster server healthcheck      today's  muster-server healthcheck
muster server host-token …     today's  muster-server mirror token …   ("mirror token" kept as an alias)
muster server vapid generate   today's  muster-server vapid generate
muster server invite|user|app  today's  muster-server invite|user|app …
muster server db rls-off|rls-on  today's muster-migrate --rls-off|--rls-on
muster host                    run the host daemon (today's muster-mirror, every flag unchanged)
muster host ask                today's  muster-mirror ask
muster host opencode-pair      today's  muster-mirror opencode-pair
muster host opencode           today's  muster-mirror opencode
muster host spawn-log          today's  muster-mirror agent-spawn-log
muster host join <url>         new: ask the hub for a token in the browser (PR 4)
```

- **No name collides.** The client's top-level verbs (`task`, `agent`,
  `chief`, `token`, `whoami`, `flow`, `route`, `plugins`, `officer`, `job`,
  `doctor`, `tenant`, `nudge`, `pr-session`, `asks`) do not include `server`
  or `host`. `muster token` (personal API tokens) and `muster server
  host-token` (host credentials, which need the database) stay apart on
  purpose, for the reason `mirror_cli.go` gives.
- **Each role keeps its own flag parser.** `server` and `host` are cobra
  commands with `DisableFlagParsing`. They hand their arguments to today's
  code unchanged, so `muster host -url … -interactive` parses exactly as
  `muster-mirror -url … -interactive` does. Go's `flag` package accepts
  `--url` as well, so the flags also look right under `muster host`. Nothing
  in `muster-mirror`'s flag set changes.
- **Code layout.** `cmd/muster-server` and `cmd/muster-mirror` become
  packages `internal/cmd/server` and `internal/cmd/host`, each exporting
  `Main(args []string) int`. `cmd/muster` registers them. During the
  deprecation period, thin `cmd/muster-server` and `cmd/muster-mirror` mains
  call the same functions. The move is mechanical: the probe below did exactly
  this by renaming `package main` and `func main` and nothing else.
- **argv[0] dispatch.** When the binary is invoked as `muster-server` or
  `muster-mirror` (a symlink), it behaves as `muster server` or
  `muster host`. This is what keeps every existing install, unit file, hook
  and document working ([compatibility](#backwards-compatibility)).

### Configuration per role

Unchanged. The server is configured by environment only
([configuration.md](../configuration.md)). The host reads `MUSTER_MIRROR_*`
and `~/.config/muster-mirror/env`. The client reads `~/.muster/muster.env`
and `MUSTER_API_URL`/`MUSTER_TOKEN`. Each role reads only its own family,
so one binary holding all three changes no setting's meaning. Renaming
`MUSTER_MIRROR_*` to `MUSTER_HOST_*` is
[open question 3](#open-questions); the recommendation is not to rename.

### The server image

```dockerfile
COPY --from=build /muster /muster
COPY --from=build /out/links/ /          # muster-server -> muster (a symlink made in the build stage)
COPY --from=build /muster-client /agent-cli/muster   # client-only build, below
ENTRYPOINT ["/muster", "server"]
HEALTHCHECK CMD ["/muster", "server", "healthcheck"]
```

- The image is distroless, so the symlink is made in the build stage. `COPY`
  of a directory keeps symlinks.
- The separate migrator binary leaves the image, but the path
  `/muster-migrate` stays, as a second symlink to `/muster` (argv[0] dispatch
  runs the migrator with its `--rls-off`/`--rls-on` flags): live Kubernetes
  deployments run `/muster-migrate` as their migrate init container, and
  removing the path would break them on upgrade (PR 2). `/muster-preview`
  leaves the image unless the operator keeps previews in the one binary
  ([open question 7](#open-questions)).
- `#1082`'s `/muster-ping-collector` stays, as the operator chose.
- `docker compose exec muster /muster-server show-secret ui-password` keeps
  working through the symlink. The new spelling is
  `exec muster /muster server show-secret ui-password`.

### The host install

install.sh downloads **one** archive, `muster_<os>_<arch>.tar.gz`, installs
`~/.local/bin/muster` and a `~/.local/bin/muster-mirror -> muster` symlink,
and writes the unit with `ExecStart=<bin>/muster host`. With
`MUSTER_PACKAGE=deb|rpm` it installs the one `muster` package, which ships
`/usr/bin/muster` and the `/usr/bin/muster-mirror` symlink and declares
`Provides: muster-mirror`, `Replaces: muster-mirror` and
`Conflicts: muster-mirror` (an rpm: `Provides` and `Obsoletes`), so the
package manager removes the old package. As built (PR 3) these are
**unversioned**: no release after it builds a muster-mirror package, so every
installed one is older, and a version bound would not match a real old package
from the dry run's placeholder 0.0.0. install.sh installs an older release's two
packages `muster` first, so going back to one from the one package works. Homebrew's `muster` formula gains
`depends_on "tmux"` and installs the symlink. `muster-mirror.rb` becomes a
formula that depends on `muster` and prints a deprecation caveat. Scoop and
the Windows zip ship `muster.exe`. There, `muster host` refuses with the
same message `install.sh` prints on Windows today.

### Binary size

| build | stripped | gzip -9 |
|---|---|---|
| `muster-server` today | 93.7 MB | 27.9 MB |
| `muster-mirror` today | 19.7 MB | 7.5 MB |
| `muster` today | 7.6 MB | 3.2 MB |
| **one binary, all three roles (probe)** | **97.3 MB** | **29.3 MB** |

**How the probe was built:** the three `main` packages were copied into
throwaway packages, with `package main` renamed and `func main` renamed to
`Main`, and one `main` dispatched on an environment variable. The build was
checked to reach all three: the host role printed `muster-mirror dev (tunnel
protocol 2)`, the client printed its version, and the server's
`show-secret` gave its own refusal. The probe was then deleted.
`go list -deps` agrees with the measurement. The host role adds 16 packages
the server does not already link (`internal/mirrorhost`, `opencodehost`,
`previewhost`, `termscreen`, `fsnotify` and others). The client role adds
cobra, pflag and `encoding/csv`. Everything else (pgx, OpenTelemetry,
client-go, the standard library) is already in the server. Most of the 97 MB
is the server's own code and client-go.

What it costs:

- **A host's download** grows from 10.7 MB to 29.3 MB compressed, once per
  release per machine. On disk it grows from 27.3 MB to 97.3 MB.
- **The Windows zip** grows from 3.2 MB to 29.3 MB, for a CLI-only platform.
- **`GET /agent/muster`**, the CLI every dispatched agent fetches, would grow
  from 7.6 MB to 97.3 MB **per agent** if it served the one binary. This is
  the one place where size is a real problem.

**Recommendation:** one binary everywhere, with **one** exception. Build the
copy at `/agent-cli/muster` with `-tags muster_client_only`, which leaves out
the files that register `server` and `host`. That is the client alone,
about 7.6 MB, from the same `cmd/muster` source. It is not a release
artifact. Do not use build tags anywhere else. A second published flavour
would bring back the "which download?" question this design removes. The
Windows zip is [open question 8](#open-questions).

### Backwards compatibility

| what exists today | how it keeps working | for how long |
|---|---|---|
| `muster-mirror` on PATH, in unit files, in launchd plists, in `crontab`s | the `muster-mirror` symlink, argv[0] dispatch | the deprecation period (N releases, [open question 4](#open-questions)) |
| `muster-mirror ask` registered as a Claude Code hook in users' `settings.json` | the same symlink; argv[0] dispatch passes `ask` through | longer than the rest: it lives in configuration muster does not own. Recommend keeping the symlink indefinitely, plus a `muster doctor` warning that names the line to change |
| `muster-mirror.service` and `muster-mirror@<tenant>.service` units, `journalctl -u muster-mirror`, the doctor's `mirror-service` check | install.sh keeps the unit **names** and changes only `ExecStart` (to `muster host`). Renaming the units is a separate, later step ([open question 5](#open-questions)) | until the unit rename, if any |
| `~/.config/muster-mirror/` (env, token, mcp-secret, attempt code, previews.json), `~/.muster/` | unchanged paths | indefinitely: renaming them buys nothing |
| `/muster-server …` in compose files, docs, `kubectl exec` runbooks, INSTALL.md's `show-secret` lines | the `/muster-server` symlink in the image | the deprecation period |
| an **older `docker-compose.yml`** (with `muster-init` and `command: compose-init`) running a newer image (`MUSTER_VERSION` pinned higher) | `compose-init` stays as a hidden alias that behaves exactly as today, and the server reads the files it wrote | the deprecation period. `x-muster-min-version` is raised in the new file, so a new file never runs an old image |
| an **older install.sh joining a newer hub** (it downloads the hub's release's `muster-mirror_<os>_<arch>.tar.gz`, `deploy/install.sh`, the join path) | the release keeps publishing `muster-mirror_*` tarballs, holding the one binary named `muster-mirror` | the deprecation period. This is why the 4 legacy tarballs survive it |
| `muster-mirror` deb/rpm installed | the `muster` package `Replaces`/`Provides` it | permanent metadata, harmless |
| `muster-migrate --rls-off` in the schema runbook | `muster server db rls-off`. `cmd/muster-migrate` stays as a development fixture for CI | the runbook changes in PR 2 |
| the flake's `muster-mirror` and `muster-cli` attributes | kept as aliases of `muster` | the deprecation period |

**Upgrading an existing install** is the normal update: re-run Step 2
(install.sh). It swaps the two binaries for one plus a symlink, keeps every
settings line, rewrites `ExecStart`, and restarts the unit. The Compose stack
gets the new `docker-compose.yml`. The old `muster-init` container is left
behind, exited: install.sh's `up -d --wait --quiet-pull` passes no
`--remove-orphans` today, so PR 1 adds it (it removes only containers of
this compose project whose service is no longer in the file).

## Postgres, auto-managed

### What already happens

- **Self-migration exists.** `buildApp` connects, retrying for 30 s
  (`cmd/muster-server/dbconnect.go`, `dbConnectBudget`), then calls
  `db.Migrate`. That takes a session advisory lock (`pg_advisory_lock`,
  `MigrationLockKey`, released on an uncancellable context), applies each
  embedded `internal/db/migrations/*.sql` in its own transaction, and refuses
  a skipped migration. Two processes booting at once are serialised by the
  lock.
- **No setting turns it off**, and nothing in the chart runs migrations
  separately. There is no init container, Job or hook for them.
- **Replicas:** the chart pins one server replica (`values.schema.json`,
  `"const": 1`), because the sweeps have no leader gate and some state is per
  process (the mirror hub, the officers' PR queue). The migration lock is
  already safe for more than one replica. The rest of the server is not, and
  this design does not change that.

So the migration half of the decision is already true. The work is the
**secrets** half and the **Postgres password**.

### What muster-init does today, and where each duty goes

`runComposeInit` (`cmd/muster-server/secretfiles.go`), step by step:

| # | today | target |
|---|---|---|
| 1 | Parses `-dir`, `-database-url` (a template with `{password}`), `-owner`, `-postgres-owner`, `-postgres-data` | The server knows its state directory (`MUSTER_STATE_DIR`, default `/run/muster-secrets` in the image, so the existing volume is used as it is) |
| 2 | `MkdirAll(dir)`, then an exclusive `flock` on `dir/.lock` (it warns and goes on unlocked where flock is unsupported) | The same lock, taken **only when something must be generated**. On an existing install every file is already there, so nothing is written and the root-owned lock file is never opened |
| 3 | Plans every file **before** writing any | The same |
| 4 | Postgres password: keep the file; refuse a `POSTGRES_PASSWORD` that differs from it; use the env value with no file; refuse when `pgdata` already holds a cluster but no password is known; otherwise generate one | **Gone** from the default stack ([below](#the-postgres-password)). Kept only inside the `compose-init` alias, for old compose files |
| 5 | Rebuilds `database_url` from the template on every run | Gone. The default `DATABASE_URL` is a constant socket URL in the compose file. Helm builds its own |
| 6 | `ui_password`: generated once (`randomSecret(18)`) unless the env var is set | The server, at boot, the same rule |
| 7 | `hook_token`: hex of 32 random bytes, once, unless set | The server, at boot, the same rule |
| 8 | VAPID pair: once, unless either VAPID variable is set **or** `POSTGRES_PASSWORD` is set (an install from before generated secrets keeps its own push setting) | The server, at boot. The `POSTGRES_PASSWORD` condition is kept as written, because it is how a pre-generation install is recognised |
| 9 | Runs the server's own `loadConfig` → `validate` → `browserAuthRefusal` against the planned files, and exits 1 **before writing** when the configuration would be refused | The server validates first and generates second. A refusal still writes nothing. The difference is that the process exiting **is** the server, so Compose restarts it. `up --wait` still fails, and install.sh's message names `muster` instead of `muster-init` |
| 10 | Writes atomically (temp file, mode 0400, chown, rename) | The same, without the chown (the server is the owner) |
| 11 | Prints the new UI password once, on a line tagged `[muster-secret]`, which install.sh and INSTALL.md filter out | **Recommend: print the command that shows it, never the password.** This closes the leak [quickstart-local.md](../quickstart-local.md#what-muster-generated) warns about (the password left in a container log that may be shipped elsewhere). `show-secret` is already the documented way to read it |

**Where the generated secrets live: on the `secrets` volume, as files, as
they do today.** The alternative was a table in Postgres. It was rejected for
three reasons:

- it would put the admin credential (the hook token) and the UI password in
  every database backup;
- `show-secret` would need the database;
- Helm already generates these values into a Kubernetes Secret, and a
  database copy would give each one two sources.

So `show-secret` keeps working unchanged (it reads the env value or its
`_FILE`). **On Kubernetes** nothing changes: the chart's Secret supplies every
value, so the server finds nothing to generate. Generation runs only for a
value that is unset in the environment, missing from its `_FILE`, **and**
whose state directory is writable. When the directory is read-only and a
value is missing, the server refuses with a message naming the variable.

**A new volume has to be writable by the server.** The server runs as uid
65532. Docker initialises an empty named volume from the image's directory
at that path, ownership included. So the image creates `/run/muster-secrets`
owned by `nonroot`, and a fresh volume is born writable.

### The Postgres password

Postgres reads its password only when it creates the cluster. Today that
means something has to write the password **before** Postgres first starts,
which is why `muster-init` exists and why `postgres` depends on it. The
server cannot be that writer, because the server needs the database. Three
options:

| option | how | for | against |
|---|---|---|---|
| **A. Postgres makes its own password** | a 3-line `entrypoint:` in the `postgres` service writes `postgres_password` if missing, then `exec docker-entrypoint.sh postgres`; the server reads it through a `MUSTER_DATABASE_PASSWORD_FILE` | the smallest change, and the password stays | the logic moves into compose shell, where no Go test reaches it; one more file and one more variable |
| **B. The server writes it, Postgres waits for the file** | `postgres` depends on `muster` being *started*, and its entrypoint loops until the file exists; the server tolerates the database not being up yet (it already retries for 30 s) | the logic stays in Go | a dependency cycle in spirit, a shell loop anyway, and a fresh install whose server crash-loops leaves Postgres waiting with no message of its own |
| **C. No password: a Unix socket** (recommended) | Postgres listens on its socket, shared with `muster` through a volume, plus `127.0.0.1` inside its own container for the healthcheck; the socket uses the image's local `trust` rule; `DATABASE_URL=postgres:///muster?host=/run/postgresql&user=muster` | removes a secret, the "`POSTGRES_PASSWORD` differs" refusal and its runbook; no other container can reach the database at all (today the STT and S3 containers share its network); existing installs connect the same way | a shared socket volume; the official image's `POSTGRES_HOST_AUTH_METHOD=trust` warning has to be read correctly (it is about `host` lines; here no `host` line is reachable from outside the container) |

Facts behind option C, and their limits:

- **The image's own entrypoint passes no `--auth-local`**, so `initdb`'s
  default `local all all trust` applies. The only `host` rule it adds is
  `host all all all <method>` (measured: `docker-entrypoint.sh` in
  `postgres:16`, lines 266-284 and 358). `postgres:16-alpine` uses the same
  script, but that was not measured: **UNVERIFIED**. Every existing install
  therefore already accepts socket connections without a password. The
  first PR has to check this on a real upgraded volume.
- **initdb's temporary server listens on the socket only**
  (`-c listen_addresses=''`, line 297). This is exactly why the healthcheck
  uses TCP (`deploy/docker-compose.yml`, the `pg_isready -h 127.0.0.1`
  comment). Option C keeps that healthcheck: Postgres also listens on
  `127.0.0.1` inside its own container, so `healthy` still means the real
  server is up. `muster` keeps `depends_on: postgres: service_healthy`, so
  it never meets the temporary server.
- **The socket directory** is mode `drwxrwsrwt` (3777) in `postgres:16`
  (measured), so uid 65532 can reach the socket. Docker copies the image's
  directory into an empty new named volume, and with it this mode. That the
  alpine image and a named volume shared between two containers behave the
  same was not measured: **UNVERIFIED**. The first PR's compose test covers
  it.

**Rollback** (any option): the previous release's `docker-compose.yml`
still works on an **upgraded** install, because the new server only adds
files and never removes `postgres_password` or `database_url`. A **fresh**
install made under option C has no password to roll back to. Its rollback is
`ALTER ROLE muster PASSWORD '<new>'` over the socket, the same value written
to `.env` as `POSTGRES_PASSWORD`, then the old file. The PR documents this in
[quickstart-local.md](../quickstart-local.md#the-database-password).

### The target `docker-compose.yml` (default part)

```yaml
x-muster-min-version: "<the release that ships this>"
services:
  postgres:
    image: postgres:16-alpine
    restart: unless-stopped
    command: ["postgres", "-c", "listen_addresses=127.0.0.1"]
    environment: { POSTGRES_USER: muster, POSTGRES_DB: muster, POSTGRES_HOST_AUTH_METHOD: trust }
    volumes: [pgdata:/var/lib/postgresql/data, pgsocket:/var/run/postgresql]
    healthcheck: { test: ["CMD-SHELL", "pg_isready -h 127.0.0.1 -U muster -d muster"], … }
  muster:
    image: ${MUSTER_IMAGE:-ghcr.io/zacxdev/muster}:${MUSTER_VERSION:-…}
    restart: unless-stopped
    depends_on: { postgres: { condition: service_healthy } }
    ports: ["${MUSTER_BIND:-127.0.0.1}:${MUSTER_HTTP_PORT:-8105}:8105"]
    environment:
      DATABASE_URL: postgres:///muster?host=/run/postgresql&user=muster
      # … the forwarded optional settings, unchanged …
    volumes: [secrets:/run/muster-secrets, pgsocket:/run/postgresql]
volumes: { secrets: {}, pgdata: {}, pgsocket: {} }
```

`POSTGRES_HOST_AUTH_METHOD: trust` with `listen_addresses=127.0.0.1` means
the `host` rule is reachable only from inside the Postgres container, where
`pg_isready` runs. Whether to also keep a password on that rule (option C
with a password) is part of [open question 1](#open-questions).

## The chief on a host

### How the chief is defined today

- **Identity:** a reserved agent name (`agents.ChiefName = "chief"`, or
  `chief-<id>` for any user but user 1; `internal/agents/names.go`), with
  one chief per owner (`agents_one_chief_per_owner`, migration 0009). It is
  created only by `POST /chief/provision` and `/api/chief/replace`, and
  switched on and off from Account → Chief (`chief_preferences`, migration
  0060).
- **Compose runtime** (`MUSTER_CHIEF_RUNTIME=compose`):
  `cmd/muster-server/composechief.go`, `applyComposeChief`, sets up the
  whole agent plane: the compose provisioner, the `hooks-sha256` gateway,
  the `claude-code` kind, the connect port 8106 and `http://muster:8105`.
  The driver (`internal/provision/compose`) never starts a container. It
  writes `chief/spec.json` and the instruction files into the `chief-spec`
  volume, and `ccd compose` inside the `chief` container starts and stops
  Claude Code. The credential is `MUSTER_CHIEF_CLAUDE_TOKEN`, or the owner's
  OpenRouter key through the LLM proxy. The Compose chief gets a fixed list of
  9 allowed MCP tools (`ComposeChiefAllowedMCPTools`).
- **Kubernetes runtime:** `internal/provision/k8s` renders a namespace and
  pod per agent from `MUSTER_AGENT_CC_IMAGE`.
- **Instructions:** `agentspec.ChiefInstructionsClaudeCode` (or
  `ChiefInstructionsCompose`), plus team and plugin sections, written as the
  managed policy file `/etc/claude-code/CLAUDE.md`.
- **Turns:** muster pushes each turn into ccd's gateway with a bearer the
  session cannot read (`internal/agentgateway`). The chief's chat in the web
  UI reads those turns.
- **Chief-only tools** live on the agent door, gated by `chiefOnly` in
  `toolsFor` and resolved by `isChiefAgent` (`internal/api/agent.go`):
  `ask_owner`, `sessions_overview`, `session_context`, `fleet_*`,
  `agent_dispatch`, `task_forward`, `reply_draft`, the routing and succession
  proposals, `answer_session_question`, officer control, and others.

### What already exists on hosts

- **The chief already starts agents on hosts** through the mirror
  (`-agent-spawn`), into a fresh worktree in the `agents` tmux session, with
  the host's own allow-list, rate limit and audit log
  ([chief-dispatch.md](chief-dispatch.md)).
- **Officers already run as host sessions** ([officers-on-hosts.md](officers-on-hosts.md),
  built). Each instance has an agent row that nothing provisions
  (`agents.runs_on_host`). Its window is bound by muster's **spawn record**,
  never by a tag (`hostSpawnBoundTo`). New turns are pasted in only while the
  host reports the window idle. A repository-less officer runs in a private
  scratch directory. Its tools are served on the mirror door through the same
  dispatcher as on the agent door, and a **step-up gate** applies on any
  machine that starts agents.
- **The mirror's MCP door explicitly withholds chief tools today**:
  "no chief tool (they are not listed, and serveMCP refuses an unlisted name)"
  (`internal/api/mirror_mcp.go`, the comment above `mirrorTools`). Since PR
  5a, the one exception is the host chief's own window
  ([below](#as-built-pr-5a)).

### What "a session on a host is the chief" requires

The recommended design reuses the host-officer machinery. It does not invent
a second binding.

1. **Designation (UI and API).** Account → Chief gains a **Runs on** choice:
   *a machine* (the default) or *a container* (Compose or Kubernetes, when
   configured). With *a machine*, it shows a picker of the owner's connected
   hosts that advertise `agent-spawn` (and `agent-close`). The choice is
   stored on `chief_preferences` (`runtime`, `host`). `POST /chief/provision`
   takes `{runtime: "host", host: "<name>"}`. The chief's agent row is
   created with `runs_on_host = true`, so no provisioner touches it.
2. **Starting it.** muster sends the host an `agent-spawn` of a new kind,
   `chief`, with no repository. The host starts it in a scratch directory,
   as it does for a repository-less officer. The spawn row records the
   window, and the window is the chief because **muster started it**. This
   follows the officer rule: a pane claiming to be the chief is not trusted.
   "Adopt a session I already have" is left out of v1 (see
   [open question 9](#open-questions)): any process holding the host's MCP
   secret can name any pane in its header, which is the hazard
   officers-on-hosts.md records as round 1's 🟡1.
3. **Instructions.** The host writes the chief's instructions as `CLAUDE.md`
   in the scratch directory, its working directory, so Claude Code loads it
   as project instructions. The kickoff names it (as
   `mirror.OfficerSpawnPreface` does for officers). When the plugin or team
   sections change, muster sends the new text, the host rewrites the file,
   and the next turn tells the chief to re-read it. For opencode the host
   writes `AGENTS.md` instead ([opencode-first-class.md](opencode-first-class.md)).
4. **Tools.** The mirror door serves the chief-only tools **only** to a call
   bound to the chief's spawn row, through the same `toolsFor`/`isChiefAgent`
   dispatch the agent door uses. That keeps one predicate, as host officers
   have, with a seam test that pins both doors to one tool set. The step-up
   gate already holds on every machine that starts agents
   ([mirroring.md](../mirroring.md#a-machine-that-starts-agents-is-step-up-gated)).
   The chief's own owner-authority actions go through it like everyone
   else's.
5. **Turns.** Chat messages from the web UI, plugin messages and other
   sessions' `chief_ask` are pasted into the window while the host reports it
   idle, stamped with the spawn id (officers' `Reprompt` path), and queued
   otherwise. **The chief's chat becomes the mirrored session's Rendered view**,
   which muster already draws for every Claude Code window.
   `chief_ask` from another session is synchronous today, because it waits
   for the gateway's turn. On a host it becomes ask-and-wait:
   - the asking session gets an id;
   - the chief answers with `answer_session_question`, which already exists;
   - the asker waits as `attention_wait` does.

   This is the largest new piece.
6. **Always on.** muster's reconciler (the officers' `Reconciler`, or a
   small copy of its loop) watches the chief's window in the host's listing.
   When the window is gone, it spawns it again, resuming the conversation
   (`claude --resume <id>`, the path `-resume-spawn` already uses),
   rate-limited by the host's own spawn rate. While the host is offline,
   Account → Chief says so, and `chief_ask` falls back to `attention_ask`.
   That is today's behaviour when the chief is off.
7. **Credentials.** The chief uses the host's own Claude Code login, or
   opencode's own provider settings. `MUSTER_CHIEF_CLAUDE_TOKEN` and the
   connector key are not needed for the host chief. The connect port, and
   with it the connector key, existed only for the container.
8. **Restart.** `chief_restart` closes the window (`agent-close`) and the
   reconciler starts it again, instead of asking a provisioner for a new pod.

### As built: PR 5a

PR 5a builds points 1, 2 and 4, behind a setting. Where this section left a
choice open, these are the ones made:

- **The opt-in is `MUSTER_CHIEF_RUNTIME=host`**, the value 5c makes the
  default. Unset, nothing below is offered anywhere, so a Compose container
  chief or a Kubernetes chief is exactly as before. An install that sets
  `compose` cannot also offer `host`.
- **Designation is Account → Chief → Runs on**, a picker of the owner's
  connected machines that can start the chief (claude found, a current
  `muster-mirror` with `-interactive -agent-spawn` that advertises the chief
  spawn kind, `SpawnReadiness.Chief`, which it does only with its MCP
  endpoint up), with why each other one cannot; an older one reads "update
  muster on this machine", and one whose endpoint is not up
  (`SpawnReadiness.ChiefNoMCP`) says so. `agent-close` is not required: nothing in 5a
  closes the chief's window. It posts to `POST /account/chief/host`, which
  takes a browser session **with step-up**: the same gate and window as
  approving a machine's join (`requireFreshSignIn`; operator decision, round
  0's Q2). The form confirms in place, as the join card does. Choosing a
  machine again while the recorded spawn is up there (its window listed, or
  its reply still awaited) is refused, so there is never a second chief
  window. Not `POST /chief/provision`: that route sits behind the lifecycle provisioner,
  which a Compose stack does not have. There is no "a container" choice: the
  install's setting decides the runtime, and an owner who already has a
  container chief is refused. Choosing another machine moves the chief's
  row there (`agents.PGStore.MoveHostRow`) when its chief is not up on the
  one it was on (its spawn refused, or its window gone), and is refused
  while it is. Another agent of the owner's labelled chief, which would
  shadow it, refuses the choice with `replaceChief`'s own check and
  sentence.
- **Only `host` is stored, not `runtime`**, on `chief_preferences`, with the
  spawn record beside it (`spawn_id`, `spawn_window`, `spawn_session`,
  `spawn_refusal`, `spawned_at`; migration 0207). One record per owner: a new
  spawn replaces the last, so an earlier window stops being the chief at
  once. The spawn id comes from the host-dispatch sequence, like an officer
  spawn's.
- **The `chief` spawn kind is a preface**, `mirror.ChiefSpawnPreface`, as the
  officer kind is (`mirror.SpawnKindOf` tells the three apart). The host
  starts it in a scratch directory and counts it against `-agent-spawn-rate`,
  the chief's ceiling. An older host refuses it.
- **The chief tools on the mirror door** are the chief-only MCP tools
  `toolsFor` gives the same row on the agent door, listed only on the chosen
  host and run through `dispatchAgentTool` as the chief's row, only for the
  call from the recorded window running the recorded Claude session. **No
  step-up per call** (operator decision, round 0's Q1): the chosen machine is
  the trust boundary, as a machine whose join the owner approved already is.
  Each of these tools is classified so in `hostChiefStepUpExempt`, which a
  test holds to the registry. The boundary, plainly: any program of that
  machine's user can act as the chief over the whole fleet, and so can anyone
  holding that machine's muster token who learns the chief's Claude session
  id. That is what choosing a machine trusts, and why choosing it takes a
  fresh sign-in. The
  chief's window is not its owner's session: it carries a dispatch tag, so
  the owner-authority mirror tools refuse it, as they refuse every window
  muster started.
- **Not in 5a:** turns (until 5b every path that talks to the chief treats a
  host chief as no chief, and home does not open its chat), the
  instructions file of point 3 (the first message says who it is), following
  a `/clear` in its window, and the restart.

### As built: PR 5b

PR 5b builds points 5, 6 and 8, behind the same setting
(`internal/api/chief_host_turns.go`). Unset, a host chief's row left from a
time it was set is "no chief" everywhere, as in 5a, and nothing below runs.
Where this section left a choice open, these are the ones made:

- **A turn is a paste into the recorded window**, the host officers' re-prompt
  (`hostChiefTurn`): only while the host reports that window idle in the
  recorded conversation, with no paste of muster's still waiting for its turn
  (the window's last paste was at its current status time), stamped with the
  spawn id. Anything else types nothing and returns
  `agentgateway.NotSent`, which `agentgateway.Unsent` reads, so every
  deliverer keeps its own queue: a plugin message stays queued, a question
  stays due. A paste the host may have taken
  (`mirror.ErrPasteUnconfirmed`) is never sent again, the rule every
  unsolicited turn follows.
- **Every turn fits the paste** (round 1, F1, F6). A paste takes at most
  `mirror.MaxPaste` (16 KiB), and rendering grows text (each line break is
  " ⏎ "). So a plugin message (`plugins.RenderMessageWithin`, the
  deliverer's `HostTurnLimit`) and a question (`renderChiefQuestionWithin`)
  are rendered within it: the body (then the subject, or the routed body
  then the question) is cut, measured on the RENDERED turn
  (`fence.FitPrefix`), and ends with "[truncated, N bytes; open the message
  in muster]". A turn the paste still refuses (`mirror.ErrBadPaste`) is
  refused FOR GOOD, never as busy: the message settles `refused` (migration
  0209; nothing was typed, so it is neither `unconfirmed` nor a user turn in
  the chief's chat, and it is not offered for Retry, which would refuse it
  again), and the question is not put again. And a queued run
  (`plugins.Deliverer.DeliverQueued`) stops only at a reason about the chief
  (busy, not running), never at one message's, so nothing behind a stuck
  message waits for it.
- **Which paths deliver a turn:** plugin messages (the plugin deliverer's new
  `HostTurn`; the deliverer now exists with the setting even without an
  agent gateway) and a session's `chief_ask`. They ask `turnChief`.
  **`muster chief ask` does not reach a host chief** (round 0, D1): `POST
  /api/agents/{name}/messages` takes the shared hook token, so it keeps 5a's
  answer for a host chief's row and never types into the chief's machine
  (`TestTheHookTokenNeverTypesIntoAHostChief`). The owner types to the
  chief in its window's Rendered view. Everything that needs the chief's *reply* from muster's own
  turn (recaps, digests, triage, notes written into its chat) still asks
  `chiefAgent`, which answers `ErrChiefOnHost`: the chief answers in its
  window, never to muster. Queued plugin messages are retried whenever the
  reconciler sees the window idle, as well as on a plugin's claim.
- **The chat is the window's Rendered view:** home, the chief's agent page
  (`/agents/<chief>` redirects) and Account → Chief (**Open the chief**) open
  it. Typing there is the mirrored session's own composer. Account → Chief
  says when the chief's machine is not connected.
- **`chief_ask` was already ask-and-wait.** It has returned an id and had the
  session wait with `attention_wait` since migration 0050, for every chief;
  point 5's "synchronous today" described the gateway turn behind it, which
  the session never waited on. So the contract is unchanged for every chief.
  For a chief on a host the question's turn is the paste (taken once,
  `MarkQuestionTurn`, and given back while the chief is busy, for the
  attention sweep's retry), and while its machine is not connected `chief_ask`
  answers "ask your owner with `attention_ask`" and files nothing (point 6).
  The chief's own window asking it is told there is no chief to ask (round
  1, F4): its question is never pasted back into itself.
- **No synchronous contract changes.** `chief_ask` was already async, and
  `muster chief ask` (synchronous, with the reply) is unchanged for the
  Compose and Kubernetes chiefs and does not reach a host chief at all.
- **The restart is a new spawn, not `claude --resume`.** The chief runs in a
  scratch directory the host removes once its window is gone, so a resume
  finds no working directory (`no_cwd`), and a resumed window carries no
  dispatch tag, which is what keeps the chief's window from being its owner's
  session (`ownersOwnSession`). So the reconciler starts a new chief spawn: a
  new window and a new conversation, whose first message says who it is. Its
  memory is muster's (threads, asks, routes), as a restarted pod's is.
- **The reconciler** (`reconcileHostChief`) runs on every listing of the
  chief's host and on a 30-second sweep (`RunHostChiefSweep`; a host sends a
  listing only when it changes). It follows a `/clear` (the recorded window
  running another valid Claude session id: the record follows it, so the
  binding does too; `RecordChiefSpawnSession`). A recorded spawn not up by the
  officers' rule (`hostSpawnUp`) for 20 seconds is started again, never sooner
  than 1 minute after the last spawn, doubling with each restart in a row up to
  30 minutes; a spawn seen up 10 minutes after it was sent ends the run. The
  delay is measured from the record's `spawned_at`, so a restarted server
  waits it too (it forgets only the run's length). Not while the chief is off,
  its machine is offline (nothing is decided on a machine that cannot be
  seen), the machine cannot start it, or its row runs elsewhere. The host's
  own `-agent-spawn-rate` still applies; its refusal is recorded and waited
  out the same way. With the chief off nothing queued is retried (round 1,
  F5). A spawn replaced while it was still awaited (by the reconciler past
  the countdown, or `chief_restart` with `force`) is closed when its late
  reply arrives (round 1, F2): this process remembers which chief spawn ids
  it sent to which host, and the window a replaced one reports is closed
  with `agent-close`, never left beside the new one. The list is bounded:
  an id is forgotten after the countdown plus the grace (`hostChiefSentKept`).
  A reply later than that, or after a restart of the muster process, finds
  nothing, and its window is left open with no chief tools (the binding is
  the record's); it is then the listing reconciler's orphan.
- **`chief_restart`** (listed now with the setting and no provisioner):
  closes the chief's recorded window with `agent-close`, naming its
  conversation, and starts it again at once, past the reconciler's delay (the
  owner asked). Refused while the chief is mid-turn or still starting (its
  spawn awaited, inside the countdown) unless `force`, when its machine is
  not connected, and when its muster-mirror does not close windows. The chief's own window cannot call it (the dispatch tag).
- **Not in 5b, and why:**
  - *The instructions file of point 3.* It needs a new host frame (write
    `CLAUDE.md` into the scratch directory, and rewrite it when the plugin or
    team sections change). The design's table puts it in neither 5a nor 5b;
    the first message still says who it is.
  - *Listing the chief tools only to the chief's own session.* The record
    still names the conversation only after the host's reply (a fresh spawn
    has no session id before its window starts), and Claude Code lists MCP
    tools once, at startup. The restart does not change that, since it is a
    new spawn. The call binding is unchanged: other sessions of that machine
    are listed the names and refused at the call.
  - *`muster chief ask` to a host chief* (round 0, D1). With the shared hook
    token it would type into a window that runs as that machine's user with
    its permission mode, so the token would reach the machine. It is left
    out: the owner talks to the chief in its Rendered view.

### As built: PR 5c

PR 5c makes the chief on a host the default, moves the Compose chief to an
add-on, adds INSTALL.md's spawn question, and fixes the two problems a live
test on a real deployment found (the operator's answer: "fix 1 and 2,
document 3"). Where this section left a choice open, these are the ones made:

- **"Default" means: with no agent provisioner.** An unset
  `MUSTER_CHIEF_RUNTIME` resolves (`chiefRuntimeDefault`) to `host` when
  `MUSTER_AGENT_PROVISIONER` is unset or `none` (the Docker Compose install, a
  Helm install without agents), and to the new value `none` beside a
  provisioner (Kubernetes, the test `noop`). **Why not every deployment:** the
  Helm chart with agents and the other Kubernetes deployments have
  pod chiefs. With `host` as their default, every such install, including
  one whose operator never chose to change anything, would on its next update
  offer every owner the machine picker and the move of their pod chief to a
  machine (which this PR adds), and would open the host chief's door on every
  connected machine, all without opting in. A deployment without a
  provisioner had no chief at all unless it set `compose`, which it keeps, so
  no existing chief changes place. The answer depends only on the environment,
  never on the database, so a restart never flips an install. `none` spells
  out the pre-5c meaning of unset; `host` beside a provisioner still opts in,
  as before. The boot line and the Features page say when `host` is the
  default.
- **The Compose chief is `deploy/addons/chief-container.yml`**, a release
  asset (`chief-container.yml`, stamped with the release like
  `docker-compose.yml`; `check-compose-default.sh --bump` stamps both, and
  `tests/compose-check.sh` fails when their defaults differ). It is turned on
  with `COMPOSE_FILE=docker-compose.yml:addons/chief-container.yml` and sets
  `MUSTER_CHIEF_RUNTIME=compose` itself (`${MUSTER_CHIEF_RUNTIME:-compose}`).
  The core file has no chief service, volume, network or group. **An existing
  Compose chief keeps running:** `install.sh` sees `MUSTER_CHIEF_RUNTIME=compose`
  (or the add-on already named) in `.env`, downloads the add-on into
  `addons/` and writes the `COMPOSE_FILE` line, and its `docker compose` calls
  honour `COMPOSE_FILE` (an explicit `-f` would drop it). Updated by hand,
  muster refuses to boot with `compose` and no spec volume, naming that line,
  rather than fail at the chief's first turn.
- **Reverting 5c** restores the `chief` profile in the core file and the old
  default (unset is no chief runtime). An install whose `.env` gained the
  `COMPOSE_FILE` line then names an add-on that defines the same services as
  the restored profile; delete the line (the add-on's file can stay).
- **INSTALL.md's question 4**, "May muster start agents on this machine
  (including the chief)?", asked only where question 3 is yes. Yes sets
  `MUSTER_MIRROR_AGENT_SPAWN=1` and, unless the settings already name one,
  `MUSTER_MIRROR_MCP_LISTEN=127.0.0.1:47823` (the chief's tools come through
  it), through install.sh's new inputs; the repository allow-list
  (`MUSTER_MIRROR_AGENT_SPAWN_REPOS`) is written when the person names
  repositories, and empty starts only the chief and repository-less officers.
- **Live finding 1: a chief in a pod moves to a machine**
  (`internal/api/chief_host_move.go`). Account → Chief → Runs on, for a chief
  whose row is provisioned, says so, says what moving does, and offers **Move
  the chief there**: the same route (`move=1`) and the same fresh sign-in
  (`chiefHostGate`). The move quiesces the chief (its session claim and turn
  gate, `quiesceChief`, factored out of `replaceChief`), retires its instance
  through the provisioner (`agentprovision.Adapter.RetireInstance`: the pod
  is removed and the row KEPT, stopped), then replaces the row with the host
  row in ONE transaction (`agents.PGStore.SwapForHostRow`: the provisioned row
  deleted, the host row of the same reserved name inserted, or neither), and
  then starts the chief on the machine as choosing one does. The row cannot be
  converted in place: `kind` and `cc_account` are immutable (0003) and a host
  row must be `gateway` with no namespace, account or pool (0125). **Kept and
  lost, as `replaceChief`:** the pod chief's conversation ends, and its chat
  history (sessions and messages, which cascade with its row) is deleted; what
  muster keeps by owner is kept. The Account page says this before the owner
  confirms. Never two chiefs: the pod is gone before the spawn is sent, and the
  old row's credentials die with it. Never none: the swap is one transaction.
  Retry-safe by reading state: a retry finds the row still provisioned (the
  retire answers not-found, which is done) or already the host row (choosing
  the machine, which starts nothing while it is up). With no provisioner (a
  Compose install that unset `compose`), there is no instance muster can
  reach: the row and its credentials go, and the docs say to remove the
  container.
- **Back to a pod** is `replaceChief`: a host chief's row is never "kept" as
  the requested pod chief, and is deleted through the store
  (`DeleteHostRow`), never the provisioner (which refuses a host row), and its
  window is closed when its machine is connected. Before 5c both paths were
  broken: the same kind answered 200 "started" over a row the provisioner
  refused, and another kind answered 502.
- **Unsetting `MUSTER_CHIEF_RUNTIME` beside a provisioner** after `host` (so
  `none`), measured: the host chief's row is "no chief" everywhere (5b), its
  window is not restarted and not closed, and has no chief tools. Account →
  Chief now says so and how back (replace it, or set `host` again), and its
  switch refuses to store "on" over that row (it used to save "on" for a chief
  nothing could run).
- **Live finding 2: a spawned claude gets its own mirror's MCP endpoint.**
  Once the mirror's `-mcp-listen` endpoint is up, every claude it spawns (the
  chief, an officer instance, an agent the chief starts; the default tmux
  server and a tenant's alike) is started with `--mcp-config <file>` naming
  `muster` at THAT endpoint, with the user-level registration's headers
  (`${TMUX_PANE:-}`, `${TMUX:-}`) and the bearer as
  `${MUSTER_SPAWN_MCP_SECRET:-}`. Measured against Claude Code 2.1.289: the
  `--mcp-config` entry wins over a user-scope `muster` (whose endpoint is never
  contacted), the user's other servers are kept (no `--strict-mcp-config`;
  the chief's spawn has it since, see "the host chief loads muster's MCP
  server alone" below),
  and `${VAR}` expands in headers. The secret is never an argv word or in the
  config: it is written 0600 (O_EXCL) beside the prompt file, and the constant
  wrapper (`claudeMCPWrapper`, in `spawnConstantWords`) reads it into the
  variable and deletes the file before it execs claude. opencode spawns are
  unchanged (their MCP servers are opencode's own configuration). The spawn
  prompt's `mcp__muster__…` names now hold on a tenant's server, and a machine
  whose user never registered the endpoint gives its spawned agents muster's
  tools.
- **Live finding 3, documented:** a chief on a machine inherits that user's
  logins, tokens, environment and Claude Code hooks. Account → Chief says so
  above the choice (`ChiefHostReach`), and so does
  [chief.md](../chief.md#on-one-of-your-machines), in generic words.
- **Not in 5c:** the instructions file of point 3 (the first message still
  says who it is); a "Move back to a pod" button (the replacement is the CLI
  and API route, as before); the old `chief` profile's volumes, which an
  install that moved to a machine removes by hand
  ([chief.md](../chief.md#on-the-docker-compose-install)).

**The hub is the natural default machine.** The default install already runs
`muster host` on the hub, the machine that is on whenever muster is.
INSTALL.md's Step 1 question 3 ("May muster type into this machine's
terminals?") gains a companion question, "May muster start agents on this
machine (including the chief)?". The answer sets `MUSTER_MIRROR_AGENT_SPAWN`
and the repository allow-list in the managed env file. The design depends on
that question. Without it, turning the chief on means editing a file and
restarting a service.

### As built: the host chief loads muster's MCP server alone

A live test after 5c found a host chief loading every MCP server its machine
user had configured (an admin console, the user's live browser driver) beside
the mirror's `muster`. The chief handles routed plugin messages, text from
outside, so each of those servers widened what a prompt injection could
reach. The operator's choice: **host chiefs get muster only**. Made here:

- **The chief's spawn alone carries `--strict-mcp-config`**, immediately
  before `--mcp-config <file>` (`spawnMCPWords.strict`, set in
  `spawnRuntime` when `mirror.SpawnKindOf` reads the chief's preface and the
  runtime is claude). Measured against Claude Code 2.1.289 (`claude -p`, an
  isolated `CLAUDE_CONFIG_DIR` and `HOME`, one HTTP listener per server, no
  login): without the flag, the user-scope servers and an approved project
  `.mcp.json` server are contacted beside the `--mcp-config` one; with it,
  only the `--mcp-config` server is; with it and no `--mcp-config`, none. An
  agent the chief starts and an officer instance are unchanged: the user's
  servers plus the mirror's `muster`. opencode spawns are unchanged.
- **Not the `preview` server.** `/preview-mcp` is on the same listener, so it
  would be the spawning mirror's own, never the user's; but the chief serves
  no web pages, the strict config exists to give it the least reach, and the
  path is mounted only where `-preview` is on (elsewhere a configured server
  would fail to connect). The chief's config names `muster` alone.
- **No endpoint fails closed: the chief is refused.** Without the mirror's
  endpoint (no `-mcp-listen`, or not up yet) the spawn answers `unavailable`,
  "the chief needs this mirror's MCP endpoint (-mcp-listen), which is not up:
  it is never started with the user's own MCP servers", logged on the host and
  shown on Account → Chief, before any git call or window. The alternatives
  were worse: the user's configuration would load every server (and a
  `muster` naming another mirror's endpoint, or none); strict with an empty
  config would start a chief with no tools, which cannot do its job and says
  nothing about why. chief.md already said the host chief needs
  `-mcp-listen`. An agent or officer without the endpoint starts as before.
- **Not changed:** the environment, logins and Claude Code hooks the chief
  inherits from the user (`ChiefHostReach` says so, and does not mention MCP
  servers); a separate configuration directory for the chief may close that
  later.
- **Tests:** `TestTmuxOnlyTheChiefsClaudeLoadsItsMirrorsMCPServerAlone` (real
  tmux, the default server and a tenant's: the chief strict with `muster`
  alone, an agent and an officer not strict, the chief refused without the
  endpoint while an officer still starts) and the literal argv in
  `TestASpawnedClaudesArgvNamesTheMirrorsMCPConfig`.

### What is lost against the container

| property | container chief | host chief |
|---|---|---|
| **isolation** | uid split: the session cannot read its spec or the turn bearer; nothing of the host's | the session runs as the host's user, with that user's files and credentials, and reaches the host's MCP door like every other window. The chief's tools already reach everything muster can reach, so the new exposure is **the machine**, not muster |
| **always on** | Docker restarts it; it does not depend on a workstation | only as on as the machine. A laptop chief sleeps with the laptop. Choosing the hub avoids this |
| **network** | its own network, not confined (it reached the internet anyway) | the host's network |
| **permission mode** | the Compose chief's fixed 9-tool allow-list; on Kubernetes, no prompts | the host's Claude Code permission mode. Prompts appear as Attention cards, as for every mirrored session. `-agent-spawn-skip-permissions` applies if the host set it |
| **LLM proxy and budget** | the OpenRouter chief runs through muster's proxy and its budget | none; the host's own login or opencode's provider pays |
| **multi-user** | Compose: the admin only | each user can run a chief on one of their own hosts (the reserved name is already per owner) |
| **Terminal view** | none in Compose | yes, it is a tmux window |

### The optional container mode stays

`MUSTER_CHIEF_RUNTIME=compose`, `composechief.go`, `internal/provision/compose`,
`ccd compose` and the `claude-code-agent` image stay as they are. The only
change is that the Compose wiring (the `chief` and `chief-init` services, the
three volumes, the `chief` network, and the `muster` service's two extra
volume mounts and `group_add`) moves to an add-on file,
`deploy/addons/chief-container.yml` ([Extras](#extras-one-by-one)).
Kubernetes chiefs are unchanged. The default runtime becomes `host` for an
install that sets no runtime and has no agent provisioner (as built,
[5c](#as-built-pr-5c)). An install that sets `MUSTER_CHIEF_RUNTIME` keeps it.

## Extras, one by one

"Add-on" means: not in the default Compose file, install or INSTALL.md
path; its own doc; turned on by adding one Compose file and its `.env` lines.
"Plugin candidate" means muster's plugin system (`MUSTER_PLUGINS`,
[plugins.md](../plugins.md)) could carry it, because it talks to muster over
an API and needs no server internals. "Drop candidate" means the evidence
suggests few people need it and it costs maintenance.

| extra | today | recommendation | work it needs | for the operator |
|---|---|---|---|---|
| **CPU dictation (speaches)** | `stt` profile, third-party image, an init container, a volume | **add-on** (`deploy/addons/stt.yml`) | move the two services and `whisper-cache`; the conditional `MUSTER_STT_URL` default moves with them | keep |
| **GPU dictation (stt-cohere)** | `stt-cohere` profile; **our own** CUDA image, built on tags | **add-on, drop candidate** | as above. Dropping it removes one image from the release pipeline and its CI job (`image-stt-cohere`, which gates the release) | drop, or keep as an add-on? "Your own OpenAI-compatible endpoint" already covers accurate dictation with no container ([dictation.md](../dictation.md)) |
| **stt-nemotron** | our own image, published on tags, referenced by no deploy file or user doc | **drop candidate** from the release | stop building it, or move it to the meetings work that uses it ([meetings.md](meetings.md)) | drop from the release? |
| **S3 (Silo)** | `s3` profile; Helm `s3.yaml` | **add-on now; then replace the bundled store with a local-disk backend** | add-on file first. Later, an attachments backend on the `secrets`-style volume (muster already streams every file to its agents itself, `deploy/docker-compose.yml`, the `s3` comment), so attachments need no extra container and S3 is only for an external store | would make attachments core with zero components; not in this plan's PRs |
| **GoTrue (accounts, passkeys, teams)** | Helm `gotrue.yaml`; Compose override in [auth.md](../auth.md) | **add-on** | none for Compose (already outside the default); docs only | keep. It is the only route to passkeys and per-user accounts |
| **preview gateway (muster-preview)** | in the image; run by nothing; needs wildcard DNS and a certificate | **add-on; plugin candidate** | either keep it as `muster preview-gateway` (no new download; its size cost on the one binary was not measured) or move it to its own image/plugin | which? The recommendation is a subcommand of the one binary, so there are not two downloads |
| **ccd + Kubernetes dispatch** (agent plane, pod officers, chief nudges, agent gateway) | Helm `agents.*`; the `claude-code-agent` image | **add-on** (Helm only, as today) | none; it is already outside both defaults | keep. It is the large-deployment mode |
| **Tailscale** | INSTALL.md Step 0 checks and Step 3; up to 4 `ASK UP FRONT` kinds | **add-on doc** (`docs/remote-access.md`), linked from INSTALL.md's end | move Step 3 and its preflight lines out of the main path; Step 1's question 2 becomes "later, if you want your phone" | keep as the recommended remote-access recipe; it is not a component. [managed-network.md](managed-network.md) is the proposed alternative to it, and is not part of this plan |
| **chief container** | `chief` profile | **add-on** (`deploy/addons/chief-container.yml`) | see above | keep as the optional mode |

None of the extras is recommended as a plugin **now**. A plugin is a client
of muster's API, and each extra is something muster is a client **of**
(dictation, storage, auth) or is infrastructure around muster (the gateway,
the network). The preview gateway is the closest fit, because it already
authenticates with plugin tokens (`PLUGIN_TOKENS_FILE`).

**Add-on files, not profiles** ([open question 2](#open-questions)): each
extra moves into `deploy/addons/<name>.yml`, published as a release asset.
It is turned on with one `.env` line,
`COMPOSE_FILE=docker-compose.yml:addons/stt.yml` (Compose reads
`COMPOSE_FILE` from `.env`). The default file then contains only what runs,
and a profile's missing variable can no longer break the default stack's
interpolation. The cost is 4 more release assets, which the 27 → 18 count
above does not include (22 with them).

## Related work in flight

This plan does not touch these. It names them so their areas are not
reworked twice:

- **[#1082](https://github.com/ZacxDev/muster/pull/1082), the usage ping.**
  It adds `cmd/muster-ping-collector`, copied into the muster image, and the
  operator chose to keep it there. Its `deploy` field reads
  `MUSTER_DEPLOY_MODE=compose` from the Compose file, or falls back to
  `binary`. PR 1 and PR 6 here, which rewrite the Compose file, must keep
  that variable. The
  mirror half of the ping (`usage-ping.json` in the mirror's config
  directory) moves with `muster host` unchanged.
- **[#1083](https://github.com/ZacxDev/muster/pull/1083) and the rest of
  the core-slimming batch ("quick cuts").** These are browser flows removal,
  the threads capability, the plugin turn hook and the officer backend
  design. Browser flows' removal deletes `MUSTER_FLOW_AGENT_DENY_WORDS` and
  `internal/api/flows.go`, which the Dockerfile's CSS stage copies by name.
  Whichever lands second must update that `COPY` line. Apart from #1083, no
  open pull request for these existed when this page was written.
- **Install-friction fixes.** No open pull request was found for them. PR 1
  and PR 6 here change install.sh and INSTALL.md, so they should be rebased
  onto whatever lands first.

## Sequenced pull requests

Each one is shippable on its own and can be rolled back by reverting it (or,
for Compose, by downloading the previous release's `docker-compose.yml`). The
order is the recommended one. PR 5 (the chief) does not depend on PRs 2 to 4
and can run alongside them.

| # | what | depends on | size | rollback |
|---|---|---|---|---|
| 1 | **Server self-initialises; Compose drops `muster-init`; Postgres over the socket.** The server generates the UI password, hook token and VAPID pair at boot (step 9's validate-first order, the flock only when writing). The image creates `/run/muster-secrets` owned by nonroot. The default Compose file becomes `postgres` + `muster` (option C, or the operator's choice). `compose-init` stays as an alias. `x-muster-min-version` is raised. install.sh and INSTALL.md name `muster` in their failure lines. quickstart-local.md's database-password section is rewritten. | none | M | Revert. Old compose files still run new images through the alias. Upgraded installs keep every old file |
| 2 | **One binary with role subcommands and aliases.** Move `cmd/muster-server` and `cmd/muster-mirror` to `internal/cmd/{server,host}`. Add `muster server` and `muster host`, argv[0] dispatch, and the `/muster` image with the `/muster-server` symlink. `/agent-cli/muster` is built `-tags muster_client_only`. The migrator binary leaves the image; `/muster-migrate` stays as a symlink to `/muster`, because live deployments' migrate init containers run it. `muster server db rls-off/on` arrives (with schema.md). Thin `cmd/muster-server` and `cmd/muster-mirror` shims stay. Because the release's `muster_*` archives are built from `cmd/muster`, from this PR they carry all three roles (about 29 MB compressed instead of about 3 MB) until PR 3 reworks the release. | none (1 is independent) | L (mostly moves) | Revert. Externally visible: the image's entrypoint and its `/muster-server` and `/muster-migrate` symlinks, the client-only `/agent-cli/muster`, and the larger `muster_*` release archives |
| 3 | **Releases and the host install use the one binary.** release-build.sh's literal asset list. `muster-mirror_*` tarballs hold the one binary under the old name. One deb/rpm with `Provides`/`Replaces`. `muster.rb` depends on tmux; `muster-mirror.rb` becomes an alias. install.sh installs `muster` and the symlink and writes `ExecStart=… muster host`. The doctor's `mirror-service` check accepts both. The flake gets `muster` plus aliases. | 2 | M | Revert. The next release republishes the two-binary layout. Archive installs: install.sh rewrites the unit on its next run. **Package installs (deb/rpm) need a step by hand:** the one `muster` package Conflicts with (rpm: Obsoletes) `muster-mirror`, so the reverted install.sh, which installs `muster-mirror` first, is refused by dpkg/rpm. Remove the `muster` package first (`sudo dpkg -r muster` / `sudo rpm -e muster`) and run it again, or install both old packages in one command (`sudo apt install ./muster_….deb ./muster-mirror_….deb` / `sudo dnf install ./muster_….rpm ./muster-mirror_….rpm`) |
| 4 | **Built.** **Join a machine from the browser.** `muster host join <url>` shows a short code and waits. Settings → Hosts → **Add a machine** (owner, step-up, browser session only, never the hook token) approves the code and hands that host a token over the waiting connection (the pattern [qr-sign-in.md](qr-sign-in.md) built for phones, with its threat model; the team-host attempt code is the precedent on hosts). install.sh's join path uses it, and INSTALL.md's "Another machine" section shrinks to "approve the code". | 2 (for the subcommand; could ship on `muster-mirror` first) | M | Revert. Minting on the hub's terminal keeps working throughout |
| 5 | **The chief on a host**, as three PRs: (5a, **built**, [as built](#as-built-pr-5a)) designation, the `chief` spawn kind, spawn-row binding, the `runs_on_host` chief row, and chief tools on the mirror door with the seam test; (5b, **built**, [as built](#as-built-pr-5b)) turns, the chat as the Rendered view, async `chief_ask`, and the reconciler restart; (5c, **built**, [as built](#as-built-pr-5c)) the default runtime becomes `host` (with no agent provisioner), INSTALL.md's spawn question, the Compose chief moves to `deploy/addons/chief-container.yml`, a pod chief moves to a machine, and a spawned claude gets its own mirror's MCP endpoint. | none (uses the shipped host-officer code) | L (5a M, 5b L, 5c S) | 5a and 5b are opt-in until 5c. Reverting 5c restores the container as the only Compose chief |
| 6 | **Extras out of the default.** `deploy/addons/{stt,stt-cohere,s3,chief-container}.yml` as release assets. The profiles leave `docker-compose.yml`. features.md and INSTALL.md Step 6 use `COMPOSE_FILE`. Tailscale's Step 3 moves to `docs/remote-access.md`. `tests/features_config_test.py` and `tests/compose-check.sh` follow the variables into the add-on files. Helm: no change unless open question 6 says otherwise. Plus whatever the operator chooses for the drop candidates. | 5c (for the chief file) | M | Revert. An install that used a profile keeps its `COMPOSE_PROFILES` line, which the add-on file honours for one release |
| 7 | **Remove the deprecations** after N releases: the shims, the legacy tarballs, the `muster-mirror` formula, the `compose-init` alias, the `/muster-server` symlink (Compose and Helm both use `/muster server` by then), INSTALL.md's mint-on-the-hub path for a hub older than PR 4 (the ssh and paste token blocks under "Another machine", and the `NO TOKEN` fallback in Step 2) and, if chosen, the unit rename. **The `muster-mirror` symlink on hosts stays** (it lives in users' Claude Code hook settings). | 1–6, plus N releases | S | Revert |

### Risks

- **Option C on an existing volume.** If an install's `pg_hba.conf` has no
  local `trust` line (someone customised it), the socket URL is refused.
  Mitigation: PR 1's boot tries the socket URL first, and on an
  authentication error falls back to the kept `database_url` file, which
  every upgraded install still has. It logs which one it used. The doctor
  reports it.
- **A restart loop instead of a one-shot refusal.** With `muster-init` gone,
  a refused configuration makes the server exit and Compose restart it. `up
  --wait` still fails, but the log shows the refusal more than once. install.sh
  already prints the logs' last lines.
- **Old compose file plus new image, and the reverse.** These are covered by
  the alias and `x-muster-min-version`. CI's `compose-default-*` checks
  already police the version line.
- **The `muster-mirror ask` hook in users' settings.** If the symlink is
  removed, every ask hook breaks silently. Hence: never remove that symlink.
- **Package manager edge cases** (`Replaces` ordering on rpm). The release's
  existing package tests (`tests/install-sh.sh`, `release-dry-run`) gain an
  upgrade case.
- **The host chief's async `chief_ask`** changes a synchronous contract that
  sessions rely on. It ships behind 5c's default flip, so 5a and 5b can be
  exercised first. (As built, `chief_ask` was already ask-and-wait, and
  `muster chief ask` does not reach a host chief: [5b](#as-built-pr-5b).)
- **Size.** If 29 MB per host per release is judged too much, the fallback is
  a host-and-client build without the server (at most 27.3 MB stripped, the
  two binaries' sum; their shared dependencies make it less), under a build
  tag. The recommendation
  is not to do this unless asked.

### Test strategy

- **Unit:** secret generation (env wins; a `_FILE` wins; generation happens
  once and the second boot changes nothing; a read-only directory with a
  missing value is refused, naming it; two concurrent boots produce one set,
  under flock; validate-before-write writes nothing on a refusal), each with
  a test shown red on the pre-change code. Role dispatch and argv[0] dispatch.
  A golden test that every `muster-mirror` flag parses identically under
  `muster host`.
- **Compose:** `tests/compose-up.sh` on a fresh volume, **and** an upgrade
  from the previous release's file and volumes to the new one, asserting the
  same UI password and hook token before and after. The old file against the
  new image (the `compose-init` alias).
- **Image:** `/muster-server healthcheck`, `/muster server show-secret
  ui-password` and `/agent-cli/muster --version` all answer. The client-only
  build reports the server role as absent.
- **Install:** `tests/install-sh.sh` for a fresh hub, an upgrade from the
  two-binary layout (the unit's `ExecStart` rewritten, the settings kept),
  deb/rpm replacing `muster-mirror`, and an **old install.sh joining a new
  hub** (the legacy tarball).
- **The chief:** seam tests in the officers-on-hosts style. Both doors serve
  the same chief tool set. An unbound pane naming the chief's window gets
  only its own tools. A step-up-gated tool from the chief files a card. The
  e2e test drives the click path Account → Chief → choose a machine → the
  window appears → a chat message lands → the reply renders.
- **The blind install test** (the operator runs it): a fresh agent in a clean
  container follows the release's INSTALL.md, with no help. Run it on the
  release **before** PR 1 for the baseline, and after each of PRs 1, 3, 4 and
  6. Proposed success metric, recorded per run:

  | measure | how | baseline (to measure) | target |
  |---|---|---|---|
  | shell blocks to a green doctor (hub) | count of blocks the agent ran | — | ≤ 3 |
  | wall time, prompt to `doctor: exit 0` | clock, image pulls included | — | below the baseline; report pulls separately |
  | questions to the person | distinct asks in the transcript, plus `sudo` prompts | — | Step 1's one message, and nothing after it |
  | detours | `If this fails` branches taken, retries, commands the guide does not contain | — | 0 |
  | person actions outside the chat | terminal commands, logins, links | — | `show-secret` (and, for a joining machine, one browser approval) |
  | containers and images at the end | `docker ps`, `docker images` | 3 / 2 | 2 / 2 |

  A run passes when the doctor exits 0, a session from tmux shows as a card,
  and the detours count is 0. A joining-machine run passes the same way, with
  no command run on the hub.

## Open questions

Each one has a recommendation. The operator's answer replaces it.

1. **How does the Compose stack's Postgres get its credentials?**
   Options A (Postgres generates its own password), B (the server writes it
   and Postgres waits) and C (a Unix socket, no password)
   ([table](#the-postgres-password)). **Recommend C**, with a fallback to the
   kept `database_url` for upgraded installs. Do not keep a password on the
   container-local TCP rule: it would bring back the very secret C removes.
2. **Add-on Compose files or profiles in one file?** **Recommend add-on
   files** (`deploy/addons/*.yml`, `COMPOSE_FILE` in `.env`). The default
   file then holds only what runs, and the profile interpolation hazard goes
   away. The cost is 4 more release assets.
3. **Rename `MUSTER_MIRROR_*` to `MUSTER_HOST_*`?** **Recommend no.** That
   is about 45 variables, every host's env file, the docs and the doctor, for
   a cosmetic gain. The role is called `host`; its variables keep their
   prefix.
4. **How long is the deprecation period?** **Recommend 10 releases**, and
   never less than the oldest release a hub is still expected to run. The joining
   path (an old install.sh fetching the hub's release's
   `muster-mirror_*` tarball) is what sets the floor. The `muster-mirror`
   symlink on hosts is kept indefinitely regardless.
5. **Rename the `muster-mirror.service` and `muster-mirror@<tenant>` units
   to `muster-host…`?** **Recommend not in this plan.** The unit name appears
   in the doctor's check, in INSTALL.md's journalctl lines and in tenant
   setups. Keep the names and change only `ExecStart`. Revisit after PR 7.
6. **Should the Helm chart lose its bundled `gotrue`, `s3` and `stt`
   templates?** **Recommend keeping them as opt-in values.** They are off by
   default, so they cost a first install nothing, and they are how a cluster
   operator gets those features without a second chart. Move them only if
   the operator wants the chart itself smaller.
7. **The preview gateway: a subcommand of the one binary, its own image, or
   drop it?** **Recommend `muster preview-gateway`** in the one binary, kept
   out of every default. Nothing runs it today, and the subcommand costs
   neither a download nor an image. If previews are not going to be set up by
   anyone but the operator, dropping it is reasonable too.
8. **Windows: ship the 29 MB one binary or a client-only build?**
   **Recommend the one binary** (the `host` role refuses on Windows, and the
   server role is unsupported there). "One download on every machine" is the
   decision, and Scoop users download once per release.
9. **The host chief: muster-started only, or also "adopt a session I
   already have"?** **Recommend muster-started only in v1.** The binding is
   then muster's spawn record, which is the officer rule. Adopting a pane
   would trust a header any process on that machine can set.
10. **Is the server role supported outside a container** (for example
    `muster server` under systemd with a local Postgres)? **Recommend: it
    works, but it is not a documented install path in this plan.** It
    reverses "no server binary, by decision" only in the sense that the bytes
    are in the download. Compose and Helm stay the supported ways to run the
    server. A bare-metal guide can follow if anyone asks.
11. **Join from the browser (PR 4).** This adds an HTTP path that mints a
    host credential, which `mirror_cli.go` deliberately avoided. The design
    answers the hazard that comment names: the route accepts a browser
    session with step-up, never the hook token. It mirrors the team-host
    page that already exists. **Recommend doing it.** It removes the only
    cross-machine manual step. Your call, since it relaxes a stated decision.
    **Decided: yes.** Approval takes an owner's browser session with step-up,
    never the hook token or any bearer or API token; terminal minting keeps
    working. Built in PR 4.
12. **The drop candidates: stt-cohere and stt-nemotron.** **Recommend
    dropping stt-nemotron from the release** (nothing deploys it). For
    stt-cohere, **recommend keeping it as an add-on** for one more cycle, then
    deciding by the usage ping's numbers once [#1082](https://github.com/ZacxDev/muster/pull/1082)
    lands, if a feature field is added for it.
