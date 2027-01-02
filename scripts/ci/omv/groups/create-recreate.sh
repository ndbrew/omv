#!/bin/bash
# One VM, from first use through stopping, starting and omv create --recreate. Each section starts from the VM as
# the ones before it left it.
# shellcheck source=scripts/ci/omv/lib.sh
. "$(dirname "$0")/../lib.sh"

echo "== list before first use"
lists "" 2>"$tmp/err"
grep -qx 'No sandboxes found.' "$tmp/err" || fail "no message for an empty list"
lists "[]" --format json
lists "" -q
[ ! -e "$OMV_HOME" ] || fail "listing created omv's directory"

file_secrets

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
paired || fail "the pairing URL does not work"

echo "== restart a killed orca serve"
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
echo "== secrets"
placeholder_only
# The VM refers to the value in the store, and the only file holding it is the store's.
inspect=$(omsb inspect ci --format json)
grep -q '"reference": *"ci-github"' <<<"$inspect" || fail "the VM does not refer to the secret"
held=$(grep -rlF ci-real-value "$OMV_HOME" || true)
case $held in "$OMV_HOME/msb/secrets/user/"*) ;; *) fail "value stored in: $held" ;; esac
[ "$(echo "$held" | wc -l)" = 1 ] || fail "value stored more than once: $held"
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
says 'VM ci is already running' start ci
# Written just before the stop, to a volume and to the VM's own disk.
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
