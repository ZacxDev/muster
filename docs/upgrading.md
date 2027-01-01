# Upgrading muster

Which muster a server runs is shown at the foot of the sidebar's **More**, for
everyone signed in: "muster 0.413.0", linking to that release's notes. When a
newer release is out, More says how far behind this server is (**7 versions
behind**) with a link to what's new, and a dot on **More** shows it while More
is shut. From 10 versions behind, the line and the dot turn into a warning,
with a warning icon. The count is read from the two version numbers; when they
do not give one (only a patch differs, say), More says **Update available**.
An admin also gets **Update with an agent**.

**Up to date** is shown only when a check succeeded in the last day and found
nothing newer. With the check off, or before its first answer, More shows the
version alone.

## The update check

Every 6 hours, and once about two minutes after it starts, muster-server makes
one plain request to `https://github.com/ZacxDev/muster/releases/latest`.
GitHub answers with a redirect to the newest release that is neither a draft
nor a pre-release, and muster reads the version from it (the redirect is read,
never followed). That is the whole disclosure: no install id, no version, no
header or query of muster's own. GitHub sees that something at this address
asked which release is newest.

It never slows a page down: the answer is kept in memory and every page reads
that copy. A failed request is logged once and tried again 6 hours later.
A pre-release, a malformed answer or anything but a redirect to a release tag
is ignored.

- **On by default.** `MUSTER_UPDATE_CHECK=off` turns it off, and so does
  `DO_NOT_TRACK=1` (any value but `0`/`false`), even beside an explicit `on`.
  In `.env` for Compose; for the Helm chart, in `server.extraEnv`.
- Off, muster still shows its own version; it never says a newer one is out.
- The boot log says which: `update check: ON — …` or
  `update check: OFF (<why>)`. `muster doctor` lists it with the other
  features.
- `MUSTER_UPDATE_CHECK_URL` points it somewhere else (a test stub).

## Updating from muster

**Update with an agent** (an admin's only) opens the Update page. Starting the
update needs a recent sign-in (it asks "Confirm it's you" first). A running
server cannot safely replace itself, so muster asks an agent to do it and to
check the result, in this order:

1. **A Claude Code window on one of your computers.** The page lists your
   connected computers that can start one (muster-mirror with
   `-interactive` and `-agent-spawn`, a current release) and picks the one
   muster runs on when it can tell; otherwise you choose. For a Compose
   install choose the computer muster runs on; for Kubernetes, one where
   `helm` reaches the cluster. The start is a host dispatch like any other:
   it counts against your agent limits and is written to the audit log
   (`chief.dispatch`, with `purpose: update`). The window opens in muster
   and the agent reports back there. A computer that refuses it says so in
   plain words, and nothing is left running. Where a computer can run it as
   Codex you can choose that instead; Codex asks you before most steps of an
   update, so keep muster open to allow them.
2. **Your chief**, when no computer can: muster asks it to start an agent for
   the update; you approve that agent on the card it raises. It may only be
   able to hand you the steps back: an agent it starts on a computer needs a
   repository that computer allows, and a chief in a container cannot reach
   the computer muster runs on. So when no computer can start the agent, the
   page leads with the commands.
3. **The commands**, with a Copy button. They are always on the page, under
   **Or run it yourself** (or **Run it yourself**, first, when no computer
   can start the agent).

**One update at a time, server-wide.** Whichever admin starts it and
whichever way, a second start while one runs is refused, naming the running
one (its release, who started it and when, and how). A start on a computer
holds this until its agent's window is gone; a start the computer never
answered holds it for 5 minutes only, so it can simply be started again; a
request put to the chief holds it for an hour. **Cancel it** on the page lets
go at once (an agent already started is not stopped: close its window). The
runs are kept in the audit log (`muster.update.start`, `.confirm`, `.end`),
beside the host start's own `chief.dispatch` row.

What the agent does depends on how muster was installed (`MUSTER_DEPLOY_MODE`,
which the Compose file sets, or a Kubernetes pod's own environment):

- **Compose (`install.sh`, Linux or macOS):** it first checks muster runs on
  that computer (and stops if not). The installer restarts muster-mirror, so
  it then checks its own window's tmux server runs outside muster-mirror's
  systemd service (it stops and hands you the commands if not), and runs the
  release's installer detached, following its log (`~/muster-upgrade.log`)
  and polling `/health`:
  `nohup sh -c 'curl -fsSL https://github.com/ZacxDev/muster/releases/download/v<X.Y.Z>/install.sh | sh' > ~/muster-upgrade.log 2>&1 &`.
  That updates the stack and that computer's `muster` and `muster-mirror`.
  A tmux server that muster-mirror itself starts (a resume, or an agent
  started where no tmux server ran) is started in a systemd scope of its own
  (`systemd-run --user --scope`) when muster-mirror runs as a systemd user
  service, so restarting muster-mirror never ends its windows.
- **Kubernetes (the Helm chart):** with Helm 3.14 or later,
  `helm upgrade <release> <the release's muster-<X.Y.Z>.tgz> -n <namespace> --reset-then-reuse-values --set image.tag=<X.Y.Z> --set image.digest=`:
  the NEW chart's defaults, then your release's values. Never
  `--reuse-values`: it keeps the old chart's defaults too, so a setting a
  later chart adds is missing. `--set image.digest=` clears a pinned digest,
  which would otherwise keep the old image. With an older Helm, or if you
  keep a values file, use it instead, as
  [kubernetes.md](kubernetes.md#upgrade-and-rollback) does:
  `-f <your values file> --set image.tag=<X.Y.Z> --set image.digest=`.
- **Anything else** (a source checkout, a release archive or package): muster
  cannot tell how it was installed, so it offers only the commands to update
  it the way it was installed ([development.md](development.md),
  [releases.md](releases.md)).

Then it checks: `/health` reports the new version and `muster doctor` passes.
It lists which muster-mirror each of your computers runs, and which still need
the installer run on them (`curl -fsSL <install.sh URL> | MUSTER_JOIN_URL=<your muster's address> sh`);
it does not log in to other computers.

## Older muster-mirrors

muster-mirror says which release it runs when it connects. When some of your
connected computers run an older one than the server, More says so ("2
computers run an older muster-mirror"), and the Update page names them. A
muster-mirror from before it said its release is counted as older.
