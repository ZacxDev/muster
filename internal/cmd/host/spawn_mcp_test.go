package host

import (
	"bytes"
	"context"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirrorhost"
)

// TestTheMCPEndpointTellsTheSpawnerWhereItListens (three components PR 5c):
// startMCP hands the agent spawner the URL it ACTUALLY listens on (a free
// port found at run time, so a hard-coded one cannot pass) and the secret
// file, once it listens — never before, and not at all when it fails.
func TestTheMCPEndpointTellsTheSpawnerWhereItListens(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	secret := filepath.Join(t.TempDir(), "mcp-secret")
	var gotURL, gotFile string
	up := func(url, file string) { gotURL, gotFile = url, file }
	lg := &bytes.Buffer{}
	addr := freeLoopback(t)
	if err := startMCP(ctx, addr, secret, mirrorhost.Tmux{}, &mirrorhost.MCPProxy{Logger: log.New(lg, "", 0)}, log.New(lg, "", 0), up); err != nil {
		t.Fatal(err)
	}
	if gotFile != secret || gotURL != "http://"+addr+"/mcp" {
		t.Fatalf("the spawner was told %q, %q", gotURL, gotFile)
	}
	if !strings.Contains(lg.String(), strings.TrimSuffix(strings.TrimPrefix(gotURL, "http://"), "/mcp")) {
		t.Fatalf("the URL %q is not the one the log names: %q", gotURL, lg.String())
	}
	// A secret file another user could read: the endpoint is off, and the
	// spawner is told nothing.
	bad := filepath.Join(t.TempDir(), "mcp-secret")
	if err := os.WriteFile(bad, []byte(strings.Repeat("x", 40)), 0o644); err != nil {
		t.Fatal(err)
	}
	gotURL, gotFile = "", ""
	if err := startMCP(ctx, freeLoopback(t), bad, mirrorhost.Tmux{}, &mirrorhost.MCPProxy{Logger: log.New(lg, "", 0)}, log.New(lg, "", 0), up); err == nil {
		t.Fatal("a world-readable secret started the endpoint")
	}
	if gotURL != "" || gotFile != "" {
		t.Fatalf("a failed endpoint told the spawner %q, %q", gotURL, gotFile)
	}
}

// freeLoopback is a loopback address whose port was free a moment ago.
func freeLoopback(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}
