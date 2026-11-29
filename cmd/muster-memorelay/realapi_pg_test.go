package main

import (
	"context"
	"io"
	"log"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/users"
)

// THE RELAY AGAINST THE REAL PLUGIN API: muster's own server and store over a
// real Postgres, the relay's real client, a fake listener and a recording
// agent gateway. What the stub in relay_test.go assumes — the listing's shape,
// keys once per agent, the fence — is what muster does.

type recordingGateway struct {
	mu     sync.Mutex
	texts  []string
	agents []int64
}

func (g *recordingGateway) Chat(_ context.Context, a agents.Agent, _, text string, _ func(string)) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.texts, g.agents = append(g.texts, text), append(g.agents, a.ID)
	return "noted", nil
}

func (g *recordingGateway) ChatWithTools(ctx context.Context, a agents.Agent, key, _, text string, _ []agents.ToolDef, _ agents.ToolDispatch, _ agents.StreamEmit) (string, error) {
	return g.Chat(ctx, a, key, text, nil)
}

func (g *recordingGateway) sent() ([]string, []int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.texts...), append([]int64(nil), g.agents...)
}

// TestTheRelayDeliversThroughTheRealPluginAPI: a turns plugin of the owner's,
// and two running claude-code agents — the owner's on the memo's repository,
// and another person's on the same repository. One tick hands the owner's
// agent ONE turn: muster's plugin-turn preface around the relay's cairn block,
// carrying both memos. The other person's agent is never listed nor sent
// anything. A second tick, and a restarted relay's, send nothing more.
func TestTheRelayDeliversThroughTheRealPluginAPI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	pool, err := db.Connect(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	sys := authz.System(ctx)
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	var owner, other int64
	for tag, u := range map[string]*int64{"owner": &owner, "other": &other} {
		if err := pool.QueryRow(sys, `INSERT INTO users (role, display_name) VALUES ('member', $1) RETURNING id`, "relay-"+tag+"-"+suffix).Scan(u); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		for _, id := range []int64{owner, other} {
			for _, q := range []string{`DELETE FROM plugin_turn_keys WHERE owner_id = $1`, `DELETE FROM plugin_turns WHERE owner_id = $1`,
				`DELETE FROM chat_messages WHERE agent_id IN (SELECT id FROM agents WHERE owner_id = $1)`,
				`DELETE FROM chat_sessions WHERE agent_id IN (SELECT id FROM agents WHERE owner_id = $1)`,
				`DELETE FROM agents WHERE owner_id = $1`, `DELETE FROM plugins WHERE owner_id = $1`,
				`DELETE FROM audit_log WHERE user_id = $1`, `DELETE FROM users WHERE id = $1`} {
				_, _ = pool.Exec(sys, q, id)
			}
		}
	})
	agent := func(owner int64, tag string) int64 {
		name := "relay-" + tag + "-" + suffix
		var id int64
		if err := pool.QueryRow(sys, `INSERT INTO agents (owner_id, name, namespace, display_name, status, kind, cc_account, repo)
			VALUES ($1, $2, $3, $2, 'running', 'claude-code', 'alpha', 'example/widgets') RETURNING id`, owner, name, agents.NamespaceFor("", name)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mine, theirs := agent(owner, "mine"), agent(other, "theirs")
	store := plugins.NewPG(pool)
	asOwner := authz.WithPrincipal(ctx, authz.Principal{UserID: owner, Role: authz.RoleMember, Via: authz.ViaSession})
	tok, _, err := store.CreatePlugin(asOwner, plugins.NewPlugin{Name: "memo-relay", Label: "Memo relay", DataScope: "none",
		Capabilities: []plugins.Capability{plugins.CapTurns}})
	if err != nil {
		t.Fatal(err)
	}

	gw := &recordingGateway{}
	srv := api.New(nil, api.AuthConfig{HookToken: "relay-real-api-hook-token-0123456789", UIPassword: "relay-real-api-pw"}, log.New(io.Discard, "", 0))
	srv.UseExtensions(api.Extensions{Agents: agents.NewPG(pool), Users: users.NewPG(pool), Plugins: store, Notes: notes.NewPG(pool), Gateway: gw})
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)

	client, err := NewMuster(hs.URL, tok, hs.Client())
	if err != nil {
		t.Fatal(err)
	}
	listed, err := client.Agents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range listed {
		if a.ID == theirs {
			t.Fatalf("muster listed another person's agent %d to the owner's plugin", theirs)
		}
	}
	src := newFakeSource()
	src.set("widgets", twoMemos(t)...)
	tick := func(r *Relay) {
		t.Helper()
		if err := r.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		srv.WaitForPluginDeliveries()
	}
	tick(NewRelay(client, src, nil, log.New(io.Discard, "", 0)))
	texts, ids := gw.sent()
	if len(texts) != 1 || ids[0] != mine {
		t.Fatalf("after one tick the gateway was sent %d turn(s) to %v; want 1 to the owner's agent %d", len(texts), ids, mine)
	}
	if !strings.HasPrefix(texts[0], "Plugin Memo relay: turn ") ||
		!strings.Contains(texts[0], "\n| muster memo relay: 2 cairn memo(s) for scope widgets, delivered to this agent once.") ||
		!strings.Contains(texts[0], "\n| |   subject: deploy freeze\n") || !strings.Contains(texts[0], "\n| |   subject: schema change landed\n") {
		t.Fatalf("the delivered turn is not muster's fence around the relay's block:\n%s", texts[0])
	}
	tick(NewRelay(client, src, nil, log.New(io.Discard, "", 0)))
	if texts, _ := gw.sent(); len(texts) != 1 {
		t.Fatalf("a second tick (a restarted relay) sent %d turns in all; want still 1", len(texts))
	}
}
