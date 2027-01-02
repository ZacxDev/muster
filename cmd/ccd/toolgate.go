package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/ZacxDev/muster/internal/podagent"
)

// A TURN IS NOT TYPED INTO A CLI THAT DOES NOT HAVE muster's TOOLS YET.
//
// 🔴 THE CLI FIXES A TURN'S TOOLS WHEN THE PROMPT IS SUBMITTED, AND IN A
// TERMINAL IT WAITS FOR NO MCP SERVER. A CLI reaches its prompt (SessionStart)
// before its MCP servers have connected, so a message typed at once ran with
// none of muster's tools, and a chief told its owner that its tools were
// missing. Measured on the pinned CLI (2.1.296, in the image, against a
// stand-in MCP server and model):
//
//   - with the server answering at once, or after 1, 4 or 10 seconds, the first
//     request of a new session named none of its tools;
//   - `alwaysLoad: true` on the server changes nothing here: the CLI's documented
//     startup wait (MCP_CONNECT_TIMEOUT_MS, MCP_CONNECTION_NONBLOCKING) is for
//     non-interactive sessions, and in the pane the first request still had none;
//   - holding the UserPromptSubmit hook until the server had connected changes
//     nothing either: the tools are fixed before the hooks run;
//   - the server having ANSWERED tools/list is not enough: a prompt submitted
//     80ms later still had none, 150ms later it had them — and on a CPU shared
//     four ways, 400ms was too soon and 800ms was enough. Hence toolSettle.
//
// So each CLI start gets a random name (envCLIStart), which its MCP requests to
// muster carry (headerCCStart: an environment reference in the config `ccd seed`
// writes, resolved by the CLI), and ccd asks muster whether THAT start has been
// answered its tools (GET /mcp/ready). A restarted CLI has a new name, so the
// connection of the process before it never answers for it.
//
// The wait is bounded (toolWait). Past it the turn is refused as not_ready:
// NOTHING WAS TYPED. A person is offered Retry; muster sends an agent's first
// message, a job, a plugin's message and an owner's answer again by itself, and
// any other sender gets the refusal. And when muster answers and only the CLI's
// connection is missing, the CLI is restarted: one that gave up on a server
// does not try it again by itself.
//
// A CLI whose user turned muster's server off (/mcp disable) never connects:
// its turns are typed without it, as they were (toolsDisabled).
//
// ⚠ A muster that predates the route (404) cannot say: the turn is typed as
// before.

const (
	// envCLIStart names the CLI start, in the CLI's own environment.
	envCLIStart = "CCD_CLI_START"
	// headerCCStart carries it on the CLI's MCP requests to muster: muster's
	// agents.HeaderCCStart (TestTheLaneHeadersAreMustersHeaders).
	headerCCStart = "X-Muster-CC-Start"
	// cliStartRef is the header's value in the MCP config: the CLI expands it.
	// Empty in a `claude` ccd did not start.
	cliStartRef = "${" + envCLIStart + ":-}"

	// toolSettle is how long after muster answered tools/list the CLI is taken
	// to have the tools (measured above).
	toolSettle = time.Second
	// toolWait bounds a turn's wait: the CLI gives a server 30s to connect.
	toolWait = 30 * time.Second
	// toolPollWait is one question's long poll at muster.
	toolPollWait = 20 * time.Second
	// toolRetry is the pause after a question muster did not answer.
	toolRetry = 500 * time.Millisecond
)

// toolGate is what one supervised CLI knows about its muster tools.
type toolGate struct {
	// store is the muster the tools are of.
	store musterStore
	// ask asks muster about a start, waiting there for up to toolPollWait.
	ask           func(ctx context.Context, start string) toolAnswer
	settle, bound time.Duration
	retry         time.Duration
	now           func() time.Time
	// onHold, when set, is told each time a turn is about to be held (tests).
	onHold func()

	mu    sync.Mutex
	start string
	stop  context.CancelFunc // ends the current start's watch
	// ready: the tools are the CLI's from readyAt on.
	ready   bool
	readyAt time.Time
	// unlisted: muster's last answer was that this start has not asked for its
	// tools (rather than no answer at all).
	unlisted bool
	changed  chan struct{} // closed, and replaced, when ready becomes true or the start changes
}

// toolAnswer is muster's answer about one CLI start.
type toolAnswer struct {
	Listed bool
	Age    time.Duration // since it was answered its tools
	// Unknown: this muster has no such route.
	Unknown bool
	Err     error
}

func newToolGate(base, token string) *toolGate {
	return &toolGate{store: musterStore{base, token}, ask: askMusterTools(base, token), settle: toolSettle, bound: toolWait, retry: toolRetry,
		now: time.Now, changed: make(chan struct{})}
}

func askMusterTools(base, token string) func(context.Context, string) toolAnswer {
	// Its own client: the long poll outlasts podagent's timeout.
	client := &http.Client{Timeout: toolPollWait + 10*time.Second, CheckRedirect: podagent.NoRedirects.CheckRedirect,
		Transport: podagent.NoRedirects.Transport}
	return func(ctx context.Context, start string) toolAnswer {
		status, raw, err := podagent.MusterCall(ctx, client, http.MethodGet, base, token,
			fmt.Sprintf("/mcp/ready?start=%s&wait=%d", start, int(toolPollWait/time.Second)), nil, nil)
		switch {
		case err != nil:
			return toolAnswer{Err: err}
		// 405: a muster whose /mcp takes POST alone.
		case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
			return toolAnswer{Unknown: true}
		case status != http.StatusOK:
			return toolAnswer{Err: fmt.Errorf("muster answered %d", status)}
		}
		var v struct {
			Listed *bool `json:"listed"`
			AgeMS  int64 `json:"age_ms"`
		}
		if err := json.Unmarshal(raw, &v); err != nil || v.Listed == nil {
			return toolAnswer{Err: fmt.Errorf("muster's answer names no `listed`")}
		}
		return toolAnswer{Listed: *v.Listed, Age: time.Duration(v.AgeMS) * time.Millisecond}
	}
}

// begin names a new CLI start and watches for its tools until ctx ends, the
// next begin, or end. What the previous start had is forgotten.
func (g *toolGate) begin(ctx context.Context) (start string, err error) {
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", fmt.Errorf("name the CLI start: %w", err)
	}
	start = hex.EncodeToString(rnd[:])
	wctx, cancel := context.WithCancel(ctx)
	g.mu.Lock()
	if g.stop != nil {
		g.stop()
	}
	g.start, g.stop, g.ready, g.unlisted = start, cancel, false, false
	g.wakeLocked()
	g.mu.Unlock()
	go g.watch(wctx, start)
	return start, nil
}

// end stops the watch: no CLI is supervised any more.
func (g *toolGate) end() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stop != nil {
		g.stop()
		g.stop = nil
	}
}

func (g *toolGate) wakeLocked() {
	close(g.changed)
	g.changed = make(chan struct{})
}

func (g *toolGate) watch(ctx context.Context, start string) {
	for ctx.Err() == nil {
		a := g.ask(ctx, start)
		if ctx.Err() != nil {
			return
		}
		g.mu.Lock()
		if g.start != start {
			g.mu.Unlock()
			return
		}
		if a.Listed || a.Unknown {
			g.ready, g.readyAt = true, g.now()
			if a.Listed {
				g.readyAt = g.readyAt.Add(max(g.settle-a.Age, 0))
			}
			g.wakeLocked()
			g.mu.Unlock()
			if a.Unknown {
				log.Printf("ccd: this muster cannot say when a CLI has its tools (no GET /mcp/ready): turns are not held for them")
			}
			return
		}
		g.unlisted = a.Err == nil
		g.mu.Unlock()
		if a.Err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(g.retry):
			}
		}
	}
}

// wait blocks until the running CLI has muster's tools. ok is false when the
// bound passed (restart: muster is there and the CLI has not asked it for its
// tools, so a new CLI process is what would) or ctx ended.
func (g *toolGate) wait(ctx context.Context) (ok, restart bool) {
	deadline := time.NewTimer(g.bound)
	defer deadline.Stop()
	for {
		g.mu.Lock()
		ready, left, changed := g.ready, g.readyAt.Sub(g.now()), g.changed
		g.mu.Unlock()
		if ready && left <= 0 {
			return true, false
		}
		if g.onHold != nil {
			g.onHold()
		}
		settled := make(<-chan time.Time)
		if ready {
			t := time.NewTimer(left)
			defer t.Stop()
			settled = t.C
		}
		select {
		case <-settled:
		case <-changed:
		case <-deadline.C:
			g.mu.Lock()
			defer g.mu.Unlock()
			return false, !g.ready && g.unlisted
		case <-ctx.Done():
			return false, false
		}
	}
}

// isReady reports whether the running start has its tools, settled or not.
func (g *toolGate) isReady() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ready
}

// toolsDisabled reports whether muster's MCP server is turned off in the CLI's
// own state for workspace: `/mcp disable` lists it under
// projects[<cwd>].disabledMcpServers in .claude.json, and a CLI started there
// then never contacts it, a lane with an MCP config of its own included
// (measured on the pinned CLI). A state that cannot be read says no.
func toolsDisabled(configDir, workspace string) bool {
	st, err := readJSONObject(filepath.Join(configDir, ".claude.json"), nil)
	if err != nil {
		return false
	}
	projects, _ := st["projects"].(map[string]any)
	p, _ := projects[workspace].(map[string]any)
	off, _ := p["disabledMcpServers"].([]any)
	return slices.Contains(off, any(mcpServerName))
}

// waitTools holds a turn until the CLI has muster's tools; nil when it does,
// or when ccd holds none for them (no muster MCP server, a tool-less check).
func (s *server) waitTools(ctx context.Context) *failure {
	if s.sup == nil || s.sup.tools == nil {
		return nil
	}
	if !s.sup.tools.isReady() && toolsDisabled(s.sup.configDir, s.sup.workspace) {
		return nil
	}
	ok, restart := s.sup.tools.wait(ctx)
	switch {
	case ok:
		return nil
	case ctx.Err() != nil:
		return &failure{Status: http.StatusGatewayTimeout, Type: failTurnTimeout,
			Message: "caller went away while the session connected to its muster tools; nothing was typed"}
	}
	why := "muster could not be asked about it"
	if restart {
		why = s.restartForTools(ctx)
	}
	log.Printf("ccd: a turn was refused: its CLI has no muster tools after %s; %s", s.sup.tools.bound, why)
	return &failure{Status: http.StatusServiceUnavailable, Type: failNotReady, Code: podagent.CodeToolsNotConnected,
		Message: fmt.Sprintf("the session had not connected to its muster tools within %s, so nothing was typed; %s", s.sup.tools.bound, why)}
}

// terminateCLI asks a CLI's process to exit; its supervisor starts it again,
// resuming its conversation.
var terminateCLI = func(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

// restartForTools restarts a CLI that never connected to muster, and says what
// it did. Never one somebody is using: mid-turn, or with text in its input.
func (s *server) restartForTools(ctx context.Context) string {
	s.mu.Lock()
	busy := s.busy
	s.mu.Unlock()
	pane, ok := s.inputPane()
	if busy || !ok || s.cliPID == nil || s.inputDraft(ctx, pane) != nil {
		return "its CLI was left running (it is in use, or already restarting)"
	}
	pid, err := s.cliPID(ctx)
	if err == nil && pid <= 1 {
		err = fmt.Errorf("pid %d", pid)
	}
	if err == nil {
		err = terminateCLI(pid)
	}
	if err != nil {
		return "its CLI could not be restarted: " + err.Error()
	}
	return "its CLI is being restarted, to connect again"
}
