package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// PAGING FOR THE CHIEF'S FLEET READS (sessions_overview, fleet_list).
//
// 🔴 WHY. A chief asked sessions_overview{limit:40} seven times in one chat and
// got the same 20 sessions back each time: the answer stopped at its byte cap,
// said "10 more not shown", and offered no way to reach them, so the model
// asked again. Every list answer now says how many there are, how many it
// shows, and — when there are more — the cursor that returns the next page.
//
// 🔴 KEYSET, NOT OFFSET. A page is "the sessions after this one" in the
// list's order — newest-active first, then id — never "skip N". An offset
// shifts when any session ahead of it changes, so a page would repeat or skip
// rows; a keyset cursor names the last row shown. A session that becomes
// active while the chief pages moves AHEAD of the cursor, where a later page
// cannot list it: every later page names those (activeSinceFirstPage), so
// the pages together never miss a session that existed throughout.
//
// The cursor is opaque to the model (base64 of a small JSON): which tool
// wrote it, the last row's activity and id, the resolved view, and when the
// first page was read.
// ---------------------------------------------------------------------------

// pageKey is one row's place in a paged list: newest activity first (an
// unknown time last), then id.
type pageKey struct {
	At time.Time
	ID string
}

// pageBefore reports whether a sorts before b.
func pageBefore(a, b pageKey) bool {
	switch {
	case a.At.IsZero() != b.At.IsZero():
		return !a.At.IsZero() // a known time first
	case !a.At.Equal(b.At):
		return a.At.After(b.At)
	}
	return a.ID < b.ID
}

// sortPage sorts rows into page order by key.
func sortPage[T any](rows []T, key func(T) pageKey) {
	sort.SliceStable(rows, func(i, j int) bool { return pageBefore(key(rows[i]), key(rows[j])) })
}

// pageCursor is a list answer's next-page cursor.
type pageCursor struct {
	Tool string `json:"t"`
	// At is the last shown row's activity, Unix nanoseconds; 0 for unknown.
	At int64  `json:"a,omitempty"`
	ID string `json:"i"`
	// View is the view the first page resolved (compact or full).
	View string `json:"v"`
	// First is when the first page was read, Unix nanoseconds.
	First int64 `json:"f"`
}

func (c pageCursor) key() pageKey {
	k := pageKey{ID: c.ID}
	if c.At != 0 {
		k.At = time.Unix(0, c.At)
	}
	return k
}

func (c pageCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// nextPageCursor is the cursor of the page after the one whose last row is
// last: the first page's time carried from cur (now on the first page).
func nextPageCursor(tool string, last pageKey, view string, cur *pageCursor, now time.Time) string {
	c := pageCursor{Tool: tool, ID: last.ID, View: view, First: now.UnixNano()}
	if cur != nil && cur.First != 0 {
		c.First = cur.First
	}
	if !last.At.IsZero() {
		c.At = last.At.UnixNano()
	}
	return c.encode()
}

// errBadCursor is a cursor this tool did not write.
var errBadCursor = errors.New("cursor is not one this tool returned: leave it out for the first page, or pass next_cursor exactly as the last answer gave it")

// decodePageCursor reads s, a cursor tool returned ("" is the first page).
func decodePageCursor(tool, s string) (*pageCursor, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, errBadCursor
	}
	var c pageCursor
	if err := json.Unmarshal(b, &c); err != nil || c.Tool != tool || c.ID == "" {
		return nil, errBadCursor
	}
	return &c, nil
}

// pageStart is the index of the first of keys (in page order) after cur; 0
// for the first page.
func pageStart(keys []pageKey, cur *pageCursor) int {
	if cur == nil {
		return 0
	}
	k := cur.key()
	return sort.Search(len(keys), func(i int) bool { return pageBefore(k, keys[i]) })
}

// activeSinceFirstPage is the ids of keys[:start] — the rows a later page
// sorts ahead of its cursor — active after the first page was read: rows that
// may have moved there since, so no page lists them. nil on the first page.
func activeSinceFirstPage(keys []pageKey, start int, cur *pageCursor) []string {
	if cur == nil || cur.First == 0 {
		return nil
	}
	first := time.Unix(0, cur.First)
	var out []string
	for _, k := range keys[:start] {
		if k.At.After(first) {
			out = append(out, k.ID)
		}
	}
	return out
}

// Views of a paged list.
const (
	viewCompact = "compact"
	viewFull    = "full"
)

// resolveView is the view a page is drawn in: the one asked for, else the
// cursor's, else compact when the list is longer than fullUpTo.
func resolveView(asked string, cur *pageCursor, total, fullUpTo int) (string, error) {
	switch asked {
	case viewCompact, viewFull:
		return asked, nil
	case "":
	default:
		return "", errors.New("view is compact or full")
	}
	if cur != nil && (cur.View == viewCompact || cur.View == viewFull) {
		return cur.View, nil
	}
	if total > fullUpTo {
		return viewCompact, nil
	}
	return viewFull, nil
}

// pageMarker is a cut page's truncation line: how many are left, what this
// page shows, and how to get the next one. It starts with the count left, so
// it reads the same as the line it replaced.
func pageMarker(left, from, to, total int, cursor string) string {
	return strconv.Itoa(left) + " more session(s) not shown (this page shows " + strconv.Itoa(from) + "-" + strconv.Itoa(to) +
		" of " + strconv.Itoa(total) + "): call again with cursor \"" + cursor + "\" for the next page; the same call without it returns this page again"
}

// agoText is how long ago at was, tersely ("now", "12m", "3h", "2d");
// "unknown" for no time.
func agoText(at, now time.Time) string {
	if at.IsZero() {
		return "unknown"
	}
	d := now.Sub(at)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m ago"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h ago"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + "d ago"
}

// compactLine joins a compact row's parts, leaving out the empty ones.
func compactLine(parts ...string) string {
	kept := parts[:0:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, " | ")
}

// pagedListToolNote is what every paged list tool's description says about
// its pages: the answer's own words for a cut, and not to ask again.
const pagedListToolNote = "Paged and size-capped: the answer gives total (how many sessions match) and, when it shows only some, " +
	"truncated (\"N more session(s) not shown (this page shows 1-20 of 57) …\") and next_cursor — pass that as cursor for the next page. " +
	"Prefer the compact view, and never repeat a call with the same arguments: it returns the same page, not more."

// compactFocusRunes cuts a focus title in a compact row.
const compactFocusRunes = 80
