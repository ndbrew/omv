#!/bin/bash
# Test omv create, ls, start, stop, update, volume expand, rm and omsb against the omv image built by build.sh. Needs KVM,
# Go, gcc, curl, e2fsprogs, script and Docker or podman, and network access: msb and the images used inside the VM (from
# ghcr.io/ndbrew) are downloaded.
# It needs about 6 GB in TMPDIR, whose path must be short (msb's Unix sockets live below it). In an agent
# sandbox, /tmp is too small: use TMPDIR=/msb.
#
# usage: scripts/ci/omv.sh [--list | group...]
#
# The tests are the groups in omv/groups. Without arguments all of them run, one after another; CI runs one
# job for each, so a new file there is a new job. A group starts with nothing and shares nothing with others.
set -euo pipefail
cd "$(dirname "$0")/../.."

# Hidden files too: a test must not be left out by its name.
shopt -s dotglob nullglob
groups=()
for file in scripts/ci/omv/groups/*; do
  name=${file##*/}
  if [[ ! $name =~ ^[a-z][a-z0-9_-]*\.sh$ || ! -f $file || ! -x $file ]]; then
    echo "$file: not an executable file with a name such as my-group.sh, so it would not run" >&2
    exit 2
  fi
  groups+=("${name%.sh}")
done
[ ${#groups[@]} -gt 0 ] || { echo "no test groups" >&2; exit 2; }
if [ "${1:-}" = --list ]; then
  printf '%s\n' "${groups[@]}"
  exit
fi
[ $# = 0 ] || groups=("$@")
for name in "${groups[@]}"; do
  [ -f "scripts/ci/omv/groups/$name.sh" ] || { echo "no group $name; see --list" >&2; exit 2; }
done

for name in "${groups[@]}"; do
  echo "== group $name"
  # Its own process, for its own environment and clean-up.
  "scripts/ci/omv/groups/$name.sh"
done

echo "All tests passed."
