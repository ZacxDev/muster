#!/usr/bin/env bash
# The muster package installs, runs as muster-mirror, removes cleanly, and
# TAKES OVER FROM THE OLD TWO-PACKAGE LAYOUT (docs/design/three-components.md,
# PR 3), as a person's package manager runs it: in a Debian container (dpkg)
# and a Fedora container (rpm).
#
#   tests/packages-upgrade-test.sh <dist-dir> [<version>]     (CI: release-dry-run)
#
# <dist-dir> holds scripts/release-build.sh's assets (muster_linux_amd64.deb
# and .rpm); <version> is the version they were built with (default 0.0.0).
#
# For each format:
#   * FRESH: the package alone installs /usr/bin/muster and /usr/bin/muster-mirror,
#     a symlink to it; `muster --version` and `muster-mirror -version` (the
#     host role, by argv[0]) report <version>; it recommends tmux; removing it
#     removes both;
#   * UPGRADE: the old layout — release OLD_RELEASE's `muster` AND
#     `muster-mirror` packages, downloaded and checked against that release's
#     own checksums.txt — then this package: the muster-mirror package is gone
#     (dpkg: Conflicts + Replaces; rpm: Obsoletes), /usr/bin/muster-mirror is
#     this package's symlink and reports <version>, and removing muster leaves
#     nothing behind. <version> 0.0.0 is OLDER than OLD_RELEASE, so the upgrade
#     is installed as a downgrade (dpkg allows it; rpm needs --oldpackage):
#     what is under test is the replacement of muster-mirror, which no version
#     bound decides (deploy/packaging/nfpm.yaml).
#
# OLD_RELEASE (default 0.310.0): a release with the two-package layout, pinned
# so the test does not move as releases are cut.
# Needs docker, curl, sha256sum. Exit 0 all pass; 1 a case failed; 2 harness error.
set -euo pipefail

[ $# -ge 1 ] && [ $# -le 2 ] || { echo "usage: $0 <dist-dir> [<version>]" >&2; exit 2; }
DIST="$(cd "$1" && pwd)"; VERSION="${2:-0.0.0}"
OLD_RELEASE="${OLD_RELEASE:-0.310.0}"
for f in muster_linux_amd64.deb muster_linux_amd64.rpm; do
  [ -f "$DIST/$f" ] || { echo "packages-upgrade-test: no $DIST/$f" >&2; exit 2; }
done
for t in docker curl sha256sum; do command -v "$t" >/dev/null || { echo "packages-upgrade-test: no $t" >&2; exit 2; }; done

old="$(mktemp -d)"; trap 'rm -rf "$old"' EXIT
base="https://github.com/ZacxDev/muster/releases/download/v$OLD_RELEASE"
for f in checksums.txt muster_linux_amd64.deb muster-mirror_linux_amd64.deb muster_linux_amd64.rpm muster-mirror_linux_amd64.rpm; do
  curl -fsSL -o "$old/$f" "$base/$f" || { echo "packages-upgrade-test: could not download $base/$f" >&2; exit 2; }
done
(cd "$old" && sha256sum --check --ignore-missing --quiet checksums.txt) ||
  { echo "packages-upgrade-test: release $OLD_RELEASE's packages do not match its checksums.txt" >&2; exit 2; }

# The cases run inside the container, as root (the package manager's own
# user); each failure is one "FAIL" line, each pass one "ok" line, counted below.
common='
set -u
fails=0; passes=0
ok() { echo "ok   [$FMT] $1"; passes=$((passes + 1)); }
bad() { echo "FAIL [$FMT] $1"; fails=$((fails + 1)); }
check() { if eval "$2"; then ok "$1"; else bad "$1"; fi; }
layout() { # <when>: the one binary and its symlink, each reporting VERSION
  check "$1: /usr/bin/muster-mirror is a symlink to muster" "[ \"\$(readlink /usr/bin/muster-mirror)\" = muster ]"
  check "$1: muster --version reports $VERSION" "/usr/bin/muster --version 2>&1 | grep -q \"$VERSION\""
  check "$1: muster-mirror -version is the host role at $VERSION" "/usr/bin/muster-mirror -version 2>&1 | grep -q \"^muster-mirror $VERSION \""
  check "$1: muster host -version is the host role at $VERSION" "/usr/bin/muster host -version 2>&1 | grep -q \"^muster-mirror $VERSION \""
}
gone() { # <when>
  check "$1: /usr/bin/muster and /usr/bin/muster-mirror are gone" "[ ! -e /usr/bin/muster ] && [ ! -L /usr/bin/muster-mirror ] && [ ! -e /usr/bin/muster-mirror ]"
}
'

deb_cases='
FMT=deb
installed() { [ "$(dpkg-query -W -f="\${db:Status-Abbrev}" "$1" 2>/dev/null)" = "ii " ]; }
# --- fresh
dpkg -i /dist/muster_linux_amd64.deb >/tmp/fresh.log 2>&1 || { cat /tmp/fresh.log; bad "fresh: dpkg -i muster"; }
layout fresh
check "fresh: /usr/bin/muster-mirror belongs to the muster package" "dpkg -S /usr/bin/muster-mirror 2>/dev/null | grep -q \"^muster: \""
check "fresh: it recommends tmux" "[ \"\$(dpkg-query -W -f=\"\\\${Recommends}\" muster)\" = tmux ]"
dpkg -r muster >/dev/null 2>&1 || bad "fresh: dpkg -r muster"
gone "fresh, removed"
# --- upgrade from the two packages
dpkg -i /old/muster_linux_amd64.deb /old/muster-mirror_linux_amd64.deb >/tmp/old.log 2>&1 || { cat /tmp/old.log; bad "old layout installs"; }
check "old layout: both packages installed" "installed muster && installed muster-mirror"
check "old layout: /usr/bin/muster-mirror is the old package s own file" "[ -f /usr/bin/muster-mirror ] && [ ! -L /usr/bin/muster-mirror ]"
dpkg -i /dist/muster_linux_amd64.deb >/tmp/up.log 2>&1 || { cat /tmp/up.log; bad "upgrade: dpkg -i muster over the old layout"; }
check "upgrade: the muster-mirror package is removed" "! installed muster-mirror"
check "upgrade: muster is installed" "installed muster"
layout upgrade
dpkg -r muster >/dev/null 2>&1 || bad "upgrade: dpkg -r muster"
gone "upgrade, removed"
echo "RESULT $passes $fails"
'

rpm_cases='
FMT=rpm
installed() { rpm -q "$1" >/dev/null 2>&1; }
# --- fresh
rpm -i /dist/muster_linux_amd64.rpm >/tmp/fresh.log 2>&1 || { cat /tmp/fresh.log; bad "fresh: rpm -i muster"; }
layout fresh
check "fresh: /usr/bin/muster-mirror belongs to the muster package" "rpm -qf /usr/bin/muster-mirror | grep -q \"^muster-$VERSION\""
check "fresh: it recommends tmux" "[ \"\$(rpm -q --recommends muster)\" = tmux ]"
check "fresh: it provides muster-mirror" "rpm -q --whatprovides muster-mirror | grep -q \"^muster-$VERSION\""
rpm -e muster >/dev/null 2>&1 || bad "fresh: rpm -e muster"
gone "fresh, removed"
# --- upgrade from the two packages
rpm -i /old/muster_linux_amd64.rpm /old/muster-mirror_linux_amd64.rpm >/tmp/old.log 2>&1 || { cat /tmp/old.log; bad "old layout installs"; }
check "old layout: both packages installed" "installed muster && installed muster-mirror"
check "old layout: /usr/bin/muster-mirror is the old package s own file" "[ -f /usr/bin/muster-mirror ] && [ ! -L /usr/bin/muster-mirror ]"
rpm -U --oldpackage /dist/muster_linux_amd64.rpm >/tmp/up.log 2>&1 || { cat /tmp/up.log; bad "upgrade: rpm -U muster over the old layout"; }
check "upgrade: the muster-mirror package is removed" "! installed muster-mirror"
check "upgrade: muster is installed" "installed muster"
layout upgrade
rpm -e muster >/dev/null 2>&1 || bad "upgrade: rpm -e muster"
gone "upgrade, removed"
echo "RESULT $passes $fails"
'

total_pass=0; total_fail=0
run() { # <image> <cases>
  local out
  out="$(docker run --rm -e VERSION="$VERSION" -v "$DIST:/dist:ro" -v "$old:/old:ro" "$1" sh -c "$common$2" 2>&1)" || true
  printf '%s\n' "$out" | grep -v '^RESULT '
  local r; r="$(printf '%s\n' "$out" | sed -n 's/^RESULT //p')"
  [ -n "$r" ] || { echo "FAIL $1: the cases did not finish"; total_fail=$((total_fail + 1)); return; }
  total_pass=$((total_pass + ${r% *})); total_fail=$((total_fail + ${r#* }))
}
run debian:bookworm-slim "$deb_cases"
run fedora:42 "$rpm_cases"

echo "packages-upgrade-test: $total_pass passed, $total_fail failed (old layout: release $OLD_RELEASE)"
# Positive control on the count: 16 deb cases and 17 rpm cases (a case that
# never runs cannot pass).
[ "$total_fail" -eq 0 ] && [ "$total_pass" -eq 33 ]
