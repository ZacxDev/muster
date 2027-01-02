# The message box and step-up

## Where the message box appears

| view | message goes to | needs |
|---|---|---|
| A mirrored window's **Rendered** view (Claude Code) | the Claude Code pane, pasted as typed | the host's `-interactive`, plus a fresh sign-in |
| A mirrored window's **Terminal** view (any program but opencode) | the window's active pane, followed by Enter | the host's `-interactive`, plus a fresh sign-in |
| A dispatched agent's chat and **Terminal** view | `POST /agents/<name>/send`: one agent turn, run in the background | a running agent with chat wired ([provisioner.md](provisioner.md)) |
| The chief panel | the chief agent | as above |

Each box can also have a microphone; see [dictation.md](dictation.md). Each
box also keeps what you type as a draft on this device; see
[Drafts](#drafts-kept-on-this-device). What a message looks like on its way
is in [A sent message shows at once](#a-sent-message-shows-at-once).

**Mirrored sends:**

- A message is pasted into a *pane id*, never by switching windows.
- On the Rendered view, it goes only into a pane that is **still** running Claude
  Code, never into a shell left behind after Claude exits. A leading `/` or `!`
  is passed through as typed.
- On the Terminal view, **live keys are always on** (there is no switch): your
  keystrokes and the quick keys go straight into the session, behind the same
  gate as a send. With a recent sign-in the terminal attaches with them at
  once; with a stale one it attaches without them, the status reads
  "Connected · confirm it's you to type", and the first key you press asks you
  to confirm it's you. The box is one gated paste per Send either way. The page
  never calls itself "read-only" while its box can send. A read-only host says
  so once, in the box's disabled note (its status reads "Connected · this host
  takes no keys").
- On either view, the host refuses a message into a pane that runs opencode
  on its terminal, a nested terminal multiplexer, or processes it cannot read,
  and nothing is pasted
  ([mirroring.md](mirroring.md#what-the-host-never-types-into)).
- 🔴 **Never into a Claude Code prompt.** muster assumes sessions run without
  permission prompts (the agents a host starts for your chief do by default,
  [mirroring.md](mirroring.md#permission-prompts-in-a-spawned-agent)), so this
  is the guard for one that appears anyway. The Rendered view's Send, Send now and
  a queued or routed message are refused while the window's Claude Code is
  waiting on you (a permission prompt, a question, a menu): the paste's Enter
  would answer it, for example approve a tool call. muster refuses a window its
  host reports `waiting`, and the host checks again at the moment it types —
  Claude Code's own session status and the pane's screen (ccd's dialog reading,
  [`internal/ccdialog`](../internal/ccdialog/ccdialog.go)), before the paste and
  again before its Enter — so a prompt that opened after the host's last report
  is caught too. The refusal says "Claude is waiting on a permission prompt —
  answer it first", and nothing is typed. The host also refuses while Claude's
  input box already holds text ("Claude's input box already has text — clear
  or send it first"): a message pasted after it would be submitted with it as
  one turn. If a prompt opens between the paste and its Enter, the Enter is
  withheld and the reply says "Pasted, not submitted"; the text stays in the
  box, so it counts as possibly delivered — the queue waits for the turn after
  it, and its Retry asks first.
  - **A queued message is held, not failed**, and sent once the prompt is
    answered (or the box is cleared). When the host refused it on what it read
    at the moment of typing, the queue shows the host's reason and tries again
    after 4 s, 8 s, 16 s, then every 30 s, until the window's status changes.
  - **A Send or Send now that is refused is not held.** A Send says why, its
    bubble turns failed with **Retry**, and its text is put back in the box. A Send now that the host refuses at the moment
    of typing ends its row failed, saying why; Retry queues it again.

  The Terminal view's box is not gated: it is you typing into the pane you are
  looking at. It is a check before each key, not a lock: a prompt that opens in
  the milliseconds between the last check and a key is not caught. A host
  whose muster-mirror cannot read the screen and check the paste refuses every
  Rendered-view message into Claude Code. Deploy muster before upgrading the
  hosts' muster-mirror: an older muster shows the new host's refusals as plain
  failures and fails a queued message instead of holding it.
- Only newline and tab are accepted as control characters. Several lines arrive
  as one bracketed paste, and the single Enter runs them in order. A program that
  did not ask for bracketed paste gets the text as typed, so each newline is an
  Enter.
- On a read-only host the box is drawn disabled and says why. An offline host
  has no box.
- A non-Claude pane needs a `muster-mirror` that announces it can paste into any
  pane. With an older one, the box works only for Claude Code panes.

**Agent sends:**

- A message reaches only a running agent. Otherwise the box is disabled and says
  why.
- A failed turn is stored in the conversation, where the reply would have been.

## A sent message shows at once

Send does not wait for the host. The moment you press Send (or Enter), the
box empties and the message is drawn, then the request goes out. The rule
behind everything below: **a message you typed is never silently lost, and
never sent twice.**

- **On the Rendered view** the message is drawn at the end of the
  conversation as a **pending bubble**: muted, with a status line under it
  ("Sending…", read out to screen readers). When the host confirms the paste
  it says "Sent", and when the conversation's own row for it arrives the
  bubble is replaced by that row in the same moment: never both, never a gap.
  The row can arrive before the host's answer does; it replaces the bubble
  then all the same, but decides nothing: the answer still does. An OK is
  the end of it; a refusal or a "Not confirmed" brings the bubble back at the
  end of the conversation, with its Retry or Send again and its text kept,
  and a confirm-it's-you brings it back waiting for the confirm. If Claude
  Code is busy and holds it, its "Queued in Claude Code" row replaces the
  bubble instead. A message that was sent but whose row never arrives (a command Claude Code records differently) is taken off after
  30 seconds; the host confirmed it.
- **Queue** says "Queuing…" in the status line under the box (it is not sent
  yet, so nothing is drawn in the conversation), then "Queued." when the
  server has it, and the queue list shows it.
- **On a Terminal view** (no conversation) the status line under the box
  says "Sending…", and the message shows in the pane when it is typed.
- **Several messages** sent quickly are drawn at once and posted one at a
  time, in the order you sent them.
- **Refused** (Claude is waiting on a prompt, the window is gone, a rate
  limit, a server error, offline): the bubble turns red, says why, and offers
  **Retry** and **Dismiss**. The reason is said once, on the bubble. The text
  goes back in the box if the box is empty; if you have typed something since,
  that is not overwritten, and Retry still has the message. A refusal that
  says the message **may have been delivered** turns the bubble **Not
  confirmed** instead (with the server's reason, such as "Pasted, not
  submitted … Check the terminal."), and its button is the
  [Send again](#it-works-without-javascript-and-a-message-is-delivered-once).
  Sending the same text yourself counts as its Retry. On a Queue or a
  Terminal view there is no bubble: the reason is in the status line under
  the box, with the text back in the box, and **Retry** (or **Send again**,
  when it may have been delivered) and **Dismiss** beside it.
- **A refusal holds what you sent after it.** Messages sent after the refused
  one that have not gone out yet wait, marked "Waiting — an earlier message
  wasn't sent", until you **Retry** the refused one (it then goes first, and
  they follow in order) or **Dismiss** it (they go). Without this, a later
  message would reach Claude Code before an earlier one. A **new** message
  you send once the refusal is showing is you moving on: what waited goes,
  in order, then it, and the refused message keeps its Retry (or Send again)
  and Dismiss; retried later, it goes after them. With no bubble (a Queue, a
  Terminal view) the refused message's Retry and **Dismiss** stay beside the
  status line until you use one. The status line says the newest message's
  progress ("Sending…", "Queued."); while it does, the refusal's reason is
  shown beside its buttons, and once that message is done the line shows the
  refusal again.
- **A "Not confirmed" message stays until you Dismiss it or Send it
  again.** Muster cannot tell from the conversation whether it landed: a row
  is matched by its text, and the same words can be an earlier message's, a
  later one's that begins with them, or a copy you retyped. So nothing takes
  it away for you, not even a row that looks like it. Check the terminal (or
  the transcript) first to see whether it landed: if it did, **Dismiss** it;
  if not, **Send again**. Until then its text stays (in the box, or the draft
  after a reload). **Dismiss forgets the text**: it leaves the box (if the box
  still holds just that message) and the draft, so a reload does not bring it
  back and a later Send cannot deliver it twice. (Dismissing a *failed*
  message — one the server said it did not take — keeps its text in the box:
  it cannot be a duplicate.)
- **Step-up**: a send refused because the sign-in is stale stays pending,
  "Confirm it's you to send", while the dialog asks, and is sent once you
  confirm. Cancelling the dialog turns it failed, with the text back in the
  box. In the view switch's frame the dialog is the top window's. If that
  window is an older page that cannot report a cancel, closing its dialog
  without confirming still counts as a cancel (and so does no answer within
  two minutes), so the send never waits for good.
- **A reload, a navigation, or a send the browser could not make either**
  does not lose it. The message stays in the box's
  [draft](#drafts-kept-on-this-device) from the press until the server says
  it has it (or you Send it again, or Dismiss it — a Not confirmed message's
  text then goes, a failed one's stays in the box), so the page you come back
  to has the text in the box. It is not drawn again
  as a bubble and is never sent again by itself: you decide whether to send
  it.
- **A network failure just after the page started to leave but stayed** (a
  download link fires the same "leaving" event) is not taken for the page
  going: once the page is still there after 3 seconds, the send is refused,
  with its text kept and Retry, and what you sent after it waits.
- **Back to the page after the browser sent the message itself** (from the
  back/forward cache): the page checks the draft first. If the page the send
  landed on took the message out (it went), the box does not show it again;
  if not, it is refused, with Retry, before anything sent after it goes.

⚠ A "Sent" bubble is matched to its row by its text, only to take the bubble
away; the server has already confirmed the message, so a wrong match only
takes a bubble away a little early or late. The row carries the prompt
as Claude Code's transcript holds it, before it is drawn as markdown (where a
link shows as its label and a code fence as a code block), and both are
compared as letters and digits only, lower-cased: the row must begin with
what you typed (attachments are drawn as chips in the row, so they are not
compared). Only a message the server answered OK can be matched, never one
still waiting its turn, refused or Not confirmed. Only a row drawn after the message was sent can match
it, and each row settles one bubble. A message with no letters or digits (an
emoji, attachments alone) is matched to the first new row that has none
either. After the conversation is redrawn from the start (a reconnect that
could not resume, a reload), every row is new, so only the newest rows are
compared.

The chief panel and an agent's chat page send over their socket and already
drew your message at once; they are unchanged.

## Queue: send when Claude Code is idle

An opencode window started with `muster-mirror opencode`, on a host that runs
with `-opencode-send`, has the same Send and Queue: its messages go through
opencode's API instead of being pasted, and wait for opencode's own idle
status ([sending to opencode](mirroring.md#sending-to-opencode)). So has a Codex
window on a host that runs with `-codex-send`: its messages go through Codex's own
queue command once Codex is idle ([sending to
Codex](mirroring.md#sending-to-codex)). What follows says Claude Code; for such a
window read opencode or Codex.

Beside **Send**, a mirrored Claude Code window's **Rendered view** has
**Queue**. A queued message is kept by the server (`send_queue`, migration
`0019`) and sent there, so it is sent with the page closed, and every device of
yours shows the same queue under the box. Each message not yet being sent has a **⋯**
menu with **Send now**, **Edit** (not on a message your chief routed, nor on a [chief nudge](chief-nudges.md#live-mode), a relayed answer or muster's line about your decision), **Copy message**
and **Cancel**. A long queue scrolls within a short list, and a tap on its
count line ("3 messages waiting …") folds it to that one line. A folded queue
stays folded on that device, for that window, until you tap the line again.
The list of messages Claude Code holds itself ("Queued in Claude Code", under
the conversation) is bounded, scrolls and folds the same way, on its own. With
both lists open, each takes a smaller share of the screen.
A queued message is pasted into the
window's Claude Code pane, the pane whose idle it waited on. The Terminal view,
dispatched agents and the chief panel have no Queue.

- **When.** A message is sent once the window's Claude Code session has been
  idle for `MUSTER_SEND_QUEUE_IDLE` (default `30s`), through the same path as
  Send.
- **What idle means.** Claude Code's own session status and the time it wrote
  it (`status` and `statusUpdatedAt` in its sessions file), which
  `muster-mirror` reports per window. "Idle for 30 s" is measured on
  muster's own clock, from when muster first saw that status. `busy` and
  `waiting` (a prompt or a question for you) both hold the queue.
- **A background shell is idle.** While a `run_in_background` Bash task is
  still running and no turn is, Claude Code writes `shell` instead of `idle`.
  The prompt is free, so it counts as idle, and its time is the turn's end.
  `muster-mirror` maps it before sending, so a host needs a `muster-mirror` with
  the mapping; an older one reports it as unknown, which holds the queue
  ("the host cannot read whether this window's Claude Code session is busy").
  A background subagent is different: Claude Code reports `busy` while one
  runs, and the queue holds.
- **One at a time, after every paste.** Whenever anything is pasted into the
  window (a queued message, or your own Send), muster records the status time
  the window held then. The next queued message waits until Claude Code reports
  a status time newer than that, which is the turn the paste started, ended.
  That holds however short the turn was, even one that started and finished
  between two of the host's 5-second refreshes. There is no time-based
  fallback. A window that never reports a newer status keeps its queue held. A
  paste into another pane of a Claude Code window (from the Terminal view)
  holds the queue the same way, until Claude Code's next turn. A Send you make
  in the moment between the server deciding to send a queued message and
  pasting it wins: the queued paste is refused before it reaches the window,
  and the message goes back to the queue behind your Send's turn.
  A Send to a session with no window named counts for the window it went to.
- **Clock skew does not matter.** Status times are the host's clock and are
  compared only with each other, and the idle time is measured on muster's
  clock. A host whose clock is ahead or behind neither stalls the queue nor
  releases a message early.
- 🔴 **Unknown is not idle.** Nothing queued is sent to a window muster cannot
  read. For a `muster-mirror` that does not report the status (an older one) or
  a window whose pane is not Claude Code, Queue is drawn disabled saying why and
  a queue post is refused saying why. A message already queued for such a
  window is held with the reason shown. So is one for a host that reports the
  status without its time.
- 🔴 **Only into the Claude session it was queued for.** Queue records the
  Claude Code session the window holds at that moment (the session id its
  host reports). If `claude` exits and a new one starts in the same pane —
  or `/clear` starts a new conversation — before the message is sent, it is
  not pasted into the new session: it fails, saying "Not sent: the window no
  longer holds the Claude session this was queued for", and nothing is typed.
  It never waits, because waiting does not bring the old session back.
  muster checks the session its host last reported; a current
  `muster-mirror` checks it again at the moment it types, so a restart
  between the host's last report and the paste is caught too (an older one
  does not, and muster's check is then the only one:
  [mirroring.md](mirroring.md#rolling-upgrades)). The same applies to **Send
  now** of a queued message and to a failed question's **Send as a
  message**, which are queued messages too; **Retry** queues it again for the
  same session, so it fails again — write it again in the session shown now.
  Your own **Send**, which goes at once from the page you are looking at,
  names no session and is unchanged. A message queued before muster recorded
  the session, or for a host that reports none, is delivered as before. A
  message your chief routes is pinned the same way by its route
  ([plugins.md](plugins.md#routing-a-message-to-a-session)).
- 🔴 **A usage limit holds the queue.** See
  [A usage limit holds the queue](#a-usage-limit-holds-the-queue) below.
- **muster's own line about your decision.** When you answer, dismiss or
  decide something a mirrored session is waiting on (an ask it raised, a reply
  draft it wrote, a page it made), muster queues one message of its own for
  the session's window ([attention.md](attention.md#waking-a-mirrored-session)).
  It is sent like any queued message — once idle, one at a time, pinned to the
  Claude session it is for — and its own record gates it at the paste too,
  refusing a message the session already read in `attention_wait`. 🔴 A line
  that carries your words (your answer, your reason, your own page response)
  is held to your own message's rule: queued only with the deciding request's
  sign-in while it is fresh, else held on the Asks page until you **Send to
  the session** from a fresh sign-in. A line with none of your words is
  muster's sentence alone and needs no sign-in. It is never edited or retried
  in the queue. It is listed while it waits, like a routed message;
  **Cancel** there stops it (the Asks page then says *Not delivered: it was
  cancelled in the session's queue*, with Retry delivery). A failed one is
  not kept in the list. 🔴 Its text is muster's sentence plus your own words
  (your answer, your reason, your own page response), never a third party's.
- **At most 20** messages can wait per window. The list shows only what still
  needs something: messages queued or being sent, and your own failed messages
  that you have not retried or deleted. A sent or cancelled message leaves the
  list at once. A failed message of your own stays until you **Retry** or
  **Delete** it, or until it is deleted 7 days after it failed (every finished
  message is); only the 20 newest are listed. A failed message your chief
  routed, or a chief nudge that failed, is not listed: its outcome goes back to
  the chief, which handles it.
  A tap on a message in the list shows its whole text (the list shows the first
  two lines).
- **Never twice.** A message is claimed (`queued` → `sending`) before it is sent
  and never put back once anything may have reached the window. (The one way
  back to `queued` is the Send-wins case above, where nothing was pasted.) The
  claim is a 30-second lease that the sending muster renews while it sends. If
  that muster stops in the middle of a send, the message is marked failed ("may
  or may not have been delivered") once the lease has run out, and is not sent
  again. During a rolling update two muster pods overlap, and neither fails or
  finishes the other's send. The lease is kept on the database's clock, so pods
  whose clocks disagree still judge it the same way. A message held for an
  edit is never claimed ([Editing a queued message](#editing-a-queued-message)).

**Send now** sends a queued message at once, without waiting for idle
(`POST /send-queue/{id}/send-now`). It is pasted like a Send, so it goes in
while Claude Code is busy, and it needs the same fresh sign-in (the dialog, or
the plain confirm page). The message is claimed first, as the dispatcher claims
one, so it is never sent twice. It ends sent, or failed saying why. The send
checks the account, the sign-in that queued it and a routed message's route,
as the dispatcher's send does. The paste is recorded like a Send's, so the next
queued message still waits for its turn. It is refused, sending nothing, while
Claude Code is waiting for you (a prompt or a question: the paste's Enter would
answer it), while another message for the window is being sent, when the host
is offline or read-only, or when the message is no longer queued. Once it is
claimed, it is sent even if the page goes away. It is also refused while the
message is being edited. **Copy message** copies the whole message, and is not
offered without JavaScript. The menu works without JavaScript (Send now, Edit
and Cancel are forms). The list is not redrawn while a menu is open, or while a
message is open for editing.

### A team session's queue

A team host's window ([mirroring.md](mirroring.md#team-hosts)) has one queue,
shared by the team's operators and managers (team sharing 2b.4). Queueing
into it needs **your own** fresh sign-in, as a Send does; the message is the
team's, and the list says "Queued by ben." on a message someone else queued.

- 🔴 **It is checked against who queued it, when it is sent.** The server
  sends it as the team, and first re-reads the person who queued it: still
  enabled, still an operator or a manager of the team, and not signed out of
  every session since. A message that fails is not sent ("Not sent: the
  person who queued it is no longer an operator of the team that owns this
  session."). A message queued by the team itself, with no person behind
  it, is not sent either: nothing queues one yet.
- **Leaving cancels it.** Removing someone from the team, or making them a
  viewer, cancels what they queued into the team's windows at once; a
  disable or a sign-out everywhere cancels it on every team.
- **Whose it is to change.** Only the person who queued a message edits it,
  retries it or sends it now. A manager may also cancel or delete anyone's.
  A viewer sees no queue.

### A usage limit holds the queue

When Claude Code hits a usage limit it ends the turn at once with a message of
its own ("You've hit your session limit · resets 10:30pm (…)") and goes back to
its prompt. Its status then reads idle, with a newer time, exactly as after an
answer. Before this, the queue sent the next message into the same limit, and
the next, until the queue was empty: every message used up by the limit.

`muster-mirror` now reads, from the transcript of each idle Claude Code
window, how the latest turn ended. When it ended in a message Claude Code wrote
itself (model `<synthetic>` with an error flag), muster is told the kind, the
reset time when the message names one, and whether the prompt it answered got
any real reply at all. With that:

- **The queue holds.** It shows **Held — usage limit, resumes 10:30 PM**, the
  time in your own local time, until the reset time plus one minute; then it
  sends again. If the limit names no reset time muster can place, it holds
  until Claude Code gives a real answer (for example to a message you send by
  hand) or you tap **Send now**. A real answer lifts the hold at once. The reset
  time is the record's `quotaLimits.resetsAt` when it has one (newer Claude
  Code), else the time its text names, read in the zone it names.
- **A message Claude Code refused is failed, for a Retry by hand.** If a
  queued message was sent and Claude Code refused it before working on it — a
  usage limit, "Not logged in", an API error, as its only reply — that message
  is marked failed, *Rejected: …*, with its ordinary **Retry**. Nothing
  re-sends it on its own. muster marks it only when the transcript shows it
  was THAT message (the refused prompt's text matches, in the same Claude
  Code session it was pasted into — muster remembers that in memory, so after
  a restart it marks nothing) and nothing came
  between its paste and the refusal (the newest record before the refused
  prompt is no later than the status it was pasted on). A message Claude
  answered, followed by another prompt typed in the terminal that hit the
  limit, stays sent; so does one whose text a fresh `claude` in the same
  pane happens to start with; so does any message the transcript cannot show
  was refused. A Retry of a message that was in fact answered would run it twice.
- **The limit is the account's — and muster assumes ONE account per host.**
  When any Claude Code window on a host hits it, `muster-mirror` also reports
  it for the whole host, and every Claude Code window there holds — until the
  reset, or until any of its windows gets a real answer (which lifts it for
  all of them). A window on that host signed in to another account, or using
  another provider, is held too, until the reset, unless you tap **Send now**.
  If the newer of a window's own limit and its host's is the host's, that one
  holds.
- **opencode's and Codex's limits hold their own windows** the same way, and only
  those that share the account: [Codex](mirroring.md#codex-windows) by its home
  directory and which limit it was, [opencode](mirroring.md#sending-to-opencode) by the
  provider and model.
- **Other immediate failures trip a breaker that backs off.** When the last 2
  turns each ended within 10 seconds of their prompt in another error Claude
  Code wrote itself ("Not logged in", an API error), the queue holds, saying
  so and when it retries: 1 minute after muster saw the failure, then 2, then
  5, then every 15 minutes, one message each time. A real answer resets it.
- **When.** The time a held queue resumes is shown in your local time, with
  its date when it is not today (a weekly limit). The line takes at most two
  lines; tap it (or press Enter on it) for the whole text.
- **Send now** still works while the queue is held, and sends only the one
  message you tapped.
- A `muster-mirror` that predates this reports nothing about how a turn ended,
  and its windows' queues behave as before.

### Editing a queued message

**Edit** opens the message's text in its row, with **Save** and **Cancel**.

- 🔴 **It is held first.** Edit asks the server to hold the message
  (`POST /send-queue/{id}/edit`), and only then is its text shown for editing.
  While it is held, the server never sends it, and nothing queued after it for
  the same window is sent either: it keeps its place, and the queue waits behind
  it. Every device of yours shows it as being edited. The dispatcher's claim
  skips a held message in the same database update that claims it, so a hold
  and a send cannot both win. What you type stays in the browser until Save, so
  half an edit is never pasted.
- **Save** replaces the text and releases the hold. The message keeps its place
  in the queue and its queued time, so the 7-day limit still counts from when it
  was queued.
- **Cancel** releases the hold. The message is unchanged.
- **A hold runs out after 10 minutes** (on the database's clock), so a page
  closed in the middle of an edit cannot stop the window's queue for long. The
  message is then queued again with its **original** text, and its row says the
  edit ran out. A Save after that is refused, saying so, and the text you typed
  is put in the message box if the box is empty. If the message was sent in the
  meantime, the refusal says it was sent with its original text. The server
  takes a hold that ran out off the message on its next pass (every few
  seconds), so a message carries a hold only while someone is editing it.
- Editing a message on a second device takes it over: the first device's Save
  is then refused. 🔴 The edit form is drawn only under the hold that device's
  own Edit was given (it rides in the page's address, `&hold=…`, without
  JavaScript), so reloading the first device's page does not pick up the
  second device's hold: the row says it is being edited on another device.
- **A message that already answered a question** (it answers its session's
  question when it is queued; see [attention.md](attention.md)) can be edited,
  but the answer is not: it was delivered as first written. The edit form says
  so before you type, and Save says so again. Cancel says the same thing.
- Edit is refused for a message being sent, or one that has finished.
- **A message your chief routed has no Edit**, and the server refuses one: its
  text is the chief's, and it is gated by its route, not by your sign-in.
- 🔴 **Edit and Save need the same fresh sign-in a Queue needs** (the dialog,
  or the plain confirm page). Save records its own sign-in time on the message,
  as a Queue does. When the message is sent, the server checks that this
  sign-in was inside the step-up window when the edit was saved, and holds it to
  the account's cutoffs below, as it does the sign-in that queued it. Cancel
  needs no sign-in: it changes nothing that will be pasted.
- It works without JavaScript: Edit is a form, and the page comes back with the
  message open for editing; Save and Cancel are a form.

A background subagent holds the queue: Claude Code reports `busy` while one
runs, with no turn running. To send a message anyway, use Send now.

A plugin message your chief [routes to the window](plugins.md#routing-a-message-to-a-session) is queued the same way and waits on the same rules; it carries the route's own time instead of a sign-in (see there).

🔴 **Step-up for a queued message is decided when you QUEUE it.** Queueing
needs the same fresh sign-in a Send needs (the dialog, or the plain confirm page
at `POST /send-queue/confirm`), and the server records the sign-in time of the
session that queued it. When the message is sent, the server checks again, from
the stored row, that this sign-in was inside the step-up window when the message
was queued, and that the message was queued at most **7 days** ago. A message
past 7 days fails as expired and is not sent. The server fails it on its own
pass even while the window never goes idle, so the list never shows a message
"queued" for longer than that and it stops holding one of the window's 20
places.

A failed message of yours offers **Retry**, once. Retry queues the same text
again as a new message, under the sign-in of the request that retried it, which
must be fresh like a queue post's. A message that may already have been sent
asks you to confirm first. A message your chief routed has no Retry: its failed
route goes back to the chief instead.

A failed message (expired included) has a **Delete**, which removes it from the
list on every device at once (`POST /send-queue/{id}/delete`). The route deletes
any finished message (sent, failed or cancelled), though the list draws only
failed ones. A message still queued has no Delete (Cancel it first), and
neither has one being sent: the send in progress still holds it. Deleting a
sent message does not let the next one in early: the next message still waits
for the turn the deleted one started. A failed message your chief routed is not
listed, but deleting one through the route is fine: its route is not affected,
and if the route times out, the message still goes back to the chief.

🔴 **A queued message does not outlive the account that queued it.** When a
message is sent, the server checks the account again, from the database: if it
is disabled, or the sign-in that queued the message (or that saved an edit of
it) is at or before the account's session cutoff (moved by a disable or a
password reset) or its latest **Sign out everywhere** (recorded on the
account), the message fails, saying why, and nothing is pasted. That check is what holds on every server, after a
restart, and for a message whose queue request was still in flight. Disabling
the account (on the admin page or with `muster-server user disable`), or Sign
out everywhere, also cancels every message it has queued ("Cancelled: …").
Signing out of just the one session that queued it does not withdraw it;
Cancel the message instead.

## Drafts, kept on this device

What you type into a message box is kept in this browser as you type
(`localStorage`), and put back when you come back to the same box: after a
navigation away, a reload, or a closed tab. It is removed when you send or
queue the message and the server has it, and when you empty the box. A
mirrored window's box empties at the press, but its draft keeps the message
until the server says it has it, or you dismiss it or send it again: a
reload, a navigation or a failed submit meanwhile brings it back in the box,
and a message the server has never comes back. A **Not confirmed** message
is kept too (a row in the conversation never removes it), since whether it
landed is yours to check. Several messages not yet confirmed come back together in the order you pressed Send, a blank
line between — a refused one put back in the box keeps its place ahead of one
waiting behind it — then anything typed since. It is
kept per device: another
device, or another browser, does not see it.

| box | kept for |
|---|---|
| A mirrored window's **Rendered** view | your account, that host, tmux session and window |
| A mirrored window's **Terminal** view | your account, that host, tmux session and window (apart from its Rendered view) |
| A dispatched agent's chat, and the chief panel | your account, that agent and chat session |
| A dispatched agent's **Terminal** view | your account, that agent |

- 🔴 **A draft is only ever put back into the box it was typed in, for the
  account that typed it.** Its key is the signed-in account and the whole
  address the box sends to, so a draft for one window never appears in another
  window, session or host, or in the other view of the same window — nor for
  another account signed in to the same browser.
- A send the browser makes itself (when the page's script cannot) clears the
  draft only when the page it comes back to says the message was sent.
- Up to 16,384 characters are kept (what a message can hold), for up to 50 boxes. A draft not touched for 7
  days is removed. A box that cannot send (a read-only host, an agent that is
  not running) keeps no draft.
- Drafts kept before the account was part of the key (`muster.draft.v1:`) are
  removed on the first page load, not restored: whose they were is unknown.
  The server never sees a draft.
- A browser that refuses storage (some private windows) keeps no drafts, and the
  box works as before.

## It works without JavaScript, and a message is delivered once

Every message box is a real `<form method="post">`.

- **With script**, it sends in place.
- **When script cannot help**, the browser submits the form itself. That
  happens if the script's request gets no answer while the browser is online
  (for example a sign-in redirect at an auth proxy, or a proxy error), or if
  script cannot run at all. muster answers with a redirect back to the same
  view, plus a line saying what happened: "Sent.", or the reason it was refused.
- **When the form path finds the sign-in stale**, it shows a plain confirm page
  that asks for the password (`POST /mirror/confirm-send`). That page carries the
  message and delivers it once you confirm.

Each message carries a one-time **nonce**. If a message is posted twice because
the first answer was lost, it is delivered once. Delivered nonces are remembered
in memory for 15 minutes, up to 4096 of them, keyed by owner, nonce and text. A
server restart forgets them.

A mirrored send that **may have been delivered** (the host never confirmed it,
whether it was your Send, a queued message's delivery, or Send now) offers
**Send again**. Until you press it, or a delivery of the same text is
confirmed, muster refuses the same text to the same window and pane by any of
the three ways you send: Send, Queue, and a queued message's Send now. That
holds whatever the nonce, so it covers a page shown again without the offer: a
Back that the browser answers from its HTTP cache shows the page as first
served. Send again posts `again=1`. Without JavaScript the refusal is a page
with a Send again button of its own; on the queue list, Send now asks once.
Like the nonces, this is in memory for 15 minutes.

Pages that carry such a form are served with `Referrer-Policy: same-origin`,
which is also the app's default. Under `no-referrer`, a browser sends
`Origin: null` with a form it submits itself, and the same-origin check refuses
`Origin: null`.

The plain confirm pages are also `Cache-Control: no-store`, because they carry
the message. The four view pages (an agent's chat, the Rendered view and both
terminals) are `Cache-Control: private, no-cache`, so Back and Forward can
restore them from the browser's back/forward cache. A restored page checks
that the same build is still serving and reloads if not. It also reloads if it
was hidden for more than 10 minutes (Chromium drops a cached page at 10 minutes
on its own; Safari and Firefox keep one for 30), and when re-requesting it is refused (for
example after you signed out). Otherwise it reconnects its streams and catches
up. Signing out sends `Clear-Site-Data: "cache"`.

## Step-up: "Confirm it's you"

Typing into a mirrored session needs a **fresh sign-in**: one within the step-up
window. This covers both an interactive terminal attach and every mirrored send.
A stale request is refused with 403 before the socket upgrades or anything is
pasted, and the mirror plugin checks again on its own.

The same fresh sign-in is needed for the actions a stolen session cookie could
otherwise turn into something that outlives it, or into a shell:

- **typing into a dispatched agent's terminal** (an interactive attach; the
  pty is a shell in the agent's pod). A stale session still watches, and the
  first key you press asks "Confirm it's you";
- **creating an access key** (`POST /account/tokens`): a key outlives the
  session, and Sign out everywhere does not end it;
- **pairing a phone** (`POST /account/devices/pair`): the device credential
  outlives the session too;
- **approving a connector request** (its card's Approve, and the approval a
  connector created from a request carries: without a fresh sign-in the
  connector is saved and the request stays pending);
- **keeping a session going** ([managed sessions](managed-sessions.md)): turning
  it on, changing its prompt, gap or limit, and Resume, because each lets muster
  type into the session later. Pause and Turn off need none;
- **starting an agent**: an agent page's Start, and the chief starting a
  worker on a message you typed, which it does only when you typed it with a
  fresh sign-in. Otherwise it puts an approval card in front of you, and
  approving that card in the browser (on the Asks page or the card's own page)
  needs a fresh sign-in. So does approving an item on a page of yours
  [that starts an agent](pages.md#an-item-that-starts-an-agent): its Save asks;
- **connecting a browser for browser tasks** (`POST /flows/runner-tokens`), and,
  for an admin, **making an invite or a reset link**: each is a way in that
  outlives the session that made it;
- **choosing the machine your chief runs on** (`POST /account/chief/host`,
  with `MUSTER_CHIEF_RUNTIME=host`): it gives that machine the chief's tools,
  the same gate as approving a machine's join
  ([chief.md](chief.md#on-one-of-your-machines));
- for an admin, **starting an update of muster** (`POST /account/update`):
  it starts Claude Code on one of their machines, or asks their chief, to
  update the server ([upgrading.md](upgrading.md#updating-from-muster)).

An interactive terminal (a mirrored host's or an agent's) that was opened
inside the window **loses its live keys when the window ends** (opening or
re-opening a terminal does not slide the window, and neither do keys typed
into it): muster closes
it, the page attaches again to watch, and the next key you press asks "Confirm
it's you". Sign out everywhere, a password reset and a disable end every open
terminal at once.

Messages to an existing agent's chat are not step-up gated (an operator
decision). Watching read-only never is.

- **The window** is `MUSTER_STEPUP_WINDOW`, a Go duration. The default is `1h`
  (it was a fixed `30m`, and `12h` before that). The server refuses to start
  with a value outside `1m`–`24h`.
- **It slides, under a hard cap.** Each of the actions above that this browser
  session performs and that succeeds restarts the window: a full hour from
  that action. Reading a page, a page's live updates, a refused or failed
  action, a request merely shown to you and anything an agent or the queue
  does on its own move nothing. However busy the session, it must sign in or
  confirm again `MUSTER_STEPUP_MAX_AGE` (default `12h`) after its last sign-in
  or confirm. Adding a passkey keeps its fixed 5 minutes. Details:
  [auth.md](auth.md#the-step-up-window-slides-under-a-hard-cap).
- **What "signed in" means.** A credential presented by this browser: a
  password or a passkey.
  - In gotrue mode it is the time of the sign-in itself: the access token's `amr`
    timestamp. A token refresh does not move it, and a token with no `amr` is
    never fresh. An `amr` entry that records a link or a one-time code (`otp`,
    `magiclink`, `recovery`, `invite` and the rest of that family) is not a
    sign-in.
  - In password mode it is the session cookie's issue time.
  - 🔴 **A browser signed in with "Sign in with the muster app" is never
    fresh** ([auth.md](auth.md#sign-in-with-the-muster-app)). It presented no
    credential: a phone approved it. It is signed in, and it asks "Confirm it's
    you" (its own password or passkey) before any of the actions above, so one
    phished Approve does not become a shell.
- 🔴 **Freshness belongs to one browser session, never to the user.** It is read
  from the session each request presents, and nothing is recorded per user.
  Confirming on one device leaves your other devices as stale as they were.
  On a team session (team sharing 2b.4) it is the typing member's own: a team
  has no sign-in of its own, and one member's confirmation counts for nobody
  else.

When a send or attach is refused as stale, the page shows "Confirm it's you" and
then completes what was waiting: the attach, or sending the **same** text. Nothing
you typed is lost while the dialog is open. You can confirm in two ways:

- **With a passkey.** This is the default when the account has a passkey and the
  browser supports WebAuthn (gotrue mode only). The assertion must include user
  verification and must belong to the *signed-in* user, or it is refused. The
  passkey challenge is requested when the dialog opens, never on page load, and
  not at all for an account with no passkey. Routes:
  `POST /auth/confirm/passkey/options`, then `POST /auth/confirm/passkey/verify`.
- **With the password again** (`POST /auth/confirm`). In password mode this is
  `MUSTER_UI_PASSWORD`. When a passkey is offered, the password sits in a
  collapsed "Use your password instead" section under it. When no passkey can be
  used (none on the account, none on the server, or a browser without WebAuthn),
  the password is the only option and is shown open.

Both are same-origin only and throttled like sign-in.

The same dialog guards every other write that needs a fresh sign-in. **The
rule: wherever muster would refuse a write as stale, the page you made it from
offers "Confirm it's you" in place.** A form asks before it submits and, once
you confirm, submits the same form, with what you typed and the button you
tapped kept. A terminal that needs a fresh sign-in to open at all (a team
agent's) asks before it attaches. A write the server still refuses as stale
(the page believed the sign-in fresh) is answered with the same page, saying
so, and the next try asks. Every such write in the server is listed in one
ledger, and a test fails when one is added without saying how you confirm it.

**A host officer's machine is stricter** ([officers-builtin.md](officers-builtin.md#officers-in-the-compose-stack-host-sessions)):
an owner-authority tool reached through that machine's MCP door is confirmed
on the owner's paired phone, one decision per signed action, or on its card in
muster with a passkey ceremony made for that one decision
([mirroring.md](mirroring.md#confirming-a-card-in-the-browser-with-a-passkey)) —
never by this window: a fresh sign-in alone decides no card. An opencode or Codex session is asked like this on **every** machine, for a wider set of
tools ([what needs your tap](attention.md#what-needs-your-tap)); what follows is about
Claude Code sessions. One tool is the exception on every machine: `chief_restart` runs at
once, `force` included, and asks no phone, like the browser's Stop and Start
([mirroring.md](mirroring.md#chief_restart-is-not-gated)). And one answer is
the exception by your own switch: with **Let sessions answer routed requests
without confirming** on (Account → Sessions; on by default, never for a
team), a session's `route_reply` to a request or task your chief routed to
it, from that session on that host, asks no phone when the answer stays inside
muster — your chief's chat, or a comment on a task that is not synced from a
tracker. Each one is recorded in the audit log. A reply to someone outside
muster, a comment on a synced task, and a session mirrored to another muster
are still confirmed ([mirroring.md](mirroring.md#a-machine-that-starts-agents-is-step-up-gated)).

The Interactive choice is remembered per host for the browser session. Adding a
passkey has its own fixed window of five minutes, separate from the step-up
window, because a new credential outlives the session that creates it.

![The step-up dialog offering a passkey](img/stepup-passkey.png)
