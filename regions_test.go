package main

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

func readyRegions(t *testing.T) ([]Node, int64) {
	t.Helper()
	nodes := linked(t)
	st := map[string]string{}
	for _, n := range nodes {
		st[n.Name] = "UP"
	}
	now := time.Now().Unix()
	setHealth(st, "live", now)
	return nodes, now
}

func TestRegionEligibility(t *testing.T) {
	ns, now := readyRegions(t)
	c := state.Config
	c.SelectedRoutes["X"] = []string{}
	c.BackupRoutes["X"] = []string{ns[7].Route}
	c.BackupRoutes[apiService] = []string{ns[6].Route}
	c.BackupRoutes[loginService] = []string{ns[6].Route}
	directory := map[string]bool{"in list": true}
	post := func(n Node, hint string, at int64) {
		state.healthAt = at
		finishRegion(n, regionGeneration(n), hint, directory, at)
	}
	const dev = "192.0.2.51"
	n, old := choose(apiService, dev, nil)
	if second, _ := choose(loginService, dev, nil); second != n {
		t.Fatal("login/API drift")
	}
	remember("GitHub", deviceKey(dev), n, now)
	if x, _ := choose("X", dev, nil); x != ns[7] {
		t.Fatal("explicit tier changed")
	}
	post(n, "Not listed", now)
	post(n, "Not listed", now+1)
	if !currentTunnel(apiService, dev, n, old, nil) || state.Regions[n.Name].Status != "retry" {
		t.Fatal("premature veto")
	}
	post(n, "Not listed", now+retryDelay)
	state.healthAt = now
	if currentTunnel(apiService, dev, n, old, nil) || !old.Up {
		t.Fatal("region must override successful API handshake")
	}
	for _, s := range []string{loginService, apiService} {
		if pins[s+"/"+deviceKey(dev)].Name != "" || slices.Contains(currentChoices()[s], n.Name) {
			t.Fatal("veto not shared")
		}
	}
	if pins["GitHub/"+deviceKey(dev)].Name != n.Name || pins["X/"+deviceKey(dev)].Name != ns[7].Name {
		t.Fatal("unrelated binding changed")
	}
	next, _ := choose(loginService, dev, nil)
	m, _ := choose(apiService, dev, nil)
	if m != next || m == n || m.Backup || m.Name == "" {
		t.Fatal("failed to migrate binding")
	}
	for _, node := range ns[:5] {
		post(node, "Not listed", now)
		post(node, "Not listed", now+retryDelay)
	}
	state.healthAt = now
	for _, s := range []string{loginService, apiService} {
		if _, cell := choose(s, dev, nil); cell != nil || useBackup(s) {
			t.Fatal("region authorized standby")
		}
	}
	for i := 1; i <= 3; i++ {
		post(n, "In list", now+retryDelay+int64(i)*recoveryDelay)
		state.healthAt = now
		if regionVeto(apiService, n) != (i < 3) {
			t.Fatal("bad recovery count", i)
		}
	}
	if m, _ := choose(apiService, dev, nil); m != n {
		t.Fatal("not restored")
	}
}

func TestRegionWeightsAndSnapshot(t *testing.T) {
	ns, now := readyRegions(t)
	bad := ns[2]
	dev := deviceKey("192.0.2.25")
	remember(apiService, dev, bad, now)
	remember("GitHub", dev, bad, now)
	path := t.TempDir() + "/snapshot"
	if err := writeSessions(path, captureSessions(now)); err != nil {
		t.Fatal(err)
	}
	for _, at := range []int64{now - retryDelay, now} {
		state.healthAt = at
		finishRegion(bad, regionGeneration(bad), "Unknown area", map[string]bool{"known": true}, at)
	}
	state.Last = now
	prev := state
	ns, _ = readyRegions(t)
	loadHealth(prev, now)
	restoreSessions(path, now)
	if len(pins) != 1 || pins["GitHub/"+dev].Name != bad.Name {
		t.Fatal("unsafe warm restore")
	}
	count := map[string]int{}
	for i := 0; i < 200-bad.Weight; i++ {
		key := fmt.Sprintf("client-%d", i)
		n, _ := choose(apiService, key, nil)
		n2, _ := choose(loginService, key, nil)
		if n != n2 {
			t.Fatal("split routes")
		}
		count[n.Name]++
	}
	for _, n := range ns[:5] {
		want := n.Weight
		if n == bad {
			want = 0
		}
		if count[n.Name] != want {
			t.Fatal("weights", count)
		}
	}
	t.Log("weighted after veto", count)
	copy := slices.Clone(ns)
	copy[0].Route, copy[2].Route = copy[2].Route, copy[0].Route
	applyNodes(copy)
	if !regionVeto(apiService, copy[0]) || regionVeto(apiService, copy[2]) {
		t.Fatal("slot confused with endpoint")
	}
}

func TestRegionFailuresAndStaleResults(t *testing.T) {
	ns, now := readyRegions(t)
	n := ns[1]
	yes := map[string]bool{"supported": true}
	r := &Region{}
	r.record("Missing", yes, now, 180)
	r.record("", yes, now+30, 180)
	r.record("Missing", yes, now+150, 180)
	if r.excluded() || r.Bad != 1 {
		t.Fatal("incomplete result counted")
	}
	r.record("Missing", yes, now+180, 180)
	r.record("Supported", yes, now+480, 180)
	r.record("Supported", nil, now+780, 180)
	if !r.excluded() || r.Good != 0 || r.Country != "" {
		t.Fatal("directory outage caused restore")
	}
	prev := regionGeneration(n)
	c := state.Config
	c.Affinity = nil
	applyConfig(c)
	finishRegion(n, prev, "Missing", yes, now)
	finishRegion(ns[5], regionGeneration(ns[5]), "Missing", yes, now)
	if len(state.Regions) != 0 {
		t.Fatal("stale result or backup probed")
	}
	state.Regions = map[string]*Region{n.Name: r}
	if regionVeto(loginService, n) || !regionVeto(apiService, n) {
		t.Fatal("ignoring current group")
	}
}

func TestRegionPoll(t *testing.T) {
	list, now := readyRegions(t)
	c := state.Config
	for _, s := range []string{loginService, apiService} {
		c.SelectedRoutes[s] = []string{list[1].Route, list[2].Route, list[4].Route}
		c.BackupRoutes[s] = []string{list[5].Route}
	}
	state.HAStatus[list[2].Name] = "DOWN"
	var idx regionIndex
	var meter sync.Mutex
	calls := map[string]int{}
	get := func(n Node, target string) []byte {
		meter.Lock()
		defer meter.Unlock()
		if n != list[1] && n != list[4] {
			t.Error("wrong probe target", n.Name)
		}
		if target == availabilityURL {
			calls["faq"]++
			if calls["faq"] == 1 {
				return nil
			}
			return []byte(testAGFAQ())
		}
		if target != countryURL {
			t.Error("unexpected URL")
		}
		calls[n.Name]++
		country := "New Zealand"
		if n == list[1] {
			country = "Elsewhere"
		}
		return []byte("<a role=\"button\">Country version:</a>" + country + "</p><h2 id=\"whats-covered\">")
	}
	idx.poll(get)
	idx.poll(get)
	if calls["faq"] != 2 || len(calls) != 3 || calls[list[1].Name] != 1 || calls[list[4].Name] != 1 {
		t.Fatal(calls)
	}
	if state.Regions[list[1].Name].Status != "retry" || state.Regions[list[4].Name].Status != "ok" {
		t.Fatal("unexpected initial poll")
	}
	for _, r := range state.Regions {
		r.Next = now
	}
	idx.poll(get)
	if calls["faq"] != 2 || !regionVeto(loginService, list[1]) || regionVeto(apiService, list[4]) {
		t.Fatal("bad caching or outcomes")
	}
	if regionPage(list[5], countryURL) != nil || regionPage(list[1], "http://example.org") != nil {
		t.Fatal("unsafe fetch")
	}
}

func TestRegionWarmUpgradeAndHealthIsolation(t *testing.T) {
	ns, now := readyRegions(t)
	saved := state
	saved.Last = now - 60
	saved.Regions = map[string]*Region{ns[2].Name: {Country: "Outside", Status: "blocked", At: now - 65, Next: now + 235}}
	fresh, _ := readyRegions(t)
	fresh[0].Route, fresh[2].Route = ns[2].Route, ns[0].Route
	fresh[0].Weight++
	loadHealth(saved, now)
	if !regionVeto(apiService, fresh[0]) || regionVeto(apiService, fresh[2]) || state.Regions[fresh[0].Name].Next != now {
		t.Fatal("warm upgrade lost route veto")
	}
	g := regionGeneration(fresh[0])
	status := map[string]string{}
	for _, n := range fresh {
		status[n.Name] = "UP"
	}
	status[fresh[6].Name] = "DOWN"
	setHealth(status, "live", now)
	if !regionReady(fresh[0], g, now) {
		t.Fatal("an unrelated standby invalidated primary checks")
	}
	status = map[string]string{}
	for _, n := range fresh {
		status[n.Name] = "UP"
	}
	status[fresh[0].Name] = "DOWN"
	setHealth(status, "live", now)
	status = map[string]string{}
	for _, n := range fresh {
		status[n.Name] = "UP"
	}
	setHealth(status, "live", now)
	if regionReady(fresh[0], g, now) || !regionVeto(loginService, fresh[0]) {
		t.Fatal("HA flap revived stale result")
	}
}
