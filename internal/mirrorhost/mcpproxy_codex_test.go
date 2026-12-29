package mirrorhost

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ZacxDev/muster/internal/askattach"
	"github.com/ZacxDev/muster/internal/mirror"
)

// A CODEX CALLER (mcpproxy_caller.go), over the locator's own reading of session
// files (ResolveCodexPane): the thread a call names, or the root the subagents'
// files lead to, is matched against what each window's process holds open.

const (
	cxGone     = "01900000-0000-7000-8000-00000000000f"
	cxSubSub   = "01900000-0000-7000-8000-0000000000c3"
	cxOtherSub = "01900000-0000-7000-8000-0000000000c4"
	cxTwice    = "01900000-0000-7000-8000-0000000000aa"
)

// listed is a WindowLister of fixed windows.
type listed []WindowInfo

func (l listed) Windows(context.Context) ([]WindowInfo, error) { return l, nil }

func metaLine(id, cwd, parent string) string {
	p := map[string]string{"id": id, "cwd": cwd, "thread_source": "user"}
	if parent != "" {
		p["thread_source"], p["parent_thread_id"] = "subagent", parent
	}
	b, _ := json.Marshal(map[string]any{"timestamp": "t", "type": "session_meta", "payload": p})
	return string(b)
}

// codexCallWindows: @1 Claude Code; @3 a Codex window on cxRoot (in alpha), whose
// process also holds its subagent's file (working in WIDER, the parent of alpha)
// and that one's subagent's; @4 a Codex window on cxSecond (in beta), whose process
// holds a subagent of a thread nobody shows; @5 and @6 both on cxTwice.
func codexCallWindows(t *testing.T, alpha, beta, wider string) listed {
	t.Helper()
	h := newFakeCodexHome(t)
	src := NewCodexSource()
	win := func(id, pane string, files ...string) WindowInfo {
		ap := ResolveCodexPane(src, pane, 0, "", files)
		return WindowInfo{Session: "work", ID: id, Pane: pane, Agent: &ap}
	}
	twice := h.file(6, metaLine(cxTwice, alpha, ""))
	return listed{
		{Session: "work", ID: "@1", Pane: "%7", Claude: &ClaudePane{Pane: "%7", Gen: proxySID, PID: attachPID}},
		win("@3", "%11", h.file(1, metaLine(cxRoot, alpha, "")), h.file(2, metaLine(cxSub, wider, cxRoot)), h.file(3, metaLine(cxSubSub, wider, cxSub))),
		win("@4", "%12", h.file(4, metaLine(cxSecond, beta, "")), h.file(5, metaLine(cxOtherSub, beta, cxGone))),
		win("@5", "%13", twice), win("@6", "%14", twice),
	}
}

func cxHeaders() map[string]string {
	return map[string]string{"Authorization": "Bearer " + proxySecret, "X-Muster-Client": "codex"}
}

// cxCall is a tools/call as Codex sends one from thread, with extra keys in _meta.
func cxCall(thread, tool string, args, extra map[string]any) string {
	meta := map[string]any{"threadId": thread, "sessionId": cxRoot,
		"x-codex-turn-metadata": map[string]any{"thread_id": thread, "session_id": cxRoot, "turn_id": "t1", "model": "m"}}
	for k, v := range extra {
		meta[k] = v
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args, "_meta": meta}})
	return string(b)
}

// TestACodexCallIsBoundByTheThreadItNames: a thread a window shows is that
// window's session, a subagent's (at any depth) its root's; muster gets the KEY
// and the marker, never a Claude session, and pane headers change nothing. The
// preview tools resolve it to the same window.
func TestACodexCallIsBoundByTheThreadItNames(t *testing.T) {
	d := newOCAttachDirs(t)
	f, srv := newFakeMusterForAsk(t)
	p := proxyFor(srv.URL)
	p.Windows = codexCallWindows(t, d.alpha, d.beta, d.parent)
	withPane := cxHeaders()
	withPane[MCPPaneHeader], withPane[MCPTmuxHeader] = "%7", "/tmp/elsewhere,1,0"
	for _, c := range []struct {
		thread, window, key string
		hdr                 map[string]string
	}{
		{cxRoot, "@3", "codex:" + cxRoot, cxHeaders()},
		{cxSub, "@3", "codex:" + cxRoot, cxHeaders()},
		{cxSubSub, "@3", "codex:" + cxRoot, cxHeaders()},
		{cxSecond, "@4", "codex:" + cxSecond, withPane},
	} {
		f.callAs = nil
		if w := postBody(t, p, c.hdr, cxCall(c.thread, "tasks_list", map[string]any{}, nil)); w.Code != 200 || len(f.callAs) != 1 || f.callAs[0] != c.key+"|codex" {
			t.Errorf("thread %s: %d %s, forwarded as %q, want %q", c.thread, w.Code, w.Body, f.callAs, c.key)
		}
		if got, err := p.CallerWindow(ocRequest(c.hdr), c.thread); err != nil || got != c.window {
			t.Errorf("thread %s, the preview tools: %q, %v; want %s", c.thread, got, err, c.window)
		}
	}
	// The turn's own metadata names it when threadId is not there.
	f.callAs = nil
	postBody(t, p, cxHeaders(), cxCall(cxRoot, "tasks_list", map[string]any{}, map[string]any{"threadId": nil}))
	if len(f.callAs) != 1 || f.callAs[0] != "codex:"+cxRoot+"|codex" {
		t.Errorf("named by its turn alone: %q", f.callAs)
	}
}

// TestACodexCallNoWindowShowsIsRefused: a thread no window shows (a codex exec
// run), a subagent whose root none does, one two windows show, a Claude session's
// id, none, and two that disagree: each a tool error in words, nothing forwarded.
func TestACodexCallNoWindowShowsIsRefused(t *testing.T) {
	d := newOCAttachDirs(t)
	f, srv := newFakeMusterForAsk(t)
	p := proxyFor(srv.URL)
	p.Windows = codexCallWindows(t, d.alpha, d.beta, d.parent)
	const none = "this Codex call names no session (params._meta.threadId), so its window is unknown"
	for name, c := range map[string]struct {
		thread string
		extra  map[string]any
		want   string
	}{
		"a thread no window shows":      {cxGone, nil, `Codex session "` + cxGone + `" is in no window this host mirrors`},
		"a subagent of such a thread":   {cxOtherSub, nil, `Codex session "` + cxOtherSub + `" is in no window this host mirrors`},
		"a thread two windows show":     {cxTwice, nil, `Codex session "` + cxTwice + `" is shown in 2 windows (@5, @6), so which one called is unknown`},
		"a Claude Code session's id":    {proxySID, nil, `Codex session "` + proxySID + `" is in no window this host mirrors`},
		"none, though the session is":   {"", nil, none},
		"two threads that disagree":     {cxRoot, map[string]any{"threadId": cxSecond}, none},
		"an id that is not a string":    {"", map[string]any{"threadId": 7}, none},
		"opencode's key, not Codex's":   {"", map[string]any{"ai.opencode/sessionID": cxRoot}, none},
		"a thread that is another path": {"../" + cxRoot, nil, `Codex session "../` + cxRoot + `" is in no window this host mirrors`},
	} {
		if got := toolErrorSentence(t, postBody(t, p, cxHeaders(), cxCall(c.thread, "tasks_list", map[string]any{}, c.extra))); got != c.want {
			t.Errorf("%s: %q\nwant %q", name, got, c.want)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("%d refused calls were forwarded", len(f.calls))
	}
	for name, hdr := range map[string]map[string]string{"no secret": {"X-Muster-Client": "codex"}, "an Origin": func() map[string]string {
		h := cxHeaders()
		h["Origin"] = "https://example.test"
		return h
	}()} {
		if w := postBody(t, p, hdr, cxCall(cxRoot, "tasks_list", map[string]any{}, nil)); w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

// TestCodexConnectingWithoutItsMarkerIsToldWhatToAdd: from outside tmux or in it,
// its initialize is refused with the header to add; another client's is answered
// as it was, and so is Codex's with the marker.
func TestCodexConnectingWithoutItsMarkerIsToldWhatToAdd(t *testing.T) {
	_, srv := newUpstream(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"muster"}}}`)
	})
	p := proxyFor(srv.URL)
	hello := func(client string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"` + client + `","version":"0.180.0"}}}`
	}
	unmarked := map[string]string{"Authorization": "Bearer " + proxySecret}
	const add = `add http_headers = { \"X-Muster-Client\" = \"codex\" } to this server in Codex's config.toml`
	for name, c := range map[string]struct {
		hdr     map[string]string
		client  string
		refused bool
	}{
		"unmarked, outside tmux":     {unmarked, "codex-mcp-client", true},
		"unmarked, its pane passed":  {attachCaller, "codex-mcp-client", true},
		"marked":                     {cxHeaders(), "codex-mcp-client", false},
		"another client, no tmux":    {unmarked, "claude-code", false},
		"another client in its pane": {attachCaller, "claude-code", false},
	} {
		w := postBody(t, p, c.hdr, hello(c.client))
		if got := strings.Contains(w.Body.String(), add); w.Code != 200 || got != c.refused {
			t.Errorf("%s: %d %s; refused %v, want %v", name, w.Code, w.Body, got, c.refused)
		}
	}
}

// fileMuster takes what the three file tools send and records it.
type fileMuster struct {
	mu    sync.Mutex
	files []string // "<path> <bytes> as <session>"
	calls []string
}

func newFileMuster(t *testing.T) (*fileMuster, string) {
	t.Helper()
	f := &fileMuster{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		who := r.Header.Get(MCPSessionHeader) + "|" + agentOf(r)
		if r.URL.Path == MCPPath {
			f.calls = append(f.calls, string(b)+" as "+who)
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":7,"result":{"content":[{"type":"text","text":"{}"}]}}`)
			return
		}
		f.files = append(f.files, r.URL.Path+" as "+who)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"`+strings.Repeat("A", 22)+`","asset_id":"a1","ref":"asset:x","name":"f","type":"image/png","size":1}`)
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// TestAFileACallNamesIsReadInItsOwnSessionsDirectory: for every tool that names a
// file, and every runtime, a file inside the directory of the session the call is
// BOUND to is sent as that session; one outside it, one a symlink leads out to, and
// another session's are refused with nothing sent, whatever directory the call
// itself claims. A subagent's call reads its root's directory, though its own
// record names a wider one.
func TestAFileACallNamesIsReadInItsOwnSessionsDirectory(t *testing.T) {
	d := newOCAttachDirs(t)
	for path, data := range map[string]string{filepath.Join(d.alpha, "page.json"): fileBlocks, filepath.Join(d.beta, "page.json"): fileBlocks,
		filepath.Join(d.parent, "outside.json"): fileBlocks} {
		must(t, os.WriteFile(path, []byte(data), 0o600))
	}
	must(t, os.Symlink(filepath.Join(d.parent, "outside.json"), filepath.Join(d.alpha, "link.json")))
	claims := map[string]any{"cwd": d.parent, "directory": d.parent, "ai.opencode/directory": d.parent}
	runtimes := map[string]struct {
		proxy func(url string) *MCPProxy
		hdr   map[string]string
		// body is a call from the session in alpha; sub one from its subagent.
		body, sub func(tool string, args map[string]any) string
		as        string
	}{
		"Claude Code": {func(url string) *MCPProxy { return attachProxy(url, d.alpha) }, attachCaller,
			callBody, nil, proxySID + "||"},
		"opencode": {func(url string) *MCPProxy { return ocAttachProxy(url, d) }, ocHeaders(),
			func(tool string, args map[string]any) string {
				return strings.Replace(ocAskCall("ses_alpha", args, claims), `"attention_ask"`, `"`+tool+`"`, 1)
			},
			func(tool string, args map[string]any) string {
				return strings.Replace(ocAskCall("ses_child", args, claims), `"attention_ask"`, `"`+tool+`"`, 1)
			}, "|opencode:ses_alpha|opencode"},
		"Codex": {func(url string) *MCPProxy {
			p := proxyFor(url)
			p.Windows = codexCallWindows(t, d.alpha, d.beta, d.parent)
			return p
		}, cxHeaders(),
			func(tool string, args map[string]any) string { return cxCall(cxRoot, tool, args, claims) },
			func(tool string, args map[string]any) string { return cxCall(cxSub, tool, args, claims) }, "|codex:" + cxRoot + "|codex"},
	}
	tools := map[string]struct {
		args                       func(path string) map[string]any
		inside, link, out, sibling string
		sent                       string // the upload it makes, "" for one read into the call
	}{
		"attention_ask": {func(p string) map[string]any { return map[string]any{"question": "q", "attachments": []string{p}} },
			"out/shot.png", "link.png", "../outside.png", filepath.Join(d.beta, "secret.png"), askattach.MirrorPath},
		"page_asset_upload": {func(p string) map[string]any { return map[string]any{"page_id": 3, "path": p} },
			"out/shot.png", "link.png", "../outside.png", filepath.Join(d.beta, "secret.png"), askattach.PageAssetMirrorPath(3)},
		"page_create": {func(p string) map[string]any { return map[string]any{"title": "T", "blocks_path": p} },
			"page.json", "link.json", "../outside.json", filepath.Join(d.beta, "page.json"), ""},
	}
	for rt, r := range runtimes {
		for name, tl := range tools {
			f, url := newFileMuster(t)
			p := r.proxy(url)
			for _, body := range []func(string, map[string]any) string{r.body, r.sub} {
				if body == nil {
					continue
				}
				f.files, f.calls = nil, nil
				if texts, isErr := callResult(t, postBody(t, p, r.hdr, body(name, tl.args(tl.inside)))); isErr {
					t.Errorf("%s, %s: a file of its own: %v", rt, name, texts)
				}
				if len(f.calls) != 1 || !strings.HasSuffix(f.calls[0], " as "+r.as) {
					t.Errorf("%s, %s: forwarded %v, want one call as %q", rt, name, f.calls, r.as)
				}
				if tl.sent != "" && (len(f.files) != 1 || f.files[0] != tl.sent+" as "+r.as) {
					t.Errorf("%s, %s: sent %v, want %q", rt, name, f.files, tl.sent+" as "+r.as)
				}
				f.files, f.calls = nil, nil
				for _, path := range []string{tl.link, tl.out, tl.sibling, filepath.Join(d.parent, filepath.Base(tl.out))} {
					texts, isErr := callResult(t, postBody(t, p, r.hdr, body(name, tl.args(path))))
					if !isErr || !strings.Contains(strings.Join(texts, ""), "the path is outside your workspace") {
						t.Errorf("%s, %s: %s: %v", rt, name, path, texts)
					}
				}
				if len(f.files)+len(f.calls) != 0 {
					t.Errorf("%s, %s: a refused file was sent: %v %v", rt, name, f.files, f.calls)
				}
			}
		}
	}
}

// TestACodexWindowOnAnotherConversationLendsNoDirectory: with two conversations open
// in the process and nothing saying which is shown, the window shows none, so
// neither thread's call is bound, nor reads a file.
func TestACodexWindowOnAnotherConversationLendsNoDirectory(t *testing.T) {
	d := newOCAttachDirs(t)
	h := newFakeCodexHome(t)
	ap := ResolveCodexPane(NewCodexSource(), "%11", 0, "", []string{h.file(1, metaLine(cxRoot, d.alpha, "")), h.file(2, metaLine(cxSecond, d.beta, ""))})
	f, url := newFileMuster(t)
	p := proxyFor(url)
	p.Windows = listed{{Session: "work", ID: "@3", Pane: "%11", Agent: &ap}}
	for _, thread := range []string{cxRoot, cxSecond} {
		text := toolErrorSentence(t, postBody(t, p, cxHeaders(), cxCall(thread, "attention_ask", map[string]any{"question": "q", "attachments": []string{"notes.txt"}}, nil)))
		if text != `Codex session "`+thread+`" is in no window this host mirrors` {
			t.Errorf("%s: %q", thread, text)
		}
	}
	if len(f.files)+len(f.calls) != 0 {
		t.Fatalf("sent %v %v", f.files, f.calls)
	}
}

// TestOtherRuntimesReachTheOtherInstancesToo: with a second muster configured, an
// opencode or Codex session's list has the admin tools' instance argument, and a
// call naming it runs there, as a remote caller named by its session's key. A
// Claude Code session's list, which can have more tools, is not disturbed by theirs.
func TestOtherRuntimesReachTheOtherInstancesToo(t *testing.T) {
	d := newOCAttachDirs(t)
	list := tool("agents_list", "q")
	primary := newFakeInstance(t, []map[string]any{list, tool("attention_ask", "question!")}, []map[string]any{list}, true)
	la := newFakeInstance(t, nil, []map[string]any{list}, true)
	p := proxyFor(primary.srv.URL)
	p.Primary = "default"
	p.Extras = []MCPInstance{{Name: "la", URL: la.srv.URL, Token: laToken}}
	p.Windows = append(codexCallWindows(t, d.alpha, d.beta, d.parent),
		WindowInfo{Session: "work", ID: "@9", Pane: "%19", Dispatch: 4, Agent: &AgentPane{Runtime: mirror.RuntimeOpenCode, Pane: "%19", Gen: "ses_started", Send: true}},
		WindowInfo{Session: "work", ID: "@8", Pane: "%18", Agent: &AgentPane{Runtime: mirror.RuntimeOpenCode, Pane: "%18", Gen: "ses_alpha", Send: true}})
	oc := func(sid string) string {
		return strings.Replace(ocAskCall(sid, map[string]any{"instance": "la"}, nil), `"attention_ask"`, `"agents_list"`, 1)
	}
	for name, c := range map[string]struct {
		hdr       map[string]string
		body, key string
	}{
		"Codex":    {cxHeaders(), cxCall(cxSub, "agents_list", map[string]any{"instance": "la"}, nil), "codex:" + cxRoot},
		"opencode": {ocHeaders(), oc("ses_alpha"), "opencode:ses_alpha"},
	} {
		plan := p.state.plan
		if w := postBody(t, p, c.hdr, listBody); !strings.Contains(w.Body.String(), `"instance"`) {
			t.Errorf("%s: its list has no instance argument: %s", name, w.Body)
		}
		if p.state.plan != plan {
			t.Errorf("%s: its list became the one a Claude Code session is held to", name)
		}
		before := len(la.calls())
		if texts, isErr := callResult(t, postBody(t, p, c.hdr, c.body)); isErr {
			t.Fatalf("%s: %v", name, texts)
		}
		calls := la.calls()
		if len(calls) != before+1 {
			t.Fatalf("%s: la got %d calls", name, len(calls)-before)
		}
		h := calls[before].Header
		if h.Get(MCPClientHeader) != "remote" || h.Get(MCPRemoteSessionHeader) != c.key || h.Get(MCPAgentSessionHeader) != "" || h.Get("Authorization") != "Bearer "+laToken {
			t.Errorf("%s: la saw %v", name, h)
		}
	}
	n := len(la.calls())
	if text := toolErrorSentence(t, postBody(t, p, ocHeaders(), oc("ses_started"))); !strings.Contains(text, "this session was started by muster for the chief") {
		t.Errorf("a session muster started: %q", text)
	}
	if len(la.calls()) != n {
		t.Error("its call reached la")
	}
}
