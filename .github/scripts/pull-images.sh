#!/usr/bin/env bash
# Pull public images before the step that uses them, each through retry.sh, so a
# registry that answers 502 once does not turn a build or a test red.
#
#   pull-images.sh <Dockerfile | compose file | image>…
#
# Of a file, every image it names outright: a `FROM` that is not `scratch`, an
# earlier stage or an argument, and an `image:` without a variable in it (those
# are muster's own, which the run builds or the test itself asks for). What is
# already here is not asked for again.
#
# It only fetches. An image the step needs and this does not name is pulled by
# the step, as before. Exit: 0 all here; 1 one could not be had.
set -euo pipefail

[ $# -gt 0 ] || { echo "usage: $0 <Dockerfile|compose file|image>…" >&2; exit 2; }
here="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"

images_of() {
  awk '
    toupper($1) == "FROM" {
      i = 2
      while ($i ~ /^--/) i++
      if ($i != "scratch" && !($i in stage) && $i !~ /\$/) print $i
      if (toupper($(i + 1)) == "AS") stage[$(i + 2)] = 1
    }
    $1 == "image:" && $2 !~ /\$/ { gsub(/"/, "", $2); print $2 }
  ' "$1"
}

list=()
for a in "$@"; do
  if [ -f "$a" ]; then
    found="$(images_of "$a")"
    [ -n "$found" ] || { echo "pull-images: $a names no image" >&2; exit 2; }
    mapfile -t -O "${#list[@]}" list <<<"$found"
  else
    list+=("$a")
  fi
done

pids=()
while read -r image; do
  docker image inspect "$image" >/dev/null 2>&1 && continue
  "$here/retry.sh" docker pull --quiet "$image" &
  pids+=("$!")
done < <(printf '%s\n' "${list[@]}" | sort -u)
rc=0
for p in ${pids[@]+"${pids[@]}"}; do wait "$p" || rc=1; done
exit "$rc"
