package api

import (
	"context"
	"encoding/json"
	"strings"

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
func (c toolCaller) asksBeforeActing() bool {
	rt, _, named := mirror.AgentMCPCaller(c.asker.MirrorSession)
	if !named {
		rt, _ = mirror.LookupRuntime(mirror.RuntimeClaude)
	}
	return c.unproven || !rt.ActsUnasked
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
		who = "a caller muster could not match to the Claude Code session it names"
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
