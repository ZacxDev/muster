package mirror

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// THE HOST SPAWN PROTOCOL (agent-spawn / agent-spawned): the wire and the
// server half. docs/design/chief-dispatch.md section 3; the host half is
// internal/mirrorhost/agentspawn.go.
//
// 🔴 IT COPIES spawn-resume (resume.go): a capability in the hello, a request
// and its answer on the connection's id space, and a host that decides what it
// starts. The request names a runtime, a repository, a base branch, the
// prompt and a display name; the HOST resolves the repository to its own
// clone, builds every argv word, and enforces its own allow-list, rate limit
// and audit log whatever the request says (5.5, a compromised server).
//
// NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS: an older muster ignores the
// hello field and never sends a request; an older host never advertises it, so
// muster never sends it one.

const (
	// TypeAgentSpawn (muster → host): start an agent (Msg.Spawn) for host
	// dispatch Msg.Dispatch. ID is the request id (the stream id space).
	TypeAgentSpawn = "agent-spawn"
	// TypeAgentSpawned (host → muster): its outcome, always naming
	// Msg.Dispatch: Msg.Spawned on success, Msg.Refusal and Msg.Error on a
	// refusal.
	TypeAgentSpawned = "agent-spawned"
)

// The runtimes a host can spawn (Msg.AgentSpawn): each is the runtime of the
// same name (RuntimeSpec.Spawns).
const (
	SpawnRuntimeClaude   = "claude"
	SpawnRuntimeOpenCode = "opencode"
	SpawnRuntimeCodex    = "codex"
)

// SpawnSpec is what differs between runtimes when a host starts an agent
// (RuntimeSpec.Spawns).
type SpawnSpec struct {
	// Needs reads, from a host's hello, what the host must offer beside the
	// runtime itself. nil: nothing.
	Needs func(hello Msg) bool
	// NeedsModel: whoever starts one names its model (AgentSpawnReq.Model).
	// false: it runs the model its own configuration says, and takes none.
	NeedsModel bool
	// ReadsReply: how its turn ended is read by its host from its final reply
	// (outcomes.go), since it may have no muster tool to say so with.
	ReadsReply bool
	// NamesSessionLate: it chooses its own session's id, which its host learns
	// only when the window shows it: a spawn's answer may name none yet, and the
	// listing then does.
	NamesSessionLate bool
	// Kinds are the kinds of spawn, beside an agent the chief starts
	// (SpawnKindAgent, every runtime's), a host starts as it: the chief, an
	// officer's instance, an update agent. 🔴 A kind is here only when its host
	// gives that one session muster's tools and, for the chief, no other
	// server's (agentspawn_mcp.go, agentspawn_codex.go).
	Kinds []string
}

// Starts reports whether a host starts a spawn of kind as this runtime.
func (s SpawnSpec) Starts(kind string) bool {
	return kind == SpawnKindAgent || slices.Contains(s.Kinds, kind)
}

// standingKinds is every kind of spawn muster starts for itself.
var standingKinds = []string{SpawnKindChief, SpawnKindOfficer, SpawnKindUpdate}

// StandingRuntimes is the name of every runtime a spawn of kind can run as,
// Claude Code first: what a person is offered.
func StandingRuntimes(kind string) []string {
	return SpawnRuntimes(func(s SpawnSpec) bool { return s.Starts(kind) })
}

// SpawnRuntimeOr is name, or Claude Code for "": what a record or a declaration
// from before the choice existed runs.
func SpawnRuntimeOr(name string) string {
	if name == "" {
		return SpawnRuntimeClaude
	}
	return name
}

// SpawnSessionKey is the session key of the conversation a spawn of runtime
// names (AgentSpawned.AgentSession): what muster records of it, what an MCP
// caller is named by and what a close names. "" for "" and for a runtime muster
// does not know.
func SpawnSessionKey(runtime, session string) string {
	r, ok := LookupRuntime(SpawnRuntimeOr(runtime))
	switch {
	case !ok || session == "":
		return ""
	case r.KeyPrefix == "":
		return session
	}
	return r.AgentKey(session)
}

// SpawnSpecOf is the SpawnSpec of the runtime named name, ok false for one no
// host starts.
func SpawnSpecOf(name string) (SpawnSpec, bool) {
	r, ok := LookupRuntime(name)
	if !ok || r.Spawns == nil {
		return SpawnSpec{}, false
	}
	return *r.Spawns, true
}

// SpawnRuntimes is the name of every runtime a host can start that keep takes
// (nil: every one), Claude Code first.
func SpawnRuntimes(keep func(SpawnSpec) bool) []string {
	var out []string
	for _, r := range runtimes {
		if r.Spawns != nil && (keep == nil || keep(*r.Spawns)) {
			out = append(out, r.Name)
		}
	}
	return out
}

// The refusal codes of an agent-spawned (Msg.Refusal), design 3.1. Each names
// the one thing the chief can do about it; Msg.Error is a fixed sentence.
const (
	SpawnUnavailable = "unavailable"
	SpawnNoRepo      = "no_repo"
	SpawnBadBase     = "bad_base"
	SpawnBadModel    = "bad_model"
	SpawnFailed      = "failed"
	// SpawnBadClone: the clone muster hinted (AgentSpawnReq.Clone) is not one
	// of the host's own clones of the repository under its spawn roots now.
	SpawnBadClone = "bad_clone"
	// SpawnNotListed is not a refusal: the window exists but has not been in a
	// listing on this connection yet. The row stays pending.
	SpawnNotListed = "not_listed"
)

// AgentSpawnSession is the tmux session every spawned agent's window opens in.
const AgentSpawnSession = "agents"

// DispatchOption is the tmux WINDOW option that names a spawned window's host
// dispatch (Window.Dispatch). A constant: nothing from outside the binary
// names another.
const DispatchOption = "@muster-dispatch"

// SpawnPrompt bounds.
const (
	// MaxSpawnPrompt is the prompt's limit in bytes (design 2.2: 8 KiB).
	MaxSpawnPrompt = 8 << 10
	// MaxSpawnName is the display name's limit before the host sanitises it.
	MaxSpawnName = 200
)

// SpawnPreface is how every prompt muster sends a spawned agent BEGINS.
//
// 🔴 IT IS LOAD-BEARING ON THE HOST, NOT DECORATION. Claude Code parses a
// positional word that equals a subcommand name (`update`, `mcp`, `doctor`) as
// that subcommand EVEN AFTER `--`: measured on 2.1.289, `claude --session-id
// <uuid> -- update` ran the updater (docs/design/chief-dispatch.md 7). So the
// host refuses any prompt that does not begin with this text, which is never a
// subcommand name and never begins with '-'.
const SpawnPreface = "muster: your owner's chief started you"

// OfficerSpawnPreface is how the first message of a host-spawned OFFICER
// instance begins (docs/design/officers-on-hosts.md): the same guard as
// SpawnPreface — never a subcommand name, never beginning with '-' — with
// words that do not tell an officer its owner's chief started it. A host
// older than this constant refuses such a spawn (failed: "the prompt does not
// begin with muster's preface"), so a host officer needs a current
// muster-mirror.
const OfficerSpawnPreface = "muster: your owner's officer runtime started you"

// ChiefSpawnPreface is how the first message of THE CHIEF ON A HOST begins
// (docs/design/three-components.md, "The chief on a host"): the same guard as
// SpawnPreface — never a subcommand name, never beginning with '-' — and no
// prefix of it or of the other two (SpawnKindOf tells the three apart). A host
// older than this constant refuses such a spawn (failed: "the prompt does not
// begin with muster's preface"), so the host chief needs a current
// muster-mirror.
const ChiefSpawnPreface = "muster: you are your owner's chief, started on this machine"

// UpdateSpawnPreface is how the first message of an UPDATE agent begins: the
// Claude Code window an admin starts from muster's "Update with an agent"
// (internal/api updates.go) to upgrade muster and check the result. The same
// guard as SpawnPreface — never a subcommand name, never beginning with '-' —
// and no prefix of it or of the other three. Its kind starts in a scratch
// directory (it names no repository); a host older than this constant
// refuses such a spawn, and muster offers only a host whose readiness says
// it starts one (SpawnReadiness.Update).
const UpdateSpawnPreface = "muster: an admin of this muster asked you to update it"

// The kinds of host spawn (SpawnKindOf).
const (
	// SpawnKindAgent: an agent the chief started (SpawnPreface).
	SpawnKindAgent = "agent"
	// SpawnKindOfficer: a host officer's instance (OfficerSpawnPreface).
	SpawnKindOfficer = "officer"
	// SpawnKindChief: the owner's chief itself (ChiefSpawnPreface).
	SpawnKindChief = "chief"
	// SpawnKindUpdate: an admin's update agent (UpdateSpawnPreface).
	SpawnKindUpdate = "update"
)

// SpawnKindEnv is the environment variable a host-spawned OFFICER instance's
// claude runs with, set to SpawnKindOfficer (internal/mirrorhost
// officerEnvPrefix). It is how anything on the host — a hook, the MCP config's
// MCPSpawnKindHeader — tells an officer's session from the owner's own: e.g.
// a turn-end hook that tells sessions to ask with AskUserQuestion skips one
// where it equals "officer". Unset for the chief and for agents the chief
// starts. 🔴 NEVER AN AUTHORITY: any process of the host's user can set it; it
// only picks wording.
const SpawnKindEnv = "MUSTER_SPAWN_KIND"

// MCPSpawnKindHeader carries SpawnKindEnv's value from a spawned claude (its
// --mcp-config expands it) through the host's MCP proxy to muster, which
// words its server instructions for an officer instance when it is
// SpawnKindOfficer (internal/api mirror_mcp.go). Like SpawnKindEnv it picks
// wording only, never a tool or a power.
const MCPSpawnKindHeader = "X-Muster-Spawn-Kind"

// SpawnKindOf is the kind of host spawn whose first message is prompt, and
// whether it is one at all: THE rule the host applies to every agent-spawn's
// prompt (a prompt with none of muster's prefaces is refused). The kind
// decides what the host allows: a scratch directory (an officer or the
// chief, never an agent the chief started) and whose rate ceiling counts it
// (an officer's against -agent-spawn-officer-rate, any other against
// -agent-spawn-rate).
func SpawnKindOf(prompt string) (string, bool) {
	switch {
	case strings.HasPrefix(prompt, ChiefSpawnPreface):
		return SpawnKindChief, true
	case strings.HasPrefix(prompt, UpdateSpawnPreface):
		return SpawnKindUpdate, true
	case strings.HasPrefix(prompt, OfficerSpawnPreface):
		return SpawnKindOfficer, true
	case strings.HasPrefix(prompt, SpawnPreface):
		return SpawnKindAgent, true
	}
	return "", false
}

// HasSpawnPreface reports whether prompt begins with one of muster's spawn
// prefaces (SpawnKindOf).
func HasSpawnPreface(prompt string) bool {
	_, ok := SpawnKindOf(prompt)
	return ok
}

// THE MODEL OF AN opencode SPAWN (design 2.2, 3.6): an OpenRouter model id,
// <vendor>/<model>, which travels on the wire as openrouter/<vendor>/<model>
// and reaches opencode as Model.Ref {providerID: "openrouter", id:
// "<vendor>/<model>"} (upstream's Model.Ref.parse splits at the FIRST '/').
// ONE rule for the server's check, the configured model list and the host's
// check of what it is sent.

// SpawnModelProvider is the opencode provider id a spawn's model is run under:
// measured on opencode v2.0.32+6ec5682, OpenRouter's models are listed under
// providerID "openrouter" (GET /api/model).
const SpawnModelProvider = "openrouter"

// MaxSpawnModel bounds an OpenRouter model id, in bytes.
const MaxSpawnModel = 128

// spawnModelRE is an OpenRouter model id's shape: <vendor>/<model>, one '/'.
var spawnModelRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._:-]*$`)

// ValidSpawnModel reports whether id is an OpenRouter model id muster takes
// for an opencode spawn: the shape above, at most MaxSpawnModel bytes.
func ValidSpawnModel(id string) bool { return len(id) <= MaxSpawnModel && spawnModelRE.MatchString(id) }

// SpawnModelWire is id as an agent-spawn carries it: openrouter/<id>.
func SpawnModelWire(id string) string { return SpawnModelProvider + "/" + id }

// ParseSpawnModel reads an agent-spawn's model as opencode's Model.Ref does —
// the provider before the FIRST '/', the id after it — and reports whether it
// is an OpenRouter model id muster takes: the provider is exactly
// SpawnModelProvider and the id passes ValidSpawnModel. So "a/b/c" is provider
// "a", id "b/c", and refused.
func ParseSpawnModel(wire string) (provider, id string, ok bool) {
	provider, id, found := strings.Cut(wire, "/")
	return provider, id, found && provider == SpawnModelProvider && ValidSpawnModel(id)
}

// AgentSpawnReq is an agent-spawn's request (Msg.Spawn).
type AgentSpawnReq struct {
	Runtime string `json:"runtime"`
	// Repo is <owner>/<repo>; the host resolves it to one of its own clones.
	Repo string `json:"repo"`
	// Base is the branch the worktree is cut from; "" = the remote's default.
	Base string `json:"base,omitempty"`
	// Prompt is the first message, already cleaned and wrapped by muster
	// (beginning with SpawnPreface).
	Prompt string `json:"prompt"`
	// Name is the short display label, used only for the window name after
	// the host sanitises it.
	Name string `json:"name,omitempty"`
	// Model is opencode's openrouter/<vendor>/<model>; refused on a runtime that
	// takes none (SpawnSpec.NeedsModel).
	Model string `json:"model,omitempty"`
	// Clone is muster's HINT of which of the host's clones of Repo to cut the
	// worktree from: the main working tree's path EXACTLY as the host itself
	// reported it in an agent-clones-list (clones.go). "" = the host's own
	// rule (its only clone). A host that advertised AgentSpawnClones uses it
	// only when it is one of the clones it enumerates now, and refuses
	// (SpawnBadClone) anything else; an older host ignores the field and keeps
	// refusing a repository with several clones (no_repo), never guessing.
	Clone string `json:"clone,omitempty"`
	// Scratch asks for an OFFICER instance, the CHIEF, or an UPDATE agent
	// (SpawnKindOf), with no repository: Repo is empty,
	// and the host starts it in a private scratch directory of its own
	// (SpawnReadiness.Scratch: every host with -agent-spawn) that it removes
	// once the window is gone. A host that does not offer scratch spawns
	// refuses it (an older one refuses the empty Repo: no_repo), never
	// guessing a repo.
	Scratch bool `json:"scratch,omitempty"`
	// ContentToken is the content-author token muster minted for THIS
	// dispatch (internal/plugins content_policy_host.go): sent only when the
	// dispatch is an officer's hand-off to a host its owner's content policy
	// trusts. A claude spawn delivers it into the launched session's
	// environment as ContentTokenEnv, through a 0600 file the wrapper reads
	// and deletes — never an argv word, never logged. "" for every other
	// spawn; an older host ignores the field (the session then has none).
	ContentToken string `json:"content_token,omitempty"`
	// FullContext asks, for an OFFICER instance only, that the host start
	// it with the user's whole context — every MCP server the user
	// configured, and the CLAUDE.md files — instead of the
	// lean officer context (internal/mirrorhost spawnArgv). muster sets it when
	// the officer's type grants host_full_context. Ignored for any other kind,
	// and by an older host (which starts every officer with the full context).
	FullContext bool `json:"full_context,omitempty"`
}

// ContentTokenEnv is the variable a spawned claude session finds its
// content-author token in (`muster agent content-set` reads it).
const ContentTokenEnv = "MUSTER_AGENT_TOKEN"

// AgentSpawned is a successful agent-spawned's window (Msg.Spawned).
type AgentSpawned struct {
	Session  string `json:"session"`
	Window   string `json:"window"`
	Pane     string `json:"pane,omitempty"`
	Worktree string `json:"worktree"`
	Branch   string `json:"branch"`
	// AgentSession is the agent's session; "" when the runtime names it later
	// (SpawnSpec.NamesSessionLate) and its window shows none yet.
	AgentSession string `json:"agentSession"`
	// Warning is a step that did not finish but did not refuse the spawn
	// ("submodules incomplete").
	Warning string `json:"warning,omitempty"`
}

var (
	// ErrSpawnUnsupported: the host did not advertise the runtime.
	ErrSpawnUnsupported = errors.New("mirror: this host's muster-mirror does not start that runtime (it needs -interactive and -agent-spawn)")
	// ErrSpawnUnconfirmed: the host did not answer in time. The request was
	// written, so the window may exist: a late reply still lands
	// (SetSpawnReplyNotify), and nothing may treat this as a failure.
	ErrSpawnUnconfirmed = errors.New("mirror: the host did not answer the spawn in time; it may still have started the agent")
)

// SpawnRefusedError is a host's refusal: Code is one of the Spawn* codes,
// Detail its fixed sentence.
type SpawnRefusedError struct{ Code, Detail string }

func (e *SpawnRefusedError) Error() string {
	return "mirror: the host refused the spawn (" + e.Code + "): " + e.Detail
}

// spawnTimeout is the server's wait for agent-spawned: the host's own deadline
// (120 s, from receipt) plus a 30 s margin for the frame to cross
// (docs/design/chief-dispatch.md 3.7, "Three deadlines").
const spawnTimeout = 150 * time.Second

// spawnWaitOverride, when set (tests), replaces spawnTimeout.
var spawnWaitOverride time.Duration

type spawnAnswer struct {
	w   AgentSpawned
	err error
}

// SpawnAgent asks owner's host to start an agent for host dispatch dispatch and
// waits for its answer. ErrSpawnUnconfirmed after the wait: the request WAS
// written. 🔴 ITS ONE CALLER is internal/api's toolAgentDispatch (a seam ledger
// pins that): no HTTP route or token reaches a host spawn.
func (h *Hub) SpawnAgent(ctx context.Context, owner int64, host string, dispatch int64, req AgentSpawnReq) (w AgentSpawned, err error) {
	ctx, done := hubOp(ctx, "agent-spawn")
	defer func() { done(err) }()
	if dispatch <= 0 {
		return AgentSpawned{}, errors.New("mirror: a spawn names its host dispatch")
	}
	h.mu.Lock()
	hc := h.hosts[hostKey{owner, host}]
	h.mu.Unlock()
	if hc == nil {
		return AgentSpawned{}, fmt.Errorf("%w (host %q)", ErrHostOffline, host)
	}
	if !hc.interactive || !slices.Contains(hc.agentSpawn, req.Runtime) {
		return AgentSpawned{}, fmt.Errorf("%w (host %q, runtime %q)", ErrSpawnUnsupported, host, req.Runtime)
	}
	hc.mu.Lock()
	hc.next++
	id := hc.next
	ch := make(chan spawnAnswer, 1)
	hc.spawns[id] = ch
	hc.mu.Unlock()
	defer func() {
		hc.mu.Lock()
		delete(hc.spawns, id)
		hc.mu.Unlock()
	}()
	r := req
	if err := writeJSON(ctx, hc.ws, Msg{Type: TypeAgentSpawn, ID: id, Dispatch: dispatch, Spawn: &r}); err != nil {
		return AgentSpawned{}, fmt.Errorf("mirror: send the spawn to the host: %w", err)
	}
	wait := spawnTimeout
	if spawnWaitOverride > 0 {
		wait = spawnWaitOverride
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case a := <-ch:
		return a.w, a.err
	case <-ctx.Done():
		return AgentSpawned{}, ErrSpawnUnconfirmed
	case <-t.C:
		return AgentSpawned{}, ErrSpawnUnconfirmed
	}
}

// SpawnNoWindow is the detail of an answer that names no window muster can read:
// one may be there all the same.
const SpawnNoWindow = "the host named no valid window"

// SpawnReplyResult reads an agent-spawned frame: the window, or the refusal.
// A frame that names no valid window is a refusal of its own (failed).
func SpawnReplyResult(m Msg) (AgentSpawned, error) {
	if m.Refusal == SpawnNotListed {
		return AgentSpawned{}, &SpawnRefusedError{Code: SpawnNotListed, Detail: m.Error}
	}
	if m.Refusal != "" || m.Error != "" {
		code := m.Refusal
		if code == "" {
			code = SpawnFailed
		}
		return AgentSpawned{}, &SpawnRefusedError{Code: code, Detail: m.Error}
	}
	if m.Spawned == nil || ValidSession(m.Spawned.Session) != nil || ValidWindowID(m.Spawned.Window) != nil {
		return AgentSpawned{}, &SpawnRefusedError{Code: SpawnFailed, Detail: SpawnNoWindow}
	}
	return *m.Spawned, nil
}

// agentSpawned hands the host's answer to the spawn waiting on m.ID (if any)
// and to the late-reply hook, whether or not a waiter is still registered.
func (h *Hub) agentSpawned(hc *hostConn, m Msg) {
	w, err := SpawnReplyResult(m)
	hc.mu.Lock()
	ch := hc.spawns[m.ID]
	delete(hc.spawns, m.ID)
	hc.mu.Unlock()
	if ch != nil {
		ch <- spawnAnswer{w: w, err: err}
	}
	h.mu.Lock()
	fn := h.spawnReplyNotify
	h.mu.Unlock()
	if fn != nil && m.Dispatch > 0 {
		go fn(hc.key.owner, hc.key.host, m)
	}
}

// SetSpawnReplyNotify installs the late-reply hook: called (on its own
// goroutine) with the owner and host of the CONNECTION every agent-spawned
// frame arrived on, and the frame, whether or not a waiter still waits for it.
// The hook acts as that owner and checks the row is that host's: a host can
// settle only its own owner's dispatches addressed to it.
func (h *Hub) SetSpawnReplyNotify(fn func(owner int64, host string, m Msg)) {
	h.mu.Lock()
	h.spawnReplyNotify = fn
	h.mu.Unlock()
}

// SetListingNotify installs the hook called (on its own goroutine) with a
// host's owner, its name and its windows after every listing the hub applies
// (a hello's and each sessions message): the host-dispatch reconciler's input.
func (h *Hub) SetListingNotify(fn func(owner int64, host string, windows []Window)) {
	h.mu.Lock()
	h.listingNotify = fn
	h.mu.Unlock()
}

// listed calls the listing hook for hc's current windows.
func (h *Hub) listingApplied(hc *hostConn) {
	h.mu.Lock()
	fn := h.listingNotify
	h.mu.Unlock()
	if fn == nil {
		return
	}
	hc.mu.Lock()
	ws := slices.Clone(hc.windows)
	hc.mu.Unlock()
	go fn(hc.key.owner, hc.key.host, ws)
}

// spawnRuntimesOf is the runtimes a hello advertises that this muster knows,
// for an -interactive host only, each only with what it needs beside it
// (SpawnSpec.Needs: a host that does not send to opencode cannot start it,
// design 3.1).
func spawnRuntimesOf(hello Msg) []string {
	if !hello.Interactive {
		return nil
	}
	var out []string
	for _, r := range hello.AgentSpawn {
		if spec, ok := SpawnSpecOf(r); ok && (spec.Needs == nil || spec.Needs(hello)) && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// ForDispatch stamps a paste with the host dispatch it is for (a chief's
// forward into a host-spawned window). The HOST then refuses it unless the
// window's own @muster-dispatch equals it (PasteRefusalNotMusterWindow): the
// real bound on forwarding (docs/design/chief-dispatch.md 3.10).
func ForDispatch(dispatch int64) PasteOption {
	return func(o *PasteOptions) { o.Dispatch = dispatch }
}

// PasteRefusalNotMusterWindow: a paste naming a dispatch reached a window whose
// own tag names another, or none. Nothing was typed.
const PasteRefusalNotMusterWindow = "not_muster_window"

// spawnSlugRE is a slug's allowed characters (window name and branch).
var spawnSlugRE = regexp.MustCompile(`[^a-z0-9]+`)

// SpawnSlug is name as a slug: lowercased, every run of other characters a
// single '-', trimmed of '-', at most max characters. ONE rule for the window
// name and the branch, on the host.
func SpawnSlug(name string, max int) string {
	s := spawnSlugRE.ReplaceAllString(stringsToLower(name), "-")
	s = trimDash(s)
	if len(s) > max {
		s = trimDash(s[:max])
	}
	return s
}

func stringsToLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func trimDash(s string) string {
	for len(s) > 0 && s[0] == '-' {
		s = s[1:]
	}
	for len(s) > 0 && s[len(s)-1] == '-' {
		s = s[:len(s)-1]
	}
	return s
}
