package authz

import (
	"context"
	"sort"
	"strings"
	"testing"
)

// carriesTeams is EVERY door a request principal can come through, and
// whether its database queries see the person's teams (TeamScope). It fails
// when requestVias grows or shrinks, so a new door must decide here whether a
// team's rows reach it (phase 2a of docs/design/team-sharing.md).
var carriesTeams = map[Via]bool{
	ViaSession:      true,  // the person, in the browser
	ViaToken:        false, // a personal API token: no team access (a team-scoped token may come later)
	ViaHook:         false, // the shared machine token (acts as user 1)
	ViaService:      false, // the service token (acts as user 1)
	ViaAgent:        false, // an agent of the person (their PERSONAL chief included): never the team's rows (decision 10)
	ViaConnect:      false,
	ViaRelay:        false,
	ViaRunner:       false,
	ViaPlugin:       false,
	ViaServerPlugin: false, // a server app acting for one person: that person's own rows only
	ViaMirrorHost:   false, // a host's token: team hosts are phase 2b
	ViaDevice:       true,  // a paired phone: a person signing an action
	ViaPageLink:     false,
	ViaSessionLink:  false, // a session share link: anonymous, as the session's owner
	ViaPreviewChat:  false, // a preview's chat token: a viewer, as the preview's owner, with no teams
	ViaQueue:        false, // the send queue's dispatcher
	ViaFocus:        false,
	ViaRoute:        false,
	ViaAttention:    false,
	ViaAsk:          false,
	ViaReap:         false,
	ViaOfficer:      false,
	ViaKickoff:      false,
	ViaAgentMessage: false,
	ViaHostDispatch: false,
	ViaJobQueue:     false,
	ViaHostJob:      false, // the job runner acts as one person; their teams' rows are not its
	ViaTeamAdmin:    false, // the team acting principal: a team is nobody's member
}

func TestEveryDoorSaysWhetherItCarriesTeams(t *testing.T) {
	var missing, stale []string
	for v := range requestVias {
		if _, ok := carriesTeams[v]; !ok {
			missing = append(missing, string(v))
		}
	}
	for v := range carriesTeams {
		if !requestVias[v] {
			stale = append(stale, string(v))
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("request doors with no carriesTeams entry (decide whether a team's rows reach each): %s", strings.Join(missing, ", "))
	}
	if len(stale) > 0 {
		t.Errorf("carriesTeams lists doors that are not request doors: %s", strings.Join(stale, ", "))
	}
	if len(requestVias) < 15 {
		t.Fatalf("requestVias has %d doors; the ledger is reading nothing", len(requestVias))
	}
	ms, err := NewMemberships([]Membership{{12, TeamOperator}})
	if err != nil {
		t.Fatal(err)
	}
	for v, want := range carriesTeams {
		got := Principal{UserID: 7, Role: RoleMember, Via: v, Teams: ms}.TeamScope()
		if (got == ms) != want || (!want && got != "") {
			t.Errorf("%s: TeamScope = %q; want teams carried = %v", v, got, want)
		}
	}
	if got := (Principal{Role: RoleAdmin, Via: ViaSystem, Teams: ms}).TeamScope(); got != "" {
		t.Errorf("System's TeamScope = %q; want none", got)
	}
}

// TestWithTeamReadCarriesOnlyThePrincipalsOwnTeams: the chief's page read
// (WithTeamRead) makes an agent-door principal's OWN memberships reach the
// database, and nothing else: the plain principal still carries none, a team,
// a scope-all and a missing principal come back unchanged, and no membership
// is added.
func TestWithTeamReadCarriesOnlyThePrincipalsOwnTeams(t *testing.T) {
	teams, err := NewMemberships([]Membership{{Team: 41, Role: TeamViewer}, {Team: 57, Role: TeamManager}})
	if err != nil {
		t.Fatal(err)
	}
	base := WithPrincipal(context.Background(), Principal{UserID: 9, Role: RoleMember, Via: ViaAgent, Teams: teams})
	if got := MustFrom(base).TeamScope(); got != "" {
		t.Fatalf("CONTROL: an agent door carries %q without WithTeamRead", got)
	}
	if got := MustFrom(WithTeamRead(base)).TeamScope(); got != teams {
		t.Fatalf("WithTeamRead: TeamScope %q, want %q", got, teams)
	}
	if got := MustFrom(base).TeamScope(); got != "" {
		t.Fatalf("WithTeamRead changed the parent context's principal: %q", got)
	}
	team := WithPrincipal(context.Background(), Principal{UserID: 41, Team: true, Role: RoleMember, Via: ViaAgent})
	if got := MustFrom(WithTeamRead(team)); got.TeamScope() != "" || got.teamRead {
		t.Fatalf("a team principal: %+v", got)
	}
	if got := MustFrom(WithTeamRead(System(context.Background()))); got.teamRead {
		t.Fatalf("scope-all: %+v", got)
	}
	if _, ok := From(WithTeamRead(context.Background())); ok {
		t.Fatal("WithTeamRead attached a principal to a context with none")
	}
}
