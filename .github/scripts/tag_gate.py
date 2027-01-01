#!/usr/bin/env python3
"""A run on a commit that was tested already: run the test jobs again, or rely on that run?

    tag_gate.py decide --repo OWNER/NAME --workflow ci.yml --sha SHA --ref REF [--attempt N]
        prints `retest=true|false` (for $GITHUB_OUTPUT) and why, on stdout
    tag_gate.py gate   (reads the `needs` context as JSON from $NEEDS)
        exit 0 when every test job may stand behind a publish, else 1

Two runs ask: a vX.Y.Z TAG's (relies on the same commit's run on main) and a push
to MAIN's (relies on the Lander's run of the same commit). Every other run tests.

🔴 WHY, THE TAG. A tag is pushed by the release tooling onto a commit `main` already
built, and the tag run used to re-run the whole suite on it. Measured
2026-10-30 → 11-13: 110 tag runs, ALL on a commit whose main `ci.yml` run had
concluded success, 72 runner-hours of wall; 11 of them went red anyway, 10 in
a test job (flakes in e2e, the Go suite, macOS, the release dry run), and
each red run held that release back, because the downstream release tool takes
only a sha whose CI runs ALL succeeded. Operator decision 2026-11-13 (PR #655):
on a tag, skip the test jobs when that commit's main run succeeded; the image
and release jobs still run (they build, smoke and publish the shipped bits).

🔴 FAIL-CLOSED: `decide` answers `retest=false` ONLY when the lookup succeeded
and the LATEST completed `push` run of this workflow on branch `main` for
exactly this sha concluded `success`. A lookup error, no such run, a run that
is still in progress, or a latest run that did not succeed all answer
`retest=true`, and the tag run tests as it always did. `decide` never fails the
job over the lookup: a red here would itself block the release.

🔴 WHY, MAIN. The Lander (docs/lander.md) tests a merge commit on a
`lander-batch/…` branch and then moves main to THAT commit, and the push to main
ran the same suite on the same bytes again: 35 minutes on 13 runners per change.

🔴 WHAT MAIN RELIES ON (decide_main) — all of it, or the suite runs:
  - a run of THIS workflow file, in THIS repository, started by a `push` of
    exactly this commit to a `lander-batch/…` branch. A pull request's run does
    not count: it tests a merge GitHub made, under the head commit's name;
  - every such run concluded `success`, on attempt 1 or 2 (2 is the one re-run
    the Lander asks for; more is running it until it passes);
  - of its jobs, every one SUCCEEDED, except the ones a batch never runs
    (NOT_ON_A_BATCH); and publish-gate and docshots are among them by name.
    publish-gate vouches for the rest: a batch has no main-verdict, so there it
    refuses any test job that did not succeed;
  - this is main's run's first attempt. Running ALL of a main run's jobs again
    is somebody asking for the tests, so it runs them.

🔴 COULD SUCH A RUN BE FAKED? Runs and jobs are GitHub's own records: unlike a
commit status, nobody can write one. Anybody who can push a branch can start one
on a commit of theirs, and a commit may hold a ci.yml that tests nothing. But the
run is believed for that same commit only, and a push to main of that commit
would run that same ci.yml: relying on the earlier run accepts nothing that
main's own run would have refused. What keeps such a commit off main is the
Lander and the rule that only it moves main, not this run. A batch also restores
no cache, so its tests really ran, which main's own did not promise.

`gate` is publish-gate's check: every job it needs either SUCCEEDED, or was
SKIPPED on a run whose `main-verdict` job succeeded and answered
`retest=false`. `main-verdict` itself may be skipped (a pull request, a batch).
Anything else — a failure, a cancellation, a skip nobody decided — refuses.
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
from typing import Callable

VERDICT_JOB = "main-verdict"
BATCH_PREFIX = "lander-batch/"  # internal/lander's BatchPrefix

# ci.yml's job NAMES, as its runs list them; tests/tag_gate_test.py holds both
# lists and the file equal.
MUST_SUCCEED = ("publish gate (every test job green)", "docshots (screenshot spec, chromium)")
# The jobs whose condition is false on a batch, so that their skip says nothing.
NOT_ON_A_BATCH = frozenset((
    "tested already? (main and tags only)",
    "main red? (open or close the main-red issue)",
    "images (multi-arch build + GHCR probe; pull request, pushes nothing)",
    "muster image (GHCR)",
    "claude-code-agent image (GHCR)",
    "stt-cohere image (GHCR, tags only)",
    "stt-nemotron image (GHCR, tags only)",
    "GitHub release (tags only)",
))


def decide(ref: str, sha: str, attempt: int, repo: str, workflow: str,
           get: Callable[[str], object]) -> tuple[bool, str]:
    """(retest, reason) for a run on `ref`. `get` returns the JSON of a path
    under the repository's API, or raises."""
    runs = f"actions/workflows/{workflow}/runs?head_sha={sha}&event=push"
    if ref.startswith("refs/tags/"):
        return decide_tag(sha, lambda: get(runs + "&branch=main&per_page=50"))
    if ref != "refs/heads/main":
        return True, f"neither a tag nor main ({ref!r}): the suite runs"
    if attempt != 1:
        return True, f"attempt {attempt} of main's run, so somebody asked for the tests: the suite runs"
    try:
        why = batch_refusal(sha, repo, workflow, get(runs + "&per_page=100"),
                            lambda run: get(f"actions/runs/{run}/jobs?filter=latest&per_page=100"))
    except Exception as e:  # noqa: BLE001 — every lookup failure is fail-closed
        why = f"could not read the Lander's run of {sha} ({type(e).__name__}: {e})"
    if why:
        return True, f"{why}: the suite runs"
    return False, (f"the Lander's run tested exactly {sha} and every job succeeded: the test jobs "
                   f"are skipped; the image jobs run")


def batch_refusal(sha: str, repo: str, workflow: str, doc: dict, jobs_of: Callable[[int], dict]) -> str:
    """Why the Lander's run of `sha` cannot stand in for main's, "" when it can."""
    runs = doc["workflow_runs"]
    if doc["total_count"] != len(runs):
        return f"{doc['total_count']} runs of {sha}, more than one answer lists"
    mine = [r for r in runs
            if r["head_sha"] == sha and r["event"] == "push" and r["head_branch"].startswith(BATCH_PREFIX)
            and r["path"].split("@")[0] == f".github/workflows/{workflow}"
            and r["repository"]["full_name"] == repo and r["head_repository"]["full_name"] == repo]
    if not mine:
        return f"no run of a Lander batch for {sha}"
    for r in mine:
        if r["status"] != "completed" or r["conclusion"] != "success":
            return f"the Lander's run {r['id']} is {r['status']}, {r['conclusion']!r}, not a success"
        if r["run_attempt"] not in (1, 2):
            return f"the Lander's run {r['id']} is at attempt {r['run_attempt']}"
        doc = jobs_of(r["id"])
        jobs = doc["jobs"]
        if doc["total_count"] != len(jobs):
            return f"run {r['id']} has {doc['total_count']} jobs, more than one answer lists"
        for j in jobs:
            if j["head_sha"] != sha:
                return f"run {r['id']}'s job {j['name']!r} is of {j['head_sha']}"
            if j["status"] != "completed" or not (
                    j["conclusion"] == "success" or j["conclusion"] == "skipped" and j["name"] in NOT_ON_A_BATCH):
                return f"run {r['id']}'s job {j['name']!r} is {j['status']}, {j['conclusion']!r}"
        for name in MUST_SUCCEED:
            if [j["conclusion"] for j in jobs if j["name"] == name] != ["success"]:
                return f"run {r['id']} has no one job {name!r} that succeeded"
    return ""


def decide_tag(sha: str, fetch: Callable[[], object]) -> tuple[bool, str]:
    """(retest, reason) for a tag. `fetch` returns the runs-list API's JSON, or raises."""
    try:
        doc = fetch()
        runs = doc["workflow_runs"]
        mine = [r for r in runs
                if r["head_sha"] == sha and r["head_branch"] == "main"
                and r["event"] == "push" and r["status"] == "completed"]
    except Exception as e:  # noqa: BLE001 — every lookup failure is fail-closed
        return True, f"could not read main's runs for {sha} ({type(e).__name__}: {e}): the suite runs"
    if not mine:
        return True, f"no completed push run on main for {sha}: the suite runs"
    latest = max(mine, key=lambda r: (r["created_at"], r["id"]))
    if latest["conclusion"] != "success":
        return True, (f"main run {latest['id']} for {sha} concluded {latest['conclusion']!r}, "
                      f"not success: the suite runs")
    return False, (f"main run {latest['id']} for {sha} concluded success: the test jobs are "
                   f"skipped; the image and release jobs run")


def gate(needs: dict) -> tuple[bool, list[str]]:
    """(ok, lines) over the `needs` context of publish-gate."""
    v = needs.get(VERDICT_JOB)
    if v is None:
        return False, [f"REFUSED: publish-gate does not need `{VERDICT_JOB}`, so a skip cannot be read"]
    decided = v.get("result") == "success" and (v.get("outputs") or {}).get("retest") == "false"
    ok, lines = True, [f"{VERDICT_JOB}: {v.get('result')} (retest={(v.get('outputs') or {}).get('retest')!r})"]
    if v.get("result") not in ("success", "skipped"):
        ok = False
        lines.append(f"REFUSED: {VERDICT_JOB} {v.get('result')}")
    for job, n in sorted(needs.items()):
        if job == VERDICT_JOB:
            continue
        r = n.get("result")
        if r == "success" or (r == "skipped" and decided):
            lines.append(f"{job}: {r}")
        else:
            ok = False
            why = "skipped, and no earlier run vouched for this commit" if r == "skipped" else r
            lines.append(f"REFUSED: {job}: {why}")
    return ok, lines


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    d = sub.add_parser("decide")
    d.add_argument("--repo", required=True)
    d.add_argument("--workflow", required=True)
    d.add_argument("--sha", required=True)
    d.add_argument("--ref", required=True)
    d.add_argument("--attempt", type=int, default=1)
    sub.add_parser("gate")
    a = ap.parse_args()
    if a.cmd == "decide":
        def get(path: str):
            out = subprocess.run(["gh", "api", f"repos/{a.repo}/{path}"], capture_output=True, text=True, timeout=60)
            if out.returncode != 0:
                raise RuntimeError(f"gh api exited {out.returncode}: {out.stderr.strip()}")
            return json.loads(out.stdout)
        retest, why = decide(a.ref, a.sha, a.attempt, a.repo, a.workflow, get)
        print(f"retest={'true' if retest else 'false'}")
        print(why, file=sys.stderr)
        return 0
    try:
        needs = json.loads(os.environ["NEEDS"])
    except (KeyError, ValueError) as e:
        print(f"gate: REFUSED: cannot read $NEEDS ({e})", file=sys.stderr)
        return 1
    ok, lines = gate(needs)
    print("\n".join(lines))
    return 0 if ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
