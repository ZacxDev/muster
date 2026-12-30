# Managed sessions: keep this session going

Some sessions run in rounds: they watch something, try an idea, ship it, check
it, and then go idle until someone says "keep going". A **managed session** is
one you asked your [chief](chief.md) to keep going. You save a prompt for it
once. When the session goes idle, the chief reads its last message and picks
one of three things:

| the chief picks | what happens |
|---|---|
| **send** | your saved prompt is sent, word for word |
| **wait** | nothing is sent; an experiment is still collecting data, and muster looks again at the time the session named |
| **stop** | nothing is sent; the session is paused and you are told |

The chief never writes or edits what is sent. Managing a session grants no
approval: whatever needs you today still needs you.

It is off by default: [turning it on](#turning-the-feature-on).

## Using it

Open the session, then **⋯ → Keep this session going**. One page holds
everything: the prompt, how long to leave between prompts (2 hours unless you
change it) and how many a day at most (6). **Keep it going** turns it on; muster
asks "Confirm it's you" first unless you signed in recently
([step-up](sending-and-step-up.md#step-up-confirm-its-you)).

From then on:

- the session carries a small **Managed** mark in the sidebar's list;
- its page says where it stands in one line ("Next check in 1 h 20 m",
  "Waiting for results until 18:00", "Paused: no progress in 3 rounds") with
  **Pause** or **Resume** beside it;
- the settings page lists its last rounds: when, whether the prompt was sent,
  and one line on each;
- **All managed sessions**, linked from that page, lists every one.

**Pause** and **Turn off** are one tap and never ask you to confirm. Turning it
on, changing the prompt, the time between prompts or the daily limit, and
**Resume** need a recent sign-in, because each lets muster type into the
session.

### A link with the settings filled in

`/managed-sessions?host=…&session=…&window=…` also takes `prompt`, `gap` (in
minutes) and `daily`. They only fill in the form: the page says that they were
filled in for you, shows the whole prompt, and nothing is on until you press
**Keep it going** and confirm it is you. On a session that is already on, it says
so, and shows what is sent now beside the changes the link proposes. So an agent can hand you a link to
review, and has no way to turn anything on.

## When a prompt is sent

All of these are code. The model is asked only when every one of them holds,
so a session that is not due costs nothing:

- the feature is on, the session is managed and not paused, and your chief is on;
- the session is idle, with nothing running in the background, and has been for
  at least **15 minutes**;
- at least your chosen **gap** has passed since the last prompt muster sent it
  (30 minutes to 7 days);
- fewer than your **daily limit** were sent today (1 to 24), counted from
  midnight in your time zone, which the page takes from your browser. The gap and
  the count belong to the conversation: turning it off and on again resets
  neither;
- it is not waiting on you: no prompt on its screen, no open question of its
  own, and no last message the [stall classifier](chief-nudges.md#the-stall-classifier)
  read as asking you something;
- no usage limit holds it, its own or its whole computer's;
- it is not inside a wait the chief chose, and no earlier prompt is still on
  its way;
- its computer is connected and can be typed into.

Then the chief makes one check. What it answers can only narrow this:

- **send** is refused by code when the answer is incomplete, or when three
  prompts in a row brought no progress (below);
- **wait** is held to between 15 minutes and 24 hours, and to 3 days in all on
  one message. With no time given it is your gap;
- an answer that is not exactly the one muster asked for (words around it, or a
  second one, make it unreadable), a failed call, or a conversation that cannot be
  read sends nothing. It is tried again after 30 minutes, then after an hour. The
  third try in a row that comes to nothing, a prompt that could not be typed
  included, pauses it and tells you.

Each prompt is queued through the
[send queue](sending-and-step-up.md#queue-send-when-claude-code-is-idle), which
never types into a question or a half-written message. Just before it is typed,
muster checks again: still on, not paused, the same settings, the same
conversation, still in the same idle stretch, no open question. What it cannot
read, it waits for.

A saved prompt may not hold characters you cannot see, or ones that change the
order of what you read: muster refuses to save or send it. Emoji and
right-to-left text are fine.

**What the session sees** is labelled, then your words exactly:

```
[Saved prompt] Your owner saved the prompt below for this session, and muster sends it when the session is idle. It approves nothing new: whatever needed your owner's approval before still does.

<your prompt>
```

## When it stops by itself

**A question, a usage limit or an error always stops it, and you are always
told, once.** What happens next differs:

- **A question for you, or a usage limit**, holds it without pausing. Nothing is
  sent while it lasts, and it carries on by itself once you have answered or the
  limit is over. You press nothing and confirm nothing.
  - A question you already know of is not announced again: one on the session's
    screen or an open ask is on your Asks list as it is for any session, and a last
    message read as asking you something is pushed as for any session. Only when
    that did not happen does muster put its own notice there.
  - A limit gets one notice, however many of your sessions it holds. Its end is the
    [send queue's rule](sending-and-step-up.md#a-usage-limit-holds-the-queue): the
    reset time and a minute, or, when the limit names no time, the first answer the
    session gives again.
  - The notice goes away by itself when that is over.
- **Anything in the table below** pauses it, with one notice. It stays paused until
  you press **Resume**, with a recent sign-in.

| why | when |
|---|---|
| no progress | three prompts in a row after which nothing new was shipped or learned. It asks you for a new direction |
| it needs you | the chief read the last message as asking you something, or as something only you can do |
| an error | the session's last turn ended in one |
| it keeps failing | 3 tries in a row came to nothing: the check, or typing the prompt |
| waited too long | it has been waiting on the same results for 3 days |
| a different conversation | the window holds another conversation now (for example after `/clear`) |
| closed | its window is gone while its computer is connected |
| signed out | you signed out everywhere, or your password was reset, after you turned it on |
| you cancelled one | you cancelled a saved prompt in the session's queue |

A paused session is an ordinary session again: nudges, the Stalled mark and
notifications work as they do for any other. **Resume** starts the count of
rounds afresh.

These hold a prompt back too, with nothing to tell you but the line on the page:
a question the session put to your chief, today's limit, a computer that is offline, a message of yours it has not answered (you may have
interrupted it), and a chief that is off or busy. With the chief
off, nothing is sent and the page says so.

## Which conversation it follows

It follows the **conversation**, never the window:

| what happens | what muster does |
|---|---|
| the conversation is compacted | nothing changes: it is the same conversation |
| the window is moved or renumbered | it follows |
| it is closed and resumed with the same conversation | paused as closed if it stayed away for about 3 minutes; **Resume** once it is back |
| `/clear`, or another conversation starts in the window | paused; nothing is typed into the new one. Turn it on again there: the page offers the old prompt |
| its computer goes offline | held until it is back; never paused for that |
| muster restarts | nothing is lost. A prompt being sent is sent once |

## What it works with

- **Claude Code** windows on a computer that takes typing (`-interactive`).
- **opencode** and **Codex** windows where that computer sends to them
  (`-opencode-send`, `-codex-send`; [mirroring.md](mirroring.md#sending-to-opencode)).
  Where it does not, the page says why and offers nothing to turn on.
- An agent the chief started **in a window on one of your machines** is such a
  window too. Agents in containers are not covered.
- Never the chief, an officer, a plain terminal, or a team's session.

## Instead of nudges

While it is managed and not paused, a session is judged by this feature and not
by the [stall nudges](chief-nudges.md) or a session minder. With
[session state](features.md#session-state) on, its ordinary stop between rounds
is neither pushed nor marked **Stalled**. A stop that needs you (a prompt on its
screen, or a last message read as asking you something) is pushed as for any
session. Where the stall classifier does not run (`MUSTER_CHIEF_NUDGES` unset)
or its call failed, muster cannot tell the two apart and pushes the stop, as it
does for every session.

## Who can do what

- Only you, signed in in your browser, can turn it on or change it. No agent,
  session, chief, plugin, phone credential or machine token has a route or a
  tool for it.
- The session's words are untrusted. They reach the chief redacted, fenced as
  data, in a check with no tools
  ([a check cannot call tools](chief-nudges.md#a-check-cannot-call-tools)). The
  most they can bring about is a wait, a stop, or a prompt the limits above
  already allowed.
- The saved prompt never counts as your own words to the session, so a nudge
  can never quote it as approval.
- Every change and every round has an audit row, which carries no session text
  and not the prompt.

## What a round costs

**One check on your chief per round**, and none while the session is not due.
It is one call with a prompt of about 1,000 to 3,000 tokens (your saved prompt,
the last message, of which a long one loses its middle and keeps its first 1,000
and last 3,000 characters, the last few rounds) and an answer of
under 100, plus whatever the chief's own runtime adds to start a fresh
conversation. At 6 prompts a day that is 6 checks, plus one for each wait.
The [Usage page](usage.md) counts them with the chief's other checks
(`nudge_check`). The round's real cost is the session's own work, on its own
account.

## Turning the feature on

| variable | what it does |
|---|---|
| `MUSTER_MANAGED_SESSIONS` | `1` turns it on. Off by default, and off changes nothing. Needs a database, mirroring and a chief. |

The chief must be one muster can ask for a check: one on Claude Code or a gateway
in a container. A chief that runs [on one of your
machines](chief.md#on-one-of-your-machines) cannot make one, and the session's
page then says that nothing is sent.

A `claude-code` chief needs the image its checks need
([rolling out](chief-nudges.md#rolling-out)). Turning it off stops everything at
the next restart: a prompt still queued is not sent. The saved settings are kept.

## Limits

- One replica, as for the send queue and the mirror.
- The "progress" answer is the chief's reading of the last message, beside two
  facts muster gives it: the pull requests the session opened or pushed to
  since the last prompt, and whether its focus changed. It can be wrong in both
  directions; the daily limit is what bounds a session that talks well and does
  little.
- A chief that is busy, or whose every place is held by your own chats with it, is
  asked again each minute. The page says so; you are not sent a notice.
- On a computer whose `muster-mirror` does not report when a status changed,
  nothing is sent.
