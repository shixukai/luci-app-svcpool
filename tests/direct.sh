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
case "$4" in
 one.test) echo 198.51.100.1;;
 a.test) echo 198.51.100.2;;
 two.test) echo 198.51.100.3;;
 b.test) echo 198.51.100.4;;
 proxy.test) echo 198.51.100.5;;
 c.test) echo 198.51.100.6;;
 slow.test) touch slow; sleep .5; echo 198.51.100.7;;
 *) exit 1;;
esac
SH
chmod +x pool resolveip
printf '%s\n' 'one.test a.test c.test' 'two.test b.test' 'proxy.test b.test' >links
ip link add br-lan type veth peer name home
ip addr add 192.0.2.1/24 dev br-lan
ip link set br-lan up
ip link add wan type dummy
ip link set wan up
ip route add 198.51.100.0/24 dev wan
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
NFT
nft -t list table inet passwall >base
sh rules pre
diff base <(nft -t list table inet passwall)
sh rules sync
sh rules sync
test "$(sh rules stats | wc -l)" = 9
unshare --net sleep 30 &
child=$!
trap 'kill "$child" 2>/dev/null || true' EXIT
sleep .1
ip link set home netns "$child"
nsenter -t "$child" -n ip link set home up
for addr in 20 21;do nsenter -t "$child" -n ip addr add "192.0.2.$addr/24" dev home;done
nsenter -t "$child" -n ip route add default via 192.0.2.1
send() {
 nsenter -t "$child" -n python3 - "$@" <<'PY'
import socket as s,sys,time
for arg in sys.argv[1:]:
 proto,src,dst,port=arg.split('/')
 with s.socket(s.AF_INET,s.SOCK_STREAM if proto=='t' else s.SOCK_DGRAM) as sock:
  sock.bind(('192.0.2.'+src,0));sock.settimeout(.04);sock.connect_ex(('198.51.100.'+dst,int(port)))
  if proto=='u':sock.send(b'test')
 time.sleep(.01)
PY
}
send t/20/2/443 t/20/5/443 u/20/5/443 t/20/4/443 t/20/1/443 t/20/2/443 u/20/6/443 t/20/4/443 t/21/2/443 t/20/2/80
sh rules stats
counts() { sh rules stats | awk '/counter packets/ {for(i=1;i<=NF;i++) if($i=="packets"){if(/tcp dport/) t+=$(i+1);else if(/udp dport/) u+=$(i+1);else m+=$(i+1)}} END{print m+0,t+0,u+0}'; }
test "$(counts)" = "1 1 1"
send u/21/3/443 u/21/4/443 u/21/2/443
test "$(counts)" = "2 1 2"
echo 'Passed TCP/UDP forwarding, proxied main, site, visitor and port isolation'
printf '%s\n' 'two.test a.test' >links
sh rules sync
send t/20/2/443 t/21/2/443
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
diff <(sed -E 's/packets [0-9]+ bytes [0-9]+/count/g' base) <(nft -t list table inet passwall|sed -E 's/packets [0-9]+ bytes [0-9]+/count/g')
nft delete table inet passwall
if sh rules remove 2>/dev/null;then exit 1;fi
echo 'Passed DNS failure, empty mapping, paused race, cleanup and missing table detection'
ISOLATED
