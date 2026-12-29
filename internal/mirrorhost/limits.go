package mirrorhost

import (
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE USAGE LIMITS OF RUNTIMES OTHER THAN CLAUDE CODE (whose own is hostLimitOf's). A
// limit is an account's, so it holds every window that would spend from that account.
//
// 🔴 A LIMIT REACHES THE WINDOWS OF ITS OWN SCOPE (AgentPane.LimitScope: the runtime,
// the account, and which of the account's limits) and no others. One that does not say
// which it was holds the whole account's. A window whose account is not known is held by
// its own turn error alone.
//
// 🔴 A LIMIT OUTLIVES THE LISTING IT WAS SEEN IN: the window that hit it says nothing of
// it while it tries again, and nothing at all when its session could not be read. It
// ends at its reset, or with an answer in its scope that came after it.

const (
	// limitPastReset is how long after its reset a limit is still named: longer than
	// the queue waits then (sendqueue.LimitMargin).
	limitPastReset = 2 * time.Minute
	// limitUnseen is how long a limit with no reset time is remembered once no window
	// reports it any more.
	limitUnseen = 10 * time.Minute
	// maxLimitScopes bounds the scopes remembered.
	maxLimitScopes = 64
)

// limitScope is whose limit: which is "" for an account's limit that was not named.
type limitScope struct{ runtime, account, which string }

func (s limitScope) wholeAccount() limitScope {
	return limitScope{runtime: s.runtime, account: s.account}
}

// limitScopeOf is the scope of w's session, false when it is not known.
func limitScopeOf(w WindowInfo) (limitScope, bool) {
	if w.Claude != nil || w.Agent == nil || w.Agent.LimitScope == "" {
		return limitScope{}, false
	}
	account, which, _ := strings.Cut(w.Agent.LimitScope, "\x00")
	return limitScope{w.Agent.Runtime, account, which}, true
}

// limitState is what is known of one scope: its newest limit and when a window last
// reported it, its newest answer (Unix ms), and when a window of it was last listed.
type limitState struct {
	limit    mirror.HostLimit
	seen     time.Time
	answered int64
	listed   time.Time
}

// holds reports whether the limit is in force at now.
func (s *limitState) holds(now time.Time) bool {
	switch {
	case s.limit.At <= 0 || s.answered > s.limit.At:
		return false
	case s.limit.ResetsAt > 0:
		return now.Before(time.UnixMilli(s.limit.ResetsAt).Add(limitPastReset))
	}
	return now.Sub(s.seen) < limitUnseen
}

// limitBook is the limits of a host's accounts, over its listings. The zero value is
// ready; safe for concurrent use.
type limitBook struct {
	mu     sync.Mutex
	scopes map[limitScope]*limitState
}

func (b *limitBook) at(s limitScope, now time.Time) *limitState {
	st := b.scopes[s]
	if st == nil {
		if b.scopes == nil {
			b.scopes = map[limitScope]*limitState{}
		}
		st = &limitState{}
		b.scopes[s] = st
	}
	st.listed = now
	return st
}

// attach sets the Limit of each window under one (a copy of its AgentPane: the backend's
// value is not changed) and returns what they name (mirror.Msg.AgentLimits). A window's
// own limit that an answer in its scope came after is marked so (mirror.TurnError.Lifted).
func (b *limitBook) attach(windows []WindowInfo, now time.Time) []mirror.AgentLimit {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, w := range windows {
		s, ok := limitScopeOf(w)
		if !ok {
			continue
		}
		own, whole := b.at(s, now), b.at(s.wholeAccount(), now)
		own.answered = max(own.answered, w.Agent.ReplyAt)
		whole.answered = max(whole.answered, w.Agent.ReplyAt)
		if e := w.Agent.TurnError; e != nil && e.Kind == mirror.TurnErrorLimit && e.At >= own.limit.At {
			own.limit, own.seen = mirror.HostLimit{At: e.At, ResetsAt: e.ResetsAt}, now
		}
	}
	var out []mirror.AgentLimit
	place := map[limitScope]int{}
	for i, w := range windows {
		s, ok := limitScopeOf(w)
		if !ok {
			continue
		}
		own, whole := b.scopes[s], b.scopes[s.wholeAccount()]
		cp := *w.Agent
		if e := cp.TurnError; e != nil && e.Kind == mirror.TurnErrorLimit && own.answered > e.At {
			lifted := *e
			lifted.Lifted = true
			cp.TurnError = &lifted
		}
		if whole.holds(now) && (!own.holds(now) || whole.limit.At > own.limit.At) {
			s, own = s.wholeAccount(), whole
		}
		if own.holds(now) {
			if place[s] == 0 && len(out) < mirror.MaxAgentLimits {
				out = append(out, mirror.AgentLimit{Runtime: s.runtime, HostLimit: own.limit})
				place[s] = len(out)
			}
			cp.Limit = place[s]
		}
		windows[i].Agent = &cp
	}
	b.forget(now)
	return out
}

// forget drops the scopes that no window is of and no limit holds, and past
// maxLimitScopes the ones listed longest ago.
func (b *limitBook) forget(now time.Time) {
	for s, st := range b.scopes {
		if !st.listed.Equal(now) && !st.holds(now) {
			delete(b.scopes, s)
		}
	}
	for len(b.scopes) > maxLimitScopes {
		var oldest limitScope
		var at time.Time
		for s, st := range b.scopes {
			if at.IsZero() || st.listed.Before(at) {
				oldest, at = s, st.listed
			}
		}
		delete(b.scopes, oldest)
	}
}
