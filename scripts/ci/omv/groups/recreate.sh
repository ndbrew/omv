#!/bin/bash
# omv create --recreate: what it keeps, what it refuses and the ports.
# shellcheck source=scripts/ci/omv/lib.sh
. "$(dirname "$0")/../lib.sh"

theirs=$tmp/theirs
new_vm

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

