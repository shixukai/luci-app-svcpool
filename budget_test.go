package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSharedBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.json")
	old := meter
	defer func() { meter = old }()
	meter.load(path)
	nodes, _ := snapshot(t)
	first, spare := nodes[0].Route, nodes[5].Route
	group := Budget{"Package", []string{first, spare}, 2, 1, 1, 50, true}
	state.Config.Budgets = []Budget{group}
	state.Config.SelectedRoutes["X"] = []string{first}
	state.Config.BackupRoutes["X"] = []string{spare}
	now := time.Now().UTC()
	refreshUsage(now)
	if !state.Usage[0].Warning || state.Usage[0].Blocked {
		t.Fatal("wrong initial allowance")
	}
	if n, c := choose("X", "one", nil); c == nil || n.Route != first {
		t.Fatal("not allocated")
	}
	for i := 0; i < 20; i++ {
		w := meterWriter{dst: io.Discard, route: group.Routes[i%2]}
		if _, e := w.Write(make([]byte, 60000)); e != nil {
			t.Fatal(e)
		}
	}
	refreshUsage(now)
	if !state.Usage[0].Blocked || !meter.urgent || !state.blockedRoutes[spare] {
		t.Fatal("shared cap ignored")
	}
	if _, c := choose("X", "one", nil); c != nil || useBackup("X") {
		t.Fatal("stale pin or unauthorized standby")
	}
	state.Config.SelectedRoutes["X"] = append(state.Config.SelectedRoutes["X"], nodes[1].Route)
	if n, c := choose("X", "one", nil); c == nil || n.Route != nodes[1].Route {
		t.Fatal("unaffected primary blocked")
	}
	saveMeter(path)
	meter.load(path)
	slices.Reverse(group.Routes)
	refreshUsage(now)
	if !state.Usage[0].Blocked || state.MeterError {
		t.Fatal("lost quota on restart")
	}
	refreshUsage(now.AddDate(0, 0, -2))
	if !state.MeterError || !state.Usage[0].Blocked {
		t.Fatal("clock rollback")
	}
	_, end := cycle(1, now)
	next := time.Unix(end, 0)
	refreshUsage(next)
	if state.Usage[0].MiB != 0 || state.Usage[0].Blocked {
		t.Fatal("failed to reset")
	}
	if e := os.WriteFile(path, []byte("{"), 0600); e != nil {
		t.Fatal(e)
	}
	meter.load(path)
	refreshUsage(now)
	if !state.MeterError || !state.Usage[0].Blocked {
		t.Fatal("lost protection on corrupt ledger")
	}
	state.Config.Budgets[0].Protect = false
	refreshUsage(now)
	if state.Usage[0].Blocked {
		t.Fatal("monitor only blocked")
	}
}
func TestBudgetBoundaries(t *testing.T) {
	b := Budget{"Plan", []string{routeKey("sample", false)}, 1, 0, 28, 100, true}
	if !validBudgets([]Budget{b}) {
		t.Fatal("valid")
	}
	for _, bad := range []Budget{{}, {"dup", []string{b.Routes[0], b.Routes[0]}, 1, 0, 1, 90, true}, {"bad-day", b.Routes, 1, 0, 29, 80, false}, {"bad-limit", b.Routes, 0, 0, 1, 80, false}} {
		if validBudgets([]Budget{bad}) {
			t.Fatal("invalid accepted")
		}
	}
	dup := b
	dup.Name = "other"
	if validBudgets([]Budget{b, dup}) {
		t.Fatal("double counting")
	}
}
func TestQualityNeedsEvidence(t *testing.T) {
	h := telemetryHistory{}
	now := int64(100000)
	names := map[string]string{"route": "M1"}
	h.hour(now).Nodes["route"] = telemetryStats{Dials: 1, TLSms: 5000, TLSCount: 1}
	if len(diagnoseQuality(&h, now, names)) > 0 {
		t.Fatal("single slow request")
	}
	h.hour(now).Nodes["route"] = telemetryStats{Dials: 20, Connected: 15, TLSms: 9000, TLSCount: 5}
	h.hour(now).Services["app"] = telemetryStats{Reasons: map[string]int64{"region": 1, "dns": 2}}
	h.hour(now).Interfaces["eth0"] = interfaceDelta{RxErrors: 3}
	hints := strings.Join(diagnoseQuality(&h, now, names), " ")
	for _, k := range []string{"M1", "15/20", "TLS", "地区", "DNS", "eth0"} {
		if !strings.Contains(hints, k) {
			t.Fatal(k, hints)
		}
	}
	if len(diagnoseQuality(&h, now+7200, names)) > 0 {
		t.Fatal("stale hints")
	}
}
