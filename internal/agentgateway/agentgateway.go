// Package agentgateway is the CHAT half of the agent seam: it turns an agent row
// plus a live provisioner into one turn against that agent's model gateway.
//
// 🔴 IT IS A SEPARATE PACKAGE FROM internal/agentprovision, AND THE SPLIT IS THE
// SAME ONE internal/api MADE BETWEEN Provisioner AND Gateway. A driver contract
// (provision.Provisioner) has no notion of a chat turn at all: it creates, scales,
// destroys and reports. Chat is a conversation with the thing the driver created,
// over a protocol the driver knows nothing about. Behind one type the two would
// have to be wired together or not at all — and "lifecycle works, chat honestly
// refuses" is a real deployment state that api.Gateway's own doc names as such.
//
// WHAT THIS PACKAGE IS, PRECISELY: a bridge with no protocol of its own. The two
// wire formats live in internal/agents (responses.go, chatcompletions.go); the
// credential derivation lives in [Runtime]; the sentinel is configuration
// ([Config.Model]); the address comes from the driver. This package supplies the
// two inputs internal/agents deliberately would not invent — the model sentinel
// and the endpoint — and nothing else.
//
// ⚠ WHAT IT DOES NOT DO, STATED SO IT IS NOT INFERRED: it does not fall back from
// tools to plain chat. api.Gateway's contract puts that decision at the CALLER,
// because the caller is the only place that knows whether a toolless answer is
// acceptable for the turn it is running — a kickoff that silently lost its tools
// produces an agent that cannot read the task it was dispatched for.
//
// ⚠ IT DOES FALL BACK BETWEEN THE TWO *TRANSPORTS*, AND THE TWO ARE DIFFERENT
// DECISIONS. [Gateway.Chat] runs over /v1/responses and drops to
// /v1/chat/completions only when the runtime answers 404 there — a choice about
// which wire format an image speaks, which no caller has information about and
// which changes nothing the caller asked for. Losing TOOLS changes what the agent
// can do; changing transport does not. The reasoning-model measurement that forced
// this is on Chat.
package agentgateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/runtimehttp"
)

// DefaultTurnTimeout bounds ONE REQUEST to the agent runtime — it is the default
// http.Client.Timeout, nothing more.
//
// 🔴 IT DOES *NOT* BOUND A TURN, AND THIS COMMENT SAID IT DID. The retracted
// sentence read "bounds one chat turn, including every tool round inside a
// tool-enabled one … stops a wedged turn holding a request goroutine for ever, and
// this is that". Measured false by audit: a tool-enabled turn issues up to
// agents.MaxToolLoopIterations requests, EACH getting its own budget — so the
// reachable ceiling is that many multiples of this value, plus whatever an in-process
// tool dispatch blocks for, which is under no HTTP timeout at all because
// agents.ToolDispatch takes no context.
//
// ⚠ AN EARLIER RETRACTION OF THIS PARAGRAPH ADDED ITS OWN FALSE CLAUSE — "and the loop
// only checks ctx between them" — AND THEN A FIX ROUND CLAIMED TO HAVE REMOVED IT
// WITHOUT WRITING THE FILE. Both transports build with http.NewRequestWithContext
// (responses.go, chatcompletions.go), so a caller deadline aborts an IN-FLIGHT request
// too; that is exactly why the next paragraph can say the caller's context is what
// bounds a turn. Naming the loop instead of the tool dispatch sends a reader adding a
// ceiling to the wrong layer — and a record asserting a retraction that did not happen
// is worse than the clause, because it stops the next reader checking.
//
// ⚠ SO THE THING THAT ACTUALLY BOUNDS A TURN IS THE CALLER'S CONTEXT, and this
// package deliberately does not invent one: a request-scoped ctx already carries the
// caller's own deadline, and replacing it here would silently shorten a turn the
// caller was willing to wait for. If a turn-level ceiling is wanted it belongs at the
// call site, where the deadline has an owner.
const DefaultTurnTimeout = 10 * time.Minute

// EndpointResolver is the one thing this package needs from a provisioner: where
// an instance is reachable.
//
// 🔴 IT IS A NARROW INTERFACE RATHER THAN provision.Provisioner, AND THAT IS A
// CLAIM ABOUT BLAST RADIUS, NOT A STYLE CHOICE. A gateway holding the full driver
// contract could Create, Scale and Destroy — a chat path with the authority to
// delete the instance it is talking to. It is satisfied by provision.Provisioner
// as written, so the wiring passes the same driver the lifecycle adapter holds and
// the two cannot disagree about where an agent lives.
type EndpointResolver interface {
	Endpoint(ctx context.Context, ref provision.Ref) (provision.Endpoint, error)
}

// Config is everything the gateway needs. Every field without a stated default is
// required, and New says which one is missing rather than producing a gateway that
// fails at the first turn.
type Config struct {
	// Driver resolves an agent's reachable address. REQUIRED.
	Driver EndpointResolver
	// Runtime is the credential scheme the attached agent image uses. REQUIRED —
	// there is no default, because guessing one means deriving a credential by the
	// wrong formula and reporting 401s.
	Runtime Runtime
	// Model is the runtime's passthrough sentinel: REQUIRED on the wire by both
	// endpoints, and REQUIRED here for the same reason.
	//
	// 🔴 IT IS NOT THE MODEL AN AGENT RUNS, AND IT HAS NO DEFENSIBLE DEFAULT. The
	// runtime resolves the actual model from its own configuration; this field only
	// satisfies the wire's required `model` field, and the value is whatever the
	// attached image recognises. Substituting something more descriptive — a real
	// provider/model slug, which is the obvious guess — produces a request the
	// runtime rejects. It is configuration rather than a constant because the value
	// belongs to the image, not to this project.
	Model string
	// Client is the HTTP client for gateway calls. Optional; a client with
	// [DefaultTurnTimeout] is built when nil.
	//
	// ⚠ A KIND WITH ITS OWN TURN BUDGET (agents.KindTurnTimeout — today
	// claude-code) gets a COPY of this client with that Timeout; the transport is
	// shared. The gateway kind uses this client exactly as given.
	Client *http.Client
	// Accounts records a claude-code agent's typed `auth_failed` failures, and
	// its `rate_limited` ones that are the account's usage limit
	// (ccpool.AccountFailure), against the Claude account it runs on. Optional: nil means no
	// claude-code kind is enabled, and nothing is marked.
	Accounts AccountMarker
	// Secrets reads an agent's credentials (agents.Store satisfies it) at the
	// moment a turn resolves: the agents.Agent a caller hands in came from an
	// ordinary read, which carries none (agents.Secrets). Optional ONLY for a
	// caller that builds its Agent by hand with the credentials in it
	// (cmd/ccd/livecheck, tests): nil uses the Agent's own fields as given. A
	// server that left it nil would refuse every turn as "no hooks token",
	// which internal/cmd/server's TestTheBuiltGatewayReadsTheAgentsSecretsThroughTheStore
	// pins against.
	Secrets agents.SecretReader
	// Kickoff clears an agent's stale "kickoff failed" record when a later turn
	// on it completes (agents.Store.ClearKickoffFailure; the agents store
	// satisfies it). Optional: nil means the record is cleared only by a
	// re-delivered first turn, as before.
	Kickoff KickoffFailureClearer
}

// KickoffFailureClearer is the one thing this package needs from the agents
// store. Narrow for the reason AccountMarker is: a chat path has no business
// writing any other column of the row.
type KickoffFailureClearer interface {
	ClearKickoffFailure(ctx context.Context, id int64) error
}

// AccountMarker is the one thing this package needs from the Claude account pool
// (internal/ccpool.Pool satisfies it). It is narrow for the reason
// EndpointResolver is: a chat path has no business selecting accounts or reading
// tokens.
type AccountMarker interface {
	//
	// owner is the agent's owner: an account is (owner, name) since members
	// bring their own (internal/ccpool's Store doc).
	MarkFailure(ctx context.Context, owner int64, account, failure, detail string) error
}

// ⚠ THERE IS DELIBERATELY NO Logger FIELD, AND THERE WAS ONE. It was accepted,
// defaulted to io.Discard and never read — a documented knob that did nothing, which
// is the exact pattern internal/cmd/server/config.go's const block exists to answer,
// shipped in the change that cited it. It is DELETED rather than wired to a log line,
// because every failure on this path is RETURNED: the caller renders it to the user
// and the HTTP layer records it. A log line would duplicate what the error already
// carries. If a future diagnostic genuinely has no caller to return to, add the field
// back WITH its first reader in the same change.

// Gateway implements the consumer-side chat interface over a driver and a runtime.
//
// ⚠ IT DOES NOT NAME THAT INTERFACE IN A COMPILE-TIME ASSERTION, for the reason
// agentprovision.Adapter's doc gives: internal/api declares it consumer-side so
// this direction of the dependency does not exist. The binding is checked where it
// is used — internal/cmd/server assigns a *Gateway to api.Extensions.Gateway — and
// internal/api's own seam test pins it from the side that owns the interface,
// including what a *Gateway must NOT satisfy.
type Gateway struct {
	driver   EndpointResolver
	runtime  Runtime
	model    string
	client   *http.Client
	accounts AccountMarker
	kickoff  KickoffFailureClearer
	secrets  agents.SecretReader
	// failover is the account failover (UseFailover); nil = none.
	failoverMu sync.RWMutex
	failover   AccountFailover
	// noAccount says an agent runs on none of the shared Claude accounts
	// whatever its row names (UseNoAccount); nil = every agent runs on its row's.
	noAccount func(context.Context, agents.Agent) bool
	// parks tells a pane still on an old usage-limit menu from a live limit
	// (UseLimitParks); nil = every usage-limit failure marks, as before.
	parks LimitParks
	// limitRestartable says which agents a stale menu is restarted for
	// (UseLimitRestartable); nil = none, so no refusal is ever suppressed.
	limitRestartable func(context.Context, agents.Agent) bool
}

// LimitParks is internal/limitpark.Board: which agents' panes are parked on
// their account's usage-limit menu, and whether a refusal from one is STALE —
// the pane parked since before a newer live reading showed the account
// usable. The gateway records every usage-limit failure there, and a stale
// one marks no account and moves no agent.
type LimitParks interface {
	NoteLimit(ctx context.Context, agentID int64, lane string, owner int64, account, detail string, menu bool) (stale bool, why string)
	Clear(agentID int64, lane string)
}

// turnLane is the ccd lane a turn runs in: its route's HeaderCCSession (a
// session of its own, e.g. an officer instance's chat lane), "" for ccd's
// primary CLI. A park is per lane: one lane's success or busy says nothing
// about another lane's menu.
//
// An opencode session's turn is its own lane too (agents.TurnLane), never
// "": its success must not clear the primary CLI's park.
func turnLane(ctx context.Context) string { return agents.TurnLane(ctx) }

// UseLimitParks installs the limit-park board (internal/cmd/server, beside the
// usage poller that feeds it its readings). A second call replaces the first.
func (g *Gateway) UseLimitParks(p LimitParks) {
	g.failoverMu.Lock()
	defer g.failoverMu.Unlock()
	g.parks = p
}

// UseLimitRestartable installs THE rule for which agents muster restarts off
// a stale usage-limit menu (internal/api Server.LimitRestartable: a pod
// officer's instance, which the wake loop restarts). Only for those is a stale
// menu refusal kept from marking the account: every other agent's refusal
// marks it and runs the failover exactly as before, since nothing else would
// end its menu. nil (never installed): no refusal is suppressed.
func (g *Gateway) UseLimitRestartable(f func(context.Context, agents.Agent) bool) {
	g.failoverMu.Lock()
	defer g.failoverMu.Unlock()
	g.limitRestartable = f
}

func (g *Gateway) restartsLimitMenu(ctx context.Context, a agents.Agent) bool {
	g.failoverMu.RLock()
	f := g.limitRestartable
	g.failoverMu.RUnlock()
	return f != nil && f(ctx, a)
}

func (g *Gateway) limitParks() LimitParks {
	g.failoverMu.RLock()
	defer g.failoverMu.RUnlock()
	return g.parks
}

// AccountFailover is what the gateway tells after a usage limit (a
// `rate_limited` ccpool.AccountFailure reads as one) or an `auth_failed` was
// marked against a claude-code agent's account
// (internal/ccfailover.Service). It may move the agent to another account and
// restart its pod; the gateway does not wait for the new pod, and the failed
// turn's error is returned unchanged.
type AccountFailover interface {
	NoteAccountFailure(ctx context.Context, agentID int64, account, failure, detail string)
}

// UseFailover installs the account failover. It is set after construction
// because the failover needs the lifecycle adapter, which is built after the
// gateway (internal/cmd/server buildAgentPlaneWith).
func (g *Gateway) UseFailover(f AccountFailover) {
	g.failoverMu.Lock()
	defer g.failoverMu.Unlock()
	g.failover = f
}

// UseNoAccount installs the rule for which agents run on none of the shared
// Claude accounts although their row names one: a claude-code agent whose
// model calls go through muster's LLM proxy (internal/api
// Server.NoClaudeAccount: an officer pool's instance on the proxy, or the
// chief on the LLM route). Such an agent's typed `rate_limited` /
// `auth_failed` is not a Claude account's: the proxy passes an upstream
// provider's 429 back as it is. So it marks no account and moves the agent
// nowhere; a spent provider key must not cool down, or fail over from, an
// account other agents run on. internal/cmd/server installs it once, after the
// api server is built; a second call replaces the first.
func (g *Gateway) UseNoAccount(f func(context.Context, agents.Agent) bool) {
	g.failoverMu.Lock()
	defer g.failoverMu.Unlock()
	g.noAccount = f
}

// AccountOf is the shared Claude account agent a's turns run on: its row's,
// or "" when UseNoAccount's rule says it runs on none.
func (g *Gateway) AccountOf(ctx context.Context, a agents.Agent) string {
	g.failoverMu.RLock()
	f := g.noAccount
	g.failoverMu.RUnlock()
	if f != nil && f(ctx, a) {
		return ""
	}
	return a.CCAccount
}

// New validates the configuration and builds the gateway.
func New(cfg Config) (*Gateway, error) {
	if cfg.Driver == nil {
		return nil, errors.New("agentgateway: Config.Driver is required (a gateway with no way to " +
			"resolve an instance's address cannot reach a single agent, and it would fail inside a " +
			"request handler rather than at boot)")
	}
	if cfg.Runtime == nil {
		return nil, errors.New("agentgateway: Config.Runtime is required (the bearer derivation is " +
			"the attached runtime's and there is no neutral default: a guessed derivation answers " +
			"401 on every turn, which reads as a bad credential)")
	}
	if cfg.Model == "" {
		return nil, errors.New("agentgateway: Config.Model is required (the runtime's passthrough " +
			"sentinel is REQUIRED on the wire by both endpoints, and an empty one is a 400 from " +
			"inside a turn rather than at boot)")
	}
	g := &Gateway{
		driver:   cfg.Driver,
		runtime:  cfg.Runtime,
		model:    cfg.Model,
		client:   cfg.Client,
		accounts: cfg.Accounts,
		kickoff:  cfg.Kickoff,
		secrets:  cfg.Secrets,
	}
	if g.client == nil {
		g.client = &http.Client{Timeout: DefaultTurnTimeout, Transport: runtimehttp.Transport()}
	}
	return g, nil
}

// Runtime returns the attached runtime's name, for the boot banner and for error
// messages that have to say which wire contract applies.
func (g *Gateway) Runtime() string { return g.runtime.Name() }

// Chat sends one user message to the agent's gateway under sessionKey, streaming
// assistant text deltas to emit (nil-safe), and returns the full reply. It carries
// NO tools — see the package doc on why the TOOLS fallback decision is the
// caller's. The TRANSPORT choice below is not that decision and is made here.
//
// 🔴 IT RUNS OVER /v1/responses AND ONLY FALLS BACK TO /v1/chat/completions ON A
// 404, BECAUSE THE STREAMING CHAT-COMPLETIONS PATH SILENTLY LOSES A REASONING
// MODEL'S ENTIRE ANSWER. The measurement is recorded on agents.RunToollessTurn: the
// same prompt to the same live agent produced zero content deltas over streaming
// chat-completions — an HTTP 200 and `{"reply":""}` out of
// POST /api/agents/{name}/messages, which is `chief ask`'s door — and the full text
// over /v1/responses. Nothing in this package could have detected it: a 200 with no
// deltas is indistinguishable here from a model that genuinely said nothing.
//
// 🔴 THE 404 FALLBACK IS THE *ONLY* ONE, AND THAT IS DELIBERATE RATHER THAN
// INCOMPLETE. ErrResponsesUnsupported means the endpoint is absent (responses.go
// maps a 404 and nothing else), so chat-completions is then the only transport that
// runtime has. Every OTHER failure propagates: falling back on a 400 or a 500 would
// route the turn straight back into the transport this change exists to leave, and
// the observable would be the empty reply returning under a different cause.
//
// ⚠ WHAT THE FALLBACK COSTS, SINCE THE CALLER CANNOT SEE IT: on a runtime that
// lacks /v1/responses, one turn is two requests — the 404 probe and the real call.
// That is paid only by images old enough to lack the endpoint, and it buys a caller
// that does not have to know which transport an agent's image speaks.
//
// ⚠ IT SENDS NO `instructions`, AND THAT IS PARITY RATHER THAN AN OVERSIGHT. The
// transport this replaces posted one user message and no system prompt at all, so
// supplying one here would change what the agent is told on a path whose only
// defect was the wire format. Chat's signature has nowhere to carry a prompt; a
// caller that needs one has ChatWithTools, which takes it.
//
// It is exactly [Gateway.Resolve] followed by [Gateway.Send]; the split exists for a
// caller that must know whether a failure happened BEFORE anything was sent.
func (g *Gateway) Chat(ctx context.Context, a agents.Agent, sessionKey, message string, emit func(string)) (string, error) {
	t, err := g.Resolve(ctx, a)
	if err != nil {
		return "", err
	}
	return g.Send(ctx, t, sessionKey, message, emit)
}

// Target is an agent whose address and credential are resolved: everything a
// [Gateway.Chat] turn needs before it opens a connection. Obtain one with
// [Gateway.Resolve]. Its fields are unexported, so a caller outside this package
// cannot fill one in; only a zero value can be built there, and that has no address.
type Target struct {
	ep     provision.Endpoint
	bearer string
	// kind is the agent's, so Send can apply the kind's turn budget; account
	// is the Claude account a typed failure is marked against (AccountOf): the
	// row's, or "" for an agent with no account (not claude-code) and for a
	// claude-code agent on the LLM proxy (UseNoAccount).
	kind    string
	account string
	owner   int64
	agentID int64
	// limitRestart: muster restarts this agent off a stale usage-limit menu
	// (UseLimitRestartable), so its stale menu refusal marks nothing.
	limitRestart bool
}

// Resolve does the part of [Gateway.Chat] that contacts no agent runtime: it
// refuses a token-less row and asks the driver where the agent is (for the k8s
// driver, a Deployment read from the Kubernetes API).
//
// 🔴 IT IS SEPARATE SO A CALLER THAT PAYS FOR A TURN CAN RUN IT BEFORE ITS POINT OF
// NO RETURN. internal/agentkickoff marks a first turn delivered before sending it, so
// it is never paid twice. A transient Kubernetes API error here costs nothing and
// sends nothing; inside Chat it used to land after that mark and was recorded as a
// failed, unretried kickoff.
func (g *Gateway) Resolve(ctx context.Context, a agents.Agent) (Target, error) {
	ep, bearer, err := g.reach(ctx, a)
	if err != nil {
		return Target{}, unresolved{err}
	}
	return Target{ep: ep, bearer: bearer, kind: agents.ResolveKind(a.Kind), account: g.AccountOf(ctx, a), owner: a.OwnerID, agentID: a.ID,
		limitRestart: g.restartsLimitMenu(ctx, a)}, nil
}

// Send runs the turn half of [Gateway.Chat] against a [Target] from
// [Gateway.Resolve]: /v1/responses, falling back to /v1/chat/completions on a 404
// (see Chat).
func (g *Gateway) Send(ctx context.Context, t Target, sessionKey, message string, emit func(string)) (string, error) {
	return g.sendTurn(ctx, t, sessionKey, message, textDeltasOnly(emit), emit)
}

// sendTurn is Send's turn, telling events the responses transport's stream
// and text the chat-completions fallback's deltas (either may be nil).
func (g *Gateway) sendTurn(ctx context.Context, t Target, sessionKey, message string, events agents.StreamEmit, text func(string)) (string, error) {
	client := g.clientFor(t.kind)
	reply, err := agents.RunToollessTurn(ctx, client, agents.ResponsesURL(t.ep), t.bearer, sessionKey,
		g.model, "", message, events)
	if !errors.Is(err, agents.ErrResponsesUnsupported) {
		err = g.noteFailure(ctx, t, err)
	} else {
		reply, err = agents.ChatStream(ctx, client, agents.ChatCompletionsURL(t.ep), t.bearer, sessionKey,
			g.model, []agents.ChatMessageIn{{Role: "user", Content: message}}, text)
	}
	g.noteSuccess(ctx, t, reply, err)
	return reply, err
}

// ChatEvents is [Gateway.Chat] with the turn's whole event stream: the text
// deltas AND the tools the runtime ran itself (ccd's Claude Code: its native
// tool rows, cctranscript.NativeToolItem) and its thinking, as the responses
// transport reports them — what a caller needs to store the turn as an agent
// chat stores one (agents.PartCollector: the reply's text and its tool rows).
// The turn sent is Chat's, byte for byte (no tools, no instructions): only
// what the caller is told differs. 🔴 Chat's text-only filter (textDeltasOnly)
// is for a caller that DRAWS the stream as the reply; a collector sorts the
// kinds itself, so it is not applied. On a runtime with no /v1/responses
// (ChatStream's fallback) only the text is there to tell.
func (g *Gateway) ChatEvents(ctx context.Context, a agents.Agent, sessionKey, message string, emit agents.StreamEmit) (string, error) {
	t, err := g.Resolve(ctx, a)
	if err != nil {
		return "", err
	}
	var text func(string)
	if emit != nil {
		text = func(delta string) { emit(agents.StreamEvent{Kind: "text", Text: delta}) }
	}
	return g.sendTurn(ctx, t, sessionKey, message, emit, text)
}

// clientFor returns the HTTP client a kind's turns use: the configured client,
// or — for a kind with its own turn budget — a copy with that Timeout. See
// agents.ClaudeCodeTurnTimeout for why claude-code's budget outlasts ccd's own.
func (g *Gateway) clientFor(kind string) *http.Client {
	t := agents.KindTurnTimeout(kind)
	if t <= 0 {
		return g.client
	}
	c := *g.client
	c.Timeout = t
	return &c
}

// noteFailure marks a claude-code agent's Claude account when ccd answered a
// typed `auth_failed`, or a `rate_limited` that is the account's usage limit
// (ccpool.AccountFailure), and returns err (annotated only if the mark itself
// could not be written).
//
// 🔴 ONLY THE TYPED FAILURE MARKS, NEVER A STATUS CODE. A 429 from a proxy, or a
// 502 from anything that is not ccd, carries no `error.type` and marks nothing:
// an account must not be pushed to the back of the pool by a fault that was not
// its own.
//
// ⚠ THE MARK IS WRITTEN ON A CONTEXT DETACHED FROM THE TURN'S, so a caller that
// hangs up the moment the error arrives does not also cancel the record of why.
func (g *Gateway) noteFailure(ctx context.Context, t Target, err error) error {
	// ⚠ AN EMPTY t.account MEANS "MARK NOTHING", FOR TWO REASONS: the agent is
	// not claude-code (migration 0003's agents_cc_account_matches_kind makes
	// "has an account" and "is claude-code" the same row property), or it is a
	// claude-code agent on the LLM proxy, which runs on no shared account
	// (AccountOf, UseNoAccount). No separate `t.kind` conjunct: it was
	// unreachable — the mutation sweep showed it could be deleted with every
	// test green — so it is not here pretending to guard something.
	if err == nil || g.accounts == nil || t.account == "" {
		return err
	}
	// 🔴 AN OPENCODE OR CODEX SESSION'S FAILURE MARKS NO CLAUDE ACCOUNT. Its model
	// is not Claude's, and is reached through muster's proxy on a key of
	// muster's: a 429 or a refused key there says nothing about the chief's Claude
	// subscription, and marking it would fail every agent on it over.
	if agents.OffClaudeTurn(ctx) {
		return err
	}
	var rt *agents.RuntimeError
	if !errors.As(err, &rt) {
		return err
	}
	parks := g.limitParks()
	if parks != nil && t.agentID > 0 && rt.Status == http.StatusConflict && rt.Type == "busy" {
		// ccd says a turn is running in the session (or a dialog other than
		// the limit menu is up): the pane is not refusing from a limit menu.
		parks.Clear(t.agentID, turnLane(ctx))
	}
	// 🔴 NOT EVERY rate_limited: only the account's usage limit marks it and
	// fails the agent over (ccpool.AccountFailure, the one place that decides).
	// A transient 429 marks nothing; the caller retries on the same account.
	failure := ccpool.AccountFailure(rt.Type, rt.UsageLimit, rt.Status)
	if failure == "" {
		return err
	}
	// 🔴 A STALE MENU MARKS NOTHING. A 409 rate_limited is ccd refusing a turn
	// because the pane still shows the usage-limit menu, which stays until
	// someone answers it. When the pane has been parked there since before a
	// newer live reading showed the account usable (limitpark, by timestamps),
	// the refusal is not evidence about the account: marking it again undid
	// the usage poller's clear every interval and kept every agent on the
	// account from being placed. The wake loop restarts such an officer
	// instance instead (internal/officers restartLimitParked). A 429 — a turn
	// that was typed and hit the limit — is always recorded and always marks.
	//
	// 🔴 ONLY FOR AN AGENT THAT IS RESTARTED (t.limitRestart, the one rule
	// UseLimitRestartable installs). Any other agent's stale refusal still
	// marks the account and runs the failover, as before this board existed:
	// a rebind is what gives such an agent a fresh CLI, and nothing else would
	// end its menu. (It still does not count as a fresh hit on the account,
	// so it cannot hold back the restart of the officer instances.)
	if failure == ccpool.FailureRateLimited && parks != nil && t.agentID > 0 {
		if stale, _ := parks.NoteLimit(ctx, t.agentID, turnLane(ctx), t.owner, t.account, rt.Message, rt.Status == http.StatusConflict); stale && t.limitRestart {
			return err
		}
	}
	mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), markTimeout)
	defer cancel()
	if merr := g.accounts.MarkFailure(mctx, t.owner, t.account, failure, rt.Message); merr != nil {
		return fmt.Errorf("%w (recording %s against Claude account %q also failed: %v)", err, failure, t.account, merr)
	}
	// After the mark, so the failover's choice already sees this account as
	// cooling (or auth-failed). On its own detached budget: a rebind re-applies
	// the agent's spec, which outlasts a mark write.
	g.failoverMu.RLock()
	f := g.failover
	g.failoverMu.RUnlock()
	if f != nil && t.agentID > 0 {
		fctx, fcancel := context.WithTimeout(context.WithoutCancel(ctx), failoverTimeout)
		defer fcancel()
		f.NoteAccountFailure(fctx, t.agentID, t.account, failure, rt.Message)
	}
	return err
}

// noteSuccess clears the agent's stale "kickoff failed" record
// (agents.KickoffFailed) when this turn COMPLETED: no error and a non-blank
// reply. Which records clear is the store's decision, not this function's: a
// resend-safe cause (agents.KickoffResendSafe) is kept by
// agents.Store.ClearKickoffFailure's own predicate.
//
// 🔴 IT IS HERE, NOT AT EACH CALLER, BECAUSE THIS IS THE ONE PLACE EVERY TURN
// PASSES THROUGH. Chat and ChatWithTools are Resolve + Send / SendWithTools, and
// every turn muster runs — an operator chat turn, a chief nudge, a chief_ask, a
// task forward, an attention delivery, a plugin delivery and the
// first turn itself — goes through one of the two. The first-turn failure is
// recorded once and never retried (at-most-once), so before this nothing but a
// re-delivered first turn ever cleared it, and an agent that had completed many
// turns since kept the badge for ever.
//
// ⚠ "COMPLETED" IS THE KICKOFF DELIVERER'S OWN TEST, so a turn this clears for is
// one internal/agentkickoff would have called delivered: an error, or a blank
// reply (agents.KickoffEmptyReplyReason), clears nothing. On the first turn
// itself the clear is redundant with RecordKickoffDelivery and harmless.
//
// ⚠ A FAILED CLEAR IS NOT RETURNED: the turn succeeded, and turning a
// delivered reply into an error over a badge would be the worse defect. The
// next completed turn retries it. It runs on a context detached from the
// turn's, as noteFailure's mark does, so a caller that hangs up on the reply
// does not cancel it.
func (g *Gateway) noteSuccess(ctx context.Context, t Target, reply string, err error) {
	if err != nil || strings.TrimSpace(reply) == "" || t.agentID <= 0 {
		return
	}
	// A completed turn: the pane is not on a limit menu.
	if parks := g.limitParks(); parks != nil {
		parks.Clear(t.agentID, turnLane(ctx))
	}
	if g.kickoff == nil {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), markTimeout)
	defer cancel()
	_ = g.kickoff.ClearKickoffFailure(cctx, t.agentID)
}

// markTimeout bounds the account-mark write.
const markTimeout = 5 * time.Second

// failoverTimeout bounds the account failover the gateway runs after a mark.
const failoverTimeout = 2 * time.Minute

// textDeltasOnly adapts Chat's text-delta callback to the responses transport's
// event stream, and returns nil for a nil callback so the transport's own nil-safety
// still applies rather than being replaced by a wrapper that calls into nothing.
//
// 🔴 THE KIND FILTER IS LOAD-BEARING, NOT A TIDY-UP. The responses stream carries
// "thinking" events as well as "text" ones, and a reasoning model emits far more of
// the former. Forwarding both would render a model's private reasoning to the user
// as if it were the answer — and it would not even match the returned reply, which
// is assembled from the completed response's message items only.
func textDeltasOnly(emit func(string)) agents.StreamEmit {
	if emit == nil {
		return nil
	}
	return func(ev agents.StreamEvent) {
		if ev.Kind == "text" {
			emit(ev.Text)
		}
	}
}

// ChatWithTools runs one tool-enabled turn through the runtime's /v1/responses
// endpoint: the model gets the native function tools and dispatch executes each
// call in this process. Returns agents.ErrResponsesUnsupported unwrapped when the
// runtime lacks the endpoint, so a caller's errors.Is fallback works.
func (g *Gateway) ChatWithTools(ctx context.Context, a agents.Agent, sessionKey, instructions, message string, tools []agents.ToolDef, dispatch agents.ToolDispatch, emit agents.StreamEmit) (string, error) {
	t, err := g.Resolve(ctx, a)
	if err != nil {
		return "", err
	}
	return g.SendWithTools(ctx, t, sessionKey, instructions, message, tools, dispatch, emit)
}

// SendWithTools runs the turn half of [Gateway.ChatWithTools] against a [Target]
// from [Gateway.Resolve], for a caller that must resolve before its point of no
// return (internal/agentkickoff's first turn, as [Gateway.Send] is for a
// toolless one). It does NOT fall back on a 404: ErrResponsesUnsupported comes
// back for the caller to decide.
func (g *Gateway) SendWithTools(ctx context.Context, t Target, sessionKey, instructions, message string, tools []agents.ToolDef, dispatch agents.ToolDispatch, emit agents.StreamEmit) (string, error) {
	reply, err := agents.RunToolLoop(ctx, g.clientFor(t.kind), agents.ResponsesURL(t.ep), t.bearer, sessionKey,
		g.model, instructions, message, tools, dispatch, emit)
	err = g.noteFailure(ctx, t, err)
	g.noteSuccess(ctx, t, reply, err)
	return reply, err
}

// reach resolves where an agent is and what credential talks to it — the two
// per-agent inputs both turn shapes need, derived once so they cannot diverge.
//
// 🔴 AN EMPTY HOOKS TOKEN IS REFUSED HERE, AND THIS IS THE GUARD MOST WORTH
// KEEPING. sha256("gw-" + "") is a perfectly well-formed 64-hex credential, so a
// row whose token was never minted does not fail to produce a bearer — it produces
// a WRONG one, and every turn comes back 401 from the runtime. That reads as a
// rotated or mismatched secret and sends the reader to the deployment's secrets,
// while the real fault is a row the provisioner never finished. The refusal names
// the agent and the field so the reader lands in the right place.
//
// The credentials come from g.secrets (agent_secrets), read here because the
// row a caller holds came from an ordinary read and carries none.
func (g *Gateway) reach(ctx context.Context, a agents.Agent) (provision.Endpoint, string, error) {
	if g.secrets != nil {
		var err error
		if a, err = agents.WithSecrets(ctx, g.secrets, a); err != nil {
			return provision.Endpoint{}, "", fmt.Errorf("read the credentials of agent %q (id %d): %w",
				a.Name, a.ID, err)
		}
	}
	if a.HooksToken == "" {
		return provision.Endpoint{}, "", fmt.Errorf("agent %q (id %d) has no hooks token, so no "+
			"gateway credential can be derived: the token is minted when the instance is created, "+
			"and an empty one would derive a well-formed bearer the runtime rejects with 401",
			a.Name, a.ID)
	}
	ep, err := g.driver.Endpoint(ctx, agents.RefOf(a))
	if err != nil {
		return provision.Endpoint{}, "", fmt.Errorf("resolve gateway endpoint for agent %q (id %d): %w",
			a.Name, a.ID, err)
	}
	return ep, agents.TurnBearer(a, g.runtime.Bearer), nil
}
