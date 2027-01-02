package main

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var nameRE = regexp.MustCompile("^[a-zA-Z0-9一-鿿][a-zA-Z0-9一-鿿 _.-]{0,31}$")
var labelRE = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")

func matches(host, pattern string) bool {
	if strings.HasPrefix(pattern, "*.") {
		return len(host) > len(pattern)-1 && strings.HasSuffix(host, pattern[1:])
	}
	return host == pattern
}
func serviceFor(host string, c Config) string {
	for k, l := range c.Domains {
		for _, d := range l {
			if matches(host, d) {
				return k
			}
		}
	}
	return ""
}
func validRules(c Config) bool {
	if !validLinks(c) {
		return false
	}
	for s, group := range c.Affinity {
		if c.Domains[s] == nil || strings.TrimSpace(group) != group || !nameRE.MatchString(group) {
			return false
		}
	}
	if len(c.Domains) > 50 || (c.BackupRoutes != nil && (c.SelectedRoutes == nil || len(c.BackupRoutes) != len(c.Domains))) {
		return false
	}
	if c.SelectedRoutes != nil {
		if len(c.SelectedRoutes) != len(c.Domains) {
			return false
		}
		for k := range urls {
			if k != "DNS" && k != "HTTPS" && k != "Figma" && len(c.Domains[k]) == 0 {
				return false
			}
		}
	}
	names := map[string]bool{"dns": true, "https": true, "constructor": true, "prototype": true}
	seen := map[string]string{}
	for s, l := range c.Domains {
		key := strings.ToLower(s)
		if names[key] || !nameRE.MatchString(s) || strings.TrimSpace(s) != s || len(l) == 0 {
			return false
		}
		names[key] = true
		if c.SelectedRoutes != nil || urls[s] == nil || s == "Figma" {
			main, standby := c.SelectedRoutes[s], c.BackupRoutes[s]
			if main == nil || (c.BackupRoutes != nil && standby == nil) || len(main)+len(standby) == 0 {
				return false
			}
			for _, ids := range [][]string{main, standby} {
				for i, id := range ids {
					if !routeRE.MatchString(id) || slices.Contains(ids[:i], id) {
						return false
					}
				}
			}
			for _, id := range standby {
				if slices.Contains(main, id) {
					return false
				}
			}
		}
		for _, d := range l {
			h := strings.TrimPrefix(d, "*.")
			if len(h) > 253 || !hostRE.MatchString(h) || seen[d] != "" {
				return false
			}
			for _, label := range strings.Split(h, ".") {
				if !labelRE.MatchString(label) {
					return false
				}
			}
			seen[d] = s
		}
	}
	for d, s := range seen {
		h := strings.TrimPrefix(d, "*.")
		for {
			_, rest, ok := strings.Cut(h, ".")
			if !ok {
				break
			}
			if owner := seen["*."+rest]; owner != "" && owner != s {
				return false
			}
			h = rest
		}
	}
	return true
}

// Custom rules reuse the anonymous HTTPS probe without contacting arbitrary user domains.
func syncCustom() {
	for k := range state.Checks {
		s, _, _ := strings.Cut(k, "/")
		if (urls[s] == nil || s == "Figma") && state.Config.Domains[s] == nil {
			delete(state.Checks, k)
		}
	}
	for s := range state.Config.Domains {
		if urls[s] != nil {
			continue
		}
		for _, n := range state.Nodes {
			if n.Backup && paused(state.Config, s, n) {
				continue
			}
			h := state.Checks["HTTPS/"+n.Name]
			if h == nil {
				continue
			}
			k := s + "/" + n.Name
			c := state.Checks[k]
			if c == nil {
				c = &Cell{}
				state.Checks[k] = c
			}
			if c.Up != h.Up {
				c.Score = 0
				if !h.Up {
					dropRoute(s, n.Name)
				}
			}
			c.Up, c.OK, c.Fail, c.Result, c.Phase, c.Next, c.At = h.Up, h.OK, h.Fail, h.Result, h.Phase, h.Next, h.At
		}
	}
}

func validLayout(c Config, list []Node, layout string) bool {
	parts := []string{}
	ids := map[string]bool{}
	for _, n := range list {
		parts = append(parts, n.Name+"="+n.Route+"="+strconv.Itoa(n.Weight))
		ids[n.Route] = n.Backup
	}
	if len(list) == 0 || c.SelectedRoutes == nil || c.BackupRoutes == nil || strings.Join(parts, ",") != layout {
		return false
	}
	for _, b := range c.Budgets {
		for _, id := range b.Routes {
			if _, ok := ids[id]; !ok {
				return false
			}
		}
	}
	for backup, group := range map[bool]map[string][]string{false: c.SelectedRoutes, true: c.BackupRoutes} {
		for _, routes := range group {
			for _, id := range routes {
				if role, ok := ids[id]; !ok || role != backup {
					return false
				}
			}
		}
	}
	return true
}
