package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAGStable(t *testing.T) {
	const ag = "Antigravity"
	c, e := legacyConfig()
	if e != nil {
		t.Fatal(e)
	}
	list := primaries("testdata/legacy.cfg")
	if len(list) != 5 || !paused(c, ag, list[3]) || paused(c, "ChatGPT", list[3]) {
		t.Fatal("wrong route")
	}
	state = State{Nodes: list, Checks: map[string]*Cell{}}
	now := time.Now().Unix()
	for _, n := range list {
		for _, s := range []string{ag, "ChatGPT"} {
			state.Checks[s+"/"+n.Name] = &Cell{Up: true, OK: 3, At: now}
		}
	}
	pins = map[string]Pin{ag + "/a": {"M4", now + 2000}, ag + "/b": {"M5", now + 2000}, "ChatGPT/a": {"M4", now + 2000}}
	applyConfig(c)
	if len(pins) != 2 || pins[ag+"/b"].Name != "M5" || pins["ChatGPT/a"].Name != "M4" {
		t.Fatal("unrelated pins lost")
	}
	record(ag, "M4", false, "failure")
	record(ag, "M4", false, "failure")
	record(ag, "M4", true, "404")
	record(ag, "M4", true, "404")
	record(ag, "M4", true, "ok")
	if !state.Checks[ag+"/M4"].Up {
		t.Fatal("probe not restored")
	}
	counts := map[string]int{}
	for i := 0; i < 150; i++ {
		n, _ := choose(ag, fmt.Sprint(i), nil)
		counts[n.Name]++
	}
	t.Log("after recovery", counts)
	if counts["M4"] != 0 || counts["M1"] != 50 || counts["M2"] != 25 || counts["M3"] != 25 || counts["M5"] != 50 {
		t.Fatal(counts)
	}
	raw, e := os.ReadFile("testdata/legacy.cfg")
	if e != nil {
		t.Fatal(e)
	}
	data := strings.NewReplacer(" M4-", " M1-", " M1-", " M4-").Replace(string(raw))
	p := t.TempDir() + "/changed"
	if e = os.WriteFile(p, []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
	applyNodes(primaries(p))
	if pins["ChatGPT/a"].Name != "M1" || pins[ag+"/b"].Name != "M5" {
		t.Fatal("pins not remapped")
	}
	if !paused(c, ag, state.Nodes[3]) || paused(c, ag, state.Nodes[0]) {
		t.Fatal("block shifted")
	}
	for i := 0; i < 150; i++ {
		n, _ := choose(ag, "new"+fmt.Sprint(i), nil)
		if n.Name == "M1" {
			t.Fatal("blocked returned")
		}
	}
	for _, n := range state.Nodes {
		if n.Name != "M1" {
			state.Checks[ag+"/"+n.Name].Up = false
		}
	}
	if n, x := choose(ag, "new", nil); x != nil {
		t.Fatal("fallback to prohibited", n.Name)
	}
	c.PausedRoutes = nil
	applyConfig(c)
	if n, _ := choose(ag, "new", nil); n.Name != "M1" {
		t.Fatal("cannot resume")
	}
}
func TestRestore(t *testing.T) {
	now := time.Now().Unix()
	list := primaries("testdata/legacy.cfg")
	state = State{Nodes: list, Config: Config{Interval: 600}, Checks: map[string]*Cell{}}
	prev := State{Nodes: append([]Node(nil), list...), Last: now, Checks: map[string]*Cell{}}
	for _, n := range list {
		prev.Checks["Antigravity/"+n.Name] = &Cell{At: now, Up: true, OK: 2, Active: 8}
	}
	prev.Nodes[0].Route = "other"
	prev.Checks["Antigravity/M2"].At = now - 2000
	loadHealth(prev, now)
	if len(state.Checks) != 3 || state.Checks["Antigravity/M4"].Active != 0 {
		t.Fatal("stale checks or active counts")
	}
}
func TestDistinctCells(t *testing.T) {
	list := primaries("testdata/legacy.cfg")
	state = State{Nodes: list, Checks: map[string]*Cell{"Antigravity/M1": {Up: true, OK: 5}}}
	next := append([]Node(nil), list...)
	next[1].Route = list[0].Route
	applyNodes(next)
	record("Antigravity", "M2", false, "offline")
	if state.Checks["Antigravity/M1"].Fail != 0 {
		t.Fatal("separate M slots must not share probe counters")
	}
}
