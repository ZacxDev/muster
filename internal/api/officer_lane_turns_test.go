package api

import (
	"bytes"
	"context"
	"log"
	"sync"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/officers"
)

// laneTurnStore is officerAgents with the officer chat store's session reads
// (agents.OfficerChatStore), enough for officerChatLanes.Turn.
type laneTurnStore struct {
	*officerAgents
}

func (s laneTurnStore) SessionByKeyAnyAgent(context.Context, string) (agents.ChatSession, error) {
	return agents.ChatSession{}, nil
}
func (s laneTurnStore) EnsureClaudeCodeSession(_ context.Context, agentID int64, key, title string) (agents.ChatSession, error) {
	return agents.ChatSession{ID: 61, AgentID: agentID, SessionKey: key, Title: title}, nil
}
func (s laneTurnStore) OfficerChatMarks(context.Context, int64) (agents.ChatLaneMarks, error) {
	return agents.ChatLaneMarks{}, nil
}
func (s laneTurnStore) SetOfficerChatMarks(context.Context, int64, agents.ChatLaneMarks) error {
	return nil
}
func (s laneTurnStore) EnsureChatLaneSecret(context.Context, int64) (string, error) {
	return "fixture-lane-secret-turn", nil
}
func (s laneTurnStore) SetAsideOfficerChat(context.Context, int64, string) (bool, error) {
	return false, nil
}

// inFlightGateway answers every chat turn, recording whether the turn's lane
// read as in flight to the LLM route while the turn ran.
type inFlightGateway struct {
	stubGateway
	s        *Server
	mu       sync.Mutex
	during   []bool
	gotAgent int64
}

func (g *inFlightGateway) Chat(_ context.Context, a agents.Agent, sessionKey, _ string, _ func(string)) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gotAgent = a.ID
	g.during = append(g.during, g.s.officerRT.laneTurns.inFlight(a.ID, sessionKey))
	return "a reply", nil
}

// TestAChatTurnIsInFlightForTheLLMRouteWhileItRuns: officerChatLanes.Turn
// counts its lane in flight (laneTurnSet) while the gateway runs the turn,
// and not before or after: the seam the LLM route reads a lane's headers by.
func TestAChatTurnIsInFlightForTheLLMRouteWhileItRuns(t *testing.T) {
	list, err := officers.Parse(`[{"id":"`+offA+`","hq_url":"http://hq.invalid/api/v1"}]`, func(k string) string {
		return map[string]string{officers.TokenEnvPrefix + officers.TokenEnvSuffix(offA): offATok}[k]
	}, "muster-agent-")
	if err != nil {
		t.Fatal(err)
	}
	inst := agents.Agent{ID: 4471, Name: officers.InstanceName(offA, 1), Kind: agents.KindClaudeCode, Status: agents.StatusRunning, OwnerID: 1, Namespace: "ns"}
	store := &officerAgents{rows: []agents.Agent{inst}}
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(&bytes.Buffer{}, "", 0))
	gw := &inFlightGateway{s: s}
	s.UseExtensions(Extensions{Agents: laneTurnStore{store}, Provisioner: stubProvisioner{}, Gateway: gw, SessionLiveness: stubLiveness{},
		Kinds: stubKinds{pick: "acct-one"}})
	if _, err := s.EnableOfficers(OfficersConfig{Officers: list, InstallSession: discardSession, NoUsageRun: true}); err != nil {
		t.Fatal(err)
	}
	key := officers.ChatSessionKey("c-88")
	if s.officerRT.laneTurns.inFlight(inst.ID, key) {
		t.Fatal("control: the lane reads in flight before any turn")
	}
	if _, err := (officerChatLanes{s: s}).Turn(context.Background(), list[0], 1, "c-88", "hello"); err != nil {
		t.Fatalf("Turn: %v", err)
	}
	gw.mu.Lock()
	during, agent := append([]bool(nil), gw.during...), gw.gotAgent
	gw.mu.Unlock()
	if len(during) != 1 || !during[0] || agent != inst.ID {
		t.Fatalf("during the turn: in flight %v for agent %d, want [true] for %d", during, agent, inst.ID)
	}
	if s.officerRT.laneTurns.inFlight(inst.ID, key) {
		t.Fatal("the lane still reads in flight after its turn ended")
	}
}
