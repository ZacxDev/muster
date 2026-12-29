package mirrorhost

import "github.com/ZacxDev/muster/internal/mirror"

// THE USAGE LIMITS OF RUNTIMES OTHER THAN CLAUDE CODE (whose own is hostLimitOf's). A
// limit is an account's, so it holds every window that would spend from that account.
//
// 🔴 A LIMIT REACHES THE WINDOWS OF ITS OWN SCOPE (AgentPane.LimitScope: the runtime,
// the account, and which of the account's limits) and no others. A window whose scope is
// not known is held by its own turn error alone.

// attachLimits sets the Limit of each window under one (a copy of its AgentPane: the
// backend's value is not changed) and returns what they name (mirror.Msg.AgentLimits):
// for each scope the newest limit, unless a turn in that scope was answered after it.
func attachLimits(windows []WindowInfo) []mirror.AgentLimit {
	type account struct{ runtime, scope string }
	newest, answered := map[account]mirror.HostLimit{}, map[account]int64{}
	of := func(w WindowInfo) (account, bool) {
		if w.Claude != nil || w.Agent == nil || w.Agent.LimitScope == "" {
			return account{}, false
		}
		return account{w.Agent.Runtime, w.Agent.LimitScope}, true
	}
	for _, w := range windows {
		a, ok := of(w)
		if !ok {
			continue
		}
		answered[a] = max(answered[a], w.Agent.ReplyAt)
		if e := w.Agent.TurnError; e != nil && e.Kind == mirror.TurnErrorLimit && e.At > newest[a].At {
			newest[a] = mirror.HostLimit{At: e.At, ResetsAt: e.ResetsAt}
		}
	}
	var out []mirror.AgentLimit
	place := map[account]int{}
	for i, w := range windows {
		a, ok := of(w)
		l := newest[a]
		if !ok || l.At <= 0 || answered[a] > l.At {
			continue
		}
		if place[a] == 0 {
			if len(out) == mirror.MaxAgentLimits {
				continue
			}
			out = append(out, mirror.AgentLimit{Runtime: a.runtime, HostLimit: l})
			place[a] = len(out)
		}
		cp := *w.Agent
		cp.Limit = place[a]
		windows[i].Agent = &cp
	}
	return out
}
