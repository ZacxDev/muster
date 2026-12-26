// Package errlog is THE ERROR LOG: one table (error_events, migration 0258)
// of the errors this install has hit, grouped by a fingerprint so a repeat is
// a count, never another row (docs/errors.md).
//
// Every install keeps it, on by default, and it never leaves the machine on
// its own: an admin reads it on the Errors page (/errors) and with `muster
// errors list`, and `muster errors export` writes a redacted bundle an
// operator may send on by hand.
//
// 🔴 CAPTURED AT CHOKEPOINTS, NEVER BY READING LOG LINES. An event is handed
// in by the code that saw the failure, with a stable Kind: an HTTP handler's
// panic and a 5xx response (internal/api's recoverMiddleware and accessLog), a
// background goroutine's or job's panic (safeGo, Supervise, the job
// runners), a muster-mirror's own report over its tunnel (mirror.TypeHostError),
// an uncaught error on one of muster's own pages (POST /telemetry/errors), a
// failed answer attempt's SUMMARY (its reason only: the attempt itself is the
// answer-attempt log's, internal/askattempt), and a boot step that failed
// without stopping the server.
//
// 🔴 NEVER CONTENT. An event carries a kind, a message, a code location and
// versions: never a prompt, a transcript, a question or an answer, a token or
// a request body. Every caller hands in an error's own text, and THE STORE,
// the one writer, redacts it (redact.Secrets) and caps it (MaxMessage) before
// it is written (prepare), so no caller can store it raw — askattempt's
// Snapshot rule.
//
// 🔴 ONE ROW PER (fingerprint, versions, origin), COUNTED. The fingerprint is
// the kind, the message with its ids, numbers, paths, addresses and quoted
// values stripped (Normalise), and the code location: the same failure on a
// different window or request is the same group. A row is kept RowTTL after
// it was last seen, and the table holds at most MaxRows: past that a new row
// is folded into one overflow row, never written.
package errlog

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/redact"
)

// The sources (error_events.source): which side saw the error.
const (
	// SourceServer: muster-server itself (a handler, a boot step, a loop).
	SourceServer = "server"
	// SourceMirror: a host's muster-mirror, reported over its tunnel, or a
	// failure the server saw on a host's behalf (an answer typed there).
	SourceMirror = "mirror"
	// SourceBrowser: one of muster's own pages, in a signed-in browser.
	SourceBrowser = "browser"
	// SourceJob: a background job or loop of the server's.
	SourceJob = "job"
)

// Sources is every source, in the order the page lists them.
var Sources = []string{SourceServer, SourceMirror, SourceBrowser, SourceJob}

// ValidSource reports whether s is one of Sources.
func ValidSource(s string) bool {
	for _, v := range Sources {
		if v == s {
			return true
		}
	}
	return false
}

// The bounds of a row's columns (each also a CHECK in 0258).
const (
	MaxMessage  = 2000
	MaxLocation = 200
	MaxVersion  = 64
	MaxOrigin   = 200
)

// MaxRows bounds the table: a new row past it is counted into its source's
// overflow row (KindOverflow) instead.
const MaxRows = 5000

// SourceRows bounds each source's rows, and OriginRows each origin's (a
// mirror host, a browser's user), so that a flood from a browser or a
// connected computer can never take the server's own room: the server's rows
// may fill what the others leave, and the others together leave it at least
// MaxRows - 1000 - 1500 - 1000 = 1500.
var SourceRows = map[string]int{SourceServer: MaxRows, SourceJob: 1000, SourceMirror: 1500, SourceBrowser: 1000}

// OriginRows bounds the rows of one origin.
const OriginRows = 250

// Bounds is the room a new row needs: fewer than Total rows in the table,
// Source of its source, Origin of its origin (when it has one).
type Bounds struct{ Total, Source, Origin int }

// boundsOf is a new row's bounds by its source.
func boundsOf(source string) Bounds {
	return Bounds{Total: MaxRows, Source: SourceRows[source], Origin: OriginRows}
}

// overflowBounds lets each source's one overflow row past every bound.
var overflowBounds = Bounds{Total: MaxRows + len(Sources), Source: MaxRows + 1, Origin: MaxRows + 1}

// KindOverflow is the one row the events past MaxRows are counted into.
const KindOverflow = "errlog.overflow"

// RowTTL: a row is deleted RowTTL after it was LAST seen (Store.Prune).
const RowTTL = 30 * 24 * time.Hour

// kindPattern is what a kind may be: a stable code, lowercase, dotted.
var kindPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

// ValidKind reports whether k is a well-formed kind.
func ValidKind(k string) bool { return kindPattern.MatchString(k) }

// Event is one error as a chokepoint hands it in.
type Event struct {
	// At is when it happened (zero: now).
	At time.Time
	// Source is one of the Source constants; Kind a stable code
	// (ValidKind), e.g. "http.panic", "http.500", "mirror.connect".
	Source, Kind string
	// Message is the error's own text. The store redacts and caps it.
	Message string
	// Location is where in the code it happened: a function name, a route
	// pattern, a script's file. Never a request's own path.
	Location string
	// Version is this muster's build; MirrorVersion and ClaudeVersion the
	// host's muster-mirror and Claude Code, for a mirror event, when known.
	Version, MirrorVersion, ClaudeVersion string
	// Origin is the mirror host's name for a mirror event, the poster ("user
	// <id>") for a browser one, "" otherwise: each origin is held to
	// OriginRows. It stays on this install (the export leaves it out).
	Origin string
	// Count is how many times it happened (0 is 1): a host's report or a
	// recorder's coalesced batch counts repeats.
	Count int64
}

// Row is one row of error_events: one fingerprint at one set of versions
// and origin.
type Row struct {
	ID          int64
	Fingerprint string
	Source      string
	Kind        string
	Location    string
	// Message is the latest occurrence's, redacted and capped.
	Message                               string
	Version, MirrorVersion, ClaudeVersion string
	Origin                                string
	Count                                 int64
	FirstSeen, LastSeen                   time.Time
	// WrittenAt is when the row was last WRITTEN (the server's clock, never
	// an event's): what a report's cursor reads.
	WrittenAt time.Time
}

// Group is every row of one fingerprint (the Errors page's line).
type Group struct {
	Fingerprint    string
	Source, Kind   string
	Location       string
	Message        string // the latest row's
	Count          int64
	FirstSeen      time.Time
	LastSeen       time.Time
	Versions       []string // muster versions, newest last seen first
	MirrorVersions []string
	ClaudeVersions []string
	Rows           []Row // newest last seen first
}

// Group folds rows (any order, any fingerprints) into one Group per
// fingerprint, the most recently seen first. The ONE grouping: the PG and
// Mem stores and the export all call it.
func GroupRows(rows []Row) []Group {
	idx := map[string]int{}
	var out []Group
	for _, r := range rows {
		i, ok := idx[r.Fingerprint]
		if !ok {
			i = len(out)
			idx[r.Fingerprint] = i
			out = append(out, Group{Fingerprint: r.Fingerprint, Source: r.Source, Kind: r.Kind, Location: r.Location, FirstSeen: r.FirstSeen})
		}
		g := &out[i]
		g.Rows = append(g.Rows, r)
		g.Count += r.Count
		if r.FirstSeen.Before(g.FirstSeen) {
			g.FirstSeen = r.FirstSeen
		}
		if !r.LastSeen.Before(g.LastSeen) {
			g.LastSeen, g.Message = r.LastSeen, r.Message
		}
	}
	for i := range out {
		g := &out[i]
		sortRows(g.Rows)
		for _, r := range g.Rows {
			g.Versions = addOnce(g.Versions, r.Version)
			g.MirrorVersions = addOnce(g.MirrorVersions, r.MirrorVersion)
			g.ClaudeVersions = addOnce(g.ClaudeVersions, r.ClaudeVersion)
		}
	}
	sortGroups(out)
	return out
}

func addOnce(s []string, v string) []string {
	if v == "" {
		return s
	}
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

// ---------------------------------------------------------------------------
// Normalising and fingerprinting.

var (
	reURL    = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	reEmail  = regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`)
	reUUID   = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reIPv6   = regexp.MustCompile(`(?i)\[?\b(?:[0-9a-f]{1,4}:){2,7}[0-9a-f]{1,4}\b\]?`)
	reIPv4   = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`)
	rePath   = regexp.MustCompile(`(?:~|\.{1,2})?(?:/[^\s/"'():,;]+){2,}/?`)
	reQuoted = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'[^'\s][^']*'|` + "`[^`]*`")
	// A hex id: a word of hex digits with at least one decimal digit in it
	// (a word of a-f alone, "bad" or "face", is prose).
	reHex    = regexp.MustCompile(`(?i)\b(?:0x)?[0-9a-f]*[0-9][0-9a-f]*\b`)
	reNumber = regexp.MustCompile(`\d+(?:\.\d+)?`)
	reSpace  = regexp.MustCompile(`\s+`)
)

// Normalise is message with what varies between two occurrences of one
// failure stripped: URLs, email addresses, UUIDs, IP addresses, file paths,
// quoted values, hex ids and every number become placeholders, and runs of
// space one space. Two messages that differ only there normalise alike.
// It is run on the REDACTED message (prepare), so a secret's placeholder is
// part of it, never the secret.
func Normalise(message string) string {
	s := message
	s = reURL.ReplaceAllString(s, "<url>")
	s = reEmail.ReplaceAllString(s, "<email>")
	s = reUUID.ReplaceAllString(s, "<id>")
	s = reIPv4.ReplaceAllString(s, "<addr>")
	s = reIPv6.ReplaceAllString(s, "<addr>")
	s = rePath.ReplaceAllString(s, "<path>")
	s = reQuoted.ReplaceAllString(s, `"…"`)
	s = reHex.ReplaceAllStringFunc(s, func(h string) string {
		// A short one ("404", "3s") is a number: the next step's.
		if len(h) < 6 {
			return h
		}
		return "<hex>"
	})
	s = reNumber.ReplaceAllString(s, "<n>")
	return strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
}

// Fingerprint is the group key of kind, a REDACTED message and location:
// 16 hex digits of the SHA-256 of the kind, the message's Normalise and the
// location.
func Fingerprint(kind, message, location string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + Normalise(message) + "\x00" + location))
	return hex.EncodeToString(sum[:8])
}

// ---------------------------------------------------------------------------
// Preparing a row: THE one place an event becomes what is stored.

// RedactMessage is a message as a row keeps it: redacted (redact.Secrets, the
// one redactor), stripped of control characters, and cut to MaxMessage runes.
// 🔴 Redaction BEFORE the cut, so a cut cannot split a secret into a
// fragment the redactor no longer recognises; the head is kept, since an
// error's text leads with what failed.
func RedactMessage(s string) string {
	return cut(clean(redact.Secrets(s)), MaxMessage)
}

// clean is s with every control character but a newline or tab a space, and
// invalid UTF-8 replaced.
func clean(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// label is a version or a location as stored: one line, printable, cut.
func label(s string, n int) string {
	s = strings.TrimSpace(clean(s))
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		return r
	}, s)
	return cut(s, n)
}

// cut bounds s to n runes.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// prepared is an event as every store writes it.
type prepared struct {
	Row
	at time.Time
}

// prepare is e as a row: checked, redacted, capped, fingerprinted. ok is
// false for an event no store accepts (an unknown source, a malformed kind).
func prepare(e Event, now time.Time) (prepared, bool) {
	if !ValidSource(e.Source) || !ValidKind(e.Kind) {
		return prepared{}, false
	}
	msg := RedactMessage(e.Message)
	// The location is code, never content, but it is redacted too: a caller
	// that handed in the wrong string still stores no secret.
	loc := label(redact.Secrets(e.Location), MaxLocation)
	p := prepared{Row: Row{
		Fingerprint:   Fingerprint(e.Kind, msg, loc),
		Source:        e.Source,
		Kind:          e.Kind,
		Location:      loc,
		Message:       msg,
		Version:       label(e.Version, MaxVersion),
		MirrorVersion: label(e.MirrorVersion, MaxVersion),
		ClaudeVersion: label(e.ClaudeVersion, MaxVersion),
		Origin:        label(redact.Secrets(e.Origin), MaxOrigin),
		Count:         max(e.Count, 1),
	}, at: e.At}
	if p.at.IsZero() {
		p.at = now
	}
	return p, true
}

// overflowRow is the row an event past MaxRows is counted into.
// One per source (its Location names the source), so a source that filled
// its room counts its own overflow, never another's.
func overflowRow(p prepared) prepared {
	o := prepared{Row: Row{Source: p.Source, Kind: KindOverflow, Location: p.Source,
		Message: "The error log is full for this source: errors not seen before are counted here, not kept.",
		Count:   p.Count}, at: p.at}
	o.Fingerprint = Fingerprint(o.Kind, o.Message, o.Location)
	return o
}
