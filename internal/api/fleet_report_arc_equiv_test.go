package api

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
)

// THE ARCS BLOCK IS SIZED FROM PER-LINE BYTES, NEVER BY RE-RENDERING IT
// (fleetArcSizer). What these tests hold, with no copy of an earlier form:
// the sizer's sum is the rendered block's size; the report's fill keeps the
// largest block its policy allows within the budget; the report's cap is held
// on the rendered bytes; and the keys are the brute-force spec's.

// equivCase is one generated report input.
type equivCase struct {
	name  string
	c     fleetCollected
	mail  *fleetMail
	limit int
}

// equivPieces is what generated arc text is drawn from: plain words, long
// names (cut at fleetArcNameRunes), text JSON or asciiJSON escapes (quotes,
// backslashes, non-ASCII, a surrogate pair, U+2028, invalid UTF-8), text the
// fence rewrites (the marker word, the nonce, a fence line), and the screen's
// poisons: a hidden character (the line withheld) and secret shapes (cut on
// the mail door: that session gets no compact line).
var equivPieces = []string{"alpha", "notes", "gadget", "rollout", "fleet", "queue", "mirror", "sizing", "x", "a-b-c",
	strings.Repeat("long", 20), "é", "日本語", "🚀", `"q"`, `back\slash`, "<&>", " ", "\xff", "tab\there", "line\nbreak",
	arcNonce, "CAIRN-ARC", "<<<end cairn-arc nonce=" + arcNonce + ">>>", "| ",
	poisonHidden, poisonCred, poisonToken}

func equivText(r *rand.Rand, maxWords int, sep string) string {
	n := 1 + r.Intn(maxWords)
	w := make([]string, n)
	for i := range w {
		if r.Intn(4) == 0 {
			w[i] = equivPieces[r.Intn(len(equivPieces))]
		} else {
			w[i] = equivPieces[r.Intn(10)]
		}
	}
	return strings.Join(w, sep)
}

// equivArc is a random arc: none pushed, not read, none recorded, found with
// no item, or found with an item of random parts.
func equivArc(r *rand.Rand) *mirror.WindowArc {
	switch k := r.Intn(24); {
	case k == 0:
		return nil
	case k == 1:
		return &mirror.WindowArc{Arc: mirror.CairnArc{Status: mirror.CairnUnreachable, ReadAt: arcRead()}}
	case k == 2:
		return &mirror.WindowArc{Arc: mirror.CairnArc{Status: "weird " + equivText(r, 3, " "), ReadAt: 0}}
	case k < 6:
		return &mirror.WindowArc{Arc: mirror.CairnArc{Status: mirror.CairnNoArc, ReadAt: arcRead()}}
	case k == 6:
		return &mirror.WindowArc{Arc: mirror.CairnArc{Status: mirror.CairnFound, ReadAt: arcRead()}}
	}
	it := mirror.CairnArcItem{Home: equivText(r, 3, "."), Slug: equivText(r, 5, "-"),
		Status: []string{"open", "closed", "unknown", "", equivText(r, 2, " ")}[r.Intn(5)],
		Role:   []string{"originated", "touched", "", equivText(r, 2, " ")}[r.Intn(4)]}
	if r.Intn(3) > 0 {
		it.StateNow = []string{equivText(r, 14, " ")}
	}
	// Some lines short, some at the full form's byte cap.
	if r.Intn(5) == 0 {
		it.Home, it.Slug = "a", "b"
		it.StateNow, it.Status, it.Role = nil, "", ""
	}
	return &mirror.WindowArc{Count: r.Intn(5), Arc: mirror.CairnArc{Status: mirror.CairnFound, ReadAt: arcRead() - int64(r.Intn(1e8)),
		Damaged: r.Intn(8) == 0, Arcs: []mirror.CairnArcItem{it}}}
}

const equivHex = "0123456789abcdef"

// equivSID is a session id: usually a fresh UUID; often one sharing a long
// start with an earlier one (its key must grow past fleetArcKeyMin); sometimes
// an earlier one exactly (no prefix sets it apart: the full id), or no UUID.
func equivSID(r *rand.Rand, prev []string) string {
	fresh := func(keep string) string {
		b := []byte(keep)
		for len(b) < 36 {
			switch len(b) {
			case 8, 13, 18, 23:
				b = append(b, '-')
			default:
				b = append(b, equivHex[r.Intn(16)])
			}
		}
		return string(b)
	}
	switch k := r.Intn(20); {
	case len(prev) > 0 && k < 6:
		p := prev[r.Intn(len(prev))]
		if len(p) != 36 {
			return fresh("")
		}
		return fresh(p[:8+r.Intn(28)])
	case len(prev) > 0 && k == 6:
		return prev[r.Intn(len(prev))]
	case k == 7:
		return "NOT-A-UUID-" + equivText(r, 2, "")
	case k == 8:
		return strings.ToUpper(fresh(""))
	case k == 9 && r.Intn(40) == 0:
		// An id so long its line alone overflows the slice.
		return "GIANT-" + strings.Repeat("g", 5000)
	}
	return fresh("")
}

// equivFleet is n random sessions: mostly mirrored windows, some agents (a
// shown row with no arc line), some outside the mail door's prefixes or with
// no known directory, titles of random length.
func equivFleet(r *rand.Rand, n int) fleetCollected {
	c := fleetCollected{ArcNonce: arcNonce, Online: []string{"h1"}}
	var sids []string
	for i := 0; i < n; i++ {
		f := fleetFact{Name: equivText(r, 2, " "), Title: equivText(r, 2, " "), Host: "h1", Where: "w:1", Repo: "org/repo",
			State: "active", FirstAt: arcLineNow, LastAt: arcLineNow, Cwd: "/srv/cw/app"}
		switch k := r.Intn(30); {
		case k == 0:
			f.Cwd = "/elsewhere"
		case k == 1:
			f.Cwd = ""
		}
		if r.Intn(12) == 0 {
			f.Subject = focus.AgentSubject(int64(i + 1))
		} else {
			sid := equivSID(r, sids)
			sids = append(sids, sid)
			f.Subject = focus.MirrorSubject(sid)
			f.Arc = equivArc(r)
		}
		for j := 0; j < r.Intn(3); j++ {
			f.Titles = append(f.Titles, focus.TitleAt{Title: equivText(r, 1+r.Intn(30), " "), At: arcLineNow})
		}
		c.Facts = append(c.Facts, f)
	}
	return c
}

// fleetArcEquivCases is the generated cases: every session count from 0 to
// 40 (the 4 KiB slice's boundary falls inside that range for full lines),
// then counts spread to 220, each through both doors, the doors' real caps
// and random ones (down to caps no report fits).
func fleetArcEquivCases() []equivCase {
	r := rand.New(rand.NewSource(20))
	mail := &fleetMail{paths: plugins.FleetReportPaths{"/srv/cw"}}
	var out []equivCase
	add := func(n int) {
		c := equivFleet(r, n)
		limits := []int{overviewMaxBytes, plugins.MaxDraftBytes, 1500 + r.Intn(30000)}
		if r.Intn(10) == 0 {
			limits = append(limits, r.Intn(1500))
		}
		for _, limit := range limits {
			out = append(out, equivCase{fmt.Sprintf("tool/%d/%d", n, limit), c, nil, limit},
				equivCase{fmt.Sprintf("mail/%d/%d", n, limit), c, mail, limit})
		}
	}
	for n := 0; n <= 40; n++ {
		add(n)
		add(n)
	}
	for i := 0; i < 40; i++ {
		add(41 + r.Intn(80))
	}
	for i := 0; i < 5; i++ {
		add(120 + r.Intn(100))
	}
	// The edges no random draw is sure to reach: a first line that alone
	// overflows the room its row leaves (no block, every line omitted: an
	// id over half the cap), and caps no report fits.
	for n := 1; n <= 4; n++ {
		c := equivFleet(r, n)
		c.Facts[0].Subject, c.Facts[0].Arc = focus.MirrorSubject("GIANT-"+strings.Repeat("g", 9000)), foundArc()
		c.Facts[0].Cwd = "/srv/cw/app"
		for _, limit := range []int{plugins.MaxDraftBytes, 20000, 200} {
			out = append(out, equivCase{fmt.Sprintf("giant-tool/%d/%d", n, limit), c, nil, limit},
				equivCase{fmt.Sprintf("giant-mail/%d/%d", n, limit), c, mail, limit})
		}
	}
	return out
}

// fleetArcCapCases is the generated cases of at most 40 sessions: the cap
// test forces extra renders, so it takes these to stay quick.
func fleetArcCapCases() []equivCase {
	var out []equivCase
	for _, k := range fleetArcEquivCases() {
		if len(k.c.Facts) <= 40 {
			out = append(out, k)
		}
	}
	return out
}

// fleetArcEquivTranscript is one case's output, or its error, as text.
func fleetArcEquivTranscript(out string, err error) string {
	if err != nil {
		return "error: " + err.Error()
	}
	return out
}

// TestTheArcSizerIsTheRenderedBlocksSize: for random line sets — keyed and
// unkeyed, every kind of generated text, the marker word and nonce inside —
// the sizer's frame plus line bytes equals what the rendered block takes, in
// both encodings an answer uses (asciiJSON, toolJSON), at every line count
// from 0 past 100 (the count's digits are in the opening marker).
func TestTheArcSizerIsTheRenderedBlocksSize(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for _, enc := range []struct {
		name string
		f    func(string) string
	}{{"ascii", func(v string) string { return asciiJSON(v) }}, {"tool", toolJSONString}} {
		z := newFleetArcSizer(arcNonce, enc.f)
		for i := 0; i < 400; i++ {
			var es []fleetArcEntry
			for j := r.Intn(130); j > 0; j-- {
				e := fleetArcEntry{id: "mirror:" + equivSID(r, nil), line: equivText(r, 20, " ")}
				if r.Intn(3) > 0 {
					e.key = equivText(r, 2, "")
				}
				es = append(es, e)
			}
			got := z.frame(len(es))
			for _, e := range es {
				got += z.line(e)
			}
			if want := len(`,"arcs":`) + len(enc.f(fleetArcsBlock(es, arcNonce))); got != want {
				t.Fatalf("%s: %d lines: the sizer says %d bytes, the rendered block takes %d", enc.name, len(es), got, want)
			}
		}
	}
}

// TestTheReportCapHoldsOnTheRenderedBytes: a fill whose plans understate
// their size (every plan says it takes no bytes) still yields a report
// within its cap — the encoder re-checks the rendered bytes and drops
// sessions on — and, since the first count of sessions whose rendered report
// fits is what both find, the very same report.
func TestTheReportCapHoldsOnTheRenderedBytes(t *testing.T) {
	id := "req-equiv"
	w := fleetWindow{Since: "S", Until: "U", Zone: "UTC"}
	understated := func(listed []fleetArcAt, keys map[string]string, budget int, z *fleetArcSizer) fleetArcPlan {
		p := fillFleetArcs(listed, keys, budget, z)
		p.bytes = 0
		return p
	}
	reached := 0
	for _, k := range fleetArcCapCases() {
		got, gerr := encodeFleetReportFill(k.c, w, &id, arcLineNow, k.mail, k.limit, understated)
		want, werr := encodeFleetReport(k.c, w, &id, arcLineNow, k.mail, k.limit)
		if g, w := fleetArcEquivTranscript(got, gerr), fleetArcEquivTranscript(want, werr); g != w {
			t.Fatalf("%s: with understated plans the report differs:\n got %.300q\nwant %.300q", k.name, g, w)
		}
		if gerr == nil && len(got) > k.limit {
			t.Fatalf("%s: %d bytes, over the cap %d", k.name, len(got), k.limit)
		}
		if strings.Contains(got, `"arcs":`) && !strings.Contains(got, `"omitted":0,`) {
			reached++
		}
	}
	// Positive control: cases where sessions were dropped with a block in
	// the answer, where an understated plan is rendered and refused (that
	// the refusal is what keeps the cap is the mutation check's: return the
	// first rendered plan unchecked and this test fails).
	if reached == 0 {
		t.Fatal("instrument check: no case dropped sessions with an arcs block")
	}
}

// oldFleetArcKeys is fleetArcKeys as it was first written — for each id and
// each length from fleetArcKeyMin up, a count of the shown ids starting with
// that prefix — kept here only, as the oracle the sorted form must equal.
func oldFleetArcKeys(ids []string) map[string]string {
	var suffixes []string
	for _, id := range ids {
		if u, ok := strings.CutPrefix(id, string(focus.KindMirror)+":"); ok {
			suffixes = append(suffixes, u)
		}
	}
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		out[id] = id
		u, ok := strings.CutPrefix(id, string(focus.KindMirror)+":")
		if !ok || !fleetArcUUID.MatchString(u) {
			continue
		}
		for k := fleetArcKeyMin; k <= len(u); k++ {
			n := 0
			for _, o := range suffixes {
				if strings.HasPrefix(o, u[:k]) {
					n++
				}
			}
			if n == 1 {
				out[id] = u[:k]
				break
			}
		}
	}
	return out
}

// TestTheArcKeysMatchTheirFirstForm: on random shown sets — fresh ids, ids
// sharing up to 35 characters, the same id twice, ids that are no UUID
// (some a prefix of another), agents — every key is the first form's.
func TestTheArcKeysMatchTheirFirstForm(t *testing.T) {
	r := rand.New(rand.NewSource(9))
	longer := 0
	for i := 0; i < 3000; i++ {
		var ids, sids []string
		for j := r.Intn(60); j > 0; j-- {
			switch r.Intn(15) {
			case 0:
				ids = append(ids, fmt.Sprintf("agent:%d", r.Intn(5)))
			case 1:
				if len(sids) > 0 {
					// A start of a shown id, as an id that is no UUID.
					p := sids[r.Intn(len(sids))]
					ids = append(ids, "mirror:"+p[:r.Intn(len(p)+1)])
					continue
				}
				fallthrough
			default:
				sid := equivSID(r, sids)
				sids = append(sids, sid)
				ids = append(ids, "mirror:"+sid)
			}
		}
		got, want := fleetArcKeys(ids), oldFleetArcKeys(ids)
		for _, id := range ids {
			if got[id] != want[id] {
				t.Fatalf("ids %q: %q is keyed %q, want %q", ids, id, got[id], want[id])
			}
			if k := want[id]; len(k) > fleetArcKeyMin && !strings.HasPrefix(k, "mirror:") {
				longer++
			}
		}
		if len(got) != len(want) {
			t.Fatalf("ids %q: %d keys, want %d", ids, len(got), len(want))
		}
	}
	if longer == 0 {
		t.Fatal("instrument check: no key grew past the minimum")
	}
}

// TestTheArcFillKeepsTheLargestBlockThatFits: at line counts on both sides of
// a digit boundary of the opening marker's count (9/10, 99/100) and elsewhere,
// under every budget where the fill's choice can change (each candidate
// block's exact size, rendered, and a byte either side), the plan
//
//   - has the policy's shape: the first lines full, every later one compact
//     where it has a compact line, cut from the end only when no full line is
//     kept;
//   - renders to at most its budget, and its bytes are the rendered block's;
//   - is maximal: the next line the policy would add — the next compact line,
//     then each compact line made full in order — would not fit;
//   - omits exactly the listed sessions it carries no line for.
//
// So a size off by a byte anywhere (a count's digit, a line, the frame)
// breaks maximality or the budget at some budget.
func TestTheArcFillKeepsTheLargestBlockThatFits(t *testing.T) {
	r := rand.New(rand.NewSource(13))
	render := func(es []fleetArcEntry) int {
		if len(es) == 0 {
			return 0
		}
		return len(`,"arcs":`) + len(asciiJSON(fleetArcsBlock(es, arcNonce)))
	}
	for _, n := range []int{1, 2, 5, 9, 10, 11, 20, 99, 100} {
		var listed []fleetArcAt
		var ids []string
		for i := 0; i < n; i++ {
			id := "mirror:" + equivSID(r, nil)
			ids = append(ids, id)
			a := fleetArcAt{row: i, e: fleetArcEntry{id: id, line: "arc " + equivText(r, 8, " ") + " · read now"}}
			if r.Intn(4) > 0 {
				a.compact = "arc " + equivText(r, 2, "")
			}
			listed = append(listed, a)
		}
		keys := fleetArcKeys(ids)
		// block is the policy's candidate: listed's first keep, the first
		// full of them full, the rest on their compact line (none: left out).
		block := func(full, keep int) []fleetArcEntry {
			var es []fleetArcEntry
			for i, a := range listed[:keep] {
				e := a.e
				e.key = keys[e.id]
				if i >= full {
					if a.compact == "" {
						continue
					}
					e.line = a.compact
				}
				es = append(es, e)
			}
			return es
		}
		var budgets []int
		for k := 0; k <= n; k++ {
			for _, es := range [][]fleetArcEntry{block(k, n), block(0, k)} {
				if b := render(es); b > 0 {
					budgets = append(budgets, b-1, b, b+1)
				}
			}
		}
		z := newFleetArcSizer(arcNonce, func(v string) string { return asciiJSON(v) })
		for _, budget := range budgets {
			p := fillFleetArcs(listed, keys, budget, z)
			// The shape: full counts the leading full lines, keep how far
			// into listed the lines reach.
			full, keep, j := 0, 0, 0
			for i, a := range listed {
				if j == len(p.entries) || p.entries[j].id != a.e.id {
					if a.compact != "" || i < full {
						break // a line the policy would carry is missing
					}
					keep = i + 1
					continue
				}
				switch e := p.entries[j]; {
				case e.line == a.e.line && full == i:
					full++
				case e.line != a.compact || a.compact == "":
					t.Fatalf("%d lines, budget %d: line %d is neither its full line in the leading run nor its compact one: %q", n, budget, i, e.line)
				}
				if e := p.entries[j]; e.key != keys[e.id] {
					t.Fatalf("%d lines, budget %d: line %d keyed %q, want %q", n, budget, i, e.key, keys[e.id])
				}
				j++
				keep = i + 1
			}
			if j != len(p.entries) {
				t.Fatalf("%d lines, budget %d: the plan's lines are not the policy's shape (%d of %d placed)", n, budget, j, len(p.entries))
			}
			if full > 0 && keep < n {
				t.Fatalf("%d lines, budget %d: %d full lines kept, yet lines cut from the end at %d", n, budget, full, keep)
			}
			got := render(p.entries)
			if got > budget || p.bytes != got {
				t.Fatalf("%d lines, budget %d: the block renders to %d bytes, the plan says %d", n, budget, got, p.bytes)
			}
			if p.omitted != n-len(p.entries) {
				t.Fatalf("%d lines, budget %d: %d omitted, %d lines of %d", n, budget, p.omitted, len(p.entries), n)
			}
			// The next line the policy would add.
			var next []fleetArcEntry
			switch {
			case full == n:
				continue // every line full: nothing to add
			case full == 0 && keep < n:
				i := keep
				for i < n && listed[i].compact == "" {
					i++
				}
				if i < n {
					next = block(0, i+1)
				} else {
					next = block(1, n)
				}
			default:
				next = block(full+1, n)
			}
			if render(next) <= budget {
				t.Fatalf("%d lines, budget %d: the plan keeps %d lines (%d full) in %d bytes, but the next candidate (%d lines) fits in %d",
					n, budget, len(p.entries), full, got, len(next), render(next))
			}
		}
	}
}

// TestTheArcNeedIsTheRenderedBlockCappedAtTheSlice: the room fleet_list and
// sessions_overview hold for their arc lines while admitting rows
// (fleetArcNeed) is the rendered block's size in their encoding (toolJSON),
// capped at fleetArcReserveBytes — on random line sets whose rendered size
// falls below, at and above the 4 KiB slice.
func TestTheArcNeedIsTheRenderedBlockCappedAtTheSlice(t *testing.T) {
	r := rand.New(rand.NewSource(17))
	z := newFleetArcSizer(arcNonce, toolJSONString)
	below, above := 0, 0
	for i := 0; i < 300; i++ {
		var es []fleetArcEntry
		for j := r.Intn(60); j > 0; j-- {
			e := fleetArcEntry{id: "mirror:" + equivSID(r, nil), line: equivText(r, 12, " ")}
			if r.Intn(3) > 0 {
				e.key = equivText(r, 1, "")
			}
			es = append(es, e)
		}
		want := 0
		if len(es) > 0 {
			want = min(len(`,"arcs":`)+len(toolJSON(fleetArcsBlock(es, arcNonce))), fleetArcReserveBytes)
			if want < fleetArcReserveBytes {
				below++
			} else {
				above++
			}
		}
		if got := fleetArcNeed(z, es); got != want {
			t.Fatalf("%d lines: fleetArcNeed is %d, the rendered block (capped) takes %d", len(es), got, want)
		}
	}
	// Blocks under the slice and at or over it are both reached.
	if below == 0 || above == 0 {
		t.Fatalf("instrument check: %d blocks under the slice, %d at or over it", below, above)
	}
	// Just under and just over the edge: grow one set a line at a time.
	var es []fleetArcEntry
	for k := 0; k < 200 && fleetArcNeed(z, es) < fleetArcReserveBytes; k++ {
		es = append(es, fleetArcEntry{id: "mirror:" + equivSID(r, nil), line: "arc " + equivText(r, 3, " ")})
		want := min(len(`,"arcs":`)+len(toolJSON(fleetArcsBlock(es, arcNonce))), fleetArcReserveBytes)
		if got := fleetArcNeed(z, es); got != want {
			t.Fatalf("%d lines, near the edge: fleetArcNeed is %d, the rendered block (capped) takes %d", len(es), got, want)
		}
	}
	if fleetArcNeed(z, es) != fleetArcReserveBytes {
		t.Fatal("instrument check: the grown set never reached the slice")
	}
}
