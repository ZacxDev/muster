package mirrorhost

import (
	"context"
	"io"
	"log"
	"net"
	"os"
	"testing"

	"github.com/ZacxDev/muster/internal/mirrorpath"
)

// Stopping while a hook connects: the wait for its connections must not run beside the
// first one being counted. Only the race detector sees it.
func TestStoppingWhileACodexHookConnects(t *testing.T) {
	dir, err := os.MkdirTemp("", "cxhook") // a socket's path must be short
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for range 200 {
		c := &Client{log: log.New(io.Discard, "", 0)}
		ctx, cancel := context.WithCancel(context.Background())
		must(t, c.ServeCodexHook(ctx, dir))
		conn, err := net.Dial("unix", mirrorpath.CodexHookSocket(dir))
		must(t, err)
		_ = conn.Close()
		cancel()
		c.codexHooks.Wait()
	}
}
