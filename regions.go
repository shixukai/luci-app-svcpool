package main

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sync"
	"time"
)

const (
	regionService      = "Antigravity"
	availabilityURL    = "https://antigravity.google/docs/faq/"
	countryURL         = "https://policies.google.com/terms?hl=en"
	regionMinInterval  = 900
	regionUnknownDelay = 120
)

// Public region hints are independent of the transport/anonymous API checks.
// A veto cannot grant permission to use a metered fallback.
type Region struct {
	Country, Status string
	Good, Bad       int
	At, Next        int64
}

func (r *Region) excluded() bool {
	return r != nil && (r.Status == "blocked" || r.Status == "recovering")
}

func regionServiceLinked(c Config, s string) bool {
	g := c.Affinity[regionService]
	return len(c.Domains[regionService]) != 0 && (s == regionService || g != "" && c.Affinity[s] == g)
}

func regionSelected(c Config, n Node) bool {
	if n.Backup {
		return false
	}
	for s := range c.Domains {
		if regionServiceLinked(c, s) && !paused(c, s, n) {
			return true
		}
	}
	return false
}

func regionVeto(s string, n Node) bool {
	return !n.Backup && state.Regions[n.Name].excluded() && regionServiceLinked(state.Config, s)
}

func clearRegionPins(n Node) {
	for s := range state.Config.Domains {
		if regionVeto(s, n) {
			dropRoute(s, n.Name)
			if c := state.Checks[s+"/"+n.Name]; c != nil {
				c.Score = 0
			}
		}
	}
}

func reconcileRegions() {
	for _, n := range state.Nodes {
		if !regionSelected(state.Config, n) {
			delete(state.Regions, n.Name)
			continue
		}
		clearRegionPins(n)
	}
}

func remapRegions(remap map[string]string) {
	state.regionEpoch++
	next := make(map[string]*Region)
	for old, name := range remap {
		if r := state.Regions[old]; r != nil {
			next[name] = r
		}
	}
	state.Regions = next
}

// The HA status TTL is intentionally short. A region veto is separate and
// follows a unique primary across port, weight and slot changes. Never use a
// restored hint as a health check or trust a stale, partial recovery.
func restoreRegions(prev State, now int64) {
	if prev.Last <= 0 || prev.Last > now || now-prev.Last >= 86400 || len(prev.Regions) == 0 {
		return
	}
	sources := map[string]*Region{}
	counts := map[string]int{}
	for _, n := range prev.Nodes {
		if !n.Backup {
			counts[n.Route]++
			sources[n.Route] = prev.Regions[n.Name]
		}
	}
	for _, n := range state.Nodes {
		if !n.Backup {
			counts[n.Route]++
		}
	}
	for _, n := range state.Nodes {
		r := sources[n.Route]
		if counts[n.Route] != 2 || !routeRE.MatchString(n.Route) || r == nil || !regionSelected(state.Config, n) ||
			r.At <= 0 || r.At > now || r.Next < r.At || r.Next > r.At+3600 {
			continue
		}
		copy := *r
		if r.Next <= now || now-prev.Last > 30 {
			if !r.excluded() {
				continue
			}
			copy = Region{Status: "blocked", At: now, Next: now}
		}
		if state.Regions == nil {
			state.Regions = map[string]*Region{}
		}
		state.Regions[n.Name] = &copy
	}
}

func (r *Region) record(country string, list map[string]bool, now int64, interval int) {
	blocked := r.excluded()
	r.At = now
	switch {
	case country == "" || len(list) == 0:
		r.Good, r.Bad = 0, 0
		r.Country = ""
		if blocked {
			r.Status = "blocked"
			r.Next = now + recoveryDelay
		} else {
			r.Status = "unknown"
			r.Next = now + regionUnknownDelay
		}
	case !list[regionKey(country)]:
		r.Country = country
		r.Good, r.Bad = 0, min(r.Bad+1, 2)
		if blocked || r.Bad >= 2 {
			r.Status, r.Next = "blocked", now+recoveryDelay
		} else {
			r.Status, r.Next = "retry", now+retryDelay
		}
	default:
		r.Country = country
		r.Bad, r.Good = 0, min(r.Good+1, recoverySuccesses)
		if blocked && r.Good < recoverySuccesses {
			r.Status, r.Next = "recovering", now+recoveryDelay
		} else {
			r.Status, r.Next = "ok", now+int64(max(regionMinInterval, interval))
		}
	}
}

func regionGeneration(n Node) uint64 {
	return state.regionEpoch + state.regionChanges[n.Name]
}

// Called under mu. Discard delayed results after topology, role, HA or
// configuration changes, including when a port has been recycled.
func regionReady(n Node, generation uint64, now int64) bool {
	if state.stopping || state.Error != "" || generation != regionGeneration(n) || !freshAt(now) ||
		state.HAStatus[n.Name] != "UP" || !regionSelected(state.Config, n) {
		return false
	}
	for _, installed := range state.Nodes {
		if installed == n {
			return true
		}
	}
	return false
}

func finishRegion(n Node, generation uint64, country string, list map[string]bool, now int64) {
	if !regionReady(n, generation, now) {
		return
	}
	if state.Regions == nil {
		state.Regions = map[string]*Region{}
	}
	r := state.Regions[n.Name]
	if r == nil {
		r = &Region{}
		state.Regions[n.Name] = r
	}
	if r.Next > now {
		return
	}
	prev, before := r.Status, r.Country
	r.record(country, list, now, state.Config.Interval)
	if r.excluded() {
		clearRegionPins(n)
	}
	if r.Status != prev || r.Country != before {
		phase := map[string]string{"ok": "地区在支持名单内", "unknown": "地区未知", "retry": "地区待复检", "blocked": "暂停分配", "recovering": "恢复检测"}
		note(fmt.Sprintf("%s/%s Google 匿名检测 %s %s", regionService, n.Name, r.Country, phase[r.Status]))
	}
}

// Fixed URLs only, fresh connection through this node's loopback SOCKS.
// No cookies, redirects, logged-in tokens, system proxy, or direct fallback.
func regionPage(n Node, target string) []byte {
	if n.Backup || (target != countryURL && target != availabilityURL) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept-Language", "en-US,en;q=0.8")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; svcpool)")
	tr := probeTransport(n)
	defer tr.CloseIdleConnections()
	res, err := tr.RoundTrip(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	typ, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || err != nil || typ != "text/html" {
		return nil
	}
	const limit = 2 << 20
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(b) > limit {
		return nil
	}
	return b
}

type regionIndex struct {
	countries      map[string]bool
	updated, retry int64
}

func canSample(n Node, gen uint64) bool {
	mu.Lock()
	defer mu.Unlock()
	return regionReady(n, gen, time.Now().Unix())
}

// Share a bounded last-good directory. A broken or partial page is never an
// empty deny list. Refresh it through a selected primary, not the default pool.
func (idx *regionIndex) directory(nodes []Node, generations map[string]uint64, now int64, get func(Node, string) []byte) map[string]bool {
	const day = 86400
	if now < idx.updated || now-idx.updated >= 2*day {
		idx.countries = nil
	}
	if now >= idx.retry && (idx.countries == nil || now-idx.updated >= day) {
		idx.retry = now + regionUnknownDelay
		for _, n := range nodes {
			gen := generations[n.Name]
			if !canSample(n, gen) {
				continue
			}
			if list := parseAGAvailability(get(n, availabilityURL)); len(list) > 0 && canSample(n, gen) {
				idx.countries, idx.updated = list, now
				break
			}
		}
	}
	return idx.countries
}

func (idx *regionIndex) poll(get func(Node, string) []byte) {
	mu.Lock()
	now := time.Now().Unix()
	generations := map[string]uint64{}
	var due, selected []Node
	for _, n := range state.Nodes {
		gen := regionGeneration(n)
		if !regionReady(n, gen, now) {
			continue
		}
		generations[n.Name] = gen
		selected = append(selected, n)
		if r := state.Regions[n.Name]; r == nil || r.Next <= now {
			due = append(due, n)
		}
	}
	mu.Unlock()
	if len(due) == 0 {
		return
	}
	list := idx.directory(selected, generations, now, get)
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, n := range due {
		gen := generations[n.Name]
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			if !canSample(n, gen) {
				return
			}
			country := ""
			if len(list) > 0 {
				country = parseGoogleCountry(get(n, countryURL))
			}
			mu.Lock()
			finishRegion(n, gen, country, list, time.Now().Unix())
			mu.Unlock()
		}()
	}
	wg.Wait()
}

func regionLoop() {
	var idx regionIndex
	for {
		idx.poll(regionPage)
		time.Sleep(2 * time.Second)
	}
}
