# A public demo

A demo muster is one anyone may sign in to: an app store's reviewers, testers,
or you taking screenshots. It runs no real agents. `muster server demo-seed`
fills it with invented content instead, per user: tasks in every status, agents
that are running, failed or waiting to start, a transcript with tool calls, and
every few minutes a question from one of those agents, which reaches the user's
phone as a push like a real one.

It ships in the muster image, so a Kubernetes CronJob runs it with the same
image and the same environment as the server.

## The guard

Every subcommand refuses, before it connects to anything, unless the database
`DATABASE_URL` names ends in `_demo` (as Postgres resolves it, so a `?dbname=`
in the URL counts, not the path). Once connected it checks again that the
server's `current_database()` ends in `_demo`: before any write, and once more
inside `reset`'s own transaction. There is no override flag. `reset` empties
every user's tasks and agents, so a demo always gets its own database, named
for it (for example `muster_demo`).
The chart's bundled Postgres names its database `muster`, so a demo uses
`externalDatabase` ([kubernetes.md](kubernetes.md)).

`demo-seed` never migrates. It refuses, before any write, a database whose
schema is not exactly its own binary's version, naming both versions: the
running server owns the schema, and an image newer than the server's must not
move it under the server. So run the Jobs on **the server's own image tag**,
and move both together.

## The three subcommands

| command | what it does |
|---|---|
| `demo-seed reset` | Empties the demo content: tasks (with their comments and attachments), agents (with their transcripts), questions, pins, recents, the session and send-queue tables, and the record of `notify_owner` pushes. Users, sign-in identities (and GoTrue's own tables), personal tokens, paired phones and push subscriptions stay, so phones stay paired. |
| `demo-seed ensure` | For each enabled person with no demo content, writes their own board: five tasks, four agents (two running, one failed, one waiting to start) and the running agents' transcripts. Each row is written as that person, so row-level security files it under them. The agents hold no token, so nothing outside muster can act as them. Running it again changes nothing. A person it cannot seed is reported and the others are still seeded; the run then exits non-zero. A person counts as seeded while their Docs sweeper agent exists; delete it and the next run restores whatever of the board is missing, without duplicating the rest. Teams and disabled users are skipped. |
| `demo-seed ask` | First runs `ensure`, so a person invited since the last run gets their board. Then, for each person who has a running demo agent and no open question from any agent, asks one invented question (2 or 3 options) as one of those agents; so a person has at most one open demo question. A question expires after 15 minutes, so one left unanswered gives way to a new one on a later run. Then it waits, as each question's agent, until every open demo question is answered or expires (at most 15 minutes): see below. One person's failure is reported, the others are still asked, and the run exits non-zero. It runs `attention_ask` inside its own process, through the same tool dispatch a muster agent's turn uses, so the question lands in Attention and its push goes to the person's phone exactly as a real agent's would. With probability `-notify-chance` (default 0.2) the same agent also sends a `notify_owner` push. |

`ask` builds the server's application from the server's configuration (without
serving anything) and sends each push itself with the server's VAPID keys. So
it needs the server's whole environment, not only `DATABASE_URL`: give its Job
the same variables or secret files the server has.

The phone gets the push at once. A muster page that is already open does not:
`ask` runs in another process, so the server's live update stream never hears
of the question. An open Asks page shows it at its own periodic refresh (at
most a minute) or on reload.

**Answering.** An agent's answered question is normally delivered into the
agent's session, and a demo has no agent gateway to deliver through: on its
own, the Asks page would say "Not delivered: this server has no agent
gateway…". So while a question is open, `ask` keeps its agent waiting for the
answer (`attention_wait`, the same tool a real agent blocks on). The server
waits a few seconds before it delivers an answer, for exactly such a waiter,
so the agent reads it first and the answer is recorded as read: the card says
"Read by the session" and "<agent> read it while waiting for it". A question
answered while the run is still asking other people is read the same way, as
soon as the run starts waiting. This holds
while the `ask` run that watches the question is alive. If that run is killed
before the question is answered or expires, an answer given afterwards shows
the "Not delivered" note; the next `ask` run watches every open demo question
again.

## The settings a demo needs

On, as on any muster with push: the VAPID keys (`MUSTER_VAPID_PUBLIC_KEY`,
`MUSTER_VAPID_PRIVATE_KEY`, `MUSTER_VAPID_SUBJECT`; [push.md](push.md)), and
for the Android app, its settings ([features.md](features.md#android)).

Off, because a public demo must not reach outside the server, store what users
paste, or read what they type:

| setting | value |
|---|---|
| `MUSTER_CONNECTOR_ENCRYPTION_KEY` | unset (no stored credentials or connectors) |
| `MUSTER_PAGES` | unset (off) |
| `MUSTER_PLUGINS` | unset (off) |
| `MUSTER_MIRROR` | unset (off) |
| `MUSTER_SUGGEST` | `off` |
| `MUSTER_CHARTER_SUMMARY` | `off` |
| `MUSTER_FOCUS_INTERVAL` | `0` (focus off) |
| `MUSTER_USAGE_PING` | `off` |
| `MUSTER_AGENT_PROVISIONER`, `MUSTER_AGENT_GATEWAY` | unset (`none`): nothing is ever started |

## A CronJob

Two schedules: reset nightly at a minute no `ask` run starts on (`5 3 * * *`),
and ask every 10 minutes. `ask` runs `ensure` first, so a newly invited user
gets their board on the next `ask` run; `ensure` on its own is for seeding by
hand. An `ask` run lasts until its questions are answered or expire (up to 15
minutes), so with `concurrencyPolicy: Forbid` a schedule that comes round while
one is still running is skipped. Pin both Jobs' image to the server's tag
(above). The image's entrypoint is `/muster server`, so
the arguments start at `demo-seed`. The Job takes the server's own environment;
here the server's variables are in the Secret `muster-demo-env`.

```yaml
apiVersion: batch/v1
kind: CronJob
metadata:
  name: muster-demo-ask
spec:
  schedule: "*/10 * * * *"   # muster-demo-reset: "5 3 * * *"
  concurrencyPolicy: Forbid
  jobTemplate:
    spec:
      backoffLimit: 0
      template:
        spec:
          restartPolicy: Never
          containers:
            - name: demo-seed
              image: ghcr.io/zacxdev/muster:<X.Y.Z>   # exactly the server's tag
              args: ["demo-seed", "ask"]
              # muster-demo-reset: ["demo-seed", "reset"]
              envFrom:
                - secretRef: { name: muster-demo-env }   # the server's environment
```

Each `ask` run's log has the server's boot lines, one line per push
(`push: delivered …` or `push: dropped … : <reason>`), and one line per watched
question when it closes (`question N (user U): answered`).
