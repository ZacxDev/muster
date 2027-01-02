#!/usr/bin/env python3
"""What deploy/docker-compose.yml publishes on the host, in every auth mode.

  python3 tests/compose_ports_test.py        (docker compose on PATH; CI's test job, shard 0)

🔴 ONLY THE BROWSER LISTENER IS EVER PUBLISHED BEYOND LOOPBACK. The main port
(8105) serves every machine credential (the hook token, mirror hosts, agents,
flow runners, plugins), so it is published on 127.0.0.1 only, for this
machine's own CLI, hooks and muster-mirror, unless MUSTER_MACHINE_BIND opts it
onto another (private) address. The browser listener (8107) is the one
MUSTER_BIND exposes.

Every case reads `docker compose config` (the file as Compose resolves it, every
profile on), never the file's text, and compares the WHOLE ledger of published
ports per mode: (service, container port, host address, host port). So it goes
red if the main port is published beyond loopback, if any other service or port
is published, and if the browser listener goes missing.

COMPOSE_FILE_UNDER_TEST runs the same cases against another copy of the file
(that is how each was shown to fail before its fix).
"""
import glob
import json
import os
import shutil
import subprocess
import tempfile
import unittest

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
FILE = os.environ.get("COMPOSE_FILE_UNDER_TEST", os.path.join(ROOT, "deploy", "docker-compose.yml"))
# The add-ons beside it (addons/*.yml: the chief's container, three components
# PR 5c), read with it, so a port one of them published is seen too.
ADDONS = sorted(glob.glob(os.path.join(os.path.dirname(FILE), "addons", "*.yml")))

MAIN, BROWSER = 8105, 8107

# The auth modes, as .env lines (docs/features.md#accounts for gotrue).
MODES = {
    "password": {},
    "gotrue": {
        "MUSTER_AUTH_MODE": "gotrue",
        "MUSTER_GOTRUE_URL": "http://gotrue.example.test:9999",
        "MUSTER_GOTRUE_JWT_SECRET": "x" * 40,
        "MUSTER_DIRECT_CLIENTS": "1",
    },
}


def compose(env_lines, *args):
    """`docker compose -f FILE <args>` with exactly env_lines as its .env and
    nothing of this shell's environment (env -i), as a clone runs it."""
    with tempfile.NamedTemporaryFile("w", suffix=".env", delete=False) as f:
        f.write("".join(f"{k}={v}\n" for k, v in env_lines.items()))
        envfile = f.name
    try:
        env = {k: os.environ[k] for k in ("PATH", "HOME", "DOCKER_HOST") if k in os.environ}
        files = [a for f in [FILE, *ADDONS] for a in ("-f", f)]
        p = subprocess.run(["docker", "compose", *files, "--env-file", envfile, "-p", "muster-ports-test", *args],
                           capture_output=True, text=True, env=env)
    finally:
        os.unlink(envfile)
    if p.returncode != 0:
        raise AssertionError(f"docker compose {' '.join(args)} failed: {p.stderr}")
    return p.stdout


def resolved(env_lines):
    """The file as Compose resolves it, with every profile it has on."""
    profiles = compose(env_lines, "config", "--profiles").split()
    args = []
    for p in profiles:
        args += ["--profile", p]
    return json.loads(compose(env_lines, *args, "config", "--format", "json")), profiles


def ledger(cfg):
    """Every published port: (service, container port, host address, host port)."""
    out = set()
    for name, svc in (cfg.get("services") or {}).items():
        if svc.get("network_mode") == "host":
            out.add((name, "network_mode: host", "", ""))
        for p in svc.get("ports") or []:
            out.add((name, int(p["target"]), p.get("host_ip", "0.0.0.0"), str(p.get("published", ""))))
    return out


@unittest.skipUnless(shutil.which("docker"), "docker is not on PATH")
class OnlyTheBrowserListenerLeavesLoopback(unittest.TestCase):

    def check(self, extra, want):
        n = 0
        for mode, lines in MODES.items():
            with self.subTest(mode=mode, env=extra):
                cfg, profiles = resolved({**lines, **extra})
                # Instrument check: every profile was on and every add-on read
                # (their services are in the resolved file), so a port one of
                # them published is seen.
                self.assertGreaterEqual(len(profiles), 3, f"only profiles {profiles}")
                for s in ("chief", "s3"):
                    self.assertIn(s, cfg["services"], f"profile service {s} missing: the walk would not see its ports")
                self.assertEqual(ledger(cfg), want)
                env = cfg["services"]["muster"]["environment"]
                # The published numbers ARE the listeners muster is told to open.
                self.assertEqual(env.get("MUSTER_PORT"), str(MAIN))
                self.assertEqual(env.get("MUSTER_BROWSER_PORT"), str(BROWSER))
                n += 1
        self.assertEqual(n, len(MODES), "instrument check: a mode was skipped")

    def test_by_default_both_are_on_loopback_only(self):
        self.check({}, {("muster", MAIN, "127.0.0.1", str(MAIN)), ("muster", BROWSER, "127.0.0.1", str(BROWSER))})

    def test_exposing_muster_exposes_only_the_browser_listener(self):
        self.check({"MUSTER_BIND": "0.0.0.0"},
                   {("muster", MAIN, "127.0.0.1", str(MAIN)), ("muster", BROWSER, "0.0.0.0", str(BROWSER))})

    def test_the_host_ports_move_and_the_machine_port_stays(self):
        self.check({"MUSTER_BIND": "0.0.0.0", "MUSTER_HTTP_PORT": "18105", "MUSTER_BROWSER_HOST_PORT": "443"},
                   {("muster", MAIN, "127.0.0.1", "18105"), ("muster", BROWSER, "0.0.0.0", "443")})

    def test_the_machine_port_leaves_loopback_only_by_its_own_opt_in(self):
        # Positive control on the instrument too: a non-loopback machine port
        # IS seen, so the cases above would see one.
        self.check({"MUSTER_MACHINE_BIND": "100.64.0.5"},
                   {("muster", MAIN, "100.64.0.5", str(MAIN)), ("muster", BROWSER, "127.0.0.1", str(BROWSER))})


if __name__ == "__main__":
    unittest.main(verbosity=2)
