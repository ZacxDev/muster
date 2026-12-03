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

Every subcommand refuses, before it connects to anything, unless both hold:

- the database `DATABASE_URL` names ends in `_demo` (as Postgres resolves it,
  so a `?dbname=` in the URL counts, not the path);
- `MUSTER_DEMO_SEED_KEY` is set, at least 16 characters.

There is no override flag. `reset` empties every user's tasks and agents, so a
demo always gets its own database, named for it (for example `muster_demo`).
The chart's bundled Postgres names its database `muster`, so a demo uses
`externalDatabase` ([kubernetes.md](kubernetes.md)). Nothing is derived from
the key: it is the deliberate second half of the opt-in.

## The three subcommands

| command | what it does |
|---|---|
| `demo-seed reset` | Empties the demo content: tasks (with their comments and attachments), agents (with their transcripts), questions, pins, recents, the session and send-queue tables, and the record of `notify_owner` pushes. Users, sign-in identities (and GoTrue's own tables), personal tokens, paired phones and push subscriptions stay, so phones stay paired. |
| `demo-seed ensure` | For each enabled person with no demo content, writes their own board: five tasks, four agents (two running, one failed, one waiting to start) and the running agents' transcripts. Each row is written as that person, so row-level security files it under them. The agents hold no token, so nothing outside muster can act as them. Running it again changes nothing. A person counts as seeded while their Docs sweeper agent exists; delete it and the next run restores whatever of the board is missing, without duplicating the rest. Teams and disabled users are skipped. |
| `demo-seed ask` | For each person who has a running demo agent and no open question from any agent, asks one invented question (2 or 3 options) as one of those agents. It runs `attention_ask` inside its own process, through the same tool dispatch a muster agent's turn uses, so the question lands in Attention and its push goes to the person's phone exactly as a real agent's would. With probability `-notify-chance` (default 0.2) the same agent also sends a `notify_owner` push. |

`ask` builds the server's application from the server's configuration (without
serving anything) and sends each push itself with the server's VAPID keys. So
it needs the server's whole environment, not only `DATABASE_URL`: give its Job
the same variables or secret files the server has.

The phone gets the push at once. A muster page that is already open does not:
`ask` runs in another process, so the server's live update stream never hears
of the question. An open Asks page shows it at its own periodic refresh (at
most a minute) or on reload.

Answering a demo question works as usual. The answer stays queued for the agent,
because a demo agent has no runtime to deliver it to, and the next `ask` run
then asks something new.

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

Three schedules: reset nightly, ensure hourly (new sign-ups get a board within
the hour), ask every 10 minutes. The image's entrypoint is `/muster server`, so
the arguments start at `demo-seed`. The Job takes the server's own environment;
here the server's variables are in the Secret `muster-demo-env`.

```yaml
apiVersion: batch/v1
kind: CronJob
metadata:
  name: muster-demo-ask
spec:
  schedule: "*/10 * * * *"   # demo-seed-reset: "0 3 * * *"; demo-seed-ensure: "15 * * * *"
  concurrencyPolicy: Forbid
  jobTemplate:
    spec:
      backoffLimit: 0
      template:
        spec:
          restartPolicy: Never
          containers:
            - name: demo-seed
              image: ghcr.io/zacxdev/muster:<X.Y.Z>   # the server's own version
              args: ["demo-seed", "ask"]
              # reset: ["demo-seed", "reset"]; ensure: ["demo-seed", "ensure"]
              envFrom:
                - secretRef: { name: muster-demo-env }   # the server's environment
              env:
                - name: MUSTER_DEMO_SEED_KEY
                  valueFrom:
                    secretKeyRef: { name: muster-demo-seed, key: MUSTER_DEMO_SEED_KEY }
```

Make the key once: `openssl rand -hex 32`. Each `ask` run's log has one line
per push (`push: delivered …` or `push: dropped … : <reason>`).
