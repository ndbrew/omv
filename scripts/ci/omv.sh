#!/bin/bash
# Test omv create, ls, start, stop, update and volume expand against the omv image built by build.sh. Needs KVM,
# Go, gcc, curl, e2fsprogs and Docker or podman, and network access: msb and the images used inside the VM (from
# ghcr.io/ndbrew) are downloaded.
# It needs about 6 GB in TMPDIR, whose path must be short (msb's Unix sockets live below it). In an agent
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

echo "== list before first use"
lists "" 2>"$tmp/err"
grep -qx 'No sandboxes found.' "$tmp/err" || fail "no message for an empty list"
lists "[]" --format json
lists "" -q
[ ! -e "$OMV_HOME" ] || fail "listing created omv's directory"

# msb keeps secrets in the OS keyring, which this machine may lack. Have it use files instead.
mkdir -p -m 700 "$OMV_HOME/msb"
echo '{"secrets":{"store":"file"}}' >"$OMV_HOME/msb/config.json"

echo "== first use, with an image that cannot be pulled"
if OMV_VM_IMAGE=invalid.invalid/none:1 "$omv" create ci </dev/null; then
  fail "created a VM without an image"
fi
[ -x "$OMV_HOME/runtime/$msb_version/bin/msb" ] || fail "msb not installed"
[ ! -e "$OMV_HOME/recreate" ] || fail "the failed create saved settings"

echo "== list into a closed pipe"
# Close without reading, so even an empty JSON list can hit a broken pipe.
# pipefail catches a panic in msb or SIGPIPE in omv (#50).
if ! "$omv" ls --format json 2>"$tmp/err" | head -c 0 || [ -s "$tmp/err" ]; then
  cat "$tmp/err" >&2
  fail "omv ls with a closed pipe"
fi
# For an empty table msb writes "No sandboxes found." to stderr.
"$omv" ls 2>&1 >/dev/null | head -c 0 || fail "omv ls with a closed stderr pipe"

"$engine" save localhost/omv | omsb load -t localhost/omv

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

echo "== create"
printf 'ci-real-value' | "$omv" secret set ci-github --env GH_TOKEN
secrets=$("$omv" secret ls)
grep -Eq '^ci-github +GH_TOKEN ' <<<"$secrets" || fail "secret not listed"
"$omv" create ci --cpus 2 --memory 3G --secret ci-github </dev/null | tee "$tmp/log"
grep -q 'orca://pair?code=' "$tmp/log" || fail "no pairing URL"
serving
first=$(port)
vmexec sh -c '.local/bin/claude --version' || fail "claude shim"
vmexec touch marker

echo "== init"
[ "$(vmexec cat /proc/1/comm)" = s6-svscan ] || fail "s6 is not PID 1"

echo "== pair"
url=$("$omv" pair ci)
case $url in 'orca://pair?code='*) ;; *) fail "omv pair: got '$url'" ;; esac
# A client that connects with the link, to the pairing address.
paired() { reachable --pairing-code "$url"; }
paired || fail "the pairing URL does not work"

echo "== restart a killed orca serve"
# The process id of the server.
server() {
  vmexec sh -c 'for p in /proc/[0-9]*; do
    case $(tr "\0" " " <$p/cmdline 2>/dev/null) in */bin/node\ */orcad.js\ --bind*) echo ${p#/proc/} ;; esac
  done'
}
old=$(server)
[ -n "$old" ] || fail "no server process"
vmexec sh -c "kill -9 $old"
for _ in $(seq 30); do
  new=$(server)
  [ -n "$new" ] && [ "$new" != "$old" ] && break
  sleep 1
done
[ -n "$new" ] && [ "$new" != "$old" ] || fail "not restarted"
vmexec omv-ready 60 || fail "not ready after a restart"
paired || fail "pairing lost on a restart"
# The VM holds a placeholder, and the value is nowhere in it.
placeholder_only() {
  [ "$(vmexec sh -c 'echo "$GH_TOKEN"')" = '$MSB_GH_TOKEN' ] || fail "no placeholder in the VM"
  ! omsb exec ci -u root --no-tty -- sh -c \
    'grep -rIlF ci-real-value /etc /home /root /tmp /run /var /proc/[0-9]*/environ /proc/[0-9]*/cmdline 2>/dev/null | grep .' ||
    fail "the value is in the VM"
}
echo "== secrets"
placeholder_only
# The VM refers to the value in the store, and the only file holding it is the store's.
inspect=$(omsb inspect ci --format json)
grep -q '"reference": *"ci-github"' <<<"$inspect" || fail "the VM does not refer to the secret"
held=$(grep -rlF ci-real-value "$OMV_HOME" || true)
case $held in "$OMV_HOME/msb/secrets/user/"*) ;; *) fail "value stored in: $held" ;; esac
[ "$(echo "$held" | wc -l)" = 1 ] || fail "value stored more than once: $held"
# The server, started by the VM's init, and so what it starts, has the placeholder and git's settings.
server_env() {
  omsb exec ci -u root --no-tty -- sh -c 'for p in /proc/[0-9]*; do
    case $(tr "\0" " " <$p/cmdline 2>/dev/null) in */bin/node\ */orcad.js\ --bind*) tr "\0" "\n" <$p/environ ;; esac
  done'
}
server_env >"$tmp/env"
grep -qxF 'GH_TOKEN=$MSB_GH_TOKEN' "$tmp/env" || fail "orca serve has no placeholder"
grep -qx 'GIT_CONFIG_COUNT=1' "$tmp/env" || fail "orca serve has no git settings"
[ "$(vmexec sh -c 'printf "protocol=https\nhost=github.com\n\n" | git credential fill | grep ^password=')" = \
  'password=$MSB_GH_TOKEN' ] || fail "git does not use GH_TOKEN"

echo "== list a running VM"
# Only omv's own msb home may be read, whatever the environment says.
theirs=$tmp/other
listing=$(MSB_HOME=$theirs "$omv" ls)
grep -Eq '^ci +localhost/omv:latest +running +[0-9]{4}-' <<<"$listing" || fail "running VM not listed"
[ ! -e "$theirs" ] || fail "used MSB_HOME"
[ "$("$omv" list)" = "$("$omv" ls)" ] || fail "list differs from ls"
lists ci -q
lists ci -q --running
lists "" -q --stopped
listing=$("$omv" ls --format json)
grep -q '"status": "Running"' <<<"$listing" || fail "no JSON status"

theirs=$tmp/theirs

echo "== create again"
! "$omv" create ci </dev/null || fail "created over an existing VM"
serving

# Both a shutdown and a kill: orca serve has to come back by itself.
for how in "" --force; do
  echo "== stop $how and start"
  hold
  "$omv" stop $how ci
  listing=$("$omv" ls)
  grep -Eq '^ci +localhost/omv:latest +(stopped|crashed) ' <<<"$listing" || fail "stopped VM not listed"
  lists "" -q --running
  # A kill leaves the disks as they are.
  [ -n "$how" ] || clean
  "$omv" start ci
  inspect=$(omsb inspect ci --format json)
  grep -q "\"host_port\": *$first\b" <<<"$inspect" || fail "the port changed"
  vmexec omv-ready 90 || fail "orca serve did not come back"
  serving
  paired || fail "pairing lost"
  vmexec podman images >/dev/null || fail "podman after a restart"
done

echo "== start and stop"
# Fails unless omv with these arguments succeeds with a message matching $1.
says() {
  local want=$1 got
  shift
  got=$("$omv" "$@" 2>&1) || fail "omv $*: $got"
  grep -q "$want" <<<"$got" || fail "omv $*: got '$got', want '$want'"
}
says 'VM ci is already running' start ci
# Written just before the stop, to a volume and to the VM's own disk.
written() { omsb exec ci -u root --no-tty -- sh -c 'sha256sum /home/orca/written /root/written'; }
omsb exec ci -u root --no-tty -- sh -c 'head -c 50000000 /dev/urandom >/home/orca/written && cp /home/orca/written /root/written'
sums=$(written)
hold
plant
says 'VM ci is stopped' stop ci
clean
says 'VM ci is already stopped' stop ci
says 'VM ci is started' start ci
[ "$(written)" = "$sums" ] || fail "data written before the stop was lost"
unplant
for command in start stop; do
  ! "$omv" "$command" nosuch >"$tmp/log" 2>&1 || fail "omv $command nosuch: succeeded"
  grep -q 'there is no VM nosuch' "$tmp/log" || fail "omv $command nosuch: $(cat "$tmp/log")"
done

echo "== pair a stopped VM"
"$omv" stop ci
! "$omv" pair ci >"$tmp/out" 2>"$tmp/log" || fail "paired a stopped VM"
[ ! -s "$tmp/out" ] || fail "omv pair of a stopped VM printed: $(cat "$tmp/out")"
grep -q 'omv start ci' "$tmp/log" || fail "no hint: $(cat "$tmp/log")"
lists ci -q --stopped
clean
"$omv" start ci
# The link from before still works.
paired || fail "pairing lost"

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

echo "== refused without changes"
id=$(vm_id)
OMV_PAIRING_ADDRESS=wss://proxy.example refused 'not a pairing address' --recreate ci
refused 'knows no VM nosuch' --recreate nosuch
refused "reserved by VM ci, which is running" other -p "$first:80"
[ "$(vm_id)" = "$id" ] || fail "the VM was replaced"
serving

echo "== recreate"
# A setting changed with msb, and an address other than the default, which has to be kept without being
# given again.
omsb modify ci -e BYHAND=kept --next-start
# Also over a --recreate, which boots a new VM and syncs it as root.
plant
OMV_PAIRING_ADDRESS=127.0.0.2 "$omv" create --recreate ci </dev/null | tee "$tmp/log"
grep -q "use 127.0.0.2:$first\." "$tmp/log" || fail "wrong address printed"
"$omv" create --recreate ci </dev/null
unplant
[ "$(vmexec sh -c 'echo "$BYHAND"')" = kept ] || fail "a setting changed with msb was lost"
inspect=$(omsb inspect ci --format json)
grep -q '"cpus": *2\b' <<<"$inspect" || fail "CPUs not kept"
[ -z "$(ls -A "$OMV_HOME/recreate")" ] || fail "settings still saved"
[ "$(port)" = "$first" ] || fail "the port changed"
address=$(endpoint)
grep -qF "\"127.0.0.2:$first\"" <<<"$address" || fail "the address changed: $address"
OMV_PAIRING_ADDRESS=127.0.0.1 "$omv" create --recreate ci </dev/null
vmexec test -f marker || fail "home directory lost"
placeholder_only
serving
# The link from before any --recreate still connects: no new pairing is needed.
paired || fail "pairing lost on --recreate"

echo "== an address with a port, as of a proxy"
OMV_PAIRING_ADDRESS=proxy.example:7000 "$omv" create --recreate ci </dev/null | tee "$tmp/log"
grep -q 'use proxy\.example:7000\.' "$tmp/log" || fail "wrong address printed"
"$omv" create --recreate ci </dev/null
address=$(endpoint)
grep -qF '"proxy.example:7000"' <<<"$address" || fail "the address changed: $address"
# The forward is not affected by it.
[ "$(port)" = "$first" ] || fail "the port changed"
serving
# What the pairing URL tells a client to dial.
dials() {
  local decoded
  decoded=$("$omv" pair ci | sed 's/.*code=//' | tr '_-' '/+' | { base64 -d 2>/dev/null || true; }) || return 1
  grep -qF "\"endpoint\":\"ws://$1\"" <<<"$decoded"
}
dials proxy.example:7000 || fail "the pairing URL has another address"
OMV_PAIRING_ADDRESS=127.0.0.1 "$omv" create --recreate ci </dev/null
dials "127.0.0.1:$first" || fail "the pairing URL has another address"

echo "== a stopped VM keeps its ports"
"$omv" stop ci
refused "reserved by VM ci, which is stopped" other -p "$first:80"
"$omv" create --recreate ci </dev/null
# Still stopped.
lists ci -q --stopped
clean
"$omv" start ci
[ "$(port)" = "$first" ] || fail "the port changed"
paired || fail "pairing lost on --recreate of a stopped VM"

echo "== a port changed by hand"
moved=$((first + 100))
"$omv" stop ci
omsb modify ci --port-rm "127.0.0.1:$first" --port "127.0.0.1:$moved:$first"
"$omv" create --recreate ci </dev/null
lists ci -q --stopped
clean
"$omv" start ci
[ "$(port)" = "$moved" ] || fail "the changed port was not kept"
address=$(endpoint)
grep -qF "\"127.0.0.1:$moved\"" <<<"$address" || fail "wrong address: $address"
dials "127.0.0.1:$moved" || fail "the pairing URL has another address"
# The port in the VM stays as it was.
inspect=$(omsb inspect ci --format json)
forward=$(grep -A2 "\"guest_port\": *$first\b" <<<"$inspect") || fail "the forward changed"
grep -q "\"host_port\": *$moved\b" <<<"$forward" || fail "the forward changed"
serving
first=$moved

echo "== a port held by something else"
"$omv" stop ci
# Another msb's VM of the same name, which omv does not take for its own.
MSB_HOME=$theirs "$OMV_HOME/runtime/$msb_version/bin/msb" create alpine --name ci -p "127.0.0.1:$first:80"
id=$(vm_id)
refused "also called ci .*not this one: its msb directory is $theirs" --recreate ci
[ "$(vm_id)" = "$id" ] || fail "the VM was removed"
MSB_HOME=$theirs "$OMV_HOME/runtime/$msb_version/bin/msb" rm --force ci
clean
"$omv" start ci

echo "== a recreate that fails after removing the VM"
mkdir "$tmp/extra"
"$omv" create --recreate ci -v "$tmp/extra:/extra" </dev/null
mv "$tmp/extra" "$tmp/extra.away"
hold
! "$omv" create --recreate ci </dev/null || fail "recreated without a host directory"
# The VM is gone, so this is what the stop inside --recreate left.
clean
[ "$(stat -c %a "$OMV_HOME/recreate/ci.json")" = 600 ] || fail "settings not saved for their owner only"
! "$omv" create ci </dev/null || fail "created over saved settings"
mv "$tmp/extra.away" "$tmp/extra"
"$omv" create --recreate ci </dev/null
[ -z "$(ls -A "$OMV_HOME/recreate")" ] || fail "settings still saved"
[ "$(port)" = "$first" ] || fail "the port changed"
[ "$(vmexec sh -c 'echo "$BYHAND"')" = kept ] || fail "saved settings not used"
vmexec mountpoint -q /extra || fail "mount lost"
placeholder_only
serving

echo "== recreate with nested virtualization"
"$omv" create --recreate --nested-virt ci --cpus 2 --memory 3G </dev/null
[ "$(port)" = "$first" ] || fail "the port changed"
vmexec test -f marker || fail "home directory lost"
placeholder_only
# orca serve, and so the agents it starts, use the msb volume, over restarts too.
msb_volume() {
  server_env >"$tmp/env"
  grep -qx 'MSB_HOME=/msb' "$tmp/env" || fail "orca serve has no MSB_HOME"
  vmexec mountpoint -q /msb || fail "no volume at /msb"
  vmexec test -c /dev/kvm -a -w /dev/kvm || fail "no KVM in the VM"
}
msb_volume
hold
"$omv" stop ci
clean
"$omv" start ci
msb_volume

echo "== update"
# Newer images: one that changes a setting of the image and leaves a mark, and one that never gets ready.
printf 'FROM localhost/omv\nUSER root\nRUN touch /etc/omv-ci-next\nUSER orca\nENV PATH=/opt/omv-ci:$PATH\nLABEL org.opencontainers.image.version=9.9.9\n' |
  "$engine" build -q -t localhost/omv-ci-next -
printf 'FROM localhost/omv-ci-next\nUSER root\nRUN printf "#!/bin/sh\\nexit 1\\n" >/usr/local/bin/omv-ready\nUSER orca\n' |
  "$engine" build -q -t localhost/omv-ci-broken -
for i in next broken; do "$engine" save "localhost/omv-ci-$i" | omsb load -t "localhost/omv-ci-$i"; done
update() { OMV_VM_IMAGE=$1 "$omv" update ci "${@:2}" </dev/null >"$tmp/log" 2>&1; }
image_digest() { omsb inspect ci --format json | sed -n 's/.*"manifest_digest": *"\([^"]*\)".*/\1/p'; }
on_next() { vmexec test -f /etc/omv-ci-next; }

id=$(vm_id)
old=$(image_digest)
update localhost/omv && grep -q 'already up to date' "$tmp/log" || fail "not up to date: $(cat "$tmp/log")"
! update localhost/omv-ci-next || fail "updated without confirmation"
grep -q 'with --yes' "$tmp/log" || fail "no hint: $(cat "$tmp/log")"
[ "$(vm_id)" = "$id" ] || fail "the VM was replaced"
serving

first=$(port)
update localhost/omv-ci-next --yes || fail "update: $(cat "$tmp/log")"
cat "$tmp/log"
grep -q 'version 9.9.9' "$tmp/log" || fail "no target version"
on_next || fail "not on the new image"
[ "$(image_digest)" != "$old" ] || fail "the digest did not change"
vm_path=$(vmexec sh -c 'echo "$PATH"')
grep -qF ':/opt/omv-ci:' <<<"$vm_path" || fail "the old image's PATH was kept"
[ "$(port)" = "$first" ] || fail "the port changed"
vmexec test -f marker || fail "home directory lost"
placeholder_only
serving
paired || fail "pairing lost on update"
[ -z "$(ls -A "$OMV_HOME/recreate")" ] || fail "settings still saved"

echo "== the image stays when its tag moves"
new=$(image_digest)
"$engine" save localhost/omv | omsb load -t localhost/omv-ci-next
"$omv" stop ci
clean
"$omv" start ci
on_next || fail "a start changed the image"

echo "== a failed update"
"$engine" save localhost/omv-ci-next | omsb load -t localhost/omv-ci-next
broken() {
  ! update localhost/omv-ci-broken --yes || fail "updated to a broken image"
  grep -q 'may have started and changed the home volume' "$tmp/log" || fail "no state: $(cat "$tmp/log")"
  [ -f "$OMV_HOME/recreate/ci.json" ] || fail "settings not saved"
}
# A new VM that cannot even boot never mounts the volumes, so this is what the stop inside the update left.
mv "$tmp/extra" "$tmp/extra.away"
hold
broken
grep -q 'create VM: .*mount .*No such file or directory' "$tmp/log" || fail "not failed before the boot: $(cat "$tmp/log")"
clean
mv "$tmp/extra.away" "$tmp/extra"
"$omv" create --recreate ci </dev/null || fail "no way back"
# Back to the image it had.
hold
broken
# What the stop of the new VM left.
clean
"$omv" create --recreate ci </dev/null || fail "no way back"
[ "$(image_digest)" = "$new" ] && on_next || fail "not back on the image it had"
vmexec test -f marker || fail "home directory lost"
paired || fail "pairing lost"
# Or on to another image.
broken
update localhost/omv --yes || fail "update after a failed one: $(cat "$tmp/log")"
[ "$(image_digest)" = "$old" ] || fail "wrong image"
[ -z "$(ls -A "$OMV_HOME/recreate")" ] || fail "settings still saved"
vmexec test -f marker || fail "home directory lost"
serving
paired || fail "pairing lost"

echo "== update of a stopped VM"
"$omv" stop ci
# Without a terminal or --yes, refused before anything boots.
! update localhost/omv-ci-next || fail "updated without confirmation"
lists ci -q --stopped
clean
update localhost/omv-ci-next --yes || fail "update of a stopped VM: $(cat "$tmp/log")"
cat "$tmp/log"
grep -q 'VM ci is stopped. It is booted' "$tmp/log" || fail "no warning for a stopped VM"
grep -q 'VM ci is updated, and stopped as before' "$tmp/log" || fail "not said to be stopped"
# At once: a VM that omv had only booted attached would still be running.
listing=$("$omv" ls)
grep -Eq '^ci .* stopped ' <<<"$listing" || fail "not stopped after the update: $listing"
clean
"$omv" start ci
on_next || fail "not on the new image"
vmexec test -f marker || fail "home directory lost"
paired || fail "pairing lost"

echo "== a failed update of a stopped VM"
"$omv" stop ci
! update localhost/omv-ci-broken --yes || fail "updated to a broken image"
grep -q 'It was stopped before' "$tmp/log" || fail "no state: $(cat "$tmp/log")"
lists "" -q
clean
[ -f "$OMV_HOME/recreate/ci.stopped" ] || fail "forgot that the VM was stopped"
# The retry that succeeds leaves it stopped.
update localhost/omv-ci-next --yes || fail "retry: $(cat "$tmp/log")"
lists ci -q --stopped
clean
[ -z "$(ls -A "$OMV_HOME/recreate")" ] || fail "state still saved"
"$omv" start ci
on_next || fail "not on the image"
vmexec test -f marker || fail "home directory lost"
paired || fail "pairing lost"

echo "== a failed recreate of a stopped VM"
"$omv" create --recreate ci -v "$tmp/extra:/extra" </dev/null
"$omv" stop ci
mv "$tmp/extra" "$tmp/extra.away"
! "$omv" create --recreate ci </dev/null >"$tmp/log" 2>&1 || fail "recreated without a host directory"
grep -q 'It was stopped before' "$tmp/log" || fail "no state: $(cat "$tmp/log")"
lists "" -q
clean
mv "$tmp/extra.away" "$tmp/extra"
"$omv" create --recreate ci </dev/null >"$tmp/log" 2>&1 || fail "retry: $(cat "$tmp/log")"
grep -q 'VM ci is ready, and stopped as before' "$tmp/log" || fail "not said to be stopped: $(cat "$tmp/log")"
lists ci -q --stopped
clean
[ -z "$(ls -A "$OMV_HOME/recreate")" ] || fail "state still saved"
"$omv" start ci
vmexec test -f marker || fail "home directory lost"
paired || fail "pairing lost"

echo "== expand a volume"
# Fails unless `omv volume expand` with these arguments fails with a message matching $1.
not_expanded() {
  local want=$1
  shift
  ! "$omv" volume expand "$@" >"$tmp/log" 2>&1 || fail "omv volume expand $*: succeeded"
  grep -q "$want" "$tmp/log" || fail "omv volume expand $*: got '$(cat "$tmp/log")', want '$want'"
}
disk=$OMV_HOME/msb/volumes/ci-home-orca/disk.raw
size=$(stat -c %s "$disk")
not_expanded 'in use by running VM ci;' ci-home-orca 2G
not_expanded 'has no volume nosuch' nosuch 2G
omsb volume create plain
not_expanded 'directory volume' plain 2G
omsb volume rm plain
"$omv" stop ci
not_expanded 'can only be made larger' ci-home-orca 1G
not_expanded 'can only be made larger' ci-home-orca 512M
[ "$(stat -c %s "$disk")" = "$size" ] || fail "a refused expand changed the disk"
"$omv" volume expand ci-home-orca 2G || fail "not expanded"
"$omv" start ci || fail "did not start after an expand"
# In KiB, less what ext4 uses itself.
[ "$(vmexec df --output=size /home/orca | tail -n 1)" -gt 1800000 ] || fail "the VM does not see the new size"
vmexec test -f marker || fail "home directory lost"
vmexec omv-ready 90 || fail "orca serve did not come back"
paired || fail "pairing lost"
# msb's own record of the size is stale, which must not matter to --recreate.
"$omv" create --recreate ci </dev/null
vmexec test -f marker || fail "home directory lost"
serving

echo "== remove a secret"
"$omv" stop ci
warning=$("$omv" secret rm ci-github 2>&1)
grep -q 'VM ci uses ci-github' <<<"$warning" || fail "no warning about the VM"
! "$omv" start ci || fail "started without its secret"

echo "== leftover volumes"
omsb rm --force ci
lists "[]" --format json
! "$omv" create ci </dev/null || fail "reused volumes without being told to"

echo "All tests passed."
