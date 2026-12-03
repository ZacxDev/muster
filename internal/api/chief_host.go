package api

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/mirror"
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
// to the host's loopback MCP endpoint, and so act as the chief. The design
// accepts this ("the new exposure is the machine"): choose a machine whose
// user you would let run the chief. The chief's window is NOT its owner's
// session: it carries a dispatch tag, so the owner-authority tools of the
// mirror door (attention_answer, the decide tools, agent_destroy …) refuse it
// (ownersOwnSession), as they refuse every window muster started.
//
// Left to 5b: turns (the chat, plugin messages and chief_ask reach a host
// chief as "no chief" until then: chiefAgent), the chief's instructions file,
// following a /clear in its window, and the reconciler that restarts it.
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
// already has a chief in a container, or on another machine (moving it is not
// built yet).
var (
	errHostChiefContainer = errors.New("you already have a chief that runs in a container")
	errHostChiefMoved     = errors.New("your chief already runs on another machine")
)

// ErrChiefOnHost reports that the owner's chief runs on a host, where muster
// does not deliver its turns yet (5b). It IS an ErrNoChief (errors.Is), so
// every path that TALKS to the chief takes the branch it already has for "no
// chief" (chiefAgent).
var ErrChiefOnHost = fmt.Errorf("%w: the chief runs on a machine, and muster does not send it turns there yet", ErrNoChief)

// hostChiefOn reports whether this server offers the chief on a host: THE
// opt-in (Extensions.ChiefHost), with the hub and the agents store it needs.
func (s *Server) hostChiefOn() bool {
	return s.ext.ChiefHost != nil && s.ext.ChiefPrefs != nil && s.ext.Mirror != nil && s.ext.Agents != nil
}

// hostChiefReadyRefusal is why owner's host v cannot run the chief, or "": it
// must be connected, start claude (-interactive -agent-spawn, claude found),
// start a scratch spawn (a current muster-mirror) and close windows (so a
// later restart can).
func hostChiefReadyRefusal(v mirror.HostView, online bool) string {
	switch {
	case !online:
		return "it is not connected"
	case !hostSpawnable(v, mirror.SpawnRuntimeClaude):
		if why := hostReadyRefusal(v, "", false); why != "" {
			return why
		}
		return "it does not start Claude Code agents (it needs muster-mirror with -interactive and -agent-spawn)"
	case !v.AgentClose:
		return "its muster-mirror does not close windows (an older build)"
	}
	return hostReadyRefusal(v, "", false)
}

// hostChiefCandidates is the owner's hosts (ctx acts as the owner), each with
// why it cannot run the chief ("" when it can).
func (s *Server) hostChiefCandidates(ctx context.Context) []struct{ Host, Why string } {
	var out []struct{ Host, Why string }
	for _, v := range s.ext.Mirror.Hosts(ctx) {
		out = append(out, struct{ Host, Why string }{v.Host, hostChiefReadyRefusal(v, v.Online)})
	}
	return out
}

// ensureHostChiefRow is owner's chief row on host: the existing one when it
// already runs there, or a new one — stopped, the gateway kind with no
// namespace, account or pool, RunsOnHost host, the owner's reserved chief
// slug and the chief's display name, so chiefPredicate and resolveChief both
// call it the chief and nothing provisions it. A chief that runs in a
// container, or on another machine, is refused: never adopted or rewritten.
func (s *Server) ensureHostChiefRow(ctx context.Context, owner int64, host string) (agents.Agent, error) {
	name := agents.ChiefNameFor(owner)
	if a, err := s.ext.Agents.GetByName(ctx, name); err == nil {
		switch {
		case a.Provisioned():
			return agents.Agent{}, errHostChiefContainer
		case a.RunsOnHost != host:
			return agents.Agent{}, errHostChiefMoved
		}
		return a, nil
	}
	a, err := s.ext.Agents.Create(ctx, agents.Agent{Name: name, DisplayName: ChiefDisplayName, DisplayNameSource: agents.NameSystem,
		Status: agents.StatusStopped, Kind: agents.KindGateway, RunsOnHost: host, OwnerID: owner})
	if err != nil {
		return agents.Agent{}, fmt.Errorf("create the chief's row: %w", err)
	}
	return a, nil
}

// startHostChief records a new spawn of owner's chief on host and sends it in
// the background (a host may take 150 s to answer); the reply is applied by
// applyChiefSpawnReply, here or on the hub's late-reply hook.
func (s *Server) startHostChief(ctx context.Context, owner int64, host string) (chiefpref.HostChief, error) {
	sp, ok := s.ext.Mirror.(mirrorSpawner)
	if !ok {
		return chiefpref.HostChief{}, errors.New("this muster cannot reach hosts")
	}
	rec, err := s.ext.ChiefHost.BeginChiefSpawn(ctx, owner, host)
	if err != nil {
		return chiefpref.HostChief{}, fmt.Errorf("record the chief's spawn: %w", err)
	}
	req := mirror.AgentSpawnReq{Runtime: mirror.SpawnRuntimeClaude, Prompt: hostChiefSpawnPrompt(), Name: agents.ChiefNameFor(owner), Scratch: true}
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
	s.logger.Printf("chief: owner %d: asked host %s to start the chief (spawn %d, in a scratch directory)", owner, host, rec.SpawnID)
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
	if err != nil || rec.SpawnID != m.Dispatch {
		return false
	}
	w, rerr := mirror.SpawnReplyResult(m)
	var refused *mirror.SpawnRefusedError
	switch {
	case rerr == nil:
		if ok, err := st.RecordChiefSpawnWindow(pctx, owner, m.Dispatch, host, w.Window, w.AgentSession); err != nil {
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
// owner's host chief: a Claude Code session (never opencode, never a remote
// caller) on host, the owner's chosen host, in the window the chief's spawn
// reply named, running the Claude session that reply named; and the owner's
// chief row runs on that host. Anything else is ok false.
func (s *Server) hostChiefCaller(ctx context.Context, host string, c toolCaller) (agents.Agent, bool) {
	// A remote caller is never bound (it names no listed window). ⚠ The rest
	// of the first line and the refusal are INVARIANT GUARDS: the door builds
	// no opencode, agent or other-host caller that could also carry the
	// recorded Claude session, and the store never records a refusal beside a
	// window. They keep a future caller shape from binding.
	if c.remote || c.openCodeSession() || c.agent != nil || c.asker.MirrorHost != host {
		return agents.Agent{}, false
	}
	a, rec, ok := s.hostChiefOf(ctx, host)
	if !ok || rec.Refusal != "" || rec.Window == "" || rec.Session == "" {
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
// host is the principal's chosen host and its chief row runs there; nil
// otherwise. tools/list carries no session, so every session of that host is
// listed them; the CALL binds (hostChiefMirrorTool). A name the door already
// lists itself is left to the door.
func (s *Server) hostChiefToolDefs(ctx context.Context, host string, door []agents.ToolDef) []agents.ToolDef {
	a, _, ok := s.hostChiefOf(ctx, host)
	if !ok {
		return nil
	}
	cctx, ok := s.hostChiefCallContext(ctx, a)
	if !ok {
		return nil
	}
	listed := map[string]bool{}
	for _, d := range door {
		listed[d.Name] = true
	}
	var out []agents.ToolDef
	for _, t := range s.toolsFor(cctx, a) {
		if t.mcp && t.chiefOnly && !listed[t.def.Name] {
			out = append(out, t.def)
		}
	}
	return out
}

// hostChiefMirrorTool is the mirror door's routing for a chief-only tool (the
// registry's chiefOnly axis), run on EVERY call: served, as the chief's row
// through dispatchAgentTool, only to the owner's host chief
// (hostChiefCaller); refused to every other caller. ok false: not a chief-only
// name, or one the door serves itself — the door routes it as before.
func (s *Server) hostChiefMirrorTool(ctx context.Context, host string, team bool, c toolCaller, name, arguments string) (string, bool) {
	// ⚠ mirrorDoorTool is an INVARIANT GUARD: no chief-only name is a mirror
	// door tool today (TestBothDoorsListTheSameChiefTools asserts it). It keeps
	// a future overlap from taking a tool away from every other session.
	if chiefOnly, _ := s.toolAxis(name); !chiefOnly || s.mirrorDoorTool(name) {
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
	return s.dispatchAgentTool(cctx, a, name, arguments), true
}

// mirrorDoorTool reports whether the mirror door lists name itself
// (mirrorTools).
func (s *Server) mirrorDoorTool(name string) bool {
	for _, d := range s.mirrorTools() {
		if d.Name == name {
			return true
		}
	}
	return false
}

// --- Account → Chief: Runs on --------------------------------------------------

// accountChiefHostBlock is the Account page's Runs on block: the machine
// chosen and what its spawn record says, and the form that chooses one.
func (s *Server) accountChiefHostBlock(ctx context.Context, owner int64) string {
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
	switch {
	case err != nil:
		s.logger.Printf("chief: account: read the host chief: %v", err)
		state("unknown", "Which machine runs your chief could not be read. Reload the page to try again.")
	case rec.Host == "":
		state("none", "No machine chosen. Choose one of your machines: muster starts the chief there, in a tmux window, as that machine's user, with its Claude Code login.")
	case rec.Refusal != "":
		state("refused", html.EscapeString(rec.Host)+" refused to start the chief: "+html.EscapeString(rec.Refusal))
	case rec.Window == "":
		state("starting", "Starting on "+html.EscapeString(rec.Host)+" (spawn "+strconv.FormatInt(rec.SpawnID, 10)+").")
	default:
		state("running", "On "+html.EscapeString(rec.Host)+", in window "+html.EscapeString(rec.Window)+" of its "+mirror.AgentSpawnSession+" session.")
	}
	var opts strings.Builder
	var notReady []string
	for _, c := range s.hostChiefCandidates(ctx) {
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
	if opts.Len() > 0 {
		b.WriteString(`<form method="POST" action="` + accountChiefHostPath + `" class="flex gap-2">
<select name="host" id="chief-host-select" class="min-h-[44px] flex-1 rounded-md bg-bg px-3 text-base text-fg ring-1 ring-inset ring-edge">` + opts.String() + `</select>
<button type="submit" id="chief-host-start" class="press min-h-[44px] rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge">Start the chief there</button></form>
`)
	} else {
		b.WriteString(`<p class="text-sm text-fg2">None of your machines can start the chief now. It needs a connected machine running a current muster-mirror with -interactive and -agent-spawn, where claude is found.</p>
`)
	}
	if len(notReady) > 0 {
		b.WriteString(`<p class="text-sm text-fg2">Not offered: ` + strings.Join(notReady, "; ") + `.</p>
`)
	}
	b.WriteString(`<p class="text-sm text-fg2">The chief there runs as that machine's user and can reach what that user can. Any program of that user can type into its window and act as the chief.</p>
</div>
`)
	return b.String()
}

// accountChiefHostNotice is the notice for a Runs on result code, or "".
func accountChiefHostNotice(code string) string {
	msg := map[string]string{
		"hostsaved":     "Starting the chief on that machine.",
		"hostbad":       "That machine cannot start the chief now (see Not offered below). Nothing was changed.",
		"hostcontainer": "You already have a chief that runs in a container. It was not moved.",
		"hostmoved":     "Your chief already runs on another machine. Moving it is not supported yet. Nothing was changed.",
		"hostfailed":    "The chief could not be started there. Try again.",
	}[code]
	if msg == "" {
		return ""
	}
	role := "alert"
	if code == "hostsaved" {
		role = "status"
	}
	return `<p role="` + role + `" class="text-sm font-semibold text-fg">` + msg + `</p>
`
}

// handleAccountChiefHost is POST /account/chief/host (host=<name>): the
// caller's chief runs on one of their own machines. Under the owner's switch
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
	mu := s.chiefSwitchLock(owner)
	mu.Lock()
	defer mu.Unlock()
	ready := false
	for _, c := range s.hostChiefCandidates(ctx) {
		if c.Host == host && c.Why == "" {
			ready = true
		}
	}
	if host == "" || !ready {
		back("hostbad")
		return
	}
	a, err := s.ensureHostChiefRow(ctx, owner, host)
	switch {
	case errors.Is(err, errHostChiefContainer):
		back("hostcontainer")
		return
	case errors.Is(err, errHostChiefMoved):
		back("hostmoved")
		return
	case err != nil:
		s.logger.Printf("chief: owner %d: %v", owner, err)
		back("hostfailed")
		return
	}
	if _, err := s.startHostChief(ctx, owner, host); err != nil {
		s.logger.Printf("chief: owner %d: start on %s: %v", owner, host, err)
		back("hostfailed")
		return
	}
	if err := s.ext.ChiefPrefs.SetEnabled(ctx, owner, true); err != nil {
		s.logger.Printf("chief: owner %d: turn the chief on: %v", owner, err)
	}
	s.agentChangedFor(owner, a.Name)
	back("hostsaved")
}
