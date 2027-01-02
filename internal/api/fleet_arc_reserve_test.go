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

// arcFleetSID is the i-th big-fleet session id: every id the same length,
// their first groups spread as real session ids' are (an odd multiplier is a
// bijection mod 2^32, so no two share their first eight characters).
func arcFleetSID(i int) string {
	return fmt.Sprintf("%08x-%04d-4000-8000-000000000000", uint32(i+1)*0x9e3779b1, i)
}

// arcKeyRows is how many of ids (an answer's shown row ids) the arc-line key
// names, by the rule the block's preface states: a row whose id, after
// "mirror:", starts with it — or whose id is the key itself (a full-id key).
func arcKeyRows(key string, ids map[string]bool) int {
	n := 0
	for id := range ids {
		u, ok := strings.CutPrefix(id, "mirror:")
		if id == key || (ok && strings.HasPrefix(u, key)) {
			n++
		}
	}
	return n
}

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
	keys := map[string]bool{}
	for _, l := range sh.lines {
		key, _, _ := strings.Cut(l, " ")
		if n := arcKeyRows(key, sh.ids); n != 1 {
			t.Errorf("%s: an arc line's key names %d shown rows, want exactly one: %q", name, n, l)
		}
		if keys[key] {
			t.Errorf("%s: the key %q is on two lines", name, key)
		}
		keys[key] = true
		if len(key) < fleetArcKeyMin {
			t.Errorf("%s: the key %q is shorter than %d", name, key, fleetArcKeyMin)
		}
		// Every fixture id is mirror:<uuid>, so none falls back to a full id.
		if strings.HasPrefix(key, "mirror:") {
			t.Errorf("%s: a full id where a short key was due: %q", name, key)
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
	// The arc goes to the session listed first (the rows tie on activity,
	// so they are listed by id).
	first := 0
	for i := 1; i < 120; i++ {
		if arcFleetSID(i) < arcFleetSID(first) {
			first = i
		}
	}
	s := bigFleetServer(t, 120, 400, true, func(i int) *mirror.WindowArc {
		if i == first {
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
	return reportFactsTitled(n, strings.Repeat("t", 400), arcFor)
}

// reportFactsTitled is reportFacts with each session's one focus title.
func reportFactsTitled(n int, title string, arcFor func(int) *mirror.WindowArc) fleetCollected {
	c := fleetCollected{ArcNonce: arcNonce}
	for i := 0; i < n; i++ {
		c.Facts = append(c.Facts, fleetFact{Subject: focus.MirrorSubject(arcFleetSID(i)), Title: "s", Name: "s", State: "active",
			FirstAt: arcLineNow, LastAt: arcLineNow, Cwd: "/srv/cw/app", Arc: arcFor(i),
			Titles: []focus.TitleAt{{Title: title, At: arcLineNow}}})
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

// TestEachArcKeyIsTheShortestUniqueStartOfItsID: distinct first groups give
// eight-character keys; two ids sharing more than that are both lengthened
// until they part; an id that is not mirror:<uuid>, and one shown twice, keep
// their full id.
func TestEachArcKeyIsTheShortestUniqueStartOfItsID(t *testing.T) {
	ids := []string{
		"mirror:0b1e5c2a-7777-4a4a-8b8b-00000000aa01",
		"mirror:aaaa1111-2222-4333-8444-000000000001",
		"mirror:aaaa1111-2299-4333-8444-000000000002", // shares "aaaa1111-22" with the one above
		"mirror:not-a-session-uuid",
		"agent:7",
		"mirror:cccc0000-0000-4000-8000-000000000003",
		"mirror:cccc0000-0000-4000-8000-000000000003", // the same id twice
	}
	got := fleetArcKeys(ids)
	want := map[string]string{
		ids[0]: "0b1e5c2a",
		ids[1]: "aaaa1111-222",
		ids[2]: "aaaa1111-229",
		ids[3]: "mirror:not-a-session-uuid",
		ids[4]: "agent:7",
		ids[5]: ids[5],
	}
	for id, k := range want {
		if got[id] != k {
			t.Errorf("%s: key %q, want %q", id, got[id], k)
		}
	}
}

// TestAnArcKeyIsUniqueAmongEveryShownRow: the key is cut against every row the
// answer shows, not only the rows that have an arc line — a shown row with no
// line that shares the first group still lengthens it.
func TestAnArcKeyIsUniqueAmongEveryShownRow(t *testing.T) {
	withLine := "mirror:dddd2222-0000-4000-8000-000000000001"
	noLine := "mirror:dddd2222-1111-4000-8000-000000000002"
	got := withArcKeys([]fleetArcEntry{{id: withLine, line: "arc: none recorded"}}, []string{withLine, noLine})
	if got[0].key != "dddd2222-0" || arcKeyRows(got[0].key, map[string]bool{withLine: true, noLine: true}) != 1 {
		t.Fatalf("key %q, want dddd2222-0 (naming one row)", got[0].key)
	}
	b, _, _ := fence.Parse(fleetArcsBlock(got, arcNonce))
	if len(b.Lines) != 1 || b.Lines[0] != "dddd2222-0 arc: none recorded" {
		t.Fatalf("the block writes %q", b.Lines)
	}
}

// TestTheArcSliceHoldsAFleetOfCompactLines: with eight-character keys the
// slice holds at least 60 compact found lines (the operator's sizing); the
// full lines it holds are logged for the record.
func TestTheArcSliceHoldsAFleetOfCompactLines(t *testing.T) {
	fit := func(compact bool) int {
		var ids []string
		var entries []fleetArcEntry
		for i := 0; i < 400; i++ {
			id := "mirror:" + arcFleetSID(i)
			ids = append(ids, id)
			entries = append(entries, fleetArcEntry{id: id, line: fleetArcLine(foundArc(), arcLineNow, compact)})
			if fleetArcNeed(newFleetArcSizer(arcNonce, toolJSONString), withArcKeys(entries, ids)) >= fleetArcReserveBytes {
				return i
			}
		}
		return 400
	}
	compact, full := fit(true), fit(false)
	t.Logf("the %d-byte slice holds %d compact and %d full found lines", fleetArcReserveBytes, compact, full)
	if compact < 60 {
		t.Fatalf("the slice holds %d compact lines, want at least 60", compact)
	}
}

// reportArcLines is a report's shown session ids in order, its arc lines,
// and arcs_omitted.
func reportArcLines(t *testing.T, out string) (ids []string, lines []string, omitted int) {
	t.Helper()
	var rep fleetReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	for _, r := range rep.Sessions {
		ids = append(ids, r.ID)
	}
	if rep.Arcs != "" {
		b, _, ok := fence.Parse(rep.Arcs)
		if !ok {
			t.Fatal("the arcs field is not one fence")
		}
		lines = b.Lines
	}
	return ids, lines, rep.ArcsOmitted
}

// isFullArcLine reports whether an arc line is the full form (it carries its
// read's age; a compact line never does).
func isFullArcLine(l string) bool { return strings.Contains(l, " · read ") }

// TestTheFleetReportGivesEveryShownSessionALine: at fleet scale both doors
// fill the slice with FULL lines first and give every later shown session its
// COMPACT line, in the report's session order — so every shown session has a
// line, the first N full and the rest compact, none omitted.
func TestTheFleetReportGivesEveryShownSessionALine(t *testing.T) {
	id := "req-mixed"
	for _, door := range []struct {
		name  string
		mail  *fleetMail
		limit int
	}{{"tool", nil, overviewMaxBytes}, {"mail", &fleetMail{paths: plugins.FleetReportPaths{"/srv/cw"}}, plugins.MaxDraftBytes}} {
		out, err := encodeFleetReport(reportFacts(200, everyFound), fleetWindow{Since: "S", Until: "U"}, &id, arcLineNow, door.mail, door.limit)
		if err != nil {
			t.Fatal(err)
		}
		checkArcSlice(t, door.name, shapeOf(t, out, door.limit, true), door.limit)
		ids, lines, omitted := reportArcLines(t, out)
		if len(lines) != len(ids) || omitted != 0 {
			t.Fatalf("%s: %d lines for %d shown sessions, %d omitted: want one each", door.name, len(lines), len(ids), omitted)
		}
		full := 0
		for full < len(lines) && isFullArcLine(lines[full]) {
			full++
		}
		for i, l := range lines {
			key, _, _ := strings.Cut(l, " ")
			if u := strings.TrimPrefix(ids[i], "mirror:"); !strings.HasPrefix(u, key) {
				t.Errorf("%s: line %d (%q) is not session %d's, out of the report's order", door.name, i, key, i)
			}
			if i >= full && isFullArcLine(l) {
				t.Errorf("%s: line %d is full after a compact one", door.name, i)
			}
		}
		if full == 0 || full == len(lines) {
			t.Fatalf("%s: %d of %d lines full: want full lines first, then compact", door.name, full, len(lines))
		}
		t.Logf("%s: %d sessions shown, %d full + %d compact arc lines", door.name, len(ids), full, len(lines)-full)
	}
}

// TestTheFleetReportCountsTheLinesItCannotShow: a session whose host could
// not read Cairn has no compact line, so where the report falls back to
// compact lines it carries none — and arcs_omitted counts exactly those.
func TestTheFleetReportCountsTheLinesItCannotShow(t *testing.T) {
	id := "req-unread"
	unread := map[int]bool{}
	out, err := encodeFleetReport(reportFacts(200, func(i int) *mirror.WindowArc {
		if i%5 == 4 {
			unread[i] = true
			return unreadArc()
		}
		return foundArc()
	}), fleetWindow{Since: "S", Until: "U"}, &id, arcLineNow, nil, overviewMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	ids, lines, omitted := reportArcLines(t, out)
	full := 0
	for full < len(lines) && (isFullArcLine(lines[full]) || strings.Contains(lines[full], "not read")) {
		full++
	}
	// The shown sessions past the full lines that read nothing: no line.
	want := 0
	for i := range ids {
		if i >= full && strings.HasSuffix(ids[i], "-4000-8000-000000000000") && unread[fleetSIDIndex(ids[i])] {
			want++
		}
	}
	if want == 0 {
		t.Fatal("instrument check: no unread session fell into the compact part")
	}
	if omitted != want || len(lines)+omitted != len(ids) {
		t.Fatalf("%d lines, %d omitted for %d shown sessions; want %d omitted (the unread past the full lines)", len(lines), omitted, len(ids), want)
	}
}

// fleetSIDIndex is arcFleetSID's i for one of its ids (mirror: prefixed).
func fleetSIDIndex(id string) int {
	var x uint32
	var i int
	_, _ = fmt.Sscanf(strings.TrimPrefix(id, "mirror:"), "%08x-%04d", &x, &i)
	return i
}

// TestAReportThatCannotFitEvenEmptyIsRefused: when not even a report with no
// session fits, the encoder says so rather than looping or answering over
// its cap.
func TestAReportThatCannotFitEvenEmptyIsRefused(t *testing.T) {
	id := "req-tiny"
	_, err := encodeFleetReport(reportFacts(3, everyFound), fleetWindow{Since: "S", Until: "U"}, &id, arcLineNow, nil, 64)
	if err == nil || err.Error() != "the report does not fit a reply even with no sessions in it" {
		t.Fatalf("err %v, want the does-not-fit refusal", err)
	}
	// Control: a cap that fits one session answers.
	if _, err := encodeFleetReport(reportFacts(3, everyFound), fleetWindow{Since: "S", Until: "U"}, &id, arcLineNow, nil, 4000); err != nil {
		t.Fatalf("control: %v", err)
	}
}

// The poisoned arcs: an invisible character in the home, a credential-shaped
// slug, and a 38-character token-shaped slug — which a compact line cuts
// below the token pattern's 32 characters if it is cut before it is screened.
const (
	poisonHidden = "a\u1680b"
	poisonCred   = "ghp_ABCDEFGH12345678"
	poisonToken  = "abcdefghijklmnopqrstuvwxyz0123456789AB"
)

func poisonedArc(i int) *mirror.WindowArc {
	a := foundArc()
	switch i % 3 {
	case 0:
		a.Arc.Arcs[0].Home = poisonHidden
	case 1:
		a.Arc.Arcs[0].Slug = poisonCred
	case 2:
		// A home whose last run is short and a long one before it, so a
		// compact line cut BEFORE its screen keeps fewer than the token
		// pattern's 32 characters of the run "x/<slug>".
		a.Arc.Arcs[0].Home, a.Arc.Arcs[0].Slug = "alpha.notes.x", poisonToken
	}
	return a
}

// TestNoArcLineCarriesWhatTheScreenWithholds: at fleet scale, where the
// report gives later sessions their compact line, no line — full or compact
// — carries the invisible character on either door, nor on the mail door any
// part of a credential- or token-shaped run; the mail's gap counts are the
// screen's own (one withheld per poisoned home, one removed per poisoned
// slug, over every described session: 67 and 133); and a session whose full line the
// screen changed gets no compact line at all.
func TestNoArcLineCarriesWhatTheScreenWithholds(t *testing.T) {
	id := "req-poison"
	for _, door := range []struct {
		name  string
		mail  *fleetMail
		limit int
	}{{"tool", nil, overviewMaxBytes}, {"mail", &fleetMail{paths: plugins.FleetReportPaths{"/srv/cw"}}, plugins.MaxDraftBytes}} {
		// Short titles: many sessions shown, so the fill reaches compact lines.
		out, err := encodeFleetReport(reportFactsTitled(200, "t", poisonedArc), fleetWindow{Since: "S", Until: "U"}, &id, arcLineNow, door.mail, door.limit)
		if err != nil {
			t.Fatal(err)
		}
		_, lines, _ := reportArcLines(t, out)
		compact := 0
		for _, l := range lines {
			_, body, _ := strings.Cut(l, " ")
			if strings.HasPrefix(body, "arc ") && !strings.Contains(body, " · ") {
				compact++ // a compact found line: "arc <home>/<slug> +N"
			}
			if strings.ContainsRune(l, '\u1680') {
				t.Errorf("%s: a line carries the invisible character: %q", door.name, l)
			}
			if door.mail == nil {
				continue // the tool shows the owner tokens, as in every other field
			}
			for _, part := range []string{"ghp_", poisonToken[:16], poisonToken[16:32]} {
				if strings.Contains(l, part) {
					t.Errorf("%s: a line carries part of a token (%q): %q", door.name, part, l)
				}
			}
		}
		// On the mail door every session's full line was changed by the
		// screen (withheld or cut), so none may have a compact line.
		if door.mail == nil && compact == 0 {
			t.Fatalf("%s: instrument check: the fill never reached compact lines", door.name)
		}
		if door.mail != nil && compact != 0 {
			t.Errorf("%s: %d compact lines for sessions whose full line the screen changed", door.name, compact)
		}
		if door.mail != nil {
			var rep fleetReport
			_ = json.Unmarshal([]byte(out), &rep)
			gaps := strings.Join(rep.Coverage.Gaps, "\n")
			for _, want := range []string{"67 field(s) withheld (an invisible character)", "133 secret-shaped string(s) removed"} {
				if !strings.Contains(gaps, want) {
					t.Errorf("%s: gaps %q, want %q", door.name, gaps, want)
				}
			}
		}
		t.Logf("%s: %d lines, %d compact", door.name, len(lines), compact)
	}
}

// TestACompactLineIsScreenedLikeItsFullLine: a compact line passes the same
// screen as its full one — here its normalisation, on the tool door, where a
// slug spelled in full-width letters is clean and so keeps its compact line:
// that line, like the full one, reads the folded letters.
func TestACompactLineIsScreenedLikeItsFullLine(t *testing.T) {
	id := "req-fold"
	out, err := encodeFleetReport(reportFacts(200, func(int) *mirror.WindowArc {
		a := foundArc()
		a.Arc.Arcs[0].Slug = "\uff27\uff21\uff24-rollout" // "ＧＡＤ-rollout"
		return a
	}), fleetWindow{Since: "S", Until: "U"}, &id, arcLineNow, nil, overviewMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	_, lines, _ := reportArcLines(t, out)
	compact := 0
	for _, l := range lines {
		if !isFullArcLine(l) {
			compact++
		}
		if !strings.Contains(l, "/GAD-rollout") || strings.ContainsRune(l, '\uff27') {
			t.Errorf("a line not screened like its full one: %q", l)
		}
	}
	if compact == 0 {
		t.Fatal("instrument check: no compact line")
	}
}

// TestALongSlugIsNotATokenOnTheMailDoor: an ordinary arc whose home/slug
// joins into 32 token characters ("muster/fleet-arc-reserve-compact") is no
// secret: the screen sees each part on its own, so on the mail door every
// shown session of a fleet past the cap keeps its line, none reading
// [removed], and the later ones their compact lines.
func TestALongSlugIsNotATokenOnTheMailDoor(t *testing.T) {
	id := "req-long-slug"
	out, err := encodeFleetReport(reportFactsTitled(200, "t", func(int) *mirror.WindowArc {
		a := foundArc()
		a.Arc.Arcs[0].Home, a.Arc.Arcs[0].Slug = "muster", "fleet-arc-reserve-compact"
		return a
	}), fleetWindow{Since: "S", Until: "U"}, &id, arcLineNow, &fleetMail{paths: plugins.FleetReportPaths{"/srv/cw"}}, plugins.MaxDraftBytes)
	if err != nil {
		t.Fatal(err)
	}
	ids, lines, omitted := reportArcLines(t, out)
	if len(lines) != len(ids) || omitted != 0 {
		t.Fatalf("%d lines for %d shown sessions, %d omitted: want one each", len(lines), len(ids), omitted)
	}
	compact := 0
	for _, l := range lines {
		if strings.Contains(l, "[removed]") || !strings.Contains(l, "arc muster/fleet-arc-reserve-compact") {
			t.Errorf("a line lost its arc to the screen: %q", l)
		}
		if !isFullArcLine(l) {
			compact++
		}
	}
	if compact == 0 {
		t.Fatal("instrument check: no compact line")
	}
	var rep fleetReport
	_ = json.Unmarshal([]byte(out), &rep)
	if g := strings.Join(rep.Coverage.Gaps, "\n"); strings.Contains(g, "secret-shaped") {
		t.Errorf("gaps count a secret that is not one: %q", g)
	}
}
