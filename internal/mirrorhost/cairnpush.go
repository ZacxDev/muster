package mirrorhost

import (
	"context"
	"maps"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE HOST'S ARC PUSH (mirror/cairnarcs.go): this host reads the arc of each
// of its own Claude Code windows with the same reader the chief's live read
// uses (CairnReader), and pushes the WHOLE map to muster, so muster's
// fleet-wide reads show a cached line per session without asking any host.
//
// 🔴 ONLY WITH MUSTER_MIRROR_CAIRN ON, on a per-window v2 connection. Off,
// nothing here runs, no client is started and nothing is sent: the connection
// is exactly what it was.
//
// 🔴 BOUNDED. One read at a time (a round reads its windows one after
// another), each bounded by cairnReadTimeout and its calls by the reader's own
// call timeout, process group and host-wide concurrency bound — so the push
// never holds more than one of the reader's slots, and the chief's live reads
// keep the rest. A window is read when it first shows a Claude Code session
// (or a new one), and every window again on a cairnPushEvery timer that
// starts when the connection's first round ends and restarts only when a
// TIMED round ends (a new window's round does not move it). At most mirror.MaxCairnArcWindows windows are read, the first
// in listing order.
//
// 🔴 THE CACHE OUTLIVES A CONNECTION: a reconnect sends what this host last
// read (each entry carrying its read time, so its age shows) and reads only
// the windows it holds nothing for — a flapping connection never re-runs a
// whole round.

// cairnPushEvery is how often every window's arc is read again.
const cairnPushEvery = 10 * time.Minute

// arcCache is the arcs this host last read, by window id; it outlives each
// connection (Client.arcs).
type arcCache struct {
	mu sync.Mutex
	m  map[string]mirror.WindowArc
}

func (c *arcCache) get() map[string]mirror.WindowArc {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.m)
}

func (c *arcCache) set(m map[string]mirror.WindowArc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m = maps.Clone(m)
}

// arcPusher reads and pushes one connection's arcs.
type arcPusher struct {
	// read is the arc read of a session in a directory
	// (CairnReader.ReadMembership: no repo-arcs fallback).
	read func(ctx context.Context, sessionID, cwd string) mirror.CairnArc
	// cwd is a window's working directory, "" when it cannot be read.
	cwd func(ctx context.Context, session, window string) string
	// send writes one message to muster.
	send func(mirror.Msg) error
	// cache is the client's (outlives the connection).
	cache *arcCache
	// every is cairnPushEvery; readTimeout cairnReadTimeout (a test shortens
	// both).
	every, readTimeout time.Duration
	now                func() time.Time

	// sent is the map last sent on this connection (nil: none yet).
	sent map[string]mirror.WindowArc
	// rounds counts finished rounds (a test reads it).
	rounds int
}

// arcWindows is the windows whose arc is read: those listing a Claude Code
// session, the first mirror.MaxCairnArcWindows of them in listing order.
func arcWindows(windows []mirror.Window) []mirror.Window {
	var out []mirror.Window
	for _, w := range windows {
		if len(out) == mirror.MaxCairnArcWindows {
			break
		}
		if w.ClaudeSession != "" {
			out = append(out, w)
		}
	}
	return out
}

// run pushes until ctx ends or a send fails: first's cached arcs at once,
// then the windows it holds none for, then every window each p.every; each
// listing from windows reads the windows new in it.
func (p *arcPusher) run(ctx context.Context, first []mirror.Window, windows <-chan []mirror.Window) {
	cur := first
	if !p.flush(cur) {
		return
	}
	if !p.round(ctx, cur, false) {
		return
	}
	t := time.NewTimer(p.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ws := <-windows:
			cur = ws
			if !p.round(ctx, cur, false) {
				return
			}
		case <-t.C:
			if !p.round(ctx, cur, true) {
				return
			}
			t.Reset(p.every)
		}
	}
}

// round reads the arc of each of windows' Claude Code windows — all of them,
// or only those the cache holds nothing for (that session) — one at a time,
// then sends the map if it changed. false: ctx ended or the send failed.
func (p *arcPusher) round(ctx context.Context, windows []mirror.Window, all bool) bool {
	have := p.cache.get()
	if have == nil {
		have = map[string]mirror.WindowArc{}
	}
	for _, w := range arcWindows(windows) {
		if ctx.Err() != nil {
			return false
		}
		if e, ok := have[w.ID]; ok && e.Session == w.ClaudeSession && !all {
			continue
		}
		have[w.ID] = p.readOne(ctx, w)
	}
	if ctx.Err() != nil {
		return false
	}
	p.rounds++
	p.cache.set(mirror.NormalizeCairnArcs(have, windows))
	return p.flush(windows)
}

// readOne is window w's arc, read now, bounded by p.readTimeout.
func (p *arcPusher) readOne(ctx context.Context, w mirror.Window) mirror.WindowArc {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	cwd := strings.TrimSuffix(p.cwd(cctx, w.Session, w.ID), deletedSuffix)
	cancel()
	rctx, cancel := context.WithTimeout(ctx, p.readTimeout)
	defer cancel()
	a := p.read(rctx, w.ClaudeSession, cwd)
	a.ReadAt = p.now().UnixMilli()
	fa, n := mirror.FleetArc(a)
	return mirror.WindowArc{Session: w.ClaudeSession, Count: n, Arc: fa}
}

// flush sends the cache restricted to windows when it differs from what this
// connection last sent (an empty map once, to clear what was sent). false:
// the send failed.
func (p *arcPusher) flush(windows []mirror.Window) bool {
	m := mirror.NormalizeCairnArcs(p.cache.get(), windows)
	if p.sent == nil && len(m) == 0 {
		return true
	}
	if p.sent != nil && reflect.DeepEqual(p.sent, m) {
		return true
	}
	if err := p.send(mirror.Msg{Type: mirror.TypeCairnArcs, CairnArcs: m}); err != nil {
		return false
	}
	if m == nil {
		m = map[string]mirror.WindowArc{}
	}
	p.sent = m
	return true
}

// offerArcWindows hands the arc pusher the latest window list without ever
// blocking the refresh: a list it has not taken yet is replaced.
func offerArcWindows(ch chan []mirror.Window, windows []mirror.Window) {
	if ch == nil {
		return
	}
	w := append([]mirror.Window(nil), windows...)
	for {
		select {
		case ch <- w:
			return
		default:
		}
		select {
		case <-ch:
		default:
		}
	}
}

// pushArcs runs this connection's arc pusher (connect starts it only with
// the reader on, on a per-window v2 connection).
func (h *hostSide) pushArcs(first []mirror.Window) {
	cwd := func(ctx context.Context, session, window string) string {
		cr, ok := CwdResolverOf(h.c.cfg.Backend)
		if !ok {
			return ""
		}
		d, err := cr.WindowCwd(ctx, session, window)
		if err != nil {
			return ""
		}
		return d
	}
	// ReadMembership: the push never lists a no-arc session's repo arcs
	// (session_arc's fallback), which no fleet line shows.
	p := &arcPusher{read: h.c.cairn.ReadMembership, cwd: cwd, send: h.send, cache: h.c.arcs, every: cairnPushEvery,
		readTimeout: cairnReadTimeout, now: h.c.cairn.now}
	p.run(h.ctx, append([]mirror.Window(nil), first...), h.arcWindows)
}
