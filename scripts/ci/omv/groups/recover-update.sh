#!/bin/bash
# One VM through a failed recreate, nested virtualization, updates and recreates that fail, both running and
# stopped, and then volume expand and what is left without the VM. Each section starts from the VM as the ones
# before it left it.
# shellcheck source=scripts/ci/omv/lib.sh
. "$(dirname "$0")/../lib.sh"

# The history that create-recreate.sh leaves, so that what follows is tested on such a VM.
echo "== a VM that has been in use"
file_secrets
# msb comes with the first `omv create`, which fails here for want of an image.
! OMV_VM_IMAGE=invalid.invalid/none:1 "$omv" create ci </dev/null || fail "created a VM without an image"
"$engine" save localhost/omv | omsb load -t localhost/omv
printf 'ci-real-value' | "$omv" secret set ci-github --env GH_TOKEN
"$omv" create ci --cpus 2 --memory 3G --secret ci-github </dev/null
first=$(port)
url=$("$omv" pair ci)
# Connects once, or Orca does not keep the link over a restart.
paired || fail "the pairing URL does not work"
vmexec touch marker
# Stopped, which writes the disks out, and then killed once.
"$omv" stop ci
"$omv" start ci
vmexec omv-ready 90 || fail "orca serve did not come back"
"$omv" stop --force ci
"$omv" start ci
vmexec omv-ready 90 || fail "orca serve did not come back"
# A setting changed with msb, and the address changed to a proxy's and back.
omsb modify ci -e BYHAND=kept --next-start
OMV_PAIRING_ADDRESS=127.0.0.2 "$omv" create --recreate ci </dev/null
OMV_PAIRING_ADDRESS=proxy.example:7000 "$omv" create --recreate ci </dev/null
OMV_PAIRING_ADDRESS=127.0.0.1 "$omv" create --recreate ci </dev/null
# A host port changed by hand, and recreates of the stopped VM.
moved=$((first + 100))
"$omv" stop ci
omsb modify ci --port-rm "127.0.0.1:$first" --port "127.0.0.1:$moved:$first"
"$omv" create --recreate ci </dev/null
"$omv" create --recreate ci </dev/null
"$omv" start ci
first=$moved
[ "$(port)" = "$first" ] || fail "the changed port was not kept"
[ "$(vmexec sh -c 'echo "$BYHAND"')" = kept ] || fail "a setting changed with msb was lost"
vmexec test -f marker || fail "home directory lost"
placeholder_only
serving
paired || fail "pairing lost"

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
# At once: a VM that omv had only booted attached would still be running.
listing=$("$omv" ls)
grep -Eq '^ci .* stopped ' <<<"$listing" || fail "not stopped after the update: $listing"
clean
"$omv" start ci
on_next || fail "not on the new image"
vmexec test -f marker || fail "home directory lost"
paired || fail "pairing lost"
placeholder_only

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
placeholder_only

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

echo "== leftover volumes"
omsb rm --force ci
lists "[]" --format json
! "$omv" create ci </dev/null || fail "reused volumes without being told to"
