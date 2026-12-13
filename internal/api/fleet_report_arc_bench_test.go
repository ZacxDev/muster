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

// THE FLEET REPORT'S COST AT FLEET SCALE: encodeFleetReport over a fleet
// whose rows overflow the cap, every session carrying a realistic arc line
// (found arcs of varied home/slug/state lengths, with some "none recorded"
// and "not read"), through both doors.

// benchArcWords is the vocabulary benchFleet draws arc names and states from.
var benchArcWords = []string{"alpha", "notes", "gadget", "rollout", "fleet", "report", "arc", "speed", "billing",
	"queue", "mirror", "chief", "sizing", "relay", "cache", "index", "review", "deploy", "budget", "slice"}

// benchWords is n words drawn from benchArcWords joined by sep.
func benchWords(r *rand.Rand, n int, sep string) string {
	w := make([]string, n)
	for i := range w {
		w[i] = benchArcWords[r.Intn(len(benchArcWords))]
	}
	return strings.Join(w, sep)
}

// benchArc is a realistic arc for one session: mostly found, some with none
// recorded, a few not read, a few with no arc pushed at all.
func benchArc(r *rand.Rand) *mirror.WindowArc {
	switch k := r.Intn(20); {
	case k == 0:
		return nil
	case k == 1:
		return &mirror.WindowArc{Arc: mirror.CairnArc{Status: mirror.CairnUnreachable, ReadAt: arcRead()}}
	case k < 5:
		return &mirror.WindowArc{Arc: mirror.CairnArc{Status: mirror.CairnNoArc, ReadAt: arcRead()}}
	}
	it := mirror.CairnArcItem{Home: benchWords(r, 1+r.Intn(2), "."), Slug: benchWords(r, 1+r.Intn(4), "-"),
		Status: []string{"open", "closed", "unknown", ""}[r.Intn(4)], Role: []string{"originated", "touched", ""}[r.Intn(3)]}
	if r.Intn(3) > 0 {
		it.StateNow = []string{benchWords(r, 2+r.Intn(10), " ")}
	}
	return &mirror.WindowArc{Count: 1 + r.Intn(4), Arc: mirror.CairnArc{Status: mirror.CairnFound, ReadAt: arcRead(),
		Damaged: r.Intn(10) == 0, Arcs: []mirror.CairnArcItem{it}}}
}

// benchFleet is n sessions, most recently active first, each with one or two
// focus titles of realistic length and benchArc's arc.
func benchFleet(n int, seed int64) fleetCollected {
	r := rand.New(rand.NewSource(seed))
	c := fleetCollected{ArcNonce: arcNonce, Online: []string{"h1"}}
	for i := 0; i < n; i++ {
		f := fleetFact{Subject: focus.MirrorSubject(arcFleetSID(i)), Name: fmt.Sprintf("s%03d", i), Title: fmt.Sprintf("s%03d", i),
			Host: "h1", Where: fmt.Sprintf("s%03d:1", i), Repo: "org/repo", State: "active", FirstAt: arcLineNow, LastAt: arcLineNow,
			Cwd: "/srv/cw/app", Arc: benchArc(r)}
		for j := 0; j < 1+r.Intn(2); j++ {
			f.Titles = append(f.Titles, focus.TitleAt{Title: benchWords(r, 3+r.Intn(8), " "), At: arcLineNow})
		}
		c.Facts = append(c.Facts, f)
	}
	return c
}

// BenchmarkFleetReportArcs: the report at 200 and at 75 sessions, both doors,
// and the same fleets with no arc line (the -noarcs runs) for reference.
func BenchmarkFleetReportArcs(b *testing.B) {
	id := "req-bench"
	mail := &fleetMail{paths: plugins.FleetReportPaths{"/srv/cw"}}
	for _, n := range []int{75, 200} {
		c := benchFleet(n, 1)
		// bare is the same fleet with no arc line: the cost the arcs add to.
		bare := c
		bare.Facts = append([]fleetFact(nil), c.Facts...)
		for i := range bare.Facts {
			bare.Facts[i].Arc = nil
		}
		for _, door := range []struct {
			name  string
			c     fleetCollected
			mail  *fleetMail
			limit int
		}{{"tool", c, nil, overviewMaxBytes}, {"mail", c, mail, plugins.MaxDraftBytes},
			{"tool-noarcs", bare, nil, overviewMaxBytes}, {"mail-noarcs", bare, mail, plugins.MaxDraftBytes}} {
			c := door.c
			b.Run(fmt.Sprintf("%s/%d", door.name, n), func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, err := encodeFleetReport(c, fleetWindow{Since: "S", Until: "U", Zone: "UTC"}, &id, arcLineNow, door.mail, door.limit); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// benchRows is n fleet_list-shaped rows (compact lines of 100-200 bytes),
// their ids, and each one's arc entry (benchArc's full line; none for no
// line).
func benchRows(n int, seed int64) (rows []any, ids []string, lines []fleetArcEntry) {
	r := rand.New(rand.NewSource(seed))
	for i := 0; i < n; i++ {
		id := focus.MirrorSubject(arcFleetSID(i)).String()
		rows = append(rows, id+" | "+benchWords(r, 15+r.Intn(15), " "))
		ids = append(ids, id)
		e := fleetArcEntry{}
		if l := fleetArcLine(benchArc(r), arcLineNow, false); l != "" {
			e = fleetArcEntry{id: id, line: l}
		}
		lines = append(lines, e)
	}
	return rows, ids, lines
}

// BenchmarkFleetArcRows: fleet_list's and sessions_overview's arc work — rows
// admitted with the arcs' room held, then the block fitted — at 75 and 200
// rows.
func BenchmarkFleetArcRows(b *testing.B) {
	for _, n := range []int{75, 200} {
		rows, ids, lines := benchRows(n, 1)
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, arcs, size := admitFleetRows(rows, ids, lines, 200, overviewMaxBytes-overviewMarkerRoom, arcNonce)
				fitFleetArcs(map[string]any{}, size, overviewMaxBytes-overviewMarkerRoom, arcs, arcNonce)
			}
		})
	}
}
