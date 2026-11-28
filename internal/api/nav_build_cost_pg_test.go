package api

import (
	"context"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/pins"
	"github.com/ZacxDev/muster/internal/recents"
)

// TestMeasureTheNavBuild MEASURES (it asserts nothing about time) what a
// non-session sidebar page's first byte now waits on: navFeatures — the one
// build behind the global switcher bar and the sidebar's first rows — against
// a real Postgres, at two sizes: n sessions, two thirds of them dispatched
// agents (real rows) and a third mirrored windows (the in-memory hub's fake),
// every fifth agent pinned, every agent in the viewer's recents.
//
// The fixture and its control (the one build lists every session, and the
// sidebar's first rows come with it) always run. The TIMING is opt-in
// (MUSTER_MEASURE_NAV=1): a number to read, not a gate — the median of
// testing.Benchmark's ns/op over five runs, logged. (Not a t.Skip without it:
// the suite refuses a skipped test.)
func TestMeasureTheNavBuild(t *testing.T) {
	measure := os.Getenv("MUSTER_MEASURE_NAV") == "1"
	for _, n := range []int{30, 100} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			var pool *pgxpool.Pool
			f := newConnFixtureWith(t, func(ext *Extensions, p *pgxpool.Pool) {
				pool = p
				ext.Pins, ext.Recents, ext.Focus = pins.NewPG(p), recents.NewPG(p), focus.NewPG(p)
			})
			ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: authz.OperatorUserID, Role: authz.RoleAdmin, Via: authz.ViaSession})
			store := agents.NewPG(pool)
			stamp := strconv.FormatInt(time.Now().UnixNano(), 36)
			nAgents := n * 2 / 3
			sys := authz.System(context.Background())
			t.Cleanup(func() { _, _ = pool.Exec(sys, `DELETE FROM agents WHERE name LIKE $1`, "navcost-"+stamp+"-%") })
			for i := 0; i < nAgents; i++ {
				a, err := store.Create(ctx, agents.Agent{Name: "navcost-" + stamp + "-" + strconv.Itoa(i), Namespace: "devpod-nc" + strconv.Itoa(i),
					Status: agents.StatusRunning, HooksToken: "navcost-" + stamp + "-" + strconv.Itoa(i)})
				if err != nil {
					t.Fatal(err)
				}
				if i%5 == 0 {
					if err := f.srv.ext.Pins.PinAgent(ctx, a.ID); err != nil {
						t.Fatal(err)
					}
				}
				if err := f.srv.ext.Recents.VisitAgent(ctx, a.ID); err != nil {
					t.Fatal(err)
				}
			}
			var ws []mirror.Window
			for i := 0; i < n-nAgents; i++ {
				ws = append(ws, mirror.Window{Session: "s" + strconv.Itoa(i), ID: "@" + strconv.Itoa(i+1), Index: 1, Active: true, Claude: true})
			}
			f.srv.ext.Mirror = &fakeMirror{online: true, interactive: true, statusReport: true, v2: &fakeMirrorV2{}, windows: ws}
			// Positive control: the build lists every session of the fixture
			// (counted by its own names: the database may hold other tests'
			// agents), and the sidebar's first rows come with it.
			req := httptest.NewRequest("GET", "/officers", nil).WithContext(ctx)
			feat := f.srv.navFeatures(req)
			if feat.Switcher == nil || feat.NavFirst == nil {
				t.Fatal("the build drew no bar or no sidebar rows")
			}
			ours := 0
			for _, it := range feat.Switcher.All {
				if it.Kind == "mirror" || strings.HasPrefix(it.Href, "/agents/navcost-"+stamp+"-") {
					ours++
				}
			}
			if ours != n {
				t.Fatalf("the build lists %d of the fixture's sessions, want %d", ours, n)
			}
			if !measure {
				return
			}
			var runs []float64
			for r := 0; r < 5; r++ {
				res := testing.Benchmark(func(b *testing.B) {
					for i := 0; i < b.N; i++ {
						_ = f.srv.navFeatures(req)
					}
				})
				runs = append(runs, float64(res.NsPerOp())/1e6)
			}
			sortFloats(runs)
			t.Logf("navFeatures at %d sessions (%d agents, %d windows, %d pinned): median %.2f ms/op (runs %v)",
				n, nAgents, n-nAgents, (nAgents+4)/5, runs[len(runs)/2], runs)
		})
	}
}

func sortFloats(a []float64) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}
