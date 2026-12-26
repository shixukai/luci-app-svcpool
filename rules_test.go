package main

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

func current(t *testing.T) Config {
	t.Helper()
	c, e := readConfig("examples/config.json")
	if e != nil {
		t.Fatal(e)
	}
	c.SelectedRoutes = map[string][]string{}
	c.BackupRoutes = map[string][]string{}
	for k := range c.Domains {
		c.BackupRoutes[k] = []string{}
		for _, n := range primaries("testdata/haproxy.cfg") {
			c.SelectedRoutes[k] = append(c.SelectedRoutes[k], n.Route)
		}
	}
	return c
}
func TestSelected(t *testing.T) {
	c := current(t)
	prev, e := readConfig("examples/config.json")
	if e != nil {
		t.Fatal(e)
	}
	list := nodes("testdata/haproxy.cfg")
	if len(list) != 8 {
		t.Fatal()
	}
	var parts []string
	for _, n := range list {
		parts = append(parts, fmt.Sprintf("%s=%s=%d", n.Name, n.Route, n.Weight))
		for s, l := range prev.Domains {
			if !reflect.DeepEqual(l, c.Domains[s]) || paused(prev, s, n) != paused(c, s, n) {
				t.Fatal(s)
			}
		}
	}
	if !validLayout(c, list, strings.Join(parts, ",")) || validLayout(c, list, "old") {
		t.Fatal()
	}
	for _, h := range []string{"x.com", "pbs.twimg.com", "a.b.twitter.com", "t.co"} {
		if serviceFor(h, c) != "X" {
			t.Fatal(h)
		}
	}
	for _, h := range []string{"badx.com", "twitter.com.evil.test", "myt.co"} {
		if serviceFor(h, c) != "" {
			t.Fatal(h)
		}
	}
	state = State{Nodes: list, Checks: map[string]*Cell{}, Config: c}
	pins = map[string]Pin{}
	for _, n := range list {
		for _, s := range []string{"HTTPS", "X"} {
			record(s, n.Name, true, "ok")
			record(s, n.Name, true, "ok")
		}
	}
	d := current(t)
	d.Domains["工作 1"] = []string{"*.example.org"}
	d.BackupRoutes["工作 1"] = []string{}
	d.SelectedRoutes["工作 1"] = []string{list[0].Route, list[1].Route}
	if !validRules(d) || serviceFor("example.org", d) != "" || serviceFor("dev.example.org", d) != "工作 1" {
		t.Fatal()
	}
	applyConfig(d)
	counts := map[string]int{}
	for i := 0; i < 75; i++ {
		n, _ := choose("工作 1", fmt.Sprint(i), nil)
		counts[n.Name]++
	}
	if counts["M1"] != 25 || counts["M2"] != 50 {
		t.Fatal(counts)
	}
	t.Log(counts)
	f := current(t)
	f.SelectedRoutes["X"] = []string{list[2].Route, list[4].Route}
	applyConfig(f)
	if state.Checks["工作 1/M1"] != nil || len(pins) != 0 {
		t.Fatal()
	}
	n, _ := choose("X", "test", nil)
	if n.Name != "M5" {
		t.Fatal()
	}
	for i := 0; i < 2; i++ {
		record("X", "M5", false, "bad")
	}
	if n, _ := choose("X", "test", nil); n.Name != "M3" {
		t.Fatal()
	}
	for i := 0; i < 3; i++ {
		record("X", "M5", true, "ok")
	}
	if n, _ := choose("X", "test", nil); n.Name != "M3" {
		t.Fatal()
	}
	for _, k := range []string{"M3", "M5"} {
		for i := 0; i < 2; i++ {
			record("X", k, false, "bad")
		}
	}
	if _, x := choose("X", "next", nil); x != nil {
		t.Fatal("unselected fallback")
	}
	d.Domains["工作 1"] = []string{"a.x.com"}
	if validRules(d) {
		t.Fatal()
	}
	d.Domains["工作 1"] = []string{"*.com"}
	if validRules(d) {
		t.Fatal()
	}
	d.Domains["工作 1"] = []string{"ok.example.org"}
	d.SelectedRoutes["工作 1"] = nil
	if validRules(d) {
		t.Fatal()
	}
}
func TestSavedSelection(t *testing.T) {
	c := current(t)
	c.SelectedRoutes["X"] = []string{}
	c.BackupRoutes["X"] = []string{nodes("testdata/haproxy.cfg")[5].Route}
	b, err := json.Marshal(c)
	path := t.TempDir() + "/saved.json"
	if err != nil || os.WriteFile(path, b, 0600) != nil {
		t.Fatal("cannot write fixture")
	}
	restored, err := readConfig(path)
	if err != nil || !reflect.DeepEqual(restored, c) {
		t.Fatal("backup-only selection did not survive saving")
	}
}
func TestNoBypassDuringWarmup(t *testing.T) {
	state = State{Config: current(t), Nodes: nodes("testdata/haproxy.cfg"), Checks: map[string]*Cell{}}
	if !readyForTraffic() {
		t.Fatal("bypass")
	}
	if _, c := choose("X", "new", nil); c != nil {
		t.Fatal()
	}
	state.Checks["X/M1"] = &Cell{Phase: "warmup"}
	if !readyForTraffic() {
		t.Fatal("warming route bypass")
	}
}
