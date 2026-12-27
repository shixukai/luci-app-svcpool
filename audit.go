package main

import (
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

type DomainAudit struct{ Domain, DNS, IPv6, Conflict string }

const (
	auditPasswall = "tmp/etc/passwall/"
	auditChinaDNS = auditPasswall + "acl/default/chinadns_ng.conf"
	auditUsers    = "tmp/etc/passwall_tmp/user_rules/"
	auditIPv6     = "etc/pw-login6/config.json"
	auditGFW      = "usr/share/passwall/rules/gfwlist"
	auditPort     = 12461
)

// All paths are fixed locally. Never follow a path supplied by a DNS rule.
type auditRoot string

func (root auditRoot) read(name string, limit int64) []byte {
	f, err := os.OpenFile(filepath.Join(string(root), name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
	if err != nil || int64(len(data)) != st.Size() {
		return nil
	}
	return data
}

func auditHost(s string) string {
	s = strings.ToLower(strings.TrimSuffix(s, "."))
	if len(s) > 253 || !strings.Contains(s, ".") {
		return ""
	}
	for _, label := range strings.Split(s, ".") {
		if !labelRE.MatchString(label) {
			return ""
		}
	}
	return s
}

func auditBelow(name, parent string) bool {
	return strings.HasSuffix(name, "."+parent)
}

// A list entry covers its apex and all descendants. An exception inside a
// service wildcard must remain visible even when the parent is proxied.
type auditDNS struct {
	entries    map[string]int
	exceptions map[string]int
}

const (
	auditMissing = iota
	auditGfwTag
	auditProxy
	auditDirect
	auditBlock
)

func (root auditRoot) dns() *auditDNS {
	groups := map[string]struct {
		path string
		tag  int
	}{
		"proxylist":  {auditUsers + "proxy_host", auditProxy},
		"directlist": {auditUsers + "direct_host", auditDirect},
		"vpslist":    {auditPasswall + "vpslist", auditDirect},
		"null":       {auditUsers + "block_host", auditBlock},
		"gfw":        {auditGFW, auditGfwTag},
	}
	data := root.read(auditChinaDNS, 128<<10)
	group, fallback := "", ""
	loaded := map[string]bool{}
	entries := map[string]int{}
	exceptions := map[string]int{}
	for _, line := range strings.Split(string(data), "\n") {
		line, _, _ = strings.Cut(line, "#")
		words := strings.Fields(line)
		if len(words) == 0 {
			continue
		}
		switch words[0] {
		case "group", "group-dnl", "gfwlist-file", "default-tag":
			if len(words) != 2 {
				return nil
			}
		case "chnlist-file":
			return nil // Different policy from the generated GFW configuration.
		default:
			continue
		}
		switch words[0] {
		case "default-tag":
			fallback = words[1]
			continue
		case "group":
			group = words[1]
			continue
		case "gfwlist-file":
			group = "gfw"
		}
		src, ok := groups[group]
		if !ok || words[1] != "/"+src.path || loaded[group] {
			return nil
		}
		raw := root.read(src.path, 2<<20)
		if raw == nil {
			return nil
		}
		for _, row := range strings.Split(string(raw), "\n") {
			row, _, _ = strings.Cut(row, "#")
			row = strings.TrimSpace(row)
			if row == "" {
				continue
			}
			name := auditHost(row)
			if name == "" {
				return nil
			}
			entries[name] = max(entries[name], src.tag)
			if src.tag >= auditDirect {
				for parent := name; strings.Contains(parent, "."); {
					_, parent, _ = strings.Cut(parent, ".")
					exceptions[parent] = max(exceptions[parent], src.tag)
				}
			}
			loaded[group] = true
		}
		if !loaded[group] {
			return nil
		}
	}
	if fallback != "chn" || !loaded["gfw"] || !loaded["proxylist"] || !loaded["directlist"] {
		return nil
	}
	return &auditDNS{entries, exceptions}
}

func (dns *auditDNS) status(base string, wild bool) string {
	if dns == nil || base == "" {
		return "unknown"
	}
	tag := auditMissing
	for name := base; name != ""; {
		tag = max(tag, dns.entries[name])
		_, name, _ = strings.Cut(name, ".")
	}
	if wild {
		tag = max(tag, dns.exceptions[base])
	}
	return [...]string{"missing", "gfw", "proxy", "direct", "block"}[tag]
}

type auditNames []string

func (names *auditNames) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var name string
		if err := json.Unmarshal(b, &name); err != nil {
			return err
		}
		*names = []string{name}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(names))
}

type auditRule struct {
	Action, Outbound  string
	Inbound, Domain   auditNames
	Suffix            auditNames `json:"domain_suffix"`
	Keyword           auditNames `json:"domain_keyword"`
	Override          string     `json:"override_address"`
	uncertain, opaque bool
}

func (r *auditRule) UnmarshalJSON(b []byte) error {
	type plain auditRule
	if err := json.Unmarshal(b, (*plain)(r)); err != nil {
		return err
	}
	if r.Action == "sniff" || r.Action == "resolve" {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return err
	}
	for key := range fields {
		switch key {
		case "domain", "domain_suffix", "domain_keyword", "action", "inbound", "outbound", "override_address":
		case "network", "protocol", "port", "source", "port_range":
			r.uncertain = true
		default:
			r.opaque = true
		}
	}
	return nil
}

type auditOutbound struct {
	Type, Tag, Server, Detour string
	ServerPort                int `json:"server_port"`
}
type auditBox struct {
	Inbounds []struct {
		Type, Tag string
		Port      int `json:"listen_port"`
	}
	Outbounds []auditOutbound
	Route     struct {
		Final string
		Rules []auditRule
	}
	inbound string
}

func (b *auditBox) outbound(tag string) auditOutbound {
	if tag != "" {
		for _, out := range b.Outbounds {
			if out.Tag == tag {
				return out
			}
		}
	}
	return auditOutbound{}
}

// Only routes to the local service SOCKS ingress are covered by pw-login6.
// Its refresher resolves override_address, not the DNS suffix table.
func (root auditRoot) ipv6() map[string]bool {
	var b auditBox
	if json.Unmarshal(root.read(auditIPv6, 1<<20), &b) != nil || b.Route.Rules == nil {
		return nil
	}
	exact := map[string]bool{}
	for _, r := range b.Route.Rules {
		if r.Action == "sniff" || r.Action == "resolve" {
			continue
		}
		out := b.outbound(r.Outbound)
		addr, _ := netip.ParseAddr(out.Server)
		if r.opaque || r.uncertain || (r.Action != "" && r.Action != "route") || out.Type != "socks" || out.ServerPort != auditPort || (out.Server != "localhost" && !addr.IsLoopback()) ||
			len(r.Inbound) > 0 || len(r.Domain) != 1 || len(r.Suffix)+len(r.Keyword) != 0 {
			return nil
		}
		name := auditHost(r.Domain[0])
		if name == "" || name != auditHost(r.Override) {
			return nil
		}
		exact[name] = true
	}
	if len(exact) == 0 {
		return nil
	}
	return exact
}

func audit6Status(exact map[string]bool, base string, wild bool) string {
	if exact == nil || base == "" {
		return "unknown"
	}
	if !wild && exact[base] {
		return "exact"
	}
	if wild {
		for name := range exact {
			if auditBelow(name, base) {
				return "partial"
			}
		}
	}
	return "missing"
}

// Other PassWall JSON files may dial 12461. Identify the listener by its
// inbound, never by a substring, outbound port, or ephemeral file name.
func (root auditRoot) socks() *auditBox {
	dir, err := os.Open(filepath.Join(string(root), auditPasswall))
	if err != nil {
		return nil
	}
	defer dir.Close()
	names, err := dir.Readdirnames(257)
	if err != nil || len(names) > 256 {
		return nil
	}
	var found *auditBox
	budget := int64(4 << 20)
	for _, name := range names {
		if !strings.HasPrefix(name, "socks_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		raw := root.read(auditPasswall+name, min(1<<20, budget))
		budget -= int64(len(raw))
		var b auditBox
		if json.Unmarshal(raw, &b) != nil {
			return nil
		}
		for _, in := range b.Inbounds {
			if in.Type != "socks" || in.Port != auditPort {
				continue
			}
			if found != nil || in.Tag == "" || b.Route.Rules == nil || b.Route.Final == "" || b.outbound(b.Route.Final).Type == "" {
				return nil
			}
			b.inbound = in.Tag
			found = &b
		}
	}
	return found
}

func (b *auditBox) effect(r auditRule) string {
	if r.Action == "reject" {
		return "block"
	}
	if r.Action != "" && r.Action != "route" || r.Override != "" {
		return "unknown"
	}
	tag := r.Outbound
	out := b.outbound(tag)
	// Only an unresolved alias inherits the default route.
	if out.Tag == "" && strings.HasSuffix(tag, "_default") {
		tag = b.Route.Final
		out = b.outbound(tag)
	}
	switch out.Type {
	case "direct":
		return "direct"
	case "block":
		return "block"
	case "":
		if tag == "direct" || tag == "_direct" {
			return "direct"
		}
		if tag == "block" || tag == "_block" {
			return "block"
		}
		return "unknown"
	}
	if tag == b.Route.Final {
		return ""
	}
	if out.Type == "urltest" || out.Type == "selector" {
		return "unknown"
	}
	// Different shunt labels may point to the same local SOCKS endpoint.
	final := b.outbound(b.Route.Final)
	if out.Type == "socks" && final.Type == out.Type && out.Server != "" && out.ServerPort > 0 &&
		out.Server == final.Server && out.ServerPort == final.ServerPort && out.Detour == final.Detour {
		return ""
	}
	return "fixed"
}

type auditMatch int

const (
	auditNone auditMatch = iota
	auditPart
	auditAll
	auditUnclear
)

func (r auditRule) applies(base string, wild bool) auditMatch {
	if len(r.Domain)+len(r.Suffix)+len(r.Keyword) == 0 {
		return auditAll
	}
	match := auditNone
	for _, name := range r.Domain {
		d := auditHost(name)
		if d == "" {
			return auditUnclear
		}
		if !wild && base == d {
			return auditAll
		}
		if wild && auditBelow(d, base) {
			match = auditPart
		}
	}
	for _, s := range r.Suffix {
		d := auditHost(strings.TrimPrefix(s, "."))
		if d == "" {
			return auditUnclear
		}
		if (base == d && (wild || !strings.HasPrefix(s, "."))) || auditBelow(base, d) {
			return auditAll
		}
		if wild && auditBelow(d, base) {
			match = auditPart
		}
	}
	for _, k := range r.Keyword {
		k = strings.ToLower(k)
		if k == "" {
			return auditUnclear
		}
		// A keyword can also occur inside an unrelated label. Such matches
		// do not establish a domain-specific assignment.
		if base == k || auditBelow(base, k) {
			return auditAll
		}
		if strings.Contains(base, k) {
			return auditUnclear
		}
		if wild {
			if auditBelow(k, base) || !strings.Contains(k, ".") {
				match = auditPart
			} else if match == auditNone {
				// A dotted keyword may occur entirely in the wildcard prefix.
				match = auditUnclear
			}
		}
	}
	return match
}

func (b *auditBox) conflict(base string, wild bool) string {
	if b == nil || base == "" {
		return "unknown"
	}
	shadow := false
	for _, r := range b.Route.Rules {
		if r.Action == "sniff" || r.Action == "resolve" {
			continue
		}
		if r.opaque {
			return "unknown"
		}
		if len(r.Inbound) > 0 && !slices.Contains(r.Inbound, b.inbound) {
			continue
		}
		hit := r.applies(base, wild)
		if hit == auditNone {
			continue
		}
		status := b.effect(r)
		if r.uncertain || hit == auditUnclear || shadow && hit == auditPart && status != "" {
			return "unknown"
		}
		if hit == auditAll || status != "" {
			return status
		}
		shadow = true
	}
	return b.effect(auditRule{Outbound: b.Route.Final})
}

func auditRules(c Config) map[string][]DomainAudit {
	return auditRoot("/").rules(c)
}

func (root auditRoot) rules(c Config) map[string][]DomainAudit {
	dynamic := root.dynamicDNS()
	dns, six, box := root.dns(), root.ipv6(), root.socks()
	result := make(map[string][]DomainAudit, len(c.Domains))
	for service, patterns := range c.Domains {
		for _, d := range patterns {
			h, wild := strings.CutPrefix(d, "*.")
			base := auditHost(h)
			ds, v6 := dns.status(base, wild), audit6Status(six, base, wild)
			for suffix := base; suffix != ""; {
				if !dynamic[suffix] {
					_, suffix, _ = strings.Cut(suffix, ".")
					continue
				}
				if ds == "block" || ds == "direct" {
					break
				}
				ds = "proxy"
				if v6 != "exact" && six != nil {
					v6 = "dynamic"
				}
				break
			}
			result[service] = append(result[service], DomainAudit{
				Domain: d, DNS: ds, IPv6: v6, Conflict: box.conflict(base, wild),
			})
		}
	}
	return result
}

// Only recognize paired local forwarding and dual-stack collection directives.
// This describes DNS configuration, not evidence that a client used that DNS.
func (root auditRoot) dynamicDNS() map[string]bool {
	front := root.read(auditPasswall+"acl/default/dnsmasq.conf", 128<<10)
	if !slices.Contains(strings.Split(string(front), "\n"), "conf-file=/etc/dnsmasq.conf") {
		return nil
	}
	servers, sets := map[string]bool{}, map[string]bool{}
	for _, line := range strings.Split(string(root.read("etc/dnsmasq.conf", 128<<10)), "\n") {
		key, raw, ok := strings.Cut(strings.TrimSpace(line), "=/")
		if !ok || (key != "server" && key != "nftset") {
			continue
		}
		parts := strings.Split(raw, "/")
		last := parts[len(parts)-1]
		for _, d := range parts[:len(parts)-1] {
			h := auditHost(d)
			if h == "" {
				continue
			}
			if key == "server" {
				_, dup := servers[h]
				servers[h] = !dup && last == "127.0.0.1#15453"
			} else if last == "4#inet#passwall#psw_gfw,6#inet#pw_login6#targets" {
				_, dup := sets[h]
				sets[h] = !dup
			} else {
				sets[h] = false
			}
		}
	}
	valid := map[string]bool{}
	for h := range sets {
		if !servers[h] || !sets[h] {
			continue
		}
		valid[h] = true
		for other, ok := range sets {
			if !ok && auditBelow(other, h) {
				delete(valid, h)
				break
			}
		}
		for other, ok := range servers {
			if !ok && auditBelow(other, h) {
				delete(valid, h)
				break
			}
		}
	}
	return valid
}
