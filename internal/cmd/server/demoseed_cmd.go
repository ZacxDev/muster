package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/demoseed"
)

// demoSeedTools is `muster server demo-seed ask`'s in-process tool dispatch
// (internal/demoseed, docs/demo.md): the server's OWN application, built from
// the server's configuration exactly as the server builds it (loadConfig,
// validate, buildApp), whose tools run as a seeded gateway agent through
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
		a, err := buildApp(ctx, cfg, log.New(&logLines{keep: demoSeedLogKeep, out: stderr}, "", log.LstdFlags|log.LUTC))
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

// demoSeedLogKeep are the server log messages ask passes on: what happened to
// each question's and notice's push. The boot banner buildApp prints ("web
// push: ENABLED …" among it) is dropped.
var demoSeedLogKeep = []string{"push: ", "notify: ", "attention: "}

// demoSeedLogPrefix is the shape of the prefix log.LstdFlags|log.LUTC writes.
const demoSeedLogPrefix = "2006/01/02 15:04:05 "

// logLines is an io.Writer for a log.Logger that passes on only the lines
// whose message starts with one of keep.
type logLines struct {
	mu   sync.Mutex
	keep []string
	out  io.Writer
	buf  bytes.Buffer
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf.Write(p)
	for {
		line, err := l.buf.ReadString('\n')
		if err != nil {
			l.buf.WriteString(line) // an unfinished line waits for its end
			return len(p), nil
		}
		// The message after the logger's fixed "2006/01/02 15:04:05 " prefix.
		msg := line
		if len(msg) > len(demoSeedLogPrefix) {
			msg = msg[len(demoSeedLogPrefix):]
		}
		for _, k := range l.keep {
			if strings.HasPrefix(msg, k) {
				_, _ = io.WriteString(l.out, line)
				break
			}
		}
	}
}
