#!/usr/bin/env bash
# Build the exact asset set a muster GitHub Release publishes, into dist/.
#
#   scripts/release-build.sh <version>        e.g. 1.2.3 or v1.2.3
#   DIST=/some/dir scripts/release-build.sh 1.2.3
#
# The release job in .github/workflows/ci.yml runs THIS script on a vX.Y.Z tag
# and uploads dist/* as the release's assets; the `release-dry-run` job runs it
# on every pull request with a placeholder version. So what a tag publishes is
# what a pull request already built — there is no second recipe to drift.
#
# Assets (ARCH = amd64|arm64; docs/releases.md lists them for people, and
# tests/release_platforms_test.py holds that list and `expected` below equal):
#   muster_<os>_<arch>.tar.gz            the one binary (linux, darwin): the client,
#                                        `muster host` (the per-machine daemon that
#                                        was muster-mirror) and `muster server`
#   muster-mirror_<os>_<arch>.tar.gz     THE SAME BINARY under its old name, for the
#                                        deprecation period: an older install.sh
#                                        joining this release's hub downloads it, and
#                                        a binary invoked as muster-mirror runs
#                                        `muster host` (docs/design/three-components.md,
#                                        PR 3). The bytes are checked to be equal
#   muster_windows_<arch>.zip            the CLI on Windows (muster.exe). The host and
#                                        server roles are not in it: the host drives
#                                        tmux, which Windows does not have (under WSL,
#                                        use the linux build)
#   muster_linux_<arch>.deb / .rpm       the one package (deploy/packaging/nfpm.yaml,
#                                        built by nfpm): /usr/bin/muster and the
#                                        /usr/bin/muster-mirror symlink; recommends
#                                        tmux; provides and replaces the
#                                        muster-mirror package older releases published
#   muster.rb, muster-mirror.rb          Homebrew formulas (muster depends on tmux and
#                                        links muster-mirror; muster-mirror is a
#                                        deprecated alias that depends on muster), and
#   muster.json                          the Scoop manifest, GENERATED from this
#                                        release's checksums (scripts/release-manifests.py);
#                                        attached to the release, not published to a
#                                        tap or bucket
#   docker-compose.yml                   deploy/docker-compose.yml, its image default
#                                        stamped with <version>
#                                        (scripts/stamp-compose-version.sh): with no
#                                        .env it runs this release
#   env.example                          deploy/.env.example, MUSTER_VERSION filled in
#                                        (save it as .env — see below)
#   muster-<version>.tgz                 the Helm chart (charts/muster), its `version`
#                                        AND `appVersion` set to <version> — so the
#                                        chart's default image tag is this release's
#                                        (docs/kubernetes.md)
#   install.sh                           deploy/install.sh, its release stamped:
#                                        `curl -fsSL <release>/install.sh | sh`
#   INSTALL.md                           the agent install guide, its release stamped
#                                        (MI_GUIDE_RELEASE), so the guide the one
#                                        prompt downloads (.../latest/download/INSTALL.md)
#                                        installs the release it came with
#   checksums.txt                        sha256 of every file above
#
# ⚠ NO SEPARATE SERVER ASSET. The supported way to run the server is the
# container image (ghcr.io/<owner>/muster:<version>, run by docker-compose.yml).
# The muster archives' binary does carry the server role (`muster server`,
# docs/design/three-components.md, PR 2), stamped below like the image's, but
# running it outside a container is not a documented install path.
#
# 🔴 THE ENV FILE IS PUBLISHED AS `env.example`, WITHOUT THE LEADING DOT. GitHub
# renames a release asset whose name starts with a period (it does not keep
# `.env.example`), so the only download URL that can be documented in advance is
# .../releases/download/vX.Y.Z/env.example. Download it as `.env`.
#
# Version stamps (each role's own version flag prints <version>):
#   muster         -X main.buildVersion (+ main.buildRevision = git sha)
#                                                 `muster --version`, and the
#                                                 host role (`muster host -version`,
#                                                 and `muster-mirror -version`)
#                  -X …/internal/api.BuildVersion  the server role (/health),
#                                                 as the image stamps it
#
# 🔴 THE SCRIPT VERIFIES ITS OWN OUTPUT BEFORE IT EXITS 0: the asset set must be
# EXACTLY the list above (nothing missing, nothing extra), checksums.txt must
# verify, every archive must hold its one binary, and every binary this host
# can execute must print the version. A release that uploads "whatever landed
# in dist/" is a release nobody checked.
#
# BINARY_SUMS=<file>: also write the sha256 of every built binary (the files
# inside the archives and packages) there, one `<sha256>  <dir>` line each,
# for the release job's provenance attestation of each binary
# (actions/attest-build-provenance `subject-checksums`).
#
# NFPM=<path>: the nfpm binary to use; unset, nfpm $NFPM_VERSION is built with
# `go install` (Go's checksum database verifies the module).
#
# REPO=<owner/name> (default $GITHUB_REPOSITORY, else ZacxDev/muster): the
# repository the formulas' and the manifest's download URLs name.
#
# Needs: go, GNU tar, gzip, sha256sum, python3. Exit 0 ok, 1 a check failed, 2 usage.
set -euo pipefail

die() { echo "release-build: $1" >&2; exit "${2:-1}"; }

[ $# -eq 1 ] || die "usage: $0 <version>   (X.Y.Z, a leading v is stripped)" 2
VERSION="${1#v}"
[[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "version '$1' is not X.Y.Z" 2

# CDPATH unset: with it exported, `cd` to a relative path PRINTS the directory,
# and ROOT became two lines (measured: every `make` target here broke).
ROOT="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
DIST="${DIST:-$ROOT/dist}"
REV="$(git -C "$ROOT" rev-parse --short=7 HEAD 2>/dev/null || echo unknown)"
# Reproducible archive metadata: the commit's own time, not the build's.
SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(git -C "$ROOT" log -1 --format=%ct 2>/dev/null || echo 0)}"

for tool in go tar gzip sha256sum python3; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH" 2
done
tar --version 2>/dev/null | grep -q 'GNU tar' || die "GNU tar is required (reproducible --sort/--mtime)" 2

[ -f "$ROOT/deploy/docker-compose.yml" ] || die "deploy/docker-compose.yml is missing" 2
[ -f "$ROOT/deploy/.env.example" ] || die "deploy/.env.example is missing" 2
[ -f "$ROOT/charts/muster/Chart.yaml" ] || die "charts/muster/Chart.yaml is missing" 2
[ -f "$ROOT/deploy/install.sh" ] || die "deploy/install.sh is missing" 2
[ -f "$ROOT/INSTALL.md" ] || die "INSTALL.md is missing" 2
[ -f "$ROOT/deploy/packaging/nfpm.yaml" ] || die "deploy/packaging/nfpm.yaml is missing" 2
REPO="${REPO:-${GITHUB_REPOSITORY:-ZacxDev/muster}}"
# The newest nfpm whose go.mod asks for no newer Go than this repository's.
NFPM_VERSION=v2.46.0

rm -rf "$DIST"
mkdir -p "$DIST"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

OSES=(linux darwin)
ARCHES=(amd64 arm64)

# build <os> <arch>: the one binary, as $WORK/muster_<os>_<arch>/muster.
build() {
  local os="$1" arch="$2"
  local out="$WORK/muster_${os}_${arch}"
  mkdir -p "$out"
  echo "build: muster $os/$arch"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
    go -C "$ROOT" build -trimpath -ldflags="-s -w -X main.buildVersion=$VERSION -X main.buildRevision=$REV -X github.com/ZacxDev/muster/internal/api.BuildVersion=$VERSION" \
    -o "$out/muster" ./cmd/muster
  cp "$ROOT/LICENSE" "$ROOT/README.md" "$out/"
}
# archive <name> <os> <arch>: $DIST/<name>_<os>_<arch>.tar.gz holding the one
# binary as <name>. muster-mirror's is a COPY of the same bytes, not a
# symlink: an older install.sh extracts the member `muster-mirror` and copies
# it into place, and the binary runs `muster host` under that name.
archive() {
  local name="$1" os="$2" arch="$3"
  local out="$WORK/${name}_${os}_${arch}"
  if [ "$name" != muster ]; then
    mkdir -p "$out"
    cp "$WORK/muster_${os}_${arch}/muster" "$out/$name"
    cp "$ROOT/LICENSE" "$ROOT/README.md" "$out/"
  fi
  tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$SOURCE_DATE_EPOCH" \
    -C "$out" -cf - "$name" LICENSE README.md | gzip -n -9 > "$DIST/${name}_${os}_${arch}.tar.gz"
}

for os in "${OSES[@]}"; do
  for arch in "${ARCHES[@]}"; do
    build "$os" "$arch"
    archive muster "$os" "$arch"
    archive muster-mirror "$os" "$arch"
  done
done

# The CLI on Windows, as a zip (what Windows opens natively and Scoop installs).
# python3's zipfile, not `zip`: each entry's time is SOURCE_DATE_EPOCH in UTC
# and its mode is fixed, so the bytes depend on neither the clock, the time
# zone nor the umask (`zip` stores local time).
for arch in "${ARCHES[@]}"; do
  out="$WORK/muster_windows_${arch}"
  mkdir -p "$out"
  echo "build: muster windows/$arch"
  CGO_ENABLED=0 GOOS=windows GOARCH="$arch" \
    go -C "$ROOT" build -trimpath -ldflags="-s -w -X main.buildVersion=$VERSION -X main.buildRevision=$REV" -o "$out/muster.exe" ./cmd/muster
  cp "$ROOT/LICENSE" "$ROOT/README.md" "$out/"
  python3 - "$DIST/muster_windows_${arch}.zip" "$SOURCE_DATE_EPOCH" "$out" muster.exe LICENSE README.md <<'PY'
import sys, time, zipfile
dst, epoch, src, *names = sys.argv[1:]
stamp = time.gmtime(max(int(epoch), 315532800))[:6]  # a zip's clock starts in 1980
with zipfile.ZipFile(dst, "w") as z:
    for n in sorted(names):
        info = zipfile.ZipInfo(n, date_time=stamp)
        info.compress_type = zipfile.ZIP_DEFLATED
        info.create_system = 3  # unix: external_attr below is read as a mode
        info.external_attr = (0o755 if n.endswith(".exe") else 0o644) << 16
        with open(f"{src}/{n}", "rb") as f:
            z.writestr(info, f.read(), compresslevel=9)
PY
done

# The .deb and .rpm packages (linux), of the binaries built above.
if [ -n "${NFPM:-}" ]; then
  [ -x "$NFPM" ] || die "NFPM=$NFPM is not an executable" 2
else
  echo "build: nfpm $NFPM_VERSION"
  GOBIN="$WORK/tools" go install "github.com/goreleaser/nfpm/v2/cmd/nfpm@$NFPM_VERSION" ||
    die "could not build nfpm $NFPM_VERSION" 2
  NFPM="$WORK/tools/nfpm"
fi
# ONE package per arch and format, muster: it provides and replaces the
# muster-mirror package older releases published (deploy/packaging/nfpm.yaml).
for arch in "${ARCHES[@]}"; do
  cfg="$WORK/nfpm-muster-${arch}.yaml"
  sed -e "s#@ARCH@#$arch#g" -e "s#@VERSION@#$VERSION#g" \
      -e "s#@BIN@#$WORK/muster_linux_${arch}/muster#g" -e "s#@LICENSE@#$ROOT/LICENSE#g" \
      -e '/^[[:space:]]*#/d' "$ROOT/deploy/packaging/nfpm.yaml" > "$cfg"
  if grep -q '@[A-Z]*@' "$cfg"; then
    die "deploy/packaging/nfpm.yaml has a placeholder this script does not fill: $(grep -o '@[A-Z]*@' "$cfg" | head -n 1)"
  fi
  for fmt in deb rpm; do
    echo "build: muster linux/$arch .$fmt"
    SOURCE_DATE_EPOCH="$SOURCE_DATE_EPOCH" "$NFPM" package --config "$cfg" --packager "$fmt" \
      --target "$DIST/muster_linux_${arch}.$fmt" >/dev/null ||
      die "nfpm could not build muster_linux_${arch}.$fmt"
  done
done

# The Helm chart: charts/muster with its placeholders (version 0.0.0,
# appVersion "0.0.0" — never hand-edited) set to this release, archived the way
# `helm package` lays a chart out (one top-level directory named after it), but
# with GNU tar's reproducible flags, so a re-run of the same commit builds the
# same bytes (release-publish refuses to replace an asset with different ones).
# The chart's ci/ value sets are test fixtures and are not shipped.
chart_src="$ROOT/charts/muster"
for line in '^version: 0.0.0$' '^appVersion: "0.0.0"$'; do
  [ "$(grep -c "$line" "$chart_src/Chart.yaml")" = 1 ] ||
    die "charts/muster/Chart.yaml must hold exactly one line matching $line (the placeholder this script fills in)"
done
mkdir -p "$WORK/chart"
cp -R "$chart_src" "$WORK/chart/muster"
rm -rf "$WORK/chart/muster/ci"
sed -i -e "s/^version: 0.0.0\$/version: $VERSION/" -e "s/^appVersion: \"0.0.0\"\$/appVersion: \"$VERSION\"/" "$WORK/chart/muster/Chart.yaml"
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$SOURCE_DATE_EPOCH" \
  -C "$WORK/chart" -cf - muster | gzip -n -9 > "$DIST/muster-$VERSION.tgz"

"$ROOT/scripts/stamp-compose-version.sh" "$VERSION" < "$ROOT/deploy/docker-compose.yml" > "$DIST/docker-compose.yml" ||
  die "could not stamp $VERSION into docker-compose.yml"
grep -q '^RELEASE="@MUSTER_RELEASE@"' "$ROOT/deploy/install.sh" || die "deploy/install.sh has no RELEASE=\"@MUSTER_RELEASE@\" line to stamp"
sed "s/^RELEASE=\"@MUSTER_RELEASE@\"/RELEASE=\"$VERSION\"/" "$ROOT/deploy/install.sh" > "$DIST/install.sh"
chmod 755 "$DIST/install.sh"
[ "$(grep -c '^MI_GUIDE_RELEASE="@MUSTER_RELEASE@"$' "$ROOT/INSTALL.md")" = 1 ] ||
  die "INSTALL.md must hold exactly one MI_GUIDE_RELEASE=\"@MUSTER_RELEASE@\" line to stamp"
sed "s/^MI_GUIDE_RELEASE=\"@MUSTER_RELEASE@\"\$/MI_GUIDE_RELEASE=\"$VERSION\"/" "$ROOT/INSTALL.md" > "$DIST/INSTALL.md"
# The attached .env.example pins the release it came from; the repository copy
# leaves MUSTER_VERSION empty, so the compose file's own default applies.
grep -q '^MUSTER_VERSION=$' "$ROOT/deploy/.env.example" ||
  die "deploy/.env.example has no empty 'MUSTER_VERSION=' line to fill in"
sed "s/^MUSTER_VERSION=\$/MUSTER_VERSION=$VERSION/" "$ROOT/deploy/.env.example" > "$DIST/env.example"

# The Homebrew formulas and the Scoop manifest name the archives by URL and
# hash, so they are generated from the archives' checksums; checksums.txt then
# covers them as well.
(cd "$DIST" && find . -maxdepth 1 -type f -printf '%f\n' | LC_ALL=C sort | xargs sha256sum) > "$WORK/pre-checksums.txt"
python3 "$ROOT/scripts/release-manifests.py" --version "$VERSION" --repo "$REPO" \
  --checksums "$WORK/pre-checksums.txt" --out "$DIST" ||
  die "could not generate the Homebrew formulas and the Scoop manifest"

(cd "$DIST" && find . -maxdepth 1 -type f ! -name checksums.txt -printf '%f\n' | LC_ALL=C sort |
  xargs sha256sum > checksums.txt)

# Every binary, as built (before it went into an archive or a package): the
# subjects of the release job's per-binary provenance attestation. Each
# muster-mirror is its muster's bytes, attested under both names.
if [ -n "${BINARY_SUMS:-}" ]; then
  (cd "$WORK" && sha256sum muster-mirror_*_*/muster-mirror muster_*_*/muster muster_windows_*/muster.exe) |
    sed -E 's#  ([^/]+)/[^/]+$#  \1#' > "$BINARY_SUMS"
  [ "$(wc -l < "$BINARY_SUMS")" -eq 10 ] || die "BINARY_SUMS lists $(wc -l < "$BINARY_SUMS") binaries, want 10"
fi

# --- self-verification ------------------------------------------------------
# 🔴 THE CONTRACT, SPELLED LITERALLY — never derived from OSES/ARCHES above.
# A list built from the same loop variables that drive the build cannot notice
# the loop shrinking: dropping arm64 there would drop it here too and pass
# (measured: that mutant survived the derived version of this check).
expected=(
  muster-mirror_linux_amd64.tar.gz  muster-mirror_linux_arm64.tar.gz
  muster-mirror_darwin_amd64.tar.gz muster-mirror_darwin_arm64.tar.gz
  muster_linux_amd64.tar.gz         muster_linux_arm64.tar.gz
  muster_darwin_amd64.tar.gz        muster_darwin_arm64.tar.gz
  muster_windows_amd64.zip          muster_windows_arm64.zip
  muster_linux_amd64.deb            muster_linux_arm64.deb
  muster_linux_amd64.rpm            muster_linux_arm64.rpm
  muster.rb muster-mirror.rb muster.json
  docker-compose.yml env.example install.sh INSTALL.md checksums.txt
  "muster-$VERSION.tgz"
)

want="$(printf '%s\n' "${expected[@]}" | LC_ALL=C sort)"
have="$(cd "$DIST" && find . -maxdepth 1 -type f -printf '%f\n' | LC_ALL=C sort)"
[ "$want" = "$have" ] || die "asset set mismatch:
$(diff <(echo "$want") <(echo "$have") || true)"

(cd "$DIST" && sha256sum --check --quiet checksums.txt) || die "checksums.txt does not verify"
[ "$(wc -l < "$DIST/checksums.txt")" -eq $(( ${#expected[@]} - 1 )) ] ||
  die "checksums.txt does not list every asset"
grep -q "^MUSTER_VERSION=$VERSION\$" "$DIST/env.example" || die "env.example does not pin $VERSION"
chart_yaml="$(tar -xzOf "$DIST/muster-$VERSION.tgz" muster/Chart.yaml)" || die "the chart archive holds no muster/Chart.yaml"
grep -qx "version: $VERSION" <<<"$chart_yaml" || die "the chart's version is not $VERSION"
grep -qx "appVersion: \"$VERSION\"" <<<"$chart_yaml" || die "the chart's appVersion is not $VERSION"
if tar -tzf "$DIST/muster-$VERSION.tgz" | grep -q '^muster/ci/'; then die "the chart archive ships its ci/ value sets"; fi
grep -q "^RELEASE=\"$VERSION\"" "$DIST/install.sh" || die "install.sh does not pin $VERSION"
grep -qx "MI_GUIDE_RELEASE=\"$VERSION\"" "$DIST/INSTALL.md" || die "INSTALL.md does not pin $VERSION"
[ "$("$ROOT/scripts/stamp-compose-version.sh" --current < "$DIST/docker-compose.yml")" = "$VERSION" ] ||
  die "docker-compose.yml does not default to $VERSION in every image"
# The Windows zips: the CLI and nothing else, and a Windows (PE) program.
for arch in "${ARCHES[@]}"; do
  z="$DIST/muster_windows_${arch}.zip"
  members="$(python3 -c 'import sys, zipfile; print(" ".join(sorted(zipfile.ZipFile(sys.argv[1]).namelist())))' "$z")"
  [ "$members" = "LICENSE README.md muster.exe" ] || die "$z holds '$members', want 'LICENSE README.md muster.exe'"
  magic="$(python3 -c 'import sys, zipfile; print(zipfile.ZipFile(sys.argv[1]).read("muster.exe")[:2].decode("latin-1"))' "$z")"
  [ "$magic" = MZ ] || die "$z: muster.exe is not a Windows program"
done
# The packages: a deb is an ar archive, an rpm starts with the rpm lead. And
# 🔴 neither carries the building machine's name: nfpm writes the hostname
# into an rpm unless deploy/packaging/nfpm.yaml fixes it, which leaks it and
# changes the bytes on every runner.
host_name="$(hostname 2>/dev/null || uname -n)"
for f in "$DIST"/*.deb "$DIST"/*.rpm; do
  case "$f" in
    *.deb) [ "$(head -c 7 "$f")" = '!<arch>' ] || die "$f is not a deb (ar) archive" ;;
    *.rpm) [ "$(head -c 4 "$f" | od -An -tx1 | tr -d ' \n')" = edabeedb ] || die "$f is not an rpm" ;;
  esac
  if [ "${#host_name}" -ge 4 ] && grep -aqF "$host_name" "$f"; then die "$f carries this machine's hostname ($host_name)"; fi
done
# 🔴 THE deb TAKES OVER FROM THE OLD muster-mirror PACKAGE: its control
# declares Provides, Replaces and Conflicts on muster-mirror, and it ships
# /usr/bin/muster-mirror as a symlink to muster (read from the archive with
# python3, so no dpkg is needed here; CI's release-dry-run installs both
# formats over a release's old two packages).
for arch in "${ARCHES[@]}"; do
  python3 - "$DIST/muster_linux_${arch}.deb" <<'PY' || die "muster_linux_${arch}.deb does not take over from muster-mirror (above)"
import io, sys, tarfile
data = open(sys.argv[1], "rb").read()
assert data[:8] == b"!<arch>\n", "not an ar archive"
members, off = {}, 8
while off + 60 <= len(data):
    hdr = data[off:off + 60]
    name, size = hdr[:16].decode().strip().rstrip("/"), int(hdr[48:58].decode().strip())
    members[name] = data[off + 60:off + 60 + size]
    off += 60 + size + (size % 2)
def tar_of(prefix):
    for n, b in members.items():
        if n.startswith(prefix):
            return tarfile.open(fileobj=io.BytesIO(b))
    sys.exit(f"no {prefix}* member in {sorted(members)}")
control = tar_of("control.tar").extractfile("./control").read().decode()
fields = dict(l.split(": ", 1) for l in control.splitlines() if ": " in l and not l.startswith(" "))
bad = [f"{k}: {fields.get(k)!r}" for k in ("Package", "Provides", "Replaces", "Conflicts")
       if fields.get(k) != ("muster" if k == "Package" else "muster-mirror")]
link = tar_of("data.tar").getmember("./usr/bin/muster-mirror")
if not link.issym() or link.linkname != "muster":
    bad.append(f"/usr/bin/muster-mirror is not a symlink to muster ({link.type!r} -> {link.linkname!r})")
if bad:
    sys.exit("; ".join(bad))
PY
done
# The formulas and the manifest name this release's own archives, with the
# hashes checksums.txt verifies.
for f in muster.rb muster-mirror.rb muster.json; do
  grep -q "releases/download/v$VERSION/" "$DIST/$f" || die "$f does not name release v$VERSION's assets"
done
for a in muster_darwin_arm64.tar.gz muster_linux_amd64.tar.gz muster-mirror_darwin_amd64.tar.gz \
         muster-mirror_linux_arm64.tar.gz muster_windows_amd64.zip muster_windows_arm64.zip; do
  h="$(grep "  $a\$" "$DIST/checksums.txt" | cut -d' ' -f1)"
  [ -n "$h" ] && grep -qF "$h" "$DIST/muster.rb" "$DIST/muster-mirror.rb" "$DIST/muster.json" ||
    die "no formula or manifest carries $a's sha256 from checksums.txt"
done
# No asset may start with a period (GitHub would rename it; see the header).
if (cd "$DIST" && find . -maxdepth 1 -type f -name '.*' | grep -q .); then die "an asset name starts with '.'"; fi

host_os="$(go env GOHOSTOS)"; host_arch="$(go env GOHOSTARCH)"
ran=0
for f in "$DIST"/*.tar.gz; do
  base="$(basename "$f" .tar.gz)"            # e.g. muster-mirror_linux_amd64
  name="${base%_*_*}"
  members="$(tar -tzf "$f" | LC_ALL=C sort | tr '\n' ' ')"
  [ "$members" = "LICENSE README.md $name " ] || die "$f holds '$members', want '$name LICENSE README.md'"
  # The legacy name holds the one binary: the same bytes as muster's archive.
  if [ "$name" = muster-mirror ]; then
    one="$DIST/muster_${base#muster-mirror_}.tar.gz"
    [ "$(tar -xzOf "$f" muster-mirror | sha256sum)" = "$(tar -xzOf "$one" muster | sha256sum)" ] ||
      die "$f does not hold the one binary ($(basename "$one")'s muster)"
  fi
  [ "$base" = "${name}_${host_os}_${host_arch}" ] || continue
  xdir="$WORK/run-$name"; mkdir -p "$xdir"; tar -xzf "$f" -C "$xdir"
  flag=-version; [ "$name" = muster ] && flag=--version
  out="$("$xdir/$name" "$flag" 2>&1)" || die "$name $flag exited non-zero: $out"
  # Under the old name the binary runs the host role (argv[0] dispatch), so it
  # answers as muster-mirror did.
  want="*$VERSION*"; [ "$name" = muster-mirror ] && want="muster-mirror $VERSION *"
  # shellcheck disable=SC2254 # $want is a pattern on purpose
  case "$out" in
    $want) echo "verify: $name ($host_os/$host_arch) reports: $out"; ran=$((ran + 1)) ;;
    *) die "$name $flag printed '$out', want $want" ;;
  esac
  if [ "$name" = muster ]; then
    # The other two roles of the one binary: each stamp is its own -X, so each
    # is read back. `muster server version` prints what /health would report.
    out="$("$xdir/$name" host -version 2>&1)" || die "muster host -version exited non-zero: $out"
    case "$out" in
      "muster-mirror $VERSION "*) echo "verify: muster host reports: $out" ;;
      *) die "muster host -version printed '$out', want muster-mirror $VERSION" ;;
    esac
    out="$("$xdir/$name" server version 2>&1)" || die "muster server version exited non-zero: $out"
    [ "$out" = "muster-server $VERSION" ] || die "muster server version printed '$out', want muster-server $VERSION"
    echo "verify: muster server reports: $out"
  fi
done
# Positive control on the loop above: on a linux or darwin amd64/arm64 host it
# must have executed the native mirror and CLI.
case "$host_os/$host_arch" in
  linux/amd64|linux/arm64|darwin/amd64|darwin/arm64)
    [ "$ran" -eq 2 ] || die "ran $ran native binaries, want 2" ;;
esac

echo "release-build: $VERSION (rev $REV) -> $DIST"
(cd "$DIST" && cat checksums.txt)
