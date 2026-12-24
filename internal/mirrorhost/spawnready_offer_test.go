package mirrorhost

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// TestAConnectionWhoseClaudeOfferIsStaleReconnects: muster reads the claude
// offer (Msg.AgentSpawn) from the hello alone, so a mirror that connected
// before claude resolved (its tmux server not up yet, after a boot) must
// reconnect once the readiness finds claude, or muster never places an agent
// on it. The reverse holds too (claude gone). A connection whose offer still
// matches never reconnects, whatever else in the readiness changes.
func TestAConnectionWhoseClaudeOfferIsStaleReconnects(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	state := filepath.Join(dir, "logged")
	script := []byte("#!/bin/sh\nif [ -e " + state + " ]; then printf '{\"loggedIn\":true}'; else printf '{\"loggedIn\":false}'; fi\n")
	u := newSpawnUnit(t)
	u.c.cfg.AgentSpawn.ClaudeBin = bin
	u.c.cfg.SpawnReadyEvery = 20 * time.Millisecond
	u.c.log = log.New(io.Discard, "", 0)
	watch := func(offers bool) (chan struct{}, func()) {
		ctx, cancel := context.WithCancel(context.Background())
		reconnected := make(chan struct{})
		var once sync.Once
		h := &hostSide{c: u.c, ctx: ctx, version: 2}
		first := h.spawnReadiness()
		if first == nil {
			t.Fatal("no readiness: the unit is not a spawning host")
		}
		go h.watchSpawnReady(first, offers, func() { once.Do(func() { close(reconnected) }) }, func(mirror.Msg) error { return nil })
		return reconnected, cancel
	}
	quiet := func(ch chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
			t.Fatalf("%s: reconnected, but the hello's offer still matched", what)
		case <-time.After(150 * time.Millisecond):
		}
	}
	loud := func(ch chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: never reconnected, so muster keeps the stale offer", what)
		}
	}

	// Connected before claude resolved: the hello offered nothing.
	ch, stop := watch(false)
	quiet(ch, "claude still missing")
	if err := os.WriteFile(bin, script, 0o755); err != nil {
		t.Fatal(err)
	}
	loud(ch, "claude found after the hello")
	stop()

	// Control: the offer matches; a login change alone is a spawn-ready
	// frame, never a reconnect.
	ch, stop = watch(true)
	if err := os.WriteFile(state, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	quiet(ch, "only the login changed")

	// Claude gone after a hello that offered it.
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	loud(ch, "claude gone after the hello")
	stop()
}
