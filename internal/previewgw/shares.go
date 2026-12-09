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
//   - on a preview's origin, a SHARE COOKIE (SessionShareCookie, its own
//     name and signing kind), bound to the share, the preview and its owner, and expiring at
//     the share's expiry at the latest. 🔴 NEVER AN OWNER COOKIE: an entry
//     code minted from a share's page sets only a share cookie, and a share
//     cookie never passes checkOwnerCookie (another kind).
//
// Liveness is PULLED (plugins pull; muster never calls out): every ShareEvery
// the gateway asks muster, per owner, which of the shares it has admitted are
// still live (CheckShares), and tells muster nothing else: muster's audit
// rows of a holder's previews are its own (the hand-offs it mints). A share
// muster no longer answers live — revoked, expired, its window closed — is
// dead here: its pages and cookies are refused from then on, and every request
// and WebSocket it admitted is cut (its context). Bound: ShareEvery plus one
// answer from muster (TestARevokedShareIsCutWithinOneShareEvery).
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

// ShareCheck is one owner's ask: the shares to check.
type ShareCheck struct {
	Shares []int64 `json:"shares"`
}

// errShareEnded cuts what a share admitted once muster no longer answers it
// live, or it expired.
var errShareEnded = errors.New("previewgw: the session share ended")

// shareState is one share the gateway has admitted.
type shareState struct {
	owner                 int64
	host, session, window string
	// roles is every role muster has handed this share's holders: a
	// full-access share is held by its one account (full) and, apart, by
	// anyone watching it without an account (read), so one share id may be
	// admitted under both. A page token's role must be one of them.
	roles   map[string]bool
	expires time.Time
	ctx     context.Context
	cancel  context.CancelCauseFunc
}

// admitShareLocked records share id (from a redeemed hand-off), or finds it
// already recorded for this owner and window and adds role to it; false for
// one already dead, past its expiry, or recorded for another owner or window.
// An already recorded share keeps the expiry it was first admitted with.
func (g *Gateway) admitShareLocked(id, owner int64, host, session, window, role string, expires, now time.Time) bool {
	if id <= 0 || (role != ShareRead && role != ShareFull) || !now.Before(expires) {
		return false
	}
	if s, ok := g.shares[id]; ok {
		if s.ctx.Err() != nil || s.owner != owner || s.window != window {
			return false
		}
		s.roles[role] = true
		return true
	}
	ctx, cancel := context.WithCancelCause(g.ctx)
	g.shares[id] = &shareState{owner: owner, host: host, session: session, window: window, roles: map[string]bool{role: true}, expires: expires, ctx: ctx, cancel: cancel}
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

// CheckShares asks muster, owner by owner (with a live token of theirs),
// which admitted shares are still live, and ends the rest; an expired share
// ends whatever muster says. A failed ask ends nothing (the expiry still
// does).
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
			if _, ok := g.shares[id]; ok && !live[id] {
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
// stops, the share's context (cut when the share ends) and the share's id.
func (g *Gateway) shareAdmitted(r *http.Request, id string, owner int64) (time.Time, context.Context, int64, bool) {
	now := g.clock.Now()
	for _, ck := range r.Cookies() {
		if ck.Name != SessionShareCookie {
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
		g.mu.Unlock()
		if ok {
			exp := time.Unix(c.Expires, 0)
			if s.expires.Before(exp) {
				exp = s.expires
			}
			return exp, s.ctx, c.Share, true
		}
	}
	return time.Time{}, nil, 0, false
}

// shareCookieHeader is the Set-Cookie for a share cookie: the owner cookie's
// SameSite rule (ownerCookieHeader), under SessionShareCookie.
func shareCookieHeader(value, secFetchDest string, ttl time.Duration) *http.Cookie {
	c := ownerCookieHeader(value, secFetchDest, ttl)
	c.Name = SessionShareCookie
	return c
}
