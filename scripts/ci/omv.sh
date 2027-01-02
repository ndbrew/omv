#!/bin/bash
# Test omv create, ls, start, stop, update and volume expand against the omv image built by build.sh. Needs KVM,
# Go, gcc, curl, e2fsprogs and Docker or podman, and network access: msb and the images used inside the VM (from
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

groups=()
for file in scripts/ci/omv/groups/*; do
  name=${file##*/}
  # So that a test cannot be left out by its name.
  [[ $name = *.sh ]] || { echo "$file: not a .sh file, so it would not run" >&2; exit 2; }
  groups+=("${name%.sh}")
done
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
