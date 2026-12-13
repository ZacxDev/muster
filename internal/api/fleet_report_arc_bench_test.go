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

// BenchmarkFleetReportArcs: the report at 200 and at 75 sessions, both doors.
func BenchmarkFleetReportArcs(b *testing.B) {
	id := "req-bench"
	mail := &fleetMail{paths: plugins.FleetReportPaths{"/srv/cw"}}
	for _, n := range []int{75, 200} {
		c := benchFleet(n, 1)
		for _, door := range []struct {
			name  string
			mail  *fleetMail
			limit int
		}{{"tool", nil, overviewMaxBytes}, {"mail", mail, plugins.MaxDraftBytes}} {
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
