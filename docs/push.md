# Web push and the installable app

## Web push

muster sends Web Push notifications under its own VAPID identity. To enable them,
set the three variables together. Setting only some of them refuses to boot.

```sh
muster-server vapid generate     # prints MUSTER_VAPID_PUBLIC_KEY=… and MUSTER_VAPID_PRIVATE_KEY=…
export MUSTER_VAPID_SUBJECT='mailto:you@example.com'   # or an https: URL
```

⚠ Generating a new keypair strands every existing subscription, so devices have
to enable notifications again.

When push is off:

- no Enable button is drawn;
- `/api/push/vapid-public-key` answers 503;
- nothing is sent.

**Account → Notifications** (on `/account`) lists your subscribed devices. Each
one has a "Send a test notification" button and a Remove button. Each event type
has its own toggle, and all are on by default:

| event | when |
|---|---|
| `review` | A task becomes ready for review. The title says who moved it. `· agent <name>` means an agent did (`· agent` when the write names no agent, as a mirrored session's `task_set_status` does). `· machine` means `PATCH /api/tasks/{id}/status` (`muster task status`) by a caller muster cannot tell is an agent: the shared hook token, a personal token, or a service caller that is not one of your agents. A service caller that *is* one of your agents is named `· agent <name>`. No label means you did it yourself on the card. On a [plugin](plugins.md#task-references) task reference, a write is queued and the task moves when the upstream confirms it, so the title names the write through the upstream, e.g. `Task #42 ready for review · agent worker-7 via hq`. Your own queued write is still unlabelled. `· upstream (hq)` means the upstream itself changed. The namespace is the reference key's, before the colon. When the task leaves review, the notification is withdrawn. |
| `connector` | An agent requests access to a connector. |
| `agent` | A task's agent comes up. |
| `agent_outcome` | An agent you dispatched **finished** — only when it says so (`<agent> finished: <summary>` from `agent_report_done`, or `… moved its task to complete`; a move to ready for review is told by the `review` push alone) — is **waiting for you** (`<agent> is waiting for you: <the last line of its reply>`: its turn ended without saying it finished, e.g. a question), **failed** (`<agent> failed: <reason>`: a turn of it failed, and its status is now `error`) or went **quiet** (`<agent> is stuck: no reply since kickoff` / `… silent for 30 min`). One notification per change of its outcome, tagged `agent-<id>-outcome` so a newer one replaces the older on the device; a tap opens the agent's page. See [provisioner.md](provisioner.md#how-an-agents-work-ends). An agent the chief started **on one of your hosts** pushes under the same toggle, tagged `host-dispatch-<id>-outcome`: `<runtime> on <host> finished: <summary>` (Claude's `agent_report_done`, or an opencode reply whose last line is `MUSTER-DONE: <summary>`) or, for opencode, `… is waiting for you: <the reply's last line>`; a tap opens the host's agents session. |
| `created` | A machine (an agent, the CLI) created tasks. |
| `comment` | A machine commented on a task, or a member commented on a team task ([below](#team-notifications)). |
| `plugin` | Your chief drafted a reply to a [plugin](plugins.md) message, and it awaits your approval. The notification's text is muster's own: it never quotes the message or the draft. A tap opens the draft's card on the Asks page's Drafts tab (`/asks?tab=drafts#draft-<id>`). An **officer's** draft — a post or a reply — is different: when your phone can show it whole it is pushed as its phone decision card, **carrying the draft's exact text** (on the lock screen too; your decision, so you approve only what you read), with **Approve** and **Reject** on your paired phone ([below](#buttons-on-the-phone)); otherwise (and for a team's officer) it is titled `A message awaits your approval`, its body naming the officer (and, on the review fallback, why to tap and review it), and opens its card the same way ([below](#officer-notifications-decisions-only)). A route your chief makes on its own (a plugin message, agent mail included, or a task handed to a session) sends **no** notification: it is information with nothing for you to decide ([plugins.md](plugins.md#where-the-chief-routed-it)). |
| `attention` | Something new in your [attention queue](attention.md): an agent asked you a question (the notification shows the asker and the question's first line), or a mirrored Claude Code session started waiting at a prompt. One notification per item; it is withdrawn when the item is answered, dismissed, expires or stops waiting. A tap opens the item's session when it has one (a waiting window's or a held question's rendered view, an asking agent's page, an asking mirrored session's window) and its item on `/asks` otherwise, decided when tapped (`/asks/open/<key>`; [attention.md](attention.md)). A decided reply draft's `plugin` notification is withdrawn the same way. With `MUSTER_SESSION_STATE=1`, a waiting window or a stalled session is pushed instead as its **episode**: one notification per stop, titled by its window as every attention text names it, `<label> · tmux <session>:<window index> @ <host> needs you` (or `is stalled`; [attention.md](attention.md#how-a-window-is-named)), resolved when sent, its body only the state and idle time — never the session's text, except for a question muster can answer (below), whose push carries that question in full — tagged `attention-episode-<id>`, and withdrawn when the stop ends. A waiting window's episode is **not pushed at once**: it is held for 60 seconds and sent once they have passed unless the stop ended first (a window whose host drops meanwhile is still sent, once muster has known the host offline for 60 seconds too), so a prompt answered at the terminal never buzzes ([attention.md](attention.md#stalled--waiting-session-state)). **This holds for a question muster can answer too** (a held AskUserQuestion, an opencode prompt; since the follow-up to #463): its card shows at once, and its push — the question's own full-text notification, `<where> is asking`, tagged `attention-episode-<id>` — is sent only if it is still open after 60 seconds; a restart never re-sends one it already sent. Without session state, or for a window muster cannot key, the waiting push (`attention-session-<hash>`) is held by the same 60 seconds. **A stall the classifier judged is not pushed** (idle, and read by the stall classifier as asking you nothing), unless the chief says notify: it is marked **Stalled** on its row in the sidebar's Agents list instead, and keeps its row on the Asks page. A stalled session no classifier judged (none runs, or its call failed) is pushed ([attention.md](attention.md#stalled--waiting-session-state)). |
| `page` | Someone sent a response through one of your [pages](pages.md)' links: at most one notification per page a minute. |
| `page_published` | An agent published a new page for you (`page_create`): `Page ready: <title>`, its body `From agent <name>.` or `From session "<name>".`, tagged `page-<id>-ready`; a tap opens your view of it. |
| `page_shared` | An agent shared one of your pages without asking (your own opt-in, [pages.md](pages.md#when-an-agent-shares)): its own toggle, so muting `page_published` never hides that a page went public. |
| `morning_report` | Your [morning report](features.md#morning-report), **only with `MUSTER_MORNING_REPORT_PUSH=1`** (off by default: the report is stored and served at `/morning` every day either way, and it decides nothing): once a day at the server's report time, only on a day something happened overnight. Titled `While you were away`, its body counts only (`1 question for you · 3 merged · 2 stuck`), never a session's, a task's or a question's text; tagged `morning-report`, so the next day's replaces it. A tap opens that day's report (`/morning/<date>`), where its open questions are answered in place. Sent at most once per day. |
| `page_updated` | A new **version** of one of your pages was published **with `notify`** by your own script ([the publish API](pages.md)): `Page updated: <title> (v<N>)`, its body naming the token; a tap opens that version in your view of the page (`/pages/<id>/view?v=<N>`). One tag per page (`page-<id>-updated`), so a newer version replaces the older on the device. At most 6 per 10 minutes from one token ([the sender's cap](#an-agent-notifies-you)); the rest are dropped and logged. **An agent's `page_update` pushes nothing**: you heard of the page once (`page_published`), and opening it shows its current version ([below](#what-is-not-pushed)). Its own toggle, apart from `page_published`. |
| `agent_notify` | One of your agents sent you a notification with `notify_owner` ([below](#an-agent-notifies-you)). |
| `app` | One of your [app plugins](plugins.md#post-pluginv1notify-a-knock-notification) needs you: someone is waiting to join your meeting (a `knock`). Labelled **An app needs you**. The text is muster's, never the plugin's: titled with the tab label you gave the plugin, its body `Someone is waiting to join your meeting` or `<count> people are waiting to join your meeting`, never a guest's name. Tagged `app-<plugin id>-<ref>`, so a later count replaces the earlier one; a tap opens the app's tab, `/apps/<plugin id>?ref=<ref>`. Payload v2 `type: "app"`. The plugin withdraws it (`DELETE /plugin/v1/notify/<ref>`, a `resolved`, silent on a paired phone). At most one per meeting every 30 s and 30 an hour from one plugin; the rest are refused `429` and logged. Knocks have their own budget of 10 per 10 minutes and never spend the cap of 30 that every other event shares. |
| `chief_reply` | Your chief finished replying to a message you typed in one of its chats, or to your answer to its question, and no open muster page was showing that chat ([below](#your-chief-replied)). Titled `Your chief replied`, its body the reply's first line of prose as plain text (secrets redacted, fenced code skipped, a web address said as "a link", at most 140 characters), tagged `chief-reply-<chat session id>` so a newer reply in the same chat replaces the older one; a tap opens that chat. |

**The task's reference and creator.** A `review`, `agent`, `created` or
`comment` notification about a task ends its body with the task's external
reference and who created it, in parentheses: `Rotate the build key (hq
868ktt574 · by A. Person)`. The batched "N new tasks" and "N new comments"
notifications do the same for each task they list. The title is unchanged,
because a phone cuts it short. The fragment is appended after the body is cut
to its length cap, so a long title or comment can run past that cap by up to
the fragment's length (at most about 110 characters); in a batched
notification the fragments count toward the summary's cap, so fewer tasks are
listed by name.

- **The reference** is `<namespace> <id>`: a [plugin](plugins.md#task-references)
  task reference's key, or the key tag of a task a plugin filed with `create`
  (or a `clickup:<id>` tag).
- **The creator** is, for a task reference, the upstream's creator when the
  plugin's snapshot sends one (`reference.creator`). For any other task it is
  who muster recorded filing it: `chief` (your chief's `task_create_gated`;
  `agent <name>` if muster could not confirm at filing that the filer is your
  chief) or `plugin <label>` (a plugin's `create`). `POST /api/tasks` (the
  CLI's task create, hook scripts) records no one: it takes the shared hook
  token or a personal token, which name no caller, and an `X-Muster-Actor`
  header on it is ignored. Such a task, and any other with nothing recorded,
  names the producer that filed it, as the card names it (`Task drafter`,
  `Claude Code`, …). A task you filed yourself on the board names no creator:
  the notification is yours, so it would only tell you that you made it. Tasks
  created before this was recorded, and a `POST /api/tasks` with no
  `X-Muster-Source`, name no creator either.

Either part is left out when unknown, and both when neither is known. The
notification never adds the task's description or a comment's text beyond
what it already carried.

The same section has **Show technical session names** (off unless you
turn it on): a notification that names a mirrored session by its human name
then adds the window's codename (its tmux address when the host sent none)
and host after it, `Billing migration · mango:1 @ atlas` ([focus.md](focus.md#show-tmux-sessions)). It is
drawn with or without Web Push, since it also names sessions on the Asks
list, in the attention summary and on the session switcher's pills and dock
rows; its POST is `/account/notifications/tmux`
(`on=1|0`).

Under it is **Start notifications with the computer and session name** (off unless you
turn it on; independent of the switch above): every push title about a tmux
window then starts with the window's codename and host, so a phone that cuts
the end of a title still shows it — `mango:1@laptop · Billing migration needs
you`, `mango:1@laptop · A session is waiting on you`, `agents:3@laptop ·
Claude Code is waiting for you: …`
([focus.md](focus.md#tmux-name-first-in-push-titles)). It changes push titles
only, on the browser and on the paired phone alike; its POST is
`/account/notifications/codename` (`on=1|0`).

### Notification kinds

Every notification a browser shows is of one **kind**, which picks its small
type badge (Android draws it beside the time, from its alpha only, tinted for
a light or a dark shade; the large `icon` stays muster's logo, or the
server's) and the buttons it may carry. One table in the server says both,
`internal/push/kinds.go` (`Kinds`): the payload builder reads it, and a test
fails when an event or a kind has no entry in it, and when the table below is
not the server's.

<!-- push-kinds:start (generated from internal/push/kinds.go: KindsMarkdown) -->
| kind | covers | badge | buttons |
|---|---|---|---|
| `ask` | an agent's or a session's question | `/static/badges/ask-96.png` | its options (at most 2), when answerable in place; else Open |
| `confirm` | a step-up confirmation, a content set, a proposal, a dispatch approval | `/static/badges/confirm-96.png` | Open |
| `session` | a session waiting at a prompt, stalled, or noticed by the chief | `/static/badges/session-96.png` | Open |
| `attention` | anything else in the attention queue | `/static/badges/attention-96.png` | Open |
| `task` | a task ready for review, created, commented on, or its agent up | `/static/badges/task-96.png` | Open |
| `agent` | an agent finished, failed, went quiet, or notified you | `/static/badges/agent-96.png` | Open |
| `chief` | your chief replied while you were away | `/static/badges/chief-96.png` | Open |
| `connector` | an agent asks for a connector | `/static/badges/connector-96.png` | Open |
| `plugin` | a plugin draft, outreach batch or pairing request needs you | `/static/badges/plugin-96.png` | Open |
| `page` | a page published, updated, shared or answered | `/static/badges/page-96.png` | Open |
| `report` | the morning report | `/static/badges/report-96.png` | Open |
| `app` | an app needs you (a knock) | `/static/badges/app-96.png` | Open |
| `officer` | an officer's own notice (a cap hold, a held restart) | `/static/badges/officer-96.png` | Open |
| `resolved` | a withdrawal: closes a notification, shows nothing | — | none (shows nothing) |

| event (toggle) | default kind |
|---|---|
| `review` | `task` |
| `resolved` | `resolved` |
| `connector` | `connector` |
| `agent` | `task` |
| `created` | `task` |
| `comment` | `task` |
| `plugin` | `plugin` |
| `attention` | `attention` |
| `agent_outcome` | `agent` |
| `page` | `page` |
| `page_published` | `page` |
| `page_shared` | `page` |
| `morning_report` | `report` |
| `page_updated` | `page` |
| `agent_notify` | `agent` |
| `app` | `app` |
| `chief_reply` | `chief` |
<!-- push-kinds:end -->

An event's push is its default kind unless it names a finer one: an
`attention` push is an `ask`, a `confirm` (a step-up card, an owner card such
as a chief's proposal or a dispatch approval, an officer's task's dispatch
card, a content set waiting for review), a `session` (a waiting or stalled
session's episode, a notice), an `officer` notice or `fleet` proposals.

- **Buttons.** Every notification opens its item when its body is tapped, on
  every browser. Chrome on Android also draws its buttons: **Open** (the same
  as a tap), or — on an `ask` only — its options. iOS draws no buttons, so the
  tap is always the way in.
- **Which asks get option buttons.** Exactly the asks the chief chat's ask
  cards answer in place (`askAnswersInline`, the one rule): a plain, open,
  single-choice ask of your own, from an agent or a session — never a
  multi-select ask, a step-up card, a proposal or any other owner card, a
  task's ask, a team's ask, one put to the chief or one muster raised itself.
  It is decided for **each** recipient, so a team's ask shows Open to its
  members. It also needs **one or two** options, each at most 140 characters
  and none a secret scan would redact: an ask with three or more shows Open
  alone rather than two of its choices, since the shade would hide the rest.
  A notification too large to fit one push record with its option buttons is
  sent with Open instead.
- **Nothing that needs confirming acts from the shade.** A `confirm`
  notification carries Open alone whatever ask it is about. A paired phone's
  signed buttons ([below](#paired-phones-payload-v2)) are another matter: each
  is confirmed with the phone's step-up key.

### Answering from the notification

An option button posts that option to the ask's own answer route,
`POST /asks/asks/<id>/answer` — the Attention view's — from the browser's
service worker, with your session cookie (a worker's request to its own
origin carries it) and the same origin check every page's form passes. It
sends `X-Muster-Push-Answer: 1`, so the route answers one word of JSON
(`{"state": …}`) instead of a page, and the worker replaces the notification
under the same tag, quietly and without buttons:

| state | the notification then says |
|---|---|
| `answered` (200) | `Answered: <option>` (withdrawn shortly after, as every answered ask's is) |
| `already_answered` (409) | `Already answered.` — a second press, or an answer from elsewhere first |
| `expired` (409) | `This question expired.` |
| `closed` (409) | `This question is closed.` (dismissed or withdrawn) |
| `open_it` (409) | `Open muster to answer this one.` — it no longer passes the rule above |
| `gone` (404) | `This question is not there any more.` — also another person's or a team's ask: told exactly as one that does not exist |
| `invalid` (400) | not one of the ask's own options, exactly |
| no session (401) | `Sign in to muster to answer. Tap to open.` |

The route checks again, for the person pressing, everything the button was
drawn on: their own ask, still open, still passing `askAnswersInline`, and one
of its options word for word. Then it answers through the same `answerAsk`
as the Attention view, so the asker is told exactly as if you had tapped there.
A tap on the replaced notification still opens the ask.

### An agent notifies you

Any of your agents can send you a notification of its own with the MCP tool
`notify_owner {title, body?, url?}`: your mirrored
sessions (`POST /mirror/mcp`), your chief and your dispatched agents (their
gateway turns and `POST /mcp`), and an agent the chief started on one of your
hosts. It is offered while muster's own push is on (the `push` feature), and
never on a [team host](#team-notifications): a team has no one owner to
notify, and a team-owned agent's call is refused.

- **Who sent it.** The body always starts with the sender as muster knows the
  caller, never as the caller describes itself: `From agent <name>
  (dispatched)`, `From your chief`, `From session "<name>"` for a mirrored
  session, and `From session "<name>" (spawned on a host)` for an agent the
  chief started on a host. Every kind has its own fixed marker. A session's
  name is quoted (its own `"` become `'`) and cut to 60 characters, because
  a session's name can come from its own transcript: a session named
  "Your chief" still reads `From session "Your chief"`. The title is the
  agent's own, so read the `From` line to tell who sent it. Title and body are flattened to plain text, the
  title cut to 80 characters and the body to 200. One tag per sender, so a
  sender's newer notification replaces its older one on the device.
- **What a tap opens.** `url` is either a muster path (`/tasks/42`,
  `/pages/7/view`) or an `https` address on a host listed in
  `MUSTER_NOTIFY_LINK_HOSTS` ([configuration.md](configuration.md)), matched
  exactly (no subdomains), with no user name, password or port. Anything
  else is refused with a sentence: `http:`, `javascript:`, `data:`, another
  host, `//host`, `/\host`, the same written with `%2F` or `%5C`, `.` and `..`
  segments, spaces, control and non-ASCII characters. With no `url`, a
  dispatched agent's notification opens its own page, and any other opens
  muster's home. An external address is never put in a notification as the
  tap target: the notification opens muster's own `/notify/open?to=<address>`
  (signed in), which checks the address against the **current** list again
  and then redirects with no referrer. A host you take off the list stops
  working at once, also for notifications already sent. The browser opens it
  in a new window, never in an open muster tab. The Android app opens it as
  any muster path; what its shell does with the redirect is the app's own.
- **Limits.** Each sender may send 6 per 10 minutes. That cap is on top of
  your own cap (30 notifications per 10 minutes, all events together) and
  the **An agent sent you a notification** toggle in Account → Notifications,
  which is on by default.
- **What the agent is told.** The tool waits for the send and says what
  happened: `delivered` (a push service accepted it for that many devices,
  which is not proof you read it), `suppressed` with the reason
  (`sender_cap`, `owner_cap`, `muted`, `officer` for an [officer](#officer-notifications-decisions-only)), `no_device`, `failed`, or
  `not_configured`.
- **The record.** Every call writes one `audit_log` row (`agent.notify`): the
  sender and its kind, the title, the link, and the outcome. **Account →
  Notifications** lists your 20 newest. Only you read them; they are not on
  the admins' activity list.

### Your chief replied

Give your chief a long task, switch to something else, and muster tells you
when it has answered — but not while you are watching it answer.

- **When.** Once per chief turn, when the turn **ends** with a reply (never
  for each streamed piece or tool step), and only for a turn you are waiting
  on: one that answers a line **you typed** in a chief chat (the chat page,
  the chief slide-out or the composer), or the turn that delivers **your
  answer** to a question the chief asked you. A turn muster started on its own
  (a nudge, a routed message, the fresh-primary handover) is not pushed. A turn
  that failed is not either: its failure is already pushed once as
  `agent_outcome`. Nor is a turn that ends with a question to you still open
  in that chat: that question's own `attention` notification is the one you
  get. A question you answered before the turn ended (the chief waited for it)
  does not hold the reply back. A **team's** chief is never pushed this way:
  only your own chief is.
- **Only when you are away from that chat.** An open chief chat tells muster
  whether it is on screen: while its tab is visible (`document.visibilityState`
  is `visible`) and, in the slide-out, the panel is open, it says so at once
  and every 20 seconds; when the tab is hidden, the panel shut, the page left
  or another chat opened, it says it is not, at once. A reply that ends while
  any of your open pages shows **that** chat is not pushed. An open tab in the
  background, a page on another chat, or a page that stopped reporting for 45
  seconds (closed, asleep, offline) counts as away. Each tab reports on its
  own, so hiding one tab never hides another that still shows the chat
  (muster keeps at most 8 per chat, dropping the one heard from longest ago),
  and a report that arrives after a newer one from the same tab is ignored.
  (`POST /ui/agents/<name>/chat-presence?session=<id>`, `visible=1|0`;
  muster keeps it in memory, which matches its one server.)
- **Turn it off** with **Your chief replied while you were away from its
  chat** in Account → Notifications. On by default, and counted against your
  cap of 30 notifications per 10 minutes like every other.

### What is not pushed

A push is for a decision only you can make. These are listed and counted as
before, and send nothing to your devices (`internal/api/push_quiet.go` for the
ask, `page_tools.go` for pages, `morning_report.go` for the report):

| what | where it is instead | why |
|---|---|---|
| muster's own question about **any** plugin message nothing routed and its plugin did not mark a status message — from every plugin: a direct message, agent mail, a `no_reply` release approval or review request, whatever muster could not place in a session (`… Not routed to a session …`, or not acted on after 15 minutes) | the Asks page and its badge, with **No action needed** | its answer settles the message and sends nothing to anybody; a message that needs you is read there, not on your phone. The exception: a person's direct message your chief [dropped twice](plugins.md#a-message-the-chiefs-turn-ended-without) sends one notification, and several at once send one for all of them |
| a new version of a page an agent published (`page_update`) | the page, which shows its current version when you open it | you heard of the page once (`Page ready`); only your own script's publish with `notify` pushes a version |
| the morning report, unless `MUSTER_MORNING_REPORT_PUSH=1` | the chief panel's **This morning** link (once today's report is written), and `/morning` | it decides nothing ([configuration.md](configuration.md)) |

Still pushed, unchanged: step-up confirmations, owner cards, phone decision
cards (an officer's outreach batch included: nothing is sent until you tick
it), officers' asks, access-key asks, dispatched agents' and mirrored
sessions' asks, the stop ask of an agent muster auto-started, waiting and
stalled sessions.

### When a notification is withdrawn

A notification that opens something which can stop waiting is withdrawn
from your devices when it does — a `resolved` push under its tag: the
browser's service worker closes it, a paired phone cancels it. So a tap never
opens "that is no longer waiting". Each kind, and what withdraws it:

| notification | withdrawn when |
|---|---|
| an Attention item (`attention-<key>`) | it is answered, dismissed, expires or stops waiting |
| a reply draft (`plugin-draft-<id>`), an outreach batch | it is decided or expires |
| a task ready for review (`task-<id>-done`) | it leaves review |
| an app's knock (`app-<plugin>-<ref>`) | the app withdraws it, or the app is uninstalled |
| an officer's cap hold or held restart | the hold ends |
| a connector request (`connector-<id>`) | it is approved or denied (in the Connectors tab or from a session), approved by another request's shared approval or by a standing grant when its agent asks again, revoked, or its connector or its agent is deleted |
| a plugin pairing request (`pair-<id>`) | it is approved or denied, or it expires undecided (10 minutes): the Attention sweep notices, within 30 seconds, and withdraws it once |

**An Attention item's withdrawal reaches every device, whatever settled it.**
Every path that settles an ask — answered on the Attention view, an ask card
in a chat, a notification's button, the Android app, the chief or the
session; confirmed or refused; cancelled by its agent; expired; withdrawn by
a proposal — goes through one hook (`askSettled` → `attentionClear`), and so
does an ended session episode (`clearEpisode`); a test reads the source and
fails on a settling write that does not. The withdrawal goes to every one of
the owner's devices (browsers and paired phones), is never muted (the
`resolved` toggle is a task's own, "Clear a task's notification when it
leaves review"). An ask's is sent again 15 seconds later while the ask is
still settled, so one that overtook its own push or was lost on the way does
not leave the notification up; an episode's is sent once, held until its push
has landed and retried by the state pass (above).

**The sweep: a page that opens closes what is stale.** A withdrawal is a push
like any other and can still be lost (a browser offline longer than the push
service keeps a message). So whenever a muster page opens or comes back to
the front, the browser's service worker lists the `attention-…` notifications
it is showing and asks `POST /api/push/stale-tags` (`{"tags": [...]}`, your
session, same origin) which of them are about an item that is no longer
open; it closes those (`{"stale": [...]}`). Only asks and episodes are
judged, under your own row-level security; a waiting session's tag (which can
wait again under the same tag) and every other family are never reported, so
a sweep can only close too little. At most one sweep per 10 seconds. The
Android app runs the same sweep when it opens or comes back to the front,
through its device credential: `POST /api/device/push/stale-tags`, the same
question and answer, judged under the paired phone's owner
([auth.md](auth.md#paired-devices)).

Every other notification only reports something (a page published, an agent
finished, the morning report, `notify_owner`, a new session started) and stays
until you clear it.

A quiet replacement is sent with `silent` to browsers (no sound or vibration;
`renotify: false`, so it never alerts again under its tag) and with
`"update": true` to paired phones (payload v2), which the Android app draws
without alerting. Safari ignores `silent`, so it is not sent one; nor is it
sent a withdrawal (a push that shows nothing counts against a Safari
subscription), so on Safari a stale notification can stay.

**A notification you swiped away stays away.** A quiet replacement for it is
dropped rather than shown: the service worker records each tag you close (the
browser's `notificationclose`, which fires only for your own dismissal, never
for muster closing it) and skips a `silent` payload for it; the Android app
records the dismissal and drops an `update` for that tag (from version 0.4.4).
A loud alert for the tag — something new — shows again and forgets the
dismissal, and so does a withdrawal. (A browser shows nothing for a skipped
quiet update, as for a withdrawal.)

**A withdrawal never overtakes what it withdraws.** The pushes of the fleet,
connector-request and pairing tags are sent one at a time per tag, in order;
and each withdrawal (or quiet replacement) is checked again 15 seconds later —
once whatever was in flight, from any server, has landed — and sent again if
its thing is still gone.

🔴 **Every notification tag is declared.** `internal/api/push_tags.go` lists
each tag family muster sends, with how it is withdrawn or why it never is, and
a test reads every tag from the source: a new kind of notification with
neither fails, and so does one declared as withdrawn with no withdrawal in the
code.

### Every dropped notification is logged

A notification that reaches nobody leaves one line in muster's log, at the
drop, naming its tag, its event, the owner and why:

```
push: dropped tag=page-12-ready event=page_published owner=3: no device is subscribed
```

The reasons: the event is muted, the owner's cap is reached (every drop, not
only the first), the sender's cap is reached, an app plugin's knock cap is
reached, no device is subscribed, every
device refused or failed it, a team with no operator or manager whose
notifications are on, and a notification that names no owner. On a server with
no push at all, every notification is dropped, so that is logged once, for the
first.

### What is recorded

So that "which notifications do I act on, and which do I ignore?" has an
answer, muster keeps a record of each push it sends, of what a tap on it
opened, and of how each question was settled. None of it holds a
notification's text.

**The push log (`push_log`, migration 0255).** Every push muster hands to the
push service for a person is one row, whatever its kind: it is written by the
one function that sends (`sendPush`), before the send, so a new kind of
notification is recorded without anyone remembering to, and a test fails if
any other code sends a push. Each row has:

- the person, the push's **tag**, its **event** (the switch in Account →
  Notifications it falls under, or `test` / `security` for the two pushes no
  switch mutes), its **kind** (the badge in the table above; `resolved` for a
  withdrawal) and its **type**: `send` (a new notification), `update` (a quiet
  replacement under the same tag) or `withdraw`;
- the **item** its tag names, when it names one by number: an ask, a session
  episode, a content set, a reply draft, a task, a page, a connector request,
  an agent, a host dispatch, a chief chat, a pairing request or an app. A
  held question's window, a machine's coalesced task pushes, the morning
  report, an agent's own notification, an officer's notices, a dispatch
  approval named by its agent, an outreach batch and the test and security
  pushes name none;
- when it was sent, how many of the person's devices it was tried on and how
  many accepted it ("accepted" is the push service's 2xx, not "shown");
- **when its person first opened it from the notification.** A push's link
  carries `via=push&p=<key>`, a random key of its own (added to the query;
  the path is unchanged, so the Android app's payload v2 `url` is still a
  path on muster). When that person's own signed-in session opens a link with
  the marker, the row's `opened_at` is set, once. A tap in a browser and in
  the Android app (its web view is a signed-in session) both count; another
  person opening the link, the phone's device credential, and the same page
  reached any other way do not. A withdrawal has no link.

Rows older than 90 days are deleted by the retention pass.

The table holds every push handed to the push service, so it also holds
**withdrawals** (`type = 'withdraw'`: they show nothing and are never opened)
and pushes to a person with **no device** (`devices = 0`: nothing reached a
phone or a browser). A question such as "what share of notifications are
opened" must leave both out — `WHERE type <> 'withdraw' AND devices > 0` —
or it counts pushes nobody could have tapped.

**How a question was answered (`attention_asks.answered_channel`).** Next to
`answered_via` (unchanged: `browser`, `device`, `mcp`):

| channel | the answer came from |
|---|---|
| `shade_button` | a button on the paired phone's notification (a signed action) |
| `app` | the paired phone's app itself (a draft card it drew in full before Approve) |
| `web` | the ask in a signed-in browser, or in the Android app's web view |
| `web_shade` | a browser notification's own answer button |
| `mcp` | `attention_answer` from a mirrored session |
| `in_session` | a message written to the asker |

The Android app's web view and a desktop browser send the same session, so
both are `web`: muster cannot tell them apart.

**Who withdrew a question (`attention_asks.cancelled_by`).** `owner` (the
Asks page's Dismiss, the phone's Dismiss, or anything done on the owner's own
request), `asker` (`attention_cancel`, or the asker's own key), `superseded`
(the asker asked again about the same subject) or `system` (muster's own
sweeps and settlements).

Not recorded: the chief's answer to a question put to it, and a team page
card answered or withdrawn by a team member, have no channel or canceller.

### Officer notifications: decisions only

An [officer](officers.md) pushes you **only when you have something to
decide**, and a tap opens the card you decide it on. Everything else an officer
does is on its page, the sidebar and the Asks page when you look; none of it
pushes. One table in the server classifies every push an officer can cause
(`internal/api/officer_push.go`), and one function names each decision's card,
so a later change can move a card without touching each push. A test pins
every push call site in the server as either routed through that table or
named, with a reason, as one no officer reaches: a new push path fails it
until it is classified.

| what the officer did | pushes? | a tap opens |
|---|---|---|
| asked you a question (`officer_ask_person`) | yes (`attention`) | the ask's card (`/asks/open/ask-<id>`: its own page while open) |
| escalated an item to you | yes (`attention`) | the escalation's card, as above |
| filed an outbound draft its plugin passed | yes (`plugin`) | the draft's card (`/asks?tab=drafts#draft-<id>`) |
| filed a day's follows and likes | yes (`plugin`), one per batch | the batch's card (`/asks?tab=drafts#outreach-<…>`) |
| asked for a connector | yes (`connector`) | the request's card (`/connectors#connector-request-<id>`, or the team's page) |
| handed a task off with a target, or a task it filed reached an approval card | yes (`attention`), with **Approve and start** and **Don't start** on a paired phone ([below](#paired-phones-payload-v2)) | the approval card (`/asks/open/ask-<id>`) |
| its plugin refused a draft | no: the draft went back to the officer; its "awaits your approval" notification is withdrawn | — |
| its daily budget was reached (it is held for the day) | yes (`attention`), once per day | the officer's page (`/officers/<id>?owner=<owner>`), where the hold is lifted or the day's cap raised |
| its judgement pool is held by a refused cap escalation | yes (`attention`), once per hold; withdrawn when the hold ends | the officer's page, as above |
| its spend could not be read | no: muster's own failure, in its log | — |
| a host instance has not claimed its item | no: its notice is on the Asks page | — |
| published a page, or shared one under your opt-in to unasked shares | no: the page lists its links | — |
| published a new version of a page (`page_update`) | no: the page shows it | — |
| called `notify_owner` | no: the tool answers `suppressed` (reason `officer`); to ask you something it uses `officer_ask_person` | — |

What an officer's instance does through the tools every agent has is pushed as
any agent's is: a generic `attention_ask` or `page_share_request` (an ask, a
decision, opening its card), a task it moves to ready for review (the task), a
host step-up confirmation, and a host officer's window waiting at a prompt.
Each dropped officer push logs one line, `push: officer <path> is information
only: not pushed (owner <id>, tag <tag>)`.

### Buttons on the phone

A push that asks you to decide carries, on your paired phone, **at least one
button that does something**, not only the tap that opens its card. One table
(`officerPushButtons`, `internal/api/phone_decisions.go`) names each deciding
path's buttons, or why it has none; a test holds it against every path in
`officerPushes`, and another drives each path and reads the buttons the phone
really got.

| the decision | its buttons on the phone | fewer when |
|---|---|---|
| an officer's post or reply draft | **Approve**, **Reject** — the notification shows its text (and, on an app that [draws drafts](#a-phone-that-draws-the-draft), its image) | the phone cannot show the whole draft: on an older app the text is longer than the notification shows or it has any image; on an app that draws drafts it has more than one image or its text is longer than 897 characters; on either it has a video, a medium is not uploaded, or its plugin has not checked it — the **review fallback**: no button, and the notification says *Tap to review it* and why; its tap opens the draft's card |
| a day's follows and likes | **Approve all** | an entry waits on its plugin's check: none, the tap opens the batch |
| the daily budget reached | **+50% today** (half a day's budget more, for today only), **Keep paused** | — |
| an instance held in error | **Continue** (stop and start it, as its page does), **Keep held** | — |
| a post still being retried | **Stop retrying** | — |
| a post that was not sent | **Retry now** | it ended at its expiry: none |
| a question, an escalation | its own options, **Dismiss** | — |
| a connector request | **Approve**, **Deny** | it cannot be approved as it stands: **Deny** alone |
| an officer's task's approval card | **Approve and start**, **Don't start** | a team's card: none (it is approved in a browser) |
| the judgement pool held | none: nothing you do lifts it, muster retries it every pass | — |

**How.** The phone app draws buttons for an ask's options, so for each
decision that is not an ask muster files a **phone decision card** — an ask of
its own, whose options are the buttons — and pushes it in place of the plain
notification. It is not listed on the Asks page: the draft, the batch or the
officer it is about already is, and you decide it there in a browser.

- **Only your phone decides it.** A card is answered only by a tap your paired
  phone signed with its step-up key. An answer from a browser, a session's
  `attention_answer`, or any agent's or hook's credential is refused, and the
  card stays open.
- **The card's own path.** Each button does exactly what the same button on
  its card does, with the same checks (`decideDraftAs`, `decideBatchAs`,
  `retryAs`, the officer page's raise, the agent page's restart).
- **Once.** The tap is recorded first and the decision made after, so a
  double tap's second is refused (`not_open`) and decides nothing.
- **The draft's text is on the notification.** A draft the phone shows whole
  carries its exact text, on the lock screen too — your decision, so that you
  approve only what you read; a reply draft an officer wrote too. A chief's
  reply draft is not an officer's: its notification still names only who and
  where.
- **Only what it showed.** A draft's **Approve** is bound to the text and media
  its notification was built from, a batch's **Approve all** to the batch it
  counted; the store refuses an approval of anything else.
- **Withdrawn when decided elsewhere.** Deciding the draft or the batch on its
  card, raising the budget on the officer's page, a retry, or the instance
  recovering withdraws the card and its notification.
- A **team's** officer's pushes carry no phone decision card: a manager
  decides them in muster.
- **Why "Review" is the tap, not a button.** Every button the phone app draws
  is a signed action (an ask's answer or Dismiss, a connector request's
  Approve or Deny) behind its step-up prompt; it has no button that opens a
  page. So a draft the phone cannot show whole is never offered a decision
  there — not even Reject alone — and the notification's own tap, which opens
  the draft's card, is how you review it.

#### A phone that draws the draft

From muster-android 0.4.7 the app says, when it registers for push, that it
**draws an officer's draft** (`capabilities: ["draft_media"]`, below). To such
a phone muster offers **Approve** and **Reject** on a post with **one image**
too, and on a text up to **897 characters** (the most the phone's confirmation
prompt shows whole, under the card's title), where an older app gets the
review fallback:

- The card's push names what to draw: `draft`, the sha256 of the draft's text
  and of its image ([payload v2](#paired-phones-payload-v2)). The text and the
  image are not in the push (they would not fit one); the app reads them
  through the card — `GET /api/device/decisions/{card}` and
  `…/media/{sha256}` ([auth.md](auth.md#paired-devices)) — hashes what it got,
  and draws the image and the whole text only when every hash is the push's.
  Until then, and if anything does not match or cannot be read, the
  notification has **no button**; its tap opens the card.
- **Approve signs what was drawn.** The tap goes through the phone's step-up
  prompt as every button does, and the key signs the answer together with the
  two hashes the phone computed over what it drew
  ([design/android.md](design/android.md#the-signed-ask-actions-as-built)).
  muster takes such a card's Approve only with those hashes, and only when
  they are the card's: an Approve without them (an older app) or of another
  version is refused, nothing is recorded, and the card stays open. The draft
  store then checks the same hashes again under its row lock.
- **Every phone, or none.** All of an owner's phones are sent the same push,
  so muster offers what the least able one shows: one phone on an older app
  and the draft gets the review fallback on both.
- The routes serve only an **open** card's draft, while it is still exactly
  what the card binds (pending, the same text and media, every medium
  uploaded), only to the card owner's paired phone, and only an image — never
  a video — whose stored bytes hash to the card's sha256 again as they are
  read.

### Team notifications

A notification owned by a [team](auth.md#teams) reaches the team's
**operators and managers**, never its viewers. muster decides who at send
time, from the team's current members: someone who has left, a disabled
person, and a member who turned the team's switch off get nothing. This
covers every team-owned push: a team officer's asks, escalations, drafts
and outreach batches; a team's reply drafts; its task notifications; and a
member's comment on a team task (below).

- **Each member is decided on their own.** For each recipient muster applies
  that person's own event toggles, their own rate cap, their own **Start
  notifications with the computer and session name** switch, and the router's admin
  rule. A busy team spends each member's cap, not one shared one.
- **The title names the team.** It starts with the team's name and ` · `, as
  in `platform · Ana is asking`. The prefix goes on before the title is
  plained, so it survives a long title.
- **Withdrawals.** When a team's item is answered, decided or ends, its
  notification is withdrawn from the team's current operators and managers,
  whatever their switch says. A person who is removed from the team or
  downgraded to viewer is sent, once the change has saved, a withdrawal for
  each of the team's open items: asks, pending drafts and outreach batches,
  tasks in review, and officer cap-hold notices. A person **disabled** on the
  server's pages (Admin → Users) is sent the same withdrawals **before** the
  disable, on their browsers and their paired phones alike.
  - **Limits.** A disable through `muster-server accounts` (the CLI) sends
    **no** withdrawal: that process has no push service. The disable then
    deletes the person's paired phones, so their team notifications stay on
    those phones (a tap opens nothing: the phone's credential is gone), and
    on their browsers until each item's next change.
  - A notification already on its way when the person leaves can land
    just after its withdrawal, and then stays.
- **The switch.** **Account → Teams** (`/account/teams`) lists your teams,
  your role in each, and one switch per team: **Notifications from this
  team**, on by default. It is yours; a manager cannot set it for you. Off
  means no push from that team at all. Its items stay on the Asks page. The
  POST is `/account/teams/{id}/notify` (`on=1|0`); a team you are not in
  answers 404.
- **A comment on a team task.** A member's comment on a team task, typed on
  the task's page, pushes the team's other operators and managers under the
  `comment` toggle, at once, titled `New comment on task #N`, its body the
  commenter's name and the comment. The person who wrote it is not pushed.
  A comment on your own task still pushes no one. An agent's comment
  (`/agent/task/comment`, an agent's task tool) pushes no one, on a team
  task as on yours. The machine route `POST /api/tasks/{id}/comments`
  (`muster task comment`) takes the hook token or a personal token, which
  carry no team, so it never reaches a team task: it answers 404 there and
  pushes no one.
- **Open pages refresh.** A change to a team's item (an ask, a draft or an
  outreach batch arriving or being decided) also refreshes the open
  Attention and ask pages of the team's current operators and managers,
  whatever their switch says: a refresh is not a push.
- **A dropped team push is counted.** If muster cannot read who a
  notification's owner is, it sends it to the owner alone; for a team, which
  has no devices, that is nobody. It logs `push: read owner <id>'s team
  recipients: …` and counts in `muster_push_suppressed_total`:
  `reason="team_read_failed"` when the owner is known to be a team (a
  dropped team push), and `reason="owner_kind_unread"` when muster had not
  yet read the owner's kind (a person's push did go; a team's did not).
- A waiting or done push for a session on a **team host** is the team's
  episode, pushed to its operators and managers once each, through the same
  fan-out (never a viewer). No stall classifier runs for a team's session.

Push routes are session-authenticated and same-origin:
`/api/push/{vapid-public-key,subscribe,unsubscribe}` and
`/account/push/{test,preferences,{id}/remove}`.

On iOS, a page must be installed to the Home Screen before it can subscribe. The
page tells you this.

### Which push services

A subscription's endpoint is a URL that muster later POSTs to, so muster accepts
only endpoints on a known push service, on `https` and the default port:

- the browser push services: FCM, Mozilla autopush, Apple, and Windows (WNS).
  These are the only hosts a **browser** subscription (Enable, in the header)
  may name.
- your own hosts, listed in `MUSTER_PUSH_EXTRA_HOSTS`, for **paired phones
  only**: a self-hosted ntfy that delivers UnifiedPush to the
  [Android app](design/android.md). Each matches by its exact name only, with no
  subdomains or wildcards. It is empty by default. A browser can never subscribe
  on one of these hosts.

**The list is checked again at every send.** A device whose host is no longer
allowed, for example because you took it out of `MUSTER_PUSH_EXTRA_HOSTS`, is
sent nothing and removed, and the send is counted as
`muster_push_delivery_total{result="disallowed"}`.

**muster never follows a redirect on a push send.** A push service that answers
with a 3xx counts as a failed send, and the device's failure count goes up. This
applies to every push service. Without it, a listed host could redirect a send to
a host that is not on the list.

muster does not check which address a listed host resolves to. An in-cluster
ntfy that resolves to a private address works. `MUSTER_DIAL_DENY_PRIVATE` does
not apply to push sends.

⚠ If your ntfy host is behind a CDN, its bot filter may refuse requests with an
unusual `User-Agent`. muster sends Go's default one (`Go-http-client/1.1`).
A phone's registration fails with an error when muster's test push to it is
refused, so a CDN rule that blocks muster shows up there.

### Paired phones (payload v2)

A phone paired with the [Android app](design/android.md) registers its
UnifiedPush endpoint through the device routes ([auth.md](auth.md#paired-devices)).
It receives the same events as a browser, under the same toggles and rate cap,
as **payload v2**:

```json
{"v": 2, "type": "review", "id": "42", "tag": "task-42",
 "title": "<WHO>", "body": "<WHERE>", "url": "/tasks/42"}
```

- `title` and `body` are the browser notification's own lines. For most
  events that is WHO and WHERE, a waiting session included; a held
  question's lines carry the question and its options (operator decision "Full
  text always", [attention.md](attention.md#what-is-in-it)). They are cut to
  100 and 200 characters — the Android app's own limits, so it cuts nothing
  more — and never in the middle of a character a reader sees as one (an
  accent, an emoji, a flag).
- An attention **ask**'s `title` is who asks (`<who> asks`: the same words its
  Asks card and its page lead with, [attention.md](attention.md#the-sender-line)),
  and its `body` is, one line each: its **headline**
  ([attention.md](attention.md#the-headline); `Summary: …` when it is muster's
  summary rather than the asker's words), its options (`Options: a · b`),
  then the question itself — only when it says more than the headline — cut
  to what is left of the 200 characters. Payload v2 has no separate
  expanded-text field, and none was added: the app already draws the whole
  body with `BigTextStyle` (muster-android #16), so the collapsed
  notification shows the headline and the expanded one shows the options and
  as much of the question as fits. Secrets are redacted before the headline
  is cut. When muster's summary arrives after the first push, the ask is
  pushed again under the same tag with `"update": true` (below), once,
  together with any suggested replies: no second alert.
- `url` is always a path on muster, never another origin's address: an
  agent's link to an allowed external host is sent as muster's own
  `/notify/open?to=<address>` ([above](#an-agent-notifies-you)). The browser's
  service worker likewise opens only a path on its own origin from any
  notification, and anything else (another origin, `//host`, `/\host`,
  `javascript:`) opens muster's home.
- An attention **ask** adds `ask`: `{"id": <ask id>, "options": [...],
  "suggestions": [...]}`, the chips the app draws — at most three of each,
  each whole (one longer than 140 characters is left out, never cut). When the
  suggested replies arrive after the first push, the same tag is pushed again
  with `"update": true`: replace the notification without alerting again. The
  app reads both (muster-android #16, `7af3250b7`, first in v0.1.5; still so
  at v0.4.0): it draws the options as buttons plus Dismiss, at most three in
  all, never a suggestion (`AskPush.buttons()`, `MAX_BUTTONS = 3`), and the
  re-push does not alert again (`onlyAlertOnce(p) = p.update`). A chip
  a secret scan would redact is left out, never sent redacted. A payload that
  would not fit drops the suggestions, then the options, never the question.
- `"update": true` is not only an ask's to read: the app reads `update` for
  every type (its parser does, since v0.1.5) and draws the replacement
  without alerting — and silently when
  nothing is showing under the tag. From 0.4.4 it drops an `update` for a tag
  the user dismissed (until a non-update push or a withdrawal for it). An app
  older than v0.1.5 would alert once; nothing else changes for it.
- An officer draft's [phone decision card](#a-phone-that-draws-the-draft),
  pushed to an owner whose every phone draws drafts, adds `draft`:
  `{"body_sha256": "<hex>", "media": ["<hex>", …]}`, the draft's text's and
  media's sha256 in the draft's order. An app that does not know the field
  ignores it (and is never sent such a card, since it advertised nothing).
- A phone's `PUT /api/device/push` registration may carry `capabilities`, the
  names of what its app can show or take; muster keeps the ones it knows
  (`draft_media`, and `status-v1` for
  [the silent update signal](#the-silent-update-signal)) with the registration,
  replaces them at every registration, and drops the rest.
- An ask also carries `actions`, the notification's buttons: an `ask_answer`
  per option and per suggestion (naming its chip by index in `ask`, whose
  text is the answer it sends), an inline-reply
  `ask_answer` (`input: true`), and `ask_dismiss` — each confirmed on the phone
  with its step-up key and sent as a signed action
  ([design/android.md](design/android.md#the-signed-ask-actions-as-built)).
  A chip dropped to fit, or left out as secret-shaped, takes its button with
  it. The app draws the options and Dismiss as buttons (above).
- A **step-up confirmation card** is such an ask: its options are **Confirm**
  and **Refuse**, so its notification's buttons decide it with one tap, signed
  with the phone's step-up key, whose prompt shows the card's text
  ([mirroring.md](mirroring.md#confirming-a-card-from-its-notification)).
  Its title is the card's action, with the draft's id on a draft card
  (*Post to X? · Draft #484*). Its body is the card's why and the start of the post
  or summary. It has no options line, and it never carries the machine, the
  session, a hash, a media type or size, or the call's arguments
  ([what a card shows](mirroring.md#what-a-card-shows)). A
  browser's notification of it has no buttons that decide anything: a tap
  opens muster.
- A **key request card** (*Allow a task delivery key?*) is such a step-up
  card, filed when one of your machines asks for a narrow key
  (`muster token request`, [auth.md](auth.md#a-narrow-key-approved-on-your-phone)).
  Its body is "&lt;machine&gt; asks for a key that can only add files, comments and
  status to your tasks. Allow?"; **Confirm** lets that machine collect one
  task-delivery key, once, within ten minutes, and **Refuse** mints nothing. It
  expires after ten minutes. Like every card it is decided only by the phone's
  signed tap or a passkey on the card in muster.
- An **officer's task's approval card** (the approval card of an agent start
  on a task a built-in officer filed: the chief's own, or one muster filed for
  an officer's hand-off that named its target,
  [officers-builtin.md](officers-builtin.md#naming-the-target-a-card-with-no-chief-turn))
  is such an ask with exactly **two** buttons: its `ask.options` are **Approve
  and start** and **Don't start**, and its `actions` are one `ask_answer` per
  option and nothing else — no suggestion, no inline Answer, no Dismiss, even
  after a fit. Its title is *Start an agent? · <officer>*; its body is four
  lines — `Task #<id>: <title>`, `On: <where it runs>`, `Repo: <owner/name or
  none>`, and the brief's first line (or, for a hand-off, the officer's why) —
  with no options line. All four fit the 200-character body: the last line
  is kept first (an officer's why is at most 100 characters, so it is always
  whole; a brief's first line is cut to the same length), and the title,
  where and repository share what is left, the longest shortened first. The challenge's `confirms` is that title and body, so
  the step-up prompt shows what the tap decides. The signed answer is the
  card's own answer, taken exactly as a tap in muster; the start stays bound
  to the request the card shows whole (a hand-off card whose task changed
  since refuses **Approve and start** on every door, and the card stays open). A tap
  on the body still opens the whole card. **Every other approval card** — the
  chief's on a task no officer filed, a team's, a repository or clone card —
  carries no buttons and its answer from the phone is refused, as before. An
  app that predates option buttons draws the notification as any ask's.
- A **connector request** (`connector`, an agent asking for a connector) carries
  `actions` too: `connector_approve` (**Approve**) and `connector_deny`
  (**Deny**), each with its `label` and the request's id as `target`. A tap
  asks for the step-up prompt, which shows who asks for which connector, and
  the signed action is the Connectors tab's own Approve or Deny
  ([design/android.md](design/android.md#the-signed-connector-actions-as-built)).
  Only a person's request carries them: a team agent's goes to the team's
  managers with none, since a manager decides it as the team, on the team's
  page. A request no decision could approve (its connector has no credential
  yet, a pool worker asking for a GitHub-reaching connector, anything else the
  tab's Approve would refuse) carries **Deny** alone. An app that does not
  know the ids draws no buttons for them, and the notification still opens
  the request's card.
- A [notice](attention.md#notices) (a live chief nudge) is an `attention` push
  with **no** `ask` and **no** `actions`: its title names where the session is
  (`<where> may be waiting on you`, [attention.md](attention.md#how-a-window-is-named)), its body the session's
  focus title (with its age past a day, `· 2d`: [focus.md](focus.md#how-old-a-focus-is)) and the chief's message, its `url` the tap route. Every Android
  app version draws buttons only from `ask`, so on any of them, including one
  that predates notices, it is a plain notification on the asks channel whose
  tap opens the session.
- **A phone's push is exactly 4096 bytes.** muster pads every encrypted push to
  one 4096-byte record, so a payload v2 may be at most 3993 bytes
  (4096 − 86 header − 16 tag − 1 delimiter); the encryption library itself
  refuses anything larger. So muster never sends ntfy a message over its
  default 4096-byte limit, which ntfy would accept with HTTP 200 and silently
  cut short, leaving the phone unable to decrypt it (that matters for senders
  that do not pad to one record). muster checks the size before sending, so an
  over-budget payload is **refused, not sent**: it is logged
  (`push: REFUSED …`), counted as `muster_push_delivery_total{result="oversize"}`,
  and does not count as the phone failing.
- A withdrawal is `{"v": 2, "type": "resolved", "id": …, "tag": …}` and shows
  nothing. Phones always get it; Safari browsers are still spared it.
- Which payload a device gets depends on the kind recorded with its
  subscription, not on its push host.
- Payload v2's `actions` are sent only for an ask and a connector request (above); a
  browser's buttons are its own ([Notification kinds](#notification-kinds)). There
  is no `conv` field yet, and there is no `state`: the phone reads
  [its summary](#the-phones-summary) instead.
- ⚠ **ntfy does not check VAPID** on UnifiedPush (`up*`) topics, so anyone who
  learns a phone's endpoint can publish to it. The app's rule of dropping every
  message it cannot decrypt is the **only** check that a message came from
  muster, and it is load-bearing.
- muster sets no Web Push `Topic` header, and ntfy ignores one anyway, so a
  push that was not delivered is not replaced by a newer one.

### The phone's summary

`GET /api/device/state` is what the Android app's home-screen widget draws. The
phone reads it with its device credential and no signature
([what that means for a stolen one](decisions.md#a-paired-phone-reads-a-short-summary-with-its-credential-alone)).

```json
{"v": 1, "as_of": "2030-01-02T14:32:05Z", "detail": "summary", "partial": false,
 "counts": {"needs_you": 2, "working": 5, "finished": 3, "quiet": 1},
 "decisions": [
   {"id": "ask:2164", "who": "Shop redesign", "line": "Which header should the new page use?",
    "context": "The new page is ready but for its header.",
    "since": "2030-01-02T14:20:00Z", "path": "/asks/asks/2164",
    "answer": {"ask": 2164, "options": ["Compact", "With photo"]}}],
 "agents": [
   {"id": "s:9f2c51d07a3e", "name": "Search speed-up", "state": "working",
    "since": "2030-01-02T13:28:00Z", "path": "/mirror/view?host=…"}],
 "chief": {"unread": 1, "path": "/agents/chief?session=7"},
 "links": {"needs_you": "/asks", "working": "/tasks#menu", "finished": "/tasks#menu",
           "settings": "/account#devices"}}
```

- **`needs_you` is the number on the Asks badge**, from the same read. A stalled
  session is one of the badge's items, so it is in `needs_you` and is a `quiet`
  agent too; it asks nothing, so it is not one of `decisions`.
- **`null` is unknown, never none.** A count is `null` when its source is off on
  this server, or failed; `partial` is true only when something failed.
  `working` and `quiet` need session state
  ([configuration.md](configuration.md)). `finished` also needs the fleet digest
  and a GitHub App you may use: it is a stopped session whose latest pull
  request GitHub says is closed. Without them such a session is `quiet`.
- **`decisions`**: at most 10. A confirmation comes first, because it lapses in
  minutes; then what holds a session up; then drafts and tasks to decide; then
  notices; the newest first in each. `line` is one line of plain text, at most
  140 characters, with secrets redacted. For a session at a prompt it says only
  that it waits, never the command. A notice about a scheduled job, or about
  something on one of your computers, says so in fixed words: its own text names
  the computer.
- **`context`**: why it asks, one plain paragraph of at most 280 characters,
  redacted. It is the asker's own reason, or what the session is working on
  ("Working on: …"). A longer one ends in "… (cut: open it for the rest)". It is
  left out when there is none, and when the card's why holds the session's last
  words, which are a chat's.
- **`answer`** is there only when `who`, `line`, `context` and the options are
  everything the ask's card shows
  ([the rule](decisions.md#a-paired-phone-reads-a-short-summary-with-its-credential-alone)),
  and only for a phone with a step-up key.
- **`agents`**: at most 30, working, then quiet, then finished. One that waits
  on you is in `decisions` instead, and is in none of the three counts. `since`
  is left out where muster does not know it.
- **`chief`** is `null` when you have none, or turned it off.
- **`links`**: the page behind each number, and where this phone's setting is.
  Each opens as it is, with no redirect. Your agents have no page of their own:
  `#menu` opens the sidebar on their list.
- **Numbers only**: with that set for the phone (**Account → Devices**),
  `detail` is `"numbers"` and `decisions` and `agents` are empty. `links` still
  come. Pairing the phone again sets it back to names and questions.
- **Conditional reads**: the `ETag` covers everything but `as_of`, so an
  unchanged summary answers `If-None-Match` with `304`.
- **What it costs**: one computation is about 20 database queries, however many
  sessions there are, and is reused for 10 seconds while nothing changes, for
  all of your phones. A phone is held to 60 requests a minute on all its routes
  together.

#### What a phone asks for besides

`GET /api/device/state?include=chief_work,pages` answers the same summary with
two more parts, either or both. Without `include` the answer is unchanged, its
`ETag` too; a name muster does not know is ignored.

```json
{"chief_work": {"total": 2, "items": [
   {"id": "task:812", "title": "Make the search faster", "state": "working",
    "who": "Search speed-up", "since": "2030-01-02T13:28:00Z", "path": "/tasks/812"},
   {"id": "task:815", "title": "Check the backups", "state": "queued", "who": "",
    "since": "2030-01-02T14:30:00Z", "path": "/tasks/815"}]},
 "pages": {"total": 1, "items": [
   {"id": "31", "title": "Weekly report", "updated_at": "2030-01-02T09:00:00Z",
    "path": "/pages/31"}]}}
```

- **`null` is unknown or off, never none**: `chief_work` is `null` when you have
  no chief or turned it off, `pages` when pages are off here, and either one when
  it could not be read (`partial` is then true). Nothing to list is
  `{"total": 0, "items": []}`.
- **At most 20 items each**; `total` is the real number. A phone set to numbers
  only gets the totals and empty lists.
- **`chief_work`** is what your chief has in flight, as its own screens show it:
  the agents it started (or that were started in its name), the windows it opened
  on your computers, the starts that wait for a free slot, the tasks and requests
  it put in a session, and its open cards about a task or a start. One task is one
  row.
  - `waiting`: on you. A card or a question is open, or the work stopped without
    saying that it is done (it failed, got stuck, or went quiet).
  - `working`: an agent or session has it.
  - `queued`: it waits for a slot, or for its session to be free.
  - `finished`: an agent said it was done in the last 24 hours, and you have not
    read its replies. Work in a session is never `finished`: muster cannot tell
    whether you saw it, so it leaves the list.
  - A task that is complete is not listed, nor one in a session that is ready for
    review, was handed back, or whose session answered and has since closed.
  - The list goes waiting, working, queued, finished; the newest first in each.
- **`who`** is the agent's or session's name, the chief's for its own card, and
  empty while nobody has the work.
- **`pages`** is your own pages (not a team's), the one with the newest activity
  first, as the Pages screen orders them. An answer on a page is activity.
- **Titles and names only**, each one line of plain text, at most 140 characters,
  with secrets redacted. A task with no title is called by its first line, as
  everywhere in muster. A request you typed, and a start with no task, are listed
  in fixed words ("A request of yours", "A new agent"): their text is a chat's.
  Nothing says what a page holds, or has its share link.
- **`path`** opens as it is. Work in a session opens its task, or your chief: a
  session's own address names its computer.
- **What it costs**: about ten queries more, however many items there are, and
  only for a phone that asks.

### The silent update signal

When a phone's summary changes, muster sends it a push of type `status`:
`{"v": 2, "type": "status"}`, encrypted like every other, and nothing else in
it. The app reads the summary again and draws no notification, ever.

- **Only to a phone that takes it**: one that registered with the capability
  `status-v1`, each phone for itself, and only while it is paired. A browser is
  never sent one.
- **At most one a phone every 30 seconds**, and the last change is always
  followed by one: changes inside the 30 seconds are one signal at their end.
- **Only when that phone's own summary changed.** An event that changes no name,
  line, state or number sends nothing, and a numbers-only phone is told only of
  numbers. The time a working session's turn began does not count.
- **For the two parts a phone asks for, only to a phone that reads them**: a
  change to your pages or to the chief's work signals the phones whose last read
  had that part in `include`, inside the same 30 seconds. After a restart muster
  does not know which do until they read again.
- **It is sent to be forgotten**: with a life of 60 seconds and normal urgency, so
  a push service that honours them does not keep a pile for a phone that is
  away. ⚠ **ntfy reads neither** on a UnifiedPush topic
  ([design/android.md](design/android.md#what-muster-changes)), so there a phone
  that comes back gets every signal ntfy kept for it, and the app should read
  the summary once for all of them.
- **It is not a notification**: no toggle mutes it, it does not spend the cap
  your notifications share, and it is not in
  [what is recorded](#what-is-recorded). It is counted in
  `muster_push_delivery_total`.
- **What it can miss**: what was waiting to be signalled when muster restarted,
  until the next change; and a pull request closed on GitHub, which nothing
  tells muster at that moment. The app also reads the summary on every other
  push, when it is opened, and every 15 minutes.

## Installable app (PWA)

- **The manifest** (`/manifest.webmanifest`) declares a standalone display, any
  and maskable icons at 192 and 512 px (muster's mark, [brand.md](brand.md)),
  and two narrow screenshots. A notification's small badge is its kind's
  ([above](#notification-kinds), `/static/badges/<kind>-96.png`), or the mark
  in white, `badge-72.png`, for one that names none. Neither the
  manifest nor `/sw.js` needs a session. On a server with a [logo](branding.md) its icons are the logo's
  192 and 512 px squares (purpose `any`, no maskable icon), and every
  Web Push notification's `icon` is the logo's too. The Android payload (v2)
  carries no icon; the app reads the logo from `GET /api/instance`.
- **An Install button** appears when the browser offers installation, and never
  inside an installed app.
- **The service worker** (`/sw.js`) is stamped with the build version, so each
  deploy counts as an update. An open page offers the update instead of taking
  it. The worker serves an offline shell, but only while you are offline.
- **The share target:** sharing a link or text to muster opens a pre-filled
  new-task sheet. Nothing is saved until you submit it.
- **Shortcuts:** New task, Tasks, Agents.
- **The badge:** the app icon shows the ready-for-review count, kept current over
  the page's event stream.

## Several servers (the server switcher)

If you use more than one muster server (a separate deployment at its own
address, with its own account), the sidebar's top row switches between them.
It is the web app's counterpart of the Android app's switcher; the design and
what it cannot match is [design/web-server-switcher.md](design/web-server-switcher.md).

- **The row** shows the server you are on as its logo alone (or, with no
  logo, a monogram: the first letters of its name; with no branding at all,
  muster's own square mark). In the list, each server also has a small dot
  of its colour. Its name
  is the button's label for a screen reader and its tooltip. On a phone it is
  in the menu (the button at the top left). Tap the logo, or press Enter on
  it, for the list of servers, even when this is the only one (Add server is
  there); the one you are on is marked **In view**. Escape closes the list.
- **The list** shows each server's logo (or monogram) and name, not its
  address. Only two servers with the same name show their addresses, so you
  can tell them apart.
- **Add server** asks for the other server's address
  (`https://muster.example.com`; `http://` only for `localhost` or
  `127.0.0.1`). Only the address's origin is kept: a path or anything after
  `?` is dropped. An address with a user name or password in it is refused.
  At most 8 servers, this one included.
- **Switching** opens the other server in this window. You sign in there as
  usual; each server keeps its own sign-in, and its own installed app if you
  installed it.
- **The way back:** a switch tells the other server where it came from (in
  the address after `#`, never sent to the server), and that server offers to
  add it to its own list, also after you sign in there. It asks; it never adds
  it by itself. Because any link can carry the same request, the offer says
  "A link asked", shows the server's full address, and starts on **Not now**.
  Add it only if it is a muster server you use.
- **Labels and logos:** another server is labelled by its address until you
  give it a label of your own. Its display name is not shown, because this
  page never reads another server's data. Its [logo](branding.md) is drawn
  straight from that server (an image of its `/brand/icon-192.png`, with no
  referrer), and only while the list is open. A server with no logo, or one
  that is down or behind a sign-in proxy that does not let `/brand/` through
  ([branding.md](branding.md#behind-an-edge-that-signs-people-in)), shows its
  monogram and label. The server you are on shows its own name.
- **Manage servers** renames a server's label (empty: its address again) and
  removes a server from the list. Removing does not sign you out
  of it or turn off its notifications: do that on that server.
- **Notifications:** turn them on on each server (Web Push belongs to one
  address). Each server's notifications then arrive with its own icon, and a
  tap opens that server.
- **Where the list is kept:** in this browser, for this server's address
  (`localStorage`, key `muster-servers`): the addresses and your labels,
  nothing else. It is not synced to other browsers or
  devices, each server has its own list, and anyone who uses this browser
  profile on this server sees it. On iOS an app added to the Home Screen keeps
  a list separate from Safari's.
- **What another server receives** from this one: nothing but the image
  request for its public `/brand/icon-192.png`, with no referrer, and the
  navigation when you switch, which carries no referrer and no path of this
  server. No script on this page reads anything from another server.
  muster's pages may *draw* exactly that one path from another address (the
  CSP's `img-src`). `connect-src` stays `'self'`, and `/api/instance` and
  `/brand/` send no CORS header. muster's sign-in cookie is
  `SameSite=Lax`, so a cross-site image request carries none. Between two
  servers on sibling subdomains of one site, it may carry the other server's
  own cookie, to that same server's public image route.
- **Use a separate host name for each server.** Cookies are not port-scoped,
  so two muster servers on different ports of one host share one
  cookie jar (`muster_session`, or `__Host-muster_session` on https) and see each other's sign-in cookie on every
  request, with or without the switcher (it adds nothing beyond ordinary
  navigation between them).
- **A server addressed by IP** may show no logo, only its monogram and label:
  the CSP's wildcard host does not match IP addresses in browsers that follow
  the spec (`localhost` and `127.0.0.1` are listed explicitly).
