package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// No network access. Model the release feed and two redirects separately.
type releaseFixture struct {
	fault       string
	feed, asset atomic.Bool
}

func (f *releaseFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	const root = "https://github.com/stablyai/orca/releases/"
	const file = root + "download/v1.2.3/latest-mac.yml"
	const target = "https://release-assets.githubusercontent.com/github-production-release-asset/123/abc?x=y"
	res := &http.Response{Request: r, StatusCode: 200, Header: make(http.Header)}
	var body string
	switch r.URL.String() {
	case "https://github.com/stablyai/orca/releases.atom":
		f.feed.Store(true)
		res.Header.Set("Content-Type", "application/atom+xml")
		body = "<feed xmlns=\"http://www.w3.org/2005/Atom\"><entry><link rel=\"alternate\" href=\"" + root + "tag/v1.2.3\"/><title>v1.2.3</title><updated>2026-01-01T00:00:00Z</updated></entry></feed>"
		switch f.fault {
		case "truncated":
			body = strings.TrimSuffix(body, "</feed>")
		case "timeout":
			return nil, context.DeadlineExceeded
		case "html":
			body = "<html>Sign in</html>"
		}
	case root + "latest/download/latest-mac.yml":
		res.StatusCode = 302
		res.Header.Set("Location", file)
	case file:
		res.StatusCode = 302
		dest := target
		if f.fault == "redirect" {
			dest = "https://other.example.test/manifest"
		}
		res.Header.Set("Location", dest)
	case "https://other.example.test/manifest", target:
		f.asset.Store(true)
		res.Header.Set("Content-Type", "application/octet-stream")
		body = "version: 1.2.3\nfiles:\n  - url: abc.zip\n    sha512: abc\npath: abc.zip\nsha512: abc\n"
		if f.fault == "invalid" {
			body = "<html>Service unavailable</html>"
		}
	default:
		return nil, io.ErrUnexpectedEOF
	}
	res.Body = io.NopCloser(strings.NewReader(body))
	res.ContentLength = int64(len(body))
	return res, nil
}

func TestGitHubProbe(t *testing.T) {
	for _, fault := range []string{"", "truncated", "timeout", "html", "redirect", "invalid"} {
		t.Run("fixture-"+fault, func(t *testing.T) {
			tr := &releaseFixture{fault: fault}
			got := githubProbe(context.Background(), tr)
			if got.ok != (fault == "") || got.timeout != (fault == "timeout") {
				t.Fatalf("unexpected observation: %+v", got)
			}
			if fault == "" && (!tr.feed.Load() || !tr.asset.Load()) {
				t.Fatal("incomplete check")
			}
			if fault == "redirect" && tr.asset.Load() {
				t.Fatal("followed foreign redirect")
			}
		})
	}
}

func TestGitHubRecovery(t *testing.T) {
	fixture(t)
	now := time.Now().Unix()
	state.Checks["GitHub/M1"] = &Cell{Up: true, Phase: "online"}
	pins["GitHub/x"] = Pin{"M1", now + 3600}
	pins["ChatGPT/x"] = Pin{"M1", now + 3600}
	for i, phase := range []string{"retry", "offline", "recovering", "recovering", "online"} {
		tr := &releaseFixture{}
		if i < 2 {
			tr.fault = "invalid"
		}
		result := githubResult(state.Checks["GitHub/M1"], githubProbe(context.Background(), tr), now)
		observe("GitHub", "M1", result, now)
		c := state.Checks["GitHub/M1"]
		if c.Phase != phase || c.Up != (i == 0 || i == 4) || c.Next-now != []int64{30, 300, 300, 300, 180}[i] {
			t.Fatalf("step %d: %+v", i, c)
		}
		if _, held := pins["GitHub/x"]; held != (i == 0) || pins["ChatGPT/x"].Name != "M1" {
			t.Fatalf("step %d: incorrect session retention", i)
		}
		now = c.Next
	}
}

func TestGitHubFeedRecovery(t *testing.T) {
	nodes := setupPool(t)
	const service = "GitHub"
	state.Config.SelectedRoutes[service] = []string{nodes[0].Route, nodes[1].Route}
	state.Config.BackupRoutes[service] = []string{nodes[5].Route}
	for _, n := range []Node{nodes[0], nodes[1], nodes[5]} {
		state.Checks[service+"/"+n.Name] = &Cell{Up: true, Phase: "online"}
	}
	c, peer := state.Checks["GitHub/M1"], state.Checks["GitHub/M2"]
	now := time.Now().Unix()
	for i, want := range []bool{false, true, true, true, false} {
		tr := &releaseFixture{}
		if i < 2 {
			tr.fault = "truncated"
		}
		finish(task{full: true, node: nodes[0], service: service, generation: epoch, revision: c.revision}, githubProbe(context.Background(), tr), now)
		if !c.Up || c.FeedDegraded != want || feedDue(c, now) || !feedDue(c, c.FeedNext) {
			t.Fatalf("step %d: availability %v degraded %v next %d", i, c.Up, c.FeedDegraded, c.FeedNext-now)
		}
		pool := candidates(service, useBackup(service), nil)
		if want {
			if len(pool) != 1 || pool[0].Name != "M2" {
				t.Fatalf("step %d: expected M2 only", i)
			}
			peer.FeedDegraded = true
			if useBackup(service) || len(candidates(service, false, nil)) != 2 {
				t.Fatal("all feeds degraded should still allow both main routes")
			}
			peer.FeedDegraded = false
		} else if len(pool) != 2 {
			t.Fatalf("step %d: expected both main routes", i)
		}
		now = c.FeedNext
	}
}
