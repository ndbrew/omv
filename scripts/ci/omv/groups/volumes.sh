#!/bin/bash
# A failed recreate, nested virtualization, volume expand, and what is left without the VM.
# shellcheck source=scripts/ci/omv/lib.sh
. "$(dirname "$0")/../lib.sh"

used_vm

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

echo "All tests passed."
