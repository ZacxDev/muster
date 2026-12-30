# How muster works

Six pictures for someone new to muster. Each one shows a single idea; the page
linked under it has the details.

- [The whole picture](#the-whole-picture)
- [Asks: an agent needs you](#asks-an-agent-needs-you)
- [The chief: work finds the right session](#the-chief-work-finds-the-right-session)
- [Officers: a standing job](#officers-a-standing-job)
- [Tasks: the to-do list](#tasks-the-to-do-list)
- [Pages: something to look at](#pages-something-to-look-at)

**What you have from the start:** your sessions, the Asks page and tasks.
**What is optional:** the chief, sending work to sessions, officers and pages
each need setting up, and so does letting a session ask you questions (once on
each machine). [features.md](features.md) says what each one needs and how to
turn it on.

## The whole picture

muster puts you, your agents and what passes between them in one place, on your
phone or your computer.

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="img/how/overview-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="img/how/overview-light.svg">
  <img src="img/how/overview-light.svg" width="480" alt="You, on your phone or computer, are at the top. Below you are three things. The chief: you talk to it, and it finds the right session for the work. Asks: questions waiting for your answer, which goes back to the agent that asked. Pages: results from your agents to look at and share. Below those are your agents: sessions, which are Claude Code, Codex and others on your machines, and officers, which each have one standing job and wake to do it. At the bottom are tasks, the shared to-do list your agents work from and add to.">
</picture>
</p>

- A **session** is a coding agent running on one of your machines. You can open
  any of them and talk to it directly.
- The **chief** (optional) knows what every session is on, so you do not have to.
- **Officers** (optional) are agents with one standing job each.
- **Asks**, **pages** (optional) and **tasks** are what passes between you and
  them: questions, results and work to do. You can add tasks yourself, too.

**For example:** on the train you see that one session has a question, answer it,
and open the page another one made with last week's sign-up numbers.

More: [overview.md](overview.md), and every word explained in the
[glossary](glossary.md).

## Asks: an agent needs you

When an agent cannot go on without you, its question comes to your phone, and
your answer goes back to the same session.

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="img/how/asks-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="img/how/asks-light.svg">
  <img src="img/how/asks-light.svg" width="480" alt="Two columns, a session and you. 1: the session gets stuck and asks you. 2: the question reaches you, here “Merge now?” with the buttons “Merge it” and “Wait for me”. Meanwhile the session waits for you. 3: you tap an answer. 4: the same session reads your answer and carries on.">
</picture>
</p>

1. The session needs a decision, so it asks instead of guessing or stopping.
2. You get a notification with the question. It also waits on the **Asks** page.
3. Tap one of the answers, or write your own.
4. The same session reads it and carries on where it was.

A question does not wait forever: an agent's own question closes after a day
unless the agent chose another time.

**For example:** a session has finished a fix and asks "Merge now?". You tap
**Merge it** while making coffee, and it merges.

Letting sessions ask needs a [one-time setup on each
machine](features.md#agent-ask-tool), and notifications need
[push](features.md#push). More: [attention.md](attention.md).

## The chief: work finds the right session

The chief is one agent you can talk to about all the others, and it passes work
to the session already on it.

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="img/how/chief-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="img/how/chief-light.svg">
  <img src="img/how/chief-light.svg" width="480" alt="You hand the chief work, or a task arrives. Either way the chief looks at what each session is on, here the sign-in page, billing emails and release notes. When one clearly fits, that session gets the work. When none does, or the chief is unsure, you decide.">
</picture>
</p>

1. You tell the chief what you want, or a task arrives from a tracker you have
   connected.
2. The chief looks at what each of your open sessions is working on.
3. If one is clearly on that work, the chief sends it there.
4. If none is, or it is not sure, it does not guess: it asks you.

If a task names its session exactly, for instance by a branch that session made,
muster sends it straight there without the chief. If the chief picks the wrong
session for a task, that session can hand it back, and the task comes to you. A
chief that runs on Codex asks for your tap before it sends anything.

**For example:** a new task says "the receipt email has the wrong total". One
session has been on billing emails all morning, so the chief sends it there, and
the task's page says why.

The chief is **optional**, and sending work to sessions is a [separate
switch](features.md#session-routing); tasks from a tracker need [task
routing](features.md#task-routing) too. More: [chief.md](chief.md),
[how the chief chooses](plugins.md#when-the-chief-judges), and
[what to ask it](chief-cookbook.md).

## Officers: a standing job

An officer is an agent with one job that never ends: it wakes when there is
something to do and sleeps when there is not.

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="img/how/officers-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="img/how/officers-light.svg">
  <img src="img/how/officers-light.svg" width="480" alt="A loop of four steps. 1: there is something for the officer to do, because of a schedule, because you pressed Run now, or because a message arrived. 2: the officer wakes and does the work. 3: it asks you first; nothing is posted or sent until you say yes. 4: it goes to sleep until there is more to do, and next time it starts again at 1.">
</picture>
</p>

1. Work reaches it: its schedule comes round, you press **Run now**, or a message
   arrives from something you connected.
2. The officer wakes and does the work.
3. Before it posts or sends anything, you see the exact words and approve them.
   It can also ask you a question along the way; your answer wakes it again.
4. With nothing left to do, it goes to sleep.

Not every run has something to approve; a quiet one just ends. You can also give
some posts a [standing approval](plugins.md#approved-content-sets), which is off
until you set it up. An officer can share a [page](#pages-something-to-look-at)
as any agent can.

**For example:** every Monday morning an officer reads the week's changes and
drafts a short update. You read it on your phone, tap **Approve**, and it is
posted.

Officers are **optional** and need [some setup](features.md#officers). A new one
can start as a trial run, which sends nothing. More:
[officers-builtin.md](officers-builtin.md).

## Tasks: the to-do list

Tasks are the to-do list you share with your agents, and closing one is your
call.

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="img/how/tasks-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="img/how/tasks-light.svg">
  <img src="img/how/tasks-light.svg" width="480" alt="A task moves through four stages. Open: written down, not started. An agent picks it up and it is in progress: someone is on it. The agent has finished and it is ready for review: you are told, and look. You say it is done and it is complete: you looked, and you agree. If the work is not right yet, it goes from ready for review back to in progress.">
</picture>
</p>

1. **Open:** you, an agent or a connected tracker wrote it down.
2. **In progress:** an agent has started on it. You can move it yourself, too.
3. **Ready for review:** the agent says it has finished, and you get a
   notification if you have those on.
4. **Complete:** you looked and you agree. An agent muster starts cannot take
   this last step on its own task; a script you give your own key to can.

If the work is not right, move the task back and say why in a comment.

**For example:** you write "Add a dark mode to the settings page". An agent picks
it up, and an hour later the task is ready for review. You try it, and mark it
complete.

More: [tasks.md](tasks.md).

## Pages: something to look at

An agent can make a small web page for you: a result to look at, or a form to
fill in.

<p align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="img/how/pages-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="img/how/pages-light.svg">
  <img src="img/how/pages-light.svg" width="480" alt="1: an agent makes a page, to show or ask something. 2: the page is private at first, and only you can open it. 3: it is shared, one of two ways: you share it with one tap, or the agent shares it and you are told. 4: it is open to others, and anyone with the link can look. 5: the answers people give come back to the agent that made it.">
</picture>
</p>

1. An agent makes a page, and you get a notification.
2. At first only you can open it.
3. It is shared in one of two ways: you tap **Share**, or the agent shares it.
4. Anyone with the link can open it, without an account, until you turn the link
   off.
5. If the page asks something, people's answers go back to the agent that made
   it, and you are told.

**An agent's share does not wait for you unless you want it to.** As muster comes,
a link an agent shares works at once and you are told. To approve each one first,
turn off **Let my agents share pages without asking** on your Account page. Some
always ask, such as an opencode or Codex session making a new link
([all the cases](pages.md#when-an-agent-shares)).

**For example:** an agent makes a page with three logo ideas and a vote. You share
it with your friends, they pick one, and the agent carries on with the winner.

Pages are **optional** and need [turning on](features.md#pages). More:
[pages.md](pages.md).

---

The pictures are drawn by `scripts/gen-how-diagrams.py`: change them there, not
by hand.
