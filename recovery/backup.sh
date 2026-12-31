#!/bin/sh
# Run on a trusted workstation. The archive contains private router data.
set -eu
umask 077
host=${1:?SSH host required}
out=${2:?new private directory outside the source tree required}
mkdir -m 700 "$out"
ssh -o BatchMode=yes -o StrictHostKeyChecking=yes "$host" 'sysupgrade -k -b -' > "$out/openwrt.tar.gz"
ssh -o BatchMode=yes -o StrictHostKeyChecking=yes "$host" 'apk list --installed 2>/dev/null' > "$out/packages.txt"
test -s "$out/packages.txt"
gzip -t "$out/openwrt.tar.gz"
tar -tzf "$out/openwrt.tar.gz" > "$out/files.txt"
for path in etc/svcpool/pool etc/svcpool/config.json etc/svcpool/guard etc/svcpool/live etc/pw-login6/config.json etc/pw-login6/rules.nft etc/pw-dns-ha/worker etc/ceac-route/rules etc/config/network etc/config/passwall etc/config/firewall lib/upgrade/keep.d/svcpool; do
 grep -Fxq "$path" "$out/files.txt" || { echo "Missing $path" >&2; exit 1; }
done
(cd "$out" && shasum -a 256 openwrt.tar.gz packages.txt > SHA256SUMS && shasum -a 256 -c SHA256SUMS)
