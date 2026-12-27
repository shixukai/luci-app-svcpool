#!/bin/sh
# Network changes stay inside a fresh namespace. The default guard tests need CAP_NET_ADMIN there.
set -eu
if [ "$(id -u)" -eq 0 ]; then
    echo "Run as a regular user with sudo access." >&2
    exit 1
fi
work=$(mktemp -d /tmp/svcpool-net.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
trap 'exit 1' INT TERM HUP
go test -c -o "$work/check" .
sed "s|^cd /tmp/svcpool$|cd $work|" pkg/etc/svcpool/guard > "$work/guard"
sudo unshare --net -- sh -eu -s -- "$(id -un)" "$work" "$(readlink /proc/self/ns/net)" <<'ISOLATED'
test "$(readlink /proc/self/ns/net)" != "$3"
ip link set lo up
ip addr add 192.0.2.1/32 dev lo
ip -6 addr add 2001:db8::1/128 dev lo nodad
nft -f - <<'NFT'
table inet passwall {
 set psw_black { type ipv4_addr; }
 set psw_black_static { type ipv4_addr; }
 set psw_gfw { type ipv4_addr; }
 chain PSW_NAT {
 type nat hook prerouting priority dstnat; policy accept;
 tcp dport { 80, 443, 993 } ip daddr @psw_black redirect to :1041
 tcp dport 443 ip daddr @psw_black_static redirect to :1041
 tcp dport 443 ip daddr @psw_gfw redirect to :1041
 }
 chain out { type nat hook output priority dstnat; policy accept; tcp dport 443 redirect to :17645; }
}
table inet pw_login6 {
 set targets {type ipv6_addr; }
 chain pre {type nat hook prerouting priority dstnat; policy accept; iifname "br-lan" ip6 daddr @targets tcp dport 443 redirect to :16461; }
}
NFT
sh "$2/guard" apply
sh "$2/guard" apply
test "$(nft list ruleset | grep -c 'comment "svcpool"')" = 4
# A partial reload must neither go unnoticed nor remove the other family.
drop_one(){
 h=$(nft -a list chain inet passwall PSW_NAT | awk '/@psw_gfw .*comment "svcpool"/ {print $NF;exit}')
 nft delete rule inet passwall PSW_NAT handle "$h"
}
drop_one
sh "$2/guard" apply
test "$(nft list ruleset | grep -c 'comment "svcpool"')" = 4
before=$(nft -a list chain inet passwall PSW_NAT)
sh "$2/guard" apply
test "$before" = "$(nft -a list chain inet passwall PSW_NAT)"
sh "$2/guard" apply ipv4 && exit 1
test "$(cat "$2/mode")" = ipv4-only
test "$(nft list chain inet pw_login6 pre | grep -c 'comment "svcpool"')" = 0
sh "$2/guard" apply
nft flush chain inet pw_login6 pre
nft 'add rule inet pw_login6 pre iifname "br-lan" ip6 daddr @targets tcp dport 80 redirect to :16461'
sh "$2/guard" apply && exit 1
test "$(nft list chain inet pw_login6 pre | grep -c 'comment "svcpool"')" = 0
nft flush chain inet pw_login6 pre
sh "$2/guard" apply && exit 1
test "$(cat "$2/mode")" = ipv4-only
test "$before" = "$(nft -a list chain inet passwall PSW_NAT)"
nft 'add rule inet pw_login6 pre iifname "br-lan" ip6 daddr @targets tcp dport 443 redirect to :16461'
nft 'add rule inet pw_login6 pre iifname "br-lan" ip6 daddr @targets tcp dport 443 counter redirect to :17645 comment "svcpool"'
nft flush chain inet svc_guard input
sh "$2/guard" apply
test "$(cat "$2/mode")" = active
test "$(nft list chain inet svc_guard input | grep -c '17645 drop')" = 1
nft list chain inet pw_login6 pre | awk '/:17645/{n++} /:16461/{if(n!=1) exit 1} END{if(n!=1) exit 1}'
nft 'insert rule inet passwall PSW_NAT tcp dport 443 redirect to :17645 comment "svcpool"'
sh "$2/guard" apply
test "$(nft list ruleset | grep -c 'comment "svcpool"')" = 4
nft insert rule inet svc_guard input iifname lo accept
runuser -u "$1" -- env NS=yes "$2/check" -test.v -test.timeout 30s -test.run 'Test(Original|Relay|XRelay)$'
nft flush chain inet passwall PSW_NAT
sh "$2/guard" apply && exit 1
test "$(cat "$2/mode")" = ipv6-only
test "$(nft list chain inet pw_login6 pre | grep -c 'comment "svcpool"')" = 1
sh "$2/guard" clean
nft delete table inet passwall
nft delete table inet pw_login6
env ORIGINAL_NETNS="$3" NS_GUARD=isolated setpriv --no-new-privs --reuid="$(id -u "$1")" --regid="$(id -g "$1")" --clear-groups --inh-caps=+net_admin --ambient-caps=+net_admin --bounding-set=-all,+net_admin "$2/check" -test.v -test.timeout 30s -test.run '^TestDefaultNetwork$'
test "$(nft list ruleset | grep -c svcpool)" = 0
ISOLATED
