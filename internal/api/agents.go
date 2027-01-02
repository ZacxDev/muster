package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agentkickoff"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/github"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/pins"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/sessiontags"
	"github.com/ZacxDev/muster/internal/telemetry"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// chatHistoryCap bounds how many of an agent's most recent chat messages the
// page renders ship (newest kept). The full transcript still lives in the DB and
// streams over the chat WebSocket; this only caps the initial page payload.
const chatHistoryCap = 200

// registerAgentRoutes wires the agent pages + lifecycle + realtime endpoints when
// an agents store is set. Control/logs/chat routes additionally require a
// provisioner (a real in-cluster wiring).
// 🔴 NO EARLY RETURN ON A nil DEPENDENCY — see the package doc in server.go.
// Every handler below answers its own "nothing to serve from" case, so the
// recorded route set is a function of the CODE and never of the fixture.
func (s *Server) registerAgentRoutes(mux Mux) {
	// Live status icon poll for the agent page's header (the bare colored dot,
	// no label). Works without a provisioner (falls back to stored status).
	mux.HandleFunc("GET /ui/agents/{id}/status", s.requireSession(s.handleAgentStatusIcon))
	// The agent page's status strip, ⋯ menu and notices (ui/agent_actions.go):
	// what the retired Agents list's card showed, re-fetched on a change.
	mux.HandleFunc("GET /ui/agents/{id}/header", s.requireSession(s.handleAgentHeader))
	// Agent-reply notifications: the FAB's panel + OOB badge, and the per-session
	// mark-read used by the chat client when a turn finishes. Both are pure DB
	// reads/writes, so they're registered without a provisioner.
	mux.HandleFunc("GET /ui/notifications", s.requireSession(s.handleNotifications))
	mux.HandleFunc("POST /agents/sessions/{sid}/read", s.requireSession(s.handleSessionRead))
	// Machine read (hook-token-gated): the agent roster as JSON for host tooling.
	// Registered here, BEFORE the provisioner gate, because it is a pure DB read —
	// it never touches k8s, so it works in a provisioner-less deployment too.
	mux.HandleFunc("GET /api/agents", s.requireHookToken(s.handleAPIAgentList))
	// `muster agent rm`: remove an agent by name (agent_rm.go). Before the
	// provisioner gate: a host officer instance's row is removed with no
	// provisioner at all; any other agent still needs one (503 without).
	mux.HandleFunc("DELETE /api/agents/{name}", s.requireArmedHookToken(s.handleAPIAgentRemove))
	// 🔴 THE MACHINE READ OF AN AGENT'S CHAT, ON THE AGENT-IDENTIFIED TIER — SAID
	// OUT LOUD RATHER THAN SLIPPED IN BESIDE THE ROSTER ABOVE. Before it, no
	// machine credential could read an agent's messages at all: the chat-log route
	// two dozen lines below is requireSession (the operator's browser), and the only
	// machine GETs in the whole server were the roster, the tmux snapshot and the
	// transcripts. So `muster chief ask` could post a message and print one
	// reply, and nothing could read the conversation afterwards.
	//
	// 🔴 THE SHARED SECRET ONLY — requireHookToken, EXACTLY LIKE THE ROSTER ABOVE,
	// AND THE FIRST DRAFT OF THIS ROUTE GOT IT WRONG IN THE REASSURING DIRECTION.
	// It shipped on requireHookOrAgentToken (the wrapper Phase 0 step 5 replaced with
	// requireHookOrServiceToken) carrying the sentence "unarmed, which
	// is production, that half admits nobody". Measured against the live cluster at
	// commit 70d689337, every clause of that was false: the chief credential IS
	// wired into the deployment (it was armed the day BEFORE this route was
	// written), an agent pod holding a matching row
	// token is Running, and that pod's credential had already been observed
	// resolving through this very tier — an agent-attributed refusal naming it by
	// name. So the half described as admitting nobody admitted a live pod.
	//
	// 🔴 AND THE HANDLER KEYS ON AN ARBITRARY {name} WITH NO SELF-SCOPING, so the
	// blast radius was never "an agent reads its own conversation" — it was any
	// admitted agent reading EVERY agent's conversation with the operator. A
	// self-scoping check would have been the other available fix; it is not the one
	// taken, because nobody asked for an in-pod caller at all.
	//
	// ⚠ THE REQUIREMENT THIS ROUTE EXISTS FOR IS SATISFIED HERE. The caller who
	// asked for it runs on an operator host and presents the SHARED hook token, which
	// this wrapper admits; the agent half bought that caller nothing and cost a
	// fleet-wide chat read. The transcripts precedent (GET /api/transcripts/{id},
	// on the wider tier and carrying strictly more) is real and still stands — it
	// is simply not a reason to widen a route no in-pod caller needs.
	//
	// ⚠ REGISTERED BEFORE THE PROVISIONER GATE, like the roster read and for the
	// same reason: it is a pure DB read and never touches k8s, so it works on a
	// provisioner-less deployment.
	mux.HandleFunc("GET /api/agents/{name}/messages", s.requireHookToken(s.handleAPIAgentMessages))
	// The agent's Claude account binding and its account failovers (failover.go).
	mux.HandleFunc("GET /api/agents/{name}/account-failovers", s.requireHookToken(s.handleAPIAgentFailovers))
	// 🔴 THE MACHINE WRITE HALF, AND THE ROUTE `muster chief ask` NOW POSTS TO
	// (task #633 criterion 1). It used to post to POST /operator/agents/{id}/message
	// behind requireOperatorToken — a gate that resolved the bearer to an agent ROW
	// and required that row to be the RESERVED OPERATOR. So the only machine path to
	// talk to chief was a dependency on a second privileged AGENT existing, and
	// deleting that agent broke the CLI. Nothing about "message an agent" needs the
	// operator's identity. ⚠ BOTH THE ROUTE AND THE GATE ARE DELETED as of task #653
	// phase two, so the comparison below is with history, not with a live surface.
	//
	// 🔴 ON THE HOOK CREDENTIAL, NOT THE AGENT TIER, for the reason stated at the
	// READ above only more so. The handler keys on an ARBITRARY {name} with no
	// self-scoping, so on the agent tier one admitted pod could STEER every other
	// agent — strictly worse than the fleet-wide chat READ that argument was
	// originally made about. Its caller runs on the operator's host and presents the
	// shared secret.
	//
	// 🔴 requireARMEDHookToken — FAIL-CLOSED. When this was written it was the one
	// route on this credential that was: the rest of the hook tier then served an
	// unconfigured server open. The whole tier is fail-closed now (an unset
	// MUSTER_HOOK_TOKEN refuses boot, and every hook wrapper admits nobody without
	// it), so requireArmedHookToken is requireHookToken. The two reasons it was
	// made fail-closed first, from task #633 round 1, still stand:
	//
	//   - IT REPLACED A FAIL-CLOSED GATE. POST /operator/agents/{id}/message sat on
	//     requireOperatorToken, which demanded a bearer UNCONDITIONALLY and resolved it
	//     to one specific agent row. Measured on one server with no bearer, BEFORE task
	//     #653 phase two deleted that route (it answers 404 now):
	//     POST /api/agents/chief/messages -> 200, POST /operator/agents/1/message ->
	//     401. Inheriting the enforce-when-set convention would have turned an
	//     agent-steering WRITE from fail-closed into fail-open as a side effect of
	//     moving it. Back-compat is a debt to callers that already exist; this route
	//     shipped with this change and has none.
	//   - THE CREDENTIAL ITSELF GOT WEAKER, AND THIS PR ARGUED THE WRONG COMPARISON.
	//     The bullet above compares this tier with the AGENT tier and wins. Against
	//     what it REPLACED it loses: steering an agent used to need the reserved
	//     operator's in-cluster uuid, held by one pod and readable only from that
	//     pod's Secret. It now needs MUSTER_HOOK_TOKEN — one shared value handed to
	//     every hook script on every host, travelling in cleartext to the LAN
	//     NodePort many times a day, naming no caller (auth.go's ChiefWriteRefusal
	//     says so at length, which is why that door refuses to equal it). That is a
	//     deliberate trade for a CLI that works without a second privileged agent,
	//     and refusing when the shared secret is absent is the least it should cost.
	//
	// ⚠ REGISTERED AFTER THE PROVISIONER GATE, unlike its GET twin: the write
	// reaches Provisioner.Chat, so on a provisioner-less deployment there is nothing
	// for it to talk to.
	mux.HandleFunc("POST /api/agents/{name}/messages", s.requireArmedHookToken(s.requireGatewayProvisioner(s.handleAPIAgentSendMessage)))
	// 🔴 CREATING AN AGENT FROM A MACHINE (agent_create_api.go): the route that
	// replaced the web UI's dispatch form, which docs/design/chief-dispatch.md
	// phase 2 deleted (GET /ui/agents/new, GET /ui/agents/notes and POST
	// /agents answer 404; removed_surfaces_test.go). Only a personal token of
	// scope agent-create reaches it — a FULL token does not (explicitScopeRoutes)
	// — and the handler refuses the shared hook secret. Auth outside, the
	// provisioner doors inside, as every lifecycle route orders them.
	mux.HandleFunc("POST /api/agents", s.requireArmedHookToken(s.requireLifecycleProvisioner(s.requireDispatchServed(s.handleAPIAgentCreate))))
	mux.HandleFunc("GET /ui/agents/repos", s.requireSession(s.handleAgentRepoOptions))
	mux.HandleFunc("GET /api/openrouter/models", s.requireSession(s.handleOpenRouterModels))
	// 🔴 STARTING AN AGENT NEEDS A FRESH SIGN-IN (operator decision "Gate
	// dispatch only"; stepup_gate.go). Stop does not.
	// The pattern is spelled literally (it must equal agentStartGate.route,
	// which requireFreshSignIn checks against freshGates): provisioner_seam_test
	// derives the provisioner's routes from literal patterns only.
	mux.HandleFunc("POST /agents/{id}/start", s.requireSession(s.requireFreshSignIn(s.requireLifecycleProvisioner(s.handleAgentStart), agentStartGate)))
	mux.HandleFunc("POST /agents/{id}/stop", s.requireSession(s.requireLifecycleProvisioner(s.handleAgentStop)))
	mux.HandleFunc("POST /agents/{id}/wake", s.requireOperatorWrite(s.handleAgentWake))
	mux.HandleFunc("POST /agents/waiting-starts/{id}/cancel", s.requireOperatorWrite(s.handleWaitingStartCancel))
	// Credential rotation (team_admin.go): the owner's own agent, or a team
	// agent by a manager of its team, as the team. Same-origin, like every
	// form that changes an agent's identity. NOT behind
	// requireLifecycleProvisioner: it reaches the provisioner only through
	// the CredentialRotator assertion, which a nil provisioner fails — a 501
	// that says so, never a 200 that did nothing.
	mux.HandleFunc("POST /agents/{id}/credentials/rotate", s.requireOperatorWrite(s.handleAgentRotateCredentials))
	mux.HandleFunc("POST /agents/{id}/name", s.requireSession(s.handleAgentName))
	mux.HandleFunc("POST /agents/{id}/model", s.requireSession(s.handleAgentModel))
	// The × on the chief's failed-turn notice (agent_outcome_dismiss.go):
	// same-origin, the owner's own chief only.
	mux.HandleFunc("POST /agents/{id}/outcome/dismiss", s.requireOperatorWrite(s.handleAgentOutcomeDismiss))
	// Same-origin, like every other form that changes where the chief's turns
	// go (requireOperatorWrite): a cross-site POST could otherwise open sessions
	// or move the default session plugin deliveries and `chief ask` land in.
	mux.HandleFunc("POST /agents/{id}/sessions", s.requireOperatorWrite(s.handleAgentSessionCreate))
	mux.HandleFunc("POST /agents/{id}/sessions/{sid}/default", s.requireOperatorWrite(s.handleAgentSessionDefault))
	// The chief's primary and side chats (chief_chats.go).
	s.registerChiefChatRoutes(mux)
	// The fleet digest card (fleet_digest.go).
	s.registerFleetDigestRoutes(mux)
	s.registerMorningReportRoutes(mux)
	mux.HandleFunc("DELETE /agents/{id}", s.requireSession(s.requireLifecycleProvisioner(s.handleAgentDelete)))
	mux.HandleFunc("GET /agents/{name}", s.requireSession(s.handleAgentDetail))
	// Live transcript partial: the detail page's #chat-log re-fetches this on the
	// sse:chat.reply event so a SERVER-SIDE (kickoff) turn — which never streams over
	// this page's WS — appears without a reload.
	mux.HandleFunc("GET /ui/agents/{name}/chat-log", s.requireSession(s.handleAgentChatLog))
	mux.HandleFunc("GET /ui/agents/{name}/task", s.requireSession(s.handleAgentTaskModal))
	// The agent page's Open button and its panel's Pages tab (plugin_chip.go).
	mux.HandleFunc("GET /ui/agents/{name}/open-button", s.requireSession(s.handleAgentOpenButton))
	mux.HandleFunc("GET /ui/agents/{name}/session-pages", s.requireSession(s.handleAgentSessionPages))
	mux.HandleFunc("GET /ui/agents/{name}/session-asks", s.requireSession(s.handleAgentSessionAsks))
	// One dispatched agent's card in the chief's chat (chat_log_live.go): the
	// card's own refresh, and the live stream's.
	mux.HandleFunc("GET /ui/dispatch-card", s.requireSession(s.handleDispatchCard))
	// The inline ask cards' live read (ask_cards.go).
	mux.HandleFunc("GET "+ui.AskCardsPath, s.requireSession(s.handleAskCards))
	mux.HandleFunc("GET /agents/{name}/logs/stream", s.requireSession(s.requireLifecycleProvisioner(s.handleAgentLogsStream)))
	mux.HandleFunc("GET /agents/{name}/ws", s.requireSession(s.requireGatewayProvisioner(s.handleAgentWS)))
	// The claude-code agent's live terminal (terminal.go): the page, and the
	// socket bridging it to a pty exec in the pod. requireSession ONLY — the
	// hook token must not open a terminal — and the socket is lifecycle, not
	// chat: it reaches the driver's exec, not the agent's gateway.
	// A message as a form post (agent_send.go): the Terminal page's composer,
	// and the chat form when its socket cannot carry it. GET is where such a
	// post lands when it comes back from a sign-in at a forward-auth edge.
	//
	// ⚠ The gateway check sits OUTSIDE the same-origin one (requireOperatorWrite
	// is the session and same-origin wrappers, spelled out here to put it
	// between them): "this build cannot deliver a message at all" is the more
	// useful refusal, and the one provisioner_seam_test.go drives every route
	// on its ledger for.
	mux.HandleFunc("POST /agents/{name}/send", s.requireSession(s.requireGatewayProvisioner(s.requireSameOrigin(s.handleAgentSend))))
	mux.HandleFunc("GET /agents/{name}/send", s.requireSession(s.handleAgentSendAgain))
	mux.HandleFunc("GET /agents/{name}/terminal", s.requireSession(s.handleAgentTerminalPage))
	mux.HandleFunc("GET /agents/{name}/terminal/ws", s.requireSession(s.requireLifecycleProvisioner(s.handleAgentTerminalWS)))
}

// agentsListEntries builds the entries the sidebar, the session switcher and
// home (homeTarget) read: every agent and mirrored window, as views, each
// agent with its STORED status — none of those surfaces shows a pod's live
// status, so none of them holds a page's first byte on the apiserver. (The
// live instance read was the retired Agents list page's.)
func (s *Server) agentsListEntries(ctx context.Context) ([]ui.AgentCardView, []ui.MirrorCardView, error) {
	list, err := s.ext.Agents.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	// A host officer instance's row is never provisioned and is seen as its
	// window (agents.ProvisionedOnly; the hostRowConsumers ledger).
	list = agents.ProvisionedOnly(list)
	// A chief its owner turned off is left out of the list, the sidebar and the
	// switcher (chief_toggle.go). It is not deleted: turning it on lists it again.
	list = s.withoutOffChief(ctx, list)

	// nil = "live state was not observed": the stored status (liveStatusIndexed).
	var instIdx map[string]*provision.Instance
	// 🔴 MOST RECENTLY ACTIVE FIRST, BY agents.LastActivity — the same definition
	// GET /api/agents publishes as lastActivityAt. The store's own order
	// (created_at DESC) is left alone because the machine read documents
	// "newest-first as the store returns them" to its consumers; only this view
	// re-orders. One batched transcript read serves both the order and the
	// sidebar's recency dot, so the two cannot disagree.
	lastMsg := s.lastMessageByAgents(ctx, list)
	agents.SortByLastActivity(list, lastMsg)

	// The viewer's pins, read once: each view is marked, and the switcher orders
	// the pinned ones first (ui's orderList — the one place that orders by pin,
	// and that interleaves these agents with the mirrored entries by activity;
	// the order above decides ties among agents).
	pinned := s.pinSet(ctx)
	cards := make([]ui.AgentCardView, 0, len(list))
	isChief := chiefPredicate(list)
	// The viewer's session focus (internal/focus), read once for every card.
	focused := s.focusIndex(ctx)
	// Each agent's latest session, read once for every card (ui.AgentSessionHref).
	ids := make([]int64, 0, len(list))
	for _, a := range list {
		ids = append(ids, a.ID)
	}
	latest := s.latestSessionIDs(ctx, ids)
	protected := s.deleteProtection(list)
	for _, a := range list {
		v := s.cardViewIndexed(a, instIdx, lastMsg[a.ID], latest[a.ID], isChief, pinned, focused)
		v.DeleteProtected = protected(a)
		cards = append(cards, v)
	}
	// Each TEAM agent's team (withAgentTeams): its sidebar group, and the
	// switcher's and palette's label.
	s.withAgentTeams(ctx, list, cards)
	// The viewer's mirrored sessions (internal/mirror), from the plugin's
	// in-memory hub, scoped to this request's principal. ui's orderList
	// interleaves them with the agents by activity.
	mirrors := s.mirrorCards(ctx, pinned, focused)
	// THE chief — where `/` opens — is marked from the same rule homeTarget
	// reads (primaryChief), so the sidebar pins exactly the agent home opens.
	if pc, ok := primaryChief(ownedBy(list, requestOwner(ctx))); ok {
		for i := range cards {
			cards[i].PrimaryChief = cards[i].ID == pc.ID
		}
	}
	// Each entry's previous focus titles, one read for all of them (the
	// command palette's search: withPreviousTitles).
	s.withPreviousTitles(ctx, cards, mirrors)
	// The viewer's tags on each entry, one read for all of them: the palette's
	// and the dock's words, and the ⋯ menu's tag editor (session_tags.go).
	s.withSessionTags(ctx, cards, mirrors)
	s.withCardAttention(ctx, cards, mirrors)
	// The Idle section (ui.InIdleSection), with the server's clock, after the
	// pins are marked: decided on every build, so an entry active again leaves
	// it on the next refresh.
	ui.MarkIdle(cards, mirrors, s.now(), s.ext.AgentsIdleAfter)
	// The sessions a running successor replaced (succession.go): the
	// sidebar's Superseded group. One read for all of them.
	if sup := s.supersededKeys(ctx); len(sup) > 0 {
		for i := range mirrors {
			mirrors[i].Superseded = mirrors[i].FocusKey != "" && sup[mirrors[i].FocusKey]
		}
	}
	// The viewer's TEAMS' mirrored sessions (team sharing 2b.3), each in its
	// team's group, added after every decorator above: those read the
	// viewer's own pins, names, tags and attention by host name or session
	// key, and none of them is a team session's (teamMirrorCards).
	mirrors = append(mirrors, s.teamMirrorCards(ctx)...)
	return cards, mirrors, nil
}

// kindChoices is what the caller may create (agent_dispatch's targets read it): the enabled kinds,
// the caller's OWN Claude account names (never tokens — and never the admin's
// pool for a member), and which kinds the caller has no credential for.
func (s *Server) kindChoices(ctx context.Context) ui.KindChoices {
	k := ui.KindChoices{Kinds: s.ext.enabledKinds()}
	if s.ext.Kinds != nil {
		owner := callerID(ctx)
		if names, err := s.ext.Kinds.ClaudeAccounts(ctx, owner); err == nil {
			k.Accounts = names
		} else {
			s.logger.Printf("agents: user %d's Claude accounts: %v", owner, err)
		}
		k.Unavailable = s.ext.Kinds.Unavailable(ctx, owner)
	}
	return k
}

// callerID is the acting principal's user, or 0 (no user: every per-owner
// answer is then "nothing").
func callerID(ctx context.Context) int64 {
	if p, ok := authz.From(ctx); ok && !p.All() {
		return p.UserID
	}
	return 0
}

// handleAgentRepoOptions serves /ui/agents/repos: the repo combobox <li> options
// (slow — hits the GitHub API), swapped in over the skeleton.
//
// ?owner=<id> names WHOSE object the picker is for (a team task's edit modal,
// the new-task form's Owner select): the list is then the repositories THAT
// owner's agents may use (githubAppForOwner), never the viewer's. A team is
// answered only to an operator or above in it (the role that files and edits
// its tasks); anyone else, and any other owner, gets an empty list. That is
// the form's rule, NOT a secrecy boundary: a viewer of a listed team already
// sees the App's repository names on the team's repo card and through the
// team chief's repos_list.
func (s *Server) handleAgentRepoOptions(w http.ResponseWriter, r *http.Request) {
	repos := make([]ui.RepoView, 0)
	if list, err := s.repoPickerRepos(r.Context(), r.URL.Query().Get("owner")); err == nil {
		for _, rp := range list {
			repos = append(repos, ui.RepoView{FullName: rp.FullName, Private: rp.Private})
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.RenderRepoOptions(w, repos); err != nil {
		s.logger.Printf("agents: render repo options: %v", err)
	}
}

// repoPickerRepos is the repository picker's list for the object owner names
// ("" or the viewer: the viewer's own; see handleAgentRepoOptions).
func (s *Server) repoPickerRepos(ctx context.Context, owner string) ([]github.Repo, error) {
	owner = strings.TrimSpace(owner)
	p := authz.MustFrom(ctx)
	if owner == "" || owner == strconv.FormatInt(p.UserID, 10) {
		return s.githubReposForOwner(ctx, p.UserID)
	}
	id, err := strconv.ParseInt(owner, 10, 64)
	if err != nil || id <= 0 {
		return nil, errNoGitHub
	}
	if role, in := p.TeamScope().RoleIn(id); !in || !role.AtLeast(authz.TeamOperator) {
		return nil, errNoGitHub
	}
	return s.githubReposForOwner(ctx, id)
}

// handleAgentStatusIcon serves GET /ui/agents/{id}/status: the bare status icon
// (no label) for the agent page's status strip, reflecting live pod state.
// It loads the agent, computes the live status against pods (when a provisioner
// is wired) exactly like handleAgentDetail, else falls back to the stored status,
// and writes ui.RenderStatusIcon. Polled by the strip (ui's agentStripBody,
// every 10s).
func (s *Server) handleAgentStatusIcon(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	a, err := s.ext.Agents.Get(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		s.logger.Printf("agents: status %d: %v", id, err)
		http.Error(w, "could not load agent", http.StatusInternalServerError)
		return
	}
	status := shownStatus(a, s.liveStatus(ctx, a))
	awaiting := s.AwaitingApproval(a.ID)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The strip says what it was drawn with (ui.StatusPollPath); when that is no
	// longer true, the strip is asked to re-fetch (ui.AgentsAwaitingEvent).
	stale := false
	if drawn := r.URL.Query().Get("awaiting"); drawn != "" && (drawn == "1") != awaiting {
		stale = true
	}
	// The work chip too (agent_work.go): a report that expired is announced by no
	// POST, so this poll is what takes a dead pod's chip off the strip.
	if drawn := r.URL.Query().Get("work"); drawn != "" && drawn != ui.WorkPollToken(s.cardWork(a.ID, status)) {
		stale = true
	}
	// And the status itself: the poll swaps only its icon, so the strip's
	// data-agent-status — which the ⋯ menu's Start/Stop follows — is redrawn by
	// asking for the strip when the status moved.
	if drawn := r.URL.Query().Get("status"); drawn != "" && drawn != status {
		stale = true
	}
	if stale {
		w.Header().Set("HX-Trigger", ui.AgentsAwaitingEvent)
	}
	if err := ui.RenderStatusIcon(w, status, awaiting); err != nil {
		s.logger.Printf("agents: render status %d: %v", id, err)
	}
}

// handleNotifications serves GET /ui/notifications: the agent-reply panel rows
// plus the out-of-band FAB badge, built from the per-agent unread summary. The
// shell's FAB hx-gets this on load, on the SSE chat.reply event, and on a poll.
func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	unread, err := s.ext.Agents.UnreadByAgent(ctx)
	if err != nil {
		s.logger.Printf("agents: unread by agent: %v", err)
		// Degrade to an empty panel (badge hidden) rather than 500 the shell.
		unread = nil
	}
	rows := make([]ui.NotificationRow, 0, len(unread))
	for _, u := range unread {
		rows = append(rows, ui.NotificationRow{
			Name: u.AgentName, SessionID: u.SessionID, Count: u.Count,
			SessionName: s.agentName(ctx, agents.Agent{ID: u.AgentID, Name: u.AgentName, DisplayName: u.DisplayName, DisplayNameSource: u.DisplayNameSource}),
		})
	}
	active := s.activeNotificationRows(ctx)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.RenderNotifications(w, active, rows); err != nil {
		s.logger.Printf("agents: render notifications: %v", err)
	}
}

// activeNotificationRows resolves the server-side active-agent registry into UI
// rows: a display name + a deep-link session for each, plus a live phase or a
// relative "Xm ago" label. Best-effort — a per-agent lookup failure links to the
// bare detail page (the server redirects it to the active session) rather than
// dropping the row or failing the panel.
func (s *Server) activeNotificationRows(ctx context.Context) []ui.ActiveRow {
	if s.ext.Agents == nil {
		return nil
	}
	now := s.activeAgentsNow()
	entries := s.activeAgentsList(requestOwner(ctx))
	rows := make([]ui.ActiveRow, 0, len(entries))
	for _, e := range entries {
		row := ui.ActiveRow{
			Name:     e.Name,
			Phase:    e.Phase,
			InFlight: e.InFlight,
		}
		if !e.InFlight {
			row.Since = humanizeSince(now.Sub(e.At))
		}
		// Resolve display name + latest session to deep-link, on the caller's
		// own (row-level-secured) context. 🔴 AN AGENT THE CALLER CANNOT READ IS
		// DROPPED, not shown by name: the registry is server-wide, and this
		// lookup is the second, independent owner check behind the list's
		// filter (it used to keep the row "non-fatally" — which, with a second
		// user, named that user's agent in this one's panel).
		a, err := s.ext.Agents.GetByName(ctx, e.Name)
		if err != nil {
			continue
		}
		row.SessionName = s.agentName(ctx, a)
		if sess, serr := s.ext.Agents.LatestOrCreateSession(ctx, a.ID, a.Name); serr == nil {
			row.SessionID = sess.ID
		}
		rows = append(rows, row)
	}
	return rows
}

// humanizeSince renders an elapsed duration as a compact "just now" / "Xs ago" /
// "Xm ago" label for the recently-active notification rows.
func humanizeSince(d time.Duration) string {
	if d < 5*time.Second {
		return "just now"
	}
	if d < time.Minute {
		return strconv.Itoa(int(d.Seconds())) + "s ago"
	}
	return strconv.Itoa(int(d.Minutes())) + "m ago"
}

// handleSessionRead handles POST /agents/sessions/{sid}/read: clear a session's
// unread replies (the chat client calls this when a turn finishes). Responds 204.
func (s *Server) handleSessionRead(w http.ResponseWriter, r *http.Request) {
	sid, err := strconv.ParseInt(r.PathValue("sid"), 10, 64)
	if err != nil {
		http.Error(w, "bad session id", http.StatusBadRequest)
		return
	}
	// Never another person's chat with an officer (otherPersonsOfficerChat):
	// a team member could otherwise clear it, the same 404 as a session the
	// viewer cannot read.
	if sess, err := s.ext.Agents.GetSession(r.Context(), sid); err == nil && otherPersonsOfficerChat(r.Context(), sess) {
		http.NotFound(w, r)
		return
	}
	if err := s.ext.Agents.MarkSessionRead(r.Context(), sid); err != nil {
		s.logger.Printf("agents: mark session %d read: %v", sid, err)
		http.Error(w, "could not mark read", http.StatusInternalServerError)
		return
	}
	s.phoneChanged(requestOwner(r.Context())) // no event says a chat was read
	w.WriteHeader(http.StatusNoContent)
}

// cardViewIndexed is the ONE place an agent row becomes a card view.
//
// 🔴 IT IS ONE FUNCTION BECAUSE IT WAS TWO, AND THE DUPLICATE IS WHAT LET A FIELD
// BE RENDERED ON ONE SURFACE AND NOT THE OTHER. handleAgentsContent open-coded
// this literal for the LIST and cardViewFor wrote its own for the single-card
// re-render (the inline rename's Cancel, GET /ui/agents/{id}/card) — the same
// eleven fields, spelled twice, with the only difference being that one fetched
// the instance index itself. A view composed in two places is a view that
// disagrees with itself after the next additive field: one surface would show
// a badge the other drops, which reads as "the warning went away". (The list
// and the single-card re-render are retired; the sidebar, the switcher and the
// agent page all read this one.)
// TestOneCardComposerFeedsEverySurface pins the single site.
//
// The status is reconciled against live instances through liveStatusIndexed, so
// callers in a loop pass an index they fetched once; agentPageCard is the
// single-agent spelling.
func (s *Server) cardViewIndexed(a agents.Agent, idx map[string]*provision.Instance, lastMsg time.Time, sessionID int64, isChief func(agents.Agent) bool, pinned pins.Set, focused focusIndex) ui.AgentCardView {
	status := shownStatus(a, liveStatusIndexed(a, idx))
	return ui.AgentCardView{
		Waking: a.Waking(),
		// SessionID: the latest session, read once per render by the caller — what
		// every link to this agent names (ui.AgentCardView.PageHref).
		ID: a.ID, Name: a.Name, DisplayName: a.DisplayName, SessionName: focused.agentName(a), SessionID: sessionID,
		Kind: agents.ResolveKind(a.Kind), CCAccount: a.CCAccount, WorkerPool: a.WorkerPool,
		Repo: a.Repo, Status: status, KickedOff: a.KickedOff, Model: a.Model,
		// 🔴 THE BOOLEAN, NEVER a.PendingNote. agents.KickoffOwed reads the note to
		// answer whether one is outstanding; what crosses into the view layer is its
		// answer. The note is operator-authored text and this repository is public.
		KickoffOwed: agents.KickoffOwed(a),
		// Same rule: the predicate's answer and the SCRUBBED text, never raw
		// kickoff_error — a failed turn's error can quote a runtime body that echoes
		// the note. agents.KickoffFailureText is the one reader both tiers use.
		KickoffFailed:  agents.KickoffFailed(a),
		KickoffFailure: agents.KickoffFailureText(a),
		// Decided from the RAW kickoff_error (its muster-written prefix); only the
		// boolean crosses into the view.
		KickoffResendSafe: agents.KickoffResendSafe(a),
		// Decided from kickoff_error's muster-written prefix too; the boolean crosses.
		KickoffAwaitingGrant: agents.KickoffAwaitingGrant(a),
		GitHubProblem:        s.githubAgentProblem(a),
		// The outcome and its reason (agent_outcome.go), scrubbed of the note.
		Outcome:       a.Outcome,
		OutcomeReason: agents.ScrubNote(a.OutcomeReason, a.PendingNote),
		// The failure's kind as stored (migration 0249): the notice's words.
		OutcomeFailure: outcomeFailureView(a),
		// The failure's key for its × (agent_outcome_dismiss.go), and whether
		// the owner dismissed THIS failure (Fail clears the mark).
		OutcomeAt:        outcomeAtKey(a),
		OutcomeDismissed: outcomeDismissed(a),
		Namespace:        a.Namespace,
		NoteID:           a.NoteID, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
		LastActiveAt: agents.LastActivity(a, lastMsg),
		// The ONE chief predicate's answer (chief_agent.go), so the menu never
		// offers a Delete the server would refuse.
		IsChief: isChief(a),
		// The officer it is an instance of (officerOfRow, THE binding rule),
		// "" for none: the sidebar draws it through its officer's row.
		Officer: s.officerKeyOf(a),
		// The viewer's pin (internal/pins), read once per render by the caller.
		Pinned: pinned.Agent(a.ID),
		// The agent's focus (internal/focus), read once per render by the caller.
		Focus: focused.view(focus.AgentSubject(a.ID)),
		// The polled badge's own answer (in memory), so the waiting predicate
		// (ui's listEntry.waiting) finds an agent blocked at a permission prompt.
		AwaitingApproval: s.AwaitingApproval(a.ID),
		// The pod's live work counts (agent_work.go): none unless it is running,
		// and expired when stale.
		Work: s.cardWork(a.ID, status),
	}
}

// agentPageCard is the agent page's card view (ui.AgentDetailView.Card): what
// its status strip, ⋯ menu and notices draw — the retired Agents list's card,
// composed by the ONE composer (cardViewIndexed) against the instance index
// the page already read (idx: its status is the page's), so the strip and the
// page cannot disagree. The chief answer needs the whole list; a failed read
// degrades to the reserved-slug half of the predicate (the menu may then offer
// a Delete the server still refuses — the safe direction to be wrong in).
func (s *Server) agentPageCard(ctx context.Context, a agents.Agent, idx map[string]*provision.Instance) ui.AgentCardView {
	list, err := s.ext.Agents.List(ctx)
	if err != nil {
		s.logger.Printf("agents: page card %d: list for chief check: %v", a.ID, err)
		list = nil
	}
	v := s.cardViewIndexed(a, idx, time.Time{}, 0, chiefPredicate(list), pins.Set{}, nil)
	v.DeleteProtected = s.deleteProtection(list)(a)
	v.CanRotateCredentials = s.canRotateCredentials(ctx, a)
	// The viewer is this agent's person-owner (a team's agent has none): what
	// the chief's failed-turn × needs, since only its owner can use it
	// (agent_outcome_dismiss.go).
	v.ViewerOwns = requestOwner(ctx) > 0 && a.OwnerID == requestOwner(ctx)
	if v.IsChief && v.ViewerOwns {
		v.WaitingStarts = s.waitingStarts(ctx)
	}
	return v
}

// handleAgentHeader serves GET /ui/agents/{id}/header: the agent page's status
// strip, with its ⋯ menu and notices out of band (ui.RenderAgentHeader).
func (s *Server) handleAgentHeader(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	a, err := s.ext.Agents.Get(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		s.logger.Printf("agents: header %d: %v", id, err)
		http.Error(w, "could not load agent", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := ui.RenderAgentHeader(w, s.agentPageCard(ctx, a, s.instanceIndex(ctx))); err != nil {
		s.logger.Printf("agents: render header %d: %v", id, err)
	}
}

// handleAgentName handles POST /agents/{id}/name: update the agent's display
// name (the slug Name is immutable). The agent page's rename form posts it;
// with htmx the answer renames the page that posted it IN PLACE — its header,
// its tab title, its dialogs and the switcher (name_drift.go), the sidebar by
// agents:changed. A blank name falls back to the slug.
func (s *Server) handleAgentName(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	a, err := s.ext.Agents.Get(ctx, id)
	if err == nil {
		// The one writer (session_rename.go), which the chief's
		// session_rename shares: validation, and a Save of the name it
		// already has stores nothing. renamed is the agent as it is now.
		var renamed agents.Agent
		if _, renamed, err = s.renameAgent(ctx, a, r.FormValue("name")); err == nil {
			// With htmx, IN PLACE on the page that posted it (name_drift.go);
			// a plain form post (no script) is sent back to the agent's page
			// with a 303, as the mirrored session's rename route does.
			if r.Header.Get("HX-Request") == "" {
				http.Redirect(w, r, ui.AgentPath(a.Name), http.StatusSeeOther)
				return
			}
			s.answerAgentRenamed(w, r, renamed)
			return
		}
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		http.NotFound(w, r)
	case errors.Is(err, focus.ErrBadName):
		http.Error(w, "A name is 1 to 60 characters.", http.StatusBadRequest)
	default:
		s.logger.Printf("agents: set name %d: %v", id, err)
		http.Error(w, "could not update name", http.StatusInternalServerError)
	}
}

// advanceTaskToInProgress flips a task open→in_progress after a dispatch. It
// re-reads the task's current status and only advances it when still open, so a
// task already in a later state (ready_for_review / complete) is never
// downgraded. Best-effort: every failure is logged and swallowed so a status
// hiccup can't fail the dispatch.
func (s *Server) advanceTaskToInProgress(ctx context.Context, noteID int64) {
	if s.ext.Notes == nil {
		return
	}
	n, err := s.ext.Notes.Get(ctx, noteID)
	if err != nil {
		s.logger.Printf("agents: dispatch status get task %d: %v", noteID, err)
		return
	}
	// A reference advances (a queued in_progress for its upstream) only from
	// an open SNAPSHOT: one already in progress upstream (dispatchableStatus
	// lets the chief start an agent on it) needs no write, and one in review
	// or complete there must not be pulled back.
	from := n.Status
	if n.Ref != nil {
		from = n.Ref.Snapshot.Status
	}
	if from != notes.StatusOpen {
		return
	}
	if _, err := s.setNoteStatus(ctx, writerDispatchAdvance, noteID, notes.StatusInProgress); err != nil {
		// A reference's advance is queued for its upstream (task_ref_queue.go),
		// which broadcast already: the row moves when the plugin confirms.
		if !errors.Is(err, errQueuedUpstream) {
			s.logger.Printf("agents: dispatch status set task %d in_progress: %v", noteID, err)
		}
		return
	}
	// 🔴 BROADCAST AFTER THE COMMIT, AND THIS IS THE ONLY POST-COMMIT EVENT THE
	// DISPATCH EMITS. This used to read "Every other status writer in this package
	// broadcasts; this one did not" — MEASURED FALSE (upstream task 487 item 1):
	// the HUMAN route (PATCH /tasks/{id}/status) broadcast nothing either, because
	// its htmx response swaps the card and that was mistaken for reaching every
	// client. It reaches only the browser that asked. Both are fixed now — the
	// human/machine pair broadcasts from applyTaskStatus, this one from here —
	// but do not restate "every other writer broadcasts" as a premise: the writers
	// that call setNoteStatus directly still each broadcast from their own
	// handler, so the property holds by repetition, not by construction.
	//
	// Before the fix the ONLY nudge a dispatch produced was the
	// agent.changed fired from inside createAndDispatchAgent — which happens
	// BEFORE this write. Measured: the re-fetch that event triggers is issued at
	// +233ms and reads the task still `open`, 41ms before this commit lands.
	//
	// Two things follow. Other open tabs and the board learned of the advance
	// only by accident (an agent status tick, or a resync). And the 204 branch in
	// the (since deleted) dispatch form's handleAgentCreate promised "taskDetailLive re-fetches on the next
	// sse:agent.changed / muster:resync anyway" — a promise nothing kept, since
	// the agent.changed for THIS dispatch had already fired. This broadcast is
	// what makes it true: it is emitted after the status is committed, so the
	// re-fetch it triggers reads in_progress, and the stale-card guard in
	// resyncScript keeps the earlier, older read from landing on top of it.
	s.broadcast(ctx, EventTaskChanged, strconv.FormatInt(noteID, 10))
}

// dispatchParams are the inputs to create + provision an agent.
type dispatchParams struct {
	// Settled, when set, runs once the background dispatch (or start) of the
	// new agent rec has ended, with its error: a manager's team chief
	// provision is audited then (team_admin.go). It runs at once for a save,
	// which starts nothing. nil: nothing.
	Settled func(rec agents.Agent, err error)
	// Name is a fixed slug (today: only agents.ChiefName, from handleChiefProvision);
	// empty → auto-generated by BuildUniqueAgentName. ⚠ It read "e.g. the operator"
	// until upstream task #653 phase two deleted handleOperatorProvision, which was
	// the other caller.
	Name string
	// DisplayName, when set, is used verbatim as the agent's human-facing name
	// (an explicit override). When empty and NoteID is set, createAndDispatchAgent
	// derives a task-labelled name ("#<id> · <title>"); otherwise it falls back to
	// the slug Name.
	DisplayName string
	// DisplayNameSource is who chose DisplayName (agents.NameDispatch for a
	// task's, agents.NameSystem for a role's: the chief, an officer). It
	// ranks the name (internal/sessionname): both outrank the session's auto
	// name, so neither changes on its own. "" with a DisplayName is
	// agents.NameDispatch.
	DisplayNameSource string
	Repo              string
	RepoBranch        string // explicit branch; empty → resolved to the repo's GitHub default (fallback "main")
	Model             string
	NoteText          string
	NoteID            *int64
	Kickoff           bool
	// Kind is the agent kind to create ("" = agents.KindGateway). It must be one
	// Extensions.Kinds enables.
	Kind string
	// CCAccount PINS a claude-code agent's Claude account; "" lets the pool
	// choose. Refused for any other kind.
	CCAccount string
	// CCAccountChosen says CCAccount was already chosen BY THE POOL (the chief
	// replacement resolves its account before it deletes the old chief), so it
	// is not a pin: the agent is created unpinned and fails over by default.
	CCAccountChosen bool
	// CCFailover opts a PINNED agent in to account failover
	// (agents.Agent.CCFailover); an unpinned one fails over without it.
	CCFailover bool
	// WorkerPool makes a claude-code agent a member of that machine-job worker
	// pool (agents.Agent.WorkerPool); "" for none. Refused for any other kind
	// and for a name agents.ValidWorkerPool refuses.
	WorkerPool string
	// StartWithoutKickoff brings the new agent up with Provisioner.Start
	// instead of Dispatch: an instance with no first turn claimed — what the
	// deleted form's "Save for later, then Start" ended in — WITHOUT the save. The row
	// is created `provisioning` and Start keeps it so; a save would store
	// `stopped` first, and in that window the agent would drop out of the
	// chief's live count (agent_dispatch's worker_pool without a prompt).
	StartWithoutKickoff bool
	// DispatchedBy is the chief agent starting this one (agent_dispatch), 0 for
	// every other door: its outcome is then also said in that chief's chat
	// (agent_outcome.go).
	DispatchedBy int64
	// TrackOutcome: this start is a DISPATCH whose work must end in an outcome
	// (agent_outcome.go) — POST /api/agents and the chief's agent_dispatch. An
	// officer's instance and the chief's own provisioning are not tracked.
	TrackOutcome bool
}

// claudeCodeNoModel is the sentence a model write on a claude-code agent is
// refused with: changing an existing agent's model (handleAgentModel), and a
// create naming a model outside agents.DispatchClaudeModel (claudeCodeModelRefusal).
const claudeCodeNoModel = "a claude-code agent has no per-agent model (the CLI's own settings choose it); leave the model unset"

// claudeCodeModelRefusal is a create's model check on a claude-code agent: ""
// for none (the account's default) or an allowed Claude model
// (agents.DispatchClaudeModel: ClaudeCodeModels or ClaudePoolDispatchModel,
// pinned on the agent's pod through podagent.EnvModel), else the refusal.
//
// 🔴 ONLY THE ALLOWED IDS, NEVER "ANY CLAUDE-SHAPED STRING": the model is argv
// to the CLI and spends the pool's accounts, so a guess the chief makes is
// refused, naming what is allowed.
//
// Or one of OpenAI's, which makes it run Codex (agents.RunsCodex), where that is offered.
func (s *Server) claudeCodeModelRefusal(ctx context.Context, model string) string {
	if model == "" || agents.DispatchClaudeModel(model) {
		return ""
	}
	if agents.RunsCodex(agents.KindClaudeCode, model) {
		return s.codexTaskRefusal(callerID(ctx))
	}
	return fmt.Sprintf("model %q is not one a claude-code agent may be pinned to: leave it unset for the account's default, "+
		"or use one of %s", model, strings.Join(append(slices.Clone(agents.ClaudeCodeModels), agents.ClaudePoolDispatchModel), ", "))
}

// ErrDispatchRefused marks a dispatch refused before anything was created: a
// kind this deployment does not enable, an account pin for a kind that has none,
// or a claude-code pool with no usable account.
var ErrDispatchRefused = errors.New("dispatch refused")

// resolveKind is resolveKindAccount's kind half: the kind a dispatch names,
// resolved, known, enabled on this deployment and usable by the caller — or the
// refusal. The chief's agent_dispatch asks it BEFORE it spends a reservation, so
// a kind it can never start is refused without one; createAndDispatchAgent asks
// it again, through resolveKindAccount.
func (s *Server) resolveKind(ctx context.Context, want string) (string, error) {
	kind := agents.ResolveKind(strings.ToLower(want))
	if !agents.ValidKind(kind) {
		return "", fmt.Errorf("%w: unknown agent kind %q", ErrDispatchRefused, want)
	}
	if !s.ext.kindEnabled(kind) {
		return "", fmt.Errorf("%w: agent kind %q is not enabled on this deployment (MUSTER_AGENT_KINDS)", ErrDispatchRefused, kind)
	}
	// 🔴 A KIND THE CALLER HAS NO CREDENTIAL FOR IS REFUSED HERE, BEFORE THE ROW,
	// with the sentence that says what to add — never dispatched onto the
	// admin's credentials. (The pod-spec path refuses it again from the owner's
	// own credentials: internal/agentprovision.specFor.)
	if s.ext.Kinds != nil {
		if why := s.ext.Kinds.Unavailable(ctx, callerID(ctx))[kind]; why != "" {
			return "", fmt.Errorf("%w: %s", ErrDispatchRefused, why)
		}
	}
	return kind, nil
}

// resolveKindAccount decides a new agent's kind and Claude account, BEFORE its
// row exists.
//
// 🔴 THE ACCOUNT IS CHOSEN HERE, ONCE, AND STORED ON THE ROW — the agent keeps
// it until an account failover moves it (internal/ccfailover; migration 0003's
// trigger refuses every other change). Every later build of this agent's spec
// reads the stored name; nothing else re-selects.
func (s *Server) resolveKindAccount(ctx context.Context, p dispatchParams) (kind, account string, err error) {
	if s.ext.ComposeChief != nil {
		return s.composeChiefKindAccount(ctx, p)
	}
	kind, err = s.resolveKind(ctx, p.Kind)
	if err != nil {
		return "", "", err
	}
	account, err = s.resolveAccount(ctx, kind, p.CCAccount, p.Model)
	if err != nil {
		return "", "", err
	}
	return kind, account, nil
}

// resolveAccount is resolveKindAccount's account half, for an already-resolved
// kind: the Claude account a new agent of kind runs on — pin when it names one
// of the caller's accounts, else the pool's choice — or the refusal. A pin on
// any other kind is refused, and so is a model on claude-code outside
// agents.DispatchClaudeModel (claudeCodeModelRefusal). It reads and
// writes nothing but the account pool's own read (SelectClaudeAccount), so a
// door that must refuse BEFORE it holds anything (dispatch_request) asks it
// too: one rule, the one POST /api/agents applies at the create.
func (s *Server) resolveAccount(ctx context.Context, kind, pin, model string) (string, error) {
	if kind != agents.KindClaudeCode {
		if pin != "" {
			return "", fmt.Errorf("%w: a Claude account can only be pinned for a %s agent", ErrDispatchRefused, agents.KindClaudeCode)
		}
		return "", nil
	}
	if why := s.claudeCodeModelRefusal(ctx, model); why != "" {
		return "", fmt.Errorf("%w: %s", ErrDispatchRefused, why)
	}
	if agents.RunsCodex(kind, model) {
		if pin != "" {
			return "", fmt.Errorf("%w: model %s runs in Codex, which uses no Claude account", ErrDispatchRefused, model)
		}
		return "", nil
	}
	// A repository IS taken: ccd checks it out before it starts
	// the CLI and runs the CLI in the checkout (agentspec.podRepo,
	// cmd/ccd/checkout.go).
	if s.ext.Kinds == nil {
		return "", fmt.Errorf("%w: no Claude account pool is configured", ErrDispatchRefused)
	}
	account, err := s.ext.Kinds.SelectClaudeAccount(ctx, callerID(ctx), pin)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDispatchRefused, err)
	}
	return account, nil
}

// checkWorkerPool is THE worker-pool rule of an agent's create (POST
// /api/agents and every door through createAndDispatchAgent, and
// dispatch_request before it holds): a pool is machine jobs', which run on
// claude-code agents only (migration 0041's agents_worker_pool_check refuses
// the row as well), and its name is agents.ValidWorkerPool's. A pool exists by
// its members: there is no registry of pools to look a name up in, so a valid
// name is a known pool (a new one forms with its first worker). nil for no
// pool.
func checkWorkerPool(kind, pool string) error {
	switch {
	case pool == "":
		return nil
	case kind != agents.KindClaudeCode:
		return fmt.Errorf("%w: worker_pool %q: only a %s agent can be a machine-job worker", ErrDispatchRefused, pool, agents.KindClaudeCode)
	case !agents.ValidWorkerPool(pool):
		return fmt.Errorf("%w: worker_pool %q is not 1-63 of [a-z0-9-], not starting with '-'", ErrDispatchRefused, pool)
	}
	return nil
}

// resolveRepoBranch decides which branch a repo-backed agent clones. An explicit
// branch wins; otherwise it looks up the repo's GitHub default branch (so a repo
// whose default isn't "main" — e.g. "trunk" — clones correctly), falling back to
// "main" when there's no repo info, no GitHub connection, or the lookup fails.
// Returns "" for a repo-less dispatch.
func (s *Server) resolveRepoBranch(ctx context.Context, repo, branch string) string {
	if branch != "" {
		return branch
	}
	if repo == "" {
		return ""
	}
	if b, err := s.githubDefaultBranch(ctx, repo); err == nil && b != "" {
		return b
	}
	return "main"
}

// dispatchDisplayName derives a task-labelled agent display name from a source
// task: "#<id> · <title>", where the title is the task body's first non-empty
// line. Falls back to just "#<id>" when the body has no usable text.
//
// 🔴 STORED UNCUT, TO A STORAGE BOUND ONLY. It used to be cut to 40 runes here,
// which landed mid-markdown — "Fix the [login page](https://example.com…" —
// and a cut link can never be plained at render. The title rule
// (internal/textplain) runs on the whole line at render, and the agent page
// header clamps the PLAIN text (clampTitle). dispatchTitleMaxRunes only keeps a runaway
// first line out of the row.
func dispatchDisplayName(noteID int64, noteText string) string {
	id := strconv.FormatInt(noteID, 10)
	title := truncate(strings.TrimSpace(firstNonEmptyLine(noteText)), dispatchTitleMaxRunes)
	if title == "" {
		return "#" + id
	}
	return "#" + id + " · " + title
}

// dispatchTitleMaxRunes bounds the stored task title in a dispatched agent's
// display name: generous, so a markdown link survives whole for the renderer.
const dispatchTitleMaxRunes = 300

// createAndDispatchAgent inserts an agent record and provisions it in the
// background (kickoff sends the note as the first message); a save (no kickoff,
// no StartWithoutKickoff) is only the `stopped` row, with no background step.
// Shared by the human dispatch form and the chief provision.
func (s *Server) createAndDispatchAgent(ctx context.Context, p dispatchParams) (agents.Agent, error) {
	kind, account, err := s.resolveKindAccount(ctx, p)
	if err != nil {
		return agents.Agent{}, err
	}
	// A worker pool is machine jobs', which run on claude-code agents only
	// (checkWorkerPool, the one rule).
	if err := checkWorkerPool(kind, p.WorkerPool); err != nil {
		return agents.Agent{}, err
	}
	if p.WorkerPool != "" && agents.RunsCodex(kind, p.Model) {
		return agents.Agent{}, fmt.Errorf("%w: a worker pool's jobs run in Claude Code, and model %s runs in Codex", ErrDispatchRefused, p.Model)
	}
	// 🔴 A CLAUDE-CODE AGENT'S REPOSITORY MUST BE A CONNECTED ONE, from every
	// door (the forms, the API, agent_dispatch): its session starts PRE-TRUSTED
	// in the checkout (ccd seed), so the repository's .claude/settings.json
	// (hooks, env) runs beside the subscription token. One predicate,
	// connectedRepo, the same agent_dispatch applies to every kind before it
	// reserves. Before the row, so a refusal creates nothing.
	if agents.RunsPodSupervisor(kind) && p.Repo != "" {
		if why := s.connectedRepo(ctx, p.Repo); why != "" {
			return agents.Agent{}, fmt.Errorf("%w: %s", ErrDispatchRefused, why)
		}
	}
	// 🔴 REFUSE A MODEL THE POD WILL HAVE NO CREDENTIAL FOR, BEFORE the record
	// exists. This is the FIRST of the two places an operator can set an agent's
	// model (the other is handleAgentModel); both call the same predicate so the
	// rule cannot be right in one and absent in the other. See
	// agents/modelauth.go for the measured failure this prevents — an agent that
	// runs forever on its FALLBACK model while reporting nothing wrong.
	//
	// 🔴 AND, FIRST, A MODEL THAT IS NOT IN THE CATALOGUE (model_validate.go): a
	// display name the runtime would read as a model of its default provider,
	// failing every turn while the agent read `running`. A name that maps to one
	// model is resolved to its id here; anything else is refused before the row.
	// A claude-code agent's model is a Claude one resolveKindAccount already
	// allowed (claudeCodeModelRefusal), never an OpenRouter catalogue id.
	if p.Model != "" && kind != agents.KindClaudeCode {
		model, err := s.checkAgentModel(ctx, p.Model)
		if err != nil {
			return agents.Agent{}, err
		}
		p.Model = model
	}
	if err := agents.ValidateModelCredential(p.Model); err != nil {
		return agents.Agent{}, err
	}
	name := p.Name
	if name == "" {
		n, err := agents.BuildUniqueAgentName(ctx, s.ext.Agents)
		if err != nil {
			return agents.Agent{}, err
		}
		name = n
	}
	// Name the agent after its source task when dispatched from one, so the agent
	// reads "#42 · fix the login bug" rather than the opaque slug. The k8s-safe
	// slug Name is left untouched (the pod/namespace key stays stable). An explicit
	// p.DisplayName wins; a task-less dispatch keeps the slug as the display name.
	displayName, nameSource := name, agents.NameDefault
	if p.DisplayName != "" {
		displayName, nameSource = p.DisplayName, agents.NameDispatch
		if p.DisplayNameSource != "" {
			nameSource = p.DisplayNameSource
		}
	} else if p.NoteID != nil {
		displayName, nameSource = dispatchDisplayName(*p.NoteID, p.NoteText), agents.NameDispatch
	}
	// 🔴 Namespace BELOW IS THE DEPLOYMENT'S PREFIX, NOT THIS PACKAGE'S CONSTANT.
	// It read agents.NamespaceFor(name) — the package default — while the driver
	// created `<MUSTER_AGENT_NAMESPACE_PREFIX><name>`, which shipped rows naming
	// namespaces that hold nothing and read as "never provisioned". Nothing places
	// anything with this value, so the disagreement failed nowhere. See
	// Extensions.AgentNamespacePrefix and Extensions.AgentNamespace.
	//
	// 🔴 A STOPPED CREATE ("save for later": no kickoff, no Start) IS INSERTED
	// `stopped`, NOT `provisioning`. Its old background step
	// (agentprovision.Adapter.Dispatch with kickoff=false) built nothing — no
	// driver call, no token — and only wrote `stopped`; it is no longer started
	// at all (below). Inserted `provisioning`, the row read as live until that
	// goroutine ran, AFTER the 201: the account
	// pool's live count (ccpool.PGStore.LiveCounts) counted it, so a create
	// right after it was steered to another account by Choose's fewest-live
	// rank. The pool worker (StartWithoutKickoff) keeps `provisioning`: it IS
	// coming up and must hold its live slot (TestAPoolWorkerStaysLiveWhileItStarts).
	// Guarded by TestAStoppedCreateDoesNotSteerTheNextAccountChoice.
	saved := !p.Kickoff && !p.StartWithoutKickoff
	status := agents.StatusProvisioning
	if saved {
		status = agents.StatusStopped
	}
	rec, err := s.ext.Agents.Create(ctx, agents.Agent{
		Name:              name,
		Namespace:         s.ext.AgentNamespace(name),
		DisplayName:       displayName,
		DisplayNameSource: nameSource,
		Repo:              p.Repo,
		RepoBranch:        s.resolveRepoBranch(ctx, p.Repo, p.RepoBranch),
		Model:             p.Model,
		NoteID:            p.NoteID,
		NoteText:          p.NoteText,
		PendingNote:       p.NoteText,
		Status:            status,
		Kind:              kind,
		CCAccount:         account,
		// A pin is an account the CALLER named; the pool's own choice is not.
		CCAccountPinned: account != "" && p.CCAccount != "" && !p.CCAccountChosen,
		CCFailover:      account != "" && p.CCFailover,
		WorkerPool:      p.WorkerPool,
	})
	if err != nil {
		return agents.Agent{}, err
	}
	// A first turn is owed: the agent's work now has an outcome to end in
	// (agent_outcome.go) — running until it answers, fails or goes quiet.
	if p.Kickoff && p.TrackOutcome {
		s.outcomeDispatched(ctx, rec, p.DispatchedBy)
	}
	// The agent was just created (provisioning, or stopped when saved): nudge open pages so a task's
	// linked-agent chip + the sidebar's agent list appear live (best-effort).
	s.agentChangedFor(requestOwner(ctx), rec.Name)
	// A claude-code agent with a repository asks for `github` NOW, so its
	// owner approves the push before the agent needs it (publishesToGitHub, requestGitHubAtDispatch).
	s.requestGitHubAtDispatch(ctx, rec)
	// 🔴 A SAVE STARTS NO BACKGROUND STEP. The row is already `stopped` (above),
	// which is all Provisioner.Dispatch(kickoff=false) would write — and it writes
	// it UNCONDITIONALLY, so a Start issued between this 201 and that goroutine
	// running was overwritten back to `stopped` over the instance the Start had
	// just brought up (and with first_started_at stamped, the reaper would later
	// tear down a live agent). Guarded by
	// TestAStartRightAfterASaveIsNotOverwrittenBackToStopped.
	if saved {
		if p.Settled != nil {
			p.Settled(rec, nil)
		}
		return rec, nil
	}
	// WithoutCancel: the dispatch outlives this request, but it must keep the
	// request's principal — row-level security scopes every store call the
	// adapter makes to it (see Provisioner).
	opCtx := context.WithoutCancel(ctx)
	safeGo(s.logger, "dispatch "+rec.Name, func() {
		var err error
		if p.Settled != nil {
			defer func() { p.Settled(rec, err) }()
		}
		if p.StartWithoutKickoff && !p.Kickoff {
			if err = s.ext.Provisioner.Start(opCtx, rec.ID); err != nil {
				s.logger.Printf("agents: start %s: %v", rec.Name, err)
			}
			return
		}
		if err = s.ext.Provisioner.Dispatch(opCtx, rec.ID, p.Kickoff); err != nil {
			s.logger.Printf("agents: dispatch %s: %v", rec.Name, err)
			return
		}
	})
	return rec, nil
}

func (s *Server) handleAgentStart(w http.ResponseWriter, r *http.Request) {
	s.agentLifecycleRoute(w, r, lifecycleStart)
}

func (s *Server) handleAgentStop(w http.ResponseWriter, r *http.Request) {
	s.agentLifecycleRoute(w, r, lifecycleStop)
}

// agentLifecycleRoute is POST /agents/{id}/start and /stop: the agent page's
// Start and Stop. A MANAGER on a team agent acts AS THE TEAM (teamLifecycle,
// team_admin.go): the refusal and the provisioner then read the team's
// credentials, never the manager's own.
//
// 🔴 A START IS REFUSED, LIKE A DISPATCH, FOR A KIND THE CALLER HAS NO
// CREDENTIAL FOR — 409 with what to add (lifecycleRefusal). Start re-applies
// the agent's spec through its owner's credentials
// (agentprovision.Adapter.Start), so a member who deleted their key would only
// get a background failure; this says why at the door. The row is read as the
// caller (row-level security), so another user's agent is not found here and
// falls through to the lifecycle path exactly as before.
func (s *Server) agentLifecycleRoute(w http.ResponseWriter, r *http.Request, step lifecycleStep) {
	actor := r
	r, team, a, ok := s.teamLifecycle(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	if a.ID == 0 && step != lifecycleStop && s.ext.Kinds != nil && s.ext.Agents != nil {
		// Not read by the prologue (a principal with no team memberships).
		if got, err := s.ext.Agents.Get(r.Context(), id); err == nil {
			a = got
		}
	}
	if a.ID != 0 {
		if why := s.lifecycleRefusal(r.Context(), a, team, step); why != "" {
			http.Error(w, fmt.Sprintf("%v: %s", ErrDispatchRefused, why), http.StatusConflict)
			return
		}
	}
	if a.ID == 0 {
		a.ID = id
	}
	s.goLifecycle(actor, r.Context(), team, a, step)
	w.Header().Set("HX-Trigger", "agents:changed")
	w.WriteHeader(http.StatusOK)
}

// lifecycleStep is one step of an agent's lifecycle a browser door takes.
type lifecycleStep string

const (
	lifecycleStart   lifecycleStep = "start"
	lifecycleStop    lifecycleStep = "stop"
	lifecycleRestart lifecycleStep = "restart"
)

// lifecycleRefusal is why step on agent a cannot be taken for ctx's principal,
// or "" — 🔴 ONE RULE FOR EVERY BROWSER DOOR THAT STARTS AN AGENT: the agent
// page's Start and the team chief page's Restart (team_admin.go), both through
// goLifecycle. A stop is never refused. A start or a restart is refused for a
// kind the caller has no credential for (agentStartRefusal) and, on a TEAM's
// chief (team > 0), for teamChiefRefusal's reasons (a team dropped from the
// server pool, the claude-code kind off). A restart is checked BEFORE its stop,
// as chief_restart checks: a refused start never begins with a stop.
func (s *Server) lifecycleRefusal(ctx context.Context, a agents.Agent, team int64, step lifecycleStep) string {
	if step == lifecycleStop {
		return ""
	}
	if team > 0 && agents.IsChiefName(a.Name) {
		if why := s.teamChiefRefusal(ctx, team); why != "" {
			return why
		}
	}
	return s.agentStartRefusal(ctx, a)
}

// goLifecycle runs step on agent a in the background, on ctx — detached from
// the request's cancellation, NOT from its principal — after its refusal was
// checked (lifecycleRefusal). When it acts for a team (team > 0) the manager's
// audit row (actor: the original request) is written ONCE THE OUTCOME IS
// KNOWN, saying whether it succeeded (auditManagerAction).
func (s *Server) goLifecycle(actor *http.Request, ctx context.Context, team int64, a agents.Agent, step lifecycleStep) {
	if step != lifecycleStart {
		// A stopped pod cannot post its own clear: forget its work report now.
		s.clearAgentWork(a.ID)
	}
	opCtx := context.WithoutCancel(ctx)
	by, auditCtx := actorOf(actor), context.WithoutCancel(actor.Context())
	safeGo(s.logger, string(step), func() {
		if err := s.lifecycleNow(by, auditCtx, opCtx, team, a, step); err == nil && step == lifecycleStop {
			// A listed agent stopped: the owner's slots card marks its row,
			// or closes once none it lists runs, and the chief is told
			// (chief_slots_card.go).
			s.chiefSlotsAfterStop(opCtx, a.ID, slotsByPage)
		}
	})
}

// lifecycleNow is ONE browser lifecycle step on agent a, run NOW on ctx (the
// acting principal: teamLifecycle's), its outcome logged and, for a team's
// agent, audited as the manager (by, on auditCtx). THE BODY OF EVERY BROWSER
// STOP: the agent page's (goLifecycle, in the background) and the chief's
// slots card's (handleChiefSlotsStop, in the request, so the card is drawn
// after it). Each caller then settles the owner's slots card
// (chiefSlotsAfterStop).
func (s *Server) lifecycleNow(by users.Actor, auditCtx, ctx context.Context, team int64, a agents.Agent, step lifecycleStep) error {
	err := s.runLifecycleStep(ctx, a.ID, step)
	if err != nil {
		s.logger.Printf("agents: %s %d: %v", step, a.ID, err)
	}
	s.auditManagerAction(auditCtx, by, team, lifecycleAuditAction(a, team, step), a, err, nil)
	return err
}

// lifecycleAuditAction is the audit_log action of step on a: chief.<step> for
// a team's chief, agent.<step> for any other agent.
func lifecycleAuditAction(a agents.Agent, team int64, step lifecycleStep) string {
	if team > 0 && agents.IsChiefName(a.Name) {
		return "chief." + string(step)
	}
	return "agent." + string(step)
}

// runLifecycleStep is THE provisioner calls of a browser lifecycle step: Start
// (and its restarted outcome), Stop, or Stop then Start. The provisioner
// methods ARE the lifecycle (agentprovision.Adapter: the spec re-apply, the
// status writes), so nothing of theirs is re-implemented here. Its routes are
// behind requireLifecycleProvisioner, the nil barrier.
func (s *Server) runLifecycleStep(ctx context.Context, id int64, step lifecycleStep) error {
	if step != lifecycleStart {
		if err := s.stopByPerson(ctx, id, func() error { return s.ext.Provisioner.Stop(ctx, id) }); err != nil {
			return err
		}
		if step == lifecycleStop {
			return nil
		}
	}
	if err := s.ext.Provisioner.Start(ctx, id); err != nil {
		return err
	}
	s.outcomeRestarted(ctx, id)
	return nil
}

// agentStartRefusal is why a start of agent a is refused for its caller, or ""
// — the kind the caller has no credential for (see agentLifecycleRoute). Every
// door that starts an agent asks it: lifecycleRefusal (the agent page's Start,
// the team chief page's Restart) and chief_restart (chief_restart_tool.go),
// which then calls the provisioner's own Stop and Start and waits.
func (s *Server) agentStartRefusal(ctx context.Context, a agents.Agent) string {
	if s.ext.Kinds == nil {
		return ""
	}
	return s.ext.Kinds.Unavailable(ctx, callerID(ctx))[agents.ResolveKind(a.Kind)]
}

// handleAgentModel handles POST /agents/{id}/model: update the agent's model in
// the store, then (if it has a live release) re-provision in the background so
// the pod rolls with the new model. An empty model string means "use the cluster
// default" and is stored as "". Responds 200 with HX-Trigger so the UI refreshes;
// a stopped agent simply picks up the new model at its next dispatch.
func (s *Server) handleAgentModel(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	model := strings.TrimSpace(r.FormValue("model"))
	// The SECOND of the two operator-facing model writes (createAndDispatchAgent
	// is the first). Same predicate, deliberately — this path re-provisions a
	// RUNNING agent, so an uncredentialed slug here silently degrades a live
	// agent onto its fallback model rather than merely mis-creating a new one.
	if err := agents.ValidateModelCredential(model); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	// 🔴 THE SAME RULE createAndDispatchAgent APPLIES (resolveKindAccount): a
	// claude-code agent has no per-agent model — its spec ignores one, so storing
	// and showing it would be a setting that does nothing. Refused, not stored.
	// ⚠ FAIL CLOSED: a read error other than "no such agent" refuses the write
	// rather than storing a model on an agent whose kind could not be checked.
	// A missing agent falls through to SetModel's own 404, as before.
	cur, gerr := s.ext.Agents.Get(ctx, id)
	if gerr != nil && !errors.Is(gerr, pgx.ErrNoRows) {
		s.logger.Printf("agents: set model %d: read kind: %v", id, gerr)
		http.Error(w, "could not update model", http.StatusInternalServerError)
		return
	}
	if gerr == nil && agents.ResolveKind(cur.Kind) == agents.KindClaudeCode {
		http.Error(w, ErrDispatchRefused.Error()+": "+claudeCodeNoModel, http.StatusConflict)
		return
	}
	// The catalogue check (model_validate.go), after the kind's refusal so a
	// claude-code agent keeps its own sentence: a name resolves to its id, an
	// unknown value is refused with the closest ids. Re-checked against the
	// credential rule, since a resolved id is a new slug.
	if model != "" {
		resolved, err := s.checkAgentModel(ctx, model)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		model = resolved
		if err := agents.ValidateModelCredential(model); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	updated, err := s.ext.Agents.SetModel(ctx, id, model)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		s.logger.Printf("agents: set model %d: %v", id, err)
		http.Error(w, "could not update model", http.StatusInternalServerError)
		return
	}

	// Roll the pod only when the agent has a live release (running/provisioning);
	// a stopped agent re-renders its model at the next Dispatch. ReapplyProfiles
	// re-renders ALL helm values — including the freshly-stored a.Model — and
	// upgrades the release in place (a no-op when no release is installed yet).
	if updated.Status == agents.StatusRunning || updated.Status == agents.StatusProvisioning {
		if rp, ok := s.ext.Provisioner.(ProfileReapplier); ok {
			// WithoutCancel, not Background: the roll outlives the request but
			// must keep its principal (row-level security, accounts PR 3a).
			opCtx := context.WithoutCancel(r.Context())
			safeGo(s.logger, "reapply model", func() {
				if err := rp.ReapplyProfiles(opCtx, updated.ID); err != nil {
					s.logger.Printf("agents: reapply model for %d: %v", updated.ID, err)
				}
			})
		}
	}

	w.Header().Set("HX-Trigger", "agents:changed")
	w.WriteHeader(http.StatusOK)
}

// handleAgentDelete tears down the agent (release + namespace + record) in the
// background and sends the page that asked home (HX-Redirect): the agent page's
// ⋯ menu is where Delete is, and the agent it shows is going. Home leaves the
// deleted agent out (homeTarget's except): its row outlives this response by a
// moment, and the page must not land back on it.
//
// 🔴 THE CHIEF IS REFUSED WITH 409, BEFORE ANYTHING IS STARTED. The teardown is
// asynchronous, so a check inside it could only log; the refusal has to happen
// here, while there is still a response to put it in. A failed read of the
// agent table refuses too (500) — see agentIsChief on failing closed.
func (s *Server) handleAgentDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	// A manager on a team agent destroys it as the team (teamLifecycle): the
	// chief check and the teardown then see the team's agents, so the team's
	// chief is refused as a person's chief is.
	acting, team, ta, ok := s.teamLifecycle(w, r)
	if !ok {
		return
	}
	var chief errDestroyChief
	// The provisioner is called HERE, in this route's own closure: the route is
	// behind requireLifecycleProvisioner, which is its nil barrier.
	destroy := func(ctx context.Context, id int64) error { return s.ext.Provisioner.Destroy(ctx, id) }
	// A manager's delete is audited ONCE THE TEARDOWN HAS ENDED, saying whether
	// it succeeded (auditManagerAction); nothing for an owner's own agent.
	var hooks destroyHooks
	if team > 0 {
		by, auditCtx := actorOf(r), context.WithoutCancel(r.Context())
		hooks.done = func(context.Context, agents.Agent) {
			s.auditManagerAction(auditCtx, by, team, "agent.destroy", ta, nil, nil)
		}
		hooks.failed = func(_ context.Context, _ agents.Agent, err error) {
			s.auditManagerAction(auditCtx, by, team, "agent.destroy", ta, err, nil)
		}
	}
	deleted, err := s.destroyAgent(acting.Context(), id, destroy, hooks)
	switch {
	case err == nil:
	case errors.As(err, &chief):
		http.Error(w, chief.Error(), http.StatusConflict)
		return
	default:
		s.logger.Printf("agents: delete %d: %v", id, err)
		http.Error(w, "could not check whether this is the chief agent; nothing was deleted", http.StatusInternalServerError)
		return
	}
	to, herr := s.homeTarget(r, homeExcept{agent: id})
	if herr != nil {
		s.logger.Printf("agents: home after delete %d: %v", id, herr)
	}
	to = homeAfterDelete(to, deleted.Name)
	w.Header().Set("HX-Redirect", to)
	w.WriteHeader(http.StatusOK)
}

// homeAfterDelete is where a DELETE sends the page: home as computed without
// the deleted agent (to), or — when that found nowhere, or its read failed —
// home again LEAVING THE DELETED AGENT (ui.HomeLeavingPath), so neither `/`
// nor its /agents fallback can land back on the row the teardown has not
// removed yet.
func homeAfterDelete(to, deleted string) string {
	if to != "" {
		return to
	}
	return ui.HomeLeavingPath(deleted)
}

// errDestroyChief is destroyAgent's refusal of the chief; its text is
// chiefRefusal's.
//
// It is also the refusal of a declared officer's instance (deleteProtection,
// officers.go): why is protectedRefusal's text, so the type every door already
// branches on covers both without a second error.
type errDestroyChief struct {
	a   agents.Agent
	why string
}

func (e errDestroyChief) Error() string {
	if e.why != "" {
		return e.why
	}
	return chiefRefusal(e.a)
}

// errDestroyNotClaimed is destroyAgent's answer when the caller's claim hook
// lost: nothing was started.
var errDestroyNotClaimed = errors.New("the agent no longer qualifies, or another process claimed it")

// destroyHooks are what a destroyAgent caller adds around the shared teardown.
type destroyHooks struct {
	// claim runs AFTER the chief check and BEFORE anything is started, on the
	// caller's context. false (or an error) and nothing is torn down:
	// destroyAgent answers errDestroyNotClaimed (or the error). nil: no claim.
	// The stopped-agent reaper's conditional claim is the one user
	// (agent_reap.go).
	claim func(ctx context.Context) (bool, error)
	// done runs in the teardown's goroutine after a SUCCESSFUL Destroy and the
	// shared after-steps, on the same principal-keeping context. nil: nothing
	// more.
	done func(ctx context.Context, a agents.Agent)
	// failed runs in the teardown's goroutine after a FAILED Destroy, with its
	// error, on the same context. nil: nothing more (the failure is logged).
	failed func(ctx context.Context, a agents.Agent, err error)
	// goneOfficer is set by ONE caller, teardownGoneInstance (officerFleet.
	// Start's teardown of an instance it created for an officer that was
	// deleted meanwhile): that officer, as the start read it. destroyAgent
	// then lets that officer's own instance row go although the roster still
	// protects it — only when goneOfficerRow reads the database and finds
	// the officer gone (a delete on another replica, which this replica's
	// roster has not seen). nil for every other door: the protection stands.
	goneOfficer *officers.Officer
}

// destroyAgent is THE agent teardown both doors take — the browser's DELETE
// /agents/{id} (handleAgentDelete) and a mirrored session's agent_destroy
// (agent_destroy_tool.go) — and the stopped-agent reaper's (agent_reap.go),
// which adds a claim: the chief check, then the provisioner's Destroy in
// the background (instance, then the row; see agentprovision.Adapter.Destroy),
// exactly as the browser always did. It returns the agent row the chief check
// read (zero when the id names no agent the caller can see — the browser's
// path still starts the teardown then, as it always has, and Destroy's own
// row read fails and is logged).
//
// destroy is the provisioner's Destroy, passed by each door rather than called
// here, so that each door's own body is where the provisioner is reached and
// nil-checked (provisioner_seam_test.go's walk is function-granular: the
// browser's route is wrapped in requireLifecycleProvisioner, the MCP tool checks
// in its body). TestEveryDestroyCallSiteIsChiefGuarded accepts a door that
// routes through this function as chief-guarded, and pins that this one asks
// agentIsChief.
//
// 🔴 THE CHIEF IS REFUSED HERE, BEFORE ANYTHING IS STARTED (errDestroyChief),
// and a failed read of the agent table refuses too (agentIsChief fails closed).
// The teardown is asynchronous, so a check inside it could only log.
func (s *Server) destroyAgent(ctx context.Context, id int64, destroy func(context.Context, int64) error, h destroyHooks) (agents.Agent, error) {
	a, protected, err := s.agentIsDeleteProtected(ctx, id)
	if err != nil {
		return agents.Agent{}, fmt.Errorf("chief check: %w", err)
	}
	// 🔴 THE ONE EXCEPTION is an instance of an officer the DATABASE says is
	// gone, asked for by the start that created it (destroyHooks.goneOfficer,
	// goneOfficerRow): never the chief, never another officer's row, never on
	// the roster's word alone.
	if protected && !s.goneOfficerRow(ctx, a, h) {
		return a, errDestroyChief{a: a, why: s.protectedRefusal(a)}
	}
	// 🔴 A HOST OFFICER INSTANCE'S ROW IS NEVER THE PROVISIONER'S
	// (agents.Agent.RunsOnHost): its teardown is the row alone — whatever the
	// door passed — so removing a row left from a moved or undeclared officer
	// works without a provisioner, and never reaches one (which refuses it).
	// Its drafts and grants go with it (ON DELETE CASCADE). The declared
	// officer's own row was refused above (isDeclaredInstanceRow).
	if !a.Provisioned() {
		destroy = s.destroyHostRow
	}
	if h.claim != nil {
		won, err := h.claim(ctx)
		if err != nil {
			return a, fmt.Errorf("claim: %w", err)
		}
		if !won {
			return a, errDestroyNotClaimed
		}
	}
	// A destroyed pod cannot post its own clear: forget its work report now.
	s.clearAgentWork(id)
	// Its pending connector requests go with its row (ON DELETE CASCADE):
	// read them now, to withdraw their prompts once it is gone.
	pendingGrants := s.agentPendingGrants(ctx, id)
	opCtx := context.WithoutCancel(ctx) // keeps the principal; see Provisioner
	// Registered HERE, before the goroutine exists, so a waiter that runs after
	// destroyAgent returns cannot miss it (sync.WaitGroup: an Add from zero must
	// happen before the Wait).
	//
	// 🔴 Done RUNS AFTER A PANIC IS LOGGED, NOT BEFORE. Under safeGo alone fn's
	// own defers unwind before safeGo's recover, so a waiter released by Done
	// could look for the "PANIC in goroutine destroy" line before it was
	// written and read a panicked teardown as finished. safeGoDone defers its
	// recover below Done, so it runs first.
	s.destroyInFlight.Add(1)
	safeGoDone(s.logger, "destroy", &s.destroyInFlight, func() {
		if err := destroy(opCtx, id); err != nil {
			s.logger.Printf("agents: destroy %d: %v", id, err)
			if h.failed != nil {
				h.failed(opCtx, a, err)
			}
			return
		}
		// After a SUCCESSFUL teardown, on both doors: the owner's destroy frees
		// the chief's one start on the agent's task when the chief's start made
		// this agent (operator decision), and the owner's open tabs re-fetch —
		// the sidebar (agent.changed) and the attention queue, which lost
		// the agent's asks with its row (attention_queue.changed).
		s.releaseChiefStart(opCtx, a)
		if len(pendingGrants) > 0 {
			s.connectorRequestsWithdraw(opCtx, a.OwnerID, pendingGrants...)
		}
		// An auto-start's Stop ask has nothing left to stop (plugin_autostart.go).
		if a.NoteID != nil {
			s.settleAutostartAsks(opCtx, *a.NoteID, a.ID)
		}
		// A slots card listing it marks it gone, or closes (chief_slots_card.go).
		s.chiefSlotsAfterDestroy(opCtx, a)
		if a.ID != 0 {
			s.broadcastTo(a.OwnerID, EventAgentChanged, a.Name)
			s.attentionChanged(a.OwnerID, "agent-destroyed-"+strconv.FormatInt(a.ID, 10))
		}
		if h.done != nil {
			h.done(opCtx, a)
		}
	})
	return a, nil
}

// handleAgentDetail renders the full detail page (logs + chat).
func (s *Server) handleAgentDetail(w http.ResponseWriter, r *http.Request) {
	// The open's document, phase by phase (open_trace.go).
	op := s.openPhases(r, openViewAgent, openPartDocument, "agent", r.PathValue("name"))
	outcome := telemetry.ReasonOK
	defer func() { op.finish(outcome) }()
	ctx := op.begin("agent")
	a, err := s.ext.Agents.GetByName(ctx, r.PathValue("name"))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			outcome = "not_found"
			http.NotFound(w, r)
			return
		}
		outcome = telemetry.ReasonError
		s.logger.Printf("agents: get %q: %v", r.PathValue("name"), err)
		http.Error(w, "could not load agent", http.StatusInternalServerError)
		return
	}
	// The viewer's own chief on a host (chief_host_turns.go): its chat is its
	// window's Rendered view, so its page opens that (a sidebar row, the
	// panel's links and a bookmark all name this page).
	if to := s.hostChiefChatHref(ctx, a); to != "" {
		outcome = "redirect"
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	// The instance index, read ONCE: the page's status and its card view's
	// (agentPageCard) are the same read.
	idx := s.instanceIndex(op.begin("status"))
	status := liveStatusIndexed(a, idx)
	sessionParam := r.URL.Query().Get("session")
	// ⚠ THE LIST-READ FAILURE IS DROPPED FOR A WORKER'S PAGE, AND THAT IS ITS
	// EXISTING BEHAVIOUR RATHER THAN AN OVERSIGHT: sessionDrawer renders no failure
	// state, so there is nothing to hand it. A CHIEF's page hands it to its
	// sessions dropdown (ChiefChatBar.SessionsFailed, below), which says the list may be
	// incomplete. resolveSessions logs the read for every caller.
	ctx = op.begin("sessions")
	active, sessions, listErr := s.resolveSessions(ctx, a, sessionParam)
	// On a bare open (no ?session=) put the resolved session in the URL so the
	// page deep-links + the WS/mark-read paths agree on the session. Only redirect
	// when the param is absent (no redirect loop once it's present).
	if sessionParam == "" && active.ID != 0 {
		// ui.AgentSessionHref is ALSO what every in-app link names, so a link and
		// this redirect name the same URL by construction.
		outcome = "redirect"
		http.Redirect(w, r, ui.AgentSessionHref(a.Name, active.ID), http.StatusSeeOther)
		return
	}
	// A LIST link (ui.AgentListHref: a sidebar row, a switcher pill) names the
	// session that was latest when it was drawn. If another session has become the latest since, go there —
	// what the bare URL would have done at tap time. A link without the marker
	// (the session drawer) means its session and is never moved.
	//
	// 🔴 FOR THE CHIEF "WHAT THE BARE URL WOULD HAVE DONE" IS NOT THE LATEST: it
	// is the chat its owner was on last (chiefOpenSession). Its sidebar row is
	// this link, and it used to land on the chat a delivery had touched last.
	if sessionParam != "" && r.URL.Query().Get(ui.FromListParam) == ui.FromListValue {
		var want int64
		if s.isChiefAgent(ctx, a) {
			if open, err := s.chiefOpenSession(ctx, a); err == nil {
				want = open.ID
			}
		} else {
			want = s.latestSessionIDs(ctx, []int64{a.ID})[a.ID]
		}
		if want != 0 && want != active.ID {
			outcome = "redirect"
			http.Redirect(w, r, ui.AgentSessionHref(a.Name, want), http.StatusSeeOther)
			return
		}
	}
	// The viewer opened this agent: its "recently viewed" entry, and the open
	// stop of the conversation the page draws ends (session_viewed.go) —
	// best-effort, both.
	ctx = op.begin("visit")
	s.recordAgentVisit(ctx, a)
	s.episodeViewedAgent(ctx, r, a.ID, active.ID)
	if viewRequest(r) {
		s.outcomeViewed(ctx, a) // a wait not yet told is seen (agent_outcome.go)
	}
	// Opening a session clears its unread replies (best-effort) — and a real
	// view (not a prefetch) is the chat the owner is on now, which the chief
	// opens on next time (chiefOpenSession).
	if viewRequest(r) {
		s.markSessionViewed(ctx, active.ID)
	} else if err := s.ext.Agents.MarkSessionRead(ctx, active.ID); err != nil {
		s.logger.Printf("agents: mark session %d read on detail: %v", active.ID, err)
	}
	ctx = op.begin("messages")
	// A MOMENT (?at=, an officer's "Show session", officer_origin.go): the
	// page reaches back far enough to draw it (agentMomentMessages).
	moment := agentMomentParam(r)
	msgs := s.agentMomentMessages(ctx, active.ID, moment)
	// The marker is drawn only when the moment's own row is on the page; a
	// moment past the read-back window, deleted or expired says so instead.
	moment, momentGone := momentOnPage(msgs, moment)
	op.set("messages", strconv.Itoa(len(msgs)))
	lines := chatLinesOf(msgs)
	noteID, taskStatus := s.agentTaskStatus(op.begin("task"), a)
	ctx = op.begin("view")
	view := ui.AgentDetailView{
		ID: a.ID, Name: a.Name, DisplayName: a.DisplayName, SessionName: s.agentName(ctx, a), Status: status, Repo: a.Repo, Model: a.Model,
		Kind: agents.ResolveKind(a.Kind), CCAccount: a.CCAccount, WorkerPool: a.WorkerPool,
		LastFailover: s.lastFailoverLine(ctx, a),
		Messages:     lines, Sessions: sessions, ActiveSessionID: active.ID, MomentID: moment, MomentGone: momentGone,
		NoteID: noteID, TaskStatus: taskStatus, DraftUser: draftUser(ctx),
		// The chat form's fallback when its socket cannot carry a message
		// (agent_send.go): its nonce, and the outcome of such a send.
		SendNonce: newSendNonce(),
		// The chat form's microphone (transcribe.go); "" when there is none.
		Dictate: s.dictatePath(), DictateOff: s.dictateOff(),
		// The agent's focus history (focus_history.go); "" without a store.
		FocusHistory: s.focusHistoryPath(focus.AgentSubject(a.ID)),
	}
	view.SendNotice, view.SendNoticeOK = composerNotice(r)
	// The rename offer, when the agent's work has moved on from its name.
	if view.Drift = s.agentDrift(r, a, view.SessionName); view.Drift != nil {
		view.Drift.Back = r.URL.RequestURI()
	}
	// "working…" while a turn runs in this conversation, and the cards of the
	// agents started in it (chat_log_live.go).
	s.withChatLogLive(ctx, &view, active)
	// The chief's chat bar: primary or side chat, its context, the chat
	// actions (chief_chats.go).
	if s.isChiefAgent(ctx, a) {
		view.ChiefChat = s.chiefChatBarFor(ctx, a, active)
		view.ChiefChat.SessionsFailed = listErr != nil
		// Its paperclip: the owner's only (chief_attach.go).
		view.Upload, view.UploadOff = s.chiefAttach(ctx, a)
		// The side chat route's answer lands here asking for the cursor in
		// the message box (answerSideChatOpened).
		view.FocusComposer = r.URL.Query().Get(ui.ComposerFocusParam) == "1"
	}
	// The header's badge of the agent's open attention asks, opening the Asks
	// page filtered to them (attention_asker.go).
	view.Asks, view.AsksSrc = s.askerAsksBadge(op.begin("asks"), askerRef{agent: a.Name})
	// The session switcher below the chat form (ui/switcher.go).
	view.Switcher = s.switcher(op.begin("switcher"), ui.SwitcherCurrent{AgentID: a.ID})
	// The viewer's tags on the agent, in the header (ui/session_tags.go).
	view.Tags = s.sessionTagsFor(op.begin("tags"), sessiontags.Target{AgentID: a.ID})
	// What the retired Agents list's card showed: the header's status strip,
	// its ⋯ menu and the notices (ui/agent_actions.go).
	view.Card = s.agentPageCard(op.begin("card"), a, idx)
	// The page's step-up gated form confirms in place: Rotate credentials
	// (team_admin.go). (A team chief's end and dispatch cards are answered on
	// the Asks page, which draws their dialog: the page has no asks block.)
	// And Start (agentStartGate): the ⋯ menu's Start asks before it posts.
	if view.Card.ID != 0 {
		view.StepUp = s.stepUpView(r)
		view.StepUp.Why = AgentStartStepUpWhy()
		if view.Card.CanRotateCredentials {
			view.StepUp.Why = AgentStartOrRotateStepUpWhy()
		}
	}
	// The header's Open button and its panel: the agent's pages
	// (plugin_chip.go); nil with pages off.
	view.Open = s.agentOpenChips(op.begin("pages"), a)
	// A claude-code agent's chat is the Rendered half of its Rendered |
	// Terminal switch, which its terminal opens in a frame (ui/view_swap.go).
	if agents.ResolveKind(view.Kind) == agents.KindClaudeCode {
		allowSameOriginFrame(w, "")
	}
	feat := s.shellFeatures(op.begin("nav"))
	viewDocument(w)
	op.serverTiming(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	op.begin("render")
	if err := ui.RenderAgentDetail(w, view, feat); err != nil {
		outcome = telemetry.ReasonError
		s.logger.Printf("agents: render detail: %v", err)
	}
}

// agentTaskStatus resolves the source-task id + current lifecycle status for the
// completion banner (Task 6). Best-effort: a task-less agent (NoteID nil), a
// missing Notes store, or a failed lookup all yield an empty status (→ no banner).
// The task status is re-read on every render — including the chat-log refresh
// driven by the chat-reply and task-changed SSE events — so a just-finished task
// reveals its banner live.
func (s *Server) agentTaskStatus(ctx context.Context, a agents.Agent) (*int64, string) {
	if a.NoteID == nil || s.ext.Notes == nil {
		return a.NoteID, ""
	}
	n, err := s.ext.Notes.Get(ctx, *a.NoteID)
	if err != nil {
		return a.NoteID, ""
	}
	return a.NoteID, n.Status
}

// handleAgentChatLog serves GET /ui/agents/{name}/chat-log: the INNER content of
// #chat-log (transcript bubbles + provisioning/working indicators) for the active
// session. The detail page re-fetches it on sse:chat.reply so a kickoff turn (which
// persists server-side, off this page's WS) shows live. Status is computed the same
// way as handleAgentDetail so the provisioning indicator self-clears once running.
func (s *Server) handleAgentChatLog(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, err := s.ext.Agents.GetByName(ctx, r.PathValue("name"))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		s.logger.Printf("agents: chat-log get %q: %v", r.PathValue("name"), err)
		http.Error(w, "could not load agent", http.StatusInternalServerError)
		return
	}
	// The running turn's asks alone (ui.TurnAsksSlot's re-read): the agent
	// and its chat only — never the instance status the full log reads, as
	// it runs on every change of the owner's asks.
	if r.URL.Query().Get("part") == ui.TurnAsksPart {
		active, _ := s.resolveSession(ctx, a, r.URL.Query().Get("session"))
		s.serveChatTurnAsks(w, r, a, active)
		return
	}
	status := s.liveStatus(ctx, a)
	active, _ := s.resolveSession(ctx, a, r.URL.Query().Get("session"))
	msgs, _ := s.ext.Agents.ListRecentChatMessages(ctx, active.ID, chatHistoryCap)
	lines := chatLinesOf(msgs)
	noteID, taskStatus := s.agentTaskStatus(ctx, a)
	lv := ui.AgentDetailView{
		Name: a.Name, Status: status, Messages: lines, ActiveSessionID: active.ID,
		NoteID: noteID, TaskStatus: taskStatus,
		// The surface the refetch is FOR. #chat-log inside the chief panel asks with
		// ?surface=chief-panel, and that is what decides whether the zero-message
		// intro is part of this partial — which is what makes the intro disappear the
		// moment the thread has content, on the server's own count. An unknown or
		// absent value is the page surface, i.e. every existing caller is unchanged.
		Surface: chatSurfaceFromRequest(r),
	}
	// "working…" and the dispatched agents' cards, as the page draws them.
	s.withChatLogLive(ctx, &lv, active)
	// The chief's cards that act (chief_limit.go): the usage-limit card's
	// Continue on OpenRouter, the budget card's Continue, and Switch back to
	// Claude read the chat's bar. A refetch drew them without it, so their
	// actions were gone the moment the log was re-read. Only for a log that
	// can hold one, so every other refetch reads nothing more.
	if chatLogNeedsBar(active, msgs) && s.isChiefAgent(ctx, a) {
		lv.ChiefChat = s.chiefChatBarFor(ctx, a, active)
	}
	body, version, err := ui.ChatLogBody(lv)
	if err != nil {
		s.logger.Printf("agents: render chat-log: %v", err)
		http.Error(w, "could not render the transcript", http.StatusInternalServerError)
		return
	}
	// 🔴 CONDITIONAL: the page sends the version it last drew (ui.ChatLogBody,
	// ui.ChatLogVersionHeader). Unchanged → 204, which htmx does not swap, so an
	// open no longer downloads its transcript a second time the moment its event
	// stream connects. no-store keeps the browser's own cache out of it: the only
	// conditional request is the page's, and a 204 is never replayed from a cache.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(ui.ChatLogVersionHeader, version)
	if r.Header.Get(ui.ChatLogVersionHeader) == version {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body)
}

// resolveSessions picks the active chat session for a request and builds the
// session-switcher view list (most-recently-active first). The active session is
// the ?session=<id> one when it's valid AND belongs to this agent; otherwise the
// agent's latest session (created if it has none). Shared by the agent-detail and
// operator pages and by the chief panel, so all three get the same switcher
// behaviour.
//
// 🔴 THE THIRD RETURN VALUE IS THE SESSION-LIST READ'S OWN FAILURE, AND IT EXISTS
// BECAUSE DISCARDING IT SHIPPED A LIE. `list, _ := ListSessions(...)` left every
// caller holding an EMPTY slice on a failed read, with no way to tell that from an
// agent that genuinely has no threads — so the chief panel's first paint rendered
// "No threads yet." when one database read had failed, i.e. told the operator their
// entire thread history was gone. The rows and this error are one answer, so they
// are returned together; a renderer that draws the rows must be able to say which
// of the two it got.
//
// ⚠ THE TWO PAGE SURFACES DISCARD IT ON PURPOSE AND THEIR BEHAVIOUR IS UNCHANGED.
// sessionDrawer has no failure state to render and giving it one is a separate
// change to two surfaces with their own tests; the diagnostic they used to lack is
// the log line below, which every caller now gets from the one place the read
// happens. Nothing about `active` or `views` moved.
//
// 🔴 SO SAY WHAT THOSE TWO SURFACES STILL DO, AT FULL SCOPE — a narrower reading of
// the paragraph above is how this gets closed as already-handled. They draw a FAILED
// read as an agent with no threads, AND they draw a TRUNCATED read — the `out,
// rows.Err()` shape, rows beside an error — as a COMPLETE list: sessionDrawer gets the
// rows and never learns the read broke, so a partial thread history is presented on
// those pages as the whole of it, which is the same lie the chief panel was fixed for.
// Both are DECLARED and out of scope here, not unknown; the "UNCHANGED" cases of
// api.TestAFailedThreadListReadIsNEVERRenderedAsAnEmptyHistory pin their behaviour so
// a fix for the panel cannot silently reach them.
func (s *Server) resolveSessions(ctx context.Context, a agents.Agent, sessionParam string) (agents.ChatSession, []ui.SessionView, error) {
	active := s.viewedSession(ctx, a, sessionParam)
	if s.isChiefAgent(ctx, a) {
		if views, ok, err := s.chiefChatViews(ctx, a, active.ID); ok {
			if err != nil {
				s.logger.Printf("agents: list chats for %d: %v", a.ID, err)
			}
			return active, views, err
		}
	}
	list, err := s.ext.Agents.ListSessions(ctx, a.ID)
	if err != nil {
		// Logged HERE — the single place the read is issued — so the page surfaces that
		// discard the error still leave a trace, and no caller has to remember to.
		s.logger.Printf("agents: list sessions for %d: %v", a.ID, err)
	}
	return active, s.sessionViews(ctx, a, readableSessions(ctx, list), active.ID), err
}

// viewedSession is THE chat session an agent's view shows for its ?session=
// param: the chat page (resolveSessions) and its Terminal view (terminal.go:
// the page, and the socket that attaches the session's CLI) all ask here, so
// the Rendered | Terminal switch can never show two different sessions.
//
// 🔴 ONE RULE, ONE PLACE (an operator report): the Terminal used to
// take no session at all and attach the pod's original CLI, so from the
// chief's newest chat it showed another conversation.
func (s *Server) viewedSession(ctx context.Context, a agents.Agent, sessionParam string) agents.ChatSession {
	active, _ := s.pickViewedSession(ctx, a, sessionParam, true)
	return active
}

// pickViewedSession is viewedSession's rule. With create it is the chat page's
// pick, whose fallbacks may WRITE (primarySession elects a primary,
// LatestOrCreateSession opens a chat). Without it, it is the same pick over
// rows that already exist — what a READ-ONLY view (the Terminal page and its
// socket, terminal.go) asks — and found is false when nothing exists to pick.
//
// 🔴 A TERMINAL NEVER WRITES (TestATeamAgentIsWalkedByEveryRole): a plain GET
// of the team chief's terminal socket elected its primary through
// primarySession before the read-only form existed.
func (s *Server) pickViewedSession(ctx context.Context, a agents.Agent, sessionParam string, create bool) (active agents.ChatSession, found bool) {
	if id, err := strconv.ParseInt(sessionParam, 10, 64); err == nil && id > 0 {
		if sess, err := s.ext.Agents.GetSession(ctx, id); err == nil && sess.AgentID == a.ID && !otherPersonsOfficerChat(ctx, sess) {
			return sess, true
		}
	}
	// 🔴 THE CHIEF OPENS ON THE CHAT ITS OWNER WAS ON LAST (chiefOpenSession:
	// the last viewed, else the primary), every other agent on its latest
	// session. The chief's LATEST is whatever was touched last — and every
	// delivery touches the primary — so it is not where the owner was.
	// A ?session= that names no chat of this agent (a stale link) is the
	// primary, as before: it named something, just not something that is here.
	chief := s.isChiefAgent(ctx, a)
	if create {
		if chief {
			if sessionParam == "" {
				active, _ = s.chiefOpenSession(ctx, a)
			} else {
				active, _ = s.primarySession(ctx, a)
			}
		}
		if active.ID == 0 {
			active, _ = s.latestSessionFor(ctx, a, true)
		}
		return active, active.ID != 0
	}
	// The same order over existing rows: the last viewed (a bare open), the
	// primary already elected, else the latest.
	if chief && sessionParam == "" {
		if sess, ok := s.chiefLastViewed(ctx, a); ok {
			return sess, true
		}
	}
	list, err := s.ext.Agents.ListSessions(ctx, a.ID)
	if err != nil {
		s.logger.Printf("agents: list sessions for %d: %v", a.ID, err)
		return agents.ChatSession{}, false
	}
	if chief {
		for _, sess := range list {
			if sess.IsDefault {
				return sess, true
			}
		}
	}
	if latest, err := s.latestSessionFor(ctx, a, false); err == nil {
		return latest, true
	}
	return agents.ChatSession{}, false
}

// handleAgentSessionCreate handles POST /agents/{id}/sessions: open a chat
// session for the agent and redirect (htmx) to the detail page focused on it.
//
// To avoid spawning duplicate empty sessions when "New chat" is double-tapped on
// a blank session, it first checks the agent's latest session: if that one is
// empty (no messages) it REUSES it; only when the latest session already has
// messages does it create a fresh one.
func (s *Server) handleAgentSessionCreate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	a, err := s.ext.Agents.Get(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		s.logger.Printf("agents: session create lookup %d: %v", id, err)
		http.Error(w, "could not load agent", http.StatusInternalServerError)
		return
	}
	// 🔴 THE PANEL BRANCH IS CHIEF-SCOPED, AND THE SUBJECT IS RESOLVED *BEFORE* THE
	// WRITE. chiefNewThreadButton bakes the chief's row id into its hx-post when the
	// panel BODY is rendered, and the chief is resolved by mutable DISPLAY NAME with a
	// lowest-id tie-break — so the id in this path is a snapshot that a SetDisplayName
	// (or a re-provision) invalidates while the panel sits open. Taking it on trust
	// created the thread on the OLD chief and then rendered the NEW chief's panel
	// (writeChiefPanelBody resolves the chief itself and ignored `a` entirely):
	// resolveSessions rejects the just-created id because its AgentID does not match,
	// so the operator silently got somebody else's latest thread and a stray empty
	// chat_sessions row was left behind, with nothing anywhere saying so.
	//
	// 🔴 SO THE MISMATCH RETARGETS THE WRITE RATHER THAN BEING REFUSED, AND THE ORDER
	// IS THE FIX. Refusing at the old branch point was too late — the session had
	// already been created — and refusing at all leaves the operator's tap doing
	// nothing on a control that looks live. `?surface=chief-panel` says "this is the
	// chief slide-out's New thread", the panel is the chief's by construction (its
	// search route, its thread rows and its transcript are all chief-scoped), so the
	// authoritative subject is the chief resolved NOW, not the id a stale button
	// carries. Both harms close together: nothing is written to the wrong agent, and
	// the body this answers with re-renders the launcher slot with the CURRENT id, so
	// the button heals itself.
	//
	// ⚠ AND A CHIEF THAT CANNOT BE RESOLVED WRITES NOTHING *HERE*. writeChiefPanelBody
	// renders the honest statement for that case — the configuration one for ErrNoChief,
	// "could not read the agent list" for a failed read — and creating a thread on
	// whatever `{id}` named would be the same wrong-agent write by another route.
	//
	// ⚠ "NOTHING AT ALL" WOULD BE TOO STRONG, AND THE DIFFERENCE IS A TRANSIENT ERROR.
	// This branch treats every chiefAgent failure as "do not write here", but it then
	// delegates to a renderer that resolves the chief AGAIN — and resolveSessions ends
	// in LatestOrCreateSession. So a read that fails here and SUCCEEDS there does create
	// a session: on the chief that second read named, which is the agent the operator is
	// then looking at, so it is benign rather than the wrong-agent write above. Closing
	// even that would mean a panel-body renderer that cannot create a session, i.e. a
	// second renderer of this partial — which is the multiplication
	// writeChiefPanelBodyFor's header exists to prevent. Left as is, deliberately.
	if chatSurfaceFromRequest(r) == ui.ChatSurfaceChiefPanel {
		chief, cerr := s.chiefAgent(ctx)
		if cerr != nil {
			// 🔴 ErrNoChief AND A BROKEN READ ARE NOT THE SAME EVENT, AND ONE LINE FOR BOTH
			// MISLABELS AN OUTAGE AS A CONFIGURATION STATE. "no chief" sends whoever reads
			// this log to check display names; a failed agents-table read is a database
			// problem and clears on its own.
			if errors.Is(cerr, ErrNoChief) {
				s.logger.Printf("agents: panel new thread on %d: no agent carries the chief display name", id)
			} else {
				s.logger.Printf("agents: panel new thread on %d: could not resolve the chief: %v", id, cerr)
			}
			s.writeChiefPanelBody(ctx, w, "")
			return
		}
		if chief.ID != a.ID {
			s.logger.Printf("agents: panel new thread asked for agent %d but the chief is now %d "+
				"(%s); the thread goes to the chief and NOT to the stale id", a.ID, chief.ID, chief.Name)
			a = chief
		}
	}

	// Reuse the latest session if it's empty; otherwise open a fresh one.
	// 🔴 THE TWO LOGS BELOW NAME `a.ID`, NOT THE PATH's `id`, AND THAT MATTERS ON
	// EXACTLY THE INCIDENT THE BRANCH ABOVE EXISTS FOR. The panel branch RETARGETS the
	// write when the chief has moved, so `id` is the stale button's snapshot while the
	// write goes to `a.ID`. Logging `id` attributed a failure to the agent that was
	// never touched — and the retarget already logged both ids, so `a.ID` alone is
	// unambiguous here.
	//
	// 🔴 A SESSION ASKED FOR ON A RUNTIME IS ALWAYS NEW (session_runtime.go): the
	// empty latest one may be on another runtime or model, and both are fixed for
	// a session's life, so reusing it would answer the picker with a session that
	// is not what was picked.
	if rt := r.FormValue("runtime"); rt != "" {
		sess, err := s.createRuntimeSession(ctx, a, rt, r.FormValue("model"))
		if err != nil {
			s.logger.Printf("agents: create %s session for %d: %v", rt, a.ID, err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.answerSessionOpened(ctx, w, r, a, sess)
		return
	}
	latest, err := s.ext.Agents.LatestOrCreateSession(ctx, a.ID, a.Name)
	if err != nil {
		s.logger.Printf("agents: latest session for %d: %v", a.ID, err)
		http.Error(w, "could not load session", http.StatusInternalServerError)
		return
	}
	sess := latest
	if msgs, _ := s.ext.Agents.ListRecentChatMessages(ctx, latest.ID, 1); len(msgs) > 0 {
		// The latest session has content — open a genuinely new one.
		sess, err = s.ext.Agents.CreateSession(ctx, a.ID, a.Name)
		if err != nil {
			s.logger.Printf("agents: create session for %d: %v", a.ID, err)
			http.Error(w, "could not create session", http.StatusInternalServerError)
			return
		}
	}
	s.answerSessionOpened(ctx, w, r, a, sess)
}

// answerSessionOpened answers a request that opened (or chose) session sess of
// agent a: the panel body re-rendered on it, or a redirect to it.
func (s *Server) answerSessionOpened(ctx context.Context, w http.ResponseWriter, r *http.Request, a agents.Agent, sess agents.ChatSession) {
	// 🔴 THE PANEL GETS A BODY, THE PAGES KEEP THE REDIRECT, AND BOTH HALVES ARE
	// LOAD-BEARING. HX-Redirect makes htmx navigate; on /agents/{name} (and, before
	// task #633 deleted it, /operator) that is exactly right and is an existing
	// contract with its own tests. On /tmux
	// it would throw the grid, the chief panel, its live WebSocket and the
	// operator's place in the fleet away in order to open a thread in a slide-out
	// they were already looking at. So a request that says it came from the panel is
	// answered with the panel body, re-rendered on the NEW session — no redirect
	// header at all, because a response carrying both would navigate as well as swap.
	//
	// 🔴 AND IT RENDERS FOR THE AGENT THIS HANDLER JUST WROTE TO, not for a chief
	// resolved a second time. `a` is the chief here — the branch above made it so
	// before any write — so the write and the render cannot disagree about which agent
	// the operator is looking at. writeChiefPanelBody (the ctx-resolving front door)
	// would re-read the agent list and could answer about a different one.
	if chatSurfaceFromRequest(r) == ui.ChatSurfaceChiefPanel {
		s.writeChiefPanelBodyFor(ctx, w, a, strconv.FormatInt(sess.ID, 10))
		return
	}
	// Every agent lives at /agents/{name}. htmx follows HX-Redirect with a
	// navigation.
	//
	// ⚠ THERE USED TO BE A SPECIAL CASE HERE sending the reserved operator to
	// /operator instead. Task #633 deleted that page; task #653 phase two then
	// deleted the route that could re-provision such an agent, so `operator` is now
	// an unmintable name — but if a row of that name ever existed it would render at
	// /agents/operator like any other.
	target := ui.AgentSessionHref(a.Name, sess.ID)
	w.Header().Set("HX-Redirect", target)
	w.WriteHeader(http.StatusOK)
}

// chatSurfaceFromRequest reads the rendering surface off the query string.
//
// 🔴 IT FAILS TO THE PAGE SURFACE, AND THAT DIRECTION IS THE SAFE ONE. An
// unrecognised value must not select the panel branch: a page render that answered
// with a panel partial would replace an agent-detail document with a fragment, and
// the redirect contract the page surfaces depend on would be gone. An enumerated
// match rather than a non-empty test, so a typo is the page and not a third state.
func chatSurfaceFromRequest(r *http.Request) ui.ChatSurface {
	if r.URL.Query().Get(ui.ChatSurfaceQueryParam) == string(ui.ChatSurfaceChiefPanel) {
		return ui.ChatSurfaceChiefPanel
	}
	return ui.ChatSurfacePage
}

// handleAgentTaskModal renders the task-detail modal for a task-linked agent
// (opened by tapping the chat header title). It resolves the agent's linked task
// and renders its full markdown body + status + repo/model + comment thread. An
// unlinked agent (or any lookup failure) returns an empty body so the title's
// hx-swap simply clears the modal mount — no error surfaced to the user.
func (s *Server) handleAgentTaskModal(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if s.ext.Agents == nil || s.ext.Notes == nil {
		return
	}
	a, err := s.ext.Agents.GetByName(r.Context(), r.PathValue("name"))
	if err != nil || a.NoteID == nil {
		return
	}
	n, err := s.ext.Notes.Get(r.Context(), *a.NoteID)
	if err != nil {
		s.logger.Printf("agents: task modal: get note %d: %v", *a.NoteID, err)
		return
	}
	view := ui.TaskModalView{ID: n.ID, Status: n.Status, Body: n.Body, UpstreamBody: n.Ref != nil, Repo: n.Repo, Model: n.Model}
	if comments, err := s.ext.Notes.ListComments(r.Context(), n.ID); err == nil {
		for _, c := range comments {
			view.Comments = append(view.Comments, ui.TaskModalComment{
				Author: c.Author, Body: c.Body, When: c.CreatedAt.Format("Jan 2 15:04"),
				// Carried, not dropped: this page has no retraction control, but it
				// must still draw the tombstone rather than an empty comment box.
				Retracted: c.Retracted,
			})
		}
	}
	if err := ui.RenderTaskModal(w, view); err != nil {
		s.logger.Printf("agents: render task modal: %v", err)
	}
}

// handleAgentLogsStream streams the agent pod's logs as SSE "log" events.
func (s *Server) handleAgentLogsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	a, err := s.ext.Agents.GetByName(r.Context(), r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ctx, cancel := s.streamContext(r.Context())
	defer cancel()
	err = s.ext.Provisioner.StreamLogs(ctx, a, func(line string) {
		// SSE data cannot contain raw newlines; logs are single lines already.
		fmt.Fprintf(w, "event: log\ndata: %s\n\n", line)
		flusher.Flush()
	})
	if err != nil && ctx.Err() == nil {
		s.logger.Printf("agents: stream logs %s: %v", a.Name, err)
	}
}

// handleAgentWS proxies a browser chat WebSocket to the agent gateway, streaming
// assistant deltas back and persisting the transcript.
func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	a, err := s.ext.Agents.GetByName(r.Context(), r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Resolve the chat session this socket talks to: the ?session=<id> one when
	// valid + owned by this agent, else the agent's latest (created if none). The
	// session's key is the gateway context; messages persist under its id. A
	// member on a team agent talks only in its one shared room (resolveTurnSession).
	session, err := s.resolveTurnSession(r.Context(), a, r.URL.Query().Get("session"))
	if errors.Is(err, ErrNotTheTeamRoom) {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	// Same-origin only: previously OriginPatterns:["*"] let ANY website open an
	// authenticated agent-control socket in a logged-in user's browser. Allow the
	// host the browser connected to (r.Host) plus any configured public host (for
	// proxy setups that rewrite Host), and nothing else.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.wsAllowedOrigins(r)})
	if err != nil {
		s.logger.Printf("agents: ws accept: %v", err)
		return
	}
	defer c.CloseNow()
	// The chat is usable once its socket is open: that is the open's end
	// (telemetry.OpenDone), and every turn after it runs DETACHED from the
	// open's trace — a chat open for a day would otherwise be one trace with
	// every turn's queries and gateway calls in it.
	telemetry.OpenDone(r, telemetry.ReasonOK)
	ctx := telemetry.Detached(r.Context())
	// The socket's open and end, like a terminal's attached/detached: how many
	// chat sockets a page really holds (the browser suite counts them).
	s.logger.Printf("agents: chat %s connected", a.Name)
	defer s.logger.Printf("agents: chat %s disconnected", a.Name)
	// The page judges the socket alive by hearing from it (ui/live.go); an
	// idle chat says nothing, so it beats.
	defer socketHeartbeat(ctx, s.logger, c)()
	// 🔴 THE SOCKET ENDS WITH ITS REQUEST'S CONTEXT, EVEN MID-TURN (Issue #724
	// round 1, F1). A member's socket on a team agent is registered for the
	// membership sweep (admit → teamAgentSocketOpen), which cancels this
	// context with errTeamChatClosed on a removal; while a turn runs the loop
	// is not in c.Read, and nothing else closed the connection, so the turn
	// kept streaming to the removed member until it ended. The turn runs on
	// its own context (below) and is still stored; only this socket ends.
	defer context.AfterFunc(ctx, func() {
		why := "closed"
		if cause := context.Cause(ctx); cause != nil {
			why = cause.Error()
		}
		_ = c.Close(websocket.StatusPolicyViolation, truncate(why, 120))
	})()

	// The label of this socket's own lines: "You" in a team's shared chat
	// (chatTypers), none in a personal one.
	echoTyper := ""
	if teamChat(ctx, agentOwnerID(a)) {
		echoTyper = chatTyperYou
	}
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return // client closed or context done
		}
		var in struct {
			Type string `json:"type"`
			Text string `json:"text"`
			// OwnerCard: the ask_owner card this message answers, when the
			// card sent it (ui.OwnerCardField); 0 for a typed message.
			OwnerCard int64 `json:"owner_card"`
		}
		if err := json.Unmarshal(data, &in); err != nil || in.Type != "message" || strings.TrimSpace(in.Text) == "" {
			continue
		}
		// 🔴 THE CONVERSATION IS WORKING FROM THE MOMENT ITS MESSAGE IS READ, BEFORE
		// THE ECHO (session_turns.go). The page draws "working…" on send, and any
		// #chat-log render of this session from then on must agree with it. The
		// count used to start only inside chatTurnWhenFree — after the echo, the
		// asks answered, the message stored and the owner's turn marked — so a
		// refetch landing in that window was drawn with the row HIDDEN while the
		// turn was about to run, and nothing redrew it until the reply. The
		// composer's POST already counted before it answered (startAgentTurn);
		// this is the socket door doing the same. Ended when the turn returns, as
		// chatTurn's own count is, so the chat.reply refetch after "done" draws
		// it hidden.
		endCount := s.countSessionTurn(a, session.SessionKey)
		// The page drew the message as plain text the moment it sent it; this is
		// its html (agentChatScript's 'sent'), sent for every message read, so the
		// page's queue of waiting bubbles and these echoes stay one to one.
		_ = wsWriteJSON(ctx, c, wsSentEcho(in.Text, echoTyper))
		// An agent that sleeps is woken, and gets the message once it is up
		// (agent_wake.go): kept, its bubble drawn, the page told why it waits.
		switch held, err := s.holdForWake(ctx, a, session, in.Text, ownerTypedBy(ctx)); {
		case err != nil:
			endCount()
			s.logger.Printf("agents: keep a message for %q while it wakes: %v", a.Name, err)
			_ = wsWriteJSON(ctx, c, map[string]any{"type": "error", "content": "The message could not be kept. Send it again.", "worded": true})
			continue
		case held:
			endCount()
			s.addressAsker(ctx, a, in.Text, max(in.OwnerCard, 0))
			_ = wsWriteJSON(ctx, c, map[string]any{"type": "error", "content": AgentWakingNotice, "worded": true})
			s.broadcast(ctx, EventChatReply, a.Name)
			continue
		}
		// 🔴 THE TURN GATE FIRST, THEN THE ASKS (chief replacement × #134): a
		// message the gate refuses (the agent is being replaced) starts no turn,
		// so it must not answer the agent's asks either.
		if !s.turns.enter(a.ID) {
			endCount()
			_ = wsWriteJSON(ctx, c, map[string]string{"type": "error", "content": ErrAgentBeingReplaced.Error()})
			continue
		}
		// The operator wrote to the agent: its open asks are answered here — or,
		// for a member on a team agent, once the turn passes its fresh role check
		// and the runtime takes it (addressAsker).
		mctx := s.addressAsker(ctx, a, in.Text, max(in.OwnerCard, 0))
		// 🔴 THE TURN RUNS ON ITS OWN CONTEXT, NOT THE SOCKET'S. Closing the tab or
		// reloading the page closes this socket; the turn the operator started must
		// still run to its end and be stored, so a reload shows the reply (and, while
		// it runs, "working…" — sessionTurnCount). The socket's context is used only
		// to write to the socket, which fails harmlessly once it is gone. Bounded
		// like the composer's background turn (startAgentTurn), by the kind's budget.
		// ⚠ MEASURED: the socket's own context is not cancelled by a client close
		// either (the connection is hijacked), so before this line a reload already
		// left the turn running. This makes that a stated property rather than a
		// side effect. TestAChiefTurnSurvivesTheSocketClosing is therefore an
		// INVARIANT guard: it goes red for a turn tied to the socket's lifetime
		// (c.CloseRead's context, measured), not for the line this replaced.
		tctx, tcancel := context.WithTimeout(context.WithoutCancel(mctx), agentTurnBudget(a.Kind))
		emit, stream := wsStreamEmit(ctx, c, s, a.Name)
		// The chief's reply draws its session and ask cards while it streams,
		// as the stored reply does (chatMentionIndex, withChiefCards).
		if s.isChiefAgent(ctx, a) {
			cctx, chat := withAskCardChat(ctx, session)
			if chat != nil {
				// The cards this chat draws with buttons, from its stored rows,
				// read only when the reply names one of the chief's cards.
				chat.load = func() map[int64]bool { return s.storedOwnerCardsDrawn(cctx, session) }
			}
			s.withChiefCards(cctx, stream.mentions)
		}
		parts, err := func() ([]agents.TurnPart, error) {
			defer endCount() // a panic must not leave the count up (end is idempotent)
			return s.runEnteredTurn(tctx, a, session, in.Text, ownerTypedBy(ctx), emit, nil)
		}()
		s.turns.leave(a.ID)
		// The reply's last bubble is drawn rendered before the turn's end is said.
		stream.end()
		if err != nil {
			tcancel()
			_ = wsWriteJSON(ctx, c, wsTurnError(err, in.Text))
			// A busy give-up is stored (chat_busy.go); every other failure is not.
			s.storeChatBusyGiveUp(ctx, a, session, err)
			// Nothing is stored for a failed turn, so nothing else would tell a page
			// opened during it that it is over: its "working…" (drawn from the
			// session's count) would stay up. The refetch this asks for redraws it
			// from the count, which is zero now.
			s.broadcast(ctx, EventChatReply, a.Name)
			continue
		}
		// 🔴 "done" BEFORE the turn is persisted and chat.reply broadcast: the page
		// cancels a #chat-log refresh while its turn is still streaming, and the
		// refresh that chat.reply asks for is the one that swaps the streamed
		// bubbles for the stored ones.
		_ = wsWriteJSON(ctx, c, map[string]string{"type": "done"})
		tcancel()
		// Stored on a short context of its own: a reply that arrived in the turn
		// budget's last moments must not be lost to that budget's expiry.
		pctx, pcancel := context.WithTimeout(context.WithoutCancel(ctx), persistTurnTimeout)
		s.persistTurn(pctx, a, session, parts)
		pcancel()
	}
}

// wsTurnError is the socket's message for a turn that failed. A message that
// waited out the turn in flight and was never sent (chat_busy.go) says so in
// words, marked `unsent` and carrying the text, so the page shows it as a notice
// rather than an "[error]" and gives the text back to the composer — without
// its attachment lines (ui.WithoutAttachmentLines): the box never shows a
// signed link, and the files are attached again.
//
// A failure the runtime TYPED that has words (ui.TurnFailureWords) is said in
// them. Only one that provably did not run — a not_submitted whose text ccd
// took back out of the input line, a not_ready, a capacity refusal — is
// marked `retry`, carrying the text exactly as it was sent (attachment lines
// and all): the page draws Retry, which sends that same text again. An
// unconfirmed not_submitted (it may have run) gets words and no Retry: a
// resend could run it twice. Every other failure is its text, as before.
func wsTurnError(err error, text string) map[string]any {
	var busy *chatBusyError
	if errors.As(err, &busy) {
		return map[string]any{"type": "error", "content": err.Error(), "unsent": true, "text": ui.WithoutAttachmentLines(text)}
	}
	if errors.Is(err, ErrPrimaryReplaced) {
		// Refused before anything was stored or sent: the text goes back too.
		return map[string]any{"type": "error", "content": err.Error(), "unsent": true, "text": ui.WithoutAttachmentLines(text)}
	}
	var rt *agents.RuntimeError
	if errors.As(err, &rt) {
		if words, retry := ui.TurnFailureWords(ui.TurnFailureKind{Type: rt.Type, Code: rt.Code}); words != "" {
			if !retry {
				return map[string]any{"type": "error", "content": words, "worded": true}
			}
			return map[string]any{"type": "error", "content": words, "retry": true, "text": text}
		}
	}
	return map[string]any{"type": "error", "content": err.Error()}
}

// persistTurnTimeout bounds storing a finished turn's reply, on a context
// detached from the turn's own budget (handleAgentWS).
const persistTurnTimeout = 15 * time.Second

// runUserTurn stores the user's message and runs the turn it starts against
// a's gateway, with every stream event passed to emit (nil-safe). It returns
// the reply's ORDERED parts — text and tool calls interleaved, so a reload
// shows the full response and not just its last text segment — for
// persistTurn to store, or the turn's error.
//
// 🔴 THE ONE WAY A USER MESSAGE BECOMES A TURN, for both doors that take one:
// the chat page's socket (handleAgentWS, which streams the events to the
// browser) and the composer's POST (agent_send.go, which has no stream to send
// them down). Two copies would be two transcripts' worth of disagreement about
// what is stored.
func (s *Server) runUserTurn(ctx context.Context, a agents.Agent, session agents.ChatSession, text string, emit agents.StreamEmit) ([]agents.TurnPart, error) {
	// Counted so the chief replacement can refuse while a turn is in flight, and
	// refused BEFORE the message is stored when the agent is being replaced
	// (turn_gate.go).
	if !s.turns.enter(a.ID) {
		return nil, ErrAgentBeingReplaced
	}
	defer s.turns.leave(a.ID)
	// 🔴 notTyped: its callers (the chief chats' fresh-primary handover, tests)
	// pass muster's words, never a line the owner typed.
	return s.runEnteredTurn(ctx, a, session, text, notTyped, emit, nil)
}

// ownerTurnTyper is who an entered turn may mark as the OWNER'S TURN IN FLIGHT
// (markOwnerTurn): typedBy, except for a line with a subject — one typed from
// a session's view (view_chief.go) — which marks nothing. 🔴 NO OWNER RELEASE
// FROM A VIEW (operator decision, PR #537 round 1): owner_asked releases
// (ownerTurnFor) refuse while such a turn runs; the line is still recorded as
// typed (typed_by).
func ownerTurnTyper(typedBy int64, about *chatSubject) int64 {
	if about != nil {
		return notTyped
	}
	return typedBy
}

// runEnteredTurn is runUserTurn for a caller that has ALREADY entered a's turn
// gate (s.turns.enter) and leaves it afterwards: the operator's two doors, which
// must know the turn is admitted before they answer the agent's asks.
//
// typedBy is who TYPED text: ownerTypedBy(ctx) from the owner's three chat
// doors (handleAgentWS, handleAgentSend, and the view's chief door
// handleViewChief) and notTyped from every other caller. When it
// is a's owner AND the line has no subject (ownerTurnTyper: the view's door
// never marks), the turn is marked as the OWNER'S TURN IN FLIGHT from the moment
// the runtime accepts the text until chatTurn returns (markOwnerTurn) — the one
// thing agent_dispatch's owner_asked releases a gate on (chief_owner_release.go).
// TestOnlyTheOwnersChatDoorsMarkAnOwnerTurn pins who passes what.
//
// typedBy is also stored on the user row (chat_messages.typed_by, migration
// 0081): the one record that a person TYPED this line, which is what lets a
// Chief-chat turn be quoted as the owner's covering words (step 3b-1,
// chief_chat_quotes.go). Every other writer of a chat row leaves it unset
// (TestEveryChatWriterIsClassified).
//
// about is the session the owner was viewing when they typed text (the view's
// chief door, view_chief.go: resolved by the server, never by the page), nil
// from every other caller. Its session KEY only is stored on the user row
// (chat_messages.about, migration 0098) beside text, and the runtime is handed
// text behind a muster header rendered from the whole subject, in memory
// (viewChiefTurnText). 🔴 THE ROW'S CONTENT IS ONLY
// WHAT WAS TYPED: the header is muster's, so the owner's covering words
// (chief_chat_quotes.go) never include it. TestOnlyTheViewDoorBindsASubject
// pins who passes what.
func (s *Server) runEnteredTurn(ctx context.Context, a agents.Agent, session agents.ChatSession, text string, typedBy int64, emit agents.StreamEmit, about *chatSubject) ([]agents.TurnPart, error) {
	if err := s.refuseReplacedPrimary(ctx, session, typedBy); err != nil {
		return nil, err
	}
	started := s.now() // an ask the chief files from here on is this turn's (chiefReplied)
	// A message that waited for its agent to wake has its row already.
	msg, stored := storedInput(ctx)
	if !stored {
		var err error
		if msg, err = s.ext.Agents.AddChatMessage(ctx, agents.ChatMessage{AgentID: a.ID, SessionID: session.ID, Role: "user", Content: text,
			TypedBy: typedBy, AboutKey: about.key()}); err != nil {
			msg = agents.ChatMessage{} // no row to point at: nothing is marked
		}
	}
	ctx, clearOwnerTurn := s.markOwnerTurn(ctx, a, msg, ownerTurnTyper(typedBy, about))
	defer clearOwnerTurn()
	// The turn's own input, carried to its tool calls (turn_session.go).
	ctx = withTurnInput(ctx, msg.ID)
	// What started it, for the chief's token telemetry (chief_usage.go).
	ctx = chiefusage.WithTrigger(ctx, turnTriggerFor(typedBy, about))

	// Mark active immediately (a turn always starts thinking) so the agent
	// shows in the notification panel's ACTIVE section before its first stream
	// event lands; the emit refines the phase as events arrive.
	// The AGENT'S owner, not the request's: on a team agent the typer is a
	// member and the entry is the team's.
	s.markAgentActive(turnPanelOwner(ctx, a), a.Name, "thinking")
	// An OpenRouter session whose budget is spent is answered with the budget
	// card, before anything is sent (chief_session_cap.go).
	if card, ok := s.chiefSessionCapBefore(ctx, session); ok {
		s.markAgentIdle(a.Name)
		return card, nil
	}
	pc := &agents.PartCollector{Now: s.now}
	collect := func(ev agents.StreamEvent) {
		pc.Observe(ev)
		if in := waitedInputOf(ctx); in != nil && ev.Kind == "tool_call" {
			in.acted.Store(true)
		}
		if emit != nil {
			emit(ev)
		}
	}
	// A typed `busy` (another turn holds the session — a chief's kickoff, say)
	// waits for that turn and sends again, rather than failing (chat_busy.go).
	// On a team agent, the runtime is told who typed (teamTurnHeader): its one
	// shared room has several people in it. In memory only, like the view's.
	sent := s.teamTurnHeader(ctx, a, typedBy) + viewChiefTurnText(about, text)
	reply, err := s.chatTurnWhenFree(ctx, a, session.SessionKey, sent, collect)
	// 🔴 THE CHIEF AT ITS CLAUDE ACCOUNT'S LIMIT (chief_limit.go): moved to
	// another account and the SAME text sent again once, or answered with the
	// limit card. Only the chief, only a chat on a Claude account (an
	// OpenRouter chat's failure is not a Claude limit), only the usage limit.
	var lead []agents.TurnPart
	if err != nil && agents.OnClaude(session.Runtime) && chatTurnUsageLimit(err) && s.isChiefAgent(ctx, a) {
		// What the limited attempt already did: a tool call means it acted, so
		// it is not sent again (chief_limit.go).
		tried := pc.Parts()
		out := s.recoverChiefLimit(ctx, a, err, partsCallTools(tried), func(ctx context.Context, next agents.Agent) (string, error) {
			// The resend's parts alone are the turn's: the limited attempt
			// ran no tool, and its words (if any) are not stored twice.
			pc = &agents.PartCollector{Now: s.now}
			return s.chatTurnWhenFree(ctx, next, session.SessionKey, sent, collect)
		})
		if out.final {
			s.markAgentIdle(a.Name)
			// The limited attempt's own parts (once), then muster's note or card.
			return append(tried, out.lead...), nil
		}
		lead, reply, err = out.lead, out.reply, out.err
	}
	// The turn ended (reply or error): drop the live phase. The entry lingers
	// as "recently active" until activeAgentWindow lapses.
	s.markAgentIdle(a.Name)
	if err != nil {
		// A turn the budget cut off mid-way (the proxy's 400 ended it) is
		// answered with the card too, and what the turn wrote before it.
		if card, ok := s.chiefSessionCapAfter(ctx, session, err); ok {
			return append(pc.Parts(), card...), nil
		}
		return nil, err
	}
	parts := pc.Parts()
	if len(parts) == 0 && reply != "" {
		parts = []agents.TurnPart{{Kind: "text", Content: reply}} // fallback
	}
	parts = append(lead, parts...)
	// The turn ENDED with a reply: the owner, away from this chat, is told
	// (chief_reply_push.go) — once per turn, never per streamed part.
	s.chiefReplied(ctx, a, session, ownerTypedTurn(a, typedBy, about), started, parts)
	return parts, nil
}

// persistTurn stores a finished turn's parts and tells open pages a reply was
// persisted.
func (s *Server) persistTurn(ctx context.Context, a agents.Agent, session agents.ChatSession, parts []agents.TurnPart) (lastID int64) {
	lastID = s.storeTurnParts(ctx, a, session.ID, parts) // the turn's last stored message (the ask log's anchor)
	if len(parts) > 0 {
		// Nudge the shell's notification FAB to refetch its panel + badge: one
		// broadcast per completed turn. Carries the agent name (the client only
		// needs the nudge).
		s.broadcast(ctx, EventChatReply, a.Name)
	}
	// The ask log (ask_log.go): a turn ended; was its last word a question?
	s.askLogAgentTurn(ctx, a, session, parts, lastID)
	return lastID
}

// storeTurnParts stores a finished turn's parts in session sessionID of agent
// a, all of them at once (agents.StoreTurnParts: a chat re-read meanwhile
// draws the whole turn or none of it), and answers the last stored message's
// id (0 for none): persistTurn (every agent chat door) and an officer's chat
// lane (officerChatLanes.Turn).
func (s *Server) storeTurnParts(ctx context.Context, a agents.Agent, sessionID int64, parts []agents.TurnPart) int64 {
	lastID, err := agents.StoreTurnParts(ctx, s.ext.Agents, a.ID, sessionID, parts)
	if err != nil {
		s.logger.Printf("agents: %s: store a turn's %d parts in session %d: %v", a.Name, len(parts), sessionID, err)
	}
	return lastID
}

// resolveSession picks the chat session for a request: the ?session=<id> one
// when valid + owned by this agent, else the agent's latest (created if none).
// Returns just the session (no view list) for the WS + operator-steer paths.
func (s *Server) resolveSession(ctx context.Context, a agents.Agent, sessionParam string) (agents.ChatSession, error) {
	if id, err := strconv.ParseInt(sessionParam, 10, 64); err == nil && id > 0 {
		if sess, err := s.ext.Agents.GetSession(ctx, id); err == nil && sess.AgentID == a.ID && !otherPersonsOfficerChat(ctx, sess) {
			return sess, nil
		}
	}
	return s.latestSessionFor(ctx, a, true)
}

// otherPersonsOfficerChat reports whether sess is a PERSON'S chat with an
// officer (its key officers.ChatSessionKey of an officers.OperatorChatID)
// that is not the viewer's (ctx's principal).
//
// 🔴 A PERSON'S CHAT WITH AN OFFICER IS THAT PERSON'S, WHOEVER ELSE MAY OPEN
// THE INSTANCE IT RUNS ON. The chat is a session on one of the officer's
// instances, and a team officer's instance is a team agent, which every
// member of the team may open (team_agents.go teamAgentRead): before this, a
// viewer of the team read a manager's chat with the officer — their words,
// its replies and its tool rows — on the instance's chat log, named or as its
// latest session (TestATeamMemberCannotReadAPersonsOfficerChat). The officer
// chat's own doors (officer_chat_tab.go) read it only for that person. An HQ
// chat's lane is no person's (OperatorChatUser false) and is unaffected.
func otherPersonsOfficerChat(ctx context.Context, sess agents.ChatSession) bool {
	// Original or set aside after a move: agents.ClassifySessionKey, the one
	// reading every guard shares.
	uid := agents.ClassifySessionKey(sess.SessionKey).PersonUID
	if uid == 0 {
		return false
	}
	p, ok := authz.From(ctx)
	return !ok || p.UserID != uid
}

// latestSessionFor is agent a's latest chat session — never an officer chat
// lane, a person's or an HQ chat's, original or moved (agents.ClassifySessionKey;
// the store's LatestOrCreateSession never answers one either, so the page,
// the composer, the socket and every muster delivery agree on it) — with
// create, made when it has none.
func (s *Server) latestSessionFor(ctx context.Context, a agents.Agent, create bool) (agents.ChatSession, error) {
	if create {
		return s.ext.Agents.LatestOrCreateSession(ctx, a.ID, a.Name)
	}
	list, err := s.ext.Agents.ListSessions(ctx, a.ID)
	if err != nil {
		return agents.ChatSession{}, err
	}
	for _, sess := range list {
		if !agents.ClassifySessionKey(sess.SessionKey).Lane {
			return sess, nil
		}
	}
	return agents.ChatSession{}, pgx.ErrNoRows
}

// readableSessions is list less another person's officer chats
// (otherPersonsOfficerChat), in its order.
func readableSessions(ctx context.Context, list []agents.ChatSession) []agents.ChatSession {
	out := list[:0:0]
	for _, sess := range list {
		if !otherPersonsOfficerChat(ctx, sess) {
			out = append(out, sess)
		}
	}
	return out
}

// wsAllowedOrigins returns muster's own origin hosts: the host the browser
// connected to (r.Host) plus the configured public host (MUSTER_PUBLIC_URL,
// for proxy setups that rewrite Host). This is the same-origin enforcement that
// replaces the old OriginPatterns:["*"] on the WebSockets, and the ONE list
// requireSameOrigin checks state-changing operator requests against.
func (s *Server) wsAllowedOrigins(r *http.Request) []string {
	out := make([]string, 0, 2)
	if r.Host != "" {
		out = append(out, r.Host)
	}
	if base := s.ext.PublicURL; base != "" {
		if u, err := url.Parse(base); err == nil && u.Host != "" {
			out = append(out, u.Host)
		}
	}
	if len(out) == 0 {
		out = append(out, "localhost")
	}
	return out
}

// chatTurn runs one chat turn with native tools (the worker tool set),
// dispatching tool calls in-process via /v1/responses and surfacing live
// text/thinking/tool events to emit (nil-safe). Falls back to a plain (tool-less)
// chat when the agent's gateway predates /v1/responses (older image) — there the
// only stream is text, so the StreamEmit is adapted to a text-delta callback.
//
// 🔴 THIS BRANCH DROPS *TOOLS*, NOT A TRANSPORT, AND THAT DISTINCTION IS WHY IT
// SURVIVED Gateway.Chat MOVING ONTO /v1/responses. Chat now runs over the responses
// endpoint too and falls back to chat-completions internally on a 404, so a reading
// of this branch as "retry the same failing endpoint" is available and wrong: what
// ChatWithTools lost on a 404 is the TOOLS, and api.Gateway's own doc puts that
// decision here because this package is the only place that knows a toolless answer
// is acceptable for an interactive chat turn (it is not, for a kickoff). Delete this
// branch and an agent on an image that predates the endpoint loses every chat turn
// to an error instead of answering without tools.
//
// ⚠ WHAT IT COSTS ON THAT PATH, STATED BECAUSE NOTHING ELSE CAN SEE IT: a turn
// against such an image is now THREE requests — ChatWithTools' 404, Chat's own 404
// probe, and the chat-completions call that answers. The alternative is a second
// transport-specific method on api.Gateway, which would push the choice of wire
// format into this package; two cheap 404s against an already-reachable pod buys
// keeping it out. Nothing here may assume an image is new enough to skip it —
// internal/agentspec takes the agent image tag from configuration and has no
// default, so a deployment can still point at one that answers 404.
//
// 🔴 DELETION-TRACKING NOTE (upstream task #653, phase two). THERE USED TO BE TWO
// TOOL SETS HERE, selected by `if a.Name == reservedOperatorSlug`: the operator arm
// handed that one row operatorSystemPrompt + operatorToolDefs() +
// s.operatorToolDispatch(ctx), i.e. task-board writes including `complete`, agent
// dispatch/steer/stop, and — the widest of them — operator_grant_profile, which
// applied live RBAC to an ARBITRARY agent id with no request on file. All of that
// went with internal/api/operator.go.
//
// ⚠ IT WAS NOT MERELY DEAD, IT IS NOW UNREACHABLE BY CONSTRUCTION, and the two are
// different claims. Phase one deleted the operator agent ROW and the
// devpod-operator namespace, which made the branch dead IN PRODUCTION — a state no
// code asserted and an operator could have undone with one re-provision. Phase two
// deleted handleOperatorProvision, which was the last call site that set
// dispatchParams.Name to anything but agents.ChiefName; BuildUniqueAgentName draws
// adjective-noun pairs, so a hyphen-free name cannot be generated either. ⚠ THAT
// SECOND CLAIM TAKES TWO PINS AND THIS LINE CITED ONE.
// TestReservedAgentNamesAreNotPoolShaped (chief_provision_test.go) checks only that
// the reserved names contain no hyphen; that the POOL always emits one is
// internal/agents/names_test.go's TestGenerateNameFormat. There is now no path in
// this repo that can create an agent named `operator`.
//
// 🔴 THE POD-RENDER LEDGER MOVED WITH IT. chatTurn and handleAgentWS were on
// pod_render_callers_test.go's derived set ONLY through this branch's
// dispatchOperatorTool arms; with it gone, a chat turn cannot render a pod at all.
// That ledger is updated in the same commit — do not re-add a row for a path that
// no longer exists.
func (s *Server) chatTurn(ctx context.Context, a agents.Agent, sessionKey, text string, emit agents.StreamEmit) (reply string, err error) {
	// 🔴 EVERY TURN'S COURSE FEEDS THE AGENT'S OUTCOME (agent_outcome.go
	// outcomeTurn): the runtime taking it and its stream are activity the
	// watchdog reads — an ask refused untyped (a held message's busy) is not —
	// and its end, an answer or a failure, is recorded, pushed once when it
	// changes the outcome, and told to the chief that started it. Wrapped here,
	// the one function every chat door's turn passes.
	// 🔴 A MEMBER'S TURN ON A TEAM AGENT RUNS AS THE TEAM (team_agents.go):
	// its credentials, usage row, tools and reply are the team's, and the
	// member's role is re-read now — every attempt, so a removed member's
	// queued message is not sent. FIRST, so nothing below runs as the member.
	ctx, err = s.turnActingContext(ctx, a)
	if err != nil {
		return "", err
	}
	// 🔴 A PRIMARY ON OPENROUTER THE SPEND DOOR WOULD NOT SERVE (its budget
	// spent, the door off, a model not the owner's choice) IS MOVED TO CLAUDE
	// AND THE TURN REFUSED AS NOT SENT, before anything is sent or counted
	// (chief_primary_model.go): every unsolicited deliverer queues it again
	// and delivers it to the Claude primary, instead of settling a delivery
	// the door would have refused mid-turn. A turn the budget cuts off
	// mid-way needs nothing more: the NEXT turn meets this check, which moves
	// the primary and queues that turn again before anything is sent.
	finishPrimary, err := s.guardPrimaryTurn(ctx, a, sessionKey)
	if err != nil {
		return "", err
	}
	// 🔴 finishPrimary is applied AT EACH RETURN of the turn below, never
	// deferred: the outcome and usage recorders (turn.close, usage.finish,
	// deferred after this) must judge the error the turn ANSWERS with — a turn
	// the door refused before admitting any request is re-queued, not failed
	// (no "turn failed" push, no failed usage row; round 2 Y2).
	// A member's message answers the agent's asks only now that the role check
	// passed, and once the runtime takes it (team_agents.go addressAsker).
	ctx, emit = addressAskerOnAccept(ctx, emit)
	ctx, turn := s.outcomeTurn(ctx, a)
	defer turn.close(&reply, &err)
	// A turn of the chief that COMPLETED withdraws its owner's open "every
	// Claude account at its limit" notice (chief_limit.go): through the chief
	// turn recorder below (chief_usage.go finish → chiefTurnAnswered), the one
	// recovery point every door's chief turn passes.
	// "working…" for any page that opens this conversation while the turn runs.
	// 🔴 DEFERRED BEFORE THE TELEMETRY BELOW, SO IT ENDS AFTER IT: the end tells
	// open pages (EventChatTurn), and the context chip they then re-read is the
	// turn's own usage row (chief_chats.go), which must be written by then.
	defer s.countSessionTurn(a, sessionKey)()
	// 🔴 THE CHIEF'S TOKEN TELEMETRY (chief_usage.go): every chief turn, from
	// every door, is recorded here — its trigger (the door's), its outcome
	// (the tools it called) and the tokens its runtime reported.
	if ctx2, usage := s.beginChiefTurnUsage(ctx, a, sessionKey); usage != nil {
		ctx, emit = ctx2, usage.observe(emit)
		defer func() { usage.finish(ctx, reply, err) }()
	}
	// The session's runtime and model ride on the requests (session_runtime.go);
	// a legacy session carries nothing, exactly as before.
	ctx = s.sessionRoute(ctx, a, sessionKey)
	// The session an owner card raised in this turn is answered in (both doors:
	// the in-process dispatch reads ctx, a CLI's /mcp call the registry).
	_, inLane := agents.TurnRouteFrom(ctx)
	defer s.turnSessions.beginIn(a.ID, turnSessionRun{key: sessionKey, lane: inLane})()
	ctx = withTurnSession(ctx, sessionKey)
	// Its input row (0: one muster did not store first), for the view line a
	// tool call answers (ownerViewLine): ctx, and the registry for a CLI.
	defer s.turnInputs.begin(a.ID, turnInputFrom(ctx))()
	// The turn itself — what started it and an id of its own — for an approval
	// card it raises (dispatch_approval.go): ctx, and the registry for a CLI.
	ctx, endRecord := s.beginTurnRecord(ctx, a.ID)
	defer endRecord()
	// 🔴 A TEAM-OWNED GATEWAY AGENT TURNS TOOLLESS FROM EVERY CHAT DOOR, the
	// answer-delivery one included (deliverAnswer → runDeliveredTurn → here,
	// under the team acting principal), which turnPrincipal's refusal never
	// sees (team_agents.go teamGatewayToolless).
	if s.teamGatewayToolless(ctx, a) {
		s.logger.Printf("agents: %s is a team's gateway agent; its turn goes out WITHOUT tools (no team gateway agents in phase 4)", a.Name)
		var textEmit func(string)
		if emit != nil {
			textEmit = func(delta string) { emit(agents.StreamEvent{Kind: "text", Text: delta}) }
		}
		reply, err = s.ext.Gateway.Chat(ctx, a, sessionKey, text, textEmit)
		return reply, finishPrimary(err)
	}
	ctx, tt := s.turnTools(ctx, a)
	reply, err = s.runTurnWithTools(ctx, a, sessionKey, text, tt, emit)
	return reply, finishPrimary(err)
}

// runTurnWithTools sends one turn of agent a carrying tt (ChatWithTools), and
// owns the one fallback such a turn has: a toolless Chat when the agent's image
// predates /v1/responses. Every tool-enabled turn in this package goes through
// it (chatTurn, gatewayTurn), so that rule is stated once.
//
// 🔴 ONLY A 404 ON THE FIRST REQUEST MEANS "THIS IMAGE HAS NO /v1/responses". A
// 404 on request 2+ comes after the runtime answered request 1 and its tools
// ran; resending the message toolless there pastes it into the session twice
// (agents.AfterFirstRequestError).
func (s *Server) runTurnWithTools(ctx context.Context, a agents.Agent, sessionKey, text string, tt agentkickoff.TurnTools, emit agents.StreamEmit) (string, error) {
	reply, err := s.ext.Gateway.ChatWithTools(ctx, a, sessionKey, tt.Instructions, text, tt.Tools, tt.Dispatch, emit)
	if errors.Is(err, agents.ErrResponsesUnsupported) && !agents.PastFirstRequest(err) {
		s.logger.Printf("agents: %s gateway lacks /v1/responses; retrying the turn WITHOUT tools "+
			"(that runtime's image predates the endpoint, so it answers over chat-completions)", a.Name)
		var textEmit func(string)
		if emit != nil {
			textEmit = func(delta string) { emit(agents.StreamEvent{Kind: "text", Text: delta}) }
		}
		return s.ext.Gateway.Chat(ctx, a, sessionKey, text, textEmit)
	}
	return reply, err
}

// wsStreamEmit builds an agents.StreamEmit that translates each StreamEvent into
// the exact WS JSON message the chat client is built to consume (wsChatStream,
// chat_stream.go, which also renders the reply's markdown). This is the
// server→browser half of the streaming bridge; it serves BOTH the worker and the
// operator chat (they share the WS path). The returned stream's end must be
// called when the turn is over, before its "done" or "error".
//
// As a side effect it updates the server's active-agent registry so the
// notification panel's ACTIVE section reflects the live phase: a text delta means
// the agent is "responding"; a thinking event means it is "thinking". The caller
// is responsible for the start ("thinking" on turn start) and the clear
// (markAgentIdle on turn end). srv may be nil (tests / paths without a server),
// in which case only the WS translation happens.
func wsStreamEmit(ctx context.Context, c *websocket.Conn, srv *Server, agentName string) (agents.StreamEmit, *wsChatStream) {
	owner := requestOwner(ctx) // the chat's session user: the agent's owner under RLS
	every := chatStreamHTMLEvery
	if srv != nil {
		every = srv.chatStreamEvery()
	}
	st := newWSChatStream(wsWriter(ctx, c), every)
	if srv != nil {
		// The reply's mentions are linked while it streams (ui/mentions.go).
		st.mentions = srv.mentionIndex(ctx)
	}
	return func(ev agents.StreamEvent) {
		if srv != nil {
			switch ev.Kind {
			case "text":
				srv.markAgentActive(owner, agentName, "responding")
			case "thinking":
				srv.markAgentActive(owner, agentName, "thinking")
			}
		}
		st.emit(ev)
	}, st
}

func wsWriteJSON(ctx context.Context, c *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.Write(ctx, websocket.MessageText, b)
}

// firstNonEmptyLine returns the first line of s that is not blank, trimmed.
func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

// destroyHostRow is destroyAgent's teardown of a host officer instance's row:
// the row, and nothing else — there is no instance to remove (its window is
// its host's, and closing it is the officer runtime's).
func (s *Server) destroyHostRow(ctx context.Context, id int64) error {
	return s.ext.Agents.Delete(ctx, id)
}

// githubAtDispatchReason is the reason the request filed at dispatch carries
// (the owner's card shows it).
func githubAtDispatchReason(repo string) string {
	return "dispatched with " + repo + ": to push its branch and open a draft pull request"
}

// publishesToGitHub is THE predicate for "an agent that publishes its work to
// GitHub": a claude-code agent with a repository, on a deployment with a
// connector store whose GitHub access is not read-only
// (MUSTER_GITHUB_APP_ACCESS=read: the agent reports its branch instead,
// readOnlyCloseOut), and not a worker-pool member (every approval door
// refuses it a GitHub grant, refusePoolWorkerGitHubGrant), the chief or an
// officer instance (each has its own connector rules).
//
// 🔴 ONE PREDICATE, TWO DOORS: it decides both whether the agent's `github`
// request is filed at dispatch (requestGitHubAtDispatch) and whether its MCP
// instructions tell it to push and open a draft (mcpPushNote, and the CI
// clause after mcpToolchainNote) — so no agent is told its request was filed
// when it was not, nor filed one it is never told to use.
func (s *Server) publishesToGitHub(a agents.Agent) bool {
	switch {
	case s.ext.Connectors == nil, agents.ResolveKind(a.Kind) != agents.KindClaudeCode, strings.TrimSpace(a.Repo) == "",
		a.WorkerPool != "", s.githubAppReadOnly(), agents.IsChiefName(a.Name) || labelledChief(a):
		// The chief by its reserved slug OR its label (labelledChief, the
		// comparison chiefAsker shares): read from the row alone, with no
		// agent list to resolve the owner's one chief from.
		return false
	}
	_, _, officer := s.officerOf(a)
	return !officer
}

// requestGitHubAtDispatch files agent a's `github` connector request at its
// create, when publishesToGitHub says so: THE SAME request the agent's own
// connector_request tool, and ccd when a clone fails with no grant, file
// (AgentRequestConnector) — it finds a request or grant already there rather
// than filing a second. Every create door reaches it, because every one goes
// through createAndDispatchAgent (POST /api/agents, agent_dispatch and its
// held-for-approval path, the chief's provision).
//
// 🔴 IT BLOCKS NOTHING. A public repository still clones at once and the
// agent starts reading; only a push waits for the approval. A request that
// cannot be filed is logged and the dispatch goes on: the clone-failure path
// and the agent's own connector_request remain.
func (s *Server) requestGitHubAtDispatch(ctx context.Context, a agents.Agent) {
	if !s.publishesToGitHub(a) {
		return
	}
	v, created, err := s.AgentRequestConnector(ctx, a, officers.GitHubConnector, githubAtDispatchReason(a.Repo))
	if err != nil {
		s.logger.Printf("agents: %s: the github request at dispatch was not filed: %v", a.Name, err)
		return
	}
	s.logger.Printf("agents: %s: github request at dispatch: %s (new: %v)", a.Name, v.Grant, created)
}
