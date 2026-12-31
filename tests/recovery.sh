#!/bin/sh
set -eu
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
for script in recovery/*.sh recovery/optional/etc/init.d/* recovery/optional/etc/pw-dns-ha/guard recovery/optional/etc/pw-dns-ha/worker recovery/optional/etc/pw-login6/refresh; do
 sh -n "$script"
done
for bad in 192.0.2.256 192.0.02.1 192.0.2.1/24 1..2.3 '1.2.3.4;'; do
 if sh recovery/render-guard.sh "$bad" > /dev/null 2>&1; then exit 1; fi
done
sh recovery/render-guard.sh 192.0.2.10 > "$t/guard"
grep -Fq 'iifname "wg" ip saddr 192.0.2.10 accept;' "$t/guard"
grep -Fq 'ip saddr 192.0.2.10 tcp dport 443' "$t/guard"
grep -Fq '192[.]0[.]2[.]10 accept$' "$t/guard"
for service in svcpool ceac-route pw-dns-ha pw-login6; do
 grep -Fxq "/etc/init.d/$service" recovery/svcpool.keep
 grep -Fxq "/etc/$service/" recovery/svcpool.keep
done
