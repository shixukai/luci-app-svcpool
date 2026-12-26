package main

import (
	"fmt"
	"testing"
)

// Simulate the running event loop per second through two independent exclusions,
// three spaced recovery checks, and a service-specific manual pause.
func TestRolloverAndWeights(t *testing.T) {
	fixture(t)
	const ag = "Antigravity"
	const chat = "ChatGPT"
	const pivot = 1000
	busy := map[string]task{}
	const early = "Antigravity/M1"
	const late = "ChatGPT/M5"
	down := map[string]int64{}
	up := map[string]int64{}
	good := pass("ok")
	for second := int64(pivot); second <= pivot+1300; second++ {
		for _, w := range due(second, false, busy) {
			key := w.service + "/" + w.node.Name
			answer := good
			if key == early && second == 1210 {
				answer = observation{region: true, result: "region"}
			}
			if key == late && second >= 1210 && second < 1300 {
				answer = fail("timeout")
			}
			finish(w, answer, second)
			c := state.Checks[key]
			if c.Phase == "offline" || c.Phase == "region" {
				down[key] = second
			}
			if c.Up && down[key] != 0 && up[key] == 0 {
				up[key] = second
			}
			delete(busy, key)
		}
		if second == 1200 {
			if n, c := choose(ag, "ag-device", nil); c == nil || n.Name != "M1" {
				t.Fatal("primary session")
			}
		}
		if second == 1210 {
			if _, ok := pins[ag+"/ag-device"]; ok {
				t.Fatal("failed session still pinned")
			}
			if n, c := choose(ag, "ag-device", nil); c == nil || n.Name == "M1" || n.Name == "M4" {
				t.Fatal("no autonomous move")
			}
		}
		if second == 2000 {
			if _, ok := pins[ag+"/ag-device"]; !ok {
				t.Fatal("affinity lost")
			}
		}
	}
	if len(down) != 2 || len(up) != 2 || down[early] != 1210 || up[early] != 2110 || down[late] != 1241 || up[late]-down[late] != 900 {
		t.Fatalf("down=%v up=%v", down, up)
	}
	t.Log("automatic ejection", down, "automatic recovery", up)
	if n, c := choose(ag, "ag-device", nil); c == nil || n.Name == "M1" || n.Name == "M4" {
		t.Fatal("recovery took an active session")
	}
	counts := map[string]int{}
	for i := 0; i < 200; i++ {
		n, c := choose(chat, fmt.Sprint(i), nil)
		if c == nil {
			t.Fatal("no healthy node")
		}
		counts[n.Name]++
	}
	for _, n := range state.Nodes {
		if counts[n.Name] != n.Weight {
			t.Fatal("weights not restored", counts)
		}
	}
	t.Log("after automatic recovery", counts)
}
