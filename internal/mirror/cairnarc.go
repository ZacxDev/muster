package mirror

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// THE CAIRN ARC OF A MIRRORED SESSION: which recorded work arc(s) a Claude Code
// session belongs to, read ON THE HOST by the host's own Cairn client.
//
// 🔴 THE HOST READS, MUSTER NEVER DOES. A session's store is chosen per call
// from the session's working directory by the client's own routes table, with
// the credential the host already holds for the user it runs as. So muster's
// server holds no Cairn credential and no store address, a chief's pod holds
// none either, and the store that answers is the one the session itself would
// write to — by construction, not by a second copy of the routing.
//
// 🔴 A REQUEST, NOT A FIELD OF THE WINDOW LIST (catalog.go's reason): muster
// asks for ONE window's arc when a chief reads a session (TypeCairnArc) and the
// host answers that request alone (TypeCairnArced). The fleet-wide reads use a
// host-pushed per-window map instead (cairnarcs.go); nothing here caches.
//
// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like Msg.CatalogReport: a
// host ADVERTISES it (Msg.CairnReport). An older host never does, so muster
// never asks it and answers CairnHostUnsupported; an older muster ignores the
// field and never asks.
//
// 🔴 A STATUS NEVER COLLAPSES "COULD NOT LOOK" INTO "NOTHING RECORDED". Only
// CairnFound and CairnNoArc are statements made after reading the store; every
// other status says nothing was read, and why.
//
// 🔴 EVERY STRING IN AN ANSWER IS TEXT PEOPLE AND AGENTS WROTE INTO THE STORE.
// NormalizeCairnArc — applied by both halves — drops control characters and
// bounds every field; muster hands it to a chief only fenced as data.

const (
	// TypeCairnArc (muster → host): read the arc(s) of the Claude Code session
	// Gen, running in Session/Window, by ID.
	TypeCairnArc = "cairn-arc"
	// TypeCairnArced (host → muster): the answer to cairn-arc ID — Msg.CairnArc,
	// or Msg.Error.
	TypeCairnArced = "cairn-arced"
)

// The statuses of a CairnArc. The first two are the only ones that read the
// store; the rest each name why nothing was read.
const (
	// CairnFound: the store answered and lists the session in Arcs.
	CairnFound = "found"
	// CairnNoArc: the store answered and no arc visible to the host's
	// credential lists the session. Recent then holds the repo's most recently
	// updated arcs — never "this session's" arcs.
	CairnNoArc = "no-arc"
	// CairnNotVisible: no window of the caller's own shows the session (or it
	// is not a Claude Code session) — the same answer for unknown and for
	// another owner's, so an id cannot be probed.
	CairnNotVisible = "not-visible"
	// CairnHostOffline: the session's host is not connected; nothing was read.
	CairnHostOffline = "host-offline"
	// CairnHostUnsupported: the host's muster-mirror predates the arc read.
	CairnHostUnsupported = "host-unsupported"
	// CairnDisabled: the host's muster-mirror runs without the arc read
	// (MUSTER_MIRROR_CAIRN is off there).
	CairnDisabled = "cairn-disabled"
	// CairnMissing: the host has no Cairn client to run.
	CairnMissing = "cairn-missing"
	// CairnScopeUnrouted: the client refused because the session's repo maps
	// to no store on that host (its exit 11).
	CairnScopeUnrouted = "scope-unrouted"
	// CairnUnreachable: the client could not read the store (its exit 3:
	// unreachable, refused credential, unavailable store), or did not answer
	// in time.
	CairnUnreachable = "cairn-unreachable"
	// CairnError: anything else — a usage refusal, a malformed answer, a store
	// that keeps no arcs, an unknown exit.
	CairnError = "cairn-error"
)

// CairnStatuses is every status, in the order above.
var CairnStatuses = []string{CairnFound, CairnNoArc, CairnNotVisible, CairnHostOffline, CairnHostUnsupported,
	CairnDisabled, CairnMissing, CairnScopeUnrouted, CairnUnreachable, CairnError}

// CairnStatusRead reports whether status is a statement made after reading the
// store (found, no-arc); every other status means nothing was read.
func CairnStatusRead(status string) bool { return status == CairnFound || status == CairnNoArc }

// The answer's bounds. Each is a property of the wire, so both halves read them.
const (
	// MaxCairnArcs bounds the memberships an answer carries.
	MaxCairnArcs = 8
	// MaxCairnRecent bounds the no-arc fallback's recent arcs.
	MaxCairnRecent = 3
	// MaxCairnItems bounds each arc's state-now and next-step heads.
	MaxCairnItems = 3
	// MaxCairnItemRunes bounds one state-now or next-step item, in runes.
	MaxCairnItemRunes = 300
	// MaxCairnDetailRunes bounds the answer's Detail, in runes.
	MaxCairnDetailRunes = 300
)

// cairnNamePattern is a scope or slug as the store spells it: a URL path
// component.
var cairnNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// ValidCairnName reports whether s is a scope or slug the wire carries.
func ValidCairnName(s string) bool { return cairnNamePattern.MatchString(s) }

// cairnDatePattern is the date a store states: RFC 3339, as written.
var cairnDatePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}([T ][0-9:.]+(Z|[+-][0-9]{2}:?[0-9]{2})?)?$`)

// The reasons a read listing is empty (CairnArc.RecentNone), as the store
// states them.
const (
	CairnNoneRegistered = "no-arc-registered"
	CairnNoneVisible    = "scope-absent"
)

// The sources of a CairnArcItem's Date.
const (
	// CairnDateSummaryCommit: the arc summary's own commit date — the date a
	// claim in it is cited by.
	CairnDateSummaryCommit = "summary-commit"
	// CairnDateRegistered: when the store recorded the latest registration.
	CairnDateRegistered = "registered"
)

// CairnArcItem is one arc: its key, status, the member's role (memberships
// only) and the head of its summary, with the date it is cited by.
type CairnArcItem struct {
	Home   string `json:"home"`
	Slug   string `json:"slug"`
	Status string `json:"status,omitempty"`
	// Role is the session's role in the arc; "" for a recent arc (the
	// session is not a member of those).
	Role string `json:"role,omitempty"`
	// StateNow / NextSteps are the heads of the summary's lists, in the
	// store's order; the counts are the lists' full lengths.
	StateNow       []string `json:"stateNow,omitempty"`
	StateNowCount  int      `json:"stateNowCount,omitempty"`
	NextSteps      []string `json:"nextSteps,omitempty"`
	NextStepsCount int      `json:"nextStepsCount,omitempty"`
	// Commit is the summary's source commit, as stated.
	Commit string `json:"commit,omitempty"`
	// Date is the date the item is cited by (and sorted by, for a recent
	// arc); DateSource says which date it is (CairnDate*). "" when the store
	// stated none.
	Date       string `json:"date,omitempty"`
	DateSource string `json:"dateSource,omitempty"`
}

// CairnArc is the host's answer for one session.
type CairnArc struct {
	Status string `json:"status"`
	// Detail is the host's own words on a status that read nothing (an exit
	// code, a timeout); "" otherwise.
	Detail string `json:"detail,omitempty"`
	// Arcs are the session's arcs (CairnFound).
	Arcs []CairnArcItem `json:"arcs,omitempty"`
	// Recent are the session's repo's most recently registered arcs, newest
	// first, as the store ordered them (CairnNoArc only).
	Recent []CairnArcItem `json:"recent,omitempty"`
	// RecentStatus is "" when the repo's arcs were read — listed, or the store
	// said it holds none for the repo — else why they were NOT read. Only an
	// empty RecentStatus lets an empty Recent mean "no registered arc".
	RecentStatus string `json:"recentStatus,omitempty"`
	// RecentNone is why a READ listing is empty: CairnNoneRegistered (the
	// store holds no arc for the repo) or CairnNoneVisible (the repo's scope
	// is absent OR not readable with the host's credential — the store does
	// not say which). "" otherwise.
	RecentNone string `json:"recentNone,omitempty"`
	// Damaged: a store said a record could not be read, so an arc registered
	// only by it may be missing from what was listed.
	Damaged bool `json:"damaged,omitempty"`
	// ReadAt is when the host read it (Unix milliseconds).
	ReadAt int64 `json:"readAt,omitempty"`
}

// NormalizeCairnArc is a as the tunnel carries it. Both halves apply it.
//
//   - an unknown status becomes CairnError;
//   - an item with an invalid home or slug is dropped, as is an unknown date
//     source or a date that is not one;
//   - every text field is CleanText'd and bounded, the lists capped;
//   - Arcs is kept only for CairnFound, Recent only for CairnNoArc.
func NormalizeCairnArc(a CairnArc) CairnArc {
	out := CairnArc{Status: a.Status, ReadAt: max(a.ReadAt, 0), Damaged: a.Damaged}
	if !slices.Contains(CairnStatuses, out.Status) {
		out.Status = CairnError
	}
	out.Detail = CleanText(a.Detail, MaxCairnDetailRunes)
	switch out.Status {
	case CairnFound:
		out.Arcs = normalizeCairnItems(a.Arcs, MaxCairnArcs, true)
		if len(out.Arcs) == 0 {
			// A found answer naming no arc is not a found answer.
			return CairnArc{Status: CairnError, Detail: "the host's answer named no arc", ReadAt: out.ReadAt}
		}
	case CairnNoArc:
		out.Recent = normalizeCairnItems(a.Recent, MaxCairnRecent, false)
		if a.RecentStatus != "" {
			out.RecentStatus = a.RecentStatus
			if !slices.Contains(CairnStatuses, out.RecentStatus) || CairnStatusRead(out.RecentStatus) {
				out.RecentStatus = CairnError
			}
			out.Recent = nil
		}
		if out.RecentStatus == "" && (a.RecentNone == CairnNoneRegistered || a.RecentNone == CairnNoneVisible) {
			out.RecentNone, out.Recent = a.RecentNone, nil
		}
	}
	return out
}

func normalizeCairnItems(in []CairnArcItem, limit int, member bool) []CairnArcItem {
	var out []CairnArcItem
	for _, it := range in {
		if len(out) == limit {
			break
		}
		if !ValidCairnName(it.Home) || !ValidCairnName(it.Slug) {
			continue
		}
		n := CairnArcItem{Home: it.Home, Slug: it.Slug, Status: CleanText(it.Status, 32),
			StateNow: cleanCairnItems(it.StateNow), NextSteps: cleanCairnItems(it.NextSteps),
			Commit: CleanText(it.Commit, 64)}
		if member {
			n.Role = CleanText(it.Role, 32)
		}
		n.StateNowCount = max(it.StateNowCount, len(n.StateNow))
		n.NextStepsCount = max(it.NextStepsCount, len(n.NextSteps))
		switch it.DateSource {
		case CairnDateSummaryCommit, CairnDateRegistered:
			if cairnDatePattern.MatchString(it.Date) {
				n.Date, n.DateSource = it.Date, it.DateSource
			}
		}
		out = append(out, n)
	}
	return out
}

func cleanCairnItems(in []string) []string {
	var out []string
	for _, s := range in {
		if len(out) == MaxCairnItems {
			break
		}
		if c := CleanText(s, MaxCairnItemRunes); c != "" {
			out = append(out, c)
		}
	}
	return out
}

// The arc read's refusals.
var (
	// ErrCairnUnsupported: the host did not advertise the arc read.
	ErrCairnUnsupported = errors.New("mirror: this host's muster-mirror does not read Cairn arcs; upgrade it")
	// ErrCairnRefused wraps the host's own reason for not answering.
	ErrCairnRefused = errors.New("mirror: the host did not read the session's arc")
	// ErrCairnTimeout: the host did not answer in time.
	ErrCairnTimeout = errors.New("mirror: the host did not answer the arc read in time")
)

// cairnTimeout bounds how long an arc read waits for the host: the host's own
// budget for its client calls (a few seconds each) and a margin.
const cairnTimeout = 20 * time.Second

// cairnAnswer is a host's cairn-arced message, as the waiting request gets it.
type cairnAnswer struct {
	a   CairnArc
	err error
}

// CairnArc asks owner's host for the arc(s) of the Claude Code session
// claudeSession, running in one window of session (its tmux window id; "" =
// the session's active window), and waits for the answer.
//
// 🔴 owner IS THE CALLER'S OWN USER: the lookup is keyed by (owner, host), so
// another owner's host answers ErrHostOffline exactly as one that does not
// exist — and nothing is ever asked of it.
func (h *Hub) CairnArc(ctx context.Context, owner int64, host, session, window, claudeSession string) (_ CairnArc, err error) {
	ctx, done := hubOp(ctx, "cairn_arc")
	defer func() { done(err) }()
	hc, windowID, err := h.lookupClaude(owner, host, session, window)
	if err != nil {
		return CairnArc{}, err
	}
	if !hc.cairnReport {
		return CairnArc{}, fmt.Errorf("%w (host %q)", ErrCairnUnsupported, host)
	}
	hc.mu.Lock()
	hc.next++
	id := hc.next
	ch := make(chan cairnAnswer, 1)
	hc.cairnArcs[id] = ch
	hc.mu.Unlock()
	defer func() {
		hc.mu.Lock()
		delete(hc.cairnArcs, id)
		hc.mu.Unlock()
	}()
	if err := writeJSON(ctx, hc.ws, Msg{Type: TypeCairnArc, ID: id, Session: session, Window: windowID, Gen: claudeSession}); err != nil {
		return CairnArc{}, fmt.Errorf("mirror: ask the host for the session's arc: %w", err)
	}
	t := time.NewTimer(cairnTimeout)
	defer t.Stop()
	select {
	case a := <-ch:
		return a.a, a.err
	case <-ctx.Done():
		return CairnArc{}, ctx.Err()
	case <-t.C:
		return CairnArc{}, ErrCairnTimeout
	}
}

// cairnArced hands the host's answer to the request waiting on id —
// normalised again here, whatever the host did.
func (hc *hostConn) cairnArced(m Msg) {
	hc.mu.Lock()
	ch := hc.cairnArcs[m.ID]
	delete(hc.cairnArcs, m.ID)
	hc.mu.Unlock()
	if ch == nil {
		return
	}
	if m.Error != "" {
		ch <- cairnAnswer{err: fmt.Errorf("%w: %s", ErrCairnRefused, CleanText(m.Error, 200))}
		return
	}
	var a CairnArc
	if m.CairnArc != nil {
		a = *m.CairnArc
	} else {
		a = CairnArc{Status: CairnError, Detail: "the host sent no answer"}
	}
	ch <- cairnAnswer{a: NormalizeCairnArc(a)}
}
