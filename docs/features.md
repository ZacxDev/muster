# Features: what each one needs, and how to turn it on

muster's **core** works with nothing but the Compose stack (`deploy/docker-compose.yml`:
muster and its own Postgres) and, on each of your machines, tmux and
`muster-mirror`. Everything else on this page is **optional**: off until you set
it, and each one names exactly what it needs.

**Turning a feature on** is the same every time, on the server (the hub):

1. add the lines its section gives to `~/muster/.env`, beside
   `docker-compose.yml` (create it if it is not there: a stack that generated
   its secrets needs none; `deploy/.env.example` holds every optional line,
   commented out, grouped as below);
2. if the section names a **profile**, add it to `COMPOSE_PROFILES` in the same
   file (`COMPOSE_PROFILES=stt,s3` for two), or pass `--profile <name>`;
3. run `docker compose up -d --wait` in `~/muster`.

The Compose file forwards every optional setting from `.env`, empty unless you
set it, so you never edit `docker-compose.yml`. An empty value is the same as an
unset one, with one exception: `MUSTER_SESSION_STATE`, which is on unless `.env`
sets it, so there an empty value means **off** ([session state](#session-state)).
Secrets go in `.env` only.

**Checking a feature is on:** `muster doctor`, and on releases that have it,
the **Features** page (`/account/features`), list every feature as on, off or
misconfigured (the page says "Needs setup"); on the page, an admin finds what
an off one needs — the lines below, to copy — behind its row's ⓘ, and anyone
else is told to ask their admin. Many features also log their own
line when muster starts, saying whether they are on and why; each section below
quotes it where there is one. Read them with

```sh
docker compose logs muster | grep -E 'dictation:|file attachments:|web push:'
```

(or `docker compose logs muster | less` for everything muster logged at start).

## Contents

| feature | what it gives you | needs | default | how to enable |
|---|---|---|---|---|
| [Core](#core) | mirrored sessions, chat and Terminal views, typing into sessions, tasks, the Asks page, search, the installable app, the CLI and `muster doctor` | the Compose stack, tmux and `muster-mirror` on each machine; an HTTPS address ([Tailscale](guides/tailscale.md)) only for your phone and other machines | on | [INSTALL.md](../INSTALL.md) |
| ↳ [Database](#database), [Mirror](#mirror), [Password sign-in](#password-sign-in), [Machine token](#machine-token), [Reaching muster](#reaching-muster) | the core's own parts, and which port to expose | set up by INSTALL.md | on | INSTALL.md |
| [Push](#push) | phone notifications | VAPID keys (the Compose stack generates them), HTTPS for the phone | on | nothing |
| [Dictation](#dictation) | a microphone on every message box | a speech-to-text service: bundled (CPU or GPU) or your API key | off (INSTALL.md asks) | `--profile stt` + 1 line |
| [Attachments](#attachments) | attach files in the message box; agents get signed links | an S3 store: bundled or your own | off | `--profile s3` + 2 lines |
| [Suggested replies](#suggested-replies) | reply chips when a session hands back to you | an OpenRouter key | off until the key is set, then off for each user until they turn them on (no database: until `MUSTER_SUGGEST=on`) | 1 line |
| [Focus](#focus) | a title and summary per session, searchable | an OpenRouter key | off until the key is set | the same line |
| [Agent ask tool](#agent-ask-tool) | a session asks you a question and waits for the answer | per-machine setup of `muster-mirror` and Claude Code | off | per machine |
| [Ask cards](#ask-cards) | Claude Code's multiple-choice questions answered from muster | a Claude Code hook per machine | off | per machine |
| [Session state](#session-state) | one push per stop (none for a stall the classifier judged); stalled / waiting rows on the Asks page; a Stalled mark in the agent list | nothing | **on** in the Compose stack, upgrades included | 1 line to turn off |
| [Managed sessions](#managed-sessions) | save a prompt for a session, and the chief sends it each time the session goes quiet, within a gap and a daily limit | the chief, the mirror | off | 1 line |
| [Fleet digest](#fleet-digest) | a card at the top of the chief panel grouping every one of your sessions by what it needs, with a drill-in per session | session state, the chief; for the pull-request groups, session routing + PR mail routing and the GitHub App | off | 1 line |
| [Fleet Cairn](#fleet-cairn) | the chief can say which recorded Cairn work arc one of your sessions belongs to, and what its summary says is next | the chief, the mirror, and on each host the `cairn` client with `MUSTER_MIRROR_CAIRN=1` | off | 1 line + per machine |
| [Morning report](#morning-report) | a page each morning of the questions waiting on you (answer them there), what got done, what is stuck and the night's usage; a notification on days something happened only with `MUSTER_MORNING_REPORT_PUSH=1` | a database; for merged pull requests, session routing + PR mail routing and the GitHub App; for plan usage, the usage poll | off | 1 line |
| [Ask log](#ask-log) | every question an agent asks you, with your answer and how long it took, recorded for review — read it on the Asks page's **Log** tab or with `muster asks log` / `summary` | nothing | off | 1 line |
| [Pages](#pages) | agents publish pages — showcases, questions, forms, uploads, their own script in a sandbox — and share them with a link anyone can open (live at once by default, and you are told; you can turn on asking first) | `MUSTER_PUBLIC_URL`; attachments for uploads | off | 1 line |
| [Scheduled host jobs](#scheduled-host-jobs) | a fixed command a mirrored machine runs on a cron, its output a page, its failures in Attention | pages, a `muster-mirror` jobs file on the machine | off (no jobs declared) | per machine |
| [Connectors](#connectors) | stored credentials; members' own OpenRouter keys | an encryption key | off | 1 line |
| [GitHub App](#github-app) | muster's GitHub identity; one-repository tokens for agents | a GitHub App you create, connectors | off | 4 lines |
| [Accounts](#accounts) | per-user sign-in, passkeys, invites, roles | **a GoTrue server you run** | off (one shared password) | 4 lines |
| [Teams](#teams) | people on one server sharing sessions, officers, tasks and a chief | accounts | off | an admin creates one |
| [Branding](#branding) | the server's own logo and name | the core's database | muster's own | Account → Server appearance |
| [Theme and the plugin UI kit](#theme-and-the-plugin-ui-kit) | the server's colours, and muster's look for plugins' pages | the core's database (to keep a theme) | muster's own | Account → Server appearance |
| [Usage page](#usage-page) | what the chief costs, and who handled each plugin message | the core's database | on | nothing |
| [Browser flows](#browser-flows) | a queue of scripted browser jobs | **a runner you host** | the queue is on | nothing in `.env` |
| [Telemetry](#telemetry) | front-end monitoring, OpenTelemetry traces | a Faro collector or an OTLP endpoint | off | 1 line each |
| [Android](#android) | the native app's passkeys and push | the app (early: does little yet) | off | 2–3 lines |
| [Service token](#service-token) | another service writes to muster as the admin | a service that calls muster | off | 1 line |
| [Usage ping](#usage-ping) | tells the project this install exists: once a day, a random id, the version, deploy mode, OS and banded counts | a database | **on** | 1 line to turn off |
| [Update check](#update-check) | says in the menu's More how far behind the newest muster this one is, and lets an admin update it through an agent | nothing | **on** | 1 line to turn off |
| [Error reports](#error-reports) | sends the server's errors, names and content removed, to an intake (the muster project's, or your own) | a database, and an intake's access key | off | 2 lines |
| [Other settings](#other-settings) | timings, host icons | nothing | defaults | 1 line each |
| [Chief](#chief) | a fleet agent: what each session is on, routing work to sessions; home opens its chat | one of your machines that may start agents; or the chief-container add-on, the connector key, a Claude subscription token or an OpenRouter key | on (each user chooses a machine) | nothing; or the add-on's `COMPOSE_FILE` line + 1 line + a credential |
| **Advanced** | | | | |
| [Dispatch](#dispatch) | muster starts agents in their own pods | **Kubernetes**: muster deployed in a cluster ([the Helm chart](kubernetes.md)) | off | not in the Compose stack |
| ↳ [Agent gateway](#agent-gateway), [Claude Code agents](#claude-code-agents) | chat with agents; the `claude-code` agent kind | dispatch, an agent image | off | not in the Compose stack |
| [Chief session runtimes](#chief-session-runtimes) | a Claude model picker per chief session | a `claude-code` chief on Kubernetes | off | not in the Compose stack |
| [Codex containers](#codex-containers) | a chat with the chief in Codex, **billed by use** to an OpenAI key | the chief in a container, an OpenAI API key | off | 2 lines |
| [Chief nudges](#chief-nudges) | the chief nudges stalled sessions (shadow mode first) | the chief on Kubernetes, an OpenRouter key | off | not in the Compose stack |
| [Plugins](#plugins) | external systems (an inbox, [ClankMail](clankmail.md)) reach your chief; reply drafts | **a plugin process you run**, the chief | off | 1 line + more |
| ↳ [Plugin viewers](#plugin-viewers), [Preview chat](#preview-chat), [Plugin tasks](#plugin-tasks), [Session routing](#session-routing), [Task routing](#task-routing), [Plugin auto-start](#plugin-auto-start), [PR mail routing](#pr-mail-routing), [Fleet reports](#fleet-reports), [Mail resume](#mail-resume) | what builds on plugins (session routing also works without them, for your own typed requests and tasks) | plugins, and mostly the chief | off | 1 line each |
| [Previews](#previews) | an agent's dev server on a host, served to you | **the preview gateway you run**, a wildcard zone, plugin viewers | off | [a guide](guides/previews.md) |
| [Approval router](#approval-router) | transcript links, router notifications, agent permission cards | **an external permission router you run** | off (standalone) | 3 lines |
| [Officers](#officers) | standing agents with a job and a queue (HQ or muster's own) | pods: **Kubernetes**; in the Compose stack: [host sessions](officers-builtin.md#officers-in-the-compose-stack-host-sessions) | off | [officers-builtin.md](officers-builtin.md) |
| [Lander](#lander) | a merge queue that alone changes your main branch, with two independent reviewers | a GitHub App of its own; a machine signed in to Claude and Codex, or to two Claude subscriptions | off | [a guide](lander.md#setting-it-up) |

## Core

Needs no optional variable and no extra service, and no `.env` at all: the
server generates its secrets at boot (`MUSTER_UI_PASSWORD`, `MUSTER_HOOK_TOKEN`
and the push keys; the database has no password:
[docs/quickstart-local.md](quickstart-local.md)) and the Compose stack runs
the release its compose file names. `MUSTER_PUBLIC_URL` adds every machine
beyond this one. You get:

- every tmux window on every machine as a card, a Claude Code window as a chat
  (the Rendered view) and any window in the Terminal view (Linux hosts)
  ([mirroring.md](mirroring.md));
- typing into a session from your phone, on machines whose `muster-mirror`
  runs with `-interactive` (INSTALL.md asks, per machine), behind a step-up
  check ([sending-and-step-up.md](sending-and-step-up.md));
- the session switcher, sidebar and search, context badges, the task board
  ([tasks.md](tasks.md)) and the Asks page ([attention.md](attention.md));
- the installable app, the `muster` CLI and `muster doctor` ([cli.md](cli.md));
- the server switcher, for moving between several muster servers in one
  browser: no setting, the list is kept in the browser
  ([push.md](push.md#several-servers-the-server-switcher)).

Not in the core, and set up separately: [the agent ask tool](#agent-ask-tool)
and [ask cards](#ask-cards).

The core's parts, each with its own line in the boot log:

### Database

Postgres, which the Compose stack runs itself (the `pgdata` volume). Required:
muster refuses to start without `DATABASE_URL`, which the compose file sets.
**Check:** the `persistence:` line, and `/readyz` answering 200.

### Mirror

Mirrored sessions: every tmux window on every machine whose `muster-mirror`
holds a mirror token ([mirroring.md](mirroring.md)). The compose file sets
`MUSTER_MIRROR=1`; each machine is connected by INSTALL.md's "Install muster on this machine".
**Check:** `mirrored sessions: ENABLED (…)`, and `muster doctor`'s
`mirror-hosts` and `this-host`.

### Password sign-in

One shared password for the web UI, `MUSTER_UI_PASSWORD` (12 characters or
more; shorter, every page is refused and the container is unhealthy).
[Accounts](#accounts) replaces it with per-user sign-in. [auth.md](auth.md).
**Check:** `human web tier: CONFIGURED …`.

### Machine token

`MUSTER_HOOK_TOKEN`, the secret every `muster-mirror`, hook and the CLI
presents; it acts as the admin. Required by the compose file, and muster
refuses the `.env.example` placeholder. **Check:** `machine hook tier: ENFORCED …`.

### Reaching muster

muster has two listeners, and the Compose stack publishes them differently
([architecture.md](architecture.md#listeners)):

| listener | serves | published on |
|---|---|---|
| the main port, 8105 (`MUSTER_HTTP_PORT` on the host) | every machine credential: the machine token, `muster-mirror` hosts, hooks, agents, flow runners, plugins; and, in password mode, browsers | `127.0.0.1` only. `MUSTER_MACHINE_BIND` moves it, for machine clients on other hosts |
| the browser listener, 8107 (`MUSTER_BROWSER_HOST_PORT` on the host) | browser sign-in and sessions, personal `mst_` tokens (an off-network `muster` CLI), the Android app's device tokens, share links; it refuses every machine credential and machine route ([architecture.md](architecture.md#the-browser-listener)) | `MUSTER_BIND`, `127.0.0.1` by default |

- **Browsers and the phone** use the browser listener: point `tailscale serve`
  (or any HTTPS in front) at its host port, 8107. If you declare that proxy
  trusted (`MUSTER_TRUSTED_PROXIES`), its client-address header counts only
  there: a proxy pointed at the main port has every browser counted as the
  proxy, so one burst of wrong passwords throttles everyone
  ([configuration.md](configuration.md#client-addresses-behind-a-proxy)).
- **Machine clients on your tailnet** (another machine's `muster-mirror`) use
  the main port: INSTALL.md's hub setup serves it over `tailscale serve`, or
  serve it on a second HTTPS port beside the browser listener's
  (`tailscale serve --bg --https=8443 8105`).
- **🔴 To expose muster beyond a private network**, publish the browser
  listener and only it: put HTTPS in front of the browser listener's host port
  (or set `MUSTER_BIND` to the address your proxy reaches), and set
  `MUSTER_PUBLIC_URL` to that address. Never publish the main port: it serves
  the machine token, which acts as the admin.
- **Machine clients on other hosts** (a `muster-mirror` on another machine,
  hook scripts, the CLI with the machine token) reach the main port over a
  private network: a VPN or mesh such as Tailscale, with `tailscale serve` or
  `MUSTER_MACHINE_BIND=<this host's address on that network>`. Never a public
  address. A person with the CLI off that network uses a personal `mst_` token
  through the public address instead.

⚠ **Upgrading:** `MUSTER_BIND` used to publish the main port. An install that
set it so other machines could reach the main port over a LAN or VPN sets
`MUSTER_MACHINE_BIND` to that address now; `MUSTER_BIND` publishes the browser
listener. A `MUSTER_PUBLIC_URL` that names the main port on another address
(`http://<host>:8105`) stops working for links muster writes: point it at the
browser listener's host port, or at the HTTPS address in front of it. An
install with a `docker-compose.override.yml` that published 8107 for
[accounts](#accounts) removes that port line: the file publishes it now, and
the same host port published twice makes `up` fail. `install.sh` refuses that
before changing anything, and warns about the other two.

## Optional features

### Push

Web Push notifications to your phone and browsers: a session waiting on you, an
ask, a task ready for review. [push.md](push.md).

- **Needs:** a VAPID key pair, which the Compose stack generates on its first
  start, and an HTTPS address for any device but this machine's own browser (a
  service worker needs one): [the Tailscale guide](guides/tailscale.md).
- **`.env`:** nothing. To use your own key pair instead:

  ```sh
  docker compose run --rm --no-deps muster vapid generate >> .env   # appends the two keys
  ```

  `MUSTER_VAPID_SUBJECT` (the contact address push services are given),
  `MUSTER_PUSH_EXTRA_HOSTS` (your own push hosts, such as a self-hosted ntfy)
  and `MUSTER_NOTIFY_LINK_HOSTS` (the external hosts an agent's
  [notification](push.md#an-agent-notifies-you) may link to) are optional ([configuration.md](configuration.md#muster-server-optional-features)).
- **Profile:** none.
- **Check:** `web push: ENABLED`. Then **Account → Notifications → Send a
  test notification**.
- **Guide:** [guides/push.md](guides/push.md).

### Dictation

A microphone on every message box, with a live waveform while it records: ✓
puts the transcript in the box for you to check before Send, ↑ transcribes and
sends it through the box's own Send. [dictation.md](dictation.md) has the
protocol and limits.

- **Needs:** a speech-to-text service that answers OpenAI's
  `POST /v1/audio/transcriptions`. Three ways:
  1. **`stt` profile (bundled, CPU).** [speaches](https://github.com/speaches-ai/speaches),
     a faster-whisper server, pinned by digest. No GPU; the model
     (`Systran/faster-whisper-small` unless you choose another) downloads on
     its first start, about 0.5 GB. Allow 20 GB of disk for a local model.
  2. **`stt-cohere` profile (bundled, GPU).** muster's own image,
     `ghcr.io/zacxdev/muster-stt-cohere`, around Cohere's transcription model:
     more accurate. Needs an NVIDIA GPU with about 6 GB free, the NVIDIA
     container toolkit, amd64, and a Hugging Face token from an account that
     accepted the model's licence.
  3. **Your own OpenAI-compatible API key.** No container; recordings go to
     that provider.
- **`.env`, option 1** (one line, plus the profile):

  ```sh
  COMPOSE_PROFILES=stt
  MUSTER_STT_TOKEN=<a random secret>    # e.g. openssl rand -hex 32
  ```

  With only the token set, muster points itself at the `stt-whisper` service
  (`MUSTER_STT_URL=http://stt-whisper:8000`) and both sides use the same model.
  Set `MUSTER_STT_MODEL` to change the model for both.
- **`.env`, option 2:**

  ```sh
  COMPOSE_PROFILES=stt-cohere
  MUSTER_STT_URL=http://stt-cohere:8000
  MUSTER_STT_TOKEN=<a random secret>
  MUSTER_STT_MODEL=CohereLabs/cohere-transcribe-03-2026   # ignored by the server; keeps the log line accurate
  HF_TOKEN=<your Hugging Face token>
  ```

- **`.env`, option 3:** `MUSTER_STT_URL=https://api.openai.com`,
  `MUSTER_STT_TOKEN=<your key>`, `MUSTER_STT_MODEL=whisper-1`. No profile.
- **Check:** `dictation: ON — MUSTER_STT_TOKEN is set; …`, which names the URL
  and model. `muster doctor`'s `dictation` check transcribes a bundled voice
  sample through muster. Off, no microphone is drawn.
- **Guide:** [guides/speech-to-text.md](guides/speech-to-text.md).

### Attachments

Attach files in the message box (the paperclip, paste, or drop). The agent gets
a short-lived link signed by muster, on muster's own address.
[uploads.md](uploads.md).

- **Needs:** an S3-compatible store and `MUSTER_PUBLIC_URL` (every link is
  written on it). A fresh install sets it to this machine's
  `http://localhost:<port>` (`install.sh`, which INSTALL.md runs), and
  INSTALL.md to the HTTPS address with Tailscale. The `s3` profile bundles one:
  [Silo](https://github.com/pgsty/silo), pgsty's maintained fork of MinIO
  (upstream MinIO is archived and no longer publishes images), pinned by
  digest, not published on the host. It creates the bucket and a lifecycle
  rule (expire `uploads/` after 8 days) when it starts.
- **`.env`, with the bundled store** (two lines, plus the profile):

  ```sh
  COMPOSE_PROFILES=s3
  S3_STORE_SECRET_KEY=<a random secret, 8+ characters>    # the store's root password, and muster's secret key
  MUSTER_UPLOAD_SIGNING_KEY=<32+ random bytes>            # e.g. openssl rand -base64 48
  ```

  With the store's secret set, muster uses `http://s3:9000`, bucket
  `muster-uploads`, access key `muster` and that secret — the store's own —
  for whichever `MUSTER_S3_*` setting `.env` leaves unset.
- **`.env`, with your own store:** no profile and **no**
  `S3_STORE_SECRET_KEY`; set `MUSTER_S3_ENDPOINT`, `MUSTER_S3_BUCKET`,
  `MUSTER_S3_ACCESS_KEY`, `MUSTER_S3_SECRET_KEY` (and `MUSTER_S3_REGION` if not
  `us-east-1`) plus the signing key. Nothing is filled in for you here: one
  left out is reported as `OFF (MISCONFIGURED)` naming it, never replaced by
  the bundled store's. Do not leave `S3_STORE_SECRET_KEY` in `.env` beside your
  own `MUSTER_S3_ENDPOINT`: the compose file then refuses the pair (attachments
  `OFF (MISCONFIGURED)`, the bucket naming `S3_STORE_SECRET_KEY`) rather than
  send the bundled store's key to your endpoint. The key's
  policy and the lifecycle rule are in [uploads.md](uploads.md#configuration).
- **Limits:** `MUSTER_UPLOAD_MAX_BYTES` (25 MiB), `MUSTER_UPLOAD_LINK_TTL` (24h).
- **Check:** `file attachments: ON — files go to MUSTER_S3_ENDPOINT=…`. A
  partial set says `OFF (MISCONFIGURED)` and names what is missing; it never
  stops muster. A line starting `uploads: the bucket answered at boot` means
  muster reached the bucket.
- **Guide:** [guides/s3.md](guides/s3.md).

### Suggested replies

Up to three reply chips when a mirrored session hands back to you;
a tap fills the box, never sends. [suggested-replies.md](suggested-replies.md).

- **Needs:** an [OpenRouter](https://openrouter.ai) API key. Suggestions are
  generated on the session owner's key. With one shared password everyone is
  the admin, whose key is this one; members of a multi-user install store
  their own (that needs [connectors](#connectors)).
- **`.env`:** `MUSTER_AGENT_OPENROUTER_KEY=<your key>`. Optional:
  `MUSTER_SUGGEST_MODEL` (default `openai/gpt-6-luna`), `MUSTER_SUGGEST=off`
  to turn them off for everyone, `MUSTER_SUGGEST=on` to turn them on for
  everyone on a server with **no database** (there is no per-user switch
  there; with a database it changes nothing).
- **Default:** off until you set `MUSTER_AGENT_OPENROUTER_KEY` in `.env`:
  without a key no suggestion can be made, and muster reports the feature as
  off, needing that variable. With the key set, suggestions are still **off
  for each user until they turn them on**: a user who has never chosen gets
  no chips and no model call is made for them. With no database nobody can
  choose, so they are off for everyone unless `MUSTER_SUGGEST=on`.
- **Check:** `muster doctor` or the Features page; then turn them on in
  **Account → Suggested replies** (the per-user switch: on, and off again),
  and chips appear above the box when a session finishes a turn with its
  Rendered view open.
- **Guide:** [guides/openrouter.md](guides/openrouter.md).

### Focus

A short title and a sentence or three per session saying what it is doing now;
search finds a session by it, and the chief reads it. A session's first good
focus title also becomes its stable [name](focus.md#a-sessions-name), which you
can change with **Rename…**. [focus.md](focus.md).

- **Needs:** the same OpenRouter key as [suggested replies](#suggested-replies).
  Off until you set `MUSTER_AGENT_OPENROUTER_KEY` in `.env`; muster then
  reports it as off, needing that variable.
- **`.env`:** `MUSTER_AGENT_OPENROUTER_KEY=<your key>`. Optional:
  `MUSTER_FOCUS_INTERVAL` (15m; `0` turns it off), `MUSTER_FOCUS_RETENTION`,
  `MUSTER_FOCUS_MODEL` (default `scaledown/summarize`; any OpenRouter model
  that keeps to the two-line `Title:` / `Description:` format).
- **Check:** `muster doctor` or the Features page; after a pass (every 15
  minutes), search (`/`) finds a session by its focus title.
- **Guide:** [guides/openrouter.md](guides/openrouter.md).

### Agent ask tool

A Claude Code session asks you a question (`attention_ask`) and waits for your
answer (`attention_wait`) instead of stopping; the question shows on the Asks
page and your phone. [attention.md](attention.md#mirrored-claude-code-sessions).

- **Needs, on each machine:** Claude Code installed (`claude` on PATH:
  `curl -fsSL https://claude.ai/install.sh | bash`, which needs no Node.js, or
  `npm install -g @anthropic-ai/claude-code`, which needs Node.js and npm; a
  fresh server has neither), `muster-mirror` serving its local MCP endpoint,
  and Claude Code configured to use it. Nothing on the server. A session that
  asks must be signed in to Claude (its owner's login); the setup below needs
  none. `muster doctor`'s `mcp-registration` check tells "not installed" from
  "not registered".
- **Steps, on each machine** (INSTALL.md's "Optional features" points here when you ask for it):
  1. Turn on the endpoint: add `MUSTER_MIRROR_MCP_LISTEN=127.0.0.1:47823` to
     `~/.config/muster-mirror/env` and restart `muster-mirror`. The line is
     yours: install.sh keeps it every time it runs again (INSTALL.md, "Install
     muster on this machine"). How to restart depends on the machine:
     - **Linux:** `systemctl --user restart muster-mirror`.
     - **macOS:** run the installer again
       (`curl -fsSL https://github.com/ZacxDev/muster/releases/latest/download/install.sh | sh`).
       A restart is not enough: the launchd service holds a copy of the
       settings made when the installer last ran, and the installer writes a
       new one. It also updates muster to the latest release.
     - **A machine that joined a hub** (macOS, or anywhere you re-run the
       installer): add `MUSTER_JOIN_URL=<hub>` to the installer's command, as
       when you installed it (on macOS, `muster doctor` prints the exact
       command, with the hub's address from this machine's settings). Without it, on a
       machine with Docker, the installer starts a muster server here at
       `http://localhost:<port>`; the mirror token it kept from the hub gets
       a 401 from that new server, so it deletes the token file; it mints a
       token on the new server; and it rewrites `MUSTER_MIRROR_URL` in
       `~/.config/muster-mirror/env` to that localhost address. This machine's
       sessions then show on the new local muster, not on the hub. To go back,
       mint a new token for this machine on the hub, write it to
       `~/.config/muster-mirror/token`, and run the installer again with
       `MUSTER_JOIN_URL`. Without Docker it stops before changing anything.
     - **Linux without a systemd user session** (WSL, a container): stop the
       `muster-mirror` you started by hand and start it again the same way
       (`set -a; . ~/.config/muster-mirror/env; set +a; ~/.local/bin/muster-mirror`).

     On its first start with the endpoint on, muster-mirror writes a secret
     (mode 600) to a file; [Where the MCP secret is](#where-the-mcp-secret-is),
     below, says how to find that file.
  2. Register it with Claude Code, for this user:

     ```sh
     claude mcp add-json --scope user muster '{"type":"http","url":"http://127.0.0.1:47823/mcp","headers":{"Authorization":"Bearer ${MUSTER_MIRROR_MCP_SECRET:-}","X-Muster-Pane":"${TMUX_PANE:-}","X-Muster-Tmux":"${TMUX:-}"}}'
     ```

     The single quotes matter: Claude Code expands the `${…}` itself, in each
     session.
  3. Export the secret in the shell tmux starts (`~/.zshrc` or `~/.bashrc`),
     with `<path>` the secret's path ([Where the MCP secret is](#where-the-mcp-secret-is)):

     ```sh
     export MUSTER_MIRROR_MCP_SECRET="$(cat '<path>')"
     ```

- **Check:** the host's log (`journalctl --user -u muster-mirror` on Linux,
  `~/Library/Logs/muster-mirror.log` on macOS) says `muster-mirror: MCP
  endpoint for this host's Claude Code sessions at http://127.0.0.1:47823/mcp
  (secret in <path>)`, or `the MCP endpoint is OFF, … <reason>`; in a **new**
  Claude Code session started in tmux, `/mcp` lists `muster` connected with
  its tools.

#### Where the MCP secret is

Every call to the endpoint must present muster-mirror's local secret. Its path
differs by OS, and a settings line can move it, so do not type it: copy it
from either of these, which both name the file:

- **muster-mirror's start-up log line**, which ends with the path:
  `muster-mirror: MCP endpoint for this host's Claude Code sessions at
  http://127.0.0.1:47823/mcp (secret in <path>)`. The log is
  `journalctl --user -u muster-mirror` on Linux,
  `~/Library/Logs/muster-mirror.log` on macOS, and the terminal for a
  `muster-mirror` you started by hand.
- **`muster doctor`**: its `mcp-endpoint` line ends `(its secret is in
  <path>)`, and while Claude Code is not registered yet, its
  `mcp-registration` fix prints the `export` line below with the path
  already in it.

The log line is the running muster-mirror's own word; the doctor computes the
same path by the same rule (`MUSTER_MIRROR_MCP_SECRET_FILE` in the settings,
else muster-mirror's directory under the user config directory).

Then, in the shell tmux starts:

```sh
export MUSTER_MIRROR_MCP_SECRET="$(cat '<path>')"
```

Keep the quotes (the macOS path has a space in it) and add nothing that hides
an error: a shell that cannot read the file says so each time it starts,
rather than exporting an empty secret that every session is then refused
with. opencode's entry names the same file as `{file:<path>}`.

### Ask cards

When Claude Code shows a multiple-choice question (`AskUserQuestion`), the
session's Rendered view shows the same question as a form you can answer from
your phone. [mirroring.md](mirroring.md#answering-claudes-questions).

- **Needs, on each machine:** a Claude Code `PreToolUse` hook. INSTALL.md's
  `muster-mirror` service already runs with `MUSTER_MIRROR_WRITE_HOOK_CONFIG=1`,
  which the hook relies on.
- **Steps:** with no `~/.claude/settings.json` yet, this is the whole file:

  ```json
  {
    "hooks": {
      "PreToolUse": [
        {"matcher": "AskUserQuestion",
         "hooks": [{"type": "command", "command": "muster-mirror ask", "timeout": 10}]}
      ]
    }
  }
  ```

  With one already, merge it in, keeping everything there: add the
  `PreToolUse` entry inside its `hooks` object (create `hooks` if it has
  none), appended to a `PreToolUse` list it already has.

  `muster-mirror` must be on the `PATH` Claude Code runs hooks with (INSTALL.md
  puts it in `~/.local/bin`).

  A hook of your own that wraps it works too (a script that vets the question
  first, say): it must run `muster-mirror ask` with the hook's stdin and print
  nothing for it. Each run leaves the time in
  `$XDG_STATE_HOME/muster-mirror/ask-last-run` (else `~/.local/state/…`), which
  `muster doctor` reads to confirm the wrapper runs it: until it has run once in
  14 days, doctor says the cards are unconfirmed.
- **Check:** ask a Claude Code session in tmux to ask you a multiple-choice
  question; the Rendered view shows it as a form.

### Chief

Your fleet agent. Ask it what every session and agent is working on and who is
on what, and have it route a task, a request or an idea to the session already
on it. Plugin messages and your sessions' `chief_ask` questions go to it, and
home opens its chat. [chief.md](chief.md); what to ask it, with real replies:
[chief-cookbook.md](chief-cookbook.md).

- **Default: on one of your machines**, with nothing to set (Compose, and any
  install with no agent provisioner). Each user chooses one of their connected
  machines under **Account → Chief → Runs on**, and muster starts the chief
  there as a Claude Code window, as that machine's user, on its own Claude Code
  login ([chief.md](chief.md#on-one-of-your-machines)).
- **Needs, on that machine:** `muster host` with `-interactive` and
  `-agent-spawn` (the install guide asks about it: "Ask the person, once" in
  [INSTALL.md](../INSTALL.md)), `-mcp-listen` (the chief's tools come through it), and
  `claude` installed and logged in.
- 🔴 **It inherits what that machine's user can reach:** command-line logins and
  tokens, environment variables, files, and Claude Code hooks. Before you choose
  a machine, think about what its user can reach
  ([chief.md](chief.md#on-one-of-your-machines)).
- `MUSTER_CHIEF_RUNTIME=none` offers no chief at all. Beside an agent
  provisioner (Kubernetes) the chief runs in its own pod, through the
  [agent provisioner](#dispatch), unless `MUSTER_CHIEF_RUNTIME=host`.
- **Routing work to sessions** also needs [session routing](#session-routing):
  `MUSTER_SESSION_ROUTING=1` (not plugins: an idea you type in the chief's chat
  and your tasks are routed without them). Account → Chief says whether it is on.
- **Summaries** of what each session is doing need no key of their own. With
  [focus](#focus) on, the chief also reads each session's focus title.
- **Check:** `chief runtime: HOST (MUSTER_CHIEF_RUNTIME=host, the default …)`
  in `docker compose logs muster`; `muster doctor` lists `chief` on.

**In a container instead: the chief-container add-on.** A
[claude-code-agent](provisioner.md#agent-kinds) container beside muster, which
muster configures through a shared volume, with no Docker socket; the admin's
chief only.

- **Needs:** the add-on file (the release's `chief-container.yml`, saved as
  `addons/chief-container.yml` beside `docker-compose.yml`), the
  [connector store](#connectors)'s key, and **one credential**:
  - a Claude subscription token (`claude setup-token`), or
  - an [OpenRouter](https://openrouter.ai) key, through muster's LLM proxy, on
    `deepseek/deepseek-v4.1-flash` unless `MUSTER_CHIEF_LLM_MODEL` names
    another model. 🔴 **muster adds no budget of its own: set a credit limit on
    the key itself** at [openrouter.ai/settings/keys](https://openrouter.ai/settings/keys).
    That limit is the only spending cap.
- **`.env`:**

  ```sh
  COMPOSE_FILE=docker-compose.yml:addons/chief-container.yml   # sets MUSTER_CHIEF_RUNTIME=compose
  MUSTER_CONNECTOR_ENCRYPTION_KEY=<openssl rand -base64 32>   # if not set already
  MUSTER_CHIEF_CLAUDE_TOKEN=<claude setup-token>   # OR MUSTER_AGENT_OPENROUTER_KEY=<key>
  ```

  Then `docker compose up -d --wait`, and **Account → Chief → Turn the chief
  on**. The subscription token wins when both are set. An install from before
  the add-on (the `chief` profile) is moved to it by `install.sh`
  ([chief.md](chief.md#on-the-docker-compose-install)).
- **What it does not do:**
  - one chief per install: the admin's (user 1). Other users' Account page says
    so;
  - no other agents: agent dispatch still needs [Kubernetes](#dispatch);
  - no Terminal view (its output is in `docker compose logs chief`);
  - no `muster chief replace`;
  - amd64 hosts only: the `claude-code-agent` image has no arm64 build;
  - its **network is not confined**: its container reaches the internet. It
    is on a network of its own with muster, and cannot reach Postgres, S3 or
    STT.

  Details are in [chief.md](chief.md#on-the-docker-compose-install).
- **Turning it off** stops the Claude Code CLI in the container. The container
  stays up and idle.
- **Removing it:** turn it Off, run `docker compose rm -sf chief chief-init`
  while `.env` still names the add-on, take its lines out of `.env`, and delete
  its volumes ([chief.md](chief.md#on-the-docker-compose-install) has the
  commands). Moving it to one of your machines instead is Account → Chief →
  **Move the chief there** ([chief.md](chief.md#from-a-container-to-a-machine)).
- **Check:** `chief runtime: COMPOSE (MUSTER_CHIEF_RUNTIME=compose) — …` in
  `docker compose logs muster`; Account → Chief reads **On.** and names its
  credential; `muster doctor` lists `chief` on. With the chief on and the
  container down, Account → Chief says the container is not answering.

### Session state

Every stop of a session becomes an episode, pushed **once** (naming the
session, never quoting it) — except a stall the stall classifier judged as
asking nothing, which is not pushed unless the chief says notify: its session
is marked **Stalled** in the sidebar's Agents list instead. A stop no
classifier judged (none runs, or its call failed) is pushed. Open stops are listed as rows of the Asks page's **Waiting** group
([attention.md](attention.md#stalled--waiting-session-state)).

- **On by default in the Compose stack.** The compose file sets
  `MUSTER_SESSION_STATE=1` unless `.env` says otherwise. (The server binary on
  its own defaults to off.)
- **Upgrading switches it on.** An install made before this default, upgraded
  with the new `docker-compose.yml`, moves to one push per stop at its next
  start. To keep the old notifications, put `MUSTER_SESSION_STATE=0` in `.env`.
- **Needs:** nothing beyond the core: only the database it already has. Its
  stall classifier runs only where [chief nudges](#chief-nudges) run.
- **Turning it off:** `MUSTER_SESSION_STATE=0` in `.env` (an empty value does
  the same; only `1`, `true`, `yes` or `on` is on). Off, there are no episodes
  and no stalled / waiting rows, and notifications are as before session
  state: a push when a window starts waiting, and the chief's stall notice,
  instead of one push per stop.
- **Check:** `session state: ON (MUSTER_SESSION_STATE=1) — …`; off, the line
  reads `session state: OFF — MUSTER_SESSION_STATE is unset` (for `0` too).

### Managed sessions

For a session that works in rounds and then goes idle: open it, choose **⋯ →
Keep this session going**, and save the prompt you would have typed. When the
session has been idle for 15 minutes your chief reads its last message and
either sends your prompt, word for word, waits for results that are not in yet,
or stops and tells you. A question for you or a usage limit holds it until that
is over, and you are told once. It grants no approval
([managed-sessions.md](managed-sessions.md)).

- **Needs:** the [chief](#chief), running where muster can ask it for a check
  (a chief on one of your own machines cannot make one), and the
  [mirror](#mirror) on a computer that takes typing. With
  [chief nudges](#chief-nudges) on too, muster can tell a session that asked you
  something from one that only finished, and stays quiet between rounds.
- **Turn it on:** `MUSTER_MANAGED_SESSIONS=1` in `.env`, then turn it on for one
  session on its page. Nothing is sent to any other.
- **Cost:** one check on your chief per round.
- **Check:** `managed sessions: ON (MUSTER_MANAGED_SESSIONS=1) — …`; off,
  `managed sessions: OFF — MUSTER_MANAGED_SESSIONS is unset`.

### Fleet digest

A card at the top of the chief panel, above whichever chat is open, that groups
every one of your own sessions by what it needs — Needs you, Waiting on checks,
Working, Done, Stalled — with a drill-in per session and a Fleet
side chat to ask the chief about one ([chief.md](chief.md#fleet-digest)). No
model and no chief turn: muster draws it from what it already knows.

- **Needs:** [session state](#session-state) for the states, and the
  [chief](#chief). The Waiting on checks and Done groups also need
  [session routing](#session-routing) and [PR mail routing](#pr-mail-routing) (`MUSTER_SESSION_ROUTING=1`, `MUSTER_PR_MAIL_SENDERS`) for the pull requests each session created, and the [GitHub App](#github-app) for their states. Without the first, sessions have no pull requests;
  without the App, every state is unknown. Either way those sessions are
  Stalled. States are read only for an owner the App admits (an admin, or a
  team `MUSTER_TEAMS_ON_GITHUB_APP` lists). The boot line says which.
- **Turn it on:** `MUSTER_FLEET_DIGEST=1` in `.env`. It also adds the fleet
  fields to the chief's `fleet_list`.
- **Turning it off:** unset it. The panel then has no card, its routes answer
  404 and `fleet_list` is as before.
- **Check:** `fleet digest: ON (MUSTER_FLEET_DIGEST=1) — …`; off, the line
  reads `fleet digest: OFF — MUSTER_FLEET_DIGEST is unset`.

### Fleet Cairn

If you record work in [Cairn](https://github.com/ZacxDev/cairn), the chief can
say which work arc one of your Claude Code sessions belongs to, and what that
arc's summary says is happening now and next ([chief.md](chief.md#a-sessions-cairn-arc-session_arc)).
Each session's own host reads the store, with its own `cairn` client and
credentials: muster's server and the chief hold no Cairn credential.

- **Needs:** the [chief](#chief) and the [mirror](#mirror); on each machine
  whose sessions it should read, the `cairn` client and `muster-mirror` started
  with `MUSTER_MIRROR_CAIRN=1` ([mirroring.md](mirroring.md#reading-a-sessions-cairn-arc--cairn)).
- **Turn it on:** `MUSTER_FLEET_CAIRN=1` in `.env`. The chief is then offered
  `session_arc` and [`session_cairn_search`](chief.md#searching-a-sessions-cairn-entries-session_cairn_search)
  (a search of one session's Cairn entries, which needs a `cairn` client with
  `search --json` on that host), `session_context` carries a short arc block, and `fleet_list`,
  `sessions_overview` and the fleet report carry an arc line per session from
  each host's pushed, cached read ([chief.md](chief.md#arc-lines-in-the-fleet-reads)).
- **Turning it off:** unset it. The tools are not offered, and `session_context`
  and the fleet reads are as before.
- **Check:** `fleet cairn: ON (MUSTER_FLEET_CAIRN=1) — …`; off, the line reads
  `fleet cairn: OFF — MUSTER_FLEET_CAIRN is unset`.

### Morning report

"While you were away": once a day, at 08:00 in one zone the server sets
(the server's local zone by default, which is UTC in a container that names
none), muster writes you a report at `/morning/<date>` (the newest at
`/morning`) — and, only with `MUSTER_MORNING_REPORT_PUSH=1`, **one**
notification on a day something happened overnight that opens it. The page
has four parts:

1. **Waiting on you**: every question still open for you — the chief's, your
   sessions' and your agents' — as the Asks page's own cards, so you answer
   one right there, each with how long it has left ("Answer within 3h").
   Only your own questions are listed, never a team's.
2. **Done overnight**: pull requests your sessions created that merged, by
   their titles; and complete tasks that changed overnight, said as exactly
   that ("Complete task, changed overnight"), since muster keeps no time a
   task was finished.
3. **Stuck**: sessions idle with nothing running, or stopped on an error
   (the same rule the chief's stall nudges use), and agents you started that
   failed overnight.
4. **Usage and cost**: how long your chief worked overnight; each Claude
   plan's latest usage reading ("Claude plan 1: short-term limit 37% used, weekly limit 62% used");
   and the chief's OpenRouter cost on the last whole UTC day, where its
   OpenRouter sessions are on. A part with no source says so in plain words
   ("Usage isn't tracked on this server", "Cost isn't tracked for Claude
   plans"); an admin sees the setting behind it in the ⓘ.

It is **read-only**: it reads muster's own records and never nudges, sends,
asks or changes a task. No model is called. The notification carries counts
only (`1 question for you · 3 merged · 2 stuck`), never a session's, a task's
or a question's text.

- **Overnight** is from one report time to the next: a question asked a
  minute after 08:00 is tomorrow's news.
- **The notification's count** of questions is every question still open,
  old ones included; only a question asked overnight makes a day send it.
- **Quiet days:** no notification when no question was asked overnight, no
  pull request merged, nothing got newly stuck, and every pull request was
  checked. The day's page still exists and says so. Shown but never enough on
  their own to send it: a question asked before the night (asks wait up to a
  day), a session stuck since before the night, a task that only changed, and
  usage. A pull request whose state could not be read, or more recent pull
  requests than one report checks (30), always sends it, saying so.
- **Once a day:** each report is recorded per person per day, so a restart
  never sends it twice. A server that was down at the report time sends it up
  to 2 hours late, and skips the day after that.
- **Needs:** a database. Merged pull requests need
  [session routing](#session-routing) and [PR mail routing](#pr-mail-routing)
  for the pull requests your sessions created, and the [GitHub App](#github-app)
  for whether they merged; without them the page says so. Plan usage needs
  `MUSTER_CC_USAGE_POLL=1`; cost needs the chief's OpenRouter sessions.
- **Known limits:** plan usage is the latest reading, not a sum over the
  night. Only the chief's working time is recorded; other agents' hours are
  not. OpenRouter cost is booked per UTC day, so the report shows the last
  whole UTC day before 08:00 (the day it falls in is still running, and the
  next report shows it); each day is counted once.
- **Turn it on:** `MUSTER_MORNING_REPORT=1` in `.env`; the zone of its 08:00
  is `MUSTER_MORNING_REPORT_TZ` (an IANA zone, such as `Europe/Berlin`).
  Unset, it is the server's local zone: the process's `TZ` variable, else
  `/etc/localtime`, else UTC. With Docker Compose set
  `MUSTER_MORNING_REPORT_TZ` itself: a `TZ` in `.env` does not reach muster.
- **Turning it off:** unset it. No report is written and `/morning` answers 404.
- **Its notification:** off by default — the report decides nothing, so it
  waits without buzzing a phone: once today's report is written, the chief
  panel shows **This morning** above the chat, opening it (and `/morning` is
  always the newest). `MUSTER_MORNING_REPORT_PUSH=1` pushes it on a day
  something happened, once.
- **Check:** `morning report: ON (MUSTER_MORNING_REPORT=1) — one report a day at
  08:00 Europe/Berlin (MUSTER_MORNING_REPORT_TZ), NOT PUSHED: it is at /morning
  (MUSTER_MORNING_REPORT_PUSH is unset) …`, or with the zone unset
  `08:00 in the server's local zone, now UTC, UTC+00:00 …`; off, the line reads `morning report: OFF —
  MUSTER_MORNING_REPORT is unset`.

### Ask log

Every question an agent asks you — a plain-text question at the end of a
turn, an `AskUserQuestion` picker, an `attention_ask`, an opencode form or
permission request — is recorded with your answer, who gave it and how long
it took ([asks.md](asks.md)). Telemetry only: nothing is answered for you.

- **Needs:** nothing beyond the core's database.
- **Turn it on:** `MUSTER_ASK_LOG=1` in `.env`. `MUSTER_ASK_LOG_TEXT_TTL`
  (default `720h`) is how long question and answer text is kept;
  `MUSTER_ASK_LOG_CLASSIFY=1` also stores the stall classifier's scores (it
  needs [chief nudges](#chief-nudges)' classifier).
- **Privacy:** redacted on the way in, yours only, text cleared after the TTL.
- **Reading it:** the Asks page's **Log** tab, `GET /api/asks/log` and
  `/api/asks/summary` (a personal token), and `muster asks log` / `muster asks
  summary` ([reading the log](asks.md#reading-the-log)). Off, the tab says how
  to turn it on and the routes answer the typed `feature_disabled` 404.
- **Check:** `ask log: ON (MUSTER_ASK_LOG=1) — …`; off, the line reads
  `ask log: OFF — MUSTER_ASK_LOG is unset; …`.

### Pages

Agents publish small pages for you — a showcase, questions, a form, file
uploads, an approval, or their own script in a sandbox — shown to you at once
(a card in the chat, a push), and shared with a link anyone can open: one tap
on Share, or an agent's request, which goes live at once unless you turned
off **Let my agents share pages without asking** on your Account page (each
user's own choice, on by default; off, it waits for your approval). What viewers send comes back to the agent as
data, and you are notified. [pages.md](pages.md).

- **Needs:** the core's database, and `MUSTER_PUBLIC_URL` (links are written on
  it). An `upload` block needs [attachments](#attachments).
- **Turn it on:** `MUSTER_PAGES=1` in `.env`.
- **Safety:** a page is served sandboxed, with no network; it never runs as
  muster. By default an agent's share request makes its link live at once and
  you are told each time; turn off **Let my agents share pages without
  asking** (Account → Pages) to approve every link an agent asks for. You can
  revoke any link.
- **Check:** `shareable pages: ON (MUSTER_PAGES=1) — …`; off, the line reads
  `shareable pages: OFF — MUSTER_PAGES is unset`.

### Scheduled host jobs

A fixed command one of your machines runs on a cron (UTC), its stdout written
to a page when it changed, each run recorded and each failure an Attention
item. The jobs are declared on the machine, in its muster-mirror jobs file;
muster fires, records and alerts, and can never add or change a command.
[host-jobs.md](host-jobs.md).

- **Needs:** the core's database and mirror, [pages](#pages), and a current
  `muster-mirror` on the machine.
- **Turn it on:** write the machine's jobs file and point `muster-mirror` at it
  (`-jobs-file` / `MUSTER_MIRROR_JOBS_FILE`, [configuration.md](configuration.md)),
  then restart it. A team host's jobs are refused.
- **Check:** `muster job list` lists the machine's jobs; `muster job run <name>`
  runs one, and `muster job runs <name>` shows how it ended.

### Branding

The server's own logo and display name, drawn in the header, on the sign-in
page, as the app and notification icon, and published at `GET /api/instance`
for the apps. [branding.md](branding.md).

- **Needs:** the core's database. There is no environment variable: an admin
  sets it in the UI.
- **Turn it on:** **Account** page, as an admin
  ([branding.md](branding.md#setting-it)).
- **Check:** the header shows the logo; `GET /api/instance` names it.

### Theme and the plugin UI kit

The server's colours: a preset or an admin's own accent, checked for contrast
before it is saved, drawn on muster's pages and served with muster's component
styles, icons and a small script at `/ui-kit/v1/`, so a plugin's own page
matches muster and follows the theme. [ui-kit.md](ui-kit.md).

- **Needs:** the core's database to keep a theme; the kit is served without
  one, in the default theme.
- **Turn it on:** **Account → Server appearance → Theme**, as an admin
  ([ui-kit.md](ui-kit.md#the-theme)); a plugin links the kit
  ([plugins.md](plugins.md#app-tab)).
- **Check:** `GET /ui-kit/v1/kit.css` answers; `GET /api/instance` names the
  theme.

### Usage page

What the chief costs: every chief turn's tokens, who handled each plugin
message (a routing rule, muster's own paths, or the chief), on `/usage`.
[usage.md](usage.md).

- **Needs:** the core's database. It is on whenever there is one; it has
  something to show once the [chief](#chief) handles [plugin](#plugins)
  messages.
- **Turn it on:** nothing to set.
- **Check:** open `/usage` (linked from `/plugins` and `/rules`).

### Connectors

A sealed store of HTTP credentials (and read-only Postgres connectors) that
agents use through muster's proxy without seeing the secret; it also holds each
member's own Claude token and OpenRouter key. [connectors.md](connectors.md).

- **Needs:** a 32-byte key. Agents using connectors need [dispatch](#dispatch)
  and `MUSTER_AGENT_CONNECT_URL` with `MUSTER_CONNECT_PORT`; members'
  credentials need only the key.
- **`.env`:** `MUSTER_CONNECTOR_ENCRYPTION_KEY=<openssl rand -hex 32>` (64 hex
  digits, or base64 of 32 bytes).
  Keep it: losing it loses every stored secret. Optionally
  `MUSTER_DIAL_DENY_PRIVATE=1` refuses postgres connectors to loopback and
  private addresses
  ([connectors.md](connectors.md#refusing-private-addresses)).
- **Check:** with the key alone, `connector store: MEMBERS' CREDENTIALS ONLY — …`
  and Account → Credentials takes keys; with the agent connect URL too,
  `connector store: ENABLED — …` and the Connectors tab appears.
- **Guide:** [guides/connectors.md](guides/connectors.md).

### GitHub App

muster's GitHub identity for its admins, and agent tokens limited to one
repository for an hour. [github-app.md](github-app.md).

- **Needs:** a GitHub App you register (github-app.md walks through it) and
  [connectors](#connectors). The tokens are for [dispatched agents](#dispatch).
- **`.env`:** `MUSTER_GITHUB_APP_ID`, `MUSTER_GITHUB_APP_PRIVATE_KEY` (the PEM
  file's content on one line, in double quotes, with `\n` for each line break),
  `MUSTER_GITHUB_APP_ACCOUNTS` (`<login>:<id>,…`), and optionally
  `MUSTER_GITHUB_APP_ACCESS=read`.
- **Check:** `github app: ON — …`.
- **Guide:** [guides/github-app.md](guides/github-app.md).

### Accounts

Per-user accounts instead of one shared password: passkeys, invites, admin and
member roles, kept apart by row-level security. [auth.md](auth.md).

- **Advanced. Needs a [GoTrue](https://github.com/supabase/auth) server you run
  yourself**, reachable from the muster container, issuing tokens as auth.md
  describes; the Compose stack does not include one. Browsers sign in only on
  the browser listener in this mode, which the Compose stack publishes
  already ([Reaching muster](#reaching-muster)).
- **`.env`:**

  ```sh
  MUSTER_AUTH_MODE=gotrue
  MUSTER_GOTRUE_URL=http://<your gotrue>:9999
  MUSTER_GOTRUE_JWT_SECRET=<GoTrue's HS256 secret, 32+ characters>
  MUSTER_DIRECT_CLIENTS=1
  ```

  The last line declares that browsers reach the port directly; this mode
  refuses to start without a declaration. With `tailscale serve` (below) or
  another proxy in front, set `MUSTER_TRUSTED_PROXIES` and
  `MUSTER_CLIENT_IP_HEADER` instead
  ([configuration.md](configuration.md#client-addresses-behind-a-proxy)).

- **The browser listener is published already**, on `127.0.0.1:8107`
  (`MUSTER_BROWSER_HOST_PORT`, `MUSTER_BIND`): point `tailscale serve` at 8107
  instead of 8105 (not 8106: with the chief on, that is the Compose stack's
  connect port). docs/auth.md has
  [an override that also runs a GoTrue](auth.md#a-gotrue-server-beside-the-compose-stack).
- **`MUSTER_PUBLIC_URL` is the browser listener's address:** with Tailscale,
  the `https://` one `tailscale serve` now forwards to 8107; on this machine
  only, `http://localhost:8107`. The main port (8105) refuses a browser in
  this mode; `muster doctor` and `install.sh` name the browser listener's
  address instead.
- **Then:** `docker compose exec muster /muster-server invite --claim-admin`
  prints the link that binds your GoTrue login to the admin.
- **Check:** `human web tier: GOTRUE (MUSTER_AUTH_MODE=gotrue) — …` and
  `gotrue: CONFIGURED`. This mode is not exercised by the Compose stack's own
  tests.
- **Guide:** [guides/gotrue.md](guides/gotrue.md).

### Teams

A group of people on one server sharing sessions, officers, tasks and a chief,
each person's role deciding what they may do; everything else stays private.
[auth.md](auth.md#teams); the design, [design/team-sharing.md](design/team-sharing.md).

- **Needs:** per-user [accounts](#accounts): a team is people, and the one
  shared password is one person. A team's chief and agents are
  [dispatched](#dispatch) ([chief.md](chief.md#a-teams-chief)); a team's
  machines are [team hosts](mirroring.md#team-hosts).
- **Turn it on:** an admin creates a team on **Admin → Teams**
  (`/admin/teams`), naming its first manager. Lending a team the server's
  Claude pool or the GitHub App is one setting each
  (`MUSTER_TEAMS_ON_SERVER_POOL`, `MUSTER_TEAMS_ON_GITHUB_APP`;
  [configuration.md](configuration.md#muster-server-optional-features)).
- **Check:** the team's page, `/teams/<id>`, lists its members; the boot log
  names each team a setting lends something to.

### Browser flows

Named, scripted jobs that run in a real browser you host, each approved by its
owner. [browser-flows.md](browser-flows.md).

- **Needs: a runner you host.** This repository has none, only the protocol.
  Without one, queued jobs expire.
- **`.env`:** nothing turns it on: the queue exists whenever there is a
  database. `MUSTER_FLOW_AGENT_DENY_WORDS` (your host, cluster and project
  names, comma-separated) keeps them out of agent-written flow text, and
  silences the boot warning about it.
- **Check:** open `/flows` (there is no menu link); a runner token is minted
  there.

### Telemetry

Front-end monitoring through Grafana Faro, and OpenTelemetry traces of opening a
session, browser to host. [telemetry.md](telemetry.md).

- **Needs:** a Faro collector, or an OTLP/HTTP endpoint (Tempo, an
  OpenTelemetry Collector), that you run.
- **`.env`:** `MUSTER_FARO_UPSTREAM=<your faro.receiver collect URL>` (through
  muster's own relay) or `MUSTER_FARO_URL`, with `MUSTER_FARO_API_KEY`;
  `OTEL_EXPORTER_OTLP_ENDPOINT=http://<collector>:4318` for traces, and
  optionally `MUSTER_TRACE_SAMPLE_RATIO`, `OTEL_SERVICE_NAME`,
  `OTEL_RESOURCE_ATTRIBUTES`, `OTEL_EXPORTER_OTLP_HEADERS`.
- **Check:** without an endpoint nothing is traced and nothing is logged about
  it; a bad tracing setting logs `telemetry: tracing stays off: …`.

### Android

The native Android app ([muster-android](https://github.com/ZacxDev/muster-android))
using this site's passkeys, and push through your own ntfy. ⚠ The app is at an
early stage and does little yet.

- **`.env`:** `MUSTER_ANDROID_PACKAGE` and `MUSTER_ANDROID_CERT_SHA256`
  (together), optionally `MUSTER_ANDROID_ALLOW_PIN_KEYS=1`,
  `MUSTER_PUSH_EXTRA_HOSTS` and, behind a single sign-on proxy,
  `MUSTER_ANDROID_SSO_ORIGINS`. [configuration.md](configuration.md#muster-server-optional-features).
- **Check:** `android passkeys: /.well-known/assetlinks.json serves …`.

### Service token

A service-to-service secret that acts as the admin, for another service of yours
that writes to muster (each request also names its actor in `X-Muster-Actor`).

- **`.env`:** `MUSTER_SERVICE_TOKEN=<32+ random characters>`.
- **Check:** `service-to-service tier: CONFIGURED …`; unset, those routes answer
  503 and the line says `DISABLED (fail-closed)`.

### Usage ping

An anonymous heartbeat, once a day, so the project can tell whether anyone
runs muster: a random install id, the version, deploy mode, OS/arch and the
connected hosts and agent sessions in bands (0, 1, 2-5, 6+). No names,
addresses or content. **On by default.** Exactly what is sent, where, and what
is kept: [usage-ping.md](usage-ping.md).

- **`.env`:** `MUSTER_USAGE_PING=off` turns it off; so does `DO_NOT_TRACK=1`.
  Each `muster-mirror` has its own switch, `MUSTER_MIRROR_USAGE_PING=off`.
- **Check:** `usage ping: ON — …` or `usage ping: OFF (<why>)` in the boot
  log; `muster doctor` lists it.

### Update check

Every 6 hours, and once shortly after it starts, muster asks GitHub which
release is the latest (one plain request to
`https://github.com/ZacxDev/muster/releases/latest`; nothing about this
install is sent). When a newer one is out, the sidebar's **More** says how far
behind this server is ("7 versions behind") with a link to what's new, and a
dot on **More** shows it while More is shut; from 10 versions behind both turn
into a warning. When there is none, More says "Up to date". An admin also gets **Update with an agent**, which starts
Claude Code on one of their computers (or asks their chief) to update muster
and check the result: [upgrading.md](upgrading.md). The running version is
always shown at the foot of **More**, check on or off. **On by default.**

- **`.env`:** `MUSTER_UPDATE_CHECK=off` turns it off; so does `DO_NOT_TRACK=1`.
- **Check:** `update check: ON — …` or `update check: OFF (<why>)` in the boot
  log; `muster doctor` lists it.

### Error reports

Every server keeps an [error log](errors.md) of what went wrong; it stays on
the server. **Opt-in**, it also sends the log's new groups to an intake every
15 minutes: each error's kind, where in muster's code, counts, versions and
its message with ids, paths and addresses removed, and a random install id —
no names, addresses or content. Exactly what is sent, and how to run your own
intake: [errors.md](errors.md#sending-reports-to-the-muster-project).

- **`.env`:** `MUSTER_ERROR_REPORT_URL=https://<intake>/api/error-reports` and
  `MUSTER_ERROR_REPORT_TOKEN=<the intake's error-report access key>`.
- **Check:** `error reports: ON — …` or `error reports: OFF (<why>)` in the boot
  log; `muster doctor`'s `error-reports` line says when the last report
  succeeded.

### Other settings

Tuning, none of which needs anything else. Each is one `.env` line; defaults
and ranges are in [configuration.md](configuration.md).

| variable | what it changes |
|---|---|
| `MUSTER_STEPUP_WINDOW` | how recent a sign-in, or a step-up action that succeeded, must be to type into a session, create an access key, pair a phone or approve a connector (1h, sliding) |
| `MUSTER_STEPUP_MAX_AGE` | the hard cap on that sliding window: how long after a sign-in or confirm a step-up action can still be fresh, however busy the session (12h) |
| `MUSTER_SEND_QUEUE_IDLE` | how idle a session must be before a queued message is sent (30s) |
| `MUSTER_TASK_REAP_AFTER` | when an idle task is tagged `stale` (168h) |
| `MUSTER_AGENTS_IDLE_AFTER` | when a session folds under **Idle** in the sidebar (14d) |
| `MUSTER_HOST_ICONS` | an icon per machine, e.g. `laptop=laptop,tower=server` |
| `MUSTER_LIVE_HEARTBEAT` | the live streams' heartbeat (15s) |
| `MUSTER_PUBLIC_URL`, `MUSTER_SECURE_COOKIES`, `MUSTER_HTTP_PORT`, `MUSTER_BIND`, `MUSTER_BROWSER_HOST_PORT`, `MUSTER_MACHINE_BIND` | the address and ports (INSTALL.md sets them; [Reaching muster](#reaching-muster)) |

## Advanced features

These need infrastructure you host yourself. Most of them build on
[dispatch](#dispatch), which needs Kubernetes.

### Dispatch

muster starts a coding agent on a task in its own pod, talks to it, stops and
deletes it. [provisioner.md](provisioner.md).

- **Needs Kubernetes.** The provisioner uses in-cluster credentials only, so
  muster itself must be deployed inside the cluster, with its RBAC: the Helm
  chart does both ([kubernetes.md](kubernetes.md)). It also needs an agent image:
  `images/claude-code-agent`, or a `gateway`-kind image you supply.
- **Not available in the Compose stack.** `docker-compose.yml` does not forward
  `MUSTER_AGENT_PROVISIONER`, `MUSTER_AGENT_GATEWAY`, `MUSTER_AGENT_KINDS` or the
  rest of the agent settings ([configuration.md](configuration.md#muster-server-agent-provisioning)),
  since they cannot work there. On Kubernetes, agents are started by the
  chief's `agent_dispatch` or by
  [`muster agent create`](provisioner.md#creating-an-agent-without-the-chief).
- **Check:** `agent provisioning: LIFECYCLE …` instead of `UNWIRED`.
- **Guide:** [guides/kubernetes.md](guides/kubernetes.md).

### Agent gateway

Chat with a dispatched agent, and delivery of its first turn (the kickoff):
`MUSTER_AGENT_GATEWAY=hooks-sha256` with the runtime's config and install
script, for a `gateway`-kind agent image you supply
([provisioner.md](provisioner.md#the-two-switches)). Needs [dispatch](#dispatch);
not available in the Compose stack. **Check:** `agent provisioning CHAT: WIRED …`.

### Claude Code agents

The `claude-code` agent kind: the Claude Code CLI in a pod (`images/claude-code-agent`),
on Claude subscription tokens, with worker pools and the jobs API
([provisioner.md](provisioner.md), [jobs.md](jobs.md)). `MUSTER_AGENT_KINDS=gateway,claude-code`,
`MUSTER_AGENT_CC_IMAGE`, `MUSTER_AGENT_CC_ACCOUNTS` and a
`MUSTER_AGENT_CC_TOKEN_<NAME>` per account. Needs [dispatch](#dispatch); not
available in the Compose stack.

### Chief session runtimes

A picker for the runtime (and Claude model) of each chief chat session:
`MUSTER_CHIEF_SESSION_RUNTIMES=claude-code`, with a `claude-code` chief
([chief.md](chief.md#sessions-on-more-than-one-runtime)). Add `opencode`
(`claude-code,opencode`) for side chats on any OpenRouter model, which also
needs `MUSTER_CHIEF_SESSIONS_OPENROUTER=1` and its key
([chief.md](chief.md#openrouter-sessions-on-opencode)). Not available in the
Compose stack. **Check:** `chief session runtimes: ON (…)`, and for opencode
`opencode is offered to the admin's chief` (or the line saying why it is not).

### Codex containers

Chat with the chief in [Codex](codex-containers.md), where the chief runs in a container.
**Billed by use** to an OpenAI API key, not to a ChatGPT plan. The key stays in muster: no
container holds it, and none has a Codex login.

- **Needs** the chief in a container (on Kubernetes, or the Compose
  [chief-container](chief.md) add-on), and an OpenAI API key.
- **Off** by default. On: `MUSTER_CODEX_CONTAINERS=1` and `MUSTER_CODEX_OPENAI_API_KEY`
  (chart: `codexContainers`).
- **Limits:** `MUSTER_CODEX_DAILY_USD` a day (default 20) and, optionally,
  `MUSTER_CODEX_CHAT_USD` a chat.
- On one of your machines the chief runs in Codex on that machine's own sign-in instead:
  choose it under Account, and none of this is needed.

### Chief nudges

Your chief finds sessions that stopped short, and either nudges them with your
own words or points you at them. Ships in **shadow mode**: decisions are
recorded on the Asks page's Nudges tab, nothing is sent.
[chief-nudges.md](chief-nudges.md).

- **Needs** the [chief](#chief) on Kubernetes (in-cluster [dispatch](#dispatch)),
  and the OpenRouter key (`MUSTER_AGENT_OPENROUTER_KEY`) for its stall
  classifier.
- **Not available in the Compose stack**: `MUSTER_CHIEF_NUDGES` and the other
  `MUSTER_CHIEF_NUDGE_*` settings are not forwarded, like the rest of the
  agent plane. In a Kubernetes deployment, `MUSTER_CHIEF_NUDGES=1` turns it on
  and `MUSTER_CHIEF_NUDGE_LIVE_OWNERS=<user ids>` acts on it for those users;
  the knobs are in chief-nudges.md.
- **Check:** `chief nudges: ON in SHADOW (MUSTER_CHIEF_NUDGES=1) — …`.

### Plugins

Out-of-process plugins bring another system's messages (an inbox, ClankMail)
to your chief and send the replies you approve. [plugins.md](plugins.md); to
build one, [plugins-quickstart.md](plugins-quickstart.md).

- **Needs a plugin process you run** (for ClankMail,
  [muster-clankmail](https://github.com/ZacxDev/muster-clankmail), extracted
  from this repository into its own), and something to deliver its messages to: the
  [chief](#chief) through an agent gateway, or an officer the plugin is bound
  to (**Deliver to** `officer:<id>` on `/plugins`), which needs no chief. With
  neither, nothing can deliver: messages queue, and the feature reads
  misconfigured. Whether a plugin is bound is read at startup.
- **`.env`:** `MUSTER_PLUGINS=1`. The features below build on it; their
  grammar is in [configuration.md](configuration.md#muster-server-optional-features).
- **Check:** `plugins: ENABLED (MUSTER_PLUGINS=1) — …`; `/plugins` (no menu
  link) mints plugin tokens. With no agent gateway the line is instead
  `plugins: ENABLED (MUSTER_PLUGINS=1) with NO agent gateway (MUSTER_AGENT_GATEWAY): …`:
  a plugin bound to an officer is delivered, an unbound plugin's messages
  are stored and stay queued.

### Plugin viewers

A **viewer** plugin (such as a preview gateway) gets a chip on your session
views that opens its own origin, signed in as you, through a one-time
[hand-off code](plugins.md#viewer-hand-off).

- **Needs** [plugins](#plugins), and an admin's allowlist of the origins a
  viewer may be given: `MUSTER_PLUGIN_ORIGINS=https://*.<zone>` (its grammar is
  in [configuration.md](configuration.md#muster-server-optional-features)). A
  `Host` under it is refused on muster's own listeners.
- **Check:** `plugin origins: ON …`; `/plugins` offers a Viewer checkbox; a
  viewer plugin's [chip](plugins.md#the-session-view-chip) is on a mirrored
  window's Rendered and Terminal views.

### Preview chat

A page served as a [preview](previews.md) puts the UI kit's
[`<muster-chat>`](ui-kit.md#muster-chat) on it, and anyone viewing the preview
— the owner, or a session share link's holder with or without an account —
asks a model about the page's documents, in muster's own chat. It runs on one
OpenRouter key muster mints for it, never on anyone's own key.

- **Needs** [plugin viewers](#plugin-viewers) (previews), a database,
  `MUSTER_CONNECTOR_ENCRYPTION_KEY`, and an OpenRouter **management** key in a
  file: `MUSTER_OPENROUTER_PROVISIONING_KEY_FILE`. The minted key's limit
  (default $5), each preview's daily cap (default $1) and the model are in
  [configuration.md](configuration.md#chat-inside-a-preview).
- **Check:** `preview chat: on, model …` at boot; a preview's `<muster-chat>`
  opens instead of saying "Chat isn't set up on this server". The example app
  in `examples/finance-demo/` exercises it.

### Plugin tasks

A plugin files one task per upstream record (`POST /plugin/v1/tasks`).
`MUSTER_PLUGIN_TASK_NAMESPACES=<tag namespaces>`, with plugins on; no chief
needed. **Check:** `plugin tasks: ON …`.

### Session routing

The chief hands one of your mirrored sessions an idea you typed in its chat
([plugins.md](plugins.md#routing-your-own-request-to-a-session)), one of your
tasks, or a plugin message, and relays the session's answer
([plugins.md](plugins.md#routing-a-message-to-a-session)).
`MUSTER_SESSION_ROUTING=1`, with the [chief](#chief). It does **not** need
plugins: without them it routes your typed requests and tasks, and no plugin
message. `MUSTER_ROUTE_RELAY_ALLOW` lists the senders whose answers go out
without your approval. **Check:** `session routing: ON (…)` (`… WITHOUT
plugins` when they are off).

### Task routing

The chief routes a task a plugin filed: to the Asks page, or to the agent
working it ([plugins.md](plugins.md#routing-a-task-to-the-chief)).
`MUSTER_TASK_ROUTING=1`, with plugins on and the [chief](#chief).
**Check:** `task routing: ON …`.

### Plugin auto-start

A plugin you trust can start an agent on each task it files, with no tap from
you ([plugins.md](plugins.md#auto-start)). It is **off for every plugin**
until you turn it on, on that plugin's card on `/plugins`, with a fresh
sign-in, choosing the agent kind, the repository and a daily limit. A task
cannot choose any of them. Each start counts against your chief's
[dispatch budget](plugins.md#the-chiefs-dispatch-budget). You get a push you
can stop it from.

- **Needs** [dispatch](#dispatch) on **Kubernetes**, [plugin tasks](#plugin-tasks),
  [task routing](#task-routing) with your user id in
  `MUSTER_CHIEF_DISPATCH_OWNERS`, and a [GitHub App](#github-app) that sees the
  repository.
- **`.env`:** `MUSTER_PLUGIN_AUTOSTART=1`, the server's own switch, **off by
  default**. Off stops every auto-start at once, and leaves chief dispatch alone.
- **Not in the Compose stack:** its chief cannot start agents, so the card
  says auto-start is not available there and refuses to turn it on.
- **Check:** the plugin's card says *Auto-start is on*. A task it files then
  carries a comment from muster saying what it started, or why it did not.

### PR mail routing

Review mail about a pull request goes to the mirrored session that opened it
([plugins.md](plugins.md#a-pull-request-review-mail)).
`MUSTER_PR_MAIL_SENDERS=<owner>/<handle>,…`, with session routing on, the
reviewer's plugin holding [`threads` and
`trusted_senders`](plugins.md#capabilities), and a host hook reporting who
authored what.
**Check:** `pull-request routing: ON (…)`.

### Fleet reports

muster answers a "what did my sessions do" request itself
([plugins.md](plugins.md#a-fleet-report-request)).
`MUSTER_FLEET_REPORT_SENDERS` with `MUSTER_FLEET_REPORT_PATHS`, plugins on, the
asking service's plugin holding [`threads` and
`trusted_senders`](plugins.md#capabilities), and [focus](#focus). **Check:** `fleet-report requests: ON (…)`.

### Mail resume

Mail for a session that has ended resumes it in a new tmux window
([plugins.md](plugins.md#resuming-an-ended-session)).
`MUSTER_MAIL_RESUME_ALLOW`, with session routing on, the mail's plugin holding
[`threads`](plugins.md#capabilities), and a host running
`muster-mirror -resume-spawn`; `MUSTER_MAIL_RESUME_OFF=1` is the kill switch.
**Check:** `mail resume: ON (…)`.

### Previews

A web server an agent runs on one of your machines, served to you inside
muster through a tunnel, never public. [previews.md](previews.md).

- **Needs:** the preview gateway (`muster-preview`), which you run (neither the
  Compose file nor the Helm chart does), a wildcard DNS zone and certificate,
  [plugin viewers](#plugin-viewers), and `muster-mirror -preview` on each
  machine.
- **Turn it on:** [previews.md](previews.md#setting-it-up), in order.
- **Check:** `plugin origins: ON …`; a mirrored window running an allowlisted
  server shows a **Preview** button.
- **Guide:** [guides/previews.md](guides/previews.md).

### Approval router

muster beside a separate **permission router**: a service that records Claude
Code sessions and routes their permission prompts. It adds transcript links,
router notifications and the directory picker; its approval gate takes agents'
permission prompts. [configuration.md](configuration.md#muster-server-permission-router-and-approvals).

- **Needs a permission router you run.** None is in this repository.
- **`.env`:**

  ```sh
  MUSTER_STANDALONE=0                 # the two refuse to boot together
  MUSTER_ROUTER_URL=https://<your router>
  MUSTER_ROUTER_TOKEN=<its credential>
  ```

  The approval gate alone (`MUSTER_APPROVAL_GATE_URL`,
  `MUSTER_APPROVAL_GATE_TOKEN`) is allowed beside standalone.
  `MUSTER_ROUTER_ACTOR` is the actor name muster sends (default `muster`); the
  header names it and the token are sent in, `MUSTER_ROUTER_ACTOR_HEADER` and
  `MUSTER_ROUTER_TOKEN_HEADER`, default to `X-Router-Actor` and
  `X-Router-Token`.
- **Check:** `permission router: CONFIGURED — …`, or `approval relay gate:
  DEDICATED — …` for the gate alone.

### Officers

Standing Claude Code agents with a job description, woken by a queue kept in
**HQ**, an external server, or in muster's own database (the
[built-in backend](officers-builtin.md)). [officers.md](officers.md).

Each officer's instances run on one of two runtimes, chosen on the
[Officers page](officers-builtin.md#the-officers-page) (*Let muster choose*
picks one) or by `runtime` in a `MUSTER_OFFICERS` entry:

- **Pods** (the default): **needs [dispatch](#dispatch) with the `claude-code`
  kind, and the connector store's agent door** (`MUSTER_CONNECT_PORT`,
  `MUSTER_AGENT_CONNECT_URL`); HQ or the built-in backend. Not available in the
  Compose stack.
- **Host-spawned sessions** (`"runtime": "host"`, `"host": "<machine>"`): each
  instance is a Claude Code window on ONE of your machines, started by its
  `muster-mirror`. **Works in the Compose stack**: needs the database, the
  built-in backend, and a `muster-mirror` on that machine with `-interactive
  -agent-spawn` (and the officer's `repo`, if it names one, on
  `-agent-spawn-repos`; without one it works in a scratch directory). Outbound
  drafts (`officer_post_draft`, approved by the owner) and `connectors`
  (approved per request; not `github`) work. Not available there: HQ, tiers,
  models, `read_repos`, the LLM proxy, kube reads, ship gates and transcripts
  (each a boot refusal naming the field, or not offered). 🔴 The sessions run
  as that machine's user with no pod isolation — muster's approval is the
  sanctioned path for its posts, not a boundary:
  [officers-builtin.md](officers-builtin.md#officers-in-the-compose-stack-host-sessions),
  [design](design/officers-on-hosts.md).
- In the Compose stack `MUSTER_OFFICERS` is forwarded; a pod officer in it
  refuses the boot (there is no provisioner). The per-officer
  `MUSTER_OFFICER_*_<NAME>` variables are not forwarded (a host officer needs
  none).
- A pod officer's model can be changed on its page:
  [An officer's page](officers-builtin.md#an-officers-page).
- **Check:** `officers: ON — N declared in MUSTER_OFFICERS (H on HQ, B on the built-in backend; P in pods, S on hosts); …`, then one `officers: <id> backend …` line per officer, and for a host officer `officers: <id> on: runtime host on <machine> …`.

### Lander

A merge queue that is the only thing allowed to change one repository's main
branch: two reviewers, on two vendors unless you choose two Claudes, who do not know whose change it is, up to
three changes tested as one tree, main moved to exactly the tested commit, and a
weekly scoreboard ([lander.md](lander.md)).

- **Needs:** a GitHub App of its own on a public repository, the database,
  [pages](#pages) for the scoreboard, and a Linux machine with the
  [mirror](#mirror), bubblewrap, and Claude Code and Codex signed in with a
  subscription (or Claude Code with two:
  [what you lose](lander.md#two-claudes-instead-of-claude-and-codex)).
- **Turn it on:** `MUSTER_LANDER`, `MUSTER_LANDER_APP_KEY` and
  `MUSTER_LANDER_REVIEW_KEY` ([configuration.md](configuration.md#muster-server-the-lander)).
  It starts by practising; you start it on Account → Landing changes.
- **Cost:** nothing by use; the reviewers draw on the two subscriptions.
- **Check:** `lander: ON for …`; off, `lander: OFF (MUSTER_LANDER is unset)`.

