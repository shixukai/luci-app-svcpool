package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func versionJSON(t *testing.T, value any) string {
	t.Helper()
	b, e := json.Marshal(value)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}

func versionFixture(t *testing.T) (versionStore, versionRequest, Config) {
	t.Helper()
	root := t.TempDir()
	s := versionStore{filepath.Join(root, "config.json"), filepath.Join(root, "status"), "testdata/haproxy.cfg"}
	lock, e := s.lock()
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { lock.Close() })
	var layout []string
	for _, n := range nodes(s.topology) {
		layout = append(layout, fmt.Sprintf("%s=%s=%d", n.Name, n.Route, n.Weight))
	}
	c := current(t)
	var legacy map[string]any
	if e = json.Unmarshal([]byte(versionJSON(t, c)), &legacy); e != nil {
		t.Fatal(e)
	}
	delete(legacy, "Budgets")
	base := versionJSON(t, legacy)
	if e = versionWrite(s.file, []byte(base)); e != nil {
		t.Fatal(e)
	}
	c.Budgets = []Budget{}
	c.Minutes = 37
	return s, versionRequest{Base: base, Layout: strings.Join(layout, ","), Config: versionJSON(t, c)}, c
}
func versionNoWatch(string) error { return nil }

func TestVersionHistory(t *testing.T) {
	s, r, c := versionFixture(t)
	now := time.Now()
	original := r.Base
	for i := 0; i < 12; i++ {
		c.Minutes = 37 + i
		r.Config = versionJSON(t, c)
		if msg := s.apply(r, now, versionNoWatch); !strings.HasPrefix(msg, "已保存") {
			t.Fatal(msg)
		}
		p, e := s.pending()
		if e != nil || p.ID == "" {
			t.Fatal("missing pending check")
		}
		if e = versionWrite(s.status, []byte(versionJSON(t, State{Last: now.Unix() + 1, Config: c}))); e != nil {
			t.Fatal(e)
		}
		if done, e := s.verify(p.ID, now.Unix()+1); e != nil || !done {
			t.Fatal("not acknowledged")
		}
		if i == 0 {
			restore := versionRequest{Base: r.Config, ID: p.ID, Layout: r.Layout}
			if msg := s.apply(restore, now, versionNoWatch); !strings.HasPrefix(msg, "已恢复") {
				t.Fatal(msg)
			}
			b, e := os.ReadFile(s.file)
			if e != nil || string(b) != original {
				t.Fatal("legacy restore changed bytes")
			}
			if done, e := s.verify(p.ID, now.Unix()+100); !done || e != nil {
				t.Fatal("obsolete check")
			}
			p2, _ := s.pending()
			if p2.ID == "" || p2.ID == p.ID {
				t.Fatal("wrong pending generation")
			}
			if done, e := s.verify(p2.ID, now.Unix()+100); !done || e != nil {
				t.Fatal("restore rollback")
			}
		}
		r.Base = r.Config
	}
	out, e := s.report()
	if e != nil || len(out.Versions) != 10 || out.Pending {
		t.Fatal("retention")
	}
	if out.Versions[0].Changes[0].After != 47 || out.Versions[9].Changes[0].After != 38 {
		t.Fatal("wrong order")
	}
	summary := versionJSON(t, out)
	if strings.Contains(summary, "example.") || strings.Contains(summary, "SelectedRoutes") || strings.Contains(summary, nodes(s.topology)[0].Route) {
		t.Fatal("config exposed")
	}
	for _, v := range out.Versions {
		if st, e := os.Stat(s.path(v.ID)); e != nil || st.Mode().Perm() != 0600 {
			t.Fatal("snapshot permissions")
		}
	}
	for _, path := range []string{s.file, s.file + ".last"} {
		if st, e := os.Stat(path); e != nil || st.Mode().Perm() != 0600 {
			t.Fatal("configuration permissions")
		}
	}
}

func TestVersionSafety(t *testing.T) {
	for _, test := range []string{"stale", "layout", "invalid", "badid", "noVerifier", "pending", "missing", "oldStatus", "notLoaded", "external", "upstream", "loaded"} {
		t.Run(test, func(t *testing.T) {
			s, r, c := versionFixture(t)
			now := time.Now()
			want := r.Base
			watch := versionNoWatch
			switch test {
			case "stale":
				r.Base += " "
			case "layout":
				r.Layout += "x"
			case "invalid":
				r.Config = "{}"
			case "badid":
				r.ID = "../config.json"
			case "noVerifier":
				watch = func(string) error { return errors.New("no verifier") }
			}
			msg := s.apply(r, now, watch)
			switch test {
			case "stale", "layout", "invalid", "badid", "noVerifier":
				if strings.HasPrefix(msg, "已保存") {
					t.Fatal("invalid request accepted")
				}
			default:
				if !strings.HasPrefix(msg, "已保存") {
					t.Fatal(msg)
				}
				p, e := s.pending()
				if e != nil || p.ID == "" {
					t.Fatal("missing verifier")
				}
				if done, e := s.verify(p.ID, now.Unix()+30); e != nil || done {
					t.Fatal("early rollback")
				}
				status := State{Last: now.Unix() + versionTimeout}
				switch test {
				case "pending":
					r.Base = r.Config
					if strings.HasPrefix(s.apply(r, now, watch), "已保存") {
						t.Fatal("concurrent save accepted")
					}
				case "oldStatus":
					status.Last = now.Unix() - 1
					status.Config = c
				case "external":
					want = r.Config + " "
					if e = versionWrite(s.file, []byte(want)); e != nil {
						t.Fatal(e)
					}
				case "upstream":
					status.Error = "配置或上游缺失"
					want = r.Config
				case "loaded":
					status.Config = c
					status.HealthSource = "unavailable"
					want = r.Config
				}
				if test != "missing" {
					if e = versionWrite(s.status, []byte(versionJSON(t, status))); e != nil {
						t.Fatal(e)
					}
				}
				if done, e := s.verify(p.ID, now.Unix()+versionTimeout); e != nil || !done {
					t.Fatal("verification failed")
				}
			}
			got, e := os.ReadFile(s.file)
			if e != nil || string(got) != want {
				t.Fatal("wrong active version")
			}
		})
	}
}
