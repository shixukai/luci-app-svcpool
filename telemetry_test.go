package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTelemetryWindows(t *testing.T) {
	now := hourStart(time.Now().Unix()) + 123
	h := telemetryHistory{Since: now - 721*3600}
	route := routeKey("example.invalid", false)
	for i := 721; i >= 0; i-- {
		at := now - int64(i)*3600
		h.record(at, telemetryEvent{service: "test", route: route, stats: telemetryStats{Probes: 1, Reasons: map[string]int64{"service": 1}}})
		h.record(at, telemetryEvent{sample: map[string]bool{"test": i%2 == 0}})
		h.record(at, telemetryEvent{change: &telemetryChange{At: at, Service: "test", From: "M1", To: "M2", Reason: "policy"}})
	}
	v := h.view(now, map[string]string{route: "M3"})
	if len(h.Hours) != 720 || len(v.Trend) != 24 || len(v.Changes) != 64 || v.Changes[0].At != now {
		t.Fatal("bounds or ordering")
	}
	for label, want := range map[string]int64{"24h": 24, "7d": 168, "30d": 720} {
		w := v.Windows[label]
		s := w.Services["test"]
		if s.Probes != want || s.Samples != want || s.Available != want/2 || w.Nodes["M3"].Reasons["service"] != want {
			t.Fatal(label)
		}
	}
	h.record(now, telemetryEvent{service: "test", stats: telemetryStats{Reasons: map[string]int64{"service": 1}}})
	if v.Windows["24h"].Services["test"].Reasons["service"] != 24 {
		t.Fatal("snapshot mutated")
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), route) || !strings.Contains(string(raw), `"Probes":1`) {
		t.Fatal("snapshot schema")
	}
}
func TestTelemetryDevice(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"eth2", "eth5", "eth2.10", "br-lan"} {
		p := filepath.Join(root, n, "statistics")
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"rx_dropped", "tx_dropped", "rx_errors", "tx_errors"} {
			if err := os.WriteFile(filepath.Join(p, field), []byte("12\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	d := readNIC(root)
	if len(d) != 2 || d["eth5"].RxDrops != 12 || nicDelta(d["eth2"], interfaceDelta{10, 15, 9, 8}) != (interfaceDelta{2, 0, 3, 4}) {
		t.Fatal("interface counter/reset")
	}
}
func TestTelemetryFlush(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	w := &telemetryWorker{queue: make(chan telemetryEvent, 64), stop: make(chan struct{}), done: make(chan struct{})}
	if !liveTelemetry.CompareAndSwap(nil, w) {
		t.Fatal("already active")
	}
	go w.run(path)
	defer stopTelemetry()
	n := Node{Name: "M3", Route: routeKey("test.invalid", false)}
	for _, r := range []observation{
		{ok: true, tlsCount: 2, tlsMS: 90},
		{region: true},
		probeFailure("x", &net.DNSError{Err: "example"}, false),
		probeFailure("x", &net.OpError{Op: "socks connect", Err: os.ErrDeadlineExceeded}, false),
		probeFailure("x", os.ErrInvalid, false),
		fail("response"),
	} {
		telemetryProbe("X", n, r)
	}
	telemetryDial("X", n.Route, true)
	telemetrySwitch("X", "M1", "M3", "health")
	telemetrySwitch("X", "M1", "M1", "health")
	telemetrySwitch("X", "test.invalid", "M3", "unknown")
	w.push(telemetryEvent{sample: map[string]bool{"X": true}, names: map[string]string{n.Route: n.Name}})
	stopTelemetry()
	h, err := loadTelemetry(path, time.Now().Unix())
	if err != "" || len(h.Changes) != 1 || h.Saved == 0 {
		t.Fatal("flush")
	}
	s := h.view(time.Now().Unix(), map[string]string{n.Route: n.Name}).Windows["24h"].Services["X"]
	if s.Available != 1 || s.Dials != 1 || s.Connected != 1 || s.Passed != 1 || s.Probes != 6 || s.Timeouts != 1 || s.TLSms != 90 || s.TLSCount != 2 {
		t.Fatal("probe counts")
	}
	for _, r := range []string{"network", "service", "proxy", "region", "dns"} {
		if s.Reasons[r] != 1 {
			t.Fatal(r)
		}
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("file permissions")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if h, err := loadTelemetry(path, time.Now().Unix()); err == "" || len(h.Hours) > 0 {
		t.Fatal("corrupt history")
	}
}

func TestTelemetryProtectHistory(t *testing.T) {
	now := time.Now().Unix()
	path := filepath.Join(t.TempDir(), "history")
	good := telemetryHistory{Since: now}
	good.hour(now)
	if err := good.save(path, now+3600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []string{"future", "corrupt", "oversize"} {
		switch test {
		case "corrupt":
			if err := os.WriteFile(path, []byte("bad"), 0600); err != nil {
				t.Fatal(err)
			}
		case "oversize":
			if err := os.Truncate(path, maxTelemetryBytes+1); err != nil {
				t.Fatal(err)
			}
		}
		h, err := loadTelemetry(path, now)
		if err == "" || !h.readOnly || h.save(path, now) == nil {
			t.Fatalf("%s not protected", test)
		}
		if test == "future" {
			if err != clockWait {
				t.Fatal("clock warning")
			}
			loaded, result := loadTelemetry(path, now+3601)
			if result != "" || loaded.Saved != now+3600 || loaded.readOnly {
				t.Fatal("reload")
			}
		}
		if test == "corrupt" {
			w := &telemetryWorker{queue: make(chan telemetryEvent, 1), stop: make(chan struct{}), done: make(chan struct{})}
			w.push(telemetryEvent{sample: map[string]bool{}})
			close(w.stop)
			w.run(path)
			b, _ := os.ReadFile(path)
			if string(b) != "bad" || w.snapshot.Load().Error == "" {
				t.Fatal("overwrote unreadable history on exit")
			}
		}
	}
}
