package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const releaseRoot = "https://github.com/stablyai/orca/releases"

var releasePath = regexp.MustCompile("^/stablyai/orca/releases/download/[a-zA-Z0-9._-]+/latest-mac[.]yml$")
var releaseVersion = regexp.MustCompile("(?m)^version: [0-9]+[.][0-9]+[.][0-9]+")
var releaseFile = regexp.MustCompile("(?m)^ *- url: [^\\r\\n]+[.]zip\\r?$")

// Never follow arbitrary URLs from a feed, YAML, or redirect. No cookies,
// authorization or signed URLs are stored in the status or logs.
func releaseManifest(ctx context.Context, tr http.RoundTripper) observation {
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	target := releaseRoot + "/latest/download/latest-mac.yml"
	for step := 0; step < 3; step++ {
		req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
		if err != nil {
			return fail("发布地址无效")
		}
		res, err := tr.RoundTrip(req)
		if err != nil {
			return probeFailure("发布清单连接失败", err, ctx.Err() != nil)
		}
		if res.StatusCode == 200 {
			defer res.Body.Close()
			if req.URL.Host != "release-assets.githubusercontent.com" {
				return fail("发布清单未到达下载站")
			}
			b, err := io.ReadAll(io.LimitReader(res.Body, 65537))
			if err != nil {
				return probeFailure("发布清单中断", err, ctx.Err() != nil)
			}
			if len(b) > 65536 || !releaseVersion.Match(b) || !releaseFile.Match(b) || !bytes.Contains(b, []byte("sha512: ")) {
				return fail("发布清单格式异常")
			}
			return pass("发布清单与下载站正常")
		}
		res.Body.Close()
		u, err := res.Location()
		if (res.StatusCode != 301 && res.StatusCode != 302 && res.StatusCode != 303 && res.StatusCode != 307 && res.StatusCode != 308) || err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" ||
			!(step == 0 && u.Host == "github.com" && releasePath.MatchString(u.Path) || u.Host == "release-assets.githubusercontent.com" && strings.HasPrefix(u.Path, "/github-production-release-asset/")) {
			return fail("发布包重定向或响应异常")
		}
		target = u.String()
	}
	return fail("发布包重定向次数异常")
}

func releaseFeed(ctx context.Context, tr http.RoundTripper) observation {
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	req, _ := http.NewRequestWithContext(ctx, "GET", releaseRoot+".atom", nil)
	res, err := tr.RoundTrip(req)
	if err != nil {
		return probeFailure("订阅连接失败", err, ctx.Err() != nil)
	}
	defer res.Body.Close()
	const limit = 4 << 20
	if res.StatusCode != 200 || res.ContentLength > limit {
		return fail("订阅响应异常或超限")
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return probeFailure("订阅下载中断", err, ctx.Err() != nil)
	}
	if len(b) > limit || !bytes.HasSuffix(bytes.TrimSpace(b), []byte("</feed>")) {
		return fail("订阅不完整")
	}
	var feed struct {
		XMLName xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
		Links   []struct {
			Href string `xml:"href,attr"`
		} `xml:"entry>link"`
	}
	if xml.Unmarshal(b, &feed) == nil {
		for _, l := range feed.Links {
			if strings.HasPrefix(l.Href, releaseRoot+"/tag/") {
				return pass("订阅完整")
			}
		}
	}
	return fail("订阅内容无效")
}

// A failed feed does not imply the stable-release fallback has failed.
func githubProbe(ctx context.Context, tr http.RoundTripper) observation {
	a := releaseManifest(ctx, tr)
	if !a.ok {
		return a
	}
	f := releaseFeed(ctx, tr)
	f.feedChecked = true
	if f.ok {
		f.result = "发布清单、下载站及订阅正常"
	}
	return f
}

func feedDue(c *Cell, now int64) bool {
	return c == nil || c.FeedNext <= now || c.FeedNext > now+3600
}

func githubResult(c *Cell, r observation, now int64) observation {
	if r.feedChecked {
		if !r.ok {
			c.FeedOK = 0
			c.FeedFail++
			c.FeedNext = now + 30
			if c.FeedFail >= 2 || c.FeedDegraded {
				c.FeedDegraded = true
				c.FeedNext = now + 1800
			}
			c.FeedNote = r.result
			if r.timeout {
				c.FeedNote = "订阅超时"
			}
			r.ok = true
		} else {
			c.FeedNote = ""
			c.FeedFail = 0
			c.FeedOK++
			if c.FeedOK >= 3 {
				c.FeedDegraded = false
			}
			c.FeedNext = now + 3600
			if c.FeedDegraded {
				c.FeedNext = now + 300
				c.FeedNote = "订阅恢复检测中"
			}
		}
	}
	if r.ok && c.FeedNote != "" {
		r.result = "清单正常 · " + c.FeedNote
		if c.FeedDegraded {
			r.result += "（降级）"
		}
	}
	return r
}
