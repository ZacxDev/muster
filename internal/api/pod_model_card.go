package api

import (
	"context"
	"slices"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/openaiprice"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE CLUSTER DISPATCH'S MODEL CARD: a pod dispatch whose owner named no model
// is asked on a card MUSTER BUILDS, never on options the chief writes (an
// operator report: dispatch suggested long-retired models, taken from the
// chief's own training). The no-target call (target "") with a request_key
// files a hold whose one blank is blankPodModel; its card offers, from the
// deployment's own configuration:
//
//   - each MUSTER_CHIEF_DISPATCH_MODELS model on pod/gateway (OpenRouter),
//   - agents.ClaudePoolDispatchLabel: pod/claude-code pinned to
//     agents.ClaudePoolDispatchModel, on the pool's accounts,
//   - Codex: pod/claude-code pinned to openaiprice.DefaultModel, where it is offered,
//   - the typed id: any other OpenRouter model, on pod/gateway,
//
// each only while its kind can start now. The owner's answer is bound as the
// mirrored path's model card is (completeHeld): the completing call must carry
// exactly the target and model the owner chose (or typed). A card filed in the
// owner's TYPED turn is their say-so too, as a typed call would be; one filed
// in any other turn is followed by the approval card, as any untyped start is.
// ---------------------------------------------------------------------------

// agentDispatchNoTargetGated refuses a no-target call on a GATED task: no card
// can release a gate, so the chief asks its owner and calls with the target
// they name, in their typed turn.
const agentDispatchNoTargetGated = "this task is gated, and a gate is released only by a call that names its target in " +
	"your owner's typed turn: ask your owner which model to run it with (with ask_owner, offering no model of your own), " +
	"then, in their typed turn, call agent_dispatch with the target and model they name and owner_asked: true. Do not " +
	"repeat this call without a target."

// blankPodModel is the pod model card's blank.
const blankPodModel = "pod-model"

// A pod model card's values: "<target>|<model>", or podTypedModel for the
// typed OpenRouter id, whose answer is the id the owner typed.
const (
	podChoiceSep  = "|"
	podTypedModel = "pod/gateway" + podChoiceSep + "?"
	// podCardQuestion is the card's question.
	podCardQuestion = "Which model should the new agent run?"
)

// podChoiceValue is a pod target and model as the card's values spell them: the
// model bare (an OpenRouter id without the route prefix the gateway path
// resolves it to), so a tap and the completing call compare equal.
func podChoiceValue(target, model string) string {
	return target + podChoiceSep + strings.TrimPrefix(model, agents.OpenRouterModelPrefix)
}

// podCardOptions is the pod model card: labels in card order, values mapping
// each label to podChoiceValue (or podTypedModel), and "" — or a refusal when
// no kind that could take a model can start now.
func (s *Server) podCardOptions(ctx context.Context) (labels []string, values map[string]string, refusal string) {
	values = map[string]string{}
	k := s.kindChoices(ctx)
	can := func(kind string) bool { return slices.Contains(k.Kinds, kind) && k.Unavailable[kind] == "" }
	if can(agents.KindGateway) {
		for _, id := range s.dispatchModels() {
			l := id + " (OpenRouter)"
			labels, values[l] = append(labels, l), podChoiceValue("pod/gateway", id)
		}
	}
	if can(agents.KindClaudeCode) {
		l := agents.ClaudePoolDispatchLabel
		labels, values[l] = append(labels, l), podChoiceValue("pod/claude-code", agents.ClaudePoolDispatchModel)
		if s.codexTaskRefusal(callerID(ctx)) == "" {
			m, _ := openaiprice.Lookup(openaiprice.DefaultModel)
			l := "Codex, on " + m.Name + " (billed by use)"
			labels, values[l] = append(labels, l), podChoiceValue("pod/claude-code", m.ID)
		}
	}
	if can(agents.KindGateway) {
		labels, values[cardTypedLabel] = append(labels, cardTypedLabel), podTypedModel
	}
	if len(labels) == 0 {
		return nil, nil, agentDispatchNoTarget
	}
	return labels, values, ""
}

// podCardNext is what the chief is told once the card is raised.
func (s *Server) podCardNext(ctx context.Context) string {
	codex := ""
	if s.codexTaskRefusal(callerID(ctx)) == "" {
		codex = ", or pod/claude-code with model " + openaiprice.DefaultModel + " for Codex"
	}
	return podCardNextWords + codex + ". Do not choose one yourself, and do not offer other models."
}

const podCardNextWords = "muster asked your owner which model to run this with, on a card it built from the models this " +
	"deployment offers. When their answer arrives, call agent_dispatch again with the same request_key, the same " +
	"arguments, and the target and model they chose: pod/gateway with model set to the OpenRouter id they chose or typed, " +
	"or pod/claude-code with model " + agents.ClaudePoolDispatchModel + " for " + agents.ClaudePoolDispatchLabel

// toolPodModelCard is agent_dispatch with no target and a request_key, on a
// person's chief (the caller, toolAgentDispatch, decided that): the pod model
// card, after the guards a start runs before any card — the request_key's
// shape, nothing that names a target's settings (model, worker_pool, clone),
// a task-less start's needs, the prompt's cap, the task's — or the same call
// again while its card is open (a replay, no second card).
func (s *Server) toolPodModelCard(ctx context.Context, a agents.Agent, in agentDispatchIn) string {
	refuse := func(msg string) string { return dispatchRefusal(msg, s.chiefBudgetNow(ctx)) }
	if !requestKeyRE.MatchString(in.RequestKey) {
		return refuse(agentDispatchKeyShape)
	}
	if in.Model != "" || in.WorkerPool != "" || in.Clone != "" {
		// A model, a pool or a clone names a target's settings: the call
		// names the target too.
		return s.targetRefusal(ctx, agentDispatchNoTarget)
	}
	onTask := in.TaskID > 0
	if !onTask {
		switch {
		case !in.OwnerAsked:
			return refuse(agentDispatchNoTaskOwnerAsked)
		case strings.TrimSpace(in.Prompt) == "":
			return refuse(agentDispatchNoTaskPrompt)
		}
	}
	prompt, ok := cleanPrompt(in.Prompt)
	if !ok {
		return refuse(chiefDispatchPromptCap)
	}
	officer := false
	if onTask {
		n, ok := s.ownersTask(ctx, a, in.TaskID)
		if !ok {
			return refuse(chiefDispatchNoTask)
		}
		// A gate is released only by the owner's typed turn on a call that
		// names its target (verifyGateRelease): no card for it — and its
		// own sentence, never agentDispatchNoTarget, whose "call again with no
		// target and a request_key" is this very call (a loop).
		if notes.IsGated(n.Tags) {
			return s.targetRefusal(ctx, agentDispatchNoTargetGated)
		}
		officer = isOfficerTask(n)
	}
	// The same call again while its card waits: a replay.
	if comp := s.completeHeld(ctx, in, nil, []string{blankPodModel}, "", prompt); comp.replay {
		out := map[string]any{"held": true, "replayed": true, ui.OwnerCardAskIDKey: comp.detail.AskID,
			"blanks": comp.detail.Blanks, "next": s.podCardNext(ctx)}
		if b := s.chiefBudgetNow(ctx); b != nil {
			out["budget"] = b
		}
		return toolJSON(out)
	} else if comp.refusal != "" && comp.hold.ID != "" {
		return refuse(comp.refusal)
	}
	// In the owner's typed turn the card is their say-so (the hold names the
	// message they typed); otherwise the approval card follows its tap.
	var ownerMsg int64
	if in.OwnerAsked && !officer {
		if so, why := s.dispatchTurnFor(ctx, a); why == "" {
			ownerMsg = so.msg.ID
		}
	}
	return s.fileHeldDispatch(ctx, a, in, nil, []string{blankPodModel}, prompt, ownerMsg, approvalRequest{})
}

// podModelTap is what an accepted completion of a pod model card means for the
// start: picked (the call carries the owner's answer to it), and typed (the
// card was raised in their typed turn, so the tap is their say-so).
func podModelTap(c heldCompletion) (picked, typed bool) {
	picked = c.accepted && len(c.detail.Blanks) > 0 && c.detail.Blanks[0] == blankPodModel
	return picked, picked && c.detail.OwnerMessage != 0
}

// detailPodModelCard is the reservation detail key naming the model card a
// start's target and model came from.
const detailPodModelCard = "model_on_card"
