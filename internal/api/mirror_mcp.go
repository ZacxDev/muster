package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// THE MIRRORED SESSIONS' MCP DOOR: POST /mirror/mcp.
//
// A Claude Code, opencode or Codex session running in a mirrored tmux window is
// no agent row and holds no muster credential. Its host's muster-mirror serves a loopback-only
// MCP endpoint (internal/mirrorhost's MCPProxy) that forwards each call here
// with the HOST's mirror token and the calling session (a Claude session id in
// X-Muster-Claude-Session, or another runtime's session key: below) — so the session gets the "all agents" tools:
// attention_ask/wait/cancel, and the task tools over the OWNER's whole board
// (taskScopeOf: a session muster started keeps the tasks it created and its
// own dispatch's) — plus attention_answer, the operator answering one of
// their asks through their own session, and connector_requests_list /
// connector_request_decide, the operator deciding one of their agents'
// connector requests through it (connector_decide_tools.go), and
// plugin_drafts_list / plugin_draft_decide, the operator approving or
// rejecting a plugin reply draft through it (plugin_draft_tools.go), which no
// dispatched agent gets — and, with session routing on, route_reply: the
// answer to a message the chief routed to THAT session (route_reply_tool.go).
//
// 🔴 A MIRROR TOKEN NOW OPENS A SECOND ROUTE, AND THIS ONE IS NARROW. Until this
// door, mmt_ opened /mirror/connect and nothing else. Here it opens exactly
// mirrorTools and nothing else: no chief tool (they are not listed, and
// serveMCP refuses an unlisted name) — 🔴 EXCEPT, with MUSTER_CHIEF_RUNTIME=host,
// on the host the owner chose for their chief: there the chief-only tools are
// listed too and run for the one window muster started for the chief, bound to
// its spawn record on every call (chief_host.go), so a leaked mmt_ of THAT
// host reaches the chief's tools by naming that window and session — no agent
// connector tool, no flow. So a LEAKED mmt_
// reaches, beyond what /mirror/connect already gives, the asks of that host's
// sessions (file, wait, cancel), its owner's whole task board — read,
// comment and a status, never complete and never a delete (an accepted risk,
// by operator decision: any of the owner's own sessions works a task with the
// chief off) — and — 🔴
// through attention_answer — an answer AS THE OPERATOR to any of the owner's
// open asks not raised by a mirrored session on that host (the chief's
// included — and, by operator decision, as agent_dispatch instructions too:
// a leaked mmt_ can write a dispatched agent's prompt; the kickoff and audit
// row name the host it came from) — and 🔴 through connector_request_decide,
// an APPROVAL AS THE OPERATOR of any of the owner's agents' pending connector
// requests (operator decision "Build connector_approve MCP"; the grant and the
// audit line name the host it came from) — and 🔴 through plugin_drafts_list
// and plugin_draft_decide, a READ of every pending reply draft of the owner's
// (the inbound sender, subject and text, and the reply) and an APPROVAL AS THE
// OPERATOR of any of them, which SENDS that text to an outside party, with no
// fresh sign-in (operator decision; the audit row names the host; any of the
// owner's sessions may approve, the one a message was routed to included) —
// and 🔴 through agent_destroy
// (agent_destroy_tool.go, operator decision), the teardown of any agent of
// the owner's but the chief, with NO audit row (the server log names the host) — and 🔴
// through chief_restart (chief_restart_tool.go, operator ask "wire the mcp so this can be
// done more easily"), a Stop then Start of the owner's OWN chief (refused mid-turn unless
// force, which cuts the turn off as the browser's Stop does), again with no audit row — and 🔴
// through dispatch_request / dispatch_approve (dispatch_hold_tools.go, operator decision
// "dispatch and then another verb to approve"), with the chief's dispatch on, the START OF A
// NEW AGENT as the owner with a prompt the caller writes, within the chief's caps (an audit
// row per request and per approval names the host and session; each start pushes the owner).
// Never another task, another host's session, another owner's ask
// or request, a secret, or a chief tool (but the host chief's, above). The SESSION a call names is the caller's claim (its pane);
// only the HOST is proven, which is why attention_answer's rule is per host.
//
// 🔴 A HOST ACTS ONLY AS ITS OWN SESSIONS. The token names its host; the
// session id is the caller's claim, and it is believed only when THAT host is
// connected now and lists a window running that Claude session in any pane
// (mirrorSessionOf). It is checked at each tools/call (handleMirrorMCP), not
// at connect: another host's session, a session no window shows, or a token
// of another owner gets a tool error and the tool does not run, so one host
// cannot ask, wait or read as another host's session. initialize and
// tools/list need only the token: they say nothing session-specific.
//
// With session routing on, plugin_messages_list and plugin_message_route
// (plugin_message_route_tools.go) widen what an mmt_ reaches: docs/auth.md
// ("Mirror tokens and session routing").
//
// 🔴 ONE TOOL SET FOR EVERY RUNTIME (operator decision: parity between Claude
// Code, opencode and Codex, the operator tools included (another runtime's session runs those only
// on the owner's tap: session_tap.go); docs/attention.md,
// "Mirrored opencode and Codex sessions"). A host forwards an opencode or Codex
// session's call with the KEY of the session it bound the call to
// (X-Muster-Agent-Session, "opencode:<id>", "codex:<id>") and NO Claude session,
// and marks all its requests X-Muster-Client: <runtime>. The call is believed only
// when that host lists exactly ONE window running that session (mirror.Window.
// RunsMCPCaller). It is then offered every tool of this door but runtimeToolOff's,
// each of which could never work for it, and every gate is the Claude Code
// caller's: the step-up cards, a session muster started, a team host, the audit
// rows, which name the key. The Claude header names a Claude session id only,
// never another runtime's key.
// ---------------------------------------------------------------------------

// mirrorSessionHeader carries the calling Claude Code session's id.
const mirrorSessionHeader = "X-Muster-Claude-Session"

// mirrorAgentSessionHeader carries, INSTEAD, another runtime's session key
// (mirror.RuntimeSpec.MCPCallerKey); mirrorClientHeader marks every request of
// such a caller with its runtime's name.
const (
	mirrorAgentSessionHeader = "X-Muster-Agent-Session"
	mirrorClientHeader       = mirror.MCPClientHeader
)

// runtimeToolOff is why tool name of the mirror door is not offered to a session of
// runtime rt, which is not Claude Code's; "" when it is. Only a tool that could never
// work there is here: an officer's own, while no officer on a machine runs as rt.
// Everything else is every runtime's (TestEveryMirrorToolIsConsideredForEveryRuntime
// pins the whole door). The host chief's own tools are listed separately
// (hostChiefToolDefs), to the runtime the chief runs as.
func (s *Server) runtimeToolOff(rt mirror.RuntimeSpec, name string) string {
	if (isOfficerTool(name) || isAgentConnectorTool(name)) && !s.hostOfficersRunAs(rt) {
		return "it is an officer's own, and none of your officers runs as " + rt.Kind + " on a machine"
	}
	return ""
}

// namedMirrorCaller is the runtime of a request of a caller that is not Claude
// Code's: marked with it, or naming a session key of it. ok false: a Claude Code
// (or remote) caller's.
func namedMirrorCaller(r *http.Request) (rt mirror.RuntimeSpec, key string, ok bool) {
	key = strings.TrimSpace(r.Header.Get(mirrorAgentSessionHeader))
	if rt, ok = mirror.MCPClientRuntime(r.Header.Get(mirrorClientHeader)); ok {
		return rt, key, true
	}
	rt, _, ok = mirror.AgentMCPCaller(key)
	return rt, key, ok
}

// runtimeCallerRefusal is why a request of runtime rt's caller, naming key and
// the Claude session sid, names no session of it; "" when it names one.
//
// 🔴 FAILS CLOSED: such a caller is bound by its key alone, never beside or as a
// Claude session, and never by another runtime's key.
func runtimeCallerRefusal(rt mirror.RuntimeSpec, key, sid string) string {
	if got, _, ok := mirror.AgentMCPCaller(key); sid != "" || !ok || got.Name != rt.Name {
		return "a caller marked as " + rt.Kind + "'s is bound by its " + rt.Kind + " session (its MCP endpoint sends " +
			mirrorAgentSessionHeader + ": " + rt.KeyPrefix + "<id>), never by a Claude session"
	}
	return ""
}

// ---------------------------------------------------------------------------
// A REMOTE CALLER: A SESSION MIRRORED TO ANOTHER MUSTER (docs/mirroring.md,
// "Several muster instances").
//
// One muster-mirror mirrors its host's sessions to ONE muster (its primary)
// and may also name other muster instances as MCP-only targets, for the
// owner's admin tools (dispatch_request, agents_list, …) on that instance. Such
// a target never sees the host's sessions, so it can bind no call to a window:
// the host's mirror marks every request it sends there X-Muster-Client:
// remote, and names the calling Claude session in X-Muster-Remote-Session.
//
// 🔴 THE AUTH MODEL IS UNCHANGED: the token is that host's own mirror token ON
// THIS instance (`muster-server mirror token create <host>` here), scoped to
// that host and its owner; the session id is the caller's claim, exactly as on
// the primary, where a host's listing is its own claim too. What changes is the
// TOOL SET, which shrinks to remoteMirrorTools — the owner's admin tools,
// none of them tied to the calling session's window or to an ask it waits on —
// and every audit row those tools write names the host and the claimed
// session, as they do for a bound caller.
//
// 🔴 ONLY A HOST THIS MUSTER DOES NOT MIRROR. A host this hub knows, online or
// offline, has its calls bound to its listed sessions; a remote-marked call
// from it is refused, so the narrower, unbound path is never a way around the
// binding.
//
// ⚠ "KNOWS" IS THE HUB'S MEMORY, NOT A DURABLE RECORD. An offline host is kept
// for internal/mirror's offlineRetention (24 h), in memory only: after a
// muster-server restart, or past 24 h offline, a host that does mirror here
// is no longer known, and its remote-marked calls are served unbound. No
// durable "this host has connected here" signal exists without a migration
// (mirror_tokens.last_used_at moves on every /mirror/mcp call too, so it
// cannot tell connecting from calling). What bounds that window: the remote
// tool set is the admin tools only, and every owner-authority one still needs
// the owner's phone (host_stepup.go).
//
// 🔴 AND ALWAYS BEHIND THE STEP-UP CARD for an owner-authority tool
// (host_stepup.go): this muster cannot see whether the caller's machine runs
// a host officer, so the owner confirms on their phone.
// ---------------------------------------------------------------------------

// mirrorClientRemote marks a remote caller (mirrorClientHeader);
// mirrorRemoteSessionHeader carries its Claude session id.
const (
	mirrorClientRemote        = "remote"
	mirrorRemoteSessionHeader = "X-Muster-Remote-Session"
	// remoteListMetaKey is the tools/list result's _meta key that says the list
	// is the remote caller's: how a host's mirror tells a muster that serves
	// MCP-only hosts from an older one, which ignores the marker.
	remoteListMetaKey = "muster/caller"
)

// remoteMirrorTools is what a remote caller is offered, by name: the owner's
// admin tools of the mirror door. Left out, and refused by name: the attention
// tools and chief_ask (an ask is waited on with attention_wait, by the session
// that filed it, on the muster it is mirrored to), route_reply and
// plugin_messages_list / plugin_message_route (a route targets a session this
// muster lists; "self" is the caller), agent_report_done and the host-officer
// tools (bound to a spawn muster recorded for the caller's window), and the
// page tools (the calling session's own pages). muster_help is serveMCP's own.
//
// The task tools stay ON, over the same scope as a bound caller's
// (taskScopeOf): the owner's whole board HERE — a remote caller is one of the
// owner's own sessions. A task `muster task create` filed on this instance
// (MUSTER_API_URL) from inside the session is on it, its `created` link naming
// the session (TestARemoteSessionWorksTheTasksItCreatedOnThatInstance).
var remoteMirrorTools = map[string]bool{
	attentionAnswerTool: true, agentDestroyTool: true, agentsListTool: true, chiefRestartTool: true,
	connectorRequestsListTool: true, connectorRequestDecideTool: true,
	pluginDraftsListTool: true, pluginDraftDecideTool: true, pluginDraftRetryTool: true, pluginRequestsListTool: true, pluginRequestDecideTool: true,
	dispatchRequestTool: true, dispatchApproveTool: true,
	tasksListTool: true, taskGetTool: true, taskCommentTool: true, taskSetStatusTool: true,
}

// remoteToolRefusal is the door's answer to a remote caller naming a tool of
// the door it is not offered.
func remoteToolRefusal(name string) string {
	return name + " is tied to the calling session, and this muster does not mirror it (the call came from another muster instance's host); " +
		"call it without instance, on the muster the session is mirrored to"
}

// runtimeToolRefusal is the door's answer — a sentence, for a tool error — to a
// session of runtime rt naming a tool it is not offered: why (runtimeToolOff).
func runtimeToolRefusal(rt mirror.RuntimeSpec, name, why string) string {
	return name + " is not offered to a mirrored " + rt.Kind + " session: " + why
}

// mirrorHostCtxKey carries the authenticated host token through the request.
type mirrorHostCtxKey struct{}

func (s *Server) registerMirrorMCPRoutes(mux Mux) {
	mux.HandleFunc("POST /mirror/mcp", s.requireMirrorHostToken(s.handleMirrorMCP))
}

// requireMirrorHostToken admits a mirror host's token (Bearer or
// X-Muster-Token) as its owner, through authz.ViaMirrorHost. No other
// credential opens it.
func (s *Server) requireMirrorHostToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.ext.MirrorTokens == nil {
			http.NotFound(w, r)
			return
		}
		// The failure limit, checked BEFORE the lookup: only FAILED token
		// checks count, per (client address, presented token), and that pair
		// past the limit gets 429 without touching the database until its
		// window (mirrorMCPFailWindow) has passed. 🔴 PER TOKEN, NOT PER
		// ADDRESS: hosts behind one NAT or one Cloudflare edge share an
		// address, so a stale token on one host must never refuse another
		// host's valid token.
		tok := hookTokenFromRequest(r)
		key := mirrorMCPFailKey(clientIP(r), tok)
		if s.mirrorMCPFails.count(key, s.now(), mirrorMCPFailWindow) >= mirrorMCPFailLimit {
			s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too many failed checks of this mirror token from this address; wait a minute"})
			return
		}
		refuse := func() {
			s.mirrorMCPFails.add(key, s.now(), mirrorMCPFailWindow)
			s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "this route takes a mirror host token (mmt_…)"})
		}
		if !mirror.TokenShapeOK(tok) {
			refuse()
			return
		}
		// Looked up on EVERY call: a revoked token is refused at its next call,
		// and a wait already in flight is bounded by attentionMaxWait.
		t, err := s.mirrorHostFor(r.Context(), tok)
		switch {
		case err == nil:
		case errors.Is(err, mirror.ErrBadToken):
			refuse()
			return
		default:
			s.logger.Printf("mirror mcp: token lookup failed: %v", err)
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "could not check the mirror token"})
			return
		}
		ctx := context.WithValue(r.Context(), mirrorHostCtxKey{}, t)
		s.admit(w, r.WithContext(ctx), next, s.principalFor(r.Context(), t.OwnerID, authz.ViaMirrorHost))
	}
}

// mirrorHostFor resolves a mirror token to its row.
//
// 🔴 IT RUNS UNDER authz.System FOR THE REASON pluginFor DOES: it is how the
// request's owner is LEARNED, and mirror_tokens is under FORCE row-level
// security. The System context is used for this one store call and never
// handed on. System-ledger entry.
func (s *Server) mirrorHostFor(ctx context.Context, tok string) (mirror.Token, error) {
	return s.ext.MirrorTokens.Authenticate(authz.System(ctx), tok)
}

// The /mirror/mcp failure limit: past this many failed checks of one token
// from one address within the window, that token from that address is
// answered 429.
const (
	mirrorMCPFailLimit  = 10
	mirrorMCPFailWindow = time.Minute
)

// mirrorMCPFailKey is the failure counter's key: the client address and a
// hash of the presented token (never the token itself, so the map holds no
// credential). The map stays capped (boundedWindow).
func mirrorMCPFailKey(addr, tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return addr + " " + hex.EncodeToString(sum[:16])
}

// mirrorSessionOf is the window of the principal's host `host` running the
// mirrored session sid names now (mirror.Window.RunsMCPCaller: a Claude
// session in its active pane or another pane of it — a split — or another
// runtime's session key in its active pane), and whether there is one: the host
// must be online and list it. 🔴 A runtime's key two windows show is none: which
// one called is unknown.
func (s *Server) mirrorSessionOf(ctx context.Context, host, sid string) (mirror.SessionView, bool) {
	if s.ext.Mirror == nil || !mirror.ValidMCPCaller(sid) {
		return mirror.SessionView{}, false
	}
	hosts := s.ext.Mirror.Hosts(ctx)
	var window string
	found := 0
	for _, h := range hosts {
		if h.Host != host || !h.Online {
			continue
		}
		for _, w := range h.Windows {
			if w.RunsMCPCaller(sid) {
				window = h.Host + "\x00" + w.Session + "\x00" + w.ID
				found++
			}
		}
	}
	if _, _, named := mirror.AgentMCPCaller(sid); found == 0 || (found > 1 && named) {
		return mirror.SessionView{}, false
	}
	for _, e := range mirror.Ordered(hosts) {
		if e.Host+"\x00"+e.Session+"\x00"+e.Window == window {
			return e, true
		}
	}
	return mirror.SessionView{}, false
}

// mirrorTools is the mirrored sessions' tool set: the all-agents attention and
// task tools, and attention_answer — the operator answering an ask through
// their own session — with the attention store; and connector_requests_list /
// connector_request_decide — the operator deciding a connector request through
// their own session — with the connector store; plugin_drafts_list /
// plugin_draft_decide — the operator deciding a reply draft — with the plugin
// store; and agent_destroy — the
// operator tearing down one of their agents — with the attention tools;
// agents_list — the owner reading their agents — with the agent store; and
// dispatch_request / dispatch_approve — the operator starting an agent in two
// verbs — with the chief's dispatch on; session_route / session_route_answers
// — the operator routing a request to their other sessions — with session
// routing on too; and fleet_view / fleet_search / fleet_focus_history — the
// operator reading their sessions' focus — with the focus store. No
// dispatched agent is offered any operator tool, and their handlers refuse any caller but a mirrored
// session.
//
// chief_ask is listed whether or not the owner has a chief that is on, and
// that is deliberate: Claude Code reads a tools list once, at connect, so a
// listing that followed the switch would be stale for every session that
// connected before it moved. The CALL decides instead (toolChiefAsk): with
// the chief off or absent it answers, as a tool error the model reads, to ask
// the owner with attention_ask.
func (s *Server) mirrorTools() []agents.ToolDef {
	var out []agents.ToolDef
	if s.attentionToolsOn() {
		out = append(append(append(append(out, attentionToolDefs(s.askUploadsOff() == "")...), taskToolDefs()...), attentionAnswerToolDef()), agentDestroyToolDef())
		// task_attach (task_attach.go): a host-dispatched session's files onto
		// its dispatch's task; the host uploads the paths it names.
		out = append(out, taskAttachToolDef(s.askUploadsOff() == ""))
		// chief_ask — a session's question to the owner's chief
		// (chief_ask_tool.go) — when there are agents to find the chief among.
		if s.chiefAskOn() {
			out = append(out, chiefAskToolDef())
		}
	}
	// track_task — the session recording which tasks it works under
	// (track_task_tool.go) — with the focus store, whose row holds it, and a
	// plugin task namespace, without which no key is valid.
	if s.trackTaskOn() {
		out = append(out, trackTaskToolDef())
	}
	// agents_list — the owner reading their own agents through their own
	// session (agents_list_tool.go) — with the agent store.
	if s.ext.Agents != nil {
		out = append(out, agentsListToolDef())
	}
	// fleet_view / fleet_search / fleet_focus_history — the owner reading
	// their sessions' focus from their own session (fleet_view_tools.go), the
	// chief's fleet_list and focus_search under this door's names — with the
	// focus store.
	if s.fleetViewToolsOn() {
		out = append(out, fleetViewToolDefs(s.ext.FleetDigest)...)
	}
	// officer_item_enqueue — the owner queueing work for one of their officers
	// through their own session, recorded as asked for by it
	// (officer_item_enqueue_tool.go) — with the built-in officer store.
	if s.officerItemEnqueueOn() && !s.featureOff(features.Officers) {
		out = append(out, officerItemEnqueueToolDef())
	}
	// land_request / land_status — a session asking the Lander to land its
	// pull request, and reading how that goes (lander_tools.go) — with the
	// Lander configured.
	if s.landerOn() && !s.featureOff(features.Lander) {
		out = append(out, landerToolDefs()...)
	}
	// chief_restart — the operator restarting their own chief through their own
	// session (chief_restart_tool.go) — with the agent store and a provisioner.
	if s.chiefRestartOn() && !s.featureOff(features.Dispatch) {
		out = append(out, chiefRestartToolDef())
	}
	if s.connectorDecideToolsOn() && !s.featureOff(features.Connectors) {
		out = append(out, connectorDecideToolDefs()...)
	}
	// plugin_drafts_list / plugin_draft_decide — the operator deciding a reply
	// draft through their own session — with the plugin store.
	if s.pluginDraftToolsOn() && !s.featureOff(features.Plugins) {
		out = append(out, pluginDraftToolDefs()...)
	}
	// route_reply — a routed session's answer (route_reply_tool.go) — with
	// session routing on.
	if routesOn(s.ext) && !s.featureOff(features.SessionRouting) {
		out = append(out, routeReplyToolDef())
	}
	// plugin_messages_list / plugin_message_route — the owner routing a plugin
	// message from their own session (plugin_message_route_tools.go) — with
	// session routing on.
	if s.pluginMessageRouteToolsOn() && !s.featureOff(features.SessionRouting) {
		out = append(out, pluginMessageRouteToolDefs()...)
	}
	// dispatch_request / dispatch_approve — the owner starting an agent from
	// their own session in two verbs (dispatch_hold_tools.go) — with the
	// chief's dispatch on: the same opt-in, ledger and caps. Gated on
	// features.TaskRouting, as agent_dispatch is on the agent door, and NOT on
	// features.Dispatch as chief_restart is: chief_restart needs only a
	// provisioner (features.Dispatch is "a provisioner is wired"), while these
	// need the chief's dispatch ledger and owner list, which exist only with
	// task routing on (chiefDispatchOn). A missing provisioner is refused at the
	// call (chiefDispatchDeploymentRefusal), with its own sentence.
	if s.dispatchHoldToolsOn() && !s.featureOff(features.TaskRouting) {
		out = append(out, dispatchHoldToolDefs()...)
	}
	// session_route / session_route_answers — the owner routing a request from
	// their own session to their other sessions, and reading the answers
	// (session_route_tools.go) — with session routing on and the chief's
	// dispatch on: the same opt-in as dispatch_request.
	if s.sessionRouteToolsOn() && !s.featureOff(features.SessionRouting) && !s.featureOff(features.TaskRouting) {
		out = append(out, sessionRouteToolDefs()...)
	}
	// The page tools (page_tools.go) — a session publishing pages for its
	// owner and asking for a link — with the page store and the feature on.
	if s.pagesOn() {
		out = append(out, mirrorPageToolDefs()...)
		// The page's images and video (page_assets.go): a mirrored session's
		// only, for now — its host sends the file from where it is.
		out = append(out, pageAssetToolDefs()...)
	}
	// notify_owner — a session pushing its owner, labelled as itself
	// (notify_owner.go) — with muster's own push on.
	if s.notifyOwnerOn() {
		out = append(out, notifyOwnerToolDef())
	}
	// agent_report_done — a HOST-SPAWNED agent saying it finished
	// (host_dispatch_done.go) — with the host-dispatch store. Listed for every
	// session (tools/list carries no session); the call binds it to the
	// caller's own dispatch and refuses any other session.
	if s.hostDispatches() != nil && !s.featureOff(features.TaskRouting) {
		out = append(out, agentReportDoneToolDef())
	}
	// The officer tools a HOST officer's instances use (officer_host.go,
	// docs/design/officers-on-hosts.md) — while a declared officer runs on a
	// host. Listed for every session for agent_report_done's reason; the call
	// binds it to the spawn muster recorded for the caller's session and
	// window, and refuses any other session.
	if s.hostOfficersOn() && !s.featureOff(features.Officers) {
		for _, d := range hostOfficerToolDefs() {
			// officer_page_publish only while pages are on, as on the
			// agent door (toolsFor)
			if d.Name == officers.ToolPagePublish && !s.pagesOn() {
				continue
			}
			// officer_task_create and its hand-off only while the tasks
			// store is on
			if isOfficerTaskTool(d.Name) && !s.officerTasksOn() {
				continue
			}
			out = append(out, d)
		}
		// And the agent connector tools, for a host officer that declares a
		// connector: served to its instances only (hostOfficerMirrorTool).
		if s.hostConnectorToolsOn() && !s.featureOff(features.Connectors) {
			out = append(out, connectorToolDefs()...)
		}
	}
	return out
}

func (s *Server) handleMirrorMCP(w http.ResponseWriter, r *http.Request) {
	if s.ext.Mirror == nil {
		http.NotFound(w, r)
		return
	}
	t, _ := r.Context().Value(mirrorHostCtxKey{}).(mirror.Token)
	// A TEAM HOST's token (team sharing 2b.2): the request principal is the
	// team acting principal (admit, teamAgentDoors).
	team := authz.MustFrom(r.Context()).Team
	disabled, off := s.mcpFeatureHooks(mirrorDoor)
	sid := strings.TrimSpace(r.Header.Get(mirrorSessionHeader))
	// Another runtime's caller (its host marks it, and names its session by KEY).
	rt, agentKey, named := namedMirrorCaller(r)
	// A remote caller (a session mirrored to another muster): the admin set,
	// unbound (remoteMirrorCaller). Its marker is the client header's other
	// value, so it is never also a runtime's; a stray session KEY beside it is
	// refused at the call.
	remote := strings.EqualFold(strings.TrimSpace(r.Header.Get(mirrorClientHeader)), mirrorClientRemote)
	remoteSID := strings.TrimSpace(r.Header.Get(mirrorRemoteSessionHeader))
	named = named && !remote
	// A HOST OFFICER INSTANCE's session (its spawn's marker, passed on by its
	// host's proxy: mirror.MCPSpawnKindHeader): told to reach a person the way
	// its kickoff says, not with AskUserQuestion, and not asked to track a
	// task. 🔴 WORDING ONLY: any local process can send the header, so it
	// decides no tool and no binding (a call still binds by its session).
	officerSession := !remote && strings.TrimSpace(r.Header.Get(mirror.MCPSpawnKindHeader)) == mirror.SpawnKindOfficer
	// 🔴 A TEAM TOKEN IS NEVER SERVED REMOTELY (TeamHostRemoteRefusal): the
	// remote set keeps the task tools, unbound to any listed session.
	if team && remote {
		s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": TeamHostRemoteRefusal})
		return
	}
	tools := s.mirrorTools
	instructions := "muster's tools for a mirrored Claude Code session."
	var listMeta map[string]any
	switch {
	case remote:
		tools = func() []agents.ToolDef {
			var out []agents.ToolDef
			for _, d := range s.mirrorTools() {
				if remoteMirrorTools[d.Name] {
					out = append(out, d)
				}
			}
			return out
		}
		all := disabled
		disabled = func(name string) string {
			if slices.ContainsFunc(s.mirrorTools(), func(d agents.ToolDef) bool { return d.Name == name }) {
				return remoteToolRefusal(name)
			}
			if all == nil {
				return ""
			}
			return all(name)
		}
		listMeta = map[string]any{remoteListMetaKey: mirrorClientRemote}
		instructions = "muster's admin tools for a session mirrored to another muster instance."
	case named:
		rctx := r.Context()
		tools = func() []agents.ToolDef {
			var out []agents.ToolDef
			for _, d := range s.mirrorTools() {
				if s.runtimeToolOff(rt, d.Name) == "" {
					out = append(out, forRuntime(rt, d))
				}
			}
			if !team {
				out = append(out, s.hostChiefToolDefs(rctx, t.Host, rt)...)
			}
			return out
		}
		all := disabled
		disabled = func(name string) string {
			if why := s.runtimeToolOff(rt, name); why != "" && slices.ContainsFunc(s.mirrorTools(), func(d agents.ToolDef) bool { return d.Name == name }) {
				return runtimeToolRefusal(rt, name, why)
			}
			if all == nil {
				return ""
			}
			return all(name)
		}
		instructions = "muster's tools for a mirrored " + rt.Kind + " session."
	default:
		// THE CHIEF ON A HOST (chief_host.go): on the owner's chosen host,
		// the chief-only tools are listed too — for every session, since
		// tools/list carries none; the call binds (hostChiefMirrorTool). Another
		// runtime's sessions get them when the chief runs as theirs (the case above);
		// never a remote caller, nor a team host.
		if !team {
			rctx := r.Context()
			tools = func() []agents.ToolDef {
				return append(s.mirrorTools(), s.hostChiefToolDefs(rctx, t.Host, toolCaller{}.runtime())...)
			}
		}
	}
	// 🔴 A TEAM HOST GETS teamHostTools ONLY (team_host_tools.go). THIS
	// FILTER IS THE ONE GUARD: serveMCP runs a listed name only, so an
	// unlisted one never reaches the call. The disabled hook below only words
	// that refusal by name; it decides nothing. Over another runtime's set, too.
	if team {
		inner, innerDisabled := tools, disabled
		tools = func() []agents.ToolDef {
			var out []agents.ToolDef
			for _, d := range inner() {
				if teamHostKeeps(d.Name) {
					out = append(out, d)
				}
			}
			return out
		}
		disabled = func(name string) string {
			if _, classified := teamHostTools[name]; (classified || slices.ContainsFunc(s.mirrorTools(), func(d agents.ToolDef) bool { return d.Name == name })) && !teamHostKeeps(name) {
				return teamHostToolRefusal(name)
			}
			if innerDisabled == nil {
				return ""
			}
			return innerDisabled(name)
		}
		instructions = strings.Replace(instructions, "muster's tools for", "muster's tools, on a team host, for", 1)
	}
	if s.attentionToolsOn() && !remote {
		if officerSession {
			instructions += " " + mirrorOfficerAttentionInstruction
		} else {
			if !named {
				rt, _ = mirror.LookupRuntime(mirror.RuntimeClaude)
			}
			instructions += " " + s.mirrorAttentionInstructionFor(rt)
		}
	}
	if s.trackTaskOn() && !remote && !officerSession {
		instructions += " " + trackTaskInstruction()
	}
	// 🔴 THE SESSION IS BOUND AT tools/call, NOT AT CONNECT. initialize,
	// tools/list, ping and notifications say nothing session-specific — the
	// host's token (checked above) is all they need. Claude Code connects at
	// startup, before its session has a transcript, so no host lists it yet;
	// binding there failed the connection, and Claude Code never retries one.
	// A call is bound to a window this host lists running that session — or
	// refused as a TOOL error the model sees.
	s.serveMCP(w, r, mcpSurface{
		tools: tools,
		call: func(ctx context.Context, name, args string) string {
			var c toolCaller
			if remote {
				var refused string
				if c, refused = s.remoteMirrorCaller(ctx, t.Host, sid, agentKey, remoteSID, name); refused != "" {
					return refused
				}
			} else if named {
				if why := runtimeCallerRefusal(rt, agentKey, sid); why != "" {
					return toolErr("%s", why)
				}
				e, ok := s.awaitMirrorSession(ctx, t.Host, agentKey)
				if !ok {
					sends := ""
					if rt.BindsCalls != nil {
						sends = " that it sends to"
					}
					return toolErr("host %s lists no one window running %s session %q%s now; a host acts only as its own sessions",
						t.Host, rt.Kind, mirror.SessionIDOf(agentKey), sends)
				}
				c = toolCaller{asker: attention.Asker{MirrorHost: t.Host, MirrorSession: agentKey, Label: s.mirrorLabel(ctx, e)}, mirrorWindow: e.Window, mirrorTmuxSession: e.Session}
			} else {
				// 🔴 THE CLAUDE HEADER NAMES A CLAUDE SESSION ONLY. mirrorSessionOf
				// also binds another runtime's key, so without this such a key
				// sent here bound to its window as the Claude Code caller this
				// branch serves.
				if !mirror.ValidClaudeSession(sid) {
					return toolErr("%q is not a Claude session id: a Claude Code caller is named by %s, another runtime's by %s with the marker", sid, mirrorSessionHeader, mirrorAgentSessionHeader)
				}
				e, ok := s.awaitMirrorSession(ctx, t.Host, sid)
				if !ok {
					return toolErr("host %s lists no window running Claude session %q now; a host acts only as its own sessions (its MCP endpoint sends %s)",
						t.Host, sid, mirrorSessionHeader)
				}
				c = toolCaller{asker: attention.Asker{MirrorHost: t.Host, MirrorSession: sid, Label: s.mirrorLabel(ctx, e)}, mirrorWindow: e.Window, mirrorTmuxSession: e.Session}
			}
			// Only ever makes the rule stricter (asksBeforeActing).
			c.unproven = r.Header.Get(mirror.MCPUnprovenHeader) != ""
			// 🔴 A HOST OFFICER INSTANCE FIRST (officer_host.go), on every call
			// while a host officer is declared: a session bound to one runs only
			// the instance's tools, as its agent row — never an operator power —
			// and nobody else runs an instance-only tool.
			if text, ok := s.hostOfficerMirrorTool(ctx, t.Host, c, name, args); ok {
				return text
			}
			// 🔴 BY THE RESOLVED CALLER, NOT THE HEADER THAT CARRIED IT, and
			// again here though the list already left it out (serveMCP).
			if rt, _, ok := mirror.AgentMCPCaller(c.asker.MirrorSession); ok && !c.remote {
				if why := s.runtimeToolOff(rt, name); why != "" {
					return toolErr("%s", runtimeToolRefusal(rt, name, why))
				}
			}
			// 🔴 THE STEP-UP GATE (host_stepup.go): on a machine that runs a host
			// officer, an owner-authority tool is a request to the owner's phone,
			// never a decision — the caller is named by a header any process
			// there can set.
			if text, ok := s.hostStepUpGate(ctx, t.Host, c, name, args); ok {
				return text
			}
			// 🔴 THE CHIEF ON A HOST (chief_host.go), on every call: a
			// chief-only tool runs only for the window muster started for the
			// owner's chief on its chosen host, as the chief's row through the
			// agent door's own dispatcher — and is refused to every other
			// caller.
			if text, ok := s.hostChiefMirrorTool(ctx, t.Host, team, c, name, args); ok {
				return text
			}
			// chief_ask is this door's alone, like route_reply below (listed only
			// with chiefAskOn, and serveMCP refuses an unlisted name).
			if name == chiefAskTool {
				return s.toolChiefAsk(ctx, c, args)
			}
			// So is chief_restart (listed only with chiefRestartOn): it is not in
			// dispatchCallerTool, so no gateway agent can name it.
			if name == chiefRestartTool {
				return s.toolChiefRestart(ctx, c, args)
			}
			// So is track_task (listed only with the focus store): it writes
			// the calling session's own tasks.
			if name == trackTaskTool {
				return s.toolTrackTask(ctx, c, args)
			}
			// So is agents_list (listed only with the agent store).
			if name == agentsListTool {
				return s.toolAgentsList(ctx, c, args)
			}
			// So are the fleet reads (listed only with fleetViewToolsOn).
			if text, ok := s.fleetViewToolCall(ctx, c, name, args); ok {
				return text
			}
			// So is officer_item_enqueue (listed only with the officer store).
			if name == officerItemEnqueueTool {
				return s.toolOfficerItemEnqueue(ctx, c, args)
			}
			// So are land_request / land_status (listed only with the Lander).
			if text, ok := s.landerToolCall(ctx, c, name, args); ok {
				return text
			}
			// route_reply is this door's alone: it is not in dispatchCallerTool,
			// which a gateway agent reaches naming any tool.
			if name == routeReplyToolName {
				return s.toolRouteReply(ctx, c, args)
			}
			// So are plugin_messages_list / plugin_message_route.
			if text, ok := s.dispatchPluginMessageRouteTool(ctx, c, name, args); ok {
				return text
			}
			// And dispatch_request / dispatch_approve (listed only with
			// dispatchHoldToolsOn): not in dispatchCallerTool, so no dispatched
			// agent and no chief can name them; each refuses any caller but a
			// mirrored session again inside.
			if text, ok := s.dispatchHoldTool(ctx, c, name, args); ok {
				return text
			}
			// And session_route / session_route_answers (listed only with
			// sessionRouteToolsOn), for the same reasons.
			if text, ok := s.sessionRouteToolCall(ctx, c, name, args); ok {
				return text
			}
			// agent_report_done here is the host-dispatch form (listed only with
			// the host-dispatch store): bound to THIS session's own dispatch.
			if name == agentReportDoneTool {
				// A dispatch records its session's bare id.
				return s.toolHostReportDone(ctx, t.Host, mirror.SessionIDOf(c.asker.MirrorSession), c.mirrorWindow, args)
			}
			if text, ok := s.dispatchCallerTool(ctx, c, name, args); ok {
				return text
			}
			return toolErr("unknown tool %q", name)
		},
		instructions: instructions,
		disabled:     disabled,
		offFeatures:  off,
		listMeta:     listMeta,
	})
}

// remoteMirrorCaller is a remote caller's toolCaller (the block above
// remoteMirrorTools), or the refusal — a tool error — when the call may not run:
//
//   - it carries a bound caller's header too (X-Muster-Claude-Session, or a
//     runtime's session key): a remote call is never ALSO a bound one;
//   - its session is no Claude session id and no runtime's session key;
//   - the tool is not a remote caller's (serveMCP already refuses an unlisted
//     name; this is the same rule again, at the call);
//   - host is KNOWN to this muster's hub, online or offline (within the hub's
//     in-memory retention: see "KNOWS" above): its sessions are mirrored
//     here, so its calls are bound to them, never unbound.
//
// The caller has no window (mirrorWindow ""): ownersOwnSession's per-window
// dispatch check has no listing here to read, so the host's mirror applies it
// before it sends (it refuses a window muster started for the chief).
func (s *Server) remoteMirrorCaller(ctx context.Context, host, sid, agentKey, remoteSID, name string) (toolCaller, string) {
	switch {
	case sid != "" || agentKey != "":
		return toolCaller{}, toolErr("a remote caller (%s: %s) names its session in %s only, never beside %s or %s",
			mirrorClientHeader, mirrorClientRemote, mirrorRemoteSessionHeader, mirrorSessionHeader, mirrorAgentSessionHeader)
	case !mirror.ValidMCPCaller(remoteSID):
		return toolCaller{}, toolErr("%q is not a session id: a remote caller names its session in %s", remoteSID, mirrorRemoteSessionHeader)
	case !remoteMirrorTools[name]:
		return toolCaller{}, toolErr("%s", remoteToolRefusal(name))
	}
	for _, h := range s.ext.Mirror.Hosts(ctx) {
		// Online OR offline: a host this hub knows is mirrored here, and its
		// calls are bound to its sessions (an offline one's are refused there).
		if h.Host == host {
			return toolCaller{}, toolErr("host %s mirrors its sessions to this muster, so its calls are bound to them: send this call as a mirrored session (without %s: %s)",
				host, mirrorClientHeader, mirrorClientRemote)
		}
	}
	short := mirror.SessionIDOf(remoteSID)
	if len(short) > 8 {
		short = short[:8]
	}
	return toolCaller{asker: attention.Asker{MirrorHost: host, MirrorSession: remoteSID,
		Label: "session " + short + " @ " + host + " (mirrored elsewhere)"}, remote: true}, ""
}

// mirrorBindWait bounds how long a tools/call waits for its host's listing to
// show the calling session (a var so a test can shorten it). The host pushes
// a fresh listing right before it forwards a call (mirrorhost.MCPProxy's
// Refresh), so this covers only that message and this request crossing.
var mirrorBindWait = 3 * time.Second

// awaitMirrorSession is mirrorSessionOf, re-read until it holds or
// mirrorBindWait (or the request) ends. A malformed or empty session id is
// refused at once: no listing can ever show it.
func (s *Server) awaitMirrorSession(ctx context.Context, host, sid string) (mirror.SessionView, bool) {
	if !mirror.ValidMCPCaller(sid) {
		return mirror.SessionView{}, false
	}
	deadline := time.Now().Add(mirrorBindWait)
	for {
		if e, ok := s.mirrorSessionOf(ctx, host, sid); ok {
			return e, true
		}
		if !time.Now().Before(deadline) {
			return mirror.SessionView{}, false
		}
		select {
		case <-ctx.Done():
			return mirror.SessionView{}, false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// forRuntime is tool d as runtime rt's sessions read it: attention_wait says how
// long it holds a call of theirs that names no time.
func forRuntime(rt mirror.RuntimeSpec, d agents.ToolDef) agents.ToolDef {
	if d.Name != attentionWaitTool || rt.DefaultWait <= 0 {
		return d
	}
	secs := strconv.Itoa(int(rt.DefaultWait / time.Second))
	params := maps.Clone(d.Parameters)
	props := maps.Clone(params["properties"].(map[string]any))
	props["wait_seconds"] = intProp("How long to wait in this call (default "+secs+", which ends before "+rt.Kind+
		"'s own limit on a call; at most 600, and more than "+secs+" only if this server's tool timeout in your config is longer).", 0, int(attentionMaxWait/time.Second))
	params["properties"] = props
	d.Parameters = params
	return d
}
