package plugins

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"os"
	"time"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefusage"
)

// Gateway is the half of a delivered turn that contacts no runtime: Resolve
// refuses an agent that cannot be reached BEFORE anything is sent, so such a
// failure leaves the message queued. agentgateway.Gateway satisfies it.
type Gateway interface {
	Resolve(ctx context.Context, a agents.Agent) (agentgateway.Target, error)
}

// TurnFunc runs one turn for agent a under sessionKey and returns the reply,
// streaming every event (text, thinking, tool_call, tool_result) to emit.
//
// 🔴 IT IS THE ORDINARY CHAT TURN, WITH THE AGENT'S TOOLS, AND NOT A TOOLLESS
// SEND. internal/api wires its chatTurn here: the agent's instructions, the tool
// definitions THAT agent is offered and the in-process dispatch for them. A
// delivered message is the turn on which the chief acts on it (files a gated
// task, drafts a reply), so a toolless send would leave a gateway-kind chief
// unable to call a single tool on exactly the turn the tools exist for. This
// package cannot import internal/api (it imports this one), hence a function.
type TurnFunc func(ctx context.Context, a agents.Agent, sessionKey, message string, emit agents.StreamEmit) (string, error)

// Outcome is what one delivery attempt came to.
type Outcome string

const (
	// OutcomeDelivered: the chief's turn completed; the message is `delivered`.
	OutcomeDelivered Outcome = "delivered"
	// OutcomeUnconfirmed: the send failed after the text may have been pasted;
	// the message is `unconfirmed` and no delivery sends it again (the owner's Retry and
	// the net in dropped.go may queue it).
	OutcomeUnconfirmed Outcome = "unconfirmed"
	// OutcomePending: nothing was pasted (no chief, chief not running, the
	// session claim held, a typed refusal, a dial error…); the message stays
	// `queued` for a later attempt.
	OutcomePending Outcome = "pending"
	// OutcomeSettled: the message was no longer queued when re-read under the
	// claim (another attempt settled it); nothing was sent.
	OutcomeSettled Outcome = "settled"
	// OutcomeRefused: the chief on a host's window can never take the turn
	// (HostTurn returned ErrTurnRefused); the message is `refused`, never sent
	// again, and nothing of it is written into the chief's chat.
	OutcomeRefused Outcome = "refused"
)

// ErrTurnRefused marks a HostTurn the chief's window can never take (the
// paste refuses its text): nothing was typed, and trying again would refuse
// it again.
var ErrTurnRefused = errors.New("the chief's window can never take this turn")

// Result is one attempt's outcome and, for a pending one, why.
type Result struct {
	Outcome Outcome
	Reason  string
}

// DefaultTurnTimeout bounds one delivered turn for a kind with no budget of its own.
const DefaultTurnTimeout = 15 * time.Minute

const (
	kindSlack          = 2 * time.Minute
	claimMargin        = 2 * time.Minute
	bookkeepingTimeout = 15 * time.Second
)

// DelivererConfig is everything a Deliverer needs; every field but Logger is
// required.
type DelivererConfig struct {
	Store   Store
	Agents  agents.Store
	Gateway Gateway
	Turn    TurnFunc
	Logger  *log.Logger
	// Routing: session routing is on, so the turn says when to route
	// (RoutingSentence).
	Routing bool
	// Hints, when set, finds the sessions that may already be on a message's
	// subject; the turn then lists them after the message (hints.go). Nil: no
	// hint block, ever.
	Hints HintFunc
	// Tools, when set, is the chief's restricted tool set (ChiefTools); the
	// turn names only tools in it. Nil, or nil for a chief: unrestricted.
	Tools func(ctx context.Context, chief agents.Agent) ChiefTools
	// Primary, when set, is THE chief's primary chat (internal/api's
	// primarySession): the one place muster picks the session a delivery to the
	// chief goes to. Nil: the store's default session (0030), as before.
	Primary func(ctx context.Context, chief agents.Agent) (agents.ChatSession, error)
	// HostTurn, when set, is the turn of a chief that runs ON A HOST
	// (agents.Agent.RunsOnHost; internal/api chief_host_turns.go, three
	// components PR 5b): the message pasted into its window. It returns nil
	// once pasted, an agentgateway.Unsent error when nothing was typed (the
	// window not idle, the host not connected), anything else when it may have
	// been, or was refused for good (a turn the paste can never take). Nil: a
	// chief on a host is never delivered to (chief_on_host), as before.
	HostTurn func(ctx context.Context, chief agents.Agent, message string) error
	// HostTurnLimit is the most bytes a HostTurn takes (mirror.MaxPaste): a
	// turn to a chief on a host is rendered within it (RenderMessageWithin),
	// so a long message is cut, never refused for ever. 0: no limit.
	HostTurnLimit int
	// BeforeTurn, when set, runs once per attempt that is about to hand a
	// message to a chief that is NOT on a host: after the chief's session
	// claim is won and every check that leaves the message queued has passed,
	// and BEFORE the session the turn runs in is picked (Primary). It is the
	// gap between two of the chief's delivered turns — the claim keeps every
	// other delivery out of it — so internal/api rolls a primary past its hard
	// limit there (chief_primary_rollover.go), and the turn then runs in the
	// new primary. It must not take the claim, and returns nothing: whatever
	// it does, the message is delivered as it would have been.
	BeforeTurn func(ctx context.Context, chief agents.Agent)
}

// Deliverer hands one stored message to the owner's chief as a fenced turn: the
// shape of an unsolicited delivery (render → the agent's session claim → the turn → outcome),
// except that the turn is the chief's ordinary chat turn, tools included (TurnFunc).
//
// 🔴 IT IS CALLED, NOT A LOOP. The message route calls [Deliverer.Deliver] right
// after it stores a NEW message. A message left `queued` by a pending attempt is
// retried by a later caller passing its id — the seam the reply-claim route (a
// later PR) uses at the start of each claim; there is no background ticker.
type Deliverer struct {
	store  Store
	agents agents.Store
	gw     Gateway
	run    TurnFunc
	log    *log.Logger
	turn   time.Duration
	// routing: DelivererConfig.Routing.
	routing bool
	// hints: DelivererConfig.Hints.
	hints HintFunc
	// tools: DelivererConfig.Tools.
	tools func(ctx context.Context, chief agents.Agent) ChiefTools
	// primary: DelivererConfig.Primary.
	primary func(ctx context.Context, chief agents.Agent) (agents.ChatSession, error)
	// hostTurn: DelivererConfig.HostTurn.
	hostTurn func(ctx context.Context, chief agents.Agent, message string) error
	// hostLimit: DelivererConfig.HostTurnLimit.
	hostLimit int
	// beforeTurn: DelivererConfig.BeforeTurn.
	beforeTurn func(ctx context.Context, chief agents.Agent)
	// owner names this process in an agent's session claim.
	owner string
}

// NewDeliverer validates the configuration.
func NewDeliverer(cfg DelivererConfig) (*Deliverer, error) {
	switch {
	case cfg.Store == nil:
		return nil, errors.New("plugins: DelivererConfig.Store is required")
	case cfg.Agents == nil:
		return nil, errors.New("plugins: DelivererConfig.Agents is required")
	case cfg.Gateway == nil:
		return nil, errors.New("plugins: DelivererConfig.Gateway is required (a message is delivered as a turn)")
	case cfg.Turn == nil:
		return nil, errors.New("plugins: DelivererConfig.Turn is required (the tool-capable chat turn a message is delivered as)")
	}
	d := &Deliverer{store: cfg.Store, agents: cfg.Agents, gw: cfg.Gateway, run: cfg.Turn, log: cfg.Logger, turn: DefaultTurnTimeout,
		routing: cfg.Routing, hints: cfg.Hints, tools: cfg.Tools, primary: cfg.Primary, hostTurn: cfg.HostTurn, hostLimit: cfg.HostTurnLimit, beforeTurn: cfg.BeforeTurn}
	if d.log == nil {
		d.log = log.New(io.Discard, "", 0)
	}
	host, _ := os.Hostname()
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	d.owner = host + "/plugins/" + hex.EncodeToString(buf)
	return d, nil
}

func pending(reason string) Result { return Result{Outcome: OutcomePending, Reason: reason} }

// Deliver attempts message messageID of plugin pluginID to chief. ctx carries the
// plugin OWNER's principal: row-level security then shows only that owner's
// rows, and the owner checks below refuse a chief that is not theirs anyway (a
// store without row-level security — every fake — must still be refused).
//
// The order: everything that can fail without contacting the
// runtime happens first and leaves the message queued; a send that provably
// pasted nothing (agentgateway.Unsent) leaves it queued too; anything else —
// success, or a failure after the text may have been pasted — settles it, and it
// is never sent again.
func (d *Deliverer) Deliver(parent context.Context, pluginID, messageID int64, chief agents.Agent) Result {
	turn := d.turn
	if k := agents.KindTurnTimeout(chief.Kind); k > 0 && k+kindSlack > turn {
		turn = k + kindSlack
	}
	ctx, cancel := context.WithTimeout(parent, turn)
	defer cancel()

	p, err := d.store.Plugin(ctx, pluginID)
	if err != nil {
		return pending("plugin_unreadable")
	}
	if p.RevokedAt != nil {
		// A revoked plugin's messages never reach the chief: Submit refuses new
		// ones and QueuedForOwner skips queued ones, and THIS is the check for a
		// caller that names one directly (a retry requeued just before the
		// revoke). It stays queued, uncounted, as QueuedForOwner leaves it.
		return pending("plugin_revoked")
	}
	if chief.ID == 0 {
		return d.attempted(parent, messageID, "no_chief")
	}
	if owner, ok := p.PersonalOwner(); !ok || chief.OwnerID != owner {
		// Never another owner's agent, whatever the caller resolved.
		return d.attempted(parent, messageID, "not_owners_chief")
	}

	// 🔴 THE CHIEF'S SESSION CLAIM, THE ONE A FIRST TURN AND A MEMO TURN HOLD
	// (taken here with agents.Store.ClaimKickoffForDelivery, which also loses while the
	// owner's typed turn is in flight). It keeps a plugin turn from taking the session
	// from a first turn still being handed over, and it makes "one message per
	// turn" hold across processes: two deliveries cannot be inside this section for
	// one chief, and the winner re-reads the message below.
	won, err := d.agents.ClaimKickoffForDelivery(ctx, chief.ID, d.owner, turn+claimMargin)
	if err != nil {
		return d.attempted(parent, messageID, "claim_failed")
	}
	if !won {
		return d.attempted(parent, messageID, "session_claimed")
	}
	defer func() {
		rctx, rcancel := context.WithTimeout(context.WithoutCancel(parent), bookkeepingTimeout)
		defer rcancel()
		if err := d.agents.ReleaseKickoffClaim(rctx, chief.ID, d.owner); err != nil {
			d.log.Printf("plugins: agent %d: release the session claim: %v", chief.ID, err)
		}
	}()

	// 🔴 CRASH RECOVERY, AND THE CLAIM IS WHAT MAKES IT SAFE. A delivery holds this
	// chief's session claim for its whole turn and settles its `delivering` row
	// before releasing it, so a row still `delivering` to this chief while WE hold
	// the claim was left by a process that died mid-turn (its claim has expired).
	// It may have been pasted, so it settles unconfirmed. Without another delivery to
	// this chief, internal/api's sweep does it (dropped_turn.go RecoverAbandoned).
	if n, err := d.store.RecoverDeliveries(ctx, chief.ID); err != nil {
		d.log.Printf("plugins: agent %d: settle deliveries a dead process left: %v", chief.ID, err)
	} else if n > 0 {
		d.log.Printf("plugins: agent %d: %d delivery(ies) left mid-turn by a dead process settled unconfirmed", chief.ID, n)
	}

	// 🔴 RE-READ UNDER THE CLAIM: another attempt may have settled the message, and
	// the chief may have stopped or been handed a first turn meanwhile.
	m, err := d.store.Message(ctx, messageID)
	if err != nil {
		return pending("message_unreadable")
	}
	if owner, ok := p.PersonalOwner(); !ok || m.Status != StatusQueued || m.PluginID != pluginID || m.OwnerID != owner {
		return Result{Outcome: OutcomeSettled}
	}
	// A message the owner retried says so in its turn (retrySentence): its
	// earlier turn may already have acted on it.
	retries, err := d.store.Retries(ctx, messageID)
	if err != nil {
		return pending("message_unreadable")
	}
	// One muster handed back says that instead (handedBackSentence).
	back := false
	if r, ok := d.store.(handedBackReader); ok {
		if back, err = r.WasHandedBack(ctx, messageID); err != nil {
			return pending("message_unreadable")
		}
	}
	fresh, err := d.agents.Get(ctx, chief.ID)
	if err != nil {
		return d.attempted(parent, messageID, "chief_unreadable")
	}
	// The row carries no credentials (agents.Secrets); the no_token check below
	// is about the stored one.
	if fresh, err = agents.WithSecrets(ctx, d.agents, fresh); err != nil {
		return d.attempted(parent, messageID, "chief_unreadable")
	}
	// 🔴 A CHIEF ON A HOST (fresh.RunsOnHost) is no runtime of the gateway's:
	// muster never provisions it, so it has no status, token or target to
	// check, and its turn is HostTurn's paste. Without HostTurn it is never
	// delivered to.
	onHost := fresh.RunsOnHost != ""
	switch {
	case !personallyOwnedBy(p, fresh.OwnerID):
		return d.attempted(parent, messageID, "not_owners_chief")
	case onHost && d.hostTurn == nil:
		return d.attempted(parent, messageID, "chief_on_host")
	case onHost:
	case fresh.Status != agents.StatusRunning:
		return d.attempted(parent, messageID, "chief_not_running")
	case agents.KickoffOwed(fresh):
		return d.attempted(parent, messageID, "kickoff_owed")
	case fresh.HooksToken == "":
		return d.attempted(parent, messageID, "no_token")
	}
	if !onHost {
		if _, err := d.gw.Resolve(ctx, fresh); err != nil {
			return d.attempted(parent, messageID, "unresolved")
		}
		// 🔴 THE GAP BETWEEN TWO TURNS, UNDER THE CLAIM, BEFORE THE SESSION IS
		// PICKED (DelivererConfig.BeforeTurn): a primary replaced here is not
		// the one this turn runs in.
		if d.beforeTurn != nil {
			d.beforeTurn(ctx, fresh)
		}
	}
	sess, err := d.session(ctx, p, fresh)
	if err != nil {
		return d.attempted(parent, messageID, "no_session")
	}

	// 🔴 `delivering` TO THIS CHIEF, WRITTEN BEFORE THE TURN: the chief's tools
	// (task_create_gated, reply_draft) accept only a message delivered to it, and
	// THIS turn is the one on which it learns of the message and acts on it. Until
	// this write it could cite nothing. It also counts the attempt.
	if ok, err := d.store.BeginDelivery(ctx, messageID, fresh.ID); err != nil {
		return d.attempted(parent, messageID, "begin_failed")
	} else if !ok {
		return Result{Outcome: OutcomeSettled}
	}

	limit := 0
	if onHost {
		// 🔴 A PASTE HAS A LIMIT: the turn is rendered within it, so a long
		// message is cut (and says so), never refused at every attempt.
		limit = d.hostLimit
	}
	hints := d.hintsFor(ctx, fresh, m)
	message := RenderMessageWithin(p, m, d.routing, hints, Retry{Count: retries, HandedBack: back, Now: time.Now()}, d.ToolsFor(ctx, fresh), limit)
	pc := &agents.PartCollector{}
	// What started this turn, for the chief's token telemetry (internal/chiefusage):
	// this message — a task event, or an inbound message of p from its sender.
	trigger := chiefusage.Trigger{Kind: chiefusage.TriggerPlugin, Plugin: p.Name, Sender: m.Sender, MessageID: m.ID}
	if IsTaskEvent(m) {
		trigger.Kind = chiefusage.TriggerTaskEvent
	}
	var reply string
	if onHost {
		// Pasted into its window: the chief answers there (its Rendered view),
		// so there is no reply to store.
		err = d.hostTurn(ctx, fresh, message)
	} else {
		reply, err = d.run(chiefusage.WithTrigger(ctx, trigger), fresh, sess.SessionKey, message, pc.Observe)
	}

	// A DETACHED BUDGET THAT KEEPS parent's VALUES: a turn cut off by shutdown is
	// the one most worth recording, and parent carries the owner's principal.
	bctx, bcancel := context.WithTimeout(context.WithoutCancel(parent), bookkeepingTimeout)
	defer bcancel()
	if reason := agentgateway.Unsent(err); reason != "" {
		// Provably nothing pasted: back to queued, the chief no longer named. If
		// this write fails the row stays `delivering` and is recovered as
		// unconfirmed — the direction that never sends it twice.
		if aerr := d.store.AbandonDelivery(bctx, messageID, fresh.ID); aerr != nil {
			d.log.Printf("plugins: message %d: return it to the queue (%s): %v", messageID, reason, aerr)
		}
		d.log.Printf("plugins: message %d left queued: %s", messageID, reason)
		return pending(reason)
	}
	if onHost && errors.Is(err, ErrTurnRefused) {
		// 🔴 REFUSED FOR GOOD, NOT UNCONFIRMED: nothing was typed, so it is no
		// user turn of the chief's chat, and queued again it would be refused
		// at every attempt.
		if ok, rerr := d.store.RecordDelivery(bctx, messageID, fresh.ID, StatusRefused); rerr != nil || !ok {
			d.log.Printf("plugins: message %d was refused by the chief's window but could NOT be recorded (settled=%v): %v", messageID, ok, rerr)
		}
		d.log.Printf("plugins: plugin %d message %d: refused (%v)", pluginID, messageID, err)
		return Result{Outcome: OutcomeRefused, Reason: err.Error()}
	}
	outcome := StatusDelivered
	if err != nil {
		outcome = StatusUnconfirmed
	}
	if ok, rerr := d.store.RecordDelivery(bctx, messageID, fresh.ID, outcome); rerr != nil || !ok {
		d.log.Printf("plugins: message %d was sent (%s) but could NOT be recorded (settled=%v): %v",
			messageID, outcome, ok, rerr)
	}
	// Not after a turn that ended unconfirmed: the chief may never have read it, and a line
	// told twice costs less than one never told.
	if t, ok := d.store.(straightTeller); ok && len(hints.Straight) > 0 && outcome == StatusDelivered {
		if err := t.StraightTold(bctx, hints.Straight); err != nil {
			d.log.Printf("plugins: message %d: record what the chief was told went straight: %v (it is told again)", messageID, err)
		}
	}
	// The row names the message it relays (chat_messages.plugin_message_id,
	// migration 0096): what the agent page draws its collapsed relay row by.
	_, _ = d.agents.AddChatMessage(bctx, agents.ChatMessage{AgentID: fresh.ID, SessionID: sess.ID, Role: "user", Content: message, PluginMessageID: messageID})
	// The reply's ORDERED parts — text and tool calls interleaved — as an
	// ordinary chat turn stores them (agents.StoreTurnParts), so the session
	// shows what the chief did.
	parts := pc.Parts()
	if len(parts) == 0 && reply != "" {
		parts = []agents.TurnPart{{Kind: "text", Content: reply}}
	}
	if _, err := agents.StoreTurnParts(bctx, d.agents, fresh.ID, sess.ID, parts); err != nil {
		d.log.Printf("plugins: message %d: store the turn's %d parts: %v", messageID, len(parts), err)
	}
	d.log.Printf("plugins: plugin %d message %d: %s", pluginID, messageID, outcome)
	return Result{Outcome: Outcome(outcome)}
}

// Handed records message m — handed to chief WITHOUT a turn, by a route by
// thread (RouteViaThread, CreateRouteFrom) — in the chief's conversation for
// p, rendered as its delivery turn would have shown it and followed by note.
// It costs the chief no turn: the chief holds the message for its next one,
// so a hand-back or a relay note names a message it has.
func (d *Deliverer) Handed(ctx context.Context, p Plugin, chief agents.Agent, m Message, note string) error {
	sess, err := d.session(ctx, p, chief)
	if err != nil {
		return err
	}
	_, err = d.agents.AddChatMessage(ctx, agents.ChatMessage{AgentID: chief.ID, SessionID: sess.ID, Role: "user", PluginMessageID: m.ID,
		Content: RenderMessage(p, m, d.routing, Hints{}, Retry{Now: time.Now()}, d.ToolsFor(ctx, chief)) + "\n\n" + note})
	return err
}

// Note records note, muster's own words about something of p's, in chief's conversation:
// what its owner reads there. A Claude Code chief's own program never reads it.
func (d *Deliverer) Note(ctx context.Context, p Plugin, chief agents.Agent, note string) error {
	sess, err := d.session(ctx, p, chief)
	if err != nil {
		return err
	}
	_, err = d.agents.AddChatMessage(ctx, agents.ChatMessage{AgentID: chief.ID, SessionID: sess.ID, Role: "user", Content: note})
	return err
}

// messageReasons are the pending reasons about ONE message (its plugin, its
// row, its own delivery mark), not about the chief: DeliverQueued goes on to
// the next message past them.
// not_owners_chief is the CHIEF's (round 2): a chief that is not the
// plugin's owner's is not the owner's for the next message either.
var messageReasons = map[string]bool{"plugin_unreadable": true, "plugin_revoked": true, "message_unreadable": true,
	"begin_failed": true}

// DeliverQueued attempts msgs in order to chief, stopping at the first
// attempt left pending for a reason about the CHIEF (busy, not running, no
// chief, its claim held …): the next caller tries again. A message settled
// either way, or left pending for a reason of its own (messageReasons), never
// stops the ones behind it.
func (d *Deliverer) DeliverQueued(ctx context.Context, msgs []Message, chief agents.Agent) {
	for _, m := range msgs {
		if r := d.Deliver(ctx, m.PluginID, m.ID, chief); r.Outcome == OutcomePending && !messageReasons[r.Reason] {
			return
		}
	}
}

// DeliversOnHosts reports whether a chief on a host is delivered to
// (DelivererConfig.HostTurn is set).
func (d *Deliverer) DeliversOnHosts() bool { return d != nil && d.hostTurn != nil }

// HostTurnLimit is DelivererConfig.HostTurnLimit (0: none).
func (d *Deliverer) HostTurnLimit() int {
	if d == nil {
		return 0
	}
	return d.hostLimit
}

// ToolsFor is chief's restricted tool set (DelivererConfig.Tools), or nil.
func (d *Deliverer) ToolsFor(ctx context.Context, chief agents.Agent) ChiefTools {
	if d.tools == nil {
		return nil
	}
	return d.tools(ctx, chief)
}

// attempted counts a pending attempt on the message and returns it.
func (d *Deliverer) attempted(parent context.Context, messageID int64, reason string) Result {
	bctx, bcancel := context.WithTimeout(context.WithoutCancel(parent), bookkeepingTimeout)
	defer bcancel()
	if err := d.store.RecordAttempt(bctx, messageID); err != nil {
		d.log.Printf("plugins: message %d: count the attempt: %v", messageID, err)
	}
	d.log.Printf("plugins: message %d left queued: %s", messageID, reason)
	return pending(reason)
}

// session is the chief chat session p's messages are delivered into.
//
// 🔴 IT IS THE CHIEF'S DEFAULT SESSION (agents.SessionRuntimeStore, migration
// 0030) — one conversation for every plugin and for `chief ask`, on whatever
// runtime the owner made the default. It is recorded as p's chief session too,
// because a routed message handed back to the chief goes to the session p
// records (session_routes.go), and that must be the one its delivery went to.
//
// ⚠ NOT GATED ON MUSTER_CHIEF_SESSION_RUNTIMES. That flag draws the runtime
// picker; this routing applies on every store with the 0030 half, flag or no
// flag (the operator's "one pinned default session" decision).
//
// A store without the 0030 half keeps the earlier rule: a session dedicated to
// p — the recorded one while it still belongs to this chief, else a new one
// (recorded for next time), titled by the first turn's first line, which begins
// with p's label.
func (d *Deliverer) session(ctx context.Context, p Plugin, chief agents.Agent) (agents.ChatSession, error) {
	if st, ok := d.agents.(agents.SessionRuntimeStore); ok {
		var s agents.ChatSession
		var err error
		if d.primary != nil {
			s, err = d.primary(ctx, chief)
		} else {
			s, err = st.DefaultSession(ctx, chief.ID, chief.Name)
		}
		if err != nil {
			return agents.ChatSession{}, err
		}
		if p.ChiefAgentID == nil || *p.ChiefAgentID != chief.ID || p.ChiefSessionID == nil || *p.ChiefSessionID != s.ID {
			if err := d.store.SetChiefSession(ctx, p.ID, chief.ID, s.ID); err != nil {
				d.log.Printf("plugins: plugin %d: record its chief session: %v", p.ID, err)
			}
		}
		return s, nil
	}
	if p.ChiefAgentID != nil && *p.ChiefAgentID == chief.ID && p.ChiefSessionID != nil {
		if s, err := d.agents.GetSession(ctx, *p.ChiefSessionID); err == nil && s.AgentID == chief.ID {
			return s, nil
		}
	}
	s, err := d.agents.CreateSession(ctx, chief.ID, chief.Name)
	if err != nil {
		return agents.ChatSession{}, err
	}
	if err := d.store.SetChiefSession(ctx, p.ID, chief.ID, s.ID); err != nil {
		d.log.Printf("plugins: plugin %d: record its chief session: %v", p.ID, err)
	}
	return s, nil
}

// personallyOwnedBy reports whether owner is p's own (personal) owner: never
// true for a server app, which has none.
func personallyOwnedBy(p Plugin, owner int64) bool {
	o, ok := p.PersonalOwner()
	return ok && o == owner
}
