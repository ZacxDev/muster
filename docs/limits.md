# Limits, stated plainly

## At a glance

The limits most people meet first. Running one replica and an interactive
mirror being a shell on its host are under [Deployment](#deployment) and
[Mirroring](#mirroring).

- **Linux.** No Windows. macOS hosts are experimental: see
  [Mirroring](#mirroring).
- **muster assumes sessions run without permission prompts.** Start your own
  Claude Code sessions in `bypassPermissions` or auto mode. The agents a host
  starts for your chief start in their normal permission mode unless that
  host opts in with `-agent-spawn-skip-permissions`
  ([mirroring.md](mirroring.md#permission-prompts-in-a-spawned-agent)),
  and owner-authority calls from such a host need your phone
  ([mirroring.md](mirroring.md#a-machine-that-starts-agents-is-step-up-gated)).
  A Claude Code permission prompt that does appear is answered in the Terminal
  view: the chat view refuses to type into a waiting prompt, and there is no
  one-tap approve ([sending-and-step-up.md](sending-and-step-up.md)).
- **A Codex session's approvals and questions are answered in the terminal.** It
  has a Rendered view, a waiting push and a place in Asks, and can ask you through
  [muster's tools](mirroring.md#codex-and-musters-tools)
  ([mirroring.md](mirroring.md#codex-windows)). **Gemini CLI is a terminal view
  only**, with no waiting push.
- **The message box sends to opencode and to Codex only on an opted-in host**
  ([opencode](mirroring.md#sending-to-opencode),
  [Codex](mirroring.md#sending-to-codex)). A message to Codex is on a command line
  other users of that machine can read for under a second; one that Codex did not
  confirm may still run, and sending it again can run it twice.
- **It needs Docker on one machine and tmux on every machine**, and Tailscale
  for your phone and other machines; what each machine needs is checked by
  [INSTALL.md, "Preflight (every machine)"](../INSTALL.md#step-0-preflight-every-machine). muster sees
  only sessions inside tmux.
- **It is a PWA, not a native app.** On iOS, install it to the Home Screen
  before it can receive push.
- **Agent dispatch is opt-in and only lightly proven.** It needs Kubernetes:
  the Helm chart in `charts/muster` installs it ([kubernetes.md](kubernetes.md)).

## Deployment

- **Run one replica.** `internal/db` holds no lease, so the daily retention pass,
  the idle-task reaper and the stopped-agent reaper run on every pod. The first
  two are idempotent, and the stopped-agent reaper claims each agent with a
  conditional update before destroying it, so a second replica duplicates work
  rather than effects. But other state lives only in
  memory: the mirror tunnel, the approval-relay ledger, and the send-nonce table.
  A second replica would split all three. The kickoff, status and memo loops use
  per-row claims and are safe either way.
- **Kubernetes manifests ship only as the Helm chart**
  ([kubernetes.md](kubernetes.md)). With agents on, it also creates the RBAC
  muster's ServiceAccount needs for the `kubernetes` driver. If you deploy
  without the chart, or set `agents.rbac.create: false`, you must create that
  RBAC yourself ([provisioner.md](provisioner.md#kubernetes-rbac)): without it,
  every dispatch fails with a 403 from the API server, which looks like a driver
  bug rather than a missing Role.

## Pages

- **A page holds at most 100 versions** and then refuses the next; a
  **rolling** page (a scheduled host job's, or any page published to over the
  API, with no opt-out) keeps its newest **1000**, dropping its oldest
  unreferenced version instead of filling. Each version is at most 512 KiB of
  blocks, so a normal page's versions are at worst 100 × 512 KiB (50 MiB) and
  a rolling page's 1000 × 512 KiB (500 MiB), apart from files and
  assets ([pages.md](pages.md#limits)). A real version is a few KiB.
- **An owner may have any number of pages.** The Pages screen and `page_list`
  show the newest 500 and say so; an older page is found by its number.
- **A page's screens show its newest 50 versions** (and its current one,
  always) and fold the rest under
  *Show N older versions*, which opens in place; `page_get` lists the newest
  50 (and the current one) with the page's total.

## Agents

- **The Kubernetes driver has not run against a real cluster from this tree.**
  Its tests use a fake clientset. A fake cannot see scheduling, image pulls,
  volume attachment, admission, or the exec stream. A green suite there means
  the manifests are what the code says, not that a pod came up.
- **The compose driver's own tests use a temporary directory and a fake status
  probe.** They pin what it writes to the shared volume and how it reads the
  container's answer, not that a container acted on it.
- **A first turn against an agent this binary provisioned has not been verified
  in-repo.** `internal/agentkickoff`'s seam test runs the real adapter, deliverer
  and gateway against a fake runtime over HTTP. A real turn needs
  `make test-liveenv` against a live runtime.
- **The UI offers Dispatch on a deployment that will refuse it.** Without a
  gateway, the refusal is shown once you click (a 409 toast), but the button is
  not disabled in advance.
- 🔴 **The Kubernetes driver does not restrict egress by DNS name.** Restricting
  egress by name is the control against a prompt-injected model sending data out,
  and muster does not implement it.

  For a `claude-code` agent, the driver writes an *address-range* NetworkPolicy.
  Only muster's own pods can reach the agent. The agent can reach only the
  cluster's DNS pods and TCP 443 on public IPv4 addresses.
  - Where the cluster's pod, service, API-server and node addresses, and the
    network around it, are all private (RFC 1918, link-local or CGNAT), that
    keeps the agent off the cluster's API, other namespaces and that network.
  - Where any of those is public, it does not. muster does not check which kind
    of cluster it is on.

  Either way, the agent can still resolve names and send anything it holds to any
  public HTTPS host. The exception is an **officer instance**, whose policy has
  no public rule and no DNS rule at all (muster's connect port only); the
  operator allows name-filtered DNS and the Anthropic API to it by name, with
  the network plugin's own policy
  ([officers.md](officers.md#the-instances-network)). With that policy live,
  DNS tunnelling is closed for it, but `api.anthropic.com` stays a
  full-bandwidth channel for anyone with their own Anthropic API key. A
  `gateway`-kind agent gets no NetworkPolicy at all. And a
  NetworkPolicy is only a declaration: the cluster's network plugin enforces it
  or does not, and muster cannot tell which.

  🔴 **The `claude-code` chief runs every tool without a prompt AND keeps public
  egress** — with the bypass and without the officers' lock are the chief, and
  task agents when `MUSTER_AGENT_CC_BYPASS_TASKS` is on
  ([configuration.md](configuration.md#muster-server-agent-provisioning))
  (operator decision, an accepted risk). It reads untrusted text (plugin
  messages, task notes, mail), so a message could try to make it send
  `CLAUDE_CODE_OAUTH_TOKEN` or its muster token to any public HTTPS host, and no
  prompt would stop it ([chief.md](chief.md#the-chief-runs-without-permission-prompts)).
- **A machine job does not survive a restart, and its timeout does not stop the
  agent's turn.** The job API runs each job's turn inside the server process. A
  graceful shutdown fails the jobs that server holds (`interrupted`); after a
  crash a reaper fails them once they are past their own deadline, so a job can
  read `running` for up to `timeout_s` + 5 minutes after its server died. At most 4 jobs per agent are queued or running. See
  [jobs.md](jobs.md#what-it-does-not-do).
- **A job at a commit is for commits by trusted members only.** It runs in a
  worktree of its own whose `.claude/` directories, root `CLAUDE.md`,
  `CLAUDE.local.md`, `AGENTS.md` and `.mcp.json` are the default branch's, fetched anonymously as
  a pull request's head by a pool worker that holds no GitHub credential — so
  the commit cannot configure its reviewer or write to the repository. It is
  not isolated from the commit's code: the turn runs in the worker's pod with
  the worker's Claude account, network and volume. Keep a third party's commit
  (a pull request from a fork) away from it until workers get execution
  isolation, such as an egress policy. Pool workers serve public repositories
  only. See [jobs.md](jobs.md).
- **A plugin's task text is fenced where muster hands it to an agent, with
  these gaps.** Every door that starts an agent on a task, and every task
  tool that answers with one (`task_get`, `tasks_list`, `task_set_status`,
  `agent_get_task`, `agent_set_task_status`, `GET /agent/task`), hands over
  a plugin's title, body and comments only inside the untrusted fence
  ([plugins.md](plugins.md#post-pluginv1tasks-one-task-per-upstream-record)).
  What it does not cover:
  - **`GET /api/tasks`** (the CLI and producers) answers the task as stored,
    unfenced. A session that runs `muster task …` reads it that way.
  - **The agent's name** is taken from the first line of the task's body, a
    plugin's included (`#42 · <first line>`). It is shown on muster's pages
    and is never sent to the agent as a message; a host window is named from
    the title the same way.
  - **A task the chief files from a plugin's text is the chief's.** When the
    chief reads a plugin message (fenced) and files a task from it with
    `task_create_gated`, the task is stamped `chief`, so its text is passed on
    unfenced: muster cannot tell the chief's own words from words it copied.
    This is accepted (operator decision); the gate on such a task is what
    holds it for the owner.
  - **A plugin task filed before `0083` that left no trace of its plugin**
    (no relay comment, no routed notice) cannot be attributed by `0153` and
    is still read as the owner's ([schema](schema.md)).
- **`MUSTER_TAG_AUTODISPATCH` dispatches nothing.** It only logs and counts
  eligible tasks. The one automatic start is the chief's `agent_dispatch`
  ([task routing](plugins.md#agent_dispatch-the-guards)), off by default.
- **"Draft pull requests only" is an instruction to the agent the chief
  starts, not a check.** muster does not inspect the pull request an agent
  opens; the `github` connector's approval is the control.

## Mirroring

- **macOS hosts are experimental, and have no Terminal view.** The Terminal
  view's attach is Linux-only today (`internal/mirrorhost/pty_other.go`), so
  on a Mac only a Claude Code window whose Rendered view resolves can be
  viewed; shells, Codex and windows without a Rendered view cannot.
- **The macOS process lookup has not been run on a real Mac yet.** On macOS,
  muster-mirror finds Claude Code with `ps`, the `kern.procargs2` sysctl and
  `lsof` instead of `/proc` ([mirroring.md](mirroring.md#how-a-panes-transcript-is-found)).
  Its parsers are tested against the documented formats, not against
  captured output. If a Mac's Claude Code windows still open in the Terminal
  view only, the line at the top says which step failed.
- **On macOS, only Claude Code is looked up that way.** opencode windows, and the count of a Claude Code session's background shells, still
  read `/proc`, so on a Mac they are not found.
- 🔴 **`-interactive` is a shell on the host** for anyone who can type into its
  Terminal view in muster — live keys are always on there, behind a recent
  sign-in ([mirroring.md](mirroring.md#read-only-interactive-and-sending)).
- **While a window is being viewed, its viewer session is visible to tmux
  tooling** (`tmux ls`, session pickers, hooks).
- **Scrolling history puts the pane itself in copy-mode**, for everyone attached
  to it. Keys typed at that pane meanwhile go to copy-mode, not to the program,
  until it exits (at the bottom, on `q`, after 30 seconds without a scroll, or
  when a message is sent from the composer). The 30 seconds count from the last
  scroll, not from the last key, so a selection someone starts at the host in
  that copy-mode is cut off when they run out. A message sent from a composer
  also ends that copy-mode at once, and cuts off such a selection the same way.
  ([mirroring.md](mirroring.md#scrolling-history))
- **Drag-to-scroll is for mirrored windows only.** A dispatched agent pod's
  Terminal view has none in this release. Its page wires no scroll gesture and
  sends no scroll requests.
- **Per host:** 512 windows, 8 terminals, 8 rendered views. **Per server:** 64
  hosts. muster's own transcript reads use the rendered views' slots, at most
  6 of the 8: 4 sessions watched for an answer to a question (more take turns
  of 30 seconds) and 2 reads of waiting windows after a restart. So at least
  2 stay free, and 4 when no such read is running
  ([mirroring.md](mirroring.md#answering-claudes-questions)). Other short reads
  (the question log, the chief's nudges and tools) share the free slots for up
  to 30 seconds each, so a view can still be refused while they hold them.
- **Messages to an existing agent are not step-up gated** (by operator
  decision), and neither is an agent's Stop. **Starting an agent is**: its
  page's Start, and a start the chief makes on a turn you typed (with a stale
  sign-in the chief files an approval card instead, and approving that card in
  the browser needs a fresh sign-in). Typing into a dispatched agent's
  **terminal** is gated too
  ([sending-and-step-up.md](sending-and-step-up.md#step-up-confirm-its-you)), as
  typing into a mirrored session is. So a stolen session cookie past the
  step-up window can still send an existing agent's chat a message, which that
  agent acts on.
  - The record of whether a typed turn was fresh is kept in memory: across a
    server restart, a turn already in flight is treated as stale (an approval
    card).
- **Approval doors outside the browser are not step-up gated, by recorded
  decision.** The step-up window is a browser session's; these doors hold no
  session, and each is its own credential with its own rule:
  - a mirrored Claude Code session's `attention_answer`,
    `connector_request_decide`, the dispatch tools (`dispatch_request`,
    `dispatch_approve`) and `session_route` (which no machine cards, by
    operator decision): the host's mirror token decides as you
    ([auth.md](auth.md#machine-credentials), the accepted risk there). On a
    host that starts agents for the chief they file a confirmation card for
    your paired phone instead. An opencode or Codex session's always does. That rule
    stops a steered session's tool calls, not a program that runs commands as you: one
    can read the machine's mirror token, or type into a Claude Code window
    ([what still gets around it](attention.md#what-needs-your-tap));
  - a paired phone's signed action (its step-up key is the proof);
  - a personal access key (`mst_`) or the hook token answering an ask over the
    machine API. A key minted now needs a fresh sign-in; one that already
    exists keeps working until you revoke it.

## The leak gate

**The leak gate does not scan its own file; it audits it, which is narrower.**
`tests/leakscan.py` has to contain realistic sensitive strings, because they are
its negative controls. So it is exempt from the scan, and listed as a named skip.

Every file in `SKIP_FILES` is audited **by value** instead. Every address,
hostname, registry reference, credential, denied name and dated stamp it contains
must be one of:

- objectively unroutable;
- objectively synthetic;
- declared in `EXEMPT_FIXTURE_VALUES`, with the reason it is safe.

Anything new fails closed.

What the audit still accepts is written out in the module beside the table:

- a real value that somebody declares anyway;
- prose (a real incident described in a fixture contains no value an audit can
  extract);
- IPv6 in any form;
- the fixtures of every file the gate does scan.

**The denied-name check needs its key.** Without `MUSTER_LEAKSCAN_KEY` a local
run skips it (with a warning), and so does a pull request from a fork, which
GitHub gives no secrets. The run on `main` after the merge has the key. A name
matches anywhere inside one word of an identifier, and as a run of whole
camelCase words (`<Na><Me>`). A name split by a separator (`<na>-<me>`), or one
whose camelCase run would start or end inside a word, does not match.
