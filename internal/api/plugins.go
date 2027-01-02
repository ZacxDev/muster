package api

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE PLUGIN INTERFACE (internal/plugins): out-of-process connectors that bring
// inbound messages to their owner's chief agent. OFF unless MUSTER_PLUGINS=1
// (Extensions.Plugins nil): then every route below answers 404 — before any
// credential is looked at — and /plugins is not drawn.
//
// TWO DOORS, AND WHICH CREDENTIAL OPENS WHICH IS THE DESIGN:
//
//   - /plugins (the page and its forms): a browser SESSION, and the forms
//     requireOperatorWrite. Minting a plugin token is a person's act; the token
//     is shown once and only its sha256 is stored.
//   - /plugin/v1/*: a PLUGIN token (mpl_…), through requirePluginToken, and
//     nothing else. It acts as its owner (authz.ViaPlugin), so row-level security
//     confines it to that owner's plugin rows. 🔴 THE SHARED HOOK AND SERVICE
//     TOKENS, A PERSONAL TOKEN, A RUNNER TOKEN AND AN AGENT'S TOKEN ARE ALL
//     REFUSED BY SHAPE before any lookup: a plugin is a process on someone
//     else's terms, and nothing but its own narrow credential may speak for it.
//
// 🔴 AND THE CONVERSE: AN mpl_ TOKEN IS REFUSED ON EVERY OTHER ROUTE. admit — the
// one function every authentication wrapper hands a request on through —
// refuses a request carrying a plugin-shaped credential unless the wrapper that
// admitted it is the plugin door (TestAPluginTokenIsRefusedOnEveryOtherRoute).

const (
	pluginsPath      = "/plugins"
	pluginAPIPrefix  = "/plugin/v1"
	pluginSelfPath   = pluginAPIPrefix + "/self"
	pluginsNotServed = "this server does not serve plugins (MUSTER_PLUGINS is off)"
)

// pluginCapAny is the capability of a route every live plugin token opens,
// whatever it carries: GET /plugin/v1/self only. Deliberately not a value
// plugins.capabilities admits (0102's CHECK), so no row can hold it.
const pluginCapAny plugins.Capability = "(any live token)"

// pluginCapFilesTasks is the capability of POST /plugin/v1/tasks: messages OR
// tasks (docs/design/meetings.md decision 11). Like pluginCapAny it is no value
// plugins.capabilities admits; pluginTokenHas is the one place it is read.
const pluginCapFilesTasks plugins.Capability = "(messages or tasks)"

// pluginCapHandoff is the capability of POST /plugin/v1/handoffs/redeem:
// viewer OR app (docs/design/meetings.md, "The hand-off, extended"). A code is
// still redeemable only by the plugin it was minted for, and minted only for a
// plugin holding its target's capability (plugins.HandoffTarget.purpose).
const pluginCapHandoff plugins.Capability = "(viewer or app)"

// pluginCapServer is the capability of a route only a SERVER app's token
// opens (POST /plugin/v1/owners/check): a personal token is 403. Like
// pluginCapAny it is no value plugins.capabilities admits.
const pluginCapServer plugins.Capability = "(a server app)"

// pluginTokenHas is THE ONE PLACE requirePluginToken admits a capability: p
// opens a route that needs need.
func pluginTokenHas(p plugins.Plugin, need plugins.Capability) bool {
	switch need {
	case pluginCapAny:
		return true
	case pluginCapServer:
		return p.IsServer()
	case pluginCapFilesTasks:
		return p.Has(plugins.CapMessages) || p.Has(plugins.CapTasks)
	case pluginCapHandoff:
		return p.Has(plugins.CapViewer) || p.Has(plugins.CapApp)
	}
	return p.Has(need)
}

// PluginCapabilityRefusal is the 403 body when a live plugin token lacks the
// capability its route needs. It names the capability, not the token's own set.
func PluginCapabilityRefusal(c plugins.Capability) string {
	switch c {
	case pluginCapFilesTasks:
		return "this plugin token has neither the \"messages\" nor the \"tasks\" capability this route needs"
	case pluginCapHandoff:
		return "this plugin token has neither the \"viewer\" nor the \"app\" capability this route needs"
	case pluginCapServer:
		return "this route is a server app's; a personal plugin token does not have the capability this route needs"
	}
	return "this plugin token does not have the \"" + string(c) + "\" capability this route needs"
}

// PluginTokenRefusal is the 401 body for every refused credential on the plugin
// door — another kind of token, a malformed one, an unknown or revoked one — so
// a refusal says nothing about which.
const PluginTokenRefusal = "this route takes a plugin token (" + plugins.TokenPrefix + "…), minted at " + pluginsPath

// PluginTokenElsewhere is the 401 body when a plugin token is presented on any
// route that is not the plugin door.
const PluginTokenElsewhere = "a plugin token (" + plugins.TokenPrefix + "…) opens " + pluginAPIPrefix + "/* only"

func (s *Server) registerPluginRoutes(mux Mux) {
	mux.HandleFunc("GET "+pluginsPath, s.requirePluginsOn(s.requireSession(s.handlePluginsPage)))
	mux.HandleFunc("POST "+pluginsPath, s.requirePluginsOn(s.requireOperatorWrite(s.handlePluginCreate)))
	mux.HandleFunc("POST "+pluginsPath+"/{id}/revoke", s.requirePluginsOn(s.requireOperatorWrite(s.handlePluginRevoke)))
	// Checks replies on or off for an existing plugin (draft_checks), with the
	// same token: revoke's gate — a session and a same-origin form, no step-up.
	mux.HandleFunc("POST "+pluginsPath+"/{id}/draft-checks", s.requirePluginsOn(s.requireOperatorWrite(s.handlePluginDraftChecksToggle)))
	// Files tasks on or off (plugin_tasks_capability.go): draft-checks' gate.
	mux.HandleFunc("POST "+pluginsPath+"/{id}/tasks", s.requirePluginsOn(s.requireOperatorWrite(s.handlePluginTasksToggle)))
	// Whether the chief may choose the session for its messages
	// (plugin_chief_judges.go): draft-checks' gate.
	mux.HandleFunc("POST "+pluginsPath+"/{id}/chief-judges", s.requirePluginsOn(s.requireOperatorWrite(s.handlePluginChiefJudges)))
	// Threads and Trusted senders on or off (plugin_threads_capability.go):
	// draft-checks' gate.
	mux.HandleFunc("POST "+pluginsPath+"/{id}/threads", s.requirePluginsOn(s.requireOperatorWrite(s.handlePluginThreadsToggle)))
	mux.HandleFunc("POST "+pluginsPath+"/{id}/trusted-senders", s.requirePluginsOn(s.requireOperatorWrite(s.handlePluginTrustedSendersToggle)))
	// Post metrics on or off (plugin_threads_capability.go): draft-checks' gate.
	mux.HandleFunc("POST "+pluginsPath+"/{id}/post-metrics", s.requirePluginsOn(s.requireOperatorWrite(s.handlePluginPostMetricsToggle)))
	// Binding a plugin to a builtin officer (plugin_outbound.go): the card's
	// form (revoke's gate), and the admin REST door behind the hook tier.
	mux.HandleFunc("POST "+pluginsPath+"/{id}/deliver-to", s.requirePluginsOn(s.requireOperatorWrite(s.handlePluginDeliverToForm)))
	mux.HandleFunc("PUT "+pluginDeliverToAPIPath, s.requirePluginsOn(s.requireArmedHookToken(s.handlePluginDeliverToAPI)))
	// approved content sets (content_sets.go): the owner's API and CLI
	mux.HandleFunc("POST "+contentSetsAPIPath, s.requirePluginsOn(s.requireArmedHookToken(s.handleContentSetCreate)))
	mux.HandleFunc("GET "+contentSetsListAPIPath, s.requirePluginsOn(s.requireHookToken(s.handleContentSetsList)))
	mux.HandleFunc("POST "+contentEntryMediaAPIPath, s.requirePluginsOn(s.requireArmedHookToken(s.handleContentEntryMediaOwner)))
	// the owner's read of their post metrics (plugin_post_metrics.go): GET /api/content-sets' door
	mux.HandleFunc("GET "+postMetricsListAPIPath, s.requirePluginsOn(s.requireHookToken(s.handlePostMetricsList)))
	// auto-approval policies and the agent door (content_policies.go)
	s.registerContentPolicyRoutes(mux)
	// An outbound draft's media, as its owner sees them on the card.
	mux.HandleFunc("GET "+pluginsPath+"/drafts/{id}/media/{n}", s.requirePluginsOn(s.requireSession(s.handleDraftMediaServe)))

	// Reply drafts (plugin_drafts.go): the owner decides; Approve also needs a
	// fresh sign-in, checked in the handler. Reject (and withdrawing an approval,
	// which is a reject) does not.
	mux.HandleFunc("POST "+pluginsPath+"/drafts/{id}/approve", s.requirePluginsOn(s.requireOperatorWrite(s.handleDraftApprove)))
	mux.HandleFunc("POST "+pluginsPath+"/drafts/{id}/reject", s.requirePluginsOn(s.requireOperatorWrite(s.handleDraftReject)))
	// Retrying an outbound draft that failed with nothing sent
	// (plugin_draft_retry.go): no fresh sign-in, it re-sends only what the
	// owner approved.
	mux.HandleFunc("POST "+pluginsPath+"/drafts/{id}/retry", s.requirePluginsOn(s.requireOperatorWrite(s.handleDraftRetry)))
	mux.HandleFunc("POST "+outreachBatchPath+"/{id}/decide", s.requirePluginsOn(s.requireOperatorWrite(s.handleOutreachBatchDecide)))
	// approved content sets (content_sets_ui.go): the owner's decision and stop switches, and the entries' media
	mux.HandleFunc("POST "+contentSetsDecidePath+"/{id}/decide", s.requirePluginsOn(s.requireOperatorWrite(s.handleContentSetDecide)))
	mux.HandleFunc("POST "+contentSetsDecidePath+"/{id}/suspend", s.requirePluginsOn(s.requireOperatorWrite(s.handleContentSetSuspend)))
	mux.HandleFunc("POST "+contentEntriesPath+"/{id}/veto", s.requirePluginsOn(s.requireOperatorWrite(s.handleContentEntryVeto)))
	mux.HandleFunc("POST "+contentTemplatesPath+"/{id}/suspend", s.requirePluginsOn(s.requireOperatorWrite(s.handleContentTemplateSuspend)))
	mux.HandleFunc("POST "+contentTemplatesPath+"/{id}/resume", s.requirePluginsOn(s.requireOperatorWrite(s.handleContentTemplateResume)))
	mux.HandleFunc("GET "+contentEntriesPath+"/{id}/media/{n}", s.requirePluginsOn(s.requireSession(s.handleContentMediaServe)))
	// An entry's detail, which a card on the officer page opens (content_entry_detail.go).
	mux.HandleFunc("GET "+contentEntriesPath+"/{id}", s.requirePluginsOn(s.requireSession(s.handleContentEntryDetail)))

	// Retrying a message the chief never confirmed (plugin_retry.go).
	s.registerPluginRetryRoutes(mux)

	// Viewer hand-off codes (plugin_handoffs.go): the owner's browser mints,
	// the viewer plugin's token redeems. Off until MUSTER_PLUGIN_ORIGINS is set.
	s.registerPluginHandoffRoutes(mux)
	s.registerPluginAppRoutes(mux)

	// Plugin pairing (plugin_pairing.go): the unauthenticated request and the
	// poll, and the owner's decisions on /plugins.
	s.registerPluginPairRoutes(mux)

	// A plugin's chief instructions (plugin_chief_instructions.go): its PUT
	// (chief_extension), and the owner's toggle and approval.
	s.registerPluginChiefInstructionRoutes(mux)

	// A plugin's auto-start (plugin_autostart.go): the owner's card only — a
	// fresh sign-in to turn it on, checked in the handler. 🔴 No /plugin/v1/*
	// route reads or writes it: a plugin cannot opt itself in.
	mux.HandleFunc("POST "+pluginsPath+"/{id}/autostart", s.requirePluginsOn(s.requireOperatorWrite(s.handlePluginAutostart)))

	// 🔴 EVERY /plugin/v1/* ROUTE NAMES THE ONE CAPABILITY ITS TOKEN NEEDS
	// (plugins.capabilities, 0102), and TestEveryPluginRouteNamesOneCapability
	// is its ledger: a route added, dropped or moved to another capability turns
	// it red. CapMessages is every route a token opened before capabilities.
	mux.HandleFunc("GET "+pluginSelfPath, s.requirePluginToken(s.handlePluginSelf, pluginCapAny))
	mux.HandleFunc("POST "+pluginAPIPrefix+"/messages", s.requirePluginToken(s.handlePluginMessage, plugins.CapMessages))
	mux.HandleFunc("POST "+pluginAPIPrefix+"/drafts/claim", s.requirePluginToken(s.handlePluginDraftClaim, plugins.CapMessages))
	mux.HandleFunc("POST "+pluginAPIPrefix+"/drafts/{id}/result", s.requirePluginToken(s.handlePluginDraftResult, plugins.CapMessages))
	mux.HandleFunc("POST "+pluginAPIPrefix+"/drafts/{id}/renew", s.requirePluginToken(s.handlePluginDraftRenew, plugins.CapMessages))
	// An officer's read-backs to its bound plugin (plugin_readbacks.go): the
	// plugin collects and answers its own; nothing here posts.
	mux.HandleFunc("POST "+pluginAPIPrefix+"/readbacks/claim", s.requirePluginToken(s.handlePluginReadbackClaim, plugins.CapMessages))
	mux.HandleFunc("POST "+pluginAPIPrefix+"/readbacks/{id}/answer", s.requirePluginToken(s.handlePluginReadbackAnswer, plugins.CapMessages))
	// Engagement reads of the plugin's sent posts (plugin_post_metrics.go):
	// only a plugin holding post_metrics; nothing here posts.
	mux.HandleFunc("POST "+pluginAPIPrefix+"/post-metrics/claim", s.requirePluginToken(s.handlePluginPostMetricsClaim, plugins.CapPostMetrics))
	mux.HandleFunc("POST "+pluginAPIPrefix+"/post-metrics/{id}/answer", s.requirePluginToken(s.handlePluginPostMetricAnswer, plugins.CapPostMetrics))
	// The plugin's check of a pending draft before its owner may approve it
	// (plugin_drafts.go): only a plugin minted with draft_checks.
	mux.HandleFunc("GET "+pluginAPIPrefix+"/drafts/checks", s.requirePluginToken(s.handlePluginDraftChecks, plugins.CapDraftChecks))
	mux.HandleFunc("POST "+pluginAPIPrefix+"/drafts/{id}/check", s.requirePluginToken(s.handlePluginDraftCheck, plugins.CapDraftChecks))
	// An outbound draft's media, uploaded at its check (plugin_outbound.go).
	mux.HandleFunc("POST "+pluginAPIPrefix+"/drafts/{id}/media", s.requirePluginToken(s.handlePluginDraftMedia, plugins.CapDraftChecks))
	// approved content sets (content_sets.go): the set's own plugin READS an
	// entry's bound media to upload them to its draft; it never binds them
	mux.HandleFunc("GET "+pluginAPIPrefix+"/content-entries/{id}/media/{n}", s.requirePluginToken(s.handlePluginContentMedia, plugins.CapDraftChecks))
	// A task's file as an officer draft's medium (officer_task_media.go).
	mux.HandleFunc("GET "+pluginAPIPrefix+"/drafts/{id}/task-media/{task}/{attachment}", s.requirePluginToken(s.handlePluginTaskMedia, plugins.CapDraftChecks))
	// Deterministic upstream notices → one task per external key (plugin_tasks.go).
	// messages OR tasks: the one route a tasks token opens (but /self).
	mux.HandleFunc("POST "+pluginTasksPath, s.requirePluginToken(s.handlePluginTask, pluginCapFilesTasks))
	// Which of the subjects a SERVER app holds still have a live grant
	// (plugin_server.go): a server app's only, a personal token is 403.
	mux.HandleFunc("POST "+pluginOwnersCheckPath, s.requirePluginOriginsOn(s.requirePluginToken(s.handlePluginOwnersCheck, pluginCapServer)))
	// An app plugin's knock notification and its withdrawal (plugin_notify.go):
	// app only, muster's own text.
	s.registerPluginNotifyRoutes(mux)
	// Plugin task REFERENCES (plugin_task_refs.go): the reconcile listing, and
	// the writes people and agents queued on this plugin's references.
	mux.HandleFunc("GET "+pluginTasksPath, s.requirePluginToken(s.handlePluginTaskList, plugins.CapMessages))
	mux.HandleFunc("POST "+pluginTaskWritesPath+"/claim", s.requirePluginToken(s.handlePluginTaskWritesClaim, plugins.CapMessages))
	mux.HandleFunc("POST "+pluginTaskWritesPath+"/{id}/result", s.requirePluginToken(s.handlePluginTaskWriteResult, plugins.CapMessages))
	// A reply sent directly, stamped with the message it answers
	// (owner_replies.go): its waiting route ends owner_answered. 404 with routing off.
	mux.HandleFunc("POST "+pluginOwnerAnsweredPath, s.requirePluginToken(s.handlePluginOwnerAnswered, plugins.CapMessages))
	// Session routing (session_routes.go): a MIRRORED session's reply_to_chief,
	// with its host's own muster credential acting as the owner (a personal
	// token, or the armed hook token). 404 with routing off. Fail-closed on an
	// unarmed hook tier: it steers what an outside party is sent.
	mux.HandleFunc("POST /api/routes/{id}/reply", s.requireArmedHookToken(s.handleRouteReply))
	// A thread a mirrored session started (thread_routes.go): its PostToolUse
	// hook, with route reply's credential. 404 with routing off.
	mux.HandleFunc("POST "+pluginThreadsPath, s.requireArmedHookToken(s.handlePluginThreadBind))
	// A pull request a session created or a branch it pushed (pr_routes.go): its
	// PostToolUse hook, with route reply's credential. 404 with PR routing off.
	mux.HandleFunc("POST "+prSessionsPath, s.requireArmedHookToken(s.handlePRSessionBind))
	// Which of the caller's sessions created a pull request (pr_routes.go): the
	// read over the same rows, on the same fail-closed door.
	mux.HandleFunc("GET "+prSessionsPath, s.requireArmedHookToken(s.handlePRSessionList))
}

// requirePluginsOn answers 404 for a plugin route on a server with plugins off,
// before any credential is examined — the typed feature_disabled 404
// (writeFeatureDisabled), which names the feature and how to turn it on rather
// than reading as a route this server never had. Whether plugins are on is no
// secret: the Features page lists it.
func (s *Server) requirePluginsOn(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.ext.Plugins == nil {
			s.writeFeatureDisabled(w, r, features.Plugins)
			return
		}
		next(w, r)
	}
}

// requirePluginsOnFor is requirePluginsOn for a page of its own (page, its
// name): with plugins off, its notice is headed by the page and says it needs
// plugins (writeFeatureDisabledFor). The handler is the FIRST argument, as
// every wrapper's is: the route walks follow Args[0].
func (s *Server) requirePluginsOnFor(next http.HandlerFunc, page string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.ext.Plugins == nil {
			s.writeFeatureDisabledFor(w, r, features.Plugins, page)
			return
		}
		next(w, r)
	}
}

// --- the plugin door --------------------------------------------------------

type pluginCtxKey struct{}

// requirePluginToken admits a PLUGIN token and nothing else, acting as its owner
// through authz.ViaPlugin, and only when the token carries capability need
// (pluginCapAny: any live token). See the file header.
//
// The handler is the FIRST argument, as every wrapper's is: the route walks
// (provisioner_seam_test.go's innermostRouteHandler) follow Args[0].
//
// The capability is checked AFTER the token is found and BEFORE the request is
// admitted, so a token without it reaches no handler and no store call but
// the lookup (TestAViewerOnlyTokenIsRefusedOnTheMessagesRoutes).
func (s *Server) requirePluginToken(next http.HandlerFunc, need plugins.Capability) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.ext.Plugins == nil {
			http.NotFound(w, r)
			return
		}
		tok := hookTokenFromRequest(r)
		if !plugins.TokenShapeOK(tok) {
			s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": PluginTokenRefusal})
			return
		}
		p, err := s.pluginFor(r.Context(), tok)
		switch {
		case err == nil:
		case errors.Is(err, plugins.ErrBadToken):
			s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": PluginTokenRefusal})
			return
		default:
			s.logger.Printf("plugins: token lookup failed: %v", err)
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "could not check the plugin token"})
			return
		}
		actFor := r.Header.Values(MusterActForHeader)
		if p.IsServer() {
			s.serveServerPlugin(w, r, next, p, actFor)
			return
		}
		// 🔴 A PERSONAL token never names a person: the header is 400 on EVERY
		// route, so a plugin that mixes the two models fails loudly instead of
		// acting as the token's owner.
		if len(actFor) > 0 {
			s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": ActForOnPersonalRefusal})
			return
		}
		owner, ok := p.PersonalOwner()
		if !ok {
			s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": PluginTokenRefusal})
			return
		}
		// 🔴 A TEAM's token (team sharing 2b.3b) is served teamPluginRoutes'
		// kept routes alone — the hand-off redeem and /self — WHATEVER ITS
		// ROW'S CAPABILITIES SAY: the door, not the row, is the guard.
		if p.OwnerTeam && !teamPluginRoutes[r.Pattern] {
			s.writeJSON(w, http.StatusForbidden, map[string]any{"error": TeamPluginRouteRefusal})
			return
		}
		if !pluginTokenHas(p, need) {
			s.writeJSON(w, http.StatusForbidden, map[string]any{"error": PluginCapabilityRefusal(need)})
			return
		}
		ctx := contextWithPlugin(r.Context(), p)
		s.admit(w, r.WithContext(ctx), next, s.principalFor(r.Context(), owner, authz.ViaPlugin))
	}
}

// pluginFor resolves a plugin token to its record.
//
// 🔴 IT RUNS UNDER authz.System FOR THE REASON runnerTokenFor DOES: it is how the
// request's owner is LEARNED, and plugins is under FORCE row-level security. The
// System context is used for this one store call and never handed on; the
// handler gets the request's context with a principal built from the row's
// owner_id. System-ledger entry.
func (s *Server) pluginFor(ctx context.Context, tok string) (plugins.Plugin, error) {
	return s.ext.Plugins.Authenticate(authz.System(ctx), tok)
}

func pluginFromContext(ctx context.Context) plugins.Plugin {
	p, _ := ctx.Value(pluginCtxKey{}).(plugins.Plugin)
	return p
}

// refusePluginTokenElsewhere is admit's half of "mpl_ opens /plugin/v1/* only":
// true (and the request answered) when a request admitted by any door but the
// plugin door carries a plugin-shaped credential. The plugin door is a
// personal plugin's (ViaPlugin) OR a server app's acting for a person
// (ViaServerPlugin): authz.IsPluginVia, so an act-for request is not refused.
func (s *Server) refusePluginTokenElsewhere(w http.ResponseWriter, r *http.Request, via authz.Via) bool {
	if authz.IsPluginVia(via) || !plugins.LooksLikeToken(hookTokenFromRequest(r)) {
		return false
	}
	s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": PluginTokenElsewhere})
	return true
}

// teamPluginRoutes is EVERY /plugin/v1 route a TEAM's plugin token is served
// (team sharing 2b.3b): true, kept; false, refused at the door. The pairing
// routes take no token and are not here. TestATeamPluginTokenIsServedOnlyRedeemAndSelf
// pins this table to routes.golden, failing when it grows or shrinks.
var teamPluginRoutes = map[string]bool{
	"POST /plugin/v1/handoffs/redeem": true,
	"GET /plugin/v1/self":             true,
	// A team's session is never shared (session_share.go), so a team's
	// gateway token has no share to check.
	"POST /plugin/v1/shares/check": false,
	// A team's preview has no chat (preview_chat.go): its chat tokens would
	// act as the team.
	"POST /plugin/v1/preview-chat/tokens":                       false,
	"POST /plugin/v1/preview-chat/close":                        false,
	"PUT /plugin/v1/chief/instructions":                         false,
	"GET /plugin/v1/drafts/checks":                              false,
	"GET /plugin/v1/tasks":                                      false,
	"POST /plugin/v1/drafts/claim":                              false,
	"POST /plugin/v1/drafts/{id}/check":                         false,
	"POST /plugin/v1/drafts/{id}/media":                         false,
	"GET /plugin/v1/content-entries/{id}/media/{n}":             false,
	"GET /plugin/v1/drafts/{id}/task-media/{task}/{attachment}": false,
	"POST /plugin/v1/drafts/{id}/renew":                         false,
	"POST /plugin/v1/drafts/{id}/result":                        false,
	"POST /plugin/v1/readbacks/claim":                           false,
	"POST /plugin/v1/readbacks/{id}/answer":                     false,
	"POST /plugin/v1/post-metrics/claim":                        false,
	"POST /plugin/v1/post-metrics/{id}/answer":                  false,
	"POST /plugin/v1/messages":                                  false,
	"POST /plugin/v1/messages/{id}/owner-answered":              false,
	"POST /plugin/v1/task-writes/claim":                         false,
	"POST /plugin/v1/task-writes/{id}/result":                   false,
	"POST /plugin/v1/tasks":                                     false,
	"POST /plugin/v1/notify":                                    false,
	"DELETE /plugin/v1/notify/{ref}":                            false,
	"POST /plugin/v1/owners/check":                              false,
}

// TeamPluginRouteRefusal answers a team plugin token anywhere but the
// hand-off redeem and /self.
const TeamPluginRouteRefusal = "this is a team's viewer plugin token: it redeems preview hand-offs and reads /self, and nothing else"

// pluginSelf is GET /plugin/v1/self's answer: who the presented token is.
// OwnerKind is "person" or "team" (team sharing 2b.3b; a team's OwnerLogin
// is its name): a preview gateway names a team owner as team:<id>
// (internal/previewgw ResolveOwner).
type pluginSelf struct {
	PluginID     int64                `json:"plugin_id"`
	PluginName   string               `json:"plugin_name"`
	OwnerID      int64                `json:"owner_id"`
	OwnerLogin   string               `json:"owner_login"`
	OwnerKind    string               `json:"owner_kind"`
	Capabilities []plugins.Capability `json:"capabilities"`
	DeliverTo    *string              `json:"deliver_to"`
}

// handlePluginSelf is GET /plugin/v1/self: the presented token's plugin id and
// name, its owner (id, and the login a person names them by) and its
// capabilities. Any live token may ask; a revoked token or a disabled owner is
// the door's 401, which is how a plugin learns either within one call.
func (s *Server) handlePluginSelf(w http.ResponseWriter, r *http.Request) {
	p := pluginFromContext(r.Context())
	if p.IsServer() {
		// A server app's: no person, no count of people, no list.
		s.writeJSON(w, http.StatusOK, serverPluginSelf{PluginID: p.ID, PluginName: p.Name, Scope: plugins.ScopeServer,
			OwnerKind: plugins.ScopeServer, Capabilities: p.Capabilities, ActForHours: int(plugins.ServerActFor / time.Hour)})
		return
	}
	owner, _ := p.PersonalOwner()
	self := pluginSelf{PluginID: p.ID, PluginName: p.Name, OwnerID: owner,
		OwnerLogin: p.OwnerLogin, OwnerKind: "person", Capabilities: p.Capabilities, DeliverTo: p.DeliverTo}
	if p.OwnerTeam {
		self.OwnerKind = "team"
	}
	s.writeJSON(w, http.StatusOK, self)
}

// handlePluginMessage is POST /plugin/v1/messages: store one inbound message
// (202 {id, status:"queued"}), or answer a repeat of its external_id with the
// stored row (200 {id, status}). A NEW message is then routed to the session
// that started its thread (routeByThread) or, as any other, handed to the
// owner's chief in the background; the response does not wait for the turn.
func (s *Server) handlePluginMessage(w http.ResponseWriter, r *http.Request) {
	var in plugins.MessageIn
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, plugins.MaxRequestBytes))
	if err := dec.Decode(&in); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": "the body is {\"external_id\",\"sender\",\"subject\",\"body\",\"received_at\" (RFC 3339),\"no_reply\"}"})
		return
	}
	p := pluginFromContext(r.Context())
	m, created, err := s.storePluginMessage(r.Context(), p.ID, in)
	if created {
		defer s.pluginPlacing.Delete(m.ID)
	}
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrInvalid):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": ")})
		return
	case errors.Is(err, plugins.ErrRateLimited), errors.Is(err, plugins.ErrQueueFull):
		w.Header().Set("Retry-After", "60")
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": strings.TrimPrefix(err.Error(), "plugins: ")})
		return
	case errors.Is(err, plugins.ErrNotFound):
		// Revoked between the token check and the insert.
		s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": PluginTokenRefusal})
		return
	case errors.Is(err, plugins.ErrOfficerUnavailable):
		// A bound plugin whose officer is gone: nothing was stored.
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "the officer this plugin delivers to is not defined for its owner " +
			"(or the built-in officer store is off): nothing was stored; send it again once the officer is back"})
		return
	default:
		s.logger.Printf("plugins: plugin %d submit: %v", p.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the message could not be stored"})
		return
	}
	if m.RoutedTo != nil && *m.RoutedTo == plugins.RoutedToOfficer {
		// A bound plugin's message (plugin_outbound.go): an item in its
		// officer's queue, made in the transaction that stored it — or, for
		// an engagement, the person and the event recorded, on an item when
		// one was due (item_id null otherwise: officer_contacts.go). Never
		// the chief's.
		code := http.StatusOK
		if created {
			code = http.StatusAccepted
		}
		s.writeJSON(w, code, map[string]any{"id": m.ID, "status": string(m.Status), "item_id": m.OfficerItemID})
		return
	}
	if !created {
		s.writeJSON(w, http.StatusOK, map[string]any{"id": m.ID, "status": string(m.Status)})
		return
	}
	s.dispatchPluginMessage(r, p, m)
	s.writeJSON(w, http.StatusAccepted, map[string]any{"id": m.ID, "status": string(m.Status)})
}

// storePluginMessage is Submit, a message it created marked as being placed
// (pluginPlacing) before any retry can list it. The caller unmarks it.
//
// 🔴 WHY. A new message is `queued` while dispatchPluginMessage decides who
// takes it, which can wait on GitHub (settleClosedPRReview), and every plugin
// draft claim retries the owner's queued messages meanwhile. That retry gave
// the message to the chief, and muster's own route to the session that wrote
// the pull request was then refused as "not a plugin message delivered to
// you": the chief was told the open session could not be reached, and asked
// the owner to resume it (measured: every such refusal in a week).
func (s *Server) storePluginMessage(ctx context.Context, pluginID int64, in plugins.MessageIn) (plugins.Message, bool, error) {
	s.pluginPlacingMu.RLock()
	defer s.pluginPlacingMu.RUnlock()
	m, created, err := s.ext.Plugins.Submit(ctx, pluginID, in)
	if err == nil && created {
		s.pluginPlacing.Store(m.ID, true)
	}
	return m, created && err == nil, err
}

// retryablePluginMessages is owner's queued messages to retry: QueuedForOwner
// less those being placed now (pluginPlacing).
func (s *Server) retryablePluginMessages(ctx context.Context, owner int64) ([]plugins.Message, error) {
	s.pluginPlacingMu.Lock()
	defer s.pluginPlacingMu.Unlock()
	msgs, err := s.ext.Plugins.QueuedForOwner(ctx, owner, pluginRetryBatch)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(msgs, func(m plugins.Message) bool {
		_, placing := s.pluginPlacing.Load(m.ID)
		return placing
	}), nil
}

// dispatchPluginMessage hands a NEW message m on: answered by muster itself
// when it is a fleet-report request from a listed, verified sender
// (answerFleetReport), else to the session that started its thread
// (routeByThread), else — a review of a pull request already merged or
// closed — settled by muster (settleClosedPRReview), else to the session that
// authored the pull request it reviews (routeByPR), else — when that session's window is gone
// and the gate allows it — to that session RESUMED (startMailResume, which
// falls back to the chief itself), else to the session whose conversation it
// certainly continues (routeByConversation), else by the first approved routing rule
// that matches it (applyRoutingRules: routing_rules.go says why it comes
// last), or else to the owner's chief. A route is
// made detached from the request, as the chief's delivery is: a client that
// hangs up once the route has taken the message must not cut off its
// injection or its record in the chief's conversation, or the message is the
// chief's while the chief never sees it.
//
// Who handled it is recorded for the usage page (chief_usage.go): the path's
// name, the rule, or the chief — with the rule that matched and could not act.
func (s *Server) dispatchPluginMessage(r *http.Request, p plugins.Plugin, m plugins.Message) {
	ctx := context.WithoutCancel(r.Context())
	s.pluginPlacing.Store(m.ID, true)
	defer s.pluginPlacing.Delete(m.ID)
	for _, path := range []struct {
		handler string
		take    func(context.Context, plugins.Plugin, plugins.Message) bool
	}{
		{chiefusage.HandlerFleetReport, s.answerFleetReport},
		{chiefusage.HandlerThread, s.routeByThread},
		{chiefusage.HandlerClosedPR, s.settleClosedPRReview},
		{chiefusage.HandlerPRRoute, s.routeByPR},
		{chiefusage.HandlerMailResume, s.startMailResume},
		{chiefusage.HandlerConversation, s.routeByConversation},
	} {
		if path.take(ctx, p, m) {
			s.recordHandling(ctx, p, m, path.handler, 0, 0)
			return
		}
	}
	handled, rule, fallback := s.applyRoutingRules(ctx, p, m)
	if handled {
		s.recordHandling(ctx, p, m, chiefusage.HandlerRule, rule, 0)
		return
	}
	s.recordHandling(ctx, p, m, chiefusage.HandlerChief, 0, fallback)
	s.deliverPluginMessage(r, p, m)
}

// deliverPluginMessage starts the delivery of a just-stored message to the
// owner's chief, detached from the request (the turn can take minutes) but
// keeping its principal, and ended by EndStreams on shutdown so a cut-off turn
// is recorded (unconfirmed) rather than lost. WaitForPluginDeliveries waits for it.
//
// ⚠ NO DELIVERER (no agent gateway wired) LEAVES THE MESSAGE QUEUED. That is the
// honest state — nothing was handed to anyone — and the retry seam (a later
// caller passing a queued id to plugins.Deliverer.Deliver) picks it up once a
// gateway exists.
func (s *Server) deliverPluginMessage(r *http.Request, p plugins.Plugin, m plugins.Message) {
	s.deliverPluginMessageCtx(context.WithoutCancel(r.Context()), p, m)
}

// deliverPluginMessageCtx is deliverPluginMessage from a context that already
// carries the request's principal and no cancellation (a mail resume's
// fallback, which runs after the request has ended).
func (s *Server) deliverPluginMessageCtx(parent context.Context, p plugins.Plugin, m plugins.Message) {
	if s.pluginDeliverer == nil {
		return
	}
	ctx, cancel := s.streamContext(parent)
	s.pluginInFlight.Add(1)
	safeGoDone(s.logger, "plugin delivery", &s.pluginInFlight, func() {
		defer cancel()
		// The chief a turn is delivered to: a chief on a host too (turnChief).
		chief, err := s.turnChief(ctx)
		if err != nil && !errors.Is(err, ErrNoChief) {
			s.logger.Printf("plugins: plugin %d message %d: resolve the chief: %v", p.ID, m.ID, err)
		}
		s.pluginDeliverer.Deliver(ctx, p.ID, m.ID, chief)
		s.taskTurnEnded(ctx, m.ID)
	})
}

// WaitForPluginDeliveries blocks until every in-flight plugin delivery has
// recorded its outcome. Call during graceful shutdown, after EndStreams.
func (s *Server) WaitForPluginDeliveries() { s.pluginInFlight.Wait() }

// --- the page (session) -------------------------------------------------------

func (s *Server) handlePluginsPage(w http.ResponseWriter, r *http.Request) {
	s.renderPluginsPage(w, r, http.StatusOK, "", "")
}

func (s *Server) handlePluginCreate(w http.ResponseWriter, r *http.Request) {
	in, problem := s.pluginCreateInput(r)
	if problem != "" {
		s.renderPluginsPage(w, r, http.StatusBadRequest, "", problem)
		return
	}
	tok, _, err := s.ext.Plugins.CreatePlugin(r.Context(), in)
	switch {
	case errors.Is(err, plugins.ErrInvalid):
		s.renderPluginsPage(w, r, http.StatusBadRequest, "", strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": "))
	case errors.Is(err, plugins.ErrOfficerUnavailable):
		s.renderPluginsPage(w, r, http.StatusBadRequest, "", "That officer is not defined in the built-in store for you (muster officer def put), or the built-in store is off.")
	case err != nil:
		s.logger.Printf("plugins: create: %v", err)
		s.renderPluginsPage(w, r, http.StatusInternalServerError, "", "The plugin could not be created.")
	default:
		// 200, NOT a redirect: the token is shown in THIS response only.
		s.renderPluginsPage(w, r, http.StatusOK, tok, "")
	}
}

func (s *Server) handlePluginRevoke(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	found := false
	// The principal's OWN plugin only — the store's one owner filter: a
	// team's is revoked on /teams/<id>/plugins, as the team, audited.
	if err == nil && id > 0 {
		found, err = s.ext.Plugins.Revoke(r.Context(), id)
		if err != nil {
			s.logger.Printf("plugins: revoke %d: %v", id, err)
			s.renderPluginsPage(w, r, http.StatusInternalServerError, "", "The plugin could not be revoked.")
			return
		}
	}
	if !found {
		s.renderPluginsPage(w, r, http.StatusNotFound, "", "No such plugin.")
		return
	}
	http.Redirect(w, r, pluginsPath, http.StatusSeeOther)
}

// handlePluginDraftChecksToggle is POST /plugins/{id}/draft-checks {on: "1"
// turns it on, anything else off}: the owner turns Checks replies (plugins.CapDraftChecks) on or off
// for one of their LIVE plugins, keeping its token and its row
// (plugins.PGStore.SetDraftChecks). Gated as revoke is: a signed-in session
// and a same-origin form (requireOperatorWrite), no fresh sign-in — it widens
// nothing an outside party is sent; the owner still approves every reply.
// Another owner's plugin, a revoked one or none is 404, as revoke's. Turning
// it off asks the owner about each draft that was awaiting a check (now an
// ordinary pending draft), with the usual push.
func (s *Server) handlePluginDraftChecksToggle(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	on := r.PostFormValue("on")
	if err != nil || id <= 0 {
		s.renderPluginsPage(w, r, http.StatusNotFound, "", "No such plugin.")
		return
	}
	p, changed, lapsed, err := s.ext.Plugins.SetDraftChecks(r.Context(), id, on == "1")
	switch {
	case err == nil:
	case errors.Is(err, plugins.ErrNotFound):
		s.renderPluginsPage(w, r, http.StatusNotFound, "", "No such plugin.")
		return
	case errors.Is(err, plugins.ErrInvalid):
		s.renderPluginsPage(w, r, http.StatusBadRequest, "", strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": "))
		return
	default:
		s.logger.Printf("plugins: draft_checks %s for plugin %d: %v", on, id, err)
		s.renderPluginsPage(w, r, http.StatusInternalServerError, "", "Checks replies could not be changed.")
		return
	}
	if changed {
		s.logger.Printf("plugins: plugin %d: draft_checks turned %v by its owner; %d awaiting reply draft(s) lapsed (any outbound draft awaiting its check was refused)", id, on == "1", len(lapsed))
	}
	for _, d := range lapsed {
		m, merr := s.ext.Plugins.Message(r.Context(), d.MessageID)
		if merr != nil {
			m = plugins.Message{}
		}
		s.notifyDraftAwaitingNoting(r.Context(), messagesOwner(p), d, m, DraftChecksOffNote)
		s.draftFiled(messagesOwner(p), d)
	}
	http.Redirect(w, r, pluginsPath, http.StatusSeeOther)
}

// DraftChecksOffNote follows a draft push's body when its plugin's Checks
// replies was turned off while the draft awaited the check.
const DraftChecksOffNote = " · the plugin no longer checks replies"

// pluginDraftChecksToggleHTML is a live messages plugin's Checks replies
// control on its /plugins card: one form posting the other state.
func pluginDraftChecksToggleHTML(p plugins.Plugin) string {
	if !p.Has(plugins.CapMessages) {
		return ""
	}
	on, label := "1", "Turn on Checks replies"
	if p.Has(plugins.CapDraftChecks) {
		on, label = "0", "Turn off Checks replies"
	}
	return `<form method="POST" action="` + pluginsPath + `/` + strconv.FormatInt(p.ID, 10) + `/draft-checks" data-plugin-draft-checks>
<input type="hidden" name="on" value="` + on + `"><button type="submit" class="` + flowsQuietButton + `">` + label + `</button></form>`
}

// renderPluginsPage writes /plugins. minted, when set, is a plugin token just
// created — the only time it is ever rendered.
func (s *Server) renderPluginsPage(w http.ResponseWriter, r *http.Request, code int, minted, problem string) {
	list, err := s.ext.Plugins.List(r.Context())
	if err != nil {
		s.logger.Printf("plugins: page list: %v", err)
		problem = "The plugin list could not be read."
	}
	// The principal's OWN plugins (the store's one owner filter): a team's
	// are on /teams/<id>/plugins.
	queued, err := s.ext.Plugins.QueuedCounts(r.Context())
	if err != nil {
		s.logger.Printf("plugins: page queued counts: %v", err)
		problem = "The plugin list could not be read."
	}
	retryable, err := s.ext.Plugins.Retryable(r.Context(), pluginRetryShown)
	if err != nil {
		s.logger.Printf("plugins: page retryable: %v", err)
		problem = "The unconfirmed messages could not be read."
	}
	esc := html.EscapeString
	var b strings.Builder
	// Two CARDS in the card grid (ui.NavCardGridClass): making a plugin, and
	// the plugins there are — side by side on a wide screen.
	b.WriteString(`<div class="` + ui.NavCardGridClass + `" data-testid="plugins-page"><section class="` + flowsSectionClass + `">
<h1 class="text-balance text-base font-semibold text-fg">Plugins</h1>
<div class="flex items-center gap-1"><p class="text-sm text-fg2">` + PluginsLead + `</p>` +
		ui.InfoSheetHTML(ui.InfoSheet{ID: "plugins-how", Label: "How plugins work", Heading: "How plugins work", Lead: PluginsHow, Inline: true}) + `</div>
`)
	b.WriteString(problemNode(problem))
	if minted != "" {
		// 🔴 THE TOKEN IS TEXT, NOT A FORM FIELD (officers redesign O-B): a
		// field's value is not the page's text, so a reader of the page — a
		// person copying by hand, a script reading it — lost it, and it is
		// shown this once. Selectable text, with a Copy button beside it.
		b.WriteString(`<div class="flex flex-col gap-2 rounded-md bg-bg px-3 py-3 ring-1 ring-inset ring-edge" data-testid="minted-plugin-token">
<p class="text-sm font-semibold text-fg">Copy it now — it will not be shown again. It can only post this plugin's messages.</p>
<div class="flex flex-wrap items-center gap-2">
<code id="minted-plugin-token" class="` + ui.MintedTokenClass + `">` + esc(minted) + `</code>
<button type="button" class="` + flowsQuietButton + `" data-copy-plugin-token>Copy</button>
</div>
</div>
<script>
(function () {
  var b = document.querySelector('[data-copy-plugin-token]');
  var t = document.getElementById('minted-plugin-token');
  if (!b || !t || !navigator.clipboard) { if (b) b.hidden = true; return; }
  b.addEventListener('click', function () {
    navigator.clipboard.writeText(t.textContent).then(function () { b.textContent = 'Copied'; });
  });
})();
</script>
`)
	}
	b.WriteString(`<form method="POST" action="` + pluginsPath + `" class="flex flex-col gap-2" data-testid="plugin-create">
<label for="plugin-name" class="text-sm font-medium text-fg">Name <span class="text-xs text-fg2">lowercase letters, numbers and dashes</span></label>
<input id="plugin-name" name="name" maxlength="40" placeholder="example-inbox" class="` + flowsInputClass + `">
<label for="plugin-label" class="text-sm font-medium text-fg">Label <span class="text-xs text-fg2">what your chief's conversation for it is called</span></label>
<input id="plugin-label" name="label" maxlength="` + strconv.Itoa(plugins.MaxLabelRunes) + `" placeholder="Example inbox" class="` + flowsInputClass + `">
<label for="plugin-scope" class="text-sm font-medium text-fg">Notes topic (optional) <span class="text-xs text-fg2">where your chief keeps notes from these messages (empty: the name)</span></label>
<input id="plugin-scope" name="data_scope" maxlength="64" placeholder="the name" class="` + flowsInputClass + `">
` + pluginViewerFieldsHTML(s.ext.PluginOrigins) + pluginDraftChecksFieldHTML + s.pluginChiefExtensionFieldHTML() + pluginTasksField + pluginThreadsField + s.pluginDeliverToFieldHTML(r) + `<button type="submit" class="` + flowsButtonClass + `">Create plugin token</button>
</form></section>
<section class="` + flowsSectionClass + `"><h2 class="text-sm font-semibold text-fg">Your plugins</h2>
<ul class="flex flex-col gap-2" data-testid="plugins">
`)
	if len(list) == 0 {
		b.WriteString(`<li class="text-sm text-fg2">No plugins yet.</li>`)
	}
	chiefGated, autostartGated := false, false
	now := time.Now()
	for _, p := range list {
		// Days in words (ui.PlainWhenHTML), never a UTC timestamp (F065).
		seen := "never seen"
		if p.LastSeenAt != nil {
			seen = ui.PlainWhenHTML("last seen ", *p.LastSeenAt, now)
		}
		id := strconv.FormatInt(p.ID, 10)
		b.WriteString(`<li class="` + flowsCardClass + `" data-plugin-id="` + id + `">
<span class="break-all text-sm font-semibold text-fg">` + esc(p.Label) + ` <span class="font-mono text-xs text-fg2">` + esc(p.Name) + `</span></span>
<span class="text-xs text-fg2">Notes topic: ` + esc(p.DataScope) + ` · ` + ui.PlainWhenHTML("added ", p.CreatedAt, now) + `</span>
<div class="flex items-center gap-1"><span class="text-xs text-fg2" data-plugin-capabilities>` + esc(pluginCapabilitiesWords(p)) + `</span>` +
			ui.InfoSheetHTML(ui.InfoSheet{ID: "plugin-" + id + "-caps", Label: "What " + p.Label + " may do, exactly", Heading: "What it may do",
				Lead: "Its key's permissions, as muster records them:", Code: pluginCapabilitiesText(p), Inline: true}) + `</div>
<span class="text-xs text-fg2"><span data-plugin-seen>` + seen + `</span> · <span data-plugin-queued="` + strconv.Itoa(queued[p.ID]) + `">` +
			queuedText(queued[p.ID]) + `</span></span>
`)
		if p.RevokedAt != nil {
			b.WriteString(`<span class="text-xs font-semibold text-fg2">revoked</span>`)
		} else {
			b.WriteString(pluginDraftChecksToggleHTML(p))
			b.WriteString(s.pluginTasksToggleHTML(p))
			b.WriteString(s.pluginThreadsToggleHTML(p))
			b.WriteString(s.pluginChiefJudgesHTML(r, p))
			if s.chiefInstructions() != nil {
				b.WriteString(pluginChiefExtensionToggleHTML(p))
				sec, gated := s.pluginChiefInstructionsHTML(r, p)
				b.WriteString(sec)
				chiefGated = chiefGated || gated
			}
			b.WriteString(s.pluginDeliverToFormHTML(r, p))
			auto, gated := s.pluginAutostartHTML(r, p)
			b.WriteString(auto)
			autostartGated = autostartGated || gated
			b.WriteString(`<form method="POST" action="` + pluginsPath + `/` + id + `/revoke">
<button type="submit" class="` + flowsQuietButton + `">Revoke</button></form>`)
		}
		b.WriteString("</li>\n")
	}
	b.WriteString("</ul>\n")
	pairs := s.pairSectionHTML(r)
	b.WriteString(pairs)
	// A pairing request's Approve (decidePairForm) and a plugin's chief
	// instructions Approve (handleChiefInstructionsApprove) are step-up gated,
	// their forms marked data-step-up-form: the ONE dialog they ask with,
	// saying each gate the page draws.
	// An auto-start's Turn on (handlePluginAutostart) is a third.
	var whys []string
	if pairs != "" {
		whys = append(whys, PairStepUpWhy())
	}
	if chiefGated {
		whys = append(whys, ChiefInstructionsStepUpWhy())
	}
	if autostartGated {
		whys = append(whys, AutostartStepUpWhy())
	}
	if len(whys) > 0 {
		b.WriteString(s.stepUpFormsHTML(r, strings.Join(whys, " ")))
	}
	b.WriteString(retryableSectionHTML(retryable, s.retryHasNoChief(r.Context(), retryable)))
	// Reply drafts moved to the Asks page (asks_drafts.go). A link to one of
	// them as it was (/plugins#draft-<id>, on a phone's older notification)
	// follows it there — REMOVABLE one DraftTTL (7 days) after the deploy
	// that moved the drafts: no draft notification older than that can still
	// be pending. The fragment never reached this server, so only the
	// page can.
	b.WriteString(`<p class="text-sm text-fg2" data-testid="plugins-rules-usage">Messages your chief would place the same way every time can skip it: <a href="` +
		routingRulesPath + `" class="text-accent underline">Routing rules</a>. What your chief costs: <a href="` + usagePath + `" class="text-accent underline">Usage</a>.</p>
`)
	b.WriteString(`<p class="text-sm text-fg2" data-testid="plugins-drafts-moved">Reply drafts are decided on the <a href="` + attentionPath +
		`" class="text-accent underline">Asks page</a>, among what waits on you.</p>
<a href="/" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Back to muster</a>
</section></div>
<script>
(function () {
  // ?draft= names it, so a draft decided since lands on History's Drafts
  // (renderAsksPage), a pending one on the feed.
  if (/^#draft-[0-9]+$/.test(window.location.hash)) window.location.replace('` + attentionPath + `?` + asksTabParam + `=` + asksTabDrafts + `&` + asksDraftParam + `=' + window.location.hash.slice(7) + window.location.hash);
})();
</script>`)
	s.writeNavDocument(w, r, code, "Plugins", "", true, b.String())
}

// queuedText is a plugin's undelivered-message count in words.
func queuedText(n int) string {
	switch n {
	case 0:
		return "nothing waiting for your chief"
	case 1:
		return "1 message waiting for your chief"
	}
	return strconv.Itoa(n) + " messages waiting for your chief"
}

// pluginCreateInput reads the create form. With no `capability` field (the
// form while MUSTER_PLUGIN_ORIGINS is unset, and any older client) the token
// gets messages alone, as every token did before capabilities. `viewer` and
// `app` are accepted only while MUSTER_PLUGIN_ORIGINS is set, with an origin
// from it and an entry URL under that origin (plugins.ValidViewerLink); `app`
// also takes the tab label and icon (the store validates them, and reads them
// only for an `app` token). The set is fixed at mint, but for draft_checks
// (handlePluginDraftChecksToggle), chief_extension, tasks
// (handlePluginTasksToggle), threads and trusted_senders
// (handlePluginThreadsToggle).
func (s *Server) pluginCreateInput(r *http.Request) (plugins.NewPlugin, string) {
	in := plugins.NewPlugin{Name: strings.TrimSpace(r.PostFormValue("name")), Label: r.PostFormValue("label"),
		DataScope: strings.TrimSpace(r.PostFormValue("data_scope")), DeliverTo: strings.TrimSpace(r.PostFormValue("deliver_to"))}
	// An empty data scope is the plugin's name (docs/plugins.md, as pairing
	// does: plugins.pairing).
	if in.DataScope == "" {
		in.DataScope = in.Name
	}
	for _, c := range r.PostForm["capability"] {
		in.Capabilities = append(in.Capabilities, plugins.Capability(c))
	}
	// Files tasks (pluginTasksField): ticked with no capability chosen, it
	// takes the place of the messages default — a token that files tasks only.
	tasks := r.PostFormValue("tasks") == "1"
	if len(in.Capabilities) == 0 && !tasks {
		in.Capabilities = []plugins.Capability{plugins.CapMessages}
	}
	if tasks && !slices.Contains(in.Capabilities, plugins.CapTasks) {
		in.Capabilities = append(in.Capabilities, plugins.CapTasks)
	}
	// draft_checks is its own checkbox, drawn whatever MUSTER_PLUGIN_ORIGINS
	// says (pluginDraftChecksFieldHTML): a messages plugin that checks each
	// reply draft before its owner may approve it.
	if r.PostFormValue("draft_checks") == "1" && !slices.Contains(in.Capabilities, plugins.CapDraftChecks) {
		in.Capabilities = append(in.Capabilities, plugins.CapDraftChecks)
	}
	// chief_extension likewise (pluginChiefExtensionFieldHTML): the plugin
	// may propose one section of instructions for the owner's chief.
	if r.PostFormValue("chief_extension") == "1" && !slices.Contains(in.Capabilities, plugins.CapChiefExtension) {
		in.Capabilities = append(in.Capabilities, plugins.CapChiefExtension)
	}
	// threads and its property trusted_senders likewise (pluginThreadsField).
	for field, c := range map[string]plugins.Capability{"threads": plugins.CapThreads, "trusted_senders": plugins.CapTrustedSenders} {
		if r.PostFormValue(field) == "1" && !slices.Contains(in.Capabilities, c) {
			in.Capabilities = append(in.Capabilities, c)
		}
	}
	app := slices.Contains(in.Capabilities, plugins.CapApp)
	if !slices.Contains(in.Capabilities, plugins.CapViewer) && !app {
		return in, ""
	}
	if len(s.ext.PluginOrigins) == 0 {
		if !slices.Contains(in.Capabilities, plugins.CapViewer) {
			return in, "This server does not offer app plugins (MUSTER_PLUGIN_ORIGINS is unset)."
		}
		return in, "This server does not offer viewer plugins (MUSTER_PLUGIN_ORIGINS is unset)."
	}
	if app {
		in.AppLabel, in.AppIcon = strings.TrimSpace(r.PostFormValue("app_label")), r.PostFormValue("app_icon")
	}
	origin, err := plugins.ValidViewerLink(s.ext.PluginOrigins, r.PostFormValue("origin"), r.PostFormValue("entry_url"))
	if err != nil {
		return in, strings.TrimPrefix(err.Error(), plugins.ErrInvalid.Error()+": ")
	}
	in.Origin, in.EntryURL = origin, strings.TrimSpace(r.PostFormValue("entry_url"))
	return in, ""
}

// pluginViewerFieldsHTML is the create form's capability choice: drawn only
// while MUSTER_PLUGIN_ORIGINS is set, with the origin select offering exactly
// its patterns. Unset, the form is unchanged and mints messages tokens.
func pluginViewerFieldsHTML(origins []plugins.OriginPattern) string {
	if len(origins) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<fieldset class="flex flex-col gap-2" data-testid="plugin-capabilities">
<legend class="text-sm font-medium text-fg">What it may do <span class="text-xs text-fg2">fixed once created</span></legend>
<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg"><input type="checkbox" name="capability" value="messages" checked> Messages: bring messages to your chief</label>
<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg"><input type="checkbox" name="capability" value="viewer"> Viewer: a Preview button on your session views that opens it as you</label>
<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg"><input type="checkbox" name="capability" value="app" data-testid="plugin-app"> App tab: a tab in your sidebar that opens the plugin's page</label>
<label for="plugin-origin" class="text-sm font-medium text-fg">Origin <span class="text-xs text-fg2">for Viewer or App tab</span></label>
<select id="plugin-origin" name="origin" class="` + flowsInputClass + `">`)
	for _, o := range origins {
		b.WriteString(`<option value="` + html.EscapeString(o.String()) + `">` + html.EscapeString(o.String()) + `</option>`)
	}
	b.WriteString(`</select>
<label for="plugin-entry" class="text-sm font-medium text-fg">Entry URL <span class="text-xs text-fg2">under the origin; where a hand-off is sent</span></label>
<input id="plugin-entry" name="entry_url" maxlength="2048" inputmode="url" class="` + flowsInputClass + `">
<label for="plugin-app-label" class="text-sm font-medium text-fg">Tab label <span class="text-xs text-fg2">App tab only; letters, digits, spaces and - . &amp; '</span></label>
<input id="plugin-app-label" name="app_label" maxlength="` + strconv.Itoa(plugins.MaxAppLabelRunes) + `" class="` + flowsInputClass + `">
<fieldset class="flex flex-col gap-1" data-testid="plugin-app-icons">
<legend class="text-sm font-medium text-fg">Tab icon <span class="text-xs text-fg2">App tab only</span></legend>
<div class="flex flex-wrap gap-1">`)
	for _, i := range plugins.AppIcons {
		b.WriteString(`<label class="flex min-h-[44px] min-w-[44px] items-center justify-center gap-1 rounded-md px-2 text-base ring-1 ring-inset ring-edge" title="` +
			html.EscapeString(i.Name) + `"><input type="radio" name="app_icon" value="` + html.EscapeString(i.Key) + `" aria-label="` + html.EscapeString(i.Name) + `">` +
			i.Emoji + `</label>`)
	}
	b.WriteString(`</div>
</fieldset>
</fieldset>
`)
	return b.String()
}

// pluginDraftChecksFieldHTML is the create form's draft_checks choice
// (plugins.CapDraftChecks). Unlike the other capabilities it can change after
// the mint, on the plugin's card (handlePluginDraftChecksToggle). Unticked,
// the token is as every token before it.
const pluginDraftChecksFieldHTML = `<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg" data-testid="plugin-draft-checks"><input type="checkbox" name="draft_checks" value="1"> Checks replies: the plugin checks each reply draft before you can approve it <span class="text-xs text-fg2">you can change it later on the plugin's card</span></label>
`

// pluginCapabilitiesText is a plugin's capabilities as its card shows them.
// The Plugins page's lead (the jargon audit's F060), and what its ⓘ says.
const (
	PluginsLead = "Plugins bring messages from other apps to your chief."
	PluginsHow  = "A plugin is a separate program that brings messages from another system to your chief agent. " +
		"It holds a plugin token, which can post messages here and do nothing else. Each message reaches your chief once, marked as untrusted data."
)

// pluginCapabilityWords is what each capability lets a plugin do, in words.
var pluginCapabilityWords = map[plugins.Capability]string{
	plugins.CapMessages:       "post messages",
	plugins.CapDraftChecks:    "check drafts",
	plugins.CapViewer:         "open session previews",
	plugins.CapChiefExtension: "add to your chief's instructions",
	plugins.CapTasks:          "file tasks",
	plugins.CapApp:            "have a tab in your sidebar",
	plugins.CapThreads:        "route replies on threads",
	plugins.CapTrustedSenders: "vouch for its senders",
}

// pluginCapabilitiesWords is p's capabilities as its card says them: "Can
// post messages and check drafts" (the jargon audit's F063); the raw names
// are pluginCapabilitiesText, in the card's ⓘ.
func pluginCapabilitiesWords(p plugins.Plugin) string {
	var parts []string
	for _, c := range p.Capabilities {
		w, ok := pluginCapabilityWords[c]
		if !ok {
			w = strings.ReplaceAll(string(c), "_", " ")
		}
		parts = append(parts, w)
	}
	switch len(parts) {
	case 0:
		return "Can do nothing yet"
	case 1:
		return "Can " + parts[0]
	}
	return "Can " + strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// pluginCapabilitiesText is p's capabilities by their raw names (and its
// viewer entry address): the card's ⓘ.
func pluginCapabilitiesText(p plugins.Plugin) string {
	parts := make([]string, 0, len(p.Capabilities))
	for _, c := range p.Capabilities {
		parts = append(parts, string(c))
	}
	out := "can: " + strings.Join(parts, ", ")
	if p.Origin != nil && p.EntryURL != nil {
		if p.Has(plugins.CapApp) && p.AppLabel != nil {
			out += " · app tab \"" + *p.AppLabel + "\" at " + *p.EntryURL
		} else {
			out += " · viewer at " + *p.EntryURL
		}
	}
	return out
}
