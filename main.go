package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const dir = "/tmp/svcpool/"
const cfg = "/etc/svcpool/config.json"
const ha = "/tmp/etc/passwall/haproxy/config.cfg"

type Config struct {
	Related, Triggers, DirectLinks map[string][]string
	LinkSeconds                    int
	ProtectDefault                 bool
	Affinity                       map[string]string
	Minutes, Interval              int
	Domains                        map[string][]string
	Exclude                        map[string][]string
	// Stable service exclusions survive HAProxy slot renumbering.
	SelectedRoutes map[string][]string
	BackupRoutes   map[string][]string
	PausedRoutes   map[string][]string
}

var urls = map[string][]string{
	"Gemini":      {"gemini.google.com/app?hl=en"},
	"Antigravity": {"daily-cloudcode-pa.googleapis.com/v1internal:loadCodeAssist", "oauth2.googleapis.com/tokeninfo"},
	"ChatGPT":     {"chatgpt.com/"},
	"Claude":      {"api.anthropic.com/v1/models"},
	"X":           {"x.com/robots.txt", "abs.twimg.com/favicons/twitter.3.ico"},
	"GitHub":      {"github.com/robots.txt"},
	"DNS":         {"dns.google/resolve?name=example.com&type=A"},
	"HTTPS":       {"www.gstatic.com/generate_204"},
}

type Node struct {
	Name, Port string
	Weight     int
	Route      string
	Backup     bool
	SharedWith string
}
type Cell struct {
	revision                       uint64
	Up                             bool
	OK, Fail, Count, Active, Score int
	Result, Phase                  string
	Next                           int64
	At                             int64
	Bytes                          int64
}
type Pin struct {
	Name  string
	Until int64
}
type State struct {
	LinkHits, LinkConflicts, LinkMisses int64
	visits                              map[string]visit
	Regions                             map[string]*Region
	regionEpoch                         uint64
	regionChanges                       map[string]uint64
	HealthSource, Protection            string
	HAStatus                            map[string]string
	healthAt                            int64
	downSamples                         map[string]int
	Shared, Eligible                    map[string][]string
	LastRoute                           map[string]lastRoute
	Audit                               map[string][]DomainAudit
	Nodes                               []Node
	Checks                              map[string]*Cell
	Log                                 []string
	Config                              Config
	Last, Blocked, Pass                 int64
	Error                               string
	Pins, Restored                      int
	Snapshot                            string
	stopping                            bool
}

var mu sync.Mutex
var state = State{Checks: map[string]*Cell{}}
var pins = map[string]Pin{}
var mac = map[string]string{}
var six = map[string]bool{}
var epoch int
var routeRE = regexp.MustCompile("^[a-f0-9]{64}$")
var hostRE = regexp.MustCompile("^[a-z0-9][a-z0-9.-]{0,250}[.][a-z]{2,24}$")

func readConfig(path string) (c Config, err error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return c, e
	}
	err = json.Unmarshal(b, &c)
	if err != nil {
		return
	}
	bad := errors.New("invalid config")
	if c.Minutes < 1 || c.Minutes > 1440 || c.Interval < 120 || c.Interval > 3600 || len(c.Domains) == 0 {
		return c, bad
	}
	if !validRules(c) {
		return c, bad
	}
	for s, l := range c.PausedRoutes {
		if c.Domains[s] == nil {
			return c, bad
		}
		for _, id := range l {
			if !routeRE.MatchString(id) {
				return c, bad
			}
		}
	}
	for s, l := range c.Exclude {
		if c.Domains[s] == nil {
			return c, bad
		}
		for _, n := range l {
			if !regexp.MustCompile("^M[1-9][0-9]*$").MatchString(n) {
				return c, bad
			}
		}
	}
	return
}
func note(s string) {
	state.Log = append([]string{time.Now().Format("01-02 15:04:05") + " " + s}, state.Log...)
	if len(state.Log) > 50 {
		state.Log = state.Log[:50]
	}
}
func paused(c Config, s string, n Node) bool {
	if n.Backup {
		return !slices.Contains(c.BackupRoutes[s], n.Route)
	}
	if ids, ok := c.SelectedRoutes[s]; ok {
		return !slices.Contains(ids, n.Route)
	}
	return slices.Contains(c.Exclude[s], n.Name) || slices.Contains(c.PausedRoutes[s], n.Route)
}

func applyConfig(conf Config) {
	state.regionEpoch++
	now := time.Now().Unix()
	for k, p := range pins {
		if conf.Minutes < state.Config.Minutes {
			p.Until -= int64(state.Config.Minutes-conf.Minutes) * 60
			if p.Until <= now {
				delete(pins, k)
				continue
			}
			pins[k] = p
		}
		service, _, _ := strings.Cut(k, "/")
		for _, n := range state.Nodes {
			if n.Name == p.Name && (paused(conf, service, n) || conf.Domains[service] == nil) {
				delete(pins, k)
				break
			}
		}
	}
	for _, n := range state.Nodes {
		for svc := range conf.Domains {
			if paused(conf, svc, n) != paused(state.Config, svc, n) {
				if c := state.Checks[svc+"/"+n.Name]; c != nil {
					c.Score = 0
				}
				note(fmt.Sprintf("%s/%s 选用=%t", svc, n.Name, !paused(conf, svc, n)))
			}
		}
	}
	if state.Config.Interval != conf.Interval {
		for _, c := range state.Checks {
			if c.Phase == "online" {
				c.Next = c.At + int64(conf.Interval)
			}
		}
	}
	// A re-enabled backup needs fresh probes. Retain the cell pointer so
	// existing streams can report their final traffic after opt-out.
	if !reflect.DeepEqual(conf.BackupRoutes, state.Config.BackupRoutes) {
		epoch++
	}
	for _, n := range state.Nodes {
		if !n.Backup {
			continue
		}
		for _, svc := range allServices() {
			if !probeEnabled(conf, svc, n) {
				if c := state.Checks[svc+"/"+n.Name]; c != nil {
					*c = Cell{Count: c.Count, Active: c.Active, Bytes: c.Bytes}
				}
			}
		}
	}
	for service := range state.LastRoute {
		if !reflect.DeepEqual(state.Config.Domains[service], conf.Domains[service]) {
			delete(state.LastRoute, service)
		}
	}
	if !reflect.DeepEqual(conf.Related, state.Config.Related) || !reflect.DeepEqual(conf.Triggers, state.Config.Triggers) || conf.LinkSeconds != state.Config.LinkSeconds {
		state.visits = nil
	}
	state.Config = conf
	reconcileRegions()
	syncCustom()
}
func choose(s, addr string, skip map[string]bool) (Node, *Cell) {
	if state.stopping {
		return Node{}, nil
	}
	device := deviceKey(addr)
	now := time.Now().Unix()
	backup := useBackup(s)
	eligible := candidates(s, backup, skip)
	if len(eligible) == 0 {
		return Node{}, nil
	}
	pin := affinityPin(s, device, now, eligible)
	var winner Node
	var best *Cell
	total := 0
	for _, n := range eligible {
		c := state.Checks[s+"/"+n.Name]
		if pin.Name == n.Name && pin.Until > now {
			remember(s, device, n, now)
			return n, c
		}
		if best == nil || c.Score+n.Weight > best.Score+winner.Weight {
			winner, best = n, c
		}
	}
	for _, n := range eligible {
		state.Checks[s+"/"+n.Name].Score += n.Weight
		total += n.Weight
	}
	best.Score -= total
	remember(s, device, winner, now)
	return winner, best
}

type hello struct {
	net.Conn
	r io.Reader
}

func (h hello) Read(b []byte) (int, error)  { return h.r.Read(b) }
func (h hello) Write(b []byte) (int, error) { return len(b), nil }
func sniff(c net.Conn) (string, []byte) {
	var b bytes.Buffer
	var host string
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	t := tls.Server(hello{c, io.TeeReader(io.LimitReader(c, 65536), &b)}, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		host = strings.ToLower(strings.TrimSuffix(h.ServerName, "."))
		return nil, errors.New("done")
	}})
	t.Handshake()
	return host, b.Bytes()
}
func original(c *net.TCPConn, v6 bool) net.IP { return originalPort(c, v6, 443) }
func originalPort(c *net.TCPConn, v6 bool, port uint16) net.IP {
	raw, e := c.SyscallConn()
	if e != nil {
		return nil
	}
	var a [28]byte
	size := uint32(len(a))
	level := syscall.IPPROTO_IP
	if v6 {
		level = syscall.IPPROTO_IPV6
	}
	var errno syscall.Errno
	if raw.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, uintptr(level), 80, uintptr(unsafe.Pointer(&a[0])), uintptr(unsafe.Pointer(&size)), 0)
	}) != nil || errno != 0 || binary.BigEndian.Uint16(a[2:4]) != port {
		return nil
	}
	if v6 {
		return net.IP(a[8:24])
	}
	return net.IP(a[4:8])
}
func tunnel(port, host string) net.Conn {
	if len(host) > 253 || host == "" {
		return nil
	}
	c, e := net.DialTimeout("tcp4", "127.0.0.1:"+port, 2*time.Second)
	if e != nil {
		return nil
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	fail := func() net.Conn { c.Close(); return nil }
	var a [4]byte
	if _, e = c.Write([]byte{5, 1, 0}); e != nil {
		return fail()
	}
	if _, e = io.ReadFull(c, a[:2]); e != nil || a[0] != 5 || a[1] != 0 {
		return fail()
	}
	req := []byte{5, 1, 0}
	ip := net.ParseIP(host)
	if ip == nil {
		req = append(req, 3, byte(len(host)))
		req = append(req, host...)
	} else if ip.To4() != nil {
		req = append(req, 1)
		req = append(req, ip.To4()...)
	} else {
		req = append(req, 4)
		req = append(req, ip...)
	}
	if _, e = c.Write(append(req, 1, 187)); e != nil {
		return fail()
	}
	if _, e = io.ReadFull(c, a[:]); e != nil || a[0] != 5 || a[1] != 0 {
		return fail()
	}
	l := 0
	switch a[3] {
	case 1:
		l = 4
	case 4:
		l = 16
	case 3:
		if _, e = io.ReadFull(c, a[:1]); e != nil {
			return fail()
		}
		l = int(a[0])
	default:
		return fail()
	}
	if _, e = io.CopyN(io.Discard, c, int64(l+2)); e != nil {
		return fail()
	}
	c.SetDeadline(time.Time{})
	return c
}
func handle(c *net.TCPConn, v6 bool) {
	defer c.Close()
	dest := original(c, v6)
	if dest == nil || !dest.IsGlobalUnicast() || dest.IsPrivate() {
		return
	}
	addr := c.RemoteAddr().(*net.TCPAddr).IP.String()
	host, b := sniff(c)
	if len(b) == 0 {
		return
	}
	mu.Lock()
	s := serviceFor(host, state.Config)
	via6 := six[host]
	var out net.Conn
	var cell *Cell
	var routed Node
	helper := false
	if s == "" {
		now := time.Now().Unix()
		owner, conflict := linkOwner(host, addr, now)
		if conflict {
			state.LinkConflicts++
		}
		if owner != "" {
			routed, cell = linkNode(owner, addr, now)
			if cell != nil {
				s = owner
				helper = true
			} else {
				state.LinkMisses++
				state.Blocked++
				mu.Unlock()
				return
			}
		}
		if s == "" {
			state.Pass++
		}
	}
	mu.Unlock()
	if helper {
		out = tunnel(routed.Port, host)
		mu.Lock()
		ok, ordinary := recheckLink(s, host, addr, time.Now().Unix(), routed, cell)
		if ordinary {
			via6 = six[host]
		}
		mu.Unlock()
		if !ok && out != nil {
			out.Close()
			out = nil
		}
		if ordinary {
			s = ""
			cell = nil
			helper = false
		}
	}
	if s == "" {
		if v6 && !via6 {
			out, _ = net.DialTimeout("tcp6", net.JoinHostPort(dest.String(), "443"), 6*time.Second)
		} else {
			target := dest.String()
			if via6 {
				target = host
			}
			out = tunnel("12461", target)
		}
	} else if !helper {
		skip := map[string]bool{}
		for {
			mu.Lock()
			n, x := choose(s, addr, skip)
			mu.Unlock()
			if x == nil {
				break
			}
			out = tunnel(n.Port, host)
			if out != nil {
				mu.Lock()
				current := serviceFor(host, state.Config) == s && currentTunnel(s, addr, n, x, skip)
				mu.Unlock()
				if !current {
					out.Close()
					out = nil
					skip[n.Name] = true
					continue
				}
				cell = x
				routed = n
				break
			}
			skip[n.Name] = true
			mu.Lock()
			if slices.Contains(state.Nodes, n) && state.Checks[s+"/"+n.Name] == x && !paused(state.Config, s, n) {
				if urls[s] == nil {
					if h := state.Checks["HTTPS/"+n.Name]; h != nil {
						tunnelFailure("HTTPS", n.Name, h)
						syncCustom()
					}
				} else {
					tunnelFailure(s, n.Name, x)
				}
			}
			mu.Unlock()
		}
	}
	if out == nil {
		mu.Lock()
		state.Blocked++
		mu.Unlock()
		return
	}
	defer out.Close()
	if cell != nil {
		mu.Lock()
		cell.Active++
		cell.Count++
		mu.Unlock()
		defer func() { mu.Lock(); cell.Active--; mu.Unlock() }()
	}
	if _, e := out.Write(b); e != nil {
		return
	}
	if cell != nil {
		mu.Lock()
		if helper {
			state.LinkHits++
		} else if state.Checks[s+"/"+routed.Name] == cell && serviceFor(host, state.Config) == s {
			recordVisit(s, addr, host, routed, time.Now().Unix())
			if state.LastRoute == nil {
				state.LastRoute = map[string]lastRoute{}
			}
			state.LastRoute[s] = lastRoute{routed.Name, time.Now().Unix()}
		}
		mu.Unlock()
	}
	done := make(chan int64, 1)
	go func() { n, _ := io.Copy(out, c); out.(*net.TCPConn).CloseWrite(); done <- n }()
	down, _ := io.Copy(c, out)
	c.Close()
	out.Close()
	up := <-done
	if cell != nil {
		mu.Lock()
		cell.Bytes += down + up + int64(len(b))
		mu.Unlock()
	}
}
func listen(v6 bool) {
	network := "tcp4"
	if v6 {
		network = "tcp6"
	}
	l, e := net.Listen(network, ":17645")
	if e != nil {
		panic(e)
	}
	for {
		c, e := l.Accept()
		if e != nil {
			panic(e)
		}
		go handle(c.(*net.TCPConn), v6)
	}
}

// Preserve recent health when the plugin is reloaded. Never match on M numbers alone.
func loadHealth(prev State, now int64) {
	restoreRegions(prev, now)
	if len(prev.Nodes) == 0 || prev.Last > now || now-prev.Last > 30 || prev.Error != "" {
		return
	}
	for _, n := range state.Nodes {
		if !slices.Contains(prev.Nodes, n) {
			continue
		}
		// A restart must not turn a maintenance veto into a fresh success.
		if v := prev.HAStatus[n.Name]; v != "" && v != "UP" {
			if state.HAStatus == nil {
				state.HAStatus = map[string]string{}
			}
			state.HAStatus[n.Name] = v
		}
		for svc := range urls {
			if !probeEnabled(state.Config, svc, n) {
				continue
			}
			k := svc + "/" + n.Name
			c := prev.Checks[k]
			if c == nil || c.At > now || now-c.At > int64(max(prev.Config.Interval, state.Config.Interval, 300)+90) {
				continue
			}
			v := *c
			v.Active, v.Count, v.Score, v.Bytes = 0, 0, 0, 0
			if v.Phase == "" {
				// Upgrade old transport-only results without falsely counting a recovery.
				switch {
				case v.Up && v.Fail > 0:
					v.Phase = "retry"
				case v.Up:
					v.Phase = "online"
				case v.Fail >= 2:
					v.Phase = "offline"
				case v.Fail == 1:
					v.Phase = "retry"
				default:
					v.Phase = "warmup"
					v.OK = 0
				}
				v.Result = "上版状态，等待复检"
				v.Next = now
			} else {
				v.Next = v.At + intervalFor(&v, state.Config.Interval)
			}
			state.Checks[k] = &v
		}
	}
}

func applyNodes(list []Node) {
	if !slices.Equal(list, state.Nodes) {
		epoch++
		// A PassWall reorder can reuse an M slot for a different provider.
		// Carry the checks and affinity of an unchanged upstream to its new slot.
		old := state.Nodes
		fresh := map[string]*Cell{}
		remap := map[string]string{}
		for _, n := range list {
			for _, o := range old {
				if _, taken := remap[o.Name]; taken || n.Route != o.Route || n.Backup != o.Backup {
					continue
				}
				remap[o.Name] = n.Name
				for _, svc := range allServices() {
					if c := state.Checks[svc+"/"+o.Name]; c != nil {
						c.Score = 0
						fresh[svc+"/"+n.Name] = c
					}
				}
				break
			}
		}
		for k, p := range pins {
			if next, ok := remap[p.Name]; ok {
				p.Name = next
				pins[k] = p
			} else {
				delete(pins, k)
			}
		}
		state.LastRoute = nil
		state.Shared = sharedEndpoints(list)
		// Retain vetoes by route identity. A recovered upstream must pass
		// fresh service probes even when its slot changed during downtime.
		veto := map[string]string{}
		for prev, next := range remap {
			if status := state.HAStatus[prev]; status != "" && status != "UP" {
				veto[next] = status
			}
		}
		remapRegions(remap)
		state.HAStatus = veto
		state.healthAt = 0
		state.downSamples = nil
		if state.HealthSource != "" {
			state.HealthSource = "mismatch"
		}
		state.Checks = fresh
		state.Nodes = list
		note("节点更新，重新验证")
		select {
		case wake <- true:
		default:
		}
	}
}

func refresh() {
	list := nodes(ha)
	conf, e := readConfig(cfg)
	nb := map[string]string{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	output, neighErr := exec.CommandContext(ctx, "ip", "neigh", "show", "dev", "br-lan").Output()
	for _, line := range strings.Split(string(output), "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 && f[1] == "lladdr" {
			nb[f[0]] = f[2]
		}
	}
	var v struct {
		Route struct {
			Rules []struct{ Override_address string }
		}
	}
	b, _ := os.ReadFile("/etc/pw-login6/config.json")
	json.Unmarshal(b, &v)
	mu.Lock()
	defer mu.Unlock()
	if neighErr == nil {
		updateNeighbours(nb)
	}
	six = map[string]bool{}
	for _, r := range v.Route.Rules {
		if r.Override_address != "" {
			six[r.Override_address] = true
		}
	}
	state.Error = ""
	if e != nil || len(list) == 0 || len(six) == 0 {
		state.Error = "配置或上游缺失"
		return
	}
	applyNodes(list)
	syncCustom()
	if !reflect.DeepEqual(conf, state.Config) {
		applyConfig(conf)
		note("规则已加载")
	}
}
func main() {
	if len(os.Args) == 2 && os.Args[1] == "--direct-links" {
		c, e := readConfig(cfg)
		if e != nil {
			os.Exit(1)
		}
		printDirectLinks(c)
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--release-default" {
		if !clearDefault() {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--preview" {
		if !preview(os.Args[2]) {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--inspect" {
		inspect()
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "--check-layout" {
		c, e := readConfig(os.Args[2])
		if e != nil || !validLayout(c, nodes(ha), os.Args[3]) {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 {
		if _, e := readConfig(os.Args[1]); e != nil {
			os.Exit(1)
		}
		return
	}
	os.MkdirAll(dir, 0700)
	refresh()
	if state.Error != "" {
		panic(state.Error)
	}
	if b, err := os.ReadFile(dir + "status"); err == nil {
		var prev State
		if json.Unmarshal(b, &prev) == nil {
			loadHealth(prev, time.Now().Unix())
		}
	}
	syncCustom()
	var guard defaultGuard
	syncRuntime(&guard, true)
	restoreSessions(snapshotPath, time.Now().Unix())
	onShutdown()
	go listen(false)
	go listen(true)
	go check()
	go regionLoop()
	for i := 0; ; i++ {
		if i > 0 && i%3 == 0 {
			refresh()
		}
		if i > 0 {
			syncRuntime(&guard, i%10 == 0 || i%3 == 0 && auditChanged())
		}
		if os.Remove(dir+"test") == nil {
			select {
			case wake <- true:
			default:
			}
		}
		flushSessions(snapshotPath, false)
		mu.Lock()
		state.Last = time.Now().Unix()
		state.Pins = len(pins)
		state.Eligible = currentChoices()
		b, _ := json.Marshal(state)
		ready := readyForTraffic()
		mu.Unlock()
		if os.WriteFile(dir+"next", b, 0600) == nil {
			os.Rename(dir+"next", dir+"status")
		}
		if ready {
			os.WriteFile(dir+"ready", []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0600)
		} else {
			os.Remove(dir + "ready")
		}
		time.Sleep(3 * time.Second)
	}
}
