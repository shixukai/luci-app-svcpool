package main

import (
	"bytes"
	"image"
	"image/png"
	"slices"
	"testing"
)

func TestFigmaSchedulerSelection(t *testing.T) {
	ns := setupPool(t)
	cfg := &state.Config
	delete(cfg.Domains, "Figma")
	for _, n := range ns {
		if probeEnabled(*cfg, "Figma", n) {
			t.Fatalf("missing rule scheduled on %s", n.Name)
		}
	}
	cfg.Domains["Figma"] = []string{"www.figma.com"}
	cfg.SelectedRoutes["Figma"] = []string{ns[1].Route}
	cfg.BackupRoutes["Figma"] = []string{ns[7].Route}
	for i, n := range ns {
		if probeEnabled(*cfg, "Figma", n) != (i == 1 || i == 7) {
			t.Fatalf("unexpected selection on %s", n.Name)
		}
		for _, s := range services {
			if s != "Figma" {
				state.Checks[s+"/"+n.Name] = &Cell{At: 999, Next: 1100, Phase: "warmup"}
			}
		}
	}
	if probeEnabled(*cfg, "HTTPS", ns[7]) {
		t.Fatal("generic probe spends extra standby quota")
	}
	var got []string
	for _, w := range due(1000, false, map[string]task{}) {
		if w.service == "Figma" {
			got = append(got, w.node.Name)
		}
	}
	if !slices.Equal(got, []string{"M2", "B3"}) {
		t.Fatal("scheduled", got)
	}
}

func TestFigmaSchedulerLifecycle(t *testing.T) {
	ns := setupPool(t)
	state.Config.Domains["Figma"] = []string{"www.figma.com"}
	state.Config.SelectedRoutes["Figma"] = []string{ns[0].Route}
	state.Config.BackupRoutes["Figma"] = []string{ns[7].Route}
	for _, k := range []string{"HTTPS/M1", "X/M1", "Figma/B3"} {
		state.Checks[k] = &Cell{Up: true, Phase: "online", Result: "other"}
	}
	now := int64(1000)
	check := func(r observation, phase, route string) {
		t.Helper()
		w := task{service: "Figma", node: ns[0], generation: epoch}
		if c := state.Checks["Figma/M1"]; c != nil {
			w.revision = c.revision
			now = c.Next
		}
		finish(w, r, now)
		syncCustom()
		c := state.Checks["Figma/M1"]
		if c == nil || !c.FigmaProbe || c.Phase != phase || c.Result != r.result {
			t.Fatalf("want %s, got %+v", phase, c)
		}
		want := []string{}
		if route != "" {
			want = append(want, route)
		}
		if got := currentChoices()["Figma"]; !slices.Equal(got, want) {
			t.Fatalf("%s want %s got %v", phase, route, got)
		}
		if !state.Checks["X/M1"].Up || !state.Checks["HTTPS/M1"].Up {
			t.Fatal("failure leaked to another service")
		}
	}
	ok, bad := pass("figma ok"), fail("timeout")
	check(ok, "warmup", "")
	check(ok, "online", "M1")
	check(bad, "retry", "M1")
	check(bad, "offline", "B3")
	check(ok, "recovering", "B3")
	check(ok, "recovering", "B3")
	check(ok, "online", "M1")
}

func TestFigmaHealthMigration(t *testing.T) {
	ns := setupPool(t)
	state.Config.Domains["Figma"] = []string{"www.figma.com"}
	state.Config.SelectedRoutes["Figma"] = []string{ns[0].Route, ns[1].Route}
	state.Config.BackupRoutes["Figma"] = []string{}
	prev := state
	prev.Last = 999
	prev.Checks = map[string]*Cell{
		"Figma/M1": {At: 998, Up: true, Phase: "online"},
		"Figma/M2": {At: 998, Up: true, Phase: "online", FigmaProbe: true},
		"HTTPS/M1": {At: 998, Up: true, Phase: "online"},
	}
	loadHealth(prev, 1000)
	syncCustom()
	if state.Checks["Figma/M1"] != nil {
		t.Fatal("restored generic HTTPS as dedicated Figma check")
	}
	if c := state.Checks["Figma/M2"]; c == nil || !c.FigmaProbe || !c.Up {
		t.Fatal("lost dedicated Figma check")
	}
}

func TestFigmaContent(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	p := buf.Bytes()
	ico := make([]byte, 22)
	ico[2], ico[4], ico[14], ico[18] = 1, 1, byte(len(p)), 22
	ico = append(ico, p...)
	for i, b := range [][]byte{ico, p} {
		if !classify("Figma", i, 200, "", b).ok {
			t.Fatal("valid image rejected", i)
		}
		for _, bad := range [][]byte{nil, b[:6], b[:len(b)-1], []byte("<html>Verification</html>")} {
			if classify("Figma", i, 200, "", bad).ok {
				t.Fatal("invalid image accepted", i)
			}
		}
		for _, code := range []int{302, 403, 429, 500} {
			if classify("Figma", i, code, "", b).ok {
				t.Fatal("status accepted", code)
			}
		}
	}
}
