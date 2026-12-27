package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	snapshotPath  = dir + "affinity.json"
	snapshotLimit = 8 << 20
	maxBindings   = 16384
)

type savedPin struct {
	Device, Service, Route string
	Backup                 bool
	Until                  int64
}
type sessionFile struct {
	VisitPolicy string `json:",omitempty"`
	Visits      map[string]visit
	Version     int
	At          int64
	Entries     []savedPin
	Idle        int64
}

var snapshotMu sync.Mutex

// Match the fields that invalidate visits in applyConfig. Older snapshots
// have no fingerprint and can still restore ordinary session bindings.
func visitPolicy(c Config) string {
	b, err := json.Marshal(struct {
		Related, Triggers map[string][]string
		LinkSeconds       int
	}{c.Related, c.Triggers, c.LinkSeconds})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func captureSessions(now int64) sessionFile {
	out := sessionFile{Version: 1, At: now, Entries: []savedPin{}, Idle: int64(state.Config.Minutes) * 60}
	for key, v := range state.visits {
		service, _, _ := strings.Cut(key, "/")
		if !freshVisit(service, v, now) {
			delete(state.visits, key)
		}
	}
	routes := make(map[string]Node, len(state.Nodes))
	for _, n := range state.Nodes {
		routes[n.Name] = n
	}
	for key, p := range pins {
		s, d, _ := strings.Cut(key, "/")
		n, ok := routes[p.Name]
		if p.Until <= now || !ok || state.Config.Domains[s] == nil || paused(state.Config, s, n) {
			delete(pins, key)
			continue
		}
		if !routeRE.MatchString(d) || !routeRE.MatchString(n.Route) {
			continue
		}
		out.Entries = append(out.Entries, savedPin{d, s, n.Route, n.Backup, p.Until})
		if v, ok := state.visits[key]; ok && v.Route == n.Route {
			if out.Visits == nil {
				out.VisitPolicy = visitPolicy(state.Config)
				out.Visits = map[string]visit{}
			}
			out.Visits[key] = v
		}
	}
	return out
}

// Reload is advisory. This file never authorizes a route or modifies its
// health. Cold entries still have to pass all checks in choose().
func restoreSessions(path string, now int64) {
	state.Snapshot = "pending"
	state.Restored = 0
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var saved sessionFile
	if err == nil {
		defer file.Close()
		var b []byte
		b, err = io.ReadAll(io.LimitReader(file, snapshotLimit+1))
		if err == nil && len(b) <= snapshotLimit {
			err = json.Unmarshal(b, &saved)
		}
	}
	if err != nil || saved.Version != 1 || saved.At <= 0 || saved.At > now || now-saved.At >= 86400 ||
		saved.Idle < 0 || saved.Idle > 86400 || saved.Entries == nil || len(saved.Entries) > maxBindings {
		note("已忽略无效或过期的会话快照")
		return
	}
	routes := map[string]Node{}
	for _, n := range state.Nodes {
		if _, ok := routes[n.Route]; ok {
			routes[n.Route] = Node{}
			continue
		}
		routes[n.Route] = n
	}
	restoreVisits := saved.VisitPolicy != "" && saved.VisitPolicy == visitPolicy(state.Config)
	seen := map[string]bool{}
	for _, e := range saved.Entries {
		n, ok := routes[e.Route]
		if !ok || n.Name == "" || n.Backup != e.Backup || !routeRE.MatchString(e.Route) || !routeRE.MatchString(e.Device) ||
			state.Config.Domains[e.Service] == nil || paused(state.Config, e.Service, n) || regionVeto(e.Service, n) ||
			e.Until <= now || e.Until-saved.At > 86400 || (state.HAStatus[n.Name] != "" && state.HAStatus[n.Name] != "UP") {
			continue
		}
		if c := state.Checks[e.Service+"/"+n.Name]; c != nil && !c.Up && (c.Phase == "region" || c.Phase == "offline" || c.Phase == "recovering") {
			continue
		}
		// Mixed-tier failover can still be confirming the second DOWN
		// sample on a warm restart. A preference cannot authorize it.
		if n.Backup && len(candidates(e.Service, false, nil)) > 0 {
			continue
		}
		limit := int64(state.Config.Minutes) * 60
		until := min(e.Until, saved.At+limit)
		if saved.Idle > limit {
			until = min(until, e.Until-(saved.Idle-limit))
		}
		if until <= now {
			continue
		}
		k := e.Service + "/" + e.Device
		if seen[k] {
			delete(pins, k)
			delete(state.visits, k)
			continue
		}
		seen[k] = true
		pins[k] = Pin{n.Name, until}
		if v, ok := saved.Visits[k]; restoreVisits && ok && v.At <= saved.At && v.Route == n.Route && freshVisit(e.Service, v, now) {
			if state.visits == nil {
				state.visits = map[string]visit{}
			}
			state.visits[k] = v
		}
	}
	updateNeighbours(mac)
	state.Restored = len(pins)
	note(fmt.Sprintf("已恢复 %d 条会话绑定，转发时重新检查线路", state.Restored))
}

func writeSessions(path string, s sessionFile) error {
	if len(s.Entries) > maxBindings {
		return errors.New("too many sessions")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".affinity-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	if e := f.Close(); e != nil {
		return e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Serialize periodic writes with the final procd SIGTERM. No I/O under mu.
func flushSessions(path string, final bool) {
	snapshotMu.Lock()
	defer snapshotMu.Unlock()
	mu.Lock()
	if state.stopping {
		mu.Unlock()
		return
	}
	state.stopping = final
	s := captureSessions(time.Now().Unix())
	mu.Unlock()
	err := writeSessions(path, s)
	mu.Lock()
	defer mu.Unlock()
	if err != nil {
		if state.Snapshot != "error" {
			note("会话快照写入失败，已保留上次快照")
		}
		state.Snapshot = "error"
	} else {
		state.Snapshot = "ready"
	}
}

func onShutdown() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, os.Interrupt)
	go func() {
		<-sig
		flushSessions(snapshotPath, true)
		saveMeter(meterPath)
		stopTelemetry()
		os.Exit(0)
	}()
}
