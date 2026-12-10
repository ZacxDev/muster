#!/usr/bin/env python3
"""AGENTS.md stays a small router, and the facts it repeats stay true.

    python3 tests/agents_md_test.py

AGENTS.md is loaded into EVERY coding agent's context on every session, so each
byte in it is paid on every run and competes with the rules that matter. This
test is what stops it regrowing: a ceiling on its size, plus two relationships
that went stale silently before they were pinned.

- The local test command AGENTS.md spells must appear, verbatim and exactly
  once, in CONTRIBUTING.md. Two spellings of one command drift; CONTRIBUTING.md
  once carried two different ones.
- CONTRIBUTING.md's "`make check` runs `…`" sentence must name exactly the
  targets of the Makefile's `check:` line. Its gate list said "all but the
  last" for a `check` that had since gained `deadcode` and two doc tests and
  never ran `go build`.

Each refusal below is driven by a copy that differs from a passing one in one
respect and asserts its own message.
"""

from __future__ import annotations

import re
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

# 🔴 THE CEILING IS A BUDGET, NOT A TARGET. When this fails, do not raise it to
# fit: move the detail to the file that owns it (CONTRIBUTING.md, a page under
# docs/) and leave a link. AGENTS.md holds the verification loop, the routes to
# the docs, and only the rules no check enforces. Raise the number only for a
# rule that is irreducible AND has no better home, and say which in the commit.
CEILING_BYTES = 2400
# Below this the file has been emptied or truncated, which is a defect too:
# agents then get no route to CONTRIBUTING.md at all.
FLOOR_BYTES = 600

GO_TEST_CMD = re.compile(r"`(nice [^`]*go test [^`]*)`")
CHECK_SENTENCE = re.compile(r"`make check` runs `([^`]+)`")


def problems(agents: str, contributing: str, makefile: str) -> list[str]:
    out: list[str] = []
    size = len(agents.encode())
    if size > CEILING_BYTES:
        out.append(
            f"AGENTS.md is {size} bytes, over its {CEILING_BYTES}-byte ceiling. "
            "Evict, do not raise: move detail to CONTRIBUTING.md or docs/ and link it "
            "(see CEILING_BYTES in tests/agents_md_test.py)."
        )
    if size < FLOOR_BYTES:
        out.append(f"AGENTS.md is {size} bytes, under its {FLOOR_BYTES}-byte floor: emptied or truncated?")
    if "CONTRIBUTING.md" not in agents:
        out.append("AGENTS.md no longer links CONTRIBUTING.md")

    cmds = GO_TEST_CMD.findall(agents)
    if not cmds:
        out.append("AGENTS.md spells no local `go test` command (the pattern matched nothing)")
    for cmd in cmds:
        n = contributing.count(cmd)
        if n != 1:
            out.append(f"AGENTS.md's command {cmd!r} appears {n} time(s) in CONTRIBUTING.md; it must appear exactly once")

    m = re.search(r"(?m)^check:([^\n]*)$", makefile)
    if not m:
        out.append("the Makefile has no `check:` line")
        return out
    want = m.group(1).split()
    said = CHECK_SENTENCE.search(contributing)
    if not said:
        out.append("CONTRIBUTING.md no longer says what `make check` runs")
    elif " ".join(said.group(1).split()) != " ".join(want):
        out.append(f"CONTRIBUTING.md says `make check` runs {said.group(1).split()}, the Makefile runs {want}")
    return out


def read(name: str) -> str:
    return (ROOT / name).read_text()


class TheRealFiles(unittest.TestCase):
    def test_the_tree_passes(self) -> None:
        self.assertEqual(problems(read("AGENTS.md"), read("CONTRIBUTING.md"), read("Makefile")), [])


class EachRefusal(unittest.TestCase):
    def setUp(self) -> None:
        self.a, self.c, self.m = read("AGENTS.md"), read("CONTRIBUTING.md"), read("Makefile")

    def only(self, got: list[str], needle: str) -> None:
        self.assertEqual(len(got), 1, got)
        self.assertIn(needle, got[0])

    def test_an_oversized_file_fails_the_ceiling(self) -> None:
        big = self.a + "\n- " + "x" * (CEILING_BYTES - len(self.a.encode()) + 1) + "\n"
        self.only(problems(big, self.c, self.m), "over its 2400-byte ceiling")

    def test_a_truncated_file_fails_the_floor(self) -> None:
        tiny = "# AGENTS.md\n\n[CONTRIBUTING.md](CONTRIBUTING.md): `" + GO_TEST_CMD.search(self.a).group(1) + "`\n"
        self.only(problems(tiny, self.c, self.m), "under its 600-byte floor")

    def test_a_file_spelling_no_command_fails(self) -> None:
        # Without this, deleting the command would also delete every parity check.
        bare = GO_TEST_CMD.sub("`the tests you changed`", self.a)
        self.only(problems(bare, self.c, self.m), "spells no local `go test` command")

    def test_a_file_with_no_route_to_contributing_fails(self) -> None:
        unrouted = self.a.replace("CONTRIBUTING.md", "docs/development.md")
        self.only(problems(unrouted, self.c, self.m), "no longer links CONTRIBUTING.md")

    def test_a_command_contributing_does_not_spell_fails(self) -> None:
        drifted = self.a.replace("-count=1 -race", "-count=1", 1)
        self.only(problems(drifted, self.c, self.m), "appears 0 time(s)")

    def test_a_command_contributing_spells_twice_fails(self) -> None:
        cmd = GO_TEST_CMD.search(self.a).group(1)
        twice = self.c + f"\n`{cmd}`\n"
        self.only(problems(self.a, twice, self.m), "appears 2 time(s)")

    def test_a_check_target_contributing_omits_fails(self) -> None:
        more = re.sub(r"(?m)^(check:[^\n]*)$", r"\1 newgate", self.m, count=1)
        self.only(problems(self.a, self.c, more), "the Makefile runs")

    def test_a_check_target_contributing_still_names_fails(self) -> None:
        fewer = re.sub(r"(?m)^check: vet deadcode ", "check: vet ", self.m, count=1)
        self.assertNotEqual(fewer, self.m, "control: the Makefile's check line changed shape")
        self.only(problems(self.a, self.c, fewer), "the Makefile runs")


if __name__ == "__main__":
    unittest.main()
