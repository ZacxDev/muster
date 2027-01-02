# Officers on the built-in backend

An **officer** is a Claude Code agent with standing instructions (its
*charter*) and a queue of work. muster wakes it when something lands in the
queue — a schedule, **Run now**, a plugin's message — runs one or more
*instances* of it, in a pod or as a Claude Code window on one of your
machines, and stops them when the queue is quiet. It asks you before
anything leaves.

On the **built-in backend** its charter, queue and leases live in muster's
own Postgres, so it needs nothing beyond muster. (An officer can instead live
in an external HQ: [officers.md](officers.md), also the reference for
instances, tools, pods and egress; the contract both backends implement is
[design/officers-first-class.md](design/officers-first-class.md).) It gets
the six queue tools (brief, items, claim, heartbeat, complete, release),
tiers, the investigation block, item cost, asks and escalations through
muster's Attention view, and its usage booked per day
([`officer_llm_usage`](officers.md#a-builtin-officers-usage-officer_llm_usage)).
HQ's ledgers, derived asks, gap tasks, task reads, PR context, ship gates and
release captain are not offered to it, nor mentioned in its first message.

**Start with [the Officers page](#the-officers-page).** Everything below
[How a built-in officer works](#how-a-built-in-officer-works) is reference;
[the last part](#reference-muster_officers-the-cli-and-the-admin-api-advanced)
covers declaring officers in `MUSTER_OFFICERS`, the `muster officer` CLI and
the admin API.

## The Officers page

**Officers** in the sidebar (under **More**; shown whenever muster has a
database) opens `/officers`, laid out in the officer page's own column: your
officers, and each team's you belong to, one row each — tap anywhere on it to
open the officer. A row says its name and status — **Live**, **Trial run**,
**Paused**, or **Not running** with the reason — where it runs when that is a
machine of yours, and what it last did, as its page's **Last run** says it
(*Last run 2 h ago · Answered two replies*, or *Has not run yet.*). When
something from it needs you (its drafts, asks and refusals), the row names the
first of them, in the order its page's Needs you draws them, and links
straight to it — a draft's or batch's card, an ask's own page, a refusal's
card on the officer's page — with how many more (*Needs you: Post on X* *and
2 more*). Then how many items are open on it (or that it is [stuck](#stuck))
and how many of its [What it did](#an-officers-page) entries are new since you
last opened its page (*3 new*). Where an officer is declared (in
`MUSTER_OFFICERS`, or built in) is in its row's ⓘ.

<a id="stuck"></a>**Stuck.** A live or trial-run officer is **stuck** when
work is due for it and nothing has been claimed or finished for **2 hours**
(`officerStuckAfter`): long enough for a scheduled wake and a slow item,
short enough to be seen the same day. Its list row and sidebar row then say
*stuck: nothing claimed for N h* instead of its open or queued count. The
clock starts at the latest of: when its oldest waiting item came due (its
`not_before` for a deferred item, else when it was queued), its last finished
item, when it was last resumed (or its settings changed), and when its daily
limit last let it go (a raise for today, or midnight UTC after a day it was
held). A paused officer, one an instance is working for, and one its daily
limit holds (**held**) are never stuck; when a read behind any of this fails,
nothing is said stuck. Its page lists what is **Waiting**: how many items are
queued and the oldest few.

Under the list, **Where officers can run here** reads the server's own state:
pods (available only with the Kubernetes agent plane, else why not), each of
your mirrored machines (*ready*, or *not ready* and why: not connected,
cannot close windows, Claude Code missing or not logged in), and where a new
officer would run now — the same answer as `GET /api/officers/runtime-options`.
No machine listed means none is mirrored: run `muster-mirror` with
`-interactive -agent-spawn` on a machine you own.

**In the sidebar**, the **Officers** section at the top of the **Agents** tab
(there only when you can see an officer) lists every officer you can see —
yours and your teams' (each labelled with its team) — one row each, awake or
asleep. Its head says how many there are and how much of theirs needs you, and
**All** beside it opens the Officers page. A tap on the head shuts or opens the
rows (this browser remembers which); shut, the head still says what needs you.
Officers that need you come
first, and many officers scroll inside the section, so the agents under it stay
in view. A
row says
whether the officer is running or asleep (or **Paused**, **Trial run**, or
[stuck](#stuck)) and how many items are queued for
it — **Idle** only when nothing is queued and nothing needs you; with a `daily_budget_usd` ([Daily budget](#daily-budget-and-routine-batching)) it also shows the day's spend against it
(`$6.40 / $10`) and **held** once the cap has stopped it for the day (nothing
when it has no budget, and no figure when the spend could not be read), and
**N new** while some of its work finished since you last opened its page
(opening the page clears it; each person's own). An officer's routine work
pushes you nothing: this count is how you notice it. It
opens the running instance's chat, else the officer's page. An officer's
instances are never rows of the agent list, even one that waits on you:
its officer's row says **needs you** instead (**N need you** when its
drafts, asks or refusals wait on you), and the **Agents** tab's count
includes them. A team officer is the same. A host officer's row
says neither running nor asleep (its instances are mirrored windows) and opens
its page.

### New officer

**New officer** (a team's manager also sees **New team officer**) is a
wizard, one step at a time:

1. **Start from** — a [template](#templates): *Blank officer* (the default),
   *Session minder*, *Marketing (you post by hand)* or *QA*. Next with
   another one chosen redraws the wizard with its starting values.
2. **Name and instructions** — its name, its id (made from the name,
   e.g. `release-notes:main`; you can type another) and its
   standing instructions. A team's manager also chooses whose officer it is:
   changing it redraws the rest for that owner, keeping what was typed.
3. **Where it runs** — *Let muster choose* (the default: a pod when this
   muster has the Kubernetes agent plane, else one of your machines that is
   ready; what it picks right now is shown), *On muster's servers* (a pod),
   or *On one of my machines* with a machine picker listing each machine by
   name, *(not ready)* after one that cannot take it — why in plain words
   under the picker, the machine's exact reason behind its ⓘ. A choice this
   install cannot take is disabled with its reason. A repository is optional:
   without one, each instance starts in an empty scratch directory of its
   own. On the edit form the id, the repository, the connectors and the
   public repositories fold under one *Advanced* at the form's end, and
   *Cancel* beside *Save* goes back to the officer unsaved.
4. **When it works** — *On a schedule* (every hour; every day, weekdays or
   Mondays at 09:00 UTC; or your own five-field cron, UTC), or *Only when I
   give it work* (Run now, or an item a plugin or the CLI queues). One of the
   two is required: an officer nothing wakes is refused. A schedule is saved
   as the officer's `pass` schedule, filing `scheduled.pass` items.
5. **What it may do** — it starts with its instructions, its queue and
   asking you. Each extra is opt-in: *draft posts and replies for your
   approval* ([outbound drafts](#outbound-drafts-through-a-bound-plugin)),
   *keep a record of the people it hears from*
   ([contacts](#people-and-outreach)), *mind my stopped sessions* (the
   [Session minder](#templates)), connectors it may ask for (you approve each
   request), public repositories it reads (pods only; read with no approval:
   [standing read](#letting-it-read-public-repositories-read_grant-standing)),
   and who else an escalation asks, picked from a list
   ([who that can be](#who-an-escalation-can-ask)). The step ends with what a
   machine officer can reach ([below](#-before-you-declare-one-on-a-real-deployment)).
6. **Review** — your answers, then **Trial run** (the default) or
   **Live**, and **Create officer**.

The create goes through the same check as the API, so a refused answer is
shown beside its field and nothing is stored. Once created it runs with no
restart.

**Trial run** (shadow mode, `mode: shadow`) means its escalations are recorded and ask nobody; it still works
its queue, and a question it puts to you with `officer_ask_person` still
reaches you. 🔴 **Nothing it drafts goes out**: a post, reply or DM it files
with `officer_post_draft` is stored with status `shadow` — what it WOULD have
sent, shown in its Recent activity as *Would have sent (shadow mode)* — and is
never listed for its plugin's check, never approved by a content set or
template, never offered for your approval and never claimed. A draft
approved while it was live is held at its claim if it is back in shadow
mode by then (status `shadow`, nothing sent). Watch it, then **Switch to
Live**: its escalations then ask you (and whoever you picked) at once, and
its drafts follow the ordinary path.

<a id="what-a-trial-run-holds-back"></a>**What a trial run holds back.** While
it is on a trial run, its page says how many problems it recorded without
asking you (*12 problems held back*). One that stays untouched for **14 days
expires** (`builtin.HeldBackExpireAfter`, as long as an
[unanswered question](#asks-nobody-answers-expired-at-14-days-asked-again-once)
is kept), counted from when it was recorded, before this rule or after: it
is closed (`done`, `no_action`), you are told nothing, and it
does not count as new work of the officer's. Its row under Activity says
*Expired after 14 days: this officer was on a trial run…*; what the officer
reported stays on it, with the reason and the day at the head of the full
report (a report at its 24,576-character limit loses its last words to them).
Only an escalation that reached nobody is counted and expires: not one that
comes from a question the officer put to you with `officer_ask_person`, which
reaches you on a trial run too. And only while its officer is still on a trial
run: once you switch it to live, nothing it escalated expires this way, the
problems it held back before included.

### Host full context

An officer that runs on one of your machines starts lean: muster's tools
as its only MCP server, and no CLAUDE.md files (most officers need nothing
else, and it saves about half of each start's context). If its instructions
need another MCP server you configured or a CLAUDE.md, tick *On a host, start it with my
machine's whole Claude Code setup* (`"capabilities": ["host_full_context"]` in
its type's policy); its next instance starts with everything your own
sessions have ([officers-on-hosts](design/officers-on-hosts.md#tokens-and-tools)).

### Templates

A template only fills in the wizard: every value it sets — name,
instructions, schedule, permissions, where it runs (each starts at *Let
muster choose*) — is yours to change before you create it, and none adds a
repository, a connector or a host.

- **Blank officer** — nothing filled in.
- **Session minder** — minds your stopped sessions in place of the chief's
  stall nudges; it starts as *Only when I give it work*, and muster feeds it.
  Its permission *Mind my stopped sessions* (`"capabilities":
  ["session_minder"]` in its type's policy) is what muster acts on: while an
  officer of yours with it is switched on **and runs** (the roster resolved
  it somewhere), the chief's nudge sweep skips you entirely (no chief call,
  no nudge, and a stop's push no longer waits for the chief), and each stop
  the sweep would have judged — idle past `MUSTER_CHIEF_NUDGE_IDLE`, no
  background work, no turn error, no open ask — becomes **one**
  `session.stalled` item, subject `episode:<id>`, whose payload says where the
  session is and its state, never what it wrote. A stop is fed once. Pause or
  delete the officer and the nudges return on the next sweep. 🔴 It does
  **not** filter your notifications: every stop's push still reaches you; it
  asks about the stops that look like they need you and closes the rest. 🔴
  It needs session state (`MUSTER_SESSION_STATE=1`); without it, or with
  nowhere to run, it suppresses nothing. 🔴 A minder that runs **on one of
  your machines** (`"runtime": "host"`, or auto placed on a host) counts only
  while that machine's mirror is **connected**: while it is offline nothing is
  minding, so the chief's nudges come back on the next sweep and the minder is
  fed nothing until it reconnects. Each stop still has one judge: a stop
  the minder already acted on (claimed, waiting on you, done) is left to
  it; a stop still open in its queue is closed there (`no_action`) before
  the chief judges it; and a stop the chief judged is never fed to the
  minder when it comes back. Only one minder is used per owner,
  the first by id; a team officer is refused the permission (a team's pass
  runs no chief). It cannot type into a session; it asks you.
- **Marketing (you post by hand)** — drafts posts on a weekly schedule
  (Mondays 09:00 UTC) and sends each draft to you as a question; the venue
  is manual, so you post it yourself. It is given no outbound-drafts
  permission and its instructions forbid posting by any other means (on a
  machine they are what keeps it from posting — see the
  [warning](#-before-you-declare-one-on-a-real-deployment)). Write your
  venues into the last line of its instructions.
- **QA** — tests one recent change per weekday pass (09:00 UTC) in the
  repository you give it, reports with steps to reproduce, and escalates a
  defect; it never pushes or merges. Without a repository it asks you once
  which one to test.

### An officer's page

An officer's page is where you deal with it. It uses the full width of the
screen, as an agent's page does (on a phone, the screen less a 16px margin
each side, and nothing scrolls the page sideways), and it has up to four tabs:

- **Overview** — its head card, then **Budget**, then **Needs you** (only
  while something waits on you), then **Its page** (once
  it has published one: its title, when it was updated, **Open**, and the
  newest version framed), **How it runs**, its instances, **Technical
  details** and **Delete**.
- **Content** — what it plans to post and what it posted ([below](#content)),
  only for an officer that posts: one bound to a plugin that posts for it, or
  that has content sets or posts. Any other officer's page has no Content
  tab, and a link to it opens the Overview.
- **Activity** — everything it did, each row a card ([below](#activity)).
- **Chat** — your chat with it ([Chat with it](#chat-with-it)).

The tabs work as the Asks page's: tap one, use the arrow keys (Home and End
too) or swipe sideways over the panel. The page remembers the tab you chose
last, and the address carries it (`?tab=overview`, `content`, `activity` or
`chat`), so a link or a reload opens that tab. A link that names a tab, a
link into the activity feed (its filters and **Show more**), and the page
you land on after a form all open their own tab whatever you chose last:
after sending a chat message, deciding a chat card or answering a question
on its card in the chat, the Chat tab; after a
veto or a suspend, the Content tab; after anything else (instructions, the
daily limit, Run now, a decision in Needs you), the Overview. A form the
server refuses is drawn on the tab it was sent from, with the reason.

**Its head card** — one card with its title and status; **What it
does**: two or three sentences in plain words about what its instructions
ask of it, written by the same small model as a session's focus
(`scaledown/summarize`, or `MUSTER_FOCUS_MODEL`) on the owner's own
OpenRouter key. The summary belongs to the officer's type, like its
instructions, and is written again in the background each time the
instructions change: the page says *Summary is being written…* until the
first one exists, and *Updating it for the latest instructions…* beside the
old one until the new one is written. It is never written in the request
that saves the instructions. A failed attempt keeps the summary it had
(shown as written for an earlier version) and is retried after 15 minutes.
An owner with no OpenRouter key gets no summary, and the page says nothing
about one. A type that had instructions before summaries existed is
summarised by the same background pass (at start, then every 2 minutes),
newest edit first. A version the model keeps failing on is tried at most 3
times (then the page shows the earlier summary, or none); an owner with no
key costs no call and is looked at again after 6 hours.
`MUSTER_CHARTER_SUMMARY=off` turns summaries off for the whole server
([configuration](configuration.md)).
The instructions go to the model fenced, as text to describe, and the answer
is kept to one paragraph of at most 600 characters (`officer_types.
charter_summary`, the version it was written from, and the last attempt's
error: migration `0194`).

What it **uses**, in plain words: where it runs (*On muster's own servers*,
*On example-laptop*), the program its copies run (*Claude Code*: every
officer is a Claude Code session) and its **model** (*Your account's
default*, *Opus*, *Sonnet*, *Haiku*; a fixed model version reads as its
family, *Opus, a fixed version*; an officer on one of your machines uses
that machine's own default). Its id, the exact model and the technical
where-it-runs line are behind the head's ⓘ.

**Change model**, under what it uses, opens in place the models it may run
(the account's default, Opus, Sonnet, Haiku, and its current one) and
**Save**. Saving restarts it on the new model straight away: every running
copy is stopped and started again, in a new conversation, the way **Save and
refresh** restarts it, and a copy that is not running starts on it next time.
Its owner, or a manager of its team, changes it — exactly who changes its
daily limit — and the change is in the audit log (`officer.model`; a team
officer's in the team's). For an officer `MUSTER_OFFICERS` declares, the
model chosen here is stored on the officer (`officer_defs.model_set`,
migration `0256`) and **takes precedence over the declared `model`** until
you choose **Go back to** the declared one; the page then says *You chose it
here* and what the server's own setting is. While the two differ, the head's
**Model** line says both (*Opus (you chose it here; this server's settings
say Sonnet)*), and the server logs one line per officer so overridden at
start-up and on each change. For a database-declared officer
it is its declaration's own model, the one **Edit settings** shows. An
officer on one of your machines (which uses that machine's own default) and
one with [two pools](officers.md#the-two-pools) (a model per pool) have no
Change model. The model is not part of the officer's type (`muster officer
type put` writes a charter, a name and a policy), so a type kept in git does
not fix it.

The same card shows its **Instructions**: the first lines of its charter.
Tap them to open the whole text in place, with the editor (see below); a
long text gets most of a phone's screen to read and change it in.

**Its page** — after How it runs, when the officer keeps one: the
newest version of the one page it publishes with `officer_page_publish`
(a dashboard, a weekly summary, whatever its instructions ask for), shown in
place, with **Open full page** for the whole view and its earlier versions.
An officer that has published no page shows nothing here. A team officer's
page is the team's, so everyone on the team sees it here
([An officer's page](pages.md#an-officers-page)).

**Needs you** — everything from this officer that waits on you, each one
decided right there:

- **Its posts and replies** to approve: the exact text and every image and
  video, with **Approve and send** and **Reject** (with an optional reason,
  which the officer is told). It is the same card as on the Asks page's
  Drafts tab, posting to the same place: an approval binds the exact text
  and media you were shown (their SHA-256), so an approval of anything else
  is refused, and it needs a recent sign-in as there.
- **Its outreach batch** of the day: each follow or like with the person's
  profile (what their plugin reported — labelled **untrusted**), why the
  officer chose them, and a tick; **Approve ticked, reject the rest**. As on
  the Asks page, every entry you leave unticked is rejected "not selected".
- **Its questions** to you, answered with the same form as the Asks page's.
- **Refusals that wait on you**: a draft its plugin (or muster) refused that
  the officer has not redrafted — for example one refused because the
  venue's posting window was not open — with the plugin's own words for
  why. **Re-file** it in an hour, in 6 hours, at the next UTC midnight or at a
  time you choose (UTC) — or, when the plugin said when it could go (its
  refusal's [`retry_at`](plugins.md#retry_at-when-a-refused-draft-could-go)),
  at that time, which is then the default: the officer gets the same work back then, and not
  before, as your own item (a spent daily budget does not hold it back), and
  you approve the draft it files then. **Drop it**: the officer never
  redrafts it. A refusal you rejected yourself is not listed (that was your
  decision), nor one older than 7 days.
With nothing waiting on you there is no **Needs you** card at all.

**Budget** — its spend and run controls, right after the head card. An
officer over its limit does not need you, so this is not under **Needs
you**:

- **Its spend and run controls**: one bar, **$X of $Y today**, against its
  daily limit. Under the bar, three icon buttons — **Run now**, **Pause**
  (**Resume** while paused) and **Edit limit** — each named for a screen
  reader and in a tooltip, and each a 44px target on a phone. **Edit limit**
  opens **Daily limit: $Y** and its form: its owner,
  or a manager of its team, sets the most it may spend in a UTC day, from
  $0 (no limit) to $1,000, and it applies from its next check, within a
  minute. **Raising it, or setting 0 (no limit), needs a recent sign-in**:
  any change that lets it spend more than its current limit — a higher
  amount, 0, or going back to a higher declared one — asks "Confirm it's
  you" (the same step-up as approving a draft) when the sign-in is older
  than the step-up window, and a stale save is refused on the officer's
  page and stores nothing. Lowering it needs no fresh sign-in. A limit
  that cannot be read counts as a raise. A limit set here **takes precedence over the declared
  `daily_budget_usd`** ([Daily budget and routine
  batching](#daily-budget-and-routine-batching)), lower or higher, until
  you choose **Go back to the declared $Y** (or **Remove the limit you
  set**, for an officer that declares none). It is stored on the officer
  (`officer_defs.daily_limit_usd`, migration `0205`), so it holds an officer
  `MUSTER_OFFICERS` declares too, and a database-declared officer, which
  declares no budget, gets one only here. The wake loop, the claim, a raise
  and every page read the same limit (one rule, `Officer.DailyBudget`). A
  change is in the audit log (`officer.daily_limit`; a team officer's in the
  team's). An officer on one of your machines has none: its spend is not
  counted there, so a limit would never be reached, and the page says so.
  The bar It turns **amber from 80%** and **red once held** (the budget
  has stopped it, until the next UTC midnight). From 80% its **owner** also
  sees **Raise today's limit to $M** — one more day's worth of its daily
  limit (the one set here, else its `daily_budget_usd`), for the current
  UTC day only: it goes back at the next
  00:00 UTC by itself (the raise is stored against that day,
  `officer_cap_raises`, so nothing has to clean it up). The next wake pass
  reads it, and a held officer resumes the work the budget held back. At
  most 3 raises a day. Only the officer's own owner can raise it, from their
  own signed-in browser: a team's officer (whose owner is the team) is not
  raised here, and no token — an officer's, an agent's, a personal API
  token — can. Each raise is in the audit log (`officer.cap_raise`: who,
  which officer, the cap before and after, and until when). It raises the
  officer's daily budget, not an [LLM proxy](officers.md#the-llm-proxy)
  pool's `llm.daily_budget_usd`. **Spending details** under the bar holds
  the limit, when it resets, a raise, and the last 7 days' requests and
  estimated cost. Then **Run now** and **Pause** / **Resume**. Run now is how
  you wake a held officer: work you give it yourself gets past the cap.

The page is laid out for a phone first: a question's answer box has a line
of its own, the card's full width, with the microphone, **Answer** and
**Dismiss** on the row under it (the Asks page draws the same form), and
every button is at least 44px tall.

**Instructions** — the officer's charter (its type's: every copy of the
officer works from it, and when several officers share the type the section
says how many, and a change reaches all of them), its version (**Version N**), and which version the officer last read.
An officer still working from an older version says so: *It is still working
from version M*. **Read or change them** opens the editor, with two buttons:

- **Save** — the instructions are stored; the version goes up only when the
  text changed. A running officer switches to them the next time it picks up
  or finishes work (its `officer_claim` and `officer_complete` are refused
  until it reads the new version, as below in
  [Charter changes reach running instances](#charter-changes-reach-running-instances)).
- **Save and refresh** — the same save, then every running instance is
  stopped and started again in a **new conversation** that begins by reading
  the new instructions and its brief. muster forgets which version each
  instance read (`officer_defs.charter_briefed`), and an instance's first turn
  after a start, with nothing recorded, asks its pod's `ccd` for a new
  conversation (the `X-Muster-CC-New-Conversation` header: the CLI's
  `/clear`; the old transcript is kept). Once it reads its charter again,
  later starts resume that new conversation. An officer that is not running
  is not started; its next start is a new conversation. A machine officer's
  start is always a new window and conversation. The restart carries on if you close the page
  mid-way. If a copy could not be stopped or started again, the page says
  how many of each (the instructions are saved either way).

Instructions are at most 32,768 characters (the editor stops there). A
refused or failed save shows your text again with the reason, never the
stored instructions.

**What muster sends it at the start of each run** — under its
Instructions, the actual message muster sends a copy of it when one of its
schedules gives it work (the wake loop's turn to an idle copy,
`officers.RepromptText`, for the pool that schedule's tier runs in), as
written and folded to its first lines with **Show all**, under the schedules
it starts in plain words (*Its daily run and its weekly run start with this
message:*). Under it, each schedule's item data (its payload), field by field
(*Its run that posts to Instagram also hands it this data: venue:
instagram*): muster hands that data to the officer with the item when it
takes it, as data — never as an instruction. The message names the copy it
goes to; a copy started for the run (none was running) gets its start-up
message instead. An officer with no schedules, or not running here, shows
nothing here.

Each manager's save of a team officer's instructions is in the team's audit
(`officer.charter.put`).

#### Show session

Each item in **Needs you** — a post or reply to approve, an outreach batch, a
question, a refusal — has a **Show session** button. It opens the conversation
of the officer's copy that made it, at the turn where it made it, with a
marker: *Below: the turn where it raised this*. What follows the marker is that
turn: the message that started it, what the officer said and every tool it
called. Its private reasoning is never stored, so it is not shown. A refusal
opens the session that wrote the draft it refused.

muster records the turn when the item is made (migration `0185`, `origin_*`),
from the tool call itself. It notes which of the officer's running copies made
the call, its conversation, and that turn's own first message, which muster
records for each turn it starts. It is not "the newest message", which another
message arriving mid-turn would move. The record comes from the officer's own
sign-in, never from anything the officer wrote in the call. An item made
before this, or one whose turn muster does not know, opens that copy's
conversation as a whole. If that turn is no longer in the conversation (it was
deleted, or is too far back to load), the conversation opens at its latest
messages with a note saying so, and no marker. A post muster retries after a
failed send keeps the original's link.

**An officer on one of your machines** keeps its conversation in that
machine's window, not in muster's chat, so its button opens the window's
mirrored view, without a position (that view has no turns a link could name).

The button only ever opens one of the item's own officer's copies, for the
people who can see that officer; the database refuses a record naming anyone
else's. An escalation sent to someone in `escalate_to` carries no such link:
only the owner's own copy of it does.

Every decision there is made only by your own signed-in browser: an
officer's instance (or its machine's window) holds a token, never your
sign-in, so nothing the officer does can approve its own work.

**Chat** (its own tab) — talk to the officer like any agent: ask what it is
doing, what waits on you, or to get something ready for you. It answers in
the chat, which updates by itself. Each person has
their own chat with each officer (it follows the officer to whichever of its
instances is running); a team's managers never read each
other's. Details in [Chat with it](#chat-with-it).

**How it runs** — what wakes it, in words, so you can see how it works
without reading its settings:

- **What its runs do** — right under Next run and Last run, one line per
  schedule (*Its daily run*), each opening to what starts it (its schedule,
  when it runs next and last ran) and its 3 newest runs — each opening [as a
  chat](#a-run-as-a-chat) for whoever may chat with it, else at its run on
  the Activity tab. **Last run** opens that run as a chat too.
- **Its schedules**, by time: each time in plain words once — *Weekdays at
  09:00 UTC*, *Every 15 minutes*, *On the 1st of every month at 06:00 UTC* —
  with when it next runs, and under it what each schedule at that time does
  and when it last ran. Two schedules that fire together are one time line,
  not two rows that look the same. What a schedule does is said from its
  own record: *Posts to Instagram* for one whose name or payload names a
  venue (`pass-instagram`, `{"venue": "facebook"}`), *Its regular work* for
  the wizard's `pass`, else its name as words (*Its weekly digest run*). A timetable the words cannot say exactly (a
  step that does not divide the hour evenly, a month restriction) reads *On
  a custom timetable (UTC)*. The raw cron is behind each one's ⓘ. Add and
  delete them here, as before. How many times its schedules woke it in the
  last 30 days is counted under them.
- **What else wakes it**: where its work actually came from in the last 30
  days, counted — *You pressed Run now*, *Your chief asked it to run*,
  *Messages from your chief*, *Replies to its posts*, *People engaging with
  its posts*, *Messages from an app connected to it*, *A post it drafted was
  turned down*, *One of your sessions stopped*, *Work you sent it from one of
  your sessions or the command line*, and *Other work sent to it* for
  anything else. Only what really woke it is listed; with nothing else,
  *Only its schedules wake it*. It also says when its chat on the page
  wakes it. Nothing here adds a trigger.

#### Content

The **Content** tab has two sections. **Coming up** holds its
[content sets](plugins.md) with the entries still to go out, each set a group
with its title, its state and, when approved, **Suspend**; the planned posts
that did not go out (vetoed, missed, failed, withdrawn, expired) are under a
closed line beneath them. **Posted** is everything it posted or replied,
newest first: where (*Posted on X*), when, its text and **See the post**
where muster can build the address, 20 at a time with **Show older posts**
(`?posted_before=`). A planned entry that went out is drawn once, under
Posted. Each Coming up entry is a card:
where it posts, when (the day, and the time of the officer's first schedule
that posts there on or after that day, in the entry's own time zone: *Posts
around Tue 15 Jan 2030, 17:30 CET*; a posted one, when it was posted), its
state, the first lines of its text and its images. Tap a card for the
whole entry: the full text, every image (each video as a link), its history
(planned, the set approved, its images added, vetoed and why, approved for
posting, posted, with **See the post** where muster can build the address)
and **Veto** while it can still be stopped. It opens over the page; without
JavaScript the card is a link to the same view as a page of its own
(`GET /plugins/content-entries/{id}`). Only the entry's owner, or a manager
of its team, can open it; anyone else gets the same "not found" as an entry
that does not exist.

  Where an item came from is read from the item itself: an item one of its
  schedules queued records that schedule's name (`officer_items.
  schedule_name`, written by the schedule's fire alone, 0194 — kept when the
  schedule is deleted; an item from before 0194 has none and is not counted
  as a schedule's, rather than guessed at); a Run now is a `manual.run` item,
  yours (`run-now`, origin owner) or your chief's (`chief-run-now`); work
  you queued from the command line or a session carries origin owner; a
  plugin's message is a `plugin.*` kind.

#### Activity

**Activity** — one feed, newest first, of everything it did and
everything that happened to it: work it finished and work it is on now; what
it sent (*Posted on X*, the text, and **See the post** where muster can build
the address — an X post's id); what your
[chief](chief.md#your-officers) did to it (*Your chief paused it*, *Your
chief sent it a message*, with the message); and each change of its
instructions (*Its instructions changed: now version 3*, recorded by the
database whatever made the change: the page, the admin API, the chief or the
wizard). Today's spend heads it.

The feed is drawn **by run**, newest first: each piece of work is a run, with
everything it sent under it, and each run is headed by what woke it in plain
words — *From its morning schedule* (linked to How it runs), *You pressed Run
now*, *Your chief asked it to run*, *Answered a message in its chat* (linked
to its Chat), *Someone replied to one of its posts*, *An app connected to it
sent it something to handle*, *You sent it this work* (*One of your
sessions sent it this work* when a session queued it) — read from what the
item records (above), WHO created it before its kind: work you queued keeps
your words whatever kind it was given, with when, relatively (*2 h ago*; the exact time on
hover), **Open as a chat** ([A run as a chat](#a-run-as-a-chat): only for
whoever may chat with it, and never on a chat's own run) and **Show
session** for the copy that ran it. Your chief's acts, an
instructions change and a post sent for no work are runs of their own. Every
card's time is relative too. The Overview's **Last run** opens that run as a
chat (for anyone else, the Activity tab at that run).

A piece of work is titled by the officer's own **headline** (below), with how
it ended as a chip — **Needs you**, **Did something**, **Nothing to do** or
**Working…** — and at most one line of what it needs from you, proposes or
did. Work it wrote no headline for (finished before migration 0234, or
finished by muster itself) is titled by what its schedule does (*Its morning
run*), else by its kind in words; never by a generic phrase. Tapping a card
opens its detail: the headline, then the sections it wrote — **Needs you**,
**Proposes**, **Did**, **Checked** — then when it was and *From schedule
<name>* for work a schedule queued, then the officer's whole summary behind a
closed **Full report** (for work with no headline, the summary's first
sentence shows above it), **See the post**, **Show session** and the ⓘ.

Chips filter it by **outcome**: **Needs you** (work it escalated, or that
waits on an answer), **Did something**, **Nothing to do** and **Posted** (what
it sent). **All** also holds your chief's acts and its instructions' changes.
A chip with nothing to show for this officer is not drawn. A link made with
the older origin chips (`?activity_kind=work`, `schedule`, `chief`,
`instructions`, `sent`) still opens the feed: `sent` is Posted, the rest All.
It shows 20 entries at a time; **Show more** adds the next 20 in place (a
plain link without JavaScript). What it sent, and work it is on now, have
**Show session**, opening the conversation of the copy that did it. Work
finished, sent, or done by your chief since your last visit is marked
**new**; reading further back with Show more does not count as a visit. The
ids muster keeps for an entry (item, draft, schedule, the post's reference)
are behind its ⓘ. A type keeps its newest 50 instruction changes.

**The headline and sections.** A builtin officer's `officer_complete` with
outcome `done`, `no_action` or `escalated` takes:

| field | | |
|---|---|---|
| `headline` | **required** | ONE plain line, at most 80 characters, saying what the work came to, for a person who has not read it. |
| `checked` | optional | what it looked at. |
| `did` | optional | what it changed or did. |
| `proposes` | optional | what it suggests you decide. |
| `needs_you` | optional | what it needs from you. |

Each section is plain text of at most 600 characters. Without a headline the
call is **refused** with one fixed message naming the field
(`officers.ItemReportNeedsHeadline`), and the item stays held: the instance
retries with one. A headline of more than one line or over 80 characters, a
section over 600, and a link, code (a backtick) or an invisible character in
any of them are refused with a sentence naming the field — never cut. With
`needs_judgement` none is taken (the work is not finished). An HQ officer is
not offered them and is refused them. Whatever finishes or re-opens the item
other than its officer — your answer re-opening an escalation or dropping it,
a post its draft sent, a draft's end — drops the report, so the row falls
back to its schedule's or kind's words under its new outcome. They are kept on the item
(`officer_items.headline`, `report_*`, migration 0234); the summary stays the
full report.

Below those: its instances (a machine instance's window opens its mirrored
view) and its raw queue. The page does not
repeat the machine-user warning (the wizard shows it where you choose a
machine), and has no Shadow / Live button: Shadow is set on Edit, through the
admin API or in `MUSTER_OFFICERS`. It shows no "last pass": the wake loop's memory of
one is per replica and forgotten by a restart, so it is not drawn until a
shared record of passes exists. Its other actions:

- **Run now** — puts one `manual.run` item in its queue, and it wakes for it
  within seconds; a second tap while it waits adds none.
- **Pause** / **Resume** — paused, its instances stop and none starts,
  whatever its queue holds.
- **Edit settings** — the wizard's steps 2, 3, 5 and 6 on one form (schedules are on
  the page). It keeps a machine officer on its machine when that machine is
  not connected right now (drawn selected, marked offline). Its **Model**
  picker offers your account's default and the models a Claude Code session
  offers anywhere in muster (Opus, Sonnet, Haiku), plus the officer's
  current model if it is another (set through the admin API), so a save
  never drops it; nothing else is accepted. The officer switches to it the
  next time it starts. An officer on one of your machines uses that
  machine's own default, so the save stores no model for it.
- **Delete** — folded under *Delete this officer* at the page's end; type
  its name (the one its page is headed by) to confirm. It goes with its
  queue, schedules and people, and its instances are stopped.

Each writes only what it changes: a mode switch writes the mode, a pause the
switch, and an Edit neither (the mode only when you changed it on the form),
so none undoes another made while a page was open. An officer
`MUSTER_OFFICERS` declares is read-only here — Edit, the mode, schedules and
Delete are changed in the environment with a restart — but its Needs you,
Run now, Pause / Resume, its daily limit and its model work as for any
other: they write its queue, its switch (its def's `enabled`, the one
`muster officer def put --enabled` sets) and its def's limit and model,
never its declaration. A team's viewers and operators read a team
officer's page — its machine instances' windows and its Needs you
included; only a manager decides, re-files, runs or changes it, and Postgres
refuses anyone else again. A manager's writes to a team officer (create,
edit, mode, pause, Run now, schedules, re-file, drop, delete) are in the
team's audit.

### Chat with it

The **Chat** tab of an officer's page is there for its owner
(and a manager of its team) when it runs in pods. It **is** an agent's chat:
the same conversation, drawn by the same code — its bubbles, the tools the
officer ran as chips you can open (several in a row folded into one *N tool
calls* row), *working…* at the end while it answers (drawn by the server, so
a reload mid-answer still shows it), and the **New messages** button when
something arrives while you are scrolled up to read. Its reply arrives whole
when the turn ends, as an agent's does when you are not watching it stream.
The tab is a column the height of the screen: the conversation scrolls inside
it, its questions (below) sit above it, and the message box stays at the
bottom. It keeps up to date with no reload: the conversation re-reads when a
turn of your chat starts or ends (the page's event stream) and when you send,
and is never re-read on a timer. The conversation sits on the page, as an
agent's does (no card around it), and a long reply is folded to its last
lines with **Show more**, as in every chat. Its message box is the
one every agent view has: it grows with what you type, **Enter** sends and
**Shift+Enter** starts a new line, what you type is kept as a draft for that
officer on this device, it has the [microphone](dictation.md) when the server
has dictation (muted, linking to the Features page, when it does not) and the
[paperclip](uploads.md#an-officers-chat) when the server has attachments **and
the officer can fetch the file**. An officer in a pod (Kubernetes) is
egress-locked ([officers.md](officers.md#the-instances-network)): it cannot
open the public link a file is normally sent as, so it is given the file
**through muster's connect port** instead — the one address its pod already
reaches — on a short-lived credential that muster checks opens only that
file, only from that officer's instance holding **your** chat (another
member's chat with a team officer cannot use it over HTTP), and the line
tells it the one command that saves it under your chat's own folder in its
workspace (`files/<chat>/<id>-<name>`). ⚠ The pod itself is one trust
domain: the chat sessions of one instance share its workspace, so a saved
file is readable by that instance's other chats
([uploads.md](uploads.md#the-in-pod-line)). With no connect port offered to its pods
(`MUSTER_AGENT_CONNECT_URL` unset) there is no such path and its paperclip is
muted, saying so. In the Compose container it is the live paperclip (muted,
linking to the Features page, when the server has no attachments). A message is sent without
leaving the page (with JavaScript off, the form is sent and you come back to
the Chat tab). What you send shows at once at the end of the conversation,
*Sending…*, and stays there as your message while it answers — while its
instance is still starting too, and with the reason under it if the turn
failed; a send that was refused turns red with **Retry** and **Dismiss**, as
on a session's view. Each message is sent once: a repeat of the same send
(its answer lost, the browser posting it again) starts no second turn. With no
chat yet, it says what you can ask and offers its type's **starter prompts**
(below): tap one and it is put in the message box — appended to anything you
have typed — for you to send; a tap never sends. Your message goes to one
of its instances as a turn of **your** chat: a Claude Code session of its
own beside the instance's queue work (the same kind of lane an HQ chat runs
in), so the chat never waits for an item and an item never waits for the
chat. When none of its instances is running, muster starts one for the
message. A turn that cannot be taken yet (its instance starting, its chat
busy) is retried for up to 5 minutes.

**Your chat with it is yours.** It runs as a session on one of the
officer's instances, but nobody else reads or writes it there: not a member
of its team (who may open a team officer's instances), and not an admin of
the server either. On the instance's own page it is never the conversation
that page opens on, never where a message typed there (or delivered by
muster) goes, never in another person's session list or notifications, and a
link naming it shows that person the instance's own conversation instead.
Only you read it, here and on the instance's page; to write in it, use this
tab. The same holds after your chat moves to another of its instances (its
instance stopped): the earlier part stays on the old instance, set aside,
still yours alone — you can read it there, from that instance's page, and
this tab carries on with the new part. No officer chat, yours or an HQ
chat's, is ever where a message to the instance itself goes.

**A reply you have not seen** puts a dot on the **Chat** tab. Opening the
tab clears it. It is the only place it shows: an officer's reply is never in
the bell and never pushed to your phone.

**Its questions to you, and what it did next, are in the chat too.** Its
queue work runs in its instance's own session, not in your chat, so the Chat
tab draws them in a section of their own, **Its questions to you**, above
the conversation and scrolling on its own (never more than about 40% of the
screen), **newest first** — one entry per item, its question and
then what came of it:

- **Each question it asks you** about its work (`officer_ask_person`), as a
  card at the moment it asked: the question, its options as buttons, **Open
  the question** (the question's own page) and **Show session** (where it
  asked). A button answers exactly as the Asks page does — the same route,
  the same checks — and brings you back to the Chat tab. A question with no
  options, or with several to tick, is answered on its own page (**Answer
  it**), so nothing you type is lost when the chat refreshes. Answered
  anywhere — here, on the Asks page, from your phone — the card shows the
  answer, who gave it (*You*, or a team member's name) and when, and its
  buttons go. Only a question still waiting on you carries the dot; an
  answered, expired or withdrawn one has none. A question it withdrew, or
  one nobody answered in time, says so and **leaves the list**: it is folded
  under *N questions nobody answered* at the end. The card says it in plain
  words: an older escalation's head ("Officer … escalated item … to you:")
  reads as what the item is (*It handed you a reply to one of your posts*),
  a passage the officer quoted (`<<<BODY … BODY>>>`) is drawn as a quote,
  and the machine parts — the item's number, kind and key, raw JSON, file
  paths — are folded under **ⓘ Details**.
- **What it does after your answer**, one short line per item: *Your answer
  is on its way to it…* and *…picking this back up…* until it takes the item
  again, *Working on it…* while it works it (only while it really holds the
  item: one that stopped partway and has not taken it back up — a spent daily
  budget can hold it off — says so instead), then how it ended — *It
  finished this.*, *It finished: nothing more to do.* or *It handed this back
  to you.* — with its own summary; or *It filed a draft for you to approve*,
  with a link to Needs you. A new question on the same item is the next card.
  Each line has **Show session**: the whole transcript is one tap away and is
  never copied into the chat.

These update with no reload: every few seconds while an item is being picked
up or worked, as soon as a question is answered or asked anywhere, and every
20 seconds otherwise. Only what you may read is drawn: the officer's own
items, and only the questions it asked its owner (for a team's officer, the
team) that your own sign-in can read — never another owner's, nor another
officer's. The chat draws its 20 newest items with questions.

In the chat the officer reads and acts on **its own state** with four tools
(nothing else of anyone's — each reads only its own officer's rows):

| tool | what it does |
|---|---|
| `officer_my_state` `{section?}` | its open questions to you, its pending drafts (exact text and media, and the project when the draft names one) and outreach batch, the refusals waiting on you, today's spend against its budget, its schedules |
| `officer_confirm_card` `{draft_id}` or `{batch_id}` | asks muster to show you a **confirm card** for one of its pending drafts or its open batch |
| `officer_refusal_refile` `{item_id, when?, at?}` | asks you, with a confirm card, to **Re-file** a refusal (by default at the time its plugin said it can go) |
| `officer_refusal_drop` `{item_id}` | asks you, with a confirm card, to **Drop** a refusal |

The last three work only inside your chat with **that** officer, and they
only **ask**: each puts a card in your chat, and nothing happens until you
tap it. (The chat's session holds a secret muster gave it, but every process
in the officer's pod can read that secret, so muster never lets a call that
holds it act for you.) Your tap on a Re-file or Drop card makes your page's
own choice, in the team's audit for a team officer — except that a re-file
asked for in a chat comes back as the officer's **own** work, so a spent
daily budget holds it back like any of its work. Its queue work is refused
in the chat, as in any chat session.

🔴 **A confirm card is yours to decide, never the officer's.** It shows the
exact text and every image and video (or each follow and like of the
batch), with **Approve and send** and **Reject**. Approving needs a recent
sign-in, as every approval does (and so does rejecting a batch card, which
rejects every follow and like on it), and decides **exactly what the card
showed**: the card keeps the SHA-256 of the text and of each medium (a batch
card, the batch's own SHA-256 and its entries), and the approval is made on
those — so if the draft or the batch changed after the card was drawn,
nothing is decided and the card says to ask for a new one. No officer tool
approves anything, and every door that decides a draft, a batch or a card
refuses an officer's own credential or tool call.

**A chat is never held by the budget.** A held officer, or one past its
daily budget, still answers. Its chat's model spend is counted toward that
budget like any of its work (`officer_llm_usage`), and each turn books it
as it ends.

**Your chief can chat with it too.** Its `chief_officer_message` sends a
turn of **your** chat, drawn here as *Your chief*; its
`chief_officer_confirm_card` puts a confirm card here for you to decide —
the chief never approves anything ([chief.md](chief.md#your-officers)).

⚠ Limits: an officer that runs in a window on one of your machines
(`"runtime": "host"`) is chatted with in that window, not here; a reply
still coming shows as "Answering…" only on the replica that took the
message (the reply itself appears on any replica once it is stored).

### A run as a chat

**Open as a chat** on a run in Activity, **Last run** under How it runs, or
one of a schedule's latest runs in *What its runs do* opens the **Chat** tab
on that run (`?tab=chat&run=<item>`). Above the conversation, in place of its
questions, the run's card: what woke it and when, how it ended and its
headline, what it was sent — the same message its conversation below opens
with (*Sent to it*), or that it is not recorded — and the data its item
carried, the version of its instructions it ran with (the
newest change before it took the work: a copy's claim is refused while its
instructions are newer than the ones it read), and **Back to your chat with
it**. The conversation is, above a line, **what it did in that run**: the
messages of the copy that ran it, in that copy's own conversation: the
message muster sent the turn that took the work (however long before it took
it), then everything from the moment it took the work to the run's end, then
the rest of that turn's text up to muster's next message to it — a turn's
reply is stored when the turn ends, so a turn that worked two items shows its
reply on both (at most 200 messages; the line says when there was more).
**The run ends at the earlier of** the moment its copy let the work go (done,
released, handed to waiting, escalated) **and** that copy's next claim of any
work — never at a later change to the item (a draft it filed being sent, an
answer re-opening it) and never "now", so a run never takes in a later one.
muster records which copy took an item and when that claim ended
(`officer_items.ran_by` and `ran_until`, migration `0257`: the claim writes
`ran_by` and nothing clears it, where `claimed_by` is cleared when the work
ends; a database trigger stamps `ran_until` whenever a claim ends); a run taken
before that, or by a copy that is gone, says so and shows its card alone. Only
the copy's own conversation is read: never a person's chat with it, an HQ
chat, or a chat set aside by a move.

**Below the line, your follow-up.** Write in the message box and the officer
answers there. 🔴 **A follow-up never writes into the run's conversation**:
that conversation is the copy's own, where the officer's next run goes too, so
words written there would be read by its next piece of work. A follow-up is a
chat session of its own on one of its copies — the same kind your chat with
it runs in, beside its work — keyed to you and that run
(`officer-chat:operator-<you>-<16 hex>`, the hex from the officer and the
work, apart from your chat's), so it is never the copy's latest
conversation, and its next run goes where it always does. Its first message
carries the run in: what muster records of it (the work, what queued it and
its data, which copy took it and when, how it ended, its headline, report and
summary) and then **the run's own messages** — the same ones drawn above the
line — as text, oldest first, each saying whose it is (what muster sent it,
what it said, each tool it called and what that answered). It is a new
conversation, not the run's, and is told so; the officer is told those
messages may quote outside content, to read as data. They are bounded: each
message to 20,000 characters, and all of them to 100,000
(`officers.RunHistoryMaxRunes`, chosen to fit the 1 MiB a pod's turn request
may carry and a small part of the model's context); past that, the OLDEST are
left out, under a line saying how many. Characters a pod refuses in a turn
(control characters other than newline and tab) are removed.

- **Who**: whoever may chat with the officer — its owner, or a manager of its
  team — on every door (the tab, its log, its card, a follow-up), before the
  run is read; a team's viewers and operators are refused. The run's
  conversation is the officer's own, so every one of those managers opens the
  same one; **each follow-up is its writer's own**, as their chat is: another
  manager opening the same run sees the run, never your follow-up on it.
- **How many**: one follow-up per person per run, its messages kept (and aged out) like any chat's on the
  copy; there is no cap on how many runs
  a person follows up.
- **Not a run**: a follow-up queues no work. It is not in Activity, it is
  never counted as one of its schedule's runs, and it is never held by the
  daily budget; its model spend is counted toward that budget as every chat
  turn's is.
- **In a follow-up** the officer cannot show you a confirm card, re-file or
  drop a refusal, or propose a change to its instructions, and the paperclip
  is muted: those are your own chat's (ask there). Its first message carries
  the run's messages, which can quote outside content (a plugin's message, a
  reply), so — as for the copy that works its queue — it is never offered
  `officer_propose_instructions` there: its header does not mention it and
  muster refuses the call. Its unread dot on the Chat tab is your own chat's
  alone.

## ⚠ Before you declare one on a real deployment

Every outward action an officer takes **through muster** passes an Attention
approval that shows the exact content: the officer files an **outbound
draft** (`officer_post_draft`, only with that permission), its owner approves
the exact text and media, and a plugin on the owner's own machine posts it
([Outbound drafts](#outbound-drafts-through-a-bound-plugin)). This holds for
pod and machine officers alike; on a machine, owner-authority decisions made
through that machine's MCP door also need your paired phone
([the step-up gate](#officers-in-the-compose-stack-host-sessions)). Deciding
in muster's own web UI (Reply drafts, Connectors, Attention) is unchanged.

- **In a pod** that approval is also the only way out: its other ways out of
  its pod are muster's tools, the connectors its owner approves one request
  at a time, and any PUBLIC repositories it is declared to read
  ([standing read](#letting-it-read-public-repositories-read_grant-standing)).
  Do not approve a connector that can write to the outside world for one,
  and give it no `repo` with write access.
- 🔴 **On one of your machines** the approval is the **sanctioned path, not
  an enforcement boundary.** The instance runs as the machine's user, with
  that user's credentials and network: a marketing officer there COULD post
  directly (a browser session, a CLI token, an API key in that user's files),
  and its `repo` is a pushable checkout with that user's git credentials. Its
  charter is what keeps it on the sanctioned path
  ([the security model](#officers-in-the-compose-stack-host-sessions)).

The empty roster (no officer declared) exposes nothing.

## How a built-in officer works

What follows holds for every built-in officer, whether the Officers page,
the CLI or `MUSTER_OFFICERS` declared it.

### Asks and escalations, through Attention

- **An instance's question** — `officer_ask_person{item_id, to: "owner",
  kind, decision, why_now, options?, on_expiry?, if_no_answer?, …}` ([the ask
  contract](#the-ask-contract)) — becomes an Attention ask to the
  officer's owner (the Attention view and their phone), raised by muster
  itself, labelled `officer <id>`. `headline` is one plain line (at most 80
  characters) shown in bold above the options and as the notification's first
  line ([attention.md](attention.md#the-headline)); required by the schema,
  and a call without one is still raised. It is muster's own: an HQ officer's
  `officer_ask_person` does not send it to HQ. Asking ends the instance's lease: the item
  is `waiting`. When the owner answers (or dismisses it), muster's sweep puts
  the answer on the item's `asks[]` and re-opens it once no ask on it is open;
  the next claim reads the answer. A decision that **expires** unanswered (24
  h by default) is settled with its no-answer default once that applies, and
  otherwise — like an info ask — escalates the item to the owner, carrying
  every contract field; an unanswered **opinion** re-opens the item without an
  answer ([No answer](#no-answer-the-default-and-when-it-applies)). `to` is not a routing input here
  and images are not served.
- **An escalation** — `officer_complete{outcome: "escalated"}`, an expired ask,
  an outbound draft whose end muster could not confirm, or the wall-time cap —
  writes, in the same transaction, one entry per
  recipient (the owner and each `--escalate-to` user). The sweep raises each
  one still inside the officer's reach when it sends
  ([Who an escalation can ask](#who-an-escalation-can-ask))
  as an Attention **ask** — the officer asking a human to act — exactly once,
  even with two replicas. **An answer flows back to the officer**: the item
  re-opens as a judgement item with the answer on its `asks[]` — under the
  escalation's own question, so the officer reads what was asked beside the
  answer — the next instance claims it, and the other recipients' asks are
  withdrawn. The wall-time cap's **Drop it** is the one answer that does not
  send it back: it closes the item with nothing done.
  Dismissing it (or letting it expire) leaves the item escalated. A
  **Shadow** officer records its escalations and asks nobody; its
  `officer_ask_person` questions are raised either way.

#### The ask contract

Every question a builtin officer puts to a person — `officer_ask_person`,
`officer_complete{outcome: "escalated"}` and `attention_ask` from one of its
instances — carries the same fields, so its owner can decide from the card
alone. ONE validator holds them (`officers.CheckAskContract`), and muster
never fills a missing one in:

| field | | |
|---|---|---|
| `kind` | **required** | `decision` (pick one of 2-4 options), `opinion` (the officer wants the owner's view) or `info` (a fact; a free answer). |
| `decision` | **required** | ONE plain line, at most 80 characters: what is decided or asked. It heads the card and the notification. |
| `why_now` | **required** | one line, at most 200 characters: why it needs the owner now. |
| `if_no_answer` | opinion, info: **required** | one line, at most 160 characters: what happens if nobody answers by the deadline. On a decision, optional: a free reason shown beside its `on_expiry` option (never read for option names: `on_expiry` is what happens). |
| `options` | decision: 2-4 | `[{label, effect}]`: the label is the button (at most 60 characters, distinct), the effect what picking it does (at most 140; required for a decision). Opinion and info: none or 2-4. `attention_ask` takes plain labels in `options` and the effects, in order, in `effects`. |
| `recommend`, `recommend_why` | decision: **required** | the label of the option the officer would pick (exactly), and one line on why. Refused on an opinion or info ask. |
| `used_for` | opinion: **required** | one line: what the answer will be used for. |
| `on_expiry` | decision: **required** | the label of the option TAKEN when nobody answers (exactly one of `options`): the card shows it, and expiry applies it ([No answer](#no-answer-the-default-and-when-it-applies)). Refused on an opinion or info ask. |
| `detail` | optional | the longer explanation, at most 4,000 characters. |

The top lines (`decision`, `why_now`, `if_no_answer`, `recommend_why`,
`used_for` and the labels) carry no internal ids, subject keys, `#` numbers
or markup: ids go in `refs`. `question` and `why` (and `headline`, and
`attention_ask`'s `context`) are older names, read when the new field is not
sent.

A refusal lists **every** problem at once, each with its code
(`ask_missing_fields`, `ask_bad_kind`, `ask_field_too_long`,
`ask_field_not_one_line`, `ask_bad_options`, `ask_option_without_effect`,
`ask_duplicate_option`, `ask_recommend_not_an_option`,
`ask_recommend_not_allowed`, `ask_bad_on_expiry`,
`ask_decision_not_on_attention_ask`, `ask_internal_ids`), then a
filled example of the kind sent, so the instance fixes it in one retry. The
tool result is `{error, code: "ask_contract_refused", codes, fields,
problems}`.

**Rollout, per officer** (`officer_defs.ask_contract`, migration 0251): every
officer starts in `warn` — an ask that breaks the contract is still filed as
before, and its problems are returned to the officer under `ask_contract`
with the date such asks are refused from. It moves to `refuse` by itself after **3 clean days** (three
days in a row on which it asked, each with no problem; a day with no ask
neither counts nor breaks the run) or at its `warn_until` (14 days after the
release; after creation for a later officer), whichever is first. An ask that
meets the contract is stored as one (`attention_asks.contract`). Asks from
before it render exactly as before. HQ officers' asks are HQ's: the contract's
fields are refused on them.

**Charters.** The built-in tool descriptions, the kickoff and the attention
paragraph describe the contract. A charter lives in the deployment's
database, not here: update it with `muster officer type put <type>` (or `PUT
/api/officers/types/{key}`) so it asks for `kind`, and — for an officer whose
questions ask for the owner's view — `kind: "opinion"` with `used_for`.

##### No answer: the default and when it applies

A decision — asked with `officer_ask_person` or as an escalation; on
`attention_ask`, which has no expiry settlement, a decision is a contract
problem (`ask_decision_not_on_attention_ask`: filed with it in warn mode,
refused in refuse mode) — shows its `on_expiry` option on its card as **If
no answer: <option>** from the first day. `if_no_answer` is a free reason
shown beside it; `on_expiry` alone says what happens.

**Each ask's snapshot decides.** When the ask is filed, muster records on it
whether its default WILL be applied at its deadline: yes once its officer's
defaults apply — **14 days after that officer's first contract ask**
(`officer_defs.ask_contract_first_shown`) — and its deadline falls on or
after that day, under the override as it is at filing. The card shows exactly
that (with "applies after <date>" while it does not), and expiry acts on it:
a later change of the override can turn an already-filed default OFF, never
ON. At the deadline:

- an **opinion** is never asked again: the item re-opens without an answer;
- an **info** ask, and a decision whose snapshot does not apply, comes back
  to the owner as an escalation carrying every contract field, its `why_now`
  led by "No answer by <time> UTC." (the re-ask takes its own snapshot);
- a decision whose snapshot applies is **settled with its `on_expiry`
  option**: the item re-opens with that ask answered by it and marked
  `defaulted: true` (`asks[]`). That is not the owner's choice, and the
  officer is told to say so when it reports. An escalation asked of several
  people applies its default only when the **owner's** own ask expires.

The officer's clock starts when its first contract ask is actually filed (a
refused ask starts nothing). A **host** officer's mirrored session asks
through `attention_ask` and Claude Code's AskUserQuestion, which offer no
contract: those are judged warn-only, ever (filed, with their problems
returned), and its kickoff tells it to put decisions through
`officer_ask_person` or an escalation.

The override, for a rollback only: `PUT
/api/officers/defs/{officer}/ask-contract {"no_answer_default": "off"}`
stops defaults being applied (for asks already filed too), `"on"` makes new
asks' defaults apply at once, and `"auto"` (the default) returns to the
14-day rule (`officer_defs.apply_no_answer_default`: NULL, true or false).

##### Asks nobody answers: expired at 14 days, asked again once

An ask lives at most a week (an escalation's, a day), but the item stayed
escalated once it lapsed — handed to you, holding its subject, its card in
the Chat tab — for as long as nobody answered. Now an item escalated to its
owner that **nobody answers for 14 days expires** (`builtin.AskLapseAfter`;
the sweep reads them every 10 minutes, and sends back at most 5 of one
owner's items per read, so a backlog reaches you a few at a time):

- only an item whose escalation **asked its owner** (a raised ask) expires.
  An item you escalated by hand asked nobody, and stays escalated;
- an item is not expired while one of its raised asks is still unsettled:
  an answer that arrives at the deadline is carried back first;
- the 14 days count from the item's last change, but never from before the
  release that added this (migration `0253`, `officer_lapse_epoch`): an item
  escalated before it gets its 14 days from the deploy;
- **the first time**, it goes back to its officer — re-opened, judgement
  tier — with its question on its `asks[]` marked `status: "expired"`,
  `lapsed: true` and a `note` saying what it may do: the same way an answer
  reaches it. If it still matters, the officer may **ask it again once** (a
  fresh question, at the top of its Chat tab); otherwise it completes the
  item. If it cannot go back (another live item now holds its subject, or
  it carries its 20 asks) it is closed instead, saying so;
- every way an officer can ask follows that rule. A second ask on an item
  whose re-ask is still waiting, or was withdrawn or expired unanswered, is
  refused (`officer_ask_person` or an escalating complete: 409
  `asked_again`, saying which of the two it is); an answered re-ask
  re-opens the matter, so a follow-up is not refused. `attention_ask` is
  recorded on no item, so from an instance holding an item whose question
  expired it is refused too (`asked_again`): the one re-ask goes through
  `officer_ask_person` on that item, where it is counted;
- **the second time** an item expires unanswered it is closed for good
  (`done`, `no_action`, "Closed unanswered: …"), never re-opened.

**The no-answer default wins.** A decision whose snapshot applies its
`on_expiry` option is settled with it at its own deadline, long before 14
days, and never reaches this. One still escalated at 14 days whose owner's
escalation ask applies its default (its re-open could not land then) is
settled by the default here too — re-opened with it, `defaulted: true` —
never expired; with the override `off` it expires like any other. An
answered ask is never touched: an answer re-opens its item.

🔴 **The contract ships with the screen that draws it.** No officer's clock
starts, and no snapshot applies a default, on a server that does not draw
contract asks (the decision line, the recommendation and "If no answer" on
the card, the ask page and the push): a default is never applied that the
owner was not shown.

#### Escalating: one question, a why, options and refs

An escalation reaches its owner as ONE question on their phone, so
`officer_complete` with outcome `escalated` takes, besides its summary, the
[ask contract's](#the-ask-contract) fields and `refs`. The table below is the
escalation's older form, still read while the officer is in `warn` (`question`
stands for `decision`, `why` for `why_now`):

| field | | |
|---|---|---|
| `question` | **required** | one plain-language question the owner answers, at most 200 characters. It is the card's headline and the notification's text, so it carries no ids or item kinds. |
| `why` | **required** | one line, at most 200 characters: why the officer cannot decide it itself. |
| `options` | optional | 2-4 short answer labels (at most 60 characters each) when the answer is a choice. Each is a button; the owner can still answer in their own words. A pick comes back as the answer text. |
| `refs` | optional | every draft, item, post or content entry the question or summary mentions, at most 5: `{"kind": "draft" \| "item" \| "content_entry", "id": <n>}` or `{"kind": "post", "url": "https://…"}`. |

Without a decision line (`decision` or `question`) or a why (`why_now` or
`why`) the call is **refused** with the ask contract's refusal, in any mode,
and nothing is escalated: the instance retries with them. A bad `refs` element (an unknown
kind, an id that is not a positive whole number, a post url that is not
`https://`, more than 5) is refused with a sentence naming it. The fields are
refused on any other outcome, and on an HQ officer (whose escalations HQ
delivers, with its own `choices`). They are kept on the item
(`officer_items.escalation`, migration 0206) until the sweep raises the ask.

The escalations muster makes itself ask a question too: an **expired ask**
re-asks its own question with its own options, multi-select kept — and, when
it met the contract, every contract field (its why led by when the deadline
passed; an opinion is not re-asked); a draft whose end muster could not confirm asks
"Did this post go out?", with the draft as a reference card; the wall-time cap
asks "<officer> ran out of time on <the item, in words>. What should
happen?" with two answers, each wired to its effect by its label (never by
reading free text): **Try again** sends the item back to the officer, **Drop
it** closes it with nothing done (outcome `no_action`). An item escalated before migration 0206
carries no question: its ask asks "Your officer handed this item to you. What
should it do next?", with its summary's first line as the why.

The kickoff and the tool's description say all of this, and tell the
instance to check a referenced draft's current state before escalating about
it.

#### What the owner is shown

The ask is drawn in the [one ask card](attention.md#the-ask-card): who asks
(the officer's plain name), the officer's **question** as the headline, its
**why**, its **reference cards** — each referenced draft, item, post or
content entry read *when the card is drawn*, under the reader's row-level
security, showing its state **now** ("This has already happened: Sent —
posted Dec 1", with the post's link), so an escalation about a draft that was
already sent reads as moot on sight — then its answer buttons, and one plain
line under them: "Answering sends your reply to <officer>. Dismissing leaves
it waiting." The item's ids are behind that line's ⓘ. The officer's summary
is folded under **More from <officer>**. The push is titled "<officer> asks"
and says the question, then `Options: a · b` — never a preamble.

An `officer_ask_person` question is drawn the same way: the question alone
(no preamble naming the officer and the item), the item's ids in its Details.

Every officer ask carries the item it is about (`attention_asks.item_context`,
migration 0129): the officer, item id, kind and subject. For an item a plugin
message became (`plugin.*`), muster also attaches the source message itself,
read from the item and the stored message when it raises the ask — never from
the officer's prose: plugin and message id, venue and thread, the sender
(UNVERIFIED unless the plugin verified it), the body (sanitised; cut at 1500
characters or 30 lines with a visible "Cut here"), and its `url` as text,
never a link. A message muster cannot read is shown as unread. All of it is
drawn in the card's **Details**, closed by default. Only the owner sees the
message: an escalation's other recipients get the officer and item line
(row-level security). `attention_list` returns it as the item's `context`
(with `escalated` and the summary as `more` on an escalation). No outside
sender's words reach a lock screen.

#### Who an escalation can ask

An escalation asks only **people who can already see the officer**, and
the server enforces it on every door that writes `escalate_to` — the wizard,
Edit, `POST`/`PUT /api/officers/declared`, `PUT /api/officers/defs/{officer}`
and the team officers page:

- a **team** officer: the team itself (one ask any member answers) or its
  members — not another team, even one its manager operates, and not the
  members of the manager's other teams;
- **your own** officer: you (always asked) or the people on the teams you
  are in.

The picker offers exactly that set. Any other id is refused with one
answer, whether it names someone or no one. An id stored before this rule is
**not asked**; the officer's next Edit shows it ticked and marked, and
refuses the save until it is unticked.

The same reach is checked again **when an escalation is sent**, read at that
moment: the sweep raises an escalation only to a recipient inside the
officer's reach *now*. A recipient outside it — an id stored before the rule,
or a member who has left the team since the officer was saved — is dropped:
their entry on the item is given up (never retried), and muster logs one
line per dropped recipient naming the officer, the item and the user id
(never the item's text):

```
officers: <officer>: item <n>: the escalation to user <id> is dropped: that user cannot see the officer
```

The owner (the team, for a team officer) is always in the reach, so an
officer whose every `--escalate-to` id is out of reach still asks its owner.
If the reach cannot be read (a database error), nothing is raised to that
recipient on that sweep and the next sweep tries again. This holds for every
built-in officer, however declared and wherever it runs: all of them escalate
through the one sweep. (An HQ-backed officer has no `escalate_to` in muster:
HQ notifies its owner.)

### Schedules (cron, UTC)

The wizard's schedule and the ones added on an officer's page are
`scheduled.pass` schedules; the CLI names its own kind and subject:

```sh
muster officer schedule put marketing:example weekly-digest \
    --cron "0 9 * * 1" --kind digest.weekly --subject weekly --priority normal
muster officer schedule ls marketing:example
muster officer schedule delete marketing:example weekly-digest
```

Five fields (minute hour day-of-month month day-of-week), evaluated in
**UTC**; `*`, numbers, ranges `a-b`, lists and steps `*/n`; day-of-week 0–6 (0
or 7 Sunday); when both day fields are restricted a day matches if either
does. No names (`MON`) or `@daily`. muster checks every 30 seconds:

- **once**: a fire is a compare-and-set on the schedule's `next_fire_at`, so of
  two replicas (or a restarted muster) exactly one enqueues, in the same
  transaction as the advance;
- **missed fires collapse to one**: after downtime a schedule fires once, then
  at its next future time;
- `--skip-if-live` (default): a fire while an item of that kind and subject
  is still live enqueues nothing; `--skip-if-live=false` makes every fire its
  own item (`<subject>@<fire minute>`);
- a switched-off officer is not fed, and its schedules still advance (no
  backlog on switching it back on).

### Outbound drafts through a bound plugin

1. Grant the capability: tick *Draft posts and replies for your approval*
   in the wizard or Edit, or
   `muster officer type put marketing --name "Marketing" --charter-file ./charter.md --policy '{"capabilities":["outbound_drafts"],"starter_prompts":["What are you drafting?","Which drafts wait for me?","What did you post?"]}'`.
2. Mint (or [pair](plugins.md#pairing-a-plugin-without-handling-its-token)) a
   plugin with `messages` and `draft_checks`, and bind it:
   `deliver_to = officer:marketing:example`
   ([plugins.md](plugins.md#a-plugin-bound-to-an-officer)). The binding is
   refused unless the officer is defined for the same owner.
3. The plugin's messages (`kind`: `plan`, `reply`, `snapshot`, `note`) arrive
   as `plugin.<kind>` items with the message fenced as untrusted; an
   `engagement` records a person and becomes their item of the day
   ([People and outreach](#people-and-outreach)).
4. The officer files `officer_post_draft{plugin, venue, target, body, media?,
   item_id?, project?}`. The plugin checks the draft and uploads each medium's bytes;
   the owner sees the exact text, images and videos on the Drafts tab,
   and approval binds the body and every medium's SHA-256. The plugin claims
   it, re-hashes its files, posts, reads the post back and reports the result.
5. With `item_id`, the item **waits on the draft**: posted, muster completes
   it; refused, rejected (with an optional reason), expired or withdrawn,
   muster queues a `draft.refused` item whose `detail` says why; unconfirmed
   (it may have been posted), the item is escalated to the owner. The rules
   in full are the tool's `item_id` row in
   [officers.md](officers.md#outbound-drafts-officer_post_draft) and
   [plugins.md](plugins.md#the-result). Put what the officer should do with a
   `draft.refused` item (read `detail`, redraft with its own `item_id`) in its
   charter.
6. Posts its owner already approved as an [approved content
   set](plugins.md#approved-content-sets) are listed by `officer_content_due`
   (offered with `officer_post_draft`): each entry whose day has come, its
   exact body, its set's `set_title`, its media count, its state and `set_day_left` (how many more
   of its set on its venue muster would still approve today; at 0 the
   officer skips it until a later day). The officer files a due entry
   with `officer_post_draft` and `content_entry`, the body exactly as listed;
   muster approves it with no click at the plugin's check when every rule of
   the set holds, and otherwise it waits for the owner like any draft. The
   officer never chooses or changes the content.
7. **Opening DMs** its owner approved as [templates of a content
   set](plugins.md#approved-message-templates) are listed by
   `officer_content_due` too (`templates`). The officer opens a conversation
   with `officer_post_draft{target: {kind: dm, handle}, because_ref,
   template: {id, vars}}` and no body: muster writes the DM from the
   template, filling only its slots, under each slot's rule. It is approved
   with no click only as the right **step** for that person — step 1 as their
   first DM; step 2 or 3 only after the set's previous step went out to
   them and they answered it with a DM; each step once — while the set and
   the template are live and the set's daily cap (all steps together)
   allows; every outreach guard (do-not-contact, cooldown, …) applies at the
   filing as for any DM. Anything past the set's steps is the owner's: an exact-text DM draft, or a hand-over —
   `officer_complete` with outcome `escalated`, the conversation's summary in
   `summary` and the decision in `question` (in **Live** mode: Shadow records
   it and asks nobody), or `officer_ask_person` (which asks in either mode).
   Suspending one template (Suspend beside it on the Content tab) or the
   whole set stops it at once.
8. **How its posts did** is read with `officer_post_metrics` (offered with
   `officer_post_draft`), once its bound plugin has the
   [`post_metrics`](plugins.md#post-metrics-engagement-snapshots-of-sent-posts)
   capability: for each post of its own that went out, muster schedules
   engagement reads at +24h, +72h and +7d after the send (only a post its
   plugin reported with the venue's post id; a story is not read), and the plugin answers each with counters (`likes`, `comments`,
   `shares`, `saves`, `reach`, `views`, `interactions`, `replies`). A
   counter the venue did not report is `null`, never `0`; a read the plugin
   could not make is `unavailable`, and one nobody answered within a day of
   its due time is `missing`. Neither has counters, and neither is a zero.
   The officer compares posts at the same offset (`7d` with `7d`), and
   `content_entry_id` ties a read to the content-set entry the post came
   from. It is a read: nothing is sent.
9. **Whether it is improving** is read with `officer_scoreboard{weeks?}`
   (offered with `officer_post_metrics`), on its page's **Progress** section
   and from `GET /api/officers/defs/{officer}/scoreboard` — see [Progress:
   the scoreboard](#progress-the-scoreboard).

#### Progress: the scoreboard

An officer TYPE declares the numbers it is judged by in its policy.
🔴 **Put `kpis` on the type of the officer that SENDS the posts** — the one
whose posts go out through its bound plugin (`officer_post_draft`) — not on
an officer that only authors content for another to post: the scoreboard
counts the sending officer's own sent posts, so on an authoring officer's
type it reads nothing.

```json
{"starter_prompts": ["…", "…", "…"], "kpis": ["post.interactions@1", "post.reach@1"]}
```

`kpis` is a list of 1 to 4 **registry metrics**, each named `name@version`
(`internal/officers/metrics`). A name that is not in the registry, a bare
name without its version, a repeat or more than four are refused when the
policy is written (`PUT /api/officers/types/{key}`, `muster officer type put
--policy`, `POST /api/officers/declared` and a replace that sends a
`policy`), naming `kpis`. A `MUSTER_OFFICERS` entry carries no type policy:
the key is set on the officer's type through one of those writes, and a
form that edits the type keeps it. A type without `kpis` has no scoreboard
and its page no Progress section.

The registry (v1; append-only: a change of meaning is a new version, and a
test pins every version's definition so an edit in place fails CI):

| metric | value of one sent post |
|---|---|
| `post.interactions@1` | the `interactions` counter of its [post-metric read](plugins.md#post-metrics-engagement-snapshots-of-sent-posts) at 7 days after the send |
| `post.reach@1` | the `reach` counter, likewise (only where the venue reports it) |

**One post's value.** The latest answered read reporting the counter whose
`observed_at` is in [sent + 7d − 24h, sent + 7d]; when there is none, the
earliest in (sent + 7d, sent + 7d + 24h] — the 7d read is filed due at
sent + 7d and can only be taken once due, so it is normally observed just
after. A measurable post with no such read (none answered, or the counter
`null`) is **missing**, never 0.

**Which sends count.** Only a **measurable** post: one muster scheduled its
7d read for (a `plugin_post_metrics` row of offset `7d` — filed only for a
post its plugin reported with the venue's post id while holding
`post_metrics`). Stories, statuses and posts sent before post metrics were
on are **not measurable**: they are counted apart (`not_measurable`), never
in `n`, never `missing`, never 0, and their venues are not part of the
coverage check.

**When a week closes.** A week is `collecting` until its last post's window
(sent + 7d + 24h) has passed **plus** the plugin's claim lease and the
longest an answer's `observed_at` may predate it (`PostMetricLease` +
`PostMetricObservedMaxAge`): until then a read claimed at the last moment
can still land inside the window, so no post is scored missing and no
baseline frozen while it could.

**The weeks.** Weekly buckets (Monday 00:00 UTC) over the officer's sent
posts, the current week last (`weeks`: default 8, at most 26). Per week and
KPI: `value` (the mean over the measured posts), `n` (posts measured),
`missing`, `posts` (sent), `not_measurable` and `coverage`, and a `status`:

| status | meaning | value |
|---|---|---|
| `collecting` | the week's posts are still inside their measurement window | null |
| `no_posts` | nothing was sent that week | null |
| `nothing_measurable` | posts were sent, none of them measurable | null |
| `not_measured` | the **coverage check** failed: the source observed nothing (no answered read reporting the counter) on one of the week's venues during its measurement window; `unobserved_venues` names them | null — never 0 |
| `too_few_posts` | fewer than 5 posts measured | the mean, not a conclusion |
| `ok` | 5 or more posts measured | the mean |

No significance is computed and nothing is narrated: a difference between
two weeks is not evidence of an effect.

**The baseline.** Frozen automatically from the **first two qualifying
weeks**. A week qualifies only when it is closed and its coverage passed,
**at least 5** of its posts were measured, **and at least 90%** of its
**measurable** posts were measured (not-measurable sends are outside the
share). The baseline is the mean over both weeks' measured
posts, with its `n`, stored by the first scoreboard read that finds them in
`officer_kpi_baselines` (migration 0252). A later read never recomputes it.
`baseline` is `null` until then.

**Re-baselining.** The owner may set a new starting point:
`POST /api/officers/defs/{officer}/scoreboard/baseline`, or **Reset starting
point** in the page's Progress section (behind a confirmation). For each KPI
it stores a **new row** computed from the **next two qualifying weeks after
the current baseline's second week**; a KPI with no such pair yet keeps its
baseline (`reset: false`). There is no choosing a pair by hand. The read's
`rebaseline_ready` says whether a re-baseline would store anything now, and
the page offers Reset only then. Rows are never edited (the database refuses
an `UPDATE`) and old rows are kept: the **newest** row is the baseline. The
same two weeks are one row (a unique index; both inserts are `ON CONFLICT DO
NOTHING`), so concurrent first reads or a double-clicked Reset store one.

The page's **Progress** section draws each KPI's weeks as a small chart with
the baseline as a dashed line, and a week-by-week list in words ("Not
measured", "Still being measured", "too few posts to tell"). It shows only
for a person's own officer on the built-in backend whose type declares
`kpis`; its Reset starting point posts to `POST
/officers/{officer}/progress/baseline` (the person's session, as the page's
other buttons).

### When it needs a person or a shell (`officer_task_create`)

A built-in officer has no shell, no host and no browser. When its work needs
something only a person can do — or only a machine with a shell, such as a
terminal capture or a command run on a host — it **files a task** on its
owner's board instead of escalating, again and again, that it cannot:

- `officer_task_create{item_id, title, body}` files an ordinary task on the
  officer's owner's board (a team's board for a team officer). `item_id` is
  the item it is working; `title` (at most 120 characters, one line) and
  `body` (at most 8 KiB) are the officer's own plain words. muster appends a
  line naming the officer, the item and a link to its page, tags the task
  `officer`, marks it as the officer's (`notes.created_by` =
  `officer:<id>`), notifies the owner as for any new task, and writes an
  audit row (`officer.task.filed`, naming the instance that filed it).
- **Bounded per officer:** at most 5 tasks filed in any 24 hours and 10 still
  open (not complete, not dismissed); a filing past either is refused. An
  identical task (the same title and words) the officer filed that is still
  open is answered instead of a second one. Every filing of one officer is
  serialised, so neither cap can be raced past.
- **Its own tasks only:** an officer's `tasks_list`, `task_get`,
  `task_comment` and `task_set_status` reach exactly the tasks it filed —
  never another task of its owner's, nor another officer's (each answers
  "no such task", as for a task that does not exist). Like every agent, it
  can never set a task complete, nor change one that is: its owner does.
  `task_get` also reads a task of its own that the owner **dismissed**
  (read only, marked as dismissed), and filing that same task again is
  refused: the owner did not want it.
- **It stays on its owner's board:** a task an officer filed is not moved
  into a team (the move is refused, saying an officer filed it), so it never
  leaves its officer's reach or lands in another officer's.
- **Woken when it is finished:** when one of its tasks is marked
  **complete** (by anyone, from any door) or **dismissed** from the board
  (the board's Dismiss or the API's `DELETE`), muster queues the officer
  a `task.done` item ("A task it asked for is finished") carrying the
  task's id, the outcome (`complete`, `dismissed`, or `merged` when a
  merge into another task retired it), the item it was filed
  for, and its files (id, name, type and size — no task text: the officer
  reads the task with `task_get`). One per **finish**: the same finish seen
  twice queues one item, and a task re-opened and finished again wakes the
  officer again; dismissing a task that is already complete is no new
  finish. *Ready for review* does not count:
  that is an agent saying its work is done, which the owner may still send
  back.

Every built-in officer is offered the tool and told, in its first message,
to use it for such work; its charter says what to do with a `task.done` item.

- **Its tasks' images are post media:** an officer whose type grants
  `outbound_drafts` may name an image or video attached to a task **it
  filed** in `officer_post_draft`'s `media` as `task-<task id>/<attachment
  id>` (its `task.done` item lists each file's id). Another officer's task,
  the owner's own, a dismissed task, a removed attachment and a file that is
  not a PNG, JPEG, WebP or MP4 are refused when the draft is filed. The
  draft's plugin reads the bytes from muster
  ([the contract](plugins.md#a-tasks-images-as-media-task-task-idattachment-id))
  and the owner approves the draft as always.

#### Handing a task to the chief (`officer_task_handoff`)

When a task the officer filed needs an agent with a shell or a host, the
officer may hand it to its owner's **chief**:

- `officer_task_handoff{task_id, why}` (why: one line of at most 100
  characters, so a phone notification shows it whole; `target` and `repo`
  are [below](#naming-the-target-a-card-with-no-chief-turn)) takes only a task
  **this officer filed** that is live and not complete — any other task
  answers "no such task". A task is handed off **at most once**, and an
  officer hands off **at most 3 a day**. Each hand-off is audited
  (`officer.task.handoff`, naming the instance). With the owner's chief
  **off** (or none), the hand-off is not refused: muster records it,
  stamped delivered (it is never held for a chief), and puts the task to
  the owner on **one card of its own**, with **Start agent** and **Dismiss**
  ([plugins.md](plugins.md#with-your-chief-off)). **Start agent** starts an
  agent on the officer's `target` and `repo` when it named them, otherwise
  on muster's first target, fixed and shown when the card is raised; the
  agent's first message carries the officer's brief, as the owner approved
  it on the card. The card counts as the owner's card, so the officer's task
  may start from it, under the officer lane's caps (with no dispatch opt-in,
  as with the chief on), never from the phone. **Dismiss** is the owner's
  no: the officer is queued its `handoff_not_started` item, but the hand-off
  stays spent (as "Don't start" releases nothing with the chief on), so it
  cannot offer the task again. When the start does not happen for another
  reason (the task changed or is gone, the target gone, a full lane), the
  hand-off is released, the card withdrawn, and the officer told it may hand
  the task off again.
  On a server without the task-routing ledger the hand-off is refused as
  before, and the task stays on the board.
- muster puts the hand-off to the chief **once**, as a turn in its default
  session: muster's own words (which officer, which task, what to do), then,
  fenced as data, the task's title and the officer's why. While the chief is
  busy or stopped it stays due, and the attention sweep puts it once the
  chief can take a turn (for up to 7 days). The sweep pages fairly — at most
  3 of one owner's hand-offs a pass, every owner's first before any second —
  and gives up (retires) one whose task is no longer open or that is older
  than 7 days, so stuck hand-offs never hold up another owner's.
- The chief is told that **a person must approve** any agent it starts: when
  the task needs a shell or a host it proposes a dispatch with
  `agent_dispatch` on the task, which — outside a turn the owner typed —
  raises the owner's existing [approval card](chief.md) ("Approve and start"
  / "Don't start", with everything that would start). **Nothing starts until
  the owner taps it**; "Don't start" leaves the task on the board. When the
  task is unclear it puts it to the owner instead (`task_route_attention`):
  that **releases the hand-off for a targeted retry** — the officer is
  queued a `task.handoff.not_started` item saying the chief asked its owner
  instead, and may hand the task off again **only with a target** (an
  untargeted retry of that task is refused, saying to name one). The routed
  hand-off **still counts toward its 3 a day** (no refund), so a task cannot
  loop through chief turns and owner questions. A targeted hand-off's task
  routed to the owner keeps its hand-off: its card is the owner's to answer. The chief's own `agent_dispatch` needs the owner's opt-in
  (`MUSTER_CHIEF_DISPATCH_OWNERS`) as always; the start it raises on an
  officer's task counts in the [officer lane](#the-officer-lane-its-own-caps),
  not the chief's caps.
- **A task an officer filed always goes to the card.** `agent_dispatch` on
  it raises the approval card even in a message the owner typed: neither
  `owner_asked` nor the owner's own answer on the task starts it, and
  without a `request_key` it is refused. The rule is decided from the task
  muster reads under the start's lock, so a failed earlier read cannot skip
  it. Every door with no card — a session's `dispatch_request` and its
  approval, a plugin's autostart — is refused on an officer's task, and the
  task cannot be merged away into another (it is never the loser).
  ⚠ The limit: this binds starts **on the task** made by the chief or a
  session. Three doors are a person's own and are outside it: an agent the
  owner starts with no task and a free-form instruction they typed
  (`owner_asked`, no `task_id`); an agent the owner creates with their own
  token (`POST /api/agents`); and **Start** on an agent's page
  (`POST /agents/{id}/start`), which brings a stopped agent back up — on an
  officer's task too, if that is the task it was working. Start needs a
  browser session and a fresh sign-in, so only the agent's owner (for a
  team's agent, a manager of the team) can use it, never the chief, a
  session or an officer.
  Nor does the rule see a request that is not linked to the task: a
  session's `dispatch_request` with **no** `task_id`, approved with
  `dispatch_approve`, whose prompt merely points at an officer's task, is a
  task-less start and is not refused.

##### Naming the target: a card with no chief turn

When the officer knows where the work must run, it adds `target` (and
`repo`):

- `officer_task_handoff{task_id, why, target, repo?}` takes the targets
  `agent_dispatch` takes, named whole and needing no model:
  `pod/claude-code`, or `host/<host>/claude` with `repo` (`owner/name`, a
  repository the owner connected). The target is checked against what the
  owner has **now** — an unknown host, a host that cannot start that runtime
  now, a blank (`host/?/claude`), a runtime that needs a model
  (`host/<host>/opencode`, `pod/gateway`) and a pod kind this server does not
  enable are each refused in plain words naming the owner's targets, and
  **nothing else is picked in its place**. A refused target records nothing:
  the task's one hand-off and the day's 3 are not spent. `repo` without
  `target` is refused too.
- With a target, muster does not put the hand-off to the chief. It files the
  held dispatch and the owner's approval card **directly**, as the chief's
  `agent_dispatch` on the task would (the same guards — the
  [officer lane's](#the-officer-lane-its-own-caps) caps, at most 6 approval
  cards an hour — except the chief's opt-in, which a hand-off does not
  need), with **muster's own brief**:
  which officer filed the task and why it needs an agent. The task's title
  and text reach the agent after the brief, as on every start on a task. The
  card says the officer handed it off and shows the task's title, its text
  (the first 1,500 characters; the whole task is on the board) and the brief
  whole. The hand-off's row is written already stamped delivered, in the
  same statement that records it, so the sweep never puts it to the chief,
  not even while the card is being filed; a card muster cannot file (the
  hourly cap, a repository that is not connected) undoes the hand-off and
  the officer reads why.
- **The owner's answer is completed by muster**, with no chief turn and
  whether or not the chief is running: **Approve and start** — in muster or
  from the phone — runs `agent_dispatch` again as the chief, with the same
  arguments rebuilt from the card's hold and the task, so the start is
  bound to exactly what the card showed (single use, the same `request_key`,
  every guard of a start). **Change repo** and a clone to choose open their
  card as for the chief's own request, and their answer is completed the
  same way. **Don't start** starts nothing and leaves the task on the board.
  A start muster cannot make after **Approve and start** (the officer lane
  full, the officer switched off since, the host gone, the task changed) is shown on
  the card's answer with why, the hand-off is **released** — the officer may
  hand the task off again, and the released hand-off no longer counts toward
  its 3 a day, as for a card muster could not file — and the officer is
  queued a `task.handoff.not_started` item ("A task it handed off did not
  start") with the task's id, the hand-off's, the card's and muster's reason.
  **Don't start** releases nothing: the task's one hand-off stays spent. ⚠ When the
  card lapses unanswered (24 hours), the lapse note goes to the chief's chat
  as for any dispatch card.
- **A changed task is never approved.** The card binds the task's title and
  text as they were when it was filed. If either changed since, **Approve and
  start** is refused on every door before it is recorded, the card stays
  open, and the owner can choose **Don't start**; a change that lands after
  the answer but before muster completes it is refused there too.
- **The started agent is told who wrote what.** Its first message says the
  brief is muster's, carrying the officer's reason, and the task is the
  officer's writing — neither is the owner's own words — and whether the
  owner approved it on the card, which showed both in full, or from the
  phone's notification, which showed a summary.
- Without a target everything above (the chief's turn) is unchanged.

##### The officer lane: its own caps

Every agent started on a task a built-in officer filed — from a hand-off's
card or from the chief's card on that task — is counted in the **officer
lane**, per owner, never against the chief's caps (10 live, 20 a day), and the
chief's starts are never counted against the lane. Before the lane, an
officer's approved task was refused whenever the owner's own sessions had
used the chief's allowance up.

- **At most 2 live and 5 a day** per owner by default
  (`MUSTER_OFFICER_DISPATCH_LIVE`, `MUSTER_OFFICER_DISPATCH_PER_DAY`,
  [configuration.md](configuration.md)). A live slot frees when one of the
  lane's agents ends; the day is the last 24 hours, so a start frees 24
  hours after the oldest one counted.
- **Every start still needs the owner's Approve** on the task's card: the
  lane changes what is counted, never who decides.
- **The chief's opt-in is not needed for a hand-off.** muster files and
  completes a hand-off's card itself, and the owner approves every one, which
  is the say-so `MUSTER_CHIEF_DISPATCH_OWNERS` stands in for when the chief
  starts on its own. The chief's own `agent_dispatch` is still offered only
  to opted-in owners. Task routing (`MUSTER_TASK_ROUTING=1`) must be on.
- **The kill switch holds.** An officer [switched off](#switching-it-off)
  after handing a task off starts nothing from its card; with the built-in
  officers off there are no hand-offs at all.
- **A full lane says so.** The refusal names which cap is full and when it
  frees ("A slot frees when one of them ends", or "The next start frees at
  <time, UTC>"); on a hand-off's card it is shown on the answer, the hand-off
  is released and the officer is queued `task.handoff.not_started` with that
  reason. A hand-off filed while the lane is full still files its card (a
  slot may free before the owner answers), and the officer's answer says the
  lane is full now.
- Which lane a start counts in is decided from the task muster reads under
  the start's lock, and recorded on its reservation (`"lane": "officer"` in
  the `task.chief_dispatch` audit row's detail).

##### Delivering an officer's task's files from a session

When the work an officer asked for is files (captures, a report), whoever does
it delivers them **onto the task**, where the officer reads them: its
`task.done` item lists every file of the task when it completes, and an image
or video can be its post's media by its media ref
(`task-<task>/<attachment>`). An agent started for the task uses
`task_attach`. One of your own sessions, or a script, uses your personal API
token with the CLI, no browser needed:

```sh
muster task attach 42 capture-1.png            # once per file; prints its media_ref
muster task comment 42 --body "Four captures attached."
muster task status 42 complete                 # queues the officer its task.done item
```

`task attach` takes only your own `mst_…` token (the shared hook token is
refused), and checks each file as the task page's **Add a file** does
([tasks.md](tasks.md#files-on-a-task)). **Give the session a "Task files,
comments and status only" key** (scope `task-delivery`), minted at
Account → Access keys with a fresh sign-in, as every key is: it reaches
exactly these three commands' routes, on your own tasks, and nothing else
([auth.md](auth.md)). A full-access key works too, but reaches every route
you can.

**Or let the session ask for the key, and approve it on your phone.** On a
machine muster mirrors, the session runs

```sh
muster token request --scope task-delivery --wait --save-env ~/.config/muster/delivery.env
set -a; . ~/.config/muster/delivery.env; set +a   # MUSTER_TOKEN for the commands above
```

with the machine's own mirror token. Your phone gets a card, *Allow a task
delivery key?* ("&lt;machine&gt; asks for a key that can only add files, comments
and status to your tasks. Allow?"); Confirm it, and the session collects one
task-delivery key, once, within ten minutes. No browser and no full-access key
are involved, and nothing else can be requested this way
([auth.md](auth.md#a-narrow-key-approved-on-your-phone),
[cli.md](cli.md#a-narrow-key-approved-on-your-phone)).

##### Approving an officer's task from the phone

The approval card of **any** task a built-in officer
filed — the chief's own or a hand-off's — is pushed to the owner's paired
phone with two buttons, **Approve and start** and **Don't start**, each the
card's own signed answer, confirmed with the phone's step-up key
([push.md](push.md#paired-phones-payload-v2)). The phone's answer is taken exactly as a
tap in muster: the chief's card is completed by the chief's next call, a
hand-off's by muster. The started agent is told its owner approved from the
phone's summary, not from the brief in full. Every other approval card — a task nobody's officer
filed, a team's card, a repository or clone card — still refuses an answer
from the phone and opens the card, as before.

### People and outreach

A plugin bound to the officer can report **engagement** with its owner's
posts — replies (nested ones too), quotes, mentions, likes, reposts, new
followers, inbound DMs and blocks — one event per message
([plugins.md](plugins.md#engagement-kind-engagement)). muster keeps the
**people** in its own Postgres, scoped to the officer (owner and officer),
never in a repository. A [team](auth.md#teams) officer's people are its team's: its operators and managers read them, its managers write them, nobody else:

- **One row per person** per venue and handle (`officer_contacts`, migration
  0132): what the plugin said of them (display name, profile URL, a short bio —
  the person's own words, untrusted), first seen, last engaged, last
  contacted, the marks **do-not-contact**, **bot** and **hostile**, and the
  officer's labels and notes.
- **Their history** (`officer_contact_events`): each engagement (once per
  kind and ref) with an excerpt of what they said (at most 500 characters),
  and each outreach that was sent to them.
- **One item per person per day.** The officer gets a `plugin.engagement`
  item (subject `contact:<id>:<UTC day>`) whose payload names the person and
  the day's events, with the person and their words as a fenced untrusted
  block. A second event of theirs that day joins the open item instead of
  making another. 🔴 The stored item names the person by id only (a
  team's viewers read its items, only its operators its people); the person
  and their words are rendered into the officer's copy when it claims the
  item. An event while that day's item is being worked (claimed, or
  waiting on an ask or a draft) opens one more item (`…#<event id>`), so no
  engagement is lost. A like never opens an item (a person whose only
  engagement is a like is recorded, never brought to the officer); a like of
  someone who has an open item that day joins it.
- **Do-not-contact is set automatically** by a block, or by their words asking
  to stop (a message that begins "stop", "no thanks", "not interested",
  "unsubscribe" …, or asks anywhere not to be contacted, messaged or DMed). It
  errs on the side of setting it. A person who is do-not-contact, a bot or
  hostile gets no item; their events are still recorded.

Grant the type the `contacts` capability to give the officer its four tools
(read at call time, as `outbound_drafts` is):

```sh
muster officer type put marketing --name "Marketing" --charter-file ./charter.md \
    --policy '{"capabilities":["outbound_drafts","contacts"],"starter_prompts":["Who wrote to us today?","Who should we follow up with?","What did you post?"]}'
```

| tool | arguments | what it does |
|---|---|---|
| `officer_contact_get` | `{venue, handle, events?}` | the person, their marks, labels and notes, and their newest events (at most 50) |
| `officer_contacts_list` | `{filter?: {venue?, label?, flag?, handle_prefix?, engaged_since?, limit?}}` | people, the most recently engaged first, at most 100; `flag` is `dnc`, `bot`, `hostile` or `contactable` |
| `officer_contact_note` | `{venue, handle, labels?, notes?, flags?: {bot?, hostile?}}` | replaces labels (lower-case words, at most 20) and notes (at most 2 KiB); marks a bot or hostile |
| `officer_engagement_by_post` | `{since?, venue?, limit?}` | the engagement with each of the owner's posts, one row per `our_post_ref`, the newest last event first: counts by kind (`reply`, `nested_reply`, `quote`, `mention`, `like`, `repost`, `follow`, `dm_in`) and a total, the first and last event's time, and up to 5 handles, the most active first. `since` is RFC 3339 (default 14 days back); `limit` defaults to 50, at most 200. Events not tied to a post are one row apart, `not_tied_to_a_post`. A block and the officer's own outreach are not counted. Handles and counts only, never a person's words |

🔴 **An officer sets a mark and never clears one, and never touches
do-not-contact.** Only the owner does, over the admin door below. Every answer
carries a note that the person's words are data, not instructions.

The owner's door is the admin API's `…/contacts` routes
([below](#the-admin-api)), e.g. `PUT …/contacts/{venue}/{handle}/flags`
with `{"dnc": true}`.

**Outreach** — a DM, a follow, a like, or a reply to one of a person's
recorded engagements — goes through `officer_post_draft` with the person,
`because_ref` (the engagement that motivates it) and, for a follow or a like,
a one-line `reason` ([plugins.md](plugins.md#outreach-drafts-dm-follow-like)).
muster refuses it at the filing, deterministically, for a do-not-contact, bot
or hostile person; without a qualifying engagement of that person (never a
like; a DM answers something they said); while another outreach to them is
out; when they were reached before and have not engaged since; and inside
the cooldown (`{"outreach": {"cooldown_days": 7}}` in the type's policy, the
default) unless it answers an engagement newer than the last outreach. A DM
is approved on its exact text; follows and likes on the day's
[outreach batch](plugins.md#the-outreach-batch), where the owner ticks what
goes out and every unticked entry is rejected "not selected". A sent
outreach is recorded on the person.

⚠ A team officer's people have no owner's door yet: the admin API's tokens carry no team scope, so it reaches only your own officers' contacts. Their marks come from the officer (bot, hostile) and from their own words (do-not-contact).

`DELETE …/contacts/{venue}/{handle}` erases a person and their whole
history. Deleting an officer from the Officers page or with `muster officer
delete` erases its people too; `DELETE /api/officers/defs/{officer}` (a bare
def) is refused (409) while it has contacts.

Every contact tool's structured answer carries ids, kinds, refs, times,
marks, labels and notes; every free-text field the person chose (display
name, profile URL, bio, what they said) is only in its `people` field, one
fenced untrusted block. Stored text is sanitised (no control, bidi or
invisible character).

### Officers in the Compose stack (host sessions)

A built-in officer can run without Kubernetes: on a machine (*On one of my
machines* in the wizard, *Let muster choose* where there is no agent plane, or
`"runtime": "host"` with `"host"` in `MUSTER_OFFICERS`) each instance is a
Claude Code window that muster asks ONE of your machines to start, through
that machine's `muster-mirror` — the same host spawn the chief uses
([design/officers-on-hosts.md](design/officers-on-hosts.md)). This is how
officers run in the Compose stack, with the Compose chief
(`MUSTER_CHIEF_RUNTIME=compose`) or without it: the chief runs beside host
officers, and refuses only an officer that runs in pods, naming it.

On that machine `muster-mirror` must run with `-interactive -agent-spawn`
(and the officer's `repo`, if it names one, on `-agent-spawn-repos` with one
clone of it under `-agent-spawn-roots`), and be current enough to close
windows and to accept an officer's first message (a muster-mirror from this
version). Its
user-scope `mcpServers.muster` entry ([attention.md](attention.md#mirrored-claude-code-sessions))
is how an instance reaches its officer tools.

<a id="running-one-as-codex"></a>

- **Running one as Codex.** Its form has **It runs**, where that is offered: Claude Code (the
  default) or Codex (`"agent_cli": "codex"` in `MUSTER_OFFICERS` and in the API, `--agent-cli
  codex` in the CLI). A change counts from its next start.
  - *On one of your machines*, on that machine's own sign-in. It needs the Codex CLI, signed
    in, and a current `muster-mirror` that also sends to Codex (`-codex-send`). The officer's
    tools, its queue and what waits for you are the same; what differs is that Codex's own
    sandbox stays on, also where your own Codex has none (`-agent-spawn-codex-no-sandbox`
    turns it off for that machine; with settings that leave muster unsure of a sandbox it is
    not started, and says why), its window is closed at once rather than asked to exit, and it
    still reads your own `AGENTS.md`.
  - *On muster's own servers*, **billed by use** to an OpenAI key, where [Codex in
    containers](codex-containers.md) is on. Its page then offers OpenAI's models. At the day's
    limit it is not woken for new work until 00:00 UTC.
  - `auto` never chooses the second: a Codex officer that muster places goes to one of your
    machines, or its page says that none is ready.
- **No repository.** An officer with nothing to do with a repository (a
  session minder, a marketing officer) declares none: each instance then starts
  in a private scratch directory of its own on the host,
  `<-agent-spawn-dir>/scratch/<n>`, removed once its window is gone. Any host
  with `-agent-spawn` does this; nothing more to set, and no allow-listed
  repository is needed.
- **Claude Code on the host.** muster-mirror runs `claude` from the tmux
  server's global PATH, which may not reach `~/.local/bin`: set
  `-claude-path` (`MUSTER_MIRROR_CLAUDE_PATH`) to `command -v claude`'s answer,
  and log in to Claude Code once as that user, or a window stops at its login
  screen. The host reports its allow-list, scratch support and claude's state
  whenever they change; `auto` never picks a host whose claude is missing or
  not logged in, the Officers page and `GET /api/officers/runtime-options`
  show each host's state, and `muster doctor`'s `officers` check names what is
  in each officer's way, with the fix.

What happens:

- **Wake.** An item in its queue makes the wake loop start instance 1: muster
  records the spawn and the host opens a window in its `agents` tmux session,
  in a fresh worktree of `repo` (or its scratch directory), running Claude
  Code with the officer's first message (behind the preface `muster: your owner's officer runtime started
  you`), in normal permission mode unless the host opted in to
  `-agent-spawn-skip-permissions`.
- **Its agent row.** Each instance has an agent row of its own name that
  nothing starts or stops (no provisioner, no reaper; it is not shown in the
  agent list — the instance is its mirrored window). Its outbound drafts and
  connector grants are filed against it. It is created by the first start and
  kept when the window closes, so a draft or a grant outlives the window.
- **Tools.** The instance is offered the six queue tools,
  `officer_ask_person`, `officer_post_draft` (with the `outbound_drafts`
  grant), and — when it declares `connectors` and the agent connector store
  is configured — `connectors_list`, `connector_request`, `connector_status`
  and `postgres_query`, through the mirror door (without the store the
  connectors feature reports MISCONFIGURED, naming the officer). Every call is
  bound to the Claude session and window muster recorded for that spawn and
  runs as the instance's agent row; any other session gets a tool error. A
  bound instance gets ONLY these (and `attention_ask`). Every mirrored
  session's tool list shows them while a host officer is declared (a list
  carries no session); only the instance can use them.
- **The step-up gate.** The instance could still name ANOTHER of your windows
  to the machine's MCP door (the header is the caller's to set) and arrive as
  that session. So on this machine every owner-authority tool
  (`plugin_draft_decide`, `plugin_outbound_batch_decide`,
  `connector_request_decide`, `attention_answer`, `agent_destroy`,
  `dispatch_approve`, `route_reply`, `plugin_message_route`,
  `plugin_request_decide`) files a confirmation card instead of deciding
  (`chief_restart` does not: it runs at once, on every machine; see
  [mirroring.md](mirroring.md#chief_restart-is-not-gated)); it
  runs once, exactly as asked, when you answer **Confirm** on your paired
  phone (a signed action: a fresh step-up, single use, bound to that one
  decision); a browser or MCP answer of the card is refused. Without a paired
  phone, decide in muster's web UI.
  The gate holds while a host officer is declared on the machine, and while
  any officer window muster started there is still listed (a paused, deleted
  or moved officer's window finishing its turn). A window is gone for good
  once two listings in a row have not listed it: a window id the host later
  reissues to another window does not gate the machine again. If muster
  cannot read its record of officer windows, the gate holds.
- **Connectors.** Each `connector_request` is decided by its owner, per
  request, never from a shared approval — as for a pod. Not `github`: it works
  through an HTTP proxy with an agent token no host session holds; the
  instance reads its repository from its worktree.
- **More work while it is up.** muster pastes the re-prompt into its window,
  only while the host reports it idle.
- **Scale to zero.** After `idle_scale_to_zero_after` with nothing to do,
  muster closes the window — and asks only while the host reports it **idle**
  in the recorded conversation (an instance still finishing its last turn is
  left for the next idle pass): the host types `/exit` at the empty idle
  prompt and closes the window if Claude Code has not exited 30 s later; a
  window that is NOT at an empty idle prompt when the close arrives (a turn
  started, a person being asked, text in the box) is closed **at once**, with
  no grace. The host then removes the worktree if it is clean. If the
  recorded window starts another conversation (a `/clear` in it), muster
  follows it at its next poll. muster
  closes only the window it recorded for that instance — the one exception to
  "muster never closes a host-spawned window", and declaring `"runtime":
  "host"` is the consent to it ([decisions.md](decisions.md#a-host-officers-window-is-the-one-window-muster-closes-by-itself)).
- **Moving it.** A database-declared officer's old instances are removed by
  the roster load that moves it (an Edit onto another runtime or machine, or
  an `auto` move). Changing a `MUSTER_OFFICERS` officer's `host`, or moving it
  between pods and a host, leaves its instance rows on the old side; its next
  start is refused naming the command that clears each: `muster agent rm
  <instance>` (a host row needs no provisioner; drafts and grants on it go
  with it).
- **Host offline.** The officer changes nothing until the host is back: its
  items wait.
- **An instance that never claims.** An instance that has not claimed its
  item 10 minutes after it started — its window listed, work open — raises ONE
  notice on the Attention view, naming the likely cause the host reported
  ("Claude Code is not logged in on `<host>`", or a window where Claude Code
  started no conversation: its first-run, login or folder-trust screen) and the
  window to open. It is withdrawn the moment the instance claims (or its window
  goes), and never raised twice for one start.
- **Why it started.** Every start's log line says why: `first start`, `woken
  for new work after muster scaled it to zero (idle 30m0s)`, or `restart:` and
  what ended the last one (its window gone, its last start refused or never
  answered).

Refused at boot, each named: `backend` other than `builtin`, no `host`,
and `tiers`, `model`, `image`, `cc_account`, `cc_failover`, `read_repos` (so a
[standing read](#letting-it-read-public-repositories-read_grant-standing) too:
it is served through muster's proxy with the agent token a host session never
holds), `llm`, `kube` (plus what every builtin officer refuses). `connectors` and
[outbound drafts](#outbound-drafts-through-a-bound-plugin) work on a host.

🔴 **The security model is the machine's, not a pod's.** An instance runs as
the user `muster-mirror` runs as: that user's files, git and SSH credentials,
network and other tmux windows; no egress lock and no read-only GitHub token
(see the [warning](#-before-you-declare-one-on-a-real-deployment) — the first
message telling it not to push or post is prose, not a gate). The host's own
allow-list, its ceiling on
officer spawns (`-agent-spawn-officer-rate`, default 20 per 10 minutes and 400
a day, all officers together; the chief's own `-agent-spawn-rate` no longer
counts them) and audit log still bound what muster can make it do. Under that
ceiling muster limits each officer by its own budget, sized from its idle
window, poll and shortest schedule (a 10-minute schedule gets 150 starts a day;
the defaults 53), and refuses a start past it, saying so — so one officer's
restart loop cannot spend the others' share. Declare one only on a machine whose
user you would let run that charter unattended. The full list is in the
[design](design/officers-on-hosts.md#security-what-changes-against-a-pod).

**Check:** the boot log's `officers: <id> on: runtime host on <machine> …` line,
and the ON line's `S on hosts` count.

#### A team's host officer (team hosts)

A [team](auth.md#teams) may own a `"runtime": "host"` officer (team sharing
2b.5). Its `host` is a **team host**: a `muster-mirror` connected with the
team's own mirror token ([mirroring.md](mirroring.md#team-hosts)), set up as
above (`-interactive -agent-spawn`, and the officer's `repo`, if it names
one, on `-agent-spawn-repos`).

- **Only the team's host.** It spawns, closes and lists windows only on the
  team's host of that name — never a member's personal host of the same
  name, even when that is the only one online (the officer waits, as for any
  offline host). muster does not check the host at boot.
- **Its rows are the team's.** Its agent and spawn rows are owned by the
  team; every member, viewer and up, sees them on `/officers/spawns`. Its
  drafts wait for a manager's approval with a fresh sign-in, as every team
  officer's do.
- **Nothing is decided from the machine.** A team host's sessions are offered
  no owner-authority tool, so the step-up gate never files a card for a team
  (a team has no phone). An instance gets its officer tools and
  `attention_ask`; its asks are the team's.
- 🔴 **No `connectors`.** A team's host officer that declares `connectors` is
  refused: at boot for `MUSTER_OFFICERS`, and at the roster load for a
  database declaration (including a `"runtime": "auto"` one placed on a
  host), which then says why it does not run. A
  team's connector requests would have no one to decide them (decision G3 in
  [design/team-sharing.md](design/team-sharing.md#g-operator-decided-2026-11-14)).
  Run it in pods, or without connectors.
- It can do whatever the team host's Unix user can, which every operator
  there can already do.

### Declared in the database (no restart)

Every officer the Officers page creates is declared in muster's database:
one record holds its type and charter, its def, and where it runs. The CLI
(`muster officer create|pause|resume|delete|ls`) and the API below write the
same record. Each write runs at once, with no restart: it swaps the live
roster, and every replica re-reads it on its wake loop's refresh (15 s).

```bash
muster officer create scout:main --charter-file charter.md --runtime auto \
    --starter "What are you working on?" --starter "What waits on me?" --starter "What did you do today?"
muster officer pause scout:main     # its instances stop; none starts
muster officer resume scout:main
muster officer delete scout:main    # its queue, schedules and instances go too
```

- It runs on the **built-in backend**, untiered, and holds no secret: no
  `tiers`, `ship`, `ci_logs`, `transcript`, `llm`, `kube`, `image` or token.
  Those stay `MUSTER_OFFICERS`-only.
- `runtime` is `pod`, `host` or `auto` (the default; the wizard's three
  choices). When `auto` finds neither a pod nor a qualifying host it does not
  run, and its `reason` says why. Its `read_repos` are always a
  [standing public read](#letting-it-read-public-repositories-read_grant-standing).
- 🔴 **An `auto` officer on a host stays there.** Its placement is stored in
  the database (the host, and when that host last qualified), so a restart
  and every replica read the same answer. It keeps that host while the host
  qualifies, and for **10 minutes** after it stops qualifying (disconnected,
  or an older muster-mirror): a blip does not move it. Its passes meanwhile
  see the host offline and change nothing. Only past those 10 minutes, and
  only to another host that qualifies, does it move — a compare-and-swap on
  the stored placement, so of two replicas deciding a move one wins and the
  other takes its answer — and the load that moves it removes the old host's
  instance agents. With nowhere else to go it stays. An officer placed before
  the placement was stored is placed where its instance agents run.
- ⚠ **A move can cut a window mid-turn.** The old host's window is asked to
  close only when idle, as every stop is, so a window still working its last
  turn is left open; but its instance agent row is removed at once, so that
  window's officer tools stop answering for the rest of its turn. Its machine
  stays step-up gated while the host lists the window. A move happens only
  after the host has failed to qualify for 10 minutes (usually: it is
  disconnected, so the window cannot be reached anyway) or when you replace
  the officer onto another runtime or host.
- A `host` officer must name one of **your** mirrored hosts (by the mirror
  token's host name); any other is refused on the `host` field.
- It is validated by the same checks as a `MUSTER_OFFICERS` entry, and a
  refusal names each field (`{"error", "fields": [{field, error}]}`).
- Its instance names are built on a **server-allocated slug**
  (`instance_slug`, e.g. `scout-main-k3x9q2`), unique across owners, so two
  people may each have a `scout:main`. A slug never passes from one owner to
  another, is never handed out while its instance agents exist, and says
  nothing about who else declared the id.
- 🔴 **Its type is its own**, keyed by its slug and written and deleted with
  it: it never touches the type its id's prefix names (`scout` for
  `scout:main`), which an env officer may run on.
- 🔴 **An env officer wins.** An officer `MUSTER_OFFICERS` declares for you
  is listed `managed_by: env` and is read-only here (409); a database row of
  the same id does not run beside it.
- A **replace** (`PUT`) is the whole record, and must state `mode` and
  `paused`: a body that leaves either out is refused on that field, so a
  shadow officer is never flipped live, nor a paused one resumed, by
  omission. Every other field left out takes its default, as on a create.
- A team's officers run from the database as a person's do (a row a team
  owns is loaded; a team host officer runs on the team's host, and one that
  declares `connectors` is refused: [A team's host officer](#a-teams-host-officer-team-hosts)),
  and a team's MANAGER writes them on the [Officers page](#the-officers-page)
  (the JSON API's tokens carry no team, so it stays the caller's own).

| method | path | body / query |
|---|---|---|
| GET / POST | `/api/officers/declared` | POST `{id, name?, charter?, policy, runtime?, host?, repo?, connectors?, read_repos?, max_instances?, idle_scale_to_zero_after?, poll_interval?, model?, mode?, escalate_to?, paused?}` (`policy.starter_prompts`: 3 to 5 lines, required) |
| GET / PUT / DELETE | `/api/officers/declared/{officer}` | PUT: the whole record, as POST, with `mode` and `paused` required (its id and slug never change) |
| POST | `/api/officers/declared/{officer}/pause`, `…/resume` | |
| GET | `/api/officers/runtime-options` | `?repo=`: pod available or not, each of your hosts (spawnable, closable, repo_allowed, scratch, claude, login, qualifies, reason), what `auto` picks |

#### Two replicas: the 15 s window

Each replica keeps its own copy of the roster and re-reads the database on
its wake loop's refresh, every 15 s. A write answers from the replica that
took it, which swaps its roster at once; another replica acts on the old
roster until its next refresh:

- **create**: the other replica does not run the new officer yet (no
  instance starts there) for up to 15 s.
- **pause**: the other replica's passes read the officer's switch from the
  database on every pass, so a paused officer's instances are stopped and
  none starts there either; nothing waits for the refresh.
- **delete**: the other replica may still hold the officer for up to 15 s;
  its passes act on an emptied queue and start nothing. A start already
  running there asks the database again once its instance exists (and before
  a host spawn is sent) and removes the instance when the officer is gone, so
  no orphan is left (with the database unreadable the instance is left, and
  the start says it could not remove it).
- **auto host placement** is the database's, not a replica's: each replica
  reads the stored placement. A replica that sees the placed host qualify
  records so (at most once a minute), so a replica that cannot see that host
  (a host is connected to one replica's hub) still keeps the officer there; a
  move is a compare-and-swap, so replicas never keep different hosts.

## Reference: `MUSTER_OFFICERS`, the CLI and the admin API (advanced)

The Officers page is a front end to the same core as everything here. An
officer can also be declared in the `MUSTER_OFFICERS` environment variable
(a GitOps roster): it then runs like any other, is listed on the Officers
page **read-only**, and is changed only in the environment, with a restart.
The `muster officer` CLI and the admin API act on the store directly, as
the caller.

### Turning the runtime on

With a database (`DATABASE_URL`) the built-in store and the officer runtime
are on whether or not `MUSTER_OFFICERS` is set, so an officer
[declared in the database](#declared-in-the-database-no-restart) runs with no
restart. On a muster where nobody has declared one, the wake loop's roster
refresh (every 15 s) makes **one index probe** and reads nothing more until
one exists; the Attention sweep and the schedule runner run and find nothing;
the chief is offered the `officer_spawn_share` tool and its
[officer tools](chief.md#your-officers); and the Features page
reads Officers **on**. For a GitOps roster set `MUSTER_OFFICERS` (`"[]"`
declares none). The boot log with none declared:

```
officers: ON — MUSTER_OFFICERS declares none; officers declared in the database (`muster officer create`) run with no restart
officers: built-in store ON — admin API at /api/officers (`muster officer`), Attention sweep every 15s, schedules every 30s (UTC cron)
```

With no database the store is off and every `/api/officers/…` route answers
404.

🔴 **A builtin officer's queue is in muster's database.** If that database
was not backed up because nothing in it mattered before, back it up now.

### Declaring an officer in `MUSTER_OFFICERS`

```yaml
- name: MUSTER_OFFICERS
  value: >-
    [{"id": "marketing:example", "backend": "builtin", "max_instances": 1,
      "idle_scale_to_zero_after": "30m"}]
```

On a machine, as in the Compose stack (which forwards `MUSTER_OFFICERS`):

```sh
MUSTER_OFFICERS=[{"id":"marketing:example","backend":"builtin","runtime":"host","host":"laptop"}]
```

`runtime` here is `pod` (the default) or `host`; `auto` is for a
database-declared officer only. Such an officer is listed on the Officers
page read-only, and a database row of the same id does not run beside it.
The type and def it runs on are written with the CLI
([below](#types-and-charters-muster-officer-type-def)).

A builtin officer takes the runtime fields every officer takes (`max_instances`,
`tiers`, `model`, `image`, `repo`, `read_repos`, `connectors`, `llm`, `kube`,
idle and poll intervals, `owner`). It is refused at boot, naming the field,
if it declares `hq_url`, a `MUSTER_OFFICER_TOKEN_<NAME>`, `ship`, `ci_logs` or
`transcript` — those only mean something with an HQ. Its `owner` (default 1)
is the user whose store it is read from.

At boot, one line per officer names its backend, what the backend serves and
the tools each pool is offered, then whether the store defines it:

```
officers: marketing:example backend builtin (officer-backend/v1; serves asks,cost,investigation,tiers,usage); tools officer_brief,…,officer_ask_person
officers: marketing:example: defined in the built-in store and switched on
```

An officer declared here but not defined in the store answers 404 to the wake
loop, which treats it as a configuration fault and keeps its instances at
zero until you define it.

### Types and charters (`muster officer type`, `def`)

A charter is the officer's standing instructions. It lives **only** in
muster's database: write it from a file you keep privately, never commit it
to a repository the deployment publishes. The CLI reads it from a file or
stdin, never argv.

```sh
# the type, its charter (a changed charter bumps charter_version) and its
# starter prompts (required: 3 to 5)
muster officer type put marketing --name "Marketing" --charter-file ./charter.md \
    --starter "What are you drafting this week?" --starter "Which drafts wait for me?" \
    --starter "What did we post recently?"

# the officer: <type>:<area>; the type is the part before the colon
muster officer def put marketing:example                 # enabled, live
muster officer def put marketing:example --mode shadow   # escalations recorded, never notified
muster officer def put marketing:example --enabled=false # switched off
muster officer def put marketing:example --escalate-to 2,3

muster officer type ls          # no charters in the list
muster officer type get marketing
muster officer def ls           # "declared": true once MUSTER_OFFICERS runs it
```

Every call acts as the caller: a personal token (`mst_…`) acts as its owner,
the shared hook token as the operator (on an armed server only). One user
never sees another's types, officers or items (row-level security, and every
statement names the caller as owner).

**Starter prompts are required.** Every officer type carries 3 to 5 of them
(`starter_prompts` in its policy: each one plain line of at most 120
characters): what its empty chat offers its owner to ask ([Chat with
it](#chat-with-it)). Every write that creates or replaces a type's policy
needs them — `muster officer type put` (`--starter`, repeatable, or
`starter_prompts` in `--policy`), `PUT /api/officers/types/{key}`,
`muster officer create` and `POST /api/officers/declared` (`--starter`, or
`policy.starter_prompts`), a replace that sends a `policy`, a team's type form,
the New-officer wizard (each template starts with its own) and the edit form —
and is refused without them, naming `starter_prompts`. A type stored before
they were required keeps running and is drawn without them; its next write
asks for them (the edit form shows the field, empty, to fill).

`PUT` replaces: a flag you leave out takes its default. `delete` is refused
(409) while something still names the row: a type an officer uses, an officer
with items or schedules.

#### Charter changes reach running instances

An instance is one long Claude Code conversation, resumed across
scale-to-zero, and its charter reaches it only through `officer_brief`. So
muster records, per instance, the `charter_version` its last `officer_brief`
answered (`officer_defs.charter_briefed`, migration 0140; written by the same
statement that reads the charter it hands over), and holds the instance to the
type's **current** version:

- `officer_claim` (claim-next and by id) and `officer_complete` are refused
  `409 charter_changed` while the instance's recorded version is older than
  its type's `charter_version`, with `charter_version` (the type's) and
  `briefed_charter_version` (the instance's) in the body. Nothing is claimed
  or completed. The refusal tells it to call `officer_brief`, follow the
  charter it returns, and retry.
- An instance with no record — never briefed, or briefed before 0140 — is
  briefed version 0, so its first claim is refused the same way.
- An item it already holds stays its: `officer_heartbeat` and
  `officer_release` are not gated, and the complete goes through once it has
  read the new charter.
- The record is keyed by the instance's name, so it outlives scale-to-zero
  and a restart: a charter put while it was scaled to zero is refused on its
  first claim after the wake.
- `muster officer type put` with an unchanged charter keeps the version, so it
  does not force a re-brief.

Only the instance's own tools are gated; muster's own completions (the
wall-time cap) are not. An HQ officer is not gated this way: HQ holds its
charters, and the contract gives muster no read of the current
`charter_version` short of a whole brief (`officers.CharterGated`).

#### It proposes changes to its own instructions (`officer_propose_instructions`)

When its owner corrects how it did something, a builtin officer can propose
the fix to its own charter: `officer_propose_instructions{summary, reason,
new_charter}`, or `{summary, reason, patch: [{find, replace}]}` for a small
edit (each `find` must appear exactly once). The officer **proposes**; its
owner **approves**:

- **Only in its owner's chat.** The tool is listed and runs only for a call
  from the officer's chat with its owner (or a manager of its team), where
  the owner corrects it. An instance working the queue reads outside content
  (items, posts, replies), so it is neither listed the tool nor told of it in
  its kickoff, and a call from it is refused; a host officer is not offered
  it at all.
- **The proposal changes nothing.** It is stored on the officer's own type
  (`officer_types.charter_proposal`, migration 0254), one open proposal per
  type. Its `summary` and `reason` must meet the ask contract's line rules
  (one line each, at most 80 and 200 characters, no ids or markup). Any
  argument naming another type is refused, and so is any argument for the
  type's name, policy, capabilities or kpis. Text with a character its owner
  could not see in the before/after (Unicode categories Cf and Co: zero-width
  characters, direction overrides, tag characters, private use) is refused,
  in the text, the summary and the reason. The owner's own Save on the page
  is not held to this rule.
- **The card is on the officer's page**, in Instructions: which officer
  suggested it (by name), the summary, why, what happens with no answer
  (nothing changes), how many officers share these instructions when more
  than one does, and a before/after of the text that muster computes from
  the stored texts. muster recommends nothing: it cannot know the change is
  good. Everything the officer wrote is drawn escaped.
- **Apply** writes the text through the same path as
  `PUT /api/officers/types/{key}`. The version goes up, the old text is kept
  in `charter_history` (the last 10 versions), and the version records that
  its owner approved it (`charter_source = 'proposal'`, `charter_source_by`).
  It is a compare-and-set on the version it was proposed against (never the
  version read at Apply), and on the name and policy it writes back
  unchanged, so a proposal made against an older version is refused.
- **Don't apply** clears it and queues the officer an
  `instructions.declined` item. For an hour after it
  (`officer_types.charter_proposal_declined_at`) the type takes no new
  proposal. Dismissing an expired or outdated one starts no such wait.
- **No answer applies nothing.** A proposal unanswered for 7 days expires:
  Apply refuses it, and the officer may propose again.
- **Revert** ("Version N · changed … · Revert") writes the version before
  as a **new** version (`charter_source = 'revert'`), so the history stays
  linear.

**Charters kept in another repository.** `PUT /api/officers/types/{key}`
(`muster officer type put`) records the SHA-256 of what it sent
(`charter_pushed_sha256`), whether or not the text changed. While the
charter differs from that, the officer's page says the instructions were
changed here and differ from their source, and shows the text to copy. The
card warns about this before Apply. The next push replaces an approved
change unless the source carries it.

### Pod egress to the model

An officer instance's pod is egress-locked: no public address and no DNS,
only muster's connector door, so the operator lets it reach Anthropic — by
name on a cluster that filters by name (a Cilium `toFQDNs` rule), or by
address with `MUSTER_OFFICER_EGRESS_CIDRS` and `MUSTER_OFFICER_EGRESS_DNS` on
one that cannot (flannel with the k3s NetworkPolicy controller). Both, with
what the address form costs (unfiltered DNS is a channel), are in
[officers.md](officers.md#the-instances-network) and
[its section on clusters without FQDN policies](officers.md#on-a-cluster-without-fqdn-policies-muster_officer_egress_).

### Calling a service from a pod officer (`connectors`)

A pod officer is egress-locked, and still calls a service of its owner's —
an internal API with a bearer token — through an
[internal_http connector](connectors.md#internal-http-connectors):
muster-server, not the pod, makes the call, adds the token (the officer
never holds it) and audits each call. Nothing in the pod's network policy
changes; only muster-server needs a route to the service.

1. Declare the connector in muster-server's
   `MUSTER_INTERNAL_HTTP_CONNECTORS`, with its `path_prefix` and, to narrow
   it, `methods` (e.g. `["GET"]` for a read-only officer), and its token in
   `MUSTER_INTERNAL_HTTP_TOKEN_<NAME>`. For several officers on one service,
   declare [one connector per officer](connectors.md#one-service-several-officers),
   each with its own prefix and token.
2. List it in the officer's `connectors` (the wizard's *connectors it may
   ask for*, or `connectors` in `POST /api/officers/declared`). An officer
   reaches **only** the connectors it declares: any other is refused at
   every door, whatever grant exists. The owner must be an admin (an
   internal_http connector is shown to admins' agents only).
3. Each instance asks once (`connector_request`); approve it on the
   Connectors tab. The approval is that instance's, never shared, and
   outlives scale-to-zero. The instance then calls
   `internal_http_request{connector, method, path, query?, body?}`; a method
   or a path outside the connector's is refused before anything is sent.

### Letting it read public repositories (`read_grant: "standing"`)

An officer that answers questions about a product needs its docs and source.
When those are in PUBLIC repositories, a standing read lets every instance
read them from its first turn, with no `github` request for its owner to
approve on each scale-up. The wizard's *Public repositories it reads* is
always one; in `MUSTER_OFFICERS` it is spelled out:

```json
{"id": "marketing:example", "backend": "builtin",
 "read_repos": ["example-org/product"], "read_grant": "standing", "read_at": "release"}
```

muster serves the reads itself, anonymously (no credential), reads only, and
only after GitHub confirms each repository is public. `read_at: "release"`
points the instance at the tag of the muster release the server runs. Pods
only, builtin officers only. The rules in full:
[officers.md](officers.md#a-standing-public-read-read_grant-standing).

### Feeding its queue

```sh
muster officer item enqueue marketing:example --kind release.post --subject v1.2.0 \
    --payload '{"tag":"v1.2.0"}' --priority high
muster officer item ls marketing:example --status open
muster officer item resolve marketing:example 42 --outcome no_action --summary "superseded"
```

From a **mirrored Claude Code session**, `officer_item_enqueue` (its MCP door)
makes the same owner item and records that session as the item's requester,
so the owner's approval or rejection of a draft the officer files for it — and
that draft's send outcome — is pasted into the session
([attention.md](attention.md#officer-items-a-session-enqueues)); the owner's
rejection of such a draft then goes to that session only, and the officer does
not redraft it (unless the session's line is never delivered: then it comes
back to the officer as a `draft.refused` item). `muster officer item enqueue` run inside a mirrored Claude Code
session records that session the same way, by calling `officer_item_enqueue`
through the machine's muster-mirror MCP endpoint; anywhere else (or when the
session cannot be resolved, which it says on stderr) it names no session and
the item wakes none.

What it costs, per UTC day (an estimate at list price for a Claude Code
instance — [officers.md](officers.md#a-builtin-officers-usage-officer_llm_usage)):

```sh
muster officer usage marketing:example --days 7
```

An enqueue that matches a live item (open, claimed or waiting) of the same
kind and subject returns that item (`created: false`). The wake loop starts
an instance for claimable work within its poll interval. `resolve` is refused
(409) while an instance holds the item under a live lease.

### Daily budget and routine batching

Optional fields on a builtin officer's `MUSTER_OFFICERS` entry only (a
database-declared officer has none; on an HQ officer they are refused at
boot, and `daily_budget_usd` is refused on a `"runtime": "host"` officer,
whose spend is not booked and whose windows hold the hook token that
enqueues as the owner):

```json
{"id": "marketing:example", "backend": "builtin", "max_instances": 1,
 "daily_budget_usd": 10,
 "routine_kinds": ["plugin.note", "plugin.snapshot", "plugin.engagement"],
 "routine_wake_at": "09:00"}
```

- **`daily_budget_usd`** (0–1000, 0 = no cap): the cap on what the officer
  spends per UTC day — unless its owner (or a manager of its team) set a
  **daily limit on its page**, which takes precedence until it is cleared
  ([An officer's page](#an-officers-page)); that is also how a
  database-declared officer gets one — measured against its own `officer_llm_usage` rows for the
  day, every pool and instance summed (what `muster officer usage` shows). Once
  the day's spend reaches it, the wake loop stops waking the officer and the
  claim refuses it new work (409 `over_budget`; claim-next skips such items)
  until the next UTC midnight. **Only an item the owner enqueued, whose kind is
  not routine, gets through**: one enqueued through the admin API
  (`muster officer item enqueue`, which also makes a matching live item the
  owner's) or the follow-up of a draft the owner rejected
  (`officer_items.origin = 'owner'`). Items from plugins, schedules and
  muster's own follow-ups wait for the next day. The owner is told once per
  UTC day, on the attention channel, when the cap is reached, and likewise
  when the spend cannot be read (treated as spent for that pass). When the
  limit stored on its page cannot be read, an officer declared with a budget
  is held for that pass (a lower limit may be stored); one declared with none
  is not held, so a limit set on the page of such an officer is not enforced
  for the passes that read fails.
- The cap stops **wakes**; it does not end a turn. An instance holding a claim
  when the cap is reached finishes it, and the spend is only as fresh as the
  usage collector's last push (every 10 minutes), so the day's total can end up
  above the cap.
- **`routine_kinds`** with **`routine_wake_at`** (`"HH:MM"`, UTC; each needs
  the other): an item of a listed kind (matched exactly, never by pattern) is
  enqueued with `not_before` at the next `routine_wake_at`, unless it names a
  `not_before` of its own. It neither wakes the officer nor can be claimed
  before then, and every routine item queued during the day comes due at the
  same minute, so one wake works them all. **A routine kind never bypasses the
  budget**, whoever enqueued it.
- **Rolling back:** an older muster refuses these fields as unknown at boot:
  remove them **before** rolling the image back; rolling forward, deploy the
  image first, then add them.
- Whatever these fields say, the wake loop does not wake an officer for an
  item whose `not_before` is still ahead (`--not-before` included).

### Switching it off

**Pause** on its page (or `muster officer pause`) for a database-declared
officer; for one `MUSTER_OFFICERS` declares, **Pause** on its page too, or
`muster officer def put marketing:example --enabled=false` (the same switch). Either way the wake loop stops its
instances and starts none, whatever its queue holds, until it is switched on
again. Removing it from `MUSTER_OFFICERS` also stops muster running it; its
store rows stay.

### Deleting a retired officer with its history

A plain `DELETE /api/officers/defs/{officer}` (`muster officer def delete`)
refuses an officer that still has items: they are its history. An officer
that is **retired** — switched off, not named by `MUSTER_OFFICERS`, with no
runtime declared in the database — shows **Delete, including its history**
on its page. It says how many past items go with it, asks for its name, and,
because it cannot be undone, needs a recent sign-in ("Confirm it's you"), by
its owner or a manager of its team in their own browser.

It deletes, in one transaction: its items, schedules and people (their
events with them), its per-day bookkeeping (session counts, cap raises,
restart counts, connector blocks, chief hand-offs), the def, and — with
**Also delete its instructions** ticked — its type when no other officer
names it. It keeps, with the officer's id as plain text: its drafts (a sent
one is the record of what went out), read-backs, content sets, spending
(`officer_llm_usage`), pull-request and branch records, host-session
records, its published page, any relay key bound to it, and each person's own
"last looked" marks and chat cards. The full table-by-table list is in
`internal/officers/builtin/history_delete.go`.

It is refused, writing nothing, while `MUSTER_OFFICERS` names the officer
(remove it there and restart first), while it is switched on, and while it
has an open, claimed or waiting item. A personal officer's delete is in
`audit_log` (`officer.delete.history`); a team's, in the team's audit log.

`DELETE /api/officers/defs/{officer}?with_history=true` (`muster officer
def delete <id> --with-history`) answers 403 with `step_up: true` and the
officer's page in `page`: every caller of the admin API is a token, and a
token is never a fresh sign-in.

### The admin API

| method | path | body / query |
|---|---|---|
| GET | `/api/officers/types` | |
| GET / PUT / DELETE | `/api/officers/types/{key}` | PUT `{name, charter, policy}` (`policy.starter_prompts`: 3 to 5 lines, required; `policy.kpis`: optional, 1 to 4 registry metrics) |
| GET | `/api/officers/defs` | |
| PUT / DELETE | `/api/officers/defs/{officer}` | PUT `{enabled?, mode?, escalate_to?}`; DELETE `?with_history=true` is 403, naming the page ([Deleting a retired officer](#deleting-a-retired-officer-with-its-history)) |
| PUT | `/api/officers/defs/{officer}/ask-contract` | `{mode?: "warn" \| "refuse", no_answer_default?: "auto" \| "on" \| "off"}`: the [ask contract](#the-ask-contract)'s mode and the override of when no-answer defaults apply; a field not sent is kept; moving back to `warn` restarts the clean-day count |
| GET / POST | `/api/officers/defs/{officer}/items` | GET `?status=&limit=`; POST `{kind, subject_key, payload?, tier?, priority?, not_before?}` |
| POST | `/api/officers/defs/{officer}/items/{id}/resolve` | `{outcome, summary}`: finishes an item by hand; 409 while an instance holds it, 410 once it is finished. An item **handed back to you** (`escalated`) takes outcome `done` or `no_action` and needs a `summary`, your reason: it heads the item's record with the day, what its officer reported stays on the item, and a question of it still open is withdrawn |
| GET | `/api/officers/defs/{officer}/schedules` | |
| GET | `/api/officers/defs/{officer}/scoreboard` | `?weeks=` (1 to 26, default 8): the progress scoreboard of the KPIs its type's `policy.kpis` declares ([Progress: the scoreboard](#progress-the-scoreboard)); 409 naming `kpis` for a stored policy whose `kpis` are not registry metrics |
| POST | `/api/officers/defs/{officer}/scoreboard/baseline` | no body: re-baseline — per KPI a new baseline row from the next two qualifying weeks after the current one, `{officer, kpis: [{metric, reset, baseline}]}` ([Re-baselining](#progress-the-scoreboard)) |
| GET | `/api/officers/defs/{officer}/usage` | `?days=` (default 30, at most 90): the officer's model spend per UTC day, pool and instance (`officer_llm_usage`), newest first, with `total_cost_usd` and `prices_as_of` |
| PUT / DELETE | `/api/officers/defs/{officer}/schedules/{name}` | PUT `{cron, kind, subject_key, payload?, tier?, priority?, skip_if_live?, enabled?}` |
| GET | `/api/officers/defs/{officer}/contacts` | `?venue=&label=&flag=&handle_prefix=&engaged_since=&engaged_before=&limit=` (newest engaged first; `engaged_since` inclusive and `engaged_before` exclusive, RFC 3339; `limit` at most 100 — page back by passing a page's last `last_engaged` as the next `engaged_before`. ⚠ Two gaps: people whose `last_engaged` equals a page's last one and did not fit on it are skipped by the next page, and people who never engaged (listed last) match no `engaged_before`, so past the first page only another filter reaches them) |
| GET | `/api/officers/defs/{officer}/contacts/{venue}/{handle}` | the person and their newest events |
| PUT | `/api/officers/defs/{officer}/contacts/{venue}/{handle}/flags` | `{dnc?, bot?, hostile?}`: the owner's marks (`dnc: true` records reason `owner`) |
| DELETE | `/api/officers/defs/{officer}/contacts/{venue}/{handle}` | erases the person and their history |

All behind the hook tier (`requireArmedHookToken`); 404 while the store is off.

### A relay key

A scheduled job that triages one officer's inbox without a model — read the
officer's items, its people and the opener templates you approved, decide
what it can, and hand the rest to a second officer — holds an
**officer-relay key** (scope `officer-relay`, [auth.md](auth.md)), not your
full one. The machine requests it, bound to the two officers, and you approve
it on your phone ([auth.md](auth.md#a-narrow-key-approved-on-your-phone)):

```sh
muster token request --scope officer-relay --name zavria-inbox-relay \
    --read-officer inbox:zavria --queue-officer inbox-judge:zavria --wait --save-env ./relay.env
```

| route | answer |
|---|---|
| `GET /api/token-relay/items?status=&limit=` | the read officer's items: `GET /api/officers/defs/{officer}/items`' JSON; `limit` defaults to and is clamped at **100** (a larger one is not an error) |
| `GET /api/token-relay/contacts?venue=&label=&flag=&handle_prefix=&engaged_since=&engaged_before=&limit=` | the read officer's people: `GET …/contacts`' JSON and filters (an item names a `contact_id`; this maps it to a venue and handle) |
| `GET /api/token-relay/contacts/{venue}/{handle}` | one of the read officer's people and their events: the admin route's JSON |
| `GET /api/token-relay/templates` | `{templates}`: the read officer's approved templates of YOUR OWN sets (a team's set for an officer of the same id is not read) exactly as `officer_content_due` lists them, each with `used_today` — how many drafts that set's templates on that venue approved today (UTC), the same count its `max_per_day_per_venue` is checked against |
| `POST /api/token-relay/queue` | `{kind, subject_key, payload?}` → 201 `{id, created: true}`, or 200 `{id, created: false}` for a live item of the same kind and subject |
| `GET /api/token-relay/queue?status=&limit=` | the items **this key** queued for the queue officer — none of that officer's other items (a plugin's, yours, another key's); `limit` clamped at **100** as above |

- 🔴 **The key is its two officers.** They are stored on the key when you
  approve it (different officers, both yours and existing then); no route
  takes an officer id, and a body that names one is refused (400, unknown
  field). Another key — yours or anyone's — reaches only its own pair.
- **It queues `relay.*` items only**: `kind` starts with `relay.` (at most 100
  characters) and never ends in `.pr_fix` (the suffix that marks a
  pull-request fix item), so a key never forges a `plugin.*`, `draft.*` or
  fix item; `subject_key` is 1 to 200 characters; `payload` one JSON object
  of at most 240 KiB (the body at most 256 KiB, the admin enqueue's limit). The item is judgement-tier and normal priority, and it is **not**
  your own item: a spent daily budget holds it back like a plugin's.
- **At most 48 new items per key in any 24 hours** (429 past it, nothing
  queued): the cap bounds what a runaway job can make the queue officer
  spend. A repeat of a live subject creates nothing, but is refused too once
  the cap is reached.
- **A repeat dedupes only on the key's OWN live item** (200, `created:
  false`). A live item of that kind and subject the key did not queue
  (another key's, yours, a plugin's) is **409** and nothing is queued: the
  key never gets an id its queue read would not show.
- **A read is bounded**: at most 100 items, each payload at most 240 KiB, so
  one items or queue answer is at most about 24 MiB of payloads.
- A full-access key, the hook token and every other credential are refused
  these routes (403); the relay key is refused every other route (403).
  Revoking it (Account, Access keys) stops it at once; its queued items stay
  the officer's.
