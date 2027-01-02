# Contributing to muster

Thanks for helping. Bug reports, fixes, docs and features are all welcome.

- Everyone taking part follows the [Code of Conduct](CODE_OF_CONDUCT.md).
- A security problem goes to a private report, never a public issue: see
  [SECURITY.md](SECURITY.md).
- Bugs and feature requests: open an issue from one of the templates. Questions:
  [Discussions](https://github.com/ZacxDev/muster/discussions).
- For a large change, open an issue first so the approach can be agreed before
  you build it.

## Set up

You need Go (the version in `go.mod`), Docker and, to mirror a session, tmux;
`nix develop` gives you Go and the Docker client (see [The gates](#the-gates));
the Docker daemon and tmux are the host's own. The tests also need git, GNU tar
and **perl**: those of a sleeping agent's files run the scripts its container
runs, and fail without it.
[docs/development.md](docs/development.md) runs muster from source against a
throwaway database (`make test-db`, then `make run`) and mirrors your own tmux
sessions into it. `make help` lists every target.

## 🔴 Read this first: a green `go test ./...` may mean nothing

muster's store logic is tested against a real Postgres. When there is no database
to reach, every one of those tests calls `t.Skipf` — `go test` exits **0**, prints
`ok` for each package, and looks identical to a run that tested everything.

So CI makes a skip impossible: its `test` job runs the whole suite against a
real Postgres with `MUSTER_TEST_REQUIRE_DB=1` set, so a missing database fails
the run instead of skipping it. That whole-suite run is CI's, not your local
loop ([Tests that do not load the machine](#tests-that-do-not-load-the-machine)).
What it runs:

```sh
# CI's test job, not the local loop
make test-db      # starts a throwaway Postgres, migrates it, prints the exports
export MUSTER_TEST_DATABASE_URL='postgres://muster:muster@127.0.0.1:55432/muster_test?sslmode=disable'
export MUSTER_TEST_REQUIRE_DB=1
go test -race -cover ./...
```

| variable | unset | set |
|---|---|---|
| `MUSTER_TEST_DATABASE_URL` | database-backed tests **skip** | they run against that server |
| `MUSTER_TEST_REQUIRE_DB` | a missing database is a **skip** | a missing database is a **hard failure** |

Both are read in exactly one place, `internal/dbtest`, and a test in
`internal/dbtest/ledger_test.go` fails if a second file ever reads either of them
in code. That is not tidiness: a fixture with its own opinion about whether to
skip is a test that CI's requirement silently does not reach.

**Say in the pull request which tests you ran, and that the store tests were
CI's.** A PR that says "store tests: CI only" is far more useful than one whose
author saw a local green and assumed.

## Starting the database

`make test-db` drives `docker-compose.test.yml`. By hand:

```sh
docker compose -f docker-compose.test.yml up -d --wait
DATABASE_URL='postgres://muster:muster@127.0.0.1:55432/muster_test?sslmode=disable' \
  go run ./cmd/muster-migrate
```

🔴 **The database must be NAMED.** `docker-compose.test.yml` sets
`POSTGRES_DB: muster_test` and that line is load-bearing. `internal/dbtest` uses
the database in your DSN as a `CREATE DATABASE … TEMPLATE` source, and connects
to the `postgres` maintenance database to issue that statement. Leave
`POSTGRES_DB` unset and the server's default database *is* `postgres`, so the
template and the maintenance database are the same one — every other test
binary's admin session is then sitting on the database yours is trying to copy,
and Postgres refuses:

```
source database "postgres" is being accessed by other users (SQLSTATE 55006)
```

⚠ **A single package passes either way,** because Postgres does not count the
asking backend. It only breaks under `go test ./...`, which is how CI runs it. Four copies of an earlier version of this recipe had already
drifted into a variant with `POSTGRES_DB` missing, which is why the recipe is a
checked-in file now rather than a comment.

The migrate step is not required for correctness — each package would bootstrap
its own schema — but it is the difference between building the schema once and
building it once per package.

## The gates

These are CI's gates, in the order they cost. Each one is a CI job, and running
them locally is not the loop: the loop is [the tests your change
touches](#while-you-iterate-the-tests-your-change-touches). They are listed so
a red CI job can be read, and reproduced one gate at a time, once, at low
priority, when its log is not enough.

```sh
go build ./...                                        # build
go vet ./...                                          # vet
make deadcode                                         # every unreachable function is in .github/deadcode-ledger.txt
make leakscan                                         # the gate can REFUSE (self-test), then the tree is clean
MUSTER_TEST_REQUIRE_DB=1 go test -race -cover ./...   # the suite
make css-check                                        # the committed stylesheet is current
make verb-ledger                                      # the built CLI has exactly its verbs
make install-guide-test features-config-test          # INSTALL.md, the docs, the config and the front door agree
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 -format json ./... > govulncheck.json \
  && python3 .github/scripts/vulngate.py --allowlist .github/govulncheck-allowlist.txt < govulncheck.json
                                                      # no REACHABLE known vulnerability
```

`make check` runs `vet deadcode test leakscan css-check verb-ledger
install-guide-test features-config-test` (the Makefile's `check:` line is the
authority). It does not run `go build ./...` (CI's `build` job does; `vet`
compiles every package anyway) or govulncheck, which fetches the vulnerability
database over the network and is CI's `govulncheck` job.

🔴 **The Go toolchain is pinned by `go.mod`'s `go` directive**, which carries the
patch (e.g. `go 1.26.12`), so an older toolchain refuses to build the module. Three
other places must name the same Go minor: every Dockerfile's `FROM golang:<version>`,
`flake.nix`'s `buildGo1NNModule`/`go_1_NN` (with `flake.lock` new enough to carry
the directive's patch), and CI's `setup-go`, which follows `go.mod` through
`go-version-file`. Move them together: `internal/modulegate/gotoolchain_test.go`
fails when one disagrees. When `govulncheck` reports a standard-library advisory,
the fix is to raise the directive (and the others with it) to the release it names.

### The govulncheck gate and its allowlist

CI's `govulncheck` job fails when muster's code **calls** a symbol with a known
advisory (imported-but-not-called does not count). Its verdict is
`.github/scripts/vulngate.py`, tested by `tests/vulngate_test.py`.

The fix is almost always the bump govulncheck names. Only when an advisory has
**no fixed release yet** (or the fix cannot land yet) add it to
`.github/govulncheck-allowlist.txt`, one line per advisory:

```
GO-YYYY-NNNN  YYYY-MM-DD  why it is accepted, and what we are waiting for
```

The date is the last day the entry is honoured (UTC); keep it to weeks. After
it, the job **fails and names the entry**, whether or not the advisory is still
reported: remove it, or re-date it with a fresh reason. A malformed line (bad ID,
bad date, no reason, a duplicate) fails the job too, as does a scan that produced
no output. An entry whose advisory is no longer reachable is reported as a note:
delete it. The browser suite is CI's `e2e` job (`make e2e`), not the local
loop either; [docs/testing.md](docs/testing.md) says what it needs.

`nix develop` gives you the pinned Go toolchain, `psql`/`pg_dump`, Python and the
Docker client, and its `shellHook` prints every one of those commands verbatim.

### While you iterate: the tests your change touches

The whole suite is CI's job. Locally, run what your change touches, once, and
without loading the machine ([Tests that do not load the
machine](#tests-that-do-not-load-the-machine)):

```sh
scripts/check-fast -race ./internal/<package> -run '^TestName$'   # the tests you changed
python3 tests/<name>_test.py                                      # one repository check
make leakscan                                                     # before every push
```

`scripts/check-fast` runs `go vet` on the package, then its tests at low
priority, and prints one PASS/FAIL line per tier with the first failure on top
(the full log goes to a temp file it names). 🔴 **Use it rather than a bare
`go test -run`**, which exits **0** having tested nothing in three cases: a
`-run` pattern that matches nothing (`[no tests to run]`), a `-run` whose
parent test matches but whose subtest part matches nothing (the parent
passes), and a store test with no database (`--- SKIP`). check-fast pipes the
run through `tests/verdict.py --local`, so each of these fails: every skip,
zero verdicts, and go's `no tests to run` warning. A store test's skip is
named as needing Postgres: `--db` runs it against a throwaway Postgres
(`scripts/with-test-pg.sh`, from the dev shell) with
`MUSTER_TEST_REQUIRE_DB=1`, so it runs rather than skips. check-fast prints
what it does not cover (the packages that import yours, and the rest of CI);
a whole package's Postgres-backed tests are CI's run, not yours.

### How CI gates a pull request

[`.github/workflows/ci.yml`](.github/workflows/ci.yml) runs on every pull
request: build and vet, the dead-code ledger (`make deadcode`), the Go suite
against Postgres (sharded, and failing if any test skipped), the repository
checks in `tests/`, the leak gate,
`govulncheck` (no reachable known vulnerability), the stylesheet check, the real-tmux suites, the Nix outputs and the Helm chart. Its
comments give each job's command, for reading a red one.

The Lander moves `main` to exactly the commit its own run tested, so the run on
`main` skips the tests when that run passed every one of them, and only
publishes. Anything else on `main`, or a run it cannot read, is tested in full.

Two more checks only report, and nothing waits on them: one looks for tests that
cannot fail, the other, when you start it, for changes that make something slower
([docs/testing.md](docs/testing.md#the-advisory-checks)). Read what they list.

A **draft** pull request skips the slowest integration jobs (the browser suite,
the release dry run, the image builds, the Helm chart on kind and the screenshot
check). Marking it
ready for review starts a full run, and that run is the verdict. Read it with
`gh pr checks <number>` or on the pull request page.

## The leak gate

muster was extracted from a private deployment. `tests/leakscan.py` refuses
credentials, private addresses, lab hostnames, non-public registry references,
operator identities, a closed set of private names, and dated incident
references.

🔴 **Its `--self-test` runs before the scan, and on every invocation.** A scanner
wired to nothing reports zero findings exactly the way a clean tree does. The
self-test proves four things: that a realistic sensitive string is refused, that
the matcher can produce a non-zero count at all, that legitimate content is *not*
refused, and that the files the gate EXEMPTS from the scan — its own fixtures —
spell no sensitive value that is not either objectively safe or declared with a
reason. If any control misbehaves the gate exits **2** — which is "could not
vouch", not a pass.

🔴 **Editing `tests/leakscan.py` is the one place a real value can hide, and one
did.** A negative control there carried a real cluster's LAN address into public
history. If the self-audit refuses a fixture you added, the fix is a value that
is nobody's — a reserved documentation address (RFC 5737) wherever the rule under
test allows one, a pre-2010 date, an invented hostname — not a row in
`EXEMPT_FIXTURE_VALUES`. Add a row only when the rule being controlled cannot
fire on anything else, and write down how you know the value is not real.

Two conventions it enforces that are easy to trip over:

- **Pin a measurement to a commit, not a day.** `MEASURED at \`465f8a3\`: …`
  passes; `MEASURED <a real date>: …` does not. A date plus an observation is an
  incident reference; the mechanism is what is worth keeping. (This bullet cannot
  spell the bad example, because the gate reads this file and refused an earlier
  draft of this very line. That is the gate working, and it is the cheapest
  possible demonstration that it is not wired to nothing.)
- **Fixtures that genuinely need a date use year 2000.** That year is allowed
  everywhere, and so is Go's `2006-01-02` reference instant.

The private names are stored in `tests/leakscan_denylist.txt` as **keyed**
digests (HMAC-SHA256), because a plaintext denylist in a public repository *is*
the leak it exists to prevent, and an unkeyed hash of a short name is reversed by
guessing. A name matches anywhere inside an identifier: a header like
`X-<name>-Token`, the tail of `<host>-<name>`, or `<name>ctl`.

The key is read from `MUSTER_LEAKSCAN_KEY`; in CI it is the repository secret of
that name. Without it, a local run warns and skips only the denied-name check, and
a CI run on this repository fails. To change the list, keep the plaintext names in
a file outside the repository and run:

```sh
MUSTER_LEAKSCAN_KEY=… python3 scripts/leakscan-rehash.py < names.txt > tests/leakscan_denylist.txt
```

then set `DENIED_COUNT` in `tests/leakscan.py` to the count it prints.

## Documentation

The README is the front door: what muster is, the quick start, the install
options and links. Keep it short; a detail belongs on a page in
[`docs/`](docs/README.md), and a new page gets a line in that index.
`tests/repo_front_door_test.py` pins the README's install table to the assets a
release builds, the community files, the one private channel for security and
conduct reports (this repository's advisory form), and that every relative link
and image in the README and the docs index resolves.
The README is for newcomers; everything else lives in [`docs/`](docs/README.md).
Two tests keep the docs honest:

- **A new environment variable needs a row in
  [`docs/configuration.md`](docs/configuration.md).** A test in
  `internal/modulegate` (run by `go test ./...`) parses the Go source for every
  variable it reads, and fails on a variable with no row and on a row nothing
  reads.
- **Relative links and images must resolve,** including `#anchors`, in every
  tracked `*.md` (`tests/features_config_test.py`).

Screenshots in `docs/img/` are generated: `make screenshots` (see
[docs/testing.md](docs/testing.md#screenshots)). **It is the one exception to
"CI runs the rest":** it writes images that are committed, so it runs locally.
Run it only when a pictured view changes, once, at low priority
(`nice -n19 ionice -c3 make screenshots`), and never as a check: CI's `docshots`
job is the check. Do not edit the images by hand.

The drawings in `docs/img/how/` come from `scripts/gen-how-diagrams.py`, which
reads the palette and the icons: run it after changing any of them
(`tests/how_diagrams_test.py` is the check).

## Changing the schema

Add a new numbered file in `internal/db/migrations/`. Do not edit `0001`.

Keep `GENERATED ALWAYS AS IDENTITY` on every `id`;
`internal/db/migrate_test.go` asserts it across the whole schema and will tell
you why.

If you change the set of tables, update `tablesThisSchemaMustHave` in that same
file **deliberately**. It is a ledger: it fails when the set grows *or* shrinks,
so a table appearing without a decision reddens too.

To compare a schema against another database's:

```sh
pg_dump --schema-only --no-owner --no-privileges -d <a> > a.sql
pg_dump --schema-only --no-owner --no-privileges -d <b> > b.sql
diff -u a.sql b.sql
```

⚠ `pg_dump` emits `\restrict`/`\unrestrict` lines carrying a random token, so
strip those before diffing or every comparison differs. Cross-check with `cmp`
as well as `diff`: two tools that fail differently are worth more than one, and
a comparison against a missing operand reports SAME rather than MISSING.

## Tests

Three things this project asks of a test, which are not the usual three:

1. **Watch it fail.** A regression test that has never been red against the
   pre-change code is not known to test anything. Say in the PR which commit or
   mutation you saw it fail against. If it pins an invariant the bug never
   violated, label it an invariant guard — that is a fine thing to be, but it is
   not regression coverage.
2. **Report the pair, never the zero.** "0 violations" is indistinguishable from
   a check wired to nothing. Show that the number can move: `tests/verdict.py`
   prints the count of tests that produced a verdict *beside* the skip count for
   exactly this reason.
3. **Pin relationships, not components.** The defects that survive here live in
   seams — two things each correct alone. A ledger that fails when a set grows
   *or* shrinks catches what a "does X exist" check cannot.

### Tests that do not load the machine

A test runs on someone's workstation as well as on CI. It must not hammer the
disk or the CPU there.

- **Locally, run only the tests you changed, once, at low priority**, with
  `-race` only on those: the command in [While you
  iterate](#while-you-iterate-the-tests-your-change-touches). CI runs the rest.
- **No stress or repeat runs locally**: no `-count` above 1, no `-cpu` lists,
  no loops. A flaky test is diagnosed from CI's logs and the
  code, and fixed by removing its timing dependency, never by re-running it
  until it passes or fails.
- **No database when a fake will do.** A new test uses a unit test with a fake
  store when that covers the behaviour. A `_pg_test.go` is only for behaviour
  that lives in SQL: queries, migrations, row-level security.
- **No real timers or sleeps as synchronisation.** Inject the clock or the
  after-func (for example `clearRetry.after`), and reach "mid-write" or "after
  the sweep" by a signal on a channel. A timeout may remain as a generous
  failure backstop, never as what orders a step.

## Pull requests

No CLA and no commit-message convention. Branch, open a PR, and fill in its
template: what the change does, what you ran, and what you could not run.

⚠ **CI gates the pull-request branch, not the tree its merge creates.** If your
branch is behind `main`, merge `main` into it and push, so CI runs on the
combination, before asking for a merge — a reviewer who approved another PR before yours existed proved nothing
about the combination.

**Nobody merges by hand here.** Changes reach `main` only through muster's own
merge queue, the Lander ([docs/lander.md](docs/lander.md)), and GitHub refuses
every other push to `main`. When a pull request's own checks are green, a
maintainer asks for it to be landed. Two independent reviewers read it, it is
tested on top of the newest `main` together with what else is waiting, and it
lands by itself or comes back with the reason. The Lander does not take a pull
request from a fork: a maintainer brings your commits into a branch here first,
and they stay yours.

Keep a change small: one that is too large for the reviewers to read
([the limits](docs/lander.md#the-reviewers)) is sent back to be split.
