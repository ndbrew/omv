#!/bin/bash
# omv update of a running VM, and updates that fail.
# shellcheck source=scripts/ci/omv/lib.sh
. "$(dirname "$0")/../lib.sh"

mkdir "$tmp/extra"
used_vm --nested-virt -v "$tmp/extra:/extra"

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

