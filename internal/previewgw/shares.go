package previewgw

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"time"
)

// ---------------------------------------------------------------------------
// A SESSION SHARE'S PREVIEWS (muster's session sharing, internal/sessionshare;
// docs/previews.md "Previews of a shared session").
//
// muster mints a hand-off for a session share link's holder — anonymous (a
// read-only link) or the guest a full-access link bound to — carrying the
// SHARE: its id, its role (read or full) and its expiry; the target is the
// share's one window. Redeeming it here gives:
//
//   - a page token bound to the share (pageClaim.Share, .Role), never valid
//     past the share's expiry. A read share's page lists the window's open
//     previews only: no offers, no Close, and Open on an offer or Close is
//     refused 403 (codeReadOnly). A full share's page is the owner's, for
//     that one window.
//   - on a preview's origin, a SHARE COOKIE (ShareCookie, its own signing
//     kind), bound to the share, the preview and its owner, and expiring at
//     the share's expiry at the latest. 🔴 NEVER AN OWNER COOKIE: an entry
//     code minted from a share's page sets only a share cookie, and a share
//     cookie never passes checkOwnerCookie (another kind).
//
// Liveness is PULLED (plugins pull; muster never calls out): every ShareEvery
// the gateway asks muster, per owner, which of the shares it has admitted are
// still live (CheckShares), handing over the guests' preview opens and
// closes since the last ask (muster writes them to the owner's audit log) and
// which shares have a preview in use (the owner's link list says so). A share
// muster no longer answers live — revoked, expired, its session ended — is
// dead here: its pages and cookies are refused from then on, and every request
// and WebSocket it admitted is cut (its context). Bound: ShareEvery plus one
// answer from muster.
// ---------------------------------------------------------------------------

// ShareEvery is how often the gateway asks muster which shares are live.
var ShareEvery = 10 * time.Second

// codeReadOnly answers a read share's Open on an offer, or its Close.
const codeReadOnly = "read_only"

// The share roles muster hands over.
const (
	ShareRead = "read"
	ShareFull = "full"
)

// kindShareCookie is the share cookie's signing kind: never an owner cookie's.
const kindShareCookie = "share-cookie/1"

// shareClaim is a share cookie's payload.
type shareClaim struct {
	Preview string `json:"p"`
	Owner   int64  `json:"o"`
	Share   int64  `json:"s"`
	Expires int64  `json:"e"`
}

// ShareEvent is one guest action on a preview, handed to muster for its
// owner's audit log.
type ShareEvent struct {
	Share   int64  `json:"share"`
	Action  string `json:"action"` // "open" or "close"
	Preview string `json:"preview"`
	Port    int    `json:"port,omitempty"`
}

// ShareCheck is one owner's ask: the shares to check, which of them had a
// preview in use, and the events since the last ask.
type ShareCheck struct {
	Shares []int64      `json:"shares"`
	InUse  []int64      `json:"in_use"`
	Events []ShareEvent `json:"events"`
}

// errShareEnded cuts what a share admitted once muster no longer answers it
// live, or it expired.
var errShareEnded = errors.New("previewgw: the session share ended")

// shareState is one share the gateway has admitted.
type shareState struct {
	owner                 int64
	host, session, window string
	role                  string
	expires               time.Time
	ctx                   context.Context
	cancel                context.CancelCauseFunc
	inUse                 bool
	events                []ShareEvent
}

// admitShareLocked records share id (from a redeemed hand-off) or refreshes
// its expiry; false for one already dead or past its expiry.
func (g *Gateway) admitShareLocked(id, owner int64, host, session, window, role string, expires, now time.Time) bool {
	if id <= 0 || (role != ShareRead && role != ShareFull) || !now.Before(expires) {
		return false
	}
	if s, ok := g.shares[id]; ok {
		return s.ctx.Err() == nil && s.owner == owner && s.window == window
	}
	ctx, cancel := context.WithCancelCause(g.ctx)
	g.shares[id] = &shareState{owner: owner, host: host, session: session, window: window, role: role, expires: expires, ctx: ctx, cancel: cancel}
	return true
}

// liveShareLocked is share id's state, if it is live: admitted, not ended,
// not expired at now.
func (g *Gateway) liveShareLocked(id int64, now time.Time) (*shareState, bool) {
	s, ok := g.shares[id]
	if !ok || s.ctx.Err() != nil || !now.Before(s.expires) {
		return nil, false
	}
	return s, true
}

// endShareLocked ends share id: everything it admitted is cut.
func (g *Gateway) endShareLocked(id int64) {
	if s, ok := g.shares[id]; ok {
		s.cancel(errShareEnded)
		delete(g.shares, id)
	}
}

// shareEventLocked records a guest's open or close for muster's next ask.
func (g *Gateway) shareEventLocked(id int64, action, preview string, port int) {
	if s, ok := g.shares[id]; ok {
		s.events = append(s.events, ShareEvent{Share: id, Action: action, Preview: preview, Port: port})
	}
}

// CheckShares asks muster, owner by owner (with a live token of theirs),
// which admitted shares are still live, and ends the rest; an expired share
// ends whatever muster says. A failed ask ends nothing (the expiry still
// does) and keeps the events for the next.
func (g *Gateway) CheckShares(ctx context.Context) {
	now := g.clock.Now()
	g.mu.Lock()
	byOwner := map[int64]*ShareCheck{}
	for id, s := range g.shares {
		if !now.Before(s.expires) {
			g.endShareLocked(id)
			continue
		}
		c := byOwner[s.owner]
		if c == nil {
			c = &ShareCheck{}
			byOwner[s.owner] = c
		}
		c.Shares = append(c.Shares, id)
		if s.inUse {
			c.InUse = append(c.InUse, id)
		}
		c.Events = append(c.Events, s.events...)
	}
	tokens := map[int64]string{}
	for i, ts := range g.tokens {
		if ts.verdict == SelfLive && tokens[ts.owner] == "" {
			tokens[ts.owner] = g.cfg.PluginTokens[i]
		}
	}
	g.mu.Unlock()
	for owner, c := range byOwner {
		sort.Slice(c.Shares, func(i, j int) bool { return c.Shares[i] < c.Shares[j] })
		tok := tokens[owner]
		if tok == "" {
			// No live token of the owner's: their previews close anyway
			// (CheckOwners); so do the shares.
			g.mu.Lock()
			for _, id := range c.Shares {
				g.endShareLocked(id)
			}
			g.mu.Unlock()
			continue
		}
		live, err := g.mc.CheckShares(ctx, tok, *c)
		if err != nil {
			g.log.Warn("share check failed", "owner", owner, "err", err.Error())
			continue
		}
		g.mu.Lock()
		for _, id := range c.Shares {
			s, ok := g.shares[id]
			if !ok {
				continue
			}
			s.events, s.inUse = nil, false
			if !live[id] {
				g.endShareLocked(id)
			}
		}
		g.mu.Unlock()
	}
}

// mintShareCookie is the signed value of a share cookie.
func (s signer) mintShareCookie(c shareClaim) (string, error) { return s.seal(kindShareCookie, c) }

// checkShareCookie is the claim v carries for preview and owner, if it is a
// share cookie signed with this key and not yet expired at now.
func (s signer) checkShareCookie(v, preview string, owner int64, now time.Time) (shareClaim, bool) {
	var c shareClaim
	if !s.open(kindShareCookie, v, &c) || c.Preview != preview || c.Owner != owner || c.Share <= 0 || now.Unix() >= c.Expires {
		return shareClaim{}, false
	}
	return c, true
}

// shareAdmitted reports whether r carries a share cookie for preview id (of
// owner) whose share is live and names this preview's window, with when it
// stops and the share's context (cut when the share ends). It marks the share
// in use.
func (g *Gateway) shareAdmitted(r *http.Request, id string, owner int64) (time.Time, context.Context, bool) {
	now := g.clock.Now()
	for _, ck := range r.Cookies() {
		if ck.Name != ShareCookie {
			continue
		}
		c, ok := g.sign.checkShareCookie(ck.Value, id, owner, now)
		if !ok {
			continue
		}
		g.mu.Lock()
		s, live := g.liveShareLocked(c.Share, now)
		p, open := g.previews[id]
		ok = live && open && p.OwnerID == s.owner && p.Host == s.host && p.Window == s.window
		if ok {
			s.inUse = true
		}
		g.mu.Unlock()
		if ok {
			exp := time.Unix(c.Expires, 0)
			if s.expires.Before(exp) {
				exp = s.expires
			}
			return exp, s.ctx, true
		}
	}
	return time.Time{}, nil, false
}

// shareCookieHeader is the Set-Cookie for a share cookie: the owner cookie's
// SameSite rule (ownerCookieHeader), under the share cookie's name.
func shareCookieHeader(value, secFetchDest string, ttl time.Duration) *http.Cookie {
	c := ownerCookieHeader(value, secFetchDest, ttl)
	c.Name = ShareCookie
	return c
}
