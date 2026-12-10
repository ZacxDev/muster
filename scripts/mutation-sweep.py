#!/usr/bin/env python3
"""A scoped mutation sweep over the secret redactor and the untrusted-text fence.

    nice -n19 ionice -c3 python3 scripts/mutation-sweep.py            # every mutant
    nice -n19 ionice -c3 python3 scripts/mutation-sweep.py redact-u   # ids starting so

Each mutant is one exact text substitution in one file of internal/redact or
internal/fence. The sweep writes it, runs THAT package's tests once
(`go test -count=1 -v`, GOFLAGS=-p=2), restores the file, and prints KILLED
(with the failing tests) or SURVIVED.

🔴 THE SWEEP VOUCHES FOR ITSELF BEFORE ANY VERDICT COUNTS, because a harness
wired to nothing reports SURVIVED exactly the way a weak test suite does:

  - the pristine packages must pass with at least one `--- PASS` and no
    `--- FAIL`/`--- SKIP` (no Postgres here; a skip means the wrong tests ran);
  - every pattern must occur EXACTLY ONCE in its file (a count of 0 is a
    mutant that silently no longer applies after the code moved; 2 is a
    mutant of the wrong occurrence);
  - each mutated build must compile, or the mutant is INVALID, never KILLED;
  - the positive control (`pc-*`) must be KILLED, or the run aborts;
  - every file must be sha256-identical afterwards, restored in a finally.

Go's build cache is keyed on content, not mtime, so a same-length edit in
the same second cannot run stale code the way a .pyc can.

It touches no database and no network. It is NOT a CI gate: it is the
instrument behind a test written to kill a survivor, kept so the next change
to these packages can be swept the same way.

Exit codes: 0 every mutant killed, 1 a mutant survived or was invalid,
2 the harness could not vouch for itself.
"""

from __future__ import annotations

import hashlib
import os
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
R = "internal/redact/redact.go"
F = "internal/fence/fence.go"
FIT = "internal/fence/fit.go"

# (id, file, old, new). The old text must occur exactly once in the file.
MUTANTS: list[tuple[str, str, str, str]] = [
    # Positive control: GitHub's ghp_ prefix forgotten.
    ("pc-prefix-ghp", R, "gh[pousr]_", "gh[ousr]_"),
    # The redactor (Secrets): the value side.
    ("redact-bearer-digit-guard", R, "if !strings.ContainsFunc(sub[2], unicode.IsDigit) {", "if false {"),
    ("redact-u-without-colon", R, 'if strings.EqualFold(sub[2], "-u") && !strings.Contains(sub[4], ":") {', 'if strings.EqualFold(sub[2], "-u") && false {'),
    ("redact-flag-remark", R, "if strings.HasPrefix(sub[4], Mark) {", "if false {"),
    ("redact-aws-len", R, "if len(m) != 40 || !hasUpperLowerDigit(m) {", "if len(m) < 40 || !hasUpperLowerDigit(m) {"),
    ("redact-aws-mixed-case", R, "return up && low && dig", "return (up || low) && dig"),
    # The key rule (HasSecretValue): credential keys and literals.
    ("key-existingsecret", R, 'if strings.HasPrefix(k, "existingsecret") {', "if false {"),
    ("key-passphrase-word", R, '"password", "passwd", "passphrase", "pwd", "secret", "token", "apikey",', '"password", "passwd", "pwd", "secret", "token", "apikey",'),
    ("literal-yaml-booleans", R, 'case "null", "~", "true", "false", "yes", "no", "on", "off":', 'case "null", "~", "true", "false":'),
    ("literal-block-scalar", R, "return true // a block scalar", "return false // a block scalar"),
    ("literal-number", R, "if reNumber.MatchString(v) {", "if false {"),
    ("literal-url", R, "return false // a URL", "return true // a URL"),
    ("literal-sops", R, '"%{", "{", "*", "<", "ENC["} {', '"%{", "{", "*", "<"} {'),
    ("code-needs-quotes", R, "if code && !quoted {", "if code && quoted {"),
    # literalSecret: a credential-NAMED value that must itself look secret.
    ("secret-min-length", R, "const minLiteralSecret = 12", "const minLiteralSecret = 8"),
    ("secret-entropy", R, "return letter && other && entropy(v) >= 2.5", "return letter && other && entropy(v) >= 1.5"),
    ("secret-letter-and-other", R, "return letter && other && entropy(v) >= 2.5", "return (letter || other) && entropy(v) >= 2.5"),
    ("secret-uuid", R, "if reUUID.MatchString(v) {\n\t\treturn true", "if reUUID.MatchString(v) {\n\t\treturn false"),
    # The env pair rule (HasSecretPairIn).
    ("pair-needs-credkey", R, "credKey(unquote(it.name)) && pairLiteral(it.value)", "pairLiteral(it.value)"),
    ("pair-changed-line", R, "changed == nil || (i < len(changed) && changed[i])", "changed == nil || i < len(changed)"),
    ("unquote-comment", R, 'if i := strings.Index(v, " #"); i >= 0 {\n\t\tv = strings.TrimSpace(v[:i])\n\t}\n\treturn v\n}', "return v\n}"),
    # The fence.
    ("fence-nonce-mismatch", F, "if c == nil || c[1] != m[1] || c[2] != m[2] {", "if c == nil || c[1] != m[1] {"),
    ("fence-sanitize-unsafe", F, "case Unsafe(r):", "case false && Unsafe(r):"),
    ("fence-line-separators", F, "case unicode.In(r, unicode.Zl, unicode.Zp):\n\t\treturn true", "case unicode.In(r, unicode.Zl, unicode.Zp):\n\t\treturn false"),
    ("fence-render-nonce", F, "line = nonceRE.ReplaceAllLiteralString(line, NoncePlaceholder)", "_ = nonceRE"),
    ("fence-weburl-userinfo", F, "|| p.Host == \"\" || p.User != nil {", "|| p.Host == \"\" {"),
    ("fit-rune-start", FIT, "for mid > lo && !utf8.RuneStart(raw[mid]) {", "for false && mid > lo && !utf8.RuneStart(raw[mid]) {"),
]


def sha(p: Path) -> str:
    return hashlib.sha256(p.read_bytes()).hexdigest()


ENV = dict(os.environ, GOFLAGS="-p=2")


def run(pkg: str) -> tuple[list[str], int, bool, str]:
    p = subprocess.run(["go", "test", "-count=1", "-v", pkg], cwd=ROOT, env=ENV, capture_output=True, text=True)
    out = p.stdout + p.stderr
    lines = out.splitlines()
    failed = [l.split()[2] for l in lines if l.lstrip().startswith("--- FAIL") and l.startswith("--- FAIL")]
    passed = sum(1 for l in lines if l.startswith("--- PASS"))
    broken = p.returncode != 0 and not failed  # a build or setup failure, not a test verdict
    if any(l.startswith("--- SKIP") for l in lines):
        broken = True
    return failed, passed, broken, out


def main() -> int:
    only = sys.argv[1:]
    chosen = [m for m in MUTANTS if not only or any(m[0].startswith(o) for o in only)]
    if not any(m[0].startswith("pc-") for m in chosen):
        chosen.insert(0, MUTANTS[0])
    pkgs = sorted({"./" + os.path.dirname(m[1]) + "/" for m in chosen})
    for pkg in pkgs:
        failed, passed, broken, out = run(pkg)
        if failed or broken or passed == 0:
            print(f"HARNESS: pristine {pkg} is not green (pass={passed} fail={failed} broken={broken})\n{out[-2000:]}")
            return 2
        print(f"pristine {pkg}: {passed} PASS, 0 FAIL, 0 SKIP")
    for mid, rel, old, new in chosen:
        n = (ROOT / rel).read_text().count(old)
        if n != 1:
            print(f"HARNESS: {mid}: pattern occurs {n} times in {rel}, not once")
            return 2
    hashes = {rel: sha(ROOT / rel) for _, rel, _, _ in chosen}
    survived = invalid = killed = 0
    try:
        for mid, rel, old, new in chosen:
            path = ROOT / rel
            orig = path.read_bytes()
            try:
                path.write_text(orig.decode().replace(old, new))
                failed, _, broken, _ = run("./" + os.path.dirname(rel) + "/")
            finally:
                path.write_bytes(orig)
            if broken and not failed:
                invalid += 1
                print(f"{mid}\tINVALID (did not build, or a test skipped)")
            elif failed:
                killed += 1
                print(f"{mid}\tKILLED\t{','.join(failed)}")
            else:
                survived += 1
                print(f"{mid}\tSURVIVED")
                if mid.startswith("pc-"):
                    print("HARNESS: the positive control survived: the sweep is not observing the tests")
                    return 2
    finally:
        for rel, h in hashes.items():
            if sha(ROOT / rel) != h:
                print(f"HARNESS: {rel} was not restored")
                return 2
    print(f"total={len(chosen)} killed={killed} survived={survived} invalid={invalid}; sources sha256-identical")
    return 0 if survived == 0 and invalid == 0 else 1


if __name__ == "__main__":
    sys.exit(main())
