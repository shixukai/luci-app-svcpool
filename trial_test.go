package main

import (
	"fmt"
	"testing"
)

func TestAGTrial(t *testing.T) {
	state.Nodes = primaries("testdata/legacy.cfg")
	c, err := legacyConfig()
	if err != nil {
		t.Fatal(err)
	}
	state.Config = c
	pins = map[string]Pin{"Antigravity/0": {"M4", 2000000000}, "GitHub/0": {"M4", 2000000000}}
	state.Checks = map[string]*Cell{}
	for _, node := range state.Nodes {
		for _, s := range []string{"Antigravity", "GitHub"} {
			state.Checks[s+"/"+node.Name] = &Cell{Up: node.Name != "M2" && node.Name != "M3"}
		}
	}
	counts := map[string]int{}
	for i := 0; i < 100; i++ {
		n, _ := choose("Antigravity", fmt.Sprint(i), nil)
		counts[n.Name]++
	}
	t.Log(counts)
	if counts["M1"] != 50 || counts["M5"] != 50 {
		t.Fatal()
	}
	n, _ := choose("GitHub", "0", nil)
	if n.Name != "M4" {
		t.Fatal()
	}
}
