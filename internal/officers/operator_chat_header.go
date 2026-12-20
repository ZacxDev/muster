package officers

import (
	"fmt"
	"strings"
)

// The first turn of a person's chat with an officer (internal/api's
// runOperatorChat) carries muster's header before the person's words. THE
// WRITER AND THE READER SHARE THESE DEFINITIONS: OperatorChatFirstTurn builds
// the shape the lane sends and stores (and e2e/officerfix seeds), and
// OperatorChatHeaderCut reads it back. They live here, below the HTTP layer,
// so both the handlers and the e2e fixture import them.

// OperatorChatHeaderStart opens the first turn's header: only a stored
// message that begins with it carries a header to cut (OperatorChatHeaderCut).
const OperatorChatHeaderStart = "[muster] This is a chat on your page in muster with your owner, a person, not queue work."

// OperatorChatHeaderEnd ends the first turn's header: the page draws what
// follows it, the person's own words.
const OperatorChatHeaderEnd = "\n\n--- Your owner says:\n"

// OperatorChatHeader is the first turn's header in a person's chat with
// officer o: who it talks to, and what it may do here.
func OperatorChatHeader(o Officer) string {
	return fmt.Sprintf(OperatorChatHeaderStart+" Answer them in plain words, briefly. "+
		"Call %s first if you have not loaded your charter in this session. Read your own state with %s. When they want something of yours approved "+
		"(a draft, your outreach batch), call %s: muster shows them a confirm card with the exact text and media, and only their own click decides it — "+
		"you cannot approve anything, ever. When they ask you to re-file or drop a refusal, use %s or %s: each also only shows them a card to confirm. You take no queue work here: "+
		"never claim, complete or release an item in this chat.",
		ToolBrief, ToolMyState, ToolConfirmCard, ToolRefusalRefile, ToolRefusalDrop) + operatorChatInstructionsNote(o) + OperatorChatHeaderEnd
}

// operatorChatInstructionsNote is the chat header's sentence on
// officer_propose_instructions: a chat is where its owner corrects it. ""
// for an officer not offered the tool.
func operatorChatInstructionsNote(o Officer) string {
	if !ToolOffered(o, ToolProposeInstructions) {
		return ""
	}
	return " When they correct how you did something and the correction should hold for your future work, propose the fix to your own instructions with " +
		ToolProposeInstructions + ": muster shows them a card with the before and after, and only their Apply changes anything."
}

// OperatorChatFirstTurn is the first turn of a person's chat with officer o
// as the lane sends — and stores — it: muster's header, then the person's
// words. THE one builder of that shape: internal/api's runOperatorChat sends
// it, and the e2e fixture seeds a stored chat with it (e2e/officerfix), so
// the shape OperatorChatHeaderCut reads back cannot drift from what is stored.
func OperatorChatFirstTurn(o Officer, words string) string {
	return OperatorChatHeader(o) + words
}

// OperatorChatHeaderCut is a stored user message of a person's chat with an
// officer without muster's first-turn header (unchanged when it has none).
//
// 🔴 THE HEADER IS CUT ONLY FROM A MESSAGE THAT BEGINS WITH IT, AT ITS OWN
// END (the first OperatorChatHeaderEnd: the header holds no other). A person's
// own words may contain OperatorChatHeaderEnd; cut anywhere else, they lose
// everything before it, and the Chat tab's in-flight turn (which holds the
// words as sent, no header) no longer matches its stored message — the
// bubble is drawn twice.
func OperatorChatHeaderCut(text string) string {
	if strings.HasPrefix(text, OperatorChatHeaderStart) {
		if _, after, found := strings.Cut(text, OperatorChatHeaderEnd); found {
			return after
		}
	}
	return text
}
