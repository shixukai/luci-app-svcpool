package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

const statsSocket = "/tmp/etc/passwall/haproxy/haproxy.sock"

type lastRoute struct {
	Name string
	At   int64
}

// Match a snapshot against the whole current topology, including identity, role
// and loopback port. M numbers alone are not stable during subscription refresh.
func parseStats(data []byte, list []Node) (map[string]string, bool) {
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	head, e := reader.Read()
	if e != nil || len(list) == 0 {
		return nil, false
	}
	col := map[string]int{}
	for i, v := range head {
		col[strings.TrimSpace(strings.TrimPrefix(v, "#"))] = i
	}
	last := 0
	for _, key := range []string{"pxname", "svname", "status", "weight", "bck", "addr", "type"} {
		i, ok := col[key]
		if !ok {
			return nil, false
		}
		last = max(last, i)
	}
	expected := map[string]Node{}
	for _, n := range list {
		expected[n.Name] = n
	}
	if len(expected) != len(list) {
		return nil, false
	}
	statuses := map[string]string{}
	for {
		f, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(f) <= last {
			return nil, false
		}
		if f[col["pxname"]] != "1181" || f[col["type"]] != "2" {
			continue
		}
		name, id, ok := strings.Cut(f[col["svname"]], "-")
		n, found := expected[name]
		role := "0"
		if n.Backup {
			role = "1"
		}
		if !ok || !found || statuses[name] != "" || routeKey(id, n.Backup) != n.Route || f[col["bck"]] != role || f[col["addr"]] != "127.0.0.1:"+n.Port {
			return nil, false
		}
		st, _, _ := strings.Cut(f[col["status"]], " ")
		switch st {
		case "UP":
			if f[col["weight"]] == "0" {
				st = "DRAIN"
			}
		case "MAINT", "DRAIN", "NOLB", "DOWN":
		default:
			st = "UNKNOWN"
		}
		statuses[name] = st
	}
	return statuses, len(statuses) == len(list)
}

func fetchHA(sock string, list []Node) (map[string]string, string) {
	conn, err := net.DialTimeout("unix", sock, 400*time.Millisecond)
	if err != nil {
		return nil, "unavailable"
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(750 * time.Millisecond))
	if _, err = io.WriteString(conn, "show stat\n"); err != nil {
		return nil, "unavailable"
	}
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(conn, limit+1))
	if err != nil || len(data) == 0 || len(data) > limit {
		return nil, "unavailable"
	}
	status, ok := parseStats(data, list)
	if !ok {
		return nil, "mismatch"
	}
	return status, "live"
}

func sharedEndpoints(ns []Node) map[string][]string {
	out := map[string][]string{}
	primary := map[string]string{}
	for _, n := range ns {
		if !n.Backup {
			primary[n.Name] = n.Route
		}
	}
	group := func(n Node) string {
		if id := primary[n.SharedWith]; id != "" {
			return id
		}
		return n.Route
	}
	for _, n := range ns {
		for _, m := range ns {
			if m.Name != n.Name && (group(n) == group(m) || n.Port == m.Port) {
				out[n.Name] = append(out[n.Name], m.Name)
			}
		}
	}
	return out
}

func freshHA() bool {
	return freshAt(time.Now().Unix())
}
func freshAt(now int64) bool {
	age := now - state.healthAt
	return state.HealthSource == "live" && age >= -1 && age <= 10
}
func baseReady(n Node) bool {
	if state.HealthSource == "" {
		return true
	}
	if state.HealthSource == "mismatch" || (n.Backup && !freshHA()) {
		return false
	}
	status := state.HAStatus[n.Name]
	return status == "UP" || (status == "" && state.HealthSource == "unavailable" && !n.Backup)
}

func currentChoices() map[string][]string {
	result := map[string][]string{}
	for svc := range state.Config.Domains {
		result[svc] = []string{}
		for _, n := range candidates(svc, useBackup(svc), nil) {
			result[svc] = append(result[svc], n.Name)
		}
	}
	return result
}

// Keep the last explicit maintenance/down veto if the socket disappears.
// A stale snapshot cannot authorize a metered standby. A changed layout
// cannot safely use the previous map even if all the M numbers still exist.
func setHealth(status map[string]string, source string, now int64) {
	old := state.HealthSource
	if source != "live" {
		state.downSamples = nil
		if source == "unavailable" {
			if old == "mismatch" {
				source = "mismatch"
			} else if state.healthAt > 0 && now >= state.healthAt && now-state.healthAt <= 12 {
				source = "stale"
			}
		}
	} else {
		if state.downSamples == nil || !freshAt(now) {
			state.downSamples = map[string]int{}
		}
		for _, n := range state.Nodes {
			next, prev := status[n.Name], state.HAStatus[n.Name]
			if next == "DOWN" {
				state.downSamples[n.Name] = min(2, 1+state.downSamples[n.Name])
			} else {
				state.downSamples[n.Name] = 0
			}
			if next == prev {
				continue
			}
			if state.regionChanges == nil {
				state.regionChanges = map[string]uint64{}
			}
			state.regionChanges[n.Name]++
			if prev != "" {
				if r := state.Regions[n.Name]; r != nil && next == "UP" {
					r.Next = now
					r.Bad, r.Good = 0, 0
					r.Country = ""
					if r.excluded() {
						r.Status = "blocked"
					} else {
						r.Status = "unknown"
					}
				}
				note("HAProxy " + n.Name + " " + next)
			}
			for k, p := range pins {
				if p.Name == n.Name && (next != "UP" || prev != "") {
					delete(pins, k)
				}
			}
			for s := range urls {
				c := state.Checks[s+"/"+n.Name]
				if c == nil {
					continue
				}
				c.Score = 0
				if next != "UP" {
					c.revision++
					if c.Phase == "recovering" {
						c.OK = 0
					}
					continue
				}
				if prev == "" {
					continue
				}
				// A flapping upstream cannot shorten the service recovery interval.
				switch c.Phase {
				case "offline", "region", "recovering":
					c.OK = 0
					continue
				}
				if c.Up {
					c.Up = false
					c.Phase = "warmup"
					c.OK = 0
					c.Fail = 0
					c.Result = "基础线路恢复，等待服务复检"
				}
				c.Next = now
			}
		}
		state.HAStatus = status
		state.healthAt = now
		syncCustom()
	}
	if source != old {
		note("HAProxy " + map[string]string{"live": "已同步", "stale": "暂用上次状态", "unavailable": "状态不可用，停用备用", "mismatch": "节点列表与运行状态不一致"}[source])
	}
	state.HealthSource = source
}
func auditChanged() bool {
	mu.Lock()
	defer mu.Unlock()
	if len(state.Audit) != len(state.Config.Domains) {
		return true
	}
	for s, l := range state.Config.Domains {
		if len(l) != len(state.Audit[s]) {
			return true
		}
		for i, d := range l {
			if state.Audit[s][i].Domain != d {
				return true
			}
		}
	}
	return false
}
func syncRuntime(guard *defaultGuard, full bool) {
	mu.Lock()
	list, c := state.Nodes, state.Config
	mu.Unlock()
	statuses, source := fetchHA(statsSocket, list)
	mu.Lock()
	setHealth(statuses, source, time.Now().Unix())
	mu.Unlock()
	protection := guard.reconcile(c.ProtectDefault)
	var audits map[string][]DomainAudit
	if full {
		audits = auditRules(c)
	}
	mu.Lock()
	defer mu.Unlock()
	if state.Protection != protection {
		note("普通代理 " + map[string]string{"inherit": "沿用原主备", "active": "仅用主节点", "error": "保护开关应用失败", "pending": "等待应用"}[protection])
	}
	state.Protection = protection
	if full {
		state.Audit = audits
	}
}

func preview(path string) bool {
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	buf, e := io.ReadAll(io.LimitReader(f, 60001))
	if e != nil || len(buf) > 60000 {
		return false
	}
	var domains []string
	if json.Unmarshal(buf, &domains) != nil || len(domains) == 0 || len(domains) > 2048 {
		return false
	}
	c := Config{Domains: map[string][]string{"X": domains}}
	if !validRules(c) {
		return false
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"results": auditRules(c)["X"]}) == nil
}

// Read-only installation diagnostics. Never emit credentials or hostnames.
func inspect() {
	c, e := readConfig(cfg)
	ns := nodes(ha)
	if e != nil || len(ns) == 0 {
		os.Exit(1)
	}
	st, source := fetchHA(statsSocket, ns)
	summary := map[string]int{}
	for _, group := range auditRules(c) {
		for _, r := range group {
			summary["DNS/"+r.DNS]++
			summary["IPv6/"+r.IPv6]++
			summary["Conflict/"+r.Conflict]++
		}
	}
	json.NewEncoder(os.Stdout).Encode(map[string]any{"health": source, "nodes": st, "audit": summary, "shared": sharedEndpoints(ns), "protect": c.ProtectDefault})
	if source != "live" {
		os.Exit(1)
	}
}
