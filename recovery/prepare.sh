#!/bin/sh
# On the router: sh prepare.sh < svcpool.keep
set -eu
umask 077
dest=/lib/upgrade/keep.d/svcpool
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cat > "$work/list"
test -s "$work/list"
if [ -e "$dest" ]; then
 cmp -s "$work/list" "$dest" || { echo "Existing list differs" >&2; exit 1; }
fi
check(){
 while IFS= read -r f; do
  case "$f" in
   /etc/*|/usr/lib/lua/luci/*|/lib/upgrade/keep.d/svcpool) ;;
   *) return 1;;
  esac
  [ "$f" = "$dest" ] || [ -e "$f" ] || { echo "Missing $f" >&2; return 1; }
 done < "$work/list"
}
check
if [ ! -e "$dest" ]; then
 cp "$work/list" "$dest"
fi
sysupgrade -l > "$work/files"
while IFS= read -r f; do
 case "$f" in
  */) grep -qF "$f" "$work/files" ;;
  *) grep -qxF "$f" "$work/files" ;;
 esac || { echo "Missing in sysupgrade: $f" >&2; exit 1; }
done < "$work/list"
for f in /etc/svcpool/guard /etc/svcpool/config.json /etc/svcpool/live /etc/svcpool/pool /etc/pw-login6/config.json /etc/pw-login6/rules.nft /etc/config/network /etc/config/passwall /etc/config/firewall; do
 grep -qxF "$f" "$work/files" || { echo "Missing in sysupgrade: $f" >&2; exit 1; }
done
echo 'Upgrade list verified'
