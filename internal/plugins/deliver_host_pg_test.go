package plugins

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/db"
)

// A CHIEF ON A HOST (DelivererConfig.HostTurn; three components PR 5b): its
// row runs on a machine (agents.Agent.RunsOnHost), stopped, with no token and
// nothing the gateway resolves, and its turn is a paste into its window.

// noResolveGateway resolves nothing and counts its turns: a host chief's
// delivery must reach neither.
type noResolveGateway struct {
	mu    sync.Mutex
	turns int
}

func (g *noResolveGateway) Resolve(context.Context, agents.Agent) (agentgateway.Target, error) {
	return agentgateway.Target{}, errors.New("no gateway here")
}

func (g *noResolveGateway) Turn(context.Context, agents.Agent, string, string, agents.StreamEmit) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.turns++
	return "a gateway reply", nil
}

// hostTurns records each HostTurn and answers err.
type hostTurns struct {
	mu  sync.Mutex
	err error
	// errFor, when set, answers per message instead of err.
	errFor func(message string) error
	sent   []string
	to     []int64
}

func (h *hostTurns) turn(_ context.Context, chief agents.Agent, message string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sent = append(h.sent, message)
	h.to = append(h.to, chief.ID)
	if h.errFor != nil {
		return h.errFor(message)
	}
	return h.err
}

func hostDeliverFixture(t *testing.T, host *hostTurns) (*PGStore, agents.Store, *noResolveGateway, *Deliverer, Plugin, agents.Agent) {
	t.Helper()
	return hostDeliverFixtureWithin(t, host, 0)
}

// hostDeliverFixtureWithin is hostDeliverFixture whose deliverer renders a
// host turn within limit bytes (DelivererConfig.HostTurnLimit).
func hostDeliverFixtureWithin(t *testing.T, host *hostTurns, limit int) (*PGStore, agents.Store, *noResolveGateway, *Deliverer, Plugin, agents.Agent) {
	t.Helper()
	s, _, dsn := pgStore(t)
	pool, err := db.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ag := agents.NewPG(pool)
	gw := &noResolveGateway{}
	cfg := DelivererConfig{Store: s, Agents: ag, Gateway: gw, Turn: gw.Turn, HostTurnLimit: limit}
	if host != nil {
		cfg.HostTurn = host.turn
	}
	d, err := NewDeliverer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, p := mustCreate(t, s, 2, "example-host-inbox")
	chief, err := ag.Create(session(2), agents.Agent{Name: "plg-host-chief", DisplayName: "chief", Status: agents.StatusStopped,
		Kind: agents.KindGateway, RunsOnHost: "host-juniper"})
	if err != nil {
		t.Fatal(err)
	}
	return s, ag, gw, d, p, chief
}

// TestAMessageToAChiefOnAHostIsItsHostTurn: a chief on a host — stopped, no
// token, unresolvable by the gateway — gets the fenced message through
// HostTurn, never the gateway's turn, and the message is delivered to that
// row; its transcript records the delivered message and no reply (the chief
// answers in its window).
func TestAMessageToAChiefOnAHostIsItsHostTurn(t *testing.T) {
	host := &hostTurns{}
	s, ag, gw, d, p, chief := hostDeliverFixture(t, host)
	m, _, _ := s.Submit(plugin(2), p.ID, msg("h-1"))
	if r := d.Deliver(plugin(2), p.ID, m.ID, chief); r.Outcome != OutcomeDelivered {
		t.Fatalf("Deliver = %+v; want delivered through the host turn", r)
	}
	if len(host.sent) != 1 || host.to[0] != chief.ID || !strings.Contains(host.sent[0], "<<<plugin-message untrusted nonce=") ||
		!strings.Contains(host.sent[0], "body of h-1") {
		t.Fatalf("host turns %q to %v; want the fenced message to the host chief", host.sent, host.to)
	}
	if gw.turns != 0 {
		t.Fatalf("the gateway took %d turns for a chief on a host", gw.turns)
	}
	got, _ := s.Message(plugin(2), m.ID)
	if got.Status != StatusDelivered || got.AgentID == nil || *got.AgentID != chief.ID {
		t.Fatalf("message after delivery = %+v", got)
	}
	pp, _ := s.Plugin(plugin(2), p.ID)
	msgs, _ := ag.ListChatMessages(plugin(2), *pp.ChiefSessionID)
	if len(msgs) != 1 || msgs[0].Role != "user" || msgs[0].Content != host.sent[0] {
		t.Fatalf("transcript %+v; want the delivered message alone", msgs)
	}
}

// TestAHostTurnThatTypedNothingLeavesTheMessageQueued: a HostTurn refused
// before anything was typed (agentgateway.NotSent) leaves the message queued,
// no chief named; one that may have typed it settles unconfirmed and is never
// sent again.
func TestAHostTurnThatTypedNothingLeavesTheMessageQueued(t *testing.T) {
	host := &hostTurns{err: &agentgateway.NotSent{Reason: agentgateway.UnsentBusy, Why: "the chief is busy"}}
	s, _, _, d, p, chief := hostDeliverFixture(t, host)
	m, _, _ := s.Submit(plugin(2), p.ID, msg("h-2"))
	if r := d.Deliver(plugin(2), p.ID, m.ID, chief); r.Outcome != OutcomePending || r.Reason != agentgateway.UnsentBusy {
		t.Fatalf("a busy chief: %+v; want pending busy", r)
	}
	if got, _ := s.Message(plugin(2), m.ID); got.Status != StatusQueued || got.AgentID != nil {
		t.Fatalf("after a busy chief: %+v; want queued, no chief", got)
	}
	host.err = errors.Join(errors.New("the host did not confirm"), errors.New("timeout"))
	if r := d.Deliver(plugin(2), p.ID, m.ID, chief); r.Outcome != OutcomeUnconfirmed {
		t.Fatalf("an unconfirmed paste: %+v; want unconfirmed", r)
	}
	if r := d.Deliver(plugin(2), p.ID, m.ID, chief); r.Outcome != OutcomeSettled || len(host.sent) != 2 {
		t.Fatalf("again after unconfirmed: %+v with %d host turns; want settled, none more", r, len(host.sent))
	}
}

// TestNoHostTurnNoDeliveryToAChiefOnAHost: without HostTurn (the opt-in off)
// a chief on a host is never delivered to, and the gateway is never asked.
func TestNoHostTurnNoDeliveryToAChiefOnAHost(t *testing.T) {
	s, _, gw, d, p, chief := hostDeliverFixture(t, nil)
	m, _, _ := s.Submit(plugin(2), p.ID, msg("h-3"))
	if r := d.Deliver(plugin(2), p.ID, m.ID, chief); r.Outcome != OutcomePending || r.Reason != "chief_on_host" {
		t.Fatalf("no HostTurn: %+v; want pending chief_on_host", r)
	}
	if gw.turns != 0 {
		t.Fatal("the gateway took a turn for a chief on a host")
	}
}
