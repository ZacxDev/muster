#!/usr/bin/env python3
"""verdict.py's refusals, one synthetic `go test -json` stream each.

    python3 tests/verdict_test.py

Every refusing case differs from GREEN in exactly ONE respect, and asserts the
message of the refusal it is about — so a case cannot pass because a different
guard happened to reject the same stream. The streams are synthetic: the shape
of `go test -json` events, no captured output.
"""

from __future__ import annotations

import io
import json
import re
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import verdict  # noqa: E402

PKG = "example.test/pkg"
ROOT = Path(__file__).resolve().parent.parent


def ev(action: str, test: str | None = None, output: str | None = None) -> str:
    e: dict = {"Action": action, "Package": PKG}
    if test:
        e["Test"] = test
    if output is not None:
        e["Output"] = output
    return json.dumps(e)


def stream(*tests: tuple[str, str], pkg_end: str = "pass") -> list[str]:
    """One package: `start`, each test's run/output/verdict, then the package's."""
    lines = [ev("start")]
    for name, action in tests:
        lines += [ev("run", name), ev("output", name, f"=== RUN   {name}\n"),
                  ev("output", name, f"--- {action.upper()}: {name}\n"), ev(action, name)]
    return lines + [ev("output", output=f"{'ok' if pkg_end == 'pass' else 'FAIL'}\t{PKG}\n"),
                    ev(pkg_end)]


GREEN = stream(("TestA", "pass"), ("TestB", "pass"))

# What Go >= 1.24 emits for a build that failed: keyed by ImportPath, no Package.
BUILD_OUTPUT = json.dumps({"ImportPath": f"{PKG}.test", "Action": "build-output",
                           "Output": "x.go:1:1: synthetic compiler error\n"})
BUILD_FAIL = json.dumps({"ImportPath": f"{PKG}.test", "Action": "build-fail"})


def run(lines: list[str], echo: str = "summary", require: list[str] | None = None,
        local: bool = False) -> tuple[int, str]:
    out = io.StringIO()
    rc = verdict.main(iter(lines), echo, out=out, require=require, local=local)
    return rc, out.getvalue()


def skipped_with(name: str, message: str) -> list[str]:
    """One test that logs `message` the way t.Skipf does, then skips."""
    return [ev("run", name), ev("output", name, f"=== RUN   {name}\n"),
            ev("output", name, f"    x_pg_test.go:12: {message}\n"),
            ev("output", name, f"--- SKIP: {name} (0.00s)\n"), ev("skip", name)]


# dbtest.Base's skip, as `go test -json` carried it from a real store test.
DB_SKIP = skipped_with("TestStore", "set MUSTER_TEST_DATABASE_URL to run the Postgres-backed "
                       "tests (or MUSTER_TEST_REQUIRE_DB=1 to make their absence a failure)")
# A skip for a reason of its own: --local must not call it a Postgres skip.
OTHER_SKIP = skipped_with("TestTmux", "tmux not on PATH")


def with_tests(extra: list[str], *tests: tuple[str, str]) -> list[str]:
    """stream(*tests) with `extra` events spliced in before the package's end."""
    lines = stream(*tests)
    return lines[:-2] + extra + lines[-2:]


class Verdict(unittest.TestCase):
    def refuses(self, lines: list[str], needle: str) -> str:
        rc, text = run(lines)
        self.assertEqual(rc, 1, text)
        self.assertIn(needle, text)
        return text

    def test_green_reports_the_pair(self):
        rc, text = run(GREEN)
        self.assertEqual(rc, 0, text)
        self.assertIn("tests that produced a verdict: 2", text)
        self.assertIn("tests that SKIPPED:            0", text)

    def test_a_skip_is_refused_and_named(self):
        text = self.refuses(stream(("TestA", "pass"), ("TestB", "skip")), "FAIL: tests skipped")
        self.assertIn(f"SKIPPED  {PKG}.TestB", text)
        # The skip's own output carries its REASON; the list line above does not.
        self.assertIn("--- SKIP: TestB\n", text)
        self.assertNotIn("records a failure", text)

    def test_zero_verdicts_is_refused(self):
        self.refuses(stream(), "FAIL: zero tests produced a verdict")

    def test_a_failed_test_is_refused_and_named(self):
        # The package event says `pass` here, which go never emits beside a failed
        # test — it isolates the test-level read from the package-level one.
        text = self.refuses(stream(("TestA", "fail")), f"FAILED TEST     {PKG}.TestA")
        self.assertNotIn("FAILED PACKAGE", text)

    def test_a_failed_package_with_passing_tests_is_refused(self):
        text = self.refuses(stream(("TestA", "pass"), pkg_end="fail"), f"FAILED PACKAGE  {PKG}")
        self.assertNotIn("FAILED TEST", text)

    def test_a_bare_build_fail_is_refused_and_named(self):
        # MEASURED with `go test -json -o <unwritable>`: the tests pass, the package
        # says `pass`, and the ONLY failure in the stream is a `build-fail`.
        text = self.refuses(GREEN + [BUILD_FAIL], f"FAILED BUILD    {PKG}.test")
        self.assertNotIn("FAILED PACKAGE", text)
        self.assertNotIn("FAILED TEST", text)

    def test_build_output_is_echoed_in_both_modes(self):
        # Under `-json` this is the only way a compiler error reaches the log.
        for echo in ("summary", "all"):
            _, text = run(GREEN + [BUILD_OUTPUT], echo=echo)
            self.assertIn("x.go:1:1: synthetic compiler error\n", text, echo)

    def test_empty_and_non_json_input_cannot_vouch(self):
        self.assertEqual(run([])[0], 2)
        self.assertEqual(run(["", "  "])[0], 2)
        self.assertEqual(run(["not json", "ok  \tpkg\t0.1s"])[0], 2)

    def test_echo_summary_shows_package_lines_and_non_passing_output_only(self):
        lines = stream(("TestA", "pass"), ("TestB", "fail"), pkg_end="fail")
        _, text = run(lines, echo="summary")
        self.assertIn("--- FAIL: TestB\n", text)
        self.assertIn(f"FAIL\t{PKG}\n", text)
        self.assertNotIn("=== RUN   TestA", text)

    def test_echo_summary_keeps_the_output_of_a_test_cut_off_mid_run(self):
        cut = [ev("start"), ev("run", "TestA"), ev("output", "TestA", "panic: test timed out\n")]
        _, text = run(cut, echo="summary")
        self.assertIn("panic: test timed out\n", text)

    def test_a_required_test_that_passed_is_accepted(self):
        rc, text = run(GREEN, require=["TestB"])
        self.assertEqual(rc, 0, text)
        self.assertIn("required tests that PASSED:    1 of 1", text)

    def test_a_required_test_that_is_absent_is_refused(self):
        rc, text = run(GREEN, require=["TestB", "TestGone"])
        self.assertEqual(rc, 1, text)
        self.assertIn("REQUIRED  TestGone", text)
        self.assertNotIn("REQUIRED  TestB", text)

    def test_a_required_test_that_failed_is_refused_as_required_too(self):
        rc, text = run(stream(("TestA", "pass"), ("TestB", "fail")), require=["TestB"])
        self.assertEqual(rc, 1, text)
        self.assertIn("REQUIRED  TestB", text)

    # --- --local: scripts/check-fast's mode. Refuses MORE, words it locally ---

    HINT = "of the skipped tests need Postgres: rerun with `scripts/check-fast --db`"

    def test_local_refuses_a_db_skip_and_says_rerun_with_db(self):
        rc, text = run(with_tests(DB_SKIP, ("TestA", "pass")), local=True)
        self.assertEqual(rc, 1, text)
        self.assertIn(f"SKIPPED  {PKG}.TestStore  (needs Postgres)", text)
        self.assertIn("1 " + self.HINT, text)
        self.assertNotIn("MUSTER_TEST_REQUIRE_DB did not reach", text)

    def test_local_names_another_skip_without_the_db_diagnosis(self):
        # The audit's case: a "curl not available" skip must not be pointed at
        # MUSTER_TEST_REQUIRE_DB and DSN plumbing, nor told to rerun with --db.
        curl = skipped_with("TestCurl", "curl not available")
        rc, text = run(with_tests(curl, ("TestA", "pass")), local=True)
        self.assertEqual(rc, 1, text)
        self.assertIn(f"SKIPPED  {PKG}.TestCurl  (skipped for a reason of its own", text)
        self.assertNotIn(self.HINT, text)
        self.assertNotIn("MUSTER_TEST_REQUIRE_DB", text)
        self.assertNotIn("dbtest.Base", text)

    def test_local_gives_the_hint_when_only_some_skips_need_postgres(self):
        rc, text = run(with_tests(DB_SKIP + OTHER_SKIP, ("TestA", "pass")), local=True)
        self.assertEqual(rc, 1, text)
        self.assertIn("1 " + self.HINT, text)
        self.assertIn(f"SKIPPED  {PKG}.TestTmux  (skipped for a reason of its own", text)
        self.assertIn(f"SKIPPED  {PKG}.TestStore  (needs Postgres)", text)

    def test_local_a_sentence_quoted_mid_line_is_not_the_db_skip(self):
        quoted = skipped_with("TestQuote", "flaky: set MUSTER_TEST_DATABASE_URL to run the "
                              "Postgres-backed tests")
        rc, text = run(with_tests(quoted, ("TestA", "pass")), local=True)
        self.assertEqual(rc, 1, text)
        self.assertIn(f"SKIPPED  {PKG}.TestQuote  (skipped for a reason of its own", text)
        self.assertNotIn(self.HINT, text)

    def test_local_refuses_a_parent_whose_subtests_were_all_filtered_out(self):
        # MEASURED shape of `-run 'TestParent/nosuchcase'`: the parent PASSES (one
        # verdict, so the zero guard is silent) and the PACKAGE prints the warning.
        lines = stream(("TestParent", "pass"))
        lines = lines[:-2] + [ev("output", output="testing: warning: no tests to run\n")] + lines[-2:]
        rc, text = run(lines, local=True)
        self.assertEqual(rc, 1, text)
        self.assertIn(f"NO TESTS RUN    {PKG}", text)
        self.assertIn("tests that produced a verdict: 1", text)
        self.assertNotIn("zero tests produced a verdict", text)
        # CI's mode (no --local) is unchanged: the same stream is accepted.
        rc, text = run(lines)
        self.assertEqual(rc, 0, text)
        self.assertNotIn("NO TESTS RUN", text)

    def test_local_accepts_a_clean_run(self):
        rc, text = run(GREEN, local=True)
        self.assertEqual(rc, 0, text)
        self.assertIn("skips that need Postgres:      0", text)
        self.assertIn("packages that ran NO tests:    0", text)

    def test_without_local_a_db_skip_keeps_cis_message(self):
        rc, text = run(with_tests(DB_SKIP, ("TestA", "pass")))
        self.assertEqual(rc, 1, text)
        self.assertIn("FAIL: tests skipped in a run that was told to require a database", text)
        self.assertIn(f"SKIPPED  {PKG}.TestStore\n", text)
        self.assertNotIn(self.HINT, text)

    def test_db_skip_message_is_what_dbtest_base_prints(self):
        # SEAM: verdict.py's constant against the Go source that produces the skip.
        # A reworded t.Skipf in dbtest.go must redden here, not silently drop
        # check-fast's "rerun with --db" hint.
        src = (ROOT / "internal/dbtest/dbtest.go").read_text()
        env = re.findall(r'^const EnvVar = "([^"]+)"', src, re.M)
        self.assertEqual(len(env), 1, "dbtest.go: want exactly one `const EnvVar = \"…\"`")
        skips = re.findall(r't\.Skipf\("([^"]*)",\s*EnvVar\b', src)
        self.assertEqual(len(skips), 1, "dbtest.go: want exactly one t.Skipf(\"…\", EnvVar, …)")
        printed = skips[0].replace("%s", env[0], 1)
        self.assertTrue(printed.startswith(verdict.DB_SKIP_MESSAGE),
                        f"dbtest prints {printed!r}; verdict.DB_SKIP_MESSAGE is "
                        f"{verdict.DB_SKIP_MESSAGE!r}")

    def test_echo_all_shows_every_line(self):
        _, text = run(GREEN, echo="all")
        self.assertIn("=== RUN   TestA\n", text)
        self.assertIn("--- PASS: TestB\n", text)
        self.assertIn(f"ok\t{PKG}\n", text)


if __name__ == "__main__":
    unittest.main()
