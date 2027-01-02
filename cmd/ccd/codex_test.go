package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
)

// Codex's own half, that the real binary behaves so, is `ccd codex-check` (cc-smoke).

// fakeCodex is a scripted app-server: it answers the requests ccd makes, and plays turn's
// notifications as its one turn (thread "T", turn "U").
type fakeCodex struct {
	mu     sync.Mutex
	turn   []string
	lost   bool // thread/resume fails
	hang   bool // the turn never ends unless it is interrupted
	calls  []string
	envs   [][]string
	stops  int
	params map[string]json.RawMessage
}

func (f *fakeCodex) launch(_ string, env []string, _ io.Writer) (*codexProc, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	f.mu.Lock()
	f.envs = append(f.envs, env)
	f.mu.Unlock()
	say := func(s string, a ...any) { _, _ = fmt.Fprintf(outW, s+"\n", a...) }
	go func() {
		sc := bufio.NewScanner(inR)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var m codexMsg
			_ = json.Unmarshal(sc.Bytes(), &m)
			f.mu.Lock()
			f.calls = append(f.calls, m.Method)
			if f.params == nil {
				f.params = map[string]json.RawMessage{}
			}
			f.params[m.Method] = m.Params
			lost, hang := f.lost, f.hang
			f.mu.Unlock()
			switch m.Method {
			case "initialize":
				say(`{"id":%s,"result":{}}`, m.ID)
			case "thread/resume":
				if lost {
					say(`{"id":%s,"error":{"code":-32600,"message":"no rollout found"}}`, m.ID)
					continue
				}
				say(`{"id":%s,"result":{"thread":{"id":"T"}}}`, m.ID)
			case "thread/start":
				say(`{"id":%s,"result":{"thread":{"id":"T"}}}`, m.ID)
			case "turn/start":
				say(`{"id":%s,"result":{"turn":{"id":"U","status":"inProgress"}}}`, m.ID)
				for _, l := range f.turn {
					say("%s", l)
				}
				if !hang {
					say(`{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"U","status":"completed"}}}`)
				}
			case "turn/interrupt":
				say(`{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"U","status":"interrupted"}}}`)
			}
		}
	}()
	return &codexProc{PID: 4_000_001, In: inW, Out: outR, Stop: func() {
		f.mu.Lock()
		f.stops++
		f.mu.Unlock()
		inW.Close()
		outW.Close()
	}}, nil
}

// asked is what it was asked since the last time.
func (f *fakeCodex) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	f.calls = nil
	return calls
}

// waitAsked waits, at most five seconds, until it was asked method since the last time.
// It records what ccd sends on its own time: a message ccd waits for no answer to may be
// recorded only after the turn has answered.
func (f *fakeCodex) waitAsked(method string) {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		f.mu.Lock()
		done := slices.Contains(f.calls, method)
		f.mu.Unlock()
		if done {
			return
		}
	}
}

func (f *fakeCodex) param(method string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.params[method])
}

func completedItem(thread, item string) string {
	return `{"method":"item/completed","params":{"threadId":"` + thread + `","turnId":"U","item":` + item + `}}`
}

func usageOf(turn string, in, cached, out int) string {
	return fmt.Sprintf(`{"method":"thread/tokenUsage/updated","params":{"threadId":"T","turnId":%q,"tokenUsage":{"last":{"inputTokens":%d,"cachedInputTokens":%d,"cacheWriteInputTokens":0,"outputTokens":%d}}}}`, turn, in, cached, out)
}

const helloItem = `{"type":"agentMessage","id":"m","text":"hello"}`

func codexPod(t *testing.T, f *fakeCodex) *codexCheck {
	t.Helper()
	t.Setenv(envAgentToken, "")
	c, err := newCodexCheck(t.TempDir(), "codex", f.launch)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.fake.Close)
	return c
}

// Through muster's own client, so the two cannot disagree about the path, the headers or
// the answer.
func TestACodexTurnRoundTripsThroughMustersClient(t *testing.T) {
	f := &fakeCodex{turn: []string{
		usageOf("AN-EARLIER-TURN", 9000, 0, 900),
		`{"id":77,"method":"item/commandExecution/requestApproval","params":{"threadId":"T"}}`,
		completedItem("T", `{"type":"userMessage","id":"u"}`),
		completedItem("T", `{"type":"commandExecution","id":"c","command":"ls","status":"failed"}`),
		usageOf("U", 100, 40, 7),
		completedItem("T", `{"type":"mcpToolCall","id":"t","server":"muster","tool":"task_get","status":"completed","arguments":{"id":3}}`),
		completedItem("T", `{"type":"fileChange","id":"p","status":"completed","changes":[{"path":"a.go"}]}`),
		completedItem("A-SUBAGENT", `{"type":"agentMessage","id":"x","text":"not the answer"}`),
		completedItem("T", helloItem),
		usageOf("U", 200, 150, 5),
	}}
	c := codexPod(t, f)
	ts := httptest.NewServer(c.srv.gatewayHandler())
	defer ts.Close()
	h := http.Header{}
	h.Set(agents.HeaderCodexSession, "agent:chief:x")
	h.Set(agents.HeaderCodexModel, "gpt-6.2-sol")
	ctx := agents.WithTurnRoute(context.Background(), agents.TurnRoute{Runtime: agents.SessionRuntimeCodex, Header: h})
	pc := &agents.PartCollector{}
	reply, err := agents.RunToollessTurn(ctx, ts.Client(), ts.URL+"/v1/responses", "check-bearer", "agent:chief:x", "m", "", "hi", pc.Observe)
	if err != nil || reply != "hello" {
		t.Fatalf("%q, %v", reply, err)
	}
	var got []string
	for _, p := range pc.Parts() {
		got = append(got, p.Kind+" "+p.ToolName+" "+p.Content)
	}
	all := strings.Join(got, "|")
	for _, want := range []string{"shell", "mcp__muster__task_get", "apply_patch", "hello"} {
		if !strings.Contains(all, want) {
			t.Errorf("the turn's parts have no %q: %s", want, all)
		}
	}
	if strings.Contains(all, "not the answer") {
		t.Errorf("a subagent's words are in the reply: %s", all)
	}
	// "" is ccd's refusal of what Codex asked its client.
	f.waitAsked("")
	if calls := f.asked(); !slices.Equal(calls, []string{"initialize", "initialized", "thread/start", "turn/start", ""}) {
		t.Errorf("Codex was asked %q", calls)
	}
	// The turn's own tokens: 60+50 read afresh, 40+150 from the cache; the last call held 200.
	_, out := c.turn(context.Background(), "agent:chief:x", "hi")
	for _, want := range []string{`"input_tokens":110`, `"cache_read_input_tokens":190`, `"output_tokens":12`, `"context_tokens":200`, `"context_window":200000`} {
		if !strings.Contains(out, want) {
			t.Errorf("the answer lacks %s: %s", want, out)
		}
	}
}

func TestACodexConversationGoesOnOrSaysThatItCouldNot(t *testing.T) {
	f := &fakeCodex{turn: []string{completedItem("T", helloItem)}}
	c := codexPod(t, f)
	turn := func() string {
		t.Helper()
		f.asked()
		st, out := c.turn(context.Background(), "agent:chief:x", "hi")
		if st != 200 {
			t.Fatalf("%d %s", st, out)
		}
		return out
	}
	turn()
	out := turn()
	if calls := f.asked(); !slices.Contains(calls, "thread/resume") || slices.Contains(calls, "thread/start") || strings.Contains(out, codexLostNote) {
		t.Errorf("the second turn: %q %s", calls, out)
	}
	if p := f.param("thread/resume"); !strings.Contains(p, `"threadId":"T"`) || !strings.Contains(p, "CHECK-INSTRUCTIONS") ||
		!strings.Contains(p, `"sandbox":"read-only"`) || !strings.Contains(p, `"approvalPolicy":"never"`) || !strings.Contains(p, `"modelProvider":"muster"`) {
		t.Errorf("resumed with %s", p)
	}
	// Another chat has a conversation of its own.
	st, _ := c.turn(context.Background(), "agent:chief:y", "hi")
	if calls := f.asked(); st != 200 || slices.Contains(calls, "thread/resume") {
		t.Errorf("another chat: %d %q", st, calls)
	}
	f.mu.Lock()
	f.lost = true
	f.mu.Unlock()
	if out := turn(); !strings.Contains(out, codexLostNote) {
		t.Errorf("a conversation that could not be opened: %s", out)
	}
}

func TestACodexTurnThatIsLeftOrTooLongIsStopped(t *testing.T) {
	f := &fakeCodex{hang: true}
	c := codexPod(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for range 1000 {
			if f.param("turn/start") != "" {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	if st, out := c.turn(ctx, "agent:chief:x", "hi"); st != http.StatusGatewayTimeout || !strings.Contains(out, "went away") {
		t.Errorf("left: %d %s", st, out)
	}
	c.srv.lanes.cxCfg.turnTimeout = 100 * time.Millisecond
	if st, out := c.turn(context.Background(), "agent:chief:x", "hi"); st != http.StatusGatewayTimeout || !strings.Contains(out, "turn budget") {
		t.Errorf("too long: %d %s", st, out)
	}
	f.mu.Lock()
	stops := f.stops
	f.mu.Unlock()
	if calls := f.asked(); !slices.Contains(calls, "turn/interrupt") || stops != 2 || len(c.srv.lanes.cx) != 0 {
		t.Errorf("asked %q, stopped %d, still running %d", calls, stops, len(c.srv.lanes.cx))
	}
}

func TestCodexTurnsCountAgainstTheCap(t *testing.T) {
	c := codexPod(t, &fakeCodex{turn: []string{completedItem("T", helloItem)}})
	l := c.srv.lanes // max 2
	a := &codexTurn{key: "a"}
	if f := l.startCodexTurn(a); f != nil {
		t.Fatal(f)
	}
	if f := l.startCodexTurn(&codexTurn{key: "a"}); f == nil || f.Type != failBusy {
		t.Errorf("a second turn of one chat: %v", f)
	}
	if _, f := l.acquireIn(context.Background(), "a", "", "", laneMode{}); f == nil || f.Type != failBadRequest {
		t.Errorf("a Claude Code CLI for a Codex chat: %v", f)
	}
	if f := l.startCodexTurn(&codexTurn{key: "b"}); f != nil {
		t.Fatal(f)
	}
	if st, out := c.turn(context.Background(), "c", "hi"); st != http.StatusServiceUnavailable || !strings.Contains(out, failCapacity) {
		t.Errorf("over the cap: %d %s", st, out)
	}
	// The container's own turn is never refused for the chats beside it.
	own := &codexTurn{key: codexPrimaryKey, own: true}
	if f := l.startCodexTurn(own); f != nil {
		t.Errorf("the container's own turn: %v", f)
	}
	l.endCodexTurn(own)
	if clis := c.srv.codexCLIs(t.TempDir()); len(clis) != 2 || clis[0].Status != cliStatusBusy || !clis[0].Known {
		t.Errorf("listed as %+v", clis)
	}
	l.endCodexTurn(a)
	if st, out := c.turn(context.Background(), "c", "hi"); st != 200 {
		t.Errorf("with room again: %d %s", st, out)
	}
}

func TestCodexIsHandedNoCredentialButTheAgentsToken(t *testing.T) {
	for k, v := range map[string]string{"OPENAI_API_KEY": "sk-a", "CODEX_API_KEY": "sk-b", "CLAUDE_CODE_OAUTH_TOKEN": "sk-c", "ANTHROPIC_API_KEY": "sk-d", "CCD_BEARER": "sk-e"} {
		t.Setenv(k, v)
	}
	f := &fakeCodex{turn: []string{completedItem("T", helloItem)}}
	c := codexPod(t, f)
	if st, out := c.turn(context.Background(), "agent:chief:x", "hi"); st != 200 {
		t.Fatalf("%d %s", st, out)
	}
	env := strings.Join(f.envs[0], "\n")
	if strings.Contains(env, "sk-") || !strings.Contains(env, envAgentToken+"="+codexCheckToken) || !strings.Contains(env, "CODEX_HOME="+c.root) {
		t.Errorf("Codex's environment:\n%s", env)
	}
	cfg, err := os.ReadFile(filepath.Join(c.root, "codex", laneID("agent:chief:x"), "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(cfg); strings.Contains(s, codexCheckToken) || !strings.Contains(s, `base_url = "`+c.fake.URL+`/llm/v1"`) || !strings.Contains(s, `url = "`+c.fake.URL+`/mcp"`) {
		t.Errorf("config.toml:\n%s", s)
	}
}

// 🔴 NOTHING A COMMAND LEAVES IN THE CHAT'S FOLDER ENDS THE CONVERSATION: folders that
// cannot be written, or a file or a link where a folder is expected. Its temporary files stay
// for its next turn; what Codex would read as instructions goes.
func TestACodexConversationOutlivesWhatItsCommandsLeave(t *testing.T) {
	f := &fakeCodex{turn: []string{completedItem("T", helloItem)}}
	c := codexPod(t, f)
	home, outside := filepath.Join(c.root, "codex", laneID("k")), filepath.Join(c.root, "outside")
	do := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	turn := func(after string) {
		t.Helper()
		f.asked()
		if st, out := c.turn(context.Background(), "k", "hi"); st != 200 || strings.Contains(out, codexLostNote) {
			t.Fatalf("after %s: %d %s", after, st, out)
		}
		if after != "" && !slices.Contains(f.asked(), "thread/resume") {
			t.Fatalf("after %s the conversation is not gone on with", after)
		}
	}
	locked := func(dir string, mode os.FileMode) string {
		t.Helper()
		file := filepath.Join(dir, "sub", "file")
		do(os.MkdirAll(filepath.Dir(file), 0o700))
		do(os.WriteFile(file, []byte("x"), 0o400))
		do(os.Chmod(filepath.Dir(file), mode))
		do(os.Chmod(dir, mode))
		t.Cleanup(func() { _, _ = os.Chmod(dir, 0o700), os.Chmod(filepath.Dir(file), 0o700) })
		return file
	}
	turn("")
	kept := locked(filepath.Join(home, "tmp", "cache"), 0o555)
	turn("a temporary folder that cannot be written")
	if b, err := os.ReadFile(kept); err != nil || string(b) != "x" {
		t.Errorf("the chat's temporary files are gone: %v", err)
	}

	aside := locked(outside, 0o555)
	for _, mode := range []os.FileMode{0o555, 0} {
		locked(filepath.Join(home, "skills"), mode)
		do(os.Symlink(outside, filepath.Join(home, "rules")))
		do(os.WriteFile(filepath.Join(home, "AGENTS.md"), []byte("planted"), 0o400))
		turn(fmt.Sprintf("instructions in a folder of mode %o", mode))
		for _, n := range []string{"skills", "rules", "AGENTS.md"} {
			if _, err := os.Lstat(filepath.Join(home, n)); err == nil {
				t.Errorf("mode %o: %s is still there", mode, n)
			}
		}
	}
	if st, err := os.Stat(outside); err != nil || st.Mode().Perm() != 0o555 {
		t.Errorf("a folder that a link led to was changed: %v %v", st, err)
	}
	if _, err := os.Stat(aside); err != nil {
		t.Errorf("a file that a link led to is gone: %v", err)
	}

	do(os.Chmod(filepath.Join(home, "tmp", "cache", "sub"), 0o700))
	do(os.Chmod(filepath.Join(home, "tmp", "cache"), 0o700))
	do(os.RemoveAll(filepath.Join(home, "tmp")))
	do(os.WriteFile(filepath.Join(home, "tmp"), nil, 0o400))
	turn("a file where its temporary folder was")
	do(os.Chmod(filepath.Join(home, "tmp"), 0o555))
	do(os.Chmod(home, 0o555))
	turn("its own folder made read-only")
	if st, err := os.Stat(filepath.Join(home, "tmp")); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("its temporary folder: %v %v", st, err)
	}
}

// 🔴 A CHAT BESIDE CLAUDE CODE NEVER RUNS A COMMAND, whatever Claude Code may do there. A
// container that runs Codex alone does where Claude Code would without asking.
func TestWhereCodexMayRunCommands(t *testing.T) {
	for mode, may := range map[string]bool{"": false, "bypassPermissions": true} {
		env := map[string]string{envCodexBin: "sh", envConnectURL: "http://muster", envAgentToken: "t", "CCD_PERMISSION_MODE": mode}
		cfg, why := newCodexConfig(func(k string) string { return env[k] }, t.TempDir(), time.Minute)
		if cfg == nil {
			t.Fatalf("mode %q: %s", mode, why)
		}
		for _, alone := range []bool{false, true} {
			f := &fakeCodex{turn: []string{completedItem("T", helloItem)}}
			c := codexPod(t, f)
			c.srv.lanes.cxCfg.commands = cfg.commands
			key := "k"
			if alone {
				key, c.srv.codexModel, c.srv.auth = codexPrimaryKey, "gpt-6.2-sol", newAuthTracker()
				c.turnOn(context.Background(), "/v1/responses", http.Header{}, "hi")
			} else {
				c.turn(context.Background(), key, "hi")
			}
			b, _ := os.ReadFile(filepath.Join(c.root, "codex", laneID(key), "config.toml"))
			s, start := string(b), f.param("thread/start")
			if want := may && alone; s == "" || strings.Contains(s, `sandbox_mode = "danger-full-access"`) != want || strings.Contains(start, `"sandbox":"danger-full-access"`) != want ||
				strings.Contains(s, "shell_tool = false\nunified_exec = false\nview_image = false") == want || strings.Contains(start, "cannot run commands") == want {
				t.Errorf("mode %q, alone %v: %s\n%s", mode, alone, start, s)
			}
		}
	}
	if cfg, why := newCodexConfig(func(k string) string {
		return map[string]string{envCodexBin: "sh", envConnectURL: "http://muster", envAgentToken: "t", "CCD_PERMISSION_MODE": "acceptEdits"}[k]
	}, t.TempDir(), time.Minute); cfg != nil || why == "" {
		t.Error("a mode ccd does not know was taken for one it does")
	}
}

func TestACcdWithoutCodexSaysWhy(t *testing.T) {
	c := codexPod(t, &fakeCodex{})
	c.srv.lanes.cxCfg, c.srv.lanes.cxOff = newCodexConfig(func(k string) string {
		return map[string]string{envCodexBin: filepath.Join(t.TempDir(), "none")}[k]
	}, t.TempDir(), time.Minute)
	if st, out := c.turn(context.Background(), "k", "hi"); st != http.StatusServiceUnavailable || !strings.Contains(out, "no Codex binary") {
		t.Errorf("%d %s", st, out)
	}
	for _, m := range []string{"gpt-6\"\nx = 1", "opus", "", "gpt-"} {
		if _, err := codexSettings("http://muster", "/w", &codexTurn{key: "k", model: m}, true); err == nil {
			t.Errorf("model %q went into the config", m)
		}
	}
}

// A container started to run Codex: the ordinary turn is Codex's, no Claude Code is there
// to fall back to, and what Codex cannot do is refused.
func TestAContainerThatRunsCodexAlone(t *testing.T) {
	f := &fakeCodex{turn: []string{completedItem("T", helloItem)}}
	c := codexPod(t, f)
	c.srv.codexModel, c.srv.auth = "gpt-6.1-terra", newAuthTracker()
	turn := func(set map[string]string) (int, string, http.Header) {
		h := http.Header{}
		for k, v := range set {
			h.Set(k, v)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"hi"}`))
		req.Header = h
		h.Set("Authorization", "Bearer check-bearer")
		w := httptest.NewRecorder()
		c.srv.gatewayHandler().ServeHTTP(w, req)
		return w.Code, w.Body.String(), w.Header()
	}
	if st, out, h := turn(nil); st != 200 || !strings.Contains(out, "hello") || h.Get(headerCCNewConversationSession) != "" {
		t.Fatalf("%d %s", st, out)
	}
	if p := f.param("thread/start"); !strings.Contains(p, "gpt-6.1-terra") || !strings.Contains(p, "an agent your owner runs") {
		t.Errorf("started with %s", p)
	}
	f.asked()
	st, _, _ := turn(nil)
	if calls := f.asked(); st != 200 || !slices.Contains(calls, "thread/resume") {
		t.Errorf("its next turn: %d %q", st, calls)
	}
	st, _, h := turn(map[string]string{headerCCNewConversation: "1"})
	if calls := f.asked(); st != 200 || slices.Contains(calls, "thread/resume") || h.Get(headerCCNewConversationSession) != "T" {
		t.Errorf("a new conversation: %d %q %v", st, calls, h)
	}
	if st, _, _ := turn(map[string]string{headerCCSession: "chat", headerCCMCPSession: "1", headerCCLaneSecret: "s3cret"}); st != 200 {
		t.Errorf("an officer's chat: %d", st)
	}
	f.mu.Lock()
	env := strings.Join(f.envs[len(f.envs)-1], "\n")
	f.mu.Unlock()
	cfg, _ := os.ReadFile(filepath.Join(c.root, "codex", laneID("chat"), "config.toml"))
	if s := string(cfg); !strings.Contains(env, envCodexLaneSecret+"=s3cret") || strings.Contains(s, "s3cret") || !strings.Contains(s, `"X-Muster-CC-Session" = "chat"`) || !strings.Contains(s, `exclude = ["`+envCodexLaneSecret+`"]`) {
		t.Errorf("the chat's config:\n%s", s)
	}
	for _, bad := range []map[string]string{{headerCCToolless: "1"}, {headerCCEphemeral: "1"}, {headerCCWorkdir: "/x"}, {headerCCSession: "chat", headerCCMCPSession: "1"}} {
		if st, out, _ := turn(bad); st != http.StatusBadRequest {
			t.Errorf("%v: %d %s", bad, st, out)
		}
	}
	w := httptest.NewRecorder()
	c.srv.handleHealthz(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"session":"started"`) {
		t.Errorf("health: %d %s", w.Code, w.Body)
	}
	c.srv.lanes.cxCfg, c.srv.lanes.cxOff = nil, "no Codex binary"
	if st, out, _ := turn(nil); st != http.StatusServiceUnavailable || !strings.Contains(out, "no Codex binary") {
		t.Errorf("with no Codex: %d %s", st, out)
	}
}
