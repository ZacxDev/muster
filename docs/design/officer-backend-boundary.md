# Design: moving the HQ officer backend out of core

**Status: proposed. Nothing here is built.** Every decision is the
operator's, listed under [decisions for the operator](#decisions-for-the-operator),
each with a recommendation. The rest is the recommended design.

Where this page says how muster works today, it cites `file:line` at
`origin/main` `0e3971985`. The code is the authority
([decisions.md](../decisions.md)). Line counts are `wc -l` of whole files at
that commit. "Non-test" means files not named `*_test.go`.

[officers-first-class.md](officers-first-class.md) made the officer contract
muster's own (`officer-backend/v1`, `internal/officers/backend.go`). It kept HQ
as one implementation and added a built-in backend in muster's own Postgres.
This page takes the next step: what is left of HQ inside muster's core, and
how it moves out without the operator's live HQ officers noticing.

## Summary

- **About a quarter of the officer code is HQ-specific.** Measured below, about
  15.5k non-test lines can move out as they stand: the ship gates
  (`internal/officership`, 8,819 lines, plus 3,840 in `internal/officers` and
  `internal/api`), eleven HQ-only officer tools, the HQ pools push, the
  consumer-usage push and the chief's HQ MCP wiring. Another ~1k lines are
  HQ branches inside shared files. A further 2,668 lines of test support
  (`internal/officers/hqtest`) move with them. The generic runtime (the wake
  loop, pods, tiers, the LLM proxy, kube reads, budgets, chat lanes) and the
  built-in backend stay.
- **HQ is already an external backend.** muster calls HQ over HTTPS with a
  per-officer token (`internal/officers/hq.go:170`). What lives in core is
  HQ's client, HQ's extra verbs and HQ's tool wording, not HQ itself. So the
  move is about **where the HQ-shaped code runs**, not about inventing a new
  way to reach a backend.
- **Recommended target: one adapter process, `muster-officer-hq`.** It speaks
  `officer-backend/v1` to muster and HQ's API to HQ. It serves HQ's extra verbs
  as **backend tools** and hosts the **ship gateway**. It starts as a separate
  binary in this repository (`cmd/muster-officer-hq`). Once the contract has
  held for a while it moves to its own repository, as ClankMail did
  (`cmd/muster-clankmail`, extracted in #813).
- **The boundary is `officer-backend/v1` over HTTP**, derived 1:1 from
  `officers.Backend`, plus two generic additions: a **capabilities route** and
  **backend tools** (`GET` the tool definitions, `POST` a call). Muster keeps
  calling the backend, as it calls HQ today. That is a deliberate, recorded
  difference from "plugins pull" ([decisions.md:270](../decisions.md#plugins-pull-muster-never-calls-out)),
  because an officer backend is declared by the deployment's admin in
  `MUSTER_OFFICERS`, not by an owner. The pull alternatives are weighed
  [below](#call-direction-the-plugins-pull-rule).
- **Backend tools are a narrow form of E3**, scoped to officer instances of the
  backend that declares them. They do **not** reopen the plugin-contributed
  MCP tools that previews dropped ([previews.md:315-318](previews.md#the-plugin-seams)).
  General plugin MCP tools stay declined unless the operator decides otherwise.
- **The push gate leaves muster's process along with the GitHub App keys.**
  The officer's `github` connector points at the gateway, which runs the same
  allowlist and holds the credential. Muster then holds no write credential
  for an officer's repository, so a gateway outage fails closed by
  construction.
- **The live install moves in sequenced, separately shippable PRs.** Each is
  reversible by pointing one officer's `hq_url` back at HQ. Nothing is dropped
  from the database. Generic users (no officers, or built-in officers only)
  see no change at any step.

## Why

The operator wants core as light as possible, with setup-specific features in
plugins, as already done for ClankMail (#813) and Meetings
([meetings.md](meetings.md)). Officers are the largest setup-specific block
left. Most of the HQ-specific part serves one deployment's team console, its
CI (Tekton) and its release process. A deployment without HQ still compiles,
tests, documents and ships all of it.

## What exists on main

### The seam that already exists

`internal/officers/backend.go` (394 lines) is the contract:

- `Backend` (`backend.go:34-54`): `Officer`, `Capabilities`, `Items`,
  `AllItems`, `Brief`, `Claim`, `ClaimNext`, `Heartbeat`, `Complete`,
  `Release`, `Enabled`, `Scrub`.
- Optional verbs, one small interface each (`backend.go:58-125`):
  `TranscriptBackend`, `UsageBackend`, `PoolsBackend`, `AsksBackend`,
  `TaskAsksBackend`, `FloodBlocksBackend`, `RolloutEvidenceBackend`,
  `GapTasksBackend`, `TasksBackend`, `PRContextBackend`, `ObsBackend`,
  `ObsRawBackend`, `CaptainBackend`, `ShipBackend`. Three more live
  elsewhere: `RerunBackend` (`connector_blocks.go:304`), `HoldCostBackend`
  (`hq.go:634`) and `ChatsBackend` (`chat.go:303`).
- `CharterGated` (`backend.go:138`), a precondition only the built-in backend
  implements.
- Capabilities and the one map from a capability to its interface
  (`backend.go:148-197`). `Serves[T]` (`backend.go:253`) hands out an optional
  verb only when it is both advertised and implemented.
- `ToolCapability` (`backend.go:267`) and `ToolServed` (`backend.go:315`): THE
  rule for which officer tools an instance is offered. A ledger test fails on
  an unclassified tool.
- HQ advertises every capability (`hqCapabilities`, `backend.go:323`). The
  built-in backend advertises `tiers, investigation, cost, asks, usage`
  (`backend.go:336`).
- Conformance: `internal/officers/backendtest` (559 lines) runs against HQ's
  client over the `hqtest` fake and against `builtin.Backend` over Postgres.
  Each harness has a fault knob that proves the suite can go red.
- The backend is chosen per officer: `"backend": "hq" | "builtin"`, default
  `hq` (`config.go:474-494`). A builtin officer is refused at boot when it
  declares `hq_url`, a token, `ship`, `ci_logs` or `transcript`
  (`config.go:499-519`). The builder is `officerBackendBuilder`
  (`internal/api/officers.go:456-478`): `builtin.NewBackend` for a builtin
  officer, `officers.NewClient` (HQ) for any other.

That seam is the reason this move is feasible. Every caller already reaches an
officer's backend through `officers.Backends` and `Serves`, never through
`*officers.Client` directly.

### Inventory: what is HQ-specific

"HQ-specific" means one of three things: only HQ serves it (the built-in
backend does not advertise it, and builtin officers are refused it at boot),
it names an HQ-only officer type, or it talks to HQ outside the officer API.

| block | files | non-test lines | why it is HQ's |
|---|---|---:|---|
| **Ship gates** | `internal/officership/*` (16 files) | 8,819 | Builtin officers may not declare `ship` (`config.go:509-511`). Notices, preflight, the shadow switch, the review loop (`PROpened`) and the merge ask are HQ verbs (`ShipBackend`, `backend.go:115-125`; `officership/gates.go:23-26`). CI logs assume Tekton (`officership/cilogs.go:19`). |
| ship, in `internal/officers` | `ship.go`, `ship_v2.go`, `ship_docs.go`, `ship_close_oldest.go`, `shepherd.go`, `prloops.go`, `pr_queue.go`, `public_branches.go`, `cilogs.go` | 2,675 | the ship policy types, the PR queue, the review loops, public branches |
| ship, in `internal/api` | `officer_ship.go`, `officer_shadow.go` | 1,165 | the ship tools' dispatch and the gate wiring (`officer_ship.go:142-190`) |
| **HQ-only verbs** | `internal/officers/{item_asks,gap_tasks,rollout_evidence,tasks,pr_context,obs}.go` | 836 | each one is an HQ route (the `civ-hq` citations in each file) |
| HQ-only verbs, in `internal/api` | `officer_{item_asks,gap_tasks,rollout_evidence,tasks,pr_context,obs_raw}.go` | 462 | their tool handlers |
| **HQ-only officer types** | `kickoff.go:510` `release`, `item_asks.go:58` `web-performance`, `tasks.go:62` `task-reconciler`, `gap_tasks.go:37` `datastore`, `rollout_evidence.go:46` `rollout` | (inside the above) | `ToolOffered` keys tools on these type names (`kickoff.go:536-582`) |
| HQ pools push | `internal/officers/pools.go` | 290 | `PUT /officers/{id}/pools`, served only by HQ |
| **Consumer usage to HQ** | `internal/consumerusage/*`, `internal/api/consumer_usage.go`, `cmd/muster-server/ccusage_config.go` | 946 | pushes non-officer instances' usage to HQ's `claude-pool` route (`consumerusage/report.go:1-20`) |
| **The chief's HQ MCP** | `cmd/ccd/hqmcp.go`, `internal/podagent/hqmcp.go` | 275 | registers `hq mcp` as a stdio server for the chief, through the `hq` connector (`podagent/hqmcp.go:8-29`) |
| HQ client, HQ-only part | `internal/officers/hq.go:790-912` (the release captain) and `hq.go:927-1071` (notice, shadow, pr-opened, merge ask, preflight; `Enabled` at `hq.go:913` stays), and the HQ completion fields (`hq.go:447-484`) | ~300 | the rest of `hq.go` (1,071 lines) is the generic HTTP client for the core verbs and stays as the remote client |
| **Test support** | `internal/officers/hqtest/*` | 2,668 | the HQ fake. Moves with the adapter; core keeps a remote-over-builtin harness instead ([test strategy](#test-strategy)) |

**Moving whole: about 15,470 non-test lines** (8,819 + 2,675 + 1,165 + 836 +
462 + 290 + 946 + 275), plus ~300 of `hq.go`, the HQ branches below, and 2,668
lines of HQ test support. For scale, the officer code overall is about 61k
non-test lines: `internal/officers` (26,189, incl. `builtin` 6,427 and the
test-support packages), `internal/api/officer*` (18,411), `internal/officership`
(8,819), `internal/llmproxy` (1,737), `internal/kuberead` (1,013) and
`internal/consumerusage` (608).

Of the 35 officer tools, **19 are HQ-only**:

- eleven non-ship: `officer_task_list`, `officer_task_get`,
  `officer_task_ask`, `officer_flood_block_propose`,
  `officer_rollout_evidence_attach`, `officer_gap_task`,
  `officer_pr_context`, `officer_obs_queries`, `officer_obs_query`,
  `officer_obs_raw`, `officer_release_evaluation`;
- eight ship: `officer_merge_pr`, `officer_tag_release`,
  `officer_rollout_status`, `officer_mark_ready`,
  `officer_shepherd_mark_ready`, `officer_shepherd_merge_ask`,
  `officer_ci_logs`, `officer_public_branch`.

The other 16 are core: the six queue tools, `officer_ask_person`,
`officer_kube_read`, `officer_post_draft`, the three contact tools and the four
own-state tools.

`civ-hq` is cited on 28 lines in 15 non-test files outside `hqtest`, and on 28
lines of `hqtest/hqtest.go`. All are comments naming HQ's docs or code as the
source of a rule. Those in the files above move with them; the rest
(`llmproxy/items.go`, `builtin/investigation.go`, `tiers.go`,
`api/officer_llm.go`, `api/officer_connector_rerun.go`, `api/officers.go`)
describe a rule core keeps and are reworded to cite the v1 wire spec instead.
The one in `api/session_routes.go` belongs to the out-of-scope PR-review
routing ([below](#hq-outside-officers-scope)).

### HQ branches inside shared files

These files stay in core. The HQ lines inside them go.

| file | lines | what is HQ's |
|---|---|---|
| `internal/officers/wake.go` (2,191) | `1240-1245` | the "HQ refuses this officer" fault wording (the builtin wording beside it stays) |
| | `1858-1863` | `backendWord`: "HQ" or "the built-in backend" in log lines |
| | `2177-2191` | `permanentRefusal`: generic in shape (401/403/404 from a remote backend). It stays, reworded |
| `internal/officers/kickoff.go` (762) | `132-145` | `hqKickoffWording` |
| | `393-401` | `releaseNote` (the release captain) |
| | `510`, `536`, `552-582` | the type-keyed branches of `ToolOffered` |
| | `602-762` | `shipNote`, `ciLogsNote`, `shepherdShipNote`, `draftShipNote`, `publicDraftNote`, `docsOnlyNote` |
| `internal/officers/config.go` (1,152) | `161-164`, `235-246`, `474-519` | `backend` default `hq`; `hq_url`, the token env, `ship`, `ci_logs`, `transcript` parsing |
| `internal/api/officers.go` (2,979) | `456-478` | the backend builder: `officers.NewClient` becomes the remote client |
| | `715` | the boot line's HQ-only tail |
| | `1918-1922` | `completeTakesHQFields`: `authors`, `attributed_prs`, `attribution`, `tickets`, `ask`, `choices` (HQ's completion fields) |
| | `1924-1963` | `completeHandoff` (a shepherd's hand-off) |
| | `2033-2046` | the chat-lane refusal list names HQ and ship tools |
| | `2056-2058` | the ship-tool dispatch (`isShipTool`) |
| | `2060-2073`, `2087-2101` | the HQ-only tool dispatch |
| | `2387` | `officer_release_evaluation` |
| | `2546` | `errNoClaimNext`: HQ without claim-next |
| `internal/officers/chat.go` (1,728) | `1-40`, `272`, `303-310` | chat items and messages live in HQ. The **runner** (ccd lanes, autoscale) is generic and stays; `ChatsBackend` becomes an optional verb any backend may serve |
| `internal/api/connectors.go` | `236` | `Gate: s.shipGate(a)` |

`grep -c '\bHQ\b'` counts 72 mentions in `wake.go`, 46 in `kickoff.go`, 159
in `api/officers.go` and 40 in `chat.go`. Most are comments describing the
backend generically and get reworded ("the backend"), not deleted.

### What is generic and stays

The wake loop and scaling (`wake.go`, `Backends` at `wake.go:184`), instance
pods and accounts, failover, host spawns (`hostspawns.go`), tiers and the
judgement session cap (`tiers.go`, `sessions.go`), the LLM proxy
(`internal/llmproxy`, shared with the chief: `api/chief_llm.go`), kube reads
(`internal/kuberead`, `officers/kube.go`), the read budget (`reads.go`),
budgets and cap raises, auto-restart, chat lanes, transcript forwarding and
the usage collector (both generic over `TranscriptBackend` / `UsageBackend`),
re-running blocked items (`connector_blocks.go`, generic over
`RerunBackend`), and the whole built-in backend with its pages, templates
(Blank, Session minder, Marketing, QA: `api/officer_templates.go:39-49`),
contacts, drafts, asks and escalations.

### Data: the `officer_*` tables

17 `officer_*` tables, created or altered across the 26 migrations whose
names mention officers (`internal/db/migrations/*officer*.sql`).
Only the three ship tables are HQ-shaped, and only their own files touch them
(`git grep`: `pr_queue.go`, `prloops.go`, `public_branches.go`, and
`internal/db/rollback.go`).

| table | migration | today | verdict |
|---|---|---|---|
| `officer_types`, `officer_defs`, `officer_items`, `officer_schedules` | 0118 (+0120, 0136, 0140, 0142, 0143, 0178, 0194) | the built-in backend | **core** |
| `officer_contacts`, `officer_contact_events` | 0132 | builtin contacts | **core** |
| `officer_seen`, `officer_chat_cards`, `officer_cap_raises` | 0156, 0160, 0157 | builtin pages and budget | **core** |
| `officer_host_spawns` | 0125 (+0130, 0136, 0139) | host officers | **core** |
| `officer_judgement_sessions` | 0082 | the session cap, any backend | **core** |
| `officer_auto_restarts` | 0170 | the wake loop, any backend | **core** |
| `officer_llm_usage` | 0075, 0110 | the LLM proxy, and builtin usage | **core** |
| `officer_connector_blocks` | 0148 | re-runs, any backend serving `rerun` | **core** |
| `officer_pr_loops` | 0119 | a draft officer's review loop through HQ | **moves** to the gateway |
| `officer_public_branches` | 0138 | a draft officer's public branches | **moves** to the gateway |
| `officer_pr_queue` | 0169 | a draft officer's held pull requests | **moves** to the gateway |

The officer columns on core tables (`plugin_reply_drafts`, `attention_asks`,
`session_wakes`, `chat_sessions`, `agents`) are all builtin or runtime state,
and stay.

### Configuration

| variable | verdict |
|---|---|
| `MUSTER_OFFICERS` | core. The HQ-only fields (`hq_url`, `ship`, `ci_logs`, `transcript`) stay parseable for compatibility; see [migration](#migration-plan-for-the-live-install) |
| `MUSTER_OFFICER_TOKEN_<ID>` | core, renamed in meaning: the bearer muster sends to the officer's remote backend (today HQ, later the adapter) |
| `MUSTER_OFFICER_GITHUB_APP_KEY_<ID>` | **moves** to the gateway |
| `MUSTER_OFFICER_ESCALATE_WEBHOOK_<ID>` | **moves** (the rollout watch's escalation) |
| `MUSTER_OFFICER_OPENROUTER_KEY_<ID>` | core (the LLM proxy) |
| `MUSTER_OFFICER_IMAGE_PULL_SECRET`, `MUSTER_OFFICER_IMAGE_REGISTRIES`, `MUSTER_OFFICER_EGRESS_CIDRS`, `MUSTER_OFFICER_EGRESS_DNS`, `MUSTER_OFFICER_AUTO_RESTART_AFTER`, `MUSTER_OFFICER_AUTO_RESTART_MAX_PER_DAY` | core |
| `MUSTER_KUBE_READ_{ALLOWLIST,ENDPOINT,CA,MINTER_TOKEN}_<CLUSTER>` | core (kube reads). The Tekton CI-log read token moves with `officer_ci_logs` |
| `MUSTER_CC_USAGE_PUSH_TOKEN` and the consumer-usage settings | **move** with consumer usage |

### HQ outside officers (scope)

Some HQ couplings are not officers. They are listed so nobody mistakes them for
done:

- **In scope:** the chief's HQ MCP (`cmd/ccd/hqmcp.go`,
  `internal/podagent/hqmcp.go`) and its instructions section
  (`internal/agentspec/instructions.go:850-873`); consumer usage
  (`internal/consumerusage`). They share the officers' "HQ reached from core"
  shape and the same fix.
- **Out of scope, a follow-up:** PR reviews answered through HQ
  (`internal/api/session_routes.go:938-1031`, plugins.md "A review answered
  through HQ"); the `OfficerHQFaults` metric's name (`internal/metrics/metrics.go:472`).
  These are plugin-routing features, not officer ones, and belong to a
  separate pass over `session_routes.go`.

## Goal and non-goals

**Goal.**

- Core keeps the generic officer runtime, the built-in backend, and a
  **generic remote backend client** for `officer-backend/v1`.
- HQ's client specifics, the five HQ-only officer types' tools and wording,
  the ship gates, consumer usage and the chief's HQ MCP leave core.
- The operator's live HQ officers keep working at every step, with the same
  tools, under the same names, with the same kickoff text.

**Non-goals.** Changing HQ's officer API, or HQ's own code at all (the
adapter fronts HQ as it is). Moving the generic runtime. General
plugin-contributed MCP tools for any agent (offered as a decision, recommended
against). Dropping any table.

## The target

### What core keeps, what moves

| stays in core | moves out |
|---|---|
| wake loop, pods, hosts, tiers, LLM proxy, kube reads, read budget, budgets, chat lanes, auto-restart | — |
| built-in backend, its pages, templates, admin API and CLI | — |
| `officer-backend/v1`: the `Backend` interface, capabilities, conformance suite, and a **remote client** (today's `hq.go` minus its HQ-only part) | HQ's own verbs, wording and completion fields |
| **backend tools** relay (new, generic) | the 11 HQ-only non-ship tools, served by the adapter as backend tools |
| `connectors.Gate` (`connectors/proxy.go:132-150`) and the gated-caller path (`proxy.go:612-616`) | the push gate, merge/tag/ready/shepherd tools, the rollout watch, Tekton CI logs, the PR queue, review loops, public branches, the 3 ship tables, the GitHub App keys |
| the usage collector, transcript forwarding, re-runs (generic optional verbs) | the HQ pools push and consumer usage (HQ-specific sinks) |
| a generic **connector-backed MCP server** entry for the chief | the HQ constants and HQ instructions text |

### Where it goes

| option | what it is | for | against |
|---|---|---|---|
| **P1: its own repository** (`ZacxDev/muster-officer-hq`) | an adapter process with its own image, built against a published contract | the lightest core; the boundary is enforced by the module system; matches muster-clankmail and muster-meetings | the contract must be public Go (a `pkg/`) or re-declared; two CI pipelines; a contract change takes two PRs |
| **P2: a separate binary in this repository** (`cmd/muster-officer-hq`) | the same process, built from this module, shipped as its own image | one PR can change both sides while the contract settles; the shared types stay `internal/`; the extraction to P1 is then a move | the repository still carries the code; an import rule is needed to keep core from depending on it |
| P3: in core behind a build tag | `//go:build hq` | the cheapest | lightens the binary only; tests, docs and the repository keep all of it; build-tag drift |
| P4: inside HQ itself | HQ implements `officer-backend/v1` and the tools route natively | no adapter hop | 🔴 the rollout watch must not depend on HQ: "the service being released may be HQ itself, so the watch never asks HQ anything" (`officership/rollout.go:24-28`). The ship gateway cannot live in HQ. It also couples muster's release train to HQ's |

**Recommendation: P2 now, then P1.** Build the adapter in this repository,
enforce the seam with an import test (no core package imports
`cmd/muster-officer-hq` or `internal/officerhq/...`; the adapter imports only
the contract package and leaf utilities), run the live install on it, then
extract it to its own repository once the contract has gone a release cycle
without a breaking change. ClankMail took the same path: in-repo
`cmd/muster-clankmail` first, its own repository later (#813). Part of HQ's
code (the tools whose data is HQ's) could later move into HQ itself (P4) if
HQ's maintainers want it; the ship gateway never can.

## The boundary: `officer-backend/v1` over the wire (E6)

### Operations

Derived from `officers.Backend` and its optional interfaces. The wire routes
are HQ's existing officer API under the officer's base URL
([officers.md "The HQ API muster consumes"](../officers.md#the-hq-api-muster-consumes)),
so **HQ already speaks the core of v1**. The adapter passes those through
unchanged.

| interface method | wire route | in v1 core | notes |
|---|---|---|---|
| `Items`, `AllItems` | `GET /officers/{id}/items?status&tier&cursor` | yes | `{items, next}` |
| `Brief` | `GET /officers/{id}/brief` | yes | the charter reaches the instance only here |
| `Claim` | `POST …/items/{item}/claim` `{instance, lease_seconds, tier?}` | yes | 409 `held` |
| `ClaimNext` | `POST /officers/{id}/claim-next` | yes | `{item: null}` when none. The claim-next 404 fallback (`hq.go:430`, `api/officers.go:2546`) is an HQ-compat shim: kept for a backend that advertises no `claim-next`, removed when HQ's oldest supported version has it |
| `Heartbeat`, `Release` | `POST …/items/{item}/heartbeat`, `…/release` | yes | 409 `lease_lost` |
| `Complete` | `POST …/items/{item}/complete` | yes | core fields `outcome, summary, links, investigation, cost_usd, cost_from`, plus **`extensions`** (below) |
| `Enabled` | `GET /officers/{id}` → `enabled` | yes | an unreadable switch is an error, never "enabled" |
| `Scrub` | none | — | client-side: remove the bearer muster holds |
| `Capabilities` | **new:** `GET /officers/{id}/capabilities` → `{contract, verbs[]}` | yes | a 404 reads as today's "every capability" for a backend declared `hq`, and as `{tiers}` for any other (fail narrow) |
| `PostTranscript` | `POST …/items/{item}/transcript` | optional `transcript` | generic |
| `PutUsage`, `PutPools` | `PUT /officers/{id}/usage`, `…/pools` | optional `usage`, `pools` | generic in shape; only HQ serves `pools` |
| `CreateAsk`, `UploadAskImage` | `POST …/items/{item}/asks`, `POST /officers/{id}/ask-images` | optional `asks` | generic; the built-in backend serves asks through Attention |
| `Rerun`, `HoldCost` | HQ's routes | optional `rerun`, `hold-cost` | generic in shape |
| `ChatMessages`, `ChatReply` | `GET/POST /officers/{id}/chats/{chat}/…` | optional `chats` | generic in shape; the runner stays in core |
| `CreateTaskAsk`, `ProposeFloodBlock`, `AttachRolloutEvidence`, `FileGapTask`, `TaskList`, `TaskGet`, `PRContext`, `ObsQueries`, `ObsQuery`, `ObsRaw`, `ReleaseCaptain` | HQ routes | **removed from core** | served by the adapter as **backend tools** |
| `PostNotice`, `Preflight`, `Shadow`, `PROpened`, `MergeAsk` (`ShipBackend`) | HQ routes | **removed from core** | called by the ship gateway, inside the adapter, never by muster |
| `CharterGated` | none | built-in only | unchanged |

### Backend tools: the generic replacement for HQ-only verbs

One new optional capability, `tools`, with two routes:

- `GET /officers/{id}/tools` → `{tools: [ToolDef]}`
- `POST /officers/{id}/tools/{name}` `{instance, pool, item_id?, arguments}` → the
  tool result body, or the contract's error kinds

A `ToolDef` is an MCP tool definition (`name`, `description`, `input_schema`)
plus the properties muster enforces today by hand-written `switch` statements,
so the relay keeps every guard it has:

| property | replaces | muster enforces |
|---|---|---|
| `pools: ["routine"\|"judgement"\|"untiered"]` | the `o.Tier` tests in `ToolOffered` (`kickoff.go:566-582`) | offered only to those pools |
| `needs_held_item: bool` | the per-tool held-item checks | muster checks the caller holds `item_id` before relaying |
| `ends_lease: bool` | `officer_task_ask` and `officer_flood_block_propose` ending the hold | muster treats a success like `officer_ask_person`'s |
| `chat_lane: "allowed"\|"refused"` | the chat-lane refusal list (`api/officers.go:2033-2046`) | refused on a chat lane |
| `read_budget: bool` | `officer_obs_raw`'s budget | counted against the item's read budget (`reads.go`) |
| `kickoff: string` (≤ 1 KiB) | `releaseNote`, the HQ paragraphs of the kickoff | appended to the kickoff, attributed to the backend |

Rules:

- 🔴 **A backend tool may not take a core tool's name.** A definition whose
  name `ToolCapability` already classifies is refused when the definitions are
  read, and logged. So a backend cannot shadow `officer_claim` or
  `officer_post_draft`.
- **Names are kept.** HQ's charters name `officer_task_list` and the rest, so
  the adapter serves them under their current names. The `officer_` prefix
  stays reserved for officer tools.
- **Muster names the caller.** `instance` and `pool` come from the calling
  agent (`officerCallerName`, `api/officers.go:2030`), never from the
  arguments, as every HQ verb does today.
- **The definitions are read when an instance's tool list is built** (cached
  per officer, refreshed on each wake pass) and are part of the boot line, so
  a missing tool is visible.
- The ledger test changes shape: `ToolCapability` classifies core tools, and a
  seam test asserts the adapter's definitions are exactly the 19 HQ-only names
  (fails if the set grows or shrinks).

This is narrower than general plugin MCP tools: only an officer's instances
see them, only from the backend the deployment declared for that officer, and
muster serves them through the officer MCP surface that already lists and
dispatches officer tools. See [E3](#plugin-contributed-mcp-tools-e3-a-decision).

### Completion extensions

HQ's completion fields (`authors`, `attributed_prs`, `attribution`,
`tickets`, `ask`, `choices`, `handoff`: `hq.go:447-484`,
`api/officers.go:1918-1963`) become one object, `extensions`, whose schema the
backend publishes with its tools (`GET …/tools` → `complete_extensions`, a
JSON Schema). Muster passes it through after checking it against that schema
and the backend's published size cap. `officer_complete`'s definition is the core
one plus the published schema. The built-in backend publishes none, so its
`officer_complete` is unchanged.

### Data ownership

- **Core owns** the 14 core tables above, the instance and agent rows, and
  every ledger muster computes (sessions, LLM usage, restarts, reads).
- **The remote backend owns** its items, leases, charters, memory, chats and
  switch. For HQ officers that stays HQ, as now; the adapter holds no item
  state.
- **The ship gateway owns** `officer_pr_loops`, `officer_public_branches` and
  `officer_pr_queue`, and the GitHub App keys.

### Auth

- **muster → backend**: `Authorization: Bearer` with the officer's
  `MUSTER_OFFICER_TOKEN_<ID>`, as today. With the adapter in front, that token
  is **the adapter's**, issued per officer. The adapter maps it to the HQ
  officer token it holds in its own environment, so HQ officer tokens leave
  muster's environment. The bearer is scrubbed from every log and transcript
  (`Scrub`).
- **The backend URL is the deployment admin's**: it is declared in
  `MUSTER_OFFICERS` (`hq_url`, read as `backend_url`), never set by an owner
  in a page or by a plugin token. This is what keeps decisions.md's concern
  ("a URL an owner can set is a way to make muster send requests wherever that
  owner chooses") out of reach.
- **backend → muster**: none is needed in the recommended design. If a pull
  variant is chosen, the backend holds an `mpl_` plugin token with a new
  capability `officer_backend`, opening only `/plugin/v1/officers/*`, and the
  plugin record names the officers it may serve.

### Call direction: the "plugins pull" rule

[decisions.md:270-298](../decisions.md#plugins-pull-muster-never-calls-out)
says muster never calls a plugin: no address and no credential for anything
outside it, no background loop, and at-most-once made checkable. An officer
backend breaks the first point today, since muster calls HQ, and the wake loop
already polls it. The question is whether the extracted backend is a
**plugin** (and pulls) or a **declared upstream** (and is called).

| | W1: muster calls the backend (as HQ today) | W2: the backend long-polls muster for calls | W3: the backend mirrors into the built-in store |
|---|---|---|---|
| shape | v1 over HTTPS to `backend_url` | muster queues each verb call; the backend claims it (`POST /plugin/v1/officer-calls/claim`, 2-minute lease) and posts the answer | the backend files HQ's items into `officer_items` with a plugin token, long-polls outcomes, asks and completions back to HQ |
| rule | a recorded exception: declared by the admin, like a connector's host or an `internal_http` service (connectors.md) | complies | complies |
| latency per tool call | one in-cluster RTT | queue + poll wake-up + RTT; a held long-poll makes it about one RTT, but the backend must keep N polls open to serve N concurrent instances | none: verbs are local |
| at most once | the contract's errors; `complete` and `claim` are idempotent on (item, instance) | a lost answer to `complete` must be resolved like an unconfirmed draft; every core verb needs a dedupe key | the sync must reconcile two queues; a lease held in muster is invisible to HQ's dashboard and to HQ's own officers |
| wake loop | polls `Items` (as now) | polls through the queue, or the backend pushes a summary | reads its own table |
| HQ change | none | none | none, but two sources of truth for every item |
| code in core | the remote client (~750 lines kept from `hq.go`) | a call queue, leases, a result route, timeouts: new code in core | the built-in backend, already there |
| failure | backend down: an outage (`ErrHQUnavailable`), the loop changes nothing (`wake.go:1226-1231`) | backend down: calls time out in the queue; same outcome, later | backend down: items stop arriving and outcomes queue up; instances keep working on stale items |

**Recommendation: W1**, recorded in decisions.md as a second, named
principle: *an officer backend is declared by the deployment admin and called
by muster; a plugin is minted by an owner and calls muster.* The reasons:

- it is what runs today, so the live install's wire does not change;
- the at-most-once problem W2 creates is real: `complete` and `claim` are
  synchronous calls an instance waits on, and W2 turns every one into a
  queued call that can time out with an unknown outcome, which is exactly the
  question decisions.md says pull answers badly ("did the call that timed out
  arrive?" becomes "did the backend act on the call it claimed?");
- W3 duplicates HQ's queue and leases. HQ's dashboard, its other consumers,
  and its own rules (charters, memory, asks to people) would see a stale copy.

W3 is the right shape for a **new** integration that wants muster as the
source of truth: a plugin that files items into a builtin officer already
exists ([officer-plugin-recipe.md](../officer-plugin-recipe.md)). It is not
the right shape for HQ, whose queue is the source of truth for its team.

### Failure modes

| failure | what happens | where it is decided today |
|---|---|---|
| adapter unreachable / 5xx | an outage: the wake loop changes nothing and backs off; tool calls answer retryable errors; ship pushes fail (the gateway is the only path to a credential) | `wake.go:1226-1231` |
| adapter answers 401/403/404 for an officer | after `FaultStrikes` consecutive passes, a configuration fault: scale to zero, retry with backoff | `wake.go:1232-1246` |
| HQ unreachable behind a reachable adapter | the adapter answers 503 `upstream_unavailable` → an outage, as above | new in the adapter |
| a capability the adapter advertises but does not serve | the conformance suite fails in CI; at run time the tool answers `not_served` | `Unimplemented` (`backend.go:236`) |
| tool definitions unreadable | the officer's instances are offered the core tools only, and the boot line and a gauge say so; the charter's references to missing tools then fail at call time | new |
| contract mismatch (`contract` ≠ `officer-backend/v1`) | refused at boot for that officer, named in the log | new |
| adapter and muster disagree on a tool's properties | the seam test, not run time (see [tests](#test-strategy)) | new |

### Latency

The adapter adds one in-cluster hop to every backend call. Today's calls are
one hop to HQ. Officer tool calls happen inside model turns that take seconds,
and the wake loop polls once per pass, so a hop of a few milliseconds is noise.
The one latency-sensitive path is the **push gate**: a `git push` streams
through muster's connector proxy today, and through the proxy and then the
gateway after. That is one extra hop on a request already bounded by GitHub's
own latency. The gateway must stream the receive-pack body (it inspects the
command lines and forwards the pack: `pushgate.go:519-560`), never buffer a
whole pack. This is a requirement on the gateway PR, measured there.

## Plugin-contributed MCP tools (E3): a decision

HQ's tools reach an officer instance today as muster's own officer tools,
served by muster-server. After the move, HQ's eleven non-ship tools and the
eight ship tools are served by code outside core, and must still reach the
instance. Previews dropped general plugin-contributed MCP tools relayed
through muster (seam (c), [previews.md:315-318](previews.md#the-plugin-seams);
decision 11 at `previews.md:1620`). Its reasons were specific to previews: the
tools needed the agent's own machine (its ports), and appending to muster's
`tools/list` would hide a muster outage behind the one list Claude Code reads
at connect. Neither applies to officer tools, which are already listed and
dispatched by muster-server.

| option | how a tool reaches the agent | security model | for | against |
|---|---|---|---|---|
| **T1: backend tools, relayed** (recommended) | muster lists the backend's definitions beside its own officer tools and relays each call ([above](#backend-tools-the-generic-replacement-for-hq-only-verbs)) | registration: only a backend declared for the officer in `MUSTER_OFFICERS`; approval: the admin's declaration is the approval; scoping: per officer and per pool (`pools`), held-item checks by muster; egress: muster-server to `backend_url` only, nothing new in the pod | keeps every guard muster has today (caller identity, held item, chat lane, read budget); no pod change; names and kickoff unchanged | only officers get them; muster calls out (the W1 exception) |
| T2: the agent calls the backend's own MCP server directly | a per-officer `mcp` entry: a stdio or HTTP MCP server reached through a connector, as the chief's `hq mcp` is today (`podagent/hqmcp.go:8-29`) | registration: the officer declaration; approval: the connector grant; scoping: whatever the connector's credential allows; egress: through the connector proxy | no relay code; proven for the chief | 🔴 muster no longer binds a call to the calling instance or its held item: the backend sees a connector credential, not an instance. The lease guards HQ applies ("HQ also refuses a lost lease", `kickoff.go:562-564`) need the instance id, which only muster knows. Chat-lane and read-budget guards are lost |
| T3: general plugin MCP tools (seam (c) reversed) | any plugin with a `tools` capability registers definitions; muster relays calls through a claim queue the plugin long-polls | registration: the owner, per plugin; approval: per tool per agent (a new grant kind); scoping: per agent or per officer; egress: none (pull) | general; complies with "plugins pull" | reverses decision 11; latency and at-most-once of W2 on every tool call; a new grant surface for every agent; nothing needs it but officers |
| T4: keep the 19 tools in core | — | — | no work | defeats the goal |

**Recommendation: T1.** It is the smallest change that keeps every guard,
and it does not reopen seam (c): a backend is not a plugin, and only officer
instances see its tools. **T2 is the right answer for the chief's HQ MCP**
([below](#the-chiefs-hq-mcp-server)), where no lease or instance binding
exists and the owner's own HQ token is the bound. If the operator later wants
any plugin to add tools to any agent, T3 is the design to revisit, as its own
page.

## The push gate, merge gating and connectors

### How it works today

- An officer with `ship` is a **gated caller**: `connectors.go:236` sets
  `Gate: s.shipGate(a)`, and the proxy serves a gated caller through its gate
  alone: its connector only, the gate's hosts, `Admit` before any credential,
  the gate's own credential (`connectors/proxy.go:612-616`).
- `officership.PushGate` (`pushgate.go:46`) is that gate: an allowlist for git
  push to `refs/heads/<prefix>*`, fetch, PR create/patch/comment on the
  officer's own PRs; everything else refused. It mints the officer App's
  installation token itself (`Cred`).
- It calls HQ for a draft officer's content refusals (`Announce`,
  `pushgate.go:80`) and the review loop (`PROpened`, `pushgate.go:114`).
- Merges, tags and ready-for-review are muster-server tools
  (`api/officer_ship.go:611-617`) behind gates that read GitHub and HQ's
  preflight (`gates.go:937`), notices (`gates.go:232`) and switch.
- After a tag, the rollout watch runs in muster-server and depends only on the
  health URL and GitHub (`rollout.go:24-28`).

### Options

| option | what moves | for | against |
|---|---|---|---|
| **G1: keep the gate in core, made backend-neutral** | only the HQ verbs (notices, preflight, shadow, pr-opened, merge ask) become optional backend verbs; Tekton CI logs move | the gate stays next to the credential; builtin officers could ship later | ~12k lines stay in core for a feature only HQ officers use; the GitHub App keys stay in muster |
| **G2: an external ship gateway as the connector's upstream** (recommended) | all of `officership` and the ship files, the 3 tables and the keys move into the adapter. Core keeps `connectors.Gate` and adds one small generic gate, `UpstreamGate`: a gated officer's `github` connector is forwarded to the gateway with the gateway's per-officer bearer and muster's caller facts (`X-Muster-Officer`, `X-Muster-Instance`, read repositories) | core keeps nothing ship-specific; muster holds no write credential for an officer's repository, so a gateway outage or bug fails closed; the gateway can serve any officer, builtin included, if ship is ever wanted there | the git stream crosses one more hop; the gateway is a security-critical component in a second process; the gateway must re-implement nothing, since the code moves as is |
| G3: a remote `Admit` callback | muster asks the external process to decide each request and keeps the credential | the credential stays in muster | 🔴 the receive-pack decision needs the stream's command lines before forwarding (`pushgate.go:335-420`); a callback per request would have to ship the stream across, or muster would keep the parsing. Rejected |

**Recommendation: G2**, as the **last** extraction phase, because it is the
largest and the most security-sensitive. The ship tools become backend tools
served by the gateway (T1), so `officer_merge_pr` and the rest keep their
names and arguments. The kickoff's ship paragraphs (`kickoff.go:602-762`)
become the gateway's `kickoff` text on those tools.

Two properties hold across the move and are tested
([tests](#test-strategy)):

1. 🔴 **No write reaches GitHub except through the gateway's allowlist.** The
   instance pod is egress-locked (no public TCP), muster's proxy serves a
   gated caller only through its gate, and with G2 muster has no GitHub write
   credential for the officer at all.
2. **A refusal is still the gate's refusal.** The gateway's refusals are
   answered through the proxy unchanged (403, or 409 for a content conflict:
   `ErrGateConflict`, `proxy.go:155-158`), so the instance sees what it sees
   today.

## The chief's HQ MCP server

`ccd seed` registers `hq mcp` as a stdio MCP server for the chief, reached
through the `hq` connector with the agent's own muster token
(`cmd/ccd/hqmcp.go:17-38`, `internal/podagent/hqmcp.go:8-29`), and the chief's
instructions carry an HQ section (`agentspec/instructions.go:850-873`).

Generalise it into **connector-backed MCP servers**, declared by the admin:
`{name, connector, command, args, allow, chief_only}`. HQ becomes one entry:
`{name: "hq", connector: "hq", command: "hq", args: ["mcp"], allow: "mcp__hq__*", chief_only: true}`.
The HQ instructions section moves to the adapter's (or any plugin's)
`chief_extension` section, which already exists and reaches the chief only
once the owner approves its exact text ([plugins.md](../plugins.md#chief-instructions)).
Core then names no HQ binary, connector or tool. This is T2, which fits here
because the chief's calls need no lease and the owner's HQ token is the bound
(`podagent/hqmcp.go:24-29`).

## Migration plan for the live install

Each phase is a PR (or a short series) that ships on its own, and each has a
rollback that is a configuration change, not a revert.

| phase | what changes on the live install | rollback |
|---|---|---|
| 0 | nothing: contract hardening in core (capabilities route read with fallback, `extensions`, the remote client renamed, conformance over HTTP) | none needed |
| 1 | core gains backend tools (T1). HQ officers still talk to HQ; muster still serves the 11 tools natively, because HQ serves no `tools` route | none needed |
| 2 | the adapter ships (`cmd/muster-officer-hq`, its own image and Deployment). **One** HQ officer's `hq_url` points at it. The adapter passes core verbs through and serves the 11 tools; muster prefers backend tools over its native handlers when the backend advertises `tools` | point that officer's `hq_url` back at HQ: muster's native handlers take over |
| 3 | every HQ officer moves to the adapter, one at a time, with a soak between | per officer, as above |
| 4 | core deletes the 11 native tools, the HQ-only verbs and the HQ kickoff wording. An HQ officer still pointed at HQ directly is offered core tools only, and the boot line says why | redeploy the previous release (the adapter is untouched) |
| 5 | the ship gateway ships inside the adapter, behind the officer's own switch: `UpstreamGate` routes one shipping officer's `github` connector to it. The gateway reads and writes the three ship tables in muster's database through a dedicated role granted those tables only. The GitHub App key is copied to the adapter's environment | point the officer back at the in-core gate (both exist in this phase) |
| 6 | every shipping officer on the gateway; core deletes `officership`, the ship files and the in-core gate wiring; the GitHub App keys are removed from muster's environment | redeploy the previous release, and restore the keys |
| 7 | the chief's HQ MCP becomes a connector-backed MCP entry; consumer usage and the pools push move to the adapter | restore the env flag of the previous release |
| 8 | the adapter moves to its own repository (P1) | — (a code move; images and config unchanged) |

### Data migration

- **No table is dropped, in any phase.** Migrations are append-only, and the
  three ship tables stay in muster's schema. In phase 5 the gateway uses them
  where they are, through a dedicated database role granted
  `SELECT, INSERT, UPDATE` on those three tables only. Row-level security
  stays forced: the gateway sets the owner principal per officer, as core's
  code does today. Muster's own code stops touching them in phase 6.
- **Optionally, later**, the gateway copies them to its own database and a
  muster migration revokes the role. A `DROP` is a separate decision after
  that, and the recommendation is to never drop: the tables are small and
  dropping buys nothing.
- **No data moves for the core verbs.** HQ remains the system of record for
  HQ officers' items, charters and chats in every phase.

### What generic users see

Nothing, at every phase. A deployment with no officers, or with builtin
officers only, runs none of the moved code today: builtin officers are
refused `ship`, `ci_logs`, `transcript`, `hq_url` and tokens at boot
(`config.go:499-519`), and are offered none of the 19 HQ-only tools
(`ToolServed`). The built-in backend's golden kickoff
(`internal/officers/testdata/kickoff_builtin_host.golden`) must stay
byte-identical through every phase.

One visible change is deliberate and late (phase 4): an `MUSTER_OFFICERS`
entry with `"backend": "hq"` (or none) whose `hq_url` points at a bare HQ
still works, with the core tools only. The release notes for that version say
so, and the boot line names each officer's backend tools or their absence.

## PR sequence

Sizes as in [officers-first-class.md](officers-first-class.md#slices): S is
up to 300 changed non-test lines, M up to 1,000, L more. Deletions are counted
separately.

| # | change | size | risk | closes when |
|---|---|---|---|---|
| 1 | this design | S | — | merged |
| 2 | wire spec `docs/officer-backend-v1.md`; `GET …/capabilities` read with fallback; `extensions` on complete; `Client` renamed `RemoteBackend` (`hq` kept as an alias of `remote`); `backend_url` accepted as `hq_url`'s name | M | low: no wire change for HQ | the HQ golden (`internal/api/testdata/officer_backend.golden`) byte-identical; conformance green against HQ (`hqtest`) and against builtin over HTTP |
| 3 | conformance over HTTP: `backendtest` run against `RemoteBackend` talking to an `httptest` server that wraps `builtin.Backend`; exported as a runnable suite (`go test -run Conformance -backend-url=…`) for the adapter | M | low | green; red with the fault knob on, through HTTP |
| 4 | backend tools (T1): `tools` capability, definitions cache, relay, property enforcement, refusal of core names, the boot line | M | medium: a new dispatch path | a fake backend's tool is offered to the right pool only, refused on a chat lane, refused without the held item, counted on the read budget; a core-named definition is refused (tests, each shown red without its guard) |
| 5 | `cmd/muster-officer-hq`: core-verb pass-through to HQ and the 11 tools ported from `internal/officers` and `internal/api`; an import test for the seam | L (moves) | medium | the conformance suite green against the adapter over `hqtest`; the tool golden (below) identical to muster's native definitions |
| 6 | prefer backend tools over native ones when advertised; the live install moves one officer, then all | S | medium (live) | one officer's items claimed and completed through the adapter on the live install, its 11 tools answering (the operator's check, steps in the PR) |
| 7 | delete the 11 native tools, the HQ-only verbs and the HQ kickoff wording from core | S added, ~2.5k deleted | low once 6 has soaked | the ledger test pins the 16 core tools; the builtin golden identical |
| 8 | `UpstreamGate` in core (a generic `connectors.Gate` that forwards to a configured upstream with a bearer and caller facts) | M | **high**: the write path | a gated caller's request reaches only the upstream; no credential of muster's is attached; a refusal passes through with its status (tests, each red without its guard) |
| 9 | the ship gateway in the adapter: `officership` and the ship files moved, the streaming receive-pack path, the database role on the three tables | L (moves) | **high** | `officership`'s existing tests green in their new home; a streaming push of a large pack measured; the allowlist's negative cases (push to base, tag, GraphQL, contents API, DELETE) refused through the full proxy → gateway path |
| 10 | live: one shipping officer through the gateway, then all; delete `officership` and the ship wiring from core | S added, ~12k deleted | high (live) | a draft PR opened, a merge refused for a named gate, and a push to the base branch refused, all through the gateway on the live install (the operator's check) |
| 11 | connector-backed MCP servers; the HQ instructions to a `chief_extension`; consumer usage and pools to the adapter | M | low | the chief's `mcp__hq__*` tools present after a pod restart, absent for a worker |
| 12 | docs: the HQ sections of `docs/officers.md` (Shipping officers, Transcript/usage/pools to HQ, The HQ API muster consumes) move to the adapter's docs; officers.md keeps the runtime | M | low | a fresh reader finds both halves from docs/README.md |
| 13 | extract the adapter to its own repository | — | low | its CI runs the exported conformance suite against it |

## Test strategy

- **The conformance suite is the contract.** `backendtest` today checks leases,
  queue order, tiers, refusals and capabilities over any `officers.Backend`.
  PR 3 runs it **over HTTP** (remote client → server → builtin store), which
  proves the wire carries the semantics and not only the Go interface. The
  suite is exported so the adapter's CI runs it against the adapter in front
  of `hqtest`. Each harness keeps its fault knob, so the suite is shown able
  to go red through every layer.
- **A tool golden.** Before PR 5, record muster's native definitions of the 19
  HQ-only tools (name, description, schema, and the pools each is offered to)
  for every HQ officer shape the existing golden covers. After PR 5 the
  adapter's `GET …/tools` must produce the same definitions, and the relay
  must offer them to the same pools. This is the parity check for "the live
  officers see no change".
- **Seam tests, not component tests.** The defect most likely here is between
  the two processes. Pin relationships, not components:
  - the set of tool names the adapter serves equals the 19 HQ-only names, and
    the set core classifies equals the 16 core names, and their union is what
    an HQ officer was offered before (fails when either set grows or
    shrinks);
  - every capability the adapter advertises is served (`Unimplemented`, over
    HTTP);
  - every write the push gate refused before PR 9 is refused after it, run
    through the full proxy and gateway path, with the same status.
- **Every guard shown red.** Each new guard in PRs 4 and 8 (pool scoping,
  held item, chat lane, read budget, core-name refusal, upstream-only, no
  credential attached) gets a test that fails with that guard removed, and
  the PR states the "red at base, green at head" matrix.
- **The existing goldens stay byte-identical**: the HQ kickoff golden through
  PRs 2-6 (until PR 7 moves the HQ paragraphs into tool `kickoff` texts, when
  it is re-recorded and the diff is reviewed as the change), and the builtin
  host golden through every PR.
- **Live checks are the operator's.** The phases that touch the live install
  (6 and 10) each say exactly which officer to point, what to watch (the boot
  line, the officer's next claim and complete, a refused push) and how to
  roll back.

## Risks

- **The gateway is the new security boundary.** The push gate's allowlist
  moves to a second process. Mitigation: it moves as code, not as a rewrite;
  PR 8 makes muster unable to attach a GitHub credential for a gated officer;
  PR 9's negative cases run through the full path.
- **Two processes to deploy.** A deployment with HQ officers now runs the
  adapter. Mitigation: the Helm chart gains an optional adapter Deployment;
  generic deployments are unchanged.
- **Hidden tools.** An adapter that fails to list a tool removes it from
  every instance. Mitigation: the boot line, a gauge for "tool definitions
  unreadable", and the seam test on the name set.
- **Contract drift during P2.** In one repository it is easy to change both
  sides in one PR without noticing a break. Mitigation: the exported
  conformance suite and the import test; the extraction to P1 forces the
  issue.
- **Charters that name tools.** HQ's charters name the HQ tools. Keeping the
  names (above) is what makes this safe; renaming any tool is out of scope.

## Decisions for the operator

1. **Where the HQ code goes (P1 / P2 / P3 / P4).** Recommended: **P2 then
   P1**: a separate binary in this repository, extracted to its own repository
   once the contract is stable, the path ClankMail took.
2. **Call direction for the backend (W1 / W2 / W3).** Recommended: **W1**,
   muster calls the admin-declared backend as it calls HQ today, recorded in
   decisions.md as a named principle beside "plugins pull". W3 stays the
   pattern for new integrations that want muster's queue as the source of
   truth.
3. **E3: how HQ's tools reach officer instances (T1 / T2 / T3 / T4).**
   Recommended: **T1, backend tools relayed by muster**, scoped to the
   officers whose declared backend serves them. General plugin MCP tools
   (T3, reversing previews' seam (c)) stay declined.
4. **The push gate (G1 / G2).** Recommended: **G2**, an external ship gateway
   as the officer connector's upstream, done last. Choose G1 instead only if
   builtin officers should ship code through muster's own gate, in which case
   shipping is a core feature and stays.
5. **Should builtin officers ever ship code?** Recommended: **not now**. G2
   lets a builtin officer use the gateway later without core changes.
6. **Do the three ship tables ever leave muster's schema, and are they ever
   dropped?** Recommended: the gateway uses them in place through a
   dedicated role; copy them out only if the adapter moves to another
   database; **never drop**.
7. **The default `backend`.** Today an entry with no `backend` is `hq`.
   Recommended: keep `hq` as a permanent alias of `remote` and keep the
   default, so the live install's `MUSTER_OFFICERS` never has to change.
   Flipping the default to `builtin` would turn every existing entry into a
   boot refusal (`hq_url` refused for builtin, `config.go:499-501`), which is
   loud but buys nothing.
8. **Consumer usage and the pools push.** Recommended: move both to the
   adapter in PR 11. If the operator prefers fewer moving parts, keep pools in
   core as a generic optional verb (it already is one) and move only consumer
   usage, which reaches HQ outside the officer API.
9. **Which HQ officer types and ship stages run on the live install today?**
   This decides whether phases 5-6 are urgent or can wait. Recommended
   answer: read the boot log line per officer (`officers: <id> backend …
   serves …`, `api/officers.go:714`) on the live server, and list the
   officers whose offered tools include `officer_merge_pr`,
   `officer_tag_release` or `officer_ci_logs`. Any with none of those can
   move in phases 2-4 alone.
10. **PR reviews answered through HQ** (`session_routes.go:938-1031`).
    Recommended: out of scope here; a follow-up design on plugin routing,
    since it is not an officer feature.
