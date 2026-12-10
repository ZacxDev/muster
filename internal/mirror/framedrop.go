package mirror

import (
	"fmt"
	"sync"
	"unicode"
)

// FrameDrop is why one side of the tunnel READ a frame from the other and
// could not use it. It is a closed vocabulary: it is a metric label on the
// server (metrics.MirrorFramesDropped), so nothing a peer sends ever becomes
// one.
type FrameDrop string

const (
	// DropShortData: a binary frame shorter than its stream-id header
	// (DecodeData's refusal).
	DropShortData FrameDrop = "short_data"
	// DropNotJSON: a text frame that does not decode as a Msg.
	DropNotJSON FrameDrop = "not_json"
	// DropUnknownType: a Msg whose type this side's read loop does not handle.
	// The tunnel is forward-compatible by design — a newer peer's new type is
	// ignored, not refused — so this is never an error on its own; but the
	// sets each side sends and handles match exactly in a same-version pair,
	// so a non-zero count is version skew (or a sent type nobody wired up).
	DropUnknownType FrameDrop = "unknown_type"
)

// FrameDrops is the invariant `mirror.frame_usable` on ONE link: every frame
// a peer sends is one this side can use. A violation never closes the link —
// the peer is live traffic, and one bad frame must not take its sessions down
// — and it is never silent either, which is what each read loop did before:
// `continue` on a frame it could not read, with nothing counted and nothing
// logged, so a host whose frames were all being dropped looked exactly like a
// host with nothing to say.
//
// So each drop is counted (count, when set: the server's metric), and the
// FIRST drop of each reason on a link is logged, naming the link and the
// reason. The rest of that reason on that link are counted, not logged: a
// broken peer sends the same bad frame many times a second, and a log line per
// frame would bury the one that says what happened.
//
// 🔴 A frame's CONTENT is never logged. A text frame carries terminal output,
// session names and answers; a binary one carries keystrokes. The log names
// the frame's length, and for an unknown type the type (sanitised and capped,
// see safeType) — nothing else.
type FrameDrops struct {
	link  string
	logf  func(format string, args ...any)
	count func(FrameDrop)

	mu   sync.Mutex
	seen map[FrameDrop]bool
}

// NewFrameDrops builds the record for one link. link names it in the log line
// ("host alpha (owner 1)"); logf and count may be nil.
func NewFrameDrops(link string, logf func(format string, args ...any), count func(FrameDrop)) *FrameDrops {
	return &FrameDrops{link: link, logf: logf, count: count, seen: map[FrameDrop]bool{}}
}

// Drop records one frame of n bytes dropped for reason. typ is the frame's
// type for DropUnknownType, ignored otherwise.
func (d *FrameDrops) Drop(reason FrameDrop, n int, typ string) {
	if d.count != nil {
		d.count(reason)
	}
	d.mu.Lock()
	first := !d.seen[reason]
	d.seen[reason] = true
	d.mu.Unlock()
	if !first || d.logf == nil {
		return
	}
	detail := fmt.Sprintf("%d bytes", n)
	if reason == DropUnknownType {
		detail = fmt.Sprintf("type %q, %d bytes", safeType(typ), n)
	}
	d.logf("mirror: invariant mirror.frame_usable violated: dropped a frame from %s (%s: %s); "+
		"further %s drops on this link are counted, not logged", d.link, reason, detail, reason)
}

// maxLoggedType caps an unknown type in the log line. Every real type is a
// short lowercase word; a "type" longer than this is not one.
const maxLoggedType = 32

// safeType is t as it may appear in a log line: printable characters only,
// at most maxLoggedType of them. The type is the one field of an unusable
// frame that is logged, and it is the peer's to choose.
func safeType(t string) string {
	out := make([]rune, 0, len(t))
	for _, r := range t {
		if len(out) == maxLoggedType {
			break
		}
		if unicode.IsPrint(r) {
			out = append(out, r)
		} else {
			out = append(out, '?')
		}
	}
	return string(out)
}
