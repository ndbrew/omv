#!/bin/bash
# Build every image as localhost/<name>. Needs Docker.
set -euo pipefail
cd "$(dirname "$0")/../.."

build() {
  echo "== $1"
  docker build --pull="${3:-true}" -t "localhost/$1" "${@:4}" "$2"
}

build omv-sandbox images/omv-sandbox
for agent in claude codex pi; do
  build "omv-agent-$agent" "images/agents/$agent"
done
build omv images/omv
# --pull=false: the base is the image just built.
build omv-toolchain images/omv-toolchain false --build-arg BASE=localhost/omv-sandbox
