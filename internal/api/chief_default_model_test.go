package api

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefusage"
)

// defaultModelAgents and defaultModelUsage count every read the default-model naming
// could make of the stores.
type defaultModelAgents struct {
	*rollAgents
	reads atomic.Int64
}

func (c *defaultModelAgents) ListChats(ctx context.Context, id int64) ([]agents.ChatListing, error) {
	c.reads.Add(1)
	return c.rollAgents.ListChats(ctx, id)
}

func (c *defaultModelAgents) Get(ctx context.Context, id int64) (agents.Agent, error) {
	c.reads.Add(1)
	return c.rollAgents.Get(ctx, id)
}

type defaultModelUsage struct {
	*rollUsage
	reads atomic.Int64
}

func (u *defaultModelUsage) LatestContext(ctx context.Context, id int64) (chiefusage.SessionContext, bool, error) {
	u.reads.Add(1)
	return chiefusage.SessionContext{Tokens: 1, Model: "claude-reported-model"}, true, nil
}

// 🔴 THE "+ NEW CHAT" MENU NAMES THE CHIEF'S OWN MODEL FROM CONFIGURATION
// ALREADY IN MEMORY, AND READS NO STORE TO DO IT (an audit decision: it read up
// to four usage rows on every draw). A gateway chief: its configured model; the
// admin's claude-code chief on the LLM proxy: the model the proxy pins it to;
// any other claude-code chief: nothing named ("Default model") — even when a
// turn has reported a model, which this never asks.
func TestTheNewChatMenuNamesTheChiefsModelFromConfigWithNoStoreRead(t *testing.T) {
	f := newRollFixture(t, 0)
	ag := &defaultModelAgents{rollAgents: f.ag}
	use := &defaultModelUsage{rollUsage: f.usage}
	f.s.ext.Agents, f.s.ext.ChiefUsage = ag, use
	cc := f.ag.chief
	cc.Kind = agents.KindClaudeCode
	if got := f.s.chiefDefaultModel(cc); got != "" {
		t.Errorf("a claude-code chief on its account: %q, want none named", got)
	}
	gw := cc
	gw.Kind, gw.Model = agents.KindGateway, "vendor-g/model-g"
	if got := f.s.chiefDefaultModel(gw); got != "vendor-g/model-g" {
		t.Errorf("a gateway chief: %q", got)
	}
	f.s.chiefLLM = &chiefLLMRuntime{model: "vendor-p/pinned-model-p"}
	admin := cc
	admin.OwnerID = 1
	if !ChiefLLMOwner(admin.OwnerID) {
		t.Fatal("fixture: owner 1 is not the chief LLM's owner")
	}
	if got := f.s.chiefDefaultModel(admin); got != "vendor-p/pinned-model-p" {
		t.Errorf("the admin's chief on the LLM proxy: %q", got)
	}
	// With a Claude subscription token (Compose turns the proxy on whatever
	// the credential), the chief runs on its subscription: nothing named.
	f.s.chiefLLM = &chiefLLMRuntime{model: "vendor-p/pinned-model-p", claudeToken: true}
	if got := f.s.chiefDefaultModel(admin); got != "" {
		t.Errorf("the admin's chief on its Claude token: %q, want none named", got)
	}
	f.s.chiefLLM = &chiefLLMRuntime{model: "vendor-p/pinned-model-p"}
	member := cc
	member.OwnerID = 77
	if got := f.s.chiefDefaultModel(member); got != "" {
		t.Errorf("a member's chief (not on the proxy): %q", got)
	}
	if n := ag.reads.Load() + use.reads.Load(); n != 0 {
		t.Errorf("%d store reads naming the default model, want 0", n)
	}
}
