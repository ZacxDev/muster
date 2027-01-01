#!/usr/bin/env python3
"""tag_gate.py's decision and publish gate, on synthetic API answers and
`needs` contexts (no network).

    python3 tests/tag_gate_test.py

Every retest/refusal case differs from the one SKIP case (or the one PASSING
gate) in exactly one respect and asserts its own reason, so it cannot pass
because a different branch happened to answer the same way.
"""

from __future__ import annotations

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / ".github" / "scripts"))
import tag_gate  # noqa: E402
from tag_gate import gate  # noqa: E402

SHA = "a" * 40


def run(**kw) -> dict:
    r = {"id": 7, "head_sha": SHA, "head_branch": "main", "event": "push",
         "status": "completed", "conclusion": "success", "created_at": "2026-11-13T10:00:00Z"}
    r.update(kw)
    return r


def answer(*runs) -> callable:
    return lambda: {"workflow_runs": list(runs)}


TAG, MAIN = "refs/tags/v1.2.3", "refs/heads/main"


def decide(ref, sha, fetch, attempt=1):
    return tag_gate.decide(ref, sha, attempt, REPO, "ci.yml", lambda path: fetch())


class DecideTag(unittest.TestCase):
    def test_skips_when_mains_run_succeeded(self):
        retest, why = decide(TAG, SHA, answer(run()))
        self.assertFalse(retest)
        self.assertIn("main run 7", why)

    def retests(self, reason: str, fetch, ref=TAG):
        retest, why = decide(ref, SHA, fetch)
        self.assertTrue(retest, why)
        self.assertIn(reason, why)

    def test_neither_a_tag_nor_main(self):
        def boom():
            raise AssertionError("no other run may look anything up")
        for ref in ("refs/heads/lander-batch/7-x", "refs/pull/7/merge", "refs/heads/main2", "main", ""):
            self.retests("neither a tag nor main", boom, ref)

    def test_lookup_error(self):
        def boom():
            raise RuntimeError("gh api exited 1: HTTP 403")
        self.retests("could not read main's runs", boom)

    def test_malformed_answer(self):
        self.retests("could not read main's runs", lambda: {"message": "Not Found"})

    def test_no_runs(self):
        self.retests("no completed push run", answer())

    def test_other_sha(self):
        self.retests("no completed push run", answer(run(head_sha="b" * 40)))

    def test_other_branch(self):
        self.retests("no completed push run", answer(run(head_branch="feature")))

    def test_other_event(self):
        self.retests("no completed push run", answer(run(event="pull_request")))

    def test_still_running(self):
        self.retests("no completed push run", answer(run(status="in_progress", conclusion=None)))

    def test_failed(self):
        self.retests("concluded 'failure'", answer(run(conclusion="failure")))

    def test_latest_run_decides(self):
        old_green = run(id=1, created_at="2026-11-13T09:00:00Z")
        new_red = run(id=2, created_at="2026-11-13T11:00:00Z", conclusion="failure")
        self.retests("main run 2", answer(old_green, new_red))
        retest, _ = decide(TAG, SHA, answer(run(id=1, conclusion="failure", created_at="2026-11-13T09:00:00Z"),
                                            run(id=2, created_at="2026-11-13T11:00:00Z")))
        self.assertFalse(retest)


REPO = "o/r"


def batch(**kw) -> dict:
    return run(**{"head_branch": "lander-batch/7-0123abcd", "path": ".github/workflows/ci.yml", "run_attempt": 1,
                  "repository": {"full_name": REPO}, "head_repository": {"full_name": REPO}, **kw})


def job(name: str, conclusion: str | None = "success", **kw) -> dict:
    return {"name": name, "status": "completed", "conclusion": conclusion, "head_sha": SHA, **kw}


GATE, DOCSHOTS = "publish gate (every test job green)", "docshots (screenshot spec, chromium)"
JOBS = [job("test (postgres, shard 0)"), job("e2e (playwright, chromium)"), job(DOCSHOTS), job(GATE),
        job("tested already? (main and tags only)", "skipped"), job("muster image (GHCR)", "skipped")]


class DecideMain(unittest.TestCase):
    def ask(self, runs=None, jobs=None, attempt=1):
        runs = [batch()] if runs is None else runs
        jobs = JOBS if jobs is None else jobs
        self.asked = []

        def get(path):
            self.asked.append(path)
            if "/jobs?" in path:
                return {"total_count": len(jobs), "jobs": jobs}
            return {"total_count": len(runs), "workflow_runs": runs}
        return tag_gate.decide(MAIN, SHA, attempt, REPO, "ci.yml", get)

    def retests(self, reason, *a, **kw):
        retest, why = self.ask(*a, **kw)
        self.assertTrue(retest, why)
        self.assertIn(reason, why)

    def test_skips_behind_the_landers_green_run(self):
        retest, why = self.ask()
        self.assertFalse(retest, why)
        self.assertEqual(self.asked, [f"actions/workflows/ci.yml/runs?head_sha={SHA}&event=push&per_page=100",
                                      "actions/runs/7/jobs?filter=latest&per_page=100"])

    def test_the_landers_own_rerun_counts_and_no_more(self):
        self.assertFalse(self.ask([batch(run_attempt=2)])[0])
        self.retests("at attempt 3", [batch(run_attempt=3)])

    def test_runs_that_are_no_batch_of_this_commit(self):
        for other in ({"head_sha": "b" * 40}, {"head_branch": "main"}, {"head_branch": "x/lander-batch/7"},
                      {"event": "pull_request"}, {"path": ".github/workflows/other.yml"},
                      {"repository": {"full_name": "x/r"}}, {"head_repository": {"full_name": "x/r"}}):
            with self.subTest(other):
                self.retests("no run of a Lander batch", [batch(**other)])
        self.retests("no run of a Lander batch", [])

    def test_a_run_that_is_not_green(self):
        self.retests("in_progress", [batch(status="in_progress", conclusion=None)])
        for c in ("failure", "cancelled", "skipped", "timed_out", "neutral", None):
            self.retests("not a success", [batch(conclusion=c)])

    def test_one_red_run_among_green_ones(self):
        for runs in ([batch(id=1), batch(id=2, conclusion="failure")], [batch(id=2), batch(id=1, conclusion="failure")]):
            self.retests("not a success", runs)

    def test_a_job_that_did_not_succeed(self):
        for c in ("failure", "cancelled", "skipped", "neutral", "action_required", None):
            self.retests("'e2e (playwright, chromium)'", jobs=[*JOBS[:1], job("e2e (playwright, chromium)", c), *JOBS[2:]])
        self.retests("in_progress", jobs=[*JOBS, job("x", None, status="in_progress")])
        self.retests("is of bbbb", jobs=[*JOBS, job("x", head_sha="b" * 40)])

    def test_the_gate_and_docshots_must_be_there(self):
        for name in (GATE, DOCSHOTS):
            self.retests(f"no one job {name!r}", jobs=[j for j in JOBS if j["name"] != name])
            self.retests(f"{name!r}", jobs=[j for j in JOBS if j["name"] != name] + [job(name, "skipped")])
        self.retests("no one job", jobs=[])

    def test_an_answer_that_is_not_whole(self):
        for path_part, reason in (("/runs?", "2 runs of"), ("/jobs?", "has 2 jobs")):
            def get(path, part=path_part):
                doc = {"workflow_runs": [batch()], "total_count": 1} if "/runs?" in path else {"jobs": JOBS, "total_count": len(JOBS)}
                return {**doc, "total_count": 2} if part in path else doc
            retest, why = tag_gate.decide(MAIN, SHA, 1, REPO, "ci.yml", get)
            self.assertTrue(retest, why)
            self.assertIn(reason, why)

    def test_a_rerun_of_mains_run_tests(self):
        self.retests("somebody asked for the tests", attempt=2)
        self.assertEqual(self.asked, [])

    def test_lookup_errors(self):
        def boom(path):
            raise RuntimeError("gh api exited 1: HTTP 502")
        retest, why = tag_gate.decide(MAIN, SHA, 1, REPO, "ci.yml", boom)
        self.assertTrue(retest)
        self.assertIn("could not read the Lander's run", why)
        for bad in ({"message": "Not Found"}, [], None, {"total_count": 1, "workflow_runs": [{}]}):
            self.assertTrue(tag_gate.decide(MAIN, SHA, 1, REPO, "ci.yml", lambda path: bad)[0])


def workflow_jobs() -> dict[str, list[str]]:
    """ci.yml's jobs, each with its own job-level lines."""
    out, cur = {}, None
    text = (Path(__file__).resolve().parent.parent / ".github/workflows/ci.yml").read_text()
    for line in text[text.index("\njobs:\n") + 7:].splitlines():
        if line.startswith("  ") and line[2] not in " #" and line.endswith(":"):
            cur = out.setdefault(line.strip()[:-1], [])
        elif cur is not None and line.startswith("    ") and line[4] not in " #":
            cur.append(line.strip())
    return out


class TheLists(unittest.TestCase):
    """tag_gate.py's job names are ci.yml's: a job renamed there, or a test job
    whose skip would be forgiven, fails here."""

    def test_they_are_ci_ymls(self):
        jobs = workflow_jobs()
        self.assertGreater(len(jobs), 15)
        field = lambda j, k: next((l[len(k) + 2:] for l in jobs[j] if l.startswith(k + ": ")), "")  # noqa: E731
        self.assertEqual([field(j, "name") for j in ("publish-gate", "docshots")], list(tag_gate.MUST_SUCCEED))
        gated = {n.strip() for n in field("main-red", "needs").strip("[]").split(",")}
        self.assertIn("main-verdict", gated)
        # Off on a batch: exactly the jobs whose condition asks for main, a tag
        # or a pull request (publish-gate and the tests run on all of them).
        off = {j for j in jobs if "github.ref == 'refs/heads/main'" in field(j, "if") or "github.ref_type == 'tag'" in field(j, "if")
               or field(j, "if").startswith("${{ github.event_name == 'pull_request'")}
        self.assertEqual({field(j, "name") for j in off}, tag_gate.NOT_ON_A_BATCH)
        self.assertEqual(off & gated, {"main-verdict"})


def needs(verdict_result="success", retest="false", **jobs) -> dict:
    n = {"main-verdict": {"result": verdict_result, "outputs": {"retest": retest} if retest else {}}}
    for k, v in (jobs or {"test": "skipped", "e2e": "skipped"}).items():
        n[k] = {"result": v, "outputs": {}}
    return n


class Gate(unittest.TestCase):
    def passes(self, n):
        ok, lines = gate(n)
        self.assertTrue(ok, lines)

    def refuses(self, reason, n):
        ok, lines = gate(n)
        self.assertFalse(ok, lines)
        self.assertTrue(any(reason in l for l in lines), lines)

    def test_skipped_tests_behind_a_green_main_run(self):
        self.passes(needs())

    def test_every_job_succeeded_on_a_non_tag_run(self):
        self.passes(needs("skipped", None, test="success", e2e="success"))

    def test_every_job_succeeded_after_a_retest(self):
        self.passes(needs("success", "true", test="success", e2e="success"))

    def test_skip_without_a_decision(self):
        self.refuses("no earlier run vouched", needs("success", "true"))

    def test_skip_when_the_verdict_job_gave_no_answer(self):
        self.refuses("no earlier run vouched", needs("success", None))

    def test_skip_on_a_non_tag_run(self):
        self.refuses("no earlier run vouched", needs("skipped", None))

    def test_skip_when_the_verdict_job_failed(self):
        self.refuses("no earlier run vouched", needs("failure", "false", test="success", e2e="skipped"))

    def test_verdict_job_failed(self):
        self.refuses("REFUSED: main-verdict failure", needs("failure", None, test="success", e2e="success"))

    def test_a_failed_test_job(self):
        self.refuses("REFUSED: test: failure", needs("skipped", None, test="failure", e2e="success"))

    def test_a_cancelled_test_job(self):
        self.refuses("REFUSED: e2e: cancelled", needs(test="skipped", e2e="cancelled"))

    def test_verdict_job_not_needed(self):
        self.refuses("does not need", {"test": {"result": "success"}})


if __name__ == "__main__":
    unittest.main(verbosity=1)
