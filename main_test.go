package main

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func record(s, n string, ok bool, result string) {
	observe(s, n, observation{ok: ok, result: result}, time.Now().Unix())
}
func TestPolicy(t *testing.T) {
	fixture(t)
	if len(state.Nodes) != 5 {
		t.Fatal(state.Nodes)
	}
	for i, n := range state.Nodes {
		if n.Name != fmt.Sprint("M", i+1) {
			t.Fatal(n)
		}
		for _, s := range []string{"Gemini", "ChatGPT"} {
			record(s, n.Name, true, "ok")
			record(s, n.Name, true, "ok")
		}
	}
	cnt := map[string]int{}
	for i := 0; i < 200; i++ {
		a := fmt.Sprint(i)
		n, _ := choose("Gemini", a, nil)
		cnt[n.Name]++
		m, _ := choose("Gemini", a, nil)
		if n != m {
			t.Fatal("sticky")
		}
	}
	t.Log(cnt)
	for _, n := range state.Nodes {
		if cnt[n.Name] != n.Weight {
			t.Fatal(cnt)
		}
	}
	mac["v4"] = "device"
	mac["v6"] = "device"
	n, _ := choose("Gemini", "v4", nil)
	m, _ := choose("Gemini", "v6", nil)
	if m != n {
		t.Fatal("dual stack")
	}
	record("Gemini", n.Name, false, "error")
	if !state.Checks["Gemini/"+n.Name].Up {
		t.Fatal()
	}
	record("Gemini", n.Name, false, "error")
	m, _ = choose("Gemini", "v6", nil)
	if m == n || !state.Checks["ChatGPT/"+n.Name].Up {
		t.Fatal("isolation")
	}
	record("Gemini", n.Name, true, "ok")
	if state.Checks["Gemini/"+n.Name].Up {
		t.Fatal()
	}
	record("Gemini", n.Name, true, "ok")
	if state.Checks["Gemini/"+n.Name].Up {
		t.Fatal("two passes must not restore a failed route")
	}
	record("Gemini", n.Name, true, "ok")
	if !state.Checks["Gemini/"+n.Name].Up {
		t.Fatal()
	}
	m2, _ := choose("Gemini", "v4", nil)
	if m != m2 {
		t.Fatal("recovery disturbed pin")
	}
	state.Config.Exclude["Gemini"] = []string{m.Name}
	m2, _ = choose("Gemini", "v4", nil)
	if m == m2 {
		t.Fatal()
	}
	for _, x := range state.Nodes {
		record("Gemini", x.Name, false, "bad")
		record("Gemini", x.Name, false, "bad")
	}
	if _, x := choose("Gemini", "v4", nil); x != nil {
		t.Fatal("backup")
	}
}
func TestSNI(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go tls.Client(a, &tls.Config{ServerName: "gemini.google.com"}).Handshake()
	host, data := sniff(b)
	if host != "gemini.google.com" || !bytes.Contains(data, []byte(host)) {
		t.Fatal(host)
	}
}
func TestOriginal(t *testing.T) {
	if os.Getenv("NS") == "" {
		t.Skip()
	}
	for _, network := range []string{"tcp4", "tcp6"} {
		ip := "127.0.0.2"
		if network == "tcp6" {
			ip = "::1"
		}
		l, e := net.Listen(network, ":17645")
		if e != nil {
			t.Fatal(e)
		}
		go func() {
			c, e := net.DialTimeout(network, net.JoinHostPort(ip, "443"), time.Second)
			if e == nil {
				defer c.Close()
				c.Write([]byte("x"))
			}
		}()
		c, e := l.Accept()
		if e != nil {
			t.Fatal(e)
		}
		dst := original(c.(*net.TCPConn), network == "tcp6")
		if dst.String() != ip {
			t.Fatal(dst)
		}
		c.Close()
		l.Close()
	}
}
func TestSocks(t *testing.T) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	go func() {
		c, _ := l.Accept()
		defer c.Close()
		b := make([]byte, 256)
		io.ReadFull(c, b[:3])
		c.Write([]byte{5, 0})
		io.ReadFull(c, b[:5])
		n := int(b[4])
		io.ReadFull(c, b[:n+2])
		if string(b[:n]) != "gemini.google.com" {
			return
		}
		c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	}()
	c := tunnel(strings.Split(l.Addr().String(), ":")[1], "gemini.google.com")
	if c == nil {
		t.Fatal()
	}
	c.Close()
}
func TestRelay(t *testing.T) {
	fixture(t)
	if os.Getenv("NS") == "" {
		t.Skip()
	}
	for _, network := range []string{"tcp4", "tcp6"} {
		ip := "192.0.2.1"
		if network == "tcp6" {
			ip = "2001:db8::1"
		}
		l, e := net.Listen(network, ":17645")
		if e != nil {
			t.Fatal(e)
		}
		proxy, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		state.Nodes = []Node{{Name: "M1", Weight: 25, Port: strings.Split(proxy.Addr().String(), ":")[1]}}
		state.Config.Exclude = map[string][]string{}
		record("Gemini", "M1", true, "ok")
		record("Gemini", "M1", true, "ok")
		got := make(chan bool, 1)
		go func() {
			c, _ := proxy.Accept()
			defer c.Close()
			b := make([]byte, 256)
			io.ReadFull(c, b[:3])
			c.Write([]byte{5, 0})
			io.ReadFull(c, b[:5])
			n := int(b[4])
			io.ReadFull(c, b[:n+2])
			host := string(b[:n])
			c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
			sni, _ := sniff(c)
			got <- sni == "gemini.google.com" && host == sni
		}()
		done := make(chan bool, 1)
		go func() { c, _ := l.Accept(); handle(c.(*net.TCPConn), network == "tcp6"); done <- true }()
		c, e := net.DialTimeout(network, net.JoinHostPort(ip, "443"), time.Second)
		if e != nil {
			t.Fatal(e)
		}
		c.SetDeadline(time.Now().Add(2 * time.Second))
		tls.Client(c, &tls.Config{ServerName: "gemini.google.com"}).Handshake()
		c.Close()
		select {
		case ok := <-got:
			if !ok {
				t.Fatal("SNI relay")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("relay did not reach SOCKS")
		}
		<-done
		l.Close()
		proxy.Close()
	}
}

func TestXRelay(t *testing.T) {
	for _, mode := range []string{"main", "standby", "backup-only"} {
		t.Run(mode, func(t *testing.T) { testXRelay(t, mode) })
	}
}
func testXRelay(t *testing.T, mode string) {
	fixture(t)
	state.Config = current(t)
	if os.Getenv("NS") == "" {
		t.Skip()
	}
	for _, network := range []string{"tcp4", "tcp6"} {
		ip := "192.0.2.1"
		if network == "tcp6" {
			ip = "2001:db8::1"
		}
		l, e := net.Listen(network, ":17645")
		if e != nil {
			t.Fatal(e)
		}
		proxy, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		list := nodes("testdata/haproxy.cfg")
		main, backup := list[0], list[5]
		state.Config.SelectedRoutes["X"] = []string{main.Route}
		state.Config.BackupRoutes["X"] = []string{backup.Route}
		if mode == "backup-only" {
			state.Config.SelectedRoutes["X"] = []string{}
		}
		// Only the expected egress has a running local proxy.
		if mode == "main" {
			main.Port = strings.Split(proxy.Addr().String(), ":")[1]
		} else {
			backup.Port = strings.Split(proxy.Addr().String(), ":")[1]
		}
		state.Nodes = []Node{main, backup}
		for i := 0; i < 2; i++ {
			record("X", main.Name, mode != "standby", "test")
			record("X", backup.Name, true, "test")
		}
		state.Config.Related = map[string][]string{"X": {"shared.example.org"}}
		state.Config.Triggers = map[string][]string{"X": {"pbs.twimg.com"}}
		start := state.LinkHits
		for _, want := range []string{"pbs.twimg.com", "shared.example.org"} {
			got := make(chan bool, 1)
			go func() {
				c, _ := proxy.Accept()
				defer c.Close()
				b := make([]byte, 256)
				io.ReadFull(c, b[:3])
				c.Write([]byte{5, 0})
				io.ReadFull(c, b[:5])
				n := int(b[4])
				io.ReadFull(c, b[:n+2])
				host := string(b[:n])
				c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
				sni, _ := sniff(c)
				got <- sni == want && host == sni
			}()
			done := make(chan bool, 1)
			go func() { c, _ := l.Accept(); handle(c.(*net.TCPConn), network == "tcp6"); done <- true }()
			c, e := net.DialTimeout(network, net.JoinHostPort(ip, "443"), time.Second)
			if e != nil {
				t.Fatal(e)
			}
			c.SetDeadline(time.Now().Add(2 * time.Second))
			tls.Client(c, &tls.Config{ServerName: want}).Handshake()
			c.Close()
			select {
			case ok := <-got:
				if !ok {
					t.Fatal("SNI relay")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("relay did not reach SOCKS")
			}
			<-done
		}
		if state.LinkHits != start+1 {
			t.Fatal("expected helper on the same route")
		}
		l.Close()
		proxy.Close()
	}
}

func TestMissingIPv6Mapping(t *testing.T) {
	prior, misses := six, sixMisses
	defer func() { six, sixMisses = prior, misses }()
	updateSix(map[string]bool{"a.example": true})
	updateSix(nil)
	updateSix(nil)
	if !six["a.example"] {
		t.Fatal("lost mapping during replacement")
	}
	updateSix(nil)
	if len(six) > 0 {
		t.Fatal("kept stale mapping")
	}
	updateSix(map[string]bool{"b.example": true})
	if six["a.example"] || !six["b.example"] || sixMisses != 0 {
		t.Fatal("bad recovery")
	}
}
