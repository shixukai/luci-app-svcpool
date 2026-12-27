package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"syscall"
	"time"
)

const versionLimit = 10
const versionTimeout = 60

var versionID = regexp.MustCompile("^[0-9]{19}$")

type versionStore struct {
	file, status, topology string
}
type versionRequest struct{ Base, Layout, ID, Config string }
type versionPending struct {
	ID, Target, Original string
	At                   int64
}
type versionChange struct {
	Field   string `json:"field"`
	Before  any    `json:"before"`
	After   any    `json:"after"`
	Changed int    `json:"changed"`
}
type versionSummary struct {
	ID      string          `json:"id"`
	At      int64           `json:"at"`
	Changes []versionChange `json:"changes"`
}
type versionReport struct {
	Versions []versionSummary `json:"versions"`
	Pending  bool             `json:"pending"`
	Rollback string           `json:"rollback"`
}

// Report counts only. Even map keys can identify a private service.
func versionDiff(a, b Config) []versionChange {
	changes := []versionChange{}
	add := func(name string, x, y any) {
		if reflect.DeepEqual(x, y) {
			return
		}
		l, r := reflect.ValueOf(x), reflect.ValueOf(y)
		n := 0
		switch l.Kind() {
		case reflect.Map:
			for _, k := range l.MapKeys() {
				v := r.MapIndex(k)
				if !v.IsValid() || !reflect.DeepEqual(l.MapIndex(k).Interface(), v.Interface()) {
					n++
				}
			}
			for _, k := range r.MapKeys() {
				if !l.MapIndex(k).IsValid() {
					n++
				}
			}
			if n == 0 {
				return
			}
			x, y = l.Len(), r.Len()
		case reflect.Slice:
			for i := 0; i < max(l.Len(), r.Len()); i++ {
				if i >= l.Len() || i >= r.Len() || !reflect.DeepEqual(l.Index(i).Interface(), r.Index(i).Interface()) {
					n++
				}
			}
			if n == 0 {
				return
			}
			x, y = l.Len(), r.Len()
		}
		changes = append(changes, versionChange{name, x, y, n})
	}
	add("服务域名", a.Domains, b.Domains)
	add("主节点选择", a.SelectedRoutes, b.SelectedRoutes)
	add("备用节点选择", a.BackupRoutes, b.BackupRoutes)
	add("排除节点", a.Exclude, b.Exclude)
	add("暂停线路", a.PausedRoutes, b.PausedRoutes)
	add("会话组", a.Affinity, b.Affinity)
	add("触发域名", a.Triggers, b.Triggers)
	add("辅助域名", a.Related, b.Related)
	add("直连关联", a.DirectLinks, b.DirectLinks)
	add("预算", a.Budgets, b.Budgets)
	add("会话空闲时间（分钟）", a.Minutes, b.Minutes)
	add("检测间隔（秒）", a.Interval, b.Interval)
	add("关联时长（秒）", linkTTL(a), linkTTL(b))
	add("禁止普通代理使用备用", a.ProtectDefault, b.ProtectDefault)
	return changes
}

func (s versionStore) path(name string) string {
	return filepath.Join(filepath.Dir(s.file), "versions", name)
}
func (s versionStore) lock() (*os.File, error) {
	if err := os.MkdirAll(s.path(""), 0700); err != nil {
		return nil, err
	}
	d, err := os.Open(s.path(""))
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(d.Fd()), syscall.LOCK_EX); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func versionWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".version-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func versionHash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func (s versionStore) ids() ([]string, error) {
	entries, err := os.ReadDir(s.path(""))
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.Type().IsRegular() && versionID.MatchString(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	slices.Reverse(ids)
	return ids, nil
}

func (s versionStore) pending() (versionPending, error) {
	var p versionPending
	b, err := os.ReadFile(s.path("pending"))
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if json.Unmarshal(b, &p) != nil || !versionID.MatchString(p.ID) || p.At <= 0 || p.Target == "" || p.Original == "" {
		return p, errors.New("invalid pending version")
	}
	return p, nil
}

func (s versionStore) report() (versionReport, error) {
	out := versionReport{Versions: []versionSummary{}}
	ids, err := s.ids()
	if err != nil {
		return out, err
	}
	current, err := readConfig(s.file)
	if err != nil {
		return out, err
	}
	p, err := s.pending()
	if err != nil {
		return out, err
	}
	out.Pending = p.ID != ""
	if b, e := os.ReadFile(s.path("result")); e == nil {
		out.Rollback = map[string]string{"rolled": "上次变更未通过加载检查，已自动恢复上一版", "external": "配置已被其他操作修改，未自动覆盖", "upstream": "上游配置暂不可用，保留当前配置，加载状态待验证"}[string(b)]
	}
	for _, id := range ids {
		c, e := readConfig(s.path(id))
		if e != nil {
			continue
		}
		ns, _ := strconv.ParseInt(id, 10, 64)
		out.Versions = append(out.Versions, versionSummary{id, ns / 1e9, versionDiff(current, c)})
	}
	return out, nil
}

const versionFailure = "版本操作失败，请检查存储空间和文件权限"
const versionStale = "规则已变化，请刷新后再保存"

// The lock covers comparison with the editor's original, history rotation,
// and the atomic replacement. The independent verifier takes the same lock.
func (s versionStore) apply(req versionRequest, now time.Time, watch func(string) error) string {
	p, err := s.pending()
	if err != nil {
		return versionFailure
	}
	if p.ID != "" {
		return "上次变更正在核验，请稍后重试"
	}
	before, err := os.ReadFile(s.file)
	if err != nil {
		return versionFailure
	}
	if string(before) != req.Base {
		return versionStale
	}
	if _, err = readConfig(s.file); err != nil {
		return "当前配置异常，无法创建有效快照"
	}
	ids, err := s.ids()
	if err != nil {
		return versionFailure
	}
	next := []byte(req.Config)
	success := "已保存"
	if req.ID != "" {
		if !slices.Contains(ids, req.ID) {
			return "指定版本不存在，请刷新后重试"
		}
		next, err = os.ReadFile(s.path(req.ID))
		if err != nil {
			return versionFailure
		}
		success = "已恢复"
	}
	if len(next) == 0 || len(next) >= 60000 {
		return "配置为空或过大"
	}
	candidate := s.path("candidate")
	if versionWrite(candidate, next) != nil {
		return versionFailure
	}
	defer os.Remove(candidate)
	c, err := readConfig(candidate)
	if err != nil {
		return "规则不合法，请检查域名、会话、节点和预算"
	}
	if !validLayout(c, nodes(s.topology), req.Layout) {
		return "节点已变化或旧版线路不可用，请刷新后重新选择"
	}
	if bytes.Equal(before, next) {
		return success + "，配置没有变化"
	}
	ns := now.UnixNano()
	if len(ids) > 0 {
		last, _ := strconv.ParseInt(ids[0], 10, 64)
		ns = max(ns, last+1)
	}
	id := strconv.FormatInt(ns, 10)
	if !versionID.MatchString(id) || versionWrite(s.path(id), before) != nil {
		return versionFailure
	}
	for _, old := range ids[min(len(ids), versionLimit-1):] {
		if os.Remove(s.path(old)) != nil {
			return versionFailure
		}
	}
	if versionWrite(s.file+".last", before) != nil {
		return versionFailure
	}
	p = versionPending{id, versionHash(next), versionHash(before), now.Unix()}
	raw, _ := json.Marshal(p)
	if versionWrite(s.path("pending"), raw) != nil {
		return versionFailure
	}
	// Start while locked. If the verifier cannot start, leave the config untouched.
	if watch(id) != nil {
		os.Remove(s.path("pending"))
		return versionFailure
	}
	if latest, e := os.ReadFile(s.file); e != nil || !bytes.Equal(latest, before) {
		os.Remove(s.path("pending"))
		return versionStale
	}
	if os.Rename(candidate, s.file) != nil {
		os.Remove(s.path("pending"))
		return versionFailure
	}
	os.Remove(s.path("result"))
	return success + "，正在核验加载状态，直连规则每 30 秒检查"
}

// Never consult probe results, HA status, or the number of usable nodes.
// Only a fresh status with the expected Config acknowledges a change.
func (s versionStore) verify(id string, now int64) (bool, error) {
	p, err := s.pending()
	if err != nil || p.ID != id {
		return true, err
	}
	finish := func(result string) (bool, error) {
		if result != "" {
			if err := versionWrite(s.path("result"), []byte(result)); err != nil {
				return false, err
			}
		}
		return true, os.Remove(s.path("pending"))
	}
	b, err := os.ReadFile(s.file)
	if err != nil {
		return false, err
	}
	if versionHash(b) != p.Target {
		return finish("external")
	}
	c, invalid := readConfig(s.file)
	var st struct {
		Last   int64
		Error  string
		Config Config
	}
	data, e := os.ReadFile(s.status)
	fresh := e == nil && json.Unmarshal(data, &st) == nil && st.Last > p.At && st.Last <= now && now-st.Last <= 15
	if invalid == nil {
		if fresh && reflect.DeepEqual(st.Config, c) {
			return finish("")
		}
		if now < p.At || now-p.At < versionTimeout {
			return false, nil
		}
		if fresh && st.Error != "" {
			return finish("upstream")
		}
	}
	old, err := os.ReadFile(s.path(p.ID))
	if err != nil || versionHash(old) != p.Original {
		return false, errors.New("snapshot unavailable")
	}
	if _, err = readConfig(s.path(p.ID)); err != nil {
		return false, err
	}
	if b, err = os.ReadFile(s.file); err != nil {
		return false, err
	}
	if versionHash(b) != p.Target {
		return finish("external")
	}
	if err = versionWrite(s.file, old); err != nil {
		return false, err
	}
	return finish("rolled")
}

func startVersionWatch(id string) error {
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "--version-watch", id)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func versionCLI(args []string) (bool, int) {
	s := versionStore{cfg, dir + "status", ha}
	if len(args) == 0 {
		// Resume an outstanding check if a reboot interrupted its verifier.
		if p, e := s.pending(); e == nil && p.ID != "" {
			_ = startVersionWatch(p.ID)
		}
		return false, 0
	}
	switch args[0] {
	case "--version-watch":
		if len(args) != 2 || !versionID.MatchString(args[1]) {
			return true, 2
		}
		for i := 0; i < 450; i++ {
			time.Sleep(2 * time.Second)
			lock, err := s.lock()
			if err != nil {
				continue
			}
			done, e := s.verify(args[1], time.Now().Unix())
			lock.Close()
			if done && e == nil {
				return true, 0
			}
		}
		return true, 1
	case "--versions", "--version-apply":
		lock, e := s.lock()
		if e != nil {
			return true, 1
		}
		defer lock.Close()
		if args[0] == "--versions" {
			report, e := s.report()
			if e != nil || json.NewEncoder(os.Stdout).Encode(report) != nil {
				return true, 1
			}
			return true, 0
		}
		if len(args) != 2 || !regexp.MustCompile("^/tmp/svcpool/version[.][0-9]+$").MatchString(args[1]) {
			return true, 2
		}
		if _, err := os.Stat(dir + "save.lock"); !os.IsNotExist(err) {
			fmt.Print("正在部署，请稍后重试")
			return true, 0
		}
		var req versionRequest
		raw, e := os.ReadFile(args[1])
		if e != nil || len(raw) > 512<<10 || json.Unmarshal(raw, &req) != nil || len(req.Layout) > 8000 || len(req.Base) > 60000 {
			return true, 2
		}
		fmt.Print(s.apply(req, time.Now(), startVersionWatch))
		return true, 0
	}
	return false, 0
}
