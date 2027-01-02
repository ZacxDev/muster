package server

import (
	"context"
	"fmt"
	"io"
	"log"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/demoseed"
)

// demoSeedTools is `muster server demo-seed ask`'s in-process tool dispatch
// (internal/demoseed, docs/demo.md): the server's OWN application, built from
// the server's configuration exactly as the server builds it (loadConfig,
// validate, buildApp — but never migrating, NoMigrate), whose tools run as a
// seeded gateway agent through
// api.Server.KickoffTurnTools — the path a gateway agent's first turn takes.
// attention_ask then files the Attention item and sends its push through this
// process's push sender, with the server's VAPID keys; notify_owner likewise.
//
// 🔴 NOTHING IS SERVED AND NO LOOP IS STARTED: buildApp assembles the stores and
// the handler, and only app.Run listens and starts the background loops. The
// one thing that does not cross the process boundary is the in-memory event
// bus: a browser open on the running server is not nudged, and sees the new
// question on its next load (docs/demo.md says so).
//
// The cleanup waits for the pushes in flight (api.Server.WaitForPushes) before
// the pool closes, or the process would exit with the push unsent.
func demoSeedTools(getenv func(string) string, stderr io.Writer) demoseed.ToolsFactory {
	return func(ctx context.Context) (demoseed.ToolRunner, func(), error) {
		cfg, err := loadConfig(getenv)
		if err != nil {
			return nil, nil, fmt.Errorf("the server's configuration: %w", err)
		}
		if err := cfg.validate(); err != nil {
			return nil, nil, fmt.Errorf("the server's configuration: %w", err)
		}
		// 🔴 NEVER MIGRATE: the running server owns the schema. A CronJob on a
		// newer image than the server would otherwise move it under the
		// server; buildApp checks it is exactly this binary's instead.
		cfg.NoMigrate = true
		a, err := buildApp(ctx, cfg, log.New(stderr, "", log.LstdFlags|log.LUTC))
		if err != nil {
			return nil, nil, fmt.Errorf("build the server's application: %w", err)
		}
		run := func(ctx context.Context, ag agents.Agent) (func(name, args string) string, bool) {
			_, tt, ok := a.srv.KickoffTurnTools(ctx, ag)
			if !ok {
				return nil, false
			}
			return tt.Dispatch, true
		}
		return run, func() { a.srv.WaitForPushes(); a.Close() }, nil
	}
}
