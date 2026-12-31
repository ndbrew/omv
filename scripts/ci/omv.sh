#!/bin/bash
# Test omv create against the omv image built by build.sh. Needs KVM, Go, gcc, curl and Docker or podman, and
# network access: msb and the images used inside the VM (from ghcr.io/ndbrew) are downloaded.
# It needs about 4 GB in TMPDIR, whose path must be short (msb's Unix sockets live below it). In an agent
# sandbox, /tmp is too small: use TMPDIR=/msb.
set -euo pipefail
cd "$(dirname "$0")/../.."

engine=docker
command -v docker >/dev/null || engine=podman

tmp=$(mktemp -d)
export OMV_HOME=$tmp/omv OMV_VM_IMAGE=localhost/omv:latest
unset OMV_IMAGE_REGISTRY OMV_IMAGE_TAG OMV_PAIRING_ADDRESS
omv=$tmp/bin/omv

# omv has no commands yet to inspect or remove VMs, so use the msb it installed.
omsb() { MSB_HOME="$OMV_HOME/msb" "$OMV_HOME/runtime/$msb_version/bin/msb" "$@"; }
vmexec() { omsb exec ci -u orca -e HOME=/home/orca -w /home/orca --no-tty -- "$@"; }

cleanup() {
  if [ -d "$OMV_HOME/runtime" ]; then
    omsb rm --force ci >/dev/null 2>&1 || true
  fi
  rm -rf -- "${tmp:?}"
}
trap cleanup EXIT

fail() {
  echo "FAIL: $1" >&2
  exit 1
}

go build -o "$omv" ./cmd/omv
# "omv dev (msb 0.8.7)"
msb_version=$("$omv" version | sed "s/.*(msb \(.*\))/\1/")

echo "== first use, with an image that cannot be pulled"
if OMV_VM_IMAGE=invalid.invalid/none:1 "$omv" create ci </dev/null; then
  fail "created a VM without an image"
fi
[ -x "$OMV_HOME/runtime/$msb_version/bin/msb" ] || fail "msb not installed"
[ -z "$(ls "$OMV_HOME/vms")" ] || fail "the failed create left a record"

"$engine" save localhost/omv | omsb load -t localhost/omv

# The port from the VM's record, which orca serve must answer on.
port() { sed -n 's/.*"port": \([0-9]*\).*/\1/p' "$OMV_HOME/vms/ci.json"; }
serving() {
  vmexec orca-ide status | grep -q 'runtimeReachable: true' || fail "orca serve is not running"
  curl -sS -o /dev/null --max-time 10 "http://127.0.0.1:$(port)/" || fail "nothing answers on the host port"
}

echo "== create"
"$omv" create ci --cpus 2 --memory 3G </dev/null | tee "$tmp/log"
grep -q 'orca://pair?code=' "$tmp/log" || fail "no pairing URL"
serving
first=$(port)
vmexec sh -c '.local/bin/claude --version' || fail "claude shim"
vmexec touch marker

echo "== create again"
! "$omv" create ci </dev/null || fail "created over an existing VM"
serving

echo "== stop and start"
omsb stop ci
omsb start ci
omsb inspect ci --format json | grep -q "\"host_port\": *$first\b" || fail "the port changed"

echo "== recreate"
"$omv" create --recreate ci --cpus 2 --memory 3G </dev/null
[ "$(port)" = "$first" ] || fail "the port changed"
vmexec test -f marker || fail "home directory lost"
serving

echo "== leftover volumes"
omsb rm --force ci
! "$omv" create ci </dev/null || fail "reused volumes without being told to"

echo "All tests passed."
