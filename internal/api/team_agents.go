package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// TEAM AGENTS, VISIBLE TO THE TEAM (team sharing phase 4, slice 4.4;
// docs/design/team-sharing.md). Since migration 0131 an agent a team owns is
// readable by the team's members through a door where a person is present
// (authz.Principal.TeamScope: the browser session, a paired phone). Until then
// every agent a person could see was their own, and the agent routes acted on
// "visible" as if it meant "mine". This file is what makes that no longer
// true safe:
//
//   - teamAgentRoutes: what a member may do on a team agent's routes, decided
//     once, in admit, for every route that names an agent;
//   - turnActingContext: a turn a member starts on a team agent runs as the
//     TEAM ACTING PRINCIPAL (its secrets, its tools' rows, its usage), after a
//     FRESH read of the member's role — so a removed member's queued message
//     is dropped, not sent;
//   - teamGatewayToolless: a team-owned gateway agent's turn carries no tools,
//     from every chat door (the answer-delivery door included);
//   - teamTurnHeader: the in-memory "typed by <name> (<role>)" line, so the
//     team chief knows who is speaking in its ONE SHARED ROOM.
// ---------------------------------------------------------------------------

// teamAgentRule is what a team member may do through one agent route, on an
// agent their team owns.
type teamAgentRule int

const (
	// teamAgentRead: any member (viewer and up) — row-level security decides
	// who sees the agent at all. Also every machine door (an API or hook
	// token, an agent's own), which carries no team memberships and so never
	// sees a team agent.
	teamAgentRead teamAgentRule = iota
	// teamAgentChat: a message to the agent — operator and up (plan §6: a
	// viewer reads the chat, tool output included, and cannot type).
	teamAgentChat
	// teamAgentManage: a MANAGER of the team, and no one below (slice 4.5).
	// The lifecycle — start, stop, delete, credential rotation — runs AS THE
	// TEAM through the manager's door (teamAdminContext, authz.ViaTeamAdmin),
	// after a fresh read of the manager's role: never on the member's own
	// credentials. This gate refuses an operator and a viewer at the door;
	// the handler's fresh read is the second check.
	teamAgentManage
	// teamAgentRefused: no member, at any role. Settings (model, name) are
	// not a team agent's to change here. New threads are refused because a
	// team chief has ONE shared room (operator decision 4).
	teamAgentRefused
	// teamAgentTerminal: the terminal's socket — an operator or above WITH A
	// FRESH SIGN-IN (stepup.Fresh; plan §6, slice 4.7). The shell is in a pod
	// that holds the team's credentials — on the server pool, the shared
	// Claude account's token — and every member who opens it can read them:
	// ACCEPTED under the team trust model ("team members have to trust each
	// other"; docs/chief.md), with credential rotation as the remedy. The
	// step-up bounds it to a person who just proved it is them.
	teamAgentTerminal
)

// teamAgentRoutes is EVERY route whose pattern names an agent ("agents/{") or
// one of its chat sessions ("agents/sessions/{"), with its rule. TestEveryAgentRouteHasATeamRule fails when routes.golden
// gains or loses one that is not here, so a new agent route is a decision,
// not a default.
var teamAgentRoutes = map[string]teamAgentRule{
	"GET /agents/{name}":                       teamAgentRead,
	"GET /agents/{name}/logs/stream":           teamAgentRead,
	"GET /agents/{name}/send":                  teamAgentRead, // the redirect back after a send
	"GET /agents/{name}/terminal":              teamAgentRead, // the page; its shell is the /ws below
	"GET /ui/agents/{id}/header":               teamAgentRead,
	"GET /ui/agents/{id}/status":               teamAgentRead,
	"GET /ui/agents/{name}/chat-context":       teamAgentRead,
	"POST /ui/agents/{name}/chat-presence":     teamAgentRead, // records the agent's OWNER only: a member's report changes nothing
	"GET /ui/agents/{name}/chat-log":           teamAgentRead,
	"GET /ui/agents/{name}/task":               teamAgentRead,
	"GET /ui/agents/{name}/open-button":        teamAgentRead, // the VIEWER's own pages of the agent (owner-only rows)
	"GET /ui/agents/{name}/session-pages":      teamAgentRead, // the same
	"GET /ui/agents/{name}/session-asks":       teamAgentRead, // the VIEWER's own asks of the agent (the store names the owner)
	"GET /api/agents/{name}/account-failovers": teamAgentRead, // machine door
	"GET /api/agents/{name}/messages":          teamAgentRead, // machine door
	"POST /api/agents/{name}/messages":         teamAgentRead, // machine door
	"DELETE /api/agents/{name}":                teamAgentRead, // machine door
	"GET /agents/{name}/ws":                    teamAgentChat,
	// Mark-read writes the session's ONE read state (chat_sessions.read_at), which
	// in the shared room is the team's, not the reader's: written by those who
	// write the room. A viewer is refused (their page's call is fire-and-forget).
	"POST /agents/sessions/{sid}/read":             teamAgentChat,
	"POST /agents/{name}/send":                     teamAgentChat,
	"POST /agents/{id}/start":                      teamAgentManage,
	"POST /agents/{id}/stop":                       teamAgentManage,
	"POST /agents/{id}/wake":                       teamAgentManage,
	"DELETE /agents/{id}":                          teamAgentManage,
	"POST /agents/{id}/credentials/rotate":         teamAgentManage,
	"GET /agents/{name}/terminal/ws":               teamAgentTerminal,
	"POST /agents/{id}/model":                      teamAgentRefused,
	"POST /agents/{id}/name":                       teamAgentRefused,
	"POST /agents/{id}/outcome/dismiss":            teamAgentRefused, // the owner's own chief only (a.OwnerID == the principal)
	"POST /agents/{id}/sessions":                   teamAgentRefused,
	"POST /agents/{id}/sessions/side":              teamAgentRefused,
	"POST /agents/{id}/sessions/fresh-primary":     teamAgentRefused,
	"POST /agents/{id}/sessions/primary-model":     teamAgentRefused,
	"POST /agents/{id}/sessions/{sid}/continue":    teamAgentRefused,
	"POST /agents/{id}/sessions/{sid}/fallback":    teamAgentRefused,
	"POST /agents/{id}/sessions/{sid}/switch-back": teamAgentRefused,
	"POST /agents/{id}/sessions/{sid}/default":     teamAgentRefused,
	"POST /agents/{id}/sessions/{sid}/archive":     teamAgentRefused,
	"POST /agents/{id}/sessions/{sid}/unarchive":   teamAgentRefused,
	"POST /agents/{id}/sessions/{sid}/rename":      teamAgentRefused,

	// A row's Stop on the chief's slots card (chief_slots_card.go): the card
	// is its owner's own (card.Owner == the reader) and lists its owner's own
	// chief's agents, so it is no door to a team's agent: a team manager stops
	// one from the agent's page (POST /agents/{id}/stop).
	"POST /asks/chief-slots/{ask}/agents/{id}/stop": teamAgentRefused,
	// …and its old address (asks_legacy.go).
	"POST /attention/chief-slots/{ask}/agents/{id}/stop": teamAgentRefused,
}

// TeamAgentViewerRefusal is what a team viewer is answered on a chat route.
const TeamAgentViewerRefusal = "this is a team agent: you can read its chat; writing to it needs a team operator or above"

// TeamAgentRouteRefusal is what any member is answered on a route a team agent
// does not take from a member in this release.
const TeamAgentRouteRefusal = "this is a team agent: a member cannot do that to it here (its settings are not changed here, " +
	"and a team chief has one shared conversation)"

// What a member is answered on a team agent's terminal (teamAgentTerminal).
const (
	TeamAgentTerminalOperator = "this is a team agent: its terminal opens for an operator or a manager of its team"
	TeamAgentTerminalStepUp   = "this is a team agent: opening its terminal needs a recent sign-in. Confirm it's you, then open it again"
)

// TeamAgentManagerOnly is what an operator or a viewer is answered on a team
// agent's lifecycle route (teamAgentManage).
const TeamAgentManagerOnly = "this is a team agent: only a manager of its team starts, stops, deletes it or rotates its credentials"

// refuseTeamAgentRoute answers 403 and reports true when r names an agent its
// principal's TEAM owns and the route's rule refuses the principal's role in
// it. Called by admit, after the principal is attached: one place for every
// agent route (teamAgentRoutes).
//
// It costs nothing for a principal with no team memberships on its door (no
// read): such a principal cannot see a team agent. An agent the principal
// cannot see, or does not exist, passes to the handler (its own 404, no
// oracle); any other read error is a 500 — the gate cannot decide, so it
// does not let the request through.
func (s *Server) refuseTeamAgentRoute(w http.ResponseWriter, r *http.Request) bool {
	refused, _ := s.teamAgentGate(w, r)
	return refused
}

// teamAgentChatSocket is the team agent's chat socket: the one teamAgentChat
// route a member holds OPEN, so admit registers it for the membership sweep
// (the composer's POST and mark-read end with their response).
const teamAgentChatSocket = "GET /agents/{name}/ws"

// teamAgentSocket is a member's socket on a team's agent that the door let
// through and admit registers for the membership sweep (teamAgentSocketOpen):
// the team, the cause it is ended with, and the refusal for a member whose
// fresh role no longer reaches it. team 0: nothing to register.
type teamAgentSocket struct {
	team    int64
	cause   error
	refusal string
}

// teamAgentGate is refuseTeamAgentRoute, and the member's socket on a team
// agent it let through — its terminal, or (Issue #724 round 1, F1) its chat
// socket — for admit to register (teamAgentSocketOpen); zero for anything
// else.
func (s *Server) teamAgentGate(w http.ResponseWriter, r *http.Request) (bool, teamAgentSocket) {
	none := teamAgentSocket{}
	rule, ok := teamAgentRoutes[r.Pattern]
	if !ok || rule == teamAgentRead || s.ext.Agents == nil {
		return false, none
	}
	ctx := r.Context()
	p, ok := authz.From(ctx)
	if !ok || p.All() || p.TeamScope() == "" {
		return false, none
	}
	var a agents.Agent
	var err error
	if name := r.PathValue("name"); name != "" {
		a, err = s.ext.Agents.GetByName(ctx, name)
	} else if id, perr := strconv.ParseInt(r.PathValue("id"), 10, 64); perr == nil {
		a, err = s.ext.Agents.Get(ctx, id)
	} else if sid, perr := strconv.ParseInt(r.PathValue("sid"), 10, 64); perr == nil {
		// A route naming only a chat session (mark-read): its agent's rule.
		var sess agents.ChatSession
		if sess, err = s.ext.Agents.GetSession(ctx, sid); err == nil {
			a, err = s.ext.Agents.Get(ctx, sess.AgentID)
		}
	} else {
		return false, none
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, none
	case err != nil:
		s.logger.Printf("team agents: %s: read the agent: %v", r.Pattern, err)
		http.Error(w, "could not load the agent", http.StatusInternalServerError)
		return true, none
	}
	if a.OwnerID <= 0 || a.OwnerID == p.UserID {
		return false, none
	}
	role, in := p.TeamScope().RoleIn(a.OwnerID)
	if !in {
		return false, none // not a team agent of theirs: row-level security decided
	}
	switch {
	case rule == teamAgentChat && role.AtLeast(authz.TeamOperator):
		if r.Pattern == teamAgentChatSocket {
			return false, teamAgentSocket{team: a.OwnerID, cause: errTeamChatClosed, refusal: TeamAgentViewerRefusal}
		}
		return false, none
	case rule == teamAgentManage && role == authz.TeamManager:
		return false, none
	case rule == teamAgentTerminal && role.AtLeast(authz.TeamOperator) && stepup.Fresh(ctx, s.stepUpNow()):
		return false, teamAgentSocket{team: a.OwnerID, cause: errTeamTerminalClosed, refusal: TeamAgentTerminalOperator}
	}
	msg := TeamAgentRouteRefusal
	switch rule {
	case teamAgentChat:
		msg = TeamAgentViewerRefusal
	case teamAgentManage:
		msg = TeamAgentManagerOnly
	case teamAgentTerminal:
		msg = TeamAgentTerminalOperator
		if role.AtLeast(authz.TeamOperator) {
			// The role is enough; the sign-in is not recent.
			w.Header().Set("X-Muster-Step-Up", "required")
			msg = TeamAgentTerminalStepUp
		}
	}
	http.Error(w, msg, http.StatusForbidden)
	return true, none
}

// TeamAgentTerminalWhy is the confirm dialog's sentence on a team agent's
// terminal page (handleAgentTerminalPage).
func TeamAgentTerminalWhy() string {
	return "Opening a team agent's terminal needs a sign-in from the last " + stepup.WindowText() + "."
}

// memberOnTeamAgent reports whether ctx is a PERSON acting on agent a, which
// they do not own. Under row-level security (0131) the only agent a person can
// see and not own is one of their teams' agents. A row that carries no owner
// (a store that does not read the column), the owner's own principal, the
// team acting principal and System all answer false.
//
// 🔴 ONE PREDICATE for every place a member's request must not act on a team
// agent as if it were theirs: the turn's principal (turnActingContext), the
// one shared room (resolveTurnSession), the asks a message closes
// (addressAskerOnAccept), a task dismiss's teardown (dismissTask), the
// recently-viewed strip (recordAgentVisit) and the chief chat controls a
// member is never offered (chiefChatBarFor).
func memberOnTeamAgent(ctx context.Context, a agents.Agent) bool {
	p, ok := authz.From(ctx)
	return ok && !p.All() && !p.Team && a.OwnerID > 0 && p.UserID != a.OwnerID
}

// withAgentTeams marks each TEAM agent's card (cards[i] is list[i]'s) with
// its team: TeamOwner, the team's id, and Team, its display name — the
// sidebar draws the row in that team's group, the one its hosts' sessions are
// drawn in (ui's listEntry.team), and the switcher and the palette label it
// with its team. A team agent is one memberOnTeamAgent holds for, the one
// rule; a person's own agent is left unmarked.
func (s *Server) withAgentTeams(ctx context.Context, list []agents.Agent, cards []ui.AgentCardView) {
	var teams []int64
	for i, a := range list {
		if !memberOnTeamAgent(ctx, a) {
			continue
		}
		cards[i].TeamOwner = a.OwnerID
		if !slices.Contains(teams, a.OwnerID) {
			teams = append(teams, a.OwnerID)
		}
	}
	if len(teams) == 0 {
		return
	}
	names := s.teamNames(ctx, teams)
	for i := range cards {
		if o := cards[i].TeamOwner; o != 0 {
			cards[i].Team = names[o]
		}
	}
}

// ErrNotTheTeamRoom answers a member's message to a team agent that names a
// session other than the agent's one shared room.
var ErrNotTheTeamRoom = errors.New("this is a team agent: it has one shared conversation, and a message goes there, not to another of its threads")

// resolveTurnSession is the session a message typed to a (the composer's POST,
// the chat socket) is sent in. For the owner it is resolveSession's answer, as
// it always was. For a MEMBER on a team agent it is the agent's ONE SHARED
// ROOM (operator decision 4) — deliverySession: the chief's primary, any other
// agent's latest — and a session parameter naming any other session (an
// archived thread, a side chat, a plugin thread) is ErrNotTheTeamRoom. No
// parameter, or the room's own id, is the room.
//
// Reading another thread is not this: chat-log and the page read any session
// of a visible agent (teamAgentRead).
func (s *Server) resolveTurnSession(ctx context.Context, a agents.Agent, sessionParam string) (agents.ChatSession, error) {
	if !memberOnTeamAgent(ctx, a) {
		return s.resolveSession(ctx, a, sessionParam)
	}
	room, err := s.deliverySession(ctx, a)
	if err != nil {
		return agents.ChatSession{}, err
	}
	if id, perr := strconv.ParseInt(sessionParam, 10, 64); perr == nil && id > 0 && id != room.ID {
		return agents.ChatSession{}, ErrNotTheTeamRoom
	}
	return room, nil
}

// addressOnAcceptKey carries a member's deferred askerAddressedCard to chatTurn.
type addressOnAcceptKey struct{}

// addressAsker is "the person wrote to agent a: its open asks are answered"
// (askerAddressedCard) for the two chat doors, returning the ctx the turn runs on.
//
// For the owner it answers them NOW, exactly as before. For a MEMBER on a team
// agent it answers nothing here: the member's role is read again, fresh, when
// the turn is sent (turnActingContext), and a member removed — or made a
// viewer — while the message waited has it dropped. So the asks are answered
// only once that check has passed AND the runtime has taken the text
// (addressAskerOnAccept): a dropped message closes no asks. Once per message.
//
// card is the ask_owner card the text answers when the card itself sent it
// (its stored ask id), 0 for a message the person typed: the chief's asks
// close for that alone (askerAddressedCard, "Chief: never close").
func (s *Server) addressAsker(ctx context.Context, a agents.Agent, text string, card int64) context.Context {
	if !memberOnTeamAgent(ctx, a) {
		s.askerAddressedCard(ctx, attention.Asker{AgentID: a.ID}, text, card)
		return ctx
	}
	door := ctx
	var once sync.Once
	return context.WithValue(ctx, addressOnAcceptKey{}, func() {
		once.Do(func() { s.askerAddressedCard(door, attention.Asker{AgentID: a.ID}, text, card) })
	})
}

// addressAskerOnAccept is chatTurn's half of addressAsker, called AFTER the
// fresh role check: when ctx carries a member's deferred address, it runs on
// the first sign the runtime took the text — ccd's 103 (agents.WithTurnAccepted,
// chained to any callback ctx already carries) or the turn's first stream
// event. A busy refusal is neither, so an attempt that is refused and then
// dropped answers nothing; and it runs before any tool the turn calls, so an
// ask the turn itself raises is not answered by the message that started it
// (AnswerInSession closes only asks created before its statement).
func addressAskerOnAccept(ctx context.Context, emit agents.StreamEmit) (context.Context, agents.StreamEmit) {
	fire, ok := ctx.Value(addressOnAcceptKey{}).(func())
	if !ok {
		return ctx, emit
	}
	parent := ctx
	ctx = agents.WithTurnAccepted(ctx, func(acc agents.TurnAcceptance) {
		agents.MarkTurnAccepted(parent, acc)
		fire()
	})
	return ctx, func(ev agents.StreamEvent) {
		fire()
		if emit != nil {
			emit(ev)
		}
	}
}

// ErrNoLongerTeamOperator is a turn a member started on a team agent that is
// not sent because, when it came to be sent, the member was no longer an
// operator (or above) of the team: removed, or downgraded to viewer.
var ErrNoLongerTeamOperator = errors.New("not sent: you are no longer an operator of the team that owns this agent")

// turnActingContext is ctx for one turn of agent a. A turn a PERSON starts on
// an agent they do not own — under row-level security that is only a team's
// agent — runs as the TEAM ACTING PRINCIPAL (agentPrincipal through
// authz.ViaAgent: the agent acting as its owner), so its credentials
// (agents.Store.Secrets, owner-only), its usage row, its tools' rows and its
// stored reply are the team's, never the member's. Every other ctx (the
// owner's own, the team acting principal of a background door, System) is
// returned as is.
//
// 🔴 THE MEMBER'S ROLE IS READ AGAIN HERE, FRESH, ON EVERY ATTEMPT. chatTurn is
// called once per send attempt (chatTurnWhenFree), so a message queued behind
// a busy turn is re-checked when its turn comes: a member removed from the
// team — or made a viewer — while it waited gets ErrNoLongerTeamOperator and
// the message is not sent (plan §6). An unreadable account fails closed.
//
// 🔴 AND AGAIN AT THE MOMENT OF SENDING, UNDER A LOCK (the send fence). The
// read above happens BEFORE the turn's preparation (its usage row, its tools,
// its credential), and a removal that committed in between used to let the
// text through: a check-then-act, seen as TestARemovedMembersQueuedMessageIsDropped
// failing about 1 run in 40 under load (since #673). So the returned ctx also
// carries an agents.SendFence: immediately before each request of the turn
// opens, the role is read again inside users.Store.HoldTeamRole, which holds
// the team's row until the runtime accepts the text (ccd's 103) or gives its
// verdict — but at most agents.SendFenceHoldCap after the request was
// written, and at most agents.SendFenceHoldMax after the hold was taken
// (operator decisions, #731 rounds 0 and 1: a membership change must not
// stall behind a member's turn, nor reach the statement timeout). Every
// membership change waits for the hold (lockTeam). A removal is therefore
// ordered wholly before the read (refused: ErrNoLongerTeamOperator), or after
// the runtime accepted the text, or — ⚠ the accepted residual — after a bound
// on any runtime whose 103 does not arrive within the cap (one that never
// sends it, or a ccd whose submit takes longer), when text already
// transmitted before the removal may still be delivered. TestARemovalBetweenTheRoleCheckAndTheSendDropsTheMessage,
// TestARemovalWaitsForAMembersSendInFlight and
// TestARemovalIsNotStalledByARuntimeThatSendsNo103 pin the three. The read
// above stays: it refuses before anything runs as the team.
func (s *Server) turnActingContext(ctx context.Context, a agents.Agent) (context.Context, error) {
	if !memberOnTeamAgent(ctx, a) {
		return ctx, nil
	}
	p, _ := authz.From(ctx)
	acct, err := s.accountOfChecked(ctx, p.UserID)
	if err != nil {
		return ctx, fmt.Errorf("not sent: your team role could not be read just now: %w", err)
	}
	if !operatesTeam(acct.Teams.RoleIn(a.OwnerID)) {
		return ctx, ErrNoLongerTeamOperator
	}
	tp, ok := s.agentPrincipal(ctx, a, authz.ViaAgent)
	if !ok || !tp.Team || tp.RoleUncertain {
		return ctx, fmt.Errorf("not sent: agent %q is not a team's (owner %d)", a.Name, a.OwnerID)
	}
	ctx = authz.WithPrincipal(ctx, tp)
	// UNCONDITIONAL: HoldTeamRole is on users.Store, so every store fences (a
	// nil store never gets here — accountOfChecked gives it no memberships).
	store, team, person := s.ext.Users, a.OwnerID, p.UserID
	ctx = agents.WithSendFence(ctx, func(fctx context.Context) (func(), error) {
		role, in, release, err := store.HoldTeamRole(fctx, team, person)
		if err != nil {
			return nil, fmt.Errorf("not sent: your team role could not be read just now: %w", err)
		}
		if !operatesTeam(role, in) {
			release()
			return nil, ErrNoLongerTeamOperator
		}
		return release, nil
	})
	if s.turnRoleChecked != nil {
		s.turnRoleChecked(a)
	}
	return ctx, nil
}

// operatesTeam is THE rule a member's turn on a team agent is sent under: an
// operator or above of the team (turnActingContext's two reads).
func operatesTeam(role authz.TeamRole, in bool) bool {
	return in && role.AtLeast(authz.TeamOperator)
}

// teamGatewayToolless reports whether a's turn must go out WITHOUT tools: a
// GATEWAY-kind agent a team owns (plan §3.1: gateway kind is not a team agent
// kind in phase 4). Its in-process tools would run under whatever principal
// the door brought — the team acting principal through the attention door
// (deliverAnswer → runDeliveredTurn → chatTurn), which turnPrincipal's team
// refusal never sees. An owner that cannot be read is treated as a team: a
// toolless turn is the safe side.
func (s *Server) teamGatewayToolless(ctx context.Context, a agents.Agent) bool {
	if agents.ResolveKind(a.Kind) != agents.KindGateway || a.OwnerID <= 0 {
		return false
	}
	if p, ok := authz.From(ctx); ok && !p.All() && p.UserID == a.OwnerID {
		return p.Team
	}
	acct, err := s.accountOfChecked(ctx, a.OwnerID)
	if err != nil {
		s.logger.Printf("agents: %s: read its owner %d: %v (its turn goes out without tools)", a.Name, a.OwnerID, err)
		return true
	}
	return acct.Team
}

// personNamer is the users store's one-row read of a person (users.PGStore.ByID).
type personNamer interface {
	ByID(ctx context.Context, id int64) (users.User, error)
}

// teamTurnHeader is the muster line a team agent's runtime is handed before
// what a member typed — "[muster] typed by <name> (<role>) in team <team>" —
// or "" when the turn is not a member's on a team agent. Rendered in memory
// only, as viewChiefTurnText's header is: the stored row is what was typed.
// The role is the one the member typed with (their request's memberships).
func (s *Server) teamTurnHeader(ctx context.Context, a agents.Agent, typedBy int64) string {
	if typedBy <= 0 || a.OwnerID <= 0 || typedBy == a.OwnerID {
		return ""
	}
	p, ok := authz.From(ctx)
	if !ok {
		return ""
	}
	role, in := p.TeamScope().RoleIn(a.OwnerID)
	if !in {
		return ""
	}
	name := "user " + strconv.FormatInt(typedBy, 10)
	if pn, ok := s.ext.Users.(personNamer); ok {
		if u, err := pn.ByID(ctx, typedBy); err == nil && strings.TrimSpace(u.DisplayName) != "" {
			name = u.DisplayName
		}
	}
	one := func(v string) string { return fence.Sanitize(strings.Join(strings.Fields(v), " ")) }
	team := s.teamNames(ctx, []int64{a.OwnerID})[a.OwnerID]
	return "[muster] typed by " + one(name) + " (" + string(role) + ") in team " + one(team) + "\n\n"
}

// turnPanelOwner is whose notification panel a turn of a is shown in: the
// agent's owner — on a team agent the team, never the member who typed — or,
// for a row that carries no owner (a store that does not read the column),
// the request's.
func turnPanelOwner(ctx context.Context, a agents.Agent) int64 {
	if o := agentOwnerID(a); o > 0 {
		return o
	}
	return requestOwner(ctx)
}
