#!/usr/bin/env python3
"""Plan one shard of the Go suite: which `go test` arguments, and which
`--require` names for tests/verdict.py, this CI shard runs.

    python3 tests/goshard.py --shard I --of N --split ./internal/api \\
        [--costs tests/goshard-costs.json] --args-out ARGS --verdict-out VARGS [--require NAME]... [-- GO_TEST_FLAGS...]

🔴 WHY. `go test ./...` ran in ONE job, and ONE package was that job:
internal/api took 950-1522 s of a 20-31 min job (main runs 43473563533 and
43478905382, 2026-11-13) — its 2,678 top-level tests are serial and share one
database — while every other package together summed 1,113-1,405 s spread over
the runner's cores. `-p` cannot split a package, so the job's wall time was
internal/api's. CI therefore runs N jobs, each with its own Postgres:

  shard 1..N-1 the --split package's tests (`go test -list`), dealt over those
               shards and over --procs processes in each, every part as one
               anchored `-run` alternation; then, as one more run, a few other
               packages
  shard 0      the rest of the packages `go list ./...` names, and nothing of
               --split

🔴 WHY SHARDS 1.. TAKE PACKAGES TOO. All the other packages on one runner took
1,166, 1,652 and 1,836 s where nothing is cached (the Lander's batches), and on
two runners they left those half idle while internal/api's two took twice as
long. So shard 0 keeps what fits beside a share of internal/api.

🔴 DEALT BY MEASURED TIME (--costs). The costliest name first, each to the
part with the least time so far; a name without a measured cost counts as
DEFAULT_*_COST. Dealt by name alone, the two internal/api shards took 3,058 s
and 2,293 s of tests on one run, because most of the slowest tests fell in one.
Without --costs every test costs the same, which is round-robin over the sorted
names. 🔴 A COST ONLY MOVES A NAME BETWEEN PARTS: the names come from `go`, never
from the cost file, so a stale, missing or invented entry there unbalances the
shards and cannot drop or add a test.

🔴 TOTAL BY CONSTRUCTION. deal() puts each name in exactly one part, and every
shard computes the same parts — provided every shard is handed the SAME N,
--procs and cost file (one commit). ci.yml passes the runner's own
`strategy.job-index` / `strategy.job-total`, not matrix values, so a matrix
edit cannot leave a shard index unrun or run one twice.

🔴 A REQUIRED TEST IS REQUIRED BY EXACTLY ONE SHARD. Each `--require` name must
be in the --split package's list (a rename, deletion or build tag that drops
it fails EVERY api shard here, loudly), and is passed on to verdict.py only by
the shard that runs it. Shard 0 requires nothing.

⚠ THE ARGUMENT FILES ARE WORD-SPLIT BY THE CALLER (`$(cat FILE)`), so every
token is refused here unless it is free of whitespace and glob characters.
Test names are Go identifiers and package paths are import paths; neither
can contain one, and this is the check that says so.

Exit codes: 0 planned; 1 refused (see the message); 2 `go` failed.
"""

from __future__ import annotations

import argparse
import json
import re
import subprocess
import sys

NAME = re.compile(r"^(Test|Example|Fuzz)\w*$")
UNSAFE = re.compile(r"[\s*?\[\]]")


# Seconds of a name the cost file does not list: the mean of the unlisted ones
# when it was measured.
DEFAULT_PACKAGE_COST = 2.0
DEFAULT_TEST_COST = 0.6
# What a shard of --split spends on building that package's tests, which shard 0
# does not: ~250 s, in which it could have run 3 times as many seconds of tests.
SPLIT_BUILD_COST = 750


class Refused(Exception):
    pass


def deal(names: list[str], parts: int, costs: dict[str, float], default: float,
         start: list[float] | None = None) -> list[list[str]]:
    """`names`, each in exactly one of `parts` lists: the costliest first (ties
    by name), each to the list with the least cost so far (ties to the first).
    `start` is what each list costs before. In milliseconds, so that equal
    costs tie exactly."""
    ms = {n: max(1, round(1000 * costs.get(n, default))) for n in names}
    out: list[list[str]] = [[] for _ in range(parts)]
    load = [round(1000 * s) for s in start or [0] * parts]
    for n in sorted(names, key=lambda n: (-ms[n], n)):
        k = load.index(min(load))
        out[k].append(n)
        load[k] += ms[n]
    return out


def deal_packages(packages: list[str], of: int, costs: dict) -> list[list[str]]:
    """The packages of each of `of` shards, where shards 1.. also run --split's
    tests: the cost file's "split_total" seconds, so that shard 0 need not build
    that package to list them. Each of those shards gets one of the cheapest
    packages first, so that none is ever without."""
    cost = costs.get("packages", {})
    cheap = sorted(packages, key=lambda p: (cost.get(p, DEFAULT_PACKAGE_COST), p))[:of - 1]
    share = costs.get("split_total", 0) / (of - 1)
    out = deal([p for p in packages if p not in cheap], of, cost, DEFAULT_PACKAGE_COST,
               [0] + [share + SPLIT_BUILD_COST] * (of - 1))
    for k, p in enumerate(cheap, 1):
        out[k].append(p)
    return out


def plan(shard: int, of: int, packages: list[str], split: str,
         names: list[str], require: list[str],
         procs: int = 1, proc: int = 1,
         costs: dict[str, dict[str, float]] | None = None) -> tuple[list[str], list[str]]:
    """The `go test` args and verdict.py args for one shard (pure; no `go`).

    `packages` is `go list ./...`, `names` the split package's `go test -list`
    output (not read for a package run); `split` is its import path. `costs`
    is the cost file's {"split_total": …, "packages": …, "tests": …}.

    `procs` / `proc`: an api shard's share is dealt again over `procs` test
    PROCESSES on its own runner (each with its own Postgres); `proc` is 1..procs,
    and procs+1 is the shard's own packages. The (of-1)*procs parts are dealt at
    once, so with procs=1 this is exactly the one-process plan. Shard 0 is one
    process, its packages."""
    costs = costs or {}
    if procs < 1 or not 1 <= proc <= procs + 1:
        raise Refused(f"--procs {procs}: process {proc} is not in 1..{procs + 1}")
    if shard == 0 and (procs, proc) != (1, 1):
        raise Refused("shard 0 runs as one process")
    if of < 2:
        raise Refused(f"--of {of}: need at least 2 shards (the rest, and one for {split})")
    if not 0 <= shard < of:
        raise Refused(f"--shard {shard} is not in 0..{of - 1}")
    if shard == 0 or proc == procs + 1:
        others = [p for p in packages if p != split]
        if len(others) != len(packages) - 1:
            raise Refused(f"{split} is not one of the {len(packages)} packages `go list ./...` "
                          f"names, so shard {shard} would run it too")
        args, vargs = deal_packages(others, of, costs)[shard], []
        if not args:
            raise Refused(f"shard {shard} has no packages to run")
    else:
        tests = sorted(n for n in names if NAME.match(n))
        if not tests:
            raise Refused(f"`go test -list` named no tests in {split}: a shard of nothing is a green "
                          f"verdict about nothing")
        absent = sorted(set(require) - set(tests))
        if absent:
            raise Refused(f"REQUIRED test(s) not in {split}'s list (renamed, deleted, or filtered out "
                          f"by a build tag): {', '.join(absent)}")
        parts = deal(tests, (of - 1) * procs, costs.get("tests", {}), DEFAULT_TEST_COST)
        mine = sorted(parts[(shard - 1) * procs + (proc - 1)])
        if not mine:
            raise Refused(f"shard {shard} of {of} (process {proc} of {procs}) got no tests: "
                          f"{split} has only {len(tests)}")
        args = ["-run", "^(" + "|".join(mine) + ")$", split]
        vargs = [a for n in sorted(set(require) & set(mine)) for a in ("--require", n)]
    bad = [a for a in args + vargs if UNSAFE.search(a)]
    if bad:
        raise Refused(f"argument(s) the caller would word-split or glob: {bad}")
    return args, vargs


def go(argv: list[str]) -> list[str]:
    r = subprocess.run(["go", *argv], capture_output=True, text=True)
    if r.returncode != 0:
        sys.stderr.write(r.stdout + r.stderr)
        raise SystemExit(f"goshard: `go {' '.join(argv)}` exited {r.returncode}") from None
    return r.stdout.split()


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--shard", type=int, required=True)
    ap.add_argument("--of", type=int, required=True)
    ap.add_argument("--split", required=True, help="the package split across the other shards, e.g. ./internal/api")
    ap.add_argument("--costs", help="measured seconds per package and test (tests/goshard-costs.json)")
    ap.add_argument("--require", action="append", default=[])
    ap.add_argument("--procs", type=int, default=1,
                    help="deal an api shard over N processes; writes ARGS.<k> and VARGS.<k>, k=1..N, "
                         "and k=N+1 for the shard's packages (shard 0: N must be 1, and only .1)")
    ap.add_argument("--args-out", required=True)
    ap.add_argument("--verdict-out", required=True)
    ap.add_argument("flags", nargs="*", help="after --: the go test flags the run uses (so -list reuses its build)")
    a = ap.parse_args()
    split = go(["list", a.split])[0]
    packages = go(["list", "./..."])
    names = go(["test", *a.flags, "-list", ".", split]) if a.shard != 0 else []
    costs = {}
    if a.costs:
        with open(a.costs) as f:
            costs = json.load(f)
    procs = a.procs
    for k in [1] if a.shard == 0 else range(1, procs + 2):
        try:
            args, vargs = plan(a.shard, a.of, packages, split, names, a.require, procs, k, costs)
        except Refused as e:
            print(f"goshard: REFUSED: {e}", file=sys.stderr)
            return 1
        sfx = f".{k}"
        with open(a.args_out + sfx, "w") as f:
            f.write("\n".join(args) + "\n")
        with open(a.verdict_out + sfx, "w") as f:
            f.write("".join(v + "\n" for v in vargs))
        if args[0] != "-run":
            print(f"shard {a.shard} of {a.of}: {len(args)} of the {len(packages) - 1} packages other than {split}")
        else:
            n = args[1].count("|") + 1
            print(f"shard {a.shard} of {a.of}, process {k} of {procs}: {n} of {split}'s "
                  f"{sum(1 for x in names if NAME.match(x))} top-level tests; "
                  f"requires: {' '.join(vargs[1::2]) or 'none'}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
