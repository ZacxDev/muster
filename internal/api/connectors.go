package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/githubapp"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// The secure connector store's HTTP surface. See internal/connectors for the
// model; this file is its doors.
//
// TWO AUDIENCES, TWO TIERS:
//
//   - AGENTS (requireConnectorAgent): the proxy, /connect/{connector}/{host}/...,
//     and the small JSON API an agent uses to list connectors, ask for one and
//     poll its grant — /agent/connectors[/{name}[/request]]. These are the routes
//     ConnectSurfacePrefixes names, which is what the dedicated connect listener
//     (MUSTER_CONNECT_PORT) serves and nothing else.
//   - THE OPERATOR (requireSession): the Connectors tab — approve, deny, enter a
//     credential, rotate, delete, revoke.
//
// 🔴 NO ROUTE HERE RETURNS A SECRET. The connector type has no secret field; the
// only read of one is connectors.Store.Credential, called by the proxy alone.

// TeamConnectorsOff is what a team's Connectors page says on a server with no
// connector store, in words.
const TeamConnectorsOff = "Connected accounts aren't turned on for this server."

// ConnectorsUnconfigured is why the connector routes refuse on a server with no
// connector store.
const ConnectorsUnconfigured = "this server has no connector store: MUSTER_CONNECTOR_ENCRYPTION_KEY is not set"

// ConnectSurfacePrefixes are the path prefixes the agent-facing connect surface
// is made of. internal/cmd/server's connect listener serves these and refuses
// everything else, so the network allowance an isolated agent pod is given to
// reach muster reaches this surface and no other route.
//
// /agent/approvals and /agent/blocked are the claude-code pod's approval relay
// (approvals.go): the pod's PermissionRequest hook reaches the operator's
// approval queue THROUGH muster, so the pod holds no credential for that queue.
// /agent/work is the same pod's live work counts (agent_work.go), on the same
// per-agent token. /agent/officer is an officer instance's pod uploading a
// workspace image for an ask (`ccd ask-image`, officers.go), on the same token.
//
// /llm/ is the officer LLM proxy (officer_llm.go): a routine officer
// instance's Claude Code reaches its model through it, on its own per-agent
// token, so its pod gains no egress and holds no provider key.
var ConnectSurfacePrefixes = []string{"/connect/", "/agent/connectors", "/mcp", "/agent/approvals", "/agent/blocked", "/agent/work", "/agent/officer", "/agent/ask-attachments", "/llm/"}

// OnlyConnectSurface wraps h so it serves only ConnectSurfacePrefixes (and
// /health, for a probe), answering 404 for every other path.
func OnlyConnectSurface(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/health" {
			h.ServeHTTP(w, r)
			return
		}
		for _, pre := range ConnectSurfacePrefixes {
			if p == pre || strings.HasPrefix(p, pre+"/") || (strings.HasSuffix(pre, "/") && strings.HasPrefix(p, pre)) {
				h.ServeHTTP(w, r)
				return
			}
		}
		http.NotFound(w, r)
	})
}

func (s *Server) registerConnectorRoutes(mux Mux) {
	// --- agents ---
	mux.HandleFunc("/connect/{connector}/{host}/{path...}", s.requireConnectorAgent(s.handleConnectProxy))
	mux.HandleFunc("GET /agent/connectors", s.requireConnectorAgent(s.handleAgentConnectors))
	mux.HandleFunc("GET /agent/connectors/{name}", s.requireConnectorAgent(s.handleAgentConnectorStatus))
	mux.HandleFunc("POST /agent/connectors/{name}/request", s.requireConnectorAgent(s.handleAgentConnectorRequest))
	// The same tools over MCP (mcp.go). POST only: GET /mcp answers 405, which
	// MCP's streamable-HTTP transport reads as "no server-initiated stream".
	mux.HandleFunc("POST /mcp", s.requireConnectorAgent(s.handleMCP))

	// --- the operator ---
	mux.HandleFunc("GET /ui/connectors", s.requireSession(s.handleConnectorsContent))
	mux.HandleFunc("GET /ui/connector-requests", s.requireSession(s.handleConnectorRequests))
	mux.HandleFunc("GET /ui/connectors/new", s.requireSession(s.handleConnectorNewForm))
	mux.HandleFunc("GET /ui/connectors/{name}/rotate", s.requireSession(s.handleConnectorRotateForm))
	// 🔴 EVERY STATE-CHANGING OPERATOR ROUTE IS requireOperatorWrite: a session
	// AND a same-origin request (requireSameOrigin). Approving a grant or
	// entering a credential from a forged cross-origin form would hand an agent
	// a platform credential. TestConnectorOperatorWritesRefuseCrossOrigin holds
	// the ledger of these routes.
	mux.HandleFunc("POST /connectors", s.requireOperatorWrite(s.handleConnectorCreate))
	mux.HandleFunc("POST /connectors/{name}/rotate", s.requireOperatorWrite(s.handleConnectorRotate))
	mux.HandleFunc("DELETE /connectors/{name}", s.requireOperatorWrite(s.handleConnectorDelete))
	// 🔴 AN APPROVAL ALSO NEEDS A FRESH SIGN-IN (stepup_gate.go).
	mux.HandleFunc(connectorApproveGate.route, s.requireOperatorWrite(s.requireFreshSignIn(s.handleConnectorApprove, connectorApproveGate)))
	mux.HandleFunc("POST /ui/connector-requests/{id}/deny", s.requireOperatorWrite(s.handleConnectorDeny))
	mux.HandleFunc("DELETE /connector-grants/{id}", s.requireOperatorWrite(s.handleConnectorRevoke))
	// Re-run an APPROVED officer grant's blocked items again
	// (officer_connector_rerun.go handleConnectorGrantRerun).
	mux.HandleFunc("POST /ui/connector-grants/{id}/rerun", s.requireOperatorWrite(s.handleConnectorGrantRerun))
	mux.HandleFunc("DELETE /connector-standing-grants/{id}", s.requireOperatorWrite(s.handleStandingGrantRevoke))
}

// requireOperatorWrite is requireSession plus requireSameOrigin.
func (s *Server) requireOperatorWrite(next http.HandlerFunc) http.HandlerFunc {
	return s.requireSession(s.requireSameOrigin(next))
}

// --- agent authentication -----------------------------------------------------------

// connectorAgentToken reads the calling agent's own token: X-Muster-Token first,
// then a Bearer Authorization.
//
// 🔴 X-Muster-Token WINS, AND THAT IS FOR THE PROXY. A client talking to a
// platform through /connect/ may carry an Authorization header of its own (git
// with a credential helper, an SDK with a default token); the proxy strips it,
// but it must not be mistaken for the agent's identity first. git is configured
// with `http.extraHeader = X-Muster-Token: …` for exactly this reason.
func connectorAgentToken(r *http.Request) string {
	if t := strings.TrimSpace(r.Header.Get("X-Muster-Token")); t != "" {
		return t
	}
	if h := r.Header.Get("Authorization"); h != "" {
		if t, ok := cutBearer(h); ok {
			return t
		}
	}
	return ""
}

// SharedTokenRefusal is the error a connector route answers when the caller
// presents a SHARED credential (the hook or service token) instead of an
// agent's own.
const SharedTokenRefusal = "a shared machine token is not an agent credential: connectors are granted per agent, " +
	"so present the calling agent's own token (MUSTER_HOOK_TOKEN inside its pod)"

// requireConnectorAgent authenticates the CALLING AGENT by its own per-agent
// token and puts the row on the context (agentFromContext).
//
// 🔴 THE SHARED HOOK TOKEN IS REFUSED BY NAME, BEFORE THE ROW LOOKUP. Grants are
// per agent; a credential every hook script holds names no agent, and admitting
// it "as" some agent would let any holder draw on that agent's approvals. The
// service token is refused for the same reason. Both checks are constant-time
// and come first, so even a database row whose hooks_token happened to equal
// one of them could not be reached through this door
// (TestConnectorRoutesRefuseTheSharedHookToken).
//
// ⚠ FAIL-CLOSED ON CONFIGURATION: with no connector store this answers 503
// whatever the credential, like requireArmedHookToken.
func (s *Server) requireConnectorAgent(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.ext.Connectors == nil || s.connectProxy == nil || s.ext.Agents == nil {
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error": ConnectorsUnconfigured, HookUnarmedField: true,
			})
			return
		}
		a, ok := s.authenticateCallingAgent(w, r)
		if !ok {
			return
		}
		// 🔴 A ROLE THAT CANNOT BE READ IS A RETRYABLE REFUSAL HERE, NOT "member"
		// (authz.Principal.RoleUncertain): this door's whole job is serving the
		// connector, and as a fallback member an admin's App connector would
		// vanish for the request. Reconciliation would not act on it either.
		p := s.principalFor(r.Context(), agentOwnerID(a), authz.ViaConnect)
		if p.RoleUncertain {
			s.logger.Printf("connectors: agent %d's owner's role is uncertain (refusing, retryable)", a.ID)
			w.Header().Set("Retry-After", "5")
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error": "the agent's owner could not be read; retry shortly", "retryable": true,
			})
			return
		}
		s.admit(w, r.WithContext(context.WithValue(r.Context(), agentCtxKey{}, a)), next, p)
	}
}

// authenticateCallingAgent resolves the CALLING agent from its own per-agent
// token, writing the refusal and returning ok=false when it cannot. It is the
// identity half of requireConnectorAgent, shared with the approval relay
// (approvals.go), which must refuse exactly the same credentials.
//
// 🔴 THE SHARED HOOK AND SERVICE TOKENS ARE REFUSED BY NAME, BEFORE THE ROW
// LOOKUP. See requireConnectorAgent. The caller must have checked that
// s.ext.Agents is non-nil.
func (s *Server) authenticateCallingAgent(w http.ResponseWriter, r *http.Request) (agents.Agent, bool) {
	token := connectorAgentToken(r)
	if token == "" {
		s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "missing agent token (X-Muster-Token)"})
		return agents.Agent{}, false
	}
	if auth.ConstantTimeEqual(token, s.auth.HookToken) || auth.ConstantTimeEqual(token, s.auth.ServiceToken) {
		s.logger.Printf("agent routes: refused a shared machine token at %s %s", r.Method, accessLogPath(r.URL))
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": SharedTokenRefusal})
		return agents.Agent{}, false
	}
	a, err := s.agentByToken(r.Context(), token)
	if err != nil || agentOwnerID(a) <= 0 {
		s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid agent token"})
		return agents.Agent{}, false
	}
	return a, true
}

// callerOf is agent a as the connector proxy's caller. Its Repo is agentRepo's
// (an officer instance's configured repository, else the row's).
//
// 🔴 AN OFFICER INSTANCE IS ALWAYS ReadOnly (operator decision, PR #337 round
// 1): the GitHub App mints it a read-only token even on a deployment whose
// MUSTER_GITHUB_APP_ACCESS is write (the default). An officer never pushes or
// merges, and it runs with every tool allowed (OfficerClaudeCodeSession), so
// its token is what bounds it.
//
// A SHIPPING officer's instance (officers.Officer.Ship) also carries a Gate
// (shipGate): every request it makes is decided by the officer's push gate
// before any credential exists, and is served with the officer's OWN App
// token — never the deployment App's — so ReadOnly then has nothing left to
// limit, and stays set.
func (s *Server) callerOf(a agents.Agent) connectors.Caller {
	_, _, officer := s.officerOf(a)
	return connectors.Caller{AgentID: a.ID, AgentName: a.Name, Repo: s.agentRepo(a), ReadRepos: s.agentReadRepos(a),
		PublicReadRepos: s.agentPublicReadRepos(a), ReadOnly: officer, Gate: s.shipGate(a)}
}

// --- the proxy ------------------------------------------------------------------------

// handleConnectProxy serves /connect/{connector}/{host}/{path...}.
//
// The path is split from the ESCAPED form, so an encoded character in the
// upstream path reaches the upstream exactly as the client wrote it.
func (s *Server) handleConnectProxy(w http.ResponseWriter, r *http.Request) {
	a, _ := agentFromContext(r.Context())
	ep := strings.TrimPrefix(r.URL.EscapedPath(), "/connect/")
	parts := strings.SplitN(ep, "/", 3)
	if len(parts) < 3 {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "use /connect/{connector}/{host}/{path}"})
		return
	}
	connector, err1 := url.PathUnescape(parts[0])
	host, err2 := url.PathUnescape(parts[1])
	if err1 != nil || err2 != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "malformed proxy path"})
		return
	}
	// An officer reaches the `github` connector only: refused BEFORE the
	// proxy, which would otherwise file a pending request on first use.
	if err := s.officerConnectorRefusal(a, connector); err != nil {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error()})
		return
	}
	// A chief-only connector (connector_chief_only.go): refused BEFORE the
	// proxy, which would otherwise file a request a standing grant approves.
	if why := s.chiefOnlyConnectorRefusal(r.Context(), a, connector); why != "" {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": why, "connector": connector})
		return
	}
	s.connectProxy.Serve(w, r, s.callerOf(a), connector, host, parts[2])
}

// --- the agent JSON API ------------------------------------------------------------------

// AgentConnectorView is what an agent sees of one connector. No secret.
type AgentConnectorView struct {
	Name     string   `json:"name"`
	Exists   bool     `json:"exists"`
	Platform string   `json:"platform,omitempty"`
	Hosts    []string `json:"hosts,omitempty"`
	// Grant is this agent's status: none | pending | approved | denied |
	// revoked | expired.
	Grant   string `json:"grant"`
	GrantID int64  `json:"grantId,omitempty"`
	// ExpiresAt is when an approved grant stops working (or, for an expired
	// one, when it did); absent for a grant that does not expire.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// Usage is how to call it once approved, or how to renew an expired grant.
	Usage string `json:"usage,omitempty"`
}

// renewUsage is an expired grant's usage line: how the agent asks again.
func renewUsage(name string) string {
	return "This agent's grant for " + name + " expired. Renew it with connector_request{name: \"" + name +
		"\", reason} (or POST /agent/connectors/" + name + "/request); the operator decides it again."
}

// ProxyUsage is the one-line instruction an agent is given for a connector.
//
// 🔴 THE RECIPE SENDS THE AGENT'S TOKEN AS `Authorization: Bearer`, NOT AS
// X-Muster-Token. HTTP clients resend a custom header on a redirect to another
// host (curl -L does, for every -H), but drop Authorization when the host
// changes. The proxy never hands out an off-allowlist redirect in the first
// place (rewriteLocation); this is the second layer. X-Muster-Token stays
// accepted (connectorAgentToken) for clients whose Authorization header is
// already spoken for; such a client must be told not to follow redirects.
func ProxyUsage(name string, hosts []string) string {
	h := "<host>"
	if len(hosts) > 0 {
		h = hosts[0]
	}
	return ProxyRecipe(name, h) + " Allowed hosts: " + strings.Join(hosts, ", ")
}

// ProxyRecipe is THE sentence that tells an agent how to call a connector
// through the proxy. Every place that teaches the recipe — a connector's usage
// line, the MCP server's initialize instructions, the gateway agent's system
// prompt — builds it here, so the URL shape and the header cannot drift apart
// between them. Placeholders ("<connector>", "<host>") are fine arguments.
func ProxyRecipe(connector, host string) string {
	return "Send requests to $MUSTER_CONNECT_URL/connect/" + connector + "/" + host + "/<path> with header " +
		"`Authorization: Bearer $MUSTER_HOOK_TOKEN`; muster replaces it with the credential."
}

// PostgresUsage is a postgres connector's usage line: the query tool, not the
// proxy.
func PostgresUsage(name string) string {
	return "Query it with the " + postgresQueryToolName + " tool: " + postgresQueryToolName + "{connector: \"" + name +
		"\", sql, params?}. One read-only statement per call; muster connects to the database, you never see the credential."
}

// InternalHTTPUsage is an internal_http connector's usage line: the call tool,
// not the proxy. It names no URL: the agent is never told the destination.
func InternalHTTPUsage(name string) string {
	return "Call it with the " + internalHTTPToolName + " tool: " + internalHTTPToolName + "{connector: \"" + name +
		"\", method, path, query?, body?}. The service and its credential are the server's; you choose only GET, POST or " +
		"DELETE and a path under the connector's prefix."
}

func (s *Server) agentConnectorView(ctx context.Context, a agents.Agent, name string) (AgentConnectorView, error) {
	v := AgentConnectorView{Name: name, Grant: "none"}
	c, err := s.ext.Connectors.GetConnector(ctx, name)
	switch {
	case err == nil:
		v.Exists, v.Platform, v.Hosts = true, c.Platform, c.Hosts
	case !errors.Is(err, connectors.ErrNotFound):
		return v, err
	}
	g, err := s.ext.Connectors.LatestGrant(ctx, a.ID, name)
	switch {
	case err == nil:
		g, err = s.reconcileGrant(ctx, a, g)
		if err != nil {
			return v, err
		}
		v.Grant, v.GrantID, v.ExpiresAt = g.Status, g.ID, g.ExpiresAt
		// An approval past its expiry that the database has not marked yet
		// (its clock is behind ours) reads as what it is: expired.
		if g.Status == connectors.StatusApproved && !g.Usable() {
			v.Grant = connectors.StatusExpired
		}
		if v.Grant == connectors.StatusExpired {
			v.Usage = renewUsage(name)
		}
	case !errors.Is(err, connectors.ErrNotFound):
		return v, err
	}
	if v.Exists && v.Grant == connectors.StatusApproved {
		v.Usage = ProxyUsage(name, v.Hosts)
		switch c.Scheme {
		case connectors.SchemePostgres:
			// A database is never reached through the HTTP proxy (it refuses one).
			v.Usage = PostgresUsage(name)
		case connectors.SchemeInternalHTTP:
			// Nor is an internal_http connector: its tool is its only door.
			v.Usage = InternalHTTPUsage(name)
		}
	}
	return v, nil
}

// handleAgentConnectors lists every connector, plus any the agent has asked for
// that do not exist yet, each with the agent's grant status.
func (s *Server) handleAgentConnectors(w http.ResponseWriter, r *http.Request) {
	a, _ := agentFromContext(r.Context())
	views, err := s.AgentConnectorList(r.Context(), a)
	if err != nil {
		s.logger.Printf("connectors: list for agent %d: %v", a.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not list connectors"})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"connectors": views})
}

// AgentConnectorList is the agent's view of every connector (and of the
// connectors it has requested that do not exist yet).
func (s *Server) AgentConnectorList(ctx context.Context, a agents.Agent) ([]AgentConnectorView, error) {
	list, err := s.ext.Connectors.ListConnectors(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, c := range list {
		names[c.Name] = true
	}
	pending, err := s.ext.Connectors.ListGrants(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range pending {
		if g.AgentID == a.ID {
			names[g.Connector] = true
		}
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	out := make([]AgentConnectorView, 0, len(sorted))
	for _, n := range sorted {
		v, err := s.agentConnectorView(ctx, a, n)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// maxConnectorWait bounds a status long-poll, under common proxy idle timeouts.
const maxConnectorWait = 50 * time.Second

// AgentConnectorStatus returns the agent's view of one connector, waiting up to
// wait for a PENDING grant to be decided.
func (s *Server) AgentConnectorStatus(ctx context.Context, a agents.Agent, name string, wait time.Duration) (AgentConnectorView, error) {
	if wait > maxConnectorWait {
		wait = maxConnectorWait
	}
	deadline := time.Now().Add(wait)
	for {
		v, err := s.agentConnectorView(ctx, a, name)
		if err != nil || v.Grant != connectors.StatusPending || !time.Now().Before(deadline) {
			return v, err
		}
		select {
		case <-ctx.Done():
			return v, nil
		case <-time.After(time.Second):
		}
	}
}

// handleAgentConnectorStatus serves GET /agent/connectors/{name}[?wait=seconds].
func (s *Server) handleAgentConnectorStatus(w http.ResponseWriter, r *http.Request) {
	a, _ := agentFromContext(r.Context())
	name := r.PathValue("name")
	if err := connectors.ValidateName(name); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	var wait time.Duration
	if v := r.URL.Query().Get("wait"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "wait is a number of seconds"})
			return
		}
		wait = time.Duration(n) * time.Second
	}
	v, err := s.AgentConnectorStatus(r.Context(), a, name, wait)
	if err != nil {
		s.logger.Printf("connectors: status %q for agent %d: %v", name, a.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not read the connector"})
		return
	}
	s.writeJSON(w, http.StatusOK, v)
}

// AgentRequestConnector files (or finds) the agent's request for a connector.
//
// Unlike the proxy's implicit request, this one IS filed after a denial or a
// revocation: asking explicitly is the deliberate act that re-prompts the
// operator.
func (s *Server) AgentRequestConnector(ctx context.Context, a agents.Agent, name, reason string) (AgentConnectorView, bool, error) {
	return s.AgentRequestConnectorTTL(ctx, a, name, reason, 0)
}

// AgentRequestConnectorTTL is AgentRequestConnector asking for a time to live
// (connectors.ValidateGrantTTL; 0 for none): an approval that names none
// applies it, and an approval with one is never shared (shareApproval).
//
// It is also how an EXPIRED grant is renewed: the expired row is history, so
// this files a new pending request, audited as a renewal of it.
func (s *Server) AgentRequestConnectorTTL(ctx context.Context, a agents.Agent, name, reason string, ttl time.Duration) (AgentConnectorView, bool, error) {
	if err := connectors.ValidateName(name); err != nil {
		return AgentConnectorView{}, false, err
	}
	if err := connectors.ValidateGrantTTL(ttl); err != nil {
		return AgentConnectorView{}, false, err
	}
	if err := s.officerConnectorRefusal(a, name); err != nil {
		return AgentConnectorView{}, false, err
	}
	reopened := int64(0)
	renewing := int64(0)
	if g, err := s.ext.Connectors.LatestGrant(ctx, a.ID, name); err == nil {
		was := g.Status
		if g, err = s.reconcileGrant(ctx, a, g); err != nil {
			return AgentConnectorView{}, false, err
		}
		if was == connectors.StatusApproved && g.Status == connectors.StatusPending {
			reopened = g.ID // re-opened by THIS request: it asks the owner (0033)
		}
		if g.Status == connectors.StatusExpired {
			renewing = g.ID
		}
		if g.Usable() {
			v, err := s.agentConnectorView(ctx, a, name)
			return v, false, err
		}
	}
	var g connectors.Grant
	var created bool
	var err error
	if ttl == 0 {
		g, created, err = s.ext.Connectors.RequestGrant(ctx, a.ID, name, strings.TrimSpace(reason))
	} else {
		g, created, err = s.ext.Connectors.RequestGrantTTL(ctx, a.ID, name, strings.TrimSpace(reason), ttl)
	}
	if err != nil {
		return AgentConnectorView{}, false, err
	}
	if created {
		if err := s.ext.Connectors.Audit(ctx, connectors.AuditEntry{Kind: "grant", AgentID: a.ID, AgentName: a.Name,
			Connector: name, Detail: requestDetail(renewing, ttl)}); err != nil {
			s.logger.Printf("connectors: audit request %d: %v", g.ID, err)
		}
		s.onGrantPending(ctx, g)
	} else if g.Status == connectors.StatusPending && g.ID != reopened {
		// A request still waiting from before a standing grant covered it:
		// asking again applies the shared approval. Not one this very request
		// re-opened because the credential source changed: that one asks.
		// Approved so, its prompt is withdrawn.
		if _, ok := s.approveFromStanding(ctx, g); ok {
			s.connectorRequestsWithdraw(ctx, requestOwner(ctx), g.ID)
		}
	}
	v, err := s.agentConnectorView(ctx, a, name)
	if err == nil && v.Grant == connectors.StatusPending {
		// Asked for while holding an item: that item is blocked on THIS
		// grant until it is approved (officer_connector_rerun.go).
		s.noteConnectorBlocked(ctx, a, v.GrantID, name)
	}
	return v, created, err
}

// requestDetail is a filed request's audit line: "requested", naming the
// expired grant it renews and the time to live it asks for, when it does.
func requestDetail(renewing int64, ttl time.Duration) string {
	d := "requested"
	if renewing != 0 {
		d += " (renewal of expired grant " + strconv.FormatInt(renewing, 10) + ")"
	}
	if ttl > 0 {
		d += " for " + ttl.String()
	}
	return d
}

type agentConnectorRequestBody struct {
	Reason string `json:"reason"`
	// TTLSeconds is the time to live the agent asks for (0 or absent: none).
	TTLSeconds int64 `json:"ttl_seconds"`
}

// handleAgentConnectorRequest serves POST /agent/connectors/{name}/request.
func (s *Server) handleAgentConnectorRequest(w http.ResponseWriter, r *http.Request) {
	a, _ := agentFromContext(r.Context())
	var body agentConnectorRequestBody
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
			return
		}
	}
	v, created, err := s.AgentRequestConnectorTTL(r.Context(), a, r.PathValue("name"), body.Reason, ttlFromSeconds(body.TTLSeconds))
	if errors.Is(err, connectors.ErrInvalid) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if errors.Is(err, connectors.ErrTooManyPending) {
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
		return
	}
	if err != nil {
		s.logger.Printf("connectors: request %q for agent %d: %v", r.PathValue("name"), a.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not file the request"})
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusAccepted
	}
	s.writeJSON(w, code, v)
}

// reconcileGrant is connectors.ReconcileGrant for agent a's routes (ctx is the
// agent's owner), against a's effective repository set (agentRepoScope): a grant
// re-opened because its credential source or a's repository changed is audited
// and prompts the owner like a new request. It is deliberately NOT offered to a
// standing grant: such a change asks the owner again (0033, 0061), and their
// approval is then shared like any other (an officer's never is).
func (s *Server) reconcileGrant(ctx context.Context, a agents.Agent, g connectors.Grant) (connectors.Grant, error) {
	g, reopened, err := connectors.ReconcileGrant(ctx, s.ext.Connectors, g, s.agentRepoScope(a))
	if err != nil || reopened == "" {
		return g, err
	}
	s.auditGrant(ctx, g, reopened)
	// An expiry prompts nobody: the agent renews it by asking again.
	if g.Status == connectors.StatusPending {
		s.onConnectorRequested(ctx, g)
	}
	return g, nil
}

// ttlFromSeconds is a request's ttl_seconds as a duration. A value no
// duration can hold is mapped outside the bounds, so ValidateGrantTTL refuses
// it rather than it wrapping into range.
func ttlFromSeconds(n int64) time.Duration {
	switch {
	case n < 0:
		return -time.Second
	case n > int64(connectors.MaxGrantTTL/time.Second):
		return connectors.MaxGrantTTL + time.Second
	}
	return time.Duration(n) * time.Second
}

// onConnectorRequested prompts the operator for a new pending grant: an SSE
// nudge for an open Connectors tab and a push notification.
//
// ctx is the requesting agent's request: its principal is the agent's owner,
// who owns the grant (connector_grants.owner_id is the agent's) and is the one
// who approves it — so the nudge reaches that owner's Connectors tab and the
// push goes to that owner's own devices (and to the router's only when that
// owner is an admin — goNotify / routerServes).
//
// 🔴 A TEAM's request (its agent's owner is the team: the team acting
// principal) links the team's own page, /teams/{id}/connectors — a member's
// /connectors lists only their own grants, so it would be empty — and goes to
// the team's MANAGERS only (managersOnly): an operator cannot decide it.
func (s *Server) onConnectorRequested(ctx context.Context, g connectors.Grant) {
	s.logger.Printf("connector request created id=%d agent=%q connector=%q", g.ID, g.AgentName, g.Connector)
	s.broadcast(ctx, EventConnectorChanged, strconv.FormatInt(g.ID, 10))
	if !s.notifiable() {
		return
	}
	body := g.Connector
	if g.Reason != "" {
		body += " — " + g.Reason
	}
	var teamID int64
	team := false
	if p, ok := authz.From(ctx); ok && p.Team && !p.All() && p.UserID > 0 {
		teamID, team = p.UserID, true
	}
	// Every request's push opens its card (connectorRequestLink); an
	// officer's goes through officer_push.go's classification and card.
	link := connectorRequestLink(teamID, g.ID)
	if s.connectorRequestByOfficer(ctx, g) {
		ref := officerCardRef{ID: strconv.FormatInt(g.ID, 10), Team: teamID}
		if !s.officerPushSends(officerPushConnectorRequest, requestOwner(ctx), "connector-"+ref.ID) {
			return
		}
		link = officerDecisionCard(officerPushConnectorRequest, ref)
	}
	// In order with its withdrawal (push_order.go).
	// A request no decision could approve (connectorApprovalRefusal) offers
	// the phone its Deny alone: an Approve there could only be refused
	// not_approvable after the unlock and the signature.
	approvable := !team && s.connectorApprovalRefusal(ctx, g) == nil
	s.goNotifyOrdered(requestOwner(ctx), push.EventConnector, connectorRequestNotification(g, body, link, team, approvable))
}

// connectorRequestNotification is pending request g's push: its body and the
// link its tap opens, sent to the team's managers alone for a team's request.
//
// 🔴 A PERSON'S REQUEST CARRIES APPROVE AND DENY for a paired phone
// (push.ConnectorActions; device_connector_actions.go): the Connectors tab's
// two buttons, each a signed action. A TEAM's carries none: a manager decides
// it AS THE TEAM, on the team's page, while a phone acts only as its own
// owner (its route would answer not_found), so a button could only fail. The
// browser never sees the actions (push.Payload.Actions is payload v2 only).
// A person's request that cannot be approved (approvable false:
// connectorApprovalRefusal refused it) carries Deny alone.
func connectorRequestNotification(g connectors.Grant, body, link string, team, approvable bool) RouterNotification {
	var actions []push.V2Action
	if !team {
		actions = push.ConnectorActions(g.ID, approvable)
	}
	return RouterNotification{
		Type:         "connector",
		ID:           strconv.FormatInt(g.ID, 10),
		Title:        "Connector request: " + g.AgentName,
		Body:         body,
		Tag:          connectorTag(g.ID),
		Data:         map[string]string{"url": link},
		Actions:      actions,
		managersOnly: team,
	}
}

// connectorTag is connector request id's notification tag.
func connectorTag(id int64) string { return "connector-" + strconv.FormatInt(id, 10) }

// connectorRequestsWithdraw withdraws owner's notifications of connector
// requests ids, which no longer wait: decided (decideConnectorGrant), approved
// by a shared approval or by a standing grant on a re-ask, revoked, gone with
// their connector or their agent. owner is who the request was pushed to (the
// agent's owner: a person, or a team). In order and re-checked
// (push_order.go): the re-check sends it again unless the request is pending
// again (re-opened: that is a new prompt of its own).
func (s *Server) connectorRequestsWithdraw(ctx context.Context, owner int64, ids ...int64) {
	for _, id := range ids {
		id := id
		s.withdrawSettled(ctx, owner, strconv.FormatInt(id, 10), connectorTag(id), func(rctx context.Context) bool {
			g, err := s.ext.Connectors.GetGrant(rctx, id)
			return err != nil || g.Status != connectors.StatusPending
		})
	}
}

// agentPendingGrants is agent id's pending connector requests' ids (none
// when there is no connector store or they cannot be read).
func (s *Server) agentPendingGrants(ctx context.Context, id int64) []int64 {
	if s.ext.Connectors == nil {
		return nil
	}
	pending, err := s.ext.Connectors.ListPendingGrants(ctx)
	if err != nil {
		s.logger.Printf("connectors: agent %d's pending requests: %v", id, err)
		return nil
	}
	var out []int64
	for _, g := range pending {
		if g.AgentID == id {
			out = append(out, g.ID)
		}
	}
	return out
}

// --- the operator's surface ---------------------------------------------------------------

func (s *Server) renderConnectorsContent(w http.ResponseWriter, r *http.Request, c ui.ConnectorsContent) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if s.ext.Connectors == nil {
		c = ui.ConnectorsContent{Unconfigured: ConnectorsUnconfigured + ". Generate a 32-byte key " +
			"(`muster gentoken` or `openssl rand -base64 32`), set it, and restart."}
	} else {
		if err := s.fillConnectorsContent(r.Context(), &c); err != nil {
			s.logger.Printf("connectors: render: %v", err)
			http.Error(w, "could not load connectors", http.StatusInternalServerError)
			return
		}
	}
	if s.ext.Connectors != nil {
		c.StepUpHTML = s.stepUpFormsHTML(r, ConnectorApproveStepUpWhy())
	}
	if err := ui.RenderConnectors(w, c); err != nil {
		s.logger.Printf("connectors: render: %v", err)
	}
}

func (s *Server) connectorRequestViews(ctx context.Context) ([]ui.ConnectorRequestView, error) {
	pending, err := s.ext.Connectors.ListPendingGrants(ctx)
	if err != nil {
		return nil, err
	}
	list, err := s.ext.Connectors.ListConnectors(ctx)
	if err != nil {
		return nil, err
	}
	exists := map[string]bool{}
	for _, c := range list {
		exists[c.Name] = true
	}
	out := make([]ui.ConnectorRequestView, 0, len(pending))
	for _, g := range pending {
		v := ui.ConnectorRequestView{ID: g.ID, AgentName: g.AgentName, Connector: g.Connector,
			Reason: g.Reason, RequestedAt: g.RequestedAt, Exists: exists[g.Connector], RequestedTTL: g.RequestedTTL}
		// A virtual connector (the GitHub App) says on the card when it cannot
		// serve this agent — its credentials refused, say — so the owner knows an
		// approval alone will not make the clone succeed.
		if vc, ok := connectors.VirtualOf(ctx, s.ext.Connectors, g.Connector); ok {
			v.Problem = vc.Problem(g.AgentID)
		}
		v.Shares = s.requestShares(ctx, g)
		v.Grants = s.requestCardGrants(ctx, g)
		out = append(out, v)
	}
	return out, nil
}

// requestCardGrants is what approving the GitHub App request g grants, for its
// request card: connector_requests_list's own description (grantsDescription,
// shipGrantsDescription for a shipping officer), so the card and the listing
// name the same repositories — an officer's `repo` and every one of its
// `read_repos`, each READ ONLY. "" for a stored connector (its card is
// unchanged) and when the agent cannot be read.
func (s *Server) requestCardGrants(ctx context.Context, g connectors.Grant) string {
	if _, ok := connectors.VirtualOf(ctx, s.ext.Connectors, g.Connector); !ok || s.ext.Agents == nil {
		return ""
	}
	a, err := s.ext.Agents.Get(ctx, g.AgentID)
	if err != nil {
		return ""
	}
	k, err := s.ext.Connectors.GetConnector(ctx, g.Connector)
	if err != nil {
		return ""
	}
	o, _, officer := s.officerOf(a)
	desc := ""
	if officer && o.Ship != nil {
		desc = shipGrantsDescription(o)
	} else {
		desc, _ = s.grantsDescription(ctx, g, k, s.agentRepo(a), s.agentReadRepos(a), officer)
	}
	if strings.HasPrefix(desc, "approving grants ") {
		return "A" + strings.TrimPrefix(desc, "a") + "."
	}
	return "Approving grants " + desc + "."
}

// githubAppScope is what the GitHub App's installation token may do in the
// agent's own repository, as the Connectors tab, the approve card and
// connector_requests_list say it.
//
// 🔴 IT IS READ FROM THE CONNECTOR, NEVER A CONSTANT. The levels depend on
// MUSTER_GITHUB_APP_ACCESS (githubapp.Access), and Access.Scope derives the
// text from the very permissions the mint asks for — so a read-only deployment
// can never be described as granting write, nor the reverse. A virtual
// connector that does not report its mode is not described as either.
func githubAppScope(vc connectors.Virtual) string {
	if ar, ok := vc.(interface{ Access() githubapp.Access }); ok {
		return ar.Access().Scope()
	}
	return "permissions as that connector's token carries them"
}

func (s *Server) fillConnectorsContent(ctx context.Context, c *ui.ConnectorsContent) error {
	reqs, err := s.connectorRequestViews(ctx)
	if err != nil {
		return err
	}
	c.Requests = reqs
	list, err := s.ext.Connectors.ListConnectors(ctx)
	if err != nil {
		return err
	}
	grants, err := s.ext.Connectors.ListGrants(ctx)
	if err != nil {
		return err
	}
	by := map[string][]ui.ConnectorGrantView{}
	uses := map[int64]int{}
	for _, g := range grants {
		by[g.Connector] = append(by[g.Connector], ui.ConnectorGrantView{ID: g.ID, AgentName: g.AgentName,
			Status: g.Status, LastUsedAt: g.LastUsedAt, RequestedAt: g.RequestedAt, DecidedFrom: g.DecidedVia.String(),
			StandingID: g.StandingGrantID, ExpiresAt: g.ExpiresAt,
			Expired: g.Status == connectors.StatusApproved && !g.Usable()})
		if g.StandingGrantID != 0 && g.Usable() {
			uses[g.StandingGrantID]++
		}
	}
	standing, err := s.ext.Connectors.ListStandingGrants(ctx)
	if err != nil {
		return err
	}
	shared := map[string][]ui.ConnectorSharedView{}
	for _, sg := range standing {
		shared[sg.Connector] = append(shared[sg.Connector], ui.ConnectorSharedView{ID: sg.ID, Repo: sg.Repo,
			CreatedAt: sg.CreatedAt, Agents: uses[sg.ID]})
	}
	c.Connectors = make([]ui.ConnectorView, 0, len(list))
	for _, k := range list {
		cv := ui.ConnectorView{Name: k.Name, Platform: k.Platform, Hosts: k.Hosts,
			Scheme: string(k.Scheme), HeaderName: k.HeaderName, Username: k.Username,
			CreatedAt: k.CreatedAt, RotatedAt: k.RotatedAt, LastUsedAt: k.LastUsedAt, Grants: by[k.Name],
			Shared: shared[k.Name]}
		if vc, ok := connectors.VirtualOf(ctx, s.ext.Connectors, k.Name); ok && connectors.IsKubeRead(vc) {
			cv.Managed = kubeReadManagedNote
		} else if ih, isIH := vc.(*connectors.InternalHTTP); ok && isIH {
			cv.Managed = internalHTTPManagedNote(ih)
		} else if ok {
			cv.Managed = "Provided by the GitHub App this server is configured with: each approved agent's " +
				"requests to its own repository carry a 1-hour token limited to it (" + githubAppScope(vc) + "); " +
				"other repositories are reached anonymously, " +
				"and an agent with no repository gets no access. There is no stored secret to rotate or delete."
			cv.Problem = vc.Problem(0)
		}
		c.Connectors = append(c.Connectors, cv)
	}
	audit, err := s.ext.Connectors.ListAudit(ctx, 25)
	if err != nil {
		return err
	}
	for _, e := range audit {
		c.Audit = append(c.Audit, ui.ConnectorAuditView{At: e.At, Kind: e.Kind, AgentName: e.AgentName,
			Connector: e.Connector, Method: e.Method, Host: e.Host, Path: e.Path, Status: e.Status, Detail: e.Detail})
	}
	return nil
}

func (s *Server) handleConnectorsContent(w http.ResponseWriter, r *http.Request) {
	s.renderConnectorsContent(w, r, ui.ConnectorsContent{})
}

func (s *Server) handleConnectorRequests(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if s.ext.Connectors == nil {
		return
	}
	reqs, err := s.connectorRequestViews(r.Context())
	if err != nil {
		s.logger.Printf("connectors: list requests: %v", err)
		http.Error(w, "could not load connector requests", http.StatusInternalServerError)
		return
	}
	if err := ui.RenderConnectorRequests(w, reqs); err != nil {
		s.logger.Printf("connectors: render requests: %v", err)
	}
}

// githubPresetReadOnlyHelp replaces the GitHub preset's help on a deployment
// whose GitHub App mints read-only tokens: the default help recommends a
// read/write token, which would contradict the mode. 🔴 A STORED TOKEN IS NOT
// LIMITED BY MUSTER_GITHUB_APP_ACCESS, and the text says so.
const githubPresetReadOnlyHelp = "A fine-grained personal access token scoped to the repositories the agents should reach " +
	"(Contents read, Pull requests read, Metadata read — this deployment's GitHub access is read only, " +
	"MUSTER_GITHUB_APP_ACCESS=read). It is used for the REST API and for git over HTTPS. That setting does NOT " +
	"limit a stored token: the agents can do whatever its own permissions allow."

func (s *Server) presetViews() []ui.ConnectorPresetView {
	var out []ui.ConnectorPresetView
	for _, p := range connectors.Presets() {
		help := p.Help
		if p.Key == connectors.GitHubPreset.Key && s.githubAppReadOnly() {
			help = githubPresetReadOnlyHelp
		}
		out = append(out, ui.ConnectorPresetView{Key: p.Key, Label: p.Label, Help: help, SecretLabel: p.SecretLabel, Hosts: p.Hosts})
	}
	return out
}

// connectorForm builds the form view from a request id (if any) and the
// submitted or queried fields.
func (s *Server) connectorForm(ctx context.Context, q url.Values) (ui.ConnectorFormView, error) {
	f := ui.ConnectorFormView{
		Presets:  s.presetViews(),
		Name:     strings.TrimSpace(q.Get("name")),
		Preset:   q.Get("preset"),
		Hosts:    q.Get("hosts"),
		Scheme:   q.Get("scheme"),
		Header:   q.Get("header_name"),
		Username: q.Get("username"),
		// The postgres preset's (ui.PostgresPresetKey).
		PGHost:       strings.TrimSpace(q.Get("pg_host")),
		PGPort:       strings.TrimSpace(q.Get("pg_port")),
		PGDatabase:   strings.TrimSpace(q.Get("pg_database")),
		PGSSLMode:    strings.TrimSpace(q.Get("pg_sslmode")),
		PGRequireTLS: q.Get("pg_require_tls") == "on",
		PGTimeoutMS:  strings.TrimSpace(q.Get("pg_statement_timeout_ms")),
	}
	if id, err := strconv.ParseInt(q.Get("request"), 10, 64); err == nil && id > 0 {
		f.RequestID = id
	} else if id, err := strconv.ParseInt(q.Get("request_id"), 10, 64); err == nil && id > 0 {
		f.RequestID = id
	}
	if f.RequestID != 0 {
		g, err := s.ext.Connectors.GetGrant(ctx, f.RequestID)
		if err != nil {
			return f, err
		}
		if g.Status != connectors.StatusPending {
			return f, connectors.ErrNotPending
		}
		f.Name, f.AgentName = g.Connector, g.AgentName
	}
	if f.Preset == "" {
		f.Preset = "custom"
		if _, ok := connectors.PresetFor(f.Name); ok {
			f.Preset = f.Name
		}
	}
	return f, nil
}

func (s *Server) handleConnectorNewForm(w http.ResponseWriter, r *http.Request) {
	if s.ext.Connectors == nil {
		http.Error(w, ConnectorsUnconfigured, http.StatusServiceUnavailable)
		return
	}
	f, err := s.connectorForm(r.Context(), r.URL.Query())
	if err != nil {
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: "That request is no longer pending."})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.RenderConnectorForm(w, f); err != nil {
		s.logger.Printf("connectors: render form: %v", err)
	}
}

func (s *Server) handleConnectorRotateForm(w http.ResponseWriter, r *http.Request) {
	if s.ext.Connectors == nil {
		http.Error(w, ConnectorsUnconfigured, http.StatusServiceUnavailable)
		return
	}
	name := r.PathValue("name")
	if _, err := s.ext.Connectors.GetConnector(r.Context(), name); err != nil {
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: "No connector named " + name + "."})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ui.RenderConnectorRotateForm(w, name, ""); err != nil {
		s.logger.Printf("connectors: render rotate form: %v", err)
	}
}

// handleConnectorCreate creates a connector from the form and, when the form
// answers a pending request, approves that request in the same step.
func (s *Server) handleConnectorCreate(w http.ResponseWriter, r *http.Request) {
	if s.ext.Connectors == nil {
		http.Error(w, ConnectorsUnconfigured, http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	f, err := s.connectorForm(ctx, r.PostForm)
	if err != nil {
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: "That request is no longer pending."})
		return
	}
	fail := func(msg string) {
		f.Error = msg
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{EditorForm: &f})
	}
	nc := connectors.NewConnector{Name: f.Name, Secret: r.PostForm.Get("secret")}
	if f.Preset == connectors.PostgresPreset.Key {
		pg, msg := postgresConnectorFrom(f)
		if msg != "" {
			fail(msg)
			return
		}
		pg.Name, pg.Secret = nc.Name, nc.Secret
		nc = pg
	} else if p, ok := connectors.PresetFor(f.Preset); ok {
		nc.Platform, nc.Hosts, nc.Scheme, nc.HeaderName, nc.Username = p.Key, p.Hosts, p.Scheme, p.HeaderName, p.Username
	} else {
		nc.Platform = "custom"
		nc.Hosts = strings.FieldsFunc(f.Hosts, func(r rune) bool { return r == '\n' || r == ',' || r == ' ' || r == '\r' })
		nc.Scheme = connectors.Scheme(f.Scheme)
		nc.HeaderName, nc.Username = f.Header, f.Username
	}
	c, err := s.ext.Connectors.CreateConnector(ctx, nc)
	if err != nil {
		if errors.Is(err, connectors.ErrInvalid) {
			fail(strings.TrimPrefix(err.Error(), connectors.ErrInvalid.Error()+": "))
			return
		}
		s.logger.Printf("connectors: create %q: %v", nc.Name, err)
		fail("Could not save the connector.")
		return
	}
	s.auditGrant(ctx, connectors.Grant{Connector: c.Name}, "connector created by the operator")
	notice := "Connector " + c.Name + " saved."
	refused := ""
	if f.RequestID != 0 && !stepup.Admit(ctx, s.stepUpNow()) {
		// 🔴 THE APPROVAL A CREATE CARRIES NEEDS A FRESH SIGN-IN, as the card's
		// Approve does (connectorApproveGate, stepup_gate.go). The connector is
		// saved — entering a credential is not the step-up action — and the
		// request stays pending, for the card's Approve to ask "Confirm it's you".
		refused = ConnectorApproveAfterCreateStepUp
	} else if f.RequestID != 0 {
		// 🔴 FAIL CLOSED: a request that cannot be read now is not approved —
		// the pool-worker refusal needs its agent, and skipping the check on a
		// read error would approve exactly what it exists to refuse.
		var rerr error
		if pg, gerr := s.ext.Connectors.GetGrant(ctx, f.RequestID); gerr != nil {
			rerr = fmt.Errorf("the request could not be read (%v), so it was not approved; approve it below", gerr)
		} else {
			rerr = s.refuseGrantApproval(ctx, pg)
		}
		if rerr != nil {
			s.logger.Printf("connectors: approve %d after create: %v", f.RequestID, rerr)
			refused = rerr.Error() + "."
		} else {
			// THE one decision (decideConnectorGrant): the same grant, credential
			// source, audit line and shared approval as the card's Approve.
			g, shared, err := s.decideConnectorGrant(ctx, f.RequestID, true, connectors.DecisionSource{})
			if err != nil {
				s.logger.Printf("connectors: approve %d after create: %v", f.RequestID, err)
				msg := "The connector was saved but the request could not be approved; approve it below."
				if errors.Is(err, errRoleUncertain) {
					msg = "The connector was saved, but your role could not be read just now, so the request was " +
						"not approved; approve it below."
				}
				s.renderConnectorsContent(w, r, ui.ConnectorsContent{Notice: notice, Error: msg})
				s.broadcast(r.Context(), EventConnectorChanged, c.Name)
				return
			}
			notice = "Connector " + c.Name + " saved and " + g.AgentName + " approved." + shareNotice(shared)
		}
	}
	s.broadcast(r.Context(), EventConnectorChanged, c.Name)
	s.renderConnectorsContent(w, r, ui.ConnectorsContent{Notice: notice, Error: refused})
}

// postgresConnectorFrom is the postgres preset's form as a NewConnector (name
// and secret still to set), or the message a malformed field fails with.
// Everything else is validated by the store (connectors.NewConnector.Validate)
// — which also refuses a member: postgres connectors are admins'.
func postgresConnectorFrom(f ui.ConnectorFormView) (connectors.NewConnector, string) {
	host := f.PGHost
	if f.PGPort != "" {
		host = net.JoinHostPort(strings.Trim(f.PGHost, "[]"), f.PGPort)
	}
	ps := connectors.PostgresSettings{Database: f.PGDatabase, SSLMode: f.PGSSLMode, RequireTLS: f.PGRequireTLS}
	if f.PGTimeoutMS != "" {
		ms, err := strconv.Atoi(f.PGTimeoutMS)
		if err != nil {
			return connectors.NewConnector{}, "The statement timeout is a number of milliseconds."
		}
		ps.StatementTimeoutMS = ms
	}
	return connectors.NewConnector{Platform: "postgres", Hosts: []string{host}, Scheme: connectors.SchemePostgres,
		Username: f.Username, Postgres: &ps}, ""
}

func (s *Server) auditGrant(ctx context.Context, g connectors.Grant, detail string) {
	if err := s.ext.Connectors.Audit(ctx, connectors.AuditEntry{Kind: "grant", AgentID: g.AgentID,
		AgentName: g.AgentName, Connector: g.Connector, Detail: detail}); err != nil {
		s.logger.Printf("connectors: audit %q %s: %v", g.Connector, detail, err)
	}
}

func (s *Server) handleConnectorRotate(w http.ResponseWriter, r *http.Request) {
	if s.ext.Connectors == nil {
		http.Error(w, ConnectorsUnconfigured, http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	name := r.PathValue("name")
	err := s.ext.Connectors.RotateSecret(r.Context(), name, r.PostForm.Get("secret"))
	switch {
	case errors.Is(err, connectors.ErrInvalid):
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: strings.TrimPrefix(err.Error(), connectors.ErrInvalid.Error()+": ")})
		return
	case errors.Is(err, connectors.ErrNotFound):
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: "No connector named " + name + "."})
		return
	case errors.Is(err, connectors.ErrDecrypt):
		s.logger.Printf("connectors: rotate %q: %v", name, err)
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: "The stored secret of " + name + " no longer " +
			"opens (the encryption key changed, or its hosts or auth settings were altered outside muster), so it " +
			"cannot be rotated in place. Delete the connector and create it again."})
		return
	case err != nil:
		s.logger.Printf("connectors: rotate %q: %v", name, err)
		http.Error(w, "could not rotate", http.StatusInternalServerError)
		return
	}
	s.auditGrant(r.Context(), connectors.Grant{Connector: name}, "secret rotated by the operator")
	s.broadcast(r.Context(), EventConnectorChanged, name)
	s.renderConnectorsContent(w, r, ui.ConnectorsContent{Notice: "The secret of " + name + " was replaced."})
}

func (s *Server) handleConnectorDelete(w http.ResponseWriter, r *http.Request) {
	if s.ext.Connectors == nil {
		http.Error(w, ConnectorsUnconfigured, http.StatusServiceUnavailable)
		return
	}
	name := r.PathValue("name")
	// The requests waiting on it go with its grants: read them first, to
	// withdraw their notifications once it is gone.
	var waiting []int64
	if pending, err := s.ext.Connectors.ListPendingGrants(r.Context()); err != nil {
		s.logger.Printf("connectors: delete %q: pending requests: %v", name, err)
	} else {
		for _, g := range pending {
			if g.Connector == name {
				waiting = append(waiting, g.ID)
			}
		}
	}
	if err := s.ext.Connectors.DeleteConnector(r.Context(), name); err != nil && !errors.Is(err, connectors.ErrNotFound) {
		s.logger.Printf("connectors: delete %q: %v", name, err)
		http.Error(w, "could not delete", http.StatusInternalServerError)
		return
	}
	s.connectorRequestsWithdraw(r.Context(), requestOwner(r.Context()), waiting...)
	s.auditGrant(r.Context(), connectors.Grant{Connector: name}, "connector deleted by the operator; its grants were removed")
	s.broadcast(r.Context(), EventConnectorChanged, name)
	s.renderConnectorsContent(w, r, ui.ConnectorsContent{Notice: "Connector " + name + " deleted."})
}

// errGrantUnreadable is decideConnectorGrant's refusal when an approval's
// request could not be read (wrapping why: connectors.ErrNotFound for a
// missing one or another owner's — row-level security reads them the same).
var errGrantUnreadable = errors.New("the request could not be read")

// errRoleUncertain is decideConnectorGrant's refusal to APPROVE while the
// deciding owner's role could not be read (authz.Principal.RoleUncertain).
//
// 🔴 A FALLBACK ROLE MUST NEVER CHANGE STATE (principalFor). An unreadable
// admin acts as a member, for whom the GitHub App vanishes: the approval would
// be recorded against the stored token, and sharing it would retire every App
// standing grant for the connector and leave a stored-token one that revives
// when the App is removed. Refused instead — retrying once the role reads
// works; a denial changes no credential and is not refused.
var errRoleUncertain = errors.New("your role could not be read just now, so the request was not approved; try again")

// errConnectorMissing is decideConnectorGrant's refusal to approve a request
// for a connector that does not exist: the operator's answer to that is a
// credential, entered on the Connectors tab (handleConnectorCreate).
type errConnectorMissing struct{ name string }

func (e errConnectorMissing) Error() string {
	return "connector " + e.name + " does not exist; enter a credential for it instead"
}

// errNoApprovalStores is connectorApprovalRefusal's answer on a server that
// serves no connector or agent store: nothing there could approve.
var errNoApprovalStores = errors.New("this server cannot approve connector requests")

// connectorApprovalRefusal is why the owner may not approve grant g under ctx,
// or nil: its connector does not exist (errConnectorMissing), or
// refuseGrantApproval refuses it. decideConnectorGrant asks it before an
// approval, and the request's push asks it to decide whether to offer a
// phone's Approve (connectorRequestNotification), so the push offers Approve
// only when, as it is sent, the decision behind it could approve (the tap is
// still decided at the tap). It FAILS CLOSED: an unreadable agent is a
// refusal, and so is a server with no connector or agent store to ask (the
// push then offers Deny alone, and never dereferences a store it lacks).
func (s *Server) connectorApprovalRefusal(ctx context.Context, g connectors.Grant) error {
	if s.ext.Connectors == nil || s.ext.Agents == nil {
		return errNoApprovalStores
	}
	if _, err := s.ext.Connectors.GetConnector(ctx, g.Connector); err != nil {
		return errConnectorMissing{name: g.Connector}
	}
	return s.refuseGrantApproval(ctx, g)
}

// decideConnectorGrant is THE operator decision on pending connector request
// id: the Connectors tab's Approve / Deny (decideConnectorRequest) and a
// mirrored session's connector_request_decide (connector_decide_tools.go) both
// take it, so the grant, its credential source, the audit line and the nudge to
// open Connectors tabs are the same whichever door it came through. via is
// where it was made (the zero value: the tab). An agent learns the outcome the
// one way it learns a browser decision — its next connector_status /
// GET /agent/connectors/{name} read, or ccd's clone retry — so nothing is
// owed to it here.
//
// 🔴 UNDER THE DECIDER'S PRINCIPAL, WHICH ROW-LEVEL SECURITY MAKES THE GRANT'S
// OWNER: a user can read (and so decide) only grants on their own agents, so
// another owner's request is connectors.ErrNotFound, exactly as a missing one.
// For a member `github` is never the App here (connectors.WithVirtual's allow is
// githubapp.Admits: an admin, or a LISTED TEAM's acting principal): a member
// cannot approve their agent onto the App. A team's requests are decided here
// as the team, by a manager through teamAdminContext (team_connectors.go). Measured: an
// operator session cannot even read a member's grant
// (TestAMembersAgentGetsNoAppConnectorAndCannotBeApprovedOntoIt).
//
// 🔴 EXACTLY WHAT THE CARD GRANTS, NO WIDER: an approval is of the connector as
// it is configured (its hosts; for the App, a 1-hour token for the agent's own
// repository), recorded with the source it was about. There is no scope to
// narrow — the card offers none either.
//
// 🔴 AN APPROVAL IS SHARED (shareApproval, connector_standing.go): it becomes
// the owner's standing grant for its key, and the requests already waiting
// that it covers are approved in the same step. A denial is never shared.
func (s *Server) decideConnectorGrant(ctx context.Context, id int64, approve bool, via connectors.DecisionSource) (connectors.Grant, sharedApproval, error) {
	return s.decideConnectorGrantTTL(ctx, id, approve, via, 0)
}

// decideConnectorGrantTTL is decideConnectorGrant with the approver's time to
// live (connectors.ValidateGrantTTL): the approval expires after ttl, or after
// the agent's requested time to live when ttl is 0, or never when neither is
// set (connectors.PGStore.DecideGrantTTL).
//
// 🔴 AN EXPIRING APPROVAL IS NEVER SHARED: a time-boxed decision is about this
// agent, and a standing grant has no expiry, so sharing it would hand every
// other agent an approval that never ends. Its audit line names the expiry.
func (s *Server) decideConnectorGrantTTL(ctx context.Context, id int64, approve bool, via connectors.DecisionSource, ttl time.Duration) (connectors.Grant, sharedApproval, error) {
	if err := connectors.ValidateGrantTTL(ttl); err != nil {
		return connectors.Grant{}, sharedApproval{}, err
	}
	src, repo := "", ""
	if approve {
		if p, ok := authz.From(ctx); ok && p.RoleUncertain {
			return connectors.Grant{}, sharedApproval{}, errRoleUncertain
		}
		g, err := s.ext.Connectors.GetGrant(ctx, id)
		if err != nil {
			return connectors.Grant{}, sharedApproval{}, fmt.Errorf("%w: %w", errGrantUnreadable, err)
		}
		if err := s.connectorApprovalRefusal(ctx, g); err != nil {
			return g, sharedApproval{}, err
		}
		src = connectors.SourceFor(ctx, s.ext.Connectors, g.Connector)
		a, err := s.ext.Agents.Get(ctx, g.AgentID)
		if err != nil {
			return g, sharedApproval{}, fmt.Errorf("%w: %w", errGrantUnreadable, err)
		}
		// The repository this approval is FOR (connectors.Grant.Repo): the
		// agent's effective one now. A later change of an officer's `repo`
		// re-opens the grant (connectors.ReconcileGrant), as does a change of its
		// `read_repos` (the set, connectors.RepoScope; a reordering does not).
		repo = s.agentRepoScope(a)
		// For an internal_http connector it is the connector's destination
		// instead (connectors.GrantScope): a restart that points the name at
		// another service re-opens the approval.
		repo = connectors.GrantScope(ctx, s.ext.Connectors, g.Connector, repo)
	}
	var g connectors.Grant
	var err error
	if ttl == 0 {
		// The store applies the request's own time to live, if any
		// (DecideGrantFrom is DecideGrantTTL with none of the approver's).
		g, err = s.ext.Connectors.DecideGrantFrom(ctx, id, approve, "operator", src, repo, via)
	} else {
		g, err = s.ext.Connectors.DecideGrantTTL(ctx, id, approve, "operator", src, repo, via, ttl)
	}
	if err != nil {
		return g, sharedApproval{}, err
	}
	s.auditGrant(ctx, g, decisionDetail(approve, via)+expiryNote(g)+deviceDecisionNote(ctx))
	var shared sharedApproval
	if approve {
		shared = s.shareApproval(ctx, g, via) // never for an expiring one
	}
	// 🔴 ITS NOTIFICATION GOES WITH IT, and so do those of the requests the
	// shared approval approved: each would open a card already decided.
	settled := []int64{g.ID}
	for _, o := range shared.Approved {
		settled = append(settled, o.ID)
	}
	s.connectorRequestsWithdraw(ctx, requestOwner(ctx), settled...)
	// An officer's items the pending grant refused are settled now
	// (officer_connector_rerun.go, settleGrantBlocks): re-run on THE approval
	// of an officer's grant, settled without a re-run on its denial.
	s.goSettleGrantBlocks(ctx, g)
	s.broadcast(ctx, EventConnectorChanged, strconv.FormatInt(id, 10))
	return g, shared, nil
}

// decisionDetail is a decision's audit line: "approved" / "denied", and for a
// decision from a mirrored session where it came from — the host proven by its
// token, the session as the caller named it.
func decisionDetail(approve bool, via connectors.DecisionSource) string {
	verb := "denied"
	if approve {
		verb = "approved"
	}
	if via.ViaSession() {
		verb += " via MCP from " + via.String() + " (host proven by its mirror token; session as named by the caller)"
	}
	return verb
}

// expiryNote is the audit line's " (expires <time>)" for an approval that
// expires, "" for one that does not (and for a denial).
func expiryNote(g connectors.Grant) string {
	if g.Status != connectors.StatusApproved || g.ExpiresAt == nil {
		return ""
	}
	return " (expires " + g.ExpiresAt.UTC().Format(time.RFC3339) + "; not shared)"
}

// approveTTLField is the request card's time-to-live select (ui
// connectorRequestCard): seconds, or empty for "as requested / none".
const approveTTLField = "ttl"

func (s *Server) decideConnectorRequest(w http.ResponseWriter, r *http.Request, approve bool) {
	if s.ext.Connectors == nil {
		http.Error(w, ConnectorsUnconfigured, http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	var ttl time.Duration
	if approve {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form", http.StatusBadRequest)
			return
		}
		if v := strings.TrimSpace(r.PostForm.Get(approveTTLField)); v != "" {
			n, perr := strconv.ParseInt(v, 10, 64)
			if perr != nil {
				s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: "The expiry must be a number of seconds."})
				return
			}
			ttl = ttlFromSeconds(n)
		}
	}
	g, shared, err := s.decideConnectorGrantTTL(r.Context(), id, approve, connectors.DecisionSource{}, ttl)
	var missing errConnectorMissing
	var poolWorker errPoolWorkerGitHubGrant
	switch {
	case errors.Is(err, connectors.ErrInvalid):
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: strings.TrimPrefix(err.Error(), connectors.ErrInvalid.Error()+": ")})
		return
	case errors.Is(err, errGrantUnreadable):
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: "That request no longer exists."})
		return
	case errors.Is(err, errRoleUncertain):
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: "Your role could not be read just now, so " +
			"the request was not approved. Try again."})
		return
	case errors.As(err, &poolWorker):
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: poolWorker.Error() + "."})
		return
	case errors.As(err, new(errOfficerConnector)):
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: err.Error() + "; the request was not approved."})
		return
	case errors.As(err, &missing):
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: "Connector " + missing.name +
			" does not exist; enter a credential for it instead."})
		return
	case errors.Is(err, connectors.ErrNotPending), errors.Is(err, connectors.ErrNotFound):
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: "That request was already decided."})
		return
	case err != nil:
		s.logger.Printf("connectors: decide %d: %v", id, err)
		http.Error(w, "could not record the decision", http.StatusInternalServerError)
		return
	}
	verb := "denied"
	if approve {
		verb = "approved"
	}
	notice := g.AgentName + " " + verb + " for " + g.Connector
	if approve && g.ExpiresAt != nil {
		notice += " until " + g.ExpiresAt.UTC().Format(time.RFC3339) + " (an expiring approval is not shared)"
	}
	s.renderConnectorsContent(w, r, ui.ConnectorsContent{Notice: notice + "." + shareNotice(shared)})
}

func (s *Server) handleConnectorApprove(w http.ResponseWriter, r *http.Request) {
	s.decideConnectorRequest(w, r, true)
}

func (s *Server) handleConnectorDeny(w http.ResponseWriter, r *http.Request) {
	s.decideConnectorRequest(w, r, false)
}

func (s *Server) handleConnectorRevoke(w http.ResponseWriter, r *http.Request) {
	if s.ext.Connectors == nil {
		http.Error(w, ConnectorsUnconfigured, http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	g, err := s.ext.Connectors.RevokeGrant(r.Context(), id, "operator")
	switch {
	case errors.Is(err, connectors.ErrNotPending), errors.Is(err, connectors.ErrNotFound):
		s.renderConnectorsContent(w, r, ui.ConnectorsContent{Error: "That grant was already ended."})
		return
	case err != nil:
		s.logger.Printf("connectors: revoke %d: %v", id, err)
		http.Error(w, "could not revoke", http.StatusInternalServerError)
		return
	}
	s.auditGrant(r.Context(), g, "revoked")
	// A revoked PENDING request no longer waits: its prompt goes. (An approved
	// one's went at its approval; sending it again closes nothing.)
	s.connectorRequestsWithdraw(r.Context(), requestOwner(r.Context()), id)
	s.broadcast(r.Context(), EventConnectorChanged, strconv.FormatInt(id, 10))
	s.renderConnectorsContent(w, r, ui.ConnectorsContent{Notice: g.AgentName + "'s access to " + g.Connector + " was revoked."})
}
