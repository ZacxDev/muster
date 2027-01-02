// Package mirrorhost is the HOST half of mirrored sessions: what `muster-mirror`
// runs on an operator's own machine. It lists the machine's tmux sessions,
// dials OUT to muster (the server half is internal/mirror), registers them, and
// serves the terminal attaches muster asks for over that one connection.
//
// 🔴 IT OPENS NO LISTENER. Everything arrives on the connection this process
// dialled, authenticated by this host's own mirror token — the only muster
// credential it ever holds.
package mirrorhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/attemptcode"
	"github.com/ZacxDev/muster/internal/loopback"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/noredirect"
)

// Backend is where sessions come from: the host's tmux (Tmux), or a test's fake.
type Backend interface {
	// List is the current session names.
	List(ctx context.Context) ([]string, error)
	// Attach starts a client on session at the given size (0 = backend default).
	Attach(ctx context.Context, session string, readOnly bool, cols, rows uint16) (Terminal, error)
}

// Terminal is one attached client: Read is its screen, Write its keyboard.
// Close ends the client and never the session.
type Terminal interface {
	io.ReadWriteCloser
	Resize(cols, rows uint16) error
}

// Config is one muster-mirror's configuration.
type Config struct {
	// URL is muster's base URL (https://muster.example.com, or a path prefix).
	URL string
	// Token is this host's mirror token (mirror.TokenPrefix…).
	Token string
	// AttemptCode is this PROCESS's attempt code (attemptcode.New),
	// sent on every connect as attemptcode.Header: when a team host's
	// connection is held for a manager, the manager confirms THIS machine by
	// typing it (mirror/teamhold.go). Printed in the log when held. "" sends
	// none (an older muster-mirror's behaviour): such a held connection
	// cannot be confirmed (ErrHeldNoCode).
	AttemptCode string
	// Host is this host's name; it must be the host the token was minted for.
	Host    string
	Backend Backend
	// Refresh is how often the session list is re-read (default 5s); a change is
	// sent at once.
	Refresh time.Duration
	// ViewPoll is how often an open rendered view's transcript is checked for
	// new lines (default 300ms): what "live while a turn runs" costs — one stat
	// per open view per tick.
	ViewPoll time.Duration
	// Interactive lets muster open INTERACTIVE terminals on this host. It is OFF
	// by default (muster-mirror's -interactive flag): a host that did not opt in
	// is read-only — it advertises so in its hello, so muster offers no
	// Interactive switch and refuses a rw attach, and this side refuses one too.
	//
	// 🔴 INTERACTIVE IS A SHELL ON THIS HOST. An interactive tmux client can
	// switch to any session on the server or open a new window, so whoever can
	// use muster's Interactive switch for this host can run commands here as the
	// user muster-mirror runs as. Turn it on only where that is intended.
	Interactive bool
	// OpenCodeSend lets muster SEND a message to an opencode session on this
	// host through the opencode server's API (muster-mirror's -opencode-send),
	// with Interactive and an opencode token: only to a pane started by
	// `muster-mirror opencode` (docs/design/opencode-first-class.md). Off by
	// default. 🔴 It lets muster prompt an agent here: whatever that agent may
	// run, a message from muster can ask it to.
	OpenCodeSend bool
	// CodexSend lets muster SEND a message to a Codex conversation on this host
	// through Codex's own queue command (muster-mirror's -codex-send), with
	// Interactive: only to a window whose conversation the host verified
	// (docs/design/codex-first-class.md). Off by default. 🔴 It lets muster prompt
	// an agent here: whatever that agent may run, a message from muster can ask
	// it to.
	CodexSend bool
	// Codenames is session name → codename (LoadCodenames). A listed session
	// with one is shown in muster as "<codename>:<active window index>"
	// (BuildLabels); nil labels nothing, and then no window index is read.
	Codenames map[string]string
	// AllowHTTP permits a plain http:// URL to ANOTHER machine — FOR TESTS
	// ONLY. Without it only https is accepted, and plain http to this
	// machine's loopback interface (localhost, 127.0.0.0/8, [::1]), which never
	// leaves it: the token travels in the Authorization header of every connect.
	AllowHTTP bool
	// NoPromptIndex makes this host behave as one that predates the prompt
	// index (mirror.Msg.PromptIndex): a fresh view gets its backfill and no
	// index, and no event names its prompt's place (Event.Line). FOR THE BROWSER SUITE'S OLDER-HOST CASE ONLY (internal/cmd/host's
	// e2emirror build); no flag sets it.
	NoPromptIndex bool
	Logger        *log.Logger
	// ScrollIdle is how long a pane this host put in copy-mode for a scroll
	// stays there with no further scroll before it is cancelled (default
	// DefaultScrollIdle). A test shortens it.
	ScrollIdle time.Duration
	// Catalog reads the composer menu's catalog (catalog.go); nil = the real
	// locations.
	Catalog *CatalogScanner
	// NoCatalog makes this host behave as one that predates the catalog
	// (mirror.Msg.CatalogReport): it advertises none and answers no request.
	// FOR THE BROWSER SUITE'S OLDER-HOST CASE ONLY (internal/cmd/host's
	// e2emirror build); no flag sets it.
	NoCatalog bool
	// Cairn answers the chief's arc reads (cairnarc.go); nil is off
	// (MUSTER_MIRROR_CAIRN unset): every read answers cairn-disabled.
	Cairn *CairnReader
	// NoSubagents makes this host behave as one that predates the subagent
	// cards (mirror.Msg.SubagentReport): no summaries on a view's stream, none
	// advertised, no tail request answered. FOR THE OLDER-HOST TESTS ONLY
	// (internal/cmd/host's e2emirror build); no flag sets it.
	NoSubagents bool
	// NoWork makes this host behave as one that predates the live work counts
	// and identity colours (mirror/work.go): it sends no work and no colors
	// message. FOR THE OLDER-HOST TESTS ONLY (internal/cmd/host's e2emirror
	// build); no flag sets it.
	NoWork bool
	// Previews reports, per tmux window id, what the host's preview side
	// offers and has open now (mirror/previews.go): internal/cmd/host's
	// -preview hands in its previewhost.Host's summary. nil — no -preview, or
	// previews not (yet) on — sends no previews message, so muster draws no
	// Preview button. Called on every refresh; it must not block.
	Previews func() map[string]mirror.WindowPreviews
	// FakeSpawn, when set, REPLACES the agent spawn (agentspawn.go) with a
	// fixture's: this host advertises FakeSpawnRuntimes and answers each
	// agent-spawn with what FakeSpawn returns. FOR THE BROWSER SUITE ONLY
	// (internal/cmd/host's e2emirror build); no flag sets it, and a shipped
	// build leaves it nil (TestTheShippedBuildSpawnsForReal).
	FakeSpawn         func(ctx context.Context, dispatch int64, req mirror.AgentSpawnReq) (mirror.AgentSpawned, error)
	FakeSpawnRuntimes []string
	// AgentCloseGrace replaces mirror.AgentCloseGrace (tests).
	AgentCloseGrace time.Duration
	// SpawnReadyEvery replaces spawnReadyEvery (tests).
	SpawnReadyEvery time.Duration
	// ResumeSpawn lets muster ask this host to RESUME an ended
	// session in a new tmux window (muster-mirror's -resume-spawn,
	// MUSTER_MIRROR_RESUME_SPAWN; resume.go): with -interactive, the host
	// advertises Msg.ResumeSpawn, and Msg.ResumeRuntimes for the other runtimes it
	// can. OFF by default: it starts a process here.
	ResumeSpawn bool
	// ResumeSession is the tmux session resumed windows start in (""
	// = DefaultResumeSession); ResumeClaude the Claude Code binary they run
	// ("" = DefaultResumeClaude, found on the tmux server's PATH).
	ResumeSession string
	ResumeClaude  string
	// ResumeLocator is where a resume finds transcripts (its Home) and live
	// Claude Code processes (its Proc); the zero value is ~/.claude and /proc.
	ResumeLocator ClaudeLocator
	// CodexHome is where a resume finds Codex's session files; "" is this process's
	// CODEX_HOME, else ~/.codex.
	CodexHome string
	// AgentSpawn is -agent-spawn and its sibling flags (agentspawn.go): the
	// chief starts agents on this host. OFF by default.
	AgentSpawn AgentSpawnConfig
	// Jobs are this host's scheduled jobs (hostjobs.go): -jobs-file, read by
	// LoadJobs at start. muster triggers them by name; this host runs only
	// these. JobsError is why the file could not be read ("" for none): it is
	// reported to muster in place of the list.
	Jobs      []JobSpec
	JobsError string
	// JobExec replaces the real command runner (runJobCommand). FOR TESTS
	// ONLY; no flag sets it.
	JobExec JobExec
	// Version is this muster-mirror's build, sent in the hello
	// (Msg.MirrorVersion) for muster's error log. "" sends none.
	Version string
	// ClaudeVersion reads this host's Claude Code version (ClaudeVersionReader),
	// sent in the hello and with each error report. nil: none (tests).
	ClaudeVersion func() string
	// jobResultSending is called as a run's result is handed to
	// sendJobResult, before it is sent or kept. FOR TESTS ONLY (it sees the
	// host's job state at that instant); nil everywhere else.
	jobResultSending func(c *Client, r mirror.JobResult)
}

// ErrUnauthorized: muster refused the token (unknown, revoked, or not a mirror
// token). Run keeps retrying at the slowest backoff, so a token re-issued under
// the same id is picked up, but every attempt is logged.
var ErrUnauthorized = errors.New("muster refused this mirror token (unknown or revoked)")

// ErrBrowserPort: the URL is muster's public browser port, which refuses every
// mirror host whatever its token. Nothing a retry can change, so Run waits
// browserPortBackoff between attempts instead of the token backoff.
var ErrBrowserPort = errors.New("this URL is muster's public browser port; mirror hosts must use the main port over a private network")

// browserPortBackoff is how long Run waits after ErrBrowserPort.
const browserPortBackoff = 15 * time.Minute

// BrowserListenerRefusedField is the JSON key muster's browser listener sets
// to true on its refusal. The server owns the spelling (api.BrowserListenerRefusedField);
// this package does not import internal/api, so a test pins the two together.
const BrowserListenerRefusedField = "browser_listener_refused"

// IsBrowserListenerRefusal reports whether body is muster's browser-listener
// refusal (a JSON object whose BrowserListenerRefusedField is true).
func IsBrowserListenerRefusal(body []byte) bool {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return false
	}
	v, _ := m[BrowserListenerRefusedField].(bool)
	return v
}

// ConnectURL is the WebSocket URL for base: http→ws, https→wss, plus
// mirror.ConnectPath under any path prefix base carries.
func ConnectURL(base string, allowHTTP bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return "", fmt.Errorf("muster-mirror: bad muster URL %q: %w", base, err)
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		// Plain http to this machine's loopback interface never leaves it, so
		// the token is not in cleartext on any network (internal/loopback).
		// Anything else stays refused without -allow-http.
		if !allowHTTP && !loopback.Host(u.Host) {
			return "", fmt.Errorf("muster-mirror: %q is plain http to another machine, which would send the mirror token in cleartext; use https (plain http is accepted to this machine only — localhost, 127.0.0.1, [::1] — and -allow-http exists for tests)", base)
		}
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("muster-mirror: muster URL %q must be https:// (or http:// with -allow-http)", base)
	}
	if u.Host == "" {
		return "", fmt.Errorf("muster-mirror: muster URL %q has no host", base)
	}
	u.Path = strings.TrimRight(u.Path, "/") + mirror.ConnectPath
	u.RawQuery, u.Fragment = "", ""
	return u.String(), nil
}

// Client runs one host's connection to muster.
type Client struct {
	cfg Config
	url string
	log *log.Logger
	// catalog outlives each connection, so its cache does too.
	catalog *CatalogScanner
	// limits is the usage limits its accounts are under (limits.go).
	limits limitBook
	// codexSending is the Codex conversations a send is under way to.
	codexSending codexSending
	// codexHooks is the connections of Codex's hook being served (codex_hook.go).
	codexHooks sync.WaitGroup
	// cairn answers arc reads (cfg.Cairn, or an off reader).
	cairn *CairnReader
	// arcs is the arcs this host last read for its windows (cairnpush.go);
	// it outlives each connection.
	arcs *arcCache
	// repos names each window's repository (repo.go); its per-cwd cache
	// outlives each connection too.
	repos *repoNamer
	// work holds each Claude session's transcript ledger (work.go); it
	// outlives each connection too.
	work   *workCounter
	workMu sync.Mutex

	// tunnel and tunnelTr are the one HTTP client and transport every connect
	// dials with (wire.go); wire is the current connect's byte counter.
	tunnel   *http.Client
	tunnelTr *http.Transport
	wire     atomic.Pointer[wireCounter]

	// resumes is this host's own record of the sessions it resumed
	// (resume.go): it outlives each connection.
	resumes resumeLimits
	// spawner is this host's agent-spawn state (agentspawn.go): it outlives
	// each connection.
	spawner agentSpawner
	// spawnMCP is this mirror's own MCP endpoint once it is up (SetSpawnMCP,
	// agentspawn_mcp.go): every claude it spawns is started with it. nil:
	// spawned claude gets the user's own MCP configuration.
	spawnMCP atomic.Pointer[spawnMCPEndpoint]
	// jobs is this host's scheduled-job state (hostjobs.go): it outlives each
	// connection.
	jobs jobRunner

	// onConnected runs each time a connection is registered (OnConnected).
	onConnected atomic.Pointer[func()]

	// cur is the live connection (nil between connections): what RefreshNow
	// asks for an immediate listing.
	curMu sync.Mutex
	cur   *hostSide
	// spawned are the answers of spawns muster may not have (answerSpawn).
	spawnedMu sync.Mutex
	spawned   []mirror.Msg

	// errs is this host's error reports waiting to be sent (errreport.go):
	// they outlive each connection.
	errs hostErrors
	// welcomed: the current connect got muster's welcome (Run reads and
	// resets it: a tunnel that ended after it was lost, not refused).
	welcomed atomic.Bool

	// heldLogged: the attempt code was already printed (logHeld).
	heldLogged atomic.Bool
	// watchLogged is what the sessions watch already logged (sessionwatch.go):
	// it outlives each connection, so a line is printed once per process.
	watchLogged sync.Map
	// tmuxPath is the tmux server's global PATH as last read (tmuxServerPath):
	// what a read that timed out falls back to. It outlives each connection.
	tmuxPath atomic.Pointer[string]
	// tmuxPathTimeout bounds ONE read of it (0: tmuxPathAttemptTimeout); a
	// test shortens it.
	tmuxPathTimeout time.Duration
}

// beforeRefreshHook, when set (tests), runs on a connection after its hello
// and welcome and before its refresh goroutine starts: the window in which a
// change signal finds no one receiving.
var beforeRefreshHook func(*hostSide)

// RefreshNow re-reads this host's windows and, if they changed, sends them to
// muster NOW rather than at the next Refresh — returning once that is done
// (or ctx ends). The MCP endpoint calls it before forwarding a tool call, so
// muster hears of a Claude session that started since the last refresh
// before the call arrives. The read and send run in the connection's own
// refresh goroutine, the only one that sends listings.
func (c *Client) RefreshNow(ctx context.Context) error {
	c.curMu.Lock()
	h := c.cur
	c.curMu.Unlock()
	if h == nil {
		return errors.New("muster-mirror: not connected to muster")
	}
	done := make(chan struct{})
	select {
	case h.kick <- done:
	case <-h.ctx.Done():
		return errors.New("muster-mirror: the connection to muster ended")
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-done:
		return nil
	case <-h.ctx.Done():
		return errors.New("muster-mirror: the connection to muster ended")
	case <-ctx.Done():
		return ctx.Err()
	}
}

// New validates cfg and builds a client.
func New(cfg Config) (*Client, error) {
	if cfg.Logger == nil {
		cfg.Logger = log.Default()
	}
	if cfg.Refresh <= 0 {
		cfg.Refresh = 5 * time.Second
	}
	if cfg.ViewPoll <= 0 {
		cfg.ViewPoll = 300 * time.Millisecond
	}
	if cfg.Backend == nil {
		return nil, errors.New("muster-mirror: no backend")
	}
	if err := mirror.ValidHost(cfg.Host); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(cfg.Token, mirror.TokenPrefix) {
		return nil, fmt.Errorf("muster-mirror: the token does not start with %q, so it is not a mirror token; mint one with `muster-server mirror token create %s`", mirror.TokenPrefix, cfg.Host)
	}
	u, err := ConnectURL(cfg.URL, cfg.AllowHTTP)
	if err != nil {
		return nil, err
	}
	if s, ok := capabilityOf[CodexSourcer](cfg.Backend); ok && s.CodexSource() != nil {
		s.CodexSource().setSends(cfg.Interactive && cfg.CodexSend)
	}
	cat := cfg.Catalog
	if cat == nil {
		cat = &CatalogScanner{}
	}
	// -agent-spawn's git, resolved ONCE to an absolute path: a spawn never
	// looks it up again, and with none the host offers nothing ("git not
	// found", agentSpawnUnavailable).
	if cfg.AgentSpawn.Git == "" {
		if g, err := exec.LookPath("git"); err == nil {
			if abs, err := filepath.Abs(g); err == nil {
				cfg.AgentSpawn.Git = abs
			}
		}
	}
	cr := cfg.Cairn
	if cr == nil {
		cr = &CairnReader{}
	}
	c := &Client{cfg: cfg, url: u, log: cfg.Logger, catalog: cat, cairn: cr, arcs: &arcCache{}, repos: &repoNamer{}}
	c.tunnelTr = tunnelTransport(&c.wire)
	// 🔴 NO REDIRECTS: the token rides every connect's Authorization header,
	// which net/http would re-send to a Location on this hostname or a
	// subdomain (internal/noredirect).
	c.tunnel = noredirect.Client(&http.Client{Transport: c.tunnelTr})
	return c, nil
}

// OnConnected sets f to run each time muster accepts a connection (after its
// welcome): muster-mirror's MCP endpoint re-reads the tool lists then
// (MCPProxy.KickTools), as a reconnect is when a muster upgrade arrives. f
// must not block.
func (c *Client) OnConnected(f func()) {
	c.onConnected.Store(&f)
}

// Run connects, and reconnects with jittered exponential backoff (1s → 60s),
// until ctx ends. A connection that stayed up for a minute resets the backoff.
func (c *Client) Run(ctx context.Context) error {
	if c.cfg.AgentSpawn.Enabled {
		// Run returns only once the sweep has stopped: a sweep still running
		// (and logging) after Run returned outlived the daemon that started
		// it — a git call mid-removal at shutdown, and a race on the logger's
		// writer in a caller that reads it after Run (measured under -race).
		swept := make(chan struct{})
		go func() {
			defer close(swept)
			c.sweepLoop(ctx)
		}()
		defer func() { <-swept }()
	}
	backoff := time.Second
	for {
		start := time.Now()
		c.welcomed.Store(false)
		err := c.RunOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// The error log's chokepoint (errreport.go): kept, and sent once a
		// connection's welcome says muster takes it.
		c.reportTunnel(err, c.welcomed.Load())
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		if errors.Is(err, ErrUnauthorized) {
			backoff = time.Minute
		}
		wait := backoff/2 + rand.N(backoff/2+1)
		if errors.Is(err, ErrBrowserPort) {
			wait = browserPortBackoff
		}
		c.log.Printf("muster-mirror: disconnected (%v); reconnecting in %s", err, wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

// RunOnce makes one connection and serves it until it ends.
//
// It speaks the newest tunnel version (mirror.ProtocolVersion) and, when a v1
// muster refuses that with its version error, reconnects AT ONCE as v1: the
// sessions and terminals work as before, with no rendered view, instead of
// the host staying offline until muster is upgraded. The next connection tries
// the newest version again, so an upgraded muster is picked up.
func (c *Client) RunOnce(ctx context.Context) error {
	err := c.runOnce(ctx, mirror.ProtocolVersion)
	var vr *versionRefusal
	if errors.As(err, &vr) && ctx.Err() == nil {
		c.log.Printf("muster-mirror: muster speaks tunnel v1 (%s); reconnecting as v1, without the rendered view", vr.msg)
		return c.runOnce(ctx, 1)
	}
	return err
}

// logHeld says, when muster holds this connection for a team manager, what
// the manager needs: the code this machine shows (Config.AttemptCode).
//
// 🔴 THE CODE IS PRINTED ONCE PER PROCESS (#688 round 1, Y2): it is the
// bearer of a manager's confirm, and this log is read by whoever reads the
// user's journal (or wherever it is shipped). Later holds say only that
// `muster doctor` shows it (from its 0600 file).
func (c *Client) logHeld() {
	if c.cfg.AttemptCode == "" {
		return
	}
	if c.heldLogged.Swap(true) {
		c.log.Printf("muster-mirror: still held: team host %s is connected from another machine; `muster doctor` shows this machine's code", c.cfg.Host)
		return
	}
	c.log.Printf("muster-mirror: held: team host %s is already connected from another machine; give this code to a team manager: %s", c.cfg.Host, c.cfg.AttemptCode)
}

// versionRefusal is a v1 muster refusing this host's newer tunnel version.
type versionRefusal struct{ msg string }

func (v *versionRefusal) Error() string { return "muster refused the registration: " + v.msg }

func (c *Client) runOnce(ctx context.Context, version int) error {
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+c.cfg.Token)
	if c.cfg.AttemptCode != "" {
		hdr.Set(attemptcode.Header, c.cfg.AttemptCode)
	}
	dctx, dcancel := context.WithTimeout(ctx, 20*time.Second)
	// This connect's wire counter: what the transport's next dial counts into.
	wire := &wireCounter{}
	c.wire.Store(wire)
	ws, resp, err := websocket.Dial(dctx, c.url, &websocket.DialOptions{HTTPHeader: hdr, HTTPClient: c.tunnel})
	dcancel()
	if err != nil {
		// A refused upgrade (401, 404, …) can leave its connection idle in
		// the pool, counting into this connect's counter: never reused.
		c.tunnelTr.CloseIdleConnections()
		if resp != nil && resp.StatusCode == http.StatusForbidden && resp.Body != nil {
			// coder/websocket keeps the first 1024 bytes of a refused body.
			if b, _ := io.ReadAll(resp.Body); IsBrowserListenerRefusal(b) {
				return fmt.Errorf("%w (HTTP 403 from %s)", ErrBrowserPort, c.url)
			}
		}
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return fmt.Errorf("%w (HTTP %d)", ErrUnauthorized, resp.StatusCode)
		}
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return fmt.Errorf("muster answered 404 for %s: the mirror plugin is off there (MUSTER_MIRROR unset)", c.url)
		}
		return fmt.Errorf("dial %s: %w", c.url, err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(mirror.MaxFrame)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn := &hostSide{c: c, ws: ws, ctx: ctx, version: version, wire: wire, streams: map[uint32]*hostStream{},
		listed: map[string]bool{}, listedWindows: map[windowKey]bool{}, watches: map[uint32]context.CancelFunc{},
		kick: make(chan chan struct{}), want: make(chan struct{}, 1)}
	// An opencode ask raised or settled sends the listing at once, so muster
	// notifies (and withdraws) without waiting for the next refresh — through
	// nudge, which holds the signal until the refresh goroutine takes it.
	if src, ok := conn.openCodeSource(); ok {
		changes, stop := src.Changes()
		defer stop()
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-changes:
					conn.nudge()
				}
			}
		}()
	}
	if sb, ok := ScrollOf(c.cfg.Backend); ok {
		conn.scroller = newScroller(sb, c.cfg.ScrollIdle, c.log)
	}
	defer conn.closeAll()
	// A Claude Code session's status move (its sessions file rewritten)
	// sends the listing at once, not at the next Refresh — through nudge,
	// like an opencode ask. Started before the first read, which names the
	// directories to watch (read: sessWatch.want).
	if conn.watchesSessions() {
		conn.sessWatch = newSessionsWatch(conn.nudge, c.log.Printf, &c.watchLogged)
		defer conn.sessWatch.start(ctx)()
	}
	if s, ok := capabilityOf[CodexSourcer](c.cfg.Backend); ok && s.CodexSource() != nil {
		conn.codexWatch = newCodexWatch(s.CodexSource(), conn.nudge)
		defer conn.codexWatch.start(ctx)()
	}

	first, ok := conn.read()
	if !ok {
		// A failed read registers nothing; the refresh loop tries again.
		first = listing{sessions: []string{}}
	}
	conn.setListed(first)
	hello := first.msg(mirror.TypeHello)
	hello.Version, hello.Host, hello.Interactive, hello.PanePaste = version, c.cfg.Host, c.cfg.Interactive, conn.panePaste()
	hello.PaneScroll = conn.paneScroll()
	hello.AskAnswer = conn.askAnswer()
	hello.AskCancel = conn.askCancel(hello.AskAnswer)
	hello.StatusReport = reportsStatus(c.cfg.Backend)
	hello.CatalogReport = version >= 2 && !c.cfg.NoCatalog
	// Advertised whether or not the read is on: off, it answers
	// cairn-disabled, which says more than an older host's silence.
	hello.CairnReport = version >= 2
	// The search (cairnsearch.go): its own capability, advertised the same way.
	hello.CairnSearchReport = version >= 2
	hello.SubagentReport = conn.subagentReport()
	hello.OpenCodeAnswer = conn.openCodeAnswer()
	// The same gate: the whole form is sent to a muster that can answer it.
	hello.OpenCodeForms = conn.openCodeAnswer()
	hello.OpenCodeSend = conn.openCodeSend()
	hello.CodexSend = conn.codexSend()
	hello.CodexAnswer = conn.codexAnswer()
	hello.ResumeSpawn = conn.resumeSpawn()
	hello.ResumeRuntimes = conn.resumeRuntimes()
	hello.AgentSpawn = conn.agentSpawnRuntimes()
	// Claude Code's mode only (ClaudeSkipsPermissions: off as root): the one
	// runtime whose wording muster varies by it (Msg.AgentSpawnSkipPermissions).
	hello.AgentSpawnSkipPermissions = len(hello.AgentSpawn) > 0 && c.cfg.AgentSpawn.ClaudeSkipsPermissions()
	// The clone list and the clone hint (clones.go): every host that spawns.
	hello.AgentSpawnClones = len(hello.AgentSpawn) > 0
	hello.AgentClose = conn.agentCloseOn()
	// The spawn readiness (spawnready.go): re-read every minute after this
	// and sent again when it changes.
	hello.SpawnReady = conn.spawnReadiness()
	// The versions muster's error log records beside this host's errors.
	hello.MirrorVersion, hello.ClaudeVersion = mirror.CleanVersion(c.cfg.Version), c.claudeVersion()
	conn.logSpawnReady(hello.SpawnReady)
	if err := conn.send(hello); err != nil {
		return err
	}
	wctx, wcancel := context.WithTimeout(ctx, 15*time.Second)
	typ, data, err := ws.Read(wctx)
	wcancel()
	if err != nil {
		return fmt.Errorf("no welcome: %w", err)
	}
	var welcome mirror.Msg
	if typ != websocket.MessageText || json.Unmarshal(data, &welcome) != nil || welcome.Type != mirror.TypeWelcome {
		return errors.New("muster's first message was not a welcome")
	}
	if welcome.Error != "" {
		if version > 1 && strings.HasPrefix(welcome.Error, mirror.V1RefusalPrefix) {
			return &versionRefusal{msg: welcome.Error}
		}
		if welcome.Error == mirror.ErrHeldForManager.Error() {
			c.logHeld()
		}
		return fmt.Errorf("muster refused the registration: %s", welcome.Error)
	}
	c.welcomed.Store(true)
	// muster takes this host's error reports (errreport.go): sent once the
	// connection is published, below.
	conn.errorReport = version >= 2 && welcome.ErrorReport
	conn.codexAsks = welcome.CodexAsks
	if first.windows != nil {
		c.log.Printf("muster-mirror: connected to %s as host %s with %d window(s) in %d session(s)", c.url, c.cfg.Host, len(first.windows), len(first.sessions))
	} else {
		c.log.Printf("muster-mirror: connected to %s as host %s with %d session(s)", c.url, c.cfg.Host, len(first.sessions))
	}
	if f := c.onConnected.Load(); f != nil {
		(*f)()
	}

	// The first listing's repo names, work counts and colours, after the hello
	// that listed its windows.
	if len(first.repos) > 0 || len(first.githubRepos) > 0 {
		if err := conn.sendRepos(first.repos, first.githubRepos); err != nil {
			return err
		}
	}
	if len(first.work) > 0 {
		if err := conn.send(mirror.Msg{Type: mirror.TypeWork, Work: first.work}); err != nil {
			return err
		}
	}
	if len(first.colors) > 0 {
		if err := conn.send(mirror.Msg{Type: mirror.TypeColors, Colors: first.colors}); err != nil {
			return err
		}
	}
	if len(first.outcomes) > 0 {
		if err := conn.send(mirror.Msg{Type: mirror.TypeOutcomes, Outcomes: first.outcomes}); err != nil {
			return err
		}
	}
	if len(first.previews) > 0 {
		if err := conn.send(mirror.Msg{Type: mirror.TypePreviews, Previews: first.previews}); err != nil {
			return err
		}
	}
	// The declared jobs (hostjobs.go), every connection, an empty list too:
	// how muster learns this host runs jobs at all, and which.
	if version >= 2 {
		if err := conn.sendJobs(); err != nil {
			return err
		}
	}
	if beforeRefreshHook != nil {
		beforeRefreshHook(conn)
	}
	// The arc push (cairnpush.go): only with the reader on, on a per-window
	// v2 connection. Its channel is set BEFORE the refresh goroutine starts.
	if version >= 2 && c.cairn.On && first.windows != nil {
		conn.arcWindows = make(chan []mirror.Window, 1)
		go conn.pushArcs(first.windows)
	}
	go conn.refresh(first)
	go conn.keepalive(cancel)
	go conn.watchSpawnReady(hello.SpawnReady, slices.Contains(hello.AgentSpawn, mirror.SpawnRuntimeClaude), cancel, conn.send)
	c.curMu.Lock()
	c.cur = conn
	c.curMu.Unlock()
	// What went wrong before this connection (its own failed connects among
	// it), now that muster can hear it.
	go conn.flushErrors()
	go conn.resendSpawned()
	defer func() {
		c.curMu.Lock()
		if c.cur == conn {
			c.cur = nil
		}
		c.curMu.Unlock()
	}()
	// A job result that ended between the jobs message's flush and this
	// publication was kept for a connection: send it now (hostjobs.go).
	if version >= 2 {
		if err := conn.flushJobResults(); err != nil {
			return err
		}
	}
	// A frame muster sent that this loop cannot use is logged once per reason
	// on muster-mirror's output (mirror.FrameDrops) — never skipped silently.
	drops := mirror.NewFrameDrops("muster ("+c.url+")", c.log.Printf, nil)
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			return err
		}
		switch typ {
		case websocket.MessageBinary:
			id, p, err := mirror.DecodeData(data)
			if err != nil {
				drops.Drop(mirror.DropShortData, len(data), "")
				continue
			}
			conn.input(id, p)
		case websocket.MessageText:
			var m mirror.Msg
			if json.Unmarshal(data, &m) != nil {
				drops.Drop(mirror.DropNotJSON, len(data), "")
				continue
			}
			switch m.Type {
			case mirror.TypeOpen:
				conn.open(m)
			case mirror.TypeResize:
				if st := conn.get(m.ID); st != nil {
					_ = st.term.Resize(m.Cols, m.Rows)
				}
			case mirror.TypeClose:
				if st := conn.get(m.ID); st != nil {
					_ = st.term.Close()
				}
				conn.unwatch(m.ID)
			case mirror.TypeWatch:
				if conn.version >= 2 {
					conn.watch(m)
				}
			case mirror.TypePaste:
				if conn.version >= 2 {
					go traced(m, conn.paste)
				}
			case mirror.TypeScroll:
				if conn.version >= 2 {
					go traced(m, conn.scroll)
				}
			case mirror.TypeAnswer:
				if conn.version >= 2 {
					go traced(m, conn.answer)
				}
			case mirror.TypeCancelAsk:
				if conn.version >= 2 {
					go traced(m, conn.cancelAsk)
				}
			case mirror.TypeCatalog:
				if conn.version >= 2 && !c.cfg.NoCatalog {
					go traced(m, conn.catalog)
				}
			case mirror.TypeCairnArc:
				if conn.version >= 2 {
					go traced(m, conn.cairnArc)
				}
			case mirror.TypeCairnSearch:
				if conn.version >= 2 {
					go traced(m, conn.cairnSearch)
				}
			case mirror.TypeOpenCodeForm:
				if conn.version >= 2 {
					go traced(m, conn.askForm)
				}
			case mirror.TypeSubagentTail:
				if conn.subagentReport() {
					go traced(m, conn.subagentTail)
				}
			case mirror.TypeSpawnResume:
				if conn.version >= 2 {
					go traced(m, conn.spawnResume)
				}
			case mirror.TypeAgentSpawn:
				if conn.version >= 2 {
					go traced(m, conn.agentSpawn)
				}
			case mirror.TypeAgentClose:
				if conn.version >= 2 {
					go traced(m, conn.agentClose)
				}
			case mirror.TypeAgentClones:
				if conn.version >= 2 {
					go traced(m, conn.agentClones)
				}
			case mirror.TypeJobRun:
				// The RAW frame, not m: the host's checks refuse a field
				// a decoded Msg would have silently dropped (hostjobs.go).
				if conn.version >= 2 {
					conn.jobRun(data)
				}
			default:
				drops.Drop(mirror.DropUnknownType, len(data), m.Type)
			}
		}
	}
}

// list is the backend's sessions, valid names only; a failed read is logged and
// registers none (a transient tmux failure must not take the connection down).
func (c *Client) list(ctx context.Context) []string {
	l, err := c.cfg.Backend.List(ctx)
	if err != nil {
		c.log.Printf("muster-mirror: list sessions: %v", err)
		return []string{}
	}
	out := make([]string, 0, len(l))
	for _, s := range l {
		if mirror.ValidSession(s) == nil {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

type hostSide struct {
	c   *Client
	ws  *websocket.Conn
	ctx context.Context
	// version is the tunnel version this connection speaks.
	version int
	// errorReport: muster's welcome said it takes this host's error reports
	// (errreport.go). Set before the connection is published; read only.
	errorReport bool
	// codexAsks: muster's welcome said it can answer a Codex approval
	// (codex_hook.go). Set before the connection is published; read only.
	codexAsks bool
	// wire counts what the connection wrote to its socket (wire.go): read
	// only for a traced open's first batch.
	wire *wireCounter

	mu      sync.Mutex
	streams map[uint32]*hostStream
	// listed is the session list this host last SENT. An open for any other
	// name is refused: muster can only attach what this host chose to show.
	listed map[string]bool
	// listedWindows is the same allowlist for a per-window host: the (session,
	// window id) pairs it last sent. A request naming a window not in it is
	// refused.
	listedWindows map[windowKey]bool
	// watches are the open transcript streams (rendered views), by stream id.
	watches map[uint32]context.CancelFunc
	// labelErr is the last window-index read error logged ("" = none), so a
	// failing read is logged when it starts failing, not every Refresh. Only
	// the hello and then the one refresh goroutine touch it, in that order.
	labelErr string
	// activityErr is labelErr for the activity read.
	activityErr string
	// windowsErr is labelErr for a per-window host's one read.
	windowsErr string
	// scroller is this connection's copy-mode scrolls; nil when the backend
	// cannot scroll.
	scroller *scroller
	// pending reads what each waiting window waits on (pending.go).
	pending pendingReader
	// lastMsg reads each Claude window's last message time (lastmsg.go).
	lastMsg lastMessageReader
	// turnEnd reads how each idle Claude window's latest turn ended (turnend.go).
	turnEnd turnEndReader
	// kick asks the refresh goroutine for a read-and-send now
	// (Client.RefreshNow); it closes the channel it receives when done.
	kick chan chan struct{}
	// arcWindows hands the arc pusher each new window list (cairnpush.go);
	// nil when the pusher does not run.
	arcWindows chan []mirror.Window
	// want is the ONE-SLOT "a listing is owed" flag nudge sets (hostSide.nudge):
	// held until the refresh goroutine takes it, or the connection ends.
	want chan struct{}
	// nudged counts nudge calls (tests observe a signal was raised).
	nudged atomic.Int64
	// sessWatch watches Claude Code's sessions directories and nudges when a
	// sessions file changes (sessionwatch.go); nil for a backend that runs
	// no Claude Code.
	sessWatch *sessionsWatch
	// codexWatch follows the Codex windows' session files (codex_watch.go); nil
	// without a CodexSource.
	codexWatch *codexWatch
	// opens is each stream's open until its first reply (trace.go), by
	// stream id: *openTrace.
	opens sync.Map
	// resolving is each watch's shared window read until its first reply
	// (openresolve.go), by stream id: *openResolve.
	resolving sync.Map
}

// windowKey addresses one window: its session and its tmux window id.
type windowKey struct{ session, window string }

// listing is one read of the host: what it registers.
//
// A PER-WINDOW host (the backend is a WindowLister) fills windows from ONE
// backend read and DERIVES the per-session fields from it (mirror.SessionsOf)
// — sent beside the windows for a muster that predates them. A per-session
// host fills only the per-session fields, each from its own read, as before.
type listing struct {
	sessions []string
	claude   []string
	labels   map[string]string
	activity map[string]int64
	// windows is nil for a per-session host.
	windows []mirror.Window
	// repos is each window's repo name by window id (repo.go): NOT part
	// of the hello or sessions message, and not compared by equal — it travels
	// on a repos message of its own (sendRepos), the window list having no room
	// for it (mirror/repos.go).
	repos map[string]string
	// githubRepos is each window's GitHub <owner>/<name> by window id
	// (originGitHubRepoIn), on the SAME repos message as repos.
	githubRepos map[string]string
	// work and colors are each window's live work counts and identity colour
	// by window id (work.go), on messages of their own exactly like repos
	// (mirror/work.go).
	work   map[string]mirror.WindowWork
	colors map[string]string
	// outcomes is each idle opencode dispatch window's final reply by window
	// id (opencode_outcome.go), on a message of its own like work
	// (mirror/outcomes.go).
	outcomes map[string]mirror.WindowOutcome
	// previews is each window's live preview counts by window id
	// (Config.Previews), on a message of its own like work
	// (mirror/previews.go).
	previews map[string]mirror.WindowPreviews
	// hostLimit is the usage limit across all the host's Claude windows
	// (turnend.go's hostLimitOf); nil for none. It rides the hello and
	// sessions messages beside the windows.
	hostLimit *mirror.HostLimit
	// agentLimits are the other runtimes' (limits.go).
	agentLimits []mirror.AgentLimit
	// tmuxServer is the tmux server identity the listing came from
	// (mirror.Msg.TmuxServer), "" when the backend does not say. It rides the
	// hello and sessions messages beside the windows.
	tmuxServer string
}

func (l listing) equal(o listing) bool {
	return slices.Equal(l.sessions, o.sessions) && slices.Equal(l.claude, o.claude) &&
		maps.Equal(l.labels, o.labels) && maps.Equal(l.activity, o.activity) &&
		(l.windows == nil) == (o.windows == nil) && slices.EqualFunc(l.windows, o.windows, mirror.Window.Equal) &&
		hostLimitEqual(l.hostLimit, o.hostLimit) && slices.Equal(l.agentLimits, o.agentLimits) && l.tmuxServer == o.tmuxServer
}

// msg is the listing as a hello or sessions message.
func (l listing) msg(typ string) mirror.Msg {
	return mirror.Msg{Type: typ, Sessions: l.sessions, Claude: l.claude, Labels: l.labels, Activity: l.activity, Windows: l.windows,
		HostLimit: l.hostLimit, AgentLimits: l.agentLimits, TmuxServer: l.tmuxServer}
}

func hostLimitEqual(a, b *mirror.HostLimit) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// read is the host's listing now. ok is false when a per-window read failed:
// the caller keeps what it last sent rather than registering an empty host
// (which would end every open terminal for a tmux hiccup).
func (h *hostSide) read() (listing, bool) {
	wl, ok := WindowListerOf(h.c.cfg.Backend)
	if !ok {
		if h.sessWatch != nil {
			h.sessWatch.want(claudeConfigDirs(h.defaultClaudeConfigDir(), nil))
		}
		sessions := h.c.list(h.ctx)
		l := listing{sessions: sessions, claude: h.resolveClaude(sessions), labels: h.labels(sessions), activity: h.activity(sessions)}
		if r, ok := capabilityOf[TmuxServerReporter](h.c.cfg.Backend); ok {
			l.tmuxServer = mirror.CleanTmuxServer(r.TmuxServer(h.ctx))
		}
		return l, true
	}
	raw, err := wl.Windows(h.ctx)
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if msg != h.windowsErr {
		if msg != "" {
			h.c.log.Printf("muster-mirror: list windows (keeping the last list): %v", err)
		}
		h.windowsErr = msg
	}
	if err != nil {
		return listing{}, false
	}
	if h.sessWatch != nil {
		h.sessWatch.want(claudeConfigDirs(h.defaultClaudeConfigDir(), raw))
	}
	if h.codexWatch != nil {
		h.codexWatch.want(raw)
	}
	h.pending.attachPending(raw)
	h.lastMsg.attach(raw)
	h.turnEnd.attach(raw)
	if src, ok := h.openCodeSource(); ok {
		src.attachTurnErrors(raw) // opencode_turnerror.go
	}
	limits := h.c.limits.attach(raw, time.Now())
	h.c.markStarted(raw)
	hostLimit := hostLimitOf(raw)
	liftOwnLimits(raw)
	windows := WireWindows(raw, h.c.cfg.Codenames, h.version >= 2, time.Now())
	l := listing{windows: windows, tmuxServer: tmuxServerOf(raw)}
	if h.version >= 2 {
		l.hostLimit, l.agentLimits = hostLimit, limits
	}
	if h.sendsRepos() {
		l.repos = mirror.NormalizeRepos(h.c.repoNamer().windowRepos(raw), windows)
		l.githubRepos = mirror.NormalizeGitHubRepos(h.c.repoNamer().windowGitHubRepos(raw), windows)
		if !h.c.cfg.NoWork {
			l.work = mirror.NormalizeWork(h.c.workCounter().windowWork(raw), windows)
			l.colors = mirror.NormalizeColors(windowColors(raw), windows)
		}
		if h.c.cfg.Previews != nil {
			l.previews = mirror.NormalizePreviews(h.c.cfg.Previews(), windows)
		}
	}
	outcomes := map[string]mirror.WindowOutcome{}
	if src, ok := h.openCodeSource(); ok {
		maps.Copy(outcomes, src.dispatchOutcomes(raw))
	}
	if s, ok := capabilityOf[CodexSourcer](h.c.cfg.Backend); ok && s.CodexSource() != nil {
		maps.Copy(outcomes, s.CodexSource().codexOutcomes(raw))
	}
	l.outcomes = mirror.NormalizeOutcomes(outcomes, windows)
	l.sessions, l.claude, l.labels, l.activity = mirror.SessionsOf(windows)
	// What a muster that predates Windows keeps is at most MaxSessions sessions,
	// so no more than that is sent it.
	if len(l.sessions) > mirror.MaxSessions {
		l.sessions = l.sessions[:mirror.MaxSessions]
		l.claude = slices.DeleteFunc(l.claude, func(s string) bool { return !slices.Contains(l.sessions, s) })
		l.labels = mirror.NormalizeLabels(l.labels, l.sessions)
		maps.DeleteFunc(l.activity, func(s string, _ int64) bool { return !slices.Contains(l.sessions, s) })
	}
	return l, true
}

// activity is what this host sends as sessions' last-active times
// (SessionActivity): already floored to mirror.ActivityBucket, so it is equal
// between two reads unless a session crossed into a newer bucket.
func (h *hostSide) activity(sessions []string) map[string]int64 {
	activity, err := SessionActivity(h.ctx, h.c.cfg.Backend, sessions, time.Now())
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if msg != h.activityErr {
		if msg != "" {
			h.c.log.Printf("muster-mirror: read session activity (muster keeps the name order): %v", err)
		}
		h.activityErr = msg
	}
	return activity
}

// labels is sessions' display labels (SessionLabels over Config.Codenames).
func (h *hostSide) labels(sessions []string) map[string]string {
	labels, err := SessionLabels(h.ctx, h.c.cfg.Backend, h.c.cfg.Codenames, sessions)
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if msg != h.labelErr {
		if msg != "" {
			h.c.log.Printf("muster-mirror: read active windows for labels (labelling by codename alone): %v", err)
		}
		h.labelErr = msg
	}
	return labels
}

func (h *hostSide) setListed(l listing) {
	m := make(map[string]bool, len(l.sessions))
	for _, s := range l.sessions {
		m[s] = true
	}
	w := make(map[windowKey]bool, len(l.windows))
	for _, win := range l.windows {
		w[windowKey{win.Session, win.ID}] = true
		// Every session a window belongs to is listed, also one beyond the
		// MaxSessions an older muster is sent.
		m[win.Session] = true
	}
	h.mu.Lock()
	h.listed, h.listedWindows = m, w
	h.mu.Unlock()
}

func (h *hostSide) isListed(session string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listed[session]
}

// isListedWindow reports whether (session, window) is in this host's latest
// list.
func (h *hostSide) isListedWindow(session, window string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listedWindows[windowKey{session, window}]
}

// allowed is the allowlist check every request passes: the session — and, when
// the request names one, the window — must be in this host's latest list.
func (h *hostSide) allowed(m mirror.Msg) error {
	if err := mirror.ValidSession(m.Session); err != nil {
		return err
	}
	if !h.isListed(m.Session) {
		return fmt.Errorf("session %q is not in this host's latest list", m.Session)
	}
	if m.Window == "" {
		return nil
	}
	if err := mirror.ValidWindowID(m.Window); err != nil {
		return err
	}
	if !h.isListedWindow(m.Session, m.Window) {
		return fmt.Errorf("window %s of session %q is not in this host's latest list", m.Window, m.Session)
	}
	return nil
}

type hostStream struct {
	term     Terminal
	readOnly bool
	// session and window are what the stream is attached to; window is "" for
	// an attach to the session's own active window.
	session, window string
}

func (h *hostSide) send(m mirror.Msg) error {
	_, _, err := h.sendSized(m)
	return err
}

// sendSized is send, and what the message cost: its encoded size, and the
// bytes the connection wrote to its socket while it was written (framed,
// TLS records and all — and anything another goroutine wrote in that moment, so an
// upper bound; 0 for a connection that does not count, a test's).
func (h *hostSide) sendSized(m mirror.Msg) (encoded int, wire int64, err error) {
	b, err := json.Marshal(m)
	if err == nil && len(b) > mirror.MaxFrame && len(m.Windows) > 0 {
		h.c.log.Printf("muster-mirror: the window list is %d bytes, more than one message holds (%d): sent shortened", len(b), mirror.MaxFrame)
		b, err = json.Marshal(mirror.FitWindows(m))
	}
	if err != nil {
		return 0, 0, err
	}
	wctx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
	defer cancel()
	var before int64
	if h.wire != nil {
		before = h.wire.written.Load()
	}
	err = h.ws.Write(wctx, websocket.MessageText, b)
	if h.wire != nil {
		wire = h.wire.written.Load() - before
	}
	return len(b), wire, err
}

func (h *hostSide) get(id uint32) *hostStream {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.streams[id]
}

// input types p into stream id — unless the stream is read-only.
//
// 🔴 A READ-ONLY STREAM DROPS INPUT HERE, WHATEVER muster SENT. muster sends none
// for one, and tmux was started with -r; this is the layer that does not depend
// on muster being right.
func (h *hostSide) input(id uint32, p []byte) {
	st := h.get(id)
	if st == nil || st.readOnly {
		return
	}
	_, _ = st.term.Write(p)
}

func (h *hostSide) open(m mirror.Msg) {
	readOnly := m.ReadOnly
	// The attach, traced from here to its first output (trace.go).
	o := h.beginOpen(m, "host.attach")
	fail := func(err error) {
		h.endOpen(o, m.ID, err)
		h.c.log.Printf("muster-mirror: open %q: %v", m.Session, err)
		_ = h.send(mirror.Msg{Type: mirror.TypeClosed, ID: m.ID, Error: err.Error()})
	}
	// 🔴 ONLY A SESSION — AND A WINDOW — THIS HOST LISTED. tmux would attach any
	// session on the server; muster may OPEN only what this host last reported.
	// ⚠ This bounds read-only viewing. It is NOT a boundary for an interactive
	// client, which can switch sessions or open a shell once attached (see
	// Interactive).
	if err := h.allowed(m); err != nil {
		fail(err)
		return
	}
	// 🔴 INTERACTIVE ONLY IF THIS HOST OPTED IN (-interactive), whatever muster
	// asks — muster refuses this too, and this layer does not depend on it.
	if !readOnly && !h.c.cfg.Interactive {
		fail(errors.New("this host is read-only (muster-mirror was not started with -interactive)"))
		return
	}
	if h.get(m.ID) != nil {
		fail(fmt.Errorf("stream %d is already open", m.ID))
		return
	}
	// 🔴 A REQUEST THAT NAMES A WINDOW IS SHOWN THROUGH A VIEWER SESSION OF ITS
	// OWN (WindowAttacher), never through the operator's session — which is what
	// keeps the operator's current window where it is. One that names only the
	// session (a muster from before windows were addressable) attaches the
	// session itself, as it always did: its active window, moving nothing.
	var term Terminal
	var err error
	if m.Window != "" {
		wa, ok := WindowAttacherOf(h.c.cfg.Backend)
		if !ok {
			fail(errors.New("this host cannot attach to a single window"))
			return
		}
		term, err = wa.AttachWindow(h.ctx, m.Session, m.Window, readOnly, m.Cols, m.Rows)
	} else {
		term, err = h.c.cfg.Backend.Attach(h.ctx, m.Session, readOnly, m.Cols, m.Rows)
	}
	if err != nil {
		fail(err)
		return
	}
	o.mark("tmux_attach")
	st := &hostStream{term: term, readOnly: readOnly, session: m.Session, window: m.Window}
	h.mu.Lock()
	h.streams[m.ID] = st
	h.mu.Unlock()
	mode := "interactive"
	if readOnly {
		mode = "read-only"
	}
	h.c.log.Printf("muster-mirror: attached %q%s (%s, stream %d)", m.Session, windowSuffix(m.Window), mode, m.ID)
	go func() {
		defer func() {
			// An attach that never produced output ends its open here.
			h.endOpen(o, m.ID, nil)
			_ = term.Close()
			h.mu.Lock()
			delete(h.streams, m.ID)
			h.mu.Unlock()
			h.c.log.Printf("muster-mirror: detached %q%s (stream %d)", m.Session, windowSuffix(m.Window), m.ID)
		}()
		buf := make([]byte, 32*1024)
		for {
			n, err := term.Read(buf)
			if n > 0 {
				// The first output ends the open (its timing is not framed: a
				// terminal's bytes travel raw).
				h.reply(m.ID)
				wctx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
				werr := h.ws.Write(wctx, websocket.MessageBinary, mirror.EncodeData(m.ID, buf[:n]))
				cancel()
				if werr != nil {
					return
				}
			}
			if err != nil {
				msg := ""
				if !errors.Is(err, io.EOF) {
					msg = err.Error()
				}
				_ = h.send(mirror.Msg{Type: mirror.TypeClosed, ID: m.ID, Error: msg})
				return
			}
		}
	}()
}

// windowSuffix is " window @n" for a log line, "" for a session-level request.
func windowSuffix(window string) string {
	if window == "" {
		return ""
	}
	return " window " + window
}

// closeGone ends every terminal whose WINDOW this host no longer lists.
//
// 🔴 A VIEWER SESSION KEEPS THE WINDOW IT LINKS ALIVE. When the operator ends
// the window's session while a viewer is attached, tmux keeps the window — it
// is still linked into the viewer's session — on nobody's list, running on.
// Ending the viewer's client removes its session and lets tmux finish what the
// operator asked for.
func (h *hostSide) closeGone() {
	h.mu.Lock()
	var gone []Terminal
	for _, st := range h.streams {
		if st.window != "" && !h.listedWindows[windowKey{st.session, st.window}] {
			gone = append(gone, st.term)
		}
	}
	h.mu.Unlock()
	for _, t := range gone {
		_ = t.Close()
	}
}

func (h *hostSide) closeAll() {
	h.mu.Lock()
	all := make([]Terminal, 0, len(h.streams))
	for _, st := range h.streams {
		all = append(all, st.term)
	}
	h.mu.Unlock()
	for _, t := range all {
		_ = t.Close()
	}
	if h.scroller != nil {
		h.scroller.closeAll()
	}
}

// refresh re-reads the session list (and, on v2, which sessions run Claude Code,
// each session's label, and each session's activity) every Refresh and sends it
// when any of them changed.
//
// 🔴 A LABEL CHANGE ALONE IS A CHANGE. A label carries the session's ACTIVE
// window, which moves while the session set stays the same; comparing only the
// sessions would leave muster showing "mango:1" after the operator moved to
// window 3.
//
// 🔴 ACTIVITY IS COMPARED FLOORED (mirror.ActivityBucket), SO IT IS NOT A
// RE-SEND EVERY REFRESH. A busy pane's raw time differs on every read; what is
// compared here changes only when a session enters a newer bucket. Sessions
// that stay busy all cross a bucket boundary on the same refresh and share ONE
// message per bucket, however many they are; a session that wakes up in the
// middle of a bucket adds one more. Those messages are what keep this host's
// times comparable with another host's; muster nudges its open views at once
// if the ORDER came out different, and otherwise — the cards' "active … ago"
// moved — at most once per bucket per owner (mirror.Hub).
//
// 🔴 ON A PER-WINDOW HOST THE WHOLE REFRESH IS ONE BACKEND READ (hostSide.read):
// one tmux invocation however many windows there are, where the per-session
// refresh makes one per kind of fact.
func (h *hostSide) refresh(last listing) {
	t := time.NewTicker(h.c.cfg.Refresh)
	defer t.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-t.C:
			if !h.refreshOnce(&last) {
				return
			}
		case done := <-h.kick:
			ok := h.refreshOnce(&last)
			close(done)
			if !ok {
				return
			}
		case <-h.want:
			if !h.refreshOnce(&last) {
				return
			}
		}
	}
}

// refreshOnce reads the listing and sends it when it changed — and then its
// repo names when THEY changed (sendRepos); false when a send failed (the
// connection is gone).
func (h *hostSide) refreshOnce(last *listing) bool {
	now, ok := h.read()
	if !ok {
		return true
	}
	if !now.equal(*last) {
		// The allowlist moves BEFORE muster hears of a new session, so an open
		// for it is never refused for being unlisted; a session that ended
		// is unattachable from this instant.
		h.setListed(now)
		h.closeGone()
		if err := h.send(now.msg(mirror.TypeSessions)); err != nil {
			return false
		}
	}
	// AFTER the window list, so muster already lists every window it names.
	if !maps.Equal(now.repos, last.repos) || !maps.Equal(now.githubRepos, last.githubRepos) {
		if err := h.sendRepos(now.repos, now.githubRepos); err != nil {
			return false
		}
	}
	if !maps.Equal(now.work, last.work) {
		if err := h.send(mirror.Msg{Type: mirror.TypeWork, Work: now.work}); err != nil {
			return false
		}
	}
	if !maps.Equal(now.colors, last.colors) {
		if err := h.send(mirror.Msg{Type: mirror.TypeColors, Colors: now.colors}); err != nil {
			return false
		}
	}
	if !mirror.OutcomesEqual(now.outcomes, last.outcomes) {
		if err := h.send(mirror.Msg{Type: mirror.TypeOutcomes, Outcomes: now.outcomes}); err != nil {
			return false
		}
	}
	if !maps.Equal(now.previews, last.previews) {
		if err := h.send(mirror.Msg{Type: mirror.TypePreviews, Previews: now.previews}); err != nil {
			return false
		}
	}
	// A new listing to the arc pusher (cairnpush.go), which reads the windows
	// new in it; never blocks.
	if h.arcWindows != nil && now.windows != nil && !slices.EqualFunc(now.windows, last.windows, mirror.Window.Equal) {
		offerArcWindows(h.arcWindows, now.windows)
	}
	*last = now
	return true
}

// sendsRepos is whether this connection sends repos messages: a v2 PER-WINDOW
// host (the names are by window id).
func (h *hostSide) sendsRepos() bool {
	if h.version < 2 {
		return false
	}
	_, ok := WindowListerOf(h.c.cfg.Backend)
	return ok
}

// sendRepos sends the whole repo map (an empty one clears muster's).
func (h *hostSide) sendRepos(repos, githubRepos map[string]string) error {
	return h.send(mirror.Msg{Type: mirror.TypeRepos, Repos: repos, GitHubRepos: githubRepos})
}

// workCounter is the client's work ledgers (a zero Client — a test's — gets
// one).
func (c *Client) workCounter() *workCounter {
	c.workMu.Lock()
	defer c.workMu.Unlock()
	if c.work == nil {
		c.work = &workCounter{}
	}
	return c.work
}

// repoNamer is the client's repo namer (a zero Client — a test's — gets one).
func (c *Client) repoNamer() *repoNamer {
	if c.repos == nil {
		c.repos = &repoNamer{}
	}
	return c.repos
}

func (h *hostSide) keepalive(cancel context.CancelFunc) {
	t := time.NewTicker(25 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-t.C:
			pctx, pc := context.WithTimeout(h.ctx, 10*time.Second)
			err := h.ws.Ping(pctx)
			pc()
			if err != nil {
				cancel()
				return
			}
		}
	}
}

// nudge asks the refresh goroutine for a listing now, without waiting: an
// opencode ask, a resumed window or an idle status reaches muster at once
// rather than at the next Refresh. THE ONE "a listing is owed" signal every
// such caller uses.
//
// 🔴 IT IS NEVER DROPPED. It sets a one-slot flag (want) that the refresh
// goroutine takes; a nudge while one is already owed is the same listing.
// It used to be a non-blocking send on kick, dropped whenever the refresh
// goroutine was not receiving — which it is not until after the hello and
// welcome — so a change raised in that gap (after the hello's listing was
// read) reached muster only at the next Refresh: 5 s by default, never in a
// test whose Refresh is an hour (main's macOS CI failure, run 41724022997).
func (h *hostSide) nudge() {
	h.nudged.Add(1)
	select {
	case h.want <- struct{}{}:
	default: // already owed: the refresh that takes it reads everything since
	}
}

// tmuxServerOf is the one tmux server every window of raw reports
// (WindowInfo.TmuxServer); "" when any window says none or they disagree —
// a listing that straddles two servers names no window for good.
func tmuxServerOf(raw []WindowInfo) string {
	server := ""
	for i, w := range raw {
		if w.TmuxServer == "" || (i > 0 && w.TmuxServer != server) {
			return ""
		}
		server = w.TmuxServer
	}
	return server
}
