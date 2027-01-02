#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
sudo -n unshare --net --mount -- bash -eu -o pipefail -s -- "$(readlink /proc/self/ns/net)" "$(readlink /proc/self/ns/mnt)" <<'ISOLATED'
test "$(readlink /proc/self/ns/net)" != "$1"
test "$(readlink /proc/self/ns/mnt)" != "$2"
mount --make-rprivate /
mount -t tmpfs tmpfs /run
mount -t tmpfs tmpfs /tmp
sed 's|/etc/svcpool/pool|/run/pool|' pkg/etc/ceac-route/rules >/run/rules
cd /run
export PATH="/run:$PATH"
cat >pool <<'SH'
#!/bin/sh
[ "$1" = --direct-links ] && cat /run/links
SH
cat >resolveip <<'SH'
#!/bin/sh
case "$3" in
 -4) net=198.51.100.;;
 -6) net=2001:db8::;;
 *) exit 1;;
esac
case "$4" in
 six.test) [ "$3" = -6 ] || exit 1; echo "$net"8;;
 four.test) [ "$3" = -4 ] || exit 1; echo "$net"4;;
 one.test) echo "$net"1;;
 a.test) echo "$net"2;;
 two.test) echo "$net"3;;
 b.test) echo "$net"4;;
 proxy.test) echo "$net"5;;
 c.test) echo "$net"6;;
 slow.test) touch slow; sleep .5; echo "$net"7;;
 *) exit 1;;
esac
SH
chmod +x pool resolveip
printf '%s\n' 'one.test a.test c.test' 'two.test b.test' 'proxy.test b.test' >links
ip link add br-lan type veth peer name home
ip addr add 192.0.2.1/24 dev br-lan
ip link set br-lan up
ip -6 addr add 2001:db8:1::1/64 dev br-lan nodad
ip link add wan type dummy
ip link set wan up
ip route add 198.51.100.0/24 dev wan
ip -6 route add 2001:db8::/64 dev wan
echo 1 >/proc/sys/net/ipv6/conf/all/forwarding
ip link set lo up
echo 1 >/proc/sys/net/ipv4/ip_forward
nft -f - <<'NFT'
table inet passwall {
 set psw_white_static { type ipv4_addr; }
 set psw_black { type ipv4_addr; elements = {198.51.100.2, 198.51.100.4, 198.51.100.5, 198.51.100.6}; }
 chain PSW_NAT {
  type nat hook prerouting priority dstnat; policy accept;
  ip daddr @psw_white_static counter return
  meta l4proto tcp ip daddr @psw_black counter redirect to :17645
 }
 chain PSW_MANGLE {
  type filter hook prerouting priority mangle; policy accept;
  meta l4proto tcp return
  ip daddr @psw_white_static counter return
  ip daddr @psw_black counter drop
 }
}
table inet pw_login6 {
 set targets { type ipv6_addr; elements = {2001:db8::2, 2001:db8::4, 2001:db8::5, 2001:db8::6}; }
 chain pre {
  type nat hook prerouting priority dstnat - 2; policy accept;
  iifname "br-lan" ip6 daddr @targets tcp dport 443 counter redirect to :17645 comment "svcpool"
  iifname "br-lan" ip6 daddr @targets tcp dport 443 counter redirect to :16461
 }
 chain login_quic {
  type filter hook forward priority filter - 10; policy accept;
  iifname "br-lan" ip6 daddr @targets udp dport 443 counter reject with icmpv6 port-unreachable
 }
}
NFT
nft -t list ruleset >base
sh rules pre
diff base <(nft -t list ruleset)
sh rules sync
sh rules sync
test "$(sh rules stats | wc -l)" = 18
ip link set home up
declare -A clients
trap 'for pid in "${clients[@]}";do kill "$pid" 2>/dev/null || true;done' EXIT
for addr in 20 21;do
 unshare --net sleep 60 &
 child=$!
 clients[$addr]=$child
 sleep .1
 ip link add link home name lan$addr type macvlan mode bridge
 ip link set lan$addr netns "$child"
 nsenter -t "$child" -n ip link set lan$addr up
 nsenter -t "$child" -n ip addr add "192.0.2.$addr/24" dev lan$addr
 nsenter -t "$child" -n ip route add default via 192.0.2.1
 nsenter -t "$child" -n ip -6 addr add "2001:db8:1::$addr/64" dev lan$addr nodad
 nsenter -t "$child" -n ip -6 route add default via 2001:db8:1::1
done
send() {
 local arg proto src rest
 for arg;do
 IFS=/ read -r proto src rest <<<"$arg"
 nsenter -t "${clients[$src]}" -n python3 - "$arg" <<'PY'
import socket as s,sys,time
for arg in sys.argv[1:]:
 proto,src,dst,port=arg.split('/')
 family,lan,remote=(s.AF_INET6,'2001:db8:1::','2001:db8::') if proto.endswith('6') else (s.AF_INET,'192.0.2.','198.51.100.')
 proto=proto[0]
 with s.socket(family,s.SOCK_STREAM if proto=='t' else s.SOCK_DGRAM) as sock:
  sock.bind((lan+src,0));sock.settimeout(.04);sock.connect_ex((remote+dst,int(port)))
  if proto=='u':sock.send(b'test')
 time.sleep(.01)
PY
 done
}
send t/20/2/443 t/20/5/443 u/20/5/443 t/20/4/443 t/20/1/443 t/20/2/443 u/20/6/443 t/20/4/443 t/21/2/443 t/20/2/80
sh rules stats
counts() { sh rules stats | awk -v tag="svcdir-v${1:-1}" 'index($0,tag) && /counter packets/ {for(i=1;i<=NF;i++) if($i=="packets"){if(/tcp dport/) t+=$(i+1);else if(/udp dport/) u+=$(i+1);else m+=$(i+1)}} END{print m+0,t+0,u+0}'; }
test "$(counts)" = "1 1 1"
send u/21/3/443 u/21/4/443 u/21/2/443
test "$(counts)" = "2 1 2"
# Reuse the same client's IPv4 main visits for IPv6 helpers.
send t6/20/2/443 t6/20/5/443 u6/20/5/443 t6/20/4/443 t6/21/2/443 t6/20/2/80
test "$(counts 6)" = "0 1 0"
send t6/20/1/443 u6/20/6/443
test "$(counts 6)" = "1 1 1"
sh rules sync
send u6/20/2/443 u6/21/3/443 u6/21/4/443 u6/21/2/443
test "$(counts 6)" = "2 1 3"
test "$(counts)" = "2 1 2"
echo 'Passed IPv6 TCP/UDP, cross-family matching, sync and independent counters'
echo 'six.test four.test' >links
sh rules sync
send t6/21/8/443 t/20/4/443 u/20/4/443 t/21/4/443 u/21/4/443
test "$(counts 6)" = "1 0 0"
test "$(counts)" = "0 1 1"
sh rules sync
grep -qx 'hits 4 0 1 1' /run/ceac-route.stats
grep -qx 'hits 6 1 0 0' /run/ceac-route.stats
echo 'Passed IPv6-only main, IPv4-only helper and two independent MACs'
echo 'Passed TCP/UDP forwarding, proxied main, site, visitor and port isolation'
printf '%s\n' 'two.test a.test' >links
sh rules sync
send t/20/2/443 t/21/2/443 t6/20/2/443 t6/21/2/443
test "$(counts 6)" = "0 0 0"
test "$(counts)" = "0 0 0"
send t/21/3/443
sh rules sync
send t/21/2/443
test "$(counts)" = "1 1 0"
handle=$(nft -a list chain inet passwall PSW_NAT | awk '/svcdir-v1/ {print $NF}')
nft delete rule inet passwall PSW_NAT handle "$handle"
sh rules sync
send t/21/2/443
test "$(counts)" = "0 1 0"
echo 'Passed changed association, unchanged sync and repair without visitor loss'
echo 'broken.test a.test' >links
if sh rules sync;then exit 1;fi
send t/21/2/443
test "$(counts)" = "0 0 0"
: >links
sh rules sync
test -z "$(sh rules stats)"
echo 'one.test slow.test' >links
sh rules sync &
writer=$!
for n in $(seq 1 50);do [ ! -e slow ] || break;sleep .02;done
test -e slow
touch ceac-route.paused
sh rules remove
if wait "$writer";then exit 1;fi
sh rules remove
diff <(sed -E 's/packets [0-9]+ bytes [0-9]+/count/g' base) <(nft -t list ruleset|sed -E 's/packets [0-9]+ bytes [0-9]+/count/g')
nft delete table inet passwall
if sh rules remove 2>/dev/null;then exit 1;fi
echo 'Passed DNS failure, empty mapping, paused race, cleanup and missing table detection'
ISOLATED
