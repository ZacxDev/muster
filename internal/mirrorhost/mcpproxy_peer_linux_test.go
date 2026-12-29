package mirrorhost

// The caller check reads /proc, so these run on Linux alone (the file's name):
// elsewhere nothing is checked, and a skipped test fails the macOS job.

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

func TestAPaneHeaderAloneDoesNotMakeACallerClaudeCode(t *testing.T) {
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

func TestAnotherInstanceIsToldTheCallerIsUnproven(t *testing.T) {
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

// TestACodexCallFromAnotherProgramIsUnproven: a call names its thread, which anything
// that holds the endpoint's secret can write. It is still bound to the window that shows
// that thread, and muster is told whether the window's own Codex made it.
func TestACodexCallFromAnotherProgramIsUnproven(t *testing.T) {
	other := exec.Command("sleep", "60")
	must(t, other.Start())
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	d := t.TempDir()
	for name, c := range map[string]struct {
		pid      int
		unproven string
	}{
		"the window's Codex":                {os.Getpid(), ""},
		"another program naming its thread": {other.Process.Pid, "1"},
		"a process this host did not read":  {0, "1"},
	} {
		up, srv := newUpstream(t, jsonAnswer(`{"jsonrpc":"2.0","id":7,"result":{"content":[]}}`))
		p := proxyFor(srv.URL)
		p.Proc = "/proc"
		ws := codexCallWindows(t, d, d, d)
		for i := range ws {
			if ws[i].ID == "@3" {
				ws[i].Agent.PID = c.pid
			}
		}
		p.Windows = ws
		front := httptest.NewServer(p)
		for _, thread := range []string{cxRoot, cxSub} { // a subagent's calls are the same process's
			req, _ := http.NewRequest(http.MethodPost, front.URL+"/mcp", strings.NewReader(cxCall(thread, "tasks_list", nil, nil)))
			for k, v := range cxHeaders() {
				req.Header.Set(k, v)
			}
			req.Header.Set("X-Muster-Spawn-Kind", "officer")
			resp, err := (&http.Client{Transport: &http.Transport{}}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
		}
		front.Close()
		if up.n() != 2 {
			t.Fatalf("%s: %d calls forwarded", name, up.n())
		}
		for _, call := range up.calls {
			h := call.Header
			if h.Get("X-Muster-Caller-Unproven") != c.unproven || h.Get(MCPAgentSessionHeader) != "codex:"+cxRoot || h.Get(MCPSessionHeader) != "" {
				t.Errorf("%s: unproven %q as %q, want %q", name, h.Get("X-Muster-Caller-Unproven"), h.Get(MCPAgentSessionHeader), c.unproven)
			}
			if h.Get("X-Muster-Spawn-Kind") != "officer" {
				t.Errorf("%s: an officer's client is not told apart", name)
			}
		}
	}
}
