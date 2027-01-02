package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var nodeName = regexp.MustCompile("^[MB][1-9][0-9]*$")
var localSOCKS = regexp.MustCompile("^127[.]0[.]0[.]1:(2[0-9]{3})$")

// Keep the original primary identity across upgrades. A backup can point at the
// very same endpoint through a different subscription, so it has its own ID.
func routeKey(endpoint string, backup bool) string {
	id := strings.ToLower(endpoint)
	if backup {
		id = "backup\x00" + id
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
}

func nodes(path string) []Node {
	b, _ := os.ReadFile(path)
	var list []Node
	on := false
	primary := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "listen", "backend", "frontend":
			on = f[1] == "1181"
		}
		if !on || len(f) < 5 || f[0] != "server" || f[3] != "weight" || slices.Contains(f[5:], "disabled") {
			continue
		}
		name, endpoint, _ := strings.Cut(f[1], "-")
		backup := slices.Contains(f[5:], "backup")
		local := localSOCKS.FindStringSubmatch(f[2])
		w, _ := strconv.Atoi(f[4])
		if endpoint == "" || !nodeName.MatchString(name) || backup != (name[0] == 'B') || local == nil || w < 1 || w > 256 {
			continue
		}
		id := strings.ToLower(endpoint)
		if !backup {
			primary[id] = name
		}
		list = append(list, Node{Name: name, Port: local[1], Weight: w, Route: id, Backup: backup})
	}
	for i, n := range list {
		id := n.Route
		if n.Backup {
			list[i].SharedWith = primary[id]
		}
		list[i].Route = routeKey(id, n.Backup)
	}
	return list
}

// Check the whole primary tier before looking at per-connection retries or
// affinity. A startup probe, one transient error or a stale pin must never
// authorize a paid route. An explicitly empty primary list is backup-only.
func useBackup(service string) bool {
	c := state.Config
	if len(c.BackupRoutes[service]) == 0 || state.Error != "" || (state.HealthSource != "" && !freshHA()) {
		return false
	}
	ids := c.SelectedRoutes[service]
	if ids == nil {
		return false
	}
	for _, id := range ids {
		found := false
		for _, n := range state.Nodes {
			if n.Backup || n.Route != id {
				continue
			}
			found = true
			// Only a confirmed outage may trigger a paid failover, never an
			// administrative pause, incomplete snapshot or an initial failure.
			if state.HealthSource == "live" {
				switch state.HAStatus[n.Name] {
				case "DOWN":
					if state.downSamples[n.Name] < 2 {
						return false
					}
					continue
				case "UP":
				default:
					return false
				}
			}
			h := state.Checks[service+"/"+n.Name]
			if h == nil || h.Up || (h.Phase != "region" && h.Phase != "offline" && h.Phase != "recovering") {
				return false
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Never spend quota on an unselected backup. For custom rules, share one
// HTTPS check per explicitly selected backup, irrespective of domain count.
func probeEnabled(c Config, service string, n Node) bool {
	if service == "Figma" {
		return len(c.Domains[service]) > 0 && !paused(c, service, n)
	}
	if !n.Backup {
		return true
	}
	if service == "HTTPS" {
		for s, ids := range c.BackupRoutes {
			if urls[s] == nil && slices.Contains(ids, n.Route) {
				return true
			}
		}
		return false
	}
	return !paused(c, service, n)
}
