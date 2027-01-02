# Architecture

```mermaid
flowchart LR
  subgraph you["Your devices"]
    browser["Browser / installed PWA"]
  end
  subgraph hosts["Your machines"]
    mirror["muster-mirror"] --- tmux["tmux · Claude Code · shells"]
  end
  subgraph core["muster deployment"]
    server["muster-server"]
    pg[("Postgres")]
    gotrue["GoTrue (optional)"]
  end
  subgraph cluster["Kubernetes (optional)"]
    agent["agent pods<br/>gateway / claude-code (ccd)"]
  end
  browser -->|"main or browser listener"| server
  mirror -->|"outbound WebSocket, mirror token"| server
  server --> pg
  server -.-> gotrue
  server -.->|"provision, chat, exec"| agent
  agent -.->|"API, connect listener"| server
  cli["muster CLI · scripts · runners"] -->|"JSON API, mst_ / mfr_ tokens"| server
  server -.-> ext["STT · Web Push · cairn · permission router"]
```

## Binaries

`muster` is one binary with three roles ([cli.md](cli.md#the-server-and-host-roles)).
Invoked as `muster-server`, `muster-mirror` or `muster-migrate` (a symlink),
it runs that role, so the old names keep working.

| binary or role | runs where | role |
|---|---|---|
| `muster server` (`muster-server`) | your deployment (the image's entry point) | The HTTP API, the htmx UI, the mirror hub and the background loops. It migrates the database at boot. |
| `muster-migrate` (`muster server db rls-off\|rls-on`) | a deploy step or a dev machine | Applies the schema. It also holds the row-level-security rollback tools, which `muster server db` runs too. |
| `muster` | anywhere | The CLI client for the JSON API ([cli.md](cli.md)). |
| `muster host` (`muster-mirror`) | each host you want to see | Lists tmux windows and dials out to muster ([mirroring.md](mirroring.md)). |
| `ccd` | inside `claude-code` agent pods | Runs Claude Code in tmux and serves the agent's chat gateway ([provisioner.md](provisioner.md)). |

## Listeners

| listener | variable | serves |
|---|---|---|
| main | `MUSTER_PORT` (8105) | Everything. In gotrue mode, machine tokens only. Keep it off the public edge: the Helm chart keeps it cluster-internal and the Compose stack publishes it on loopback only, in every auth mode ([kubernetes.md](kubernetes.md#reaching-muster), [features.md](features.md#reaching-muster)). |
| browser | `MUSTER_BROWSER_PORT` | The port a public deployment exposes. An allowlist: browser sessions (the only listener that serves them in gotrue mode), personal `mst_` and device `mdv_` tokens, share links (a page's and a session's), and the routes that take no credential that a browser or the Android app needs. Every other credential and every machine route is refused with 403 ([below](#the-browser-listener)). |
| connect | `MUSTER_CONNECT_PORT` | Only the routes agents need: connectors, approvals, MCP and `/health`. |
| metrics | `MUSTER_METRICS_PORT` | `GET /metrics` (Prometheus) and nothing else. Unset: `/metrics` is served nowhere. |
| public pages | `MUSTER_PAGES_PUBLIC_LISTEN` | Only share links: a link's page, its files and a viewer's responses ([pages.md](pages.md#sharing-with-people-outside-your-network)). Only an allowlist of request headers reaches muster through it, never a cookie or a credential, and it has its own read, write and idle timeouts. Unset: there is none. |

The server does not start without `MUSTER_HOOK_TOKEN`
([configuration.md](configuration.md#muster-server-sign-in-and-machine-credentials)).

The main listener serves both; the browser and connect listeners serve only
`/health`.

- `GET /health`: liveness, with no database check. It reports the version and
  uptime (the `muster` CLI reads the version for its version-skew check).
- `GET /readyz`: 200 only when the wiring is complete and the database answers
  within 2 seconds. The body is `{"status": "ready"}` or
  `{"status": "not ready"}`; the reason is in the server log.

`/metrics` is on none of them: it is unauthenticated and names spend, budgets
and volumes, so it has its own listener, which a public route to muster does
not reach.

### The browser listener

The browser listener is the port a public deployment routes the internet to,
so it serves an allowlist and refuses everything else with 403, in either auth
mode (`internal/api/browser_listener.go`):

| served there | refused there (use the main port) |
|---|---|
| browser sessions | the shared hook and service tokens |
| personal `mst_` tokens (an off-network `muster` CLI) | an agent's own token: `/mcp`, `/agent/*`, `/connect/*`, `/llm/v1/messages`, the approval relay |
| device `mdv_` tokens (the Android app, `/api/device/*`) | flow runner `mfr_` tokens (`/runner/*`) |
| share links (`/s/{token}`) and a session's share links (`/w/{token}`: [auth.md](auth.md#sharing-one-session)) | plugin and server-app tokens (`/plugin/v1/*`) |
| sign-in, invites, a guest account through a full-access session link (`/shared/join`), the admin claim, passkeys, QR sign-in, `/static/`, the manifest and service worker, the brand, the UI kit, `/api/instance`, asset links, device pairing, signed attachment links (`/f/{id}`), `/health` | mirror host tokens and the mirror hub (`/mirror/connect`, `/mirror/ask`, `/mirror/ask-attachments`, `/mirror/mcp`, `/mirror/host`, `/mirror/pages/*`) |
| a signed-in browser's view of a mirrored session (`/mirror/view*`, `/mirror/terminal*`) | the service tier's job API (`/api/jobs`), `/readyz`, plugin pairing (`/plugin/v1/pair`) |

The rule is decided in three places that are one table each:

- **Machine-only routes**, refused in front of the router before any
  credential is read: the path prefixes `/agent`, `/mcp`, `/connect`, `/llm`,
  `/runner`, `/plugin/v1` and the mirror host's own paths above, plus the job
  API. Because nothing is looked up, a live machine token, a dead one, a
  malformed one and none at all get the same 403, byte for byte (status, body
  and headers but `Date`), with no store read: the browser listener cannot be
  used to tell whether a leaked or guessed token works. A path under a prefix
  that matches no route is refused the same way.
- **The doors** (the kind of credential that admitted a request, checked where
  every credential is admitted): a machine door on a route that is not
  machine-only is refused there.
- **The routes that take no credential**: one not on the allowlist is refused.

So a machine route added later is closed on the browser listener without
anyone remembering to close it. The refusal is one JSON body, which carries
`"browser_listener_refused": true` for a client to tell "wrong port" from a bad
credential (`muster-mirror` and `muster doctor` read it). The shared hook and
service secrets on a route a browser credential also opens (`/api/tasks`, say)
get their own 403, decided before the secret is compared.

There is no setting that opens a machine door on the browser listener. A
`muster-mirror` host off muster's network reaches the main port over a private
network (a VPN or mesh), never through the public edge
([mirroring.md](mirroring.md)).

## Packages, roughly

| layer | packages |
|---|---|
| HTTP and UI | `internal/api` (routes, auth tiers, SSE), `internal/ui` (htmx views, rendered with `gomponents`), `internal/sse` |
| domain stores | `internal/notes` (tasks), `internal/agents`, `internal/connectors`, `internal/credentials`, `internal/flows`, `internal/push`, `internal/users`, `internal/apitokens`, `internal/github` |
| identity | `internal/auth`, `internal/authz` (principals and roles), `internal/gotrue`, `internal/stepup` |
| mirroring | `internal/mirror` (server hub, tunnel), `internal/mirrorhost` (the host side), `internal/cctranscript`, `internal/termsize` |
| agents | `internal/provision` (+`/k8s`, `/provisiontest`), `internal/agentprovision`, `internal/agentspec`, `internal/agentgateway`, `internal/agentkickoff`, `internal/agentstatus`, `internal/ccpool` |
| optional services | `internal/stt`, `internal/router` (permission router client) |
| storage | `internal/db` (migrations, row-level security), `internal/dbtest` (test harness) |
| gates | `internal/modulegate` (properties of the repository itself) |

## What trusts what

- **Browser → server:**
  - A session cookie, plus a same-origin check on every write
    ([auth.md](auth.md#cross-origin-writes)).
  - Typing into a mirrored session also needs a step-up
    ([sending-and-step-up.md](sending-and-step-up.md)).
- **CLI, scripts → server:**
  - A personal `mst_` token acts as its user.
  - The shared hook and service secrets act as user 1.
- **Host → server:**
  - A host presents its own mirror token, valid only for its own host name.
  - muster never connects in to a host.
  - Read-only unless the host opts in with `-interactive`.
- **Agent → server:**
  - Each agent has its own token.
  - The connect listener serves only the agent-facing routes, so an agent's
    network policy can be limited to it. The main listener serves those routes
    too, behind the same per-agent token. The browser listener refuses them, and
    refuses the token on every route.
  - An agent never sees a connector's secret.
- **Server → database:** every query runs as `muster_app`, under row-level
  security scoped to the request's user ([schema.md](schema.md)).
