#!/bin/bash
# Test the images built by build.sh, each on its own and then the shims inside the omv image. Needs Docker,
# network access and, for the last part, a privileged container that may create user namespaces.
set -euo pipefail
cd "$(dirname "$0")/../.."

tmp=$(mktemp -d)
vm=omv-test-$$
cleanup() {
  docker rm -f "$vm" >/dev/null 2>&1 || true
  docker volume rm "$vm" >/dev/null 2>&1 || true
  rm -rf -- "${tmp:?}"
}
trap cleanup EXIT

run() {
  docker run --rm "localhost/$1" bash -euc "$2"
}

echo "== omv-sandbox"
run omv-sandbox 'git --version; curl --version; ssh -V; curl -fsS -o /dev/null https://github.com'

echo "== omv-toolchain"
run omv-toolchain 'msb --version; rg --version; shellcheck --version; jq --version; git --version'

# The agent images are FROM scratch: copy the files out and run them on the default environment, at the
# path the shims mount them on.
for agent in claude codex pi; do
  echo "== omv-agent-$agent"
  id=$(docker create "localhost/omv-agent-$agent" none)
  mkdir "$tmp/$agent"
  docker cp "$id:/." "$tmp/$agent"
  docker rm "$id" >/dev/null
  cmd=("/opt/agent/$agent/bin/$agent")
  [ "$agent" != pi ] || cmd=(/opt/agent/pi/bin/node /opt/agent/pi/bin/pi)
  docker run --rm -v "$tmp/$agent:/opt/agent/$agent:ro" localhost/omv-sandbox "${cmd[@]}" --version
done

echo "== omv"
run omv 'command -v orca-ide podman jq gh newuidmap newgidmap; gh --version; podman --version; bwrap --version
  bwrap --help | grep -q -- --tmp-overlay
  test "$(id -un)" = orca; grep -q "orca:100000" /etc/subuid; grep -q "orca:100000" /etc/subgid'

echo "== shims"
docker run -d --privileged --name "$vm" -v "$vm:/var/lib/omv-images" localhost/omv sleep infinity >/dev/null
docker save localhost/omv-sandbox localhost/omv-agent-{claude,codex,pi} |
  docker exec -i "$vm" podman --log-level=error load
docker exec -i -e HOME=/home/orca -e OMV_IMAGE_REGISTRY=localhost "$vm" bash -s < scripts/ci/shims.sh

echo "All tests passed."
