#!/bin/bash
# Build the named images as localhost/<name>, or every image. Needs Docker or podman.
set -euo pipefail
cd "$(dirname "$0")/../.."

engine=docker
command -v docker >/dev/null || engine=podman

wanted=" $* "
build() {
  [ "$wanted" = "  " ] || [[ $wanted == *" $1 "* ]] || return 0
  echo "== $1"
  "$engine" build --pull="${3:-true}" -t "localhost/$1" "${@:4}" "$2"
}

build omv-sandbox images/omv-sandbox
for agent in claude codex pi; do
  build "omv-agent-$agent" "images/agents/$agent"
done
build omv images/omv
# --pull=false: the base is the image just built. Name omv-sandbox along with omv-toolchain.
build omv-toolchain images/omv-toolchain false --build-arg BASE=localhost/omv-sandbox
