package main

import (
	"fmt"
	"slices"
	"strings"
)

func precise(h string) bool {
	if len(h) > 253 || !hostRE.MatchString(h) {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if !labelRE.MatchString(label) {
			return false
		}
	}
	return true
}
func validLinks(c Config) bool {
	if c.LinkSeconds != 0 && (c.LinkSeconds < 10 || c.LinkSeconds > 300) || len(c.DirectLinks) > 8 || len(c.Related) != len(c.Triggers) {
		return false
	}
	validAux := func(domains []string, maxCount int) bool {
		if len(domains) == 0 || len(domains) > maxCount {
			return false
		}
		for i, h := range domains {
			if !precise(h) || serviceFor(h, c) != "" || c.DirectLinks[h] != nil || slices.Contains(domains[:i], h) {
				return false
			}
		}
		return true
	}
	for h, domains := range c.DirectLinks {
		if !precise(h) || serviceFor(h, c) != "" || !validAux(domains, 8) {
			return false
		}
	}
	for s, domains := range c.Related {
		triggers := c.Triggers[s]
		if c.Domains[s] == nil || !validAux(domains, 32) || len(triggers) == 0 || len(triggers) > 32 {
			return false
		}
		for i, h := range triggers {
			if !precise(h) || serviceFor(h, c) != s || slices.Contains(triggers[:i], h) {
				return false
			}
		}
	}
	return true
}
func printDirectLinks(c Config) {
	var hosts []string
	for h := range c.DirectLinks {
		hosts = append(hosts, h)
	}
	slices.Sort(hosts)
	for _, h := range hosts {
		deps := slices.Clone(c.DirectLinks[h])
		slices.Sort(deps)
		fmt.Println(h, strings.Join(deps, " "))
	}
}
func linkTTL(c Config) int64 {
	if c.LinkSeconds == 0 {
		return 60
	}
	return int64(c.LinkSeconds)
}

// Bound to a successful primary connection, never to a probe or a dashboard
// visit. The relay does not see paths, cookies or the initiating browser tab.
type visit struct {
	Host, Route string
	At          int64
}

func recordVisit(s, addr, host string, n Node, now int64) {
	if !slices.Contains(state.Config.Triggers[s], host) {
		return
	}
	key := s + "/" + deviceKey(addr)
	p := pins[key]
	if p.Name != n.Name || p.Until <= now {
		return
	}
	if state.visits == nil {
		state.visits = map[string]visit{}
	}
	if len(state.visits) < maxBindings || state.visits[key].At > 0 {
		state.visits[key] = visit{host, n.Route, now}
	}
}
func freshVisit(s string, v visit, now int64) bool {
	return v.At > 0 && v.At <= now && now-v.At < linkTTL(state.Config) && slices.Contains(state.Config.Triggers[s], v.Host)
}

// Never advance the weighted scheduler, extend the trigger, or opt a service
// into a new paid route for a shared resource. Ambiguity uses normal routing.
func linkOwner(host, addr string, now int64) (string, bool) {
	if len(state.Config.Related) == 0 || len(state.visits) == 0 {
		return "", false
	}
	device := deviceKey(addr)
	owner := ""
	for s, domains := range state.Config.Related {
		if !slices.Contains(domains, host) || pins[s+"/"+device].Until <= now || !freshVisit(s, state.visits[s+"/"+device], now) {
			continue
		}
		if owner != "" {
			return "", true
		}
		owner = s
	}
	return owner, false
}
func linkNode(s, addr string, now int64) (Node, *Cell) {
	device := deviceKey(addr)
	key := s + "/" + device
	v, p := state.visits[key], pins[key]
	if !freshVisit(s, v, now) || p.Until <= now {
		return Node{}, nil
	}
	for _, n := range candidates(s, useBackup(s), nil) {
		if p.Name == n.Name && v.Route == n.Route {
			return n, state.Checks[s+"/"+n.Name]
		}
	}
	return Node{}, nil
}

// Called under mu after SOCKS negotiation, before any TLS bytes leave.
// A second site, expiration or a rule edit may have changed attribution.
func recheckLink(s, host, addr string, now int64, n Node, x *Cell) (keep, ordinary bool) {
	if state.stopping || serviceFor(host, state.Config) != "" {
		return false, false
	}
	owner, conflict := linkOwner(host, addr, now)
	if owner == "" {
		if conflict {
			state.LinkConflicts++
		}
		state.Pass++
		return false, true
	}
	cur, cell := linkNode(s, addr, now)
	return owner == s && cur == n && x == cell && currentTunnel(s, addr, n, x, nil), false
}
