package main

// Only compare successful forwards of the same service and device. The
// identity used for this comparison never goes into the history.
type exitRecord struct {
	route  string
	until  int64
	backup bool
}

func trackExit(service, addr string, n Node, now int64) {
	if state.recentExits == nil {
		state.recentExits = map[string]exitRecord{}
	}
	key := service + "/" + deviceKey(addr)
	prev, found := state.recentExits[key]
	if found && prev.route != n.Route {
		for _, old := range state.Nodes {
			if old.Route != prev.route {
				continue
			}
			why := "unknown"
			c := state.Checks[service+"/"+old.Name]
			switch {
			case n.Backup && !prev.backup:
				why = "backup"
			case prev.backup && !n.Backup:
				why = "restore"
			case state.blockedRoutes[prev.route] || paused(state.Config, service, old):
				why = "policy"
			case !baseReady(old):
				why = "health"
			case regionVeto(service, old) || c != nil && c.Phase == "region":
				why = "region"
			case c != nil && c.Fail > 0:
				why = "service"
			case prev.until <= now:
				why = "expired"
			}
			telemetrySwitch(service, old.Name, n.Name, why)
			break
		}
	}
	if len(state.recentExits) >= maxBindings && !found {
		for k, r := range state.recentExits {
			if r.until < now {
				delete(state.recentExits, k)
			}
		}
		if len(state.recentExits) >= maxBindings {
			return
		}
	}
	state.recentExits[key] = exitRecord{n.Route, now + int64(state.Config.Minutes)*60, n.Backup}
}
