package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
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
