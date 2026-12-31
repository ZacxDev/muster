package ui

import (
	"strconv"
	"strings"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE ASKS OF A TURN STILL RUNNING (AgentDetailView.TurnAsks; internal/api
// chatTurnAsks). A turn's rows are stored when it ENDS, so while a chief is
// still waiting on a question it filed — its turn blocked on attention_wait,
// or an opencode turn whose whole reply muster reads at its end — the call
// that raised the ask is not in the chat, and its card had nowhere to be
// drawn: the owner was notified of a question the chat did not show. The
// slot draws those asks at the end of the chat, and re-reads them on every
// change of the owner's asks (TurnAsksTrigger), which the #chat-log refetch
// cannot do mid-turn (agentChatScript cancels it while a turn streams). Once
// the turn's rows are stored, its calls draw the cards and the slot is empty.

// TurnAsksID is the slot's element id.
const TurnAsksID = "chat-turn-asks"

// TurnAsksPart is the #chat-log route's ?part= value that answers the slot's
// content alone (internal/api handleAgentChatLog).
const TurnAsksPart = "turn-asks"

// AttentionChangedEvent is the event the server sends on every change of an
// owner's asks (internal/api EventAttentionChanged; a test there pins the two).
const AttentionChangedEvent = "attention_queue.changed"

// TurnAsksTrigger is the slot's hx-trigger: every change of the owner's asks,
// and one the page heard before the slot was drawn (liveCatchUpJS).
const TurnAsksTrigger = "sse:" + AttentionChangedEvent + " from:body delay:50ms, " + LiveCatchUpEvent

// TurnAsksSlot is v's slot: its cards now, re-read on TurnAsksTrigger.
func TurnAsksSlot(v AgentDetailView) g.Node {
	return Div(ID(TurnAsksID), g.Attr("data-turn-asks", ""), Class("flex w-full min-w-0 flex-col gap-2 empty:hidden"),
		hx("hx-get", "/ui/agents/"+v.Name+"/chat-log?session="+strconv.FormatInt(v.ActiveSessionID, 10)+"&part="+TurnAsksPart),
		hx("hx-trigger", TurnAsksTrigger),
		// 🔴 ITS OWN TARGET: #chat-log's hx-target="this" is inherited, and
		// would swap the whole log for the slot's cards.
		hx("hx-target", "this"),
		hx("hx-swap", "innerHTML"),
		g.Raw(TurnAsksInner(v.TurnAsks)))
}

// TurnAsksInner is the slot's content: each card as its row, with the row id
// a chat's fragment names it by (AskInChatHref).
func TurnAsksInner(cards []AskCard) string {
	var b strings.Builder
	for _, c := range cards {
		b.WriteString(AskCardRow(c, AskCardRowID(c.ID)))
	}
	return b.String()
}
