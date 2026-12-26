package main

import (
	"fmt"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	tests := []struct {
		s            string
		i, code      int
		loc, b, want string
	}{
		{"Antigravity", 0, 400, "", `{"error":{"code":400,"message":"User location is not supported for the API use.","status":"FAILED_PRECONDITION"}}`, "region"},
		{"Antigravity", 0, 400, "", `{"error":{"code":400,"message":"bad input","status":"FAILED_PRECONDITION"}}`, "fail"},
		{"Antigravity", 0, 404, "", "not found", "fail"},
		{"Antigravity", 1, 404, "", "not found", "fail"},
		{"Antigravity", 0, 401, "", "{}", "fail"},
		{"Antigravity", 0, 401, "", "{\"error\":{\"status\":\"UNAUTHENTICATED\"}}", "ok"},
		{"Antigravity", 1, 400, "", "{\"error\":\"invalid_token\"}", "ok"},
		{"Antigravity", 1, 400, "", "{\"error\":\"invalid_request\"}", "fail"},
		{"ChatGPT", 0, 403, "", "{\"error\":{\"code\":\"unsupported_country_region_territory\"}}", "region"},
		{"ChatGPT", 0, 200, "", "ChatGPT, strings: unsupported_country_region_territory", "ok"},
		{"ChatGPT", 0, 200, "", "<title>Just a moment</title> ChatGPT", "fail"},
		{"Gemini", 0, 302, "https://www.google.com/sorry/index?continue=available-regions", "", "fail"},
		{"Gemini", 0, 302, "https://aistudio.google.com/docs/available-regions", "", "region"},
		{"Gemini", 0, 200, "", "Gemini", "ok"},
		{"Gemini", 0, 429, "", "", "fail"},
		{"Claude", 0, 401, "", "{\"error\":{\"type\":\"authentication_error\"}}", "ok"},
		{"Claude", 0, 403, "", "captcha", "fail"},
		{"GitHub", 0, 200, "", "GitHub User-agent: *", "ok"},
		{"GitHub", 0, 200, "", "unrelated", "fail"},
		{"DNS", 0, 200, "", "{\"Status\":0,\"Answer\":[{\"Type\":1,\"Data\":\"192.0.2.1\"}]}", "ok"},
		{"DNS", 0, 200, "", "{\"Status\":3}", "fail"},
		{"HTTPS", 0, 204, "", "", "ok"},
	}
	for i, q := range tests {
		x := classify(q.s, q.i, q.code, q.loc, []byte(q.b))
		got := "fail"
		if x.ok {
			got = "ok"
		}
		if x.region {
			got = "region"
		}
		if got != q.want {
			t.Errorf("case %d: %s expected %s, got %s", i, q.s, q.want, got)
		}
	}
}
func legacyConfig() (Config, error) {
	c, err := readConfig("examples/config.json")
	if err == nil {
		c.PausedRoutes = map[string][]string{"Antigravity": {primaries("testdata/legacy.cfg")[3].Route}}
	}
	return c, err
}
func fixture(t *testing.T) {
	t.Helper()
	c, e := legacyConfig()
	if e != nil || c.Interval != 180 || c.Minutes != 30 {
		t.Fatal(e)
	}
	state = State{Config: c, Nodes: primaries("testdata/legacy.cfg"), Checks: map[string]*Cell{}}
	mac = map[string]string{}
	pins = map[string]Pin{}
	if len(state.Nodes) != 5 {
		t.Fatal("unexpected topology")
	}
}
func TestSchedule(t *testing.T) {
	fixture(t)
	const k = "Antigravity/M1"
	s := "Antigravity"
	now := time.Now().Unix()
	makeSample := func(r observation, phase string, up bool, delay int64) {
		t.Helper()
		observe(s, "M1", r, now)
		c := state.Checks[k]
		if c.Phase != phase || c.Up != up || c.Next-now != delay {
			t.Fatalf("wanted %s %t +%d: %+v", phase, up, delay, c)
		}
		now += delay
	}
	ok, bad := pass("pass"), fail("timeout")
	makeSample(ok, "warmup", false, 30)
	makeSample(ok, "online", true, 180)
	pins["ChatGPT/x"] = Pin{"M1", now + 5000}
	pins["Antigravity/x"] = Pin{"M1", now + 5000}
	makeSample(bad, "retry", true, 30)
	if len(pins) != 2 {
		t.Fatal("single failure dropped pin")
	}
	tunnelFailure(s, "M1", state.Checks[k])
	if !state.Checks[k].Up {
		t.Fatal("duplicate user errors counted twice")
	}
	makeSample(bad, "offline", false, 300)
	if len(pins) != 1 || pins["ChatGPT/x"].Name != "M1" {
		t.Fatal("affected another service")
	}
	makeSample(ok, "recovering", false, 300)
	makeSample(bad, "offline", false, 300)
	makeSample(ok, "recovering", false, 300)
	makeSample(ok, "recovering", false, 300)
	makeSample(ok, "online", true, 180)
	makeSample(observation{region: true, result: "region"}, "region", false, 300)
	makeSample(ok, "recovering", false, 300)
	makeSample(ok, "recovering", false, 300)
	makeSample(ok, "online", true, 180)
}
func TestLiveDispatchSimulation(t *testing.T) {
	fixture(t)
	now := int64(1000)
	active := map[string]task{}
	calls := map[string][]int64{}
	for ; now < 2010; now++ {
		for _, w := range due(now, false, active) {
			k := w.service + "/" + w.node.Name
			calls[k] = append(calls[k], now)
			switch {
			case k == "Antigravity/M1" && len(calls[k]) == 3:
				observe(w.service, w.node.Name, observation{region: true}, now)
			case k == "Gemini/M2" && (len(calls[k]) == 3 || len(calls[k]) == 4):
				observe(w.service, w.node.Name, fail("timeout"), now)
			default:
				observe(w.service, w.node.Name, pass("pass"), now)
			}
		}
		if len(active) > 10 {
			t.Fatal("overrun")
		}
		for k := range active {
			delete(active, k)
		}
	}
	for k, want := range map[string]string{
		"Antigravity/M1": "[1000 1030 1210 1510 1810]",
		"Gemini/M2":      "[1000 1030 1210 1240 1540 1840]",
		"Antigravity/M5": "[1000 1030 1210 1390 1570 1750 1930]"} {
		if fmt.Sprint(calls[k]) != want {
			t.Fatalf("%s got %v want %s", k, calls[k], want)
		}
	}
	if len(calls) != 40 {
		t.Fatal(len(calls))
	}
	for i := 0; i < 120; i++ {
		node, c := choose("Antigravity", fmt.Sprint(i), nil)
		if c == nil || node.Name == "M4" || node.Name == "M1" {
			t.Fatal("unexpected selection", node.Name)
		}
	}
}
func TestRequestIsolation(t *testing.T) {
	fixture(t)
	busy := map[string]task{}
	first := due(120, false, busy)
	if len(first) != 10 || len(due(121, true, busy)) != 0 {
		t.Fatal("busy probes duplicated")
	}
	delete(busy, "Gemini/M1")
	next := due(123, false, busy)
	if len(next) != 1 || next[0].service != "Gemini" || next[0].node.Name != "M1" {
		t.Fatal(next)
	}
}
func TestLegacyInterval(t *testing.T) {
	fixture(t)
	c, err := legacyConfig()
	if err != nil {
		t.Fatal(err)
	}
	c.Interval = 300
	state.Checks["Gemini/M1"] = &Cell{Phase: "online", At: 100, Next: 280}
	applyConfig(c)
	if state.Checks["Gemini/M1"].Next != 400 || !paused(state.Config, "Antigravity", state.Nodes[3]) {
		t.Fatal("interval changed exclusions or missed next probe")
	}
}
func TestFlatRegion(t *testing.T) {
	for _, b := range []string{"{\"code\":400,\"message\":\"User location is not supported for the API use.\"}", "{\"code\":\"unsupported_country_region_territory\"}"} {
		if !classify("Antigravity", 0, 400, "", []byte(b)).region {
			t.Fatal("unrecognized regional rejection")
		}
	}
}
func TestProtectedDeadlines(t *testing.T) {
	fixture(t)
	now := time.Now().Unix()
	k := "Antigravity/M1"
	for _, phase := range []string{"warmup", "retry", "recovering", "region", "offline", "online"} {
		prev := State{Nodes: state.Nodes, Last: now, Config: state.Config, Checks: map[string]*Cell{k: {Phase: phase, At: now - 18, Up: phase == "online" || phase == "retry"}}}
		loadHealth(prev, now)
		c := state.Checks[k]
		want := c.Next
		if phase == "online" {
			want = now
		}
		b := map[string]task{}
		due(now, true, b)
		_, sent := b[k]
		if c.Next != want || sent != (phase == "online") {
			t.Fatal("unexpected early probe", phase, c.Next, want, sent)
		}
	}
}
func TestInFlightFailure(t *testing.T) {
	fixture(t)
	k := "Antigravity/M1"
	for _, region := range []bool{false, true} {
		c := &Cell{Up: true, Phase: "online", At: 1, Next: 2}
		state.Checks[k] = c
		b := map[string]task{}
		due(3, false, b)
		tunnelFailure("Antigravity", "M1", c)
		finish(b[k], observation{region: region}, c.At+2)
		if region && (c.Up || c.Phase != "region") {
			t.Fatal("ignored regional signal")
		}
		if !region && (!c.Up || c.Phase != "retry" || c.Fail != 1 || c.Next != c.At+30) {
			t.Fatal("double failure")
		}
	}
}
func TestReadyOnlyWhenSettled(t *testing.T) {
	fixture(t)
	for s := range state.Config.Domains {
		state.Checks[s+"/M4"] = &Cell{Phase: "online", Up: true}
	}
	if readyForTraffic() {
		t.Fatal("paused route triggered takeover")
	}
	for _, n := range state.Nodes {
		if n.Name != "M4" {
			state.Checks["Antigravity/"+n.Name] = &Cell{Phase: "offline"}
		}
	}
	if !readyForTraffic() {
		t.Fatal("no live routes must not use backup")
	}
	c := state.Checks["Antigravity/M5"]
	c.Phase = "warmup"
	if readyForTraffic() {
		t.Fatal("early takeover")
	}
	c.Phase, c.Up = "online", true
	if !readyForTraffic() {
		t.Fatal("healthy alternative ignored")
	}
}
