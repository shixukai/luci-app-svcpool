package main

import (
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func snapshot(t *testing.T) ([]Node, map[string]string) {
	t.Helper()
	l := setupPool(t)
	csv := "# pxname,svname,status,weight,bck,addr,type,\n1181,FRONTEND,OPEN,,,,0,\n"
	b, _ := os.ReadFile("testdata/haproxy.cfg")
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != "server" {
			continue
		}
		name, _, _ := strings.Cut(f[1], "-")
		for _, n := range l {
			if name == n.Name && f[2] == "127.0.0.1:"+n.Port {
				role := "0"
				if n.Backup {
					role = "1"
				}
				csv += fmt.Sprintf("1181,%s,UP,%d,%s,%s,2,\n", f[1], n.Weight, role, f[2])
			}
		}
	}
	status, ok := parseStats([]byte(csv), l)
	if !ok {
		t.Fatal("stats not recognized")
	}
	for _, bad := range []string{strings.Replace(csv, "M1-", "M1-other", 1), strings.Replace(csv, "127.0.0.1", "127.0.0.2", 1), strings.Replace(csv, ",0,127", ",1,127", 1), csv + strings.Split(csv, "\n")[2] + "\n", csv[:len(csv)/2]} {
		if _, ok := parseStats([]byte(bad), l); ok {
			t.Fatal("unverified stats were accepted")
		}
	}
	setHealth(status, "live", time.Now().Unix())
	for _, n := range l {
		state.Checks["X/"+n.Name] = &Cell{Up: true, Phase: "online", OK: 3}
	}
	return l, status
}

func TestHAAndFailover(t *testing.T) {
	l, st := snapshot(t)
	now := time.Now().Unix()
	state.Config.SelectedRoutes["X"] = []string{l[0].Route}
	state.Config.BackupRoutes["X"] = []string{l[5].Route}
	if n, _ := choose("X", "a", nil); n.Name != "M1" {
		t.Fatal("primary")
	}
	set := func(v string) {
		x := map[string]string{}
		for k, w := range st {
			x[k] = w
		}
		x["M1"] = v
		setHealth(x, "live", now)
	}
	for _, s := range []string{"MAINT", "DRAIN", "NOLB", "UNKNOWN", "DOWN"} {
		set(s)
		if _, c := choose("X", "a", nil); c != nil || len(currentChoices()["X"]) != 0 {
			t.Fatal("unconfirmed fallback", s)
		}
	}
	set("DOWN")
	if n, _ := choose("X", "a", nil); n.Name != "B1" {
		t.Fatal("confirmed failover")
	}
	setHealth(nil, "unavailable", now+3)
	if state.HealthSource != "stale" || useBackup("X") {
		t.Fatal("stale fallback")
	}
	set("DOWN")
	if useBackup("X") {
		t.Fatal("old outage reused")
	}
	set("UP")
	if _, c := choose("X", "a", nil); c != nil {
		t.Fatal("must recheck service")
	}
	for i := 0; i < 2; i++ {
		observe("X", "M1", observation{ok: true}, now)
	}
	if n, _ := choose("X", "a", nil); n.Name != "M1" {
		t.Fatal("primary did not recover")
	}
	setHealth(nil, "unavailable", now+20)
	if n, _ := choose("X", "a", nil); state.HealthSource != "unavailable" || n.Name != "M1" {
		t.Fatal("service probe fallback")
	}
	setHealth(nil, "mismatch", now+21)
	if _, c := choose("X", "a", nil); c != nil {
		t.Fatal("layout mismatch")
	}
	setHealth(st, "live", now)
	state.Config.SelectedRoutes["X"] = []string{}
	if n, _ := choose("X", "a", nil); n.Name != "B1" {
		t.Fatal("explicit standby")
	}
	peers := sharedEndpoints(l)
	if !slices.Contains(peers["M5"], "B2") || !slices.Contains(peers["B2"], "M5") {
		t.Fatal("alias warning")
	}
}
func TestDefaultNoStandby(t *testing.T) {
	l, st := snapshot(t)
	var g defaultGuard
	if g.pick(nil).Name != "" {
		t.Fatal("opt-in required")
	}
	state.Config.ProtectDefault = true
	got := map[string]int{}
	for i := 0; i < 200; i++ {
		got[g.pick(nil).Name]++
	}
	for _, n := range l {
		if n.Backup && got[n.Name] > 0 || !n.Backup && got[n.Name] != n.Weight {
			t.Fatal("weight", n.Name)
		}
	}
	for _, n := range l {
		if !n.Backup {
			st[n.Name] = "DOWN"
		}
	}
	if g.pick(nil).Name != "" {
		t.Fatal("must not allow fallback")
	}
	st["M2"] = "UP"
	state.healthAt -= 20
	if g.pick(nil).Name != "" {
		t.Fatal("expired primary list")
	}
}
func TestDefaultNetwork(t *testing.T) {
	ns1 := os.Getenv("ORIGINAL_NETNS")
	ns2, _ := os.Readlink("/proc/self/ns/net")
	if ns1 == "" || ns2 == "" || ns1 == ns2 || os.Getenv("NS_GUARD") != "isolated" {
		t.Skip()
	}
	_, st := snapshot(t)
	state.Config.ProtectDefault = true
	var g defaultGuard
	for name := range st {
		if strings.HasPrefix(name, "M") && name != "M1" {
			st[name] = "DOWN"
		}
	}
	if g.install() != "active" {
		t.Fatal("nft redirect unavailable")
	}
	defer g.reconcile(false)
	if g.install() != "active" {
		t.Fatal("not idempotent")
	}
	endpoint, err := net.Listen("tcp4", "127.0.0.1:"+state.Nodes[0].Port)
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	original, err := net.Listen("tcp4", "127.0.0.1:1181")
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	for l, b := range map[net.Listener]byte{endpoint: 1, original: 2} {
		go func() {
			for {
				c, e := l.Accept()
				if e != nil {
					return
				}
				c.Write([]byte{b})
				c.Close()
			}
		}()
	}
	dial := func(port string) byte {
		c, e := net.DialTimeout("tcp4", "127.0.0.1:"+port, time.Second)
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(time.Second))
		b := make([]byte, 1)
		c.Read(b)
		return b[0]
	}
	if dial("1181") != 1 || dial("17646") != 0 {
		t.Fatal("primary path / direct port guard")
	}
	mu.Lock()
	st["M1"] = "DOWN"
	mu.Unlock()
	if dial("1181") != 0 {
		t.Fatal("all down should reject")
	}
	if g.reconcile(false) != "inherit" || dial("1181") != 2 {
		t.Fatal("native path did not resume")
	}
}

func TestHAReorderPreservesAffinity(t *testing.T) {
	list, st := snapshot(t)
	n, _ := choose("X", "phone", nil)
	next := slices.Clone(list)
	other := 0
	for i, v := range next {
		if v.Name != n.Name && !v.Backup {
			other = i
			break
		}
	}
	for i, v := range next {
		if v.Name == n.Name {
			next[i].Name, next[other].Name = next[other].Name, next[i].Name
			next[i].Port, next[other].Port = next[other].Port, next[i].Port
			break
		}
	}
	applyNodes(next)
	setHealth(st, "live", time.Now().Unix())
	if pins["X/phone"].Name != list[other].Name {
		t.Fatal("affinity cleared after status refresh")
	}
	n2, _ := choose("X", "phone", nil)
	if n2.Route != n.Route {
		t.Fatal("wrong upstream after reorder")
	}
}

func TestStaleBackupDenied(t *testing.T) {
	l, _ := snapshot(t)
	state.Config.SelectedRoutes["X"] = []string{}
	state.Config.BackupRoutes["X"] = []string{l[5].Route}
	for _, shift := range []int64{-20, 20} {
		state.healthAt = time.Now().Unix() + shift
		if useBackup("X") || baseReady(l[5]) {
			t.Fatal("stale backup")
		}
	}
	l[0].Route = l[4].Route
	shared := sharedEndpoints(l)
	if !slices.Contains(shared["B2"], "M1") || !slices.Contains(shared["M1"], "B2") {
		t.Fatal("shared group incomplete")
	}
}

func TestRestartVeto(t *testing.T) {
	l, st := snapshot(t)
	now := time.Now().Unix()
	st["M1"] = "MAINT"
	state.Last = now
	prev := state
	state = State{Config: prev.Config, Nodes: l, Checks: map[string]*Cell{}}
	loadHealth(prev, now)
	setHealth(nil, "unavailable", now)
	if baseReady(l[0]) || !baseReady(l[1]) {
		t.Fatal("lost prior veto or blocked unrelated primary")
	}
	st["M1"] = "UP"
	setHealth(st, "live", now)
	if !baseReady(l[0]) {
		t.Fatal("live maintenance clearance ignored")
	}
}

func TestDownSamplesRequireContinuousLiveData(t *testing.T) {
	list, st := snapshot(t)
	state.Config.SelectedRoutes["X"] = []string{list[0].Route}
	state.Config.BackupRoutes["X"] = []string{list[5].Route}
	now := time.Now().Unix()
	st["M1"] = "DOWN"
	setHealth(st, "live", now-20)
	setHealth(st, "live", now)
	if useBackup("X") {
		t.Fatal("stale sample authorized metered backup")
	}
	setHealth(st, "live", now)
	if !useBackup("X") {
		t.Fatal("second fresh observation missing")
	}
}

func TestReorderAfterDownNeedsServiceProbe(t *testing.T) {
	list, st := snapshot(t)
	now := time.Now().Unix()
	down := make(map[string]string)
	for k, v := range st {
		down[k] = v
	}
	down["M1"] = "DOWN"
	setHealth(down, "live", now)
	next := slices.Clone(list)
	next[0].Name, next[1].Name = next[1].Name, next[0].Name
	next[0].Port, next[1].Port = next[1].Port, next[0].Port
	applyNodes(next)
	setHealth(st, "live", now)
	if state.Checks["X/M2"].Up || !state.Checks["X/M1"].Up {
		t.Fatal("incorrect service readiness after remap")
	}
}

func TestRestartVetoByRoute(t *testing.T) {
	for _, scenario := range []string{"move", "weight", "stale"} {
		t.Run(scenario, func(t *testing.T) {
			list, st := snapshot(t)
			now := time.Now().Unix()
			st[list[0].Name] = "MAINT"
			state.Last = now
			prev := state
			next := slices.Clone(list)
			switch scenario {
			case "move":
				next[0].Name, next[1].Name = next[1].Name, next[0].Name
				next[0].Port, next[1].Port = next[1].Port, next[0].Port
			case "weight":
				next[0].Weight++
			case "stale":
				prev.Last = now - 31
			}
			state = State{Config: prev.Config, Nodes: next, Checks: map[string]*Cell{}}
			loadHealth(prev, now)
			setHealth(nil, "unavailable", now)
			if baseReady(next[0]) || !baseReady(next[1]) {
				t.Fatal("maintenance did not follow its route")
			}
			st[list[0].Name] = "UP"
			setHealth(st, "live", now)
			if !baseReady(next[0]) {
				t.Fatal("live clearance lost")
			}
		})
	}
}

func TestRecoveryDeadlineAfterHABounce(t *testing.T) {
	for _, phase := range []string{"offline", "region", "recovering"} {
		t.Run(phase, func(t *testing.T) {
			list, up := snapshot(t)
			now := time.Now().Unix()
			key := "X/" + list[0].Name
			c := &Cell{Phase: phase, At: now, Next: now + recoveryDelay}
			if phase == "recovering" {
				c.OK = 2
			}
			state.Checks[key] = c
			down := make(map[string]string)
			for k, v := range up {
				down[k] = v
			}
			down[list[0].Name] = "DOWN"
			setHealth(down, "live", now+1)
			setHealth(up, "live", now+4)
			due(now+5, true, map[string]task{})
			if c.Next != now+recoveryDelay || c.OK != 0 {
				t.Fatalf("recovery deadline offset %d, successes %d", c.Next-now, c.OK)
			}
			observe("X", list[0].Name, pass("ok"), now+recoveryDelay)
			if c.Up || c.OK != 1 {
				t.Fatal("recovered before three fresh successes")
			}
		})
	}
}
