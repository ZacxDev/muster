package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
)

// THE ARC LINES' RESERVED SLICE (fleet_arc.go fleetArcReserveBytes): at fleet
// scale the rows alone fill an answer's cap, so the arc lines get a slice held
// for them while rows are admitted — every line naming a shown row, the block
// within the slice, and any of the slice the lines do not use given back to
// rows. Off, the rows fill the plain cap exactly as before.

// arcFleetSID is the i-th big-fleet session id: every id the same length.
func arcFleetSID(i int) string { return fmt.Sprintf("5a1b2c3d-%04d-4000-8000-000000000000", i) }

// bigFleetServer is one host with n Claude Code windows, each session's
// focus title `title` runes of "<" — six bytes each in an answer, so rows past
// the cap are easy to make in the compact view too (its focus is cut to
// compactFocusRunes) — the
// host having pushed arcFor(i) for window i (nil: none).
func bigFleetServer(t *testing.T, n, title int, on bool, arcFor func(int) *mirror.WindowArc) *Server {
	t.Helper()
	was := overviewTranscriptTimeout
	overviewTranscriptTimeout = 20 * time.Millisecond
	t.Cleanup(func() { overviewTranscriptTimeout = was })
	fm := &fakeMirror{online: true, interactive: true, statusReport: true, v2: &fakeMirrorV2{}, cairnArcs: map[string]mirror.WindowArc{}}
	rows := map[focus.Subject]focus.Focus{}
	for i := 0; i < n; i++ {
		sid, id := arcFleetSID(i), fmt.Sprintf("@%d", 1000+i)
		fm.windows = append(fm.windows, mirror.Window{Session: fmt.Sprintf("s%03d", i), ID: id, Index: 1, Active: true,
			Claude: true, ClaudeSession: sid, Status: mirror.StatusIdle, StatusSince: 1})
		if a := arcFor(i); a != nil {
			a.Session = sid
			fm.cairnArcs[id] = *a
		}
		sub := focus.MirrorSubject(sid)
		rows[sub] = focus.Focus{Subject: sub, Owner: 1, Title: strings.Repeat("<", title)}
	}
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Users: stubUsers{}, Mirror: fm, FleetCairn: on, Focus: arcHistoryFocus{&memFocus{rows: rows}}})
	s.now = func() time.Time { return arcLineNow }
	return s
}

// arcShape is what one answer says about its rows and its arcs block.
type arcShape struct {
	ids        map[string]bool // the shown rows' session ids
	maxRow     int             // the largest shown row, as the cap counts it
	truncated  bool            // rows were left out
	lines      []string        // the arcs block's lines (nil: no block)
	blockBytes int             // what the block takes in the answer
	omitted    int             // arcs_omitted
	slack      int             // the cap's bytes left unused by rows and block
	total      int             // the whole answer's bytes
}

// shapeOf reads out (toolJSON, or asciiJSON with ascii) against limit, the
// cap less the marker room its rows were admitted under.
func shapeOf(t *testing.T, out string, limit int, ascii bool) arcShape {
	t.Helper()
	enc := toolJSON
	if ascii {
		enc = func(v any) string { return asciiJSON(v) }
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	sh := arcShape{ids: map[string]bool{}, total: len(out)}
	rows, _ := m["sessions"].([]any)
	for _, r := range rows {
		sh.maxRow = max(sh.maxRow, len(enc(r))+1)
		switch r := r.(type) {
		case string:
			id, _, _ := strings.Cut(r, " | ")
			sh.ids[id] = true
		case map[string]any:
			sh.ids[r["id"].(string)] = true
		}
	}
	_, sh.truncated = m["truncated"]
	if c, ok := m["coverage"].(map[string]any); ok && c["omitted"].(float64) > 0 {
		sh.truncated = true
	}
	if n, ok := m["arcs_omitted"].(float64); ok {
		sh.omitted = int(n)
	}
	if b, ok := m["arcs"].(string); ok {
		p, _, ok := fence.Parse(b)
		if !ok {
			t.Fatalf("the arcs field is not one fence")
		}
		sh.lines, sh.blockBytes = p.Lines, len(`,"arcs":`)+len(enc(b))
	}
	for _, k := range []string{"truncated", "next_cursor", "arcs", "arcs_omitted"} {
		delete(m, k)
	}
	sh.slack = limit - len(enc(m)) - sh.blockBytes
	return sh
}

// checkArcSlice: rows were left out (the fleet is past the cap), yet a block
// carries lines — each naming a shown row — within the reserve (and room no
// row could use), the whole
// answer within cap, and no more of the cap unused than one row and one line.
func checkArcSlice(t *testing.T, name string, sh arcShape, cap int) {
	t.Helper()
	if !sh.truncated || len(sh.ids) < 2 {
		t.Fatalf("%s: instrument check: the rows must overflow the cap (truncated %v, %d shown)", name, sh.truncated, len(sh.ids))
	}
	if len(sh.lines) == 0 {
		t.Errorf("%s: no arc line at fleet scale (arcs_omitted %d)", name, sh.omitted)
	}
	// The block may also take room under one row that no row could use.
	if sh.blockBytes > fleetArcReserveBytes+sh.maxRow {
		t.Errorf("%s: the arcs block takes %d bytes, past its slice of %d and a row's %d", name, sh.blockBytes, fleetArcReserveBytes, sh.maxRow)
	}
	for _, l := range sh.lines {
		id, _, _ := strings.Cut(l, " ")
		if !sh.ids[id] {
			t.Errorf("%s: an arc line names a session whose row is not shown: %q", name, l)
		}
	}
	if sh.total > cap {
		t.Errorf("%s: the answer is %d bytes, over its cap %d", name, sh.total, cap)
	}
	if sh.slack >= sh.maxRow+fleetArcLineSlack {
		t.Errorf("%s: %d bytes of the cap unused, room for another row (%d bytes)", name, sh.slack, sh.maxRow)
	}
	t.Logf("%s: %d rows, %d arc lines in %d bytes, %d omitted, %d bytes unused", name, len(sh.ids), len(sh.lines), sh.blockBytes, sh.omitted, sh.slack)
}

// fleetArcLineSlack is what may stay unused besides one row: a line, and the
// omitted count's room, that did not fit.
const fleetArcLineSlack = 200 + fleetArcsOmittedRoom

func everyFound(int) *mirror.WindowArc { return foundArc() }

// TestAFleetPastTheCapStillCarriesItsArcLines: 120 sessions whose rows alone
// overflow every answer's cap still carry arc lines in fleet_list (both views)
// and sessions_overview, within the reserved slice, each naming a shown row.
func TestAFleetPastTheCapStillCarriesItsArcLines(t *testing.T) {
	s := bigFleetServer(t, 120, 400, true, everyFound)
	ctx := s.attentionPrincipal(context.Background(), 1)
	limit := fleetListMaxBytes - overviewMarkerRoom
	checkArcSlice(t, "fleet_list full", shapeOf(t, s.toolFleetList(ctx, `{"view":"full","limit":100}`), limit, false), fleetListMaxBytes)
	checkArcSlice(t, "fleet_list compact", shapeOf(t, s.toolFleetList(ctx, `{"view":"compact","limit":100}`), limit, false), fleetListMaxBytes)
	ov := s.toolSessionsOverview(ctx, agents.Agent{ID: 999, OwnerID: 1}, `{"view":"full","limit":40}`)
	checkArcSlice(t, "sessions_overview full", shapeOf(t, ov, overviewMaxBytes-overviewMarkerRoom, false), overviewMaxBytes)
}

// TestUnusedArcReserveGoesBackToRows: when one session alone has an arc line,
// the rows take everything but that small block — no more of the cap unused
// than one row and one line, never the whole slice.
func TestUnusedArcReserveGoesBackToRows(t *testing.T) {
	s := bigFleetServer(t, 120, 400, true, func(i int) *mirror.WindowArc {
		if i == 0 {
			return foundArc()
		}
		return nil
	})
	ctx := s.attentionPrincipal(context.Background(), 1)
	sh := shapeOf(t, s.toolFleetList(ctx, `{"view":"full","limit":100}`), fleetListMaxBytes-overviewMarkerRoom, false)
	if len(sh.lines) != 1 {
		t.Fatalf("instrument check: %d arc lines, want the one", len(sh.lines))
	}
	checkArcSlice(t, "fleet_list, one arc line", sh, fleetListMaxBytes)
	if sh.blockBytes*2 > fleetArcReserveBytes {
		t.Fatalf("instrument check: the one-line block (%d bytes) is not small beside the slice", sh.blockBytes)
	}
}

// TestWithArcsOffABigFleetFillsThePlainCap: off, the rows of a fleet past the
// cap fill it as they always did — no slice held, no arcs field — and the
// answer is byte-identical to the flag on with no arc pushed.
func TestWithArcsOffABigFleetFillsThePlainCap(t *testing.T) {
	off := bigFleetServer(t, 120, 400, false, everyFound)
	bare := bigFleetServer(t, 120, 400, true, func(int) *mirror.WindowArc { return nil })
	ctx := off.attentionPrincipal(context.Background(), 1)
	for _, args := range []string{`{"view":"full","limit":100}`, `{"view":"compact","limit":100}`} {
		a, b := off.toolFleetList(ctx, args), bare.toolFleetList(bare.attentionPrincipal(context.Background(), 1), args)
		sh := shapeOf(t, a, fleetListMaxBytes-overviewMarkerRoom, false)
		if !sh.truncated || strings.Contains(a, `"arcs`) {
			t.Fatalf("%s: instrument check / arcs off: truncated %v", args, sh.truncated)
		}
		if sh.slack >= sh.maxRow {
			t.Errorf("%s: off, %d bytes of the cap unused, room for another row (%d)", args, sh.slack, sh.maxRow)
		}
		if a != b {
			t.Errorf("%s: off differs from on-with-no-arcs", args)
		}
	}
}

// reportFacts is n described sessions, each with a 400-byte focus title,
// arcFor(i) their arcs.
func reportFacts(n int, arcFor func(int) *mirror.WindowArc) fleetCollected {
	c := fleetCollected{ArcNonce: arcNonce}
	for i := 0; i < n; i++ {
		c.Facts = append(c.Facts, fleetFact{Subject: focus.MirrorSubject(arcFleetSID(i)), Title: "s", Name: "s", State: "active",
			FirstAt: arcLineNow, LastAt: arcLineNow, Cwd: "/srv/cw/app", Arc: arcFor(i),
			Titles: []focus.TitleAt{{Title: strings.Repeat("t", 400), At: arcLineNow}}})
	}
	return c
}

// TestTheFleetReportHoldsItsArcSlice: both doors — the tool's 32 KiB and the
// mail's 16 KiB — over a fleet past their cap carry arc lines within the
// slice for shown sessions only; with one line, the rest goes to sessions.
func TestTheFleetReportHoldsItsArcSlice(t *testing.T) {
	id := "req-reserve"
	mail := &fleetMail{paths: plugins.FleetReportPaths{"/srv/cw"}}
	for _, door := range []struct {
		name  string
		mail  *fleetMail
		limit int
	}{{"tool", nil, overviewMaxBytes}, {"mail", mail, plugins.MaxDraftBytes}} {
		out, err := encodeFleetReport(reportFacts(200, everyFound), fleetWindow{Since: "S", Until: "U"}, &id, arcLineNow, door.mail, door.limit)
		if err != nil {
			t.Fatal(err)
		}
		checkArcSlice(t, door.name, shapeOf(t, out, door.limit, true), door.limit)
		one, _ := encodeFleetReport(reportFacts(200, func(i int) *mirror.WindowArc {
			if i == 0 {
				return foundArc()
			}
			return nil
		}), fleetWindow{Since: "S", Until: "U"}, &id, arcLineNow, door.mail, door.limit)
		sh := shapeOf(t, one, door.limit, true)
		if len(sh.lines) != 1 {
			t.Fatalf("%s: instrument check: %d lines, want one", door.name, len(sh.lines))
		}
		checkArcSlice(t, door.name+", one arc line", sh, door.limit)
		// Off (no fact carries an arc): the sessions fill the plain cap.
		bare, _ := encodeFleetReport(reportFacts(200, func(int) *mirror.WindowArc { return nil }), fleetWindow{Since: "S", Until: "U"}, &id, arcLineNow, door.mail, door.limit)
		if bs := shapeOf(t, bare, door.limit, true); strings.Contains(bare, `"arcs`) || bs.slack >= bs.maxRow {
			t.Errorf("%s: with no arcs, %d bytes unused (row %d), or an arcs field", door.name, bs.slack, bs.maxRow)
		}
	}
}
