package mirrorhost

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// WHO IS AT THE OTHER END (mcpproxy_peer.go), over real connections and this
// machine's own /proc.

const peerURLEnv = "MUSTER_TEST_PEER_URL"

// This test binary, started by a test below with peerURLEnv set, makes one Claude Code
// call to that address and exits, running no test. An init, not a test that skips when
// it is not the helper (CI refuses skips) nor a TestMain (the tmuxit build has one).
func init() {
	url := os.Getenv(peerURLEnv)
	if url == "" {
		return
	}
	if err := peerCall(url); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// peerCall makes one Claude Code call to url, naming pane %7.
func peerCall(url string) error {
	req, _ := http.NewRequest(http.MethodPost, url+"/mcp", strings.NewReader(proxyCall))
	for k, v := range attachCaller {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Transport: &http.Transport{}}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if b, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK || strings.Contains(string(b), `"isError":true`) {
		return fmt.Errorf("%d %s", resp.StatusCode, b)
	}
	return nil
}

// TestAPaneHeaderAloneDoesNotMakeACallerClaudeCode: a call naming a Claude Code pane
// from that Claude Code's own process, or one it started, is forwarded as it always
// was. From any other process, from an opencode or Codex it started, or when the
// process is gone, it is still bound to the window and marked unproven. Where there
// is no proc filesystem nothing is marked.
func TestAPaneHeaderAloneDoesNotMakeACallerClaudeCode(t *testing.T) {
	if _, err := os.Stat("/proc/net/tcp"); err != nil {
		t.Skip("no /proc on this system: nothing is checked there")
	}
	other := exec.Command("sleep", "60")
	must(t, other.Start())
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	child := func(argv0 string) func(string) {
		return func(url string) {
			cmd := exec.Command(os.Args[0])
			cmd.Args[0] = argv0
			cmd.Env = append(os.Environ(), peerURLEnv+"="+url)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", argv0, err, out)
			}
		}
	}
	self := func(url string) {
		if err := peerCall(url); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		proc     string
		pid      int // the pane's Claude Code
		call     func(url string)
		unproven string
	}{
		"its own process":                    {"/proc", os.Getpid(), self, ""},
		"a command it ran":                   {"/proc", os.Getpid(), child("bash"), ""},
		"another program naming its pane":    {"/proc", other.Process.Pid, self, "1"},
		"an opencode it started":             {"/proc", os.Getpid(), child("opencode"), "1"},
		"a Codex it started":                 {"/proc", os.Getpid(), child("/opt/cx/bin/codex"), "1"},
		"a process that is not there":        {"/proc", 0, self, "1"},
		"a proc filesystem that says little": {t.TempDir(), os.Getpid(), self, "1"},
		"no proc filesystem":                 {"", other.Process.Pid, self, ""},
	} {
		t.Run(name, func(t *testing.T) {
			up, srv := newUpstream(t, jsonAnswer(`{"jsonrpc":"2.0","id":7,"result":{"content":[]}}`))
			p := proxyFor(srv.URL)
			p.Proc = c.proc
			p.Windows = listed{{Session: "work", ID: "@1", Pane: "%7", Claude: &ClaudePane{Pane: "%7", Gen: proxySID, PID: c.pid}}}
			front := httptest.NewServer(p)
			defer front.Close()
			c.call(front.URL)
			if up.n() != 1 {
				t.Fatalf("%d calls forwarded", up.n())
			}
			h := up.calls[0].Header
			if got := h.Get(mirror.MCPUnprovenHeader); got != c.unproven || h.Get(MCPSessionHeader) != proxySID {
				t.Errorf("unproven %q as %q, want %q as the pane's session", got, h.Get(MCPSessionHeader), c.unproven)
			}
		})
	}
}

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
func TestAnotherInstanceIsToldTheCallerIsUnproven(t *testing.T) {
	if _, err := os.Stat("/proc/net/tcp"); err != nil {
		t.Skip("no /proc on this system: nothing is checked there")
	}
	list := tool("agents_list", "q")
	primary := newFakeInstance(t, []map[string]any{list}, []map[string]any{list}, true)
	la := newFakeInstance(t, nil, []map[string]any{list}, true)
	p := proxyFor(primary.srv.URL)
	p.Primary, p.Proc = "default", "/proc"
	p.Extras = []MCPInstance{{Name: "la", URL: la.srv.URL, Token: laToken}}
	front := httptest.NewServer(p)
	defer front.Close()
	post := func(body string) string {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, front.URL+"/mcp", strings.NewReader(body))
		for k, v := range attachCaller {
			req.Header.Set(k, v)
		}
		resp, err := (&http.Client{Transport: &http.Transport{}}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	post(listBody)
	for pid, want := range map[int]string{os.Getpid(): "", 0: "1"} {
		p.Windows = listed{{Session: "work", ID: "@1", Pane: "%7", Claude: &ClaudePane{Pane: "%7", Gen: proxySID, PID: pid}}}
		before := len(la.calls())
		out := post(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"agents_list","arguments":{"instance":"la"}}}`)
		calls := la.calls()
		if len(calls) != before+1 {
			t.Fatalf("pid %d: la got %d calls: %s", pid, len(calls)-before, out)
		}
		h := calls[before].Header
		if h.Get("X-Muster-Caller-Unproven") != want || h.Get(MCPRemoteSessionHeader) != proxySID {
			t.Errorf("pid %d: la saw unproven %q as %q, want %q", pid, h.Get("X-Muster-Caller-Unproven"), h.Get(MCPRemoteSessionHeader), want)
		}
	}
}
