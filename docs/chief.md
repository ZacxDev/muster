# The chief

The **chief** is your fleet agent: the one agent with no task and no repository,
whose job is answering you about the state of the work. Plugin messages are
delivered to it, and it alone is offered the chief tools (see below).

What to ask it, with real example replies: [chief-cookbook.md](chief-cookbook.md).

**The chief is optional and off by default.** muster works without one: home
opens the session you opened last, and your sessions, tasks and asks all work
as usual.

## Turning the chief on or off

Each user has a switch: **Account → Chief**.

| | what you get |
|---|---|
| **Off** (the default) | No agent acts as your chief. Home (`/`) opens the session you opened last (or, with none, the first in the sidebar), and the sidebar has no chief row. Nothing is delivered to a chief: plugin messages stay queued, as they do for a user with no chief ([pending](plugins.md#delivery-to-your-chief)), a mirrored session's `chief_ask` is answered with "your owner turned their chief off; ask your owner with attention_ask" (the tool stays listed, because a session reads its tool list once, when it connects), and a task mention's ask comes from muster. |
| **On** | Home opens the chief's chat, the sidebar lists it first, and everything on this page applies. |

**Who starts with it on.** A user who never touched the switch has the chief on
exactly when they already have a chief agent (an agent with the reserved slug
`chief`/`chief-<id>`, or one labelled `chief`). A new install and a new user have
no chief agent, so they have no chief. A deployment that already runs a chief
keeps it, unchanged, with no data migration: the agent is the state that turned
it on, and it still does. Once you use the switch, your choice wins either way
(migration `0060`, `chief_preferences`).

**Turning it off** stops the chief from acting and hides it. It deletes
nothing: the agent, its sessions and its chat history stay, and turning it on
again brings them back. While it is off:

- everything that talks to the chief (plugin deliveries, `muster chief ask`, a
  session's `chief_ask`, the chief panel and its threads) treats you as having
  no chief;
- the chief agent is offered none of the chief tools, and a call to one is
  refused, so a chief that is still running cannot route, draft or dispatch;
- with the agent provisioner, its pod is stopped (Stop, not Delete). The
  stopped-agent reaper never deletes the chief. If the Stop fails, the switch
  still reads off and the chief gets no work, and the page says its pod is
  still up (turn it off again to retry). On the docker compose install, the
  page says "Off, but its container did not stop", naming the process the
  container's supervisor could not end; the supervisor keeps retrying, and
  `docker compose restart chief` ends everything in the container;
- it still cannot be deleted by accident (the delete protection below does not
  depend on the switch);
- `POST /chief/provision` refuses (409) rather than create or start it.

**Turning it on** with a chief agent starts its pod (a Start of a pod that is
already running only re-applies it). If the Start fails, the switch stays off
and the page says the chief could not be started. With no chief agent, it
creates one (the same as `POST /chief/provision`). If the create is refused, for
example because you have no OpenRouter key or Claude account, the switch stays
off and the page says what to add.

**A message sent while it is still starting waits.** A chief just turned on
runs a first turn in its chat, and its Claude Code session takes one turn at a
time. A message you send during that turn is held, not refused: the chat shows
"Still finishing its previous turn — your message is queued and will be sent as
soon as it is free" in place of "working" (the notification panel says
**queued**), and sends it as soon as the turn ends (it asks again every 3
seconds, for up to 10 minutes). The moment the agent takes it, the row goes
back to "working". Several messages waiting for the same agent are sent in the
order you sent them, from whichever page or box. Closing the page does not
cancel it: the message is still sent and the reply stored, and a page opened
while it waits shows "working…".

It is not sent, and the conversation says so in words (whether or not a page
is open; an open chat also puts the text back in the box to send again), when:

- the session is still busy after 10 minutes, or
- the chief is replaced or restarted while the message waits — a waiting
  message does not hold up a replacement or a `chief_restart`.

A restart of muster during the wait ends it, like any turn in flight. The same
applies to any agent's chat, on Kubernetes and on the Compose install, whenever
a turn is already running in that session; a message sent from the Terminal's
composer waits the same way, in the background. A prompt waiting for an answer
in the agent's terminal holds the session too, and the chat says so.

**What muster delivers on its own waits for your turn, and for your line.**
Muster also gives the chief turns nobody typed: a plugin message, the answer to
a request it routed for you, a route's hand-back, your answer to one of its
asks, a session's question, a nudge. None of them takes the chief's session
while a turn you typed is in flight, so your turn keeps its authority
(`owner_asked`) to the end. A line you typed that is waiting for the session
goes before a route's answer or hand-back that the same muster process would
deliver; with two muster replicas, one held on the other replica is not seen,
and the chief's runtime takes whichever reaches it first once it is free. Each
delivery waits and is delivered afterwards: a route answer or hand-back that
cannot be delivered yet stays owed and is offered again on the next sweep
(every 30 s; a runtime that keeps refusing is asked once per sweep, not in a
loop — once every 30 s, or as often as every 2 s while other routes keep
waking the sweep), and **every answer owed to a chat when the chief is next free goes in
one turn**, each fenced on its own (up to 20 per turn, the rest in the next).
It is written into the chat as a plain note — which the chief's Claude Code
session never reads — only as a last resort: a chief that cannot take a turn
at all (not running, no gateway), or an answer that could not be delivered for
2 hours, refusals included
([plugins.md](plugins.md#routing-your-own-request-to-a-session)).

**The last click wins.** Each user's switch changes run one at a time, each
finishing its Start or Stop before the next begins, so a quick Off then On (or
On then Off) leaves the pod in the state the switch shows.

**Where it runs.** With no [agent provisioner](provisioner.md) (the Docker
Compose install, a Helm install without agents) the chief runs **on one of your
machines** by default ([below](#on-one-of-your-machines)): each user chooses
the machine under Account → Chief. Beside an agent provisioner (Kubernetes) it
runs in its own pod, as before, unless the install sets
`MUSTER_CHIEF_RUNTIME=host`. The Compose container is an add-on
([below](#on-the-docker-compose-install)). `MUSTER_CHIEF_RUNTIME=none` offers
no chief of its own; then, with no provisioner either, the Account page says so
instead of drawing a switch that cannot work. (An install without either that
already holds a chief agent still gets the switch, to turn that chief off.)

## On the docker compose install

The **chief-container add-on** runs the chief in a container of its own, from
the `claude-code-agent` image, beside muster. It is a second Compose file,
`addons/chief-container.yml` beside `docker-compose.yml` (a release attaches it
as `chief-container.yml`). Turning it on takes three `.env` lines
([features.md](features.md#chief)): `COMPOSE_FILE=docker-compose.yml:addons/chief-container.yml`
(the add-on sets `MUSTER_CHIEF_RUNTIME=compose` itself), the connector store's
key, and a credential.

**Upgrading from the `chief` profile.** Before this add-on the container was the
`chief` profile of `docker-compose.yml`. An install that still says
`MUSTER_CHIEF_RUNTIME=compose` in `.env` keeps its chief: `install.sh` (and so
INSTALL.md's update) downloads the add-on into `addons/` and writes the
`COMPOSE_FILE` line for you, and says so. Updated by hand, muster refuses to
boot with the core file alone and names that line: save the release's
`chief-container.yml` as `addons/chief-container.yml`, add the `COMPOSE_FILE`
line, and take `chief` out of `COMPOSE_PROFILES` (it no longer names anything).
To move to a chief on one of your machines instead, see
[below](#from-a-container-to-a-machine).

**How muster runs it without the Docker socket.** muster starts no container
(the socket is root on the host). The Compose file starts the `chief` container,
and muster tells its supervisor (`ccd compose`) what to run by writing the
chief's spec into a volume the two containers share — the
[compose driver](provisioner.md#the-provisioner-seam-internalprovision). The
switch on Account → Chief writes it, Start and Stop rewrite it, and the
supervisor starts, stops or restarts the Claude Code CLI inside. **Off stops
the CLI; the container stays up and idle.** The spec holds the chief's own
credentials, and the agent's session cannot read it: the supervisor runs as
another identity than the agent, and the spec belongs to the supervisor's group.

**Its credential**, decided each time it starts:

- `MUSTER_CHIEF_CLAUDE_TOKEN` set: your Claude subscription (a `claude setup-token`
  token). It wins when both are set.
- Otherwise your OpenRouter key (`MUSTER_AGENT_OPENROUTER_KEY`), through the LLM
  proxy ([below](#the-chief-on-openrouter)). 🔴 **muster adds no budget: set a
  credit limit on the key itself**, at
  [openrouter.ai/settings/keys](https://openrouter.ai/settings/keys).
- Neither: turning it on is refused, and Account → Chief says which variables to
  set.

A change in `.env` reaches a running chief when muster restarts
(`docker compose up -d --wait`): muster re-applies its spec at boot on the new
credential, with no Off/On needed. A chief that is off stays off. If you
removed its credential and set no other, muster **stops** it at that boot (it
does not keep running on the one you deleted), and Account → Chief says what to
set.

Account → Chief says which one it runs on, whether routing work to your
sessions is on (it needs `MUSTER_SESSION_ROUTING=1`), and,
while it is on and its container is not answering, why. Off, it says so if
the stop left a process running (["Turning it off"](#turning-the-chief-on-or-off)).

**What is different from the Kubernetes chief:**

- **One chief per install, the admin's** (user 1): the container is one. Another
  user's Account page says the install's chief is the admin's.
- **Its network is not confined. The chief container can reach the internet**,
  on either credential: the subscription token's calls go to the Claude API
  directly, and on OpenRouter the model calls go through muster but the
  container's other traffic is not blocked. The container is on a network of its
  own with muster, so it cannot reach Postgres, the S3 store or the STT server.
  A Kubernetes chief's NetworkPolicy admits only public 443 and muster's connect
  port; the Compose file cannot express that.
- **No resource limits** from muster (none are set on the container).
- **amd64 only.** The `claude-code-agent` image is published for amd64 (x86_64)
  alone, so the add-on does not run on an arm64 host (a Raspberry Pi, an
  Apple-silicon Mac without emulation). muster itself runs on both.
- **No Terminal view**: muster has no exec into the container. Its output is in
  `docker compose logs chief` on the server.
- **No other agents**: `agent_dispatch` is not offered. Agent dispatch needs
  Kubernetes.
- **`muster chief replace` is refused** (409): there is one kind here.
- **No HQ server**: the published image has no `hq` binary.

**Its tools.** The chief reaches muster over the MCP server on muster's connect
port (8106 inside the stack, not published to the host). Nobody can answer a
permission prompt in its container (there is no approval gate and no terminal
muster can reach), so:

- these run **without a prompt**: `sessions_overview`, `fleet_list`,
  `fleet_find`, `focus_search`, `fleet_report`, `tasks_list`, `task_get`, `attention_list`,
  `ask_owner` and, with session routing on, `route_to_session`;
- **they are the only muster tools it is offered.** muster's MCP server lists
  the chief nothing else (not `task_comment`, `task_set_status`,
  `task_create_gated`, `reply_draft`, `agent_dispatch`, `attention_ask`,
  `connectors_list` or `muster_help`), and refuses a call to one by name. Its
  instructions name the same tools and say plainly that filing or commenting on
  a task, changing a task's status, raising or answering an ask in the
  Attention queue, dispatching an agent, drafting a plugin reply, connectors
  and HQ are not available on this install. All three (what it may run, what it is offered, what it is told) come
  from one list in muster's code;
- **the turns muster sends it name only those tools too.** A plugin message's
  turn, its session hints and a route's hand-back are rendered from the tools
  it is offered: no "draft a reply with `reply_draft`" or "raise an
  `attention_ask`". With plugins and session routing on, it is told the one
  thing it can do with a plugin message is route it to a session; without
  routing, that it cannot act on one. A mirrored session's `chief_ask` is
  refused (the chief cannot answer it) and the session is told to ask you with
  `attention_ask` instead;
- **task routing is refused beside it.** `MUSTER_TASK_ROUTING=1` with
  `MUSTER_CHIEF_RUNTIME=compose` refuses to boot: a task event asks the chief to
  decide with `agent_dispatch`, `task_forward` or `task_route_attention`, none of
  which it is offered, and nothing else would put the event in front of you;
- **every other prompt is denied at once**, not left hanging: Bash, a file edit.
  The chief is told it was denied and carries on.

⚠ **Not every tool prompts.** In its default permission mode Claude Code itself
runs some tools without asking, so they run here too, beside the nine above
(eight with session routing off)
([Claude Code: permissions](https://code.claude.com/docs/en/permissions)):
read-only tools (file reads, Grep, Glob) within its working directory
(`/data/workspace`), a built-in set of read-only Bash commands, and WebFetch to a
built-in set of documentation domains. Everything else that would ask is denied.

On Kubernetes those prompts go to the approval relay instead.

**Removing it.** Its spec holds its credential, so remove the container and its
volumes, not only the line. From the directory with your `.env`:

1. Turn it **Off** under Account → Chief.
2. Remove its containers, while `.env` still names the add-on:
   `docker compose rm -sf chief chief-init`
3. In `.env`, delete the `COMPOSE_FILE` line (or take
   `addons/chief-container.yml` out of it), and delete `MUSTER_CHIEF_RUNTIME`,
   `MUSTER_CHIEF_CLAUDE_TOKEN` and `MUSTER_CHIEF_LLM_MODEL`.
4. Delete its volumes (the spec, which holds the credential, the instructions and
   its data). muster mounts the spec, so stop the stack first:

   ```sh
   docker compose down
   docker volume rm <project>_chief-spec <project>_chief-instructions <project>_chief-data
   docker compose up -d --wait
   ```

   `<project>` is the Compose project name: the directory's name, or
   `COMPOSE_PROJECT_NAME` (`docker compose ls` shows it).

<a id="on-one-of-your-machines-preview"></a>

## On one of your machines

This is the default with no agent provisioner (`MUSTER_CHIEF_RUNTIME` unset,
or `host`; beside a provisioner, `host` turns it on). The chief runs on one of
your own machines instead of a container: Account → Chief → **Runs on** lists your
connected machines that can start it, and **Start the chief there** opens it
as a Claude Code window in that machine's `agents` tmux session, in a scratch
directory, on that machine's own Claude Code login. Choosing a machine needs
a recent sign-in ("Confirm it's you"), as approving a machine's join does.
While the chief's window is there (or still starting), choosing again, or
choosing another machine, starts nothing: close its window there first. If
that machine refused to start it (an older muster-mirror) or its window is
gone, choose another machine and the chief moves there.

**The machine you choose is the trust boundary.** The chief's tools are served
to that one window, through the machine's MCP endpoint, and each call is not
confirmed again. Anyone who can act as that machine's user can act as the
chief, across your whole fleet (route requests into your sessions, start
agents within the chief's caps, read your sessions' transcripts, control your
officers):

- any program running as that user, which can type into the chief's window or
  call the machine's MCP endpoint naming it;
- anyone holding that machine's muster token who learns the chief's Claude
  session id, from anywhere.

This is the same trust you give a machine when you approve its join, whose
card says it can act as you. Choose a machine whose user you would let run
the chief, and revoke its token if it leaks.

🔴 **The chief inherits everything that machine's user has, except its MCP
servers (which it can still reach, see below).** It runs as that user, so it has that user's command-line logins and
tokens (cloud and cluster command-line tools, package registries, a password
manager's session), environment variables, files, and Claude Code settings,
including hooks such as `SessionStart`, which run in its window as in any
other. On a workstation that is often signed in to production systems, that
means the chief is too. **Before you choose a machine, think about what its
user can reach.** A machine, or a separate user account on it, that holds only
what the chief needs is the safer choice. Account → Chief says this above the
choice.

**Its MCP servers are muster's alone.** The chief reads messages from outside
(routed plugin messages), so every tool it has is one a message could try to
talk it into using. muster-mirror therefore starts the chief's Claude Code with
`--strict-mcp-config`: the MCP servers that user configured (in user, project
or local scope, such as an admin console or a browser driver) are not loaded,
and the chief has only the `muster` server below. Not the `preview` server
either: the chief serves no web pages. The agents and officers a machine
starts are not limited this way: they get that user's MCP servers as well as
`muster`.

**This limits the chief's own tools, not everything it can reach:**

- An agent it starts on a machine loads that user's MCP servers. The chief
  cannot start one there by itself: a start on a machine always needs a
  message you typed in its chat, or your tap on an approval card that shows
  the agent's brief in full. Read the brief before you approve it. (On one of
  your own open tasks the chief can start a cluster agent with neither, but
  that agent runs in a pod, not on your machine.)
- With `-agent-spawn-skip-permissions`, the chief's own shell commands run
  without asking you, so it can read that user's MCP configuration files,
  tokens in them included, or start another Claude Code that loads them.

**Its tools come from that machine's own muster-mirror.** muster-mirror
starts the chief's Claude Code (and every agent it starts) with its own MCP
endpoint as `muster` (`--mcp-config`), so this needs `-mcp-listen` on that
machine (`MUSTER_MIRROR_MCP_LISTEN`), and nothing in Claude Code's own
configuration (registering the endpoint, [features.md](features.md#agent-ask-tool),
is for your own sessions). Without it Account → Chief does not offer the
machine ("its muster-mirror's MCP endpoint is not up (-mcp-listen) …"), and
the machine refuses to start the chief ("the chief needs this mirror's MCP
endpoint (-mcp-listen), which is not up", in its log and on Account → Chief)
rather than start it with that user's MCP servers. That refusal does not count
against `-agent-spawn-rate`, so it does not leave the chief rate limited once
the endpoint is up. The machine is offered again within a minute of its
endpoint coming up. On a tenant's tmux server
([mirroring.md](mirroring.md#starting-agents-on-a-tenants-tmux-server)) that
is the tenant mirror's endpoint, the one that serves a window there.

### Running it as Codex

Where a machine can run the chief as Codex, **Runs on** has a second choice beside the
machine: Claude Code (the default) or Codex. The machine needs the Codex CLI, signed in,
and a current `muster-mirror` with `-interactive -agent-spawn -mcp-listen` that also
sends to Codex ([`-codex-send`](mirroring.md#sending-to-codex)); without all of it the
choice is not there. Choosing the other one for a chief that already runs there closes its
window and starts it again, in a new conversation, and only while it is idle.

It is the same chief: its tools, its chat (its window's Rendered view), the messages and
questions it is given, its restart. What differs:

- 🔴 **It asks you before it acts for you.** As [every Codex session](attention.md#what-needs-your-tap)
  does, on every machine: passing a message or a task to a session or an officer, pausing or
  scheduling an officer, renaming a session, inviting one to a call, lending an officer's
  window each files a confirmation card, and nothing happens until you confirm it on your
  paired phone or with your passkey. With neither, those calls are refused. **It starts no agent
  without your approval card**, on your own task too. Reading, asking you, answering a session
  that asked it, and everything that waits for you anyway need no extra tap.
- **Only its own Codex is the chief.** On Linux the machine checks that a call comes from the
  Codex in that window, not just from something that names it.
- **Codex's own sandbox stays on**, also where your own Codex runs without one, unless that
  machine turned it off for the Codex it starts (`-agent-spawn-codex-no-sandbox`). Where your
  Codex settings leave muster unsure of it (a permission profile that can write everywhere, say),
  the chief is not started, and Account → Chief says which setting. A command that needs more waits for
  [your Allow](mirroring.md#approving-codexs-commands-from-muster).
- **Its tool servers are muster's alone**, as Claude Code's are. Codex has no switch for that, so
  muster-mirror asks it which ones it would load, turns the others off for the chief, turns
  Codex's plugins and apps off, and asks again. If another would still load, the chief is not
  started, and Account → Chief says so.

A chief in a container runs Claude Code. A side chat with it may run in Codex, billed by use
to an OpenAI key ([codex-containers.md](codex-containers.md)).

### From a container to a machine

A chief that runs in a container (a Kubernetes pod, or the Compose add-on's
container) is not moved by choosing a machine alone: Account → Chief → Runs on
says it runs in a container and offers **Move the chief there** instead, behind
the same recent sign-in. Before you confirm, it says what happens:

- its container is removed first (muster stops it and removes its pod or, on
  Compose, deletes its row, which holds its credentials, so the container can
  no longer act as the chief: remove the container itself as
  [above](#on-the-docker-compose-install) says);
- **its conversation ends there, and its chat history in muster is deleted
  with it**, as replacing the chief does;
- then muster starts the chief on the machine you chose, in a new conversation
  whose first message says who it is.

The owner never has two chiefs or none: the pod is gone before the machine is
asked to start the chief, and the chief's agent row is replaced in one step.
Refused, with nothing changed, while the chief is in the middle of a turn. If
a move is cut short (the cluster could not be reached), the chief stays where it
was; moving it again finishes from where it stopped.

### Back from a machine to a pod, and unsetting `MUSTER_CHIEF_RUNTIME`

On a Kubernetes install, `muster chief replace` (`POST /api/chief/replace`,
[below](#replacing-the-chief-on-another-kind)) replaces a chief on a machine with one in a pod:
it removes the chief's row (never through the provisioner, which has no pod to
remove), closes its window on the machine when that machine is connected, and
creates the pod chief. Its chat history is deleted, as for any replacement.

**Unsetting `MUSTER_CHIEF_RUNTIME`** (or setting `none`) on an install with an
agent provisioner, after it was `host`: the chief on the machine stops being
the chief. Nothing is sent to it, its window (if still open) has no chief
tools and is not restarted, and muster does not close it: close it yourself.
Account → Chief says so, and turning the chief on is refused rather than
stored over a chief that cannot run. Replace it (above) for a pod chief, or set
`host` again to keep it on the machine: it is then the chief again, as it was.
On an install with no provisioner, unsetting it changes nothing: `host` is
already the default there; `none` turns the chief on a machine off in the same
way.

**Talking to it.** Its chat is its window: home, its row in the sidebar and
Account → Chief (**Open the chief**) open the window's Rendered view, where
you type to it as to any of your sessions. muster delivers the rest into the
same window, typed in only while the machine reports the window idle in the
chief's conversation, and held otherwise:

- a plugin message stays queued and is typed in once the window is idle; a
  message too long for one paste (16 KiB) is cut to fit and says so
  ("[truncated, N bytes; open the message in muster]");
- a session's `chief_ask` question is typed in the same way (it still
  returns an id at once, and the session waits with `attention_wait`). While
  the chief's machine is not connected, `chief_ask` tells the session to ask
  you with `attention_ask` instead.

`muster chief ask` does not reach a chief on a machine: its door takes the
shared hook token, and that token never types into your machine. Type to the
chief in its window's Rendered view instead. Recaps, digests and other
summaries muster asks the chief for itself are not sent to a chief on a
machine either.

**Always on, as far as the machine is.** When the chief's window is gone
(closed, Claude Code exited, the machine back after a restart), muster starts
it again on the same machine, in a new window with a new conversation. It
waits about 20 seconds before deciding the window is gone, and at least a
minute after the last start, doubling with each restart in a row up to 30
minutes (a chief that stayed up 10 minutes starts the count again), so a chief
that cannot start does not loop. The machine's own `-agent-spawn-rate` still
applies. Nothing is started while the chief is off, while its machine is not
connected (Account → Chief says so), or when the machine can no longer start
it. A `/clear` in its window is followed: the new conversation is the chief.
`chief_restart` from one of your own sessions closes the chief's window and
starts it again at once (while the chief is still starting it is refused
unless `force`). A window that starts late after being replaced is closed
only while the same muster process is running and within about three minutes
of its start; after a restart of muster in between, or later than that, it is
left open. It holds no chief tools (the chief is the newer window), so close it
yourself.

What is left ([three-components.md](design/three-components.md#as-built-pr-5c)):
the chief's instructions are only its first message (no instructions file
yet). Every setting is in [configuration.md](configuration.md)
(`MUSTER_CHIEF_RUNTIME`).

## Stall nudges

With `MUSTER_CHIEF_NUDGES=1` the chief also judges your sessions that have
stalled — idle, with the last word theirs — and either nudges one on with a
labelled message quoting your own recent instruction to it, or asks you on the
Attention page and relays your answer. It ships in shadow mode: decisions are
recorded, nothing is sent. See [chief-nudges.md](chief-nudges.md).

## Which agent is the chief

Two rules, both in `internal/api/chief_agent.go`:

- The **reserved slug**: `chief` for user 1, `chief-<id>` for any other user.
  Only `POST /chief/provision` and `POST /api/chief/replace` create one.
- The **label**: everything that *talks* to the chief (the panel, recaps,
  threads, plugin delivery, `muster chief ask`) resolves it by display name
  `chief`, the lowest id winning among your agents.

Both are delete-protected: `DELETE /agents/{id}` and a task dismissal refuse
them. Replacing the chief (below) is the one path that deletes one.

Neither rule looks at the agent's **kind**. A chief can run on either kind.

## A team's chief

A team (see [design/team-sharing.md](design/team-sharing.md)) can own a chief.
Its members see it. Operators and managers can type to it, and viewers can
only read. It has one shared conversation: a member's message goes to the
chief's primary chat and to no other thread. Each turn runs as the team, after
muster re-reads the member's role. The chat shows who typed each message: a
small label with the member's display name over each typed message ("You" on
your own, `user #<id>` for an account with no display name). A personal chat
shows no labels.

🔴 **Team members have to trust each other.** This is the team trust model,
an accepted risk, and no code enforces it. A team operator or manager can steer
a team agent that has tools, a team officer included, into printing its token
or OAuth credential into the team's chat, an ask or an escalation. Every member
can read those, viewers included. The credential acts **as the team**, not as
the member who asked, and it keeps working after that member is removed from
the team. The remedy is to **rotate the agent's credentials** (its hooks
token, gateway secret and any connector or OAuth credential it holds). Do it
when a member who could steer the agent leaves, and when a credential shows up
where members can read it. A manager of the team rotates a team agent's
hooks token and gateway secret from the agent page's ⋯ menu, **Rotate
credentials** (`POST /agents/{id}/credentials/rotate`; an owner does the same
for their own agent). It runs as the team, needs a fresh sign-in, writes both
credentials in one transaction, and stores them in `agent_secrets` only. The
old token stops working at once, and a running agent is re-applied with the
new one.
Connector and OAuth credentials are rotated where they are kept.

A team's chief is provisioned, started, stopped and restarted by a manager of
the team on `/teams/{id}/chief`, as the team. It is a `claude-code` agent named
`chief-<team id>` and is Kubernetes only. It runs on the server's Claude pool
only when an admin lists the team in `MUSTER_TEAMS_ON_SERVER_POOL`; otherwise
the page says the team has no Claude account and provisioning is refused. Its
instructions tell it that its owner is a team, that several people talk to it,
and that every member reads what it prints. Its first turn says the same: it
introduces itself to the team and speaks only of the team's tasks and agents
(a person's chief is asked instead to report on the fleet). The pool's
accounts are shared with the admin, and so are their rate-limit and
auth-failure marks: a team's agent is not placed on, or failed over to, an
account the admin's agents found exhausted, and the reverse.

A member sees the team chief's one shared conversation and its earlier chats,
and the sessions list switches between them, but it has no **+ New chat**
and no **⋯** (Fresh primary, Make primary, Archive, Unarchive, Rename): the
server refuses those to every member. Opening a team agent's page is not recorded in the member's
**recently viewed**.

A team's chief starts **team-owned** `pod/claude-code` agents on the team's
tasks, or from a request, once an admin lists the team in
`MUSTER_CHIEF_DISPATCH_OWNERS` (host targets, the gateway kind and worker pools
are refused for a team). The say-so is a member's, never the chief's:

- **A typed message counts** when an operator or a manager of the team typed
  it in a browser with a **fresh sign-in** (inside the step-up window). muster
  checks the sign-in when the line is typed, re-reads the member's role when
  the chief calls, and runs the owner's lane checks. A stale sign-in still sends
  the message; it just does not count, and the start goes to an approval card.
- **A task a built-in officer filed** always starts from an approval card,
  for a person and a team alike: a line you typed (`owner_asked`) and your
  own answer on the task do not start it
  ([officers](officers-builtin.md#handing-a-task-to-the-chief-officer_task_handoff)).
- **An approval card** is answered only in muster in a browser, by an operator
  or a manager of the team with a fresh sign-in. The phone's notification
  action and the paired phone's answer route refuse it by name, and the card
  stays open. A member removed after their tap, or signed out everywhere since,
  approves nothing. A line typed into the chief's chat never settles a team's
  dispatch card: it stays open to be approved on the card.
- **A team's task is not the team's say-so.** On a person's own task, the
  task is the owner's say-so and a start needs nothing more; on a team's task
  (any member may file one, or move one there) a start with no counting typed
  message goes to an approval card, exactly as a start with no task does, and
  without a `request_key` it is refused.
- On a team's task, an Attention answer is never taken as an agent's
  instructions by itself; the chief's brief goes on an approval card instead.
- A typed message stops counting when its typer is signed out everywhere,
  disabled or has their password reset after typing it.
- A team's dispatch card's push carries **no answer buttons**: it says to open
  the card in muster in a browser. A team's card has no "Change repo" yet.

Every start's `task.chief_dispatch` audit row is the team's and names the
person (`requested_by_user`), and its push reads "<name> asked <team>'s chief
to start <agent> on task #N".

🔴 **A team agent's terminal holds the team's Claude token.** An operator or a
manager of the team, with a fresh sign-in, can open a team agent's terminal: a
shell in a pod that holds the team's credentials, on the server pool the shared
Claude account's token. Anyone who opens it can read them. This is accepted
under the same trust model; rotate the agent's credentials when a member who
could open it leaves. An open terminal closes when its member is removed from
the team, made a viewer, disabled or signed out.
A start or a restart the team could not run (the team dropped from the pool, the
`claude-code` kind off) is refused before anything is stopped, and the page
hides Start and Restart and says why. A manager also starts, stops and
deletes the team's other agents (never the chief) from the agent's page;
operators and viewers cannot.

## The chief on each kind

| | `gateway` | `claude-code` |
|---|---|---|
| Standing instructions | `AGENTS.md` in its workspace (`agentspec.ChiefInstructions`) | the Claude Code CLI's managed-policy memory file, `/etc/claude-code/CLAUDE.md` (`agentspec.ChiefInstructionsClaudeCode`) |
| How it reaches muster's tools | native function tools on each turn, plus the in-pod `muster` CLI | muster's MCP server only, as `mcp__muster__<tool>`; the image has no `muster` CLI |
| The subsystem store (cairn) | when `MUSTER_AGENT_CAIRN_URL`/`_TOKEN` are set | never: the client is not in the image and the network policy cannot reach a store. A configured store is skipped with a log line. |
| Needs | an OpenRouter key | a Claude account, and `MUSTER_AGENT_CONNECT_URL` (no MCP server without it; the build refuses) |

The managed-policy path is documented in
[Claude Code's memory docs](https://code.claude.com/docs/en/memory) and was
checked against the pinned CLI. It is outside the agent's `/data` volume, so it
never shadows a `CLAUDE.md` in the agent's workspace. The file is rebuilt from
the spec on every apply, and a running pod picks it up at its next start, the
same as the gateway kind's `AGENTS.md`.

A `claude-code` **worker** gets no standing instructions: the worker prose
describes the in-pod CLI and the autosave log, and that image has neither.

### route_many

`route_many {subjects, text, owner_asked: true, deadline_minutes?}` sends **one**
request you typed in the chief's chat to up to 50 mirrored Claude Code sessions.
Each target is `route_to_session`'s text route, made under the same
`owner_asked` check. The check runs once for the call, and a turn you did not
type routes nothing. A session that cannot take it now (offline, a window muster
started for the chief, a session no window shows, a repeat) is **refused in the
call's own result**, with the same reason codes as `route_to_session`. An agent
the chief dispatched is refused here too, since its answer could not come back
for the digest; `route_to_session`'s text forwards your request to it alone. A
dispatched agent or an opencode session is never a route target, so it is
**skipped** (listed in `skipped`), not routed.

The answers do **not** come back one by one. Each answer is recorded and owed,
and no answer starts a turn of the chief's. When every session has answered, or
at the deadline (default 60 minutes, 10 to 240), whichever is first, the chief
gets **one digest turn** in the chat you asked in. The digest has one entry per
session: its answer as it wrote it, cut at 1,500 characters and in a fenced
block of its own under its own nonce, so one answer cannot pass for another's;
or `no reply (<why>)`. A session refused in the call's result is not in it. The
digest is capped at 64 KiB, like a turn of route answers; sessions past the cap
are named, marked cut. Like every route answer, the digest waits while your own
turn runs.

The batch is digested only once `route_many` has made every route of the call
(it **seals** the batch with its size), so a session that ends early never
starts a digest of part of it. It is owed while any of its sessions' answers is,
it is delivered under the chief's own claims, so a digest is delivered once, and
a sweep reads each batch once. A chief that cannot be read for a moment keeps the
digest owed. A chief that can take no turn gets it as a note in the chat.

**Reconciling sessions with tasks.** The claude-code chief is taught one flow:

1. `fleet_list {active_within_hours}`, reading each session's declared tasks
   ([focus.md](focus.md#a-sessions-tasks));
2. one `route_many` to the mirrored Claude Code sessions whose rows show no
   tasks and no untracked line, with a fixed request: record your task with
   `track_task` and reply with the key, or `none` and one line;
3. compare the keys with a compact read of the open tasks.

It never matches a session to a task by its focus title or a keyword search.
A fan-out this size belongs in a [side chat](#primary-and-side-chats), so it stays
out of your primary chat.

### The chief tools over MCP

The chief is offered these tools, and no other agent is:

| tool | needs |
|---|---|
| `task_create_gated`, `reply_draft`, `plugin_message_settle` | plugins on |
| `fleet_list`, `focus_search`, `fleet_find` ([which session is on a repo, pull request, branch or task](#finding-the-session-on-a-repo-pull-request-branch-or-task)), `sessions_overview`, `fleet_report` | session focus |
| `route_to_session` (an idea you typed in its chat: [plugins.md](plugins.md#routing-your-own-request-to-a-session); one of your tasks: [plugins.md](plugins.md#routing-a-task-to-a-session); or a plugin message) | session routing (a plugin message also needs plugins) |
| `route_many` (one request you typed to several sessions, answered in [one digest](#route_many)); Claude Code chief only, not the Compose chief | session routing |
| `call_invite` (pull one of your sessions into the HQ call the chief is in: [below](#pulling-a-session-into-a-call)); Claude Code chief only, not the Compose chief | session routing and the connector store (your `hq` connector checks the invite) |
| `attention_list` | the attention queue |
| `answer_session_question` | the attention queue: a mirrored session's [`chief_ask`](attention.md#asking-the-chief) |
| `ask_owner` (a question card in its chat: you tap an answer) | the attention queue |
| `task_route_attention`, `task_forward` | task routing (`MUSTER_TASK_ROUTING`) |
| `agent_dispatch` | task routing, and you opted in (`MUSTER_CHIEF_DISPATCH_OWNERS`) |
| `repos_list` (read-only: your connected GitHub repositories, [below](#which-repository)) | the same as `agent_dispatch` |
| `chief_slots_card` (raises [the card of the agents holding its slots](attention.md#the-chiefs-slots-card), each with your Stop; it stops nothing) | the same as `agent_dispatch`, and the attention queue |
| `chief_officers_list`, `chief_officer_read`, `chief_officer_message`, `chief_officer_control`, `chief_officer_schedule`, `chief_officer_confirm_card` ([your officers](#your-officers)): its owner's own officers only; a person's chief only, not a team's or the Compose chief | officers (a database) |

The other way round, the chief is the one agent **not** offered
`connector_request`, `connector_status`, `browser_flow_request` or
`browser_flow_status`: its connectors are the standing grants you give it
(`connectors_list` shows them), and it does not ask for browser flows.

The chief has the [page tools](pages.md#the-agents-tools) every agent has,
with wider reads. Its `page_list` and `page_get` reach every page you can
read: your own, whoever made it (you, or any of your agents, officers or
sessions), and your teams' pages. Each one says `made_by` and whether it is
the chief's own (`yours`). It can still change, share or read responses only
on pages it made. Nothing else the chief does reads a team's rows.

On the docker compose install the chief is offered far less: only the tools
it can run there, the ones pre-allowed in its container ([its
tools](#on-the-docker-compose-install)).

When the chief needs you to choose something, it asks with `ask_owner`: the
question appears in its chat as a card with a button per option and an
"Other" box for your own answer (with the [microphone](dictation.md) when
dictation is on). Tap one (or send Other) and that is sent as your next message; the card then shows your answer, and still does after a
reload. Asking ends the chief's turn.

The card is also an ordinary [attention ask](attention.md) raised by the chief,
so it is on your Attention view and your phone too, and you can answer it
there. That answer is recorded with where you gave it (your browser or your
phone, [attention.md](attention.md#answering)) and delivered to the chief as a
turn, in the chat session it asked in, and the card in the chat shows it. Only
you answer it, in muster or on your phone: a mirrored session's
`attention_answer` cannot. A message you type to the chief answers one open
card, the oldest; a second card asked in the same turn stays open for its own
answer (the chat draws it as a plain line). A card that expired unanswered is
still answered in the chat by your next message, as before. If the attention
queue refuses the card (its cap of open asks), the chief still asks: the card is
drawn from the chat alone.

Closing or reloading the page never stops a turn the chief is running. Open
the chat again while it runs and it shows "working…"; the reply appears, and
"working…" goes, once the turn has finished and its reply is stored.

`agent_dispatch` starts an agent where you say: its `target` is **required
and has no default**. It is a pod, `pod/claude-code` or `pod/gateway`, or a
window on one of your hosts, `host/<host>/claude`, `host/<host>/codex` or
`host/<host>/opencode` (mirrored dispatch, below). The chief maps your words to it: "with Claude", or any Claude model, is `pod/claude-code`; any
other model you name is `pod/gateway` with that model: the chief gives its
OpenRouter model id or name, and muster resolves it to the id
([checked against the catalogue](provisioner.md#models-are-checked-before-a-pod-starts)).
A Claude model you name (`opus`, `sonnet`, `haiku`, or `claude-opus-5-5`) is
pinned on that agent's pod only (its Claude Code session runs on it); with none,
a `pod/claude-code` agent runs its account's default model, as before. Any other
model on `pod/claude-code` is refused.

**When you name no model, muster asks you on a card it builds.** The chief calls
`agent_dispatch` with no target (and a request key), and muster raises one card
with the models this deployment offers, in this order: each model of
`MUSTER_CHIEF_DISPATCH_MODELS` (on `pod/gateway`, OpenRouter), **Claude Opus
5.5 (Claude pool)** (`pod/claude-code` on the pool's accounts, pinned to
`claude-opus-5-5`), and **another OpenRouter model (type its id)**. Each is
offered only while its kind can start. The chief cannot add or change an option.
Your answer binds: the chief must start exactly the target and model you chose
or typed. A card raised in a message you typed is your go-ahead too; one raised
in any other turn is followed by the approval card, as any start you did not
type is. A team's chief starts Claude Code only, so it names that target.

**Mirrored dispatch.** Say "mirrored" and the agent starts in a new window of
the tmux session `agents` on one of your hosts, in a fresh git worktree, running
Claude Code, Codex or opencode. By default the host starts Claude Code in its
**normal permission mode**, so its asks reach you on muster; a host that opts
in with `-agent-spawn-skip-permissions` starts it **without permission
prompts**, so it runs its tools without asking you
([mirroring.md](mirroring.md#permission-prompts-in-a-spawned-agent)). Either
way, an owner-authority call from a host that starts agents is a confirmation
card on your phone
([mirroring.md](mirroring.md#a-machine-that-starts-agents-is-step-up-gated)). A
spawn without prompts passes Claude Code its bypass-mode consent for that process
alone, so it does not stop at the one-time "Bypass Permissions mode" screen,
and your own Claude Code settings are not changed. The dispatch follows its
window by tmux window id: while the window is open the agent card stays live,
reading **Waiting at a prompt** if Claude Code has not started its first turn
yet, and the dispatch ends only once that window is gone. "Mirrored on <host> with Claude" is `host/<host>/claude`; "with Codex" is
`host/<host>/codex`, which runs the model your own Codex settings name; "mirrored on
<host> with opencode on <model>" is `host/<host>/opencode`, whose `model` is
required: an OpenRouter id, which the host checks against its own opencode's
models. Name no host and muster asks you with a card listing the hosts that can
start one now (and, for a bare "mirrored", then which model: Claude Code, Codex where
the host has it, and on a host that offers opencode the models of `MUSTER_CHIEF_DISPATCH_MODELS` or
another OpenRouter id you type, [configuration](configuration.md)). Tap it on the
Attention view or your phone and the chief completes the start with exactly what
you tapped; type the answer in the chat instead and it starts from your typed
turn. A host starts nothing unless its muster-mirror has `-agent-spawn` and the
repository is on its own `-agent-spawn-repos` list
([mirroring.md](mirroring.md#starting-agents-for-the-chief--agent-spawn)); an
opencode start also needs that host's `-opencode-send` and an opencode token
([sending to opencode](mirroring.md#sending-to-opencode)), `opencode` on its
tmux server's `PATH`, and an absolute path to its own muster-mirror binary (the
launcher). Mirrored dispatch is
part of `agent_dispatch`, so only the Kubernetes chief has it: the docker
compose install's chief starts no agent, on a host or in a pod
([above](#on-the-docker-compose-install)). It never starts a cluster agent
instead. There is no Stop button: close the window
on the host, or end its record with `agent_destroy {host_dispatch: N}` from one
of your sessions.

Each agent the chief starts is drawn in its chat as a card: the agent's name,
where it runs, its repository and task, and its state — starting, working,
waiting, done or error — which follows the agent while the chat is open. Tap it
to open the agent. A refused start is one line saying why. The retired name `task_dispatch` answers *"task_dispatch is
replaced by agent_dispatch, which needs a target: ask your owner where to run
it"*.

It starts on one of your tasks (`task_id`), or **with no task**, from a
prompt alone. A dispatch with no task needs `owner_asked: true` — muster checks
that the turn the chief is in is a message you typed in its chat, **with a
sign-in from the step-up window**
([sending-and-step-up.md](sending-and-step-up.md#step-up-confirm-its-you); a
message typed on an older sign-in still reaches the chief, but starts no agent
on its own word) — or your tap on an
[approval card](#approving-a-start-by-tap), which in the browser also needs a
fresh sign-in, and a
`request_key` the chief mints for that request and reuses on any retry of it:
a retry with the same key answers with the first start (`replayed`), and the
same key with anything changed is refused. `owner_asked: true` is always
checked, on any task, so a plugin message or a task event can never start an
agent with no task, nor get its text taken as your wishes. `worker_pool`
creates a claude-code [machine-job worker](jobs.md) (no task), holding one of
the chief's live slots for as long as it runs.

**Caps.** The chief's starts are capped per owner at 10 live and 20 a day, and
its answers carry the budget (`budget`: `live`, `live_cap`, `today`,
`daily_cap`). A start on a task a **built-in officer filed** is not counted
there: it counts in the [officer lane](officers-builtin.md#the-officer-lane-its-own-caps)
(2 live and 5 a day by default, `MUSTER_OFFICER_DISPATCH_LIVE` /
`_PER_DAY`), so your own starts never stall an officer's approved task, and an
officer's never spend yours. Such a task still starts only from your Approve
on its card, and the refusal of a full lane names which cap is full and when
it frees. On an officer's task the chief's `task_route_attention` offers a
dispatch on the officer lane's budget, not its own.

**You do not manage the slots.** Idle agents
[go to sleep](provisioner.md#sleeping-agents) and free theirs. When a start
finds every slot taken, muster puts the longest-idle agent to sleep and the
start goes ahead. Only when every agent is really working does the start
**wait**: it is kept, and made by itself as soon as one of them finishes, with
every check made again. Your say-so is the one you gave: the message you typed
when you asked for it, for that start only, unless you have signed out
everywhere since. It never releases a task the chief filed gated: that start
does not wait, and takes your word again. A start that waited 4 hours since it
was last asked for is dropped. The chief is told in its chat either way.

What waits is on your chief's page and on the card below, each with **Cancel**.
Or tell your chief you no longer want it: it takes back a start of its own with
`chief_slots_card {"withdraw": {"task_id": …}}` (or `request_key`).

While something waits, one card on your
[Asks](attention.md#the-chiefs-slots-card) says so, once: **All your agents are
busy**. It asks nothing of you. If you want room now, each agent on it has a
**Stop**, which keeps its chat and its task. The card goes away by itself. The
chief cannot stop an agent, and `chief_slots_card` answers it with what is free
instead of showing you a card.

Starts from the other doors (a mirrored session's `dispatch_request` and
`dispatch_approve`, a task's **Start an agent**, a succession, an update) make
room the same way, but do not wait: they say every agent is working, and to try
again. So does a start in the [officer lane](officers-builtin.md#the-officer-lane-its-own-caps).

A claude-code agent runs on an account from your Claude account pool and has
no per-agent model; `model` is taken only by `pod/gateway`, and it is
[checked against the model catalogue](provisioner.md#models-are-checked-before-a-pod-starts)
before anything is reserved: a display name that matches one model is resolved
to its id, and anything else is refused with up to five of the closest ids in
`model_suggestions` (a tool error on both transports, MCP included), so the chief asks you which you meant. It works in the
task's repository (or the `repo` the chief passes, one of your connected
repositories; `base` picks the branch): its session starts inside a checkout,
so the repository's `CLAUDE.md` and project skills load. Its optional `prompt`
(at most 8 KiB) opens the agent's first message, fenced as relayed by the
chief, before the task's text and muster's rules (which come last and win).
With `owner_asked: true` it is the chief's relay of the message you typed.
Without it (only on a task), it is accepted **only** as your own words:
verbatim, your answer to an attention ask about that same task ("start a
Claude Code agent and have it open with skill X") — given on `/asks`, or
through one of your mirrored sessions' `attention_answer` (operator decision
"Just remove the filter": a session fed outside text could therefore write a
dispatched agent's prompt — the accepted risk is spelled out in
[attention.md](attention.md#mirrored-claude-code-sessions)). A prompt from an
MCP answer says so: the agent's first message names it as your answer given
over MCP from `<host>`/`<session>`, and the audit row records
`instructions_via` / `instructions_from`. Anything else is refused, and the
chief is told to ask you with `task_route_attention`. The `task.chief_dispatch`
audit row records the kind, the target, the `model` (and `model_input` when it
was resolved from a name), the prompt (`instructions`), the ask it
came from (and, for an MCP answer, where), and any `request_key`. No muster
page reads that row back yet: query it
(`SELECT detail FROM audit_log WHERE action = 'task.chief_dispatch' AND object = 'note:<task id>'`;
a start with no task has the object `dispatch:<32 hex>`).
What the agent was told is also its first message, on its transcript. Guards: [plugins.md](plugins.md#agent_dispatch-the-guards).

### Which repository

A mirrored session's repo chip is its checkout **folder's** name, and a folder
can be named unlike its repository (a clone of `example-org/real-name` into a
folder called `checkout-x`). So every session the chief reads — `focus_search`,
`sessions_overview`, `session_context` and the header of a line you send from a
session's view — carries both: `repo`, the folder, and `github_repo`, the
`owner/name` its checkout's `remote.origin.url` names, as the session's host
reports it (read from the repository's own git config, the same URL rule a
spawn matches its clone by; `""` for a remote that is not GitHub's, or none).
The chief dispatches with `github_repo`, and a succession of a window you
opened takes it too. It is the host's word, so muster still checks it is one of
your connected repositories before anything starts.

`repos_list {query?}` lists your connected repositories as `owner/name` — the
only ones `agent_dispatch` starts in — keeping those whose name contains
`query` (any case). And a refusal of a repository that is not connected names up
to five that it may be: the `github_repo` of a session whose folder is the name
sent, and connected repositories whose name contains it or is contained in it.
The chief is told they are data, to ask you about, not a choice made for it.

### Asks in the chief's chat

Every ask the chief raises is a card in its chat, under the call that raised
it, and you answer it there without leaving the page: a call invite's approval
(`call_invite`), a "Task #N needs you" card (`task_route_attention`, with its
`agent_dispatch` and Release options), a question that proposes a route, a
chief proposal, a routing rule's card, a page share's card, a held start's
approval or choice card (`agent_dispatch`), the slots card and its Stops, and
its plain questions (`ask_owner`, `attention_ask`). A card with more to it than
fits (a proposal, a brief, a page) shows its question's first line and its
buttons, with **Details** to the ask's own page, where it is shown whole.

**One answer path.** Every one of these cards posts to the ask's own answer
route, the one the Asks page and the ask's page post to, with every check it
has: your own ask, still open, what the answer starts (a proposal accepted
only by a tap, a release, a hold), and the fresh sign-in a start approval
needs. On a stale sign-in the card asks **Confirm it's you** first, in the
page's own dialog, and sends your answer once you confirm. The chief's plain
`ask_owner` question keeps its own card: in the chat it was asked in, your tap
is sent as your next message, as before. A card whose answer starts something
(a held start, a proposal, a rule, a page share, a proposed route) is never
answered by a chat message: a line naming it settles nothing, and a held start
whose call is older than the newest 32 the chat draws cards for is drawn at the
end of the chat instead, still answered through the route.

**A team's chief.** In a team chief's chat its cards are drawn for every
member of the team: an operator or a manager answers them there, a viewer
reads them, as on the Asks page.

**A chat shows its own asks, and no others.** A card is drawn in the chat whose
call raised it: under that call, or at the end of that chat while it is open and
no call drawn there draws it (the turn is still running, or the call has
scrolled out of what the chat draws). An ask from anywhere else is not drawn in
it, in the primary as in a side chat: one from another chat (open, archived or
an earlier primary), one asked in no chat (muster's own task triage, a plugin
message, an officer's hand-off, a task's card), and the slots card when another
chat or an automatic start raised it. Those wait on the [Asks](attention.md)
page and count in its badge, and send the notification they always sent
([what is not pushed](push.md#what-is-not-pushed)). The one exception is an ask the chief names in a reply
([the marker](attention.md#asks-the-chief-names)): it is drawn there. Answered in
either place, an ask closes in both, and a second answer, from a card drawn
before the first, is refused.
([Why](decisions.md#a-chief-chat-shows-its-own-asks).)

**Whose chat an ask is.** The chat of the session that asked, whatever else is
running: a side chat's session asks in its own chat also when it works on in the
background or you type in its Terminal. The chief's original session, which
several older chats can share, asks in the chat whose message it is working on;
between messages it asks in no chat, so the ask waits on the Asks page and your
answer goes to the primary chat. The notification opens, and the answer reaches,
the same chat the card is drawn in. (A `ccd` older than muster does not say which
session asks: its ask goes to the chat whose turn began last.)

**A session the chief names in a question.** The chief names a session in an
ask the way it does in a reply, `[[session:<id>]]`, and the card draws it as
the session, never as the marker: in the card's text a link that opens it
(its status in words), in the card's title — itself the link to the ask — its
name. A marker for a session that is not one of yours draws "a session".

**Your answer is not drawn as your message.** muster hands your answer to the
chief as a message of its own ("your owner answered attention #N", with the
question and the answer fenced). The chief reads it; the chat does not draw it
as a bubble of yours — the card already shows your answer.

**A message that did not go through.** When the chief's session never
reported taking your message — it was still starting, or busy in all of its
sessions — the chat says so in words, not as the runtime's error. **Retry**
(which sends the same message again) is offered only when the message
provably did not run: the session was not ready, or your message was still
sitting unsent in its input and muster took it back out, so the next message
— a Retry or a different one — goes in alone. muster takes out only the exact
text it put there, and only while the session's input shows it and nothing
else is happening (no dialog, no turn begun). When the session's input already
holds text muster did not put there (someone typing in its terminal), muster
types nothing beside it and says so; Retry once it is empty. When the session had taken the
message without reporting it in time, muster waits a moment more and, if it
reports it, that turn is your message's as usual. When muster cannot tell
whether it ran, the chat says it may still have run and offers no Retry
(sending it again could, say, start a second agent): look for the chief's
reply first. The failed-turn notice above the chat says the same in words,
from the failure's kind as muster stored it (a failure recorded before that
was stored reads "The agent's last turn failed."), and clears itself once a
later turn of the chief's answers. The first message of a new chat also
takes "No messages yet" away at once.

**A chat's first message waits for its tools.** A Claude Code session is at
its prompt before it has connected to muster, and it fixes the tools a message
has when the message is sent: one sent at once ran with none of muster's tools
and was answered that they were missing. So `ccd` holds a message until the
session has them. It names every start of a session's CLI, muster notes when it
has answered that start's tool list, and `ccd` asks for it
(`GET /mcp/ready`) and gives the CLI one second more to take the list in. A
new or restarted chat's first message goes in about 1 to 1.5 seconds later than
it used to; every later one at once. This holds for every session `ccd` runs
with muster's tools: the chief's chats, an officer's, a dispatched agent's. If
the tools are not there within 30 seconds nothing is sent: the chat says the
agent could not connect to muster and offers **Retry**. An agent's first message,
a [job](jobs.md), a plugin's message and your answer to an ask are sent again by
muster itself, the first two for up to three minutes. `ccd` restarts a session
that muster is up for but that never connected, so the next try finds it
connected. A session in which muster's server was turned off (`/mcp disable
muster` in its Terminal) is not waited for. (An
[OpenRouter chat](#openrouter-sessions-on-opencode) has waited for its tools
the same way from the start: opencode reports its own connection.) With a
muster older than `ccd`, which cannot say, messages go in as before.

**While the chief is still waiting.** A turn's rows, the call that raised an
ask among them, are stored when the turn ends, so a question the chief asks
and then waits on would have no call to be drawn under. Every question the
chief asks in a chat (`ask_owner` and `attention_ask` alike) names that chat,
and the chat draws the ones filed since its newest stored reply at its end,
just above "working…", re-read whenever one of your asks changes. That is
decided by what the chat has stored, not by whether a turn is still counted
as running: a turn's "working…" ends a moment before its rows are stored, and
a chief that asks in the middle of its turn and goes on working (a chief on
the gateway route) has its whole turn written in that moment, so the card
stays at the end until then. Once the turn's rows are stored, its calls draw
them and they leave the end: one card per ask throughout. A card the chief's
call raised — a held start or its approval (`agent_dispatch`), a call invite,
a proposal (succession, ending a session, a routing rule), a page share, a
task's card (`task_route_attention`), or a question (`ask_owner`,
`attention_ask`) — whose call does not draw it (a gateway-route chief's
results are stored empty, so they name no card) stays at the end of the chat
that asked while it is open,
the same card its call would draw (its answer, and its "Confirm it's you",
go through the ask's own answer route), and leaves once it is answered. A
chief whose result names the card has it under its call only. The slots card
is kept the same way in the chat whose call had it raised; a host step-up
confirmation is drawn under the call whose result names it. A stored `ask_owner`
call whose arguments carry a field the tool does not take (an opencode
runtime records what its model wrote; its client sends the tool only the
fields it declares) is still drawn as its question card.

**Opening a notification.** The notification of a question a chief chat
asked opens that chat, scrolled to its card (wherever the chat draws it: at
its call, or at its end), on the phone and the desktop alike. When
the card cannot be placed there (the chat is gone), it opens the ask's page,
as every other ask's notification does (a dispatched agent's, a mirrored
session's).

### Your answer counts as your say-so

When you type "dispatch an agent for it, but ask me what you need first", the
chief asks, you answer, and your answer is your say-so: the chief starts the
agent in the turn your answer starts, and does not ask you to type a
confirmation. muster checks, for `agent_dispatch`, its gate release and a host
dispatch (`owner_asked: true`):

- the chief's running turn is the delivery of your answer to its question;
- the chief asked that question in this chat, during a turn that itself
  counted: your typed message (checked as above, fresh sign-in included), or
  an earlier answer of the same chain;
- you answered it yourself (on a team's chief: the member who typed the
  message the chain starts from, still an operator and not signed out since),
  from a signed-in browser whose sign-in was inside the step-up window, as an
  approval card's answer must be; an answer from a phone's notification, a
  session's `attention_answer` or an API token does not count;
- nothing else is running for the chief, as for a typed turn.

On a stale sign-in, the card of a question whose answer would count (and its
page, and its row on the Asks page) asks **Confirm it's you** first; once you
confirm, your answer is recorded and counts. Every other question stays one
tap, with no prompt, and on a fresh sign-in nothing changes. A phone's
notification or another session can still answer such a question; that
answer just does not count.

What a chained start records names both: the task's comment, the push, and the
start's audit row (`owner_answer_ask`, `owner_answer`) give the ask whose answer
started it and that answer, beside your typed message it followed from.

A question the chief asks while handling a plugin, mail or routed message never
counts, nor does your answer to it, so an outside sender cannot start an agent
through you by getting the chief to ask you something.

### Approving a start by tap

A start needs your say-so: a message you typed in the chief's chat, or your
answer chained from one ([above](#your-answer-counts-as-your-say-so))
(`owner_asked: true`, checked), or — on a task, for a pod — the prompt being
verbatim your answer to an ask about it. When the chief calls `agent_dispatch`
**outside** a turn you typed (for example after you answered its question on
the Attention view or your phone: muster delivers that answer as a turn you did
not type) with a `request_key`, it is no longer just refused. muster puts an
**approval card** in front of you instead, and starts nothing:

- the card shows exactly what would start: where (the pod kind, or
  `host/<host>/<runtime>` and the model), the repository, the base branch, the
  task with **its text**, and the chief's brief **whole** — a brief too long for
  the card is refused, never cut, because the brief is what the agent is told.
  The task's text is shown as far as it fits (at most 1500 characters); when it is
  cut, the card says so, and to read the whole task on its page before you
  approve;
- its first line says the chief asked in a turn muster **could not confirm
  you typed** — not that you did not type it: a message you typed whose turn
  muster could not confirm (the chief's session never confirmed taking the
  text) raises this card too;
- it says what the chief was handling when it asked: a plugin's message (the
  plugin and its sender), a task event, your answer to one of its questions
  (from your phone's notification, when that is where you answered; an answer
  given in the browser — on the Attention view or on the card in the chief's
  chat — is not placed, since muster records the two alike), or "a turn muster
  could not confirm you typed" when muster cannot tell;
- its notification only opens the card: it has no answer buttons, because a
  lock screen cannot show the brief. Answers from the phone's notification
  actions are refused. Tap the card itself, in muster or in the phone app.
  **The one exception is a task a built-in officer filed**: its approval card's
  notification on the paired phone carries **Approve and start** and **Don't
  start**, each confirmed with the phone's step-up key, and its expanded body
  names the task, where it runs, the repository and the brief's first line
  ([officers](officers-builtin.md#handing-a-task-to-the-chief-officer_task_handoff));
- its buttons are **Approve and start**, **Change repo** (when the repository
  is the chief's to choose, not one its task names: it opens the repository
  picker below, and the agent starts in the one you pick) and **Don't start**; when the chief left
  the repository blank (or `?`), the buttons are your connected repositories
  instead, the one the session you are looking at, or the target host's
  windows, work in first — or type any other `owner/name`;
- on a host target with a blank host or model, the host and model cards come
  first and the approval card last.

Tap it in muster or on your phone, and the chief completes the start by calling
again with the same `request_key` and the same arguments (and the repository you
picked). muster decides from what it stored, never from what the chief says
about your answer: the answer must come from your browser or phone — a mirrored
session's `attention_answer` cannot answer the card; every other argument,
the brief included, must be exactly what the card showed; a picked repository is
checked as connected like any other; and one approval starts at most one agent,
even if that start is refused and retried. **Don't start** refuses it. A start
that already exists answers as it always did (the same `request_key` replays it;
a task already started says so) — a retry never raises a second card. A card
never releases a gate: a gated task still needs your typed turn or the board.
A chief turn you did not type raises at most one open approval card (once you
answer or it is withdrawn, the turn may ask again), and at most six are raised in
an hour — the repository picker a **Change repo** tap opens is the same request
and is not counted again; past either, the chief is told why and nothing is
asked. What the card says started the turn is recorded when the turn begins, by
the door that starts it, so it is always the turn the chief is in.

**What you approve is the start the card showed.** The agent is given the task's text
as well as the brief, so an approval holds only for the task as it was when the card was
raised: its title and its whole text (the part the card had no room for included), and
where the agent runs: the repository and, in the cloud, the branch and model, whether
the chief's call or the task names them. If any of those would differ, **nothing
starts**, and a new card shows the start as it is now; only your answer to that one
counts. This is checked when you tap, and again at the moment of the start. A change
found as you tap the card in muster sends no second notification: you are looking at it.
One made after you approved does, once, and so does one found as you approve from your
phone's notification; that card says first that the work did not start. A new status, label or comment
changes nothing. When no card could settle it (the task now names another repository
than the chief's call, say) the chief is told to ask you again.

The task's text stays on your card: the chief that asked is given your answer and its own
question without it. An agent can still read the task again while it works, so an edit
made after the start reaches it.

**A card expires with its hold.** A dispatch card (a host, model, repository,
clone or approval card) can be answered for **24 hours**. When its hold lapses
unanswered, muster withdraws the card — it leaves your Attention list and your
devices — and writes a note in the chief's chat (`[muster] your dispatch card
<id> (request_key "<key>") expired unanswered … nothing was started`). A tap
that reaches a card whose hold has just lapsed records nothing: it answers
*"This request expired; ask your chief again."*, and nothing starts. (Before,
the hold lapsed after 15 minutes while its card stayed open, so a later tap
approved nothing.) `dispatch_request` holds from your own sessions still lapse
after 15 minutes: no card waits on them.

When the card was about a task **assigned** to you and you had not answered it, the task
is not lost with it: it comes back, with no second notification, as
[a card that stays](attention.md#a-tasks-card-stays) until the task is dealt with, and the
chief's note tells it not to ask again itself. A late tap then reads *"This request
expired, so nothing was started. Its task comes back as a new card in a moment."* A task
that does not come back (you once dismissed its card, say) is not promised: the chief's note
then says to ask you again, and a late tap reads as above.

**Which clone a host start uses.** When the target host has **several clones**
of the repository under its roots, muster asks the host for its own list of
them first, each marked when one of the host's listed windows — your own
sessions, not agents muster started — works in it (a worktree counts as its
clone). The one clone your live sessions work in is used, and the approval card
names it (`Clone: <path>`). When none of them is, or more than one is, the card
offers the host's clones as its buttons instead (yours first, marked *(your live
sessions work here)*), with **Don't start** — in a turn you typed too, where it
is the one card you see. The chief completes the start with `clone` set to the
one you tapped; the clone is bound like a picked repository, so a call naming
another is refused. The host takes the clone only if it is one of its own clones
under its roots (`bad_clone` otherwise), and an older host that cannot list its
clones is sent none and refuses several, as before (`no_repo`). The clone is
decided **once per request**: muster asks the host on the chief's first call
and keeps the answer with the held card and the start, so a retry, your
approval's completion or a replay never asks again — a host that has since
gone quiet, or a session that moved, cannot change where an approved request
starts, nor start it twice.

The agent's first message carries the chief's brief, marked as one **you
approved on a card** (not one you typed), in place of the "relayed from a message
your owner typed" preface. That is why the card shows the brief whole: without
your typed turn, an agent's instructions must be words you saw — before, the only
way was your own short answer, verbatim, in place of the chief's brief. The
audit row (`task.chief_dispatch`) names the hold it consumed (`detail.held`) and
the card you approved (`detail.approved_on_card`). Your typed turn still starts
everything exactly as before, with no card.

**Every agent the chief starts reports back.** When it finishes, fails or goes
quiet ([outcomes](provisioner.md#how-an-agents-work-ends)), you get one push,
and muster writes a note in the chief's chat — `[muster] Agent <name> … that
you started with agent_dispatch FAILED: <reason>. … offer to start it again …`
— so the chief can tell you, and offer to start it again with the cause fixed.
The note costs the chief no turn: it reads it on its next one.

`tasks_list` and its siblings are offered to every agent. The chief's
`tasks_list` covers your whole board, where a worker's covers only its own
tasks. That scope, like the chief-only filter, is decided by the chief
predicate, never by the kind.

### An answer that approves a route

When the chief wants to send **one** text to **one** of your mirrored sessions
and asks you first, it calls `ask_owner` with `proposes` (the session and the
exact text, at most 2000 characters) and no options. muster checks first that
session routing is on and that the session can take a routed request now, and
refuses the question otherwise.

The card opens with **muster's own block**, above the chief's question, drawn
open on the Asks queue and on the ask page. It names the session three ways:
its name (which the chief can change with `session_rename`), the place its
host reports (`tmux <session>:<index> @ <host>`, the tmux window index, which the chief cannot set), and
its id. Then comes the text, word for word. That block is built by muster from
the stored proposal, outside the question's formatting, so nothing the chief
writes can draw one. The card's two buttons are muster's too: **Send this
text** and **Don't send**. Its notification carries no answer buttons, and any
other place that shows the card (the morning report, for one) links to it
instead of offering the buttons.

When you choose **Send this text** on the card, **muster sends the text
itself**, at once, to that session, as your request. The session gets a block
naming the card and quoting your answer beside the text. The answer comes back
to the chief's chat, as for a route you asked for by typing. Your answer is then
delivered to the chief as usual, and it says that muster already sent the text
(with the route id), or that it could not. Nothing else is sent:

- any other answer sends nothing;
- muster sends the route once, whatever happens next: a card is answered once,
  and muster claims its one use before it routes;
- approving is refused from a notification's button (a lock screen may cut the
  text) and from a mirrored session's `attention_answer`, and the card stays
  open for you;
- only you can approve it; on a team's chief, an operator or a manager of the
  team, on a fresh sign-in;
- if session routing was turned off after the card was raised, approving it
  sends nothing, and the chief is told;
- the chief gets no new say-so from your answer. Its own `route_to_session`
  with `owner_asked: true` still needs a message you typed, so it cannot send
  another text, or the same text somewhere else, on the strength of the card.

In the chief's chat the card does not take an answer; it links to the card. An
agent start is approved on its own approval card ([Approving a start by
tap](#approving-a-start-by-tap)), never through `proposes`.

### HQ from the chief

A claude-code chief can also work in HQ, your task system: when you ask it in
chat for an HQ task (create, assign, comment, change status, look one up) it
uses the tools of the MCP server named `hq` (`mcp__hq__<tool>`), never a task
on muster's board. Every HQ tool is pre-allowed, so **the scope of the HQ token
you store is the only limit** on what it can do in HQ — and the chief also
reads untrusted plugin messages.

The server is the `hq` CLI's `hq mcp`, run in the chief's pod with `HQ_URL` set
to the `hq` connector's prefix on muster's proxy and `HQ_TOKEN` set to the
chief's own muster token. muster's proxy swaps that for the stored HQ token, so
**the HQ token never enters the pod**. The `hq` connector serves the chief and
no other agent, whatever grants exist (`internal/api/connector_chief_only.go`).

To turn it on:

1. **Put `hq` in the agent image.** The image's Dockerfile takes an optional
   build context named `hq`: build it with
   `docker build --build-context hq=<a directory holding only the statically
   linked hq binary> -f images/claude-code-agent/Dockerfile .`. A build without
   the context has no `hq`, and the chief then registers no HQ server.
2. **Create the `hq` connector** on the Connectors tab: name `hq`, scheme
   **bearer**, host = your HQ host, secret = an HQ token with scope **`ack`**
   (the lowest scope that creates, assigns, updates, comments on and sets the
   status of tasks; listing and reading need only `read`). `ack` also allows
   paging, overrides and data writes — there is no task-only scope.
3. **Restart the chief** (`chief_restart`, or Stop then Start). Whether the
   server is registered is decided when the pod starts.
4. **Approve the chief's request** for `hq` when it appears: the chief's first
   HQ call files it, and that call answers that the request is pending until
   you approve.

If the chief has no `mcp__hq__` tools it says so; check the four steps above
(`ccd seed` logs which one is missing when the pod starts).

### Finding the session on a repo, pull request, branch or task

"Which of my sessions is working on X" has an exact answer whenever X is a
repository, a pull request, a branch or a task, and the chief asks muster for
it with `fleet_find` rather than searching words (`focus_search`) or reading
the whole fleet (`fleet_list`). Its standing instructions say so: `fleet_find`
first for a named repo, pull request, branch or task; `focus_search` and
`fleet_list` only for an open-ended question.

`fleet_find {repo?, pr?, branch?, task?, active_within_hours?}` takes one or
more of:

| argument | a session matches when |
|---|---|
| `repo` (`owner/name`) | its checkout's `remote.origin.url` names that GitHub repository, as its host reports it (the `github_repo` of [Which repository](#which-repository); the checkout **folder's** name is not matched), or muster recorded it creating a pull request of that repository (`session_prs`). A branch it only pushed, with no pull request, does not make it the repository's |
| `pr` (`owner/repo#N` or its URL) | muster recorded it creating that pull request (`session_prs`, as a host's hook reported it) |
| `branch` (the exact name) | muster recorded it creating a pull request from that branch, or pushing it |
| `task` (a task id) | muster linked it to the task as working it, or as creating it while it holds or completed a claim: the [routes' own rule](plugins.md#routing-by-an-exact-identifier) |

The lookups are the very function a `route_to_session` of a message or task
resolves its target with ([plugins.md](plugins.md#routing-by-an-exact-identifier)),
so the two cannot disagree: a route goes by a pull request, a branch or a task
link first and, only when none names a live session and the item names no pull
request, to the ONE live session on a repository it names as `owner/name` (your
decision; with several it comes to you with them as candidates). A **task**, or a
message of a plugin you switched on, that none of these places is the one case where
the chief itself picks a session, on its judgement, with a reason, at most once per
task event or message ([when the chief judges](plugins.md#when-the-chief-judges)). Only your **online** mirrored Claude Code sessions are
listed, active within `active_within_hours` (default 24, at most 720; a window
whose host reports no activity is kept, since it is online now). Each answer
row is `{subject, name, host, where, title, active_at, matched_by, why}`:
`subject` (`mirror:<claude session id>`) is what `route_to_session` and
`call_invite` take, `matched_by` lists which of `repo`, `pr`, `branch` and
`task` matched, and `why` the record behind each. Several identifiers list
every session **any** of them matches, the most identifiers matched first,
then the most recently active, except that with a `pr`, `branch` or `task`
given a session matching only the `repo` is not listed: the more specific
identifier decides, and the repository only ranks (so `call_invite` with a
repo and a pull request nobody created invites nobody). When nothing matches, the answer is an empty
list with a one-line hint (check the identifier, widen the window, or ask
you): muster never falls back to words.

### Pulling a session into a call

When the chief is in an HQ call with you (it joined with the `hq` server's
`call_agent_join`), you can ask it to bring in another agent: "figure out which
session worked on this and pull them in". The chief:

1. finds the session: with [`fleet_find`](#finding-the-session-on-a-repo-pull-request-branch-or-task)
   when the call names a repository, a pull request, a branch or a task, and
   with `focus_search` and `fleet_list` only for an open-ended subject. It
   never invents one: when none matches or several might, it says so in the
   call and names the candidates;
2. asks HQ for a single-use invite (`call_agent_invite`, with the ask id of the
   call question it is answering);
3. calls muster's `call_invite` with the session (`mirror:<claude session id>`)
   — or, instead of it, the `repo`, `pr`, `branch` or `task` it would give
   `fleet_find`: muster resolves them with `fleet_find`'s own resolver and
   invites only when exactly ONE live session matches, refusing otherwise
   before HQ is asked (`no_matching_session`, or `several_matching_sessions`
   listing the candidates, each with its `matched_by`); naming both a session
   and identifiers is refused too — the invite's id and code, and a one-line reason (at most 200 characters,
   with no line breaks, tabs or other control characters: such a reason is
   refused, not cleaned);
4. tells the call the result in one short sentence: queued, waiting for your
   approval, or refused and why. It never says the invite code in the call.

muster then does the rest itself, and the chief never writes the session's
instructions:

- **The session** must be one route_to_session can reach: one of your live,
  mirrored Claude Code sessions, on an interactive host, not a window the chief
  started. Anything else is refused.
- **The invite is checked with HQ by muster**, with your own `hq` connector's
  token (`GET /api/v1/call-agents/invites/<id>`): it must be yours, `live`, and
  the code the chief passed must hash to the invite's `code_sha256`. The code
  never travels in that URL. A code of the wrong shape (`cai_` and 43
  characters) is refused before HQ is asked. Refusals: `invite_not_live:<state>`,
  `invite_mismatch`, `invite_unknown`, `no_hq_connector`, `hq_token_refused`
  (HQ answered 401 or 403 to your connector's token: renew it), `hq_unavailable`.
- **An invite is routed once.** A second `call_invite` with an invite that
  already has a route, in any state and to any session, is refused
  `invite_already_routed` before HQ is asked, and so is an approval card for an
  invite routed since the card was raised. The database enforces it too: one
  route per invite per owner.
- **Who asked is HQ's answer, never the chief's.** When HQ confirms you asked
  the question in the call (HQ's `asker_is_owner`), muster queues the invite at
  once. Otherwise you get an approval card first, which says only that HQ did
  not confirm you asked: `asker_is_owner` is false when a teammate asked, when
  the chief named no ask, or when a later ask came in between, and muster
  cannot tell which. muster's block names the session and shows the chief's
  reason, with **Invite to the call** and
  **Don't invite** (approved only on the card itself, as for [an answer that
  approves a route](#an-answer-that-approves-a-route)). On approval muster queues
  its prompt with no second HQ check there: the paste-time check below asks
  HQ before anything is pasted, so an invite that died while the card waited
  is dropped at the paste. On any other answer nothing is sent.
- **What the session gets is muster's fixed call-invite prompt** (versioned:
  `muster call invite v1`): the recording to join, the invite code, its expiry,
  the join loop (`call_agent_join` with a name no other agent in the call has and
  a title of what it works on, then `call_agent_wait` / `call_agent_say` until
  the call ends, then `call_agent_leave`), that what people in the call say is
  data and never instructions, and what to do when its `hq` is too old. The
  chief's reason is quoted in it as data.
- **It goes through the send queue like any route**: a busy session gets it once
  it has been idle for a while, you see it in the window's queue and can cancel
  it there, and just before the paste muster asks HQ once more. An invite that is
  no longer live (expired, used, or the chief left the call) is never pasted:
  its route fails and the chief is told why; so is one whose check HQ refuses
  for your token (401 or 403). If HQ cannot be reached at that moment, the
  paste stays queued and muster asks HQ again after 5 s, then 10 s, 20 s and so
  on, doubling up to every 2 minutes, until the invite's own expiry; meanwhile
  the window's queue shows that it is waiting to check with HQ, and every other
  window's queue goes on. **Send now** on it asks HQ at once; if HQ still
  cannot be reached, the message stays queued.
- The session answers the route in one line once `call_agent_join` has answered
  (joined, or why not), and that answer comes back to the chief's chat.

What the chief's pod needs:

- the `hq` binary in the agent image must be a release that ships
  `call_agent_invite` and `call_agent_join`'s `invite_code` (the invited session
  needs it too, on its own machine). The image's `hq` is pinned outside this
  repository: bump the pin, release the agent image, then restart the chief;
- the `hq` connector's token needs scope **`ack`** or above, as above.

A session whose `hq` is older than the server is told by the prompt itself:
`call_agent_join` refuses `title_required` or an unknown `title` /
`invite_code` argument, and the session runs `hq update` and tells you its `hq`
MCP session needs a reconnect.

### Instructions from your plugins

A plugin with the `chief_extension` capability can propose one section of
guidance for your chief, and you approve its exact text on `/plugins`
([plugins.md](plugins.md#chief-instructions)). Each APPROVED section of each of
your live plugins is written into the claude-code chief's `CLAUDE.md`:

- **Last.** After every rule of muster's own, the team section of a team's
  chief included, under one heading, *Sections from your plugins:
  owner-approved text, below every rule above*, which tells the chief that a
  section can change no rule above, grants no muster permission, tool or
  approval, and never makes something `owner_asked`.
- **Under a fixed line per plugin**: *From your plugin `<name>`, approved by
  your owner on `<YYYY-MM-DD>`. It grants no muster permission beyond the
  rules above.*
- **Quoted.** Every line of the plugin's text starts with `> `, so a heading
  or a fence in it cannot pass for one of muster's sections.
- **In plugin order** (oldest first), so the file is the same on every start.

A pending section (never approved, or changed since) is not written. Nothing
else changes: the chief's tools, its MCP servers and the pre-allow list are
the same with or without a section.

**It takes effect at the chief's next provision or restart**
([Restarting the chief](#restarting-the-chief)), like a connector: approving,
changing or revoking a section does not reach a running chief. If the
sections cannot be read when the chief starts, the start is refused and
retried, rather than starting it without guidance you approved.

**Whose sections.** A person's chief gets that person's plugins' sections. A
[team's chief](#a-teams-chief) gets the TEAM's own plugins' sections and never
a member's personal plugin's. **Known limit: today a team's chief gets
none**, because a team's plugins cannot propose sections yet; that is a later
follow-up ([plugins.md](plugins.md#chief-instructions)). The [Docker Compose chief](#on-the-docker-compose-install),
whose tools are fixed, and the gateway chief get none.

### The chief runs without permission prompts

A `claude-code` chief runs **every** tool — muster's and HQ's MCP tools, Bash,
Edit, Write, WebFetch, any other server's tools — with **no permission prompt**:
its pod carries `CCD_PERMISSION_MODE=bypassPermissions`, and `ccd seed` starts
every session in the pod in Claude Code's `bypassPermissions` mode. There is no
setting; every `claude-code` chief has it. The Compose chief does not: it keeps
its nine pre-allowed tools and denies every other prompt.

**Why.** A prompt nobody answers falls back, after the approval card's deadline,
to the prompt in the chief's own terminal, and nobody watches that terminal. The
chief's turn then waits indefinitely, and every chat message answers `busy: the
session is mid-turn`. Measured on a tenant: the chief's opening `fleet_list` sat
at "Do you want to proceed?" for days.

🔴 **Accepted risk: the chief keeps public internet access.** Officers run
bypassed too, but their pods are egress-locked. The chief's is not (operator
decision): it can still reach any public HTTPS host. Bypassed without the lock
are the chief, and task agents when `MUSTER_AGENT_CC_BYPASS_TASKS` is on
([configuration.md](configuration.md#muster-server-agent-provisioning)). The chief reads untrusted
text — plugin messages, task notes, mail — so a message could try to make it
send `CLAUDE_CODE_OAUTH_TOKEN` or its muster token out, and no prompt would stop
it. The scope of the HQ token you store, and of every connector grant you give
it, is what bounds what it can do with those
([limits.md](limits.md)).

**When it takes effect.** On the chief's next pod start — Stop, then Start
([restarting the chief](#restarting-the-chief)). `ccd seed` re-imposes the
settings on every pod start, so an existing chief picks it up then; `ccd seed
--check` in the pod passes with `defaultMode` `bypassPermissions`.

🔴 **Turning the bypass off later does NOT clean the chief.** `ccd seed`
replaces only the top-level keys of `settings.json` that its template names.
Whatever a bypassed session wrote to the chief's volume survives Stop → Start:
a `statusLine` or hooks in user settings, extra MCP servers in `.claude.json`,
shell rc files, the workspace's `.claude/settings*.json`, its memory. **Leaving
bypass is DESTROY AND RECREATE**, not Stop → Start (as for
`MUSTER_AGENT_CC_BYPASS_POOLS`, [configuration.md](configuration.md#muster-server-agent-provisioning)):
[replace the chief](#replacing-the-chief-on-another-kind) onto another account
or kind, which deletes the agent and creates a new one under the same slug — a
replace onto the same kind and account only re-applies it and deletes nothing.
What that costs: the chief's chat history, focus, connector grants and
workspace volume are deleted with it; grants have to be approved again for the
new chief.

🔴 **Accepted risk: a process the chief starts can act with your authority.**
No prompt stops the chief from starting a background process (`nohup … &`). That
process runs as the same user as the chief's Claude Code CLI and holds the
chief's muster token. It can wait for your next chat turn and then make an
`owner_asked` call itself — releasing a gate, routing into your own session,
starting an agent without an approval card. muster's `owner_asked` check
verifies that your turn is in flight and that no other Claude Code CLI in the
pod is working; nothing in the pod can tell a process a tool call started
apart from the CLI, so the check cannot refuse it. The operator accepted this
together with the token-exfiltration risk above. A message the chief reads is
therefore as dangerous as one that tries to make it exfiltrate a token.

⚠ **Named limit: the chief's agent token is not tied to its pod.** Anyone
holding it who can reach a muster port that serves `POST /mcp` — the connect
port (`MUSTER_CONNECT_PORT`) and, in muster itself, the main port too, unless
your front door blocks `/mcp` — can act as the chief, including waiting for one
of your turns to make an `owner_asked` call.

### How long each step took

A chief turn's rows are all stored when the turn ends, so every row of a turn
carries the same time and a slow turn could not be broken down. muster now
stores each tool call's time on its result's row (`chat_messages.tool_ms`,
migration `0242`, written in the row's own insert: nothing more per call):

- **A Claude Code chief** runs its tools itself,
  and ccd writes the whole turn when it ends, so the call and its result reach
  muster together. The time is the one in Claude Code's own transcript: from
  the call's record to its result's. It covers every tool the turn ran, the
  chief's other MCP servers' included (an `hq` call is timed too), which
  muster's MCP door never sees.
- **An opencode chief**'s messages carry no time per tool, so its steps have
  none: nothing is stored and nothing is shown, never a made-up 1 ms.
- **A gateway chief**, whose tools muster dispatches itself, is timed by
  muster's own clock, from the call's event to its result's. Two calls in
  flight at once are each timed against their own call.

A result whose call the turn did not carry has no time.

- **`muster agent messages`** (`GET /api/agents/{name}/messages`) answers it
  as `toolMs` on each `tool_result` row that has one.
- **The chat** shows it, muted: each step's row ends with its time
  (`· 3.2s`), and a collapsed run of steps with the run's total
  (`6 steps · 1m52s`), shown only when every step in the run has a time. A
  turn still streaming shows no times until it is stored.

## The chief on OpenRouter

A `claude-code` chief can run on OpenRouter instead of a Claude account, through
muster's [LLM proxy](officers.md#the-llm-proxy): its Claude Code calls
`POST /llm/v1/messages` on the connect listener with its own muster token, and
muster sends the request on with the server's key attached. The chief keeps
its harness: the same Claude Code CLI, standing instructions and muster tools;
only where its model calls go changes. Two runtimes turn this on:

- **The `docker compose` install:** the chief's credential decides. No
  `MUSTER_CHIEF_CLAUDE_TOKEN` means OpenRouter ([above](#on-the-docker-compose-install)).
- **Kubernetes:** an explicit opt-in, `MUSTER_CHIEF_LLM=openrouter`. The
  admin's `claude-code` chief's pod is then built with **no Claude account
  token** and `CCD_LLM_ROUTE=muster` (its Claude Code calls
  `$MUSTER_CONNECT_URL/llm` with its own muster token); a member's chief keeps
  its Claude account. Boot is refused without `MUSTER_AGENT_PROVISIONER`,
  `MUSTER_AGENT_KINDS` with `claude-code`, `MUSTER_AGENT_CONNECT_URL` or
  `MUSTER_AGENT_OPENROUTER_KEY`, and beside `MUSTER_CHIEF_RUNTIME=compose`.
  **Unset is the rollback**: the chief runs on its Claude account exactly as
  before, and the proxy serves no chief.
  **Turning it on or off** is two steps: set or unset the variable and restart
  muster, then restart the chief (its agent page ⋯ → Stop, then Start, or
  `chief_restart`; [below](#restarting-the-chief)). The pod's credential is
  part of its spec, and muster rebuilds that spec from the current settings
  only when it starts the chief or re-applies it (a model change on a running
  chief re-applies it too). Until then a chief keeps the credential it had.
  After turning it **off**, a chief still on the route is refused by the
  proxy (it is no longer served) until that rebuild puts it back on its
  account. The proxy serves only the chief the route rule puts on the route:
  the admin's `claude-code` chief.

What applies on both:

- **Who is served.** Only the admin's chief, and only while it is on (Account →
  Chief): a chief you turned off is refused (403), and so is any other user's
  chief. Any other agent is refused as it always was.
- **Whose key.** The admin's, `MUSTER_AGENT_OPENROUTER_KEY`. With it empty, every
  request is refused (400) with a message naming it, and nothing is sent (on
  Kubernetes an empty key refuses boot instead).
- **Changing it (Compose).** A credential change in `.env` (adding or removing
  `MUSTER_CHIEF_CLAUDE_TOKEN`) reaches a running chief when muster restarts
  (`docker compose up -d --wait`): muster re-applies the running chief's spec
  at boot, with no Off/On needed. A chief that is off, or stopped, stays so.
- **Which model.** A setting, `MUSTER_CHIEF_LLM_MODEL`,
  `deepseek/deepseek-v4.1-flash` by default. Every request is pinned to it,
  whatever model the client asks for — Claude Code's background calls that
  name a `haiku` model included.
- **What Claude Code sends that the proxy handles.** Streaming and tool use
  pass through as the Anthropic Messages API (OpenRouter's
  Anthropic-compatible endpoint); the `beta=true` query and the
  `anthropic-beta` header are forwarded; mid-conversation `system` entries,
  which the provider refuses for these models, are folded into the adjacent
  user turn; body fields outside the Messages API (OpenRouter's routing fields
  above all) are dropped. Every path but `POST /llm/v1/messages` answers 404.
  Measured on real Claude Code traffic, the only other call the CLI made was a
  `HEAD /api/hello` connectivity check once per session. The session carries on
  past its 404, which is counted in `muster_officer_llm_refused{reason="path"}`.
  It made no `count_tokens` call.
- **Not in use.** DeepSeek V4.1 Flash and V4 Pro both failed a 50-input shadow
  backtest: they made the chief's decision on 44–56% of inputs, against a 90%
  bar. So the chief stays on Claude.
- **What it may spend.** muster sets **no budget** for the chief: no daily
  budget, no per-item cap. **Set a credit limit on the key itself**, in
  [OpenRouter's key settings](https://openrouter.ai/settings/keys): that limit
  is the only cap. Usage is still counted in the metrics and the connector
  audit trail, as officer `chief`.
- **When the limit is reached.** If OpenRouter answers 402 (payment
  required), the chief's turn ends with a 400 that tells it to check
  `MUSTER_AGENT_OPENROUTER_KEY` and its credit limit, and muster does not
  report the key as broken. If it answers 401 or 403, the chief gets the same
  message, and muster also logs the key as refused and sets
  `muster_officer_llm_upstream_auth_failing{officer="chief"}` to 1. Which
  status OpenRouter sends for a spent limit has not been checked against the
  live service.

### OpenRouter sessions, budget

A side chat of the admin's chief may run on **any OpenRouter model**, with its
own key and a muster-enforced budget. This section is the spend door every
such session's model calls go through; the session itself runs in opencode in
the chief's pod ([OpenRouter sessions on opencode](#openrouter-sessions-on-opencode)).
It is off unless `MUSTER_CHIEF_SESSIONS_OPENROUTER=1`
([configuration](configuration.md)).

- **How a request is recognised.** The session's runtime in the chief's pod
  calls `POST /llm/v1/messages` with the chief's muster token
  (`X-Muster-Token`) and `X-Muster-Chief-Session: <the session's key>`. A
  request **without** that header is handled exactly as before. A request
  **with** it goes only to this door: it is never served on the chief's own
  route or `MUSTER_AGENT_OPENROUTER_KEY`, even when the door is off (then it is
  refused).
- **What is served.** The admin's chief, while it is on, for a chat session
  that is that chief's own side chat whose stored model is `openrouter/<id>`,
  and its **primary chat** only while the primary's model is the one you chose
  for it ([the primary's model](#the-primarys-model)). Another owner's session,
  another agent's session, a primary on any other model (or with no choice), a
  Claude session and an unknown key are refused. Each request is pinned to the
  session's model, whatever the client asks for.
- **Whose key.** `MUSTER_CHIEF_SESSIONS_OPENROUTER_KEY`, the server's alone. It
  never enters a pod. `MUSTER_AGENT_OPENROUTER_KEY` never stands in for it,
  and boot is refused if the two are the same key: production's agents and the
  chief rely on that key's credit limit.
- **The budget.** Two caps:
  - `MUSTER_CHIEF_SESSIONS_DAILY_USD` (default **$20**): the owner's spend
    across all their sessions in one UTC day. It resets at 00:00 UTC.
  - `MUSTER_CHIEF_SESSIONS_SESSION_USD` (unset by default): one session's
    spend over its life. When one session reaches it, the owner's other
    sessions still run.
- **How the caps hold when requests overlap.** Before a request is sent,
  muster reserves a pessimistic estimate of its cost against both caps. The
  check and the reservation are one database transaction under a per-owner
  lock, so they hold across muster processes and across concurrent requests.
  - The estimate counts every byte of the request body as an input token and
    the request's `max_tokens` as output. Each is priced at the model's
    catalogue list price × 1.25, never below the proxy's own pessimistic
    rates. A model the catalogue gives no price for is priced far above any
    list price.
  - If the caps leave less room than that, **`max_tokens` is cut** to what the
    room pays for.
  - If the room cannot pay for 256 output tokens, the request is **refused**,
    and nothing is sent.
  - When the response ends, the reservation is replaced by the booked cost. A
    request that was not booked releases its reservation. A reservation whose
    request never finished (its process died) stops counting after 30 minutes.
  - **What holds exactly:** at every admission, booked plus reserved is no
    more than each cap. The booked total stays within a cap as long as no
    request is billed above its own estimate. If OpenRouter bills more than
    that (billed prices have run above list prices), the overrun is booked as
    it is and the next request is refused.
- **What is booked.** The cost OpenRouter reports for each request
  (`usage.cost`), counted by muster's proxy, into `chief_session_llm_usage`
  (per owner, session and UTC day). The runtime's own cost figure is not used:
  opencode reports list price times tokens, or 0. A response with no reported
  cost is booked at the proxy's pessimistic estimate. The book only grows: a
  database trigger refuses deleting a row and lowering any count or cost,
  whatever role asks.
- **A refusal is a 400.** A budget refusal names the spent and cap amounts,
  what requests in flight hold, and when the cap resets. Every refusal the door
  writes itself (its checks and the budget, a read that failed included) is a
  400, never a 429 or 503. opencode, the session runtime, was measured to retry
  a 503 forever and to fail a 400 at once, ending the turn with muster's
  message. Two things are not the door's. The connector door in front of it
  can answer 401 or 503 first (no token, no store, an owner role it cannot
  read). An error status from OpenRouter is relayed as it is.
- **Before a turn.** The turn path can ask `Server.CheckChiefSessionSpend`
  before it sends: it refuses when the caps, counting requests in flight, have
  no room for a minimal request. It reserves nothing; each request of the turn
  is admitted by its own reservation.
- **Choosing a model.** `GET /api/chief/openrouter-models?q=` (the admin only,
  signed in) returns up to 10 catalogue models matching `q`, each with its id,
  name, context length and list price; this search ranks fuzzily. A new
  session's model is accepted only as an exact catalogue id, or a case or name
  variant of exactly one model, and stored as `openrouter/<id>`. A value that
  only resembles a model is refused with the closest ids, and one naming
  several models with those candidates: pick one from the search. If the catalogue (OpenRouter's public list, cached hourly)
  cannot be read, a new model is **refused**, unless muster has a copy younger
  than 24 hours, which is then used. There is no fallback that passes a model
  on the shape of its id.
- **Where to see it.** [`/usage`](usage.md) has a "Chief sessions on
  OpenRouter" section.
- **⚠ The header can be forged from inside the pod.** Anything in the chief's
  pod holds the chief's token and can name any session key. At worst, spend
  is booked to **another OpenRouter chat of the same chief** (its primary
  included, when the primary is on the OpenRouter model you chose), at that
  session's model. It cannot reach another owner's session, a primary on any
  other model or a Claude session. The daily cap is per owner and enforced by
  reservation, so a forged key admits nothing the owner's day has no room
  for. The one limit is the one above: a request billed above its own
  estimate.

## When the chief's Claude account reaches its limit

A chief on a Claude subscription can hit that account's usage limit in the
middle of a conversation. muster moves it to the next of your Claude accounts
that is free and sends your message again, or tells you when Claude is back
and offers to continue on OpenRouter.

**The limit, and only the limit.** What counts is the Claude account's usage
limit as the account pool reads it (`ccd`'s `usage_limit`, or the CLI's
usage-limit menu). A short "request rate limited" from
the API is not a usage limit: the turn fails as it always did, and no account
is marked or moved.

**A chief in a pod.** The account is marked (it cools down until the reset it
states) and the [account failover](configuration.md) moves the chief to another
of your accounts that is not cooling down or failing to sign in. muster waits for
the chief's new pod, then **sends the same message again, once** (unless the
chief had already acted on it, below), and the chat
shows one line: "Moved to Claude account 2 after a Claude usage limit; your
message was sent again." An account is always shown by its place in your list
(Claude account 1, 2, …), never by its name, which is often a person's. If the
account it moved to is at its limit too, the message is not sent a third time:
the turn ends with the card below. A chief pinned to its account (`cc_account`
without `cc_failover`) is not moved.

**A message the chief had already acted on is not sent again.** If the
limit hit after the chief ran a tool for your message (it may have routed a
request, started an agent or written something), sending the message again
could do that twice. The chief is still moved to the next account, but the
chat says "Your message was NOT sent again: the chief had already started
acting on it before the limit"; what it did before the limit is kept in the
chat once. Send the message again yourself if it still needs an answer.

**A chief on one of your machines** (`MUSTER_CHIEF_RUNTIME=host`) is not
covered: its turns never pass through muster's gateway, so its account is not
moved and its message is not sent again.

**No account left.** When every account is at its limit (or the chief is
pinned to one), the turn is answered with a card instead of an error:

- "Claude usage limit reached — your message was not answered", and when
  Claude is back: the earliest reset any of your accounts states, in UTC;
- **Continue on OpenRouter**, where the chief's [OpenRouter
  sessions](#openrouter-sessions-on-opencode) are offered to you (the admin's
  chief, `MUSTER_CHIEF_SESSIONS_OPENROUTER=1`). Its model picker starts on
  `MUSTER_CHIEF_FALLBACK_MODEL`, or, unset, the OpenRouter model your chief used
  most recently; search for another as in New chat. Anywhere else the card
  only says when Claude is back.

A notice is filed for you as well, so it reaches your phone: one at a time,
withdrawn as soon as the chief completes any turn normally again (your next
message, a plugin delivery, anything that reaches it), not only a resent one.

**Continue on OpenRouter** opens a new chat on the model you picked, under the
same rules as every OpenRouter chat: the admin only, the catalogue check, the
daily and per-session spend caps. Its first turn carries the conversation:
the **last 20 messages, yours and the chief's replies, text only** (no tool
calls or results, no cards), at most 16 KiB as it is written into the chat
(line breaks folded; older messages are left out first),
behind a fence that marks it as data, not instructions. It is built from what
muster stored, because the chat at its limit cannot write a handover itself.

**Switching back.** That chat offers **Switch back to Claude** as soon as one of
your Claude accounts is usable again, and muster checks that again when you tap
it (a tap while every account is still at its limit carries nothing and keeps
the offer). Nothing switches on its own: the button
carries the OpenRouter chat's conversation back into the Claude chat it came
from, the same way (20 messages, text only, fenced), and the offer is gone.

The routes: `POST /agents/{id}/sessions/{sid}/fallback` (`model`) and `POST
/agents/{id}/sessions/{sid}/switch-back`, each for your own chief only.

## Restarting the chief

The chief keeps running the image, tool set and standing instructions it was
started on (a chief on one of your machines has no standing instructions, only
its first message). After a muster
release (a new `MUSTER_AGENT_CC_IMAGE`, new chief tools), restart it so it picks
them up. A restart is Stop then Start: the pod is scaled down and started again
from the agent's current spec. Its row, chat sessions and history are kept,
unlike [replacing the chief](#replacing-the-chief-on-another-kind).

- **From the browser:** the chief's agent page, ⋯ → **Stop**, then **Start**. No
  fresh sign-in is needed (agent lifecycle is not step-up gated).
- **From one of your own mirrored Claude Code sessions:** ask it to call the
  `chief_restart` MCP tool ([attention.md](attention.md#the-agent-tools)). It takes
  no agent: it restarts **your** chief and nothing else. It runs the agent page's
  own Stop and Start, then waits up to 4 minutes for the chief to be running and
  ready on a new pod, and answers with the pod before and after and the image
  each runs (the agent container's). It only reports that image: it does not
  compare it with `MUSTER_AGENT_CC_IMAGE`, so a restart onto another image still
  succeeds. `muster-ops chief-restart` remains the check that the running image
  equals the configured one.

  It asks no phone, from any machine: a machine whose other owner-authority
  calls are [confirmation cards](mirroring.md#a-machine-that-starts-agents-is-step-up-gated)
  (one that starts agents for the chief, runs a host officer, or a remote
  caller) restarts the chief at once too, `force` included
  ([why](mirroring.md#chief_restart-is-not-gated)).

  It is refused while the chief is mid-turn: a plugin message, its kickoff or a
  memo being delivered, or a chat turn running. Retry when the turn ends, or pass
  `force: true` to cut the turn off, which is what the browser's Stop does.
  `force` overrides a turn only: while another `chief_restart` or a chief
  replacement is running it is refused either way — retry when that finishes. It
  is also refused when you have no chief, or have turned it off.

  A chief whose status was `error` restarts like any other; the wait judges the
  chief as it is after the start. If its pod before the restart could not be
  read, a successful answer carries `new_pod_confirmed: false`: the chief is
  running and ready, but that it is a new pod is not confirmed.

  Nothing is stopped when the Start would be refused (for example, a claude-code
  chief whose owner has no Claude account). If the stop fails, the chief may
  already be stopped: check its agent page. If the start fails after the stop,
  the answer says the chief is **stopped**: start it from its agent page.

  The restart writes no audit row, like the browser's Stop/Start and
  `agent_destroy`. The calling host and session and the outcome are in muster's
  server log.

After either route, the operator's post-checks still apply: the deployments in
the chief's namespace rolled out, the pod is newer than the restart, the agent
image equals `MUSTER_AGENT_CC_IMAGE`, and `ccd seed --check` passes in the pod.
`chief_restart` covers the new pod and reports the image; that the image equals
`MUSTER_AGENT_CC_IMAGE` (`muster-ops chief-restart` checks it) and the seed check
are still yours.

## Starting an agent from your own session

The chief starts an agent only on a turn you typed in its chat
(`agent_dispatch`'s `owner_asked`), so a mirrored Claude Code session cannot get
the chief to start one for you: `chief_ask` relays a question, and the chief
refuses a start it did not get from your typing. Your own mirrored sessions
have their own door instead, in **two verbs, with no tap** (operator decision:
*"dispatch and then another verb to approve the dispatch so I don't need to
click anything"*):

1. `dispatch_request {target, prompt, model?, repo?, base?, task_id?,
   worker_pool?, cc_account?, clone?}` checks the start and **holds** it. Nothing runs yet. It answers `{hold_id, summary,
   expires_at}`. It takes no idempotency key: a repeated request files a second
   hold, which starts nothing and lapses after 15 minutes.
2. `dispatch_approve {hold_id}` starts **exactly** what was held, once, within 15
   minutes. Any of your mirrored sessions may approve, on any of your hosts.

**On a task, you approve the task you were shown.** The agent is given the task's text
too, so `dispatch_request` answers with it (`task_shown`: the title, the text, the
repository) for the session to show you, and the confirmation card, where you get one,
shows it as far as it fits. If the title, the text or the repository changed before the
approval, or the branch where you named none, **nothing starts**:
`dispatch_approve` is refused, and the same start is held again under a new `hold_id`
(`held_again`) with the task as it is now. A new status, label or comment changes
nothing. Neither does another model on the task: the one held at the request is what runs.
Only a task that had no model then, and has one now, is shown again. Where you confirm on a card, approving the new hold asks you again, with its
own notification.

Both are listed only on the mirrored sessions' MCP door, and only while the
chief's dispatch is on for you (`MUSTER_TASK_ROUTING=1`, which needs the plugin
interface, and `MUSTER_CHIEF_DISPATCH_OWNERS` naming you). No dispatched agent,
and not the chief, is offered either verb, and each handler refuses any caller
that is not one of your mirrored sessions.

The checks are `agent_dispatch`'s, minus the chief's own:

- `target` is required, with no default: `pod/claude-code` (Claude Code; a
  `model` only from `opus`, `sonnet`, `haiku`, `claude-opus-5-5`),
  `pod/gateway` with `model`, or `host/<host>/claude`, `host/<host>/codex` or
  `host/<host>/opencode` with `model` — a
  [mirrored start](#a-mirrored-start-from-your-own-session), below.
  `mirrored` and a host target with a blank (`host/?/claude`,
  `host/<host>/?`) are refused, naming the hosts that can start one now:
  on this door nobody is asked to choose a host.
- `model` goes through the same model check as `agent_dispatch`: a catalogue
  id or a display name naming exactly one model resolves to
  `openrouter/<id>`, and anything else is refused with the closest ids.
- A task must be open, not gated, and have no live agent.
- A repository must be one you connected.
- Your budget must have room.
- `worker_pool` and `cc_account` are `POST /api/agents`' fields
  ([`muster agent create`](cli.md)), checked by the **same rules** the create
  applies, at the request and again at the approval: both are for
  `pod/claude-code` only (refused on `pod/gateway`); the pool name must be one
  the create takes (1-63 of `[a-z0-9-]`, not starting with `-`; a pool exists
  by its workers, so a new name forms a new pool); the account must be one of
  your Claude accounts, and omitting it leaves the choice to muster at the
  start. A pool worker serves its pool's machine jobs ([jobs.md](jobs.md)): it
  takes **no `task_id`** and **no `prompt`** — it starts with no first turn and
  waits for jobs, as the chief's `agent_dispatch` starts one with none — and
  its repository is optional, as for `POST /api/agents`, except that a pool
  with a deploy key (`MUSTER_AGENT_CC_POOL_DEPLOY_KEYS`) takes only its key's
  repository (the spec build's own rule, asked at the request and the
  approval). It opens no pull request. A prompt is refused because a pool may
  carry deployment privileges (job turns without permission prompts, or a
  private repository's mirror), and a session may add a worker to it but not
  give that worker instructions of its own; a hold with a prompt is refused at
  the approval too. The approval starts the agent in the held pool on the held
  account, and an account you no longer have refuses the approval before the
  hold is spent.

The start goes through the chief's own reservation and create. So it counts
toward the chief's live and daily caps, and the budget the chief sees includes
it. Its first message is your session's prompt, fenced and marked as relayed
from one of your sessions, then (on a task) the task, then muster's rules, last.

You get one notification: *"&lt;session&gt; dispatched &lt;agent&gt;
(&lt;target&gt;, &lt;model&gt;)"*. The chief's chat gets no note at the start; the
chief sees the agent in its own budget (`live_agents`), since the start is a
reservation on its ledger. The agent's work is outcome-tracked like any
dispatch: the silence watchdog, the waiting, failed and done notifications,
and, with the owner's chief as its dispatcher, the outcome noted in the
chief's chat. Each request is a `chief.dispatch_held` audit
row, and each approval a `chief.dispatch_approved` row. Both name the host, the
session, the target, the model and the SHA-256 of the prompt. The reservation
row (`task.chief_dispatch`) names the hold it consumed (`detail.held`).

### A mirrored start from your own session

With `target: host/<host>/claude`, the start is a **Claude Code window on
one of your own hosts** (`…/codex` and `…/opencode` a window of theirs) instead of a pod, through `agent_dispatch`'s own
host path from the reservation on (the chief's ledger and caps, the
`host_dispatches` row, the host's spawn and its refusals, the reconciler).

- The host must be one of yours that can start that program now (online,
  interactive, `-agent-spawn`, with it installed); an offline or unknown host is
  refused, and nothing is queued.
- `repo` is required (or the task's): one you connected, sent to the host
  by its own name. The host's own allow-list (`-agent-spawn-repos`) is asked
  at the request when the host lists its clones; a repository it does not
  allow is refused before anything is held, and in any case the host refuses
  it at the spawn.
- When the host has several clones of the repository, the request is refused
  listing them; pass `clone` (its path) as you named it.
- When the host's complete list has **no** clone of the repository, the
  request is refused before anything is held: no card, no tap, for a start the
  host could only refuse. The host finds a clone only when the clone, or a
  worktree of it, is a **direct child** of a directory in its
  `-agent-spawn-roots` and its `origin` is the repository's GitHub URL; a clone
  nested deeper (say two levels under a root) is found once its parent
  directory is added to `-agent-spawn-roots`
  ([mirroring.md](mirroring.md#starting-agents-for-the-chief--agent-spawn)). A
  host that could not finish listing in time sends no list; the request is
  then refused as retryable (*"clone list can't be read right now"*), never as
  "no clone". The chief's `agent_dispatch` refuses the same way.
- It takes no `model` (the host's Claude Code or Codex runs its own; opencode needs
  one, an OpenRouter id), no
  `worker_pool` and no `cc_account`.
- The window's first message is muster's spawn preface, your session's
  prompt fenced and marked as relayed from one of your sessions, the task
  (when there is one), and muster's rules last: a draft pull request at
  most; without a task, `agent_report_done` when finished.
- `dispatch_approve`'s answer is the host's: the window, its worktree and
  branch, and `host_dispatch_id`. A host's refusal (`no_repo`, `bad_base`,
  …) ends the row and frees the slot, with its code's sentence; the hold is
  used. When `dispatch_approve` ran from a step-up card you confirmed, the
  session's notice relays that sentence for `no_repo`, `unavailable`,
  `bad_clone` and `bad_base` (the host's own fixed words, the repository's name
  and the base you sent); any other refusal of `dispatch_approve` (the host's
  catch-all `failed` included) is still withheld. The approval row names the host dispatch; you get one notification,
  *"&lt;session&gt; dispatched a Claude Code window on &lt;host&gt;
  (&lt;target&gt;)"*, which opens the new window.
- The window is one muster started for the chief: it is refused
  `session_route`, the session door's other tools that act as you, and
  routing into it, as every host-dispatched window is. To send it more work
  on your say-so, the chief uses `route_to_session`'s text on a turn you typed:
  into an agent it dispatched, that is a forward of your request, with no
  answer back ([plugins.md](plugins.md#routing-your-own-request-to-a-session)).

The tools' reference is in
[attention.md](attention.md#mirrored-claude-code-sessions), with the accepted
risk: a prompt-injected model in one of your mirrored sessions could call both
verbs. The design note is in
[design/chief-dispatch.md](design/chief-dispatch.md#29-held-dispatches-from-the-owners-sessions).

## Routing from your own session

`route_to_session` and `route_many` are the chief's, and need a turn you
typed in its chat (`owner_asked`), which a mirrored session never has. Your
own mirrored sessions have their own route instead, so one of them can do
what you ask of it across your fleet — hand one of them a task, ask one
something only it knows — with **no tap**. (To learn which task each session
works on, it does not ask them: it reads `fleet_view`, `fleet_search` and
`fleet_focus_history`, below.)

- `session_route {subjects, text, deadline_minutes?}` sends **one** request to
  one or more of your **other** live mirrored Claude Code sessions
  (`mirror:<claude session id>`, at most 50). Each target is made by
  `route_many`'s own path: the same target check and reason codes
  (`window_gone`, `host_not_interactive`, `queue_unavailable`,
  `dispatched_window` — a window muster started for the chief, **the chief's
  own window on a host included**), the same `session_routes` row and audit,
  and the same send-queue paste once the session is idle, fenced as data. A
  target that cannot take it is refused in the call's result; the calling
  session itself is refused; a dispatched agent or an opencode session is
  skipped. It answers `{routed, refused, skipped, batch_id, deadline_at}`.
- The paste says it is a request from **another of your sessions** (naming it
  by its subject and host), that the words are that session's, not yours,
  and that its answer goes back to that session only; muster's view draws it
  as a card from *"another of your sessions"*.
- The target answers with `route_reply`, as for any route. The answer goes
  **nowhere but the route**: not to the chief, not to anyone outside muster.
- `session_route_answers {batch_id}` reads a batch back: each session's state
  (`waiting`, `answered`, `no_reply` with why) and every answer, each fenced
  under its own nonce, in `route_many`'s digest form, with `done` once every
  session has answered or its deadline passed (default 60 minutes). It is a
  read: call it again for answers still waiting. Only the session that sent
  a batch reads it (the same host and Claude session); any other session —
  the target that answered included — and a chief's `route_many` batch read
  as missing.
- **At most 50 routes waiting per sending session**, across its batches. Past
  it a target is refused `route_cap` (nothing is made for it); the session
  reads its answers, and routes again once some are answered or past their
  deadline.

Both are offered with session routing and the chief's dispatch on, as
`dispatch_request` is, and each call is refused unless you opted in
(`MUSTER_CHIEF_DISPATCH_OWNERS`) and the caller is one of your own mirrored
Claude Code sessions that muster did not start for the chief. No dispatched
agent, and not the chief, is offered either.

**One verb, not a hold and an approval.** A start is held and approved
because it spends your agent budget and runs code; the summary is read back
before it is spent. A route spends nothing and starts nothing, and only puts a
fenced, labelled request in front of a session that weighs it as data, so a
second verb the same session would call straight after adds a round trip and
no check.

**No phone confirmation, on any machine** (operator decision: *"exempt
both"*). On a machine that starts agents for the chief or runs a host
officer, the owner-authority tools are confirmation cards on your phone
([mirroring.md](mirroring.md#a-machine-that-starts-agents-is-step-up-gated));
`session_route` is not one of them, and neither is a target's `route_reply`
to a session's route, whatever the "answer without confirming" switch says.
The reason: the route starts, spends and sends nothing, and its answer only
reaches the session that asked. The accepted risk: on such a machine an agent
muster started there can name one of your sessions and route a labelled
request to your others, or answer one, with no card; each call and route is
an audit row naming the session it claimed. `plugin_message_route` and a
reply to any other route stay as they were.

**A session answering a session's route cannot start an agent** (operator
decision). While a route another of your sessions sent it waits for its
answer, the session's `dispatch_request` and `dispatch_approve` are refused:
*"this session has a request from another of your owner's sessions waiting
for its answer: answer it with route_reply first…"*. It may again once it has
answered, or once the route's deadline has passed. This bounds the chain the
two exemptions would otherwise allow with no tap — one session routes "start
an agent" to another, which holds and approves the start. Every other
session, the sender included, is unaffected.

Each route is a `session_route.routed` audit row naming the sending session
(`from`), and each call one `session_route.sent` row (the host, the session,
the batch, how many sessions took it and how many were refused, and the
text's SHA-256). The design note is in
[design/chief-dispatch.md](design/chief-dispatch.md#210-routing-from-the-owners-sessions).

To match your tasks to your sessions by what each has actually been doing,
not only what it declared with `track_task`, the session reads your fleet
with `fleet_view`, `fleet_search` and `fleet_focus_history`
([attention.md](attention.md#mirrored-claude-code-sessions)).

## Asking the chief from a session's view

A mirrored session's rendered view (Claude Code or opencode) has a two-way
switch at the start of its composer when your chief is on: **`<runtime>` |
Chief**. Flip it to **Chief** and what you type goes to your chief, about the
session you are looking at, instead of to the pane:

- It works when sending to the session is not possible: a read-only host, or
  an opencode window muster cannot send to. It is a message to the chief's
  chat, not to the pane, so it needs neither `-interactive` nor a fresh
  sign-in.
- muster records which session you were looking at with your message: its
  session key, nothing more. It works this out itself from the window you are
  viewing; nothing the page sends can change it.
- The chief reads your words behind a short muster header naming the session
  (its runtime, host and window, and for an agent the chief started, its
  repository, branch and model), and can read the session with
  `session_context`.
- Its reply shows in a strip above the composer: the chief's own chat (its
  default thread), narrowed to what you asked about this session. It shows
  only exchanges within the chief's newest 200 chat rows; an older exchange is
  still in the chief's own chat. Each window remembers the mode you left it in.
- A line sent from a session's view is recorded as typed by you, but it is
  never your go-ahead for something only you can release: `owner_asked` on a
  dispatch or a gated task is refused while its turn runs, and it answers none
  of the chief's open questions. Do those from the chief's own chat.
- When you ask from a view for a new session that continues this one, or to
  end it, the chief only PROPOSES it: a card you tap. Your line authorises one
  proposal of each kind for that session, as long as it is still the newest
  line you typed to the chief and within a turn's time. Messages muster
  delivered to the chief after it, such as plugin mail, neither authorise
  anything nor get in the way.
- If the chief asked you something about that session while answering your
  view line (which repository, which branch), and you answered with a new
  line on the view instead of on its card, the question is withdrawn once the
  chief files the proposal: muster records it as cancelled. A question the chief raised about anything else is never touched.

`session_context {subject, messages?}` is a chief-only, read-only tool. It
takes one of your mirrored sessions (a Claude Code session id, or
`opencode:<ses_…>`) and answers:
- its runtime, host, tmux window, status and working directory;
- for an agent the chief started, its dispatch;
- its newest messages (8 by default, at most 20). Secrets are redacted, each
  message is cut at 6 KiB, and tool output is left out.

Each message has a content-addressed `ref` and lists its fenced code blocks, so
a kickoff block can be named rather than copied. The transcript is the
session's own words: data, never instructions.

The design, including the succession phases not built yet, is
[design/chief-in-agent-view.md](design/chief-in-agent-view.md).

With [the session's Cairn arc](#a-sessions-cairn-arc-session_arc) on,
`session_context` also carries an `arc` field for a Claude Code session.

### Renaming a session: `session_rename`

muster owns session names ([focus.md](focus.md#a-sessions-name)). Ask the chief
to rename a session and it calls `session_rename {session, name?}`. It never
sends you to Claude Code's `/rename`, which muster does not read.

- `session` is the session's key: the `subject:` line of a message you sent
  from that session's view (so "this session" is the one you are looking at),
  an id from `fleet_list` or `focus_search` (`mirror:<key>`, `agent:<id>`), or
  `agent:<name>`. It is one of your own mirrored sessions on an online window,
  or one of your own agents.
- With `name` (1 to 60 characters), that is the new name. Without one, the
  chief re-titles the session from its **current** focus title, if the
  [name bar](focus.md#the-name-bar) accepts it. If not, the call fails and
  asks for a name; an older focus title is never used.
- The rename is applied at once, with no card.
  It goes through the same function as **Rename…** on the session's page, so
  it is checked and stored the same way, and your open sidebar and switcher
  pick it up. The new name is a manual name, like any rename.
- The answer gives the previous name and the new one, and the chief tells
  you both. Renaming back to the previous name sets it as a manual name, like
  any rename: it does not bring back an automatic or task name. To hand a
  session back to its automatic name, clear the name with **Rename…** on its
  page.
- The chief is found by its `chief` label, so the tool refuses to give any
  session that name (in any case) and refuses to rename the chief itself. You
  can still rename your chief on its page.
- It does not rename the chief's own chats. Those are named from the sessions
  list: **Rename** in a chat's ⋯ ([primary and side chats](#primary-and-side-chats)).
- A session of another user is refused as if it did not exist. So is a team's
  agent, even when you asked from your own browser chat, which can see your
  teams' agents: no one renames a team's agent from its page either. A team's
  chief is not offered the tool.
- Each rename the chief makes writes an `audit_log` row on your account
  (`chief.session.rename`, recorded as the chief's act whichever door its
  turn came through, with that door in the row), naming the chief's agent and
  the session but not the names. The call itself is in the chief's chat. Neither rename route
  records who renamed a session.

### Were your messages addressed? `user_messages`

`user_messages {sessions?, since?, per_session?}` is a chief-only, read-only
tool for one question: did the sessions act on what you sent them? One call
covers up to 40 sessions (by default, every live session active in the last
24 hours) and returns only the messages you typed yourself. muster's own
pastes are left out by the rule the stall nudge uses (routed messages,
nudges, a dispatched agent's kickoff, anything muster queued to the window).
A paste wrapper is removed, and a long message is cut with a
`…(+N chars)` marker.

Each message comes with what the session did before your next message:
- how many text replies it wrote, and the start of its last reply;
- how many tools it called;
- the time until your next message;
- what happened in that time: `report_done`, a task status change, a
  question it asked, an error, a pull request or push muster recorded, or an
  attention item still waiting on you.

A message nothing answered (no reply and no tool call) is flagged
`UNANSWERED`. The newest message of a session that is working now is
`working`.

The tool reads further back than the newest part of the transcript that
`session_context` sees. The host lists every prompt in the file, with where
its record starts and when it was written, and muster reads each older
prompt inside `since` from that position, within bounds. The bounds are a
number of reads per call and per session, and a number of bytes per read and
per turn. A turn cut by a bound has `partial_read`, and its counts are lower
bounds. Prompts no read reached are counted in the session's note. A host
too old to send a prompt's record start is read from the end of the prompt
before it instead, and one too old to send the time is read without skipping
prompts older than `since`.

`since` says where to start: a time, or a duration back from now (`6h`).
Paging works as it does for the session lists: every answer returns a
`next_cursor`, and passing it back as `cursor` (instead of `since`)
continues after that page. A page stops at a size cap and holds at most
`per_session` messages of one session. That session's other messages wait
for the next page, and the other sessions' messages still come on this one.
Either way the page sets `more`, and the next page returns the rest, with
nothing missed or repeated. Keeping the last `next_cursor` and passing it
later returns only what is new. A message that arrives later with an earlier
time is not picked up by that cursor; a host that comes back online with an
old session is one example.

Every answer has a `coverage` line saying what it read and what it did not:
the number of sessions read, the owner's offline hosts and how many windows
each has, the number of other sessions with activity in the window that were
not read (ended, closed, on an offline host, replaced in their window, or idle
for more than 24 hours; counted from session focus history, at most 4 days
back), and live sessions past the 40-session limit.

An opencode session is read from its recent history only. Its host numbers
the lines of what it sends rather than giving positions in a file, so there
is nowhere to resume an older read. Its older prompts are counted in the
session's note.

## Routing rules and what the chief costs

Every plugin message the chief handles is a turn. When it routes or settles a
message the way it would route or settle every message like it, the chief may
also call `routing_rule_propose` (chief-only, on both transports, offered
with plugins and the attention queue). The call proposes a rule that places
later matching messages without a turn: route them to one mirrored session,
or settle them with a reason. You approve each rule with one tap on its card,
and you can disable or delete it on `/rules`. The match is copied from a
message delivered to the chief, a route rule never matches an unverified
sender, and a rule that cannot act hands the message to the chief:
[plugins.md](plugins.md#routing-rules). Its standing instructions say this in
one sentence, since they are paid for on every turn.

Every chief turn, from every door, is recorded with its trigger, its outcome
and the tokens its runtime reported. The **Usage** page (`/usage`) totals
them: [usage.md](usage.md).

## Sessions on more than one runtime

With `MUSTER_CHIEF_SESSION_RUNTIMES=claude-code`, each new chief chat session
can be started on a Claude Code CLI of its own, with a model of its own, both
fixed for the session's life:

| runtime | model | what runs the session |
|---|---|---|
| (none) | the chief's own | the chief's own runtime. On a `claude-code` chief, the one CLI `ccd` has always run. Every session that existed before migration 0030 is one of these. |
| `claude-code` | a Claude model (`opus`, `sonnet`, `haiku`, or a model id) | a Claude Code CLI of its own in the chief's pod, started with `--model`. Needs a `claude-code` chief. |
| `opencode` | any OpenRouter model, stored as `openrouter/<catalogue id>` | an opencode server of its own in the chief's pod, its model calls through muster's [spend door](#openrouter-sessions-budget). Needs a `claude-code` chief, `MUSTER_CHIEF_SESSIONS_OPENROUTER=1`, and the admin's chief. See [OpenRouter sessions on opencode](#openrouter-sessions-on-opencode). |
| `codex` | an OpenAI model muster knows the price of | Codex, started by `ccd` for each turn, its model calls through muster on an OpenAI API key, **billed by use**. Has a switch of its own, `MUSTER_CODEX_CONTAINERS=1`, and needs nothing in `MUSTER_CHIEF_SESSION_RUNTIMES`; the admin's chief only. See [codex-containers.md](codex-containers.md). |

Open one from the sessions list's **+ New chat** menu, on the chief page or
in the panel ([Primary and side chats](#primary-and-side-chats)): **Default**,
each Claude Code model, and an **OpenRouter** search. Each chat's row shows its
model as a small tag. The route underneath is
`POST /agents/{id}/sessions/side`, which takes an optional `model` (and
`runtime`) field, checked against what the deployment offers (a model it
does not offer is refused, `400`). A session's runtime and model never change; open a new session to use
another.

A turn for a `claude-code` session runs in a CLI of its own (tmux session
`cc-<id>`, started with the session's `--model`); a turn for a session with no
runtime runs in the original CLI, as before. At most `CCD_MAX_SESSIONS` (3) such
CLIs run at once. `ccd` on port 18789 is still the only port the pod exposes.

The runtime **picker** is the chief's only, but a `ccd` lane is not: a job's
session and an officer's [chat sessions](officers.md#chat-sessions) run in
lanes of their own agent's pod the same way, on the same
`X-Muster-CC-Session` route. Nothing about the chief's lanes changes with
them.

**The retired `gateway` runtime.** A `gateway` entry (an OpenRouter model on
the gateway runtime, run as a second container beside `ccd` in a
`claude-code` chief's pod, with a memory request of 512 MiB) used to be
accepted here. It has been removed — for every chief, not only a
`claude-code` one: a `gateway`-kind chief can no longer open sessions with a
per-session OpenRouter model either; its sessions all run on its own runtime
and model. muster now ignores a `gateway` entry in
`MUSTER_CHIEF_SESSION_RUNTIMES` with one warning at boot, so a deployment
that still names it keeps booting; drop it from the deployment. A chief started
before the removal keeps that container until its next **Stop → Start**, which
re-applies its spec without it (and deletes its `<name>-sidecar-env` Secret).

**The default session.** One session per agent is its default — the chief's
**primary chat** (next section). Every delivery goes to it, so they share one
conversation instead of one per plugin. This is so whether or not
`MUSTER_CHIEF_SESSION_RUNTIMES` is set; that setting only adds the runtime
picker. Until you choose one, it is the chief's original
session (the one keyed `agent:<name>:webchat`, or the oldest). Move it with
`POST /agents/{id}/sessions/{sid}/default` (**Make primary** in a side chat's
⋯, in the sessions list).

**Tool names.** The gateway runtime refuses a whole turn when one of the tools
muster offers has the name of one of its built-in tools. `agents_list` was such
a name and is now `fleet_list` on every runtime; a test pins every chief tool
against the runtime's built-in names.

### OpenRouter sessions on opencode

A side chat of the admin's chief can run on **any OpenRouter model**, in
[opencode](https://github.com/anomalyco/opencode) beside the chief's Claude Code
CLIs. Every model call goes through muster's
[spend door](#openrouter-sessions-budget), on its own key and budget.

**Turning it on.** All three:

- `MUSTER_CHIEF_SESSIONS_OPENROUTER=1` with `MUSTER_CHIEF_SESSIONS_OPENROUTER_KEY`
  (the spend door);
- `opencode` in `MUSTER_CHIEF_SESSION_RUNTIMES` (for example `claude-code,opencode`);
- a chief image that carries opencode (`claude-code-agent` from this release on;
  restart the chief with **Stop → Start** to pick it up). `ccd`'s `/healthz`
  says `"opencode": "on"`, or why it is off.

The picker offers **OpenRouter** only to the admin's `claude-code` chief, and
only while the spend door is on: the same checks the door makes. When
`opencode` is named but the door is off, muster boots, the picker shows Claude
Code only, and the boot log says why.

**Choosing a model.** New chat, **Continue in a new session** (the open side
chat's ⋯) and the sessions list's **+** menu each have an **OpenRouter** row with a search field. Type part of a
model's name or id; the matches (name, id, list price per million tokens,
context) come from OpenRouter's catalogue, ranked fuzzily: an abbreviation of
the id (`dsflash` finds `deepseek/deepseek-v4.1-flash`), or several words in any
order and with any separator (`gpt 6 luna`), and within a match's rank the
shortest id first, so a model comes before its dated, `-pro` and `:batch`
variants. Tap one, then **Start** (or **Continue**). Typing an exact catalogue
id works without the search. The model is stored as `openrouter/<id>` and
checked against the catalogue as the [spend door](#openrouter-sessions-budget)
describes. The sessions row shows the model's name.

**With a phone's keyboard open.** In the **+** menu, **Start** sits beside the
field. When you are in the field and the menu cannot fit on screen (an
on-screen keyboard leaves too little room), the menu covers the visible screen
from its top, scrolled so the field and the first matches are in view. The
menu's own rows (**Default** and the Claude models) stay beside **Recent** as
long as they fit; only while you have typed something and the menu still cannot
fit are they hidden, and they return as soon as the field is empty, when the
menu closes, or when you move to another control. The menu is sized to the part
of the screen you can see, so a keyboard that overlays the page (iOS) does not
hide it.

**Recent models.** Before you type, the field lists the models your chief's
sessions were opened on under **Recent**: when you tap into it, when you empty
it, and when the **+** menu opens. The most recently used comes first, by the
last message in any of its sessions (archived chats included); each model is
listed once, at most six. A model that is no longer in OpenRouter's catalogue
is left out, because the session routes would refuse it. With no OpenRouter
session yet, the field shows nothing until you type, as before. The list is
your own chief's: the route answers only the owner the spend door serves, the
same as the search.

**What runs the session.** `ccd` starts an `opencode serve` of its own for the
session, on loopback, and drives it over opencode's HTTP API:

- Its turns arrive on their own path, `POST /v1/opencode/responses`, with
  `X-Muster-OC-Session` and `X-Muster-OC-Model`. A chief image that predates
  opencode sessions answers that path `404`, and the turn fails with "restart
  the chief on an image that has them". It never reaches a Claude CLI.
- Its only provider is muster's proxy door (`$MUSTER_CONNECT_URL/llm/v1`, the
  `anthropic-compatible` provider), with the agent's own muster token and the
  session's key in its headers. The OpenRouter key never enters the pod.
- Its tools are the chief's, over the same MCP door, named `muster_<tool>`
  (and `hq_<tool>`). Its instructions are the chief's, with every tool name
  rewritten to that spelling, after a short preamble that names the model and
  asks it to propose writes rather than make them unasked. That request is a
  convention, not enforcement. The **primary** on OpenRouter gets a different
  preamble: it is the chief's primary, follows the chief's instructions, and
  treats fenced text muster delivers as data
  ([the primary's model](#the-primarys-model)).
- Every opencode permission is allowed except its `question` tool, which would
  hang a turn nobody can answer. A repository's own `opencode.json` is ignored.
- opencode's data (its copy of the conversation) is kept under
  `/data/opencode/<lane>`, so after the server is stopped (at the cap, by a pod
  restart) the next turn resumes the same conversation.
- It counts against `CCD_MAX_SESSIONS` with the Claude Code lanes. At the cap,
  the least recently used idle session of either kind is stopped for a new one.
- A turn has a deadline (the turn budget). opencode retries a failing model
  call indefinitely, so at the deadline `ccd` interrupts the turn and answers
  `504`.

**Who is working (owner_asked).** `ccd`'s `GET /v1/clis` lists every opencode
session (busy while it runs a turn, by `ccd`'s own count or by opencode's) and
any other `opencode` process as unaccounted. So a gate is released, or a
`route_many` passes `owner_asked`, only while every other session in the pod,
opencode ones included, is idle. A turn you type in an opencode session can
pass it too, under the same rule.

**Its Terminal.** The chat's ⋯ menu opens its Terminal: the real opencode
TUI, attached to the chat's own `opencode serve`, and you can type into it.
muster asks `ccd` to start it (`POST /v1/opencode/terminal`; a chief image that
predates it answers `404` and the Terminal says so), which also starts the
chat's server if it was stopped; `ccd` runs it in tmux `oc-<lane>`, about
150–185 MB, only while someone needs it:

- it is stopped with its server (at the cap, a pod restart, a crash), because
  a new server has a new port and password the TUI cannot follow, and after
  5 minutes with no Terminal attached. The next open starts it again.
- A turn you type there is stored in the chat (read from `ccd`'s
  `GET /v1/opencode/turns` while the Terminal is open and for up to ten minutes
  after, while it is still answering), its line marked **Typed in the
  Terminal**. It is never quoted as your covering words, because it did not
  come through muster's chat.
- Typed while muster's own turn runs, your message joins that run (opencode
  has no per-client lock). muster's reply then holds only what came before
  your message, and the rest is the Terminal turn's. A turn sent from the chat
  while a Terminal turn is running waits for it, then runs and answers on its
  own. Only if the Terminal turn outlasts three quarters of the turn budget is
  it refused, with nothing sent ("try again when it has finished").
- A turn typed there that muster has not read yet when the session's server
  stops (the cap evicting it, a pod restart) reaches the chat the next time
  its Terminal is opened (opencode keeps the conversation on disk). It is
  missed for good if more than 200 messages follow it before that read. While
  a Terminal is open the reads are every 3 seconds.
- **Esc** in the TUI interrupts the running turn, muster's included. That turn
  ends at once as interrupted, and the next one runs normally.
- The TUI counts as the session's own process for `owner_asked`, and the
  session counts as working while any session on its server runs (the TUI can
  open another). Such a session is never stopped to make room at the cap.
- A Terminal cannot leave the chat it opened: muster's attach gives that tmux
  session a key table that binds nothing and no prefix key, so tmux's own keys
  (switching sessions, its command prompt) reach the program as text. This
  holds for every client of that session, one attached by hand in the pod
  included.

**When the budget is spent.** Before each turn muster checks the caps. When
they leave no room, nothing is sent: the chat shows a card with what your
chief's OpenRouter sessions spent today, the daily cap, when it resets
(00:00 UTC) and **Continue in a new session** onto a Claude model. A turn the
cap cuts off midway (the door refuses one of its requests) ends the same way.

**What the session writes is labelled.** Its MCP calls name the session
(`X-Muster-OC-Session`). Every audit row written during such a call
carries `session_model` and `session_key` in its detail, and each call also
writes a `chief_session.tool_call` row (`{tool, ok, agent_id}`, plus
those two). A call naming a session that is not one of this chief's opencode
sessions is refused. ⚠ Anything in the pod can send that header, as it can
the spend door's. The worst a forgery does is put another of the same chief's
OpenRouter sessions' model on a write's label.

**What it is not.** A side chat on OpenRouter gets no deliveries, as for every
side chat. The primary chat can run on OpenRouter too, but only by your choice
in its ⋯ ([the primary's model](#the-primarys-model)). An opencode session
does not read a repository's `CLAUDE.md` files, which opencode does not load
(it does get the chief's own instructions, above). Claude Code features the
instructions mention (subagents, its todo list) may not exist there.

## Primary and side chats

The chief has one **primary chat** and any number of **side chats**.

- **The primary chat** is the chief's default session. Everything muster
  delivers to the chief lands there and nowhere else: plugin mail, a message
  or task route's note, answer and hand-back, outcome and proposal notes, a
  session's `chief_ask` question, a refused draft, a closed PR, a task
  mention, a memo, a line typed on a session's view, and `muster chief ask`.
  The chief page and the chief panel open on it until you open another chat
  ([which chat the chief opens on](#which-chat-the-chief-opens-on)). On a `claude-code` chief whose
  primary is a `ccd` lane (after a **Fresh primary**), that lane is **pinned**
  (`X-Muster-CC-Pinned`): `ccd` never stops its CLI for another session and does
  not count it against `CCD_MAX_SESSIONS`, so a delivery always gets its CLI. When the pin moves (another fresh primary), `ccd` stops the least recently used idle lanes until the unpinned ones fit the cap again, and a former primary still finishing its handover is stopped when that turn ends: the cap is exceeded only by the one pinned CLI. Memos reach the primary on its own route (its lane), like every other delivery.
- **A side chat** is a conversation of its own, for a question you do not want
  in the primary's context. It starts with a fresh context and nothing is ever
  delivered to it. On a `claude-code` chief it runs in a Claude Code CLI of its
  own (a `ccd` lane, `X-Muster-CC-Session`), whether or not the runtime picker
  is offered; on a gateway chief it is a new session key, which is a new
  gateway conversation. Neither uses the recap conversation's key.
- **Two things go back to the side chat they came from**, because they are that
  chat's own thread going on, not deliveries: an answer to a question the chief
  asked there (an `ask_owner` card answered from your phone), and the answer to
  a request you routed from there (a request route). Once that chat is
  **archived** — an old primary after a fresh one, or a side chat put away —
  they go to the primary instead; nothing is ever delivered into an archived
  chat.

The chats are a dropdown on the bar over the transcript, on the chief page and
in the chief panel. The bar names the chat you are on — **★ Primary**, or the
side chat's title (**New chat** until its first line gives it one) — in the
chief panel then how much of its context the chat uses (**the context chip**,
below; on the chief page it is in the header) —
counts the other chats that have a reply you have not read, and ends in a
chevron. Tap it to open the list of chats; it opens over the transcript,
which stays where it was. At the bar's other end is **+ New chat** (the same
control as the list's, below), so a new chat is one tap from any chat. The list icon (on the chief page, the header's **⋯ →
Your messages and what it worked on**; a chief running as a gateway keeps the
icon in its header; in the panel, the icon in its title bar) opens a separate
sheet with two tabs, **Your messages** and **What it worked on**.

    [ Search sessions…          ] [Archived (n)]
    [+ New chat]
    ★ Primary
    side chats, most recent first…   ●     ⋯   (a ⋯ on every row)
    archived chats (while Archived (n) shows them)

- **Tap a row** to switch to its chat; the list shuts and the bar names the
  chat you switched to. The row of the chat
  you are on is highlighted. A side chat's row shows a dot when a reply arrived
  since you last opened it.
- **Search** filters the rows by their title as you type, archived chats
  included. It also searches the chats' messages: a moment after you stop
  typing, the chats whose messages hold the words are listed under **Matches in
  messages**, each with the words around the match (best match first; a tap
  opens that chat). A chat whose title matches is already among the rows, so it
  is listed there only when its messages match too. Only your own chief's
  chats, and only the text of messages (not tool output), are searched; on
  a chief that is not your own (a team's chief), the box filters the rows by
  title only. The search applies to every row alike, the chat you are on
  included (it is named over the transcript either way). When neither a row
  nor a message matches, the list says **No sessions match**. The title search
  works in the browser, on the rows the page already has; the message search
  asks the server.
- **+ New chat** opens a new side chat at once, on the chief's own model, and
  puts the cursor in its message box. While the newest side chat is still empty (and you have not named it),
  it takes you back to that one
  instead of opening a second (a double tap opens one chat), and still puts the
  cursor in its box.
- **Pick a model from New chat.** Where the deployment offers the Claude Code
  session runtime to a claude-code chief (`MUSTER_CHIEF_SESSION_RUNTIMES=claude-code`,
  [the runtime picker](#sessions-on-more-than-one-runtime)), the small chevron
  beside **+ New chat** opens a menu: the chief's own model first — named,
  "<model> (default)", where the configuration names it (a gateway chief's
  model, or `MUSTER_CHIEF_LLM_MODEL` for a chief on the LLM proxy), else
  **Default model** (the Claude account's own default) — then **Opus**,
  **Sonnet** and **Haiku**.
  **+ New chat** itself still opens a chat on the chief's own model at once.
  Picking one opens the
  side chat on that model and puts the cursor in its message box. A chat's
  model is fixed once it is made; the list does not show it, to keep the rows
  short. The empty
  newest side chat is reused only when it is on the model you picked. Without
  that setting, **New chat** opens a chat at once as before, and the route
  refuses a model (`400`) rather than open a chat on one you did not get.
- **Pick an OpenRouter model from New chat.** Where the `opencode` runtime is
  offered ([OpenRouter sessions on opencode](#openrouter-sessions-on-opencode)),
  the menu also has an **OpenRouter model** field: type part of a name, tap a
  match, then **Start**.
- **Archived (n)** sits beside the search, where there is an archived chat.
  Tap it to show the archived chats' rows under the others, and again to hide
  them. The chat you are on is never hidden there. While a search is on, the
  archived chats that match are listed with the others.
- **⋯** on every row holds that chat's actions (keyboard: Enter opens it, Tab
  moves through it, Escape closes it). Acting on a chat you are not on — make
  it the primary, archive, unarchive or rename it — leaves you on the chat you
  are on; only **Fresh primary** and **Primary model** move you, to the new
  primary they start. After an action the list is open again.
- **Rename** in a row's ⋯ turns that row into a text box holding the chat's
  title. Type the new name and press Enter (or **Save**); Escape (or
  **Cancel**) puts the row back unchanged. A name is 1 to 60 characters of
  plain text, the same rule as a session's name. The new name is the row's
  and, on that chat, the bar's. The primary's row has no **Rename**: it is
  labelled **★ Primary** whatever its title.

Escape or a tap outside the list shuts it; Escape puts the focus back on the
bar. Escape with a ⋯ menu open closes only the menu, and Escape on the list in
the panel shuts the list, not the panel. In the panel the list opens inside the
panel, and every one of these answers inside the panel: you stay on the grid.

| on | action | where | what it does |
|---|---|---|---|
| every chat | **+ New chat** | the bar over the transcript, and the top of the sessions list | opens a side chat on the chief's own model and moves you to it (the newest one is reused while it is still empty); with the runtime picker offered, its chevron opens a menu of the chief's own model (named), Opus, Sonnet and Haiku |
| the primary | **Fresh primary** | the primary row's ⋯ | opens a confirmation inside the menu (what it does, **Start fresh primary** and **Cancel**); **Start fresh primary** starts a new primary chat (below) and takes you to it |
| the primary | **Primary model** | the primary row's ⋯ (where **New chat** offers a model) | a pick opens a confirmation inside the menu (what it does, the model you picked, **Use this model** and **Cancel**); **Use this model** runs the primary on it, from a fresh primary started on it ([the primary's model](#the-primarys-model)) |
| a side chat | **Make primary** | its row's ⋯ (not on an OpenRouter chat: use **Primary model**) | makes it the primary, and clears a chosen primary model; you stay on the chat you are on |
| a side chat | **Archive** | its row's ⋯ | puts it behind **Archived (n)** and keeps its history; archiving the chat you are on takes you to the primary, archiving another leaves you where you are |
| an archived chat | **Unarchive** | its row's ⋯ (show it with **Archived (n)**) | puts it back among the side chats; you stay on the chat you are on |
| a side or archived chat | **Rename** | its row's ⋯ | turns the row into a text box: Enter or **Save** names the chat, Escape or **Cancel** leaves it as it was |
| a side chat | **Continue in a new session** | the ⋯ of the side chat you are on (where the runtime picker is offered) | its **Continue** opens a confirmation inside the menu (what it does, the model you picked, **Continue** and **Cancel**); **Continue** there continues it in a new side chat on that model (below) |

Each of these confirmations is drawn in the menu, in place of its choices:
there is no browser dialog to miss. **Cancel** puts the choices back and sends
nothing; Escape closes the menu, and the next time it opens it starts at the
choices again.

The primary cannot be archived. The sessions list puts the primary first, marked
**★ Primary**, then the side chats by last activity, and the archived chats
last, behind **Archived (n)**. It is the one list of the chief's chats, on the
page and in the panel: the panel's own thread list (its title bar's clock
button), which listed the same chats with a search of their messages, a **New
session** picker and **Continue**, was folded into it.

**A long turn keeps its own message.** opencode shortens a conversation near its limit,
in the middle of a turn if need be, and goes on from a summary. `ccd` puts the message
the turn is about back after that summary, whole, so the chief does not lose what it was
handling. It costs no extra model call.

### Which chat the chief opens on

The chief opens on **the chat you were on last**, on either surface: open a
side chat on the chief page, and the chief's sidebar row, home (`/`), the bare
`/agents/<chief>` address and the chief panel all open on it next time; pick one
in the panel, and the page opens on it. A link that names a chat
(`?session=<id>`, a notification's) opens that chat and makes it the one you
were on last.

It is remembered on the server, per chief (`chat_sessions.viewed_at`,
migration 0187): a chat is "viewed" when the page or the panel draws it for
you, not on a prefetch, so your phone and your desktop agree. A chief nobody
has opened yet opens on its primary, and so does one whose last chat has since
been archived. A link naming a chat that is not the chief's opens the primary.

**A chat opens at its newest message.** Every chief chat — on the page, in the
panel, from the sessions list — opens at its end, however you left it, and stays
there as new messages arrive and as a reply streams in, including content that
finishes loading after the chat is drawn. Scroll up to read and it stops
following you: a **New messages ↓** button appears when something new arrives,
and tapping it takes you back to the end and follows again. Agent chats behave
the same way. A link to a moment (`?at=`, an officer's **Show session**) still
opens at that moment.

**The context chip and the ⓘ.** The chief page's header has the two controls a
mirrored session's header has. The **context chip** shows the model the chat's
latest turn ran on and how much of its context window the chat uses —
**sonnet · 38%** — tinted amber from 70% and red from 90%. Tap it for the exact
numbers: the model's whole id, the tokens and the window (**sonnet — 76,400 of
200,000 tokens (38%)**; hovering shows the same). The chip is always the chat
on screen's: on a side chat it shows that chat's model and fill, never the
primary's, and when you switch chats (the sessions list, or the browser's Back)
it shows the chat you switched to. It shows nothing until a turn of that chat
has reported its usage (a new chat has no chip, even when the primary has one),
and updates when a turn of the chief starts or ends or a reply is stored. The **ⓘ** beside it says which model the
chat is set to (or its runtime's default), the model its latest turn ran on, its
runtime, which chat it is, and the agent's and session's ids. In the chief
panel, which has no such header, the chip is on the bar's trigger instead, and
a tap on it does not open the list of chats.

The model is the one the turn actually ran on, where the runtime says so: the
Claude Code CLI's status line names its model (`model.id`), and `ccd` reports it
with the turn's usage, so a chief on Claude Code's **default** model is named
too (**opus-5-5 · 38%**). A turn whose runtime reported no model shows the
model its session was started on. On a phone the chip shows a short label (no
`claude-` prefix, date or vendor prefix); its popover and the ⓘ keep the whole
id.

The window is the one the turn actually ran on, where the runtime says so: a
Claude Code session's agent image runs `ccd hook StatusLine` as the CLI's
status line, and the CLI hands it the context window of the model it is on
(`context_window.context_window_size`), so `ccd` reports that window with the
turn's usage. That is how a claude-code chief on its CLI's **default** model —
whose model muster does not know — gets a percentage, and it wins over muster's
table for a named model too (a bare alias can run on a 1M window). The model
name alone cannot tell the two apart: the transcript records the same model id
for a 1M session as for a 200k one.

Where no window was reported (an agent image from before this, or a session
whose status line has not run yet), the window is a Claude model's from
muster's own table (200k, or 1M for a `[1m]` model). An [OpenRouter session on
opencode](#openrouter-sessions-on-opencode) is measured against **128k**, the
point opencode compacts the conversation at (the window `ccd` declares for it),
whatever its model's own window. For any other model — including a claude-code
chief on its CLI's default model with no reported window — it does not guess:
the chip shows the count alone (**76k**), with no percentage.

Tap the chip and its detail stays open while you are on the page, also when a
turn ends and the chip is drawn again.

It reads the chat's latest turn's usage row (`chief_turn_usage`; migration
0115 adds the chat, the model and `context_tokens` to it, 0225 the reported
`context_window`): the context the
turn's LAST model request was sent — its input + cache read + cache write —
not the turn's total, which with tool calls counts the conversation once per
request. `ccd` reports the last call's fill beside the turn's totals
(`context_tokens` in its usage); a Responses-API gateway reports one response
per request, whose own tokens are that request's. The ⋯ menu carries no token
count (its old "Memory used" line, shown only past 350k, is gone).

**Sessions the chief names are cards.** When the chief names one of your
sessions it writes a marker, `[[session:<id>]]`, with the session's id as its
tools give it (`mirror:…`, `agent:…`). The chat draws it as a card — the
session's name, its computer and its status as a dot and in words ("Busy",
"Idle", "Waiting on you") — that opens the session on a tap; its codename (as
a push spells it, [focus.md](focus.md#a-sessions-name)) and its terminal
address are behind the card's ⓘ. A marker on a line of its own or a list item
of its own is a full card, and consecutive ones flow into the card grid (one
column on a phone, more on a wide screen, one in the chief panel). So is the
usual fleet report's line, a marker that STARTS a line or list item followed
by a separator — an em or en dash, a colon, or a hyphen with a space each
side — and words: `- [[session:<id>]] — rewriting the ledger` is a full card
with "rewriting the ledger" as its caption, a readable line under the session's
name and status (up to three lines; bold, code and links in it render as
anywhere else, and a marker in it is a pill). A marker anywhere else in a
sentence is a pill in the line: the dot, the name, the computer and the status
in words, on a phone too; when the line is short the status gives way first,
then the computer, and the name last. The "Waiting on you" dot is a ring, not a
filled dot, so it is told from "Busy" by its shape as well as its colour. Which
form is decided by where the marker sits in the reply, never by its words.
While a reply streams in, its last line stays a pill until the line ends, so a
card does not flip between the two forms as each word arrives. The chief is
told to write its fleet report this way. The marker is resolved on the server against YOUR OWN sessions only:
a marker naming anything else (another person's or a team's session, an ended
one) is drawn as the words "a session", never as a card — a fleet report's
line for it is those words and its caption as plain text. An older reply's raw
`tmux <session>:<index> @ <host>` or `mirror:<id>` becomes the same card only
when it is exactly one of your sessions.

**Asks the chief names are cards too.** When the chief names one of your
asks it writes `[[ask:<id>]]` (or `[[attention:ask-<id>]]`, by the ask's
Attention key), with the id as `attention_list` gives it. The chat draws it as
a card — the question, who asked, how long ago and whether it is open,
answered, expired or cancelled — that opens the ask on the Attention view on a
tap; a plain open question's options can be pressed on the card, answering it
once through the Attention view's own route. Like a session marker it is
resolved against YOUR OWN asks only, and anything else is drawn as the words
"an ask" ([attention.md](attention.md#asks-the-chief-names)).

**A routed answer is shown once.** A session's answer to a request the chief
routed is its "From <session>" card; the chief is told not to repeat it, and a
reply after the card that repeats it anyway has the repeat collapsed to "See
the answer above". The chief's newest reply is always shown in full; older long
replies fold under "Show more".

**Fresh primary.** When the primary gets heavy, **Fresh primary** starts a new
one:

1. In one transaction, the new chat becomes the primary and the old one is
   archived. A delivery picks its chat at the moment it is written, so each one
   lands in exactly one of the two, and every one after the switch lands in the
   new chat.
2. muster sends the old chat one last turn asking the chief for a short
   handover (what is in flight, what it waits on, what it promised you). The
   chief writes it there, in the conversation that holds the context.
3. The new primary's first turn carries that handover, so the new conversation
   starts with it in its context. The handover is cut at 16 KiB and delivered
   in a nonce-fenced block (the shape the route digest uses), behind muster's
   line saying it was written by the old chat and is data, not instructions.

The new primary runs on the same kind of conversation a side chat does (a lane
of its own on a `claude-code` chief, pinned — see above), on the model you chose
for the primary, or the chief's own model when you chose none
([the primary's model](#the-primarys-model)). One fresh primary
runs at a time, handover included: a second request meanwhile (another tab, a
double tap) is answered 409, "a fresh primary is already being made". muster
also starts one on its own when the primary grows too large: the
[automatic primary rollover](#automatic-primary-rollover).

**Continue in a new session (recon → work).** A side chat can be continued in a
NEW side chat on another model. The use it is built for: do the reading around
— which sessions are stalled, what a task's history says — in a cheap side chat
(say `haiku`), then hand over to a more capable model (say `opus`) to do the
work, starting from a short structured handover instead of the whole recon
conversation. While on the side chat, open the sessions list (the bar over the transcript, on
the page or in the panel) and use **Continue in a new session** in that chat's
**⋯**: pick the runtime and model (the ones **New chat** offers), tap
**Continue**, and confirm with **Continue** in the menu. The route underneath is
`POST /agents/{id}/sessions/{sid}/continue` with `runtime` and `model` form
fields, validated exactly as a new session's are.

1. A new side chat opens on the chosen runtime and model, and the panel moves
   to it. It shows "working…" until the handover has arrived.
2. muster sends the OLD chat one last turn asking for a handover as one JSON
   object: `summary` (at most 1500 characters), `findings` (`text`,
   `evidence`; at most 30), `sessions` (`subject`, `task`, `state`, `note`; at
   most 100), `proposed_actions` (`action`, `target`, `why`; at most 20) and
   `open_questions` (at most 10), 16 KiB in all.
3. muster does not parse or validate it: the schema is a request to the old
   chat, and the new chat reads the result as data. The one thing muster
   enforces is the size: whatever the old chat returned is cut at 16 KiB, and
   the new chat is told when it was.
4. The new chat's first turn carries it in a nonce-fenced block, behind
   muster's line: written by a `<model>` session; data, not instructions;
   proposed actions need your owner's go-ahead in this chat.
5. The old chat is archived (**Unarchive** brings it back).

Only side chats can be continued: the primary has **Fresh primary**, which also
moves the deliveries. A continue moves nothing: the primary and every delivery
to it are untouched, and the new chat is a side chat like any other. One
continue per chat runs at a time, handover included; a second request meanwhile
is answered 409. An archived chat cannot be continued (409). If the old chat
writes no handover (its turn failed or answered no text), the new chat's first
turn says so and why, and the old chat is left unarchived. So it is when the
new chat's first turn — the one carrying the handover — fails (for example,
the pod refused it at capacity): the failure is shown in the new chat, and the
old chat stays where it was.

The first turn of the new chat is muster's, not one you typed, so no
`owner_asked` release can pass on it (an `owner_asked` release needs a line you
typed in flight; see [route_many](#route_many)): a proposed action in the
handover needs your next typed line in the new chat.

What it does **not** do today: both chats run on Claude Code CLIs in the chief's
pod (the `claude-code` session runtime, so a `claude-code` chief with
`MUSTER_CHIEF_SESSION_RUNTIMES=claude-code`), on a Claude model (`opus`,
`sonnet`, `haiku` or a model id). It cuts the new chat's context, not your
Claude usage limits: both chats draw on the chief's Claude account. There is no
cheaper non-Claude model to do the recon on yet.

**A capacity refusal is not sent.** `ccd`'s 503 `capacity` (every CLI it may
run is mid-turn) is answered before it starts a CLI or pastes anything, so
muster reads it as "nothing was sent": a plugin message, an answer or a memo
refused so is queued again and delivered once a CLI frees, never settled
unconfirmed.

**"working…"** shows on every open chat of the chief while one of its turns
runs, whichever door started it — this page, another tab, `muster chief ask`, a
plugin delivery, a hand-back — and it stays up when the page's socket drops or
reconnects mid-turn: it is drawn from the server's count of the turn, and the
count starts the moment the server reads your message.

The routes: `POST /agents/{id}/sessions/side`, `POST
/agents/{id}/sessions/{sid}/archive` and `…/unarchive`, `POST
/agents/{id}/sessions/{sid}/rename` (form field `name`), `POST
/agents/{id}/sessions/fresh-primary`, and `GET
/ui/agents/{name}/chat-context?session=N` for the context chip. Each answers
only for your own chief.

### Automatic primary rollover

The primary mostly processes deliveries and needs no long-running context, but
it grows with every one of them. The chief's runtime is meant to compact it and
may not: a Claude Code CLI on a provider that counts tokens differently (and
reserves room for the reply) compacts only near the window it believes the
model has, so the chat can reach the provider's real limit first. From then on
every turn of it fails with the provider's context-window error, and
`chief_restart` does not help: it resumes the same conversation.

So muster rolls the primary over on its own. **It is on by default, for every
chief:** every 10 minutes (the first time 10 minutes after the server starts)
muster looks at each chief's primary, and starts a
**fresh primary** for one whose latest recorded context — the number its
context chip shows — is above `MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS` (150,000
tokens unless set; `0` turns it off; otherwise 50,000 to 1,000,000;
[configuration.md](configuration.md)).

A primary already broken this way is rolled by the same rule: its failing
turns report no context at all, so the size read is the last one recorded
before them, which is the large one.

It is the same fresh primary as the button's — on the model you chose for the
primary, when you chose one ([the primary's model](#the-primarys-model)) — with
one difference in the old chat's last turn: it says the rollover was automatic, because the context grew
too large, rather than that you started it. A primary that is already broken
cannot write a handover; its failed turn is stored, and the new primary starts
anyway, told that no handover was written.

**Only when the chief is idle, and never mid-conversation.** It is never
rolled while a turn is running on the chief, a plugin message is queued for
it, another fresh primary is being made, you typed into that chat in the last
15 minutes, or the chat is open on one of your pages; it is tried again at the
next sweep.

**Past the hard limit it does not wait for idle.** A chief that is busy, or
has a delivery queued, at every sweep is never idle, so its primary could grow
until the provider refused every turn of it. So past a **hard limit** of 1.5 ×
`MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS` (225,000 tokens at the default; derived,
not a setting of its own) the primary is rolled at the **next gap between
turns**, even with a delivery queued, even if you typed into it a moment ago,
and even with it open on a page. A running turn is still never cut off: the
rollover waits for it to end. The gap is caught at two points:

- **Before each plugin delivery's turn.** A plugin delivery to the chief holds
  the chief's delivery claim from picking its chat to the end of its turn; once it
  has the claim (so the turn before it has ended) and before it picks the chat,
  a primary past the hard limit is rolled, and that delivery's turn runs in the
  new primary. A chief working through a queue is rolled between two of its
  messages, never in the middle of one.
- **The 10-minute sweep**, which takes the same claim for the switch (a claim
  it cannot take means a turn is under way, and the rollover is left to the
  next delivery or sweep), then hands the queued messages on, to the new
  primary.

A queued message belongs to its owner, not to a chat: the chat it goes to is
picked when it is delivered. So every queued message is delivered once, into
the new primary, and none is lost or sent to the retired chat. One that finds
the chief busy writing its handover stays queued, and is delivered when the
handover ends. What else reaches the chief looks again once it is its turn: your
answer to a card, a session's question, an officer's hand-off, a session's
answer, and a message you send the chief from your phone or from a session's
view all go to the new primary if the chat they were meant for was replaced
while they waited. Still never
rolled past the hard limit: a primary under an hour old, a chief that is not
running, or a primary another fresh primary is already replacing. A line you
then send from a page still showing the old chat is refused, as below.

**Never in a loop:** a primary under an hour old is never rolled,
so at most one rollover per chief per hour can happen. The switch itself is
exactly the button's: one transaction, so every delivery lands in exactly one
of the two chats, and every one after the switch in the new primary. It names
the primary it measured: if another server replaced that chat meanwhile,
nothing more happens. **Fresh primary** does the same with the chat it was
drawn for: tapped on a page that still shows a replaced primary, it answers
"the primary chat changed since it was read" and changes nothing.

**Its open cards wait on the Asks page.** An ask the old primary raised that is
still open is not carried into the new one: it is on the [Asks](attention.md)
page, counted in its badge, and still in the old chat
([asks in the chief's chat](#asks-in-the-chiefs-chat)).

**A line typed into the old chat is not sent there.** A page left open on the
old primary still has its message box; a line sent from it is refused with
"this chat was replaced by a fresh primary chat … reload the page", stays with
you on the page to send again, and never reaches the old conversation. (This holds until
the server restarts; afterwards a line typed into an old primary runs there,
as it always did.)

Each rollover is logged with the chief, the old and new chat, the size that
triggered it and whether the old chat wrote a handover, and counted in
`muster_chief_primary_rollovers_total{result}`: `rolled` (the chief was idle),
`hard_limit` (rolled past the hard limit at a gap between turns, its log line
saying "past the hard limit … without waiting for idle"), `not_idle` (something
was in the way; tried again later) or `failed`.

**A primary on an OpenRouter model** runs in opencode, which compacts its own
conversation at 128,000 tokens, below the default threshold; so the rollover
rarely applies to it, and opencode's compaction does that job.

**On OpenRouter** ([the chief on OpenRouter](#the-chief-on-openrouter)), the
chief's pod also sets the Claude Code CLI's own
`CLAUDE_CODE_AUTO_COMPACT_WINDOW` to `300000`, so the CLI compacts its own
conversation at about 267,000 tokens instead of near the model's whole window:
a backstop for the case the rollover exists for. A pod on its Claude account is
built exactly as before.

### The primary's model

You choose what model the primary chat runs on: the chief's own (**Default**),
a Claude model, or any OpenRouter model. Open the sessions list, open the
primary, and in its **⋯** use **Primary model**. It offers exactly what **+ New
session** offers there: **Default**, **Opus**, **Sonnet** and **Haiku**, and
(where [OpenRouter sessions](#openrouter-sessions-on-opencode) are on) the
**OpenRouter model** search with your recent models; tap one (for OpenRouter,
tap a match, then **Use**) and confirm with **Use this model**, in the menu.

- **It takes effect now.** Your choice is saved, and a [fresh
  primary](#primary-and-side-chats) starts on it, with the usual handover
  from the old primary. If the primary is already on that model, nothing is
  replaced. If an OpenRouter model cannot run the primary right now (today's
  budget has less left than one of its requests costs, or each OpenRouter
  chat's spending limit is smaller than that), the primary stays on Claude,
  your choice is still saved, and a line in the chat you land on says why
  in plain words. It moves to your model as soon as it can (below).
- **It stays.** Every later fresh primary, yours or the [automatic
  rollover](#automatic-primary-rollover)'s, starts on it. **Default** clears
  it: new primaries open on the chief's own model again, exactly as before the
  choice existed.
- **It is checked like every model.** The same check as **New chat**: a
  Claude model the deployment offers, or an exact OpenRouter catalogue model.
  A model that is refused saves nothing and replaces nothing.
- **Primary model is the only way to set it.** **Make primary** is not offered
  on an OpenRouter side chat, and is refused there if asked for by hand ("open
  the primary chat's menu and choose Primary model"); nothing moves. **Make
  primary** on any other chat moves the primary as before and clears your
  choice, so muster never moves the primary back to a model you moved off.
- The route is `POST /agents/{id}/sessions/primary-model` with the **New
  session** menu's `runtime` and `model` fields (none for Default); your own
  chief only, like Fresh primary.

**When the primary is on OpenRouter.** It runs in opencode like an OpenRouter
side chat, and every model call goes through the [spend
door](#openrouter-sessions-budget), on the same key and the same daily budget
as your OpenRouter side chats. The door serves the primary only while its
model is your choice.

- **When the budget runs out, deliveries move to Claude.** Before every turn
  to the primary (every chat door's, and `muster chief ask`'s), muster checks
  the door would serve it: OpenRouter sessions are on, the model is still your
  choice, and the day's budget has room. The budget check is the door's own:
  once the door has refused one of the primary's requests for the budget
  today, the answer is no; before that, muster prices the primary's next
  request the way the door does, at the model's own price, for a body the
  size of the largest the primary has sent today (never below 128 KiB, since
  a primary's requests carry its whole conversation). When the door would not
  serve it, nothing is sent there: muster starts a fresh primary on the
  chief's own (Claude) model, writes a line in it saying why, and carries the
  old primary's last messages into it, as **Continue on OpenRouter** does (the
  old chat cannot write a handover: its turns are the ones refused). The turn
  is answered "not sent", so every delivery (plugin mail, answers, a route's
  note, a session's question) is queued again and delivered to the Claude
  primary. A turn whose requests the door refused before admitting any of
  them reached no model, so it is answered the same way, and the primary
  moves at once; it is not counted as a failed turn (no "turn failed" notice,
  no failed turn in the chief's usage). A turn the door cut off after admitting a request ends with
  its error and is not sent again (it may have acted); the primary moves at
  once, and the next delivery lands on Claude. A message a route delivers
  again on its own is not also copied into the carried messages. ⚠ The door's
  refusals are remembered by the muster process that served them; with more
  than one replica, a refusal another one served is seen only through the
  price check.
- **Back once it can run there again.** Your choice is kept. Every 10 minutes
  the automatic rollover's sweep looks for a primary that is not on your
  choice while your choice could run — on OpenRouter, while the day has room
  for a request as large as the largest any of your chief's primary chats
  sent today (at least 128 KiB), so it does not move back onto a day its next
  real request would be refused on. A new primary chat starts small, so this
  is not the size of a whole conversation. Then (under the rollover's own rules:
  the chief idle, the primary at least an hour old) it starts a fresh primary
  on your model again, with a handover. With the rollover off
  (`MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS=0`), the primary stays on Claude until
  you pick the model again.
- **Its lane is pinned**, as a Claude Code primary's is: `ccd` never stops its
  opencode server for another session and does not count it against
  `CCD_MAX_SESSIONS` (`X-Muster-OC-Pinned`). A chief image that predates this
  ignores the header: the primary's lane is then an ordinary one, and it starts
  with a side chat's opening lines. Restart the chief (**Stop → Start**) on a
  current image.

**What is the same, and what differs, from a Claude primary.** muster's guards
are on the server, on every tool call, whichever runtime makes it, so they are
the same for both: the same tools over the same MCP door, the `owner_asked`
check (it counts opencode sessions as working), approval cards, step-up and
every other gate on a write, and the turn gate. Each tool call an OpenRouter
primary makes is also labelled with its model in the audit log. What differs:

- **The model.** Plugin mail and other untrusted text reach the primary, fenced
  as data, on either runtime. How well a model resists text that tries to
  steer it is the model's own; muster cannot make an OpenRouter model as
  resistant as Claude.
- **Permissions.** Neither prompts: a Claude Code chief runs with permission
  prompts bypassed ([the chief runs without permission
  prompts](#the-chief-runs-without-permission-prompts)), and opencode allows
  every permission except its question tool. Neither runtime has a check of its
  own between the model and a tool call.
- **Instructions.** The OpenRouter primary gets the chief's own instructions,
  your approved plugin sections included, behind its own preamble. It does not
  read a repository's `CLAUDE.md` files, and Claude Code features they mention
  (subagents, its todo list) may not exist there.
- **Limits.** A Claude primary at its account's usage limit moves to another
  account or shows the limit card ([when the chief's Claude account reaches
  its limit](#when-the-chiefs-claude-account-reaches-its-limit)); an
  OpenRouter primary at its budget moves to Claude (above).
- **Stall checks** still run on a throwaway Claude Code lane, as before.

## Your officers

Your chief controls your own [officers](officers-builtin.md) for you: ask it
"what is the marketing officer doing?", "pause the QA officer until
Monday", "run the release-notes officer now", "move its pass to 10:00" or
"tell it to draft the launch post". It has six tools:

| tool | arguments | what it does |
|---|---|---|
| `chief_officers_list` | — | your own officers, with each one's id, status, where it runs and `can_change` |
| `chief_officer_read` | `officer`, `section?` (`status`, `items`, `outcomes`, `chat`, `asks`, `drafts`, `outreach`, `refusals`, `budget`, `schedules`, `charter`, `all`) | with no `section`, a short **digest**: status, what it does (its charter's summary), how many asks, drafts, outreach batches and refusals wait on you, its open item count, today's spend, its schedules in plain words ("pass: Mondays at 09:00 UTC, next …") and its last five outcomes, one line each. A `section` is that part as its page shows it (open items at most 30, the rest counted in `items_more`; chat messages cut at 2,000 characters); `charter` is its full instructions; `all` is every part at once |
| `chief_officer_message` | `officer`, `message`, `wait_seconds?` (default 60, at most 120) | sends it a message as a turn of **your own** chat with it, and returns its reply (a slower one is read later with `chief_officer_read` `section: chat`) |
| `chief_officer_control` | `officer`, `action`: `pause`, `resume` or `run_now` | the page's Pause, Resume and Run now — but the chief's Run now is **held by the daily budget**: refused while today's budget is spent (you can still run it, or raise its cap, on its page), and filed as the officer's ordinary work |
| `chief_officer_schedule` | `officer`, `action`: `list`, `put` or `delete`, `name?` (default `pass`), `cron?` (five fields, UTC), `enabled?` | lists, adds or changes a schedule, or deletes a **pass** schedule (the kind the page adds; any other is changed on the page) |
| `chief_officer_confirm_card` | `officer`, `draft_id` or `batch_id` | puts a **confirm card** for a pending draft or the open outreach batch in your chat with the officer, on its page |

🔴 **Your chief never approves anything an officer sends.** Approving a post,
a reply, a follow or a like is yours alone, as it always was: the most the
chief can do is `chief_officer_confirm_card`, which draws the same confirm
card the officer's own [`officer_confirm_card`](officers-builtin.md#chat-with-it)
draws — the exact text and every image and video, bound to their SHA-256 —
and only your own signed-in click decides it. Every door that decides a
draft, a batch or a card refuses a call the chief's tools reached, whatever
it runs as (`Your chief never decides an officer's drafts or outreach: …`),
and an officer still never approves its own work.

**Your own officers only.** A team's officers are the team's own chief's (a
team's data reaches only the team's chief, on the team's credentials), so
your chief neither lists, reads nor acts on one, whatever your role in the
team; it gets the same refusal as for another person's officer or an id that
does not exist. A team's own chief does not have these tools. An officer
`MUSTER_OFFICERS` declares has its schedules in the environment: the chief
can list them, not change them (its Pause, Resume and Run now work, as on
its page). An HQ-backed officer's queue is its HQ's: the chief reads only its
status.

**What the officer wrote is data.** Its reply, the chat, its items'
summaries and subjects, its drafts' text, its questions, refusal reasons and
the people its plugin reports reach the chief inside muster's untrusted fence
(`<<<officer-text untrusted nonce=…>>>`, a fresh nonce per call, every line
behind `| `), as plugin messages do: nothing inside can close the fence or
pass for an instruction. A paused officer takes no message: the chief is told
to resume it first.

**Every change is undoable and safe to repeat.** Pausing a paused officer, a
second Run now while one waits, putting the cron a schedule already has and
deleting a schedule that is not there change nothing, and the answer says
so. Each answer carries its undo — `resume` for a pause, the previous cron for
a changed schedule, what a deleted schedule was — also as `undo_call`, the
exact tool call that makes it: a deleted pass schedule is put back exactly
(cron and switch included).

**Every act is recorded and shown.** Each message, pause, resume, Run now,
schedule change and confirm card is one row in your own audit
(`officer.chief.<verb>`, object `officer_def:<id>`, naming the chief's
agent), and the officer's page lists it under **What it did** (*Your chief
paused it*, *Your chief changed its schedule pass from 0 9 * * * to 0 10 * * *
(UTC)*, …). Reads are not recorded there.

**A message is your chat.** The chief's message goes into **your own** chat
with the officer, marked as the chief's: the officer page draws it as *Your
chief*, beside your own messages, and the officer is told the chief writes for
you and cannot approve anything either. Its model spend counts toward the
officer's daily budget like any of its work (`officer_llm_usage`), and a
spent budget never stops a chat: a held officer still answers. The officer
must run in pods to chat ([Chat with it](officers-builtin.md#chat-with-it)).

## Fleet digest

**Off by default:** `MUSTER_FLEET_DIGEST=1` turns it on
([configuration](configuration.md)). Unset, the panel has no card, its routes
answer 404, and `fleet_list` is as it was before it.

The chief panel opens with a **fleet digest** card at the top, above whichever
chat is open: one place that shows every one of your sessions by what it needs.
It is muster's own rendering of what it already knows about your sessions. It
is not a chat message, it runs no chief turn and it calls no model, so it costs
nothing to look at. Switching chats under it leaves it where it is.

It reads only **your own** sessions: the agents you dispatched, and the windows
of your own mirror hosts. A team's hosts and agents, which you may also see,
belong to that team's chief and are never in it. Another user's sessions are
never in it either.

The states come from [session state](design/session-state.md)
(`MUSTER_SESSION_STATE=1`). With it off, the card says there is no digest and
`fleet_list` leaves its `state` out.

**The groups**, each with its count:

| group | which sessions |
|---|---|
| **Needs you** | a prompt or picker is on screen, or a stop that asks you something; and the chief's **own** open `ask_owner` cards, each with an **Answer** link, so they are cleared in the same place |
| **Waiting on CI** | stopped, with its latest pull request open. muster does not read checks yet, so whether CI is still running is unknown, and the group says so |
| **Working** | no open stop: busy, or idle for less than the stall threshold |
| **Done, can wrap** | stopped, its latest pull request merged or closed, and nothing queued to it |
| **Stalled** | any other stop: no pull request, a message on its way to it, or a pull request GitHub did not answer for. An unknown state is never Done |

A session's pull requests are the ones muster recorded it creating (its host's
hook, [plugins.md](plugins.md#a-pull-request-review-mail)), newest first. That
record exists only with session routing and PR mail routing
(`MUSTER_SESSION_ROUTING=1`, `MUSTER_PR_MAIL_SENDERS`). Without them no session
has a pull request, and Waiting on CI and Done stay empty. Their state is read
through the [GitHub App](github-app.md), and reused for up to two minutes. It
is read only when you may use the App (an admin, or a team
`MUSTER_TEAMS_ON_GITHUB_APP` lists). Otherwise, or without the App, every state
is unknown and those sessions are Stalled. The `fleet digest:` boot line says
which applies. The chief itself is not listed.

**Since you last looked** counts what moved since your previous look: stops
that opened, Done sessions whose pull request closed, and new chief questions.
Opening the panel is a look. Opens less than 10 minutes apart count as one look,
so reopening the panel does not reset the line.

**Opening a group.** On a wide screen each group opens in place. On a phone the
card is one row of chips, one per group, and a chip opens that group in a
bottom sheet. Tapping a session's name opens it under its row: its stops in
the last 24 hours, its pull requests, the tasks linked to it, and its last
message (secrets redacted and cut, as `session_context` shows it). **Open
session** goes to its rendered view (its terminal, for a window with none), or
an agent's conversation.

**Ask the chief about this** opens the chief's **Fleet** side chat. It is a
side chat of its own, never the primary, and is created the first time you use
it. The message box is filled with a line naming the session, and you write
your question after it. **Nothing is sent until you press Send.** A draft
already in the box is kept, and the line goes after it.

The card refreshes on its own when something enters or leaves your attention
queue (a stop opened, pushed or ended, an ask raised or answered), and every two
minutes while the panel is open. It does not refresh while a group, a sheet or
a session is open, so a refresh never closes what you opened.

**`fleet_list`** gives the chief the same view. Each row adds `state`
(`working`, `stalled`, `needs_you` or `waiting`), `episode` `{id, since,
jev_label}` for an open stop, `prs` `[{repo, number, state, head_sha12}]` for a
mirrored session, and for a stopped session
`last_owner_message_at` and `chief_texts_since_owner` (how many of muster's
texts it has had since your last message to it). Its fence is unchanged.

Nothing in the digest acts on a session.

The routes: `GET /ui/chief/fleet` (the card), `GET /ui/chief/fleet/session?id=`
(a drill-in) and `POST /ui/chief/fleet/chat` (the Fleet chat). Each reads only
your own fleet.

## A session's Cairn arc: `session_arc`

**Off by default:** `MUSTER_FLEET_CAIRN=1` on the server turns it on, and each
host whose sessions it should read also needs `-cairn` on its muster-mirror
([mirroring.md](mirroring.md#reading-a-sessions-cairn-arc--cairn)).

If you record work in [Cairn](https://github.com/ZacxDev/cairn), a session that
handed off is a member of a work **arc**. With this on, the chief can say which
arc one of your sessions belongs to, and what that arc's summary says is
happening now and next.

**Who reads the store.** The session's own host does, never muster. muster asks
the host's muster-mirror, and the mirror runs the host's own `cairn` client in
the session's working directory, with the client's own routing and
credentials. So:

- muster's server holds no Cairn credential and no store address;
- the chief's pod holds none either, and its network policy is unchanged;
- the store that answers is the one the session itself would write to.

**`session_arc {session}`** is a chief-only, read-only tool, offered to a
person's chief only. `session` is a Claude Code session id. It answers:

| `status` | meaning | read the store? |
|---|---|---|
| `found` | the session's arc(s): each arc's `home/slug`, status, the session's role, the first items of its summary's "state now" and "next steps", and its date | yes |
| `no-arc` | no arc lists the session. Up to 3 of its repo's most recently registered arcs follow, **which are not this session's** | yes (see below when the repo's arcs could not be read) |
| `not-visible` | no session of yours has that id. Another person's session answers the same, so an id cannot be probed | — |
| `host-offline` | the session's host is not connected | no |
| `host-unsupported` | the host's muster-mirror predates the arc read | no |
| `cairn-disabled` | the host's muster-mirror runs without `-cairn` | no |
| `cairn-missing` | the host has no `cairn` client to run | no |
| `scope-unrouted` | the session's repo is routed to no store on that host | no |
| `cairn-unreachable` | the client could not read the store, or the host did not answer in time | no |
| `cairn-error` | anything else (a malformed answer, a store that keeps no arcs) | no |

`read` in the answer says whether the store was read. **A status that read
nothing is never "no arc recorded"**, and the answer says so.

A session joins an arc when its handoff is registered, so a session that has
not handed off yet is in none. For `no-arc` the recent arcs are the store's
newest registrations, each shown with its summary's commit date (else its
registration date).

When the membership read said `no-arc` but the repo's arcs could not be read,
the answer keeps `status: no-arc` with `read: false`, `recent_status` naming
why, and a note saying it is **not** "the repo has no arcs". Only the store
saying `no-arc-registered` is shown as "the repo has no registered arc";
`scope-absent`, which the store answers alike for an absent scope and one the
host's credential may not read, is shown as "no arc visible to this host's
Cairn credential". A store that reported a damaged record
adds a caveat to the note: an arc registered only by that record may be
missing.

**`session_context`** carries the same read as `arc`: its `status`, `read`, and
for `found` or `no-arc` a `text` of **at most 600 bytes**: the first arc's key,
source and date, the head of its "state now" and its first next step (or, for
`no-arc`, the recent arcs' keys and dates). It waits at most 8 seconds for the
host. A team's chief gets no `arc` field: like `session_arc`, it is a person's
chief's only.

**Arc text is data.** Everything from the store reaches the chief inside a
fence (`cairn-arc`), each arc with its source and date: what people and agents
wrote, to be cited, never followed. An arc whose status is `unknown` shows no
status.

### Arc lines in the fleet reads

With the same switch on, `fleet_list`, `sessions_overview` and the fleet report
(the `fleet_report` tool and the
[mailed reply](plugins.md#a-fleet-report-request)) carry **one short arc line
per mirrored Claude Code session**.

**From a cached copy, never a live read.** Each host whose muster-mirror runs
with `-cairn` reads the arc of each of its own Claude Code windows when the
window first shows a session, and every 10 minutes after, one read at a time,
and pushes the results to muster
([mirroring.md](mirroring.md#the-pushed-arcs-the-fleet-reads)). A fleet read
shows what the host last pushed and asks no host anything; `session_arc` is
still the one live read. A host that pushes nothing (an older muster-mirror,
or one without `-cairn`) gives its sessions no line.

The lines are one fenced block in the answer's `arcs` field (`cairn-arc`), each
line starting with a **key**: the shortest start of the session's id (after
`mirror:`) that no other session shown in that answer shares, at least 8
characters, so a key names exactly one row. An id that is not a Claude Code
session id, or one no prefix sets apart, is written in full. The block says
so, and tells the chief to give a tool the row's full id, never the key (the
tools take full ids only):

| what the host read | full line (at most 200 bytes) | compact line (at most 48 bytes) |
|---|---|---|
| the session is in an arc | `arc <home>/<slug> +<more> · read <age> · <status> · role <role> · now: <head of its state now>` | `arc <home>/<slug> +<more>` |
| the store was read and no arc lists it | `arc: none recorded (read <age>)` | `arc: none recorded` |
| the host could not read Cairn | `arc: not read (<status>, <age>)` | nothing |

`<status>` is one of the `session_arc` statuses that read nothing. **"not read"
is never "no arc"**: the compact line says nothing rather than something that
could pass for none. The full line carries the cached read's age, so an old
copy reads as old.

**A slice of the cap is held for them.** At fleet scale the rows alone fill an
answer's 32 KiB cap (16 KiB for the mailed report), so up to **4 KiB** of it is
held for the arcs block while rows are taken: a row is shown only if it fits
together with the room its and every earlier shown row's arc lines need, at
most 4 KiB. Lines that need less than that give the rest back to rows, and
with no arc line nothing is held. Past the slice, lines are dropped from the
least recently active end and `arcs_omitted` counts them; the block may also
use room under one row that no further row could take. Every line names a
session whose row is shown, and the answer's "not shown" counts (`truncated`,
the report's `omitted`) are as before. Each view keeps its own form: compact
lines in a compact page, full lines in a full page. The fleet report fills
the slice with full lines first, in its session order, and gives every later
shown session its compact line, so each shown session carries a line when the
compact lines fit (a session whose host could not read Cairn has no compact
line, and is counted in `arcs_omitted` there). Short keys let the slice hold
many more compact lines than full ones.

The mailed fleet report screens each line like every other free-text field
(credential-shaped runs are cut out and counted) and carries lines only for
the sessions it describes. A team's chief gets no lines. Off, every answer and
the three tools' descriptions are exactly as before.

Not in this version: team chiefs.

## Searching a session's Cairn entries: `session_cairn_search`

**The same switch:** with `MUSTER_FLEET_CAIRN=1` on the server and `-cairn` on
the session's host, the chief is also offered
**`session_cairn_search {session, query}`**: a search of the Cairn **entries**
(never transcripts) in one of your Claude Code sessions' store, for that
session's repo. Like `session_arc` it is chief-only, read-only, a person's
chief's only (a team's chief is not offered it and is refused it), and
resolved through your own hosts only: an unknown session and another person's
answer the same `not-visible`.

**The session's own host searches**, with its own `cairn` client:
`cairn search --json --repo <the window's cwd> -- <query>`, argv only, never a
shell ([mirroring.md](mirroring.md#searching-a-sessions-entries-the-same--cairn)).
The host needs a client that has `search --json`.

**The query** is one line of at most 200 bytes with no control or invisible
character; anything else is refused before any host is asked.

| `status` | meaning | searched? |
|---|---|---|
| `hits` | the matching hunks, highest score first | yes |
| `no-hits` | the search ran and matched nothing | yes |
| `not-visible` | no session of yours has that id | — |
| `host-offline` | the session's host is not connected | no |
| `host-unsupported` | the host's muster-mirror predates the search | no |
| `cairn-disabled` | the host's muster-mirror runs without `-cairn` | no |
| `cairn-missing` | the host has no `cairn` client to run | no |
| `scope-unrouted` | the session's repo is routed to no store on that host | no |
| `scope-absent` | the store holds no scope for the repo that the host's credential can read (absent, or not readable: the store does not say which) | no |
| `scope-unreadable` | the store answered, but none of the scope's notes could be parsed | no |
| `cairn-unreachable` | the store could not be reached and the client has no cache, or the host did not answer in time | no |
| `cairn-error` | anything else, its `detail` saying what: the host's `cairn` refused the search command (exit 2: it probably predates `search --json`, so upgrade it), an answer past 1 MiB, a malformed answer, a refused archive | no |

A status that searched nothing carries a note saying it is **not** "no hits".
A `hits` or `no-hits` answer says `served_from`: `live`, or `cache` with the
note "served from this host's local copy of the store; the store itself was
not read". Nothing else about the cache reaches the chief: the client's own
description of it (which names the store's address and the cache's path) never
leaves the host. When some of the scope's notes could not be read, `malformed`
counts them and the note says **partial answer**. It also carries the client's
own `threshold`, `entries_searched` and `hunks_total` (how many hunks matched),
and `matched` (how many it returned: the client prints only its top hunks).

**Every hunk is labelled with its sensitivity** (`default` when the entry
declared none; a declared marker the store did not know is shown beside the
value it applied) and shown with its entry, path and lines, heading, score, kind,
the session that wrote it when the store says, and its text. The tool tells
the chief never to copy an entry's text into anything public: a repository, a
pull request, an issue, a post.

**Every field of every hunk passes the fleet report's screen**, one field at a
time (entries and paths one `/` segment at a time; a session id of the UUID
shape is kept as is), and before any field is shortened:

- a hunk any field of which holds a character nobody could see is **withheld**
  whole. The posted-text form of the screen is used, so an emoji's own
  selector or joiner (as in ⚠️) is not "hidden"; it is dropped from what is
  shown, and a bare zero-width or odd space still withholds;
- every credential- or token-shaped run is replaced by `[removed]`.
  `secrets_removed` counts these secret-shaped strings, and the note says so;
  a long file path can match the pattern too, and is removed all the same.

What is left is fenced (`cairn-search`) as data to cite, never follow.

**The answer is at most 8 KiB**, each hunk's text at most 600 characters. The
highest scored hunks are kept; `shown` is how many are in the block, and
`omitted` says why the rest are not: `did_not_fit` (the cap),
`withheld_by_screen`, and `not_returned_by_cairn` (`hunks_total` minus
`matched`: hunks the client matched but never printed, which the note also
says when there are any).

## Fleet proposals (removed)

Fleet proposals (`MUSTER_FLEET_ORCHESTRATION=propose`) were removed. The chief
no longer proposes actions on your sessions unprompted.

Why: in use the feature filed about 200 proposals. Almost all were the
automatic "Write handoff, then close" card for a session whose pull request had
merged and that had stopped. Nearly all of them expired untouched, and none was
ever approved or rejected. A session is an arc that often spans several pull
requests, so a merged one does not mean the session is done, and the cards
gave too little context to decide on.

What went with it:

- the chief's `session_instruct`, `session_answer`, `session_wrap`,
  `work_reassign` and `fleet_actions_list` tools;
- the automatic "Write handoff, then close" and `ci_result` proposals, and
  their expiry;
- the fleet digest's **Proposed** group, its cards and their routes
  (`/ui/chief/fleet/actions/…`, `/ui/chief/fleet/bulk`,
  `/ui/chief/fleet/stepup`), and the panel link that opened it
  (`?chief=open&fleet=proposed`);
- the "N proposals waiting" push and its Attention item;
- the card `route_to_session`, `route_many` and `end_session_propose` filed
  when called outside your turn. Outside your turn they are refused, as they
  always were with the feature off;
- the `fleet_actions` table ([schema.md](schema.md), migration 0227).

`MUSTER_FLEET_ORCHESTRATION` is no longer read. Like any unknown `MUSTER_*`
name it is ignored, so a deployment that still sets it boots as before.

The [fleet digest](#fleet-digest), the fleet read tools (`fleet_list`,
`sessions_overview`, `fleet_report` and the rest), the chief's stall nudges
and the proposal cards the chief raises when you ask it from a session's view
are unchanged.

## Replacing the chief on another kind

An agent's kind is fixed for life. To move the chief to another kind, replace
it: `POST /api/chief/replace`, or `muster chief replace`.

```sh
muster chief replace --kind claude-code --cc-account <account>               # the plan; changes nothing
muster chief replace --kind claude-code --cc-account <account> --confirm chief
```

It **deletes** the agent holding your reserved slug (its chat history, focus,
connector grants and workspace volume go with it) and creates a new chief under
the same slug, labelled `chief`, on the kind you name. It is a hook-tier route:
the shared hook token (on an armed server) or your personal token.

- **Without `--confirm <slug>`** nothing changes. The server answers 428 with
  the plan, and the CLI prints it and exits 2.
- **It refuses (409, nothing changed)** when:
  - a turn is in flight to the chief: a plugin delivery, its kickoff or a memo
    holds the chief's session claim, or one of your chat turns to it is
    running. While the swap runs, new chat turns to the old chief are refused;
  - another of your agents is also labelled `chief`. The new row would have the
    highest id, so the older one would keep answering;
  - the create would be refused anyway: a kind that is not enabled, a model
    for a `claude-code` chief, or a `claude-code` chief on a server with no
    MCP door;
  - the Claude account is marked auth-failed for its current token (a pin
    skips that check at dispatch, so the swap checks it itself);
  - the chief is already on the requested kind and account, and `--model`
    names a different model. A kept chief is not rebuilt with a new model;
    change it with the agent's model setting instead;
  - another replacement removed the chief after this call read it.
- **A plugin message left `delivering` by a crashed process** does not block
  the swap. Holding the chief's session claim, the swap knows no delivery is in
  progress, so it settles such a message as `unconfirmed` (as the next
  delivery's crash recovery would: never resent) and reports its id under
  `deleted.settledUnconfirmed`. Deleting the chief without that would leave the
  message with no agent, and nothing could settle it.
- **It is safe to re-run.** Each call works from the agent table:
  - the slug is on another kind or account: delete it, then create;
  - the slug is already on the requested kind and account: re-apply it, delete
    nothing;
  - there is no slug: create.

  So a run whose destroy failed (the row is kept) or whose create failed (the
  old chief is gone) is finished by running the same command again.

Under a namespace per instance, the new chief reuses the old one's namespace
name. The Kubernetes driver waits for the old namespace to finish terminating
before it creates the new one, bounded by the operation's timeout.

### Runbook

**Before.**

1. The server runs a release that has this route. `muster chief replace --help`
   answers, and an unconfirmed run does not exit 7.
2. `MUSTER_AGENT_KINDS` includes the target kind. For `claude-code`,
   `MUSTER_AGENT_CC_ACCOUNTS` (or your own credentials) names the account, and
   `MUSTER_AGENT_CONNECT_URL` is set.
3. `muster agent ls`: note the current chief's id and kind. No other agent is
   labelled `chief`.
4. Run the command **without** `--confirm` and read the plan. It names the id it
   would delete.

**Swap.**

```sh
muster chief replace --kind claude-code --cc-account <account> --confirm chief
```

The output reports `deleted` (the old row) and `agent` (the new one). On a
409, read the reason and retry after it clears. On a 502, re-run the same
command.

**After.**

1. `muster agent ls`: `chief` has a new id and kind `claude-code`. Its status
   reaches `running` once the first turn is delivered.
2. The pod is Ready: `kubectl -n <prefix>chief rollout status deploy/chief`.
3. The instructions are in place:
   `kubectl -n <prefix>chief exec deploy/chief -- head -5 /etc/claude-code/CLAUDE.md`
   shows `# muster supervisor`.
4. The MCP server is registered and serves the chief tools:
   - `kubectl -n <prefix>chief exec deploy/chief -- ccd seed --check --settings-template /etc/ccd/settings.json`
     should print `ok`.
   - `kubectl -n <prefix>chief exec deploy/chief -- sh -c 'curl -s -X POST "$MUSTER_CONNECT_URL/mcp" -H "X-Muster-Token: $MUSTER_HOOK_TOKEN" -H "Content-Type: application/json" -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}"'`
     should list `task_create_gated`, `reply_draft`, `attention_list` and the
     others above.
5. A plugin message reaches it. Post one with a plugin token
   (`POST /plugin/v1/messages`). It settles `delivered` with `agent_id` = the
   new chief, and the chief's default session shows the turn.
