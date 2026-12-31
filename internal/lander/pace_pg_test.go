package lander_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
)

// TestItSlowsDownBeforeTheLimit: a day with fifty changes waiting, whatever a
// look at them costs. A fifth of every hour's limit is never spent on looking,
// the watch goes on every minute, and it looks as often as the limit lets it.
func TestItSlowsDownBeforeTheLimit(t *testing.T) {
	for _, x := range []struct {
		cost, least, most int // looks in an hour
	}{
		{cost: 27, least: 59, most: 60},  // what fifty cost
		{cost: 200, least: 15, most: 20}, // 4000 to spend: 20
		{cost: 3000, least: 1, most: 2},
	} {
		t.Run(fmt.Sprint("a look costs ", x.cost), func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.gh.open(1)
			w.gh.finishCI()
			w.ask(1)
			w.gh.lookCost = x.cost
			w.gh.looked = nil
			full := func() {
				w.gh.left = []officership.Allowance{{Name: "graphql", Limit: 5000, Left: 5000, Reset: w.now.Add(time.Hour)}, {Name: "core", Limit: 5000, Left: 4990, Reset: w.now.Add(time.Hour)}}
			}
			full()
			w.gh.lookCost = x.cost
			for hour := range 5 {
				before := len(w.gh.looked)
				lowest, gap, seen := 5000, 0, len(w.gh.looked)
				for range 60 {
					w.tick()
					lowest = min(lowest, w.gh.left[0].Left)
					if gap++; len(w.gh.looked) > seen {
						gap, seen = 0, len(w.gh.looked)
					}
					// Spread over the hour, not spent at its start.
					if x.cost == 200 && gap > 6 {
						t.Fatalf("hour %d: no look for %d minutes", hour, gap)
					}
				}
				if n := len(w.gh.looked) - before; n < x.least || n > x.most {
					t.Errorf("hour %d: it looked %d times, want %d to %d", hour, n, x.least, x.most)
				}
				if lowest < 1000-x.cost {
					t.Errorf("hour %d: %d were left", hour, lowest)
				}
				full()
			}
			// However slow, what goes around it is seen in the next pass.
			w.gh.left[0].Left = 10
			w.gh.looked = nil
			w.gh.setMain(w.gh.commit("around it", w.gh.branches["main"]))
			w.tick()
			if len(w.gh.looked) != 0 || w.says(lander.EventDirect, "around it") != 1 {
				t.Fatalf("looked %d times, told %+v", len(w.gh.looked), w.told.owner)
			}
		})
	}
}

// TestWaitingChangesAreOneLook, not one each.
func TestWaitingChangesAreOneLook(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	for n := 1; n <= 12; n++ {
		w.gh.open(n)
		w.ask(n)
	}
	w.gh.looked = nil
	w.tick()
	if len(w.gh.looked) != 1 || len(w.gh.looked[0]) != 12 {
		t.Fatalf("%v", w.gh.looked)
	}
}
