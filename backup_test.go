package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func primaries(path string) []Node {
	return slices.DeleteFunc(nodes(path), func(n Node) bool { return n.Backup })
}
func setupPool(t *testing.T) []Node {
	t.Helper()
	list := nodes("testdata/haproxy.cfg")
	if len(list) != 8 {
		t.Fatal("expected 5+3")
	}
	state = State{Config: current(t), Nodes: list, Checks: map[string]*Cell{}}
	pins = map[string]Pin{}
	mac = map[string]string{}
	return list
}
func TestRoleSeparation(t *testing.T) {
	l := setupPool(t)
	c := current(t)
	var parts []string
	for i, n := range l {
		if n.Backup != (i >= 5) || n.Weight != []int{25, 50, 25, 50, 50, 10, 10, 5}[i] {
			t.Fatal("unexpected role or weight", n.Name)
		}
		parts = append(parts, fmt.Sprintf("%s=%s=%d", n.Name, n.Route, n.Weight))
	}
	if l[6].SharedWith != "M5" || l[6].Route == l[4].Route {
		t.Fatal("B2 and M5 alias")
	}
	layout := strings.Join(parts, ",")
	for s := range c.Domains {
		if len(c.BackupRoutes[s]) != 0 {
			t.Fatal("unexpected opt-in")
		}
	}
	c.SelectedRoutes["X"] = []string{}
	if validRules(c) {
		t.Fatal("empty")
	}
	c.BackupRoutes["X"] = []string{l[6].Route}
	if !validRules(c) || !validLayout(c, l, layout) {
		t.Fatal("standby only")
	}
	if !paused(c, "X", l[4]) || paused(c, "X", l[6]) || !paused(c, "Gemini", l[6]) {
		t.Fatal("cross role")
	}
	c.SelectedRoutes["X"] = []string{l[4].Route}
	if !validRules(c) || !validLayout(c, l, layout) {
		t.Fatal("both roles")
	}
	c.BackupRoutes["X"] = []string{l[0].Route}
	if validLayout(c, l, layout) {
		t.Fatal("primary in backup")
	}
	c.SelectedRoutes["X"] = []string{l[6].Route}
	if validLayout(c, l, layout) {
		t.Fatal("backup in primary")
	}
	c.BackupRoutes["X"] = nil
	if validRules(c) {
		t.Fatal("null list")
	}
}
func TestBackupOnlyAndWeights(t *testing.T) {
	l := setupPool(t)
	c := current(t)
	c.SelectedRoutes["X"] = []string{}
	for _, n := range l[5:] {
		c.BackupRoutes["X"] = append(c.BackupRoutes["X"], n.Route)
	}
	applyConfig(c)
	for _, n := range l {
		for i := 0; i < 2; i++ {
			record("X", n.Name, true, "test")
			record("Gemini", n.Name, true, "test")
		}
	}
	counts := map[string]int{}
	for i := 0; i < 250; i++ {
		addr := fmt.Sprint(i)
		n, h := choose("X", addr, nil)
		m, _ := choose("X", addr, nil)
		if h == nil || !n.Backup || n != m {
			t.Fatal("wrong tier or pin")
		}
		counts[n.Name]++
		if n, h = choose("Gemini", addr, nil); n.Backup || h == nil {
			t.Fatal("other service")
		}
	}
	if counts["B1"] != 100 || counts["B2"] != 100 || counts["B3"] != 50 {
		t.Fatal(counts)
	}
	t.Log("250 backup sessions", counts)
	for _, n := range l[5:] {
		for i := 0; i < 2; i++ {
			record("X", n.Name, false, "test")
		}
	}
	if _, h := choose("X", "0", nil); h != nil {
		t.Fatal("backup-only leaked to M")
	}
}
func TestPrimaryPriority(t *testing.T) {
	l := setupPool(t)
	c := current(t)
	c.SelectedRoutes["X"] = []string{l[0].Route, l[1].Route}
	c.BackupRoutes["X"] = []string{l[7].Route}
	applyConfig(c)
	for _, n := range l[2:] {
		for i := 0; i < 2; i++ {
			record("X", n.Name, true, "test")
		}
	}
	pick := func(want string) {
		t.Helper()
		n, _ := choose("X", "a", nil)
		if n.Name != want {
			t.Fatalf("got %s want %s", n.Name, want)
		}
	}
	pick("") // Cold start is not verified failure.
	for i := 0; i < 2; i++ {
		record("X", "M1", true, "ok")
		record("X", "M2", true, "ok")
	}
	pick("M2")
	if _, h := choose("X", "a", map[string]bool{"M1": true, "M2": true}); h != nil {
		t.Fatal("transient skip billed backup")
	}
	record("X", "M2", false, "fail")
	record("X", "M2", false, "fail")
	pick("M1")
	record("X", "M1", false, "fail")
	pick("M1")
	record("X", "M1", false, "fail")
	pick("B3")
	record("X", "M2", true, "ok")
	record("X", "M2", true, "ok")
	pick("B3")
	record("X", "M2", true, "ok")
	pick("M2") // same client, no idle wait
	t.Log("M2 -> M1 -> B3 -> M2")
}
func TestOnlySelectedProbes(t *testing.T) {
	l := setupPool(t)
	busy := map[string]task{}
	collect := func() []string {
		var keys []string
		for j := 0; j < 8; j++ {
			for _, w := range due(1000, true, busy) {
				key := w.service + "/" + w.node.Name
				if w.node.Backup {
					keys = append(keys, key)
				}
				finish(w, pass("ok"), 1000)
				delete(busy, key)
			}
		}
		return keys
	}
	if got := collect(); len(got) > 0 {
		t.Fatal("default spend", got)
	}
	c := current(t)
	c.BackupRoutes["X"] = []string{l[5].Route}
	for _, k := range []string{"工作", "测试"} {
		c.Domains[k] = []string{"a.example.org"}
		if k == "测试" {
			c.Domains[k] = []string{"b.example.org"}
		}
		c.SelectedRoutes[k] = []string{}
		c.BackupRoutes[k] = []string{l[6].Route}
	}
	applyConfig(c)
	if got := collect(); !slices.Equal(got, []string{"X/B1", "HTTPS/B2"}) {
		t.Fatal("probe scope", got)
	}
	record("HTTPS", "B2", true, "ok")
	syncCustom()
	if n, _ := choose("工作", "test", nil); n.Name != "B2" {
		t.Fatal("custom route")
	}
	live := state.Checks["X/B1"]
	live.Count, live.Active, live.Bytes = 3, 1, 100
	old := task{node: l[5], service: "X", generation: epoch}
	applyConfig(current(t))
	finish(old, pass("late"), 1100)
	live.Active--
	live.Bytes += 25
	if h := state.Checks["X/B1"]; h != live || h.Up || h.Phase != "" || h.Count != 3 || h.Active != 0 || h.Bytes != 125 {
		t.Fatal("active or past traffic missing after opt-out")
	}
	if state.Checks["HTTPS/B2"].Up || state.Checks["工作/B2"] != nil {
		t.Fatal("custom selection leaked")
	}
	if got := collect(); len(got) > 0 {
		t.Fatal("probe after opt-out", got)
	}
	applyConfig(c)
	finish(old, pass("late"), 1110)
	if live.OK != 0 || live.Up {
		t.Fatal("late result accepted after re-enable")
	}
}
func TestBackupRenumber(t *testing.T) {
	l := setupPool(t)
	c := current(t)
	c.SelectedRoutes["X"] = []string{}
	c.BackupRoutes["X"] = []string{l[6].Route}
	applyConfig(c)
	record("X", "B2", true, "ok")
	record("X", "B2", true, "ok")
	if n, _ := choose("X", "test", nil); n.Name != "B2" {
		t.Fatal()
	}
	next := slices.Clone(l)
	next[5].Name, next[6].Name = "B2", "B1"
	applyNodes(next)
	if n, _ := choose("X", "test", nil); n.Name != "B1" {
		t.Fatal("alias drift")
	}
	applyNodes(l[:5])
	if _, x := choose("X", "test", nil); x != nil {
		t.Fatal("backup disappeared, leaked to primary")
	}
}
