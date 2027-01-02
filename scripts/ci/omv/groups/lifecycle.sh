#!/bin/bash
# One VM, from first use through stopping, starting, omv create --recreate, nested virtualization, updates and
# volume expand to what is left without it. Each section starts from the VM as the ones before it left it, so do
# not split this up: what one leaves behind is what the next ones are tested on.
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
says_how_to_pair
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

echo "== omv and omsb share one msb"
# Downloaded by omsb, on a machine that never ran omv, it is the one omv uses.
shared=$tmp/shared
OMV_HOME=$shared omsb --version 2>"$tmp/err" >/dev/null || fail "omsb on first use: $(cat "$tmp/err")"
grep -q "^Downloading msb $msb_version to $shared/runtime/$msb_version$" "$tmp/err" || fail "omsb: $(cat "$tmp/err")"
OMV_HOME=$shared "$omv" ls >/dev/null 2>"$tmp/err" || fail "omv ls after omsb: $(cat "$tmp/err")"
! grep -q Downloading "$tmp/err" || fail "omv downloaded msb again"
# And the other way round: omv installed this one, in create above.
omsb --version 2>"$tmp/err" >/dev/null || fail "omsb: $(cat "$tmp/err")"
! grep -q Downloading "$tmp/err" || fail "omsb downloaded msb again"

echo "== omsb"
# Its msb directory is omv's, whatever the environment says.
listing=$(MSB_HOME=$tmp/other omsb list)
grep -q '^ci ' <<<"$listing" || fail "omsb list does not show the VM"
[ ! -e "$tmp/other" ] || fail "omsb used MSB_HOME"
volumes=$(omsb volume list)
grep -q '^ci-home-orca ' <<<"$volumes" || fail "omsb volume list does not show the VM's volume"
status=0
vmexec sh -c 'exit 7' || status=$?
[ "$status" = 7 ] || fail "omsb exec: exit status $status, want 7"
# Interactively: script gives omsb a terminal to pass on, and types into it.
typed=$({ sleep 5; echo typed; sleep 5; } |
  timeout 60 script -qec "'$tmp/bin/omsb' exec ci -- sh -c 'test -t 0 && test -t 1 && read x && echo got-\$x'" /dev/null) ||
  fail "omsb exec in a terminal: $typed"
grep -q got-typed <<<"$typed" || fail "omsb exec in a terminal: got '$typed'"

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
  "$omv" start ci >"$tmp/log" 2>&1 || fail "omv start: $(cat "$tmp/log")"
  unprinted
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
refused 'not a pairing address' --recreate ci --pair-address wss://proxy.example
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
"$omv" create --recreate ci --pair-address 127.0.0.2 </dev/null | tee "$tmp/log"
says_how_to_pair
! grep -qF 127.0.0.2 "$tmp/log" || fail "the pairing address was printed"
"$omv" create --recreate ci </dev/null
unplant
[ "$(vmexec sh -c 'echo "$BYHAND"')" = kept ] || fail "a setting changed with msb was lost"
inspect=$(omsb inspect ci --format json)
grep -q '"cpus": *2\b' <<<"$inspect" || fail "CPUs not kept"
[ -z "$(ls -A "$OMV_HOME/recreate")" ] || fail "settings still saved"
[ "$(port)" = "$first" ] || fail "the port changed"
address=$(endpoint)
grep -qF "\"127.0.0.2:$first\"" <<<"$address" || fail "the address changed: $address"
"$omv" create --recreate ci --pair-address 127.0.0.1 </dev/null | tee "$tmp/log"
says_how_to_pair
vmexec test -f marker || fail "home directory lost"
placeholder_only
serving
# The link from before any --recreate still connects: no new pairing is needed.
paired || fail "pairing lost on --recreate"
pairs

echo "== an address with a port, as of a proxy"
"$omv" create --recreate ci --pair-address proxy.example:7000 </dev/null | tee "$tmp/log"
says_how_to_pair
! grep -qF proxy.example "$tmp/log" || fail "the pairing address was printed"
"$omv" create --recreate ci </dev/null
address=$(endpoint)
grep -qF '"proxy.example:7000"' <<<"$address" || fail "the address changed: $address"
# The forward is not affected by it.
[ "$(port)" = "$first" ] || fail "the port changed"
serving
dials proxy.example:7000 || fail "the pairing URL has another address"
"$omv" create --recreate ci --pair-address 127.0.0.1 </dev/null
dials "127.0.0.1:$first" || fail "the pairing URL has another address"

echo "== a stopped VM keeps its ports"
"$omv" stop ci
refused "reserved by VM ci, which is stopped" other -p "$first:80"
"$omv" create --recreate ci </dev/null | tee "$tmp/log"
says_how_to_pair stopped
# Still stopped.
lists ci -q --stopped
clean
"$omv" start ci
[ "$(port)" = "$first" ] || fail "the port changed"
paired || fail "pairing lost on --recreate of a stopped VM"
pairs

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
# Back to the port it has in the VM, as a client in the VM, which pairs tries a link with, dials that one.
"$omv" stop ci
omsb modify ci --port-rm "127.0.0.1:$moved" --port "127.0.0.1:$first:$first"
"$omv" create --recreate ci </dev/null
"$omv" start ci
pairs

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
msb_volume
hold
"$omv" stop ci
clean
"$omv" start ci
msb_volume

echo "== update"
newer_images
id=$(vm_id)
old=$(image_digest)
update localhost/omv && grep -q 'already up to date' "$tmp/log" || fail "not up to date: $(cat "$tmp/log")"
! update localhost/omv-ci-next || fail "updated without confirmation"
grep -q 'with --yes' "$tmp/log" || fail "no hint: $(cat "$tmp/log")"
[ "$(vm_id)" = "$id" ] || fail "the VM was replaced"
serving

first=$(port)
update localhost/omv-ci-next --yes || fail "update: $(cat "$tmp/log")"
says_how_to_pair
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
pairs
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
says_how_to_pair
[ "$(image_digest)" = "$old" ] || fail "wrong image"
[ -z "$(ls -A "$OMV_HOME/recreate")" ] || fail "settings still saved"
vmexec test -f marker || fail "home directory lost"
serving
paired || fail "pairing lost"
pairs
placeholder_only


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
says_how_to_pair stopped
# At once: a VM that omv had only booted attached would still be running.
listing=$("$omv" ls)
grep -Eq '^ci .* stopped ' <<<"$listing" || fail "not stopped after the update: $listing"
clean
"$omv" start ci
on_next || fail "not on the new image"
vmexec test -f marker || fail "home directory lost"
paired || fail "pairing lost"
pairs
placeholder_only

echo "== a failed update of a stopped VM"
"$omv" stop ci
! update localhost/omv-ci-broken --yes || fail "updated to a broken image"
grep -q 'It was stopped before' "$tmp/log" || fail "no state: $(cat "$tmp/log")"
unprinted
lists "" -q
clean
[ -f "$OMV_HOME/recreate/ci.stopped" ] || fail "forgot that the VM was stopped"
# The retry that succeeds leaves it stopped.
update localhost/omv-ci-next --yes || fail "retry: $(cat "$tmp/log")"
says_how_to_pair stopped
lists ci -q --stopped
clean
[ -z "$(ls -A "$OMV_HOME/recreate")" ] || fail "state still saved"
"$omv" start ci
on_next || fail "not on the image"
vmexec test -f marker || fail "home directory lost"
paired || fail "pairing lost"
pairs
placeholder_only

echo "== a failed recreate of a stopped VM"
"$omv" create --recreate ci -v "$tmp/extra:/extra" </dev/null
"$omv" stop ci
mv "$tmp/extra" "$tmp/extra.away"
! "$omv" create --recreate ci </dev/null >"$tmp/log" 2>&1 || fail "recreated without a host directory"
grep -q 'It was stopped before' "$tmp/log" || fail "no state: $(cat "$tmp/log")"
unprinted
lists "" -q
clean
mv "$tmp/extra.away" "$tmp/extra"
"$omv" create --recreate ci </dev/null >"$tmp/log" 2>&1 || fail "retry: $(cat "$tmp/log")"
grep -q 'VM ci is ready, and stopped as before' "$tmp/log" || fail "not said to be stopped: $(cat "$tmp/log")"
says_how_to_pair stopped
lists ci -q --stopped
clean
[ -z "$(ls -A "$OMV_HOME/recreate")" ] || fail "state still saved"
"$omv" start ci
vmexec test -f marker || fail "home directory lost"
paired || fail "pairing lost"
pairs
placeholder_only


echo "== expand a volume"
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

echo "== remove"
"$omv" create --recreate ci --no-secrets -v ci-data:/data </dev/null
"$omv" start ci
vmexec sh -c 'echo kept >/home/orca/before-rm'
not_removed 'there is no VM nosuch' nosuch
# A volume that only has the name of a VM's own is not deleted.
omsb volume create other-home-orca
not_removed 'cannot show that it made other-home-orca' --volumes --yes other
has_volume other-home-orca || fail "a volume omv did not make was deleted"
# Nor is it mounted anywhere but in a VM of its name.
! "$omv" create third -v other-home-orca:/data </dev/null >"$tmp/log" 2>&1 || fail "mounted another VM's volume"
grep -q 'only a VM named other' "$tmp/log" || fail "no reason: $(cat "$tmp/log")"
# rm stops nothing, whatever it is told.
id=$(vm_id)
not_removed 'omv stop ci' ci
not_removed 'omv stop ci' --yes ci
not_removed 'omv stop ci' --volumes --yes ci
typed ci rm --volumes ci && fail "removed a running VM"
grep -q 'omv stop ci' "$tmp/log" || fail "no hint: $(cat "$tmp/log")"
[ "$(vm_id)" = "$id" ] || fail "the VM was replaced"
lists ci -q --running
# msb itself must refuse to remove a running VM, as rm relies on it should one be started under it.
running=$(OMV_TEST_RUNNING_VM=ci go test -count=1 -v -run '^TestRemoveStoppedVMRefusesRunning$' ./internal/msb) ||
  fail "removing a running VM: $running"
grep -q -- '--- PASS: TestRemoveStoppedVMRefusesRunning' <<<"$running" || fail "not tested: $running"
lists ci -q --running

"$omv" stop ci
not_removed 'with --yes' --volumes ci
# "y" is not enough to delete data.
declined y rm --volumes ci
[ "$(vm_id)" = "$id" ] || fail "the VM was replaced"
# What a run that did not finish leaves, for rm to remove: otherwise there is nothing saved to find afterwards.
echo '{}' >"$OMV_HOME/recreate/ci.json"
touch "$OMV_HOME/recreate/ci.stopped"
# A stopped VM is removed without a question.
"$omv" rm ci </dev/null >"$tmp/log" 2>&1 || fail "omv rm: $(cat "$tmp/log")"
cat "$tmp/log"
lists "[]" --format json
for v in ci-home-orca ci-omv-images ci-msb ci-data; do
  has_volume "$v" || fail "volume $v is gone"
  grep -Eq "$v +[0-9.]+ [KMG]iB" "$tmp/log" || fail "no size of $v"
done
[ -z "$(ls -A "$OMV_HOME/recreate")" ] || fail "state still saved"
not_removed 'omv rm --volumes ci' ci
! "$omv" create ci </dev/null || fail "reused volumes without being told to"
# Still ci's, though ci is gone: rm --volumes would delete what another VM wrote to it.
! "$omv" create other -v ci-home-orca:/data </dev/null >"$tmp/log" 2>&1 || fail "mounted a removed VM's volume"
grep -q 'only a VM named ci' "$tmp/log" || fail "no reason: $(cat "$tmp/log")"
lists "[]" --format json

# Nor are they deleted while another VM holds one, also when its settings no longer say so: after msb modify
# --next-start only what it runs with does.
omsb create --name borrower --memory 1G --mount-named ci-msb:/data:kind=disk,size=10G localhost/omv
omsb modify borrower --volume-rm /data --next-start
not_removed 'also mounted by VM borrower' --volumes --yes ci
# Nor by create, which does not offer to start fresh.
declined d create ci
grep -q 'also mounted by VM borrower' "$tmp/log" || fail "no reason: $(cat "$tmp/log")"
for v in ci-home-orca ci-omv-images ci-msb; do
  has_volume "$v" || fail "volume $v is gone"
done
omsb rm --force borrower
lists "[]" --format json

# The same name gets the volumes back.
typed r create ci --cpus 2 --memory 3G -v ci-data:/data -v "$tmp/extra:/extra" ||
  fail "create on kept volumes: $(cat "$tmp/log")"
[ "$(vmexec cat before-rm)" = kept ] || fail "home directory lost"
# Mounted while the VM's own volumes are deleted, and with something in them to lose.
omsb exec ci -u root --no-tty -- sh -c 'echo mine >/data/in-volume && echo mine >/extra/in-directory' ||
  fail "write to the mounts"

"$omv" stop ci
typed ci rm --volumes ci || fail "omv rm --volumes: $(cat "$tmp/log")"
cat "$tmp/log"
lists "[]" --format json
for v in ci-home-orca ci-omv-images ci-msb; do
  ! has_volume "$v" || fail "volume $v is left"
done
has_volume ci-data || fail "a volume added with -v was deleted"
[ "$(find "$OMV_HOME/msb/volumes/ci-data" -name in-volume -exec cat {} +)" = mine ] ||
  fail "what was in a volume added with -v was deleted"
[ "$(cat "$tmp/extra/in-directory")" = mine ] || fail "what was in a host directory was deleted"
not_removed 'there is no VM ci' --volumes --yes ci
