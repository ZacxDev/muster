package api

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
)

// ---------------------------------------------------------------------------
// A SESSION THAT ASKS BEFORE IT ACTS FOR ITS OWNER (operator decision): on EVERY
// machine, an opencode or Codex session's call of a tool that acts for the owner,
// on others or outside muster files the step-up gate's confirmation card
// (hostStepUpGate) and runs nothing until the owner confirms it. Claude Code
// sessions keep the gate's own rule, by machine.
//
// 🔴 ONE RULE, FROM THE RUNTIME TABLE, STRICT BY DEFAULT: asksBeforeActing reads
// mirror.RuntimeSpec.ActsUnasked, which only Claude Code sets, so a runtime added
// later asks. And the tools are an allow-list (noTapTools): one that is not in it
// asks, so a tool added later does too.
//
// 🔴 THE RUNTIME IS MUSTER'S OWN READING, NEVER THE CALL'S WORD: the session key the
// host bound the call to and this server's listing of that host confirmed
// (mirrorSessionOf). A call that names a Claude Code session and whose host could
// not find the caller in that session's process (toolCaller.unproven) is not taken
// for Claude Code.
// ---------------------------------------------------------------------------

// asksBeforeActing reports whether c's calls of a tool that acts for the owner need
// the owner's tap on every machine.
func (c toolCaller) asksBeforeActing() bool { return c.unproven || !c.runtime().ActsUnasked }

// runtime is the runtime of the session c names: Claude Code's unless it is keyed as
// another's.
func (c toolCaller) runtime() mirror.RuntimeSpec {
	rt, _, named := mirror.AgentMCPCaller(c.asker.MirrorSession)
	if !named {
		rt, _ = mirror.LookupRuntime(mirror.RuntimeClaude)
	}
	return rt
}

// noTapTools is every mirror door tool such a session runs without a tap: its own
// asks, record and pages, the owner's local board, and reads. 🔴 A TOOL NOT HERE
// NEEDS ONE. TestEveryMirrorToolsTapIsDecided pins the whole door.
var noTapTools = map[string]bool{
	attentionAskTool: true, attentionWaitTool: true, attentionCancelTool: true, chiefAskTool: true, notifyOwnerTool: true,
	trackTaskTool: true, agentReportDoneTool: true, taskAttachTool: true, tasksListTool: true, taskGetTool: true,
	// Its own pages. A NEW public link always asks the owner (pageShareGoesLive),
	// with the link's own card, and so does a capability; a change to a page
	// already shared does not. A shared page shows another page only if that one has
	// a live link of its own (embedView.linkTo), so linking one publishes nothing.
	pageCreateTool: true, pageUpdateTool: true, pageGetTool: true, pageListTool: true, pageDataPutTool: true, pageResponsesTool: true,
	pageShareRequestTool: true, pageCapsRequestTool: true, pageLinkRevokeTool: true, pageAssetUploadTool: true, pageAssetDeleteTool: true,
	// Reads.
	agentsListTool: true, connectorRequestsListTool: true, pluginDraftsListTool: true, pluginOutboundBatchGetTool: true,
	pluginRequestsListTool: true, pluginMessagesListTool: true, pluginContentSetsGetTool: true, sessionRouteAnswersTool: true,
	fleetViewTool: true, fleetSearchTool: true, fleetFocusHistoryTool: true,
	// Asking the Lander lands nothing by itself: tests and two reviewers decide,
	// and the owner can hold any change (lander_tools.go).
	landRequestTool: true, landStatusTool: true,
	// Holds a start and starts nothing: dispatch_approve is the decision.
	dispatchRequestTool: true,
}

// upstreamTaskTools write to a task: on one an outside tracker owns, muster passes
// the write on to it (task_ref_queue.go), which needs a tap; on any other it stays
// in muster and needs none (tapOnTaskWrite).
var upstreamTaskTools = map[string]string{
	taskCommentTool:   "comment, as you, on a task that belongs to an outside tracker",
	taskSetStatusTool: "change, as you, the status of a task that belongs to an outside tracker",
}

// tapTools is what a card says of each tool that only such a session's owner is
// asked about: beside hostStepUpTools, which a covered machine's Claude Code session
// asks about too.
var tapTools = map[string]string{
	sessionRouteTool:                 "send a request to your other sessions as you",
	chiefRestartTool:                 "restart your chief",
	pluginDraftRetryTool:             "send again a draft you approved, whose last try sent nothing",
	pluginContentEntryVetoTool:       "stop one of your scheduled posts",
	pluginContentSetSuspendTool:      "suspend one of your content sets",
	pluginContentTemplateSuspendTool: "suspend one of your message templates",
	taskCommentTool:                  upstreamTaskTools[taskCommentTool],
	taskSetStatusTool:                upstreamTaskTools[taskSetStatusTool],
}

// stepUpAsks is what a confirmation card says tool name asks to do, and whether a
// call of it by such a session (asks) or any (hostStepUpTools) can file one.
func stepUpAsks(name string, asks bool) (string, bool) {
	if what, ok := hostStepUpTools[name]; ok {
		return what, true
	}
	if !asks || noTapTools[name] {
		return "", false
	}
	if what, ok := tapTools[name]; ok {
		return what, true
	}
	return "run " + name + " as you", true
}

// stepUpCardTool reports whether tool name can be a confirmation card's.
func stepUpCardTool(name string) bool {
	_, gated := hostStepUpTools[name]
	_, tap := tapTools[name]
	return gated || tap
}

// localTaskOnly marks a task write that must not be passed on to an outside tracker.
type localTaskOnlyKey struct{}

// tapOnTaskWrite is c's task write: ok true with its answer when it needs no tap (it
// ran, on a task of muster's own) or may not run at all; ok false when it needs one.
//
// 🔴 A TASK THAT BECOMES AN OUTSIDE TRACKER'S AFTER THIS READ IS NOT WRITTEN: the
// write runs marked local-only, and queueIfReference refuses a marked one.
func (s *Server) tapOnTaskWrite(ctx context.Context, c toolCaller, name, args string) (string, bool) {
	var in struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal([]byte(orEmptyJSON(args)), &in)
	if bad := s.scopedTask(ctx, c, in.ID); bad != "" {
		return bad, true
	}
	n, err := s.ext.Notes.Get(ctx, in.ID)
	if err != nil {
		return s.taskErr(in.ID, err, "read"), true
	}
	if n.IsReference() {
		return "", false
	}
	return s.dispatchCallerTool(context.WithValue(ctx, localTaskOnlyKey{}, true), c, name, args)
}

// tapNobodyCanGive is why no card is filed for c's call: nobody could confirm it.
// "" when somebody can.
func (s *Server) tapNobodyCanGive(ctx context.Context, c toolCaller, name string) string {
	who := aRuntimesSession(c.asker.MirrorSession)
	if c.unproven {
		who = "a caller muster could not match to the " + sessionRuntimeWord(c.asker.MirrorSession) + " session it names"
	}
	if p, _ := authz.From(ctx); p.Team {
		return name + " from " + who + " needs a person's confirmation, and a team's machine has nobody to give it: do it in muster's web UI"
	}
	phone, err := s.stepUpPhonePaired(ctx)
	if err != nil {
		s.logger.Printf("step-up: read the owner's phones: %v", err)
		return name + " from " + who + " needs your owner's confirmation, and muster could not check how they would give it; nothing was done, try again"
	}
	if !phone && !s.passkeysServed(ctx) {
		return name + " from " + who + " needs your owner's confirmation, and they have no way to give it yet: no paired phone, and no passkeys on this server. " +
			"Nothing was done. Tell your owner to pair the muster app (Account, Devices), or to do this themselves in muster"
	}
	return ""
}

// aRuntimesSession is "a Codex session", "an opencode session": key's runtime.
func aRuntimesSession(key string) string {
	word := sessionRuntimeWord(key)
	if strings.ContainsRune("aeiou", rune(word[0])) {
		return "an " + word + " session"
	}
	return "a " + word + " session"
}

// ---------------------------------------------------------------------------
// THE CHIEF AS SUCH A SESSION (chief_host.go; docs/design/codex-first-class.md, "The
// chief, officers and the update agent"). Claude Code's chief runs its tools with no
// card, since its owner chose the machine (hostChiefStepUpExempt). A Codex one asks
// before each tool that acts for its owner, by the same strict rule as above.
// ---------------------------------------------------------------------------

// chiefNoTapTools is every chief-only tool such a chief runs without a tap: reads, what
// waits on the owner by itself, and the answer to a session that asked the chief. 🔴 A
// CHIEF TOOL NOT HERE NEEDS ONE. TestEveryChiefToolsTapIsDecided pins the set.
var chiefNoTapTools = map[string]bool{
	// Reads.
	"fleet_list": true, "focus_search": true, "fleet_find": true, "sessions_overview": true, "session_context": true, "session_arc": true,
	"session_cairn_search": true, "user_messages": true, "fleet_report": true, "repos_list": true, attentionListTool: true,
	"chief_officers_list": true, "chief_officer_read": true,
	// Each puts something in front of the owner, and does nothing without their answer.
	askOwnerTool: true, "task_create_gated": true, "reply_draft": true, "routing_rule_propose": true, "task_route_attention": true,
	chiefSlotsCardTool: true, "succession_propose": true, "end_session_propose": true, "chief_officer_confirm_card": true,
	// The start's own approval card is the tap: for such a chief it is always raised
	// (ownersCardOnly).
	agentDispatchTool: true,
	// The chief's own work: a message it was given needs nothing, and the answer to a
	// session's question to it, which only that session reads.
	"plugin_message_settle": true, "answer_session_question": true,
}

// chiefTapTools is what a card says of each other one.
var chiefTapTools = map[string]string{
	"officer_spawn_share":    "lend one of your officers' windows to a team, or take it back",
	"session_rename":         "rename one of your sessions",
	"route_to_session":       "send a request to one of your sessions",
	"route_many":             "send a request to several of your sessions",
	"call_invite":            "invite one of your sessions to a call",
	"task_forward":           "send a task to the agent working on it",
	"chief_officer_message":  "send a message to one of your officers",
	"chief_officer_control":  "pause, resume or start one of your officers",
	"chief_officer_schedule": "change when one of your officers works",
}

// chiefStepUpAsks is what a card says a chief tool asks to do, and whether a chief that
// asks before it acts needs one.
func chiefStepUpAsks(name string) (string, bool) {
	if chiefNoTapTools[name] {
		return "", false
	}
	if what, ok := chiefTapTools[name]; ok {
		return what, true
	}
	return "run " + name + " as your chief", true
}

// chiefHasNoTurnFor reports whether the chief's call says that its owner asked for it in a
// turn they typed (owner_asked), and there is none: the tool then refuses it, confirmed
// or not. A chief on a machine has no such turn, since its owner types in its window.
func (s *Server) chiefHasNoTurnFor(ctx context.Context, chief agents.Agent, name, args string) bool {
	if name != routeToSessionToolName && name != routeManyToolName {
		return false
	}
	var in struct {
		OwnerAsked bool `json:"owner_asked"`
	}
	if json.Unmarshal([]byte(orEmptyJSON(args)), &in) != nil || !in.OwnerAsked {
		return false
	}
	_, why := s.ownerTurnFor(ctx, chief)
	return why != ""
}

// chiefStepUp files the confirmation card for the chief's call of name.
func (s *Server) chiefStepUp(ctx context.Context, host string, c toolCaller, name, args, what string) string {
	if why := s.tapNobodyCanGive(ctx, c, name); why != "" {
		return toolErr("%s", why)
	}
	c.asker.Label = ChiefDisplayName // who asks, as its owner knows it
	return s.fileStepUp(ctx, host, c, stepUpCall{name: name, args: args, what: what, say: stepUpDetailsWhy, log: "the chief's own",
		why: "Your chief runs as " + c.runtime().Kind + ", and muster asks you before it does this"})
}

// stepUpConfirmedKey marks a call its owner confirmed on its card (runStepUpTool).
type stepUpConfirmedKey struct{}

func stepUpConfirmed(ctx context.Context) bool { return ctx.Value(stepUpConfirmedKey{}) != nil }

// ownersCardOnlyKey marks a chief's call under which nothing but the owner's answer on
// a card starts an agent: not a turn they typed, nor their own task.
type ownersCardOnlyKey struct{}

func withOwnersCardOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownersCardOnlyKey{}, true)
}

func ownersCardOnly(ctx context.Context) bool { return ctx.Value(ownersCardOnlyKey{}) != nil }
