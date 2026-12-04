package api

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/provision"
)

// ---------------------------------------------------------------------------
// chief_restart: THE OPERATOR RESTARTS THEIR OWN CHIEF FROM THEIR OWN MIRRORED
// CLAUDE CODE SESSION.
//
// Operator ask: "wire the mcp so this can be done more easily". After a
// release, the chief keeps running the image and tool set it was started on
// until it is restarted; until this tool that was a browser-only flow (the
// agent page's Stop, then Start). On agent_destroy's pattern:
//
//   - LISTED ONLY on the mirror door (mirror_mcp.go's mirrorTools) and
//     DISPATCHED only there (handleMirrorMCP's own switch, like chief_ask and
//     route_reply — never dispatchCallerTool, which a gateway agent reaches
//     naming any tool), so no dispatched agent, the chief included, can call
//     it; and the handler refuses every caller that is not a mirrored session
//     besides.
//   - 🔴 IT TAKES NO AGENT. It restarts the CALLING OWNER'S chief, resolved by
//     resolveChief (the rule chiefAgent uses: the lowest-id agent labelled
//     "chief") over the owner's OWN agents (ownedBy) — so even with row-level
//     security rolled back, another owner's chief, or any agent that is not the
//     chief, cannot be named or reached. An owner whose chief is turned off
//     (chief_toggle.go) or who has none is refused.
//   - 🔴 THE SAME CODE PATH AS THE BROWSER: agentStartRefusal — the agent
//     page's Start refusal, one function for both doors — is checked first (so
//     a start that would be refused never begins with a stop); then the agent
//     page's Stop (clearAgentWork, Provisioner.Stop) and Start
//     (Provisioner.Start): the provisioner methods ARE the lifecycle
//     (agentprovision.Adapter: the spec re-apply, the status writes, the
//     kickoff provenance), so nothing of theirs is re-implemented here. Unlike
//     the browser, which answers at once and runs them in the background, this
//     door runs them in order and waits. The browser's Stop/Start are NOT step-up gated
//     (requireSession only; docs/sending-and-step-up.md gates mirrored typing,
//     not agent lifecycle), so this door is no bypass of a fresh sign-in.
//   - 🔴 NOT STEP-UP GATED, ON ANY MACHINE (operator decision "fully
//     ungated"; host_stepup.go, hostStepUpExempt): from a machine whose
//     other owner-authority calls are phone confirmation cards (one that
//     starts agents for the chief, runs a host officer, or a remote caller)
//     it runs at once, force included. The accepted risk — any process of
//     that machine's user can restart the chief and cut a turn off — is
//     stated at its exemption.
//   - 🔴 REFUSED WHILE THE CHIEF IS MID-TURN unless force. The browser's Stop
//     cuts a turn off without asking; this tool asks the same two questions
//     replaceChief does (chief_replace.go): the chief's SESSION CLAIM (a plugin
//     delivery, a kickoff, a memo turn) and its TURN GATE (an operator's chat
//     turn). Both are HELD through the restart when taken, so no turn starts
//     on a pod that is about to stop. force skips the refusal — exactly the
//     browser Stop's behaviour — and holds whichever of the two it could take.
//     🔴 force overrides a TURN only: a claim or gate held by another
//     chief_restart or a chief replacement is refused whatever force says
//     (KickoffClaimHolder names the claim's holder; turnGate.closeFor refuses
//     a second closure).
//   - It WAITS, bounded by chiefRestartWait, for the chief — its row re-read
//     on every poll — to be observed running and ready on a NEW pod (when there
//     was one before; with no before reading it says the pod is unconfirmed), and
//     reports the pod and the image its application container runs. It
//     REPORTS that image and does not compare it with MUSTER_AGENT_CC_IMAGE:
//     that check stays the operator's (muster-ops chief-restart).
//
// ⚠ NO AUDIT ROW, LIKE agent_destroy AND THE BROWSER'S Stop/Start (none of
// which writes one): the restart's provenance — the host the mirror token
// proves and the session the caller named — and its outcome are in muster's
// server log.
// ---------------------------------------------------------------------------

const chiefRestartTool = "chief_restart"

// chiefRestartMirrorOnly is chief_restart's refusal of a caller that is not a
// mirrored session.
const chiefRestartMirrorOnly = "chief_restart is available only to your owner's own mirrored Claude Code sessions"

// chiefRestartWait bounds how long the call waits for the restarted chief to
// be observed running; chiefRestartPoll is how often it looks. Vars so a test
// can shorten them.
var (
	chiefRestartWait = 4 * time.Minute
	chiefRestartPoll = 2 * time.Second
)

// chiefRestartReadBound bounds each instance read the tool makes.
const chiefRestartReadBound = 15 * time.Second

// chiefRestartOpBound is the longest one Provisioner.Stop or Start may run: the
// lifecycle adapter bounds each operation by agentprovision.DefaultOpTimeout
// (TestChiefRestartClaimOutlivesTheRestart pins that this is not shorter).
const chiefRestartOpBound = 5 * time.Minute

// The session-claim owner prefixes of the two operations that stop the chief's
// pod or delete its row. A claim held under either is NOT a turn, so force
// never overrides it (toolChiefRestart).
const (
	chiefRestartClaimPrefix = "chief-restart/"
	chiefReplaceClaimPrefix = "chief-replace/"
)

// chiefRestartClaimTTL is the session claim the restart holds, sized from the
// restart's own worst case: the Stop and the Start (each up to
// chiefRestartOpBound), the instance read before them, and the wait with its
// reads, plus a minute. The claim is released on every exit; the TTL is the
// backstop for a process that dies mid-restart, and a TTL shorter than the
// worst case would let a delivery claim the chief while it is still being
// restarted. A func because chiefRestartWait is a var.
func chiefRestartClaimTTL() time.Duration {
	return 2*chiefRestartOpBound + chiefRestartReadBound + chiefRestartWait + chiefRestartReadBound + time.Minute
}

// chiefRestartToolDef is the mirrored sessions' chief_restart.
func chiefRestartToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: chiefRestartTool,
		Description: "Restart your owner's chief agent ON YOUR OWNER'S BEHALF — use it only when your owner asked you to (typically " +
			"after a muster release, so the chief runs the new image and tool set). It is the same as Stop then Start on the chief's " +
			"agent page: the pod is scaled down and started again from its current spec (a chief on one of your owner's machines: its " +
			"window is closed and muster starts it again in a new one). It restarts only your owner's own chief and " +
			"takes no agent. It waits (up to a few minutes) for the chief to be running again and returns the pod before and after " +
			"and the image each runs. It is refused while the chief is " +
			"mid-turn (a message being delivered, or a chat turn) unless force is true, which cuts that turn off as Stop does.",
		Parameters: objSchema(map[string]any{
			"force": map[string]any{"type": "boolean", "description": "Restart even when the chief is mid-turn, cutting that turn off. Default false."},
		})}
}

// chiefRestartOn reports whether chief_restart is offered: it needs the agent
// store and a provisioner, or the chief on a host (MUSTER_CHIEF_RUNTIME=host,
// whose restart closes its window: toolChiefRestartOnHost).
func (s *Server) chiefRestartOn() bool {
	return s.ext.Agents != nil && (s.ext.Provisioner != nil || s.hostChiefOn())
}

// chiefRestartSide is one side (before or after) of a restart as the result
// reports it.
type chiefRestartSide struct {
	Status string `json:"status"`
	Pod    string `json:"pod,omitempty"`
	Ready  bool   `json:"ready"`
	Image  string `json:"image,omitempty"`
}

// sideOf is agent a's side as idx shows it; observed is false when live state
// could not be read (a nil index), and the side is then the stored status.
func sideOf(a agents.Agent, idx map[string]*provision.Instance) (side chiefRestartSide, observed bool) {
	side.Status = liveStatusIndexed(a, idx)
	if idx == nil {
		return side, false
	}
	if inst := idx[a.Name]; inst != nil {
		side.Pod, side.Ready, side.Image = inst.InstanceID, inst.Ready, inst.Image
	}
	return side, true
}

// toolChiefRestart is chief_restart.
func (s *Server) toolChiefRestart(ctx context.Context, c toolCaller, arguments string) string {
	if why := s.ownersOwnSession(ctx, c); why != "" {
		if why == notAMirroredSession {
			return toolErr("%s", chiefRestartMirrorOnly)
		}
		return toolErr("%s", why)
	}
	var in struct {
		Force bool `json:"force"`
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(orEmptyJSON(arguments))))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return toolErr("arguments are {force?}; chief_restart takes no agent — it restarts your owner's own chief")
	}
	if s.ext.Agents == nil {
		return toolErr("this deployment has no agent provisioner wired, so it cannot restart the chief")
	}
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return toolErr("the chief could not be read")
	}
	owner := p.UserID
	list, err := s.ext.Agents.List(ctx)
	if err != nil {
		s.logger.Printf("chief_restart: list agents: %v", err)
		return toolErr("the chief could not be read; nothing was restarted")
	}
	// 🔴 THE OWNER GUARD: the chief is resolved among the CALLER'S OWN agents
	// only. Row-level security already scopes the list; this is the same rule
	// stated again, so a list that is not scoped (RLS rolled back) still cannot
	// hand this owner another owner's chief.
	chief, found := resolveChief(ownedBy(list, owner))
	if !found {
		return toolErr("your owner has no chief (no agent labelled %q); nothing was restarted", ChiefDisplayName)
	}
	switch on, err := s.chiefOn(ctx, owner, list); {
	case err != nil:
		s.logger.Printf("chief_restart: read the chief switch of %d: %v", owner, err)
		return toolErr("could not read whether your owner's chief is on; nothing was restarted")
	case !on:
		return toolErr("your owner's chief %s is turned off; nothing was restarted — turn it on from muster first", chief.Name)
	}
	// A chief on a host (chief_host_turns.go, three components PR 5b): its
	// window is closed and the reconciler starts it again; no provisioner.
	if !chief.Provisioned() {
		return s.toolChiefRestartOnHost(ctx, owner, chief, in.Force)
	}
	// 🔴 THE PROVISIONER BARRIER FOR THIS DOOR, IN ITS OWN BODY: it is not a
	// lifecycle route (requireLifecycleProvisioner), and provisioner_seam_test.go's
	// walk looks for the nil check beside the calls below.
	if s.ext.Provisioner == nil {
		return toolErr("this deployment has no agent provisioner wired, so it cannot restart the chief")
	}
	if why := s.agentStartRefusal(ctx, chief); why != "" {
		return toolErr("the chief %s could not be started again (%s), so it was not stopped; nothing was restarted", chief.Name, why)
	}

	// MID-TURN: the session claim, then the turn gate, as replaceChief takes them.
	claimOwner := chiefRestartClaimPrefix + randomHex(6)
	claimed, err := s.ext.Agents.ClaimKickoff(ctx, chief.ID, claimOwner, chiefRestartClaimTTL())
	if err != nil {
		s.logger.Printf("chief_restart: claim %s: %v", chief.Name, err)
		return toolErr("could not check whether the chief is mid-turn; nothing was restarted")
	}
	if claimed {
		defer func() {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_ = s.ext.Agents.ReleaseKickoffClaim(rctx, chief.ID, claimOwner)
		}()
	} else {
		// 🔴 WHO HOLDS IT DECIDES WHAT force MAY DO. A delivery, a kickoff or a
		// memo turn is a TURN, which force cuts off as the browser's Stop would.
		// Another chief_restart or a chief replacement is not a turn: it is
		// stopping the pod or deleting the row right now, and a forced restart
		// over it would race it (and, before turnGate.closeFor, reopen its gate
		// early). Refused whatever force says.
		holder, err := s.ext.Agents.KickoffClaimHolder(ctx, chief.ID)
		if err != nil {
			s.logger.Printf("chief_restart: read the claim holder of %s: %v", chief.Name, err)
			return toolErr("could not check whether the chief is mid-turn; nothing was restarted")
		}
		switch {
		case strings.HasPrefix(holder, chiefRestartClaimPrefix):
			return toolErr("the chief %s is already being restarted (another chief_restart is running); nothing was restarted — "+
				"retry when it finishes", chief.Name)
		case strings.HasPrefix(holder, chiefReplaceClaimPrefix):
			return toolErr("the chief %s is being replaced right now (a chief replacement is running); nothing was restarted — "+
				"retry when it finishes", chief.Name)
		case !in.Force:
			return toolErr("the chief %s is mid-turn (a plugin message, its kickoff or a memo is being delivered to it); nothing was "+
				"restarted — retry when it finishes, or pass force:true to cut the turn off as Stop does", chief.Name)
		}
	}
	gated, why := s.turns.closeFor(chief.ID)
	switch {
	case gated:
		defer s.turns.reopen(chief.ID)
	case why == gateClosed:
		// Another restart or a replacement owns the gate (closeFor: one owner);
		// force does not override it, for the reason above.
		return toolErr("the chief %s is being restarted or replaced right now; nothing was restarted — retry when it finishes", chief.Name)
	case !in.Force:
		return toolErr("a chat turn to the chief %s is running; nothing was restarted — retry when it finishes, or pass "+
			"force:true to cut the turn off as Stop does", chief.Name)
	}
	forced := in.Force && (!claimed || !gated)

	beforeIdx := s.instanceIndexWithin(ctx, chiefRestartReadBound)
	before, beforeObserved := sideOf(chief, beforeIdx)
	from := c.asker.MirrorHost + "/" + c.asker.MirrorSession
	s.logger.Printf("agents: restart of the chief %d (%s) started by the operator via MCP from %s (mid-turn force: %v)", chief.ID, chief.Name, from, forced)

	// The stop and the start outlive the request (a caller that goes away must
	// not leave the chief stopped half-way) but keep its principal.
	opCtx := context.WithoutCancel(ctx)
	// The agent page's Stop, step for step (handleAgentStop): its work report is
	// forgotten (a stopped pod cannot post its own clear), then the provisioner
	// scales it to zero.
	s.clearAgentWork(chief.ID)
	if err := s.ext.Provisioner.Stop(opCtx, chief.ID); err != nil {
		s.logger.Printf("agents: restart of the chief %d (%s) via MCP from %s: stop: %v", chief.ID, chief.Name, from, err)
		// Stop can fail AFTER scaling to zero (writing the stopped status), so
		// the pod may well be down: say so rather than "not stopped".
		return toolErr("stopping the chief %s failed (%v); it may be stopped — check its agent page. It was not started again", chief.Name, err)
	}
	// The agent page's Start (handleAgentStart; its refusal was checked above).
	if err := s.ext.Provisioner.Start(opCtx, chief.ID); err != nil {
		s.logger.Printf("agents: restart of the chief %d (%s) via MCP from %s: start: %v", chief.ID, chief.Name, from, err)
		return toolErr("the chief %s was STOPPED but could not be started again (%v); start it from its agent page", chief.Name, err)
	}

	started := time.Now()
	after, observed := s.awaitChiefRunning(ctx, chief, before.Pod)
	waited := time.Since(started).Round(100 * time.Millisecond)
	out := map[string]any{"agent_id": chief.ID, "agent": chief.Name, "before": before, "after": after}
	if forced {
		out["forced"] = true
	}
	if !observed || after.Status != agents.StatusRunning || !after.Ready || (before.Pod != "" && after.Pod == before.Pod) {
		s.logger.Printf("agents: restart of the chief %d (%s) via MCP from %s: not confirmed running after %s (status %s, pod %q, was %q)",
			chief.ID, chief.Name, from, waited, after.Status, after.Pod, before.Pod)
		return toolErr("the chief %s was stopped and started, but was not seen running on a new pod after waiting %s: status %s, pod %q "+
			"(before: %s, pod %q); check its agent page", chief.Name, waited, after.Status, after.Pod, before.Status, before.Pod)
	}
	out["restarted"] = true
	// 🔴 WITHOUT A BEFORE READING THE NEW POD IS UNCONFIRMED. The wait judged
	// "a pod other than the one before" against nothing, so a listing that
	// still shows the OLD pod would pass. The chief is running and ready; that
	// it is a new pod is not claimed.
	if !beforeObserved {
		out["new_pod_confirmed"] = false
		out["note"] = "the chief's pod before the restart could not be read, so the pod after it is not confirmed to be a new one"
	}
	s.logger.Printf("agents: restart of the chief %d (%s) via MCP from %s: running on pod %s (was %q, read before: %v), image %q",
		chief.ID, chief.Name, from, after.Pod, before.Pod, beforeObserved, after.Image)
	return toolJSON(out)
}

// awaitChiefRunning reads the chief until it is running and ready on a pod
// other than prevPod (any pod when prevPod is ""), its new pod reports an
// error, chiefRestartWait passes, or ctx ends. It returns the last side read
// and whether live state was observed on that read.
//
// 🔴 EACH POLL RE-READS THE AGENT ROW. The status is agents.ComputeStatus over
// the row AND the instance, and a stored `error` wins over any instance — so
// judging from the row read before the Stop answered `error` for a chief that
// had been errored, on the first poll, and the restart that had just cleared
// it (the Stop writes stopped, the Start provisioning/running) was reported
// failed after ~0s. A row read that fails counts as not observed.
//
// ⚠ AN ERROR ENDS THE WAIT EARLY ONLY WHEN THE NEW POD SHOWS IT (a crash loop,
// an image that will not pull, a failed phase on a pod other than prevPod). A
// stored `error` alone keeps waiting: the instance is the evidence.
func (s *Server) awaitChiefRunning(ctx context.Context, chief agents.Agent, prevPod string) (chiefRestartSide, bool) {
	deadline := time.Now().Add(chiefRestartWait)
	for {
		var side chiefRestartSide
		observed := false
		if row, err := s.ext.Agents.Get(ctx, chief.ID); err == nil {
			idx := s.instanceIndexWithin(ctx, chiefRestartReadBound)
			side, observed = sideOf(row, idx)
			if observed && side.Status == agents.StatusRunning && side.Ready && side.Pod != "" && side.Pod != prevPod {
				return side, true
			}
			if inst := idx[row.Name]; observed && inst != nil && inst.InstanceID != "" && inst.InstanceID != prevPod &&
				agents.InstanceFailed(inst) {
				return side, true
			}
		} else {
			s.logger.Printf("chief_restart: re-read the chief %d: %v", chief.ID, err)
			side.Status = chief.Status
		}
		if !time.Now().Before(deadline) {
			return side, observed
		}
		select {
		case <-ctx.Done():
			return side, observed
		case <-time.After(chiefRestartPoll):
		}
	}
}
