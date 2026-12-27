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
 tcp dport 443 ip daddr @psw_black redirect to :1041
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
nft insert rule inet svc_guard input iifname lo accept
runuser -u "$1" -- env NS=yes "$2/check" -test.v -test.timeout 30s -test.run 'Test(Original|Relay|XRelay)$'
sh "$2/guard" clean
nft delete table inet passwall
nft delete table inet pw_login6
env ORIGINAL_NETNS="$3" NS_GUARD=isolated setpriv --no-new-privs --reuid="$(id -u "$1")" --regid="$(id -g "$1")" --clear-groups --inh-caps=+net_admin --ambient-caps=+net_admin --bounding-set=-all,+net_admin "$2/check" -test.v -test.timeout 30s -test.run '^TestDefaultNetwork$'
test "$(nft list ruleset | grep -c svcpool)" = 0
ISOLATED
