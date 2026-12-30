package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/podagent"
	"github.com/ZacxDev/muster/internal/procstat"
)

// ---------------------------------------------------------------------------
// CODEX SESSIONS (docs/codex-containers.md)
//
// A turn of a Codex session arrives at POST /v1/codex/responses. ccd starts one
// Codex app-server for it, speaks its JSON-RPC over standard input and output, reads the
// answer and ends it. The conversation is on the volume (/data/codex/<lane>), so the next
// turn's process goes on with it: nothing idles between turns, nothing has to be stopped to
// make room, and a pod restart loses nothing.
//
// 🔴 A CHAT BESIDE CLAUDE CODE HAS MUSTER'S TOOLS AND NOTHING ELSE: no shell, and a patch is refused, whatever the
// pod lets Claude Code do. muster's tools that act for the owner wait for their confirmation
// when a Codex chat calls them, and muster knows such a call by the header Codex sends. The
// token beside it is the pod's one token, which the Claude Code CLIs have too, so a shell
// under the same user could read it from any of them and call without the header.
//
// 🔴 WHAT CODEX IS TOLD IS CCD'S ALONE (codexConfig), written before every turn. Its one
// model provider is muster's LLM proxy and its one MCP server is muster. The directory it
// works in is marked untrusted, which is what keeps a repository's own .codex from naming
// another provider, adding servers or hooks, or changing what is asked; ccd codex-check
// proves that on the real binary, in the image's smoke test.
//
// TWO KINDS OF CONTAINER run it. In a chief's, beside its Claude Code CLIs, each Codex chat
// comes on its own path. In one that was started to run Codex and nothing else (CCD_CODEX_MODEL:
// an agent started for a task, an officer's instance), no Claude Code is started and every
// turn is Codex's, on the ordinary path (codexContainerTurn). There muster knows it by its
// own record, whatever a call says, so it may run commands and change files where Claude Code
// would do so without asking (CCD_PERMISSION_MODE); Codex has nobody to ask, so in any other it
// may not. Its own sandbox needs user namespaces, which a locked-down pod has not: the
// container is the sandbox, as it is Claude Code's.
// ---------------------------------------------------------------------------

// envCodexModel is podagent.EnvCodexModel: the container runs Codex, on this model.
const envCodexModel = podagent.EnvCodexModel

// codexPrimaryKey is the session key of such a container's own conversation.
const codexPrimaryKey = "primary"

// envCodexLaneSecret holds an officer chat lane's secret (headerCCLaneSecret) for the
// process that sends it, out of its config file and of the commands it runs.
const envCodexLaneSecret = "MUSTER_CODEX_LANE_SECRET"

// envCodexBin names the Codex binary (default defaultCodexBin: the app-server on its own,
// which has no sign-in command).
const (
	envCodexBin     = "CCD_CODEX_BIN"
	defaultCodexBin = "codex-app-server"
)

// codexModelPattern is what a session's model may look like: it goes into a config file.
// Which models may be used is muster's to say (internal/openaiprice).
var codexModelPattern = regexp.MustCompile(`^gpt-[a-z0-9][a-z0-9.-]{0,60}$`)

const (
	// codexCompactTokens is where Codex shortens the conversation: under the 272,000
	// tokens above which OpenAI charges twice for a whole request, whatever the model
	// could take.
	codexCompactTokens = 200_000
	// codexInterruptWait is how long an interrupted turn has to say that it ended.
	codexInterruptWait = 5 * time.Second
	codexMaxLine       = 64 << 20
)

// codexProc is a running app-server.
type codexProc struct {
	PID  int
	In   io.WriteCloser
	Out  io.Reader
	Stop func()
}

type codexConfig struct {
	bin, connectURL, token string
	dataDir                string
	// commands: a container that runs Codex alone may run commands and change files (the
	// header's rule). 🔴 Never a chat beside Claude Code (runCodexTurn).
	commands bool
	// instructions is the agent's instructions file, as Claude Code reads it.
	instructions              string
	readyTimeout, turnTimeout time.Duration
	launch                    func(dir string, env []string, log io.Writer) (*codexProc, error)
}

// newCodexConfig is the configuration from the environment, or why there is none.
func newCodexConfig(getenv func(string) string, configDir string, turnTimeout time.Duration) (*codexConfig, string) {
	bin := cmp.Or(getenv(envCodexBin), defaultCodexBin)
	path, err := exec.LookPath(bin)
	if err != nil {
		return nil, "no Codex binary on PATH (" + bin + ")"
	}
	base, tok := strings.TrimRight(getenv(envConnectURL), "/"), getenv(envAgentToken)
	if base == "" || tok == "" {
		return nil, "the pod is not offered muster's connector store (" + envConnectURL + "), which a Codex session reaches its model and tools through"
	}
	commands, err := podagent.ParsePermissionMode(getenv(podagent.EnvPermissionMode))
	if err != nil {
		return nil, err.Error()
	}
	return &codexConfig{bin: path, commands: commands, connectURL: base, token: tok, dataDir: filepath.Join(filepath.Dir(configDir), "codex"),
		instructions: managedInstructionsPath, readyTimeout: laneStartTimeout, turnTimeout: turnTimeout,
		launch: func(dir string, env []string, log io.Writer) (*codexProc, error) {
			return launchCodex(path, dir, env, log)
		}}, ""
}

// launchCodex starts bin in a process group of its own.
func launchCodex(bin, dir string, env []string, errOut io.Writer) (*codexProc, error) {
	cmd := exec.Command(bin)
	cmd.Dir, cmd.Env, cmd.Stderr = dir, env, errOut
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Not StdoutPipe: Wait would close it under a reader that is still reading.
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = w
	in, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	w.Close()
	if err != nil {
		r.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	var once sync.Once
	return &codexProc{PID: cmd.Process.Pid, In: in, Out: r, Stop: func() {
		once.Do(func() {
			// Its input's end is how it is asked to leave.
			_ = in.Close()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
			}
			// What it left running goes with it, also what has a session of its own.
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
			killCodexLeftovers(procRoot, env)
			r.Close()
		})
	}}, nil
}

// clearCodexHome readies home for a turn: it leaves what holds the conversation, and the
// temporary files of the chat's own commands, and takes out everything else. Codex reads
// instructions, skills and rules there too, which a command run for another chat of the same
// container could have written.
//
// 🔴 WHAT A COMMAND LEFT THERE MUST NOT END THE CONVERSATION, so a folder it made read-only
// is made writable first. Only what is in home is touched (os.Root), never what a link in it
// leads to. Instructions that stay there all the same do refuse the turn.
func clearCodexHome(home string) error {
	if st, err := os.Lstat(home); err == nil && !st.IsDir() {
		if err := os.Remove(home); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(home, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer root.Close()
	ents, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range ents {
		switch n := e.Name(); {
		case n == codexThreadFile, n == "sessions", n == "thread-writer-locks", n == "installation_id", n == ".sandbox_migration":
		case strings.HasSuffix(n, ".sqlite"), strings.HasSuffix(n, ".sqlite-wal"), strings.HasSuffix(n, ".sqlite-shm"):
		case n == codexTempDir && e.IsDir():
		default:
			if err := removeTree(root, n); err != nil {
				if n != codexTempDir && n != "stderr.log" && n != "mcp-oauth-locks" {
					return err
				}
				log.Printf("ccd: Codex session folder %s: %s could not be cleared: %v", home, n, err)
			}
		}
	}
	err = root.Mkdir(codexTempDir, 0o700)
	if errors.Is(err, os.ErrExist) {
		err = root.Chmod(codexTempDir, 0o700)
	}
	if err != nil {
		log.Printf("ccd: Codex session folder %s: no folder for temporary files: %v", home, err)
	}
	return nil
}

// codexTempDir is the TMPDIR of a session's commands, in its folder.
const codexTempDir = "tmp"

// removeTree removes name from root, whatever modes its folders have.
func removeTree(root *os.Root, name string) error {
	if root.RemoveAll(name) == nil {
		return nil
	}
	_ = fs.WalkDir(root.FS(), name, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = root.Chmod(p, 0o700)
		}
		return nil
	})
	return root.RemoveAll(name)
}

// killCodexLeftovers ends every process started with env's CODEX_HOME, which is one
// session's: a command keeps it however it detaches itself. ⚠ Not one that took it out of
// its own environment.
func killCodexLeftovers(root string, env []string) {
	i := slices.IndexFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "CODEX_HOME=") })
	if i < 0 {
		return
	}
	// Again while there were any: one may have started another meanwhile.
	for range 5 {
		found := false
		ents, _ := os.ReadDir(root)
		for _, d := range ents {
			pid, err := strconv.Atoi(d.Name())
			if err != nil || pid <= 1 || pid == os.Getpid() {
				continue
			}
			b, err := os.ReadFile(filepath.Join(root, d.Name(), "environ"))
			if err == nil && slices.Contains(strings.Split(string(b), "\x00"), env[i]) {
				found = syscall.Kill(pid, syscall.SIGKILL) == nil || found
			}
		}
		if !found {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// codexTurn is a turn that is running, by lane id in lanes.cx.
type codexTurn struct {
	key string
	pid int // guarded by lanes.mu
	// model it runs on. own: the turn is the container's own (codexPrimaryKey) and not
	// counted against the cap, as a pinned lane is not. agent: the container runs Codex
	// alone. fresh: a new conversation first. lane, secret: an officer's chat, as muster
	// names it.
	model             string
	own, agent, fresh bool
	lane, secret      string
}

// codexSettings is the config.toml of t's session: the header's rule, as Codex reads it.
//
// No secret is in it, only the names of the variables that hold them, and Codex keeps
// those from the commands it runs.
func codexSettings(connectURL, workspace string, t *codexTurn, commands bool) (string, error) {
	if !codexModelPattern.MatchString(t.model) {
		return "", fmt.Errorf("%q is not a model ccd will configure", t.model)
	}
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) } // a TOML basic string
	named, secret := "", ""
	if t.lane != "" {
		named = ", " + q(headerCCSession) + " = " + q(t.lane)
		secret = ", " + q(headerCCLaneSecret) + " = " + q(envCodexLaneSecret)
	}
	headers := "http_headers = { " + q(agents.HeaderCodexSession) + " = " + q(t.key) + named + " }\n" +
		"env_http_headers = { \"X-Muster-Token\" = " + q(envAgentToken) + secret + " }\n"
	hidden := q(envCodexLaneSecret)
	if !t.agent {
		// A chief's chat has muster's tools for all it needs. An agent's git and `gh` go
		// through muster with the token, as they do under Claude Code, and muster asks its
		// owner before it acts whether or not a call says where it is from.
		hidden += ", " + q(envAgentToken)
	}
	tools := ""
	if !commands {
		tools = "shell_tool = false\nunified_exec = false\nview_image = false\n"
	}
	var b strings.Builder
	b.WriteString("# Written by ccd before every turn; a change here is lost.\n" +
		"model = " + q(t.model) + "\n" +
		"model_provider = \"muster\"\n" +
		"approval_policy = \"never\"\n" +
		"sandbox_mode = " + q(codexSandbox(commands)) + "\n" +
		"web_search = \"disabled\"\n" +
		"check_for_update_on_startup = false\n" +
		"model_auto_compact_token_limit = " + strconv.Itoa(codexCompactTokens) + "\n" +
		"\n[features]\n" +
		// The proxy reads the request, so it must come as it is.
		"enable_request_compression = false\n" +
		// Each of these would bring in tools, servers or model calls that are not muster's.
		"apps = false\nplugins = false\nremote_plugin = false\nskill_mcp_dependency_install = false\n" +
		"image_generation = false\nbrowser_use = false\ncomputer_use = false\nmemories = false\ngoals = false\nfast_mode = false\n" + tools +
		"\n[analytics]\nenabled = false\n" +
		"\n[feedback]\nenabled = false\n" +
		"\n[shell_environment_policy]\nexclude = [" + hidden + "]\n" +
		"\n[model_providers.muster]\nname = \"muster\"\nwire_api = \"responses\"\n" +
		"base_url = " + q(connectURL+"/llm/v1") + "\n" +
		"requires_openai_auth = false\nsupports_websockets = false\nrequest_max_retries = 2\nstream_max_retries = 2\n" + headers +
		"\n[mcp_servers.muster]\n" +
		"url = " + q(connectURL+"/mcp") + "\n" +
		"required = true\nstartup_timeout_sec = 30\ntool_timeout_sec = 600\ndefault_tools_approval_mode = \"approve\"\n" + headers)
	b.WriteString("\n[projects." + q(filepath.Clean(workspace)) + "]\ntrust_level = \"untrusted\"\n")
	return b.String(), nil
}

// codexSandbox is Codex's word for what it may do. Read-only, with nobody to ask, is what
// refuses a patch: no sandbox is needed for that, since Codex writes one itself.
func codexSandbox(commands bool) string {
	if commands {
		return "danger-full-access"
	}
	return "read-only"
}

// codexInstructions are the session's: who it is, then the agent's own text.
func codexInstructions(claudeText string, agent, commands bool) string {
	who, how := "one of your owner's chief side sessions", "This is a recon session: for a write (a task change, a route, a dispatch), propose it "+
		"and hand over to your owner rather than doing it unasked."
	if agent {
		who, how = "an agent your owner runs in one of muster's containers", "Nobody is watching this container. Finish what you were asked "+
			"to do; if a decision is your owner's, ask it with muster's tools."
	}
	if commands {
		how += " If the directory you work in has an AGENTS.md or a CLAUDE.md, read it before you change anything there."
	} else {
		how += " You cannot run commands or read or change files here, only call muster's tools."
	}
	return "# This session\n\n" +
		"You are " + who + ", running in Codex (not Claude Code). muster's tools are your `muster` MCP " +
		"server's; the instructions below call them `mcp__muster__<tool>`. Claude Code features they mention (subagents, its todo " +
		"list, slash commands) may not exist here. A tool that acts for your owner answers `awaiting_owner_confirmation`: it runs when they confirm it, " +
		"so say that it waits and do not call it again.\n\n" + how + "\n\n---\n\n" + claudeText
}

// handleCodexResponses serves POST /v1/codex/responses: one turn of a Codex session.
func (s *server) handleCodexResponses(w http.ResponseWriter, r *http.Request) {
	bad := func(msg string) {
		writeFailure(w, &failure{Status: http.StatusBadRequest, Type: failBadRequest, Message: msg})
	}
	if !bearerOK(r, s.cfg.Bearer) {
		writeFailure(w, &failure{Status: http.StatusUnauthorized, Type: failUnauthorized, Message: "missing or wrong bearer"})
		return
	}
	var req responsesRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		bad("body: " + err.Error())
		return
	}
	prompt, err := promptFrom(req.Input)
	if err != nil || strings.TrimSpace(prompt) == "" {
		bad("no prompt in the request")
		return
	}
	key, model := r.Header.Get(agents.HeaderCodexSession), r.Header.Get(agents.HeaderCodexModel)
	if key == "" || len(key) > 200 || !codexModelPattern.MatchString(model) {
		bad("a Codex turn names its session and its model (" + agents.HeaderCodexSession + ", " + agents.HeaderCodexModel + ")")
		return
	}
	if s.lanes == nil || s.lanes.cxCfg == nil {
		why := "this ccd runs no sessions of its own (CCD_MAX_SESSIONS is 0, or it does not supervise)"
		if s.lanes != nil {
			why = s.lanes.cxOff
		}
		writeFailure(w, paneNotReady("this ccd runs no Codex sessions: "+why))
		return
	}
	if s.checkout != nil && !s.checkout.Ready() {
		writeFailure(w, paneNotReady(s.checkout.NotReady()))
		return
	}
	s.serveCodexTurn(w, r, req, prompt, &codexTurn{key: key, model: model})
}

// codexContainerTurn is a turn on the ordinary path (POST /v1/responses) of a container that
// runs Codex alone: its own conversation's, or an officer's chat, which muster names as it
// names a Claude Code lane.
func (s *server) codexContainerTurn(w http.ResponseWriter, r *http.Request, req responsesRequest, prompt string) {
	t := &codexTurn{key: codexPrimaryKey, model: s.codexModel, agent: true, own: true, fresh: r.Header.Get(headerCCNewConversation) == "1"}
	if lane := r.Header.Get(headerCCSession); lane != "" {
		t.key, t.own, t.fresh = lane, false, false
		if r.Header.Get(headerCCMCPSession) == "1" {
			t.lane, t.secret = lane, r.Header.Get(headerCCLaneSecret)
		}
	}
	// 🔴 WHAT CODEX CANNOT HONOUR IS REFUSED, NEVER LEFT OUT: a check that must have no
	// tools, or a job in a directory of its own, would otherwise run as something else.
	for _, h := range []string{headerCCToolless, headerCCEphemeral, headerCCWorkdir} {
		if r.Header.Get(h) != "" {
			writeFailure(w, &failure{Status: http.StatusBadRequest, Type: failBadRequest, Message: "this container runs Codex, which cannot run such a turn (" + h + ")"})
			return
		}
	}
	if len(t.key) > 200 || t.lane != "" && t.secret == "" {
		writeFailure(w, &failure{Status: http.StatusBadRequest, Type: failBadRequest, Message: "a chat's turn names its session and its secret"})
		return
	}
	if s.lanes == nil || s.lanes.cxCfg == nil {
		why := "ccd runs no sessions here"
		if s.lanes != nil {
			why = s.lanes.cxOff
		}
		writeFailure(w, paneNotReady("this container is to run Codex and cannot: "+why))
		return
	}
	if s.checkout != nil && !s.checkout.Ready() {
		writeFailure(w, paneNotReady(s.checkout.NotReady()))
		return
	}
	s.serveCodexTurn(w, r, req, prompt, t)
}

// serveCodexTurn runs t and writes its answer.
func (s *server) serveCodexTurn(w http.ResponseWriter, r *http.Request, req responsesRequest, prompt string, t *codexTurn) {
	if f := s.lanes.startCodexTurn(t); f != nil {
		writeFailure(w, f)
		return
	}
	// 🔴 THE SESSION IS FREE BEFORE THE ANSWER IS WRITTEN: muster may send its next turn
	// as soon as it reads the answer's end.
	var once sync.Once
	end := func() { once.Do(func() { s.lanes.endCodexTurn(t) }) }
	defer end()
	accepted := func(thread string) {
		if t.fresh {
			// How muster knows that the turn is in a conversation of its own.
			w.Header().Set(headerCCNewConversationSession, thread)
		}
		if r.Header.Get(headerCCPromptAccepted) == "1" {
			w.Header().Set(headerCCPromptAccepted, "1")
			w.WriteHeader(http.StatusEarlyHints)
			w.Header().Del(headerCCPromptAccepted)
		}
	}
	res, f := s.lanes.runCodexTurn(r.Context(), t, prompt, accepted)
	end()
	if f != nil {
		log.Printf("ccd: Codex turn failed: %s", f.Error())
		writeFailure(w, f)
		return
	}
	podagent.WriteResponseUsage(w, res.id, res.items, res.usage, req.Stream == nil || *req.Stream)
}

// startCodexTurn takes t's session's one turn, and a place among the sessions ccd may run at once,
// stopping the least recently used idle one for it as any new session does.
func (l *lanes) startCodexTurn(t *codexTurn) *failure {
	id := laneID(t.key)
	busy := l.ocServersBusy()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ocBusy = busy
	if l.cx[id] != nil {
		return busyFailure()
	}
	if l.set[id] != nil || l.oc[id] != nil {
		return &failure{Status: http.StatusBadRequest, Type: failBadRequest, Message: fmt.Sprintf("session %q does not run in Codex: a session's runtime is fixed", t.key)}
	}
	if !t.own && l.unpinnedLocked() >= l.max {
		cl, _, oc := l.pickAnyEvictLocked()
		switch {
		case oc != nil:
			delete(l.oc, oc.id)
			go oc.stop()
		case cl != nil:
			delete(l.set, cl.id)
			go cl.stop()
		default:
			return &failure{Status: http.StatusServiceUnavailable, Type: failCapacity,
				Message: fmt.Sprintf("%v (%d; CCD_MAX_SESSIONS) — retry when one finishes", errLanesFull, l.max)}
		}
		log.Printf("ccd: stopping an idle session to run a turn of Codex session %s: at most %d run at once", id, l.max)
	}
	if l.cx == nil {
		l.cx = map[string]*codexTurn{}
	}
	l.cx[id] = t
	return nil
}

func (l *lanes) endCodexTurn(t *codexTurn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.cx, laneID(t.key))
}

// codexRPC is the app-server's JSON-RPC: requests out, answers and notifications in.
type codexRPC struct {
	in   io.Writer
	msgs chan codexMsg // closed when its output ends
	next int
}

type codexMsg struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func newCodexRPC(in io.Writer, out io.Reader) *codexRPC {
	c := &codexRPC{in: in, msgs: make(chan codexMsg, 256)}
	go func() {
		defer close(c.msgs)
		sc := bufio.NewScanner(out)
		sc.Buffer(nil, codexMaxLine)
		for sc.Scan() {
			var m codexMsg
			if json.Unmarshal(sc.Bytes(), &m) == nil {
				c.msgs <- m
			}
		}
	}()
	return c
}

func (c *codexRPC) send(v any) error {
	b, err := json.Marshal(v)
	if err == nil {
		_, err = c.in.Write(append(b, '\n'))
	}
	return err
}

var errCodexEnded = errors.New("Codex ended")

// recv is the next message. A question Codex asks its client is answered with a refusal
// here: nobody is at this client to answer one.
func (c *codexRPC) recv(ctx context.Context) (codexMsg, error) {
	for {
		select {
		case <-ctx.Done():
			return codexMsg{}, ctx.Err()
		case m, ok := <-c.msgs:
			switch {
			case !ok:
				return m, errCodexEnded
			case m.Method != "" && len(m.ID) > 0:
				if err := c.send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "nobody can answer here"}}); err != nil {
					return m, err
				}
			default:
				return m, nil
			}
		}
	}
}

// call sends method and waits for its answer. Nothing it skips meanwhile matters: no turn
// is running yet.
func (c *codexRPC) call(ctx context.Context, method string, params, result any) error {
	c.next++
	id := strconv.Itoa(c.next)
	if err := c.send(map[string]any{"id": c.next, "method": method, "params": params}); err != nil {
		return err
	}
	for {
		m, err := c.recv(ctx)
		if err != nil {
			return err
		}
		if m.Method != "" || string(m.ID) != id {
			continue
		}
		if m.Error != nil {
			return errors.New(m.Error.Message)
		}
		return json.Unmarshal(m.Result, result)
	}
}

// codexThreadFile holds the id of the session's conversation, once it has one that a later
// process can open.
const codexThreadFile = "thread"

// codexLostNote opens the answer of a turn whose earlier conversation could not be opened.
const codexLostNote = "(Codex could not open this chat's earlier conversation, so it does not remember it.)"

// runCodexTurn runs prompt as the next turn of t's session. accepted is told the
// conversation it went into, once Codex has it.
func (l *lanes) runCodexTurn(ctx context.Context, t *codexTurn, prompt string, accepted func(thread string)) (ocTurnResult, *failure) {
	c := l.cxCfg
	internal := func(typ string, err error) (ocTurnResult, *failure) {
		return ocTurnResult{}, &failure{Status: http.StatusInternalServerError, Type: typ, Message: "Codex session: " + err.Error()}
	}
	home := filepath.Join(c.dataDir, laneID(t.key))
	if err := clearCodexHome(home); err != nil {
		return internal(failNotReady, err)
	}
	commands := t.agent && c.commands
	cfg, err := codexSettings(c.connectURL, l.workspace, t, commands)
	if err != nil {
		return internal(failMCPConfig, err)
	}
	if err := replaceFile(filepath.Join(home, "config.toml"), cfg); err != nil {
		return internal(failMCPConfig, err)
	}
	if t.fresh {
		if err := os.Remove(filepath.Join(home, codexThreadFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return internal(failNotReady, err)
		}
	}
	instr, err := os.ReadFile(c.instructions)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return internal(failNotReady, err)
	}
	errOut, err := os.OpenFile(filepath.Join(home, "stderr.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return internal(failNotReady, err)
	}
	defer errOut.Close()

	p, err := c.launch(l.workspace, codexEnv(os.Environ(), home, t.secret), errOut)
	if err != nil {
		return internal(failNotReady, err)
	}
	defer p.Stop()
	l.mu.Lock()
	t.pid = p.PID
	l.mu.Unlock()
	rpc := newCodexRPC(p.In, p.Out)
	// Drained to its end, so that its reader is never left waiting.
	defer func() {
		go func() {
			for range rpc.msgs {
			}
		}()
	}()

	tctx, cancel := context.WithTimeout(ctx, c.turnTimeout)
	defer cancel()
	sctx, scancel := context.WithTimeout(tctx, c.readyTimeout)
	defer scancel()
	starting := func(err error) (ocTurnResult, *failure) {
		return ocTurnResult{}, &failure{Status: http.StatusServiceUnavailable, Type: failNotReady,
			Message: "Codex did not start (see " + filepath.Join(home, "stderr.log") + "): " + err.Error()}
	}
	var none struct{}
	if err := rpc.call(sctx, "initialize", map[string]any{"clientInfo": map[string]string{"name": "ccd", "version": "1"}}, &none); err != nil {
		return starting(err)
	}
	if err := rpc.send(map[string]any{"method": "initialized"}); err != nil {
		return starting(err)
	}
	var res ocTurnResult
	thread, lost, err := openCodexThread(sctx, rpc, home, map[string]any{"cwd": l.workspace, "model": t.model, "modelProvider": "muster",
		"approvalPolicy": "never", "sandbox": codexSandbox(commands), "developerInstructions": codexInstructions(string(instr), t.agent, commands)})
	if err != nil {
		return starting(err)
	}
	if lost {
		log.Printf("ccd: Codex session %s (%s): its conversation could not be opened; it starts a new one", laneID(t.key), t.key)
		res.items = append(res.items, podagent.ReplyItem{Text: codexLostNote})
	}
	var turn struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := rpc.call(sctx, "turn/start", map[string]any{"threadId": thread, "input": []any{map[string]any{"type": "text", "text": prompt}}}, &turn); err != nil {
		return ocTurnResult{}, &failure{Status: http.StatusBadGateway, Type: failTurn, Message: "Codex refused the prompt: " + codexErrorText(err.Error())}
	}
	accepted(thread)
	res.id = turn.Turn.ID
	rd := codexReader{thread: thread, turn: turn.Turn.ID, res: res, saved: func() {
		if err := replaceFile(filepath.Join(home, codexThreadFile), thread); err != nil {
			log.Printf("ccd: Codex session %s: its conversation's id could not be kept: %v", laneID(t.key), err)
		}
	}}
	for {
		m, err := rpc.recv(tctx)
		if err != nil {
			return codexStopped(ctx, tctx, rpc, &rd, err, c.turnTimeout)
		}
		if f, done := rd.read(m); done {
			return rd.res, f
		}
	}
}

// codexStopped ends a turn that did not end itself: Codex is told to stop, and is given a
// moment to write down what it did, since the next turn goes on from there.
func codexStopped(ctx, tctx context.Context, rpc *codexRPC, rd *codexReader, err error, budget time.Duration) (ocTurnResult, *failure) {
	if tctx.Err() == nil {
		return ocTurnResult{}, &failure{Status: http.StatusBadGateway, Type: failTurn, Message: "the Codex turn broke off: " + err.Error()}
	}
	ictx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codexInterruptWait)
	defer cancel()
	if rpc.send(map[string]any{"id": "stop", "method": "turn/interrupt", "params": map[string]string{"threadId": rd.thread, "turnId": rd.turn}}) == nil {
		for {
			m, err := rpc.recv(ictx)
			if err != nil {
				break
			}
			if _, done := rd.read(m); done {
				break
			}
		}
	}
	why := "the caller went away"
	if ctx.Err() == nil {
		why = fmt.Sprintf("no end within the turn budget (%s)", budget)
	}
	return ocTurnResult{}, &failure{Status: http.StatusGatewayTimeout, Type: failTurnTimeout, Message: "the Codex turn: " + why + "; it was stopped"}
}

// openCodexThread opens the session's conversation, or starts it. lost: it had one that
// Codex could not open.
//
// 🔴 params SAY WHAT THE CONFIG SAYS ALREADY, because a conversation that is opened again
// keeps what it was started with, whatever the config says by then.
func openCodexThread(ctx context.Context, rpc *codexRPC, home string, params map[string]any) (id string, lost bool, err error) {
	var out struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if b, rerr := os.ReadFile(filepath.Join(home, codexThreadFile)); rerr == nil && len(b) > 0 {
		params["threadId"], params["excludeTurns"] = string(b), true
		if err = rpc.call(ctx, "thread/resume", params, &out); err == nil {
			return string(b), false, nil
		}
		if ctx.Err() != nil || errors.Is(err, errCodexEnded) {
			return "", false, err
		}
		log.Printf("ccd: thread/resume: %v", err)
		lost = true
		delete(params, "threadId")
		delete(params, "excludeTurns")
	}
	if err = rpc.call(ctx, "thread/start", params, &out); err == nil && out.Thread.ID == "" {
		err = errors.New("it named no conversation")
	}
	return out.Thread.ID, lost, err
}

// codexReader reads one turn of one thread out of the app-server's notifications. A
// subagent's have a thread of their own, and are left out.
type codexReader struct {
	thread, turn string
	res          ocTurnResult
	saved        func() // called once the conversation can be opened again
	isSaved      bool
}

func (rd *codexReader) read(m codexMsg) (f *failure, done bool) {
	var p struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
		Item     struct {
			Type, ID, Text, Command, Status, Server, Tool string
			Arguments                                     json.RawMessage
			Changes                                       []struct{ Path string }
		} `json:"item"`
		TokenUsage struct {
			Last struct {
				InputTokens, CachedInputTokens, CacheWriteInputTokens, OutputTokens int64
			} `json:"last"`
		} `json:"tokenUsage"`
		Turn struct {
			ID, Status string
			Error      *struct{ Message string }
		} `json:"turn"`
	}
	if m.Method == "" || json.Unmarshal(m.Params, &p) != nil || p.ThreadID != rd.thread {
		return nil, false
	}
	tool := func(name, args string) {
		status := "failed"
		if p.Item.Status == "completed" {
			status = "completed"
		}
		t := podagent.NewNativeToolItem(p.Item.ID, name, args, status, "")
		rd.res.items = append(rd.res.items, podagent.ReplyItem{Tool: &t})
	}
	object := func(k string, v any) string { b, _ := json.Marshal(map[string]any{k: v}); return string(b) }
	switch m.Method {
	case "item/completed":
		if p.TurnID != rd.turn {
			return nil, false
		}
		if !rd.isSaved {
			rd.isSaved = true
			rd.saved()
		}
		switch p.Item.Type {
		case "agentMessage":
			if strings.TrimSpace(p.Item.Text) != "" {
				rd.res.items = append(rd.res.items, podagent.ReplyItem{Text: p.Item.Text})
			}
		case "commandExecution":
			tool("shell", object("command", p.Item.Command))
		case "mcpToolCall":
			tool("mcp__"+p.Item.Server+"__"+p.Item.Tool, string(p.Item.Arguments))
		case "fileChange":
			paths := []string{}
			for _, c := range p.Item.Changes {
				paths = append(paths, c.Path)
			}
			tool("apply_patch", object("files", paths))
		}
	case "thread/tokenUsage/updated":
		if p.TurnID != rd.turn {
			return nil, false // an earlier turn's, told again when the thread is opened
		}
		u := rd.res.usage
		if u == nil {
			w := int64(codexCompactTokens)
			u = &podagent.Usage{ContextWindow: &w}
			rd.res.usage = u
		}
		last := p.TokenUsage.Last
		u.InputTokens += max(last.InputTokens-last.CachedInputTokens-last.CacheWriteInputTokens, 0)
		u.CacheReadInputTokens += last.CachedInputTokens
		u.CacheCreationInputTokens += last.CacheWriteInputTokens
		u.OutputTokens += last.OutputTokens
		ctxTok := last.InputTokens
		u.ContextTokens = &ctxTok
	case "turn/completed":
		if p.Turn.ID != rd.turn {
			return nil, false
		}
		switch {
		case p.Turn.Status != "completed":
			why := p.Turn.Status
			if p.Turn.Error != nil {
				why = codexErrorText(p.Turn.Error.Message)
			}
			return &failure{Status: http.StatusBadGateway, Type: failTurn, Message: "the Codex turn failed: " + why}, true
		case !hasText(rd.res.items):
			return &failure{Status: http.StatusBadGateway, Type: failEmptyReply, Message: "the Codex turn ended with no answer"}, true
		}
		return nil, true
	}
	return nil, false
}

// codexErrorText is an error of Codex's as a person reads it: the message inside, when it
// quotes the model door's answer whole.
func codexErrorText(s string) string {
	var e struct {
		Error struct{ Message string }
	}
	if i := strings.IndexByte(s, '{'); i >= 0 && json.Unmarshal([]byte(s[i:]), &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return s
}

// codexEnv is the process's environment: opencode's allow-list (no provider key, no Claude
// token), and its own home.
func codexEnv(environ []string, home, laneSecret string) []string {
	var out []string
	for _, kv := range environ {
		if name, _, _ := strings.Cut(kv, "="); opencodeEnvAllowed(name) {
			out = append(out, kv)
		}
	}
	if laneSecret != "" {
		out = append(out, envCodexLaneSecret+"="+laneSecret)
	}
	return append(out, "CODEX_HOME="+home, "TMPDIR="+filepath.Join(home, codexTempDir))
}

// replaceFile writes a small file whole or not at all.
func replaceFile(path, content string) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// codexCLIs is the Codex part of GET /v1/clis: each turn that is running, busy, and every
// other live Codex process, unaccounted for. Between its turns a session has none.
func (s *server) codexCLIs(root string) []cliEntry {
	out, own, bin := []cliEntry{}, map[int]bool{}, defaultCodexBin
	if s.lanes != nil {
		s.lanes.mu.Lock()
		for _, t := range s.lanes.cx {
			out = append(out, cliEntry{Lane: t.key, Known: true, PID: t.pid, SessionID: laneID(t.key), Status: cliStatusBusy})
			own[t.pid] = true
		}
		s.lanes.mu.Unlock()
		if s.lanes.cxCfg != nil && s.lanes.cxCfg.bin != "" {
			bin = s.lanes.cxCfg.bin
		}
	}
	return append(out, strayCLIs(root, bin, own)...)
}

// strayCLIs is every live process of program bin that is not in own (root is /proc).
func strayCLIs(root, bin string, own map[int]bool) []cliEntry {
	var out []cliEntry
	ents, _ := os.ReadDir(root)
	for _, d := range ents {
		pid, err := strconv.Atoi(d.Name())
		if err != nil || pid <= 1 || own[pid] {
			continue
		}
		stat, err := os.ReadFile(filepath.Join(root, d.Name(), "stat"))
		if err != nil {
			continue
		}
		st, ok := procstat.Parse(stat)
		if !ok || st.State == "Z" {
			continue
		}
		argv0 := ""
		if cmd, err := os.ReadFile(filepath.Join(root, d.Name(), "cmdline")); err == nil {
			argv0, _, _ = strings.Cut(string(cmd), "\x00")
		}
		if isCLIProcess(argv0, st.Comm, bin) {
			out = append(out, cliEntry{PID: pid, Status: cliStatusUnaccounted, Unaccounted: true})
		}
	}
	return out
}
