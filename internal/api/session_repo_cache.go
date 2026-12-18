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
// at worst. A refresh REPLACES its owner's sessions with the ones listed now,
// so gone sessions drop out; past either bound the whole map is emptied and
// refilled (the chips fall back to the checkout until their next read).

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
	// wg is the background refreshes in flight (a test waits on it).
	wg sync.WaitGroup
}

type sessionRepoOwner struct {
	// tried is when the owner's last background refresh started (zero:
	// never): at most one starts per sessionRepoFresh, read or failed.
	tried    time.Time
	byKey    map[string]sessionRepoEntry
	inFlight bool
}

type sessionRepoEntry struct {
	prRepos []string
	at      time.Time
}

// owner is the owner's entry, made when missing; the caller holds c.mu.
func (c *sessionRepoCache) owner(o int64) *sessionRepoOwner {
	if c.m == nil || (c.m[o] == nil && len(c.m) >= sessionRepoMaxOwners) {
		c.m, c.keys = map[int64]*sessionRepoOwner{}, 0
	}
	e := c.m[o]
	if e == nil {
		e = &sessionRepoOwner{byKey: map[string]sessionRepoEntry{}}
		c.m[o] = e
	}
	return e
}

// put stores prRepos as read at now for owner o's sessions (by session key).
// Keys absent from by are left as they were.
func (c *sessionRepoCache) put(o int64, by map[string][]string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.owner(o)
	for k, prs := range by {
		if _, ok := e.byKey[k]; !ok {
			if c.keys >= sessionRepoMaxKeys {
				c.m, c.keys = nil, 0
				e = c.owner(o)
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
	e := c.owner(o)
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
	refresh := stale && !e.inFlight && (e.tried.IsZero() || now.Sub(e.tried) > sessionRepoFresh)
	if refresh {
		e.inFlight, e.tried = true, now
	}
	return out, refresh
}

// refreshed replaces owner o's lists with by (every session listed now,
// those with no pull request as an empty list), read at now; ok false (the
// read failed) keeps the old lists and only clears the in-flight mark, so
// the next render past sessionRepoFresh tries again.
func (c *sessionRepoCache) refreshed(o int64, keys []string, by map[string][]string, now time.Time, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.owner(o)
	e.inFlight = false
	if !ok {
		return
	}
	if len(keys) > sessionRepoMaxKeys {
		keys = keys[:sessionRepoMaxKeys]
	}
	if c.keys-len(e.byKey)+len(keys) > sessionRepoMaxKeys {
		c.m, c.keys = nil, 0
		e = c.owner(o)
	}
	next := make(map[string]sessionRepoEntry, len(keys))
	for _, k := range keys {
		next[k] = sessionRepoEntry{prRepos: append([]string{}, by[k]...), at: now}
	}
	c.keys += len(next) - len(e.byKey)
	e.byKey = next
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
		go func() {
			defer s.sessionRepos.wg.Done()
			defer cancel()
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
			s.sessionRepos.refreshed(o, keys, repos, s.now(), err == nil)
		}()
	}
	return got
}
