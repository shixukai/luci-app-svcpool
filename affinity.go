package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"slices"
	"strings"
	"time"
)

// All pin operations run under mu. A known device shares its key across IPv4
// and IPv6. A missing neighbour never collapses different clients into one.
func digest(kind, s string) string {
	sum := sha256.Sum256([]byte("svcpool/" + kind + "/v1/" + strings.ToLower(s)))
	return hex.EncodeToString(sum[:])
}

func deviceKey(addr string) string {
	if m := mac[addr]; m != "" {
		return digest("device", m)
	}
	if ip := net.ParseIP(addr); ip != nil {
		return digest("address", ip.String())
	}
	return addr // Non-IP callers in the in-process simulator.
}

// Move a provisional IP key to the discovered MAC. Never copy from the old
// hardware address when DHCP assigns the address to a different client.
func updateNeighbours(nb map[string]string) {
	for ip, hw := range nb {
		if hw == "" || (mac[ip] != "" && mac[ip] != hw) {
			continue
		}
		fallback, known := digest("address", ip), digest("device", hw)
		for s := range state.Config.Domains {
			key, next := s+"/"+fallback, s+"/"+known
			if p, ok := pins[key]; ok {
				if pins[next].Until < p.Until {
					pins[next] = p
				}
				delete(pins, key)
			}
			if v, ok := state.visits[key]; ok {
				if state.visits[next].At < v.At {
					state.visits[next] = v
				}
				delete(state.visits, key)
			}
		}
	}
	mac = nb
}

func usable(s string, n Node, backup bool) bool {
	if state.blockedRoutes[n.Route] || n.Backup != backup || !baseReady(n) || paused(state.Config, s, n) || regionVeto(s, n) {
		return false
	}
	c := state.Checks[s+"/"+n.Name]
	return c != nil && c.Up
}

// Prefer an exit all linked services can use even if the login arrives
// before the API. An empty intersection must not change a service's tier.
func candidates(s string, backup bool, skip map[string]bool) []Node {
	own := make([]Node, 0, len(state.Nodes))
	for _, n := range state.Nodes {
		if !skip[n.Name] && usable(s, n, backup) {
			own = append(own, n)
		}
	}
	if s == "GitHub" {
		var preferred []Node
		for _, n := range own {
			if !state.Checks[s+"/"+n.Name].FeedDegraded {
				preferred = append(preferred, n)
			}
		}
		if len(preferred) > 0 {
			own = preferred
		}
	}
	group := state.Config.Affinity[s]
	if group == "" || len(own) < 2 {
		return own
	}
	common := append([]Node(nil), own...)
	for peer, g := range state.Config.Affinity {
		if g != group || peer == s {
			continue
		}
		b := useBackup(peer)
		keep := common[:0]
		for _, n := range common {
			if usable(peer, n, b) {
				keep = append(keep, n)
			}
		}
		if len(keep) == 0 {
			return own
		}
		common = keep
	}
	return common
}

// A link is a preference, never permission to use a route. Each side must
// independently allow the same role, selected upstream and service health.
func affinityPin(s, device string, now int64, eligible []Node) Pin {
	group := state.Config.Affinity[s]
	if group == "" {
		return pins[s+"/"+device]
	}
	var chosen Pin
	var owner string
	for peer, g := range state.Config.Affinity {
		if g != group {
			continue
		}
		p := pins[peer+"/"+device]
		if p.Until <= now || p.Until < chosen.Until ||
			(p.Until == chosen.Until && peer >= owner) {
			continue
		}
		for _, n := range eligible {
			if n.Name == p.Name && usable(peer, n, useBackup(peer)) {
				chosen, owner = p, peer
				break
			}
		}
	}
	return chosen
}

func remember(s, device string, n Node, now int64) {
	p := Pin{n.Name, now + int64(state.Config.Minutes)*60}
	key := s + "/" + device
	if old := pins[key]; old.Until <= now || old.Name != n.Name {
		delete(state.visits, key)
	}
	pins[key] = p
	group := state.Config.Affinity[s]
	if group == "" {
		return
	}
	// Existing compatible peers follow a retry immediately, even within
	// the same second. Never create a pin for an unused service.
	for peer, g := range state.Config.Affinity {
		if g != group || peer == s {
			continue
		}
		k := peer + "/" + device
		if prev, ok := pins[k]; ok && prev.Until > now && usable(peer, n, useBackup(peer)) {
			if prev.Name != p.Name {
				delete(state.visits, k)
			}
			pins[k] = p
		}
	}
}

func dropRoute(s, name string) {
	for k, p := range pins {
		if p.Name == name && strings.HasPrefix(k, s+"/") {
			delete(pins, k)
		}
	}
}

// A port may be reassigned while the SOCKS handshake is in flight. Recheck
// before sending any client bytes, including a concurrent retry by a peer.
func currentTunnel(s, addr string, n Node, c *Cell, skip map[string]bool) bool {
	if state.stopping || !slices.Contains(state.Nodes, n) || state.Checks[s+"/"+n.Name] != c {
		return false
	}
	eligible := candidates(s, useBackup(s), skip)
	if !slices.Contains(eligible, n) {
		return false
	}
	now := time.Now().Unix()
	p := affinityPin(s, deviceKey(addr), now, eligible)
	return p.Until <= now || p.Name == n.Name || !slices.ContainsFunc(eligible, func(x Node) bool { return x.Name == p.Name })
}
