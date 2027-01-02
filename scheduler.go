package main

import (
	"fmt"
	"time"
)

const (
	retryDelay        int64 = 30
	recoveryDelay     int64 = 300
	recoverySuccesses       = 3
)

func intervalFor(c *Cell, normal int) int64 {
	switch c.Phase {
	case "online":
		return int64(normal)
	case "offline", "region", "recovering":
		return recoveryDelay
	default:
		return retryDelay
	}
}

func observe(s, n string, r observation, now int64) {
	k := s + "/" + n
	c := state.Checks[k]
	if c == nil {
		c = &Cell{Phase: "warmup"}
		state.Checks[k] = c
	}
	c.FigmaProbe = s == "Figma"
	c.revision++
	prev, wasUp := c.Phase, c.Up
	c.At, c.Result = now, r.result
	if !r.ok {
		c.OK = 0
		c.Fail++
		switch {
		case r.region:
			c.Phase = "region"
			c.Up = false
		case c.Fail >= 2 || prev == "offline" || prev == "recovering" || prev == "region":
			c.Phase = "offline"
			c.Up = false
		default:
			c.Phase = "retry"
		}
	} else {
		c.OK++
		c.Fail = 0
		switch {
		case c.Up:
			c.Phase = "online"
		case prev == "offline" || prev == "region" || prev == "recovering":
			c.Phase = "recovering"
			if c.OK >= recoverySuccesses {
				c.Phase = "online"
				c.Up = true
			}
		case c.OK >= 2:
			c.Phase = "online"
			c.Up = true
		default:
			c.Phase = "warmup"
		}
	}
	c.Next = now + intervalFor(c, state.Config.Interval)
	if c.Up != wasUp {
		c.Score = 0
	}
	if !c.Up && (wasUp || c.Phase == "region" || c.Phase == "offline") {
		dropRoute(s, n)
	}
	if c.Phase != prev {
		phase := map[string]string{"online": "探测通过", "retry": "等待复检", "offline": "已剔除", "region": "地区限制，已剔除", "recovering": "恢复检测", "warmup": "首次通过，待确认"}[c.Phase]
		note(fmt.Sprintf("%s %s · %s", k, phase, c.Result))
	}
}

// A burst of failures on the same client connection must not count as separate checks.
func tunnelFailure(s, n string, c *Cell) {
	if c.Up && c.Fail == 0 {
		observe(s, n, fail("代理连接失败"), time.Now().Unix())
	}
}

var wake = make(chan bool, 1)
var services = []string{"Antigravity", "Gemini", "ChatGPT", "Claude", "GitHub", "DNS", "HTTPS", "X", "Figma"}

func allServices() []string {
	a := append([]string{}, services...)
	for s := range state.Config.Domains {
		if urls[s] == nil {
			a = append(a, s)
		}
	}
	return a
}

type task struct {
	full       bool
	service    string
	node       Node
	generation int
	revision   uint64
}

// Called under mu. Avoid duplicate tests and keep a slow route from blocking other checks.
func due(now int64, force bool, busy map[string]task) []task {
	var work []task
	for _, n := range state.Nodes {
		if !baseReady(n) {
			continue
		}
		count := 0
		for _, w := range busy {
			if w.node.Name == n.Name {
				count++
			}
		}
		for _, s := range services {
			if !probeEnabled(state.Config, s, n) {
				continue
			}
			k := s + "/" + n.Name
			if _, ok := busy[k]; ok {
				continue
			}
			c := state.Checks[k]
			full := s == "GitHub" && !n.Backup && !state.blockedRoutes[n.Route] && !paused(state.Config, s, n) && feedDue(c, now)
			if c != nil {
				if force && c.Phase == "online" && c.Next > now {
					c.Next = max(c.At+15, now)
				}
				feedReady := full && c.Phase == "online" && c.FeedNext > 0
				if !feedReady && c.Next > now && now >= c.At {
					continue
				}
			}
			if count >= 2 || len(busy) >= 10 {
				continue
			}
			w := task{service: s, node: n, generation: epoch}
			w.full = full
			if c != nil {
				w.revision = c.revision
			}
			busy[k] = w
			work = append(work, w)
			count++
		}
	}
	return work
}

func check() {
	busy := map[string]task{}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	force := false
	for {
		mu.Lock()
		work := due(time.Now().Unix(), force, busy)
		mu.Unlock()
		for _, w := range work {
			go func(w task) {
				result := probe(w.service, w.node, w.full)
				mu.Lock()
				defer mu.Unlock()
				delete(busy, w.service+"/"+w.node.Name)
				finish(w, result, time.Now().Unix())
			}(w)
		}
		force = false
		select {
		case <-wake:
			force = true
		case <-tick.C:
		}
	}
}

// Keep the retry deadline when a tunnel failure arrived during this same probe.
func finish(w task, r observation, now int64) {
	if epoch != w.generation || !baseReady(w.node) || !probeEnabled(state.Config, w.service, w.node) {
		return
	}
	c := state.Checks[w.service+"/"+w.node.Name]
	if c != nil && c.revision != w.revision && !r.region {
		return
	}
	telemetryProbe(w.service, w.node, r)
	if w.service == "GitHub" {
		if c == nil {
			c = &Cell{Phase: "warmup"}
			state.Checks[w.service+"/"+w.node.Name] = c
		}
		previous := c.FeedDegraded
		r = githubResult(c, r, now)
		if previous != c.FeedDegraded {
			k := w.service + "/" + w.node.Name
			c.Score = 0
			if c.FeedDegraded {
				note(k + " · 订阅降级，优先其他可用主节点")
			} else {
				note(k + " · 订阅恢复，重新按权重分配")
			}
		}
	}
	observe(w.service, w.node.Name, r, now)
	if w.service == "HTTPS" {
		syncCustom()
	}
}

// Don't let paused routes signal availability while eligible nodes are still warming up.
// Once all eligible routes have failed, keep enforcing the no-backup policy.
func readyForTraffic() bool {
	// Explicit selection must never bypass all policies during a single rule warmup.
	if state.Config.SelectedRoutes != nil {
		return state.Error == "" && len(state.Nodes) > 0
	}
	if state.Error != "" || len(state.Nodes) == 0 {
		return false
	}
	for s := range state.Config.Domains {
		waiting := false
		for _, n := range state.Nodes {
			if paused(state.Config, s, n) {
				continue
			}
			c := state.Checks[s+"/"+n.Name]
			if c != nil && c.Up {
				waiting = false
				break
			}
			if c == nil || (c.Phase != "offline" && c.Phase != "region" && c.Phase != "recovering") {
				waiting = true
			}
		}
		if waiting {
			return false
		}
	}
	return true
}
