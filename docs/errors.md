# The error log

Every muster server with a database keeps a log of the errors it runs into:
each problem once, with how many times it happened, when it was first and
last seen, and the versions it was seen on. It is on by default and has no
setting. **It never leaves the server on its own**: an admin reads it, and
may save a copy to send on by hand.

- **Read it**: the **Errors** page (`/errors`, on the Account page under
  Server, for admins), or `muster errors list`
  ([cli.md](cli.md#reading-the-error-log)).
- **Send it to someone**: `muster errors export > muster-errors.json`, read
  it, then attach it to an issue or a message. Nothing else sends it. The
  export is [scrubbed](#what-leaves-the-server): no names, addresses or paths.

## What is recorded, and where it comes from

An error is handed in by the code that saw it, never read off a log line.
Each has a **kind**, a stable code that says what failed:

| kind | source | what it is |
|---|---|---|
| `http.panic` | server | a request's handler crashed (it was answered 500, and the server went on) |
| `http.<status>` | server | a request was answered with a 5xx: 500, 502, 504, … — **not** 503, which muster answers for a feature that is not set up, nor 501 |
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

## See also

- [telemetry.md](telemetry.md): tracing and metrics, sent to **your own**
  collector when you configure one.
- [usage-ping.md](usage-ping.md): the anonymous daily usage ping.
