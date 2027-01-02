#!/bin/bash
# Test the images built by build.sh, each on its own and then the shims inside the omv image. Needs network
# access and either Docker with privileged containers, or podman and msb, as in an agent sandbox.
# In a sandbox the unpacked agents need OMV_SANDBOX_TMPFS_SIZE=2G.
set -euo pipefail
cd "$(dirname "$0")/../.."

engine=docker
command -v docker >/dev/null || engine=podman

tmp=$(mktemp -d)
vm=omv-test-$$
cleanup() {
  if [ "$engine" = docker ]; then
    docker rm -f "$vm" >/dev/null 2>&1 || true
    docker volume rm "$vm" >/dev/null 2>&1 || true
  else
    msb rm --force "$vm" >/dev/null 2>&1 || true
    msb volume rm "$vm" >/dev/null 2>&1 || true
    msb image rm localhost/omv >/dev/null 2>&1 || true
  fi
  rm -rf -- "${tmp:?}"
}
trap cleanup EXIT

run() {
  "$engine" run --rm "localhost/$1" bash -euc "$2"
}

echo "== omv-sandbox"
run omv-sandbox 'git --version; curl --version; ssh -V; curl -fsS -o /dev/null https://github.com'

echo "== omv-toolchain"
run omv-toolchain 'gh --version; msb --version; go version; gcc --version; rg --version; shellcheck --version; jq --version; git --version'

# The agent images are FROM scratch: copy the files out and run them on the default environment, at the
# path the shims mount them on.
for agent in claude codex pi; do
  echo "== omv-agent-$agent"
  id=$("$engine" create "localhost/omv-agent-$agent" none)
  mkdir "$tmp/$agent"
  "$engine" cp "$id:/." "$tmp/$agent"
  "$engine" rm "$id" >/dev/null
  cmd=("/opt/agent/$agent/bin/$agent")
  [ "$agent" != pi ] || cmd=(/opt/agent/pi/bin/node /opt/agent/pi/bin/pi)
  "$engine" run --rm -v "$tmp/$agent:/opt/agent/$agent:ro" localhost/omv-sandbox "${cmd[@]}" --version
done

echo "== omv"
# msb 0.8.7 pull --force can race on repeated blobs (#46). Identical blobs
# always have identical uncompressed layer IDs, which we can check before push.
duplicates=$("$engine" image inspect --format '{{range .RootFS.Layers}}{{println .}}{{end}}' localhost/omv | sort | uniq -d)
if [ -n "$duplicates" ]; then
  echo "Repeated layers in omv: $duplicates" >&2
  exit 1
fi
run omv 'for cmd in orca-ide bwrap podman jq gh ps newuidmap newgidmap; do command -v "$cmd"; done
  gh --version; podman --version; bwrap --version
  bwrap --help | grep -q -- --tmp-overlay
  test "$PWD" = /home/orca
  test "$(id -un)" = orca; grep -q ^orca: /etc/subuid; grep -q ^orca: /etc/subgid'

# What omv-ready shows of the log when orca serve is not ready reaches omv's output, so without the pairing address.
"$engine" run --rm -u root -e OMV_PAIRING_ADDRESS=proxy.example:7000 localhost/omv sh -euc '
  mkdir -p /var/log/orca-serve
  printf "Advertised endpoint: ws://%s\nkept\n" "$OMV_PAIRING_ADDRESS" >/var/log/orca-serve/current
  ! out=$(omv-ready 0 2>&1)
  echo "$out" | grep -qx kept
  ! echo "$out" | grep -F proxy.example'

echo "== shims"
images=(localhost/omv-sandbox localhost/omv-toolchain localhost/omv-agent-{claude,codex,pi})
if [ "$engine" = docker ]; then
  docker run -d --privileged --name "$vm" -v "$vm:/var/lib/omv-images" localhost/omv sleep infinity >/dev/null
  vmexec() { docker exec -i -e HOME=/home/orca "$vm" "$@"; }
  docker save "${images[@]}" | vmexec podman --log-level=error load
else
  # A container in the sandbox cannot be privileged, so boot the image as a VM, as it runs for real.
  podman save localhost/omv | msb load -t localhost/omv
  # Where msb intercepts this machine's TLS, the VM needs its CA. --trust-host-cas ships every CA msb finds
  # here, and SSL_CERT_FILE narrows that to msb's.
  create=(msb create)
  cas=()
  for ca in /.msb/tls/ca.pem /.msb/tls/host-cas.pem; do
    [ ! -f "$ca" ] || cas+=("$ca")
  done
  if [ "${#cas[@]}" != 0 ]; then
    cat "${cas[@]}" > "$tmp/outer-cas.pem"
    create=(env -u SSL_CERT_DIR "SSL_CERT_FILE=$tmp/outer-cas.pem" msb create --trust-host-cas)
  fi
  "${create[@]}" --name "$vm" --cpus 2 --memory 4G \
    --mount-named "$vm:/var/lib/omv-images:kind=disk,size=20G" localhost/omv
  msb exec "$vm" -u root --no-tty --no-stdin -- chown orca:orca /var/lib/omv-images
  vmexec() { msb exec "$vm" -u orca -e HOME=/home/orca --no-tty -- "$@"; }
  podman save -m "${images[@]}" | vmexec podman --log-level=error load
fi
vmexec env OMV_IMAGE_REGISTRY=localhost bash -s < scripts/ci/shims.sh

echo "All tests passed."
