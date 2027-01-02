# shellcheck shell=bash
# Shared by the groups in groups/, which ../omv.sh runs. Sourcing this makes a throwaway environment with
# its own omv, OMV_HOME and msb home, and removes it on exit. A group then makes the VM it tests.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../../.."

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
    MSB_HOME=$tmp/theirs "$OMV_HOME/runtime/$msb_version/bin/msb" rm --force ci >/dev/null 2>&1 || true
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

# Fails unless `omv ls` with these options writes exactly $1 to standard output.
lists() {
  local want=$1 got
  shift
  got=$("$omv" ls "$@") || fail "omv ls $*"
  [ "$got" = "$want" ] || fail "omv ls $*: got '$got', want '$want'"
}

# Leaves a program on each disk volume that holds a deleted file open, as one may when the VM stops.
hold() {
  omsb exec ci -u orca --no-tty -- sh -c 'disks="/home/orca /var/lib/omv-images"
    if mountpoint -q /msb; then disks="$disks /msb"; fi
    for d in $disks; do
      setsid sh -c "exec 3>$d/held && rm $d/held && date >&3 && exec sleep 600" </dev/null >/dev/null 2>&1 &
    done
    sleep 1
    for d in $disks; do
      ls -l /proc/[0-9]*/fd 2>/dev/null | grep -qF "$d/held (deleted)" || exit 1
    done' || fail "no deleted files held open"
}
# Fails unless every disk volume of the stopped VM was unmounted: nothing to recover and nothing to repair.
clean() {
  local disk state
  for disk in "$OMV_HOME"/msb/volumes/ci-*/disk.raw; do
    : >"$tmp/fsck"
    state=$(PATH=$PATH:/usr/sbin:/sbin LC_ALL=C dumpe2fs -h "$disk" 2>/dev/null) || fail "dumpe2fs $disk"
    if ! grep -qx 'Filesystem state: *clean' <<<"$state" || grep -q '^Filesystem features:.*needs_recovery' <<<"$state" ||
      ! PATH=$PATH:/usr/sbin:/sbin e2fsck -fn "$disk" >"$tmp/fsck" 2>&1; then
      grep -E '^Filesystem (state|features)' <<<"$state" >&2
      cat "$tmp/fsck" >&2 || true
      fail "not cleanly unmounted: $disk"
    fi
  done
}

# Several steps of a boot, a shutdown and omv create run as root, and must not run what the user put on the PATH.
planted="bash sync tac umount mount chown install"
plant() {
  vmexec sh -c 'for c in '"$planted"'; do
      printf "#!/bin/sh\n[ \$(/usr/bin/id -u) != 0 ] || echo $c >>/home/orca/planted\nexec /usr/bin/$c \"\$@\"\n" >.local/bin/$c
      chmod +x .local/bin/$c
    done'
}
# Fails if root ran any of them, and removes them.
unplant() {
  ! vmexec test -e planted || fail "root ran from the user's PATH: $(vmexec sort -u planted)"
  vmexec sh -c 'cd .local/bin && rm '"$planted"
}

# The VM's first published port, which orca serve must answer on.
port() { omsb inspect ci --format json | sed -n 's/.*"host_port": *\([0-9]*\).*/\1/p' | sed -n 1p; }
# Capture output before using grep -q or -m. An early pipe close can make msb panic (#50).
reachable() {
  local status
  status=$(vmexec orca-ide status "$@") || return 1
  grep -q 'runtimeReachable: true' <<<"$status"
}
serving() {
  reachable || fail "orca serve is not running"
  curl -sS -o /dev/null --max-time 10 "http://127.0.0.1:$(port)/" || fail "nothing answers on the host port"
}

# A client that connects with the link, to the pairing address.
paired() { reachable --pairing-code "$url"; }
# The process id of the server.
server() {
  vmexec sh -c 'for p in /proc/[0-9]*; do
    case $(tr "\0" " " <$p/cmdline 2>/dev/null) in */bin/node\ */orcad.js\ --bind*) echo ${p#/proc/} ;; esac
  done'
}
# The VM holds a placeholder, and the value is nowhere in it.
placeholder_only() {
  [ "$(vmexec sh -c 'echo "$GH_TOKEN"')" = '$MSB_GH_TOKEN' ] || fail "no placeholder in the VM"
  ! omsb exec ci -u root --no-tty -- sh -c \
    'grep -rIlF ci-real-value /etc /home /root /tmp /run /var /proc/[0-9]*/environ /proc/[0-9]*/cmdline 2>/dev/null | grep .' ||
    fail "the value is in the VM"
}
# The server, started by the VM's init, and so what it starts, has the placeholder and git's settings.
server_env() {
  omsb exec ci -u root --no-tty -- sh -c 'for p in /proc/[0-9]*; do
    case $(tr "\0" " " <$p/cmdline 2>/dev/null) in */bin/node\ */orcad.js\ --bind*) tr "\0" "\n" <$p/environ ;; esac
  done'
}
# Fails unless omv with these arguments succeeds with a message matching $1.
says() {
  local want=$1 got
  shift
  got=$("$omv" "$@" 2>&1) || fail "omv $*: $got"
  grep -q "$want" <<<"$got" || fail "omv $*: got '$got', want '$want'"
}
# Written just before the stop, to a volume and to the VM's own disk.
written() { omsb exec ci -u root --no-tty -- sh -c 'sha256sum /home/orca/written /root/written'; }
# Fails unless `omv create` with these arguments fails with a message matching $1.
refused() {
  local want=$1
  shift
  ! "$omv" create "$@" </dev/null >"$tmp/log" 2>&1 || fail "omv create $*: succeeded"
  grep -q "$want" "$tmp/log" || fail "omv create $*: got '$(cat "$tmp/log")', want '$want'"
}
vm_id() {
  local inspect
  inspect=$(omsb inspect ci --format json) || return 1
  grep -m1 '"created_at"' <<<"$inspect"
}
endpoint() {
  local inspect
  inspect=$(omsb inspect ci --format json) || return 1
  grep -m1 -A1 '"OMV_PAIRING_ADDRESS"' <<<"$inspect" | grep value
}

# What the pairing URL tells a client to dial.
dials() {
  local decoded
  decoded=$("$omv" pair ci | sed 's/.*code=//' | tr '_-' '/+' | { base64 -d 2>/dev/null || true; }) || return 1
  grep -qF "\"endpoint\":\"ws://$1\"" <<<"$decoded"
}

# orca serve, and so the agents it starts, use the msb volume, over restarts too.
msb_volume() {
  server_env >"$tmp/env"
  grep -qx 'MSB_HOME=/msb' "$tmp/env" || fail "orca serve has no MSB_HOME"
  vmexec mountpoint -q /msb || fail "no volume at /msb"
  vmexec test -c /dev/kvm -a -w /dev/kvm || fail "no KVM in the VM"
}
update() { OMV_VM_IMAGE=$1 "$omv" update ci "${@:2}" </dev/null >"$tmp/log" 2>&1; }
image_digest() { omsb inspect ci --format json | sed -n 's/.*"manifest_digest": *"\([^"]*\)".*/\1/p'; }
on_next() { vmexec test -f /etc/omv-ci-next; }

broken() {
  ! update localhost/omv-ci-broken --yes || fail "updated to a broken image"
  grep -q 'may have started and changed the home volume' "$tmp/log" || fail "no state: $(cat "$tmp/log")"
  [ -f "$OMV_HOME/recreate/ci.json" ] || fail "settings not saved"
}

# Fails unless `omv volume expand` with these arguments fails with a message matching $1.
not_expanded() {
  local want=$1
  shift
  ! "$omv" volume expand "$@" >"$tmp/log" 2>&1 || fail "omv volume expand $*: succeeded"
  grep -q "$want" "$tmp/log" || fail "omv volume expand $*: got '$(cat "$tmp/log")', want '$want'"
}

# msb keeps secrets in the OS keyring, which this machine may lack. Have it use files instead.
file_secrets() {
  mkdir -p -m 700 "$OMV_HOME/msb"
  echo '{"secrets":{"store":"file"}}' >"$OMV_HOME/msb/config.json"
}

# What a group starts from, when creating the VM is not what it tests. The groups are apart: none sees
# another's VM.

# msb comes with the first `omv create`, which fails here for want of an image.
install_msb() {
  file_secrets
  ! OMV_VM_IMAGE=invalid.invalid/none:1 "$omv" create ci </dev/null || fail "created a VM without an image"
  "$engine" save localhost/omv | omsb load -t localhost/omv
}
# A VM with a secret, a file in its home directory and a pairing link.
new_vm() {
  install_msb
  printf 'ci-real-value' | "$omv" secret set ci-github --env GH_TOKEN
  "$omv" create ci --cpus 2 --memory 3G --secret ci-github </dev/null
  first=$(port)
  url=$("$omv" pair ci)
  # Connects once, or Orca does not keep the link over a restart.
  paired || fail "the pairing URL does not work"
  vmexec touch marker
}
# As new_vm, then as a VM that has been in use: a setting changed with msb and a host port other than the one
# in the VM, both of which omv has to keep. Takes more options of `omv create`.
used_vm() {
  new_vm
  local moved=$((first + 100))
  "$omv" stop ci
  omsb modify ci -e BYHAND=kept --port-rm "127.0.0.1:$first" --port "127.0.0.1:$moved:$first"
  "$omv" create --recreate ci "$@" </dev/null
  "$omv" start ci
  first=$moved
  [ "$(port)" = "$first" ] || fail "the changed port was not kept"
  serving
}
# Newer images: one that changes a setting of the image and leaves a mark, and one that never gets ready.
newer_images() {
  printf 'FROM localhost/omv\nUSER root\nRUN touch /etc/omv-ci-next\nUSER orca\nENV PATH=/opt/omv-ci:$PATH\nLABEL org.opencontainers.image.version=9.9.9\n' |
    "$engine" build -q -t localhost/omv-ci-next -
  printf 'FROM localhost/omv-ci-next\nUSER root\nRUN printf "#!/bin/sh\\nexit 1\\n" >/usr/local/bin/omv-ready\nUSER orca\n' |
    "$engine" build -q -t localhost/omv-ci-broken -
  for i in next broken; do "$engine" save "localhost/omv-ci-$i" | omsb load -t "localhost/omv-ci-$i"; done
}
