#!/usr/bin/env python3
"""leakscan.py's denylist: the keyed digest, the missing-key verdict, and
matching a name anywhere inside an identifier.

    python3 tests/leakscan_test.py

Every name here is synthetic (`widgetco`, `acme-widget`), and so is the key. The
expected digests are literals computed with `openssl dgst -sha256 -hmac`, not
with the code under test.
"""

from __future__ import annotations

import contextlib
import hashlib
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import leakscan  # noqa: E402

KEY = b"test-key-not-a-secret-0123456789abcdef"
OTHER_KEY = b"another-test-key-not-a-secret-987654321"

# printf '%s' widgetco | openssl dgst -sha256 -hmac test-key-not-a-secret-0123456789abcdef
WIDGETCO_HMAC = "117bba2bd689362f1391a6e709d409dc24e8da74700488a26031e9ade70c8c7f"
# printf '%s' widget-co | openssl dgst -sha256 -hmac test-key-not-a-secret-0123456789abcdef
WIDGET_CO_HMAC = "625b2e1e966e976c2baf0fc2e39c6b87a754285822068607f7e57e488f87d80a"

REHASH = HERE.parent / "scripts" / "leakscan-rehash.py"


def deny(*names: str, key: bytes = KEY) -> leakscan.Denylist:
    probe = leakscan.Denylist(key, [])
    return leakscan.Denylist(key, [probe.digest(n) for n in names])


class KeyedDigest(unittest.TestCase):
    def test_the_digest_is_hmac_sha256_of_the_normalised_name(self):
        d = leakscan.Denylist(KEY, [])
        self.assertEqual(d.digest("widgetco"), WIDGETCO_HMAC)
        # Case and `_` are folded before the HMAC, so these are one name.
        self.assertEqual(d.digest("Widget_Co"), WIDGET_CO_HMAC)

    def test_an_unkeyed_sha256_entry_matches_nothing(self):
        bare = hashlib.sha256(b"widgetco").hexdigest()
        self.assertEqual(leakscan.Denylist(KEY, [bare]).match("uses widgetco"), [])
        self.assertEqual(leakscan.Denylist(KEY, [WIDGETCO_HMAC]).match("uses widgetco"),
                         ["widgetco"])

    def test_a_list_made_with_another_key_matches_nothing(self):
        made_elsewhere = leakscan.Denylist(OTHER_KEY, []).digest("widgetco")
        self.assertNotEqual(made_elsewhere, WIDGETCO_HMAC)
        self.assertEqual(leakscan.Denylist(KEY, [made_elsewhere]).match("widgetco"), [])

    def test_a_short_key_is_refused(self):
        with self.assertRaises(leakscan.DenylistError):
            leakscan.leakscan_key({leakscan.LEAKSCAN_KEY_ENV: "short"})

    def test_whitespace_around_the_key_is_dropped(self):
        env = {leakscan.LEAKSCAN_KEY_ENV: KEY.decode() + "\n"}
        self.assertEqual(leakscan.leakscan_key(env), KEY)


class RehashScript(unittest.TestCase):
    def run_rehash(self, stdin: str, key: bytes | None):
        env = {k: v for k, v in os.environ.items() if k != leakscan.LEAKSCAN_KEY_ENV}
        if key is not None:
            env[leakscan.LEAKSCAN_KEY_ENV] = key.decode()
        return subprocess.run([sys.executable, str(REHASH)], input=stdin, env=env,
                              capture_output=True, text=True)

    def test_its_output_is_a_list_the_scanner_loads_and_matches(self):
        r = self.run_rehash("WidgetCo\n# a comment\n\nwidgetco\n", KEY)
        self.assertEqual(r.returncode, 0, r.stderr)
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "list.txt"
            path.write_text(r.stdout)
            digests = leakscan.load_denylist(path)
        self.assertEqual(digests, [WIDGETCO_HMAC])  # deduplicated after folding
        self.assertEqual(leakscan.Denylist(KEY, digests).match("X-Widgetco-Id"),
                         ["widgetco"])

    def test_no_key_is_refused_and_writes_nothing(self):
        r = self.run_rehash("widgetco\n", None)
        self.assertEqual(r.returncode, 2)
        self.assertEqual(r.stdout, "")

    def test_an_unreachable_name_is_refused_without_echoing_it(self):
        r = self.run_rehash("widgetco\nqzx\n", KEY)
        self.assertEqual(r.returncode, 2)
        self.assertEqual(r.stdout, "")
        self.assertIn("line 2", r.stderr)
        self.assertNotIn("qzx", r.stderr)


def ci_env(event: str, payload: dict | None = None, tmp: str | None = None) -> dict:
    env = {"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": event}
    if payload is not None:
        fd, name = tempfile.mkstemp(suffix=".json", dir=tmp)
        os.close(fd)
        path = Path(name)
        path.write_text(json.dumps(payload))
        env["GITHUB_EVENT_PATH"] = str(path)
    return env


def pr_payload(head: str | None, base: str = "owner/repo") -> dict:
    return {"repository": {"full_name": base},
            "pull_request": {"head": {"repo": {"full_name": head} if head else None}}}


class MissingKey(unittest.TestCase):
    def test_who_needs_the_key(self):
        with tempfile.TemporaryDirectory() as tmp:
            cases = [
                ({}, False),
                (ci_env("push"), True),
                (ci_env("workflow_dispatch"), True),
                (ci_env("pull_request", pr_payload("owner/repo"), tmp), True),
                (ci_env("pull_request", pr_payload("someone/fork"), tmp), False),
                (ci_env("pull_request", pr_payload(None), tmp), False),
                # An unreadable payload is NOT taken for a fork.
                (ci_env("pull_request"), True),
            ]
            for env, want in cases:
                with self.subTest(env=env):
                    self.assertEqual(leakscan.key_required(env)[0], want)

    def self_test(self, env: dict) -> tuple[int, str]:
        """The real self-test, with a well-formed DENIED_COUNT-entry list so the only
        thing varying between cases is the key and the environment."""
        digests = [f"{i:064x}" for i in range(1, leakscan.DENIED_COUNT + 1)]
        out = io.StringIO()
        with mock.patch.object(leakscan, "load_denylist", return_value=digests), \
                contextlib.redirect_stdout(out):
            rc = leakscan.self_test(env)
        leakscan.ACTIVE_DENYLIST = None
        return rc, out.getvalue()

    def test_ci_without_the_key_fails_closed(self):
        rc, out = self.self_test(ci_env("push"))
        self.assertEqual(rc, 2, out)
        self.assertIn(f"FAIL  {leakscan.LEAKSCAN_KEY_ENV} is not set", out)

    def test_a_local_run_without_the_key_warns_and_skips_only_that_check(self):
        rc, out = self.self_test({})
        self.assertEqual(rc, 0, out)
        self.assertIn(f"WARN  {leakscan.LEAKSCAN_KEY_ENV} is not set", out)
        self.assertIn("PASS  private-ip", out)  # the other rules still ran

    def test_ci_with_the_key_passes(self):
        env = ci_env("push")
        env[leakscan.LEAKSCAN_KEY_ENV] = KEY.decode()
        rc, out = self.self_test(env)
        self.assertEqual(rc, 0, out)
        self.assertIn("PASS  denied-identifier", out)

    def test_the_placeholder_list_fails(self):
        out = io.StringIO()
        with mock.patch.object(leakscan, "load_denylist", return_value=[]), \
                contextlib.redirect_stdout(out):
            rc = leakscan.self_test({leakscan.LEAKSCAN_KEY_ENV: KEY.decode()})
        leakscan.ACTIVE_DENYLIST = None
        self.assertEqual(rc, 2)
        self.assertIn("PLACEHOLDER", out.getvalue())


class AnywhereInTheIdentifier(unittest.TestCase):
    def test_a_one_word_name_is_found_anywhere_inside_an_identifier(self):
        d = deny("widgetco")
        for line in [
            'req.Header.Set("X-Widgetco-Token", t)',   # the middle of a header
            'host := "edge-widgetco"',                 # the tail of a compound
            "go build ./cmd/widgetcoctl",              # glued into a longer word
            "c := NewMyWidgetcoClient()",              # one camelCase word
            "WIDGETCO_URL=https://example.com",        # upper case, `_`
            "widgetco",
        ]:
            with self.subTest(line=line):
                self.assertEqual(d.match(line), ["widgetco"])

    def test_a_one_word_name_in_its_natural_camel_case_is_found(self):
        d = deny("widgetco")
        for line in [
            "c := NewWidgetCoClient()",   # a run of whole camelCase words
            "type WidgetCo struct{}",
            "var widgetCO = 1",
        ]:
            with self.subTest(line=line):
                self.assertEqual(d.match(line), ["widgetco"])

    def test_the_dictionary_is_not_read_by_the_denied_rule_only(self):
        with mock.patch.object(leakscan, "ACTIVE_DENYLIST", deny("widgetco")):
            dict_path = next(iter(leakscan.DENIED_EXEMPT_FILES))
            self.assertEqual(leakscan.scan_text("widgetcos", dict_path), [])
            self.assertEqual([f.rule for f in leakscan.scan_text("widgetcos", "x.go")],
                             ["denied-identifier"])
            # Every OTHER rule still reads it.
            self.assertEqual([f.rule for f in leakscan.scan_text("10.255." + "255.1", dict_path)],
                             ["private-ip"])

    def test_ordinary_names_that_only_spell_it_across_a_boundary_pass(self):
        d = deny("widgetco")
        for line in [
            "func TestWidgetCompanyRoute(t *testing.T)",  # across camelCase words
            "isWidgetCoordinate := true",
            'name = "widget-co"',                          # across a separator
            "widgetc",                                     # shorter
        ]:
            with self.subTest(line=line):
                self.assertEqual(d.match(line), [])

    def test_a_compound_name_needs_whole_segments(self):
        d = deny("acme-widget")
        self.assertEqual(d.match('id = "x-acme-widget-y"'), ["acme-widget"])
        self.assertEqual(d.match('id = "acme-widgets"'), [])

    def test_a_public_word_is_cut_out_before_the_walk(self):
        d = deny("widgetco")
        line = "import github.com/WidgetCorp/app and widgetcorp/app"
        self.assertEqual(d.match(line), ["widgetco"])  # the control: it is there
        with mock.patch.object(leakscan, "PUBLIC_WORDS", ("widgetcorp",)):
            self.assertEqual(deny("widgetco").match(line), [])


def count_digests(d: leakscan.Denylist, line: str) -> tuple[list[str], int]:
    """(what `line` matched, how many candidates the walk HMACed for it)."""
    real = d.digest
    calls = 0

    def counting(name: str) -> str:
        nonlocal calls
        calls += 1
        return real(name)

    with mock.patch.object(d, "digest", side_effect=counting):
        hits = d.match(line)
    return hits, calls


class TheWalkIsLinear(unittest.TestCase):
    """🔴 A long token must cost a walk linear in its length. The uncapped walk
    was quadratic in a token's words and held every candidate at once: one
    vendored minified file (a 9,655-character token of 3,298 camelCase words)
    took the whole scan to a 17 GiB peak, more memory than a hosted runner has,
    and the job went silent until the runner was lost."""

    WORDS = 600

    def test_a_long_camel_case_token_is_walked_in_linear_time(self):
        # 600 three-letter camelCase words: `Ab0Ab1Ab2…`, the shape of a
        # minified blob. Too short for the substring walk, so every candidate
        # counted is a camelCase run.
        filler = "".join(f"Ab{i % 10}" for i in range(self.WORDS))
        hits, calls = count_digests(deny("widgetco"), f"x = {filler}")
        self.assertEqual(hits, [])
        # Uncapped: 600*599/2 = 179,700 runs. Capped at DENIED_MAX_LEN (32), at
        # most 10 runs start at each word.
        self.assertLessEqual(calls, 10 * self.WORDS)

    def test_a_long_hyphenated_token_is_walked_in_linear_time(self):
        filler = "-".join(f"a{i % 10}" for i in range(self.WORDS))
        hits, calls = count_digests(deny("acme-widget"), f"x = {filler}")
        self.assertEqual(hits, [])
        # Uncapped: 179,700 runs. Capped at DENIED_MAX_COMPOUND_LEN (253): each
        # `aN-` adds 3 characters, so at most 84 runs start at each segment.
        self.assertLessEqual(calls, 84 * self.WORDS)

    def test_an_entry_inside_a_long_token_is_still_found(self):
        # INVARIANT GUARD, not regression coverage: the uncapped walk found
        # these too. It pins that the caps dropped no reachable entry.
        filler = "".join(f"Ab{i % 10}" for i in range(self.WORDS))
        self.assertEqual(deny("widgetco").match(f"{filler}WidgetCo{filler}"),
                         ["widgetco"])
        segs = "-".join(f"a{i % 10}" for i in range(self.WORDS))
        self.assertEqual(deny("acme-widget").match(f"{segs}-acme-widget-{segs}"),
                         ["acme-widget"])
        # The longest one-word entry there can be, reachable only as a run of
        # four whole camelCase words (no single word is long enough).
        word = "abcdefgh" * 4
        self.assertEqual(len(word), leakscan.DENIED_MAX_LEN)
        self.assertEqual(deny(word).match(f"{filler}{'Abcdefgh' * 4}{filler}"), [word])
        # The longest compound entry there can be, as a whole segment run.
        longest = "-".join(["abcd"] * 51)[:leakscan.DENIED_MAX_COMPOUND_LEN]
        self.assertEqual(len(longest), leakscan.DENIED_MAX_COMPOUND_LEN)
        self.assertEqual(deny(longest).match(f"x-{longest}-y"), [longest])

    def test_a_compound_entry_longer_than_the_walk_reaches_is_refused(self):
        ok = "-".join(["abcd"] * 51)[:leakscan.DENIED_MAX_COMPOUND_LEN]
        self.assertIsNone(leakscan.name_problem(ok))
        self.assertIsNotNone(leakscan.name_problem(ok + "e"))


class ScanProgress(unittest.TestCase):
    """🔴 The scan must name the file it is on while it is still on it: a run
    that only prints at the end says nothing about where it stopped."""

    def run_main(self, scan_seconds: float) -> str:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "slow.txt").write_text("nothing here\n")

            def slow_scan(text, path="<memory>"):
                if path == "slow.txt":
                    import time
                    time.sleep(scan_seconds)
                return []

            out = io.StringIO()
            with mock.patch.object(leakscan, "ROOT", root), \
                    mock.patch.object(leakscan, "self_test", return_value=0), \
                    mock.patch.object(leakscan, "partition_tracked_files",
                                      return_value=([root / "slow.txt"], [])), \
                    mock.patch.object(leakscan, "DENIED_EXEMPT_FILES", {}), \
                    mock.patch.object(leakscan, "scan_text", side_effect=slow_scan), \
                    mock.patch.object(leakscan, "HEARTBEAT_SECONDS", 0.05), \
                    mock.patch.object(leakscan, "SLOW_FILE_SECONDS", 0.2), \
                    contextlib.redirect_stdout(out):
                rc = leakscan.main([])
            self.assertEqual(rc, 0, out.getvalue())
            return out.getvalue()

    def test_a_file_still_being_scanned_is_named_and_a_slow_one_is_timed(self):
        out = self.run_main(0.4)
        self.assertIn("== SCANNING: 1 file(s) ==", out)
        self.assertIn("STILL SCANNING  slow.txt", out)
        self.assertIn("SLOW  slow.txt:", out)
        self.assertIn("scanned 1 of 1 file(s)", out)

    def test_a_fast_file_is_not_called_slow(self):
        out = self.run_main(0.0)
        self.assertNotIn("SLOW", out)
        self.assertNotIn("STILL SCANNING", out)


if __name__ == "__main__":
    unittest.main()
