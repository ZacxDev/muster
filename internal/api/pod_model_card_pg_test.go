package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
)

// THE CLUSTER MODEL CARD (pod_model_card.go): a dispatch whose owner named no
// model is asked on a card muster builds from this deployment's configuration,
// never on options the chief writes.

// podCardModels is the fixture's MUSTER_CHIEF_DISPATCH_MODELS.
var podCardModels = []string{"deepseek/deepseek-v4.1-flash", "openai/gpt-6-luna"}

// newPodCardFixture is a person's chief with both pod kinds, the two
// configured models, a catalogue holding them and one more model (the typed
// one), and the attention store the card is raised in.
func newPodCardFixture(t *testing.T) *hostFixture {
	t.Helper()
	f := newHostFixture(t, func(ext *Extensions) {
		ext.ModelCatalog = listCatalog{
			{ID: "deepseek/deepseek-v4.1-flash", Name: "DeepSeek: DeepSeek V4.1 Flash"},
			{ID: "openai/gpt-6-luna", Name: "OpenAI: GPT-6 Luna"},
			{ID: "vendor-t/typed-model-t9", Name: "Vendor T: Typed T9"},
		}
	})
	f.srv.ext.TaskRouting.DispatchModels = podCardModels
	return f
}

// podCardCall is the task-less call with no target: the owner's request.
func podCardCall(key string) map[string]any {
	return map[string]any{"prompt": "Tidy the docs folder.", "request_key": key, "owner_asked": true}
}

// podCardDone is podCardCall completed with the target and model chosen, in
// the chief's turn that the owner's answer starts (not their typed turn, so
// owner_asked is off: the card's hold is the say-so, as on the mirrored path).
func podCardDone(key, target, model string) map[string]any {
	c := podCardCall(key)
	c["owner_asked"] = false
	c["target"] = target
	if model != "" {
		c["model"] = model
	}
	return c
}

// TestTheClusterModelCardIsBuiltByMuster: in the owner's typed turn a call
// with no target and a request_key raises ONE card whose options are exactly
// the configured models, then "Claude Opus 5.5 (Claude pool)", then the typed
// id — and starts nothing; the same call again replays (no second card). Each
// answer, completed with the target and model it names, starts exactly one
// agent with that kind and model: a configured model on pod/gateway, the Claude
// pool choice on pod/claude-code pinned to claude-opus-5-5, a typed id on
// pod/gateway. A completion naming a model the owner did not choose is refused
// and starts nothing.
//
// RED at main: a call with no target was refused (the chief was told to offer
// models of its own), so no card was ever raised.
func TestTheClusterModelCardIsBuiltByMuster(t *testing.T) {
	wantOptions := "deepseek/deepseek-v4.1-flash (OpenRouter, recommended)|openai/gpt-6-luna (OpenRouter)|Claude Opus 5.5 (Claude pool)|" +
		"another OpenRouter model (type its id)"
	for _, c := range []struct {
		name, answer, target, model string
		wantKind, wantModel         string
	}{
		{"a configured model", "openai/gpt-6-luna (OpenRouter)", "pod/gateway", "openai/gpt-6-luna",
			agents.KindGateway, "openrouter/openai/gpt-6-luna"},
		{"the Claude pool", "Claude Opus 5.5 (Claude pool)", "pod/claude-code", "claude-opus-5-5",
			agents.KindClaudeCode, "claude-opus-5-5"},
		{"a typed id", "vendor-t/typed-model-t9", "pod/gateway", "vendor-t/typed-model-t9",
			agents.KindGateway, "openrouter/vendor-t/typed-model-t9"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newPodCardFixture(t)
			key := "pod-card-" + strings.ReplaceAll(c.name, " ", "-")
			f.ownerTurn(t, f.chief, f.owner, "Start an agent to tidy the docs.")
			text := f.callRaw(f.chief, agentDispatchTool, podCardCall(key))
			if !strings.Contains(text, `"held":true`) || strings.Contains(text, `"error"`) {
				t.Fatalf("no card: %s", text)
			}
			cs := f.cards(t)
			if len(cs) != 1 || strings.Join(cs[0].Options, "|") != wantOptions {
				t.Fatalf("the card: %+v\nwant options %s", cs, wantOptions)
			}
			if again := f.callRaw(f.chief, agentDispatchTool, podCardCall(key)); !strings.Contains(again, `"replayed":true`) || len(f.cards(t)) != 1 {
				t.Fatalf("the same call again: %s (%d cards)", again, len(f.cards(t)))
			}
			if n := len(f.ownersAgents(t)); n != 0 {
				t.Fatalf("%d agent(s) before the owner answered", n)
			}
			f.say(t, f.chief, "muster: your owner answered")
			f.tap(t, cs[0].ID, c.answer, authz.ViaSession)
			// A model the owner did not choose is refused, and starts nothing.
			wrong := podCardDone(key, "pod/gateway", "deepseek/deepseek-v4.1-flash")
			if c.target == "pod/gateway" && c.model == "deepseek/deepseek-v4.1-flash" {
				wrong = podCardDone(key, "pod/claude-code", "claude-opus-5-5")
			}
			if w := f.callRaw(f.chief, agentDispatchTool, wrong); !strings.Contains(w, "your owner chose") || len(f.ownersAgents(t)) != 0 {
				t.Fatalf("a completion with another model: %s (%d agents)", w, len(f.ownersAgents(t)))
			}
			done := f.callRaw(f.chief, agentDispatchTool, podCardDone(key, c.target, c.model))
			if strings.Contains(done, `"error"`) || strings.Contains(done, `"held":true`) {
				t.Fatalf("the completing call did not start: %s", done)
			}
			got := f.ownersAgents(t)
			if len(got) != 1 || got[0].Kind != c.wantKind || got[0].Model != c.wantModel {
				t.Fatalf("started %+v, want one %s agent on %q", got, c.wantKind, c.wantModel)
			}
		})
	}
}

// TestAGatedTaskWithNoTargetIsToldToAskNotToRepeat: on a GATED task a call
// with no target and a request_key raises no card (a card never releases a
// gate) — and its refusal must not send the chief back to the same call,
// which would loop: it says to ask the owner which model and then call with
// the target they name, in their typed turn. Nothing is held or started.
//
// RED before the fix: the refusal was agentDispatchNoTarget, whose sentence
// tells the chief to call again with no target and a request_key — the very
// call it had just made.
func TestAGatedTaskWithNoTargetIsToldToAskNotToRepeat(t *testing.T) {
	f := newPodCardFixture(t)
	n := f.fileGated(t, "rotate the staging keys")
	f.ownerTurn(t, f.chief, f.owner, "Start an agent on the staging keys task.")
	text := f.callRaw(f.chief, agentDispatchTool, map[string]any{"task_id": n.ID, "request_key": "pod-card-gated", "owner_asked": true})
	const want = "this task is gated, and a gate is released only by a call that names its target in your owner's typed turn: " +
		"ask your owner which model to run it with (with ask_owner, offering no model of your own), then, in their typed turn, " +
		"call agent_dispatch with the " +
		"target and model they name and owner_asked: true. Do not repeat this call without a target."
	if got := errorText(t, text); got != want {
		t.Fatalf("refusal %q\nwant %q", got, want)
	}
	if len(f.cards(t)) != 0 || f.holds(t) != 0 || len(f.ownersAgents(t)) != 0 {
		t.Fatalf("a gated task's no-target call raised %d card(s), %d hold(s), %d agent(s)", len(f.cards(t)), f.holds(t), len(f.ownersAgents(t)))
	}
}

// TestAClusterModelCardOutsideTheOwnersTurnIsFollowedByTheApprovalCard: a
// no-target call on the owner's task with NO owner_asked (not their typed turn)
// still gets muster's model card; its tap fills the model only, so the
// completing call raises the approval card for the whole request — nothing
// starts on the model tap alone. The typed id's option tapped with no id typed
// is refused with its own sentence.
func TestAClusterModelCardOutsideTheOwnersTurnIsFollowedByTheApprovalCard(t *testing.T) {
	f := newPodCardFixture(t)
	n := f.task(t, "tidy the docs")
	call := map[string]any{"task_id": n.ID, "request_key": "pod-card-untyped", "prompt": "Tidy the docs folder."}
	if text := f.callRaw(f.chief, agentDispatchTool, call); !strings.Contains(text, `"held":true`) {
		t.Fatalf("no card: %s", text)
	}
	cs := f.cards(t)
	if len(cs) != 1 {
		t.Fatalf("cards %+v", cs)
	}
	f.tap(t, cs[0].ID, "deepseek/deepseek-v4.1-flash (OpenRouter, recommended)", authz.ViaSession)
	done := map[string]any{"task_id": n.ID, "request_key": "pod-card-untyped", "prompt": "Tidy the docs folder.",
		"target": "pod/gateway", "model": "deepseek/deepseek-v4.1-flash"}
	text := f.callRaw(f.chief, agentDispatchTool, done)
	var out struct {
		Held   bool     `json:"held"`
		Blanks []string `json:"blanks"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || !out.Held || len(out.Blanks) != 1 || out.Blanks[0] != blankApprove {
		t.Fatalf("after the model tap: %s, want the approval card", text)
	}
	if got := f.agentsOn(t, n.ID); len(got) != 0 {
		t.Fatalf("the model tap alone started %d agent(s)", len(got))
	}

	// The typed-id option tapped with no id.
	g := newPodCardFixture(t)
	g.ownerTurn(t, g.chief, g.owner, "Start an agent to tidy the docs.")
	if text := g.callRaw(g.chief, agentDispatchTool, podCardCall("pod-card-typed-tap")); !strings.Contains(text, `"held":true`) {
		t.Fatalf("no card: %s", text)
	}
	g.say(t, g.chief, "muster: your owner answered")
	g.tap(t, g.cards(t)[0].ID, "another OpenRouter model (type its id)", authz.ViaSession)
	got := errorText(t, g.callRaw(g.chief, agentDispatchTool, podCardDone("pod-card-typed-tap", "pod/gateway", "openai/gpt-6-luna")))
	if got != "your owner wants another OpenRouter model than those listed: ask them for its id in the chat, then call "+
		"agent_dispatch with pod/gateway and that model" {
		t.Fatalf("the typed-id option tapped: %q", got)
	}
}
