package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type Budget struct {
	Name              string
	Routes            []string
	LimitMiB, UsedMiB int64
	Day, Warn         int
	Protect           bool
}

const meterPath = "/etc/svcpool/usage.json"
const mib = int64(1 << 20)

type Usage struct {
	Name             string
	MiB, Percent     float64
	Reset            int64
	Blocked, Warning bool
}

func validBudgets(groups []Budget) bool {
	if len(groups) > 16 {
		return false
	}
	names, ids := map[string]bool{}, map[string]bool{}
	for _, b := range groups {
		if b.Name == "" || strings.TrimSpace(b.Name) != b.Name || !utf8.ValidString(b.Name) || utf8.RuneCountInString(b.Name) > 32 || strings.IndexFunc(b.Name, unicode.IsControl) >= 0 || names[b.Name] || len(b.Routes) == 0 || b.LimitMiB < 1 || b.LimitMiB > 100000000 || b.UsedMiB < 0 || b.UsedMiB > 100000000 || b.Day < 1 || b.Day > 28 || b.Warn < 1 || b.Warn > 100 {
			return false
		}
		names[b.Name] = true
		for _, id := range b.Routes {
			if ids[id] || !routeRE.MatchString(id) {
				return false
			}
			ids[id] = true
		}
	}
	return true
}

type baseline struct{ Used, Period int64 }
type ledger struct {
	Days                  map[int64]map[string]int64
	Initial               map[string]baseline
	Corrupt, Failed, Skew bool `json:"-"`
	dirty, urgent         bool
}

var meter ledger
var meterSave sync.Mutex

func (l *ledger) load(path string) {
	*l = ledger{Days: map[int64]map[string]int64{}, Initial: map[string]baseline{}}
	f, e := os.Open(path)
	if os.IsNotExist(e) {
		return
	}
	l.Corrupt = true
	if e != nil {
		return
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 4<<20))
	var v ledger
	if e != nil || len(raw) >= 4<<20 || json.Unmarshal(raw, &v) != nil || v.Days == nil || v.Initial == nil || len(v.Days) > 35 || len(v.Initial) > 16 {
		return
	}
	for _, routes := range v.Days {
		for r, n := range routes {
			if !routeRE.MatchString(r) || n < 0 || n > 1<<56 {
				return
			}
		}
	}
	*l = v
}
func (l *ledger) add(route string, bytes int64, now int64) {
	if bytes <= 0 || l.Days == nil || l.Corrupt || l.Skew {
		return
	}
	day := now / 86400
	if l.Days[day] == nil {
		l.Days[day] = map[string]int64{}
	}
	l.Days[day][route] += bytes
	l.dirty = true
}
func cycle(day int, now time.Time) (int64, int64) {
	t := now.UTC()
	start := time.Date(t.Year(), t.Month(), day, 0, 0, 0, 0, time.UTC)
	if start.After(t) {
		start = start.AddDate(0, -1, 0)
	}
	return start.Unix(), start.AddDate(0, 1, 0).Unix()
}
func (l *ledger) summary(groups []Budget, nodes []Node, now time.Time) ([]Usage, map[string]bool, map[string]float64) {
	var result []Usage
	blocked := map[string]bool{}
	totals := map[string]float64{}
	if l.Initial == nil {
		l.Initial = map[string]baseline{}
	}
	today := now.Unix() / 86400
	l.Skew = false
	for d := range l.Days {
		if d > today {
			l.Skew = true
		}
	}
	for _, v := range l.Initial {
		if v.Period > now.Unix() {
			l.Skew = true
		}
	}

	for day := range l.Days {
		if day < today-32 {
			delete(l.Days, day)
			l.dirty = true
		}
	}
	sum := func(route string, start int64) (v int64) {
		for d, r := range l.Days {
			if d >= start/86400 && d <= today {
				v += r[route]
			}
		}
		return
	}
	month, _ := cycle(1, now)
	for _, n := range nodes {
		totals[n.Name] = float64(sum(n.Route, month)) / float64(mib)
	}
	current := map[string]bool{}
	for _, b := range groups {
		start, end := cycle(b.Day, now)
		ids := slices.Clone(b.Routes)
		slices.Sort(ids)
		key := digest("budget", strings.Join(ids, ",")+"/"+strconv.Itoa(b.Day))
		current[key] = true
		initial, exists := l.Initial[key]
		if !l.Skew && (!exists || initial.Used != b.UsedMiB) {
			l.urgent = true
			initial = baseline{b.UsedMiB, start}
			l.Initial[key] = initial
			l.dirty = true
		}
		var used int64
		if initial.Period == start {
			used = b.UsedMiB * mib
		}
		for _, id := range ids {
			used += sum(id, start)
		}
		percent := 100 * float64(used) / float64(b.LimitMiB*mib)
		stop := b.Protect && (used >= b.LimitMiB*mib || l.Corrupt || l.Failed || l.Skew)
		if stop {
			for _, id := range ids {
				blocked[id] = true
			}
		}
		result = append(result, Usage{b.Name, float64(used) / float64(mib), percent, end, stop, percent >= float64(b.Warn)})
	}
	for key := range l.Initial {
		if !current[key] {
			delete(l.Initial, key)
			l.dirty = true
		}
	}
	return result, blocked, totals
}
func refreshUsage(now time.Time) {
	prev := state.Usage
	state.Usage, state.blockedRoutes, state.RouteMiB = meter.summary(state.Config.Budgets, state.Nodes, now)
	state.MeterError = meter.Corrupt || meter.Failed || meter.Skew
	for i, u := range state.Usage {
		if i < len(prev) && u.Name == prev[i].Name && u.Warning == prev[i].Warning && u.Blocked == prev[i].Blocked {
			continue
		}
		if u.Blocked {
			meter.urgent = true
			note("套餐已保护，暂停新连接 · " + u.Name)
		} else if u.Warning {
			note("套餐流量预警 · " + u.Name)
		}
	}
}
func saveMeter(path string) {
	meterSave.Lock()
	defer meterSave.Unlock()
	mu.Lock()
	if meter.Corrupt || meter.Skew || !meter.dirty {
		mu.Unlock()
		return
	}
	data, e := json.Marshal(meter)
	meter.dirty = false
	meter.urgent = false
	mu.Unlock()
	if e == nil {
		var f *os.File
		f, e = os.CreateTemp(filepath.Dir(path), ".usage-*")
		if e == nil {
			defer os.Remove(f.Name())
			_, e = f.Write(data)
			if e == nil {
				e = f.Sync()
			}
			if err := f.Close(); e == nil {
				e = err
			}
			if e == nil {
				e = os.Rename(f.Name(), path)
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	meter.Failed = e != nil
	if e != nil {
		meter.dirty = true
	}
}

// Keep zero-copy forwarding for routes without a budget. For metered
// connections publish partial usage while long downloads are still active.
type meterWriter struct {
	dst   io.Writer
	route string
}

func (w *meterWriter) Write(p []byte) (int, error) {
	n, e := w.dst.Write(p)
	mu.Lock()
	meter.add(w.route, int64(n), time.Now().Unix())
	mu.Unlock()
	return n, e
}
func relayBytes(dst io.Writer, src io.Reader, route string) (int64, error) {
	if route == "" {
		return io.Copy(dst, src)
	}
	w := meterWriter{dst: dst, route: route}

	return io.Copy(&w, src)
}
