package api

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/users"
)

// Team sharing phase 4, slice 4.4 (team_agents.go): the unit legs. The
// database legs (the role walk, the turn's principal and secret, the removed
// member's queued message) are team_agents_pg_test.go.

const (
	tsTeam     int64 = 900
	tsOperator int64 = 901
	tsViewer   int64 = 902
	tsOutsider int64 = 903
)

// tsUsers is a users.Store over fixed accounts: tsTeam is a team, the rest
// persons with their memberships in it.
type tsUsers map[int64]users.Account

func (u tsUsers) Role(_ context.Context, id int64) (authz.Role, error) {
	if a, ok := u[id]; ok {
		return a.Role, nil
	}
	return "", users.ErrNotFound
}

func (u tsUsers) Account(_ context.Context, id int64) (users.Account, error) {
	if a, ok := u[id]; ok {
		return a, nil
	}
	return users.Account{}, users.ErrNotFound
}

// HoldTeamRole is tsUsers' send fence read: the account's role in team, from
// the fixed map. 🔴 A FAKE: it LOCKS NOTHING (there is no database), so a
// test through tsUsers exercises the fence's read, never its lock — the lock
// is users.PGStore's, walked by team_agents_pg_test.go.
func (u tsUsers) HoldTeamRole(_ context.Context, team, person int64) (authz.TeamRole, bool, func(), error) {
	a, ok := u[person]
	if !ok {
		return "", false, func() {}, nil
	}
	role, in := a.Teams.RoleIn(team)
	return role, in, func() {}, nil
}

func newTSUsers() tsUsers {
	return tsUsers{
		tsTeam:     {Role: authz.RoleMember, Team: true},
		tsOperator: {Role: authz.RoleMember, Teams: tsIn(authz.TeamOperator)},
		tsViewer:   {Role: authz.RoleMember, Teams: tsIn(authz.TeamViewer)},
		tsOutsider: {Role: authz.RoleMember},
	}
}

// tsIn is the memberships of a person holding role in tsTeam.
func tsIn(role authz.TeamRole) authz.Memberships {
	m, err := authz.NewMemberships([]authz.Membership{{Team: tsTeam, Role: role}})
	if err != nil {
		panic(err)
	}
	return m
}

// personCtx is uid's browser session as admit builds it.
func personCtx(u tsUsers, uid int64) context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: uid, Role: authz.RoleMember, Via: authz.ViaSession, Teams: u[uid].Teams})
}

// tsAgents is an agents store whose List is exactly its rows (as a
// member's list reads under 0131's row-level security: their own agents AND
// their teams').
type tsAgents struct {
	stubAgentsStore
	mu   sync.Mutex
	rows []agents.Agent
	msgs []agents.ChatMessage
}

func (s *tsAgents) List(context.Context) ([]agents.Agent, error) {
	return append([]agents.Agent(nil), s.rows...), nil
}

func (s *tsAgents) LastMessageByAgentIDs(context.Context, []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

func (s *tsAgents) Get(_ context.Context, id int64) (agents.Agent, error) {
	for _, a := range s.rows {
		if a.ID == id {
			return a, nil
		}
	}
	return agents.Agent{}, pgx.ErrNoRows
}

func (s *tsAgents) AddChatMessage(_ context.Context, m agents.ChatMessage) (agents.ChatMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m.ID = int64(len(s.msgs) + 1)
	s.msgs = append(s.msgs, m)
	return m, nil
}

func teamChiefRow() agents.Agent {
	return agents.Agent{ID: 40, Name: agents.ChiefNameFor(tsTeam), DisplayName: ChiefDisplayName, OwnerID: tsTeam, Kind: agents.KindClaudeCode}
}

// chiefSwitchedOn is a chiefpref.Store in which every owner turned the chief on.
type chiefSwitchedOn struct{}

func (chiefSwitchedOn) Choice(context.Context, int64) (bool, bool, error) { return true, true, nil }
func (chiefSwitchedOn) SetEnabled(context.Context, int64, bool) error     { return nil }

// TestAMemberWithNoChiefIsNotHandedTheTeamsChief: since 0131 a member's list
// holds their team's chief. Two members must not be handed it:
//
//   - a member who switched the chief ON (a stored choice) and has no chief
//     of their own: chiefAgent answers ErrNoChief, not the team's chief;
//   - a member whose OWN chief has a higher id than the team's: chiefAgent
//     answers their own, not the lowest-id one labelled chief.
//
// CONTROL: under the TEAM ACTING PRINCIPAL the team's chief resolves (the
// seam phase 3's plugin delivery uses).
//
// 🔴 RED at origin/main 006bbe5c: both members were handed the team chief
// (lowest-id agent labelled chief among everything listed). A member with no
// chief AND no stored choice was already safe at main (chiefOn answered off:
// ErrChiefOff), which is why the stored choice is part of the fixture.
func TestAMemberWithNoChiefIsNotHandedTheTeamsChief(t *testing.T) {
	u := newTSUsers()
	store := &tsAgents{rows: []agents.Agent{teamChiefRow(),
		{ID: 41, Name: "keen-wren", DisplayName: "keen-wren", OwnerID: tsOperator, Kind: agents.KindClaudeCode}}}
	s := &Server{logger: log.New(io.Discard, "", 0), ext: Extensions{Agents: store, Users: u, ChiefPrefs: chiefSwitchedOn{}}}
	member := personCtx(u, tsOperator)
	if got, err := s.chiefAgent(member); err == nil || got.ID != 0 {
		t.Errorf("a member with the chief switched on and none of their own is handed %q (owner %d), %v; want ErrNoChief",
			got.Name, got.OwnerID, err)
	}
	teamCtx := authz.WithPrincipal(context.Background(), teamActingPrincipal(tsTeam, authz.ViaAgent))
	if got, err := s.chiefAgent(teamCtx); err != nil || got.ID != 40 {
		t.Errorf("control: under the team acting principal the chief is %q, %v; want the team's chief", got.Name, err)
	}
	store.rows = append(store.rows, agents.Agent{ID: 99, Name: agents.ChiefNameFor(tsOperator), DisplayName: ChiefDisplayName, OwnerID: tsOperator, Kind: agents.KindClaudeCode})
	if got, err := s.chiefAgent(member); err != nil || got.ID != 99 {
		t.Errorf("a member whose own chief (id 99) is newer than the team's (id 40) is handed %q, %v; want their own", got.Name, err)
	}
}

// TestHomeDoesNotOpenTheTeamsChief: `/` (homeTarget, primaryChief) opens the
// member's OWN chief — newer than the team's — never the team's, which their
// list holds since 0131.
//
// With NO chief of their own, home falls through to the member's own
// sessions only (TestHomeWithNoChiefOpensNoTeamAgent); falling back to a team
// chief is a later slice (plan §3.1's "home" fallback).
//
// 🔴 RED at origin/main 006bbe5c: home opened the team chief (lowest id).
func TestHomeDoesNotOpenTheTeamsChief(t *testing.T) {
	u := newTSUsers()
	store := &tsAgents{rows: []agents.Agent{teamChiefRow()}}
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Notes: stubNotesStore{}, Agents: store, Users: u, ChiefPrefs: chiefSwitchedOn{}})
	r := httptest.NewRequest("GET", "/", nil).WithContext(personCtx(u, tsOperator))
	store.rows = append(store.rows, agents.Agent{ID: 99, Name: agents.ChiefNameFor(tsOperator), DisplayName: ChiefDisplayName, OwnerID: tsOperator, Kind: agents.KindClaudeCode})
	if href, err := s.homeTarget(r, homeExcept{}); err != nil || !strings.Contains(href, agents.ChiefNameFor(tsOperator)) {
		t.Errorf("home is %q (%v); want the member's own chief %s, not the team's", href, err, agents.ChiefNameFor(tsOperator))
	}
}

// tsOutcomes is an agentoutcome.Store that records Told.
type tsOutcomes struct {
	agentoutcome.Store
	mu   sync.Mutex
	told []int64
}

func (o *tsOutcomes) Told(_ context.Context, id int64, _ *time.Time, _ time.Time) (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.told = append(o.told, id)
	return true, nil
}

// TestATeamOperatorOpeningATeamAgentSeesItsWait: a team agent waiting for its
// owner is "seen" (outcomeViewed: Told) when an operator of the team opens its
// page; a viewer's look (who cannot answer it) and an outsider's leave it owed.
// CONTROL: a person's own agent opened by its owner is seen.
//
// 🔴 RED at origin/main 006bbe5c: only requestOwner == owner counted, which no
// person ever is for a team.
func TestATeamOperatorOpeningATeamAgentSeesItsWait(t *testing.T) {
	u := newTSUsers()
	waiting := func(id, owner int64) agents.Agent {
		return agents.Agent{ID: id, Name: "w", OwnerID: owner, Outcome: agentoutcome.Waiting}
	}
	for who, c := range map[string]struct {
		uid   int64
		agent agents.Agent
		want  bool
	}{
		"the team's operator":       {tsOperator, waiting(50, tsTeam), true},
		"the team's viewer":         {tsViewer, waiting(50, tsTeam), false},
		"an outsider":               {tsOutsider, waiting(50, tsTeam), false},
		"control: a person, theirs": {tsOutsider, waiting(51, tsOutsider), true},
	} {
		rec := &tsOutcomes{}
		s := &Server{logger: log.New(io.Discard, "", 0), now: time.Now, ext: Extensions{Agents: &tsAgents{}, Users: u, Outcomes: rec}}
		s.outcomeViewed(personCtx(u, c.uid), c.agent)
		if got := len(rec.told) == 1; got != c.want {
			t.Errorf("%s opening the agent: seen %v; want %v", who, got, c.want)
		}
	}
}

// tsToolGateway records how many tools each turn carried, and whether it
// went out toolless.
type tsToolGateway struct {
	mu        sync.Mutex
	withTools []int
	toolless  int
}

func (g *tsToolGateway) Chat(context.Context, agents.Agent, string, string, func(string)) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.toolless++
	return "plain", nil
}

func (g *tsToolGateway) ChatWithTools(_ context.Context, _ agents.Agent, _, _, _ string, tools []agents.ToolDef, _ agents.ToolDispatch, _ agents.StreamEmit) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.withTools = append(g.withTools, len(tools))
	return "tooled", nil
}

// TestAnAnswerDeliveredToATeamGatewayAgentCarriesNoTools closes the gap carried
// from slice 4.1: answer delivery (deliverAnswer → runDeliveredTurn → chatTurn
// → turnTools) is a turn path turnPrincipal's team refusal never sees. A
// team-owned GATEWAY agent's delivered answer runs under the team acting
// principal (attentionPrincipal of a team) and must go out toolless. CONTROL:
// the same delivery to a person's gateway agent carries its tools.
//
// 🔴 RED at origin/main 006bbe5c: the team gateway agent's delivered turn
// carried the full worker tool set.
func TestAnAnswerDeliveredToATeamGatewayAgentCarriesNoTools(t *testing.T) {
	u := newTSUsers()
	for who, c := range map[string]struct {
		owner     int64
		wantTools bool
	}{
		"a team's gateway agent":            {tsTeam, false},
		"control: a person's gateway agent": {tsOperator, true},
	} {
		gw := &tsToolGateway{}
		s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
		s.UseExtensions(Extensions{Notes: stubNotesStore{}, Gateway: gw, Agents: &tsAgents{}, Users: u})
		a := agents.Agent{ID: 60, Name: "gw-agent", OwnerID: c.owner, Kind: agents.KindGateway, Status: agents.StatusRunning}
		ctx := s.attentionPrincipal(context.Background(), c.owner)
		if _, err := s.runDeliveredTurn(ctx, a, agents.ChatSession{ID: 1, SessionKey: "k"}, "the answer", nil); err != nil {
			t.Fatalf("%s: delivered turn: %v", who, err)
		}
		tooled := len(gw.withTools) == 1 && gw.withTools[0] > 0
		if tooled != c.wantTools {
			t.Errorf("%s: the delivered turn carried tools %v (toolless calls %d, tool counts %v); want tools %v",
				who, tooled, gw.toolless, gw.withTools, c.wantTools)
		}
	}
}

// TestEveryAgentRouteHasATeamRule is teamAgentRoutes' ledger: every route in
// routes.golden whose pattern names an agent ("agents/{") or one of its chat
// sessions ("agents/sessions/{": mark-read) has a rule, and
// every rule is a registered route. A new agent route fails here until someone
// decides what a team member may do through it.
func TestEveryAgentRouteHasATeamRule(t *testing.T) {
	b, err := os.ReadFile("testdata/routes.golden")
	if err != nil {
		t.Fatal(err)
	}
	registered := map[string]bool{}
	var named []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		registered[l] = true
		if strings.Contains(l, "agents/{") || strings.Contains(l, "agents/sessions/{") {
			named = append(named, l)
		}
	}
	if len(named) < 20 {
		t.Fatalf("instrument check FAILED: %d agent routes found in routes.golden", len(named))
	}
	for _, r := range named {
		if _, ok := teamAgentRoutes[r]; !ok {
			t.Errorf("UNCLASSIFIED agent route %s: add it to teamAgentRoutes (team_agents.go) with what a team member may do through it", r)
		}
	}
	for r := range teamAgentRoutes {
		if !registered[r] {
			t.Errorf("teamAgentRoutes lists %s, which is not a registered route", r)
		}
	}
}

// agentsListCallers is EVERY function in internal/api that calls
// Agents.List, with what its list means once 0131 shares team agents. It fails
// when the set grows OR shrinks: a new caller decides here whether it treats
// "every agent I can see" as "mine".
//
//   - own:     it filters to one owner itself (ownedBy, or OwnerID == owner).
//   - visible: it shows or matches every agent the viewer may see, team agents
//     included, on purpose — or uses the per-owner chiefPredicate.
//   - machine: it runs only under a principal that carries NO team
//     memberships (an agent's or a hook/API token's door, an officer, a
//     background loop, or System) — a team agent is in its list only when the
//     principal IS that team.
var agentsListCallers = map[string]string{
	"Server.startSleepPass":         "machine: the idle-agent sweep, System; each agent is stopped as its owner (reapPrincipal)",
	"Server.idleHolders":            "own: listed as the budget's owner, and only its agents that hold one of its slots",
	"Server.resolveOwnChief":        "own: resolveChief(ownedBy(list, requestOwner(ctx))); chiefAgent's and turnChief's one read",
	"Server.chiefOnFor":             "own: chiefOn reads ownedBy(list, owner)",
	"Server.accountChiefSection":    "own: chiefToggleAvailable / primaryChief over ownedBy(list, owner)",
	"Server.handleAccountChief":     "own: primaryChief(ownedBy(list, owner))",
	"Server.homeResolve":            "own: primaryChief(ownedBy(list, requestOwner(ctx))); its team entries only set the onboarding page's team bit",
	"Server.toolChiefRestart":       "own: resolveChief(ownedBy(list, owner)); on the mirror door, refused to a team token (teamHostTools)",
	"Server.reapplyComposeChief":    "own: ownedBy(list, owner)",
	"Server.liveOnTask":             "own: x.OwnerID == owner",
	"Server.mentionAsker":           "own: a.OwnerID == owner",
	"Server.replaceChief":           "own: by the owner's reserved slug ChiefNameFor(owner); hook-token door",
	"Server.ensureHostChiefRow":     "own: the reserved slug ChiefNameFor(owner) with a.OwnerID == owner (else refused), and shadowingChiefRefusal's a.OwnerID == owner",
	"Server.moveChiefToHost":        "own: the reserved slug ChiefNameFor(owner), refused unless old.OwnerID == owner, and shadowingChiefRefusal's a.OwnerID == owner",
	"Server.ownersContainerChief":   "own: the reserved slug ChiefNameFor(owner) with a.OwnerID == owner",
	"Server.agentsListEntries":      "visible: the sidebar lists team agents; primaryChief over ownedBy(list, viewer)",
	"Server.paletteTargets":         "visible: the palette searches team agents",
	"Server.mentionIndex":           "visible: a team agent's name is linked",
	"Server.sessionCards":           "own: ownedBy(list, requestOwner(ctx)) — a card only for the viewer's own agent",
	"Server.actorIsAgent":           "visible: a team agent's name is an agent's",
	"Server.agentIsChief":           "visible: chiefPredicate is per owner",
	"Server.askerIsChief":           "visible: chiefAsker is per owner (chiefPredicate); a team chief's asks are a chief's too",
	"Server.chiefAskerIDs":          "visible: the chief askers the store's pools name; the cap's own SQL keeps to the owner's asks",
	"Server.agentIsDeleteProtected": "visible: deleteProtection is per owner",
	"Server.agentPageCard":          "visible: chiefPredicate is per owner",
	"Server.outcomeIsChief":         "visible: chiefPredicate is per owner (outcome watchdog, System)",
	"Server.handleAPIAgentList":     "machine: GET /api/agents, hook and API tokens",
	"Server.AgentWatchdogPass":      "machine: System",

	// The automatic primary rollover's sweep.
	"Server.ChiefPrimaryRolloverPass": "machine: System, only to find the owners of chief-labelled rows; each is then resolved as its owner (chiefAgent)",

	"Server.stallFacts":             "machine: chief nudge sweep, per person, no teams",
	"Server.collectFleet":           "machine: the fleet report, an agent's tool",
	"Server.createPoolJobOnce":      "machine: worker pool jobs, agent and API tokens",
	"Server.liveSessions":           "machine: sessions_overview, an agent's tool",
	"Server.consumerUsageInstances": "machine: consumer usage principal",
	"Server.readFleetWith":          "own for the digest and a phone's summary (ownedBy); with MUSTER_FLEET_DIGEST off, fleet_list's agent set is as before the digest (every listed agent)",
	"Server.morningStuck":           "own: the morning report's failed agents (ownedBy)",
	"Server.focusSearchHistory":     "machine: an agent's tool",
	"Server.toolAgentsList":         "machine: an agent's tool; on the mirror door, refused to a team token (teamHostTools: an estate read)",
	"officerFleet.byName":           "machine: an officer's door",
	"focusSessions.Candidates":      "machine: the focus refresher, ViaFocus",
}

func TestEveryAgentsListCallerIsClassified(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				rt := fn.Recv.List[0].Type
				if st, ok := rt.(*ast.StarExpr); ok {
					rt = st.X
				}
				if id, ok := rt.(*ast.Ident); ok {
					name = id.Name + "." + name
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "List" {
					return true
				}
				if x, ok := sel.X.(*ast.SelectorExpr); ok && x.Sel.Name == "Agents" {
					found[name]++
				}
				return true
			})
		}
	}
	if len(found) < 25 {
		t.Fatalf("instrument check FAILED: the walk found %d Agents.List callers: %v", len(found), found)
	}
	var unclassified, gone []string
	for fn := range found {
		if _, ok := agentsListCallers[fn]; !ok {
			unclassified = append(unclassified, fn)
		}
	}
	for fn := range agentsListCallers {
		if found[fn] == 0 {
			gone = append(gone, fn)
		}
	}
	sort.Strings(unclassified)
	sort.Strings(gone)
	if len(unclassified) > 0 {
		t.Errorf("UNCLASSIFIED Agents.List callers %v: since 0131 a member's list holds their teams' agents; "+
			"classify each in agentsListCallers (own / visible / machine), filtering with ownedBy if it means \"mine\"", unclassified)
	}
	if len(gone) > 0 {
		t.Errorf("agentsListCallers lists %v, which no longer call Agents.List: remove them", gone)
	}
}

// agentReadCallers is EVERY call in internal/api (outside tests) of the other
// agent reads that can return a TEAM'S agent to a member since 0131 —
// Agents.Get, Agents.GetByName and Agents.AgentsByNoteIDs — keyed
// "<method> <function>", with what the caller does with what it reads.
// agentsListCallers is the same ledger for Agents.List. It fails when the set
// grows OR shrinks.
//
//   - own:     the agent it acts on is checked, or bound, to one owner — the
//     caller's (OwnerID == owner, the owner's reserved slug), or a row that is
//     itself owner-isolated (connector_grants is not in 0127's shared class, so
//     a grant's agent is its owner's), or a ledger read keyed on the caller.
//   - visible: it reads a team agent for a member, on purpose — and does NOT
//     act on it as the member: a read, a route teamAgentRoutes gates (admit), a
//     turn (chatTurn runs it as the team after the fresh role check,
//     turnActingContext), or an explicit memberOnTeamAgent refusal.
//   - machine: it runs only under a principal that carries NO team memberships
//     (an agent's, a hook/API/service token's, an officer's, a background loop,
//     System): a team agent is visible to it only when the principal IS the team.
var agentReadCallers = map[string]string{
	// The chief on a host (chief_host.go): the caller's own reserved slug,
	// never a team's (a team principal is refused before either).
	"GetByName Server.hostChiefOf": "own: ChiefNameFor(owner), and a.OwnerID == the mirror token's owner (else not bound); a team principal is refused first",
	// PR 5b: the restart reads the owner's own reserved slug as that owner
	// (the record's), and starts nothing unless a.OwnerID == owner.
	"GetByName Server.restartHostChief": "own: ChiefNameFor(owner) read as owner (hostDispatchPrincipal), a.OwnerID == owner, a chief_preferences row a team never has",
	// The phone's Continue on a held officer instance (phone_decisions.go).
	"GetByName Server.phoneRestart": "own: the held instance's name from the owner's own phone decision card, a.OwnerID == the card's owner (else refused); a team principal never answers such a card",

	// An officer's Needs-you "Show session" (officer_origin.go): a team
	// officer's instance is the team's agent, linked for a member who reads
	// the officer's page; the link is drawn only when the agent is the item
	// owner's officer's own instance, and nothing acts on it.
	"Get Server.officerOriginHref":       "visible: a team officer's instance is linked for a member reading its page (owner and instance name checked)",
	"GetByName Server.officerOriginHref": "visible: a team officer's instance is linked for a member reading its page (owner and instance name checked)",
	// focus_search (focus_tools.go): a focus hit's agent read for its own
	// repository, the hit's `repository` label (focus.RepoOf) — a read the
	// caller already sees the hit for; nothing acts on the row.
	"Get Server.toolFocusSearch":             "visible: a focus hit's agent read for its repository label only (read; nothing acts on it)",
	"AgentsByNoteIDs Server.dismissTask":     "visible: a member's dismiss leaves a team's linked agent running (memberOnTeamAgent)",
	"AgentsByNoteIDs Server.taskCardView":    "visible: the task card names its agent (read)",
	"AgentsByNoteIDs Server.taskCardViews":   "visible: the task cards name their agents (read)",
	"AgentsByNoteIDs Server.outcomeTaskDone": "machine: acts only when actor (refOriginFrom: an agent's own door) IS the task's agent",
	"AgentsByNoteIDs Server.apiAgentsByNote": "machine: GET /api/tasks, hook and API tokens",

	"Get Server.acceptEndSession": "own: ag.OwnerID == requestOwner(ctx)",
	"Get Server.askingAgentHref":  "own: a.OwnerID == owner",
	// A page's maker, for its owner's view (pages.go): only an agent of the
	// page's own owner — the viewer, whose page it is under row-level
	// security — is linked.
	"Get Server.pageSessionLink":             "own: a.OwnerID == p.OwnerID, the page's owner (the viewer)",
	"Get Server.pageMadeByChief":             "own: p.OwnerID == requestOwner(ctx) first, and a.OwnerID == p.OwnerID; a member reading a team's page is answered false with no read",
	"Get Server.approvalItems":               "own: a.OwnerID == requestOwner(ctx)",
	"Get Server.approveFromStanding":         "own: the grant is owner-isolated (connector_grants)",
	"Get Server.agentIsOfficer":              "own: a.OwnerID == owner, the owner of the push it decides (else false); it only routes that push through officerPushes, never acts on the row",
	"Get Server.decideConnectorGrantTTL":     "own: the grant is owner-isolated (connector_grants)",
	"Get Server.goSettleGrantBlocks":         "own: the decided grant's agent; the grant is owner-isolated (connector_grants)",
	"Get Server.handleConnectorGrantRerun":   "own: the approved grant's agent, read to know its officer; the grant is owner-isolated (connector_grants)",
	"Get Server.onPendingRefusal":            "own: the refused caller's own agent row (the connector door authenticated it), read to know its officer",
	"Get Server.kubeGrantsDescription":       "own: the grant is owner-isolated (connector_grants)",
	"Get Server.refuseGrantApproval":         "own: the grant is owner-isolated (connector_grants)",
	"Get Server.refusePoolWorkerGitHubGrant": "own: the grant is owner-isolated (connector_grants)",
	"Get Server.requestCardGrants":           "own: the grant is owner-isolated (connector_grants)",
	"Get Server.requestShares":               "own: the grant is owner-isolated (connector_grants)",
	"Get Server.shareApproval":               "own: the grant is owner-isolated (connector_grants)",
	"Get Server.stopChiefAgentOnComplete": "own: ChiefStartedAgent reads the start ledger for p.UserID (a member " +
		"never finds a team's start), and a.OwnerID == n.OwnerID",
	"Get Server.autostartStopForAnswer": "own: AutostartByAsk reads the auto-start ledger for p.UserID (a person's " +
		"plugins only), and ag.OwnerID == a.Owner on the ask's own task",
	"Get Server.awaitChiefRunning":  "own: the chief toolChiefRestart resolved (ownedBy); on the mirror door, refused to a team token (teamHostTools)",
	"Get Server.codexToolConfirmed": "own: the agent whose card its owner confirmed; codexCallContext refuses any but the admin's own",
	"Get Server.quiesceChief":       "own: the chief row its caller found for the owner (replaceChief: the owner's reserved slug, hook-token door; moveChiefToHost: refused unless old.OwnerID == owner)",
	"Get Server.deliverAnswer":      "machine: attentionPrincipal (the ask's owner); ag.OwnerID == a.Owner",
	// The route a proposing card asked for (ask_answer_authority.go): read as
	// the CARD'S owner (attentionPrincipal: a team card's is the team itself,
	// no member's memberships), kept only when chief.OwnerID == a.Owner, and
	// reached only after the approving answer passed proposalAnswerer (the
	// owner, or an operator or manager of the team now) and, for a member, a
	// fresh sign-in on that same request — a member's typed line's rule. It
	// routes as that chief, for that owner; it starts and stops nothing.
	"Get Server.makeProposedRoute":            "machine: attentionPrincipal (the card's owner); chief.OwnerID == a.Owner, after the owner's (or a fresh team operator's or manager's) approval",
	"Get Server.agentTail":                    "visible: a conversation's last messages (read)",
	"Get Server.askLogAttentionOpened":        "visible: the asking agent's repo for the ask log (read)",
	"Get Server.dispatchCardFor":              "visible: a dispatched agent's card (read)",
	"Get Server.focusHistoryVisible":          "visible: whether the subject is readable (read)",
	"Get Server.subjectNameOf":                "visible: names a visible agent (read)",
	"Get Server.handleAgentHeader":            "visible: GET /ui/agents/{id}/header (teamAgentRead)",
	"Get Server.handleAgentStatusIcon":        "visible: GET /ui/agents/{id}/status (teamAgentRead)",
	"Get Server.handleAgentModel":             "visible: POST /agents/{id}/model, refused to members (teamAgentRoutes)",
	"Get Server.handleAgentName":              "visible: POST /agents/{id}/name, refused to members (teamAgentRoutes)",
	"Get Server.handleAgentOutcomeDismiss":    "own: a.OwnerID == requestOwner(ctx), and the owner's chief",
	"Get Server.renameTargetFor":              "visible: session_rename's target; a team agent is refused by memberOnTeamAgent before anything acts on it",
	"GetByName Server.renameTargetFor":        "visible: session_rename's target by slug; a team agent is refused by memberOnTeamAgent before anything acts on it",
	"Get Server.agentLifecycleRoute":          "visible: POST /agents/{id}/start, a manager's only (teamAgentRoutes), run as the team (teamLifecycle)",
	"Get Server.handleAgentRotateCredentials": "own: read only when the prologue did not (a principal with no team memberships: its own agent or nothing)",
	"Get Server.lifecycleActingContext":       "visible: the lifecycle routes' prologue: a member on a team agent acts as the team after a fresh manager read (teamAdminContext), or not at all",
	"Get Server.handleAgentSessionCreate":     "visible: POST /agents/{id}/sessions, refused to members (teamAgentRoutes)",
	"Get Server.handleAgentSessionDefault":    "visible: POST /agents/{id}/sessions/{sid}/default, refused to members (teamAgentRoutes)",
	"Get Server.chiefFor":                     "visible: the chief chats' writes (side, fresh-primary, archive), refused to members (teamAgentRoutes)",
	"Get Server.handleDriftDismiss":           "visible: dismisses a name-drift notice (focus state, shared at operator); no lifecycle",
	"Get Server.teamAgentGate":                "visible: the team-agent route gate itself",
	"Get Server.deliverRouteAnswers":          "visible: a turn (chatTurn: as the team after the fresh role check)",
	"Get Server.deliverToChief":               "visible: a turn or a chief note (chatTurn: as the team after the fresh role check)",
	"Get Server.deliverRouteBatch":            "visible: a route_many digest turn (as deliverRouteAnswers': chatTurn as the team after the fresh role check)",
	"Get Server.relayRoute":                   "visible: the chief's name for a reply draft (read)",
	"Get Server.chiefPrimaryID":               "visible: the chief's primary session id (read)",
	"Get Server.phoneEpisodeDecision":         "visible: the name of a team's agent that asks, in its operator's own phone's summary (read)",
	"Get Server.episodeWho":                   "machine: session push, as the episode's owner",
	"Get Server.failoverJob":                  "machine: jobs (service token, jobPrincipal)",
	"Get Server.runJob":                       "machine: jobs (service token, jobPrincipal)",
	"Get Server.noteOutcomeToChief":           "machine: the outcome watchdog; chief.OwnerID == a.OwnerID",
	"Get Server.noteProposalToChief":          "machine: as the card's owner",
	"Get Server.outcomeWorkReported":          "machine: a pod's work report",
	"Get Server.replayAnswer":                 "machine: agent_dispatch, an agent's tool",
	"Get Server.sendNudgeTurn":                "machine: the chief nudge sweep",
	"Get Server.toolAgentDestroy":             "machine: an agent's tool; on the mirror door, refused to a team token (teamHostTools)",
	"Get Server.toolAgentReportDone":          "machine: an agent's tool",
	"Get Server.toolConnectorRequestDecide":   "machine: a mirrored session's tool (no team memberships); refused to a team token (teamHostTools)",
	"Get Server.toolConnectorRequestsList":    "machine: a mirrored session's tool (no team memberships); refused to a team token (teamHostTools)",
	"Get Server.askStartAgain":                "machine: the chief whose approval card is replaced, read as the card's owner; chief.OwnerID == old.Owner",
	"Get Server.withdrawLapsedCard":           "machine: the hold-lapse sweep, as the card's owner; chief.OwnerID == a.Owner",
	"Get Server.waitsAgain":                   "machine: a waiting message's agent, read as the row's owner (deliverWaiting); it returns whether it is being woken",
	"Get Server.startWanted":                  "machine: the wake sweep, as the agent's owner (reapPrincipal), on the row that sweep read",
	"Get Server.startedBy":                    "machine: the sleep sweep, as the agent's owner; chief.OwnerID == a.OwnerID",
	"Get Server.handleWaitingStartCancel":     "own: the chief of a waiting start whose OwnerID == requestOwner(ctx) was checked above; a note in its chat",
	"Get Server.deliverWaiting":               "machine: a waiting message's agent, read as the row's owner; a.OwnerID == the row's",
	"Get Server.endWaitingStart":              "machine: a waiting start's chief, read as the row's owner",
	"Get Server.retryDispatch":                "machine: a waiting start's chief, read as the row's owner; chief.OwnerID == the row's",
	"Get Server.jobWakes":                     "machine: the job queue, System; it wakes a sleeping agent and returns nothing read",
	"Get Server.handleAgentWake":              "visible: POST /agents/{id}/wake for a principal with no team (teamLifecycle read it otherwise); wakes a sleeping agent only",
	"Get Server.takesMessages":                "visible: whether an agent the caller already read may be sent a message (read)",
	"Get focusSessions.Visible":               "visible: whether a focus subject is readable (read)",
	"Get officerFleet.Reprompt":               "machine: an officer's door",
	"Get officerChatLanes.Home":               "machine: an officer's door (a chat lane's instance)",
	"Get Server.operatorChatSession":          "machine: the officer's own instance holding a person's chat, read as the officer's owner on the officer door (officerPrincipal: ViaOfficer carries no team memberships) and kept only when it is that officer's (officerOf); only its messages are returned — to the page's Chat tab (officer_chat_tab.go, a manager of the officer only) and to the owner's own chief (chief_officer_read)",
	"GetByName Server.runMessages":            "machine: the officer's own instance that ran one of its items (officer_items.ran_by), read as the officer's owner on the officer door (officerPrincipal) and kept only when it is that owner's and one of that officer's instance names (isOfficerInstance); only its own conversation's messages over the run are returned — to the page's Chat tab on that run, a manager of the officer only (openRun, officerChatAvailable)",

	"GetByName Server.pagesScopeRef":             "visible: the Pages list's session filter (?agent=, an agent's Pages tab) on an agent the member sees; its pages are read as the member (SessionPages, owner-only rows), so a team agent's are never listed",
	"GetByName Server.agentOfPath":               "visible: the Open button and the Pages and Asks tabs of an agent the member sees; its pages and asks are read as the member (owner-only rows; the asks store names the owner), so a team agent's are never listed",
	"GetByName Server.handleAgentChatLog":        "visible: GET /ui/agents/{name}/chat-log (teamAgentRead)",
	"GetByName Server.officerInstances":          "visible: a team officer's page links each instance agent's page to its members (a read; GET /officers/{officer}?owner=)",
	"GetByName Server.handleAgentDetail":         "visible: GET /agents/{name} (teamAgentRead)",
	"GetByName Server.handleAgentLogsStream":     "visible: GET /agents/{name}/logs/stream (teamAgentRead)",
	"GetByName Server.handleAgentSendAgain":      "visible: GET /agents/{name}/send, a redirect (teamAgentRead)",
	"GetByName Server.handleAgentTaskModal":      "visible: GET /ui/agents/{name}/task (teamAgentRead)",
	"GetByName Server.handleAgentTerminalPage":   "visible: GET /agents/{name}/terminal, the page (teamAgentRead)",
	"GetByName Server.handleChiefChatContext":    "visible: GET /ui/agents/{name}/chat-context (teamAgentRead)",
	"GetByName Server.handleChatPresence":        "visible: POST /ui/agents/{name}/chat-presence (teamAgentRead; records the agent's OWNER only)",
	"GetByName Server.handleAgentTerminalWS":     "visible: GET /agents/{name}/terminal/ws, a fresh operator or above only (teamAgentRoutes)",
	"GetByName Server.handleAgentSend":           "visible: chat at operator (teamAgentRoutes), the one room (resolveTurnSession), a turn as the team",
	"GetByName Server.handleAgentWS":             "visible: chat at operator (teamAgentRoutes), the one room (resolveTurnSession), a turn as the team",
	"GetByName Server.activeNotificationRows":    "visible: the panel's link to an active agent (read)",
	"GetByName Server.resolveAsker":              "visible: an agent's open asks, counted and filtered (read)",
	"GetByName Server.leaving":                   "visible: the page home leaves out (read)",
	"GetByName Server.teamAgentGate":             "visible: the team-agent route gate itself",
	"GetByName Server.teamChief":                 "visible: /teams/{id}/chief's status (read); its writes run as the team (teamAdminContext)",
	"GetByName Server.provisionChief":            "own: the owner's reserved slug ChiefNameFor(owner)",
	"GetByName Server.agentOwner":                "machine: System, an owner id for a nudge",
	"GetByName Server.notifyAgentRunning":        "machine: System, the status hook's push",
	"GetByName Server.namedJobAgent":             "machine: POST /api/jobs (service token)",
	"GetByName Server.handleAPIAgentFailovers":   "machine: GET /api/agents/{name}/account-failovers",
	"GetByName Server.handleAPIAgentMessages":    "machine: GET /api/agents/{name}/messages",
	"GetByName Server.handleAPIAgentRemove":      "machine: DELETE /api/agents/{name}",
	"GetByName Server.handleAPIAgentSendMessage": "machine: POST /api/agents/{name}/messages",
	"GetByName Server.ensureHostInstanceRow":     "machine: an officer's host; on a team host, the team officer's own row (the team acting principal is its owner)",
	"GetByName Server.officerHostCaller":         "machine: an officer's host; on a team host, the team officer's own row (the team acting principal is its owner)",
	"GetByName Server.toolAgentDestroy":          "machine: an agent's tool; on the mirror door, refused to a team token (teamHostTools)",
	"GetByName Server.toolEndSessionPropose":     "machine: an agent's tool",
	"GetByName consumerGatewayUsage.Read":        "machine: consumer usage principal",
	"GetByName gatewayTranscripts.Read":          "machine: an officer's door",
	"GetByName gatewayUsage.Read":                "machine: an officer's door",
	"GetByName officerFleet.Reprompt":            "machine: an officer's door",
	"GetByName officerChatLanes.instance":        "machine: an officer's door (a chat lane's instance)",
	"GetByName officerFleet.start":               "machine: an officer's door",
	"GetByName officerFleet.Stop":                "machine: an officer's door",
	"GetByName Server.teardownInstanceWith":      "machine: an officer's door (a deleted or moved DB-declared officer's instances, read as its owner)",
	"GetByName Server.autoHostOfRows":            "machine: an officer's door (the host an auto officer's instances run on, read as its owner)",

	// A task its chief judged or did nothing with (task_judged_route.go,
	// task_turn_ended.go): the chief the route or the event names, read as the
	// route's or the event's own owner, and acted on only for that owner's task
	// (toolTaskRouteAttention's ownersTask).
	"Get Server.boardJudgedRoute":      "machine: the chief a route names, read as the route's owner",
	"Get Server.boardUnansweredTask":   "machine: the chief a task event was handed to, read as the event's owner",
	"Get Server.taskCardChoiceRefusal": "machine: the chief that filed a task's card, read as the card's owner, for what it can do now",
	"Get Server.chiefTurnOver":         "machine: the chief a task event or message was handed to, read as its owner, for where it runs",
	"Get Server.messageTurnOver":       "machine: the chief a dropped message was handed to, read as its owner, for where it runs",
	"Get Server.taskTurnEnded":         "machine: the chief a task event was handed to, read as the plugin's owner, for where it runs",

	// The chief's slots card (chief_slots_card.go): every agent it reads is one
	// of the reader's OWN chief slots (the card is checked to be the reader's
	// by owner, and its agents are those its owner's budget listed).
	"Get Server.chiefSlotRowOf":       "own: an agent the reader's own card lists or the reader's own chief budget names (card.Owner == the reader)",
	"Get Server.handleChiefSlotsStop": "own: listed on the reader's own card AND in the reader's own chief budget, then stopped through teamLifecycle",
	"Get Server.listedRunning":        "own: the agents the reader's own open slots card lists, read only for their status",
	"Get Server.noteSlotFreedToChief": "own: the agent just stopped from the reader's own card; chief.OwnerID == a.OwnerID",
}

// TestEveryAgentReadCallerIsClassified is agentReadCallers' walk: every
// function calling Agents.Get, Agents.GetByName or Agents.AgentsByNoteIDs.
func TestEveryAgentReadCallerIsClassified(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				rt := fn.Recv.List[0].Type
				if st, ok := rt.(*ast.StarExpr); ok {
					rt = st.X
				}
				if id, ok := rt.(*ast.Ident); ok {
					name = id.Name + "." + name
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch sel.Sel.Name {
				case "Get", "GetByName", "AgentsByNoteIDs":
				default:
					return true
				}
				if x, ok := sel.X.(*ast.SelectorExpr); ok && x.Sel.Name == "Agents" {
					found[sel.Sel.Name+" "+name]++
				}
				return true
			})
		}
	}
	if len(found) < 80 {
		t.Fatalf("instrument check FAILED: the walk found %d agent-read callers: %v", len(found), found)
	}
	var unclassified, gone []string
	for k := range found {
		if _, ok := agentReadCallers[k]; !ok {
			unclassified = append(unclassified, k)
		}
	}
	for k, why := range agentReadCallers {
		if found[k] == 0 {
			gone = append(gone, k)
		}
		if c, _, _ := strings.Cut(why, ":"); c != "own" && c != "visible" && c != "machine" {
			t.Errorf("agentReadCallers[%q] is classed %q; want own, visible or machine", k, c)
		}
	}
	sort.Strings(unclassified)
	sort.Strings(gone)
	if len(unclassified) > 0 {
		t.Errorf("UNCLASSIFIED agent reads %v: since 0131 they can return a member's TEAM agent; classify each in "+
			"agentReadCallers (own / visible / machine), and a visible one must not act on it as the member", unclassified)
	}
	if len(gone) > 0 {
		t.Errorf("agentReadCallers lists %v, which no longer make that read: remove them", gone)
	}
}

// TestAMembersDismissLeavesTheTeamsAgentRunning: dismissTask tears down a
// task's linked agent (Provisioner.Destroy, under the caller's principal). A
// team MANAGER dismissing a team task must not: lifecycle on a team agent is
// refused to every member on every direct door (teamAgentRoutes), and the
// dismiss is not a side door to it. The task is still dismissed.
// CONTROLS: the member's own linked agent is torn down as before, and so is
// the team's agent when the TEAM ACTING PRINCIPAL (its own door: the idle
// reaper, an agent's token) dismisses the task — the guard is about who acts.
//
// 🔴 RED at 30a995ac: the manager's dismiss destroyed the team's worker.
func TestAMembersDismissLeavesTheTeamsAgentRunning(t *testing.T) {
	const (
		tsManager  int64 = 904
		teamWorker int64 = 70
		ownWorker  int64 = 71
		teamTask   int64 = 170
		ownTask    int64 = 171
	)
	u := newTSUsers()
	u[tsManager] = users.Account{Role: authz.RoleMember, Teams: tsIn(authz.TeamManager)}
	for who, c := range map[string]struct {
		ctx         context.Context
		task        int64
		wantDestroy int64 // 0: nothing torn down
	}{
		"a team manager, the team's task":   {personCtx(u, tsManager), teamTask, 0},
		"control: a person, their own task": {personCtx(u, tsManager), ownTask, ownWorker},
		"control: the team acting principal, the team's task": {
			authz.WithPrincipal(context.Background(), teamActingPrincipal(tsTeam, authz.ViaAgent)), teamTask, teamWorker},
	} {
		as := &chiefFixtureAgents{
			rows: []agents.Agent{
				{ID: teamWorker, Name: "team-otter", DisplayName: "worker", OwnerID: tsTeam, Status: agents.StatusRunning},
				{ID: ownWorker, Name: "own-otter", DisplayName: "worker", OwnerID: tsManager, Status: agents.StatusRunning},
			},
			links: map[int64]int64{teamTask: teamWorker, ownTask: ownWorker},
		}
		ns := &chiefFixtureNotes{}
		prov := &destroyRecorder{ch: make(chan int64, 8)}
		s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
		s.UseExtensions(Extensions{Agents: as, Notes: ns, Provisioner: prov, Users: u, SessionLiveness: stubLiveness{}})
		if err := s.dismissTask(c.ctx, c.task); err != nil {
			t.Fatalf("%s: dismiss: %v", who, err)
		}
		if got := ns.dismissed(); len(got) != 1 || got[0] != c.task {
			t.Errorf("%s: the task was not dismissed: %v", who, got)
		}
		got := destroyedWithin(prov, destroyWindow)
		var want []int64
		if c.wantDestroy != 0 {
			want = []int64{c.wantDestroy}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: Destroy(%v); want %v", who, got, want)
		}
	}
}
