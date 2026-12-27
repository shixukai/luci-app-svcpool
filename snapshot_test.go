package main

import (
	"testing"
	"time"
)

func TestRestartVisitPolicy(t *testing.T) {
	for _, scenario := range []string{"changed", "extended", "legacy", "unchanged"} {
		t.Run(scenario, func(t *testing.T) {
			newLinks(t)
			const addr = "192.0.2.8"
			now := time.Now().Unix()
			n, _ := choose(loginService, addr, nil)
			recordVisit(loginService, addr, "login.example.org", n, now)
			path := t.TempDir() + "/sessions"
			snap := captureSessions(now)
			if scenario == "legacy" {
				snap.VisitPolicy = ""
			}
			if err := writeSessions(path, snap); err != nil {
				t.Fatal(err)
			}
			pins = map[string]Pin{}
			state.visits = nil
			host := auxName
			switch scenario {
			case "changed":
				host = "other.example.org"
				state.Config.Related[loginService] = []string{host}
			case "extended":
				state.Config.LinkSeconds = 300
			}
			restoreSessions(path, now+1)
			if pins[loginService+"/"+deviceKey(addr)].Name != n.Name {
				t.Fatal("lost ordinary pin")
			}
			owner, _ := linkOwner(host, addr, now+1)
			if (owner == loginService) != (scenario == "unchanged") {
				t.Fatal("restored visit does not match current policy")
			}
		})
	}
}
