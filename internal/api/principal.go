package api

import (
	"context"
	"net/http"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/users"
)

// This file is where every authentication wrapper turns "the credential
// checked out" into "this request acts as THIS user" (accounts PR 2/6).
//
// 🔴 admit IS THE ONLY REQUEST-PATH CALL SITE OF authz.WithPrincipal IN THE
// MODULE (the other is the send queue's dispatcher, queuedPrincipal, which
// runs with no request), AND EVERY require* WRAPPER HANDS ITS ADMITTED REQUEST TO
// next THROUGH IT. One
// function is one place to get the attach right; a wrapper that called next
// directly would reach its handler with no principal, which under row-level
// security is an empty board and a failing insert.
// TestEveryAuthenticatedRouteAttachesAPrincipal drives every route in
// routes.golden through its real wrapper and demands the principal (with the
// right Via) arrive at admit's hand-off; internal/authz's
// TestOnlyTheAuthWrappersCallAdmit pins the call-site ledger (type-resolved, so
// a method value or package-level alias of admit counts too).
//
// 🔴 THE PRINCIPAL IS ENFORCED (accounts PR 3a): internal/db sets Postgres's
// muster.uid from it on every acquire, and row-level security shows the request
// only that user's rows. Its ROLE is read from users.role (3b; roleOf). With
// one user every principal is still user 1, admin, and behaviour is unchanged.

// machineUserID is who the SHARED machine tokens (hook, service) act as: the
// admin, user 1 — no deployment needs otherwise; a person uses a personal token.
func machineUserID() int64 { return authz.OperatorUserID }

// sessionUserID is who a valid browser session on r acts as. The password mode
// has exactly one login, the operator's, so it is user 1 by construction; PR
// 4's GoTrue mode resolves it from the token's subject instead.
//
// sessionUserOverride is the seam that resolution will replace. TEST-ONLY
// today: nothing in production sets it, and it exists so the isolation walk
// (isolation_test.go) can hold a SECOND user's session — the one door that
// cannot otherwise act as anyone but the operator until PR 4.
func (s *Server) sessionUserID(r *http.Request) int64 {
	if s.sessionUserOverride != nil {
		return s.sessionUserOverride(r)
	}
	return authz.OperatorUserID
}

// agentOwnerID is who a request authenticated by an AGENT'S OWN token acts as:
// the agent's owner (agents.owner_id). Every per-agent door (requireAgentToken,
// requireConnectorAgent, requireRelayAgent) derives the user here.
//
// 🔴 ZERO IS "NOBODY", AND THE DOORS REFUSE IT (agentPrincipal) rather than
// guess. A row read from Postgres always carries its owner (NOT NULL); a zero
// can only come from a store that never read the column, and acting as user 1
// for it would hand the operator's rows to whatever that agent is.
func agentOwnerID(a agents.Agent) int64 { return a.OwnerID }

// agentByToken resolves a per-agent token to its agent row, for the three
// per-agent doors (requireAgentToken directly; requireConnectorAgent and
// requireRelayAgent through authenticateCallingAgent).
//
// 🔴 IT RUNS UNDER authz.System, AND THAT IS NOT A SHORTCUT: IT IS HOW THE
// OWNER IS LEARNED. No principal exists yet — the token IS the credential, and
// the row it names says who the request acts as. Under row-level security a
// lookup with no principal sees no rows, so without System every /agent/*,
// /connect/*, /mcp and relay request would 401 (accounts PR 2's top follow-up;
// TestEachAgentDoorWorksUnderRowLevelSecurity is the regression test). The
// System context is used for this ONE store call and is never handed on: the
// handler gets the request's own context, with the principal built from the
// row's owner. It is one entry in the System ledger
// (internal/authz/ledger_test.go).
func (s *Server) agentByToken(ctx context.Context, token string) (agents.Agent, error) {
	return s.ext.Agents.GetByHooksToken(authz.System(ctx), token)
}

// contentAuthorByToken resolves a host dispatch's content-author launch token
// (content_policies.go requireContentAuthor) to its live row, for the agent
// door of content sets. 🔴 UNDER authz.System FOR THIS ONE STORE CALL, as
// agentByToken: the token is the credential and the row it names says who the
// request acts as, so no principal exists yet to read it under. Nothing read
// is handed on but the row's owner, dispatch, host and task. One entry in the
// System ledger (internal/authz/ledger_test.go).
func (s *Server) contentAuthorByToken(ctx context.Context, ps *plugins.PGStore, token string) (plugins.HostContentAuthor, error) {
	return ps.ContentAuthorByToken(authz.System(ctx), token)
}

// agentPrincipal is the principal a request authenticated by agent a acts as,
// or false when the row names no owner (see agentOwnerID).
func (s *Server) agentPrincipal(ctx context.Context, a agents.Agent, via authz.Via) (authz.Principal, bool) {
	uid := agentOwnerID(a)
	if uid <= 0 {
		return authz.Principal{}, false
	}
	return s.principalFor(ctx, uid, via), true
}

// roleOf is the role user uid acts with, read from users.role (accounts PR
// 3b; until then every principal was admin by construction).
//
// 🔴 IT READS UNDER authz.System, FOR THE SAME REASON agentByToken DOES: it
// runs inside the wrappers, BEFORE the principal it completes exists. It reads
// one column of one row and hands nothing else on. System ledger entry.
//
// 🔴 EVERY FAILURE IS MEMBER, NEVER ADMIN. A read error, a missing row or an
// unknown role value acts with the LEAST privilege: the one branch on the role
// today is the approval relay, and a wrong "admin" files a stranger's prompt on
// the operator's phone, while a wrong "member" only sends a prompt back to the
// agent's own terminal.
//
// ⚠ WITH NO users STORE WIRED (unit tests over fakes) the operator — user 1 —
// is admin and everyone else is a member: the seeded row, without a database.
// internal/cmd/server always wires the store beside the database.
//
// It IS principalFor's role: the fallback is written once, there.
func (s *Server) roleOf(ctx context.Context, uid int64) authz.Role {
	return s.principalFor(ctx, uid, "").Role
}

// accountOfChecked is everything principalFor builds a principal from — the
// role, whether uid is a team, the person's team memberships — WITHOUT the
// member fallback: a failed read is returned.
//
// principalFor calls it and marks a failure as authz.Principal.RoleUncertain;
// see there for the rule that flag carries.
func (s *Server) accountOfChecked(ctx context.Context, uid int64) (users.Account, error) {
	if s.ext.Users == nil {
		if uid == authz.OperatorUserID {
			return users.Account{Role: authz.RoleAdmin}, nil
		}
		return users.Account{Role: authz.RoleMember}, nil
	}
	return s.ext.Users.Account(authz.System(ctx), uid)
}

// principalFor builds the request principal for a user admitted through via.
//
// 🔴 A ROLE THAT COULD NOT BE READ IS MEMBER, AND SAYS SO (RoleUncertain). The
// member fallback is least privilege for what a request may DO; it must not
// become a reason to CHANGE state. Every door builds its principal here, so
// the one rule — grant reconciliation never acts on a fallback role
// (connectors.ReconcileGrant) — holds on the session, route, agent and
// connector doors alike.
func (s *Server) principalFor(ctx context.Context, uid int64, via authz.Via) authz.Principal {
	a, err := s.accountOfChecked(ctx, uid)
	if err != nil {
		s.logger.Printf("principal: reading user %d's role: %v (acting as member, role uncertain)", uid, err)
		return authz.Principal{UserID: uid, Role: authz.RoleMember, Via: via, RoleUncertain: true}
	}
	if a.Team {
		return teamActingPrincipal(uid, via)
	}
	return authz.Principal{UserID: uid, Role: a.Role, Via: via, Teams: a.Teams, Guest: a.Guest}
}

// teamActingPrincipal is THE TEAM ACTING PRINCIPAL (team sharing phase 4,
// docs/design/team-sharing.md §2): team acting through via as itself —
// muster.uid is the team, role member, NO team memberships (muster.teams
// empty) and never scope "all". It is built here, once, by construction: a
// team row's role is always member (users_team_no_login) and a team is
// nobody's member, but the principal does not depend on the row saying so.
//
// authz.WithPrincipal accepts it only through authz's teamActingVias; every
// other door still refuses it (admit with a 403, a background site with
// WithPrincipal's panic). TestEveryPerOwnerPrincipalSiteIsTeamSafe walks every
// per-owner site with a team owner.
func teamActingPrincipal(team int64, via authz.Via) authz.Principal {
	return authz.Principal{UserID: team, Team: true, Role: authz.RoleMember, Via: via}
}

// TeamSignInRefusal is what every door but an agent's own token and a team
// host's (teamAgentDoors) answers a credential that resolves to a TEAM (users.kind =
// 'team'): a team owns things, and no one signs in as one
// (docs/design/team-sharing.md). admit answers it before the principal is
// attached; authz.WithPrincipal's panic is the backstop for any other caller.
const TeamSignInRefusal = "a team cannot sign in; sign in as a person"

// teamAgentDoors are the doors admit lets a TEAM through: an agent's own
// per-agent token — the agent self-service API and /mcp (requireAgentToken),
// the connector surface (requireConnectorAgent) and the approval relay
// (requireRelayAgent). Each builds its principal from the agent row's owner
// (agentPrincipal / principalFor over agentOwnerID), so a team here is a
// team-owned agent acting as its owner, through the team acting principal.
//
// And, since team sharing 2b.2, a TEAM HOST's mirror token (ViaMirrorHost:
// requireMirrorHostToken, POST /mirror/mcp and GET /mirror/host): the team is
// the token's owner, never a sign-in, and the MCP door serves a team token
// only teamHostTools (mirror_mcp.go) — opened in the same change as that
// ledger, since row-level security shows the team acting principal every
// team row.
//
// Every other door — a person's, a shared machine token's, a plugin's, a
// device's, a share link's — refuses a team.
//
// And, since team sharing 2b.3b, a TEAM VIEWER PLUGIN's token (ViaPlugin:
// requirePluginToken), which a manager mints on /teams/<id>/plugins: it is
// served the hand-off redeem and /self only (teamPluginRoutes), whatever
// capabilities its row claims — refused at the door before admit.
var teamAgentDoors = map[authz.Via]bool{authz.ViaAgent: true, authz.ViaConnect: true, authz.ViaRelay: true, authz.ViaMirrorHost: true,
	authz.ViaPlugin: true}

// AccountUnreadableRefusal is what every door answers when the request's
// account could not be read (admit: fail closed).
const AccountUnreadableRefusal = "your account could not be read just now; retry shortly"

// admit attaches p to the request and hands it to next. See the file header:
// it is the only way a wrapper may call next.
func (s *Server) admit(w http.ResponseWriter, r *http.Request, next http.HandlerFunc, p authz.Principal) {
	// 🔴 The browser listener admits only its own doors (browser_listener.go):
	// every machine door is refused there, on every route it guards.
	if s.refuseDoorOnBrowserListener(w, r, p.Via) {
		return
	}
	// 🔴 A browser session's write must come from muster's own pages: the
	// central origin check (cross_origin.go), first, so a refused request
	// reaches no handler. Bearer-admitted requests are not checked.
	// TestCrossOriginCookieWriteLedger walks every write route through it.
	if s.refuseCrossOriginCookieWrite(w, r, p) {
		return
	}
	// A plugin token opens the plugin door and nothing else (plugins.go).
	if s.refusePluginTokenElsewhere(w, r, p.Via) {
		return
	}
	// A preview chat token opens the chat's own routes and nothing else
	// (preview_chat.go).
	if s.refusePreviewChatTokenElsewhere(w, r, p.Via) {
		return
	}
	// A device credential opens the device tier and nothing else (devices.go).
	if s.refuseDeviceTokenElsewhere(w, r, p.Via) {
		return
	}
	// A credential that resolves to a team is refused at every door but a
	// team-owned AGENT's own token and a team HOST's (teamAgentDoors), where
	// the team is the row's owner, never a sign-in. This is the one place each
	// wrapper's principal passes (TestOnlyTheAgentDoorsAdmitATeam walks every
	// route through it).
	if p.Team && !teamAgentDoors[p.Via] {
		s.logger.Printf("principal: refused a %s credential that resolves to team %d", p.Via, p.UserID)
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": TeamSignInRefusal})
		return
	}
	// 🔴 FAIL CLOSED ON AN UNREADABLE ACCOUNT. When the users row could not be
	// read, principalFor's fallback cannot know the KIND either: Team false
	// there is a guess, and a guess must not admit a request that might be a
	// team's. So no request door hands on a RoleUncertain principal: it is a
	// retryable 503 (TestAnUnreadableAccountIsRefusedAtEveryDoor).
	if p.RoleUncertain {
		s.logger.Printf("principal: refused a %s request for user %d: the account could not be read", p.Via, p.UserID)
		w.Header().Set("Retry-After", "5")
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": AccountUnreadableRefusal})
		return
	}
	// 🔴 A GUEST ACCOUNT IS SERVED guestRoutes AND NOTHING ELSE
	// (session_guest.go), at every door: 404 for any other route.
	if s.refuseGuestElsewhere(w, r, p) {
		return
	}
	r = r.WithContext(authz.WithPrincipal(r.Context(), p))
	// A tap on a push: its record's first open (push_log.go). Here, where
	// every door's principal passes, so no route can serve a push's url
	// without it.
	s.notePushOpen(r, p)
	if s.principalProbe != nil {
		s.principalProbe(r)
	}
	// A route naming an agent the principal's TEAM owns is decided by the
	// route's team rule (team_agents.go teamAgentRoutes): one place for every
	// agent route, so a new one cannot forget it.
	refused, sock := s.teamAgentGate(w, r)
	if refused {
		return
	}
	// A route naming a page the principal's TEAM owns: its team rule
	// (team_pages.go teamPageRoutes), one place for every page route.
	if s.teamPageGate(w, r) {
		return
	}
	// A member's terminal or chat socket on a team's agent stays open only
	// while they are an operator of the team: registered for the membership
	// sweep, then read again (teamAgentSocketOpen).
	if sock.team > 0 {
		var done func()
		if r, done = s.teamAgentSocketOpen(w, r, sock); r == nil {
			return
		}
		defer done()
	}
	// A mirror route naming a TEAM host's entry (owner=) is decided by the
	// route's team rule (mirror_team_routes.go mirrorTeamRoutes): one place
	// for every mirror route. A member's view is aimed at the team's hub
	// entries and registered for the membership sweep (team_live.go).
	r, viewDone, ok := s.mirrorTeamGate(w, r)
	if !ok {
		return
	}
	if viewDone != nil {
		defer viewDone()
	}
	next(w, r)
}
