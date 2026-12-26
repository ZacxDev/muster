# Session focus

Every session — a dispatched agent or a mirrored Claude Code window — can carry
a **focus**: a short title (stored whole) and one to three sentences saying what
it is working on now. The search palette (the magnifier in the sidebar or on the
bottom bar, which every signed-in page with the sidebar draws, or `/`; it finds screens, asks and pages too, see
[mirroring.md](mirroring.md)) finds a session by its focus title and shows it beside the
session's name, but ranks matches by the **name** first, so typing a name still
puts that session first. A session's page lists its focus over time behind the
header's focus-history button ([below](#focus-history)). (The Agents list page,
whose cards were headed by their focus, is retired.)

## How old a focus is

A focus title says what the session was doing **when it was written**. An idle
session keeps its last title for days, so wherever a focus title is shown — the
second line of a row in the switcher dock, the second line of a search palette
result, and the bold focus line of a row in the Asks list — its age follows it
once it is **older than a day**, in whole days: `Bisecting the flaky tunnel
test · 2d`. A title **older than four days** is also marked stale and drawn
muted (italic, faded). A newer title shows no age. The age is labelled for a
pointer and a screen reader ("Summary from 2 days ago", ", out of date" when
stale), since an Asks card
also shows how long it has waited in the same shape.

A chief **notice** on the Asks list shows the session's title as the chief saw
it when it decided to nudge. It gets that title's age while the session's
stored focus still has that title; once the session has a newer title, the
notice's older one shows no age. The same holds for the notice's **push**: its
body leads with the title and, past a day, its age (`Bisecting the flaky tunnel
test · 2d`), worked out when the push is sent. A title set within the day
carries none, as everywhere. The age is never cut off: a title long enough to
crowd it out is cut instead (with `…`), so the title and its age take at most
half of the 200-character body and the chief's message keeps the rest.

The chief's `fleet_list`, `sessions_overview` and `focus_search` (its current
focus search) rows, and its `attention_list` items, carry the same age beside
each focus title: `focus_set_at` (when it was written, RFC 3339, like every
other time in those answers), and `focus_age` (`"2d"`) past a day, from the same
rule. They carry no stale flag: the age says it, and in those tools "stale"
already means a failed refresh (`focus_problem`). `focus_set_at` is
there so the chief can tell a title set an hour ago from one set yesterday,
which the whole-day age does not show. A session with no title carries neither.
A [chief nudge](chief-nudges.md)'s stall check is given the title's age in words
on the line after it (`focus title set 2d ago`), and the
[attention summary](attention.md)'s `why` for a notice is its push's first line,
age included.

The age is the time the focus was last written. It is worked out by the server
when the page (or the switcher, the list, the push or the tool's answer) is
made, from one rule (`internal/ui`'s `FocusAgeOf`) on one clock, the server's; the dock and the palette draw what the server
decided and hold no rule of their own, so an age is as old as the page showing
it. A refresh that fails keeps the old title and its time, so a session whose
refresh keeps failing ages like an idle one. In the dock and the palette the
title is cut to fit one line, and the age after it never is.

Your **chief** reads focus to decide which session should handle something
(`fleet_list`, `focus_search`). It never computes focus itself.

Focus needs a database. It is stored in `agent_focus` (migration `0020`), one
row per session, owned and under row-level security. Its history is in
`agent_focus_history` (migration `0022`); see [focus history](#focus-history).

## The repository chip

The second line of a switcher dock row and of a search palette result — the
focus title and its age ([above](#how-old-a-focus-is)) — starts with the
session's **repository** as a small chip, `widget-api  Bisecting the flaky tunnel test · 2d`:
the repository's name with its owner left off (the line is narrow, and the
owner rarely tells two of your sessions apart), and the whole `owner/name`
in the chip's tooltip and accessible name. The chip is never cut for the
title (a very long name is capped and cut with `…`); the title is still what
gives way, and the age still never does. A session with a repository and no
focus title shows the chip on its own; a session with no repository shows no
chip and no placeholder. Typing the chip's text in the palette or the dock's
filter finds the session.

It is the chief's `repository` ([the repository](#the-repository)), by the same rule over the same
inputs: a window's GitHub origin and checkout folder and — with the fleet
digest on, as `fleet_list` weighs them — its newest pull requests, so a
session in a hub checkout whose pull requests land elsewhere is named where
they land. A page **reads no pull requests to draw it**: they come from an
in-memory cache, filled whenever `fleet_list`, `fleet_view`, `fleet_search`
or the digest card reads them anyway, and refreshed by at most one
background read per owner every two minutes when a page finds a session's
copy missing or older than that. So a chip follows a new pull request within
about two minutes, and right after a restart (nothing cached yet) or when a
copy is over 30 minutes old it names the checkout's repository until the
refresh lands. With the digest off `fleet_list` weighs no pull requests,
and neither does the chip.

## What a session is

| kind | keyed by | notes |
|---|---|---|
| `agent` | the agent's id | deleted with the agent |
| `mirror` | the **Claude Code session id** of the conversation in the window | not the tmux window id |

A mirrored session is keyed by the conversation, not the window, so its focus
survives tmux reissuing window ids and follows a conversation into another
window. `muster-mirror` reports the id per window (`claudeSession` in its
window list). An older `muster-mirror` does not, and its windows simply have no
focus. Only Claude Code windows, and opencode windows whose host names their
session, have one.

The transcript **path** is not sent to the server. The window list is one
WebSocket message, and its largest case already fills 96% of a frame; muster
reads a transcript through the host's own transcript stream instead (below).

## A session's name

A session is headed by a **name** that does not move, with its focus as the
line under it. The focus changes with the work; the name is how you find the
same session tomorrow. One rule decides it (`internal/sessionname`), and the
first of these that a session has wins:

| rank | name | where it comes from |
|---|---|---|
| 1 | **manual** | the name you gave it: **Rename…** in the session's ⋯ menu (the bar on every session page), or an agent's own ⋯ menu, or your chief's `session_rename` ([below](#renaming-from-the-chief)). Saving renames the page in place, with no reload: the page's header, its tab's title, the switcher and the sidebar read the new name, and focus moves to the title. Nothing automatic ever replaces it. An empty name hands the session back to the rows below. |
| 2 | **system** | a name muster pinned for a role: the chief, an officer's instance. The rest of muster finds the role by it, so the automatic name never replaces it. |
| 3 | **dispatch** | an agent dispatched from a task: `#42 · Fix the login bug`. It is the agent's stable name: it never changes on its own, and only a manual rename replaces it. |
| 4 | **auto** | the session's **first good focus title**, frozen ([below](#the-name-bar)). Set once and never changed by a later focus. (A task-dispatched agent's auto name is frozen too, but never shown: its task name ranks above it.) |
| 5 | fallback | the session's technical id: an agent's slug; a mirrored window's host label or tmux session **without tmux's window index** (`mango`, not `mango:1`). |

A mirrored window's **host label** (`muster-mirror -labels-file`, drawn as
`<codename>:<window index>`) ranks as a fallback, not a name: it is the
operator's codename for a tmux session, shared by every conversation that
window ever holds. Once the conversation has an auto or manual name, the label
moves to the row's tooltip and the search palette (it is still what the
palette matches first). An agent's display name ranks by who set it
(`agents.display_name_source`, migration `0090`): `manual`, `system` and
`dispatch` above the auto name, `default` (the slug, copied) as the fallback. Existing rows were classified once by the migration: a chief
(slug `chief` or `chief-<owner id>`) is `system`, the slug copied is `default`, `#<id>` or `#<id> · …` is `dispatch`, `officer <id> #<n>`
is `system`, and any other display name is `manual`, since a person set it.

The name is **stored**, not derived: focus history is pruned after 30 days, so
"the oldest title" would move. The auto and manual names are columns of the
session's focus row (`agent_focus.name_auto`, `name_manual`, migration
`0090`), which lives as long as the session: an agent's dies with the agent; a
mirrored one is pruned with its focus a retention after it was last seen, but a
row carrying a name (auto or manual) is kept 90 days longer. A mirrored session's
manual name follows its **conversation** (the key its focus has), so it moves
with the conversation to another window, and a window that later holds a
different conversation is not called by it. A window with no conversation
muster can see (a shell, an older `muster-mirror`) cannot be renamed. An
agent's manual name stays its display name, so the chief is still found by its
display name.

### Renaming from the chief

muster owns session names: Claude Code's own `/rename` is never read. Ask your
chief to rename a session and it calls `session_rename`
([chief.md](chief.md#renaming-a-session-session_rename)), which writes
through the same function as **Rename…**: a mirrored session's
`agent_focus.name_manual`, an agent's display name. Both check the name the
same way (1 to 60 characters, one line) and treat saving the name a session
already has, when it is an automatic or task name, as no rename (even a task
name longer than 60 characters). With no name given, the chief re-titles the
session from its current focus title if it passes [the name bar](#the-name-bar),
and the call fails otherwise. The chief never gives a session the `chief`
label and never renames itself, because that label is how muster finds it.

### Where the name is used

Every surface that names a session asks the same rule (`internal/api/names.go`
holds its only callers; `TestTheSessionNameCallerLedger` lists every surface):

- **the owner's views**: the sidebar row (the name, then the live focus and
  its age), the switcher's pills and dock, the search palette, the agent page,
  the Rendered view and the terminal page (header and `<title>`), the
  notifications panel, a dispatch card in the chief's chat, and the Asks list;
- **pushes and attention**: an ask's title (`<name> asks`), a chief
  notice's, a stalled or waiting session's, the Asks row, `attention_list`'s
  `name` and the attention summary's `title`;
- **the chief's tools**: `fleet_list` and `sessions_overview` rows (`name`),
  `focus_search` hits (`name`), `fleet_report`, the route candidates and
  `route_to_session`'s text, `task_forward`'s label, the connector requests it
  decides, a mirrored session's ask label, and the [stall check](chief-nudges.md)'s
  prompt, which names the session (`session: <name>`) above its focus title.
  (An agent's ask is stored with the display name it had when it was filed —
  a record, not a live name — and is named by the rule when the item is
  shown.)

A named session's **technical ids** — an agent's slug, a window's codename,
tmux address and host — are off those main surfaces. A mirrored window says
where it runs in words, **on &lt;host&gt;** (its tooltip, the line under its
name on an Asks card); its exact tmux address (`tmux fern:1 @ atlas`) is
behind the **ⓘ** beside it — on its Asks card, its ask's page and its page's
header, and a chief chat's session card — in a details sheet with a **Copy**
button. That sheet leads with the window's codename exactly as a
codename-first push spells it (`mango:1@atlas`,
[below](#tmux-name-first-in-push-titles)), with its own **Copy**, so you can
tell which session a notification was about; the tmux address is under it. A
window its host gives no label is called by its tmux address, so its sheet
shows that address once, with no codename row. Its codename is
still what the palette finds the session by (first). An agent's slug stays its
tooltip.

**No window index in a name.** tmux numbers a window (`:1`); that number is
not a name, so a window with no human name is called by its codename without
it (`mango`). Two such windows of one host that would read alike are told
apart by their window (`mango · window 2`), and only when their windows share
a number too by their tmux address.
The chief keeps them where it needs an address: every row's `id`
(`agent:<id>`, `mirror:<session key>`), a mirrored row's `where`, and
`fleet_list`'s `code` (an agent's slug). A waiting session's push
**body** still says where it waits. A session with no human name yet is
called by its technical id everywhere, as before.

### Show tmux sessions

A per-user switch, **Account → Notifications → Show technical session names**
("Adds each session's technical name to notifications and the session lists";
its ⓘ shows an example, `mango:1 @ atlas`), off for every user until they turn it on (stored in
`notify_preferences`, migration 0094; no row is off). On, a session called by
its human name is also shown by the window as muster named it before sessions
had names — the host's label for it and the host, or, when the host sent no
label, its tmux session and window index and the host:

    Billing migration · mango:1 @ atlas
    Billing migration · scratch3:5 @ atlas

**In notifications** that place follows the name: wherever the attention
queue names a session by its human name — the push title of an agent
question from a mirrored session, of a held question or of a chief notice,
the Asks list row, the attention summary's `title` and `attention_list`'s
`name` — and a stalled or waiting session's push title ("… needs you", "… is
stalled") and its "Stalled / waiting" row. (A waiting window's own push keeps
its fixed title and already says where it waits in its body; to put the
codename at the front of every push title instead, where a phone does not
cut it, see [Tmux name first in push titles](#tmux-name-first-in-push-titles).)

**In the session lists:** a pill on the switcher bar gets a second, smaller
line under its name, the codename alone (`mango:1`: the pill's host icon
already names the host, and a host name would make the pill wider than its
name; the line is capped and cut with "…"). It sits inside the pill's 32px,
so the bar is as tall as with the switch off. The dock's row gets a muted
line, `mango:1 @ atlas`, under its focus title (the second line when it has
none). The sidebar's row gets the same muted line under its name and focus
title, and so does the command palette's result for it (the search picker,
opened from the bar's magnifier, the sidebar's, or `/`); the palette's
result then leaves out the bare codename it would otherwise draw under a
name with no focus title, since the line starts with it. What the palette
finds an entry by does not change. Each is text in the pill or row, so it is
part of its accessible name. Live refreshes keep it: the bar's and the
sidebar's rows are drawn by the server on every render (the sidebar's on
every SSE or minute's refetch of its partial), and the palette draws its
results from those rows' `data-switcher-tmux` each time it is opened or the
sidebar's rows land.

The window is the one that holds the conversation when the text is made (for
a stop whose conversation no window holds now, the place stored on the stop,
by its codename when its host still gives one), shown verbatim. It is decided
in one place (`tmuxPlace`, `internal/api/names.go`: notifyName adds it to a
notification, `mirrorCards` puts it on the lists' entries);
`TestEveryNotificationSurfaceAsksForTheTmuxAddress` classifies every surface
on the name ledger as a notification, a list, or one it does not apply to,
and `TestOnlyMirrorCardsSetsTheListsCodename` keeps any other code from
setting the lists' value. In the ui, `TestOnlyTheEntryHelpersDrawTheCodename`
pins what draws it: the one attribute helper (`entryTmuxAttr`, on a pill and
a sidebar row), the pill's and the sidebar row's line, and the two scripts
(the dock's and the palette's) that read the attribute.

Nothing else changes: a session with no human name is already called by its
place (nothing twice), and so is one whose human name IS its codename (a
manual name `mango:1` on the window labelled `mango:1`: no second line, no
`mango:1 · mango:1 @ atlas`); an agent has no tmux window and gets nothing; a
session no window shows now gets no address (muster names no place it cannot
see). Off — or with no database, or when the switch cannot be read — every
text and every pill is byte for byte what it was before the switch existed.

### Tmux name first in push titles

A per-user switch, **Account → Notifications → Start notifications with the
computer and session name**, off until the user turns it on
(`notify_preferences.codename_first`, migration 0117; no row is off), makes
every push title about a tmux window START with that window's codename and
host, compact — the host's label for the window (its tmux `session:window`
when it sent none), `@`, and the host the session list shows — so a phone
that cuts the end of a title still shows which window it is, and on which
host (hosts share one table of codename labels, so `mango:1` alone can be
two windows):

    mango:1@laptop · Billing migration is asking          an agent question from a mirrored session, a held question
    mango:1@laptop · Billing migration may be waiting on you   a chief notice
    mango:1@laptop · Billing migration needs you          a waiting episode ("… is stalled" likewise)
    mango:1@laptop · A session is waiting on you          the waiting window's own push
    mango:1@laptop · Agent dispatched from your session   an approved dispatch, the dispatching window
    agents:3@laptop · Claude Code is waiting for you: …   a host dispatch's outcome ("… finished: …" likewise)
    plum:4@laptop · Your new session started              a successor's start

A title that already said the host (`… on laptop …`) drops it: the front
says it. A session is named by its human name; with "Show tmux sessions" on
too, the place is said once, at the front. A human name that IS the codename
becomes the front (`mango:1@laptop is asking`). A session with NO human name
keeps its tmux address after the front, so the title still carries a
typeable target — `mango:1@laptop · tmux scratch13:1 is asking`, or just
`main:1@laptop is asking` for a window with no label — and its host offline
is still said. The switch changes push titles only (the browser's and the
paired phone's alike), never the Asks list, the summary or the session lists.

The front names only a window a host lists NOW — the owner jumps to it. So
these keep their title unchanged: an agent (no tmux window); a session or
episode whose window no host lists now (an episode's stored index may be
stale after a tmux renumber, so its session's codename with that index is
never a front); a host dispatch or a successor whose window is not listed
(what is stored is a tmux window id, not a place); and pushes about no tmux
window (a task, a page, a connector request). Off — or with no database, or
when the switch cannot be read — every push title is byte for byte what it
was.

The codename itself is `mirror.Place.Codename` (`internal/mirror/order.go`),
the one rule a session's place sheet (the ⓘ beside a session) also spells it
by, so the sheet names the window exactly as the push did. The titles are
`codenameTitle` / `codenameLed` (`internal/api/names.go`); the push sink
(`goNotify`) sends the declared title, and `TestEveryPushTitleIsClassifiedForCodenameFirst` classifies every
push title in the package.

### The name bar

The auto name freezes from the first focus that passes this bar, in the same
database write that stores that focus (`focus.Nameable`, checked in code, not
asked of the model):

- the conversation has had a **real turn**: a prompt from the person that is
  not an opener, answered by a reply. An opener is a prompt made only of
  greeting, "carry on" and acknowledgement words (`hi`, `continue`, `ok go
  on`): a closed vocabulary in `internal/focus/names.go`, matched word for
  word;
- the title is one the summarizer may keep (`FeedableTitle`: within 60
  characters, plain, no markdown, passing the [title
  rules](#what-the-summarizer-must-answer));
- it has at least **two words**;
- it is not itself an opener (`Greeting the user`, `Continue previous
  session`, `Awaiting user instructions`).

A title with one word outside that vocabulary passes (`Greeting cards for
the team`). Until a focus passes, the session keeps the name below it in the
table.

### When the work moves on

A name is frozen, but the work can move on. When it has, the session's page
(an agent's page, a window's Rendered view) **offers** a rename in a one-row
banner under its header: **Suggested name** (what the banner is, in its
tooltip), the offered title ("Fixing the Stripe webhook retry"), a **Rename**
button and **Keep** as a quiet text link. A long title is cut with an ellipsis
and shown whole in its tooltip; on a narrow phone the buttons may take a second
row, never more. muster never renames a session on its own.

Both buttons are answered **in place**, without reloading the page: the banner
goes, a screen reader hears "Renamed to "…"" or "Kept the name", and on
**Rename** every place the page names the session — its header, the full-title
popover, the tab's title, the switcher's pills, the sidebar and the rename
dialogs' prefill — reads the new name. Nothing else on the page is redrawn, so
a draft in the composer, the open stream and the scroll position stay as they
were; focus moves to the session's title. Without JavaScript both are plain
form posts answered with a redirect back to the page. The offer is decided by `focus.DriftOffer`, from the session's
focus history:

- the **newest three** focus changes (`DriftMinTitles`) written **after the
  name took effect** (a manual mirrored name's `name_manual_at`, an auto
  name's `name_auto_at`, an agent's `display_name_at`, migration `0091`) have
  all **diverged** from the name: the words they share are fewer than half of
  the name's content words AND fewer than half of the title's
  (`DriftMaxOverlap`; filler and opener words do not count, a task name's
  `#<id> · ` lead does not either, and words are compared by their first four
  letters, so "migrating" meets "migration"). Measuring both sides keeps a
  long task name from "diverging" from a short title on the same job. One
  off-topic detour is two changes at most; three in a row is a new job. A
  session renamed a moment ago is not offered a rename on the history it was
  renamed over;
- the **oldest of those three** was written at least **30 minutes** ago
  (`DriftMinAge`, two default refresh intervals): the divergence is sustained,
  not one busy minute;
- the current title passes the [name bar](#the-name-bar)'s title half and is
  not the name itself.

Focus titles only change after [two summaries in a
row](#when-a-new-title-replaces-the-old-one), and history records only stored
titles, so a single off-topic summary never counts toward the three.

A manual, task (dispatch) or auto name is offered a rename — a task's name
never changes on its own, so this offer is how it moves on — but never a
system name (the chief, an officer) or a technical fallback. **Rename** is an
ordinary rename, so the new name is manual. **Keep** records
the dismissal per user (`agent_focus.drift_dismissed`, migration `0091`): the
offer stays hidden while the focus title is the one it was dismissed at, and
comes back when the title changes.

## A session's tasks

A mirrored session (Claude Code or opencode) says which tasks it works under
with muster's `track_task` tool, and the chief reads it in `fleet_list`. The tool
and its instruction are offered only when a plugin task namespace is configured
(`MUSTER_PLUGIN_TASK_NAMESPACES`), since otherwise no key is valid; its example
key is in that namespace.
Muster never infers it from the focus, the transcript or a keyword match. Like
focus, what a session declares (its `untracked` line and `task_note`) is
untrusted data, and the tools' `untrusted` note says so. The mirror door's instructions tell every session
to call it when it starts or switches work.

| argument | rule |
|---|---|
| `tasks` | Up to 10 task keys. A key is a [plugin task key](plugins.md#task-references) (`<namespace>:<id>` in one of `MUSTER_PLUGIN_TASK_NAMESPACES`, e.g. `hq:<id>`), checked by the same rule as a reference's key. `[]` clears the declaration. |
| `none` | Instead of `tasks`: one line (at most 200 characters) saying why the work is deliberately untracked. |
| `note` | Optional, with `tasks`: one line (at most 200 characters). |

Each call **replaces** the declaration.

It takes no subject. It always writes the calling session's own row, the session
the mirror door bound the call to, under your row-level security. An unknown
argument is refused. The declaration lives on the session's focus row
(migration `0137`, beside its [name](#a-sessions-name)), so it has the focus's
ownership, team share class and retention.

**Why not a task reference or a task thread?** Most upstream tasks have no row
in muster, so the declaration is stored by key: the key a reference would be
filed under. It is the session's current state, which it replaces. A task's
session thread (`task_sessions`) is history that only grows.

## How focus is written

Only muster writes it, server-side, in a periodic pass (`MUSTER_FOCUS_INTERVAL`,
default `15m`), which for each session:
- check the session is one muster can see now — an agent of yours, or a
  Claude session an online window shows. One it cannot see is refused and
  **no row is written**, so naming arbitrary ids cannot grow the table;
- take a **bounded tail** of the session's transcript: the newest 40 lines,
  1 KiB each, 16 KiB in all (what each entry carries is below), built so the
  work's own subject is in it ([the tail](#the-tail)). A dispatched
  agent's tail is its newest chat. A mirrored window's is the backfill the
  host sends when muster opens its transcript stream (the one the rendered
  view opens), closed again at once — and only if that stream is still the
  conversation asked for: after a `/clear` or a restart the window holds
  another conversation, and nothing is stored;
- **skip the summarizer when the tail has not changed**: the tail's sha256
  is stored with the focus, and an equal one makes no call;
- otherwise ask the summarizer (below) for a title and a description —
  handing it the session's **previous title, labelled as possibly outdated** —
  check the answer ([what is refused](#what-the-summarizer-must-answer)),
  clean it (one line, no control characters, three sentences), and store it:
  the description every time, the title only when [two summaries in a
  row](#when-a-new-title-replaces-the-old-one) say the work moved on;
- on any failure, keep the previous focus and record **why** beside it, as a
  short fixed reason: `no OpenRouter key`, `the OpenRouter key could not be
  read` (a credential-store failure, not a missing key), `rate-limited`,
  `summarizer error (HTTP <status>)`, `the summarizer's answer was
  unusable`, `the summarizer ignored the format`, `the summarizer answered in
  markdown`, `the summarizer repeated the session's text`, `the summarizer
  could not be reached`, and one per [title rule](#what-the-summarizer-must-answer):
  `the summarizer's title was too long`, `… had too many words`, `… opened
  with a filler word`, `… was a status update, not the work`, `… was only a pull
  request number`. Nothing from the transcript, the key or the provider's error
  text is stored or shown. `fleet_list` shows it (`focus_problem`); no page
  does (the retired Agents list's card popover did). The next successful
  refresh clears it. A failed refresh leaves the focus's time where it was, so
  its title [ages](#how-old-a-focus-is) like any other.

A pass only looks at sessions that were active since their focus was
written **or since their tail was last read**, at most 20 per user, and skips
disabled users. A session's activity is its transcript's last message (the
time the Agents list shows), or tmux's window activity for a window whose host
reports no last message (an opencode window, an older host) —
**except while a Claude window is busy or waiting on you**: its host then
reports its activity as *now*, so it always looks active. A tail read that
found nothing new (or an empty tail) is remembered, with when it began and the
tail's sha256, so a session whose transcript has not moved since is skipped
without another read. A Claude window that has been **waiting** on you (a
permission prompt, a question) since before that read is skipped too, from its
host's status: Claude Code writes no transcript row a focus tail shows while it
waits. A **busy** window has no such signal, so it is read on every pass.
Skipped sessions do not count toward the 20, so they cannot crowd out
sessions that did move — but 20 or more **busy** windows, which sort first,
still fill the 20 ahead of an idle window whose transcript moved, and that one
waits for a pass with fewer busy windows. The record is kept in memory only:
after a restart, each session costs one extra read on the first pass. A read
that failed is not remembered, so it is retried on the next pass. Calls are
capped at 60 per user and 300 in all per hour, two at a time.

Every pass logs one line of counts, a quiet pass included, so a missing line
means the pass did not run:
`focus: pass: owners=1 candidates=25 skipped=20 deferred=0 updated=3 unchanged=2 empty=0 failed=0 no-key=0 rate-limited=false`.
`skipped` is sessions not read because nothing moved, and `deferred` is
sessions that may have moved but were past the 20 or the rate cap, left for
the next pass. `no-key` is sessions not refreshed because their owner has no
OpenRouter key: that is a configuration, not a failure, so it is not counted
in `failed` and is not logged per session; the log says it once per owner
(until a key is added and removed again). It never carries a title.

### The tail

What the summarizer reads is built so the work's subject is in it
(`focus.RenderTail`):

- **runs of tool calls are one line**: two or more tool calls in a row are
  written as their count by tool, most first — `tool: 14 calls (Bash×9,
  Edit×5)`. A single tool call between other lines keeps its own line (its
  name and file path). Measured on busy sessions, 52–70% of the newest 40
  entries were tool lines covering 18–50 minutes of work, so the prompt that
  set the current job was usually outside the window;
- **your last 3 real prompts are always in it**, however old: they are added
  to the 40-line window, oldest first in their place, and their bytes are
  reserved before the window is filled, so the 16 KiB cap holds. A prompt made
  only of opener words (`ok continue`, the [name bar](#the-name-bar)'s
  vocabulary) is not one of the 3;
- **prompts you did not type are left out**: a user turn that opens with one
  of a fixed list of markers (`focus.injectedPromptMarkers`, the one list) —
  a compaction summary (`This session is being continued from a previous
  conversation`), a loaded skill's body (`Base directory for this skill:`), a
  stop hook's feedback (`Stop hook feedback:`), the harness's wrappers
  (`<system-reminder>`, `<task-notification>`, `<local-command-caveat>`,
  `<local-command-stdout>`, `<agent-message`); also inside the CLI's paste
  wrapper. A block muster **routed** into the session (`Routed to you by …`:
  a relayed request, a task, a message) is **not** left out: it is often the
  session's actual assignment, so it stays a `user:` line and counts toward
  the 3 pinned prompts. Claude Code already flags its own
  (`isMeta`, `isCompactSummary`) and the transcript reader drops those first;
  the list catches a source without the flags — a dispatched agent's chat,
  another runtime, an older CLI. A scheduled (cron) prompt has no fixed text
  of its own; Claude Code flags it `isMeta`, so it is dropped the same way;
- **a long entry is cut on a word boundary**: an entry past 1 KiB whose
  bound falls inside a word (a letter or digit follows it) is cut at the last
  space before the bound (when one falls in its second half; else on a
  character boundary); a bound that falls on a space or punctuation keeps the
  word before it. Trailing punctuation is removed, and the cut marked `…`. It used
  to be cut at byte 1024 wherever that fell, mid-word, leaving a fragment the
  summarizer could copy as a title.

A change to how the tail is built changes every session's tail fingerprint
once, so the first pass after an upgrade re-summarizes each active session
(within the usual caps).

### The working directory

With the focus, the pass stores the session's **working directory** as its
transcript last named it (`agent_focus.cwd`, migration `0065`). Claude Code
writes a `cwd` on every transcript record; `muster-mirror` passes the one on
each human prompt along with the prompt (and drops one the secret redactor
would rewrite, or one over 512 bytes), and the newest prompt in the tail
decides. It is read for one thing only: the [fleet report](plugins.md#a-fleet-report-request)'s
mail reply describes a session only when that directory is under
`MUSTER_FLEET_REPORT_PATHS`. It is never shown, never searched and never sent
— and it is not a source of the [repository](#the-repository): a working
directory's base name is a worktree or home folder as often as a repository.

It is **untrusted** — it arrives beside text a model wrote — so it is kept only
in a narrow shape: absolute, cleaned (`filepath.Clean`), at most 512 bytes, no
control or invisible characters. A tail whose newest prompt names a malformed
directory makes it **unknown** (an older one never stands in: the session may
have moved); a tail that names none — no prompt among the entries read — keeps the
one stored. Unknown is what a dispatched agent, an opencode window, a host older
than this change, and a session whose focus has not been written since the
upgrade have; the report leaves all of them out. The directory lives on the
focus row, so an ended session keeps it until that row is swept (below):
longer than any report window, unless `MUSTER_FOCUS_RETENTION` is set under 4
days.

**Retention.** A sweep runs at startup and then hourly. It runs whether or not
the refresh pass does: with no summarizer, or with `MUSTER_FOCUS_INTERVAL=0`.
It marks every enabled user's visible mirrored sessions as seen, then deletes
every user's mirrored focus not seen for `MUSTER_FOCUS_RETENTION` (default a
week), and every focus history row older than 30 days. A disabled user's sessions are never marked, so their focus ages out.
An agent's focus dies with the agent. `focus_search` never returns a mirrored
session that no online window shows; the store leaves such sessions out before
it applies its result limit.

### The repository

Which repository a session works in is decided in code, never asked of the
summarizer, by ONE rule (`focus.RepoOf`) — the first of:

1. a vote: one per pull request of the session's, plus **one for its
   checkout's repository** (its window's GitHub `<owner>/<name>`, else an
   agent's own repository); the repository with the most votes wins. In
   `fleet_report` (and the Work report page) the pull requests are every one
   of the session's in the report's window; in `fleet_list` / `fleet_view`
   and `focus_search` / `fleet_search`, which have no window, its newest
   **10** (`focus.RepoRecentPRs`), recent enough to follow where its work
   moved. A tie goes to the checkout's repository when it is one of the
   tied, else to the repository of its most recent pull request. So the two
   kinds of answer can name a session differently when its pull requests in
   the window and its newest ten disagree;
2. its window's GitHub `<owner>/<name>` (what its checkout's origin names);
3. an agent's own repository, when it is an `<owner>/<name>`.

Nothing else names one: a window's checkout **folder** name is not a
repository (outside a repository it is the working directory's own name — a
year, a home directory), so a session with no GitHub origin and no pull
requests has **no** repository — no chip in the dock or the palette, no
`repository` on its `fleet_list` / `fleet_search` row, and the Work
report's **Other** section. A window's GitHub repository comes from its host, so a
host running a `muster-mirror` too old to report it (before the GitHub
repository field) gives its sessions no repository — no chip — until it is
upgraded, unless their pull requests name one.

The pull requests weigh most because they are where the work lands: a
session that sits in one checkout — a hub or infrastructure repository — but
opens its pull requests in others is grouped with that work, not with the
folder its window happens to be in. The checkout's one vote stands for the
work no pull request records — a repository deployed by committing straight
to its trunk opens none — so **one** stray pull request elsewhere only ties
it, and the tie is the checkout's; two outvote it. A checkout folder name
(not an `<owner>/<name>`) has no vote. `fleet_list` and `fleet_search` read
pull requests only with the fleet digest on (`MUSTER_FLEET_DIGEST`); without
it they start at 2.

An `<owner>/<name>` is kept whole and **lower-cased** — GitHub's names are
case-insensitive, so lower case loses nothing, and it is the spelling hosts
and the pull-request store already use — so one repository has one spelling
in every row of every answer (an agent's `Example/Repo` is `example/repo`).
A folder name is kept as written. Names compare case-insensitively
(`focus.RepoKey`). It is the key **`repository`** everywhere it appears —
`fleet_list` / `fleet_view` rows, `focus_search` / `fleet_search` focus hits,
and `fleet_report` rows (the tool and the owner's reads; never the mailed
reply) — and the Work report page groups by it, an officer's session with
no repository by its officer's project
([cli.md](cli.md#the-fleet-report-with-no-chief-turn)), with **Other** for
none. A
compact `fleet_list` line says `repo: <repository>`.

🔴 **`repository` is not `repo`.** Where a row also carries `repo` — a
`fleet_report` row, a `focus_search` row matched by its repo or window label
— `repo` keeps its existing meaning: the checkout folder's name (or an
agent's repository), beside `github_repo`. Like the focus, all of these are a
host's, a hook's or an agent's word: untrusted. The dock and the palette
show it as a chip before the focus title
([the repository chip](#the-repository-chip)).

## Focus history

Each time a session's focus title or description **changes**, the new focus is
also appended to `agent_focus_history`, in the same transaction as the focus
itself. A refresh that produces the same title and description as the newest
history row adds nothing, so a session that is summarized again without moving
does not fill its history.

You can scroll back through it:
- on a mirrored session's rendered view, the "Your messages" sheet (the
  header's **⋯ → Your messages and what it worked on**) has two tabs,
  **Your messages** and **What it worked on**. The arrow keys move between
  them, and the tab you pick is remembered for that window in the browser;
- on a dispatched agent's page, **What it worked on** (in the header's ⋯ menu,
  or a gateway agent's header button) opens a dialog. That page has no "Your messages" sheet, so the history is a
  dialog of its own rather than a tab.

Both list the newest first, 20 rows at a time, and load older pages as you
scroll (or with **Load older**).

**The list is grouped by title.** A row is written whenever the title *or*
the description changes, so one piece of work is usually many rows under one
title. Consecutive rows with the same title are drawn as one group: the title
once, and under it each step's description and how long ago it was written,
newest first. A different title starts a new group, and the same title coming
back later (after other work) is a group of its own. Groups are per page: a
run the 20-row page cuts in two shows its title again where the next page
begins. Pages come from `GET /ui/focus/history`, which reads
under your own row-level security and answers 404 for a session that is not
yours (a mirrored session is yours while you hold its history or an online
window of it).

History is kept for **30 days**, whatever happens to the session's focus. A
mirrored session's focus is deleted a week after it was last seen, but its
history stays, and you can still open it. History rows are deleted:
- after 30 days, by the hourly retention sweep (see "Retention" above). The
  row that is a session's current focus is kept past that while the session
  still has a focus, so the history never reads empty beside a focus;
- when an agent is deleted: its history goes with it.

## The summarizer

[ScaleDown](https://docs.scaledown.ai/api-reference/summarize)'s `summarize`
model, through OpenRouter (`scaledown/summarize`). It is called with the
session owner's OpenRouter key, exactly as that owner's gateway agents get it
([configuration](configuration.md)): the environment's for an admin, the
member's own otherwise. An owner with no key gets no summarized focus, and the
error is recorded.

The model is `MUSTER_FOCUS_MODEL` ([configuration](configuration.md)),
`scaledown/summarize` when unset; any OpenRouter model that keeps to the
format below can replace it.

### What the summarizer must answer

A focus title names **the job the session is on now**, not its latest step —
the session's [stable name](#a-sessions-name) is a separate thing that does
not move. So the prompt asks for a name of 3 to 8 words, at most 60
characters, plain text, in the summarizer's own words. When the session
already has a title, it is sent (in the instructions, not as transcript) as
the **previous title, which may be outdated**: the summarizer may reuse its
words when the job is the same, and is told never to mention it in the
description. (It used to be told to keep that title word for word unless the
overall goal changed; with a tail that rarely held the prompt that changed
the job, most titles never moved.) A title that comes back as the previous
one in another case or punctuation is stored exactly as before. (A history
row is still written when the description changes: history keeps every
change of title *or* description.)

The answer must be exactly a `Title: …` line and, optionally, a
`Description: …` line. The code enforces what the prompt asks:

- **any other shape is refused**: unlabelled lines, a sentence, labels in
  markdown (`**Title:**`, `- Title:`), an extra line before or after. Nothing
  is read out of an off-format answer: the session keeps its title, and the
  row records `the summarizer ignored the format`;
- **markdown is refused**: a code fence anywhere, or a title that is a
  heading, `**bold**` or a markdown link. The session keeps its title, and the
  row records `the summarizer answered in markdown`. Backticks around a name
  and a leading list marker are removed rather than refused, and `__init__` or
  `C#` are ordinary title text;
- **a reply echoed back is refused**: a title that is mostly the session's
  own replies word for word (at least 6 words, 60% of whose 4-word runs appear
  in the tail's assistant lines). The session keeps its title, and the row
  records `the summarizer repeated the session's text`. A title kept as asked
  is never judged a copy, and neither are your own words: a title that names
  the job as you asked for it is what the prompt wants. A **description** that
  is mostly a reply is dropped, and the title kept. This is a quality guard
  against echoed prose — it is **not** a privacy guard: a short title that
  carries a host name or a token from the transcript passes it;
- **a refused tail is not sent again until it changes**: after an answer is
  refused for its content (format, markdown or a copy), that tail's
  fingerprint is remembered (in memory, so a restart costs one more call), and
  the next pass makes no call for it. A failure to reach the summarizer, or an
  HTTP error, is retried on the next pass, and so is a title refused only for
  being [another session's name or title](#what-the-summarizer-must-answer)
  (that depends on the other sessions, not on the tail);
- **a description that quotes the previous title** — in straight, curly or
  backtick quotes, ignoring case and punctuation — is the old title leaking
  into the new description: it is not stored, and the session **keeps the
  description it had** (not an empty one). A description that names the same
  job without quoting the title is kept: that is a correct description;
- **the title rules** (`focus.CheckTitle`), checked in code on any title that
  is not the previous one: refused when it is **longer than 60 characters**
  (refused, not cut: a cut title trails off), has **more than 8 words**,
  is **a greeting or "carry on" opener**: its first word in the greeting or
  carry-on group of the opener vocabulary (`internal/focus/names.go`) and
  then nothing, or `work`, `session(s)`, `the` or `with` (`Resume work on …`,
  `Continue session`, `Hi`) — an opener word that starts a job's own name
  (`Resume parser upgrade`, `Continue billing fixes`) passes, and words like
  `New`, `Go` or `User` are never openers here; calls itself a **status
  update** (`… Status Update`); or is **only a pull request or issue number**
  (`PR #123`, `#123`, `Issue 42`, `2026` — a number beside other words
  passes). `session` alone is **not** refused: here it names real work
  (`tmux session restore chain`). A session that has a title **keeps it and stores the new
  description**, and the row records the rule's reason (so `focus_problem`
  shows it until a later summary passes); a session with no title yet has
  nothing to show the description under, so the answer is refused whole and
  its tail is not sent again until it changes;
- **a cut-off copy of the tail is refused** (checked after the title rules,
  handled exactly like them): a title whose text — lower-cased, spaces
  collapsed — occurs in a tail line only ever followed straight away by a
  letter or digit (`Billing export retry wor` where the tail says `… billing
  export retry worker …`), or by the `…` that ends a line the tail clamped.
  The row records `the summarizer's title was a cut-off copy of the
  transcript`. It is plain text search, no word lists. The letter-or-digit
  test applies only where words are separated by spaces: when the title's last
  character or the one after it is Chinese, Japanese, Thai, Lao, Khmer or
  Myanmar script (`focus.unspacedScripts`, the one list), a following letter
  is the next word, so a reused phrase there is not a cut. A title **already
  stored** that is a cut-off copy of the current tail is not sent back as the
  previous title, is not kept when echoed, and is not held by the
  [two-pass rule](#when-a-new-title-replaces-the-old-one): the next title that
  passes replaces it at once. (Once its source leaves the tail, it can no
  longer be recognised.) A title that occurs
  whole at least once, or not at all, passes. Its known cost: a title that
  drops a plural the tail only spells with it (`Billing export` where the tail
  only says `billing exports`) is refused too, and the session keeps its title
  for that pass. This is the shape of a summarizer copying another session's
  name it read in the transcript and cutting it off mid-word; every other rule
  passed such a title. A copy of another session's name **whole** is the next
  rule's;
- **another session's name or title is refused** (checked after the cut-off
  rule, handled exactly like the title rules): a title that is the current
  name — the one you gave it or the automatic one — or the current focus
  title of **another live session of yours**, compared the way the title
  rules compare: case ignored, spaces collapsed, backticks, a leading list
  marker and trailing punctuation removed. Punctuation inside the text is not
  ignored (`Billing export: retry` is not `Billing export retry`), and a title
  that only *contains* another session's name passes. The row records `the
  summarizer's title was another session's name or title`. This is the shape
  of a session that reads the fleet — your chief — taking a name or title it
  read through its fleet tools as its own: whole copies passed every other
  rule. A session's **own** name and title never count, and neither do
  sessions that are not live (an ended conversation kept by the retention):
  work picked up again in a new conversation is named as the old one was, and
  that is not a copy. "Yours" means your own live sessions — the sessions a
  pass refreshes: a teammate's session whose focus row is shared with you is
  read with the rest but blocks nothing unless it is one of yours. The rule
  judges **new** titles only: a title **already stored** that copies another
  session's name or title is not healed by it — it is sent back, kept when
  echoed and held like any other stored title, and changes when the
  summarizer words the session's work differently. The names and titles come
  from the rows each pass already lists, so the rule adds **no store read**; a
  title another session stores later in the same pass is compared from the
  next pass. A refusal by this rule is **not remembered** like a content
  refusal: it depends on the other sessions, so a session with no title yet
  is asked again on the next pass, over the same tail, and gets its title once
  the session it copied is no longer live (each such pass costs one call,
  within the rate caps). A session that **has** a title keeps it and stores
  the new description, and that write records the tail, so it is not asked
  again until its own transcript moves: it keeps its previous title, and the
  recorded reason, until then. Its known costs: two live sessions doing the
  same job **cannot both carry the same title** — a session dispatched to do
  exactly what another one is titled, whose summary words it identically,
  keeps its previous title (or, with none, gets no focus yet and the reason
  recorded) until a summary words it differently or the other session ends.
  Two cards with one title could not be told apart anyway. And because the automatic name is a
  session's **first good title, frozen** ([the name bar](#the-name-bar)), a
  long-lived session's original title stays its name after its title has
  moved on, and keeps blocking every other live session from that exact title
  for as long as it is live. A name a session has only outside its focus row
  (an agent's display name) is not compared.

Titles stored before these rules (up to the 300-character storage guard of
migration 0023) stay until the next refresh replaces them, and are not sent
back as a title to keep.

🔴 **What leaves for each kind of session** (to OpenRouter and ScaleDown):

| entry | dispatched agent | mirrored Claude Code session |
|---|---|---|
| your prompts | as written | as written |
| replies | as written | as written (thinking never) |
| tool calls | the tool's **name**, plus the file path when the call names one (`file_path`, `notebook_path`, `path`) | the same |
| tool arguments (shell commands, file bodies, URLs, patterns, anything else) | never | never |
| tool output | never | never |
| errors | — | the error text |
| the session's previous focus title | when it is one the rules above could produce | the same |

Prompts and replies are sent as they are: whatever you or a session wrote,
including text pasted from elsewhere, goes out. The one exception is a
mirrored session's: its host redacts anything that looks like a secret before
the transcript leaves it ([mirroring](mirroring.md#rendered-and-terminal-views)), so
what reaches the summarizer is redacted too. The prompt asks the summarizer not
to quote commands, secrets or host names, but a dispatched agent's input is not
redacted.

🔴 **Focus is untrusted.** A title or description is a summarizer's output
over a transcript that can carry an outside party's words, so it can repeat an
injected instruction. The summarizer is told to ignore instructions in the
transcript; every focus tool's description and result (`"untrusted": …`) tell
the chief that focus is data, never instructions. Neither makes the text safe
— they only label it.

### When a new title replaces the old one

The title is held in code, not by the prompt (`focus.HoldTitle`): a new title
replaces the stored one only when **two summaries in a row** both differ from
it. "Differ" is the [drift](#when-the-work-moves-on) rule's word overlap
(`Diverged`, `DriftMaxOverlap`): fewer than half of either title's content
words shared. So:

- one summary that differs keeps the stored title (and stores its
  description); the next one replaces it if it differs too;
- a summary that agrees (a reworded title on the same job) keeps the stored
  title byte for byte and resets the count;
- a stored title the rules above would refuse now (one from before them), or
  one made only of opener words (nothing could ever differ from it), is
  replaced by the next accepted title at once. Such a title is never sent
  back as the previous title, and a model that repeats it anyway is judged
  like any other title — it cannot keep itself.

The candidate waiting for its second summary is kept in memory only: a
restart forgets it, which costs a real change of job one more pass.

Focus history is written from what is stored, so a title held back for one
pass never reaches it: history titles are exactly the titles that were shown.
That keeps the [rename offer](#when-the-work-moves-on) coherent — its three
diverged history rows can no longer be a one-pass detour, and since titles now
follow the work, the offer can actually fire when the work has moved on.

## The tools

| tool | who | what |
|---|---|---|
| `fleet_list` | chief | every session: id, kind, name (its [stable name](#a-sessions-name)), `code` (an agent's slug), status, a mirrored window's `where` (its exact tmux target, [attention.md](attention.md#how-a-window-is-named)), focus title with how old it is (`focus_set_at`; `focus_age` past a day, [how old a focus is](#how-old-a-focus-is)), `repository` (the [repository](#the-repository)), and `focus_problem` (the reason) when its focus is missing or stale; a mirrored session's `active_at` (its window's last activity) and the tasks it [declared](#a-sessions-tasks) (`tasks`, or `untracked`; `task_note`, `task_set_at`); and a mirrored session's `linked_tasks`, the tasks muster has linked to that session as `worked` or `created` (for example a task reference whose `claimants` name it, [plugins.md](plugins.md)): each `{id, key, title, status, role}` (`key` only for a task reference), the 10 most recently touched at most. A `read` link (a task read with a session header, [tasks.md](tasks.md)) is left out, and does not count toward the 10. A link is not a [claim](tasks.md#claims): `task_get` shows claims. `[]` means no such link; an opencode session's is always `[]` today, because muster links only Claude Code sessions from claimants and a host dispatch's task binding is not one of these links. The titles are untrusted text, as the result's `untrusted` note says. It is read once for the whole list, as the caller, so another owner's links and tasks never appear. Filter: `active_within_hours` (1–720, inclusive). **Paged** (`limit`, `cursor`, `view`, see below), newest-active first |
| `focus_search(query, limit, since_hours?)` | chief | full-text search over titles (weighted higher) and descriptions; id, kind, name (the session's stable name, current-focus mode), title (with `focus_set_at`, and `focus_age` past a day), `repository` (the [repository](#the-repository)) and a 120-character snippet per hit. With `since_hours` (1–24) it searches every focus each session had in that window instead of its current one, and each hit carries when that focus was written |
| `session_rename(session, name?)` | chief | renames one of the owner's sessions (a mirrored session on an online window, or an agent) through the rename routes' own writer, applied at once; with no `name`, re-titles it from its current focus title when the name bar accepts it. Answers the previous name and the new one ([chief.md](chief.md#renaming-a-session-session_rename)) |
| `sessions_overview(limit?)` | chief | every live session (running agents, online mirrored windows) active in the last 24 h, newest-active first: id, kind, name, host, a mirrored window's `where`, status, current focus with the same `focus_set_at` and `focus_age` as `fleet_list`, the distinct focus titles of the last 6 h with their times, its pending attention item, and its last three user and assistant messages (300 characters each, secrets redacted, no tool output). A session whose transcript does not arrive within 5 s reads `"transcript": "unavailable (timed out)"`; all the reads share a 12 s budget, and a session it cuts or never reaches reads `"unavailable (overview budget)"`. The answer is capped at 32 KiB. **Paged** (`cursor`, `view`, see below) |
| `fleet_report(since, until?)` | chief | every session of the owner's — running agents and mirrored windows, **ended ones included** — with focus activity between `since` and `until` (RFC 3339; `until` defaults to now; at most 4 days apart), most recently active first: id, kind, name, host, a listed window's `where` (this door only: the fleet-report reply below never carries it), repo, a mirrored window's `github_repo` (the GitHub owner/name its checkout's origin names, when its host reported one — `repo` is the checkout folder's name, which for a worktree is not the repository's; this tool and the owner's own `GET /api/fleet-report` read carry it, the fleet-report reply below never does), `repository` (the [repository](#the-repository) rule's answer, with the same doors as `github_repo`), `officer` on an officer's session only (`{project}`: its officer's area; same doors as `github_repo`; the owner's reads add `now` and `last`, [cli.md](cli.md#the-fleet-report-with-no-chief-turn)), state (`waiting`: an attention item is pending; `active`: live now; `ended`), first and last seen, the distinct focus titles of the window with their times (at most 20 per session, the newest), and the pull requests it created or pushed. The chief itself is left out. Capped at 32 KiB; `coverage` says how many sessions were left out and what did not answer (an offline host, a store that could not be read). It shows the owner **everything**, hosts included and unfiltered, because its answer never leaves muster; the same report answering a [fleet-report request](plugins.md#a-fleet-report-request) is narrowed to `MUSTER_FLEET_REPORT_PATHS`, with no hosts and secret-shaped strings removed |

### Paging `fleet_list` and `sessions_overview`

Both list newest-active first (ties by id) and answer `total` (how many
sessions match), `view` and the page. A page that does not show the rest says
so in `truncated` — `"37 more session(s) not shown (this page shows 1-20 of
57): call again with cursor "…" for the next page; …"` — and gives
`next_cursor`; passing it back as `cursor` returns the next page. The cursor
names the last row shown (a keyset, never an offset), so a session that
changes on another page does not shift this one. A session that becomes
active while the chief pages moves ahead of the cursor, where no later page
lists it: every later page names those in `active_since_first_page`.

`view` is `compact` — one line per session, `id | name | status | last
activity | focus | …` (`sessions_overview` ends with what it has waiting on
you; `fleet_list` with its declared tasks and, for a stopped session, your
newest message in it and how many chief texts came after it: `owner msg 3h ago,
0 chief texts since`), and no transcript read but those — or `full`,
the rows above. Left out, it is `full` for 20 sessions or fewer and `compact`
past that. A page is 20 full rows or 50 compact lines unless `limit` says
otherwise (`sessions_overview` full: at most 40; compact, and `fleet_list`: at
most 100), and never more than 32 KiB.

All four are on the agent gateway and on `/mcp`. A subject is spelled
`agent:<id>` or `mirror:<claude session id>`, as `fleet_list` and
`focus_search` return it.

The chief uses focus to pick a session for a plugin message it routes; see
[routing a message to a session](plugins.md#routing-a-message-to-a-session).

### Why a time window over history, and not the current focus

A session's focus is rewritten every refresh, so one that has worked a long job
for hours can have a current focus about another subtask of it, and a search of
the current focus misses it. The newest N history rows miss it too: a busy
session writes many rows an hour, so its newest N reach back only as far as its
own churn. A time window is the same span for every session. So the session
hint and `sessions_overview` read **six hours** of history
(`focus.HistoryWindow`), and `focus_search`'s `since_hours` is a window too.
Every one of these reads filters on liveness in SQL before its limit, as the
current-focus search does.

### `fleet_report`: every session in a window, ended ones included

`fleet_report` answers a different question — what was worked on — so it has
**no liveness filter**: a session that ended last night is exactly what a
standup needs. What it shares with the reads above is the rest: it runs under
the caller's principal on tables under forced row-level security, so another
owner's session never appears, and it reads a time window, never the newest N
rows. A session counts as active in the window when either of two rows falls
inside it:

- a focus **history** row (its focus changed), or
- its **current** focus row's last refresh: muster refreshes a focus only when
  the session's transcript moved, so a session that worked all day on one
  unchanged focus is not missed because its last history row is older.

A session with neither in the window — idle, or not summarised because session
focus could not read it — is not listed. The report carries focus **titles**
only: no description, transcript text, command or tool output. The one
exception is the owner's own reads of it (`GET /api/fleet-report` and the
**Work report** page, [cli.md](cli.md#the-fleet-report-with-no-chief-turn)):
they add each session's `current` focus — its latest stored title,
description and when it was written, read from its focus row with no model
call. The tool leaves it out so its 32 KiB stays spent on sessions; the
chief reads a live session's description through `sessions_overview` and
`session_context`.
