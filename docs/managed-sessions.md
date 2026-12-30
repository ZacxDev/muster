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
filled in for you, shows the exact prompt, and nothing is on until you press
**Keep it going** and confirm it is you. So an agent can hand you a link to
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
  midnight in your time zone, which the page takes from your browser;
- it is not waiting on you: no prompt on its screen, no open question of its
  own, and no last message the [stall classifier](chief-nudges.md#the-stall-classifier)
  read as asking you something;
- it is not inside a wait the chief chose, and no earlier prompt is still on
  its way;
- its computer is connected and can be typed into.

Then the chief makes one check. What it answers can only narrow this:

- **send** is refused by code when the answer is incomplete, or when three
  prompts in a row brought no progress (below);
- **wait** is held to between 15 minutes and 24 hours, and to 3 days in all on
  one message. With no time given it is your gap;
- an answer muster cannot read, or a failed call, sends nothing. It is tried
  again after 30 minutes, then after 1, 2 and at most 4 hours while it keeps
  failing.

Each prompt is queued through the
[send queue](sending-and-step-up.md#queue-send-when-claude-code-is-idle), which
never types into a question or a half-written message. Just before it is typed,
muster checks again: still on, not paused, the same settings, the same
conversation, still in the same idle stretch, no open question.

**What the session sees** is labelled, then your words exactly:

```
[Saved prompt] Your owner saved the prompt below for this session, and muster sends it when the session is idle. It approves nothing new: whatever needed your owner's approval before still does.

<your prompt>
```

## When it stops by itself

It pauses, says why on the session's page, and puts one notice on your Asks
list:

| why | when |
|---|---|
| no progress | three prompts in a row after which nothing new was shipped or learned. It asks you for a new direction |
| it needs you | the chief read the last message as asking you something, or as something only you can do |
| a usage limit or an error | the session's last turn ended in one |
| waited too long | it has been waiting on the same results for 3 days |
| a different conversation | the window holds another conversation now (for example after `/clear`) |
| closed | its window is gone while its computer is connected |
| signed out | you signed out everywhere, or your password was reset, after you turned it on |
| you cancelled one | you cancelled a saved prompt in the session's queue |

A paused session is an ordinary session again: nudges, the Stalled mark and
notifications work as they do for any other. **Resume** starts the count of
rounds afresh.

These hold a prompt back **without** pausing, and it carries on when they pass:
a question waiting on you, today's limit, a computer that is offline, a usage
limit on the whole computer, a message of yours it has not answered (you may have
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
the last message cut to 4,000 characters, the last few rounds) and an answer of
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
- On a computer whose `muster-mirror` does not report when a status changed,
  nothing is sent.
