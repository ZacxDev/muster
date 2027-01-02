#!/usr/bin/env python3
"""deadgate.py's verdict and the wiring that runs it (no Go, no network).

    python3 tests/deadgate_test.py

The scans below are deadcode's own output shape. Each refusal case differs from
a passing one in exactly one respect and asserts its own message, so it cannot
pass because a different branch answered the same way.
"""

from __future__ import annotations

import contextlib
import io
import re
import subprocess
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / ".github" / "scripts"))
import deadgate  # noqa: E402
from deadgate import Malformed, parse_ledger, parse_scan, verdict  # noqa: E402

SCAN = (
    "internal/alpha/a.go:10:6: unreachable func: orphan\n"
    "internal/beta/b.go:207:21: unreachable func: fakeStore.writeCount\n"
)
LEDGER = (
    "# a comment line\n"
    "\n"
    "internal/alpha/a.go orphan                  no caller: delete\n"
    "internal/beta/b.go  fakeStore.writeCount    test helper with no caller: delete\n"
)


def run(scan: str, ledger: str):
    return verdict(parse_scan(scan), parse_ledger(ledger))


class Verdict(unittest.TestCase):
    def test_scan_matching_the_ledger_passes(self):
        rc, out = run(SCAN, LEDGER)
        self.assertEqual(rc, 0)
        self.assertEqual(out[0], "deadgate: 2 dead function(s) reported, 2 in the ledger")
        self.assertEqual(out[-1], "deadgate: PASS")

    def test_a_moved_line_is_the_same_entry(self):
        # The ledger is keyed by file and symbol, so an edit above a dead
        # function does not make its entry stale.
        rc, _ = run(SCAN.replace(":10:6:", ":311:2:"), LEDGER)
        self.assertEqual(rc, 0)

    def test_an_unlisted_dead_function_fails_as_new(self):
        rc, out = run(SCAN + "internal/gamma/c.go:5:6: unreachable func: Planted\n", LEDGER)
        self.assertEqual(rc, 1)
        self.assertTrue(any(l.startswith("  NEW    internal/gamma/c.go Planted:") for l in out), out)
        self.assertEqual(out[-1], "deadgate: FAIL (1 new, 0 stale)")

    def test_the_same_name_in_another_file_is_new(self):
        rc, out = run(SCAN + "internal/gamma/c.go:1:6: unreachable func: orphan\n", LEDGER)
        self.assertEqual(rc, 1)
        self.assertIn("deadgate: FAIL (1 new, 0 stale)", out)

    def test_a_listed_function_no_longer_reported_fails_as_stale(self):
        rc, out = run(SCAN.splitlines(keepends=True)[1], LEDGER)
        self.assertEqual(rc, 1)
        self.assertTrue(any(l.startswith("  STALE  internal/alpha/a.go orphan (ledger line 3)") for l in out), out)
        self.assertEqual(out[-1], "deadgate: FAIL (0 new, 1 stale)")

    def test_an_empty_scan_against_a_ledger_is_a_refusal_not_a_pass(self):
        with self.assertRaisesRegex(Malformed, r"the scan produced nothing, but the ledger names 2"):
            run("", LEDGER)

    def test_an_empty_scan_with_an_empty_ledger_passes(self):
        rc, out = run("", "# nothing is dead\n")
        self.assertEqual((rc, out[-1]), (0, "deadgate: PASS"))

    def test_a_line_that_is_not_deadcode_output_is_refused(self):
        with self.assertRaisesRegex(Malformed, r"scan line 2 is not deadcode output"):
            run(SCAN.replace("internal/beta", "go: downloading internal/beta", 1), LEDGER)

    def test_a_ledger_entry_without_a_reason_is_refused(self):
        with self.assertRaisesRegex(Malformed, r"ledger line 3: want"):
            run(SCAN, LEDGER.replace("  no caller: delete", ""))

    def test_a_duplicate_ledger_entry_is_refused(self):
        dup = LEDGER + "internal/alpha/a.go orphan  again\n"
        with self.assertRaisesRegex(Malformed, r"ledger line 5: duplicate entry internal/alpha/a.go orphan \(first on line 3\)"):
            run(SCAN, dup)


class Main(unittest.TestCase):
    def _main(self, scan: str, ledger_text: str, tmp: Path):
        ledger = tmp / "ledger.txt"
        ledger.write_text(ledger_text, encoding="utf-8")
        out, err = io.StringIO(), io.StringIO()
        old = sys.stdin
        sys.stdin = io.StringIO(scan)
        try:
            with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                rc = deadgate.main(["--ledger", str(ledger)])
        finally:
            sys.stdin = old
        return rc, out.getvalue(), err.getvalue()

    def test_exit_codes_end_to_end(self):
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            tmp = Path(d)
            self.assertEqual(self._main(SCAN, LEDGER, tmp)[0], 0)
            rc, out, _ = self._main(SCAN + "x/y.go:1:1: unreachable func: z\n", LEDGER, tmp)
            self.assertEqual(rc, 1)
            self.assertIn("NEW    x/y.go z", out)
            rc, _, err = self._main("", LEDGER, tmp)
            self.assertEqual(rc, 2)
            self.assertIn("deadgate: REFUSED: the scan produced nothing", err)


# The build tags that switch a build VARIANT rather than opt a test in. Turning
# one on removes the files its negation guards, so it must not be in
# DEADCODE_TAGS (see the Makefile's comment on it).
VARIANT_TAGS = {"linux", "darwin", "windows", "unix", "muster_client_only"}


class Wiring(unittest.TestCase):
    def setUp(self):
        self.makefile = (ROOT / "Makefile").read_text(encoding="utf-8")

    def test_deadcode_tags_are_every_opt_in_tag_in_the_tree(self):
        # 🔴 A TWO-WAY LEDGER, NOT A SUBSET CHECK. A tag added to the tree and
        # missing here makes a function only that tag's tests call read as dead;
        # a tag listed here that the tree dropped is a stale claim.
        m = re.search(r"^DEADCODE_TAGS := (\S+)$", self.makefile, re.M)
        self.assertIsNotNone(m, "Makefile has no DEADCODE_TAGS line")
        listed = set(m.group(1).split(","))
        files = subprocess.run(["git", "ls-files", "-z", "*.go"], cwd=ROOT, check=True,
                               capture_output=True).stdout.decode().split("\0")
        used: set[str] = set()
        for f in filter(None, files):
            with open(ROOT / f, encoding="utf-8") as fh:
                for line in fh:
                    if line.startswith("//go:build "):
                        used |= set(re.findall(r"[A-Za-z_][A-Za-z0-9_]*", line[len("//go:build "):]))
                    elif line.startswith("package "):
                        break
        self.assertGreater(len(used), len(VARIANT_TAGS), "found almost no build tags: is the walk reading anything?")
        self.assertEqual(listed, used - VARIANT_TAGS)

    def test_the_target_pipes_the_scan_into_the_verdict_under_pipefail(self):
        recipe = re.search(r"^deadcode:\n((?:\t.*\n)+)", self.makefile, re.M)
        self.assertIsNotNone(recipe, "Makefile has no deadcode target")
        body = recipe.group(1)
        self.assertIn("python3 tests/deadgate_test.py", body)
        self.assertIn("set -o pipefail; $(DEADCODE) -test -tags $(DEADCODE_TAGS) ./... | "
                      "python3 .github/scripts/deadgate.py --ledger .github/deadcode-ledger.txt", body)
        self.assertRegex(self.makefile, r"(?m)^DEADCODE \?= go run golang\.org/x/tools/cmd/deadcode@v\d+\.\d+\.\d+$")
        self.assertRegex(self.makefile, r"(?m)^check: .*\bdeadcode\b")

    def test_ci_runs_the_target(self):
        ci = (ROOT / ".github" / "workflows" / "ci.yml").read_text(encoding="utf-8")
        build = ci.split("\n  build:\n", 1)[1].split("\n  test:\n", 1)[0]
        self.assertIn("        run: make deadcode\n", build)

    def test_the_committed_ledger_parses_and_names_real_files(self):
        ledger = parse_ledger((ROOT / ".github" / "deadcode-ledger.txt").read_text(encoding="utf-8"))
        self.assertGreater(len(ledger), 0)
        missing = sorted(f for f, _ in ledger if not (ROOT / f).is_file())
        self.assertEqual(missing, [])


if __name__ == "__main__":
    unittest.main(verbosity=1)
