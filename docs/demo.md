# A public demo

A demo muster is one anyone may sign in to: an app store's reviewers, testers,
or you taking screenshots. It runs no real agents. `muster server demo-seed`
fills it with invented content instead, per user: tasks in every status, agents
that are running, failed or waiting to start, a transcript with tool calls, and
every few minutes a question from one of those agents, which reaches the user's
phone as a push like a real one.

It ships in the muster image, so a Kubernetes CronJob runs it with the same
image and the same `DATABASE_URL` as the server.

## The guard

Every subcommand refuses, before it connects to anything, unless both hold:

- the database `DATABASE_URL` names ends in `_demo` (as Postgres resolves it,
  so a `?dbname=` in the URL counts, not the path);
- `MUSTER_DEMO_SEED_KEY` is set, at least 16 characters.

There is no override flag. `reset` empties every user's tasks and agents, so a
demo always gets its own database, named for it (for example `muster_demo`).
The chart's bundled Postgres names its database `muster`, so a demo uses
`externalDatabase` ([kubernetes.md](kubernetes.md)).

The seed key is a secret. Each seeded agent's token is derived from it, so
anyone holding it can act as every seeded agent. Tokens are never printed.

## The three subcommands

| command | what it does |
|---|---|
| `demo-seed reset` | Empties the demo content: tasks (with their comments and attachments), agents (with their transcripts and tokens), questions, pins, recents, the session and send-queue tables, and the record of `notify_owner` pushes. Users, sign-in identities (and GoTrue's own tables), personal tokens, paired phones and push subscriptions stay, so phones stay paired. |
| `demo-seed ensure` | For each enabled person with no demo content, writes their own board: five tasks, four agents (two running, one failed, one waiting to start) and the running agents' transcripts. Each row is written as that person, so row-level security files it under them. Running it again changes nothing. A person counts as seeded while their Docs sweeper agent exists; delete it and the next run restores whatever of the board is missing, without duplicating the rest. Teams and disabled users are skipped. |
| `demo-seed ask -server <url>` | For each person who has a running demo agent and no open question from any agent, asks one invented question (2 or 3 options) as one of those agents, through the server's own `POST /mcp` (`attention_ask`), exactly as a real agent would: it lands in Attention and on their phone. With probability `-notify-chance` (default 0.2) the same agent also sends a `notify_owner` push. |

Answering a demo question works as usual. The answer stays queued for the agent,
because a demo agent has no runtime to deliver it to, and the next `ask` run
then asks something new.

## The settings a demo needs

`ask` calls the agent door, `POST /mcp`, which muster serves only with the
connector store on: `MUSTER_CONNECTOR_ENCRYPTION_KEY`,
`MUSTER_AGENT_CONNECT_URL` and `MUSTER_CONNECT_PORT`
([configuration.md](configuration.md#muster-server-optional-features)).
Without them, `reset` and `ensure` still work, and `ask` fails with
`HTTP 503 … no connector store`. With them, users can also store their own
credentials and connectors on the demo, so tell testers not to enter real ones.

Keep everything else that reaches outside the server, or reads what users type,
off:

| setting | value |
|---|---|
| `MUSTER_PAGES` | unset (off) |
| `MUSTER_PLUGINS` | unset (off) |
| `MUSTER_MIRROR` | unset (off) |
| `MUSTER_SUGGEST` | `off` |
| `MUSTER_CHARTER_SUMMARY` | `off` |
| `MUSTER_FOCUS_INTERVAL` | `0` (focus off) |
| `MUSTER_USAGE_PING` | `off` |
| `MUSTER_AGENT_PROVISIONER`, `MUSTER_AGENT_GATEWAY` | unset (`none`): nothing is ever started |

Push needs the VAPID keys, as on any muster ([push.md](push.md)).

## A CronJob

Three schedules: reset nightly, ensure hourly (new sign-ups get a board within
the hour), ask every 10 minutes. The image's entrypoint is `/muster server`, so
the arguments start at `demo-seed`. `-server` is the Service's main port, inside
the cluster.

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
              args: ["demo-seed", "ask", "-server", "http://muster:8105"]
              # reset: ["demo-seed", "reset"]; ensure: ["demo-seed", "ensure"]
              env:
                - name: DATABASE_URL
                  valueFrom:
                    secretKeyRef: { name: muster-demo-db, key: DATABASE_URL }
                - name: MUSTER_DEMO_SEED_KEY
                  valueFrom:
                    secretKeyRef: { name: muster-demo-seed, key: MUSTER_DEMO_SEED_KEY }
```

Make the key once: `openssl rand -hex 32`. Changing it later strands the
seeded agents' tokens until the next `reset` and `ensure`; `ask` reports
`invalid agent token` for each user meanwhile.
