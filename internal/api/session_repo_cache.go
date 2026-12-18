package api

import (
	"context"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/focus"
)

// THE REPO CHIP'S PULL REQUESTS, CACHED (sessionRepoCache): the switcher
// dock's and the search palette's repo chip names the SAME repository as
// fleet_list's `repository` — focus.RepoOf over a window's checkout AND its
// newest pull requests — without a database read on the render path.
//
// What is cached is fleet_list's own input, not its answer: each mirrored
// session's prRepos (the repositories of its newest focus.RepoRecentPRs pull
// requests, newest first, exactly the list attachFleetPRs passes to RepoOf),
// per owner. The render calls RepoOf over the window's CURRENT checkout and
// the cached list, so the two surfaces run one rule over the same inputs.
//
// FILLED WHERE THE PULL REQUESTS ARE READ ANYWAY, plus one bounded refresh:
//
//   - every fleet read that reads them (attachFleetPRs: fleet_list,
//     fleet_view, the digest card and its drill-in; sessionPRRepos:
//     fleet_search) stores what it read — no query of its own;
//   - a render that finds a listed session's list missing or older than
//     sessionRepoFresh starts ONE background read (LatestSessionPRs, one
//     batched query for the owner's listed sessions) and draws what it has
//     NOW: the render never waits on it and never reads itself. At most one
//     read per owner is in flight, and at most one starts per owner per
//     sessionRepoFresh — failed or not — however many pages render.
//
// Read only where fleet_list reads pull requests — the fleet digest on
// (MUSTER_FLEET_DIGEST) and a store that lists them. Off, fleet_list weighs
// none and the chip weighs none: both are the checkout's repository.
//
// STALENESS: a chip is drawn from a list at most sessionRepoMaxAge old, and a
// list older than sessionRepoFresh is re-read on the next render (so a new
// pull request moves the chip within sessionRepoFresh plus one render). On a
// miss — a restart, a session not yet read, a list past sessionRepoMaxAge — the
// chip is RepoOf over the checkout alone (no pull requests), never a query.
//
// MEMORY: at most sessionRepoMaxKeys sessions IN ALL (every owner's together)
// and sessionRepoMaxOwners owners, each session at most focus.RepoRecentPRs
// repository names (an <owner>/<name> each, a few dozen bytes): about 2 MiB
// at worst, plus at most sessionRepoMaxMarks rate-limit marks (tens of bytes
// each). A refresh REPLACES its owner's sessions with the ones listed now,
// so gone sessions drop out; past either bound the least recently used
// owners' lists are evicted (their chips fall back to the checkout until
// their next read). The bounds never evict the rate limit: it is kept apart
// (sessionRepoCache.marks), so a cache at its bound still starts at most one
// read per owner per sessionRepoFresh.

const (
	// sessionRepoFresh is how old an owner's lists may be before a render
	// re-reads them: the fleet's pull-request state cache's two minutes.
	sessionRepoFresh = fleetPRTTL
	// sessionRepoMaxAge is how old a list may be and still be drawn. Past it
	// the chip falls back to the checkout until the refresh lands, rather
	// than naming a repository from long ago.
	sessionRepoMaxAge = 30 * time.Minute
	// sessionRepoReadTimeout bounds one background refresh.
	sessionRepoReadTimeout = 10 * time.Second
	sessionRepoMaxOwners   = 512
	sessionRepoMaxKeys     = 4096
)

type sessionRepoCache struct {
	mu sync.Mutex
	m  map[int64]*sessionRepoOwner
	// keys is how many sessions m holds, every owner's together.
	keys int
	// marks is each owner's refresh rate limit, kept APART from m: the
	// memory bounds evict owners' lists from m, and a bound that also
	// forgot when an owner last read would let every render past it start
	// a read again. Marks are dropped only once they no longer limit
	// anything (no read in flight, the last one older than
	// sessionRepoFresh); when sessionRepoMaxMarks owners are still limited,
	// no new refresh starts (its chips draw the checkout) rather than
	// forgetting one.
	marks map[int64]sessionRepoMark
	// wg is the background refreshes in flight (a test waits on it).
	wg sync.WaitGroup
}

type sessionRepoOwner struct {
	byKey map[string]sessionRepoEntry
	// used is the last time the owner's lists were read or written: the
	// memory bounds evict the least recently used owner first.
	used time.Time
}

// sessionRepoMark is one owner's refresh rate limit: when its last
// background refresh started (at most one per sessionRepoFresh, read or
// failed) and whether one is in flight.
type sessionRepoMark struct {
	tried    time.Time
	inFlight bool
}

// sessionRepoMaxMarks bounds the rate-limit marks: owners that started a
// refresh within sessionRepoFresh (or have one in flight) at once.
const sessionRepoMaxMarks = 4096

type sessionRepoEntry struct {
	prRepos []string
	at      time.Time
}

// owner is the owner's entry, made when missing, marked used at now; the
// caller holds c.mu. Making one past sessionRepoMaxOwners evicts the least
// recently used other owner's lists (never the rate-limit marks).
func (c *sessionRepoCache) owner(o int64, now time.Time) *sessionRepoOwner {
	if c.m == nil {
		c.m = map[int64]*sessionRepoOwner{}
	}
	e := c.m[o]
	if e == nil {
		for len(c.m) >= sessionRepoMaxOwners && c.evictOne(o) {
		}
		e = &sessionRepoOwner{byKey: map[string]sessionRepoEntry{}}
		c.m[o] = e
	}
	if now.After(e.used) {
		e.used = now
	}
	return e
}

// evictOne drops the least recently used owner's lists other than keep;
// false when there is none to drop. The caller holds c.mu.
func (c *sessionRepoCache) evictOne(keep int64) bool {
	var victim int64
	var oldest time.Time
	found := false
	for o, e := range c.m {
		if o == keep {
			continue
		}
		if !found || e.used.Before(oldest) {
			victim, oldest, found = o, e.used, true
		}
	}
	if found {
		c.keys -= len(c.m[victim].byKey)
		delete(c.m, victim)
	}
	return found
}

// fit evicts other owners' lists until n more sessions fit under
// sessionRepoMaxKeys; false when they cannot (keep's own would overflow).
func (c *sessionRepoCache) fit(keep int64, n int) bool {
	for c.keys+n > sessionRepoMaxKeys {
		if !c.evictOne(keep) {
			return false
		}
	}
	return true
}

// put stores prRepos as read at now for owner o's sessions (by session key).
// Keys absent from by are left as they were.
func (c *sessionRepoCache) put(o int64, by map[string][]string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.owner(o, now)
	for k, prs := range by {
		if _, ok := e.byKey[k]; !ok {
			if !c.fit(o, 1) {
				continue
			}
			c.keys++
		}
		e.byKey[k] = sessionRepoEntry{prRepos: append([]string{}, prs...), at: now}
	}
}

// lookup is owner o's cached prRepos for keys, those no older than
// sessionRepoMaxAge at now (a key missing from the answer is a miss), and
// whether a refresh should start: some key's list is missing or older than
// sessionRepoFresh (a fleet read that just covered them all needs none),
// none is in flight, and none started within sessionRepoFresh. When it says
// so it marks one in flight, so concurrent renders start one read.
func (c *sessionRepoCache) lookup(o int64, keys []string, now time.Time) (map[string][]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.owner(o, now)
	out := make(map[string][]string, len(keys))
	stale := false
	for _, k := range keys {
		v, ok := e.byKey[k]
		if ok && now.Sub(v.at) <= sessionRepoMaxAge {
			out[k] = v.prRepos
		}
		if !ok || now.Sub(v.at) > sessionRepoFresh {
			stale = true
		}
	}
	if !stale {
		return out, false
	}
	mk, known := c.marks[o]
	if mk.inFlight || (known && now.Sub(mk.tried) <= sessionRepoFresh) {
		return out, false
	}
	if !known && !c.roomForMark(now) {
		return out, false
	}
	c.marks[o] = sessionRepoMark{tried: now, inFlight: true}
	return out, true
}

// roomForMark is whether a new owner's mark fits under sessionRepoMaxMarks,
// after dropping the marks that no longer limit anything. The caller holds
// c.mu.
func (c *sessionRepoCache) roomForMark(now time.Time) bool {
	if c.marks == nil {
		c.marks = map[int64]sessionRepoMark{}
	}
	if len(c.marks) < sessionRepoMaxMarks {
		return true
	}
	for o, mk := range c.marks {
		if !mk.inFlight && now.Sub(mk.tried) > sessionRepoFresh {
			delete(c.marks, o)
		}
	}
	return len(c.marks) < sessionRepoMaxMarks
}

// refreshed replaces owner o's lists with by (every session listed now,
// those with no pull request as an empty list), read at now; ok false (the
// read failed) keeps the old lists and only clears the in-flight mark, so
// the next render past sessionRepoFresh tries again.
func (c *sessionRepoCache) refreshed(o int64, keys []string, by map[string][]string, now time.Time, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if mk, known := c.marks[o]; known {
		mk.inFlight = false
		c.marks[o] = mk
	}
	if !ok {
		return
	}
	e := c.owner(o, now)
	if len(keys) > sessionRepoMaxKeys {
		keys = keys[:sessionRepoMaxKeys]
	}
	c.keys -= len(e.byKey)
	e.byKey = map[string]sessionRepoEntry{}
	c.fit(o, len(keys))
	for _, k := range keys {
		if _, dup := e.byKey[k]; dup {
			continue
		}
		e.byKey[k] = sessionRepoEntry{prRepos: append([]string{}, by[k]...), at: now}
		c.keys++
	}
}

// sessionPRReposFor is the cached prRepos of the viewer's mirrored sessions
// (keys), for the repo chip (mirrorCards): what fleet_list would weigh, from
// the cache only. It may start the owner's background refresh; it never
// reads. nil when fleet_list reads no pull requests (the digest off, or no
// store that lists them): the chip is then the checkout's, as fleet_list is.
func (s *Server) sessionPRReposFor(ctx context.Context, keys []string) map[string][]string {
	if !s.ext.FleetDigest || len(keys) == 0 {
		return nil
	}
	lister, ok := s.ext.PRSessions.(sessionPRLister)
	if !ok {
		return nil
	}
	o, now := requestOwner(ctx), s.now()
	got, refresh := s.sessionRepos.lookup(o, keys, now)
	if refresh {
		keys = append([]string(nil), keys...)
		// Off the request: its own deadline, the principal kept (the store
		// reads are the principal's), the request's cancel dropped.
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionRepoReadTimeout)
		s.sessionRepos.wg.Add(1)
		// safeGoDone: a panic is recovered and logged before wg.Done; the
		// deferred release clears the owner's in-flight mark even then, so
		// one panicking read cannot stop the owner's refreshes for good.
		safeGoDone(s.logger, "repo chip refresh", &s.sessionRepos.wg, func() {
			defer cancel()
			released := false
			defer func() {
				if !released {
					s.sessionRepos.refreshed(o, keys, nil, s.now(), false)
				}
			}()
			by, err := lister.LatestSessionPRs(bg, keys, max(fleetPRsPerSession, focus.RepoRecentPRs))
			if err != nil {
				s.logger.Printf("repo chip: session pull requests: %v", err)
			}
			repos := map[string][]string{}
			for k, prs := range by {
				for _, p := range prs {
					repos[k] = append(repos[k], p.Repo)
				}
			}
			released = true
			s.sessionRepos.refreshed(o, keys, repos, s.now(), err == nil)
		})
	}
	return got
}
