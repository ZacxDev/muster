package mirror

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// THE CAIRN SEARCH OF A MIRRORED SESSION'S STORE: the hunks of the entries in
// ONE Claude Code session's repo's store that match a query, read ON THE HOST
// by the host's own Cairn client (`cairn search --json --repo <cwd> -- <query>`)
// — the arc read's twin (cairnarc.go), with its rules:
//
// 🔴 THE HOST READS, MUSTER NEVER DOES: the store is the one the client's own
// routes table picks for the session's working directory, with the credential
// the host already holds. muster holds neither.
//
// 🔴 A CAPABILITY OF ITS OWN (Msg.CairnSearchReport), NOT THE ARC READ'S: a host
// that answers arc reads but predates the search never advertises it, so it is
// never sent a request it would ignore (and time out on); it answers
// CairnHostUnsupported. Backward-compatible both ways.
//
// 🔴 ENTRIES ONLY: no transcript search (`cairn log`) is ever run.
//
// 🔴 THE QUERY IS AN ARGUMENT, NEVER A SHELL WORD: it travels as its own argv
// element after `--`, and both halves validate it (ValidCairnSearchQuery).
//
// 🔴 A STATUS NEVER COLLAPSES "COULD NOT LOOK" INTO "NOTHING FOUND": only
// CairnHits and CairnNoHits are statements made after reading (live, or the
// client's cache — ServedFrom says which); every other status says nothing
// was read, and why.
//
// 🔴 EVERY STRING IN A HUNK IS TEXT PEOPLE AND AGENTS WROTE INTO THE STORE.
// NormalizeCairnSearch — applied by both halves — drops control characters and
// bounds every field; muster screens each field and hands the answer to a
// chief only fenced as data.

const (
	// TypeCairnSearch (muster → host): search the store of the Claude Code
	// session Gen, running in Session/Window, for CairnQuery, by ID.
	TypeCairnSearch = "cairn-search"
	// TypeCairnSearched (host → muster): the answer to cairn-search ID —
	// Msg.CairnSearch, or Msg.Error.
	TypeCairnSearched = "cairn-searched"
)

// The search's own statuses; every other status is the arc read's (Cairn*),
// with the same meaning.
const (
	// CairnHits: the client served the search and it matched at least one hunk.
	CairnHits = "hits"
	// CairnNoHits: the client served the search and nothing matched.
	CairnNoHits = "no-hits"
	// CairnTooOld: the host's Cairn client predates `search --json`.
	CairnTooOld = "cairn-too-old"
	// CairnSearchScopeAbsent: the store holds no scope for the session's repo
	// that the host's credential can read — absent, or not readable: the store
	// does not say which (its `scope-absent`). Nothing was searched.
	CairnSearchScopeAbsent = "scope-absent"
	// CairnSearchScopeUnreadable: the store answered, but no entry in the
	// scope could be parsed (its `search-unreadable`, exit 3 with a document).
	// Nothing was searched.
	CairnSearchScopeUnreadable = "scope-unreadable"
)

// CairnSearchStatuses is every status a search answer may carry.
var CairnSearchStatuses = []string{CairnHits, CairnNoHits, CairnNotVisible, CairnHostOffline, CairnHostUnsupported,
	CairnDisabled, CairnMissing, CairnTooOld, CairnScopeUnrouted, CairnSearchScopeAbsent, CairnSearchScopeUnreadable,
	CairnUnreachable, CairnError}

// CairnSearchRead reports whether status is a statement made after reading
// (hits, no-hits); every other status means nothing was read.
func CairnSearchRead(status string) bool { return status == CairnHits || status == CairnNoHits }

// Where a read answer was served from, as the client states it.
const (
	CairnServedLive  = "live"
	CairnServedCache = "cache"
)

// The search's bounds. Each is a property of the wire, so both halves read them.
const (
	// MaxCairnSearchQueryBytes bounds a query, in bytes.
	MaxCairnSearchQueryBytes = 200
	// MaxCairnSearchHunks bounds the hunks an answer carries: the highest
	// scored, the rest counted in Matched.
	MaxCairnSearchHunks = 40
	// MaxCairnHunkTextRunes bounds one hunk's text, in runes.
	MaxCairnHunkTextRunes = 1000
	// maxCairnHunkFieldRunes bounds a hunk's entry, heading, path and session.
	maxCairnHunkFieldRunes = 300
	// maxCairnHunkWordRunes bounds a hunk's kind and sensitivity.
	maxCairnHunkWordRunes = 32
)

// CairnHunk is one matching hunk, as the client states it.
type CairnHunk struct {
	Entry     string  `json:"entry"`
	Heading   string  `json:"heading,omitempty"`
	Path      string  `json:"path,omitempty"`
	LineStart int     `json:"lineStart,omitempty"`
	LineEnd   int     `json:"lineEnd,omitempty"`
	Score     float64 `json:"score"`
	Kind      string  `json:"kind,omitempty"`
	// Sensitivity is the hunk's sensitivity; SensitivityDeclared says whether
	// the entry declared it (false: the store's default applies).
	// DeclaredSensitivity names a marker the entry declared that the store
	// did not know and overrode with Sensitivity; "" otherwise.
	Sensitivity         string `json:"sensitivity,omitempty"`
	SensitivityDeclared bool   `json:"sensitivityDeclared,omitempty"`
	DeclaredSensitivity string `json:"declaredSensitivity,omitempty"`
	Text                string `json:"text,omitempty"`
	// Session is the session that wrote the entry, when the store says.
	Session string `json:"session,omitempty"`
}

// CairnSearch is the host's answer for one search.
type CairnSearch struct {
	Status string `json:"status"`
	// Detail is the host's own words on a status that read nothing; "".
	Detail string `json:"detail,omitempty"`
	// ServedFrom is CairnServedLive or CairnServedCache (read answers only).
	ServedFrom string `json:"servedFrom,omitempty"`
	// Threshold, EntriesSearched and HunksTotal are the client's own figures,
	// as stated.
	Threshold       float64 `json:"threshold,omitempty"`
	EntriesSearched int     `json:"entriesSearched,omitempty"`
	HunksTotal      int     `json:"hunksTotal,omitempty"`
	// Matched is how many hunks the client returned; Hunks the highest scored
	// of them (at most MaxCairnSearchHunks), highest first.
	Matched int         `json:"matched,omitempty"`
	Hunks   []CairnHunk `json:"hunks,omitempty"`
	// Malformed is how many entries in the scope the client could not read:
	// a read answer with Malformed > 0 is PARTIAL.
	Malformed int `json:"malformed,omitempty"`
	// StateDetail is the client's own words on a cache answer (why, and how
	// stale); "" otherwise.
	StateDetail string `json:"stateDetail,omitempty"`
	// ReadAt is when the host read it (Unix milliseconds).
	ReadAt int64 `json:"readAt,omitempty"`
}

// The query refusals, as both halves say them.
const (
	CairnQueryEmpty   = "query is required: the words to search the session's store for"
	CairnQueryTooLong = "query must be at most 200 bytes"
	CairnQueryInvalid = "query must be valid UTF-8 text"
)

// ValidCairnSearchQuery is "" when q may be searched for, else why not: it is
// non-empty after trimming, at most MaxCairnSearchQueryBytes, valid UTF-8,
// and carries no control or invisible character (newline and tab included:
// a query is one line). q is NOT trimmed for the caller.
func ValidCairnSearchQuery(q string) string {
	if strings.TrimSpace(q) == "" {
		return CairnQueryEmpty
	}
	if len(q) > MaxCairnSearchQueryBytes {
		return CairnQueryTooLong
	}
	if !utf8.ValidString(q) {
		return CairnQueryInvalid
	}
	for i, r := range q {
		if r == ' ' {
			continue
		}
		if !unicode.IsGraphic(r) || unicode.Is(unicode.Zs, r) || unicode.Is(unicode.Variation_Selector, r) ||
			unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) {
			return fmt.Sprintf("query may not carry a control or invisible character (U+%04X at byte %d)", r, i)
		}
	}
	return ""
}

// NormalizeCairnSearch is s as the tunnel carries it. Both halves apply it.
//
//   - an unknown status becomes CairnError; a read status with an unknown
//     ServedFrom becomes CairnError too (cache and live must be told apart);
//   - hunks are kept for a read answer only, sorted highest score first
//     (stable), capped at MaxCairnSearchHunks, every text field CleanText'd
//     and bounded, a hunk with no entry dropped;
//   - CairnHits with no hunk is not hits; CairnNoHits carries none;
//   - Matched is at least the hunks carried.
func NormalizeCairnSearch(s CairnSearch) CairnSearch {
	out := CairnSearch{Status: s.Status, ReadAt: max(s.ReadAt, 0), Detail: CleanText(s.Detail, MaxCairnDetailRunes)}
	if !slices.Contains(CairnSearchStatuses, out.Status) {
		out.Status = CairnError
	}
	if out.Status == CairnSearchScopeUnreadable {
		out.Malformed = max(s.Malformed, 0)
	}
	if !CairnSearchRead(out.Status) {
		return out
	}
	if s.ServedFrom != CairnServedLive && s.ServedFrom != CairnServedCache {
		return CairnSearch{Status: CairnError, Detail: "the host's answer did not say whether it was served live or from cache", ReadAt: out.ReadAt}
	}
	out.Detail = ""
	out.ServedFrom = s.ServedFrom
	out.Malformed = max(s.Malformed, 0)
	if out.ServedFrom == CairnServedCache {
		out.StateDetail = CleanText(s.StateDetail, MaxCairnDetailRunes)
	}
	out.Threshold = finite(s.Threshold)
	out.EntriesSearched, out.HunksTotal = max(s.EntriesSearched, 0), max(s.HunksTotal, 0)
	if out.Status == CairnHits {
		for _, h := range s.Hunks {
			if n, ok := normalizeCairnHunk(h); ok {
				out.Hunks = append(out.Hunks, n)
			}
		}
		slices.SortStableFunc(out.Hunks, func(a, b CairnHunk) int { return cmp.Compare(b.Score, a.Score) })
		if len(out.Hunks) > MaxCairnSearchHunks {
			out.Hunks = out.Hunks[:MaxCairnSearchHunks]
		}
		if len(out.Hunks) == 0 {
			return CairnSearch{Status: CairnError, Detail: "the host's answer said hits and carried none", ReadAt: out.ReadAt}
		}
		out.Matched = max(s.Matched, len(out.Hunks))
	}
	return out
}

func normalizeCairnHunk(h CairnHunk) (CairnHunk, bool) {
	n := CairnHunk{
		Entry:       CleanText(h.Entry, maxCairnHunkFieldRunes),
		Heading:     CleanText(h.Heading, maxCairnHunkFieldRunes),
		Path:        CleanText(h.Path, maxCairnHunkFieldRunes),
		LineStart:   max(h.LineStart, 0),
		LineEnd:     max(h.LineEnd, 0),
		Score:       finite(h.Score),
		Kind:        CleanText(h.Kind, maxCairnHunkWordRunes),
		Sensitivity: CleanText(h.Sensitivity, maxCairnHunkWordRunes), SensitivityDeclared: h.SensitivityDeclared,
		DeclaredSensitivity: CleanText(h.DeclaredSensitivity, maxCairnHunkWordRunes),
		Text:                CleanText(h.Text, MaxCairnHunkTextRunes),
		Session:             CleanText(h.Session, maxCairnHunkFieldRunes),
	}
	if n.LineEnd < n.LineStart {
		n.LineEnd = n.LineStart
	}
	return n, n.Entry != ""
}

// finite is f, or 0 for NaN and the infinities (which JSON cannot carry).
func finite(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

// The search's refusals.
var (
	// ErrCairnSearchUnsupported: the host did not advertise the search.
	ErrCairnSearchUnsupported = errors.New("mirror: this host's muster-mirror does not search Cairn; upgrade it")
	// ErrCairnSearchRefused wraps the host's own reason for not answering.
	ErrCairnSearchRefused = errors.New("mirror: the host did not search the session's store")
	// ErrCairnSearchTimeout: the host did not answer in time.
	ErrCairnSearchTimeout = errors.New("mirror: the host did not answer the search in time")
	// ErrCairnSearchQuery: the query is not one ValidCairnSearchQuery allows;
	// nothing was sent.
	ErrCairnSearchQuery = errors.New("mirror: the search query is refused")
)

// cairnSearchAnswer is a host's cairn-searched message, as the waiting
// request gets it.
type cairnSearchAnswer struct {
	s   CairnSearch
	err error
}

// CairnSearch asks owner's host to search the store of the Claude Code
// session claudeSession, running in one window of session ("" = the active
// window), for query, and waits for the answer. Owner-bound like CairnArc.
func (h *Hub) CairnSearch(ctx context.Context, owner int64, host, session, window, claudeSession, query string) (_ CairnSearch, err error) {
	ctx, done := hubOp(ctx, "cairn_search")
	defer func() { done(err) }()
	if why := ValidCairnSearchQuery(query); why != "" {
		return CairnSearch{}, fmt.Errorf("%w: %s", ErrCairnSearchQuery, why)
	}
	hc, windowID, err := h.lookupClaude(owner, host, session, window)
	if err != nil {
		return CairnSearch{}, err
	}
	if !hc.cairnSearchReport {
		return CairnSearch{}, fmt.Errorf("%w (host %q)", ErrCairnSearchUnsupported, host)
	}
	hc.mu.Lock()
	hc.next++
	id := hc.next
	ch := make(chan cairnSearchAnswer, 1)
	hc.cairnSearches[id] = ch
	hc.mu.Unlock()
	defer func() {
		hc.mu.Lock()
		delete(hc.cairnSearches, id)
		hc.mu.Unlock()
	}()
	if err := writeJSON(ctx, hc.ws, Msg{Type: TypeCairnSearch, ID: id, Session: session, Window: windowID, Gen: claudeSession, CairnQuery: query}); err != nil {
		return CairnSearch{}, fmt.Errorf("mirror: ask the host to search the session's store: %w", err)
	}
	t := time.NewTimer(cairnTimeout)
	defer t.Stop()
	select {
	case a := <-ch:
		return a.s, a.err
	case <-ctx.Done():
		return CairnSearch{}, ctx.Err()
	case <-t.C:
		return CairnSearch{}, ErrCairnSearchTimeout
	}
}

// cairnSearched hands the host's answer to the request waiting on id —
// normalised again here, whatever the host did.
func (hc *hostConn) cairnSearched(m Msg) {
	hc.mu.Lock()
	ch := hc.cairnSearches[m.ID]
	delete(hc.cairnSearches, m.ID)
	hc.mu.Unlock()
	if ch == nil {
		return
	}
	if m.Error != "" {
		ch <- cairnSearchAnswer{err: fmt.Errorf("%w: %s", ErrCairnSearchRefused, CleanText(m.Error, 200))}
		return
	}
	s := CairnSearch{Status: CairnError, Detail: "the host sent no answer"}
	if m.CairnSearch != nil {
		s = *m.CairnSearch
	}
	ch <- cairnSearchAnswer{s: NormalizeCairnSearch(s)}
}
