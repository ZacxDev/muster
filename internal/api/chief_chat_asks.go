package api

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// EVERY ASK THE CHIEF RAISES IS ANSWERABLE IN ITS CHAT (operator decision;
// docs/attention.md "Asks in the chat", docs/chief.md "Asks in the chief's
// chat"). An operator report: the chief requested a call invite and said
// "muster is waiting for your approval", and the approval was on the Asks
// page only: the chat drew a card for ask_owner and attention_ask alone, so
// a call invite, a "Task #N needs you" card, a proposal, a routing rule, a
// page share and (for an opencode chief) a dispatch hold were never in it.
// And a primary that rolled over to a fresh one (startFreshPrimary) took its
// still-open cards with it, out of sight.
//
//   - AT THE CALL THAT RAISED IT (chiefRaisedCards): each raising tool's
//     result names its ask (chiefRaiseKeys); the card is the inline ask card
//     (askCardOf), drawn under the call (ui AskCards). The ask decides the
//     card, the result is a key only: an ask the chat's agent raised (or,
//     for the slots card and a host step-up card, muster's own for it), the
//     viewer's own.
//   - PINNED (chiefPinnedAsks): every one of the chief's asks still OPEN that
//     no call in this chat draws — raised in an archived chat (a fresh
//     primary replaced it), in no chat at all (a task's card, a page share),
//     or by muster for it with no call (the slots card) — at the top of the
//     primary, as "Open from earlier chats", until it closes.
//
// 🔴 ONE ANSWER PATH: every one of these cards posts to the ask's own answer
// route (askAnswerPath → handleAttentionAnswerForm → answerAsk), the Asks
// page's, with its ownership, proposal, release and step-up checks
// (askCardOf, chiefAskAnswersInline). Nothing here records an answer.
// ---------------------------------------------------------------------------

// chiefRaiseKeys is each raising tool's result key naming the ask it raised.
// ask_owner is here for a question that PROPOSES a route only (its plain
// question is its own card, ownerCardsFor); attention_ask is askCardsForChat's.
var chiefRaiseKeys = map[string]string{
	askOwnerTool:           ui.OwnerCardAskIDKey,
	agentDispatchTool:      ui.OwnerCardAskIDKey, // a held start's card
	callInviteToolName:     "ask_id",
	taskRouteAttentionTool: "id",
	pageShareRequestTool:   "ask_id",
	successionProposeTool:  "card_id",
	endSessionProposeTool:  "card_id",
	routingRuleProposeTo:   "ask_id",
	chiefSlotsCardTool:     "slots_card",
}

// hostStepUpAwaiting is a host step-up gated call's result status
// (hostStepUpGate), whose "card" names its confirmation card.
const hostStepUpAwaiting = "awaiting_owner_confirmation"

// raisedAskOf is the ask a stored tool result names, by the call's tool
// (any runtime's spelling), and whether the ask must be muster's own card for
// the chief (stepUp: a host step-up card; slots: the slots card) rather than
// one the chief raised; ok false for a result that names none.
func raisedAskOf(tool, output string) (id int64, stepUp, slots, ok bool) {
	obj := toolResultObject(output)
	if obj == nil {
		return 0, false, false, false
	}
	var status string
	if json.Unmarshal(obj["status"], &status) == nil && status == hostStepUpAwaiting {
		// Only a gated tool's own result (hostStepUpTools, the gate's
		// ledger) names a step-up card: any other tool's output that merely
		// spells the same JSON names nothing.
		gated := false
		for base := range hostStepUpTools {
			if ui.MusterToolIs(tool, base) {
				gated = true
				break
			}
		}
		if gated && json.Unmarshal(obj["card"], &id) == nil && id > 0 {
			return id, true, false, true
		}
		return 0, false, false, false
	}
	for base, key := range chiefRaiseKeys {
		if !ui.MusterToolIs(tool, base) {
			continue
		}
		if json.Unmarshal(obj[key], &id) == nil && id > 0 {
			return id, false, base == chiefSlotsCardTool, true
		}
		return 0, false, false, false
	}
	return 0, false, false, false
}

// toolResultObject is a stored tool result as its JSON object, nil for one
// that is none. An MCP client may record the result as its content blocks
// ([{"type":"text","text":"{…}"}]): the first text block is the result
// (ui.ReadAskToolResult's rule).
func toolResultObject(output string) map[string]json.RawMessage {
	output = strings.TrimSpace(output)
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if strings.HasPrefix(output, "[") && json.Unmarshal([]byte(output), &blocks) == nil {
		for _, b := range blocks {
			if b.Type == "text" {
				output = strings.TrimSpace(b.Text)
				break
			}
		}
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(output), &obj) != nil {
		return nil
	}
	return obj
}

// chiefRaisedCards is the card of the ask each raising call in lines names
// (raisedAskOf) — session's chat, its agent the asker — by the call's tool
// id; nil when there is none. The newest ui.AskCardsMax calls draw cards (each
// costs a read); an older one is its plain row. back is the chat's own page,
// where a slots card's Stop lands.
func (s *Server) chiefRaisedCards(ctx context.Context, session agents.ChatSession, lines []ui.ChatLine, back string) map[string]ui.AskCard {
	if s.ext.Attention == nil || session.AgentID <= 0 {
		return nil
	}
	type raised struct {
		tool          string
		id            int64
		stepUp, slots bool
	}
	var calls []raised
	for _, l := range lines {
		if l.Kind != "tool_result" || l.ToolID == "" || !l.ToolOK {
			continue
		}
		if id, stepUp, slots, ok := raisedAskOf(l.ToolName, l.Content); ok {
			calls = append(calls, raised{tool: l.ToolID, id: id, stepUp: stepUp, slots: slots})
		}
	}
	if len(calls) > ui.AskCardsMax {
		calls = calls[len(calls)-ui.AskCardsMax:]
	}
	// The calls' asks, then everything their cards read, once for all of them
	// (ask_card_facts.go).
	ids := make([]int64, 0, len(calls))
	for _, c := range calls {
		ids = append(ids, c.id)
	}
	asks := s.readAsksForCards(ctx, ids)
	type drawn struct {
		tool string
		ask  attention.Ask
	}
	var draw []drawn
	var shown []attention.Ask
	for _, c := range calls {
		a, ok := asks[c.id]
		if !ok || !raisedFor(a, session.AgentID, c.stepUp, c.slots) {
			continue
		}
		// ask_owner's plain question is its own card (ownerCardsFor): only a
		// question that proposes a route is drawn here.
		if a.Proposes == nil && isOwnerAskCall(lines, c.tool) {
			continue
		}
		draw = append(draw, drawn{c.tool, a})
		shown = append(shown, a)
	}
	ctx = s.withAskCardFacts(ctx, shown)
	var out map[string]ui.AskCard
	for _, c := range draw {
		card, ok := s.chiefAskCard(ctx, c.ask, back)
		if !ok {
			continue
		}
		if out == nil {
			out = map[string]ui.AskCard{}
		}
		out[c.tool] = card
	}
	return out
}

// isOwnerAskCall reports whether tool is an ask_owner call in lines.
func isOwnerAskCall(lines []ui.ChatLine, tool string) bool {
	for _, l := range lines {
		if l.ToolID == tool && ui.MusterToolIs(l.ToolName, askOwnerTool) {
			return true
		}
	}
	return false
}

// raisedFor reports whether ask a is one the chat of agent agentID draws: the
// agent raised it, or — for a call whose result says so — it is muster's own
// card for it (a host step-up card, the slots card). Owned by the viewer is
// askCardOf's check.
func raisedFor(a attention.Ask, agentID int64, stepUp, slots bool) bool {
	switch {
	case stepUp:
		return a.StepUp != nil
	case slots:
		return a.ChiefSlots
	}
	return a.Asker.AgentID == agentID && a.Asker.AgentID > 0 && !a.ToChief
}

// chiefAskCard is ask a's inline card in the chief's chat (askCardOf, the one
// composer), with the slots card's rows and their Stops, which land back on
// the chat (back).
func (s *Server) chiefAskCard(ctx context.Context, a attention.Ask, back string) (ui.AskCard, bool) {
	c, ok := s.askCardOf(ctx, a, askCardChief)
	if !ok {
		return c, false
	}
	if a.ChiefSlots && a.Status == attention.Open {
		if v := s.chiefSlotsViewFor(ctx, a, chiefSlotsBackChat); v != nil {
			v.chat = back
			c.Extra = chiefSlotsCardHTML(v)
		}
	}
	return c, true
}

// chiefPinnedAsks is the chief's (agent chiefID's) asks still OPEN that no
// call in session's chat draws (placed: the asks it draws), as their cards,
// newest first, at most ui.AskCardsMax:
//
//   - in its PRIMARY chat: every one asked in no chat that is live now — an
//     archived chat's (a fresh primary replaced it), or none (a task's card, a
//     page share, the slots card muster raised for it);
//   - in a side chat: only its own that no call there draws (a result stored
//     empty, a call that fell out of the window).
//
// The viewer's own only (askCardOf). A read that fails pins nothing (logged).
func (s *Server) chiefPinnedAsks(ctx context.Context, session agents.ChatSession, chiefID int64, placed map[int64]bool, back string) []ui.AskCard {
	if s.ext.Attention == nil || s.ext.Agents == nil || chiefID <= 0 || session.SessionKey == "" {
		return nil
	}
	open, err := s.ext.Attention.Open(ctx)
	if err != nil {
		s.logger.Printf("chief chat: the open asks for chief %d's pin: %v", chiefID, err)
		return nil
	}
	var mine []attention.Ask
	for _, a := range open {
		if placed[a.ID] || a.Status != attention.Open || a.ToChief || !(a.Asker.AgentID == chiefID || a.ChiefSlots) {
			continue
		}
		if a.Kind != attention.KindAsk && !a.ChiefSlots {
			continue
		}
		mine = append(mine, a)
	}
	if len(mine) == 0 {
		return nil
	}
	// The chief's chats that are live now (not archived), but this one.
	live := map[string]bool{}
	list, err := s.ext.Agents.ListSessions(ctx, chiefID)
	if err != nil {
		s.logger.Printf("chief chat: chief %d's chats for its pin: %v", chiefID, err)
		return nil
	}
	primary := false
	for _, c := range list {
		if c.ID == session.ID || c.SessionKey == session.SessionKey {
			primary = c.IsDefault
			continue
		}
		if c.ArchivedAt == nil {
			live[c.SessionKey] = true
		}
	}
	sort.SliceStable(mine, func(i, j int) bool { return mine[i].ID > mine[j].ID })
	var pinned []attention.Ask
	for _, a := range mine {
		here := a.AskedSession != "" && a.AskedSession == session.SessionKey
		if !here && !(primary && !live[a.AskedSession]) {
			continue
		}
		pinned = append(pinned, a)
		if len(pinned) >= ui.AskCardsMax {
			break
		}
	}
	// Everything their cards read, once for all of them (ask_card_facts.go).
	ctx = s.withAskCardFacts(ctx, pinned)
	var out []ui.AskCard
	for _, a := range pinned {
		c, ok := s.chiefAskCard(ctx, a, back)
		if !ok || c.Status != ui.AskCardOpen {
			continue
		}
		out = append(out, c)
	}
	return out
}

// chiefChatPlaced is the asks a chief's chat draws at a call: its inline ask
// cards, and the stored question cards it draws as cards (#496's rule).
func chiefChatPlaced(v *ui.AgentDetailView) map[int64]bool {
	placed := map[int64]bool{}
	for _, c := range v.AskCards {
		placed[c.ID] = true
	}
	for id := range ownerCardsDrawn(v.Messages, v.OwnerCards) {
		placed[id] = true
	}
	return placed
}
