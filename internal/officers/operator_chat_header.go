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

// OperatorRunChatFirstTurn is the first turn of a person's FOLLOW-UP on one
// of officer o's runs (OperatorRunChatID's lane) as the lane sends and stores
// it: the chat's own header (so OperatorChatHeaderCut and OperatorChatStart
// read it as every chat's first turn), with — before its end — which run
// this follows up (about: muster's words, the run's record), then the
// person's words. The lane is a new conversation: what it knows of the run
// is about, and its own tools.
//
// 🔴 about IS FLATTENED TO ONE LINE AND CUT (runAboutMaxRunes): it carries
// what the officer wrote (its headline, its report), and the header's end
// (OperatorChatHeaderEnd) begins with a line break — so nothing in about
// can end the header early and be drawn as the person's words.
func OperatorRunChatFirstTurn(o Officer, about, words string) string {
	return strings.TrimSuffix(OperatorChatHeader(o), OperatorChatHeaderEnd) + " " + RunFollowUpNote + " " + RunAboutLine(about) + OperatorChatHeaderEnd + words
}

// RunFollowUpNote opens what a follow-up's header says of its run.
const RunFollowUpNote = "This chat follows up on one of your earlier runs; you are in a new conversation, not the one that run was in, " +
	"and this is not queue work: do not claim, complete or re-run its item here. What muster records of that run:"

// runAboutMaxRunes bounds a follow-up header's record of its run.
const runAboutMaxRunes = 6000

// RunAboutLine is about on one line (every run of white space one space),
// cut to runAboutMaxRunes with an ellipsis.
func RunAboutLine(about string) string {
	line := strings.Join(strings.Fields(about), " ")
	if r := []rune(line); len(r) > runAboutMaxRunes {
		return string(r[:runAboutMaxRunes]) + "…"
	}
	return line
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
	words, _ := operatorChatFirstTurnWords(text)
	return words
}

// operatorChatFirstTurnWords is THE reading of a stored user message as a
// person's chat's first turn (OperatorChatFirstTurn's shape): the person's
// words after muster's header, and true; text unchanged, and false, for a
// message muster did not head. OperatorChatHeaderCut and OperatorChatStart
// both read it here, so where a chat begins and what its first turn says
// cannot disagree.
func operatorChatFirstTurnWords(text string) (string, bool) {
	if strings.HasPrefix(text, OperatorChatHeaderStart) {
		if _, after, found := strings.Cut(text, OperatorChatHeaderEnd); found {
			return after, true
		}
	}
	return text, false
}

// OperatorChatStart is where a person's chat with an officer begins among its
// stored user messages (texts, oldest first): the index of the first one that
// is its first turn (OperatorChatFirstTurn's shape: the lane sends every
// chat's first turn behind muster's header, and stores it as sent), or
// OperatorChatStartsEarlier when none is.
//
// 🔴 A MESSAGE BEFORE THE CHAT'S FIRST TURN IS NOT THE PERSON'S, WHATEVER IT
// SAYS. Nothing the person sends is stored before it (the lane's first stored
// user row is always its first turn), so anything earlier was put in the
// session by another writer — the instance's own start-up prompt, which an
// instance's kickoff once stored in the newest session of the instance's agent
// when that was a person's chat. It is read by POSITION, never by its words:
// a person may type anything, and no rule here matches what they could type.
//
// 🔴 NO FIRST TURN FOUND FAILS OPEN: every message is the chat's. The first
// turn is often simply GONE — older than the window read, or deleted by the
// chat retention sweep (internal/api chatRetention) while the later turns,
// which carry no header, remain. Reading its absence as "none of this is the
// chat's" hid a whole chat for good. The cost of failing open is that a
// start-up prompt stored with no first turn after it stays drawn.
func OperatorChatStart(texts []string) int {
	for i, t := range texts {
		if _, first := operatorChatFirstTurnWords(t); first {
			return i
		}
	}
	return OperatorChatStartsEarlier
}

// OperatorChatStartsEarlier is OperatorChatStart's answer when texts hold no
// first turn: the chat is taken to begin before every message read.
const OperatorChatStartsEarlier = -1
