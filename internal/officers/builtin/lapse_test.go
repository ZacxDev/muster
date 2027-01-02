package builtin

import (
	"strings"
	"testing"
	"time"
)

// TestAQuestionMayBeAskedAgainOnce: "ask it again once" as askedAgain reads
// an item's asks[]. Before any lapse nothing is refused, however many asks
// went unanswered; right after a lapse the ONE re-ask is allowed; once that
// re-ask settled unanswered (withdrawn or expired) a second is refused; an
// ANSWERED re-ask re-opens the matter, so a follow-up is not refused; and a
// second lapse starts the count again from it.
// RED at main: askedAgain does not exist (nothing was refused).
func TestAQuestionMayBeAskedAgainOnce(t *testing.T) {
	e := func(status string) askEntry { return askEntry{Status: status} }
	lapse := askEntry{Status: AskExpired, Lapsed: true}
	for _, c := range []struct {
		name string
		asks []askEntry
		want bool
	}{
		{"no asks", nil, false},
		{"unanswered asks, no lapse", []askEntry{e(AskExpired), e(AskWithdrawn)}, false},
		{"just lapsed: the one re-ask", []askEntry{e(AskExpired), lapse}, false},
		{"re-ask withdrawn: a second is refused", []askEntry{lapse, e(AskWithdrawn)}, true},
		{"re-ask expired: a second is refused", []askEntry{lapse, e(AskExpired)}, true},
		{"re-ask answered: a follow-up is allowed", []askEntry{lapse, e(AskAnswered)}, false},
		{"answered, then a follow-up unanswered", []askEntry{lapse, e(AskAnswered), e(AskWithdrawn)}, true},
		{"a later lapse counts from itself", []askEntry{lapse, e(AskWithdrawn), lapse}, false},
	} {
		if got := askedAgain(c.asks); got != c.want {
			t.Errorf("%s: refused %v, want %v", c.name, got, c.want)
		}
	}
	if lapsedBefore([]askEntry{e(AskExpired), e(AskAnswered)}) || !lapsedBefore([]askEntry{e(AskAnswered), lapse}) {
		t.Error("lapsedBefore does not read the lapsed mark alone")
	}
}

// TestTheLapseIsFourteenDays pins the bound literally: the operator's 14 days.
func TestTheLapseIsFourteenDays(t *testing.T) {
	if AskLapseAfter != 336*time.Hour {
		t.Fatalf("AskLapseAfter = %v, want 336h (14 days)", AskLapseAfter)
	}
}

// TestAReAskStillWaitingIsToldSo: the refusal of another ask while the ONE
// re-ask is still open says it is waiting for its answer — never that it
// "went unanswered" — and the refusal once it settled unanswered says that.
// RED at 84197d5a3: both read "…already asked it again once, without an
// answer", also while the re-ask was still open.
func TestAReAskStillWaitingIsToldSo(t *testing.T) {
	lapse := askEntry{Status: AskExpired, Lapsed: true}
	pending := askedAgainText([]askEntry{lapse, {Status: AskOpen}})
	if !strings.Contains(pending, "that ask is still waiting for an answer") || strings.Contains(pending, "without an answer") {
		t.Errorf("refused while the re-ask is open: %q", pending)
	}
	for _, asks := range [][]askEntry{{lapse, {Status: AskWithdrawn}}, {lapse, {Status: AskOpen}, {Status: AskExpired}}} {
		if got := askedAgainText(asks); !strings.Contains(got, "you already asked it again once, without an answer") {
			t.Errorf("refused once the re-ask settled unanswered (%v): %q", asks, got)
		}
	}
	if got := askedAgainText([]askEntry{lapse}); got != "" {
		t.Errorf("the one re-ask is refused: %q", got)
	}
}

// TestAnAttentionAskFromAnOfficerHoldingALapsedItem: attention_ask is not
// recorded on an item, so from an instance holding one whose question lapsed
// it is refused — sent to officer_ask_person on the item (where the ONE
// re-ask is counted) while it is not asked again yet, and with the
// asked-again refusal once that re-ask is unanswered. An item with no lapse,
// or whose re-ask was answered, refuses nothing.
// RED at 84197d5a3: attentionAskText does not exist (attention_ask was never
// checked).
func TestAnAttentionAskFromAnOfficerHoldingALapsedItem(t *testing.T) {
	lapse := askEntry{Status: AskExpired, Lapsed: true}
	for _, c := range []struct {
		name string
		asks []askEntry
		want string
	}{
		{"no asks", nil, ""},
		{"no lapse", []askEntry{{Status: AskExpired}}, ""},
		{"lapsed, not asked again", []askEntry{lapse}, "an item you hold had its question go unanswered for 14 days: if it still matters, ask it again ONCE with officer_ask_person on that item (or complete it escalated), not attention_ask; otherwise complete the item (done or no_action)"},
		{"asked again, unanswered", []askEntry{lapse, {Status: AskWithdrawn}}, AskedAgainRefusal},
		{"asked again, answered", []askEntry{lapse, {Status: AskAnswered}}, ""},
	} {
		if got := attentionAskText(c.asks); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
