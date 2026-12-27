package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

const apiService = "Antigravity"
const loginService = "登录"

func linked(t *testing.T) []Node {
	t.Helper()
	ns := setupPool(t)
	c := state.Config
	c.Domains[loginService] = []string{"login.example.org"}
	c.SelectedRoutes[loginService] = slices.Clone(c.SelectedRoutes[apiService])
	c.BackupRoutes[loginService] = []string{}
	c.Affinity = map[string]string{apiService: "Test", loginService: "Test"}
	if !validRules(c) {
		t.Fatal("invalid linked rules")
	}
	state.Config = c
	for _, n := range ns {
		for _, s := range []string{apiService, "HTTPS", "X"} {
			state.Checks[s+"/"+n.Name] = &Cell{Up: true, Phase: "online"}
		}
	}
	syncCustom()
	return ns
}
func TestLinkedWeightsAndDevice(t *testing.T) {
	for _, pair := range [][2]string{{apiService, loginService}, {loginService, apiService}} {
		list := linked(t)
		counts := map[string]int{}
		for i := 1; i <= 200; i++ {
			ip4, ip6 := fmt.Sprintf("192.0.2.%d", i), fmt.Sprintf("2001:db8::%x", i)
			mac[ip4] = fmt.Sprintf("02:00:00:00:01:%02x", i)
			mac[ip6] = strings.ToUpper(mac[ip4])
			n, _ := choose(pair[0], ip4, nil)
			// Do not let two synchronized round robin counters mask a missing link.
			choose(pair[1], "unrelated", nil)
			second, _ := choose(pair[1], ip6, nil)
			if n.Name == "" || n != second || n.Backup {
				t.Fatal("device changed exit", i)
			}
			counts[n.Name]++
		}
		for _, n := range list[:5] {
			if counts[n.Name] != n.Weight {
				t.Fatal(counts)
			}
		}
		t.Log(pair, counts)
	}
}

func TestLinkedCommonRetryAndIsolation(t *testing.T) {
	l := linked(t)
	c := state.Config
	c.SelectedRoutes[apiService] = []string{l[0].Route, l[3].Route}
	c.SelectedRoutes[loginService] = []string{l[0].Route, l[1].Route}
	c.BackupRoutes[loginService] = []string{l[5].Route}
	c.SelectedRoutes["X"] = []string{}
	c.BackupRoutes["X"] = []string{l[7].Route}
	if !validRules(c) {
		t.Fatal("mixed roles")
	}
	for _, s := range []string{loginService, apiService} {
		if n, _ := choose(s, "pc", nil); n != l[0] || !slices.Equal(currentChoices()[s], []string{"M1"}) {
			t.Fatal("common node missing", s)
		}
	}
	if n, _ := choose("X", "pc", nil); n != l[7] {
		t.Fatal("X must stay on its only standby")
	}
	c.Affinity["X"] = "Test"
	if n, _ := choose("X", "pc", nil); n != l[7] {
		t.Fatal("wrong role inherited")
	}
	if n, _ := choose(apiService, "pc", nil); n != l[0] {
		t.Fatal("leaked paid route")
	}
	if _, cell := choose(loginService, "pc", map[string]bool{"M1": true, "M2": true}); cell != nil {
		t.Fatal("retry activated a paid route")
	}
	delete(c.Affinity, "X")
	c.SelectedRoutes[apiService] = c.SelectedRoutes[loginService]
	n, old := choose(apiService, "pc", nil)
	replacement, _ := choose(loginService, "pc", map[string]bool{n.Name: true})
	if n == replacement || currentTunnel(apiService, "pc", n, old, nil) {
		t.Fatal("in-flight retry did not converge")
	}
	other, cell := choose(apiService, "pc", nil)
	if replacement != other || !currentTunnel(apiService, "pc", other, cell, nil) {
		t.Fatal("linked retry changed node")
	}
	moved := slices.Clone(l)
	moved[1].Port, moved[7].Port = moved[7].Port, moved[1].Port
	applyNodes(moved)
	if currentTunnel(apiService, "pc", other, cell, nil) {
		t.Fatal("port reassignment was ignored")
	}
}

func TestRestartAffinity(t *testing.T) {
	ns := linked(t)
	addr := "192.0.2.17"
	hw := "02:00:00:00:00:11"
	n, _ := choose(apiService, addr, nil)
	old := pins[apiService+"/"+deviceKey(addr)]
	path := t.TempDir() + "/affinity.json"
	flushSessions(path, true)
	b, e := os.ReadFile(path)
	info, err := os.Stat(path)
	if e != nil || err != nil || info.Mode().Perm() != 0600 || bytes.Contains(b, []byte(addr)) || bytes.Contains(b, []byte(hw)) {
		t.Fatal("non-private state")
	}
	if _, x := choose(apiService, addr, nil); x != nil {
		t.Fatal("new assignment during shutdown")
	}
	linked(t)
	mac[addr] = hw
	for i := range state.Nodes {
		if state.Nodes[i].Route == n.Route {
			state.Nodes[i].Name = "M9"
			state.Nodes[i].Weight = 1
		}
	}
	state.Checks[apiService+"/M9"] = &Cell{}
	state.Checks["HTTPS/M9"] = &Cell{}
	syncCustom()
	now := time.Now().Unix()
	restoreSessions(path, now)
	k := apiService + "/" + deviceKey(addr)
	if state.Restored != 1 || pins[k].Name != "M9" || pins[k].Until != old.Until {
		t.Fatal("reordered binding lost")
	}
	for i := 0; i < 2; i++ {
		observe(apiService, "M9", pass("ok"), now)
		observe("HTTPS", "M9", pass("ok"), now)
		syncCustom()
	}
	if nn, _ := choose(loginService, addr, nil); nn.Route != n.Route || nn.Name != "M9" {
		t.Fatal("cold recovery lost the binding")
	}
	updateNeighbours(map[string]string{addr: "02:00:00:00:00:12"})
	if _, ok := pins[apiService+"/"+deviceKey(addr)]; ok {
		t.Fatal("different hardware inherited binding")
	}
	// Changes since the snapshot always win.
	linked(t)
	state.Config.SelectedRoutes[apiService] = []string{ns[0].Route}
	restoreSessions(path, now)
	if state.Restored != 0 {
		t.Fatal("deselected node restored")
	}
	linked(t)
	state.HAStatus = map[string]string{n.Name: "MAINT"}
	restoreSessions(path, now)
	if state.Restored != 0 {
		t.Fatal("maintenance veto ignored")
	}
	linked(t)
	state.Config.Minutes = 1
	restoreSessions(path, now+61)
	if state.Restored != 0 {
		t.Fatal("expired after timeout reduction")
	}
}
func TestRejectForeignSessions(t *testing.T) {
	ns := linked(t)
	now := time.Now().Unix()
	d := deviceKey("192.0.2.30")
	path := t.TempDir() + "/affinity.json"
	valid := savedPin{d, apiService, ns[0].Route, false, now + 50}
	for _, p := range [][]savedPin{
		{valid, valid}, {{d, apiService, ns[0].Route, true, now + 50}},
		{{d, apiService, ns[7].Route, true, now + 50}},
		{{d, apiService, ns[0].Route, false, now}},
		{{"192.0.2.30", apiService, ns[0].Route, false, now + 50}},
	} {
		if err := writeSessions(path, sessionFile{Version: 1, At: now, Entries: p}); err != nil {
			t.Fatal(err)
		}
		restoreSessions(path, now)
		if len(pins) != 0 {
			t.Fatal("restored revoked, ambiguous or expired session")
		}
	}
	for _, raw := range []string{"{", "null", "[]", "{}"} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		restoreSessions(path, now)
		if len(pins) != 0 {
			t.Fatal("untrusted data restored")
		}
	}
	flushSessions(path+"/err", false)
	if state.Snapshot != "error" {
		t.Fatal("missing write error")
	}
	flushSessions(path, false)
	b, err := os.ReadFile(path)
	if state.Snapshot != "ready" || err != nil || !json.Valid(b) {
		t.Fatal("atomic rewrite")
	}
}
func TestStandbyRestartNeedsFreshHA(t *testing.T) {
	ns, st := snapshot(t)
	addr := "192.0.2.10"
	now := time.Now().Unix()
	state.Config.SelectedRoutes["X"] = []string{ns[0].Route}
	state.Config.BackupRoutes["X"] = []string{ns[5].Route, ns[7].Route}
	down := map[string]string{}
	for k, v := range st {
		down[k] = v
	}
	down["M1"] = "DOWN"
	setHealth(down, "live", now)
	path := t.TempDir() + "/affinity.json"
	s := sessionFile{Version: 1, At: now, Entries: []savedPin{{deviceKey(addr), "X", ns[7].Route, true, now + 50}}}
	if e := writeSessions(path, s); e != nil {
		t.Fatal(e)
	}
	restoreSessions(path, now)
	if _, c := choose("X", addr, nil); c != nil {
		t.Fatal("one DOWN sample activated backup")
	}
	setHealth(down, "live", now)
	if n, _ := choose("X", addr, nil); n != ns[7] {
		t.Fatal("lost backup preference")
	}
	setHealth(st, "live", now)
	for i := 0; i < 2; i++ {
		observe("X", "M1", pass("ok"), now)
	}
	if n, _ := choose("X", addr, nil); n != ns[0] {
		t.Fatal("backup survived primary recovery")
	}
}
func TestAffinityNames(t *testing.T) {
	c := current(t)
	for k, v := range map[string]string{"absent": "G", "X": " G", apiService: strings.Repeat("大", 33), "GitHub": ""} {
		c.Affinity = map[string]string{k: v}
		if validRules(c) {
			t.Fatal(k)
		}
	}
	c.Affinity = map[string]string{apiService: strings.Repeat("大", 32)}
	if !validRules(c) {
		t.Fatal("32 character group")
	}
}
