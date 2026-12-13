package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
)

// THE FLEET REPORT'S ARC SIZING IS BYTE-IDENTICAL TO ITS FIRST FORM. The arcs
// block's size probes are computed from per-line byte counts instead of
// re-rendering the block; nothing a reader sees may move. Two witnesses:
//
//   - fleetArcEquivDigest is the SHA-256 of every generated case's output,
//     captured by running this generator against the encoder BEFORE the
//     change (the whole encodeFleetReport: both doors, the drop loop, the
//     keys, the fill);
//   - the old fill itself (oldFillFleetArcs, kept here only, as the oracle)
//     runs beside the new one on the same cases through
//     encodeFleetReportFill, comparing every output and every omitted count.

// fleetArcEquivDigest is the SHA-256 of fleetArcEquivTranscript over
// fleetArcEquivCases, captured from the encoder before the per-line sizing.
const fleetArcEquivDigest = "6df40aba579d2db972597556c4ec606e3ac1860d67505249b33c87e6cabd6618"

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

// fleetArcEquivOracleCases is the cases of at most 80 sessions: the ones the
// tests that also run the slow first form (or force extra renders) take, so
// they stay quick. The digest test takes every case.
func fleetArcEquivOracleCases() []equivCase {
	var out []equivCase
	for _, k := range fleetArcEquivCases() {
		if len(k.c.Facts) <= 80 {
			out = append(out, k)
		}
	}
	return out
}

// fleetArcEquivTranscript is one case's output as the digest reads it.
func fleetArcEquivTranscript(out string, err error) string {
	if err != nil {
		return "error: " + err.Error()
	}
	return out
}

// equivStats is what the generated outputs reach, as positive controls: an
// equivalence over cases that never reach a regime proves nothing about it.
type equivStats struct {
	cases, refused, withBlock, omitted, mixed, compactOnly, longKey, fullKey, withheld, onlyOmitted, nearSlice int
}

// equivLineCompact reports whether an arcs-block line is a compact one: "arc:
// none recorded" alone, or an arc's key with no " · " part within the compact
// form's cap (every full found line carries " · <age>", or is cut past the
// compact cap).
func equivLineCompact(l string) bool {
	return l == "arc: none recorded" || (strings.HasPrefix(l, "arc ") && !strings.Contains(l, " · ") && len(l) <= fleetArcCompactBytes)
}

func (st *equivStats) read(t *testing.T, out string, err error) {
	st.cases++
	if err != nil {
		st.refused++
		return
	}
	var m struct {
		Arcs        string `json:"arcs"`
		ArcsOmitted int    `json:"arcs_omitted"`
	}
	if e := json.Unmarshal([]byte(out), &m); e != nil {
		t.Fatalf("not JSON: %v", e)
	}
	if m.ArcsOmitted > 0 {
		st.omitted++
		if m.Arcs == "" {
			st.onlyOmitted++
		}
	}
	if m.Arcs == "" {
		return
	}
	st.withBlock++
	// A block within a line of the slice's edge: the fill decided there.
	if b := len(`,"arcs":`) + len(asciiJSON(m.Arcs)); b > fleetArcReserveBytes-fleetArcFullBytes && b <= fleetArcReserveBytes {
		st.nearSlice++
	}
	full, compact := 0, 0
	for _, l := range strings.Split(m.Arcs, "\n") {
		l, ok := strings.CutPrefix(l, "| ")
		if !ok {
			continue
		}
		key, rest, _ := strings.Cut(l, " ")
		if strings.HasPrefix(key, "mirror:") {
			st.fullKey++
		} else if len(key) > fleetArcKeyMin {
			st.longKey++
		}
		if strings.Contains(rest, "withheld by muster") {
			st.withheld++
		}
		if equivLineCompact(rest) {
			compact++
		} else {
			full++
		}
	}
	switch {
	case full > 0 && compact > 0:
		st.mixed++
	case compact > 0:
		st.compactOnly++
	}
}

// TestTheFleetReportMatchesItsPinnedOutputs: every generated case's output,
// hashed together, is the digest captured before the per-line sizing.
func TestTheFleetReportMatchesItsPinnedOutputs(t *testing.T) {
	id := "req-equiv"
	h := sha256.New()
	var st equivStats
	for _, k := range fleetArcEquivCases() {
		out, err := encodeFleetReport(k.c, fleetWindow{Since: "S", Until: "U", Zone: "UTC"}, &id, arcLineNow, k.mail, k.limit)
		st.read(t, out, err)
		fmt.Fprintf(h, "%s\x00%s\x00", k.name, fleetArcEquivTranscript(out, err))
	}
	got := hex.EncodeToString(h.Sum(nil))
	t.Logf("%d cases: %d refused, %d with a block, %d with lines omitted (%d with no block), %d mixed full/compact, "+
		"%d compact only, %d within a full line of the slice's edge, %d lines under a lengthened key, %d under a full id, %d withheld",
		st.cases, st.refused, st.withBlock, st.omitted, st.onlyOmitted, st.mixed, st.compactOnly, st.nearSlice, st.longKey, st.fullKey, st.withheld)
	if got != fleetArcEquivDigest {
		t.Fatalf("the outputs' digest is %s, want %s", got, fleetArcEquivDigest)
	}
}

// oldFillFleetArcs is fillFleetArcs as it was first written — every probe
// renders and encodes its whole candidate block — kept here only, as the
// oracle the per-line sizing must equal. Its plan's bytes are its chosen
// block's, rendered and measured.
func oldFillFleetArcs(listed []fleetArcAt, keys map[string]string, budget int, z *fleetArcSizer) fleetArcPlan {
	arcBytes := func(block string) int { return len(`,"arcs":`) + len(asciiJSON(block)) }
	mixed := func(full, keep int) []fleetArcEntry {
		var out []fleetArcEntry
		for i, a := range listed[:keep] {
			e := a.e
			e.key = keys[e.id]
			if i >= full {
				if a.compact == "" {
					continue
				}
				e.line = a.compact
			}
			out = append(out, e)
		}
		return out
	}
	fits := func(es []fleetArcEntry) bool {
		return len(es) == 0 || arcBytes(fleetArcsBlock(es, z.nonce)) <= budget
	}
	pick := func(es []fleetArcEntry) fleetArcPlan {
		if len(es) == 0 {
			return fleetArcPlan{omitted: len(listed)}
		}
		return fleetArcPlan{entries: es, omitted: len(listed) - len(es), bytes: arcBytes(fleetArcsBlock(es, z.nonce))}
	}
	n := len(listed)
	if fits(mixed(n, n)) {
		return pick(mixed(n, n))
	}
	if fits(mixed(0, n)) {
		lo, hi := 0, n
		for hi-lo > 1 {
			mid := (lo + hi) / 2
			if fits(mixed(mid, n)) {
				lo = mid
			} else {
				hi = mid
			}
		}
		return pick(mixed(lo, n))
	}
	lo, hi := 0, n
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		if fits(mixed(0, mid)) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return pick(mixed(0, lo))
}

// TestTheArcFillMatchesItsFirstForm: on every generated case the report with
// the per-line fill is byte-identical to the report with the first form's
// fill (oldFillFleetArcs), arcs_omitted and coverage included.
func TestTheArcFillMatchesItsFirstForm(t *testing.T) {
	id := "req-equiv"
	w := fleetWindow{Since: "S", Until: "U", Zone: "UTC"}
	differ := 0
	cases := fleetArcEquivOracleCases()
	for _, k := range cases {
		got, gerr := encodeFleetReport(k.c, w, &id, arcLineNow, k.mail, k.limit)
		want, werr := encodeFleetReportFill(k.c, w, &id, arcLineNow, k.mail, k.limit, oldFillFleetArcs)
		if g, w := fleetArcEquivTranscript(got, gerr), fleetArcEquivTranscript(want, werr); g != w {
			differ++
			if differ <= 3 {
				t.Errorf("%s: the per-line fill's report differs from the first form's:\n got %.300q\nwant %.300q", k.name, g, w)
			}
		}
	}
	if differ > 0 {
		t.Fatalf("%d of %d cases differ", differ, len(cases))
	}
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
	for _, k := range fleetArcEquivOracleCases() {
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

// oldWithArcKeys, oldFleetArcNeed, oldAdmitFleetRows and oldFitFleetArcs are
// fleet_list's and sessions_overview's arc sizing as first written — every
// probe renders and encodes its whole candidate block, keyed by the first
// form of the keys — kept here only, as the oracle.
func oldWithArcKeys(entries []fleetArcEntry, shown []string) []fleetArcEntry {
	keys := oldFleetArcKeys(shown)
	out := make([]fleetArcEntry, len(entries))
	for i, e := range entries {
		e.key = keys[e.id]
		out[i] = e
	}
	return out
}

func oldFleetArcNeed(entries []fleetArcEntry, nonce string) int {
	if len(entries) == 0 {
		return 0
	}
	return min(len(`,"arcs":`)+len(toolJSON(fleetArcsBlock(entries, nonce))), fleetArcReserveBytes)
}

func oldAdmitFleetRows(rows []any, ids []string, lines []fleetArcEntry, size, limit int, nonce string) (shown []any, arcs []fleetArcEntry, newSize int) {
	shown = []any{}
	need := 0
	for i, r := range rows {
		n := len(toolJSON(r)) + 1
		next, nextNeed := arcs, need
		if lines[i].id != "" {
			next = append(arcs[:len(arcs):len(arcs)], lines[i])
			if need < fleetArcReserveBytes {
				nextNeed = oldFleetArcNeed(oldWithArcKeys(next, ids[:i+1]), nonce)
			}
		}
		if len(shown) > 0 && size+n+nextNeed > limit {
			break
		}
		size += n
		shown, arcs, need = append(shown, r), next, nextNeed
	}
	return shown, oldWithArcKeys(arcs, ids[:len(shown)]), size
}

func oldFitFleetArcs(out map[string]any, size, limit int, entries []fleetArcEntry, nonce string) {
	if len(entries) == 0 {
		return
	}
	for keep := len(entries); keep > 0; keep-- {
		block := fleetArcsBlock(entries[:keep], nonce)
		room := 0
		if keep < len(entries) {
			room = fleetArcsOmittedRoom
		}
		if size+len(`,"arcs":`)+len(toolJSON(block))+room <= limit {
			out["arcs"] = block
			if keep < len(entries) {
				out["arcs_omitted"] = len(entries) - keep
			}
			return
		}
	}
	if size+fleetArcsOmittedRoom <= limit {
		out["arcs_omitted"] = len(entries)
	}
}

// TestTheRowArcSizingMatchesItsFirstForm: fleet_list's and
// sessions_overview's admission (admitFleetRows) and fit (fitFleetArcs), on
// random pages — compact and full rows, colliding and duplicate ids, rows
// with no line, every kind of generated arc text — under random caps, admit
// the same rows with the same keyed lines and the same size, and fit the
// same block and arcs_omitted, as the first form.
func TestTheRowArcSizingMatchesItsFirstForm(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	var blocks, cut, none, truncated int
	for i := 0; i < 700; i++ {
		n := r.Intn(90)
		if i%20 == 0 {
			n = 90 + r.Intn(130)
		}
		var rows []any
		var ids, sids []string
		var lines []fleetArcEntry
		for j := 0; j < n; j++ {
			sid := equivSID(r, sids)
			sids = append(sids, sid)
			id := "mirror:" + sid
			if r.Intn(2) == 0 {
				rows = append(rows, id+" | "+equivText(r, 30, " "))
			} else {
				rows = append(rows, map[string]any{"id": id, "focus": equivText(r, 40, " ")})
			}
			ids = append(ids, id)
			e := fleetArcEntry{}
			if a := equivArc(r); a != nil {
				if l := fleetArcLine(a, arcLineNow, r.Intn(2) == 0); l != "" {
					e = fleetArcEntry{id: id, line: l}
				}
			}
			lines = append(lines, e)
		}
		size, limit := 20+r.Intn(400), 1000+r.Intn(33000)
		gotRows, gotArcs, gotSize := admitFleetRows(rows, ids, lines, size, limit, arcNonce)
		wantRows, wantArcs, wantSize := oldAdmitFleetRows(rows, ids, lines, size, limit, arcNonce)
		if toolJSON(gotRows) != toolJSON(wantRows) || gotSize != wantSize || !reflect.DeepEqual(gotArcs, wantArcs) {
			t.Fatalf("case %d: admitted %d rows (size %d, %d lines), want %d (size %d, %d lines)", i, len(gotRows), gotSize,
				len(gotArcs), len(wantRows), wantSize, len(wantArcs))
		}
		if len(gotRows) < len(rows) {
			truncated++
		}
		// The fit, at the admitted size and at random tighter ones.
		for _, sz := range []int{gotSize, gotSize + r.Intn(limit+1)} {
			got, want := map[string]any{}, map[string]any{}
			fitFleetArcs(got, sz, limit, gotArcs, arcNonce)
			oldFitFleetArcs(want, sz, limit, wantArcs, arcNonce)
			if toolJSON(got) != toolJSON(want) {
				t.Fatalf("case %d at size %d: fitted %.300q, want %.300q", i, sz, toolJSON(got), toolJSON(want))
			}
			_, b := got["arcs"]
			_, o := got["arcs_omitted"]
			switch {
			case b && o:
				cut++
			case b:
				blocks++
			case o:
				none++
			}
		}
	}
	t.Logf("pages truncated %d; fits: %d whole blocks, %d cut blocks, %d with only a count", truncated, blocks, cut, none)
	if truncated == 0 || blocks == 0 || cut == 0 || none == 0 {
		t.Fatal("instrument check: a regime the cases never reached")
	}
}

// TestTheArcFillMatchesItsFirstFormAtEveryBudget: the report's fill, at line
// counts on both sides of a digit boundary of the opening marker's count
// (9/10, 99/100) and elsewhere, under every budget where a choice can move —
// each candidate block's exact size and a byte either side — plans the same
// lines, with the same bytes, as the first form: so a size off by a byte
// anywhere (a count's digit, a line, the frame) moves some budget's choice.
func TestTheArcFillMatchesItsFirstFormAtEveryBudget(t *testing.T) {
	r := rand.New(rand.NewSource(13))
	for _, n := range []int{1, 2, 5, 9, 10, 11, 12, 20, 98, 99, 100, 101, 110} {
		var listed []fleetArcAt
		var ids []string
		for i := 0; i < n; i++ {
			id := "mirror:" + equivSID(r, nil)
			ids = append(ids, id)
			a := fleetArcAt{row: i, e: fleetArcEntry{id: id, line: "arc " + equivText(r, 8, " ")}}
			if r.Intn(4) > 0 {
				a.compact = "arc " + equivText(r, 2, "")
			}
			listed = append(listed, a)
		}
		keys := fleetArcKeys(ids)
		z := newFleetArcSizer(arcNonce, func(v string) string { return asciiJSON(v) })
		// The budgets where a choice can move: each candidate block's exact
		// size (rendered), a byte under it and a byte over.
		var budgets []int
		block := func(full, keep int) {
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
			if len(es) > 0 {
				b := len(`,"arcs":`) + len(asciiJSON(fleetArcsBlock(es, arcNonce)))
				budgets = append(budgets, b-1, b, b+1)
			}
		}
		for k := 0; k <= n; k++ {
			block(k, n)
			block(0, k)
		}
		for _, budget := range budgets {
			got, want := fillFleetArcs(listed, keys, budget, z), oldFillFleetArcs(listed, keys, budget, z)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%d lines, budget %d: planned %d lines (%d bytes, %d omitted), want %d (%d bytes, %d omitted)", n, budget,
					len(got.entries), got.bytes, got.omitted, len(want.entries), want.bytes, want.omitted)
			}
		}
	}
}
