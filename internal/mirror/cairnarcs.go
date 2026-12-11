package mirror

import "unicode/utf8"

// THE FLEET'S CACHED ARCS: a host's own reads of the arc of each of its Claude
// Code windows, PUSHED to muster on the host's own schedule (TypeCairnArcs)
// and kept per window, so the chief's fleet-wide reads (fleet_list,
// sessions_overview, the fleet report) can show a short arc line per session
// WITHOUT asking any host anything.
//
// 🔴 A FLEET READ NEVER ASKS A HOST. The one live read stays Phase 1's
// (TypeCairnArc, cairnarc.go: session_arc and session_context). A fleet read
// shows what the host last pushed, with the age of the read it carries — so an
// old copy is visible as old, and a host that never pushed shows no line.
//
// 🔴 THE HOST READS, ON ITS OWN SCHEDULE (internal/mirrorhost cairnpush.go):
// when a window first shows a Claude Code session, and every few minutes
// after, one window at a time, each read bounded exactly as a Phase 1 read is.
// muster never triggers one. Only a host with MUSTER_MIRROR_CAIRN on pushes.
//
// 🔴 ITS OWN MESSAGE, NOT A Window FIELD, for the reason TypeRepos is: the
// window list's worst case already fills 98% of MaxFrame. The WHOLE map of
// window id → arc each time; an empty map clears it. It carries only what a
// fleet line shows (FleetArc): the status, the read's time, the first arc's
// key, status, role and date and the head of its state now — never the rest
// of the summary.
//
// 🔴 BOUND TO THE CONVERSATION IT WAS READ FOR. Each entry names the Claude
// Code session id it was read of (WindowArc.Session); muster shows it only
// while the window still runs exactly that session (NormalizeCairnArcs at
// arrival, HostView.Entries at every read), so a window that moved on to
// another conversation never shows the previous one's arc.
//
// 🔴 A STATUS NEVER COLLAPSES "COULD NOT LOOK" INTO "NOTHING RECORDED": the
// statuses are Phase 1's (CairnStatusRead decides).
//
// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS: an older muster has no
// case for the type and drops it; an older host never sends one, and its
// sessions simply carry no arc line.

// TypeCairnArcs is the host → muster message carrying Msg.CairnArcs.
const TypeCairnArcs = "cairn-arcs"

const (
	// MaxCairnArcWindows bounds the windows one cairn-arcs message carries an
	// arc for: the first ones in listing order
	// (TestTheLargestCairnArcsMessageFitsOneFrame measures the worst case).
	MaxCairnArcWindows = 256
	// MaxFleetArcItemRunes bounds the one state-now head a pushed arc keeps.
	MaxFleetArcItemRunes = 120
)

// WindowArc is one window's pushed arc: the Claude Code session it was read
// for, how many arcs that session is in (found only: Arc carries the first),
// and the arc as FleetArc trims it.
type WindowArc struct {
	Session string   `json:"session"`
	Count   int      `json:"count,omitempty"`
	Arc     CairnArc `json:"arc"`
}

// FleetArc is a as the push carries it, and how many arcs it named: a
// normalised (NormalizeCairnArc), then cut to what a fleet line shows — the
// status, the read's time, the damaged flag of a read answer and, for found,
// the FIRST arc's key, status, role, date and the head of its state now (at
// most MaxFleetArcItemRunes runes). No detail, no next steps, no recent arcs,
// no commit. Both halves apply it.
func FleetArc(a CairnArc) (CairnArc, int) {
	n := NormalizeCairnArc(a)
	out := CairnArc{Status: n.Status, ReadAt: n.ReadAt, Damaged: n.Damaged && CairnStatusRead(n.Status)}
	if n.Status != CairnFound {
		return out, 0
	}
	it := n.Arcs[0]
	first := CairnArcItem{Home: it.Home, Slug: it.Slug, Status: it.Status, Role: it.Role, Date: it.Date, DateSource: it.DateSource}
	if len(it.StateNow) > 0 {
		first.StateNow, first.StateNowCount = []string{cutFleetRunes(it.StateNow[0], MaxFleetArcItemRunes)}, it.StateNowCount
	}
	out.Arcs = []CairnArcItem{first}
	return out, len(n.Arcs)
}

// cutFleetRunes is s cut to n runes, "…" marking a cut (and counting toward n).
func cutFleetRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// NormalizeCairnArcs is in restricted to windows: only a window that runs a
// Claude Code session NOW, and exactly the one the entry was read for, keeps
// its entry — through FleetArc, its count between 1 and MaxCairnArcs for
// found and 0 otherwise — at most MaxCairnArcWindows, in listing order; nil
// when nothing is left. Both halves apply it. windows must be
// NormalizeWindows' output.
func NormalizeCairnArcs(in map[string]WindowArc, windows []Window) map[string]WindowArc {
	if len(in) == 0 {
		return nil
	}
	var out map[string]WindowArc
	for _, w := range windows {
		if len(out) >= MaxCairnArcWindows {
			break
		}
		v, ok := in[w.ID]
		if !ok || w.ClaudeSession == "" || v.Session != w.ClaudeSession {
			continue
		}
		a, n := FleetArc(v.Arc)
		count := 0
		if a.Status == CairnFound {
			count = min(max(v.Count, n), MaxCairnArcs)
		}
		if out == nil {
			out = map[string]WindowArc{}
		}
		out[w.ID] = WindowArc{Session: v.Session, Count: count, Arc: a}
	}
	return out
}
