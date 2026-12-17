#!/usr/bin/env python3
"""Read `go test -json` on stdin; re-render the log, and refuse a run that
skipped, ran nothing, or recorded a failure.

    set -o pipefail
    go test -json ./... | python3 tests/verdict.py --echo summary

🔴 WHY THIS EXISTS AT ALL: `go test` EXITS 0 WITH SKIPPED TESTS. So the exit
status of a test run cannot distinguish "everything passed" from "everything
skipped", and muster's Postgres-backed tests default to skipping when they
cannot find a database. MUSTER_TEST_REQUIRE_DB=1 is supposed to make a skip
impossible; this is the independent read that says whether it did.

🔴 IT MUST READ THE RUN THAT SET THE JOB'S STATUS, NOT A SECOND ONE. CI used to
run the suite once for the exit code and again with `-json` for this script,
on the theory that Go's test cache would answer the second run. MEASURED on
GitHub-hosted runners: the re-run cost 42 s in `test` and 65 s in the former `ccd-tmux` job,
and every verdict was about a SECOND execution. CI now pipes ONE run into this
script under `set -o pipefail`, so the step fails if EITHER side does.

🔴 THE RUN'S OWN EXIT STATUS IS NOT THIS SCRIPT'S TO SEE — `pipefail` CARRIES
IT. What this script adds is a second, independent read: a `fail` event, for a
test, for a package whose tests all passed (a TestMain exiting non-zero), or a
`build-fail` (which can arrive with NO package `fail` beside it), is refused
and NAMED here. If someone drops `pipefail`, that read still stands;
what is lost is only a run that exits non-zero over a stream with no `fail`
event in it.

🔴 IT REPORTS THE PAIR, NEVER JUST THE ZERO. "0 skipped" is indistinguishable
from a parser wired to nothing, so the count of tests that produced a VERDICT is
printed beside it and a zero there is a failure. That is the positive control:
the number has to be able to move.

⚠ IT COUNTS TESTS, NOT PACKAGES. `go test -json` emits an event per package too,
with no "Test" key, and counting those would inflate every number here by the
package count — a plausible-looking total that is not what anybody means.

`--require NAME` (repeatable) names a test that MUST be in the run and PASS — by
its test name, in any package. A required test that is absent (renamed,
deleted, filtered out by a build tag) is refused exactly like a failure. It is
how a gate test is made REQUIRED rather than merely present: the accounts
isolation walk (internal/api/isolation_test.go) is named in ci.yml, so the job
fails if that walk ever stops running, not only if it goes red.

`--local` is scripts/check-fast's mode (CI never passes it). It REFUSES MORE,
never less — every skip still fails — and words the refusals for a person
running one package:
  * a package whose output carries go's `testing: warning: no tests to run` is
    refused. 🔴 THE ZERO-VERDICT GUARD CANNOT SEE THIS ONE: MEASURED with
    `-run 'TestParent/nosuchcase'`, the PARENT runs, filters out every subtest,
    and PASSES — one verdict, `ok … [no tests to run]`, exit 0. Counting only
    leaf tests would not help either: a parent with its subtests filtered out IS
    a leaf. The warning is the one signal go gives.
  * a skip that is internal/dbtest's no-database skip (DB_SKIP_MESSAGE below:
    dbtest.Base's t.Skipf text with EnvVar filled in) is named as needing
    Postgres, with the hint to rerun with `scripts/check-fast --db`; any other
    skip is named as skipping for its own reason. Neither is told about
    MUSTER_TEST_REQUIRE_DB or DSN plumbing, which is CI's diagnosis, not theirs.

`--echo` (required) re-renders the human-readable log that `-json` replaced:
  summary  what plain `go test` prints: package lines (ok/FAIL/coverage), build
           output, and the full output of every test that did not pass
  all      every output line, which is what `go test -v` prints

⚠ WHAT THIS DOES NOT DO: in `summary` mode, a line a test binary writes raw to
stderr can be attributed by `go test -json` to a neighbouring test that then
passes, and is dropped with that test's output; `--echo all` shows everything.

Exit codes:
  0  every test produced a verdict, none skipped, nothing failed
  1  something skipped, nothing ran, or a test, package or build failed
  2  the input could not be read as `go test -json` output
"""

from __future__ import annotations

import argparse
import json
import re
import sys

# 🔴 THE TEXT OF dbtest.Base's SKIP, NOT A GUESS AT IT: internal/dbtest/dbtest.go
# calls t.Skipf("set %s to run the Postgres-backed tests (or ...)", EnvVar, ...)
# with EnvVar = "MUSTER_TEST_DATABASE_URL". verdict_test.py reads that Go source
# and fails if this prefix stops being what it prints, so a reworded skip cannot
# silently drop `--local`'s "needs Postgres: rerun with --db" hint. (It decides
# only the WORDING: under --local every skip fails, db skip or not.)
DB_SKIP_MESSAGE = "set MUSTER_TEST_DATABASE_URL to run the Postgres-backed tests"

# `go test -json` carries the message as t.Skipf printed it: indented, after the
# caller's `file.go:LINE: ` (dbtest.Base calls t.Helper, so it is the test's own
# file). Anchored, so a test that merely LOGS the sentence mid-line is not it.
_DB_SKIP_LINE = re.compile(r"^\s*[\w.-]+\.go:\d+: " + re.escape(DB_SKIP_MESSAGE))


# What the testing package prints, at PACKAGE level, when no test matched -run —
# including a -run whose parent matched and whose every subtest was filtered out.
NO_TESTS_WARNING = "testing: warning: no tests to run"


def is_db_skip(output: list[str]) -> bool:
    """Whether a skipped test's own output is dbtest's no-database skip."""
    return any(_DB_SKIP_LINE.match(line) for line in "".join(output).splitlines())


def main(stream, echo: str, out=None, require: list[str] | None = None,
         local: bool = False) -> int:
    out = out if out is not None else sys.stdout
    verdicts: list[str] = []
    failed: list[str] = []
    skipped: list[str] = []
    db_skipped: list[str] = []
    no_tests_pkgs: list[str] = []
    failed_pkgs: list[str] = []
    failed_builds: list[str] = []
    buffered: dict[str, list[str]] = {}
    lines = 0
    parsed = 0
    for line in stream:
        line = line.strip()
        if not line:
            continue
        lines += 1
        try:
            e = json.loads(line)
        except ValueError:
            # `go test -json` interleaves build output that is not JSON. That is
            # normal and not an error — but if NOTHING parses, the input is not
            # what this script thinks it is, and that is checked below.
            continue
        if not isinstance(e, dict):
            continue
        parsed += 1
        action = e.get("Action")
        pkg = e.get("Package", "?")
        test = e.get("Test")

        if action == "build-output":
            # Go >= 1.24 reports compiler output as events keyed by ImportPath.
            out.write(e.get("Output", ""))
            continue
        if action == "build-fail":
            # 🔴 NOT IMPLIED BY A PACKAGE `fail`. MEASURED with `go test -json -o
            # <unwritable dir>`: every test passes, the package event is `pass`,
            # go exits 1, and this is the only failure in the stream.
            failed_builds.append(e.get("ImportPath", "?"))
            continue

        if not test:
            # A package-level event. See the note in the docstring.
            if action == "output":
                out.write(e.get("Output", ""))
                if e.get("Output", "").strip() == NO_TESTS_WARNING and pkg not in no_tests_pkgs:
                    no_tests_pkgs.append(pkg)
            elif action == "fail":
                failed_pkgs.append(pkg)
            continue

        name = f"{pkg}.{test}"
        if action == "output":
            if echo == "all":
                out.write(e.get("Output", ""))
            else:
                buffered.setdefault(name, []).append(e.get("Output", ""))
        elif action in ("pass", "fail", "skip"):
            text = buffered.pop(name, [])
            if action == "skip":
                skipped.append(name)
                if is_db_skip(text):
                    db_skipped.append(name)
            else:
                verdicts.append(name)
                if action == "fail":
                    failed.append(name)
            if action != "pass":
                out.write("".join(text))

    # A test with output and no verdict was cut off mid-run (a timeout, a kill);
    # its output is the only account of why, so it is not dropped.
    for text in buffered.values():
        out.write("".join(text))

    if lines == 0:
        print("verdict: COULD NOT RUN — stdin was empty. Pipe `go test -json` into this.",
              file=sys.stderr)
        return 2
    if parsed == 0:
        print(f"verdict: COULD NOT RUN — {lines} line(s) on stdin and NONE of them "
              f"parsed as JSON. This is not `go test -json` output.", file=sys.stderr)
        return 2

    print(file=out)
    print(f"tests that produced a verdict: {len(verdicts)}", file=out)
    print(f"tests that FAILED:             {len(failed)}", file=out)
    print(f"tests that SKIPPED:            {len(skipped)}", file=out)
    print(f"packages that FAILED:          {len(failed_pkgs)}", file=out)
    print(f"builds that FAILED:            {len(failed_builds)}", file=out)
    if local:
        print(f"skips that need Postgres:      {len(db_skipped)}", file=out)
        print(f"packages that ran NO tests:    {len(no_tests_pkgs)}", file=out)

    refused = False

    if failed or failed_pkgs or failed_builds:
        refused = True
        print(file=out)
        print("FAIL: the stream records a failure. A package can fail with every one "
              "of its tests passing (a build error, a TestMain that exits non-zero, a "
              "panic outside a test):", file=out)
        for b in sorted(failed_builds):
            print(f"  FAILED BUILD    {b}", file=out)
        for p in sorted(failed_pkgs):
            print(f"  FAILED PACKAGE  {p}", file=out)
        for n in sorted(failed):
            print(f"  FAILED TEST     {n}", file=out)

    if not verdicts:
        refused = True
        print(file=out)
        print("FAIL: zero tests produced a verdict. Whatever the exit code of the run "
              "was, it is a claim about nothing.", file=out)

    if local and no_tests_pkgs:
        refused = True
        print(file=out)
        print(f"FAIL: go reported `{NO_TESTS_WARNING}`: -run matched no test, or matched "
              "only a parent whose every subtest it filtered out (that parent's PASS is a "
              "claim about nothing). Check the pattern, subtest part included:", file=out)
        for p in sorted(no_tests_pkgs):
            print(f"  NO TESTS RUN    {p}", file=out)

    if skipped and local:
        refused = True
        print(file=out)
        print("FAIL: tests skipped. A skip is a test nobody ran, so this run proves "
              "nothing about it:", file=out)
        for n in sorted(skipped):
            why = ("needs Postgres" if n in db_skipped
                   else "skipped for a reason of its own: its output is above")
            print(f"  SKIPPED  {n}  ({why})", file=out)
        if db_skipped:
            print(file=out)
            print(f"{len(db_skipped)} of the skipped tests need Postgres: rerun with "
                  "`scripts/check-fast --db` (a throwaway Postgres; see "
                  "scripts/with-test-pg.sh).", file=out)
    elif skipped:
        refused = True
        print(file=out)
        print("FAIL: tests skipped in a run that was told to require a database.", file=out)
        print("Every skip here is a test nobody ran and nobody was told about:", file=out)
        for n in sorted(skipped):
            print(f"  SKIPPED  {n}", file=out)
        print(file=out)
        print("Either MUSTER_TEST_REQUIRE_DB did not reach them — check that they take "
              "their DSN from dbtest.Base/dbtest.DSN and not from os.Getenv directly — "
              "or they skip for a reason of their own that needs stating.", file=out)

    passed = {n.rsplit(".", 1)[-1] for n in verdicts if n not in failed}
    missing = sorted(set(require or []) - passed)
    if require:
        print(f"required tests that PASSED:    {len(set(require)) - len(missing)} of {len(set(require))}", file=out)
    if missing:
        refused = True
        print(file=out)
        print("FAIL: a REQUIRED test did not pass in this run (absent, renamed, filtered "
              "out, or failed). A gate that silently stops running is no gate:", file=out)
        for n in missing:
            print(f"  REQUIRED  {n}", file=out)

    if refused:
        return 1

    print(file=out)
    print("ok: every test produced a verdict, and the count above is what makes that "
          "a measurement rather than a silence", file=out)
    return 0


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--echo", choices=("summary", "all"), required=True,
                    help="how much of the human-readable log to re-render")
    ap.add_argument("--local", dest="local_loop", action="store_true",
                    help="scripts/check-fast's mode: also refuse `no tests to run`, and "
                         "word skip refusals for the local loop (every skip still fails)")
    ap.add_argument("--require", action="append", default=[], metavar="TEST",
                    help="a test name that must be in the run and pass (repeatable)")
    args = ap.parse_args()
    raise SystemExit(main(sys.stdin, args.echo, require=args.require,
                         local=args.local_loop))
