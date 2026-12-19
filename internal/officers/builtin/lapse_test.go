package builtin

import (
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
