package api

import (
	"context"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefusage"
)

// modelUsage is rollUsage with a model per session's latest turn.
type modelUsage struct {
	*rollUsage
	models map[int64]string
}

func (u *modelUsage) LatestContext(_ context.Context, id int64) (chiefusage.SessionContext, bool, error) {
	m, ok := u.models[id]
	return chiefusage.SessionContext{Tokens: 10, Model: m}, ok, nil
}

// The "+ New chat" menu NAMES the chief's own model: the model a chat opened
// on no model of its own last reported (the primary first, then the side
// chats) — never one a chat opened on a model of its own reported — and a
// gateway chief's configured model. "" when nothing has said.
func TestTheNewChatMenuNamesTheChiefsOwnModel(t *testing.T) {
	f := newRollFixture(t, 0)
	f.ag.chief.Kind = agents.KindClaudeCode
	f.ag.sessions = []agents.ChatSession{
		{ID: 500, AgentID: rollChiefID, SessionKey: "p", IsDefault: true},
		{ID: 501, AgentID: rollChiefID, SessionKey: "s1", Model: "sonnet", Runtime: agents.SessionRuntimeClaudeCode},
		{ID: 502, AgentID: rollChiefID, SessionKey: "s2", Runtime: agents.SessionRuntimeClaudeCode},
	}
	u := &modelUsage{rollUsage: newRollUsage(), models: map[int64]string{501: "claude-picked-model-1", 502: "claude-own-model-2"}}
	f.s.ext.ChiefUsage = u
	ctx := context.Background()
	// The primary has not reported; the side chat on a model of its own is
	// skipped; the default side chat's report names it.
	if got := f.s.chiefDefaultModel(ctx, f.ag.chief); got != "claude-own-model-2" {
		t.Errorf("default model %q, want the default chat's claude-own-model-2", got)
	}
	u.models[500] = "claude-own-model-3"
	if got := f.s.chiefDefaultModel(ctx, f.ag.chief); got != "claude-own-model-3" {
		t.Errorf("default model %q, want the primary's claude-own-model-3", got)
	}
	// Only chats on a model of their own have reported: nothing is named.
	u.models = map[int64]string{501: "claude-picked-model-1"}
	if got := f.s.chiefDefaultModel(ctx, f.ag.chief); got != "" {
		t.Errorf("default model %q, want none", got)
	}
	// A gateway chief: its configured model.
	gw := f.ag.chief
	gw.Kind, gw.Model = agents.KindGateway, "vendor-g/model-g"
	if got := f.s.chiefDefaultModel(ctx, gw); got != "vendor-g/model-g" {
		t.Errorf("gateway chief: %q", got)
	}
}
