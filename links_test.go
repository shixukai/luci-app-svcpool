package main

import (
	"fmt"
	"testing"
	"time"
)

const auxName = "shared.example.org"

func newLinks(t *testing.T) []Node {
	list := linked(t)
	c := &state.Config
	c.Triggers = map[string][]string{loginService: {"login.example.org"}, apiService: {"daily-cloudcode-pa.googleapis.com"}}
	c.Related = map[string][]string{loginService: {auxName}, apiService: {auxName}}
	c.DirectLinks = map[string][]string{"portal.example.org": {auxName}}
	if !validRules(*c) {
		t.Fatal("rejected valid rules")
	}
	return list
}
func TestLinksValidation(t *testing.T) {
	for _, f := range []func(*Config){
		func(c *Config) { c.LinkSeconds = 301 },
		func(c *Config) { c.Related[loginService] = []string{"*.example.org"} },
		func(c *Config) { c.Related[loginService] = []string{"pbs.twimg.com"} },
		func(c *Config) { c.Triggers[loginService] = []string{"other.example.org"} },
		func(c *Config) { c.DirectLinks[auxName] = []string{"app.example.org"} },
		func(c *Config) { c.DirectLinks["portal.example.org"] = []string{"login.example.org"} },
		func(c *Config) { delete(c.Related, loginService) },
	} {
		newLinks(t)
		f(&state.Config)
		if validRules(state.Config) {
			t.Fatal("invalid link allowed")
		}
	}
}
func TestVisitRestoreAndIsolation(t *testing.T) {
	newLinks(t)
	now := time.Now().Unix()
	const a = "192.0.2.10"
	n, _ := choose(loginService, a, nil)
	recordVisit(loginService, a, "other.example.org", n, now)
	if len(state.visits) > 0 {
		t.Fatal("non trigger")
	}
	recordVisit(loginService, a, "login.example.org", n, now)
	updateNeighbours(map[string]string{a: "00:11:22:33:44:55", "2001:db8::1": "00:11:22:33:44:55"})
	path := t.TempDir() + "/snap"
	if err := writeSessions(path, captureSessions(now)); err != nil {
		t.Fatal(err)
	}
	pins = map[string]Pin{}
	state.visits = nil
	restoreSessions(path, now+1)
	if s, _ := linkOwner(auxName, "2001:db8::1", now+59); s != loginService {
		t.Fatal("device migration or restore")
	}
	if s, _ := linkOwner(auxName, "192.0.2.11", now); s != "" {
		t.Fatal("crossed client")
	}
	if s, _ := linkOwner(auxName, a, now+60); s != "" {
		t.Fatal("expiry")
	}
	if nn, _ := linkNode(loginService, a, now); nn != n {
		t.Fatal("route lost")
	}
	m, _ := choose(apiService, a, nil)
	recordVisit(apiService, a, "daily-cloudcode-pa.googleapis.com", m, now)
	if s, b := linkOwner(auxName, a, now); s != "" || !b {
		t.Fatal("ambiguous")
	}
	state.Checks[loginService+"/"+n.Name].Up = false
	if _, c := linkNode(loginService, a, now); c != nil {
		t.Fatal("unhealthy")
	}
}
func TestLinksWeights(t *testing.T) {
	list := newLinks(t)
	now := time.Now().Unix()
	counts := map[string]int{}
	for i := 0; i < 200; i++ {
		a := fmt.Sprint(i)
		n, _ := choose(loginService, a, nil)
		recordVisit(loginService, a, "login.example.org", n, now)
		counts[n.Name]++
		for j := 0; j < i%7; j++ {
			if m, _ := linkNode(loginService, a, now); m != n || m.Backup {
				t.Fatal("wrong route")
			}
		}
	}
	for _, n := range list[:5] {
		if counts[n.Name] != n.Weight {
			t.Fatal(counts)
		}
	}
}
func TestLinkRecheck(t *testing.T) {
	newLinks(t)
	state.Config.LinkSeconds = 300
	state.Config.Minutes = 1
	now := time.Now().Unix()
	const addr = "192.0.2.9"
	n, c := choose(loginService, addr, nil)
	recordVisit(loginService, addr, "login.example.org", n, now)
	if ok, fallback := recheckLink(loginService, auxName, addr, now+61, n, c); ok || !fallback || state.LinkConflicts != 0 {
		t.Fatal("expired")
	}
	n, c = choose(loginService, addr, nil)
	recordVisit(loginService, addr, "login.example.org", n, now)
	m, _ := choose(apiService, addr, nil)
	recordVisit(apiService, addr, "daily-cloudcode-pa.googleapis.com", m, now)
	if ok, fallback := recheckLink(loginService, auxName, addr, now, n, c); ok || !fallback || state.LinkConflicts != 1 {
		t.Fatal("late conflict")
	}
}
func TestVisitCannotRevive(t *testing.T) {
	newLinks(t)
	state.Config.LinkSeconds = 300
	state.Config.Minutes = 1
	now := time.Now().Unix()
	const addr = "192.0.2.8"
	n, _ := choose(loginService, addr, nil)
	recordVisit(loginService, addr, "login.example.org", n, now)
	remember(loginService, deviceKey(addr), n, now+61)
	if owner, _ := linkOwner(auxName, addr, now+61); owner != "" {
		t.Fatal("expired session revived")
	}
}
