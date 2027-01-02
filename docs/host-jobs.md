# Scheduled host jobs

A **scheduled host job** is a fixed command one of your mirrored machines runs
on a cron, whose output becomes a version of a muster page. A report that
needs that machine's own access (its SSH keys, a browser profile, a local
database) runs where that access is, and you read the result on a page, with
its run history and an Attention item when a run fails.

A job is not an officer: no agent runs, nothing reasons about the output, and
declaring jobs does not make the machine an officer host or change how its
mirror door's owner-authority tools behave ([below](#what-declaring-jobs-does-not-change)).

- [Declaring a job](#declaring-a-job)
- [How a run goes](#how-a-run-goes)
- [The page](#the-page)
- [When a run fails](#when-a-run-fails)
- [What a job tells muster: its reason, waiting on setup, failing on purpose](#what-a-job-tells-muster-its-reason-waiting-on-setup-failing-on-purpose)
- [Reading and running jobs (`muster job`)](#reading-and-running-jobs-muster-job)
- [What muster can and cannot make a host do](#what-muster-can-and-cannot-make-a-host-do)
- [What declaring jobs does not change](#what-declaring-jobs-does-not-change)
- [Limits](#limits)

## Declaring a job

Jobs are declared **on the host**, in muster-mirror's jobs file, and nowhere
else: `-jobs-file`, or `MUSTER_MIRROR_JOBS_FILE`
([configuration.md](configuration.md)). muster has no verb that adds or
changes one.

```json
{
  "jobs": [
    {
      "name": "smoke",
      "command": ["/usr/bin/date", "-u"],
      "cron": "0 14 * * *",
      "timeoutSeconds": 60
    },
    {
      "name": "disk-report",
      "command": ["/bin/sh", "-c", "df -h / | sed 's/^/    /'"],
      "cron": "*/30 * * * *",
      "title": "Disk on this machine",
      "output": "markdown",
      "dir": "/tmp"
    }
  ]
}
```

| field | required | meaning |
|---|---|---|
| `name` | yes | lowercase letters, digits and `-` (at most 63); unique on the host |
| `command` | yes | the argv, run as given with **no shell**; its program is an **absolute path** (the service's `PATH` is not your shell's). A job that wants a shell declares `["/bin/sh", "-c", "…"]` itself |
| `cron` | yes | five fields, minute hour day-of-month month day-of-week, **UTC**: the grammar of officer schedules ([officers-builtin.md](officers-builtin.md)). No names, no `@daily` |
| `timeoutSeconds` | no | 1–21600, default 600. At the limit the host kills the command's whole process group |
| `output` | no | `markdown` (default): stdout is one markdown block. `blocks`: stdout is a JSON list of page blocks, as the page tools take ([pages.md](pages.md)) |
| `title` | no | the page's title (default: the job's name) |
| `dir` | no | the working directory, absolute (default: the home directory; when `HOME` names no directory, muster-mirror's own working directory) |
| `expectFailure` | no | `true` for a job that fails **on purpose** (a test job): its failed runs are recorded as `failed` and raise no Attention item and no push ([below](#failing-on-purpose-expectfailure)). Default `false`. 🔴 A muster-mirror older than this field **refuses the whole file** when it names it (the file is read strictly): add it only together with a muster-mirror that knows it |

The file is read **once, at start**, and validated whole: one bad entry and no
job of that file is declared. The reason is logged, and sent to muster, which
shows it in `muster job list` and keeps the jobs the host declared before —
so their next fire is refused by the host and reaches your Attention, rather
than going quiet. Check a file before restarting with
`muster-mirror -list -jobs -jobs-file <path>`, which prints one line per job
and dials nothing.

Changing a job is an edit of the file and a restart of muster-mirror. A job
removed from the file stops being fired; its run history stays.

## How a run goes

**muster fires the cron**, not the host: one scheduler on the server, the
officer schedules' compare-and-set, so a due time is never fired twice, and a
fire while the host is **offline** is a run of its own with an Attention item
— a missed run is seen, not silent. (Like the rest of the mirror, this needs
muster to run as ONE replica: a host is connected to one process, and a
replica not holding that connection would see it offline.) Missed fires
(muster itself down) collapse to one, as officer schedules' do.

1. At a due time muster records a run and sends the host a `job-run` over the
   mirror tunnel naming the job and the run — nothing else
   ([below](#what-muster-can-and-cannot-make-a-host-do)).
2. The host looks the name up in its own file and runs that entry's argv,
   with no stdin, capturing stdout (at most 512 KiB) and the last 2 KiB of
   stderr. **Its environment** is muster-mirror's own — `HOME`, `PATH`,
   `SSH_AUTH_SOCK` and every other variable the service has — **minus every
   variable whose name starts `MUSTER_`** (the daemon's token file, URL and
   switches are not the job's). A job needing a tool the service's `PATH`
   does not reach names it by absolute path, or sets it up in a wrapper
   script.
3. When it ends — exit, timeout — the host sends a `job-result` on whichever
   connection is up then, so a run that outlives a reconnect still reports
   (a result that finds no connection is kept for the next one).
4. muster writes the page when the output changed, records the run, and
   raises an Attention item when it failed ([below](#when-a-run-fails)).

A **paused** job is not fired ([Pausing a job](#pausing-a-job)).

**One run at a time.** A fire while the job's previous run is still going is
**skipped** and recorded as such (status `skipped`), never stacked. The
database holds the rule (one running run per job), and the host refuses a
second start of a job still running as well.

A run whose result never arrives — the host died mid-run, the result was lost
— is called **lost** once its timeout plus five minutes has passed, with an
Attention item.

## The page

Every job writes **its own page**: one of your pages, which muster makes, as
the host, on the job's first successful output and reuses after. A jobs file
names no page. If the job's page is deleted, the next run makes another.

**The page never fills.** A page keeps at most 100 versions
([pages.md](pages.md)), but a job's page is a *rolling* one, which keeps 1000:
when a new version
would be the 1001st, muster drops the job page's **oldest version that nothing
references** first, so the page keeps its newest 1000 and its id and share
links never change. A version is never dropped while it is referenced: the
**current** version (the one your view and every live share link show) and
any version a **response** was sent at are kept. If every older version is one
of those, the run fails with the page's own "too many versions" reason, as any
other page's would. Every other page keeps the plain cap. A dropped version
that showed one of the page's [images or video](pages.md#assets)
takes only its use of it: the file stays the page's (listed, and served to any
kept version that shows it) until you delete it, which is allowed once no
kept version shows it, or until the page is deleted.

A new version is written **only when the output changed**: when the blocks and
the title are the same as the page's current version, the run is `ok` and no
version is written (`page_version` is empty in its run). Rolling the page back
to an older version makes the next run compare against that one.

With `output: "blocks"` the output is validated exactly as a page tool's
blocks are; output that is not a valid page **fails the run** (status
`invalid`) with an Attention item, and the page is not touched. The same goes
for markdown larger than one markdown block holds (64 KiB).

Shareable pages must be on (`MUSTER_PAGES=1`, [pages.md](pages.md)); without
them every run fails with that reason.

**Team hosts.** A team host's jobs are **refused**: muster records none of
them and logs why. A job's page is a personal one; a team's page (readable by
its members) records the person whose agent made it, and a job has no such
person. Declare the job on a personal host.

## When a run fails

Each failed run raises **one** Attention item, a notice from muster labelled
`job <name> on <host>`, recorded on the run so it is never raised twice.

A run that **finished** badly — a non-zero exit, a timeout, an output that is
not a valid page, a page muster could not write, or a run [waiting on
setup](#waiting-on-setup-exit-75) — says what happened in three parts, in plain
words:

1. **The headline**: the job's own reason when its stderr has one
   ([below](#its-reason-the-muster-reason-line)), else what happened:

   | what happened | the headline |
   |---|---|
   | non-zero exit | `It stopped with an error (status <n>).` |
   | timeout | `It ran longer than its <timeout> time limit, so it was stopped.` |
   | output is not a valid page | `It ran, but what it produced is not a valid page, so the page was not changed: <why>.` |
   | stdout over 512 KiB, page not writable | `It failed: <why>.` |
   | exit 75 | `Waiting on setup: <its reason>` (with no reason: `Waiting on setup: something it needs is not ready yet`) |

2. **The summary**, one line each: `What it is` (the job's title), `Computer`
   (the host), `How it started` (`On its schedule` or `By hand`), `How long it
   ran`, `Exit status` (a failed or waiting run's non-zero status), `Last
   worked` (`3 hours ago`, or `never`), `This is` (a failure's place in a
   streak: `its first run`, `the first failure after 12 good runs`, `the 3rd
   failure in a row` — skipped and waiting runs are passed over), and `Next
   run` (`in 23 hours`; `Paused: it will not run on its schedule until you
   resume it.` for a [paused](#pausing-a-job) job).

3. **Details**: `Details — the end of its error output:` and up to 2 KiB of
   its stderr as the host sent it, or `Details: it printed no error output.`
   A job stopped at its time limit can end with a line its shell added, such as
   `Killed: 9 sleep 30`: it names the command that was running, so it is kept.

On the item's card (the Asks page, the item's own page, and every other list
that draws Attention cards: a session's, an officer's, the morning report) the
card is drawn **in place of** the stored text — the headline once, then the
summary **as it is now** (its next run and last success move), the error output is
folded under **Details** (the raw stderr is nowhere else on the card), and
three buttons follow:

- **Run again**: runs the job now, as `muster job run` does (a run by hand).
- **Pause this job** / **Resume** ([below](#pausing-a-job); also on the
  Account page, which does not depend on the item).
- **Open the last good output**: the version of the job's page its newest
  successful run wrote, when there is one.

The buttons act on the job the item was raised for, as its owner, from
muster's own pages only (a session and the same-origin check, as every other
card button).

A run that did **not** run keeps its one-line item:

| what happened | the item |
|---|---|
| host offline at fire time | `Job <name> on <host> did not run at <YYYY-MM-DD HH:MM UTC>: <host> was not connected to muster.` — **one** item for consecutive offline fires of the job (each run records it), withdrawn when the host connects again or a run succeeds |
| the host refused the run | `Job <name> on <host> did not run: <host> refused it (<why>).` |
| no result came back | `Job <name> on <host> was sent at <time>, and muster never got its result back (it was due within <timeout>). Check muster-mirror's log on <host>.` |

Its card draws the same summary and buttons.

**A run that succeeds raises nothing, and withdraws the job's open items**:
every item a run of that job raised since its previous success (its failures,
its waiting item, its offline item) is withdrawn, so a fixed job stops sitting
in Attention. A skipped run raises nothing. Withdrawing a paused job's item
does not resume it, and does not strand it: it is still listed, paused, with
**Resume** under **Account → Scheduled jobs** ([Pausing a
job](#pausing-a-job)).

If muster cannot **record** a host's jobs message (the database refuses it),
the jobs as last recorded stand, `muster job list` shows the reason as the
host's `jobs_error`, and one item labelled `jobs on <host>` says so; it is
withdrawn when a later connection's jobs are recorded. A new page
version sends no notification either: the item for a failure is the push
(Attention's own, [attention.md](attention.md)).

### Pausing a job

Pause and Resume are in three places, and none depends on the others:

- **Account → Scheduled jobs**: every job your machines declare, its machine,
  its next run (or `Paused: it will not run on its schedule until you resume
  it.`), and **Pause this job** or **Resume**. This is the place to resume a
  job whose item is gone — withdrawn by a later success, or dismissed.
- **A job's item**: the same two buttons, while the item is there.
- **`muster job pause <name>`** / **`muster job resume <name>`** (`--host` when
  the name is declared on several hosts).

Each acts on your own jobs only; the two pages' buttons are muster's own (a
session and the same-origin check).

**Pause** stops muster's scheduler firing the job: its due
times pass with no run (not even an `offline` one), and `muster job list`
shows it as `Paused` (`paused: true`). A paused job still runs **by hand**
(Run again, `muster job run`). **Resume** starts its schedule again from the
time you resume it: its next fire is the cron's next time after that, so a job
paused over its due time does not fire at once when resumed. Pausing is
muster's, not the host's: a host's jobs message never changes it, and the jobs
file has no field for it.

## What a job tells muster: its reason, waiting on setup, failing on purpose

A job's command can say three more things, each by an ordinary means its own
script controls.

### Its reason: the `muster-reason:` line

A line of the command's **stderr** that starts with `muster-reason: ` (with the
space) is the job's own reason, and becomes the headline of its item:

```sh
echo "muster-reason: the office VPN is down, so the backup could not reach the NAS" >&2
exit 1
```

- The **last** such line wins (a script may say a first guess, then a better
  one).
- Its text is trimmed, made one line (control characters dropped, whitespace
  collapsed) and cut to 200 characters (with `…`). It is plain text: drawn
  escaped, never as markup.
- The line must start the line: an indented `  muster-reason:` is not one.
- It is read from the stderr muster keeps (the last 2 KiB), so print it near
  the end.
- Without one the headline is the plain words above; the exit status is in the
  summary either way.

Write it for the person reading it on a phone: what is wrong and, if you can,
what to do — not a stack trace.

### Waiting on setup: exit 75

Exit status **75** (`EX_TEMPFAIL` in `sysexits.h`) means **waiting on setup**:
something the job needs is not there yet (a login, a key, a mounted disk). It
is not a failure:

- The run is recorded with its own status, `waiting`.
- Only the **first** waiting run after a run that was not waiting raises an
  item, headed `Waiting on setup: <its muster-reason line>`. Later waiting runs
  are recorded silently.
- Waiting runs are passed over when muster counts a failure streak.
- A run that succeeds withdraws the item; a failure after waiting raises its
  own; a waiting run after that failure raises a new waiting item.

```sh
[ -n "$BANK_TOKEN" ] || { echo "muster-reason: log in to the bank on this machine first" >&2; exit 75; }
```

### Failing on purpose: `expectFailure`

A job declared with `"expectFailure": true` (a test job, a canary that is
meant to fail) records its failed runs as `failed` — they are in `muster job
runs` — and raises **no** item and sends no push for them. Its timeouts,
refusals, offline fires and lost runs are still raised, and exit 75 is still
waiting on setup. Only the job's **own non-zero exit** is silenced: a run that
exited 0 but that muster could not use (its stdout over 512 KiB, no page to
write because pages are off, a page it could not read or update) raises its
item like any other job's. `muster job list` shows it as `fails on purpose (test)`
(`expect_failure: true`).

🔴 **Unknown fields are refused by muster-mirror**: a muster-mirror older than
the release that added `expectFailure` rejects the whole jobs file naming it,
so the host declares **no** job until it is upgraded. Upgrade muster-mirror on
the host first, then add the field.

## Reading and running jobs (`muster job`)

```
muster job list                  # your hosts' declared jobs, per host, as each reported them
muster job runs smoke            # a job's runs, newest first
muster job runs smoke --host x   # when the name is declared on several hosts
muster job run smoke             # run it now, as its cron would
muster job pause smoke           # its schedule stops running it (by hand still runs)
muster job resume smoke          # its schedule runs it again, from its next due time
muster job forget old-box smoke  # a host that is gone: delete the job, its runs and its schedule
```

`job forget <host> <name>` is for a machine you decommissioned: its job
would otherwise fire, and raise its "did not run" item, for ever. It deletes
the job, its run history and its schedule, and withdraws its open items. A
host that still declares the job records it again on its next connection —
remove it from that host's jobs file instead. Your own jobs only.

`job list` shows each host's jobs (name, cron, command, page, output,
timeout, next fire, `paused`, `expect_failure`, and `state`: `Paused`,
`fails on purpose (test)`, both joined by ` · `, or empty), whether the host
is connected, and — for a connected host whose jobs file could not be read —
why. `job runs` shows each run's
trigger (`cron` or `manual`), status (`running`, `ok`, `failed`, `timeout`,
`invalid`, `offline`, `skipped`, `refused`, `lost`, `waiting`), when it started and
ended, its exit code, duration, the page version it wrote (none when the
output was unchanged), the stderr tail, and its Attention item. `job run`
answers the run as recorded: `running` (sent; `job runs` shows how it ends),
`skipped`, `offline` or `refused`. `job pause` and `job resume` answer the
job's `host`, `job`, `paused` and `next_fire_at`. The API is `GET
/api/host-jobs`, `GET /api/host-jobs/{name}/runs`, `POST
/api/host-jobs/{name}/run`, `POST /api/host-jobs/{name}/pause`, `POST
/api/host-jobs/{name}/resume` (each with `?host=` when the name is on several
hosts) and `DELETE /api/host-jobs/{name}?host=`, as the
CLI's credential: a personal API token, or the hook token acting as the admin
([cli.md](cli.md)).

## What muster can and cannot make a host do

A compromised muster must not be able to run new code on your machine. So:

- **The command is the host's.** muster stores a job's command only to show
  it; it never sends it back. A `job-run` names a job and a run, and the host
  runs **its own** copy of that job's argv.
- **The host checks every `job-run`, three ways, before anything starts**, each
  its own refusal: the message carries nothing but its type, its request and
  its trace context (`message`); the request carries nothing but the run and
  the job's name — a command, arguments or an environment are refused, never
  merged (`arguments`); and the name is one its file declares (`undeclared`).
  A refused `job-run` starts nothing and is answered with the refusal, which
  muster records and raises.
- **muster checks too**: it sends a job-run only for a job the host's last
  jobs message declared.

At worst, then, a compromised muster can run one of the commands you already
declared on that machine, at a time you did not choose. Declare commands that
are safe to run at any time.

## What declaring jobs does not change

- The host is **not** an officer host: nothing is declared on the officer
  roster, and no officer window is recorded.
- Its mirror token is **not** marked as one that starts agents
  (`mirror_tokens.spawned_at`).
- So its mirror door's owner-authority tools (`attention_answer`,
  `dispatch_approve`, `plugin_draft_decide`, …) behave exactly as before: no
  step-up card ([sending-and-step-up.md](sending-and-step-up.md),
  [mirroring.md](mirroring.md#a-machine-that-starts-agents-is-step-up-gated)).
- Jobs need neither `-interactive` nor `-agent-spawn`.

## Limits

- At most 32 jobs per host; argv at most 32 arguments and 4 KiB.
- stdout at most 512 KiB (a page version's own bound); more fails the run.
- A markdown output is one markdown block: at most 64 KiB.
- The stderr tail kept and shown: the last 2 KiB.
- A job's page holds its newest 1000 versions ([above](#the-page)): older
  unreferenced ones are dropped as new ones are written.
- Each job keeps its last 1000 runs.
- An older muster-mirror sends no jobs message, so muster sends it no
  `job-run`; an older muster ignores the jobs message. Upgrade both.
