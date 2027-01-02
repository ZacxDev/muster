package api

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/githubapp"
)

// chiefMCPToolList is the claude-code chief's WHOLE tool list over /mcp with
// every gate open (everyExtensionOn: what a deployment with the plugin
// interface, session focus, session and task routing with dispatch, the
// connector and flow stores and the attention queue gives it), in registry
// order. A literal on purpose: the chief's model carries this list on every
// turn, so a tool joining it, or one it was relieved of coming back, is a
// decision to make here and not a side effect.
var chiefMCPToolList = []string{
	"ask_owner", "connectors_list", "task_create_gated", "reply_draft", "plugin_message_settle", "routing_rule_propose", "fleet_list", "focus_search", "fleet_find", "sessions_overview",
	"session_context", "session_rename", "user_messages", "fleet_report", "route_to_session", "route_many", "call_invite", "task_route_attention", "task_forward", "agent_dispatch", "repos_list", "chief_slots_card",
	"attention_ask", "attention_wait", "attention_cancel", "tasks_list", "task_get", "task_comment", "task_set_status",
	"attention_list", "answer_session_question",
}

// mcpOnlyLedger are the registry's mcpOnly tools: on MCP, never offered to a
// gateway-runtime agent (route_many is always owner_asked, which every
// in-process call fails; call_invite needs the hq server's call, which only a
// Claude Code chief has, and refuses every in-process call).
var mcpOnlyLedger = []string{"route_many", "call_invite"}

// notChiefToolList are the registry's notChief tools: offered to every agent
// but the chief.
var notChiefToolList = []string{"agent_report_done", "connector_request", "connector_status", "postgres_query", "internal_http_request", "browser_flow_request", "browser_flow_status", "task_attach"}

func chiefAndWorkerServer(t *testing.T) (*Server, agents.Agent, agents.Agent) {
	t.Helper()
	s := everyExtensionOn(t)
	chief := agents.Agent{ID: 1, Name: "chief", OwnerID: 1}
	worker := agents.Agent{ID: 2, Name: "a-worker", OwnerID: 1}
	s.ext.Agents = listAgents{list: []agents.Agent{chief, worker}}
	// The outcome store, so agent_report_done (a notChief tool gated on it) is
	// in the registry the axis is measured over.
	s.ext.Outcomes = agentoutcome.NewPG(nil)
	return s, chief, worker
}

func toolNames(defs []agents.ToolDef) []string {
	var out []string
	for _, d := range defs {
		out = append(out, d.Name)
	}
	return out
}

// TestTheChiefsToolListIsPinned: the chief's /mcp tool list is exactly
// chiefMCPToolList; its gateway list is that plus the gateway-only tools; a
// worker is still offered every notChief tool; and the chief calling a notChief
// tool by name is refused (a worker's call is served: the pg tests, e.g.
// TestTheGatewayKindGetsTheConnectorToolsOnItsOwnPath).
func TestTheChiefsToolListIsPinned(t *testing.T) {
	s, chief, worker := chiefAndWorkerServer(t)
	ctx := context.Background()
	if got := toolNames(s.MCPToolDefsFor(ctx, chief)); !reflect.DeepEqual(got, chiefMCPToolList) {
		t.Errorf("the chief's /mcp tools (%d) = %v,\nwant exactly (%d) %v", len(got), got, len(chiefMCPToolList), chiefMCPToolList)
	}
	gw := toolNames(s.AgentToolDefsFor(ctx, chief))
	if want := append(append([]string(nil), gatewayOnlyLedger...), chiefMCPToolList...); len(gw) != len(want)-len(mcpOnlyLedger) {
		t.Errorf("the chief's gateway tools (%d) = %v, want the %d gateway-only plus the %d MCP ones less the %d MCP-only", len(gw), gw,
			len(gatewayOnlyLedger), len(chiefMCPToolList), len(mcpOnlyLedger))
	}
	for _, n := range mcpOnlyLedger {
		if slices.Contains(gw, n) {
			t.Errorf("the MCP-only %s is offered to a gateway chief, whose every call of it is refused", n)
		}
	}
	offered := map[string]bool{}
	for _, n := range toolNames(s.MCPToolDefsFor(ctx, worker)) {
		offered[n] = true
	}
	for _, n := range notChiefToolList {
		// Positive control: the worker IS offered it, so the chief's lack of it is
		// the axis and not a closed gate.
		if !offered[n] {
			t.Errorf("a worker is not offered %s", n)
		}
		if got := s.dispatchAgentTool(ctx, chief, n, "{}"); got != toolErr("%s is not one of your owner's chief agent's tools", n) {
			t.Errorf("the chief calling %s by name: %s", n, got)
		}
	}
	for _, n := range []string{"focus_refresh", "session_transcript"} {
		if got := s.dispatchAgentTool(ctx, chief, n, "{}"); got != toolErr("unknown tool %q", n) {
			t.Errorf("the removed %s answered the chief %s", n, got)
		}
	}
}

// TestTheChiefsMCPInstructionsNameNoToolItIsNotOffered: the initialize
// instructions the chief gets name none of the tools it was relieved of, and
// still carry the proxy recipe; a worker's still teach connector_request.
func TestTheChiefsMCPInstructionsNameNoToolItIsNotOffered(t *testing.T) {
	s, chief, worker := chiefAndWorkerServer(t)
	ctx := context.Background()
	in := s.mcpInstructionsFor(ctx, chief)
	for _, n := range append([]string{"focus_refresh", "session_transcript"}, notChiefToolList...) {
		if strings.Contains(in, n) {
			t.Errorf("the chief's MCP instructions name %s:\n%s", n, in)
		}
	}
	if !strings.Contains(in, ProxyRecipe("<connector>", "<host>")) || !strings.Contains(in, "connectors_list") {
		t.Errorf("the chief's MCP instructions lost the proxy recipe or connectors_list:\n%s", in)
	}
	if w := s.mcpInstructionsFor(ctx, worker); !strings.Contains(w, "connector_request") {
		t.Errorf("a worker's MCP instructions no longer teach connector_request:\n%s", w)
	}
}

// TestAWorkersMCPInstructionsSayWhereItsToolchainComesFrom: a claude-code
// worker whose pod has public egress is told, whole, that its tools come from
// Nix (`nix develop`, `nix shell nixpkgs#…`) and that a test needing a
// service the pod cannot run is CI's — the image carries no Go, make or
// python3. The chief's instructions do not carry it, nor do an egress-locked
// pool worker's (it cannot reach the public cache).
func TestAWorkersMCPInstructionsSayWhereItsToolchainComesFrom(t *testing.T) {
	s, chief, worker := chiefAndWorkerServer(t)
	ctx := context.Background()
	const want = "Build and test tools are not preinstalled: get them from Nix. In a repository with a flake.nix, " +
		"run `nix develop` (or `nix develop -c <command>`) for its own dev shell; otherwise " +
		"`nix shell nixpkgs#<package> … -c <command>` (e.g. nixpkgs#go nixpkgs#gnumake nixpkgs#python3). " +
		"Packages download from the public binary cache on first use."
	const push = "Tests that need a database or another service this pod cannot run (it has no root and no Docker) " +
		"run in the repository's CI: push your branch and read CI's result rather than reporting the missing service as a blocker."
	const noPush = "Tests that need a database or another service this pod cannot run (it has no root and no Docker) " +
		"cannot run here: name them in your report as not run, rather than as a blocker."
	withRepo := worker
	withRepo.Repo, withRepo.Kind = "example-org/widget", agents.KindClaudeCode
	// The note, then the CI clause: push only for an agent with a repository
	// on a deployment that lets it push.
	if w := s.mcpInstructionsFor(ctx, withRepo); !strings.Contains(w, want+" "+push) {
		t.Errorf("a worker with a repository is not told to push and read CI:\n%s", w)
	}
	if w := s.mcpInstructionsFor(ctx, worker); !strings.Contains(w, want+" "+noPush) || strings.Contains(w, "push your branch") {
		t.Errorf("a worker with no repository is told to push, or lacks the note:\n%s", w)
	}
	s.ext.GitHubApp = &listingApp{access: githubapp.AccessRead}
	if w := s.mcpInstructionsFor(ctx, withRepo); !strings.Contains(w, want+" "+noPush) || strings.Contains(w, "push your branch") {
		t.Errorf("read-only access: a worker with a repository is told to push (readOnlyCloseOut says never), or lacks the note:\n%s", w)
	}
	s.ext.GitHubApp = nil
	// The CI clause is publishesToGitHub's: a pool worker with a repository
	// (filed no github request) and an agent on a deployment with no
	// connector store (no way to push) are told the tests cannot run here.
	pooled := withRepo
	pooled.WorkerPool = "reviewers"
	if w := s.mcpInstructionsFor(ctx, pooled); !strings.Contains(w, want+" "+noPush) || strings.Contains(w, "push your branch") {
		t.Errorf("a pool worker with a repository is told to push, or lacks the note:\n%s", w)
	}
	conns := s.ext.Connectors
	s.ext.Connectors = nil
	if w := s.mcpInstructionsFor(ctx, withRepo); !strings.Contains(w, want+" "+noPush) || strings.Contains(w, "push your branch") {
		t.Errorf("no connector store: a worker with a repository is told to push, or lacks the note:\n%s", w)
	}
	s.ext.Connectors = conns
	if c := s.mcpInstructionsFor(ctx, chief); strings.Contains(c, "nix develop") {
		t.Errorf("the chief's MCP instructions carry the worker's toolchain note:\n%s", c)
	}
	// A worker of an egress-locked pool reaches no public host, so it is not
	// pointed at the public cache; a worker of another pool still is.
	locked := worker
	locked.WorkerPool = "locked-pool"
	open := worker
	open.WorkerPool = "open-pool"
	s.ext.PoolEgressLocked = func(a agents.Agent) bool { return a.WorkerPool == "locked-pool" }
	if w := s.mcpInstructionsFor(ctx, locked); strings.Contains(w, "nix develop") {
		t.Errorf("an egress-locked pool's worker is told to fetch from the public cache:\n%s", w)
	}
	if w := s.mcpInstructionsFor(ctx, open); !strings.Contains(w, want) {
		t.Errorf("control: an unlocked pool's worker lacks the toolchain note:\n%s", w)
	}
}
