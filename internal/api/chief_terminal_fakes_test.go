package api

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
)

// THE CHIEF'S SESSIONS AS THE LIVE DATABASE HELD THEM when the bug was diagnosed (agent 105,
// chat_sessions): the operator's report was read off exactly this set. Ids,
// keys and runtimes are the live rows'; nothing private is in them.
//
//	92   legacy (runtime "")           archived — ccd's original CLI, tmux `cc`
//	154  claude-code, the PRIMARY      a lane since the fresh primary
//	159  claude-code side chat         a lane
//	160  opencode side chat            no tmux pane
//	161  opencode side chat            THE ONE THE OPERATOR WAS ON
const (
	liveChiefID       = 105
	liveLegacySession = 92
	livePrimary       = 154
	liveSideClaude    = 159
	liveOpencodeOld   = 160
	liveOpencodeNewer = 161
)

var liveChiefSessions = map[int64]agents.ChatSession{
	liveLegacySession: {ID: liveLegacySession, AgentID: liveChiefID, SessionKey: "agent:chief:webchat"},
	livePrimary:       {ID: livePrimary, AgentID: liveChiefID, SessionKey: "agent:chief:webchat:1794631028366043016", Runtime: "claude-code", IsDefault: true},
	liveSideClaude:    {ID: liveSideClaude, AgentID: liveChiefID, SessionKey: "agent:chief:webchat:1795039087608949659", Runtime: "claude-code"},
	liveOpencodeOld:   {ID: liveOpencodeOld, AgentID: liveChiefID, SessionKey: "agent:chief:webchat:1795560103695715423", Runtime: "opencode", Model: "openrouter/deepseek/deepseek-v4.1-flash"},
	liveOpencodeNewer: {ID: liveOpencodeNewer, AgentID: liveChiefID, SessionKey: "agent:chief:webchat:1795911134435892133", Runtime: "opencode", Model: "openrouter/deepseek/deepseek-v4.1-flash"},
}

// chiefTermAgents is termAgents plus the chief and its sessions.
type chiefTermAgents struct{ termAgents }

func (c chiefTermAgents) GetByName(ctx context.Context, name string) (agents.Agent, error) {
	if name == "chief" {
		return agents.Agent{ID: liveChiefID, Name: "chief", Kind: agents.KindClaudeCode}, nil
	}
	return c.termAgents.GetByName(ctx, name)
}

func (chiefTermAgents) List(context.Context) ([]agents.Agent, error) {
	return []agents.Agent{{ID: liveChiefID, Name: "chief", Kind: agents.KindClaudeCode},
		{ID: 7, Name: "keen-wren", Kind: agents.KindClaudeCode}}, nil
}

// LastMessageByAgentIDs: the switcher's read of the listed agents; none.
func (chiefTermAgents) LastMessageByAgentIDs(context.Context, []int64) (map[int64]time.Time, error) {
	return nil, nil
}

func (chiefTermAgents) GetSession(_ context.Context, id int64) (agents.ChatSession, error) {
	if s, ok := liveChiefSessions[id]; ok {
		return s, nil
	}
	return agents.ChatSession{}, pgx.ErrNoRows
}

// ListSessions is the chief's chats latest first, as the live list was: the
// operator's opencode chat (161) newest, the primary (154) behind it.
func (chiefTermAgents) ListSessions(_ context.Context, agentID int64) ([]agents.ChatSession, error) {
	if agentID != liveChiefID {
		return nil, nil
	}
	var out []agents.ChatSession
	for _, id := range []int64{liveOpencodeNewer, livePrimary, liveOpencodeOld, liveSideClaude, liveLegacySession} {
		out = append(out, liveChiefSessions[id])
	}
	return out, nil
}

func (chiefTermAgents) LatestOrCreateSession(_ context.Context, agentID int64, _ string) (agents.ChatSession, error) {
	if agentID == liveChiefID {
		return liveChiefSessions[liveOpencodeNewer], nil // the chief's latest touched
	}
	return agents.ChatSession{}, errors.New("chiefTermAgents: no sessions for a non-chief")
}

// The 0030 half (agents.SessionRuntimeStore): primarySession reads it.
func (chiefTermAgents) DefaultSession(context.Context, int64, string) (agents.ChatSession, error) {
	return liveChiefSessions[livePrimary], nil
}
func (chiefTermAgents) CreateSessionOn(context.Context, int64, string, string, string) (agents.ChatSession, error) {
	return agents.ChatSession{}, errors.New("chiefTermAgents: creates nothing")
}
func (chiefTermAgents) SetDefaultSession(context.Context, int64, int64) error {
	return errors.New("chiefTermAgents: changes nothing")
}
func (chiefTermAgents) SessionByKey(_ context.Context, _ int64, key string) (agents.ChatSession, error) {
	for _, s := range liveChiefSessions {
		if s.SessionKey == key {
			return s, nil
		}
	}
	return agents.ChatSession{}, pgx.ErrNoRows
}

// chiefTerminalServer is terminalServer over chiefTermAgents.
func chiefTerminalServer(t *testing.T, prov Provisioner) (*Server, *httptest.Server) {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{
		Notes:           stubNotesStore{},
		Agents:          chiefTermAgents{},
		SessionLiveness: stubLiveness{},
		Provisioner:     prov,
	})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}
