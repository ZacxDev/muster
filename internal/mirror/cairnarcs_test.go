package mirror_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE PUSHED ARCS (cairnarcs.go): each entry rides only the window that runs
// the very session it was read for, trimmed to what a fleet line shows; the
// largest message fits a frame; the hub keeps the latest per window and hands
// it to SessionView.Arc only while the window still runs that session.

const (
	pushSID1 = "aa000001-0000-4000-8000-000000000001"
	pushSID2 = "aa000002-0000-4000-8000-000000000002"
	pushSID3 = "aa000003-0000-4000-8000-000000000003"
)

func pushWindows() []mirror.Window {
	return []mirror.Window{
		{Session: "work", ID: "@1", Index: 1, Active: true, Claude: true, ClaudeSession: pushSID1},
		{Session: "work", ID: "@2", Index: 2, Claude: true, ClaudeSession: pushSID2},
		{Session: "work", ID: "@3", Index: 3, Command: "zsh"},
	}
}

func pushFound() mirror.CairnArc {
	return mirror.CairnArc{Status: mirror.CairnFound, ReadAt: 1_000, Detail: "dropped", Arcs: []mirror.CairnArcItem{
		{Home: "alpha", Slug: "first-arc", Status: "open", Role: "originated", Commit: "abc",
			StateNow: []string{strings.Repeat("n", 200), "second head"}, StateNowCount: 5,
			NextSteps: []string{"never pushed"}, NextStepsCount: 1, Date: "2000-01-02T00:00:00Z", DateSource: mirror.CairnDateSummaryCommit},
		{Home: "alpha", Slug: "second-arc", Role: "wrote"},
		{Home: "alpha", Slug: "third-arc", Role: "resumed"},
	}}
}

// TestFleetArcKeepsOnlyWhatALineShows: the first arc only, its state-now head
// cut to MaxFleetArcItemRunes, no next steps, commit, detail, date, date source
// or state-now count (no line reads them); the count of
// arcs read. A read answer keeps its damaged flag; one that read nothing never
// carries one.
func TestFleetArcKeepsOnlyWhatALineShows(t *testing.T) {
	a, n := mirror.FleetArc(pushFound())
	if n != 3 || len(a.Arcs) != 1 || a.Detail != "" || a.ReadAt != 1_000 {
		t.Fatalf("found: n %d, %+v", n, a)
	}
	it := a.Arcs[0]
	if it.Slug != "first-arc" || it.Role != "originated" || it.Commit != "" || len(it.NextSteps) != 0 ||
		len(it.StateNow) != 1 || it.StateNowCount != 0 || it.Date != "" || it.DateSource != "" {
		t.Fatalf("the first arc: %+v", it)
	}
	if got := []rune(it.StateNow[0]); len(got) != mirror.MaxFleetArcItemRunes || got[len(got)-1] != '…' {
		t.Fatalf("the head is %d runes, want %d ending in …", len(got), mirror.MaxFleetArcItemRunes)
	}
	noArc, n := mirror.FleetArc(mirror.CairnArc{Status: mirror.CairnNoArc, Damaged: true, ReadAt: 5,
		Recent: []mirror.CairnArcItem{{Home: "alpha", Slug: "not-this-sessions"}}})
	if n != 0 || noArc.Status != mirror.CairnNoArc || !noArc.Damaged || len(noArc.Recent) != 0 {
		t.Fatalf("no-arc: %d %+v", n, noArc)
	}
	unread, _ := mirror.FleetArc(mirror.CairnArc{Status: mirror.CairnUnreachable, Damaged: true, Detail: "exit 3"})
	if unread.Status != mirror.CairnUnreachable || unread.Damaged || unread.Detail != "" {
		t.Fatalf("unread: %+v", unread)
	}
	if bad, _ := mirror.FleetArc(mirror.CairnArc{Status: "nothing-like-it"}); bad.Status != mirror.CairnError {
		t.Fatalf("an unknown status: %+v", bad)
	}
}

// TestNormalizeCairnArcsBindsEachEntryToItsSession: an entry for a window that
// runs ANOTHER session now, for a window with no Claude Code session, and for
// a window not listed is dropped; a found entry's count is clamped to
// [1, MaxCairnArcs] and a read-nothing entry's is 0.
func TestNormalizeCairnArcsBindsEachEntryToItsSession(t *testing.T) {
	ws := mirror.NormalizeWindows(pushWindows(), 0)
	in := map[string]mirror.WindowArc{
		"@1":  {Session: pushSID1, Count: 99, Arc: pushFound()},
		"@2":  {Session: pushSID3, Arc: pushFound()}, // read for a session @2 no longer runs
		"@3":  {Session: pushSID1, Arc: pushFound()}, // no Claude Code session there
		"@99": {Session: pushSID1, Arc: pushFound()}, // not listed
	}
	got := mirror.NormalizeCairnArcs(in, ws)
	if len(got) != 1 || got["@1"].Count != mirror.MaxCairnArcs || len(got["@1"].Arc.Arcs) != 1 {
		t.Fatalf("kept %+v, want @1's alone, count clamped to %d", got, mirror.MaxCairnArcs)
	}
	in = map[string]mirror.WindowArc{"@1": {Session: pushSID1, Count: 4, Arc: mirror.CairnArc{Status: mirror.CairnUnreachable}}}
	if got := mirror.NormalizeCairnArcs(in, ws); got["@1"].Count != 0 || got["@1"].Arc.Status != mirror.CairnUnreachable {
		t.Fatalf("an unread entry: %+v", got)
	}
	if got := mirror.NormalizeCairnArcs(nil, ws); got != nil {
		t.Fatalf("nothing in: %v", got)
	}
}

// TestTheLargestCairnArcsMessageFitsOneFrame: MaxWindows Claude windows, each
// with an arc at every bound and every free-text byte one JSON escapes
// six-fold: the bound keeps MaxCairnArcWindows and the message fits a frame.
func TestTheLargestCairnArcsMessageFitsOneFrame(t *testing.T) {
	var windows []mirror.Window
	in := map[string]mirror.WindowArc{}
	name := strings.Repeat("a", 128)
	for i := 0; i < mirror.MaxWindows; i++ {
		id := "@" + fmt.Sprint(9_999_999_999-i)
		sid := fmt.Sprintf("%08x-0000-4000-8000-%012x", i, i)
		windows = append(windows, mirror.Window{Session: "s", ID: id, Index: i, Claude: true, ClaudeSession: sid})
		in[id] = mirror.WindowArc{Session: sid, Count: mirror.MaxCairnArcs, Arc: mirror.CairnArc{Status: mirror.CairnFound, ReadAt: 1 << 50, Damaged: true,
			Arcs: []mirror.CairnArcItem{{Home: name, Slug: name, Status: strings.Repeat("<", 32), Role: strings.Repeat("<", 32),
				StateNow: []string{strings.Repeat("<", mirror.MaxFleetArcItemRunes+1)}, StateNowCount: 1 << 30, Date: "2000-01-02T03:04:05.999999999+00:00",
				DateSource: mirror.CairnDateSummaryCommit}}}}
	}
	nw := mirror.NormalizeWindows(windows, 0)
	kept := mirror.NormalizeCairnArcs(in, nw)
	if len(kept) != mirror.MaxCairnArcWindows {
		t.Fatalf("instrument check: kept %d, want the bound %d", len(kept), mirror.MaxCairnArcWindows)
	}
	for _, a := range kept {
		it := a.Arc.Arcs[0]
		if len(it.Home) != 128 || len([]rune(it.StateNow[0])) != mirror.MaxFleetArcItemRunes {
			t.Fatalf("instrument check: an entry was cut below its bound, so this is not the worst case: %+v", it)
		}
	}
	b, err := json.Marshal(mirror.Msg{Type: mirror.TypeCairnArcs, CairnArcs: kept})
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > mirror.MaxFrame {
		t.Fatalf("the largest cairn-arcs message is %d bytes, over MaxFrame", len(b))
	}
	t.Logf("largest cairn-arcs message: %d entries in %d bytes (%.1f%% of MaxFrame)", len(kept), len(b), 100*float64(len(b))/float64(mirror.MaxFrame))
}

// TestTheHubKeepsThePushedArcPerWindow: a cairn-arcs message reaches
// HostView.CairnArcs and each entry's SessionView.Arc; when the window moves
// on to another session, its entry no longer reaches the view; an empty map
// clears it. (A v1 host lists no windows, so nothing it pushes can be kept:
// an invariant check, not a guard of the version gate.)
func TestTheHubKeepsThePushedArcPerWindow(t *testing.T) {
	r := newRig(t)
	tok, _ := r.store.mint(t, 7, "laptop")
	h := hello("laptop", false)
	h.Windows = pushWindows()
	host, err := r.rawConnect(t, tok, h)
	if err != nil {
		t.Fatal(err)
	}
	send := func(m mirror.Msg) {
		b, _ := json.Marshal(m)
		if err := host.ws.Write(context.Background(), websocket.MessageText, b); err != nil {
			t.Fatal(err)
		}
	}
	arcOf := func(window string) *mirror.WindowArc {
		for _, hv := range r.svc.Hub().Hosts(7) {
			for _, e := range hv.Entries() {
				if e.Window == window {
					return e.Arc
				}
			}
		}
		return nil
	}
	if a := arcOf("@1"); a != nil {
		t.Fatalf("an arc before any push: %+v", a)
	}
	send(mirror.Msg{Type: mirror.TypeCairnArcs, CairnArcs: map[string]mirror.WindowArc{
		"@1": {Session: pushSID1, Count: 3, Arc: pushFound()},
		"@2": {Session: pushSID2, Arc: mirror.CairnArc{Status: mirror.CairnNoArc, ReadAt: 2}},
	}})
	eventually(t, "the pushed arcs", func() bool { return arcOf("@1") != nil && arcOf("@2") != nil })
	if a := arcOf("@1"); a.Count != 3 || a.Arc.Arcs[0].Slug != "first-arc" || len(a.Arc.Arcs[0].NextSteps) != 0 {
		t.Fatalf("@1: %+v", a)
	}
	// @2 now runs another conversation: the arc read for the old one is gone
	// from its view at once, though the hub still holds it.
	ws := pushWindows()
	ws[1].ClaudeSession = pushSID3
	send(mirror.Msg{Type: mirror.TypeSessions, Windows: ws})
	eventually(t, "the new listing", func() bool { return arcOf("@2") == nil })
	if arcOf("@1") == nil {
		t.Fatal("@1's arc went with @2's")
	}
	// A whole map replaces the last: an empty one clears it.
	send(mirror.Msg{Type: mirror.TypeCairnArcs, CairnArcs: map[string]mirror.WindowArc{}})
	eventually(t, "the cleared map", func() bool { return arcOf("@1") == nil })

	// A v1 host's push is never kept.
	tok1, _ := r.store.mint(t, 8, "old")
	h1 := hello("old", false, "work")
	h1.Version = 1
	old, err := r.rawConnect(t, tok1, h1)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(mirror.Msg{Type: mirror.TypeCairnArcs, CairnArcs: map[string]mirror.WindowArc{"@1": {Session: pushSID1, Arc: pushFound()}}})
	if err := old.ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(r.svc.Hub().Hosts(8)) != 1 {
		t.Fatal("instrument check: the v1 host is not listed")
	}
	for _, hv := range r.svc.Hub().Hosts(8) {
		if hv.CairnArcs != nil {
			t.Fatalf("a v1 host's arcs were kept: %v", hv.CairnArcs)
		}
	}
}
