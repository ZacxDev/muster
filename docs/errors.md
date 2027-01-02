# The error log

Every muster server with a database keeps a log of the errors it runs into:
each problem once, with how many times it happened, when it was first and
last seen, and the versions it was seen on. It is on by default and has no
setting. **It never leaves the server unless you turn reporting on**
([below](#sending-reports-to-the-muster-project)): an admin reads it, and may
save a copy to send on by hand.

- **Read it**: the **Errors** page (`/errors`, on the Account page under
  Server, for admins), or `muster errors list`
  ([cli.md](cli.md#reading-the-error-log)).
- **Send it to someone by hand**: `muster errors export > muster-errors.json`,
  read it, then attach it to an issue or a message. The export is
  [scrubbed](#what-leaves-the-server): no names, addresses or paths.
- **Send it automatically, if you choose**: opt-in reporting
  ([below](#sending-reports-to-the-muster-project)). Off by default.

## What is recorded, and where it comes from

An error is handed in by the code that saw it, never read off a log line.
Each has a **kind**, a stable code that says what failed:

| kind | source | what it is |
|---|---|---|
| `http.panic` | server | a request's handler crashed (it was answered 500, and the server went on) |
| `http.<status>` | server | a request was answered with a 5xx: 500, 502, 504, … — **not** 503, which muster answers for a feature that is not set up, nor 501 |
| `http.502.<cause>` | server | a model request through the [LLM proxy](connectors.md#the-llm-proxy) got no answer, by why: `caller_gone` (the agent ended its own request), `timeout`, `upstream_closed` (the provider closed or reset the connection), `unreachable` (nothing was sent), `upstream_other`. A plain `http.502` on that route is one the provider itself answered, or one recorded before muster kept the cause |
| `goroutine.panic`, `loop.panic`, `asklog.panic` | server | background work crashed and was recovered (a loop is restarted) |
| `job.panic` | job | a [job](jobs.md) crashed while it ran |
| `boot.telemetry`, `boot.github_app` | server | a step at start-up failed without stopping the server |
| `mirror.tunnel.connect`, `mirror.tunnel.unauthorized`, `mirror.tunnel.lost` | mirror | a connected computer's `muster-mirror` could not connect, had its token refused, or lost its connection |
| `mirror.paste.failed` | mirror | a message could not be typed into a window (not one a guard refused: that is policy, not an error) |
| `ask.<reason>` | mirror | an answer to a question card failed for a reason that is an error (`unrecognised`, `unreadable`, `no-picker`, `lost`, `timeout`, `not-sent`, `error`, …) — a one-line summary; the attempt itself is on the [Answers page](mirroring.md#answer-attempts) |
| `browser.error`, `browser.rejection` | browser | an uncaught error on one of muster's own pages, in a signed-in browser |
| `errlog.overflow` | each source | that source's room is full (below): its errors not seen before are counted here |

A `muster-mirror` reports its own errors over the connection it already has
to muster, and only to a muster that says it takes them; one it could not
send (its connection was down) it keeps, a few at a time, and sends once it
is connected again. Its errors carry its own version and, when it can tell,
the computer's Claude Code version.

## What is never recorded

Never a prompt, a transcript, a question or an answer, a message you sent, a
token, a request body or a page's address. An error's own words only — and
those **with secrets removed** (the same redactor the transcripts use) and cut
to 2000 characters by the store before they are written, whoever handed them
in. The code location is a function name or a route pattern (`GET
/agents/{name}`), never the address that was asked for. A browser report is
the error's message and the name of muster's own script it came from; a page
sends at most five per load.

## How it is kept

**One row per error and version**, counted. Two occurrences are the same
error when their kind, their code location and their message match once
ids, numbers, file paths, addresses, URLs and quoted values are taken out
(the **fingerprint**): the same failure on another window or request adds
one to a count rather than a row. A new muster, muster-mirror or Claude Code
version is a new row of the same group, so the page can say which versions
an error was seen on.

A row is deleted 30 days after it was **last** seen. The log holds at most
5000 rows, and each source has its share (`errlog.SourceRows`): the browser
at most 1000, connected computers 1500, jobs 1000, so however they flood, at
least 1500 rows stay the server's own. Each origin — one connected computer,
one signed-in person's browser — is held to 250 rows, and a computer to 60
reports a minute (however often it reconnects). Past its room, an error not
seen before is counted into its source's one `errlog.overflow` row instead of
being kept. Writing never slows a request: errors wait in a bounded queue,
and past it they are dropped and counted — the Errors page says how many
since the server started.

## What leaves the server

The log on the server keeps each error's words as written, with secrets
removed. What **leaves** it — `muster errors export` — is **scrubbed**
(`errlog.Scrub`): ids, numbers, paths, addresses, URLs and quoted values
become placeholders, and then every word that is not one of a fixed
vocabulary of error words (Go's, Postgres's, tmux's, the browser's,
muster's) becomes `<x>`, as does the word after a naming word ("user",
"session", "window", "host", "lookup", "database", "open", "not found:", …)
— every word after it, until a comma, colon or a clause word ("not", "on",
…) ends the name; a certificate's "valid for A, B, not C" is one list of
names. So `pq: password authentication failed for user alice` leaves as
`<x>: password authentication failed for user <x>`, and a host name, a user
name, a session name or a Windows path never leaves, whatever its shape. The
code location leaves only as a route pattern this server registers, a
`/static/` file it serves or a function of muster's own packages (else
`<x>`), a connected computer's error only as a kind muster lists (else
`mirror.other`), and the fingerprint that leaves is a hash of the SCRUBBED
message, never of the text the server keeps, so it can't be used to guess a
name back. A connected computer's name (a row's origin) is not exported at
all.

The table is `error_events` ([schema.md](schema.md)): it belongs to the
server, not to a user, and only the system scope reads or writes it; the page
and the API check that the caller is an admin.

## The Errors page

One line per problem, most recent first, in plain words — "A request
failed", "A connected computer had a problem" — with how many times and when
last. **Details** opens the rest: the error's own message, its kind and
source, where in the code, when first seen, the muster, muster-mirror and
Claude Code versions, and one line per row (per version, and per connected
computer for a mirror's errors). A failed answer links to the Answers page.

## Sending reports to the muster project

**Off by default.** Set both lines in `.env` (or the server's environment)
and restart, and the server sends its error log's new groups to an intake,
another muster server, every 15 minutes:

```sh
MUSTER_ERROR_REPORT_URL=https://<intake>/api/error-reports
MUSTER_ERROR_REPORT_TOKEN=<the intake's error-report access key>
```

The installer (`install.sh`) offers it on a fresh install, when its release
names an intake, and asks first (`MUSTER_ERROR_REPORTS=yes` or `no` answers
without asking; with no terminal it stays off). **No release names one yet**:
the muster project does not take reports yet, so today this is for an intake
you run or were given. `muster doctor`'s `error-reports` line says so when it
is off, and once it is on, says when the last report succeeded or why the
last one failed. The boot log's `error reports:`
line says whether it is on and to which host. Remove the two lines (and
restart) to turn it off.

**Exactly what is sent**, per error and version
(`internal/errlog` `ReportedError`):

| field | what it is |
|---|---|
| `fingerprint` | the group key: 16 hex digits of a hash |
| `source`, `kind` | where it was seen (`server`, `mirror`, `browser`, `job`) and its stable code (`http.500`, `mirror.tunnel.lost`, …) |
| `location` | where in muster's code: a function name or a route pattern |
| `message` | the error's text **[scrubbed](#what-leaves-the-server)**: every id, number, path, address, URL, email and quoted value a placeholder, and every word that is not a known error word `<x>` (`password authentication failed for user <x>`) |
| `count`, `first_seen`, `last_seen` | how many times on this install in all (every connected computer's rows of it summed), and when |
| `version`, `mirror_version`, `claude_version` | the muster, muster-mirror and Claude Code versions it was seen on |

and, once per report, `install_id`, a random id this server makes the first
time it reports and uses for nothing else (not the usage ping's), and this
server's muster `version`.

**Never sent**: a connected computer's name (a row's origin), a user, an
email, an address, a host or session name, a path, a prompt, a transcript, a
question or an answer, a token, or a message's raw text. The reporter reads
the table every 15 minutes and sends each error with a row **written** since
its last successful pass (the server's own write time, so a connected
computer's clock cannot hide one), newest first, with its total count and
the fingerprint of its scrubbed text (never the server's own, which hashes
the unscrubbed message), in requests of at
most 200 errors that each fit 512 KiB (a message too long to fit alone is
cut, never left blocking the rest); when the intake does not take a request,
nothing moves on: it backs off (one minute, doubling, at most six hours) and
sends them all again. It never runs on a request's path.

## Running an intake

Any muster server with a database is an intake: it takes reports at `POST
/api/error-reports`, from a key of the **error-report** scope only (a
full-access key is refused there, and the error-report key reaches nothing
else; [auth.md](auth.md), "Token scopes"). To run one:

1. On the intake, an **admin** mints an access key with **Send error reports
   to this server only** on the Access keys page (no one else is offered it).
2. The reporting installs set `MUSTER_ERROR_REPORT_URL` to
   `https://<intake>/api/error-reports` and `MUSTER_ERROR_REPORT_TOKEN` to
   that key.
3. Read the reports on the intake's **Error reports** page
   (`/admin/error-reports`, admins): one line per error across installs —
   "3 installs hit this on v0.400.0", how many times in all — and, behind
   Details, the message, kind and code location, and each version with its
   installs and its muster-mirror and Claude Code versions.

The intake checks every report: its format, the install id's shape, at most
200 errors and 512 KiB, each error's source, kind and fingerprint; it scrubs
each message again, keeps an install's **latest** total for a row (a report
sent twice counts once), and takes at most 20 reports an hour from one
install and 3000 from all. It holds at most 50000 rows, 1000 per install:
past its share an install's newer error replaces its oldest, so new errors
always land. New rows (2000) and new installs (100) are budgeted per hour
across every install — counted from the table itself, so the budget holds
across restarts and replicas — so one key holder cannot fill it; a full
table evicts its least recently active install, but only for a row the
budget has room for. The intake stores its own fingerprint of each error,
computed from the fields as it scrubbed them, never the sender's. When a report's new rows
still find no room it answers **507**, and the reporter keeps them to send
again. A row is deleted 90 days after it was last
received, and 180 days after it was first, however often it is re-sent. It
keeps no request address.

## See also

- [telemetry.md](telemetry.md): tracing and metrics, sent to **your own**
  collector when you configure one.
- [usage-ping.md](usage-ping.md): the anonymous daily usage ping.
