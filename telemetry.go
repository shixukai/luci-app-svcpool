package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const telemetryPath = "/etc/svcpool/telemetry.json"
const maxTelemetryBytes = 24 << 20

type telemetryStats struct {
	Probes    int64            `json:",omitempty"`
	Passed    int64            `json:",omitempty"`
	Timeouts  int64            `json:",omitempty"`
	TLSms     int64            `json:",omitempty"`
	TLSCount  int64            `json:",omitempty"`
	Dials     int64            `json:",omitempty"`
	Connected int64            `json:",omitempty"`
	Samples   int64            `json:",omitempty"`
	Available int64            `json:",omitempty"`
	Reasons   map[string]int64 `json:",omitempty"`
}
type interfaceDelta struct{ RxDrops, TxDrops, RxErrors, TxErrors uint64 }
type telemetryWindow struct {
	Services, Nodes map[string]telemetryStats
	Interfaces      map[string]interfaceDelta
}
type telemetryPoint struct {
	At int64
	telemetryStats
}
type telemetryChange struct {
	At                        int64
	Service, From, To, Reason string
}
type Telemetry struct {
	Insights     []string
	Since, Saved int64
	Error        string
	Dropped      uint64
	Windows      map[string]telemetryWindow
	Trend        []telemetryPoint
	Changes      []telemetryChange
}
type telemetryHistory struct {
	readOnly     bool
	Since, Saved int64
	Hours        map[int64]telemetryWindow
	Changes      []telemetryChange
}
type telemetryEvent struct {
	service, route string
	stats          telemetryStats
	change         *telemetryChange
	sample         map[string]bool
	names          map[string]string
}
type telemetryWorker struct {
	queue      chan telemetryEvent
	snapshot   atomic.Pointer[Telemetry]
	dropped    atomic.Uint64
	stop, done chan struct{}
}

var liveTelemetry atomic.Pointer[telemetryWorker]

func startTelemetry() {
	w := &telemetryWorker{queue: make(chan telemetryEvent, 4096), stop: make(chan struct{}), done: make(chan struct{})}
	if liveTelemetry.CompareAndSwap(nil, w) {
		go w.run(telemetryPath)
	}
}
func stopTelemetry() {
	if w := liveTelemetry.Swap(nil); w != nil {
		close(w.stop)
		<-w.done
	}
}
func (w *telemetryWorker) push(e telemetryEvent) {
	select {
	case w.queue <- e:
	default:
		w.dropped.Add(1)
	}
}

// Called with mu held. Only copy small, immutable inputs and return the
// last published view. The worker never acquires mu or touches state.
func telemetrySnapshot() *Telemetry {
	w := liveTelemetry.Load()
	if w == nil {
		return nil
	}
	e := telemetryEvent{sample: map[string]bool{}, names: map[string]string{}}
	for s, choices := range state.Eligible {
		e.sample[s] = len(choices) > 0 && state.Error == ""
	}
	for _, n := range state.Nodes {
		e.names[n.Route] = n.Name
	}
	w.push(e)
	return w.snapshot.Load()
}
func telemetryDial(service, route string, ok bool) {
	if w := liveTelemetry.Load(); w != nil {
		d := telemetryStats{Dials: 1}
		if ok {
			d.Connected = 1
		}
		w.push(telemetryEvent{service: service, route: route, stats: d})
	}
}
func telemetryReason(s string) string {
	switch s {
	case "network", "region", "service", "proxy", "dns", "health", "policy", "backup", "restore", "expired":
		return s
	}
	return "unknown"
}
func telemetrySwitch(service, from, to, reason string) {
	if w := liveTelemetry.Load(); w != nil && from != to && nameRE.MatchString(service) && (from == "" || nodeName.MatchString(from)) && (to == "" || nodeName.MatchString(to)) {
		w.push(telemetryEvent{change: &telemetryChange{time.Now().Unix(), service, from, to, telemetryReason(reason)}})
	}
}
func telemetryProbe(s string, n Node, r observation) {
	if w := liveTelemetry.Load(); w != nil {
		d := telemetryStats{Probes: 1, TLSms: r.tlsMS, TLSCount: r.tlsCount}
		if r.ok {
			d.Passed = 1
		} else {
			reason := r.reason
			switch {
			case r.region:
				reason = "region"
			case reason != "":
			case s == "DNS":
				reason = "dns"
			default:
				reason = "service"
			}
			d.Reasons = map[string]int64{telemetryReason(reason): 1}
			if r.timeout {
				d.Timeouts = 1
			}
		}
		w.push(telemetryEvent{service: s, route: n.Route, stats: d})
	}
}
func (d *telemetryStats) add(s telemetryStats) {
	d.Probes += s.Probes
	d.Passed += s.Passed
	d.Timeouts += s.Timeouts
	d.TLSms += s.TLSms
	d.TLSCount += s.TLSCount
	d.Dials += s.Dials
	d.Connected += s.Connected
	d.Samples += s.Samples
	d.Available += s.Available
	if len(s.Reasons) > 0 && d.Reasons == nil {
		d.Reasons = map[string]int64{}
	}
	for k, n := range s.Reasons {
		d.Reasons[k] += n
	}
}
func countInto(m map[string]telemetryStats, k string, s telemetryStats) {
	a, ok := m[k]
	if k == "" || (!ok && len(m) >= 128) {
		return
	}
	a.add(s)
	m[k] = a
}
func newWindow() telemetryWindow {
	return telemetryWindow{map[string]telemetryStats{}, map[string]telemetryStats{}, map[string]interfaceDelta{}}
}
func hourStart(t int64) int64 { return t / 3600 * 3600 }
func (h *telemetryHistory) hour(now int64) telemetryWindow {
	at := hourStart(now)
	if b, ok := h.Hours[at]; ok {
		return b
	}
	if h.Hours == nil {
		h.Hours = map[int64]telemetryWindow{}
	}
	for k := range h.Hours {
		if k <= at-720*3600 || k > at {
			delete(h.Hours, k)
		}
	}
	b := newWindow()
	h.Hours[at] = b
	return b
}
func (h *telemetryHistory) record(now int64, e telemetryEvent) {
	if e.change != nil {
		h.Changes = append([]telemetryChange{*e.change}, h.Changes...)
		if len(h.Changes) > 64 {
			h.Changes = h.Changes[:64]
		}
		return
	}
	b := h.hour(now)
	if e.sample != nil {
		for s, ok := range e.sample {
			d := telemetryStats{Samples: 1}
			if ok {
				d.Available = 1
			}
			countInto(b.Services, s, d)
		}
		return
	}
	if nameRE.MatchString(e.service) {
		countInto(b.Services, e.service, e.stats)
	}
	if routeRE.MatchString(e.route) {
		countInto(b.Nodes, e.route, e.stats)
	}
}
func sumNIC(a, b interfaceDelta) interfaceDelta {
	return interfaceDelta{a.RxDrops + b.RxDrops, a.TxDrops + b.TxDrops, a.RxErrors + b.RxErrors, a.TxErrors + b.TxErrors}
}
func diffCounter(v, old uint64) uint64 {
	if v < old {
		return 0
	}
	return v - old
}
func nicDelta(v, old interfaceDelta) interfaceDelta {
	return interfaceDelta{diffCounter(v.RxDrops, old.RxDrops), diffCounter(v.TxDrops, old.TxDrops), diffCounter(v.RxErrors, old.RxErrors), diffCounter(v.TxErrors, old.TxErrors)}
}
func readNIC(root string) map[string]interfaceDelta {
	out := map[string]interfaceDelta{}
	paths, _ := filepath.Glob(filepath.Join(root, "eth[0-9]*"))
	for _, p := range paths {
		n := filepath.Base(p)
		if strings.Trim(n[3:], "0123456789") != "" || len(out) >= 64 {
			continue
		}
		var v interfaceDelta
		valid := true
		for k, target := range map[string]*uint64{"rx_dropped": &v.RxDrops, "tx_dropped": &v.TxDrops, "rx_errors": &v.RxErrors, "tx_errors": &v.TxErrors} {
			data, err := os.ReadFile(filepath.Join(p, "statistics", k))
			if err != nil {
				valid = false
				break
			}
			x, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
			if err != nil {
				valid = false
				break
			}
			*target = x
		}
		if valid {
			out[n] = v
		}
	}
	return out
}

// Hour-aligned rolling windows, current partial hour included. Missing
// collector time contributes no samples; never invent outage or uptime.
func (h *telemetryHistory) view(now int64, names map[string]string) *Telemetry {
	t := &Telemetry{Since: h.Since, Saved: h.Saved, Windows: map[string]telemetryWindow{}, Changes: append([]telemetryChange{}, h.Changes...)}
	for label, hours := range map[string]int{"24h": 24, "7d": 168, "30d": 720} {
		out := newWindow()
		for i := hours - 1; i >= 0; i-- {
			at := hourStart(now) - int64(i)*3600
			b := h.Hours[at]
			pt := telemetryPoint{At: at}
			for k, v := range b.Services {
				countInto(out.Services, k, v)
				if hours == 24 {
					pt.add(v)
				}
			}
			for route, v := range b.Nodes {
				countInto(out.Nodes, names[route], v)
			}
			for k, v := range b.Interfaces {
				out.Interfaces[k] = sumNIC(out.Interfaces[k], v)
			}
			if hours == 24 {
				t.Trend = append(t.Trend, pt)
			}
		}
		t.Windows[label] = out
	}
	t.Insights = diagnoseQuality(h, now, names)
	return t
}

const clockWait = "系统时间早于历史统计，等待校时"

func loadTelemetry(path string, now int64) (telemetryHistory, string) {
	empty := telemetryHistory{Since: now}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return empty, ""
	}
	empty.readOnly = true
	problem := "历史统计读取失败，已保护原文件"
	if err != nil {
		return empty, problem
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxTelemetryBytes+1))
	var h telemetryHistory
	if err != nil || len(data) > maxTelemetryBytes || json.Unmarshal(data, &h) != nil || len(h.Hours) > 720 || len(h.Changes) > 64 || h.Since <= 0 || h.Saved < h.Since {
		return empty, problem
	}
	if h.Saved > now {
		return empty, clockWait
	}
	for at, b := range h.Hours {
		if at > hourStart(now) {
			return empty, problem
		}
		if at <= hourStart(now)-720*3600 {
			delete(h.Hours, at)
			continue
		}
		if at%3600 != 0 || b.Services == nil || b.Nodes == nil || b.Interfaces == nil || len(b.Services) > 128 || len(b.Nodes) > 128 || len(b.Interfaces) > 64 {
			return empty, problem
		}
	}
	return h, ""
}
func (h *telemetryHistory) save(path string, now int64) error {
	if h.readOnly || now < h.Saved || now < h.Since || len(h.Hours) > 720 || len(h.Changes) > 64 {
		return errors.New("telemetry write disabled")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".telemetry-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	disk := *h
	disk.Saved = now
	err = json.NewEncoder(f).Encode(&disk)
	if err == nil {
		if info, e := f.Stat(); e != nil {
			err = e
		} else if info.Size() > maxTelemetryBytes {
			err = errors.New("telemetry capacity")
		}
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err == nil {
		h.Saved = now
	}
	return err
}
func (w *telemetryWorker) run(path string) {
	defer close(w.done)
	h, problem := loadTelemetry(path, time.Now().Unix())
	var names map[string]string
	var prev map[string]interfaceDelta
	var sampled int64
	lastRead := time.Now()
	consume := func(e telemetryEvent) {
		now := time.Now().Unix()
		if h.readOnly || now < h.Saved || now < h.Since || now < sampled {
			if e.sample == nil {
				w.dropped.Add(1)
				return
			}
			wait := problem
			if !h.readOnly {
				wait = clockWait
			}
			if h.readOnly && (time.Since(lastRead) >= 15*time.Minute || wait == clockWait && time.Since(lastRead) >= 30*time.Second) {
				lastRead = time.Now()
				h, problem = loadTelemetry(path, now)
				wait = problem
			}
			if wait != "" {
				w.snapshot.Store(&Telemetry{Error: wait, Dropped: w.dropped.Load()})
				return
			}
		}
		if e.sample != nil {
			names = e.names
			if sampled != 0 && now >= sampled && now-sampled < 30 {
				return
			}
			sampled = now
			nic := readNIC("/sys/class/net")
			b := h.hour(now)
			for k, v := range nic {
				if old, ok := prev[k]; ok {
					b.Interfaces[k] = sumNIC(b.Interfaces[k], nicDelta(v, old))
				}
			}
			prev = nic
		}
		h.record(now, e)
		if e.sample != nil {
			t := h.view(now, names)
			t.Error = problem
			t.Dropped = w.dropped.Load()
			w.snapshot.Store(t)
		}
	}
	save := func() {
		if h.readOnly || time.Now().Unix() < sampled {
			return
		}
		if h.save(path, time.Now().Unix()) != nil {
			problem = "历史统计保存失败"
		} else {
			problem = ""
		}
	}
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case e := <-w.queue:
			consume(e)
		case <-ticker.C:
			save()
		case <-w.stop:
			for {
				select {
				case e := <-w.queue:
					consume(e)
				default:
					save()
					return
				}
			}
		}
	}
}
