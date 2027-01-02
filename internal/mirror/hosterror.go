package mirror

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// A HOST'S OWN ERRORS (docs/errors.md, "From a connected computer"): a
// muster-mirror reports what went wrong on its side — its tunnel failing to
// connect or dropping, a paste that failed (not one its guards refused: those
// are policy) — to muster's error log (internal/errlog), over the tunnel
// itself (TypeHostError, one report per message).
//
// 🔴 ONLY TO A MUSTER THAT ASKED FOR THEM. muster's welcome says it takes
// them (Msg.ErrorReport); a host sends none otherwise, so an older muster
// never sees an unknown frame. A report of a tunnel failure cannot travel on
// the tunnel that failed: the host keeps its reports (a few, counted) and
// sends them once a connection's welcome says so.
//
// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS: an older muster never
// sets ErrorReport, so it is sent nothing; an older host never sends a
// report, and ignores the welcome's field. The hello's MirrorVersion and
// ClaudeVersion are fields an older muster ignores and an older host never
// sets (its errors are then recorded with no versions).
//
// 🔴 AN ERROR'S OWN TEXT, NEVER CONTENT: no pane's text, no message that was
// pasted, no token. muster's error log redacts what it stores anyway.

// TypeHostError is the host → muster message carrying Msg.HostError.
const TypeHostError = "host-error"

// The kinds a host reports (mirrorhost errreport.go): THE ONE LIST, so a
// kind muster does not know (a newer host's, or one that names something)
// is recorded as HostErrorOther (internal/api MirrorHostError), never as sent.
const (
	HostErrorTunnelConnect      = "tunnel.connect"
	HostErrorTunnelUnauthorized = "tunnel.unauthorized"
	HostErrorTunnelLost         = "tunnel.lost"
	HostErrorPasteFailed        = "paste.failed"
	HostErrorOther              = "other"
)

// HostErrorKinds is every kind above but HostErrorOther.
var HostErrorKinds = map[string]bool{HostErrorTunnelConnect: true, HostErrorTunnelUnauthorized: true, HostErrorTunnelLost: true,
	HostErrorPasteFailed: true}

// KnownHostErrorKind is k when HostErrorKinds names it, else HostErrorOther.
func KnownHostErrorKind(k string) string {
	if HostErrorKinds[k] {
		return k
	}
	return HostErrorOther
}

// HostErrorReport is one of a host's errors: a stable kind, the error's
// text, where in the host's code, how many times since the last report and
// when last. The versions are filled in by muster from the connection's
// hello (MirrorVersion, ClaudeVersion), and by the report's own
// ClaudeVersion when it carries one.
type HostErrorReport struct {
	// Kind is a stable code: "tunnel.connect", "tunnel.lost", "paste.failed".
	Kind string `json:"kind"`
	// Message is the error's text.
	Message string `json:"message"`
	// Where is the host's code location (a function name).
	Where string `json:"where,omitempty"`
	// Count is how many times it happened (0 is 1).
	Count int64 `json:"count,omitempty"`
	// At is when it last happened.
	At time.Time `json:"at"`
	// ClaudeVersion is the host's Claude Code version then, when known.
	ClaudeVersion string `json:"claudeVersion,omitempty"`
	// MirrorVersion is set by muster from the hello, never read off the wire.
	MirrorVersion string `json:"-"`
}

// The bounds CleanHostError applies.
const (
	MaxHostErrorMessage = 2000
	MaxHostErrorWhere   = 200
	MaxHostErrorCount   = 1 << 20
	// MaxVersionLabel bounds a version string (MirrorVersion, ClaudeVersion).
	MaxVersionLabel = 64
	// HostErrorsPerMinute bounds the reports muster takes from one HOST (all
	// its connections: a reconnect does not reset it).
	HostErrorsPerMinute = 60
	// MaxHostErrorAge is the oldest At muster believes.
	MaxHostErrorAge = 24 * time.Hour
)

var hostErrorKind = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,40}$`)

// CleanVersion is a version label as muster keeps it: one printable line, at
// most MaxVersionLabel bytes; "" for anything else.
func CleanVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > MaxVersionLabel || !utf8.ValidString(v) {
		return ""
	}
	for _, r := range v {
		if r < 0x21 || r == 0x7f {
			return ""
		}
	}
	return v
}

// CleanHostError is r as muster takes it, or false: a well-formed kind, the
// message and location cut to their bounds, the count clamped to
// [1, MaxHostErrorCount], a time within MaxHostErrorAge before now (now
// when it is not).
func CleanHostError(r *HostErrorReport, now time.Time) (HostErrorReport, bool) {
	if r == nil || !hostErrorKind.MatchString(r.Kind) {
		return HostErrorReport{}, false
	}
	out := HostErrorReport{Kind: r.Kind, Message: cutRunes(strings.ToValidUTF8(r.Message, "\uFFFD"), MaxHostErrorMessage),
		Where: cutRunes(strings.ToValidUTF8(r.Where, "\uFFFD"), MaxHostErrorWhere), Count: min(max(r.Count, 1), MaxHostErrorCount),
		At: r.At, ClaudeVersion: CleanVersion(r.ClaudeVersion)}
	// A time later than now, or older than MaxHostErrorAge (a host's clock
	// that is wrong, or a report kept too long), is the receive time.
	if out.At.IsZero() || out.At.After(now) || now.Sub(out.At) > MaxHostErrorAge {
		out.At = now
	}
	return out, true
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
