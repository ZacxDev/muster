package lander_test

import (
	"errors"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
)

// big is one file of n bytes of nonsense.
func big(rnd *rand.Rand, path string, n int) []officership.File {
	b := make([]byte, 0, n+100)
	b = append(b, "@@ -0,0 +1 @@"...)
	for len(b) < n {
		b = append(b, "\n+"...)
		for range 78 {
			b = append(b, byte('a'+rnd.IntN(26)))
		}
	}
	return []officership.File{{Path: path, Status: "added", Patch: string(b)}}
}

// TestManyLargeChangesFitInMemory: thirty changes as large as may be asked for,
// and a hold on one. 🔴 The server runs in 768 MiB with everything else in it, so
// what a hold and an ask allocate in all is bounded, not only what stays.
func TestManyLargeChangesFitInMemory(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 1))
	w := newWorld(t, lander.ModeOn)
	const n = 30
	for i := 1; i <= n; i++ {
		w.gh.open(i)
		w.gh.files[i] = big(rnd, strings.Repeat("d/", i)+"x", 690<<10)
		if i < n {
			w.ask(i)
		}
	}
	spent := func(do func()) int {
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		do()
		runtime.ReadMemStats(&b)
		return int((b.TotalAlloc - a.TotalAlloc) >> 20)
	}
	if mb := spent(func() { w.hold(1) }); mb > 16 {
		t.Errorf("a hold allocates %d MiB", mb)
	} else {
		t.Logf("a hold allocates %d MiB", mb)
	}
	if mb := spent(func() { w.ask(n) }); mb > 48 {
		t.Errorf("an ask allocates %d MiB", mb)
	} else {
		t.Logf("an ask allocates %d MiB", mb)
	}
	if !w.change(1).Held || w.change(2).Held {
		t.Error("control: the hold reaches the wrong changes")
	}
}

// TestATooLargeChangeIsRefusedWhenAskedFor, and one that GitHub's client gave up
// on.
func TestATooLargeChangeIsRefusedWhenAskedFor(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.gh.files[1] = big(rand.New(rand.NewPCG(1, 1)), "x", 2<<20)
	_, err := lander.Prepare(w.ctx, w.eng.Cfg, w.gh, lander.Request{PR: 1}, w.now)
	var refused *lander.Refusal
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "split it") {
		t.Fatalf("%v", err)
	}
}

// TestHoldingAgainAndAgainIsOneNotice: with a token, which can press it any
// number of times.
func TestHoldingAgainAndAgainIsOneNotice(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.copyOf(2, 1)
	for range 5 {
		if err := w.pg.Hold(w.ctx, w.change(1).ID, lander.ByToken, w.now); err != nil {
			t.Fatal(err)
		}
		w.tick()
	}
	if got := w.toldOf(lander.EventHold); got != 1 {
		t.Fatalf("told %d times", got)
	}
}
