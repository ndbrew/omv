#!/bin/bash
# Build the named images as localhost/<name>, or every image. Needs Docker or podman.
set -euo pipefail
cd "$(dirname "$0")/../.."

engine=docker
command -v docker >/dev/null || engine=podman

images=(omv-sandbox omv-agent-claude omv-agent-codex omv-agent-pi omv omv-toolchain)
for name; do
  [[ " ${images[*]} " == *" $name "* ]] || { echo "no image $name; there are: ${images[*]}" >&2; exit 2; }
done
wanted=" $* "
# omv-toolchain is built on omv-sandbox, which must not be an older one.
[[ $wanted != *" omv-toolchain "* ]] || wanted+="omv-sandbox "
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
# --pull=false: the base is the image just built.
build omv-toolchain images/omv-toolchain false --build-arg BASE=localhost/omv-sandbox
