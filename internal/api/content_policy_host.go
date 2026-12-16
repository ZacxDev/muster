package api

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// A POLICY'S TRUSTED HOST AND AUTO-START (internal/plugins
// content_policy_host.go; docs/plugins.md "Auto-approval policies").
//
//   - THE LAUNCH TOKEN. When muster itself launches a host dispatch for an
//     officer's hand-off (agent_dispatch carrying the hand-off origin, which
//     only fileHandoffCard, completeHandoffCard and startHandoffByPolicy set)
//     to a host an ENABLED policy trusts for that officer, it mints a token
//     bound to THAT host_dispatches row and sends it in the spawn request
//     alone (contentTokenForLaunch). The host hands it into the launched
//     session's environment (mirror.ContentTokenEnv). requireContentAuthor
//     resolves it back to the row; the row's task and its hand-off say who
//     authored the set. No other session on that host gets one: muster
//     launched none for it.
//
//   - AUTO-START. officer_task_handoff with target host/<trusted host>/claude
//     in the policy's auto_start_repo, from the policy's authoring officer,
//     starts with no card when the policy is enabled with auto_start and its
//     weekly cap is not reached (plugins.ClaimHandoffAutoStart, under the
//     policy's row lock). The start is agent_dispatch's, every guard and cap
//     of a start running; the officer rule admits it only when the stored
//     claim and policy still hold (autoStartAdmits). A start it did not make
//     releases the claim and files the owner's card, as ever. The owner is
//     pushed an FYI per start (notifyAutoStarted); disabling the policy stops
//     the next one.
// ---------------------------------------------------------------------------

// contentTokenForLaunch is the launch token for host dispatch hd (target t,
// task taskID), or "" — every spawn but an officer's hand-off to a host an
// enabled policy trusts for that officer, a claude one. A failure to mint is
// logged and the spawn goes on without one (its sets then wait for the owner).
func (s *Server) contentTokenForLaunch(ctx context.Context, hd plugins.HostDispatch, t hostTarget, taskID int64, onTask bool) string {
	ho, ok := handoffOriginOf(ctx)
	ps, okStore := s.contentStore()
	if !ok || !okStore || !onTask || taskID <= 0 || t.Runtime != mirror.SpawnRuntimeClaude || ho.TaskID != taskID {
		return ""
	}
	tok, err := ps.MintContentAuthorToken(ctx, hd.ID, taskID, ho.Officer, t.Host)
	if err != nil {
		s.logger.Printf("plugins: host dispatch %d: mint its content-author token: %v", hd.ID, err)
		return ""
	}
	if tok != "" {
		s.logger.Printf("plugins: host dispatch %d on %s: content-author token minted for %s's hand-off of task %d", hd.ID, t.Host, ho.Officer, taskID)
	}
	return tok
}

// autoStartKey carries, on the agent_dispatch call startHandoffByPolicy
// makes, the policy that claimed the hand-off. It is a CLAIM to check, never
// the say-so: autoStartAdmits re-reads the rows.
type autoStartKey struct{}

func withAutoStart(ctx context.Context, policyID int64) context.Context {
	return context.WithValue(ctx, autoStartKey{}, policyID)
}

// autoStartAdmits reports whether this agent_dispatch call (target t, repo)
// is a hand-off a policy started: the context names a policy and a hand-off,
// AND the stored claim and policy still hold for that officer, host and
// repository (plugins.HandoffAutoStartHolds).
func (s *Server) autoStartAdmits(ctx context.Context, t hostTarget, repo string) int64 {
	pid, _ := ctx.Value(autoStartKey{}).(int64)
	ho, ok := handoffOriginOf(ctx)
	ps, okStore := s.contentStore()
	if pid <= 0 || !ok || !okStore || t.Runtime != mirror.SpawnRuntimeClaude || repo == "" {
		return 0
	}
	holds, err := ps.HandoffAutoStartHolds(ctx, ho.ID, pid, ho.Officer, t.Host, repo)
	if err != nil {
		s.logger.Printf("officers: hand-off %d: re-read its auto-start: %v", ho.ID, err)
		return 0
	}
	if !holds {
		return 0
	}
	return pid
}

// handoffAutoStart is handoffWithTarget's first step: when an enabled policy
// of the owner auto-starts this officer's hand-offs to target in repo, the
// hand-off is started with no card. It answers the tool's answer and true
// when it started; false (and nothing changed) when no policy admits it or
// the start was refused — the owner's card is then filed, as ever.
func (s *Server) handoffAutoStart(octx context.Context, chief agents.Agent, h builtin.Handoff, target, repo string) (string, bool) {
	ps, ok := s.contentStore()
	t, isHost := parseHostTarget(target)
	if !ok || !isHost || t.Runtime != mirror.SpawnRuntimeClaude || repo == "" || s.ext.Notes == nil {
		return "", false
	}
	pid, err := ps.ClaimHandoffAutoStart(octx, h.ID, h.Officer, t.Host, repo)
	if err != nil {
		s.logger.Printf("officers: hand-off %d: claim an auto-start: %v", h.ID, err)
		return "", false
	}
	if pid == 0 {
		return "", false
	}
	n, err := s.ext.Notes.Get(octx, h.TaskID)
	if err != nil {
		_ = ps.ReleaseHandoffAutoStart(context.WithoutCancel(octx), h.ID)
		return "", false
	}
	origin := handoffCard{ID: h.ID, Officer: h.Officer, TaskID: h.TaskID, Why: h.Why, Target: target, Repo: repo, TaskHash: handoffTaskHash(n)}
	args, err := json.Marshal(agentDispatchIn{Target: target, TaskID: h.TaskID, Repo: repo, Prompt: handoffBrief(h.Officer, h.Why, h.TaskID),
		RequestKey: handoffRequestKey(h.ID)})
	if err != nil {
		_ = ps.ReleaseHandoffAutoStart(context.WithoutCancel(octx), h.ID)
		return "", false
	}
	out, _ := s.dispatchTaskRoutingTool(withAutoStart(withHandoffOrigin(octx, origin), pid), chief, agentDispatchTool, string(args))
	var r map[string]any
	_ = json.Unmarshal([]byte(out), &r)
	held, _ := r["held"].(bool)
	if why := dispatchOutError(out); why != "" || held {
		// Not started (a cap, a lane, a policy changed meanwhile, or a card it
		// must still ask — a clone to choose): the claim is given back and the
		// owner's card is filed, as ever (fileHandoffCard; a card already
		// filed here is replayed by its request key, never filed twice).
		_ = ps.ReleaseHandoffAutoStart(context.WithoutCancel(octx), h.ID)
		s.logger.Printf("officers: hand-off %d: not auto-started by content policy %d: %s", h.ID, pid, cutLog(out))
		return "", false
	}
	s.notifyAutoStarted(octx, h, t.Host, repo, pid)
	s.logger.Printf("officers: hand-off %d of task %d auto-started on %s by content policy %d", h.ID, h.TaskID, t.Host, pid)
	return toolJSON(map[string]any{"handoff_id": h.ID, "task_id": h.TaskID, "status": "started by your owner's policy", "target": target,
		"note": "your owner's content policy " + strconv.FormatInt(pid, 10) + " started it with no tap; they were told. When the task is finished " +
			"muster queues you its task-done item; until then, do not hand it off again."}), true
}

// notifyAutoStarted pushes the owner ONE decision-free FYI for a hand-off
// policy pid started: whose task, where, under which policy; its link opens
// the policies page (Disable is there). No button: nothing to decide.
func (s *Server) notifyAutoStarted(ctx context.Context, h builtin.Handoff, host, repo string, pid int64) {
	if !s.officerPushSends(officerPushAutoStart, h.Owner, "content-autostart-"+strconv.FormatInt(h.ID, 10)) {
		return
	}
	who := ui.OfficerPlainName("", h.Officer)
	task := strconv.FormatInt(h.TaskID, 10)
	it := attentionItem{Key: "content-autostart-" + strconv.FormatInt(h.ID, 10), Kind: attentionKindPlugin, Source: h.Officer,
		Text:   "Started by your policy: " + who + "'s task #" + task,
		Detail: who + " handed off task #" + task + " to " + host + " (" + repo + "); " + plugins.ContentPolicyVia(pid) + " started it with no tap.",
		Since:  time.Now(), Link: officerDecisionCard(officerPushAutoStart, officerCardRef{ID: strconv.FormatInt(pid, 10), Owner: h.Owner}),
		pushText: who + "'s task #" + task + " started on " + host + " by your content policy. Disable the policy to stop the next one."}
	note := attentionNotification(it, false)
	note.Tag = attentionTag(it.Key)
	note.Data = map[string]string{"url": it.Link}
	note.pushKind, note.inlineAsk = push.KindConfirm, nil
	s.goNotify(h.Owner, push.EventAttention, note, nil)
	_ = ctx
}
