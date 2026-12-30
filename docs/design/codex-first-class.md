# Codex as a first-class runtime, and one feature set for all three

**Status: phases 1 to 6 are built, and phase 7 on a person's machine; phase 7 in
containers too, but for the chief as a whole.** Each phase changes this line when it lands,
and moves its as-built facts into [mirroring.md](../mirroring.md).

**Goal:** a Codex CLI window gets what a Claude Code window gets, and the gaps
opencode still has against Claude Code
([opencode-first-class.md](opencode-first-class.md)) close with it. A feature
that names one runtime is written against the runtime table
(`internal/mirror/runtime.go`), so the third runtime is an entry and a host
implementation, not a third branch.

## What Codex provides

Measured with `codex-cli 0.180.0` on Linux, in throwaway sessions. "Upstream"
is <https://github.com/openai/codex>, read in its documentation, not measured.

### The session file

`$CODEX_HOME/sessions/YYYY/MM/DD/rollout-<time>-<thread id>.jsonl`, one JSON
record a line: `{timestamp, ordinal, type, payload}`. A resumed session's file
name can hold two ids. The thread's id is `session_meta.payload.id`: read it
there, never from the name.

| record | what it gives |
|---|---|
| `session_meta` | `id`, `cwd`, `cli_version`, `thread_source` (`user` or `subagent`), `parent_thread_id` |
| `turn_context` | `model`, `effort`, `approval_policy`, sandbox |
| `event_msg` / `task_started` | a turn began; `model_context_window` |
| `event_msg` / `task_complete` | it ended; `error` is present when it failed |
| `event_msg` / `turn_aborted` | it was interrupted; `reason` |
| `event_msg` / `item_completed` | one typed item, below |
| `event_msg` / `token_count` | `info` and `rate_limits` |
| `token_usage_record` | usage of one response, the turn and the thread |
| `compacted` | the context was compacted |

The items seen in real files: `UserMessage`, `AgentMessage` (`phase`; some
carry `questions`), `Reasoning`, `CommandExecution` (`command`, `cwd`,
`exit_code`, `aggregated_output`), `FileChange` (`changes`), `McpToolCall`
(`server`, `tool`, `arguments`, `result` or `error`), `ImageView`,
`SubAgentActivity` (`agent_thread_id`), `ContextCompaction`, `Extension`.

The rendered view reads **items**, not `response_item` records: those are the
model's wire format, where every command is a script passed to one `exec` tool,
and they repeat each message. A tool that is still running has only its
`response_item` call; its item is written when it completes.

### Which session a window shows

A Codex process keeps its session files open, so `/proc/<pid>/fd` names them.
Among them:

- subagents' files, which `thread_source` and `parent_thread_id` tell apart;
- ⚠ after `/new`, the **earlier** conversation's file too. The new one's
  file does not exist until its first message.

⚠ Between `/new` and the first message only the earlier file is open, so one
open root file is not proof by itself: a send also needs the title to name that
thread, or the `SessionStart` hook's record.

One open root file binds the view. With several, the window's title
(`<thread name> | <directory>`, with a spinner or `[ ! ] Action Required`
before it) and the thread names (`session_index.jsonl`) must agree on one, or
the window is view-only and says why. A send is never aimed by a guess.

**Which threads the process has loaded** is exact: it holds
`$CODEX_HOME/thread-writer-locks/<thread id>.lock` open for each, until it ends
(seen on 0.177.4 and 0.180.0; upstream `codex-rs/rollout/src/writer_lock.rs`). On
0.180.0, `/new` locks the new thread at once, before it has a file or a name; `/rename`
before the first message creates its file; `/resume` locks and opens at once. So a
title is checked against the names of the locked threads alone, and a closed
thread with the same name does not stand in the way. Taking a lock sets its file's
modification time, on every `/new` and `/resume` (measured), so a lock newer than the
hook's record says that another conversation was opened since. The title cuts a name to 48
characters, the last three being `...`.

### Sending

`codex queue --thread <id> --message <text>` is Codex's own command. Measured:

- an idle session in another process took the message as a turn within about 3
  seconds, a hand-opened one included;
- a busy one kept it queued and ran it as the next turn when the turn ended;
- a quote, a `$NAME` and a line break arrived unchanged;
- it prints the queued message's id. It takes no id from the caller, so a
  retry is **not** deduplicated: an unconfirmed send is reported as
  unconfirmed and never retried by muster on its own;
- it has no form that reads the message from its input (`--message -` queues a
  dash), so the text is on a command line for as long as it runs;
- `--message "--help me"` is read as an option, `--message=--help me` is not;
- a command such as `/compact` is queued as text;
- an unknown thread fails with "no rollout found for thread id", exit status 1; a
  wrong option exits 2;
- the turn it starts says `turn_trigger: "queue"`, and its `UserMessage` follows
  at once: that message in the file is what muster calls sent.

### Identity over MCP

Every `tools/call` carries `_meta.threadId`, `_meta.sessionId` and
`_meta["x-codex-turn-metadata"]` (`thread_id`, `turn_id`, `model`). The client
names itself `codex-mcp-client`. An MCP server's process gets **no** `TMUX` or
`CODEX` variable, so the pane is not readable there. A streamable HTTP server
is configured with `url` and `http_headers`, or a header helper command.

### Waiting

- **An approval:** the title starts `[ ! ] Action Required`, and every other second
  `[ . ] Action Required`; a question posted while the turn runs does the same. The file's last
  call holds the command and its justification. No record says that an approval
  is pending.
- **Hooks** (measured for `SessionStart`, `PermissionRequest` and `Stop`): a
  command hook gets `session_id`, `transcript_path`, `cwd`, `model` and
  `permission_mode` on standard input, and `turn_id` once a turn runs.
  - Its environment has `TMUX` and `TMUX_PANE`, and it is a child of the TUI.
  - `SessionStart` runs at a conversation's **first message**, not when it is opened:
    after `/new` it says `startup` once something is sent, and after `/resume` to a
    conversation still loaded it does not run at all.
  - `PermissionRequest` adds `tool_name` and `tool_input` (`command`,
    `description`) and runs **before** the terminal's own prompt. Answering
    `{"hookSpecificOutput": {"hookEventName": "PermissionRequest",
    "decision": {"behavior": "allow"}}}` let the command run. No decision
    leaves the terminal's prompt to appear (upstream).
  - `permission_mode` is `bypassPermissions` under `approval_policy = "never"`, and
    `default` under `on-request`, `on-failure` and a granular policy, whatever the
    sandbox (`untrusted` is no longer accepted). Under `never` an MCP call that needs
    approval still runs `PermissionRequest`, and is then refused with "approval policy is
    never". A command the sandbox blocks runs no hook and fails.
  - ⚠ While it waits, the terminal shows no prompt and the title no "Action
    Required". The wait must be bounded and end in "no decision".
    Its `statusMessage` is on the terminal's status line meanwhile. Esc stops the
    turn and kills the hook (SIGKILL).
  - Exit status 2 with something on standard error is a **refusal** (upstream), and any
    other failure no decision. A Go program that panics exits with 2.
  - A user's hook runs only after its owner trusts it in Codex; an edited
    one needs trusting again. The app server's `hooks/list` says which are trusted.
- **Questions:** `request_user_input_async` posts questions without stopping
  the turn; they are on an `AgentMessage` item (`questions`: `title`, `options`). The
  terminal takes them down when the turn ends. An answer is a `UserMessage` whose text
  is `<send_user_message_question_reply>` around a JSON list of `answer`, `question` and
  `questionItemId`, the last being `["request_user_input_async", <item id>, <index>]`
  as a string. The same text sent through `codex queue` is shown by the terminal as the
  answer to that question (measured).

## Phases

Each phase is its own pull request, with tests from synthetic session files
(never a real one: they hold instructions, account ids and paths).

1. **See it.** The runtime entry and `codex:` session key (one migration for
   every CHECK that names a runtime or a session key), detection, binding, the
   rendered view, busy/idle/waiting, turn errors, usage limits, model and
   context readouts, subagents, names and focus.
2. **Talk to it.** The gated send through `codex queue`, behind a host flag as
   opencode's is; the send queue, attachments and pending bubbles follow.
3. **Give it tools.** The MCP caller identity from `_meta.threadId`, bound to
   the listed window, and the whole tool set for every runtime. *As built:*
   [attention.md](../attention.md#mirrored-opencode-and-codex-sessions). Codex is
   recognised by a header in its config, not by its client's name: only `initialize`
   carries the name, and the tool list is asked for without it. A late answer goes
   through phase 2's send and the send queue (`RuntimeSpec.Wakes`).
4. **Answer it.** Approvals through the `PermissionRequest` hook, and
   questions, from the Rendered view and Attention. *As built:*
   [Approvals and questions](#approvals-and-questions), and for the person
   [mirroring.md](../mirroring.md#approving-codexs-commands-from-muster).
5. **Start, reopen, route.** Host agents, a task page's start, reopening a
   closed session, reviews, mail and nudges, for Codex and opencode alike. *As built:*
   [Starting, reopening, routing](#starting-reopening-routing), and for the person
   [mirroring.md](../mirroring.md#starting-agents-for-the-chief--agent-spawn).
6. **Close the remaining gaps** in opencode and Claude Code: the slash menu,
   tool input and output, model name, usage limits, suggested replies. *As built:*
   [Closing the gaps](#closing-the-gaps).
7. **The chief, officers and the update agent.** On a person's machine:
   [The chief, officers and the update agent](#the-chief-officers-and-the-update-agent).
   In containers: [Containers](#containers).
8. **Setup.** Install steps and `muster doctor` checks for all three. Every
   earlier phase documents itself; this one makes the path whole.

## Approvals and questions

**The path.** Codex runs `muster-mirror codex-hook`; it asks the local `muster-mirror`
over a Unix socket and prints the owner's answer or nothing. `muster-mirror` lists the
command as what the window waits on, and muster shows and answers it with the messages
opencode's asks use (`Msg.Runtime` says whose). The hook never speaks to muster.

**Who may ask.** The socket is in a directory only this user can enter; the caller
shows the host's mirror token, as the Claude Code ask hook does to muster; and the
kernel's word for the calling process must lead up to the Codex in the pane it names,
about the conversation that window shows.

**How long.** The terminal shows nothing while the hook waits, so the wait is only for
when it is of use. Nobody could answer in muster: none. Somebody is at the terminal
(tmux knows when a client last used the pane): none, and a wait under way ends about a
second after they come back. Otherwise nine minutes, inside Codex's own limit of ten.
A short wait for everybody would have been too short on a phone and still a delay at
the desk.

**No wait that can't end in an Allow.** Under `never` the hook leaves at once: Codex asks
nobody, and a wait would only delay its refusal. What muster could only refuse isn't
held either. Codex's own prompt can be allowed as well as refused, from muster's
Terminal view too, and where Codex would refuse by itself (a granular policy; upstream) nothing
is delayed. The window is said to wait once that prompt shows. The price is that the
card's Reject is not there for these.

**No answer to the terminal's own prompt.** There is no way in: the TUI's server opens
no socket, `codex queue` takes messages only, and a hook has ended by then. Keys were
rejected although the screen can be read. The prompt has no id, two for one command
look alike, and between the reading and the key it can be replaced: a stray `/new`
typed at one in a test cancelled the command, by its `n`.

**What can be allowed** is what can be shown: a shell command of at most 2000
characters, nothing hidden, its folder whole, every field known, and no character that
shows as nothing. The host decides that and leaves everything else to the terminal, and muster checks
the form again. Characters outside ASCII are named on the card, up to ten: one can pass
for a letter, but refusing them all would refuse every commit message with a dash. The
Asks row has the buttons only when it says all that the card does.

**What the hook is not told** (read in `codex-rs/core/src/tools/approvals.rs`,
`rust-v0.180.0`; not measured). A request to open a network connection comes as the
shell command that wants it, with `network-access <target>` as its reason, and the model
writes reasons: so whatever starts so is left to the terminal. A command that asks for more
permissions inside the sandbox (`with_additional_permissions`, off by default) comes like
any other. Its call is in the session file, in a script the model wrote. So a command
that does not leave the sandbox is allowed only when the whole script is of one small
shape: awaited calls with written-out arguments, printed with `text(...)`, and nothing
else (`internal/codexhost/plain.go`). Looking for ways around it instead would never end. A remote environment's command comes with Codex's local
folder and nothing that says so, so the folder is shown as Codex's word.

A retry after a connection the network policy blocked (`orchestrator.rs`) can come as the
same command with nothing new, so every sandboxed approval says that muster is not told
why it is asked.

**A process that hangs.** The loop that holds an approval says every second that it does. The hook
leaves after 2 seconds without the first word, or 4 without the next.

**One answer, one command.** The host makes an id for each hook that asks, and forgets
it with the answer. The reply names a hash of what the hook was given, which the hook
compares. The host reports success once the hook says that it printed the decision.

**The record.** At `SessionStart` the hook writes the conversation's id in a file named
for the Codex process, with that process's start time and pane. It needs no running
`muster-mirror`. It binds the window before the title does, while that process still
holds the conversation's lock and no other conversation's lock is newer.

**Questions** go through `codex queue` in Codex's own envelope. Turns still running get
the answer when they end: the queue has no way to steer one. Once the turn is over a
question holds up no message, and the owner can dismiss it; the host remembers which are
answered or dismissed across a restart.

## Starting, reopening, routing

**What a runtime declares** (`mirror.SpawnSpec`): what its host must offer, whether
whoever starts it names a model, whether its host reads its final reply, and whether it
names its own session only once it has begun. Codex needs no model, its reply is read,
and it names its session late.

**A start** is Claude Code's spawn, with what differs on its own command line. Measured
on 0.180.0, with a local stand-in for the model:

- `-c 'projects={"<dir>"={trust_level="trusted"}}'` trusts one directory for one run,
  a dot in its path included, and writes nothing to `config.toml`. The dotted form
  (`projects."<dir>".trust_level`) is not taken, and the window ends;
- a new directory with no Git repository shows no trust screen; a worktree does, and
  offers to trust the whole repository;
- `-c mcp_servers.muster={…}` is merged into the owner's own entry key by key, and
  `http_headers_helper` decides the header, so muster's own address and secret hold for
  the run. A table of another kind under that name (a `command`) makes Codex end at
  once: the spawn is then refused, and says to run Codex once by hand;
- the conversation's file is there within a second of the prompt.

The host answers with the conversation the window's own process opened. A window still
at a startup screen (signing in) is answered without one; its row takes the first the
same window shows, and never one from another window that carries the tag. Only the
host's answer says which window that is; until it comes the row names no session.

🔴 **The restrictions of a started session** come from that id, the window, and the
directory it works in (`Window.Started`: the host's agents directory), not from the
runtime: every tool that acts with the owner's authority refuses it, its window's tag
cleared or not, and also when it was reopened and muster has no record of it. The host's
answer to a start is sent again after a lost connection, until one has lasted; a restart
of `muster-mirror` in between loses it.

🔴 **Trust is not given to a repository's settings.** Trust makes Codex load `.codex` from
the directory up to the repository's root, over the owner's configuration: `sandbox_mode`,
`approval_policy`, permission profiles, `mcp_servers` (whose commands run at once), hooks,
command rules. A worktree without an entry of its own has the trust the owner gave the
repository. Measured, with a hostile `.codex`: a trusted start ran with no sandbox and no
approvals, and ran the MCP command. So a worktree with any `.codex` on that path is marked
`untrusted` for the run. Codex then waits at a "Folder access" screen, which no flag of
0.180.0 passes, and opened there it loads none of it, nor `AGENTS.md`. That cost is why a
worktree without `.codex` is still trusted at a start: trust then lets in `AGENTS.md` alone.
The owner's own sandbox and approval setting, or the default, is also on the command line,
above a project's. A default is passed only where muster gives trust: in an
untrusted directory Codex's own default asks more.

⚠ Not closed: `/new` in that window loads what is checked out by then, with the trust given
at the start. Nothing on the command line contains it: a command rule in `.codex/rules` runs
a command with no sandbox and no question, and `[sandbox_workspace_write]` adds directories
and the network. The host warns on the window as soon as a `.codex` is there
(`NoteCodexProject`); the person closes it.

🔴 **Codex's sandbox is its own opt-in** (`-agent-spawn-codex-no-sandbox`), whatever
`-agent-spawn-skip-permissions` says: a host set that before muster started Codex, for agents that lose their questions
and nothing else.

**How a turn ended** is the last message in `task_complete`, read by the listing. A
session that said it is done with `agent_report_done` is done until its next turn,
whatever its last message says.

**A resume** names the runtime and the id. The host says which runtimes it reopens
(`Msg.ResumeRuntimes`), so an older one is asked for Claude Code's alone. A
conversation is live while any Codex process holds its lock or its file. muster
trusts no directory for a resume, so Codex asks first where the owner's own trust does
not reach; a worktree this host made that has a `.codex` by then is marked untrusted.

**A route** goes to a session's key, whatever the runtime, where the send queue takes
its window: Codex's and opencode's rows also name the session, which their gated send
demands. A session whose host does not send to it is no candidate, so it cannot make an
exact match ambiguous. `route_reply` keeps the owner's tap for an answer that can leave
muster.

**Left out.** A content-author token is given to Claude Code alone: with it a session
approves its own posts, and every Codex session asks its owner first. Nothing reports a
Codex or opencode session's pull requests by itself: a hook of theirs can, with the
session's key ([plugins.md](../plugins.md#a-pull-request-review-mail)).

## The chief, officers and the update agent

**One path.** muster starts all three as a host spawn, told apart by the first words of the
prompt (`mirror.SpawnKindOf`). `SpawnSpec.Kinds` says which of them a runtime can be: Claude
Code and Codex, all three; opencode none (its host can give one session neither muster's
tools nor a list without the owner's other servers). The person chooses, and every default
stays Claude Code: the chief's *Runs as* (Account), an officer's (its page, or `agent_cli` in
its declaration), the Update page's. muster records what it started as beside the window
(migration 0268), and a restart, a wake, the binding and a close read that record.

**A host says so** (`SpawnReadiness.Standing`): a muster-mirror that starts Codex agents but
not a Codex chief is told apart, and is never asked.

**A turn** is the gated send: only into the recorded window, idle, in the recorded
conversation, which the paste names. A turn that Codex can never take (a secret in it) is
refused for good, so it does not hold up the ones behind it.

🔴 **Who is calling.** The record is the window and the session's key, both from the host's
own answer. A call names its thread (`_meta.threadId`), and anything that can read the
endpoint's secret can name any thread. So the host asks the kernel which process holds the
connection, as it does for Claude Code: Codex makes its MCP calls from its own process
(measured), so a call that does not come from the window's Codex, or something it started,
is marked unproven, and an unproven call is never the chief or an officer. `--no-daemon`
keeps that true where the owner runs Codex's shared server. What this does not stop is what
it does not stop for Claude Code: a program that types into the window, or that reads the
host's own muster token.

🔴 **What a Codex chief may do without a tap** is a list (`chiefNoTapTools`): reads, and
what itself waits on the owner or answers who asked. Any other tool of the chief's files the
confirmation card and runs nothing until it is confirmed; one added later does too. The call
then runs through the same door, bound again: a chief replaced or turned off in between runs
nothing. `agent_dispatch` files no such card, because its own approval card is the tap: for a
Codex chief it is always raised, on the owner's own task too. Claude Code's chief is
unchanged: the machine is its boundary.

**What a Codex officer may do** is what any officer may: its own tools, each of which
already waits on the owner where it reaches further (a post, a connector). None acts as the
owner, so none asks twice, and the owner's own tools refuse it.

🔴 **What it is started with.**

- *muster's server alone, for the chief and an officer.* There is no flag for it, so the host
  asks Codex which servers it would load (`codex mcp list --json`), turns each other one off
  for the run, turns plugins and apps off, and asks again. An answer that still names
  another refuses the start. An officer whose type grants `host_full_context` keeps the owner's.
- *muster's tools without Codex's own question* (`default_tools_approval_mode`): it is asked
  in a terminal where nobody sits, and muster decides these calls.
- *Codex's sandbox and approvals* as for any started Codex, but for one thing: these always
  have a sandbox. The host parses the owner's configuration and the machine's. One that keeps
  a sandbox is left as it is, since it may be stricter; one that plainly turns it off is
  overruled with `workspace-write`; and where muster cannot tell (a permission profile that
  opens the machine or your home, an administrator's setting that no flag overrules, a file it
  cannot read), nothing is started and the reason is given. A command that needs more waits
  for the owner's Allow in muster; the update agent will ask often, and the page says so.
- *The Codex home that was read.* `CODEX_HOME` is set on the command itself, so a login
  shell that exports another one does not bring in a configuration nobody checked.
- *A conversation the host is sure of.* A turn goes only to a verified one. In a window muster
  started, the thread locks its Codex holds are enough: while it has loaded one conversation,
  that is the one shown (measured on 0.180.0: from the first turn on, before the title names
  it, and `/new` locks the next one at once). After a `/new` typed there, the hook or the title
  decides, as for any Codex window.
- A private directory made for it, trusted: it holds no repository's settings.

**Differences that stay.** The window is closed at once, never asked to exit. One still at a
first screen of Codex's names no conversation, so muster cannot close it: a machine whose Codex is
not signed in is not offered for the chief. An officer
still reads the owner's own `AGENTS.md`: `project_doc_max_bytes=0` does not leave it out
(measured on 0.180.0). The usage limits, rollover and model of a chief in a container are not a
machine's chief's, whichever it runs as.

## Containers

**Built: a chat with the chief, an officer on muster's servers, and an agent started for a
task.** What a person needs, what it costs and how it works are in
[codex-containers.md](../codex-containers.md); this section keeps the decisions. **Not built:**
the whole of a chief in a container, its primary chat, and a worker pool's jobs.

**What says that a container runs Codex.** For an agent, its model: a `claude-code` agent (the
image and the supervisor) on a model muster has an OpenAI price for. For an officer's instance,
its officer, because that can be changed back. Both doors go by that record and not by what a
call says, so in such a container a call cannot leave its name out to skip the owner's tap.

**`auto` never spends.** "Let muster choose" prefers a container for Claude Code. For Codex it
means a machine or nothing: a container's Codex is billed, and a person says so by choosing it.

**Whose money, and where the login is: the owner's decision.** An OpenAI API key, held by
muster's LLM proxy, billed by use. A ChatGPT sign-in for each container, or a copy of a
machine's login in a Secret, would have used the plan, but each puts a login where the agent
can read it. So no container has one, and the image has no command that could make one.

**A process a turn, not one a session.** opencode's server idles between turns and has to be
stopped to make room. Codex's app-server starts in well under a second and opens a
conversation from the volume, so ccd starts it for a turn and ends it after. Nothing idles,
nothing is evicted, and a crash costs one turn.

🔴 **No shell for a chat with the chief.** Codex always needs the owner's tap, and muster knows
its calls by a header. A chief's container has one token for every session in it, Claude Code's
included, so a program Codex ran there could read the token from another process of the same
user and leave the header out. A token of its own would not help while that one stays readable.
So there it has muster's tools and nothing else, on Kubernetes as on Compose.

🔴 **The request is written from a list** (`internal/openaireq`): each field of each kind of item,
tool and content that muster knows the cost of. Checking a request for what must not be in it
missed an item that adds tools in the middle of a conversation (`configuration_update`).

**Measured on 0.180.0, and held by `ccd codex-check` on whatever the image pins:**

- a directory marked untrusted keeps a repository's `.codex` out whole: provider, servers,
  hooks, notifier, approvals. It drops the repository's `AGENTS.md` too. Skills still load, as
  Claude Code's do;
- a refusal of muster's (400) ends the turn at once, with its words;
- a conversation that is opened again keeps the permissions it was started with, whatever the
  config says by then. So ccd states them each time it opens one;
- in read-only mode with nobody to ask, a patch is refused by Codex itself, with no sandbox.
  That, and its shell features turned off, leaves muster's tools: the check has Codex list what
  it can call;
- newer models send their tools as an item of the input, so the proxy reads both places;
- the newer models' tools run in a second program, `codex-code-mode-host`. The image takes
  OpenAI's app-server package, which has both.

**Not measured, because it takes a key and money:** that OpenAI's API serves an ordinary API
key the request in the shape Codex sends it for the newer models (the
`x-openai-internal-codex-responses-lite` header, which muster passes on). The first person to
turn it on finds out with their first message, which either works or says what OpenAI said.
Nor that OpenAI counts a request (`/responses/input_tokens`) as it bills it; its documentation
says the count is exact. What a request costs is booked from its own usage either way.

## Closing the gaps

**The menu** offers a Codex window its skills and nothing else. A queued message is a
turn's text, in which Codex looks for `$<skill>` (upstream,
`codex-rs/skills/src/selection.rs`); its commands are the terminal's, and it reads no
custom prompt files any more. The host reads the skills from the directories Codex does
(`internal/mirrorhost/codex_catalog.go`), and offers none when it cannot tell which are
turned off. A plugin's skills are left out: which are on is spread over the
configuration, the plugin's cache and its versions.

**Suggested replies** need a turn's end that names the status time the window list has
for it, so the opencode and Codex views send one with every message, as Claude Code's
does. They are offered where muster sends (`mirror.SendBlocked`).

**A usage limit** is one account's, so each window names the limit that holds it
(`Window.AgentLimit`, `Msg.AgentLimits`; `internal/mirrorhost/limits.go`). A Codex
account is its home directory, with the limit's own id beside it, because one model can
have a limit of its own; an opencode one is the provider and model. A window whose
account is not known is held by its own failed turn alone. The host remembers a limit
while the window that hit it says nothing of it, until its reset or a later answer. A reset time is only what the
session file states or, for opencode, the wait the provider named.

**Subagent cards** read each agent's own record: for Codex the session file whose first
record names the window's conversation as its parent, for opencode the child session. The
word of the parent is not needed, and an agent's own agents have no card, as in Claude
Code.

**Still different, on purpose or for want of a source.**

- Arc links: Cairn records Claude Code's session ids alone.
- A message that a limit refused is marked failed for Claude Code only. For the others
  the queue holds, and the refused message stays Sent.
- The count of running subagents and shells on a session's card is Claude Code's: it
  comes from that CLI's own files, and the others' agents are read only for an open view.
- The warning that another copy of a conversation is running is Claude Code's.
- Claude Code's readout has no context window: its transcript names none.

## Decisions

- **One tool set.** opencode had a smaller one because its set was left to the
  owner to widen. The owner asked for parity: every runtime gets the same
  tools, but the few that could never work there. The owner then decided that opencode
  and Codex need a confirming tap, on every machine, for the tools that act for them
  ([attention.md](../attention.md#what-needs-your-tap)); Claude Code keeps its rule. The
  rule is a field of the runtime table (`RuntimeSpec.ActsUnasked`), strict by default.
- **The session files, not the app server.** A TUI runs its own server inside
  its process and opens no socket, so an app-server client would see only
  sessions started for it. The files and `codex queue` reach every session.
- **Never keystrokes.** The paste guard refuses a send from the Rendered view
  into a Codex pane; the Terminal view keeps working as it does today.
- **An unknown record is skipped, never fatal,** and the parser is tested
  against record types it does not know: Codex changes this format often.
