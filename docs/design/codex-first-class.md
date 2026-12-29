# Codex as a first-class runtime, and one feature set for all three

**Status: phases 1 to 4 are built; subagent cards are left for later.** Each phase changes this line when it lands,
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
   closed session, reviews, mail and nudges, for Codex and opencode alike.
6. **Close the remaining gaps** in opencode and Claude Code: the slash menu,
   tool input and output, model name, usage limits, suggested replies.
7. **Containers and the chief.**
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
