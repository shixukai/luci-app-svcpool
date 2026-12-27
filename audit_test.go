package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func auditWrite(t *testing.T, root auditRoot, name, text string) {
	t.Helper()
	p := filepath.Join(string(root), name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

const auditTestListener = auditPasswall + "socks_active.json"

func auditSocksJSON(rules string) string {
	return `{"inbounds":[{"type":"socks","tag":"local","listen_port":12461}],
        "outbounds":[{"tag":"main","type":"socks"},{"tag":"other","type":"socks"},
          {"tag":"ordinary","type":"direct"},{"tag":"deny","type":"block"}],
        "route":{"final":"main","rules":[` + rules + `]}}`
}

const auditTestDNS = `
group proxylist
group-dnl /` + auditUsers + `proxy_host
group directlist
group-dnl /` + auditUsers + `direct_host
group null
group-dnl /` + auditUsers + `block_host
group vpslist
group-dnl /` + auditPasswall + `vpslist
gfwlist-file /` + auditGFW + `
default-tag chn
`

const auditTest6 = `{"outbounds":[{"type":"socks","server":"localhost","server_port":12461,"tag":"dispatch"}],
 "route":{"rules":[{"action":"sniff","sniffer":["tls"]},
 {"action":"route","domain":["app.example"],"override_address":"app.example","outbound":"dispatch"},
 {"action":"route","domain":["login.web.example"],"override_address":"login.web.example","outbound":"dispatch"}]}}`

func auditFixture(t *testing.T) auditRoot {
	t.Helper()
	root := auditRoot(t.TempDir())
	auditWrite(t, root, auditChinaDNS, auditTestDNS)
	auditWrite(t, root, auditUsers+"proxy_host", "APP.EXAMPLE.\nweb.example\n")
	auditWrite(t, root, auditUsers+"direct_host", "intranet.example\nlocal.mixed.example\n")
	auditWrite(t, root, auditUsers+"block_host", "denied.example\n")
	auditWrite(t, root, auditPasswall+"vpslist", "bypass.example\n")
	auditWrite(t, root, auditGFW, "app.example\nother.example\nmixed.example\n")
	auditWrite(t, root, auditIPv6, auditTest6)
	auditWrite(t, root, auditTestListener, auditSocksJSON(`{"inbound":"local","action":"sniff"}`))
	return root
}

func TestAuditCoverage(t *testing.T) {
	root := auditFixture(t)
	want := []DomainAudit{
		{"app.example", "proxy", "exact", ""},
		{"api.app.example", "proxy", "missing", ""},
		{"*.app.example", "proxy", "missing", ""},
		{"notapp.example", "missing", "missing", ""},
		{"app.example.invalid", "missing", "missing", ""},
		{"*.web.example", "proxy", "partial", ""},
		{"web.example", "proxy", "missing", ""},
		{"login.web.example", "proxy", "exact", ""},
		{"*.other.example", "gfw", "missing", ""},
		{"a.intranet.example", "direct", "missing", ""},
		{"bypass.example", "direct", "missing", ""},
		{"denied.example", "block", "missing", ""},
		{"*.mixed.example", "direct", "missing", ""},
	}
	c := Config{Domains: map[string][]string{"service": {}, "also": {"login.web.example"}}}
	for _, r := range want {
		c.Domains["service"] = append(c.Domains["service"], r.Domain)
	}
	got := root.rules(c)
	if !slices.Equal(got["service"], want) || !slices.Equal(got["also"], want[7:8]) {
		t.Fatalf("coverage: %+v", got)
	}
}

func TestAuditConflicts(t *testing.T) {
	root := auditFixture(t)
	// A client of the real listener must not become another listener.
	auditWrite(t, root, auditPasswall+"socks_other.json", `{"outbounds":[{"server_port":12461,"type":"socks"}]}`)
	auditWrite(t, root, auditTestListener, auditSocksJSON(`
        {"action":"sniff"},
        {"inbound":"unrelated","outbound":"other","domain":"app.example"},
        {"domain":"app.example","outbound":"main"},
        {"domain":"nested.example","outbound":"policy_default"},
        {"domain":"admin.web.example","outbound":"ordinary"},
        {"domain_suffix":["app.example"],"outbound":"other"},
        {"domain":["deny.example"],"action":"reject"},
        {"domain_suffix":[".blocked.example"],"outbound":"deny"},
        {"domain_keyword":"service.example","outbound":"other"},
        {"domain":["maybe.example"],"outbound":"other","network":"udp"}`))
	b := root.socks()
	for pattern, want := range map[string]string{
		"app.example": "", "nested.example": "", "api.app.example": "fixed", "notapp.example": "",
		"app.example.invalid": "", "*.app.example": "fixed", "*.web.example": "direct", "web.example": "",
		"deny.example": "block", "*.deny.example": "unknown", "blocked.example": "", "cdn.blocked.example": "block",
		"api.service.example": "fixed", "notservice.example": "unknown", "maybe.example": "unknown",
	} {
		base, wild := strings.CutPrefix(pattern, "*.")
		if got := b.conflict(base, wild); got != want {
			t.Errorf("%s: got %q, want %q", pattern, got, want)
		}
	}
}

func TestAuditUncertain(t *testing.T) {
	root := auditFixture(t)
	cfg := Config{Domains: map[string][]string{"service": {"app.example"}}}
	empty := auditRoot(t.TempDir()).rules(cfg)["service"][0]
	if empty != (DomainAudit{"app.example", "unknown", "unknown", "unknown"}) {
		t.Fatalf("missing files: %+v", empty)
	}
	auditWrite(t, root, auditChinaDNS, strings.Replace(auditTestDNS, "/"+auditGFW, "/untrusted/file", 1))
	auditWrite(t, root, auditIPv6, strings.Replace(auditTest6, "12461", "12462", 1))
	auditWrite(t, root, auditPasswall+"socks_duplicate.json", auditSocksJSON(""))
	if got := root.rules(cfg)["service"][0]; got != empty {
		t.Fatalf("untrusted inputs: %+v", got)
	}
	auditWrite(t, root, auditChinaDNS, auditTestDNS)
	auditWrite(t, root, auditGFW, ".invalid\n")
	auditWrite(t, root, auditIPv6, strings.Replace(auditTest6, `"override_address":"app.example"`, `"override_address":"different.example"`, 1))
	auditWrite(t, root, auditTestListener, `{"inbounds":`)
	if got := root.rules(cfg)["service"][0]; got != empty {
		t.Fatalf("bad inputs: %+v", got)
	}
	if root.read(auditChinaDNS, 5) != nil {
		t.Error("oversize accepted")
	}
}

func TestAuditSharedAndFallback(t *testing.T) {
	root := auditFixture(t)
	data := auditSocksJSON(`{"domain":"shared.example","outbound":"other"}`)
	data = strings.ReplaceAll(data, `"type":"socks"}`, `"type":"socks","server":"localhost","server_port":12345}`)
	auditWrite(t, root, auditTestListener, data)
	if got := root.socks().conflict("shared.example", false); got != "" {
		t.Errorf("shared endpoint marked %q", got)
	}
	data = strings.Replace(data, `"final":"main"`, `"final":"ordinary"`, 1)
	auditWrite(t, root, auditTestListener, data)
	if got := root.socks().conflict("another.example", false); got != "direct" {
		t.Errorf("default direct marked %q", got)
	}
	auditWrite(t, root, auditIPv6, strings.Replace(auditTest6, "localhost", "outside.example", 1))
	if root.ipv6() != nil {
		t.Error("unrelated SOCKS target accepted")
	}
}

func TestAuditExplicitDefaultTags(t *testing.T) {
	box := auditBox{Outbounds: []auditOutbound{
		{Tag: "main", Type: "socks"},
		{Tag: "direct_default", Type: "direct"},
		{Tag: "block_default", Type: "block"},
		{Tag: "fixed_default", Type: "socks"},
		{Tag: "incomplete_default"},
	}}
	box.Route.Final = "main"
	for tag, want := range map[string]string{"direct_default": "direct", "block_default": "block", "fixed_default": "fixed", "incomplete_default": "unknown", "undefined_default": "", "_default": ""} {
		if got := box.effect(auditRule{Outbound: tag}); got != want {
			t.Errorf("%s: got %q, want %q", tag, got, want)
		}
	}
}

func TestAuditDottedKeywordInWildcard(t *testing.T) {
	root := auditFixture(t)
	auditWrite(t, root, auditTestListener, auditSocksJSON(`{"domain":"example.org","outbound":"deny"},{"domain_keyword":"foo.bar","outbound":"other"}`))
	box := root.socks()
	if got := box.conflict("example.org", true); got != "unknown" {
		t.Errorf("dotted keyword under wildcard: got %q, want unknown", got)
	}
	if got := box.conflict("other.example.org", false); got != "" {
		t.Errorf("unrelated exact domain: got %q", got)
	}
	if got := box.conflict("foo.bar.example.org", false); got != "unknown" {
		t.Errorf("embedded keyword: got %q", got)
	}
	box.Route.Rules = box.Route.Rules[:1]
	if got := box.conflict("example.org", true); got != "" {
		t.Errorf("apex-only rule matched wildcard: %q", got)
	}
}

func TestDNSLearnedSuffix(t *testing.T) {
	root := auditRoot(t.TempDir())
	auditWrite(t, root, auditIPv6, auditTest6)
	const rules = "server=/site.example/127.0.0.1#15453\nnftset=/site.example/4#inet#passwall#psw_gfw,6#inet#pw_login6#targets\n"
	auditWrite(t, root, "etc/dnsmasq.conf", rules)
	if len(root.dynamicDNS()) != 0 {
		t.Fatal("inactive include")
	}
	auditWrite(t, root, auditPasswall+"acl/default/dnsmasq.conf", "conf-file=/etc/dnsmasq.conf\n")
	c := Config{}
	c.Domains = map[string][]string{"demo": {"*.site.example", "*.other.example", "img.site.example"}}
	got := root.rules(c)["demo"]
	if got[0].IPv6 != "dynamic" || got[0].DNS != "proxy" || got[1].IPv6 == "dynamic" || got[2].IPv6 != "dynamic" {
		t.Fatal(got)
	}
	for _, bad := range []string{strings.Replace(rules, "15453", "1000", 1), strings.Replace(rules, "targets", "other", 1), rules + "server=/child.site.example/127.0.0.1#1000"} {
		auditWrite(t, root, "etc/dnsmasq.conf", bad)
		if len(root.dynamicDNS()) != 0 {
			t.Fatal("unsafe coverage")
		}
	}
}
