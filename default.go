package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Only ordinary, local SOCKS connections enter this listener. Service rules
// still connect directly to their selected 2xxx ports. HAProxy's generated
// config, health checks and administrative state are never written.
const defaultRule = "create table ip svcpool_primary\nadd chain ip svcpool_primary output { type nat hook output priority -105; policy accept; }\nadd rule ip svcpool_primary output ip daddr 127.0.0.1 tcp dport 1181 counter redirect to :17646 comment \"svcpool-default-v1\"\n"

func runNFT(stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nft", args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, e := cmd.Output()
	return string(out), e
}
func defaultInstalled() (bool, bool) {
	tables, e := runNFT("", "list", "tables", "ip")
	if e != nil {
		return false, false
	}
	for _, t := range strings.Split(tables, "\n") {
		if strings.TrimSpace(t) != "table ip svcpool_primary" {
			continue
		}
		rules, e := runNFT("", "-n", "list", "table", "ip", "svcpool_primary")
		return true, e == nil && strings.Contains(rules, "comment \"svcpool-default-v1\"") && strings.Contains(rules, "ip daddr 127.0.0.1 tcp dport 1181") && strings.Contains(rules, "redirect to :17646")
	}
	return false, true
}
func clearDefault() bool {
	present, ours := defaultInstalled()
	if !ours {
		return false
	}
	if !present {
		return true
	}
	_, e := runNFT("", "delete", "table", "ip", "svcpool_primary")
	return e == nil
}

type defaultGuard struct {
	ln     net.Listener
	off    bool
	scores map[string]int
}

func (g *defaultGuard) reconcile(enable bool) string {
	if !enable {
		if g.off {
			return "inherit"
		}
		if !clearDefault() {
			return "error"
		}
		if g.ln != nil {
			g.ln.Close()
			g.ln = nil
		}
		g.off = true
		return "inherit"
	}
	g.off = false
	_, liveErr := os.Stat("/etc/svcpool/live")
	_, stopErr := os.Stat(dir + "stopping")
	if liveErr != nil || !os.IsNotExist(stopErr) {
		if g.reconcile(false) == "error" {
			return "error"
		}
		return "pending"
	}
	return g.install()
}
func (g *defaultGuard) install() string {
	installed, ok := defaultInstalled()
	if !ok {
		return "error"
	}
	if g.ln == nil {
		l, e := net.Listen("tcp4", "127.0.0.1:17646")
		if e != nil {
			return "error"
		}
		g.ln = l
		go func() {
			for {
				c, e := l.Accept()
				if e != nil {
					if errors.Is(e, net.ErrClosed) {
						return
					}
					time.Sleep(100 * time.Millisecond)
					continue
				}
				go g.forward(c.(*net.TCPConn))
			}
		}()
	}
	if !installed {
		if _, e := runNFT(defaultRule, "-f", "-"); e != nil {
			return "error"
		}
		if pres, ok := defaultInstalled(); !pres || !ok {
			return "error"
		}
	}
	return "active"
}

// This stream hasn't sent its SOCKS greeting yet. Pick one healthy primary
// before copying a single byte and never replay payloads on a second route.
func (g *defaultGuard) pick(exclude map[string]bool) Node {
	mu.Lock()
	defer mu.Unlock()
	if !state.Config.ProtectDefault || state.Error != "" || !freshHA() {
		return Node{}
	}
	if g.scores == nil {
		g.scores = map[string]int{}
	}
	current := make(map[string]int)
	var best Node
	total := 0
	for _, n := range state.Nodes {
		if n.Backup || !baseReady(n) || exclude[n.Name] {
			continue
		}
		key := n.Name + n.Route
		current[key] = g.scores[key] + n.Weight
		total += n.Weight
		if best.Name == "" || current[key] > current[best.Name+best.Route] {
			best = n
		}
	}
	if total > 0 {
		current[best.Name+best.Route] -= total
	}
	g.scores = current
	return best
}

func (g *defaultGuard) forward(c *net.TCPConn) {
	defer c.Close()
	addr := originalPort(c, false, 1181)
	if addr == nil || !addr.Equal(net.IPv4(127, 0, 0, 1)) {
		return
	}
	used := map[string]bool{}
	var out net.Conn
	for {
		n := g.pick(used)
		if n.Name == "" {
			return
		}
		var err error
		out, err = net.DialTimeout("tcp4", "127.0.0.1:"+n.Port, time.Second)
		if err == nil {
			break
		}
		used[n.Name] = true
	}
	defer out.Close()
	done := make(chan struct{})
	go func() {
		io.Copy(out, c)
		out.(*net.TCPConn).CloseWrite()
		close(done)
	}()
	io.Copy(c, out)
	c.Close()
	<-done
}
