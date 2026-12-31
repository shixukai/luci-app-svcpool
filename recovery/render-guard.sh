#!/bin/sh
# Run from the repository root. Write only the rendered script to stdout.
set -eu
ip=${1:?expected one IPv4 address}
case "$ip" in *[!0-9.]*) exit 2;; esac
printf '%s\n' "$ip" | awk -F '[.]' '
 NF!=4 {exit 2}
 {for(i=1;i<=4;i++) if($i !~ /^(0|[1-9][0-9]?[0-9]?)$/ || $i+0>255) exit 2}'
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
pattern=$(printf '%s' "$ip" | sed 's/[.]/[.]/g')
sed "s/@ADDRESS@/$ip/g;s/@PATTERN@/$pattern/g" recovery/wg.patch.in > "$tmp/rules"
cp pkg/etc/svcpool/guard "$tmp/guard"
patch -s -f "$tmp/guard" < "$tmp/rules" >&2
sh -n "$tmp/guard"
cat "$tmp/guard"
