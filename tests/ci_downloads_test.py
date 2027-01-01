#!/usr/bin/env python3
"""The bounded retry of CI's downloads (.github/scripts/retry.sh and
pull-images.sh), against fake commands, and what ci.yml uses it for.

    python3 tests/ci_downloads_test.py
"""

from __future__ import annotations

import os
import re
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SCRIPTS = ROOT / ".github" / "scripts"

# Fails its first $FAILS calls about each argument list, with status 7.
FAKE = """#!/usr/bin/env bash
if [ "$1 $2" = "image inspect" ]; then [ "$3" = here:1 ]; exit; fi
echo "$*" >> "$LOG"
[ "$(grep -cxF -- "$*" "$LOG")" -gt "$FAILS" ] || exit 7
"""


class Downloads(unittest.TestCase):
    def setUp(self):
        self.dir = Path(self.enterContext(tempfile.TemporaryDirectory()))
        fake = self.dir / "docker"
        fake.write_text(FAKE)
        fake.chmod(0o755)
        self.log = self.dir / "log"
        self.log.touch()

    def run_it(self, fails: int, script: str, *args: str) -> tuple[int, list[str]]:
        env = {**os.environ, "PATH": f"{self.dir}:{os.environ['PATH']}", "LOG": str(self.log), "FAILS": str(fails), "RETRY_WAIT": "0"}
        r = subprocess.run([SCRIPTS / script, *args], env=env, capture_output=True, text=True)
        return r.returncode, self.log.read_text().splitlines()

    def test_once_when_it_works(self):
        self.assertEqual(self.run_it(0, "retry.sh", "docker", "pull", "a:1"), (0, ["pull a:1"]))

    def test_again_until_it_works(self):
        self.assertEqual(self.run_it(3, "retry.sh", "docker", "pull", "a:1"), (0, ["pull a:1"] * 4))

    def test_bounded_and_keeps_the_status(self):
        self.assertEqual(self.run_it(99, "retry.sh", "docker", "pull", "a:1"), (7, ["pull a:1"] * 4))

    def test_an_image_that_cannot_be_had_fails(self):
        rc, calls = self.run_it(99, "pull-images.sh", "a:1", "here:1")
        self.assertEqual((rc, calls), (1, ["pull --quiet a:1"] * 4))

    def test_the_images_a_file_names(self):
        f = self.dir / "Dockerfile"
        f.write_text("# FROM no:1\nFROM --platform=$P node:20 AS css\nFROM golang:1 AS build\nFROM scratch AS x\nFROM build\nFROM $BASE\nFROM here:1\n")
        c = self.dir / "compose.yml"
        c.write_text("services:\n  a:\n    image: postgres:16\n  b:\n    image: ${M:-ghcr.io/x/y}:${V:-1}\n  c:\n    image: postgres:16\n    # image: no:2\n")
        rc, calls = self.run_it(0, "pull-images.sh", str(f), str(c), "fedora:1")
        self.assertEqual((rc, sorted(calls)),
                         (0, ["pull --quiet fedora:1", "pull --quiet golang:1", "pull --quiet node:20", "pull --quiet postgres:16"]))

    def test_ci_retries_downloads_and_nothing_else(self):
        ci = (ROOT / ".github/workflows/ci.yml").read_text()
        used = set(re.findall(r"^(?!\s*#).*?scripts/retry\.sh (.+)$", ci, re.M))
        self.assertTrue(used)
        for cmd in used:
            self.assertRegex(cmd, r"^(go mod download|go install \S+|docker compose -f \S+ pull --quiet|nix build --no-link( \.#[a-z-]+\.goModules)+)$",
                             "retry.sh is for a download alone")


if __name__ == "__main__":
    unittest.main(verbosity=1)
