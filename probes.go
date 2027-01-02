package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"time"
)

const maxSample = 32768

type observation struct {
	feedChecked     bool
	ok, region      bool
	result          string
	reason          string
	timeout         bool
	tlsMS, tlsCount int64
}

func fail(text string) observation { return observation{result: text} }
func pass(text string) observation { return observation{ok: true, result: text} }

// Use only fixed, anonymous requests. No redirects, cookies, account data or environment proxy.
func probeTransport(n Node) *http.Transport {
	proxy := &url.URL{Scheme: "socks5", Host: net.JoinHostPort("127.0.0.1", n.Port)}
	return &http.Transport{
		Proxy: http.ProxyURL(proxy), DisableKeepAlives: true, ForceAttemptHTTP2: true,
		DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, TLSHandshakeTimeout: 6 * time.Second, MaxResponseHeaderBytes: 65536,
	}
}
func probeFailure(msg string, err error, timedOut bool) observation {
	r := fail(msg)
	r.reason = "network"
	var dns *net.DNSError
	var op *net.OpError
	var timeout net.Error
	r.timeout = timedOut || (errors.As(err, &timeout) && timeout.Timeout())
	if errors.As(err, &dns) {
		r.reason = "dns"
	} else if errors.As(err, &op) && (op.Op == "socks connect" || op.Op == "proxyconnect" || op.Op == "dial") {
		r.reason = "proxy"
	}
	return r
}
func probe(service string, n Node, full bool) (out observation) {
	var traceMu sync.Mutex
	var started time.Time
	var elapsed time.Duration
	var completed int64
	trace := &httptrace.ClientTrace{
		TLSHandshakeStart: func() { traceMu.Lock(); started = time.Now(); traceMu.Unlock() },
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			traceMu.Lock()
			defer traceMu.Unlock()
			if err == nil && !started.IsZero() {
				elapsed += time.Since(started)
				completed++
			}
			started = time.Time{}
		},
	}
	defer func() { traceMu.Lock(); out.tlsMS, out.tlsCount = elapsed.Milliseconds(), completed; traceMu.Unlock() }()

	tr := probeTransport(n)
	defer tr.CloseIdleConnections()
	budget := 15 * time.Second
	if service == "GitHub" {
		budget = 25 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	ctx = httptrace.WithClientTrace(ctx, trace)
	if service == "GitHub" {
		if full {
			return githubProbe(ctx, tr)
		}
		return releaseManifest(ctx, tr)
	}
	stage := ""
	if service == "Figma" {
		defer func() {
			if !out.ok {
				out.result = stage + out.result
			}
		}()
	}
	for index, host := range urls[service] {
		if service == "Figma" {
			stage = "主站 · "
			if index == 1 {
				stage = "静态资源 · "
			}
		}
		var body io.Reader
		method := "GET"
		if service == "Antigravity" && index == 0 {
			method = "POST"
			body = strings.NewReader("{}")
		}
		req, err := http.NewRequestWithContext(ctx, method, "https://"+host, body)
		if err != nil {
			return fail("检测地址错误")
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/132.0.0.0 Safari/537.36")
		res, err := tr.RoundTrip(req)
		if err != nil {
			if e, ok := err.(net.Error); ctx.Err() != nil || ok && e.Timeout() {
				return probeFailure("连接超时", err, true)
			}
			return probeFailure("代理或 TLS 连接失败", err, false)
		}
		sample, e := io.ReadAll(io.LimitReader(res.Body, maxSample))
		res.Body.Close()
		if e != nil {
			return probeFailure("响应未读完", e, ctx.Err() != nil)
		}
		a := classify(service, index, res.StatusCode, res.Header.Get("Location"), sample)
		if !a.ok || index == len(urls[service])-1 {
			return a
		}
	}
	return fail("未配置检测")
}

func classify(s string, index, code int, loc string, b []byte) observation {
	redirect := code >= 300 && code < 400
	// Never search application JavaScript or translations in a successful HTML page for error codes.
	if redirect {
		if u, e := url.Parse(loc); e == nil {
			path := strings.ToLower(u.Path)
			if strings.HasSuffix(strings.TrimSuffix(path, "/"), "/available-regions") || strings.HasSuffix(path, "/unsupported-country") {
				return observation{region: true, result: "地区限制页"}
			}
			if strings.Contains(path, "/sorry/") {
				return fail("需要网页验证")
			}
		}
	}
	if code == 400 || code == 403 || code == 451 {
		var obj struct {
			Message, Type string
			Code          json.RawMessage
			Error         json.RawMessage
		}
		if json.Unmarshal(b, &obj) == nil {
			var x struct {
				Code          json.RawMessage
				Type, Message string
			}
			_ = json.Unmarshal(obj.Error, &x)
			var value, top string
			_ = json.Unmarshal(obj.Code, &top)
			if json.Unmarshal(x.Code, &value) != nil {
				_ = json.Unmarshal(obj.Error, &value)
			}
			for _, marker := range []string{top, obj.Type, value, x.Type} {
				switch strings.ToLower(marker) {
				case "unsupported_country_region_territory", "region_not_supported", "unsupported_region", "location_not_supported":
					return observation{region: true, result: "明确地区拒绝"}
				}
			}
			for _, text := range []string{x.Message, obj.Message} {
				switch strings.ToLower(strings.TrimRight(strings.TrimSpace(text), ".")) {
				case "user location is not supported for the api use", "country, region, or territory not supported", "region not supported", "this service is not available in your country":
					return observation{region: true, result: "明确地区拒绝"}
				}
			}
		}
	}
	if code == 429 {
		return fail("请求过于频繁")
	}
	if code >= 500 {
		return fail(fmt.Sprintf("服务异常 %d", code))
	}
	switch s {
	case "Antigravity":
		// The expected authentication boundary only verifies transport, not the user's region.
		if index == 0 {
			var r struct{ Error struct{ Status string } }
			if code == 401 && json.Unmarshal(b, &r) == nil && r.Error.Status == "UNAUTHENTICATED" {
				return pass("API 可达")
			}
		} else {
			var r struct{ Error string }
			if code == 400 && json.Unmarshal(b, &r) == nil && r.Error == "invalid_token" {
				return pass("API 和 OAuth 可达，未登录")
			}
		}
	case "Gemini", "ChatGPT":
		if code == 200 && bytes.Contains(b, []byte(s)) && !bytes.Contains(b, []byte("<title>Just a moment")) {
			return pass("公开页面可达")
		}
	case "Figma":
		if code == 200 {
			if index == 0 && validIcon(b) {
				return pass("主站可达")
			}
			if index == 1 && validPNG(b) {
				return pass("主站与静态资源可达")
			}
			return fail("图片内容异常")
		}
	case "X":
		if code == 200 && ((index == 0 && bytes.Contains(b, []byte("User-agent:"))) || (index == 1 && (bytes.HasPrefix(b, []byte{0, 0, 1, 0}) || bytes.HasPrefix(b, []byte{137, 80, 78, 71, 13, 10, 26, 10})))) {
			return pass("X 与静态资源可达")
		}
	case "GitHub":
		if code == 200 && bytes.Contains(b, []byte("User-agent:")) && bytes.Contains(b, []byte("GitHub")) {
			return pass("公开站点可达")
		}
	case "Claude":
		var r struct{ Error struct{ Type string } }
		if code == 401 && json.Unmarshal(b, &r) == nil && r.Error.Type == "authentication_error" {
			return pass("API 可达，未登录")
		}
	case "HTTPS":
		if code == 204 {
			return pass("HTTPS 正常")
		}
	case "DNS":
		var r struct {
			Status *int
			Answer []struct {
				Type int
				Data string
			}
		}
		if code == 200 && json.Unmarshal(b, &r) == nil && r.Status != nil && *r.Status == 0 {
			for _, a := range r.Answer {
				if a.Type == 1 && net.ParseIP(a.Data).To4() != nil {
					return pass("公共 DNS 正常")
				}
			}
		}
	}
	return fail(fmt.Sprintf("响应异常 %d", code))
}

// Check image framing without decoding untrusted pixels on the router.
func validIcon(b []byte) bool {
	if validPNG(b) {
		return true
	}
	if len(b) < 22 || !bytes.HasPrefix(b, []byte{0, 0, 1, 0}) {
		return false
	}
	count := int(binary.LittleEndian.Uint16(b[4:]))
	offset := uint64(binary.LittleEndian.Uint32(b[18:]))
	size := uint64(binary.LittleEndian.Uint32(b[14:]))
	return count > 0 && offset >= uint64(6+16*count) && size >= 40 && offset+size <= uint64(len(b))
}
func validPNG(b []byte) bool {
	return len(b) >= 57 && bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")) && bytes.HasSuffix(b, []byte("\x00\x00\x00\x00IEND\xae\x42\x60\x82"))
}
