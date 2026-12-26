package api

import (
	"context"
	"errors"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// PERSONAL API TOKENS (accounts PR 6, plan §5).
//
// A user mints `mst_…` tokens at /account/tokens, and ONLY there: minting needs
// a signed-in browser session whose sign-in is FRESH (accessKeyMintGate,
// stepup_gate.go) — a token outlives the session, so a stolen cookie must not
// be a way to one. 🔴 A TOKEN CANNOT MINT A TOKEN — a leaked token
// that could would mint a non-expiring child that outlives revoking the parent
// (TestATokenCannotMintAToken). A token may list and revoke its owner's tokens
// (/api/tokens). A token authenticates
// the MACHINE tier — requireHookToken, requireArmedHookToken and
// requireHookOrServiceToken all accept one — and the request then acts as the
// token's OWNER, with the owner's role (roleOf), through authz.ViaToken. That
// is the difference from the shared hook secret, which acts as the machine user
// (user 1, the admin) whoever holds it. Tokens are accepted on EVERY listener
// that serves the machine routes — the LAN machine port AND the browser
// (edge) listener, which faces the internet once the edge gate is bypassed —
// so a token is an internet-usable credential, not a LAN-only one.
//
// 🔴 ONE DOOR, admitAPIToken, FOR EVERY WRAPPER THAT TAKES A TOKEN. The
// refusals (malformed, unknown, revoked, disabled owner) and the principal
// are decided in one function, so a wrapper cannot admit a
// token on a weaker rule than its siblings. It is an admit-ledger entry
// (internal/authz/ledger_test.go).
//
// 🔴 NOTHING IS CACHED POSITIVELY. Every request re-reads the token row and its
// owner's disabled_at (apitokens.PGStore.Authenticate), so revoking a token or
// disabling its owner takes effect on the very next request — tighter than the
// gotrue session tier's DisableSweepInterval, which bounds how long an already
// OPEN stream survives a disable. No route a token can open streams.
//
// 🔴 A NARROWER-SCOPED TOKEN (migration 0068) IS REFUSED AT THE SAME DOOR, BY
// ROUTE. Every wrapper that takes a token goes through admitAPIToken, and it
// admits a token whose scope is not apitokens.ScopeFull only on the mux
// patterns tokenScopeRoutes lists for that scope — ONE table, here — and
// answers anything else 403 ScopedTokenRefusal before the handler runs. It is
// an ALLOWLIST: a route added later is refused to a narrower token the day it
// is registered, until someone writes it into the table. A scope the table
// does not name reaches nothing.

// apiTokensPath is the token-management API (list, revoke; requireAPIToken).
const apiTokensPath = "/api/tokens"

// accountTokensPath is the token page on the browser session tier.
const accountTokensPath = "/account/tokens"

func (s *Server) registerAPITokenRoutes(mux Mux) {
	// Who am I: any machine credential. A personal token answers with its owner
	// and the token's own id and name; the hook/service tiers with the machine
	// user.
	mux.HandleFunc("GET /api/whoami", s.requireHookOrServiceToken(s.handleWhoAmI))
	// Token management over the API: a PERSONAL token only, and list/revoke
	// only — NO create (see the file header).
	mux.HandleFunc("GET "+apiTokensPath, s.requireAPIToken(s.handleAPITokenList))
	mux.HandleFunc("DELETE "+apiTokensPath+"/{id}", s.requireAPIToken(s.handleAPITokenRevoke))
	// The browser page. requireSession serves it only on the browser listener
	// in gotrue mode; the writes are requireOperatorWrite (same-origin).
	mux.HandleFunc("GET "+accountTokensPath, s.requireSession(s.handleAccountTokens))
	// 🔴 MINTING NEEDS A FRESH SIGN-IN (stepup_gate.go): a key outlives the
	// session that minted it, Sign out everywhere included.
	mux.HandleFunc(accessKeyMintGate.route, s.requireOperatorWrite(s.requireFreshSignIn(s.handleAccountTokenCreate, accessKeyMintGate)))
	mux.HandleFunc("POST "+accountTokensPath+"/{id}/revoke", s.requireOperatorWrite(s.handleAccountTokenRevoke))
}

// --- the door -------------------------------------------------------------------

// apiTokenCtxKey carries the personal token a request was admitted with.
type apiTokenCtxKey struct{}

// apiTokenFromContext returns the token this request was admitted with, if it
// was admitted with one.
func apiTokenFromContext(ctx context.Context) (apitokens.Token, bool) {
	t, ok := ctx.Value(apiTokenCtxKey{}).(apitokens.Token)
	return t, ok
}

// personalTokenFor returns the presented credential when it is a personal
// token, and false when it is anything else (so the wrapper carries on with
// its own credentials).
//
// ⚠ AN `mst_` VALUE IS A PERSONAL TOKEN OR NOTHING. The shared secrets are
// kept out of that namespace at BOOT (AuthConfig.SharedSecretPrefixRefusal):
// internal/cmd/server refuses an `mst_`-prefixed MUSTER_HOOK_TOKEN or
// MUSTER_SERVICE_TOKEN, which this door would otherwise answer 401.
func (s *Server) personalTokenFor(r *http.Request) (string, bool) {
	tok := hookTokenFromRequest(r)
	return tok, apitokens.LooksLike(tok)
}

// SharedSecretPrefixRefusal reports why the shared machine secrets collide
// with the personal-token or plugin-token namespace, or "".
//
// 🔴 THE PLUGIN PREFIX IS REFUSED WHETHER OR NOT PLUGINS ARE ON: every door but
// the plugin door refuses an `mpl_` credential by shape (refusePluginTokenElsewhere)
// even with MUSTER_PLUGINS off, so a shared secret in that namespace would be
// refused on every route.
func (c AuthConfig) SharedSecretPrefixRefusal() string {
	for _, v := range []struct{ name, val string }{{"MUSTER_HOOK_TOKEN", c.HookToken}, {"MUSTER_SERVICE_TOKEN", c.ServiceToken}} {
		if apitokens.LooksLike(v.val) {
			return v.name + " begins with " + apitokens.Prefix + ", the personal API token prefix: every request presenting it would be read as a personal token and refused. Generate a new random value."
		}
		if plugins.LooksLikeToken(v.val) {
			return v.name + " begins with " + plugins.TokenPrefix + ", the plugin token prefix: every route but the plugin door would refuse it. Generate a new random value."
		}
		if devices.LooksLike(v.val) {
			return v.name + " begins with " + devices.TokenPrefix + ", the device credential prefix: every route but the device tier would refuse it. Generate a new random value."
		}
	}
	return ""
}

// requireAPIToken admits a PERSONAL token and nothing else. The token-
// management API is behind it: minting a credential is a person's act.
func (s *Server) requireAPIToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := s.personalTokenFor(r)
		if !ok {
			s.writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": "this route takes a personal API token (" + apitokens.Prefix + "…), minted at " + accountTokensPath,
			})
			return
		}
		s.admitAPIToken(w, r, next, tok)
	}
}

// APITokenRefusal is the 401 body every refused personal token gets —
// malformed, unknown, revoked or a disabled owner alike, so a refusal says
// nothing about which.
const APITokenRefusal = "invalid or revoked API token"

// ScopedTokenRefusal is the 403 body a bar-summary token gets on a route its
// scope does not reach.
const ScopedTokenRefusal = "this API token's scope does not reach this route: a bar-summary token can only read GET " +
	attentionSummaryPath + " (mint a full-access token at " + accountTokensPath + " for anything else)"

// apiAgentCreatePattern is the machine route that creates an agent
// (handleAPIAgentCreate): what replaced the web UI's dispatch form
// (docs/design/chief-dispatch.md, phase 2).
const apiAgentCreatePattern = "POST /api/agents"

// AgentCreateScopeRefusal is the 403 body every token whose scope is not
// agent-create gets on POST /api/agents — a full token included, which is the
// point: the CLI's ordinary token must not create agents.
const AgentCreateScopeRefusal = "creating agents needs a token of scope agent-create: mint one at " + accountTokensPath +
	" (" + scopeLabelAgentCreate + "). No other token reaches this route, so that the CLI's ordinary token cannot create agents"

// AgentCreateTokenRefusal is the 403 body an agent-create token gets on any
// route other than POST /api/agents.
const AgentCreateTokenRefusal = "an agent-create token reaches only " + apiAgentCreatePattern + "; use a full-access token for anything else"

// AccountUsageTokenRefusal is the 403 body an account-usage token gets on any
// route other than GET /api/cc-accounts/usage.
const AccountUsageTokenRefusal = "an account-usage token reaches only GET " + CCAccountUsagePath + "; use a full-access token for anything else"

// ContentSetsTokenRefusal is the 403 body a content-sets token gets on any
// route other than the content-set writes and their read back.
const ContentSetsTokenRefusal = "a content-sets token reaches only " + contentSetsAPIRoutesText + "; use a full-access token for anything else"

// contentSetsAPIRoutesText is the content-sets scope's routes, as its words name them.
const contentSetsAPIRoutesText = "POST " + contentSetsAPIPath + ", POST " + contentEntryMediaAPIPath + " and GET " + contentSetsListAPIPath

// TaskDeliveryTokenRefusal is the 403 body a task-delivery token gets on any
// route other than a task's delivery writes.
const TaskDeliveryTokenRefusal = "a task-delivery token reaches only " + taskDeliveryAPIRoutesText + "; use a full-access token for anything else"

// OwnerAsksTokenRefusal is the 403 body an owner-asks token gets on any route
// other than its own.
const OwnerAsksTokenRefusal = "an owner-asks token reaches only " + tokenAsksRoutesText + "; use a full-access token for anything else"

// OwnerAsksScopeRefusal is the 403 body every OTHER token (a full one
// included) gets on the owner-asks routes.
const OwnerAsksScopeRefusal = "asks and pages over these routes take an owner-asks token (request one with `muster token request --scope owner-asks`): " +
	"no other token reaches them, so an ask or page is always the key's that made it"

// OfficerRelayTokenRefusal is the 403 body an officer-relay token gets on any
// route other than its own.
const OfficerRelayTokenRefusal = "an officer-relay token reaches only " + tokenRelayRoutesText + "; use a full-access token for anything else"

// OfficerRelayScopeRefusal is the 403 body every OTHER token (a full one
// included) gets on the officer-relay routes.
const OfficerRelayScopeRefusal = "these routes take an officer-relay token (request one with `muster token request --scope officer-relay`): " +
	"no other token reaches them, so what they read and queue is always the two officers the key was approved for"

// OfficerItemsReadTokenRefusal is the 403 body an officer-items-read token
// gets on any route other than its own.
const OfficerItemsReadTokenRefusal = "an officer-items-read token reaches only " + tokenOfficerItemsRoutesText + "; use a full-access token for anything else"

// OfficerItemsReadScopeRefusal is the 403 body every OTHER token (a full one
// included) gets on the officer-items-read route.
const OfficerItemsReadScopeRefusal = "this route takes an officer-items-read token (request one with `muster token request --scope officer-items-read`): " +
	"no other token reaches it, so what it reads is always the one officer the key was approved for"

// ErrorReportTokenRefusal is the 403 body an error-report token gets on any
// route other than the intake's.
const ErrorReportTokenRefusal = "an error-report token reaches only POST " + apiErrorReportsPath + "; use a full-access token for anything else"

// ErrorReportScopeRefusal is the 403 body every OTHER token (a full one
// included) gets on the intake's route.
const ErrorReportScopeRefusal = "this route takes an error-report token (an admin mints one on " + accountTokensPath + "): no other token reaches it"

// taskDeliveryAPIRoutesText is the task-delivery scope's routes, as its words name them.
const taskDeliveryAPIRoutesText = "POST /api/tasks/{id}/attachments, POST /api/tasks/{id}/comments and PATCH /api/tasks/{id}/status"

// scopedTokenRefusal is the 403 body for a token of scope refused on the route
// matched by pattern: ONE function, so each scope's sentence names what that
// scope actually reaches and what to mint instead.
func scopedTokenRefusal(scope, pattern string) string {
	switch {
	case ownerAsksRoutes[pattern]:
		return OwnerAsksScopeRefusal
	case officerRelayRoutes[pattern]:
		return OfficerRelayScopeRefusal
	case officerItemsReadRoutes[pattern]:
		return OfficerItemsReadScopeRefusal
	case errorReportRoutes[pattern]:
		return ErrorReportScopeRefusal
	case explicitScopeRoutes[pattern]:
		return AgentCreateScopeRefusal
	case scope == apitokens.ScopeOwnerAsks:
		return OwnerAsksTokenRefusal
	case scope == apitokens.ScopeOfficerRelay:
		return OfficerRelayTokenRefusal
	case scope == apitokens.ScopeOfficerItemsRead:
		return OfficerItemsReadTokenRefusal
	case scope == apitokens.ScopeAgentCreate:
		return AgentCreateTokenRefusal
	case scope == apitokens.ScopeAccountUsage:
		return AccountUsageTokenRefusal
	case scope == apitokens.ScopeContentSets:
		return ContentSetsTokenRefusal
	case scope == apitokens.ScopeTaskDelivery:
		return TaskDeliveryTokenRefusal
	case scope == apitokens.ScopeErrorReport:
		return ErrorReportTokenRefusal
	}
	return ScopedTokenRefusal
}

// tokenScopeRoutes is every mux pattern each narrower token scope may reach:
// THE one allowlist (see the file header). The key is the pattern the route
// is registered with (http.Request.Pattern), so a GET pattern also admits
// HEAD — net/http serves HEAD through it — and nothing else. ScopeFull is not
// in it: a full token is not limited, except on explicitScopeRoutes.
//
// ⚠ GET /api/whoami IS DELIBERATELY ABSENT. A bar token does not need to know
// who it is; the summary's own 200, 401 or 403 says whether the token works.
var tokenScopeRoutes = map[string]map[string]bool{
	apitokens.ScopeSummary:     {"GET " + attentionSummaryPath: true},
	apitokens.ScopeAgentCreate: {apiAgentCreatePattern: true},
	// The account-usage scope (migration 0109): the one read a usage reader
	// needs (cc_usage.go). A full token reaches it too.
	apitokens.ScopeAccountUsage: {"GET " + CCAccountUsagePath: true},
	// The content-sets scope (migration 0199, content_sets.go): creating a
	// set, binding an entry's media, and reading the sets back — what a job
	// that builds the posts holds instead of a full token. A full token
	// reaches them too.
	apitokens.ScopeContentSets: {"POST " + contentSetsAPIPath: true, "POST " + contentEntryMediaAPIPath: true, "GET " + contentSetsListAPIPath: true},
	// The task-delivery scope (migration 0217, task_attach.go): adding a file
	// to a task, commenting on it and setting its status — what a session
	// delivering an officer's task's files holds instead of a full token
	// (`muster task attach|comment|status`). Each route still acts only on a
	// task of the token's owner's own. A full token reaches them too.
	apitokens.ScopeTaskDelivery: {"POST /api/tasks/{id}/attachments": true, "POST /api/tasks/{id}/comments": true, "PATCH /api/tasks/{id}/status": true},
	// The owner-asks scope (migration 0226, token_asks.go): raise an ask to
	// the owner, read back and cancel the key's own asks, create and update
	// the key's own pages. ONLY this scope reaches them (explicitScopeRoutes).
	apitokens.ScopeOwnerAsks: ownerAsksRoutes,
	// The officer-relay scope (migration 0232, token_relay.go): read the
	// key's read officer's items, contacts and approved templates, queue
	// relay.* items for its queue officer and read them back. ONLY this
	// scope reaches them (explicitScopeRoutes).
	apitokens.ScopeOfficerRelay: officerRelayRoutes,
	// The officer-items-read scope (migration 0250, token_officer_items.go):
	// read the key's ONE bound officer's items, and nothing else. ONLY this
	// scope reaches it (explicitScopeRoutes).
	apitokens.ScopeOfficerItemsRead: officerItemsReadRoutes,
	// The error-report scope (migration 0259, error_reports.go): an
	// install's report to this server's error-log intake, and nothing else.
	// ONLY this scope reaches it (explicitScopeRoutes).
	apitokens.ScopeErrorReport: errorReportRoutes,
}

// errorReportRoutes is the error-report scope's ONE route, the one list both
// tokenScopeRoutes and explicitScopeRoutes read.
var errorReportRoutes = map[string]bool{"POST " + apiErrorReportsPath: true}

// officerItemsReadRoutes is the officer-items-read scope's ONE route, the one
// list both tokenScopeRoutes and explicitScopeRoutes read.
var officerItemsReadRoutes = map[string]bool{"GET " + tokenOfficerItemsPath: true}

// officerRelayRoutes is the officer-relay scope's routes, the one list both
// tokenScopeRoutes and explicitScopeRoutes read.
var officerRelayRoutes = map[string]bool{"GET " + tokenRelayItemsPath: true, "GET " + tokenRelayContactsPath: true, "GET " + tokenRelayContactPath: true,
	"GET " + tokenRelayTemplatesPath: true, "POST " + tokenRelayQueuePath: true, "GET " + tokenRelayQueuePath: true}

// ownerAsksRoutes is the owner-asks scope's routes, the one list both
// tokenScopeRoutes and explicitScopeRoutes read.
var ownerAsksRoutes = map[string]bool{"POST " + tokenAsksPath: true, "GET " + tokenAskPath: true, "POST " + tokenAskCancelPath: true,
	"POST " + tokenPagesPath: true, "POST " + tokenPageVersionPath: true}

// explicitScopeRoutes are the patterns a FULL token does not reach: each is
// admitted ONLY to the scope whose tokenScopeRoutes entry names it. Creating
// an agent from a machine is the one such route, so the owner has to mint an
// agent-create token deliberately rather than reuse the CLI's full token.
var explicitScopeRoutes = func() map[string]bool {
	m := map[string]bool{apiAgentCreatePattern: true}
	// An owner-asks key's asks and pages belong to the key that made them,
	// so a full key (which has no such asks or pages) is refused them too.
	for p := range ownerAsksRoutes {
		m[p] = true
	}
	// An officer-relay key reads and queues for the two officers it was
	// approved for; a full key names no officers, so it is refused them too.
	for p := range officerRelayRoutes {
		m[p] = true
	}
	// An officer-items-read key reads the one officer it was approved for; a
	// full key names no officer, so it is refused that route too.
	for p := range officerItemsReadRoutes {
		m[p] = true
	}
	// An error-report key is an intake's door for OTHER installs' reports; a
	// full key is a person's, and is refused it so the two are never one.
	for p := range errorReportRoutes {
		m[p] = true
	}
	return m
}()

// tokenScopeAdmits reports whether scope reaches the route r was matched to.
// An unknown scope reaches nothing, and a request with no matched pattern (a
// handler called directly) is refused to every scope but ScopeFull.
func tokenScopeAdmits(scope string, r *http.Request) bool {
	if explicitScopeRoutes[r.Pattern] {
		return scope != apitokens.ScopeFull && tokenScopeRoutes[scope][r.Pattern]
	}
	return scope == apitokens.ScopeFull || tokenScopeRoutes[scope][r.Pattern]
}

// admitAPIToken authenticates a personal token and admits the request as its
// owner, or refuses it 401 — or 403 for a narrower-scoped token on a route its
// scope does not reach. See the file header.
//
// ⚠ NO FAILURE LIMITER, ON PURPOSE: a 256-bit token cannot be guessed, so a
// limiter would only turn 401 into 429. The one gate before the lookup is
// apitokens.ShapeOK — a stateless format check, so junk costs no DB read.
func (s *Server) admitAPIToken(w http.ResponseWriter, r *http.Request, next http.HandlerFunc, tok string) {
	if s.ext.APITokens == nil {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "this server does not serve personal API tokens (no database)"})
		return
	}
	if !apitokens.ShapeOK(tok) {
		s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": APITokenRefusal})
		return
	}
	t, err := s.apiTokenUser(r.Context(), tok)
	switch {
	case err == nil:
	case errors.Is(err, apitokens.ErrBadToken), errors.Is(err, apitokens.ErrUserDisabled):
		s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": APITokenRefusal})
		return
	default:
		// The lookup FAILED; nothing was judged. 503 rather than 401 so a
		// caller does not throw away a good token.
		s.logger.Printf("api-token: lookup failed: %v", err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "could not check the API token"})
		return
	}
	if !tokenScopeAdmits(t.Scope, r) {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": scopedTokenRefusal(t.Scope, r.Pattern)})
		return
	}
	ctx := context.WithValue(r.Context(), apiTokenCtxKey{}, t)
	s.admit(w, r.WithContext(ctx), next, s.principalFor(r.Context(), t.UserID, authz.ViaToken))
}

// personalTokenPrincipal is ctx's principal when it is a person acting
// through their own personal API token (ownPersonalToken), and false
// otherwise. The handlers behind requirePersonalTokenOnlySaying check it
// again, so a door that admitted something else answers 403, not their data:
// the page responses and publish APIs, the owner-asks and officer-relay keys,
// and the fleet report.
func personalTokenPrincipal(ctx context.Context) (authz.Principal, bool) {
	p, ok := authz.From(ctx)
	return p, ok && ownPersonalToken(p)
}

// ownPersonalToken reports whether p is a person's own personal-token
// principal: admitted through the token door, a real user, and never a team.
// 🔴 A team is refused even though authz.WithPrincipal already refuses a team
// principal at the token door (a team never holds a token): a team acting
// principal would read a team's rows as if they were a person's own.
func ownPersonalToken(p authz.Principal) bool {
	return !p.Team && p.UserID > 0 && p.Via == authz.ViaToken
}

// apiTokenUser resolves a personal token to its record.
//
// 🔴 IT RUNS UNDER authz.System FOR THE REASON agentByToken DOES: it is how
// the request's user is LEARNED, so it cannot run as that user (api_tokens is
// under FORCE row-level security). The System context is used for this one
// store call and never handed on; the handler gets the request's own context
// with the principal built from the row's user_id. System-ledger entry.
func (s *Server) apiTokenUser(ctx context.Context, tok string) (apitokens.Token, error) {
	return s.ext.APITokens.Authenticate(authz.System(ctx), tok)
}

// --- the API ---------------------------------------------------------------------

func (s *Server) handleWhoAmI(w http.ResponseWriter, r *http.Request) {
	p := authz.MustFrom(r.Context())
	out := map[string]any{"userId": p.UserID, "role": p.Role, "via": p.Via}
	if t, ok := apiTokenFromContext(r.Context()); ok {
		out["token"] = map[string]any{"id": t.ID, "name": t.Name, "createdAt": t.CreatedAt, "scope": t.Scope}
	}
	if actor, ok := serviceActorFromContext(r.Context()); ok {
		out["actor"] = actor
	}
	s.writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAPITokenList(w http.ResponseWriter, r *http.Request) {
	list, err := s.ext.APITokens.List(r.Context())
	if err != nil {
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleAPITokenRevoke(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "token not found"})
		return
	}
	found, wasLive, err := s.ext.APITokens.Revoke(r.Context(), id)
	if err != nil {
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !found {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "token not found"})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"id": id, "revoked": wasLive})
}

// --- the browser page --------------------------------------------------------------

func (s *Server) handleAccountTokens(w http.ResponseWriter, r *http.Request) {
	s.renderAccountTokens(w, r, http.StatusOK, "", "")
}

func (s *Server) handleAccountTokenCreate(w http.ResponseWriter, r *http.Request) {
	if s.ext.APITokens == nil {
		s.renderAccountTokens(w, r, http.StatusServiceUnavailable, "", "")
		return
	}
	// The minting session's iat, for the store's cutoff check. 🔴 IN GOTRUE
	// MODE A MISSING ONE IS A WIRING BUG, NOT "NO CUTOFF": zero would skip the
	// check, so it is refused rather than passed on.
	iat, _ := r.Context().Value(sessionIssuedAtKey{}).(int64)
	if s.auth.goTrueMode() && iat <= 0 {
		s.logger.Printf("api-token: create: a gotrue session reached the mint with no issued-at")
		s.renderAccountTokens(w, r, http.StatusInternalServerError, "", "The token could not be created.")
		return
	}
	// An error-report key is the SERVER's intake door, for other installs:
	// an admin's to mint (the form offers it to admins only).
	if r.PostFormValue("scope") == apitokens.ScopeErrorReport && !isAdminPrincipal(r) {
		s.renderAccountTokens(w, r, http.StatusForbidden, "", "Only an admin can create a key for other installs' error reports.")
		return
	}
	// The scope choice: absent is a full-access token, as before 0068.
	tok, _, err := s.ext.APITokens.Create(r.Context(), r.PostFormValue("name"), iat, r.PostFormValue("scope"))
	if errors.Is(err, apitokens.ErrNameTooLong) || errors.Is(err, apitokens.ErrBadScope) {
		s.renderAccountTokens(w, r, http.StatusBadRequest, "", err.Error())
		return
	}
	if errors.Is(err, apitokens.ErrSessionEnded) {
		s.renderAccountTokens(w, r, http.StatusUnauthorized, "", "This sign-in has been ended (your password was reset, or the account was disabled and re-enabled). Sign in again to create access keys.")
		return
	}
	if errors.Is(err, apitokens.ErrUserDisabled) {
		s.renderAccountTokens(w, r, http.StatusForbidden, "", "This account is disabled, so it cannot create access keys.")
		return
	}
	if err != nil {
		s.logger.Printf("api-token: create: %v", err)
		s.renderAccountTokens(w, r, http.StatusInternalServerError, "", "The token could not be created.")
		return
	}
	// 200, NOT a redirect: the token is shown in THIS response and nowhere
	// else, and writeAuthDocument marks it no-store.
	s.renderAccountTokens(w, r, http.StatusOK, tok, "")
}

func (s *Server) handleAccountTokenRevoke(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	found := false
	if err == nil && id > 0 && s.ext.APITokens != nil {
		found, _, err = s.ext.APITokens.Revoke(r.Context(), id)
		if err != nil {
			s.logger.Printf("api-token: revoke %d: %v", id, err)
			s.renderAccountTokens(w, r, http.StatusInternalServerError, "", "The token could not be revoked.")
			return
		}
	}
	if !found {
		s.renderAccountTokens(w, r, http.StatusNotFound, "", "No such token.")
		return
	}
	http.Redirect(w, r, accountTokensPath, http.StatusSeeOther)
}

// TokenApprovedForText is how the access keys page says a key was minted for
// a machine's request: approved on the owner's phone, or with their passkey
// on the card in muster.
func TokenApprovedForText(t apitokens.Token) string {
	if t.ApprovedVia == apitokens.ApprovedViaPasskey {
		return "Approved with your passkey for " + t.ApprovedFor
	}
	return "Approved on your phone for " + t.ApprovedFor
}

// The scopes as the token page names them.
const (
	scopeLabelFull         = "Full access"
	scopeLabelSummary      = "Status counts only"
	scopeLabelAgentCreate  = "Start agents only"
	scopeLabelAccountUsage = "Read Claude usage only"
	scopeLabelContentSets  = "Content sets only"
	scopeLabelTaskDelivery = "Task files, comments and status only"
	scopeLabelOwnerAsks    = "Ask you and keep its own pages only"
	scopeLabelOfficerRelay = "Relay between two officers only"
	scopeLabelOfficerItems = "Read one officer's items only"
	scopeLabelErrorReport  = "Send error reports to this server only"
)

// The access keys page's words (the jargon audit's F080, F091–F094): an
// "access key", never an "API token", in its top layer; what each scope
// reaches is in the page's ⓘ, never a route in a label.
const (
	AccessKeysTitle    = "Access keys"
	AccessKeysLinkText = "Access keys"
	AccessKeysLead     = "An access key lets an app or script act as you. It is shown once."
)

// accessKeyScopesCode is the access keys page's ⓘ: each scope's label and the
// exact routes it reaches.
var accessKeyScopesCode = scopeLabelFull + ": every route you can use\n" +
	scopeLabelSummary + ": GET " + attentionSummaryPath + "\n" +
	scopeLabelAgentCreate + ": POST /api/agents\n" +
	scopeLabelAccountUsage + ": GET " + CCAccountUsagePath + "\n" +
	scopeLabelContentSets + ": " + contentSetsAPIRoutesText + "\n" +
	scopeLabelTaskDelivery + ": " + taskDeliveryAPIRoutesText + "\n" +
	scopeLabelOwnerAsks + ": " + tokenAsksRoutesText + "\n" +
	scopeLabelOfficerRelay + " (requested by a machine, never minted here): " + tokenRelayRoutesText + "\n" +
	scopeLabelOfficerItems + " (requested by a machine, never minted here): " + tokenOfficerItemsRoutesText + "\n" +
	scopeLabelErrorReport + " (for other installs to send this server their error reports): POST " + apiErrorReportsPath

// isAdminPrincipal reports whether r's principal is an admin.
func isAdminPrincipal(r *http.Request) bool {
	p, ok := authz.From(r.Context())
	return ok && p.Role == authz.RoleAdmin
}

// errorReportScopeChoice is the mint form's error-report choice: an admin's
// only (handleAccountTokenCreate refuses anyone else's).
func errorReportScopeChoice(r *http.Request) string {
	if !isAdminPrincipal(r) {
		return ""
	}
	return `<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg"><input type="radio" name="scope" value="` + apitokens.ScopeErrorReport + `" class="h-5 w-5 shrink-0">
` + scopeLabelErrorReport + `</label>
`
}

// scopeLabel is how the token list names a stored scope. An agent-create token
// is never shown as a bar token.
func scopeLabel(scope string) string {
	switch scope {
	case apitokens.ScopeFull:
		return scopeLabelFull
	case apitokens.ScopeAgentCreate:
		return scopeLabelAgentCreate
	case apitokens.ScopeAccountUsage:
		return scopeLabelAccountUsage
	case apitokens.ScopeContentSets:
		return scopeLabelContentSets
	case apitokens.ScopeTaskDelivery:
		return scopeLabelTaskDelivery
	case apitokens.ScopeOwnerAsks:
		return scopeLabelOwnerAsks
	case apitokens.ScopeOfficerRelay:
		return scopeLabelOfficerRelay
	case apitokens.ScopeOfficerItemsRead:
		return scopeLabelOfficerItems
	case apitokens.ScopeErrorReport:
		return scopeLabelErrorReport
	}
	return scopeLabelSummary
}

// renderAccountTokens writes the token page. minted, when set, is the token
// just created — the only time it is ever rendered.
func (s *Server) renderAccountTokens(w http.ResponseWriter, r *http.Request, code int, minted, problem string) {
	var list []apitokens.Token
	if s.ext.APITokens == nil {
		problem = "This server has no database, so it cannot hold access keys."
	} else if l, err := s.ext.APITokens.List(r.Context()); err != nil {
		s.logger.Printf("api-token: list: %v", err)
		problem = "Your access keys could not be read."
	} else {
		list = l
	}
	var b strings.Builder
	b.WriteString(`<section class="flex flex-col gap-4 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h1 class="text-balance text-base font-semibold text-fg">` + AccessKeysTitle + `</h1>
<div class="flex items-center gap-1"><p class="text-sm text-fg2">` + AccessKeysLead + `</p>` +
		ui.InfoSheetHTML(ui.InfoSheet{ID: "tokens-how", Label: "How apps and scripts use an access key", Heading: "Using an access key",
			Lead: "muster's command line and machine API read the key from this setting (or an Authorization: Bearer header):", Code: "MUSTER_TOKEN", Inline: true}) + `</div>
`)
	b.WriteString(problemNode(problem))
	if minted != "" {
		b.WriteString(`<div class="flex flex-col gap-2 rounded-md bg-bg px-3 py-3 ring-1 ring-inset ring-edge" data-testid="minted-token">
<p class="text-sm font-semibold text-fg">Copy it now — it will not be shown again.</p>
<input id="minted-token" readonly value="` + html.EscapeString(minted) + `" aria-label="New access key"
 class="min-h-[44px] w-full rounded-md bg-s1 px-3 py-2 font-mono text-sm text-fg ring-1 ring-inset ring-edge" onclick="this.select()">
</div>
`)
	}
	// 🔴 data-step-up-form: minting needs a fresh sign-in (accessKeyMintGate),
	// so on a stale one the form asks "Confirm it's you" before it submits,
	// with the page's dialog below (stepUpFormsHTML).
	b.WriteString(`<form method="POST" action="` + accountTokensPath + `" class="flex flex-col gap-2" data-step-up-form>
<label for="token-name" class="text-sm font-medium text-fg">Name</label>
<input id="token-name" name="name" maxlength="` + strconv.Itoa(apitokens.MaxNameLen) + `" placeholder="my laptop"
 class="min-h-[44px] rounded-md bg-bg px-3 py-2 text-base text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus">
<fieldset class="flex flex-col gap-1" data-testid="token-scope">
<legend class="text-sm font-medium text-fg">Access</legend>
<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg"><input type="radio" name="scope" value="` + apitokens.ScopeFull + `" checked class="h-5 w-5 shrink-0">
` + scopeLabelFull + `</label>
<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg"><input type="radio" name="scope" value="` + apitokens.ScopeSummary + `" class="h-5 w-5 shrink-0">
` + scopeLabelSummary + `</label>
<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg"><input type="radio" name="scope" value="` + apitokens.ScopeAgentCreate + `" class="h-5 w-5 shrink-0">
` + scopeLabelAgentCreate + `</label>
<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg"><input type="radio" name="scope" value="` + apitokens.ScopeAccountUsage + `" class="h-5 w-5 shrink-0">
` + scopeLabelAccountUsage + `</label>
<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg"><input type="radio" name="scope" value="` + apitokens.ScopeContentSets + `" class="h-5 w-5 shrink-0">
` + scopeLabelContentSets + `</label>
<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg"><input type="radio" name="scope" value="` + apitokens.ScopeTaskDelivery + `" class="h-5 w-5 shrink-0">
` + scopeLabelTaskDelivery + `</label>
<label class="flex min-h-[44px] items-center gap-2 text-sm text-fg"><input type="radio" name="scope" value="` + apitokens.ScopeOwnerAsks + `" class="h-5 w-5 shrink-0">
` + scopeLabelOwnerAsks + `</label>
` + errorReportScopeChoice(r) + `</fieldset>
<div class="flex items-center gap-1"><p class="text-xs text-fg2">Each kind of key reaches only what its name says.</p>` +
		ui.InfoSheetHTML(ui.InfoSheet{ID: "tokens-scopes", Label: "What each kind of access key reaches", Heading: "What each key reaches",
			Lead: "Exactly what a key of each kind can call, and nothing else:", Code: accessKeyScopesCode, Multiline: true, Inline: true}) + `</div>
<button type="submit" class="press min-h-[44px] rounded-md bg-accent px-3 py-2 text-base font-semibold text-on-accent transition hover:bg-accent/90">Create access key</button>
</form>
<ul class="flex flex-col gap-2" data-testid="token-list">
`)
	if len(list) == 0 {
		b.WriteString(`<li class="text-sm text-fg2">No access keys yet.</li>`)
	}
	now := time.Now()
	for _, t := range list {
		name := t.Name
		if name == "" {
			name = "(unnamed)"
		}
		scope := scopeLabel(t.Scope)
		// Days in words, the reader's clock drawn by the app script
		// (ui.PlainWhenHTML): never a UTC timestamp (F094).
		used := "never used"
		if t.LastUsedAt != nil {
			used = ui.PlainWhenHTML("last used ", *t.LastUsedAt, now)
		}
		b.WriteString(`<li class="flex flex-col gap-1 rounded-md bg-bg px-3 py-2 ring-1 ring-inset ring-edge" data-token-id="` + strconv.FormatInt(t.ID, 10) + `">
<span class="break-all text-sm font-semibold text-fg">` + html.EscapeString(name) + `</span>
<span class="text-xs text-fg2" data-token-scope="` + html.EscapeString(t.Scope) + `">` + scope + ` · ` + ui.PlainWhenHTML("made ", t.CreatedAt, now) + ` · ` + used + `</span>
`)
		if t.ApprovedFor != "" {
			// How it was minted: a machine asked and the owner approved it on
			// their phone (token_request.go), not this page.
			b.WriteString(`<span class="text-xs text-fg2" data-token-approved-for="` + html.EscapeString(t.ApprovedFor) + `">` +
				html.EscapeString(TokenApprovedForText(t)) + `</span>
`)
		}
		if t.Revoked() && t.RevokedWithMachine {
			b.WriteString(`<span class="text-xs font-semibold text-fg2" data-token-revoked-with-machine>revoked with ` + html.EscapeString(t.ApprovedFor) + `</span>`)
		} else if t.Revoked() {
			b.WriteString(`<span class="text-xs font-semibold text-fg2">revoked</span>`)
		} else {
			b.WriteString(`<form method="POST" action="` + accountTokensPath + `/` + strconv.FormatInt(t.ID, 10) + `/revoke">
<button type="submit" class="press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-sm font-semibold text-fg ring-1 ring-inset ring-edge">Revoke</button></form>`)
		}
		b.WriteString("</li>\n")
	}
	b.WriteString(`</ul>
<a href="` + accountPath + `" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Back to account</a>
</section>`)
	b.WriteString(s.stepUpFormsHTML(r, AccessKeyStepUpWhy()))
	s.writeNavDocument(w, r, code, AccessKeysTitle, ui.NavAccount, true, navCards(b.String(), ""))
}
