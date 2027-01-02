#!/bin/bash
# omv update and --recreate of a stopped VM.
# shellcheck source=scripts/ci/omv/lib.sh
. "$(dirname "$0")/../lib.sh"

mkdir "$tmp/extra"
used_vm --nested-virt -v "$tmp/extra:/extra"
newer_images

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

