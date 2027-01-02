# The task board

Tasks are the shared work queue. People write them in the browser; agents and
scripts write them through the JSON API and the [CLI](cli.md).

![The task board on a phone](img/tasks.png)

## Tasks

- **Statuses:** `open`, `in_progress`, `ready_for_review`, `complete`. Every
  change is logged, with a warning when a status moves backwards. A dispatched
  agent cannot mark a task `complete` through its own route; people and the
  machine API can.
- **Comments:** comments can be added from the browser, the machine API
  (`POST /api/tasks/{id}/comments`), or an agent's own route
  (`POST /agent/task/comment`). A deleted comment leaves a tombstone.
- **References:** a task a plugin files as a
  [reference](plugins.md#task-references) follows its upstream. Its status and
  comments written here are queued for the plugin and appear once it confirms
  (`202`, `"queued": true`); its title, body and upstream thread are shown
  read-only (an edit of the title or body is a `409`), and its own comments
  are muster-only history. A write the plugin could not apply shows as
  "failed" with **Retry** and **Dismiss** on the task page, for the task's
  owner only (see
  [plugins.md](plugins.md#writes-on-a-reference-are-queued)).
- **Attachments:** up to 10 MiB each, stored in Postgres.
- **Tags:** up to 20 per task. Four namespaces route work:
  - `project:` — at most one per task;
  - `initiative:`;
  - `gate:` — blocks dispatch with 409;
  - `auto:`.
- **The review queue:** `ready_for_review` tasks are counted on the app badge.
  When push is on, they also notify ([push.md](push.md)).
- **Mark complete from the agent:** a dispatched agent's page shows a banner
  when its task is `ready_for_review`, with **Mark complete**. Completing it
  takes you home (the chief's chat, or the session you opened last). Without
  JavaScript the button is a plain form (`POST /tasks/{id}/complete`) that
  completes the task and redirects home too.
- **Start agent:** an open task of yours with no agent on it shows **Start
  agent** on its page. It opens a small form: where the agent runs (Claude
  Code in the cloud, what each of your machines can start now: Claude Code, Codex,
  or opencode with the model you name, or another AI model in the cloud with the
  model you name) and, for a
  task with no GitHub project, which of your connected projects it works in.
  Starting needs a **recent sign-in** (the same "Confirm it's you" as the
  agent page's Start). It starts through the same path as a session's
  [`dispatch_request` / `dispatch_approve`](attention.md#the-agent-tools): a
  hold and its approval (`chief.dispatch_held` / `chief.dispatch_approved`
  audit rows, door `browser`), the reservation and the caps, whether your
  chief is on, off or absent. It is offered only to an admin and to an owner
  listed in `MUSTER_CHIEF_DISPATCH_OWNERS` (it draws on the deployment's Claude
  pool and model key); anyone else sees no button, and the route refuses them
  in plain words. It also needs a deployment that can start agents, and its
  task-routing ledger. The GitHub project picker loads its list only when you
  open it. When nothing
  starts, the form says why in plain words: the server can't start agents, the
  running or daily limit is reached, or the project isn't connected. The
  server's own reason is under **Details**. A task an officer filed is started
  from its officer's approval card, not here. `POST /tasks/{id}/start-agent`
  (`target`, `model`, `repo`); another owner's task answers 404.
- **Completing stops the chief's agent:** see [plugins.md](plugins.md#completing-a-task-stops-the-chiefs-agent).
- **The idle reaper:** a task idle longer than `MUSTER_TASK_REAP_AFTER` (default
  7 days) is tagged `stale`, with a system comment. The sweep runs every 30
  minutes.
- **Reaping stopped agents:** the same sweep destroys an agent that has been
  `stopped` for `MUSTER_AGENT_REAP_STOPPED_AFTER` (default 14 days) after it
  ran (an agent saved for later and never started is kept); its task is
  left as it was. See [provisioner.md](provisioner.md#reaping-stopped-agents).
- **Retention:** a daily pass prunes connector audit rows and chat messages older
  than 90 days.

The task table is called `notes` for historical reasons (see
[schema.md](schema.md)).

## Files on a task

A task's files are listed on its page; each opens the file. Files are added
four ways:

- **When it is filed:** the new-task form's Attachments.
- **On its page, any time:** **Attach a file** under the task's text — one
  or more files, each up to 10 MiB, as the new-task form takes them; choosing
  them is the upload, with no second button to press. It needs a
  signed-in session that may work the task (an operator of a team's task),
  from muster's own page (a form posted from another site is refused). A file
  over the limit refuses the whole request: nothing is added.
- **With your own personal API token:** `muster task attach <id> <file>
  [--name N]` (`POST /api/tasks/{id}/attachments`, multipart `file` parts) is
  **Add a file** for a script or one of your sessions, with no browser: the
  same reader and checks (each file up to 10 MiB, at most 4 at once, none
  empty, a file over the limit refuses the whole request) and the same
  storage, uncapped as your own door is. It answers each stored file with its
  id and media ref (`task-<task>/<attachment>`). It takes only your own
  `mst_…` token, on your own task (another user's task, and a team's task, is not found: a personal token carries no team memberships); the shared hook token and an agent's own token are refused
  (403), a plugin's or a device's credential and a browser session (401). A
  `task-delivery` key (**Task files, comments and status only**,
  [auth.md](auth.md)) reaches this, comments and status and nothing else:
  give a session that one. An agent adds files to its own task with
  `task_attach` instead.
- **By the agent working it:** `task_attach{id, attachment_ids}` adds files
  to the ONE task the agent was started for (a dispatched agent's own task,
  or a host-started session's running dispatch's task) — never another task,
  the chief's board or an officer's tasks. The agent first sends each file to
  muster as it would for a question: in a pod, `ccd ask-attach <path>` prints
  an id to pass in `attachment_ids`; a mirrored session names paths in
  `attachments` and its host uploads them. Each file is checked as a
  question's is (PNG, JPEG, GIF, WebP, PDF, text, XML/SVG or ZIP, at most
  10 MiB, at most 4 a call, an upload of the same owner's) and a task takes
  files from agents only while it holds fewer than 20 (counted under the
  task's lock, so parallel calls cannot pass it). Your own **Add a file** is
  not capped, as the new-task form is not: it is your board, and nothing
  removes a file. Every call is audited (`task.attach`). File names are
  stored reduced to letters, digits, `.`, `_` and `-`, at most 80 characters.

A task a built-in officer filed hands these files to the officer when it is
finished ([its `task.done` item](officers-builtin.md#when-it-needs-a-person-or-a-shell-officer_task_create)).

## Claims

A task is **claimed** when someone has explicitly said they are working it.
Both systems count, and nothing is inferred from a focus title or transcript
text:

- **A session's claim.** A coding-agent session that picks the task up
  through muster's task tools claims it: a status write to `in_progress` that
  carries the session's id — `muster task status <id> in_progress` run inside
  the session (the CLI sends `X-Muster-Session-Id`), or a mirrored session's
  own `task_set_status`. The session joins the task's thread as `worked`, and
  its link carries `claimedAt` and `claimedBy` (its mirrored name when one of
  your hosts lists it, else `session <id prefix>`). On a
  [reference](plugins.md#task-references) the status itself is only queued
  for the upstream; the claim is recorded whatever the upstream does with it.
- **The upstream's claim.** A reference whose last snapshot names
  [`claimants`](plugins.md#task-references) is claimed by them. A claimant is
  a session's pickup: it must carry the session (`agent_session`, a valid
  session id), with the `agent` it ran as; one without a session claims
  nothing. A claimant whose `agent_session` is one of your mirrored sessions
  is linked to the task too. **A status is never a claim:** an upstream
  `in_progress` (or paused) with no claimant, your own `in_progress` from the
  card, and a snapshot from a plugin that sends no `claimants` all leave the
  task unclaimed. (The HQ tasks plugin sends the session that moved the HQ
  task to "in progress" — see [plugins.md](plugins.md#task-references).)

What a claim does:

- **No "pick this up" card.** The [task triage](plugins.md#an-assigned-task-muster-places-itself)
  leaves an assignment of a claimed task alone (settled
  `muster: task triage — left it alone: it is already claimed by <who>`, no
  chief turn), and the chief's `task_route_attention` raises no card for one.
  The one exception is the clean forward: a task with exactly one agent on it
  that `task_forward` can reach is still forwarded to that agent.
- **The chief can still ask.** `task_route_attention` with a `question` (the
  chief asking you something about the task, not putting it up for pickup)
  raises its card whether or not the task is claimed; the card names the
  question and who is working the task. It offers no `agent_dispatch`: a
  claimed task starts no new agent (`agent_dispatch` refuses it too) until its
  claim is released.
- **The board shows who.** The card carries "⚑ worked by <who>"
  (`data-task-claimed` names the sources: `session`, `upstream`).

A session's claim is **released** — and the next assignment gets its card
again — when:

- the task is set back to `open` by you (the card), a session or a machine
  (the machine route), the task tool, or a dispatched agent's own status route
  and tool. That releases **every** session claim on the task: an agent names
  no session, so none is "its own" to pick out, and setting its task back to
  open is the agent handing the work back;
- the upstream moves a reference back to `open` (a snapshot changes the
  task's status to it): the upstream reopened it;
- the task is stored as `complete`, by any writer (a reference's complete
  counts once the upstream's snapshot stores it);
- the claiming session **ended**: its window is gone from the host it claimed
  from while that host is online, reports status and lists windows — muster's
  one "the session is gone" rule. A sweep checks every minute, and the triage
  and `task_route_attention` check the task's claims before reading them. A
  claim whose host is offline, does not report status, or was never known is
  not ended by this; it waits for one of the releases above. The claim's host
  is recorded **only** when one of your hosts lists the claiming session at
  the time (the request's own host header is not used: it names a machine,
  not a host whose window list could prove the session gone), so a claim from
  a session no host lists is never ended this way.

The upstream's claim is released by a later snapshot without it — and when
its claimant session **ended** by the same rule (the session linked to the task
with the host that listed it): the release is kept for the snapshot's
revision, so a snapshot that still names that session at the same revision
does not bring it back; a newer revision (a new pickup, any upstream change)
is judged afresh. An upstream claimant whose session no host listed is never
judged ended. muster's own
status writers (a dispatch advance, the reopen after an agent is destroyed, a
merge) neither claim nor release, beyond the reopen and complete above. A
status the upstream refuses (a record whose statuses have no "in progress":
the write shows as failed on the task page and the task stays `open`) does
not take the claim with it.

## Provenance

Task writes from the CLI carry headers recording where they came from:

- `X-Muster-Source`;
- `X-Muster-Host`, the hostname;
- `X-Muster-Session-Id`, taken from `CLAUDE_CODE_SESSION_ID` or
  `CLAUDE_SESSION_ID` when the CLI runs inside an agent session.

A task records the session that created it. When a permission router is
configured, that session links to its transcript.

## The machine API: what producers trip on

The routes below take the hook token or a personal `mst_` API token
(`Authorization: Bearer …`). The browser routes (`/tasks/*`, `/agents*`) do
not: they need a signed-in session. Verbs, flags and exit codes are the
[CLI](cli.md)'s; its stdout is JSON only, with diagnostics on stderr.

| op | route | what to know |
|---|---|---|
| create | `POST /api/tasks` | `{directory, title, body, model, repo, branch, tags}`; `body` is required. **It answers `{"id":N}` and nothing else**: read any other field back with a GET. Unknown keys are dropped without an error. |
| read | `GET /api/tasks[/{id}]` | `?status=&tag=&limit=&summary=1` filter on the server. `tag` ANDs, and an invalid tag matches nothing (`200 []`). Ask for `summary=1` first: an unsummarised list is large. Comments, attachments and session links are **embedded**; there is no comments GET (`405`). |
| edit | `PATCH /api/tasks/{id}` | Content, dispatch config, and tags: `tags` replaces the set, `addTags`/`removeTags` merge into it, and `tags` together with either is `400`. While the task is `in_progress`, a non-tag field or a routing tag is `409`; an edit of descriptive tags only succeeds. |
| status | `PATCH /api/tasks/{id}/status` | Any status, `complete` included, with no in-progress guard. An agent's own `PATCH /agent/task/status` refuses `complete`. |
| delete | `DELETE /api/tasks/{id}` | **Tears down the task's live agent pod.** No in-progress guard; `404` if absent. |
| comment | `POST /api/tasks/{id}/comments` | `{body}` only. The author comes from the `X-Muster-Source` allowlist, **never from the body**. The body is whitespace-trimmed on storage. |
| un-comment | `DELETE /api/tasks/{id}/comments/{cid}` | **Soft**: it leaves a tombstone (below). A repeat is `404`. |
| vocabulary | `GET /api/tags`, `GET /api/projects` | `[{tag,count}]`; projects is an **object**, `{"projects":[{name,count}]}`. |
| merge | `POST /tasks/merge` | A browser-session route, form-encoded. It has no `/api` twin, by design. |

Every write except create returns the whole object (a `PATCH` the task, a
comment the comment, a delete `{"id":…,"deleted":true}`), so a GET after it is
usually not needed.

- **An empty comment body is a tombstone.** A deleted comment stays in both
  embeds as `{"body": "", "retracted": true}`. `retracted` is the predicate:
  never infer a retraction from an empty body. A live comment has no
  `retracted` key, so a consumer printing comments must branch on it:
  `jq -r '(.comments//[])[] | "[\(.author)] \(if .retracted then "(comment retracted)" else .body end)"'`.
- **Only a comment reaches a watcher.** The machine comment route pushes. A
  status write pushes only when the task ENTERS `ready_for_review`, and edits and
  creates push nothing. So moving a task to `in_progress` notifies nobody: a
  "starting" signal must be a comment. Comments are also exempt from the
  `in_progress` 409, so an agent records a plan as a comment, never by editing
  the body.
- **Request keys are not response keys.** `branch` goes in and comes back as
  `repoBranch`, so a GET body sent back as a PATCH loses it. Provenance reads
  back as `sourceSessionId` (lowercase `d`); the create response does not carry
  it.
- **An invalid tag is a `400` for the whole create**, and that is part of the
  contract: producers retry once without `tags` on that `400`, so a tag refusal
  answered with any other status would drop work. The grammar (charset, caps,
  the routing namespaces) is the header of `internal/notes/tags.go`.
- **Task and session threads.** A task's `sessions` are embedded, each with a
  `role` (`created`, `worked` or `read`), and `claimedAt`/`claimedBy` on a
  session that [claimed](#claims) it. The reverse is
  `GET /api/sessions/{id}/tasks`; an unknown session answers `200` with no
  tasks, so an empty answer cannot tell "touched nothing" from "wrong id".
  `GET /api/tasks/{id}/sessions` is a `404` by design. Filter on `role`, never on
  membership: a read links the session (querying a thread changes it), and a
  subagent inherits its parent's `CLAUDE_CODE_SESSION_ID`.
- **Provenance headers.** `X-Muster-Source` and `X-Muster-Session-Id`; the older
  pre-extraction header spellings are still accepted. An unknown source is recorded as
  `api`; it is not an error.

## GitHub

A GitHub App ([github-app.md](github-app.md)) is muster's GitHub identity, for
admins. Its installation's repositories are the "connected" repositories for
every dispatch check, and the task forms' repository picker lists them.
Without an App (and for a member) no repository is connected. The per-user
OAuth connection and the Repos tab that showed it have been removed.
