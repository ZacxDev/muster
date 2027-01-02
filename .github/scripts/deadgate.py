#!/usr/bin/env python3
"""The dead-code verdict: deadcode's findings against a checked-in, two-way ledger.

    go run golang.org/x/tools/cmd/deadcode@v0.52.0 -test -tags <tags> ./... > deadcode.txt
    python3 .github/scripts/deadgate.py --ledger .github/deadcode-ledger.txt < deadcode.txt

(`make deadcode` runs exactly that, with the tag list it owns.)

deadcode reports every function no root can reach: the mains, and with
`-test` every test. 🔴 IT EXITS 0 WHATEVER IT FINDS, so its exit code is a
claim about whether it could load the module, never about the tree. This
script is the verdict:

  exit 0  every finding is in the ledger, and every ledger entry is still found
  exit 1  a NEW dead function (not in the ledger), or a STALE ledger entry
          (no longer reported: it was deleted, or something calls it now)
  exit 2  the ledger is malformed, or the scan is unusable (a line that is not
          deadcode's, or an empty scan against a non-empty ledger)

🔴 STALE FAILS AS WELL AS NEW. A ledger that only grew would keep naming
functions long gone, and a later function of the same name in the same file
would then be dead on arrival with nothing saying so. Removing the entry in the
same change that removes the function is what keeps the debt countable.

🔴 AN EMPTY SCAN AGAINST A NON-EMPTY LEDGER IS A REFUSAL, NOT A WALL OF STALE.
A scan that wrote nothing (a redirect to the wrong file, a tool that died after
printing nothing) reads exactly like a tree with no dead code, so it is
reported as "the scan produced nothing" (exit 2) rather than as every entry
gone stale at once.

Entries are keyed `<file> <symbol>`, not by line: a line number moves with
every edit above it, and a ledger keyed on it would go stale on unrelated
changes. A symbol is deadcode's spelling: `name`, or `Type.method`.

Ledger format, one entry per line, `#` starts a comment line:

    <file> <symbol>  <reason>

The reason is required: what should happen to the function (delete it, wire
it in, or the decision it is waiting on).
"""

from __future__ import annotations

import argparse
import re
import sys
from dataclasses import dataclass

# deadcode's default output: `path/file.go:LINE:COL: unreachable func: NAME`.
LINE_RE = re.compile(r"^(?P<file>[^\s:]+\.go):\d+:\d+: unreachable func: (?P<sym>\S+)$")
ENTRY_RE = re.compile(r"^(?P<file>\S+\.go)\s+(?P<sym>\S+)\s+(?P<reason>\S.*)$")


class Malformed(Exception):
    """The ledger or the scan output cannot be trusted; exit 2."""


@dataclass(frozen=True)
class Entry:
    key: tuple[str, str]
    reason: str
    line: int


def parse_ledger(text: str) -> dict[tuple[str, str], Entry]:
    entries: dict[tuple[str, str], Entry] = {}
    for n, raw in enumerate(text.splitlines(), 1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        m = ENTRY_RE.match(line)
        if not m:
            raise Malformed(f"ledger line {n}: want `<file.go> <symbol>  <reason>`, got {raw!r}")
        key = (m["file"], m["sym"])
        if key in entries:
            raise Malformed(f"ledger line {n}: duplicate entry {key[0]} {key[1]} (first on line {entries[key].line})")
        entries[key] = Entry(key, m["reason"], n)
    return entries


def parse_scan(text: str) -> set[tuple[str, str]]:
    found: set[tuple[str, str]] = set()
    for n, raw in enumerate(text.splitlines(), 1):
        if not raw.strip():
            continue
        m = LINE_RE.match(raw.strip())
        if not m:
            raise Malformed(f"scan line {n} is not deadcode output: {raw!r}")
        found.add((m["file"], m["sym"]))
    return found


def verdict(found: set[tuple[str, str]], ledger: dict[tuple[str, str], Entry]) -> tuple[int, list[str]]:
    if not found and ledger:
        raise Malformed(f"the scan produced nothing, but the ledger names {len(ledger)} dead functions: "
                        "the scan did not run, or its output went somewhere else")
    new = sorted(found - ledger.keys())
    stale = sorted(ledger.keys() - found)
    out = [f"deadgate: {len(found)} dead function(s) reported, {len(ledger)} in the ledger"]
    for f, s in new:
        out.append(f"  NEW    {f} {s}: unreachable from every main and test. Delete it, call it, "
                   "or (if it is live under a build tag the Makefile's DEADCODE_TAGS lacks) add the tag")
    for f, s in stale:
        out.append(f"  STALE  {f} {s} (ledger line {ledger[(f, s)].line}): no longer reported. "
                   "Remove its ledger line")
    if new or stale:
        out.append(f"deadgate: FAIL ({len(new)} new, {len(stale)} stale)")
        return 1, out
    out.append("deadgate: PASS")
    return 0, out


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n", 1)[0])
    ap.add_argument("--ledger", required=True, help="the checked-in ledger")
    args = ap.parse_args(argv)
    try:
        with open(args.ledger, encoding="utf-8") as fh:
            ledger = parse_ledger(fh.read())
        rc, lines = verdict(parse_scan(sys.stdin.read()), ledger)
    except (Malformed, OSError) as e:
        print(f"deadgate: REFUSED: {e}", file=sys.stderr)
        return 2
    print("\n".join(lines))
    return rc


if __name__ == "__main__":
    sys.exit(main())
