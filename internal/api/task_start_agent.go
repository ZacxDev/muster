package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// START AGENT ON A TASK'S PAGE (operator decision: "bring back a browser Start
// agent button on the task page"). The task card's Dispatch button went with
// chief-dispatch phase 2 (docs/design/chief-dispatch.md, D8), which left no
// way to start an agent on a task from the browser: with the chief off, only
// a mirrored session's dispatch_request / dispatch_approve could.
//
//	POST /tasks/{id}/start-agent {target, model?, repo?}
//	   requireSession → requireSameOrigin → requireFreshSignIn
//	   (taskStartAgentGate: a FRESH SIGN-IN, the step-up of every operator
//	   start) → requireTaskOperator
//	   ──▶ requestHold, then approveHold, through browserDispatchDoor: THE ONE
//	   start path dispatch_request / dispatch_approve take (a held start, the
//	   reservation under the owner's lock, the create, the ledger, the caps,
//	   the chief.dispatch_held / chief.dispatch_approved audit rows)
//
// The owner pressing the button is their consent, so the chief's dispatch
// opt-in (MUSTER_CHIEF_DISPATCH_OWNERS) is not asked; the chief's state is
// not read at all. Kept: the deployment's ability to start one, the target's
// availability (a pod kind enabled, a host that can start one now), the
// repository connected, the task taking a start (open, ungated, no live
// agent, not an officer's), and the caps.
//
// Only the task's OWNER sees the form and may post it: another owner's task
// (a team's included) answers 404, as an unknown one does.
// ---------------------------------------------------------------------------

// taskStartAgentPath is the form's route, for task id.
func taskStartAgentPath(id int64) string {
	return "/tasks/" + strconv.FormatInt(id, 10) + "/start-agent"
}

// taskStartAgentGate is the route's fresh-sign-in gate.
var taskStartAgentGate = freshGate{route: "POST /tasks/{id}/start-agent", refusal: TaskStartAgentStepUp, why: TaskStartAgentStepUpWhy}

// TaskStartAgentStepUp is what a stale sign-in reads.
const TaskStartAgentStepUp = "Starting an agent needs a recent sign-in. Confirm it's you, then start it again."

// TaskStartAgentStepUpWhy is the confirm dialog's sentence.
func TaskStartAgentStepUpWhy() string { return AgentStartStepUpWhy() }

// The plain-language refusals the form shows (its top layer: no ids, no
// jargon). The tool's own sentence is kept below, behind "Details".
const (
	taskStartNoServer    = "This server can't start agents right now."
	taskStartLiveFull    = "You already have as many agents running as you're allowed. Stop one, then try again."
	taskStartDailyFull   = "You've started as many agents today as you're allowed. Try again tomorrow."
	taskStartRepoMissing = "That GitHub project isn't connected to muster. Connect it, or pick another one."
	taskStartNoTarget    = "Pick where the agent runs."
	taskStartNoModel     = "Name the AI model for opencode, like maker/model."
	taskStartBusy        = "Muster is busy starting another agent. Try again in a moment."
	taskStartFailed      = "The agent couldn't be started."
	taskStartTaskChanged = "The task changed since this card was raised."
	taskStartNotAllowed  = "Starting agents from the task page isn't turned on for your account. Ask your muster admin."
	taskStartUnlinked    = "The agent started, but muster couldn't link it to this task. Find it under your agents."
)

// taskStartAllowed is whether owner may use Start agent at all (operator
// decision: it draws on the deployment's Claude pool and model key, so it is
// not every signed-in user's): an admin, or an owner listed in
// MUSTER_CHIEF_DISPATCH_OWNERS (chiefMayDispatch, the per-user opt-in) —
// whatever the chief's state.
func (s *Server) taskStartAllowed(ctx context.Context, owner int64) bool {
	if owner <= 0 {
		return false
	}
	if p, ok := authz.From(ctx); ok && p.UserID == owner && p.Role == authz.RoleAdmin && !p.RoleUncertain {
		return true
	}
	return chiefMayDispatch(s.ext, owner)
}

// taskStartTargets is the targets the form offers now: each enabled pod kind
// of dispatchTargetsNow and each runtime each host can start now — the
// same list the checks read, so the form and the refusal cannot disagree.
//
// Claude Code in the cloud first (the default: it needs no model), then what each
// host starts, then another model in the cloud.
func (s *Server) taskStartTargets(ctx context.Context) []ui.TaskStartTarget {
	var pod, hosts, gateway []ui.TaskStartTarget
	for _, c := range s.dispatchTargetsNow(ctx).Choices {
		if t, ok := parseHostTarget(c.Target); ok {
			hosts = append(hosts, ui.TaskStartTarget{Value: c.Target, Label: hostRuntimeName(t.Runtime) + " on " + t.Host,
				NeedsModel: spawnNeedsModel(t.Runtime)})
			continue
		}
		switch c.Target {
		case "pod/claude-code":
			pod = append(pod, ui.TaskStartTarget{Value: c.Target, Label: "Claude Code (in the cloud)"})
		case "pod/gateway":
			gateway = append(gateway, ui.TaskStartTarget{Value: c.Target, Label: "Another AI model (in the cloud)", NeedsModel: true})
		}
	}
	return append(append(pod, hosts...), gateway...)
}

// taskStartAgentView is task n's Start agent form for the viewer, nil when it
// is not offered: not the viewer's own task, an agent already on it, a task
// that takes no start now, a deployment that cannot start one, or no target.
func (s *Server) taskStartAgentView(ctx context.Context, n notes.Note, hasAgent bool) *ui.TaskStartAgentView {
	owner := requestOwner(ctx)
	if owner <= 0 || n.OwnerID != owner || hasAgent || s.ext.ChiefDispatch == nil || n.Status != notes.StatusOpen {
		return nil
	}
	if !s.taskStartAllowed(ctx, owner) {
		return nil
	}
	if s.dispatchDeploymentRefusal() != "" {
		return nil
	}
	blk, err := s.chiefDispatchTaskBlock(ctx, owner, n, false)
	if err != nil || blk.owner != "" {
		return nil
	}
	targets := s.taskStartTargets(ctx)
	if len(targets) == 0 {
		return nil
	}
	// The task's own repository, or — for a task naming none — the picker
	// whose options load only when it is opened (/ui/agents/repos), never a
	// GitHub read while the page renders.
	return &ui.TaskStartAgentView{Path: taskStartAgentPath(n.ID), Targets: targets, Repo: n.Repo, Model: dispatchModelName(n.Model),
		RepoOptionsURL: "/ui/agents/repos"}
}

// handleTaskStartAgent serves POST /tasks/{id}/start-agent (see the header).
// It answers the task's card, re-rendered: with the agent on it, or with the
// form and why nothing started (200, so htmx swaps it in).
func (s *Server) handleTaskStartAgent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	owner := requestOwner(ctx)
	n, err := s.ext.Notes.Get(ctx, id)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || (err == nil && n.OwnerID != owner) || owner <= 0:
		http.NotFound(w, r)
		return
	case err != nil:
		s.logger.Printf("tasks: start agent: read task %d: %v", id, err)
		http.Error(w, "could not load task", http.StatusInternalServerError)
		return
	}
	if !s.taskStartAllowed(ctx, owner) {
		http.Error(w, taskStartNotAllowed, http.StatusForbidden)
		return
	}
	in := dispatchRequestIn{Target: strings.TrimSpace(r.FormValue("target")), Model: strings.TrimSpace(r.FormValue("model")),
		Repo: strings.TrimSpace(r.FormValue("repo")), TaskID: id}
	// The model field is for a target that needs one (another model in the cloud,
	// opencode on a host): any other runs its own (a Claude Code agent its account's
	// default, a host its own).
	switch t, host := parseHostTarget(in.Target); {
	case host && spawnNeedsModel(t.Runtime):
		// Named as an OpenRouter model is named elsewhere in muster.
		in.Model = strings.TrimPrefix(in.Model, mirror.SpawnModelProvider+"/")
	case host || in.Target != "pod/gateway":
		in.Model = ""
	}
	problem, detail, agentName := s.startTaskAgent(ctx, owner, n, in)
	if agentName != "" {
		s.broadcast(ctx, EventTaskChanged, strconv.FormatInt(id, 10))
	}
	if n2, err := s.ext.Notes.Get(ctx, id); err == nil {
		n = n2
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	v := s.taskCardView(ctx, n)
	v.Detail = true
	v = s.withStartAgent(ctx, v)
	if problem != "" {
		if v.StartAgent == nil {
			v.StartAgent = &ui.TaskStartAgentView{Path: taskStartAgentPath(id)}
		}
		v.StartAgent.Problem, v.StartAgent.ProblemDetail, v.StartAgent.Open = problem, detail, true
	}
	if err := ui.RenderNoteCard(w, v); err != nil {
		s.logger.Printf("tasks: start agent: render card %d: %v", id, err)
	}
}

// startTaskAgent starts an agent on the owner's task n as in asks, through the
// ONE held-start path (requestHold, approveHold) as the owner's own button.
// It answers the started agent's name, or the problem in plain words with the
// path's own sentence as its detail.
func (s *Server) startTaskAgent(ctx context.Context, owner int64, n notes.Note, in dispatchRequestIn) (problem, detail, agent string) {
	return s.startTaskAgentThrough(ctx, browserDispatchDoor(), owner, n, in)
}

// startTaskAgentThrough is startTaskAgent through door (the browser's button,
// or the owner's tap on an owner start card).
func (s *Server) startTaskAgentThrough(ctx context.Context, door dispatchDoor, owner int64, n notes.Note, in dispatchRequestIn) (problem, detail, agent string) {
	if in.Target == "" {
		return taskStartNoTarget, "", ""
	}
	if s.ext.ChiefDispatch == nil {
		return taskStartNoServer, "", ""
	}
	if t, ok := parseHostTarget(in.Target); ok && spawnNeedsModel(t.Runtime) && !mirror.ValidSpawnModel(in.Model) {
		return taskStartNoModel, "", ""
	}
	held := s.requestHold(ctx, door, owner, in)
	var h struct {
		HoldID string `json:"hold_id"`
		Error  string `json:"error"`
	}
	if json.Unmarshal([]byte(held), &h) != nil || h.HoldID == "" {
		return s.taskStartProblem(ctx, in, h.Error, ""), browserDetail(h.Error), ""
	}
	started := s.approveHold(ctx, door, owner, h.HoldID)
	var a struct {
		Agent string `json:"agent"`
		// a host start names its window instead of an agent
		HostDispatch int64  `json:"host_dispatch_id"`
		Error        string `json:"error"`
	}
	if json.Unmarshal([]byte(started), &a) != nil || (a.Agent == "" && a.HostDispatch == 0) {
		return s.taskStartProblem(ctx, in, a.Error, h.HoldID), browserDetail(a.Error), ""
	}
	if a.Error != "" {
		// Started, but its record on the task was not written
		// (agentUnrecorded): an agent runs, so say so, not "couldn't".
		s.logger.Printf("tasks: started %s on task %d from its page, unlinked: %s", a.Agent, n.ID, a.Error)
		return taskStartUnlinked, browserDetail(a.Error), a.Agent
	}
	if a.Agent == "" {
		a.Agent = "host-dispatch-" + strconv.FormatInt(a.HostDispatch, 10)
	}
	s.logger.Printf("tasks: started %s on task %d from its page (%s)", a.Agent, n.ID, in.Target)
	return "", "", a.Agent
}

// taskStartProblem is a refused start in plain words: the deployment, the
// caps, the repository — each read from the same predicates the path decides
// on — or, for anything else, a plain "couldn't be started" (its detail is
// the path's own sentence).
func (s *Server) taskStartProblem(ctx context.Context, in dispatchRequestIn, sentence, holdID string) string {
	if s.dispatchDeploymentRefusal() != "" {
		return taskStartNoServer
	}
	if b := s.chiefBudgetNow(ctx); b != nil {
		switch {
		case b.LiveFull():
			return taskStartLiveFull
		case b.DailyFull():
			return taskStartDailyFull
		}
	}
	if in.Repo != "" && s.connectedRepo(ctx, in.Repo) != "" {
		return taskStartRepoMissing
	}
	if strings.Contains(sentence, heldTaskChangedSentence) {
		return taskStartTaskChanged
	}
	if holdID != "" && sentence == fmt.Sprintf(dispatchApproveBusy, holdID) {
		return taskStartBusy
	}
	return taskStartFailed
}

// browserDetail is the path's own sentence as the task page shows it under
// Details: without the sentences that tell a session what to call next
// (dispatch_request, dispatch_approve), which a person on the page cannot.
func browserDetail(sentence string) string {
	var keep []string
	for _, part := range strings.SplitAfter(sentence, ". ") {
		if strings.Contains(part, "dispatch_request") || strings.Contains(part, "dispatch_approve") {
			continue
		}
		keep = append(keep, part)
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.Join(keep, "")), ":"))
}
