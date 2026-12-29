package mirrorhost

import (
	"net/http"
	"os"
	"testing"
)

// WHO IS AT THE OTHER END (mcpproxy_peer.go), over real connections and this
// machine's own /proc.

const peerURLEnv = "MUSTER_TEST_PEER_URL"

// This test binary, started by a test below with peerURLEnv set, makes one Claude Code

// call to that address and exits, running no test. An init, not a test that skips when

// it is not the helper (CI refuses skips) nor a TestMain (the tmuxit build has one).

// peerCall makes one Claude Code call to url, naming pane %7.

// TestAPaneHeaderAloneDoesNotMakeACallerClaudeCode: a call naming a Claude Code pane

// from that Claude Code's own process, or one it started, is forwarded as it always

// was. From any other process, from an opencode or Codex it started, or when the

// process is gone, it is still bound to the window and marked unproven. Where there

// is no proc filesystem nothing is marked.

// TestAnotherRuntimesCallWithoutItsMarkerIsRefused: opencode or Codex configured

// without X-Muster-Client, sending a Claude Code window's pane (opencode's one service

// can have been started in one), is refused with the header to add. It is never

// forwarded as that Claude Code session.

func TestAnotherRuntimesCallWithoutItsMarkerIsRefused(t *testing.T) {
	up, srv := newUpstream(t, jsonAnswer(musterTools))
	p := ocProxy(srv.URL)
	for name, c := range map[string]struct{ body, want string }{
		"opencode": {ocMusterCall("ses_launch"), "this call is opencode's, but its entry for muster does not say so: add the header X-Muster-Client: opencode to it"},
		"Codex":    {cxCall(cxRoot, "agent_destroy", map[string]any{"id": 1}, nil), "this call is Codex's, but its entry for muster does not say so: add the header X-Muster-Client: codex to it"},
	} {
		if got := toolErrorSentence(t, postTo(t, p, "/mcp", caller("%7"), c.body)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if up.n() != 0 {
		t.Fatalf("%d forwarded", up.n())
	}
	if w := postTo(t, p, "/mcp", caller("%7"), proxyCall); w.Code != http.StatusOK || up.n() != 1 {
		t.Fatalf("CONTROL: Claude Code's own call: %d, %d forwarded", w.Code, up.n())
	}
}

// TestAnAddressAsTheKernelWritesIt reads /proc/net/tcp's spelling.

func TestAnAddressAsTheKernelWritesIt(t *testing.T) {
	const table = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:BB4F 0100007F:D431 01 00000000:00000000 00:00000000 00000000  1000        0 111 1
   1: 0100007F:D431 0100007F:BB4F 01 00000000:00000000 00:00000000 00000000  1000        0 222 1
`
	dir := t.TempDir()
	must(t, os.MkdirAll(dir+"/net", 0o755))
	must(t, os.WriteFile(dir+"/net/tcp", []byte(table), 0o644))
	if got := socketInode(dir, "127.0.0.1:54321", "127.0.0.1:47951"); got != "222" {
		t.Errorf("the client's end is %q, want 222", got)
	}
	if got := socketInode(dir, "127.0.0.1:54322", "127.0.0.1:47951"); got != "" {
		t.Errorf("a connection that is not there is %q", got)
	}
}

// TestAnotherInstanceIsToldTheCallerIsUnproven: a call that names a Claude Code pane and

// did not come from its process says so to a second muster too, which cannot check it.

// The pane's own process is not marked there.
