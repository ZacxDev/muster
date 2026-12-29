package api

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/stepup"
)

// ---------------------------------------------------------------------------
// THE CHIEF ON A HOST (docs/design/three-components.md, "The chief on a host";
// PR 5a: designation, the chief spawn kind, the spawn record, the runs_on_host
// chief row, and the chief tools on the mirror door).
//
// 🔴 OPT-IN: Extensions.ChiefHost, set only with MUSTER_CHIEF_RUNTIME=host.
// Without it nothing here is reachable: Account → Chief draws no Runs on
// block, POST /account/chief/host refuses, and no mirror door lists or serves
// a chief tool — an existing install (the Compose container, a Kubernetes
// chief) is exactly as before.
//
// 🔴 THE HOST CHIEF REUSES THE HOST OFFICER'S MACHINERY (officer_host.go), it
// does not invent a second binding:
//
//   - its agent row is a row nothing provisions (agents.Agent.RunsOnHost =
//     the chosen host), named with the owner's reserved chief slug, so
//     chiefPredicate calls it the chief and agentprovision.Adapter refuses
//     every lifecycle call on it;
//   - muster starts it with an agent-spawn of the CHIEF kind
//     (mirror.ChiefSpawnPreface) in a scratch directory, and records the
//     spawn (chiefpref.HostStore, migration 0207): the window is the chief
//     because muster started it, never because a pane says so;
//   - a mirror-door call reaches the chief-only tools ONLY when it comes from
//     the owner's chosen host, from the window the host's spawn reply named,
//     running the Claude session that reply named, and the owner's chief row
//     runs on that host (hostChiefCaller) — checked on EVERY call. It is then
//     served through dispatchAgentTool, the agent door's own dispatcher, as
//     the chief's row (so toolsFor/isChiefAgent and the on/off switch decide
//     exactly as they do for a chief in a pod): ONE predicate, two doors.
//
// 🔴 WHAT IT IS NOT. Like a host officer's, the binding is a selector bound to
// muster's record, not a credential: another process of that machine's user
// can type into the chief's window, or name its session and window in a call
// to the host's loopback MCP endpoint, and so act as the chief — and so can
// anyone holding that host's mirror token who learns the chief's Claude
// session id, from anywhere. By OPERATOR DECISION (round 0's Q1) the chosen
// machine is the trust boundary: no step-up per chief tool
// (hostChiefStepUpExempt classifies every one), and choosing the machine
// takes a fresh sign-in instead (chiefHostGate, the join approval's gate;
// Q2). Choosing it again while the chief runs there starts nothing
// (hostChiefRunning). The chief's window is NOT its owner's
// session: it carries a dispatch tag, so the owner-authority tools of the
// mirror door (attention_answer, the decide tools, agent_destroy …) refuse it
// (ownersOwnSession), as they refuse every window muster started.
//
// PR 5b (chief_host_turns.go): turns pasted into its window, its chat as the
// window's Rendered view, chief_ask's question pasted there, following a
// /clear, the reconciler that restarts it and chief_restart. Not built: the
// chief's instructions file (point 3; the first message says who it is).
// ---------------------------------------------------------------------------

// accountChiefHostPath is the Runs on form's POST (host=<name>).
const accountChiefHostPath = "/account/chief/host"

// hostChiefKickoff is the host chief's first message, after its preface.
const hostChiefKickoff = "You are chief, muster's fleet agent, in a tmux window muster started for you on this machine. " +
	"You have no task and no repo, and that is expected. Your muster tools (mcp__muster__…) include the chief's own, " +
	"served to this window only. Report the current state of the fleet with them."

// hostChiefSpawnPrompt is the host chief's spawn prompt: the chief preface
// (the host's guard against a prompt read as a subcommand, and the kind it
// starts in a scratch directory), then the kickoff.
func hostChiefSpawnPrompt() string {
	return mirror.ChiefSpawnPreface + ".\n\n" + hostChiefKickoff
}

// The host chief's refusals.
const (
	// hostChiefToolRefusal answers a chief-only tool from a mirrored caller
	// that is not the owner's host chief.
	hostChiefToolRefusal = "%s is one of the chief's tools: on a machine it is served only to the window muster started for your owner's chief " +
		"there, running the conversation muster recorded. This session is not that one; if you meant to ask the chief something, use chief_ask"
	// hostChiefTeamRefusal: a team host's token never reaches a chief tool.
	hostChiefTeamRefusal = "%s is one of the chief's tools, and a team host's sessions are never the chief"
	hostChiefOffRefusal  = "the chief on a host is not offered on this install (MUSTER_CHIEF_RUNTIME=host)"
)

// errHostChiefContainer and errHostChiefMoved refuse a designation: the owner
// already has a chief in a container, or one still up on another machine.
var (
	errHostChiefContainer = errors.New("you already have a chief that runs in a container")
	errHostChiefMoved     = errors.New("your chief already runs on another machine")
	errHostChiefNotOwn    = errors.New("an agent row of the chief's name is not yours")
)

// hostChiefShadowed refuses a designation because another agent of the
// owner's is labelled chief (shadowingChiefRefusal's sentence).
type hostChiefShadowed struct{ why string }

func (e hostChiefShadowed) Error() string { return e.why }

// hostRowMover is the agents store's move of a host row to another host
// (agents.PGStore.MoveHostRow), asserted rather than added to agents.Store:
// it is the host chief's alone.
type hostRowMover interface {
	MoveHostRow(ctx context.Context, id int64, from, to string) (bool, error)
}

// ErrChiefOnHost reports that the owner's chief runs on a host, which takes
// no turn of muster's own (a recap, a digest, a triage: chiefAgent). It IS an
// ErrNoChief (errors.Is), so every such path takes the branch it already has
// for "no chief". The paths that deliver a turn into its window ask
// turnChief instead (chief_host_turns.go, PR 5b).
var ErrChiefOnHost = fmt.Errorf("%w: the chief runs on a machine, where it answers in its own window, never to muster's own turn", ErrNoChief)

// hostChiefOn reports whether this server offers the chief on a host: THE
// opt-in (Extensions.ChiefHost), with the hub and the agents store it needs.
func (s *Server) hostChiefOn() bool {
	return s.ext.ChiefHost != nil && s.ext.ChiefPrefs != nil && s.ext.Mirror != nil && s.ext.Agents != nil
}

// hostChiefReadyRefusal is why owner's host v cannot run the chief as cli, or "": it
// must be connected, start cli (-interactive -agent-spawn, its binary found)
// and start a scratch spawn (a current muster-mirror). Closing windows is not
// asked for: nothing in 5a closes the chief's window (choosing again while it
// runs is refused, hostChiefRunning); the restart that will is 5b's.
func hostChiefReadyRefusal(v mirror.HostView, cli string, online bool) string {
	switch {
	case !online:
		return "it is not connected"
	case !hostSpawnable(v, cli):
		if why := hostReadyRefusal(v, cli, "", false); why != "" {
			return why
		}
		return "it does not start " + hostRuntimeName(cli) + " agents (it needs muster-mirror with -interactive and -agent-spawn)"
	case v.SpawnReady != nil && !v.SpawnReady.Chief && v.SpawnReady.ChiefNoMCP:
		// It would, but its MCP endpoint is not up: it refuses the chief's
		// spawn without it.
		return hostChiefNoMCP
	case v.SpawnReady == nil || !v.SpawnReady.Chief:
		// 🔴 A HOST THAT DOES NOT SAY IT STARTS THE CHIEF IS NOT OFFERED: an
		// older muster-mirror refuses the chief's spawn preface, and choosing
		// it would only record a refusal.
		return hostChiefOldMirror
	}
	// Another runtime than Claude Code names its conversation only once it is past its
	// first screen, and until then muster can neither turn to that window nor close it:
	// one that is not signed in is not started.
	return hostReadyRefusal(v, cli, "", cli != mirror.SpawnRuntimeClaude)
}

// hostChiefOldMirror is why a host whose muster-mirror does not advertise
// the chief spawn kind (mirror.SpawnReadiness.Chief) is not offered.
const hostChiefOldMirror = "its muster-mirror predates the chief on a host: update muster on this machine"

// hostChiefNoMCP is why a host whose muster-mirror would start the chief but
// has no MCP endpoint up (mirror.SpawnReadiness.ChiefNoMCP) is not offered.
const hostChiefNoMCP = "its muster-mirror's MCP endpoint is not up (-mcp-listen), and the chief starts only with it: set -mcp-listen, or see the mirror's log for why it did not start"

// hostOnline reports whether owner's host is connected now (ctx acts as the
// owner).
func (s *Server) hostOnline(ctx context.Context, host string) bool {
	_, online := s.officerHostView(ctx, host)
	return online
}

// hostChiefCandidate is one of the owner's hosts: what the chief can run there as,
// Claude Code first, and with nothing why not (Claude Code's reason).
type hostChiefCandidate struct {
	Host, Why string
	As        []string
}

// hostChiefCandidates is the owner's hosts (ctx acts as the owner).
func (s *Server) hostChiefCandidates(ctx context.Context) []hostChiefCandidate {
	var out []hostChiefCandidate
	for _, v := range s.ext.Mirror.Hosts(ctx) {
		c := hostChiefCandidate{Host: v.Host}
		for _, cli := range mirror.StandingRuntimes(mirror.SpawnKindChief) {
			switch why := hostChiefReadyRefusal(v, cli, v.Online); {
			case why == "":
				c.As = append(c.As, cli)
			case cli == mirror.SpawnRuntimeClaude:
				c.Why = why
			}
		}
		if len(c.As) > 0 {
			c.Why = ""
		}
		out = append(out, c)
	}
	return out
}

// hostChiefSpawnRow is rec as the host officers' window rules read a spawn.
func hostChiefSpawnRow(rec chiefpref.HostChief) officers.HostSpawn {
	return officers.HostSpawn{ID: rec.SpawnID, Host: rec.Host, Runtime: mirror.SpawnRuntimeOr(rec.Runtime), Window: rec.Window, AgentSession: rec.Session,
		Refusal: rec.Refusal, CreatedAt: rec.SpawnedAt}
}

// ensureHostChiefRow is owner's chief row on host: the existing one when it
// already runs there; the existing one MOVED there when it runs on another of
// owner's machines but its chief is not up on that one (its spawn refused, or
// its window gone: hostChiefRunning); or a new one — stopped, the gateway kind
// with no namespace, account or pool, RunsOnHost host, the owner's reserved
// chief slug and the chief's display name, so chiefPredicate and resolveChief
// both call it the chief and nothing provisions it. Refused: a chief in a
// container, a chief still up on another machine, a row of that name that is
// not owner's, and ANOTHER agent of owner's labelled chief, which would
// shadow it (shadowingChiefRefusal, replaceChief's own check).
func (s *Server) ensureHostChiefRow(ctx context.Context, owner int64, host string) (agents.Agent, error) {
	name := agents.ChiefNameFor(owner)
	list, err := s.ext.Agents.List(ctx)
	if err != nil {
		return agents.Agent{}, fmt.Errorf("read the agent table: %w", err)
	}
	if why := shadowingChiefRefusal(list, owner, "choosing a machine"); why != "" {
		return agents.Agent{}, hostChiefShadowed{why: why}
	}
	for _, a := range list {
		if a.Name != name {
			continue
		}
		switch {
		// 🔴 OWN ROWS ONLY: under row-level security a member also reads
		// their teams' agents; a row of that name that is not owner's is
		// never adopted (agents.name is global, so this is a backstop).
		case a.OwnerID != owner:
			return agents.Agent{}, errHostChiefNotOwn
		case a.Provisioned():
			return agents.Agent{}, errHostChiefContainer
		case a.RunsOnHost == host:
			return a, nil
		}
		// On another machine: moved only when its chief is not up there.
		running, err := s.hostChiefRunning(ctx, owner, a.RunsOnHost)
		if err != nil {
			return agents.Agent{}, fmt.Errorf("read the chief's spawn: %w", err)
		}
		mover, ok := s.ext.Agents.(hostRowMover)
		if running || !ok {
			return agents.Agent{}, errHostChiefMoved
		}
		if moved, err := mover.MoveHostRow(ctx, a.ID, a.RunsOnHost, host); err != nil || !moved {
			return agents.Agent{}, fmt.Errorf("move the chief's row from %s to %s: moved %v, %v", a.RunsOnHost, host, moved, err)
		}
		s.logger.Printf("chief: owner %d: the chief's row moves from %s (its chief is not up there) to %s", owner, a.RunsOnHost, host)
		a.RunsOnHost = host
		return a, nil
	}
	a, err := s.ext.Agents.Create(ctx, agents.Agent{Name: name, DisplayName: ChiefDisplayName, DisplayNameSource: agents.NameSystem,
		Status: agents.StatusStopped, Kind: agents.KindGateway, RunsOnHost: host, OwnerID: owner})
	if err != nil {
		return agents.Agent{}, fmt.Errorf("create the chief's row: %w", err)
	}
	return a, nil
}

// startHostChief records a new spawn of owner's chief on host, as cli, and sends it in
// the background (a host may take 150 s to answer); the reply is applied by
// applyChiefSpawnReply, here or on the hub's late-reply hook.
func (s *Server) startHostChief(ctx context.Context, owner int64, host, cli string) (chiefpref.HostChief, error) {
	sp, ok := s.ext.Mirror.(mirrorSpawner)
	if !ok {
		return chiefpref.HostChief{}, errors.New("this muster cannot reach hosts")
	}
	rec, err := s.ext.ChiefHost.BeginChiefSpawn(ctx, owner, host, cli)
	if err != nil {
		return chiefpref.HostChief{}, fmt.Errorf("record the chief's spawn: %w", err)
	}
	s.hostChiefSpawnSent(owner, rec.SpawnID, host, cli)
	req := mirror.AgentSpawnReq{Runtime: cli, Prompt: hostChiefSpawnPrompt(), Name: agents.ChiefNameFor(owner), Scratch: true}
	sctx, end := s.streamContext(context.WithoutCancel(ctx))
	safeGo(s.logger, "host chief spawn", func() {
		defer end()
		w, err := sp.SpawnAgent(sctx, host, rec.SpawnID, req)
		if errors.Is(err, mirror.ErrSpawnUnconfirmed) {
			s.logger.Printf("chief: host %s has not answered spawn %d yet; it may still start (a late answer is recorded)", host, rec.SpawnID)
			return
		}
		m := mirror.Msg{Type: mirror.TypeAgentSpawned, Dispatch: rec.SpawnID}
		var refused *mirror.SpawnRefusedError
		switch {
		case err == nil:
			m.Spawned = &w
		case errors.As(err, &refused):
			m.Refusal, m.Error = refused.Code, refused.Detail
		default:
			m.Refusal, m.Error = mirror.SpawnUnavailable, "not sent: "+err.Error()
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(sctx), 10*time.Second)
		defer cancel()
		s.applyChiefSpawnReply(rctx, owner, host, m)
	})
	s.logger.Printf("chief: owner %d: asked host %s to start the chief as %s (spawn %d, in a scratch directory)", owner, host, cli, rec.SpawnID)
	return rec, nil
}

// applyChiefSpawnReply applies one agent-spawned frame to owner's chief spawn
// record, as the CONNECTION's owner and host, reporting whether the frame was
// the host chief's at all (false: leave it to the chief's dispatches). THE one
// application, for the waiter and the late-reply hook alike: the store writes
// only the record of THIS spawn id on THIS host with no outcome yet, so a
// late or repeated reply never moves a recorded window. not_listed changes
// nothing.
func (s *Server) applyChiefSpawnReply(ctx context.Context, owner int64, host string, m mirror.Msg) bool {
	st := s.ext.ChiefHost
	if st == nil || m.Dispatch <= 0 || owner <= 0 {
		return false
	}
	pctx := s.hostDispatchPrincipal(ctx, owner)
	rec, err := st.HostChief(pctx, owner)
	if err != nil {
		return false
	}
	// not_listed is not an answer: the spawn may still reply.
	answered := m.Refusal != mirror.SpawnNotListed
	if rec.SpawnID != m.Dispatch {
		// A chief spawn this process sent to this host, replaced since (PR 5b
		// round 1, F2): its window is no chief's now, so it is closed.
		if cli := s.hostChiefSpawnWasSent(owner, m.Dispatch, host, answered); cli != "" {
			s.closeReplacedChiefWindow(pctx, owner, host, cli, m)
			return true
		}
		return false
	}
	s.hostChiefSpawnWasSent(owner, m.Dispatch, host, answered)
	w, rerr := lateSpawnWindow(rec.Runtime, m)
	var refused *mirror.SpawnRefusedError
	switch {
	case rerr == nil:
		if ok, err := st.RecordChiefSpawnWindow(pctx, owner, m.Dispatch, host, w.Window, mirror.SpawnSessionKey(rec.Runtime, w.AgentSession)); err != nil {
			s.logger.Printf("chief: owner %d: record spawn %d's window: %v", owner, m.Dispatch, err)
		} else if ok {
			s.logger.Printf("chief: owner %d: the chief started on %s in window %s (spawn %d)", owner, host, w.Window, m.Dispatch)
		} else {
			s.logger.Printf("chief: owner %d: a reply for spawn %d from %s was not recorded (another host's, or already answered)", owner, m.Dispatch, host)
		}
	case errors.As(rerr, &refused) && refused.Code == mirror.SpawnNotListed:
	case errors.As(rerr, &refused):
		why := refused.Code + ": " + refused.Detail
		if _, err := st.RecordChiefSpawnRefusal(pctx, owner, m.Dispatch, host, why); err != nil {
			s.logger.Printf("chief: owner %d: record spawn %d's refusal: %v", owner, m.Dispatch, err)
		}
		s.logger.Printf("chief: owner %d: host %s refused to start the chief (%s)", owner, host, why)
	}
	s.agentChangedFor(owner, agents.ChiefNameFor(owner))
	return true
}

// hostChiefSpawnID is owner's chief spawn id on host (0 for none): the
// listing reconciler's "known, not forged" for the chief's window tag.
func (s *Server) hostChiefSpawnID(ctx context.Context, owner int64, host string) int64 {
	if s.ext.ChiefHost == nil || owner <= 0 {
		return 0
	}
	rec, err := s.ext.ChiefHost.HostChief(s.hostDispatchPrincipal(ctx, owner), owner)
	if err != nil || rec.Host != host {
		return 0
	}
	return rec.SpawnID
}

// hostChiefOf is the principal's chief row and record when its chosen host is
// host and its chief row runs there, or ok false. ctx acts as the owner (the
// mirror door's principal); a team never has one.
func (s *Server) hostChiefOf(ctx context.Context, host string) (agents.Agent, chiefpref.HostChief, bool) {
	p, ok := authz.From(ctx)
	if !s.hostChiefOn() || !ok || p.Team || p.All() || p.UserID <= 0 || host == "" {
		return agents.Agent{}, chiefpref.HostChief{}, false
	}
	owner := p.UserID
	rec, err := s.ext.ChiefHost.HostChief(ctx, owner)
	if err != nil || rec.Host != host {
		return agents.Agent{}, chiefpref.HostChief{}, false
	}
	a, err := s.ext.Agents.GetByName(ctx, agents.ChiefNameFor(owner))
	// RunsOnHost == host (host is not ""): never a provisioned row.
	if err != nil || a.OwnerID != owner || a.RunsOnHost != host {
		return agents.Agent{}, chiefpref.HostChief{}, false
	}
	return a, rec, true
}

// hostChiefCaller is THE one place a mirrored caller is resolved to its
// owner's host chief: a session of the runtime the chief was started as (never
// a remote caller, never one its host could not find in the process it names) on
// host, the owner's chosen host, in the window the chief's spawn reply named,
// running the conversation muster recorded there; and the owner's chief row runs
// on that host. Anything else is ok false.
func (s *Server) hostChiefCaller(ctx context.Context, host string, c toolCaller) (agents.Agent, bool) {
	// A remote caller is never bound (it names no listed window). ⚠ The rest
	// of the first line, the runtime and the refusal are INVARIANT GUARDS: the
	// door builds no agent or other-host caller, and none of another runtime, that
	// could also carry the recorded session's key, and the store never records a
	// refusal beside a window. They keep a future caller shape from binding.
	if c.remote || c.unproven || c.agent != nil || c.asker.MirrorHost != host {
		return agents.Agent{}, false
	}
	a, rec, ok := s.hostChiefOf(ctx, host)
	if !ok || c.runtime().Name != mirror.SpawnRuntimeOr(rec.Runtime) || rec.Refusal != "" || rec.Window == "" || rec.Session == "" {
		return agents.Agent{}, false
	}
	if c.mirrorWindow != rec.Window || c.asker.MirrorSession != rec.Session {
		return agents.Agent{}, false
	}
	return a, true
}

// hostChiefCallContext is ctx as the agent door runs a call of chief a: its
// owner's principal through authz.ViaAgent, and a as the calling agent. A
// team's agent is refused (ok false): a team's chief never runs on a host
// (hostChiefOf refuses a team before this).
func (s *Server) hostChiefCallContext(ctx context.Context, a agents.Agent) (context.Context, bool) {
	p, ok := s.agentPrincipal(ctx, a, authz.ViaAgent)
	if !ok || p.Team {
		return ctx, false
	}
	return context.WithValue(authz.WithPrincipal(ctx, p), agentCtxKey{}, a), true
}

// hostChiefToolDefs is the chief-only tools the mirror door lists on host for
// the principal: exactly what the agent door lists the same chief row
// (toolsFor's chief-only MCP subset — off with the chief turned off), when
// host is the principal's chosen host, its chief row runs there and its chief
// runs as rt, the caller's runtime; nil otherwise. tools/list carries no session, so every session of that host is
// listed them; the CALL binds (hostChiefMirrorTool). No chief-only name is a
// mirror door tool (TestBothDoorsListTheSameChiefTools asserts the two sets
// are disjoint).
func (s *Server) hostChiefToolDefs(ctx context.Context, host string, rt mirror.RuntimeSpec) []agents.ToolDef {
	a, rec, ok := s.hostChiefOf(ctx, host)
	if !ok || rt.Name != mirror.SpawnRuntimeOr(rec.Runtime) {
		return nil
	}
	cctx, ok := s.hostChiefCallContext(ctx, a)
	if !ok {
		return nil
	}
	var out []agents.ToolDef
	for _, t := range s.toolsFor(cctx, a) {
		if t.mcp && t.chiefOnly {
			out = append(out, t.def)
		}
	}
	return out
}

// hostChiefMirrorTool is the mirror door's routing for a chief-only tool (the
// registry's chiefOnly axis), run on EVERY call: served, as the chief's row
// through dispatchAgentTool, only to the owner's host chief
// (hostChiefCaller); refused to every other caller. ok false: not a
// chief-only name — the door routes it as before.
//
// 🔴 NO STEP-UP PER CALL OF CLAUDE CODE'S, BY OPERATOR DECISION (three components
// PR 5a, round 0's Q1): the chosen machine is the trust boundary, as a machine
// whose join the owner approved already is. Every name this serves is classified so
// in hostChiefStepUpExempt (host_stepup.go), which a test holds to the registry.
//
// 🔴 A CHIEF THAT ASKS BEFORE IT ACTS (asksBeforeActing: Codex) files the owner's
// confirmation card for every tool that is not in chiefNoTapTools (session_tap.go),
// and the confirmed call comes back here, bound again.
func (s *Server) hostChiefMirrorTool(ctx context.Context, host string, team bool, c toolCaller, name, arguments string) (string, bool) {
	if chiefOnly, _ := s.toolAxis(name); !chiefOnly {
		return "", false
	}
	if team {
		return toolErr(hostChiefTeamRefusal, name), true
	}
	a, ok := s.hostChiefCaller(ctx, host, c)
	if !ok {
		return toolErr(hostChiefToolRefusal, name), true
	}
	cctx, ok := s.hostChiefCallContext(ctx, a)
	if !ok {
		return toolErr(hostChiefToolRefusal, name), true
	}
	if c.asksBeforeActing() {
		if what, tap := chiefStepUpAsks(name); tap && !stepUpConfirmed(ctx) {
			// Refused whatever its owner answers: said now, never a card for it.
			if !s.chiefActing(cctx, a) || s.chiefHasNoTurnFor(cctx, a, name, arguments) {
				return s.dispatchAgentTool(cctx, a, name, arguments), true
			}
			return s.chiefStepUp(ctx, host, c, name, arguments, what), true
		}
		cctx = withOwnersCardOnly(cctx)
	}
	return s.dispatchAgentTool(cctx, a, name, arguments), true
}

// hostChiefRunning reports whether owner's recorded chief spawn on host is up
// now, by the host officers' own rule (hostSpawnUp): its recorded window is
// listed by the host, or it still waits for the host's reply inside
// hostPendingCountdown. A refused spawn, or a window gone, is not.
func (s *Server) hostChiefRunning(ctx context.Context, owner int64, host string) (bool, error) {
	rec, err := s.ext.ChiefHost.HostChief(ctx, owner)
	if err != nil {
		return false, err
	}
	if rec.Host != host || rec.SpawnID <= 0 {
		return false, nil
	}
	v, _ := s.officerHostView(ctx, host)
	return hostSpawnUp(hostChiefSpawnRow(rec), v.Windows, s.now()), nil
}

// closeHostChiefFor closes owner's chief running on host so that it can be started
// again as cli: "" once its window is closed, else the result code that says why
// nothing changed. A chief that runs as cli already is left alone.
func (s *Server) closeHostChiefFor(ctx context.Context, owner int64, host, cli string) string {
	rec, err := s.ext.ChiefHost.HostChief(ctx, owner)
	closer, ok := s.ext.Mirror.(agentCloser)
	switch {
	case err != nil || rec.Host != host || mirror.SpawnRuntimeOr(rec.Runtime) == cli || rec.Window == "" || rec.Session == "":
		return "hostrunning"
	case !ok:
		return "hostclosing"
	}
	if _, idle := s.ext.Mirror.AgentState(ctx, host, mirror.AgentSpawnSession, rec.Window).IdleSince(); !idle {
		return "movebusy"
	}
	if _, err := closer.CloseAgent(ctx, host, mirror.AgentCloseReq{Session: mirror.AgentSpawnSession, Window: rec.Window, Key: rec.Session}); err != nil {
		s.logger.Printf("chief: owner %d: close the chief's window %s on %s to start it as %s: %v", owner, rec.Window, host, cli, err)
		return "hostclosing"
	}
	return ""
}

// --- Account → Chief: Runs on --------------------------------------------------

// The Runs on gate's words (chiefHostGate). The boundary sentence is the
// block's, the docs' and the PR's: choosing a machine trusts it.
const (
	ChiefHostStepUp = "Choosing the machine your chief runs on needs a recent sign-in. Confirm it's you, then choose it again."
	// ChiefHostBoundary is what choosing a machine trusts, said plainly
	// (operator decision, round 0's Q1).
	ChiefHostBoundary = "The chief there runs as that machine's user and can reach what that user can. Its chief tools are not confirmed again per call: " +
		"any program of that user can type into its window and act as the chief, and so can anyone holding that machine's muster token who learns the chief's Claude session id."
	// ChiefHostReach is what the chief inherits from the machine's user
	// (three components PR 5c, found live): said before the owner chooses.
	ChiefHostReach = "Before you choose a machine, think about what its user can reach. The chief inherits that user's command-line logins and tokens, " +
		"environment variables and Claude Code settings and hooks (SessionStart hooks included): if that user is signed in to a cloud account, " +
		"a production cluster or a password manager, so is the chief."
	// ChiefHostMoveNote is what moving a chief out of its container does, said
	// before the owner confirms it (chief_host_move.go).
	ChiefHostMoveNote = "Moving it removes its container first: its conversation ends there, and its chat history in muster is deleted with it, " +
		"as replacing the chief does. Then muster starts the chief on the machine you choose, in a new conversation whose first message says who it is."
)

// ChiefCodexNote is what differs when the chief runs as Codex, said where it is chosen.
const ChiefCodexNote = "With Codex, your chief asks you before it does something for you, like sending a message to a session or changing an officer. " +
	"You confirm on your paired phone, or with a passkey."

// runsAsField is the form field that says what the chief or an update agent runs as.
const runsAsField = "runs_as"

// runsAsSelect is the choice between the CLIs offered, picked already chosen; "" while
// Claude Code is all there is, since a choice of one is none.
func runsAsSelect(id string, offered map[string]bool, picked string) string {
	picked = mirror.SpawnRuntimeOr(picked)
	var b strings.Builder
	n := 0
	for _, cli := range mirror.SpawnRuntimes(nil) {
		if !offered[cli] {
			continue
		}
		sel := ""
		if cli == picked {
			sel = " selected"
		}
		n++
		b.WriteString(`<option value="` + cli + `"` + sel + `>` + html.EscapeString(hostRuntimeName(cli)) + `</option>`)
	}
	if n == 0 || n == 1 && offered[mirror.SpawnRuntimeClaude] {
		return ""
	}
	return `
<select name="` + runsAsField + `" id="` + id + `" aria-label="Runs as" class="min-h-[44px] rounded-md bg-bg px-3 text-base text-fg ring-1 ring-inset ring-edge">` + b.String() + `</select>`
}

// ChiefHostStepUpWhy is the confirm dialog's sentence for the Runs on form.
func ChiefHostStepUpWhy() string {
	return "Choosing the machine your chief runs on needs a sign-in from the last " + stepup.WindowText() + "."
}

// chiefHostGate is the Runs on form's step-up (stepup_gate.go's ledger): the
// SAME gate as approving a machine's join (hostJoinApproveGate) — a password
// or passkey proof by this browser within stepup.Window(). A refused plain
// form gets the Account page again, saying why, with its dialog.
var chiefHostGate = freshGate{route: "POST " + accountChiefHostPath, refusal: ChiefHostStepUp, why: ChiefHostStepUpWhy,
	page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
		s.renderAccountPage(w, r, http.StatusForbidden, msg)
	}}

// accountChiefHostBlock is the Account page's Runs on block: the machine
// chosen and what its spawn record says, and the form that chooses one.
func (s *Server) accountChiefHostBlock(r *http.Request, owner int64) string {
	ctx := r.Context()
	if !s.hostChiefOn() || owner <= 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<div id="chief-host" data-testid="chief-host" class="flex flex-col gap-2">
<h3 class="text-sm font-semibold text-fg">Runs on</h3>
`)
	rec, err := s.ext.ChiefHost.HostChief(ctx, owner)
	state := func(id, text string) {
		b.WriteString(`<p id="chief-host-state" data-state="` + id + `" class="text-sm text-fg">` + text + `</p>
`)
	}
	// A chief in a container (a pod, or the Compose container): its row is
	// provisioned. The form then MOVES it (chief_host_move.go), saying first
	// what happens to it; the spawn record, if any, is an earlier machine's.
	pod, podErr := s.ownersContainerChief(ctx, owner)
	moveOK := s.hostChiefMoveOffered()
	switch {
	case podErr != nil:
		s.logger.Printf("chief: account: read the chief's row: %v", podErr)
		state("unknown", "Which machine runs your chief could not be read. Reload the page to try again.")
	case pod.ID != 0 && moveOK:
		state("container", "Your chief runs in a container. To move it to one of your machines, choose one below. "+html.EscapeString(ChiefHostMoveNote))
	case pod.ID != 0:
		state("container", "Your chief runs in a container, and this install cannot move it to a machine.")
	case err != nil:
		s.logger.Printf("chief: account: read the host chief: %v", err)
		state("unknown", "Which machine runs your chief could not be read. Reload the page to try again.")
	case rec.Host == "":
		state("none", "No machine chosen. Choose one of your machines: muster starts the chief there, in a tmux window, as that machine's user, with its Claude Code login.")
	case !s.hostOnline(ctx, rec.Host):
		// The design's point 6: said plainly, with what happens meanwhile.
		state("offline", html.EscapeString(rec.Host)+" is not connected, so your chief is not running. Sessions that ask it are told to ask you instead; "+
			"muster starts it again when the machine is back.")
	case rec.Refusal != "":
		state("refused", html.EscapeString(rec.Host)+" refused to start the chief: "+html.EscapeString(rec.Refusal))
	case rec.Window == "":
		state("starting", "Starting on "+html.EscapeString(rec.Host)+" (spawn "+strconv.FormatInt(rec.SpawnID, 10)+").")
	default:
		// Its chat is the window's Rendered view (chief_host_turns.go).
		as := ""
		if cli := mirror.SpawnRuntimeOr(rec.Runtime); cli != mirror.SpawnRuntimeClaude {
			as = ", as " + hostRuntimeName(cli)
		}
		state("running", "On "+html.EscapeString(rec.Host)+as+", in window "+html.EscapeString(rec.Window)+" of its "+mirror.AgentSpawnSession+
			` session. <a id="chief-host-chat" class="underline" href="`+html.EscapeString(hostChiefViewPath(rec))+`">Open the chief</a>`)
	}
	var opts strings.Builder
	var notReady []string
	offered := map[string]bool{}
	for _, c := range s.hostChiefCandidates(ctx) {
		for _, cli := range c.As {
			offered[cli] = true
		}
		if c.Why != "" {
			notReady = append(notReady, html.EscapeString(c.Host)+": "+html.EscapeString(c.Why))
			continue
		}
		sel := ""
		if c.Host == rec.Host {
			sel = " selected"
		}
		opts.WriteString(`<option value="` + html.EscapeString(c.Host) + `"` + sel + `>` + html.EscapeString(c.Host) + `</option>`)
	}
	switch {
	case podErr != nil || (pod.ID != 0 && !moveOK):
		// Nothing this form could do.
	case opts.Len() > 0:
		// 🔴 A FRESH SIGN-IN (chiefHostGate, the join approval's gate): the
		// form asks "Confirm it's you" before it submits on a stale sign-in,
		// with its own sentence. A chief in a container is MOVED (move=1),
		// with its own button, after the sentence above said what that does.
		hidden, label := "", "Start the chief there"
		if pod.ID != 0 {
			hidden, label = `<input type="hidden" name="move" value="1">`, "Move the chief there"
		}
		b.WriteString(`<form method="POST" action="` + accountChiefHostPath + `" class="flex flex-wrap gap-2" id="chief-host-form" data-step-up-form data-step-up-why="` +
			html.EscapeString(ChiefHostStepUpWhy()) + `">` + hidden + `
<select name="host" id="chief-host-select" class="min-h-[44px] flex-1 rounded-md bg-bg px-3 text-base text-fg ring-1 ring-inset ring-edge">` + opts.String() + `</select>` + runsAsSelect("chief-host-runs-as", offered, rec.Runtime) + `
<button type="submit" id="chief-host-start" class="press min-h-[44px] rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge">` + label + `</button></form>
`)
		if offered[mirror.SpawnRuntimeCodex] {
			b.WriteString(`<p class="text-sm text-fg2" id="chief-host-codex">` + ChiefCodexNote + `</p>
`)
		}
	default:
		b.WriteString(`<p class="text-sm text-fg2">None of your machines can start the chief now. It needs a connected machine running a current muster-mirror with -interactive and -agent-spawn, where claude is found.</p>
`)
	}
	if len(notReady) > 0 {
		b.WriteString(`<p class="text-sm text-fg2">Not offered: ` + strings.Join(notReady, "; ") + `.</p>
`)
	}
	b.WriteString(`<p class="text-sm text-fg" id="chief-host-reach" role="note">` + html.EscapeString(ChiefHostReach) + `</p>
<p class="text-sm text-fg2" id="chief-host-boundary">` + html.EscapeString(ChiefHostBoundary) + `</p>
</div>
`)
	// The page's one "Confirm it's you" dialog is NOT drawn here, inside the
	// card: accountChiefSection draws it after the card when the Devices card
	// does not (ui.SettingsCardAttr says why). Each form names its own gate
	// (data-step-up-why).
	return b.String()
}

// accountChiefHostNotice is the notice for a Runs on result code, or "".
func accountChiefHostNotice(code string) string {
	msg := map[string]string{
		"hostsaved":     "Starting the chief on that machine.",
		"hostmovedin":   "Your chief's container was removed, with its conversation and chat history. Starting the chief on that machine.",
		"hostbadcli":    "That machine cannot run the chief as you chose now. Choose another machine, or Claude Code. Nothing was changed.",
		"hostclosing":   "Your chief's window could not be closed, so it still runs as before. Close it there, then choose again.",
		"hostbad":       "That machine cannot start the chief now (see Not offered below). Nothing was changed.",
		"hostcontainer": "You already have a chief that runs in a container. It was not moved.",
		"movebusy":      "Your chief is in the middle of a turn. Nothing was changed: try again in a moment.",
		"movefailed":    "Your chief could not be moved. Try moving it again: a move cut short finishes from where it stopped.",
		"hostmoved":     "Your chief is running on another machine. Nothing was changed: close its window there first, then choose this one.",
		"hostfailed":    "The chief could not be started there. Try again.",
		"hostrunning":   "Your chief already runs on that machine, or is starting there. Nothing was changed: to start it again, close its window there first.",
	}[code]
	if msg == "" {
		return ""
	}
	role := "alert"
	if code == "hostsaved" || code == "hostmovedin" {
		role = "status"
	}
	return `<p role="` + role + `" class="text-sm font-semibold text-fg">` + msg + `</p>
`
}

// handleAccountChiefHost is POST /account/chief/host (host=<name>, and runs_as, Claude
// Code without it): the caller's chief runs on one of their own machines. Under the owner's switch
// lock: the host must be the caller's, connected and able to start the chief;
// the chief's row is made (or is already on that host); a spawn is recorded
// and sent; the chief is turned on. Back to the Account page.
func (s *Server) handleAccountChiefHost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	owner := requestOwner(ctx)
	if owner <= 0 {
		http.Error(w, "no user", http.StatusForbidden)
		return
	}
	if !s.hostChiefOn() {
		http.Error(w, hostChiefOffRefusal, http.StatusConflict)
		return
	}
	if p, _ := authz.From(ctx); p.Team {
		http.Error(w, "a team's chief does not run on a host", http.StatusForbidden)
		return
	}
	back := func(code string) { http.Redirect(w, r, accountPath+"?chief="+code+"#chief", http.StatusSeeOther) }
	host := strings.TrimSpace(r.PostFormValue("host"))
	// move=1: the owner confirmed moving a chief that runs in a container
	// (chief_host_move.go); without it such a chief is refused, as before.
	move := r.PostFormValue("move") == "1"
	mu := s.chiefSwitchLock(owner)
	mu.Lock()
	defer mu.Unlock()
	cli := mirror.SpawnRuntimeOr(strings.TrimSpace(r.PostFormValue(runsAsField)))
	ready, can := false, false
	for _, c := range s.hostChiefCandidates(ctx) {
		if c.Host == host && c.Why == "" {
			ready, can = true, slices.Contains(c.As, cli)
		}
	}
	switch {
	case host == "" || !ready:
		back("hostbad")
		return
	case !can:
		back("hostbadcli")
		return
	}
	a, err := s.ensureHostChiefRow(ctx, owner, host)
	saved := "hostsaved"
	if errors.Is(err, errHostChiefContainer) && move {
		saved = "hostmovedin"
		a, err = s.moveChiefToHost(ctx, owner, host)
		switch {
		case errors.Is(err, errHostChiefBusy):
			back("movebusy")
			return
		case errors.Is(err, errHostChiefNoMove):
			back("hostcontainer")
			return
		case err != nil && !errors.Is(err, errHostChiefMoved) && !errors.As(err, new(hostChiefShadowed)) && !errors.Is(err, errHostChiefNotOwn):
			s.logger.Printf("chief: owner %d: move to %s: %v", owner, host, err)
			back("movefailed")
			return
		}
	}
	switch {
	case errors.Is(err, errHostChiefContainer):
		back("hostcontainer")
		return
	case errors.Is(err, errHostChiefMoved):
		back("hostmoved")
		return
	case errors.As(err, new(hostChiefShadowed)):
		s.renderAccountPage(w, r, http.StatusConflict, err.Error())
		return
	case err != nil:
		s.logger.Printf("chief: owner %d: %v", owner, err)
		back("hostfailed")
		return
	}
	// 🔴 NEVER A SECOND CHIEF WINDOW: while the recorded spawn is up on that
	// host (its window listed, or its reply still awaited), choosing again
	// starts nothing.
	switch running, err := s.hostChiefRunning(ctx, owner, host); {
	case err != nil:
		s.logger.Printf("chief: owner %d: read the chief's spawn: %v", owner, err)
		back("hostfailed")
		return
	case running:
		// Chosen again to run as something else: its window is closed first, and
		// only while the chief is idle.
		if code := s.closeHostChiefFor(ctx, owner, host, cli); code != "" {
			back(code)
			return
		}
	}
	if _, err := s.startHostChief(ctx, owner, host, cli); err != nil {
		s.logger.Printf("chief: owner %d: start on %s: %v", owner, host, err)
		back("hostfailed")
		return
	}
	if err := s.ext.ChiefPrefs.SetEnabled(ctx, owner, true); err != nil {
		s.logger.Printf("chief: owner %d: turn the chief on: %v", owner, err)
	}
	s.agentChangedFor(owner, a.Name)
	back(saved)
}
