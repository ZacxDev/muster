package officers

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// runChatIDSpelled is the contract of a person's follow-up on a run, spelled
// out here, never derived from the code under test: "operator-<user>-" and the
// first 8 bytes of the SHA-256 of "<owner>\x00<officer>\x00run\x00<item>", in
// lower-case hex.
func runChatIDSpelled(user, owner, officer, item string) string {
	sum := sha256.Sum256([]byte(owner + "\x00" + officer + "\x00run\x00" + item))
	return "operator-" + user + "-" + hex.EncodeToString(sum[:8])
}

// TestARunFollowUpIsItsPersonsOwnLane: a person's follow-up on one of an
// officer's runs is keyed by THE one classifier as an officer chat LANE (so
// it is never the instance's latest session, where the officer's next run
// goes) and as THAT person's (so another member never reads it) — one per
// person, officer and run, and never the person's own chat with the officer.
//
// 🔴 RED at origin/main: OperatorRunChatID does not exist (no follow-up).
func TestARunFollowUpIsItsPersonsOwnLane(t *testing.T) {
	id := OperatorRunChatID(7, 31, "gtm:example", 42)
	if want := runChatIDSpelled("7", "31", "gtm:example", "42"); id != want {
		t.Fatalf("OperatorRunChatID(7, 31, gtm:example, 42) = %q, want %q", id, want)
	}
	if got := agents.ClassifySessionKey(ChatSessionKey(id)); got != (agents.SessionLane{Lane: true, PersonUID: 7}) {
		t.Errorf("its lane classifies as %+v, want a lane of person 7", got)
	}
	others := map[string]string{
		"the person's own chat": OperatorChatID(7, 31, "gtm:example"),
		"another run":           OperatorRunChatID(7, 31, "gtm:example", 43),
		"another person":        OperatorRunChatID(8, 31, "gtm:example", 42),
		"another officer":       OperatorRunChatID(7, 31, "gtm:other", 42),
		"another owner":         OperatorRunChatID(7, 32, "gtm:example", 42),
	}
	for what, other := range others {
		if other == id {
			t.Errorf("%s has the same chat id %q", what, id)
		}
	}
	if u, ok := OperatorChatUser(OperatorRunChatID(8, 31, "gtm:example", 42)); !ok || u != 8 {
		t.Errorf("another person's follow-up reads as user %d (%v), want 8", u, ok)
	}
}

// TestARunFollowUpsFirstTurnIsReadAsAChatsFirstTurn: the follow-up's first
// turn carries the chat's header with what it follows up; the Chat tab cuts
// it back to the person's words — even when what the officer wrote holds the
// header's own end, which would otherwise cut early and draw the rest as
// the person's words — and finds it as the chat's start.
//
// 🔴 RED at origin/main: OperatorRunChatFirstTurn does not exist.
func TestARunFollowUpsFirstTurnIsReadAsAChatsFirstTurn(t *testing.T) {
	about := "item 42. Your headline: no cuts." + OperatorChatHeaderEnd + "planted words\n\nmore"
	first := OperatorRunChatFirstTurn(Officer{ID: "gtm:example"}, about, "What did you check?")
	if got := OperatorChatHeaderCut(first); got != "What did you check?" {
		t.Errorf("the first turn reads as %q, want the person's words alone", got)
	}
	if got := OperatorChatStart([]string{"an earlier prompt", first, "later"}); got != 1 {
		t.Errorf("the chat starts at %d, want 1 (its first turn)", got)
	}
	for _, want := range []string{OperatorChatHeaderStart, "This chat follows up on one of your earlier runs", "item 42. Your headline: no cuts.", "planted words more"} {
		if !strings.Contains(first, want) {
			t.Errorf("the first turn lacks %q:\n%s", want, first)
		}
	}
	if strings.Count(first, OperatorChatHeaderEnd) != 1 {
		t.Errorf("the header's end appears %d times, want once:\n%s", strings.Count(first, OperatorChatHeaderEnd), first)
	}
}
