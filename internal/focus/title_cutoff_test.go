package focus

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// cutoffTail is a rendered tail that names ANOTHER session, as a session
// reading fleet output would: "Billing export retry worker".
const cutoffTail = "user: what is waiting on me\n" +
	"assistant: The session Billing export retry worker is waiting on a review.\n" +
	"tool: 3 calls (Read×3)"

// TestACutOffCopyOfTheTailIsRefused: a title that is tail text cut mid-word
// is refused with its own error (wrapping ErrTitleRule) and its own reason,
// and the description is kept. Each fixture passes every OTHER title rule
// (CheckTitle nil), so only this rule can refuse it.
func TestACutOffCopyOfTheTailIsRefused(t *testing.T) {
	for _, title := range []string{"Billing export retry wor", "billing  EXPORT retry wor", "Billing export retry worke"} {
		if err := CheckTitle(title); err != nil {
			t.Fatalf("instrument check: %q breaks another rule: %v", title, err)
		}
		got, err := Accept(Summary{Title: title, Description: "Checking what waits on review."}, cutoffTail, "", "")
		if !errors.Is(err, ErrTitleCutOff) || !errors.Is(err, ErrTitleRule) {
			t.Errorf("Accept(%q) = %v, want ErrTitleCutOff", title, err)
		}
		if got.Description != "Checking what waits on review." {
			t.Errorf("Accept(%q) lost the description: %q", title, got.Description)
		}
	}
	if got := Reason(ErrTitleCutOff); got != "the summarizer's title was a cut-off copy of the transcript" {
		t.Errorf("Reason(ErrTitleCutOff) = %q", got)
	}
}

// TestACutBeforeADigitIsACutOffCopy: a cut that ends before a DIGIT is a cut
// too; the same words whole are not.
func TestACutBeforeADigitIsACutOffCopy(t *testing.T) {
	tail := "assistant: the retry worker v12 rollout is next"
	if _, err := Accept(Summary{Title: "Retry worker v1", Description: "x."}, tail, "", ""); !errors.Is(err, ErrTitleCutOff) {
		t.Errorf("Accept(\"Retry worker v1\") = %v, want ErrTitleCutOff", err)
	}
	if _, err := Accept(Summary{Title: "Retry worker v12 rollout", Description: "x."}, tail, "", ""); err != nil {
		t.Errorf("control: whole words = %v, want nil", err)
	}
}

// TestATitleThatIsNotACutOffCopyPasses: whole words copied from the tail, a
// title the tail does not hold, a title that occurs whole once and cut once,
// and one followed by a mid-line ellipsis are all accepted.
func TestATitleThatIsNotACutOffCopyPasses(t *testing.T) {
	for _, c := range []struct{ title, tail string }{
		{"Billing export retry worker", cutoffTail},
		{"Invoice rounding repair", cutoffTail},
		{"Billing export retry", cutoffTail},
		{"Billing export retry", "assistant: the billing export retrying loop\nassistant: billing export retry, again"},
		{"Billing export retry", "assistant: billing export retry… then the queue"},
	} {
		if _, err := Accept(Summary{Title: c.title, Description: "Working on it."}, c.tail, "", ""); err != nil {
			t.Errorf("Accept(%q) over %q = %v, want nil", c.title, c.tail, err)
		}
	}
}

// TestACopyOfAClampedLineIsRefused: a title that is a tail line's text right
// up to the clamp's "…" at the end of the line is a cut-off copy too — the
// shape a copied fragment of a clamped entry has once clampEntry cuts on a
// word boundary.
func TestACopyOfAClampedLineIsRefused(t *testing.T) {
	tail := "assistant: queued the billing export retry…"
	if _, err := Accept(Summary{Title: "Billing export retry", Description: "Working on it."}, tail, "", ""); !errors.Is(err, ErrTitleCutOff) {
		t.Errorf("Accept over a clamped line = %v, want ErrTitleCutOff", err)
	}
	if _, err := Accept(Summary{Title: "Queued billing export", Description: "Working on it."}, tail, "", ""); err != nil {
		t.Errorf("control: whole words mid-line = %v, want nil", err)
	}
}

// TestACutOffTitleKeepsTheStoredOne: through the refresher, a session with a
// title keeps it, stores the new description and records the reason.
func TestACutOffTitleKeepsTheStoredOne(t *testing.T) {
	tail := []Entry{
		{Role: "user", Text: "what is waiting on me"},
		{Role: "assistant", Text: "The session Billing export retry worker is waiting on a review."},
	}
	sm := &fakeSummarizer{sum: Summary{Title: "Billing export retry wor", Description: "Checking what waits on review."}}
	r, st, sub := titledFixture("Nightly export repair", tail, sm)
	if o, err := r.Refresh(context.Background(), 1, sub); o != OutcomeUpdated || err != nil {
		t.Fatalf("refresh: %s %v, want updated", o, err)
	}
	if got := st.rows[sub]; got.Title != "Nightly export repair" || got.Description != "Checking what waits on review." {
		t.Errorf("stored (%q, %q), want (\"Nightly export repair\", \"Checking what waits on review.\")", got.Title, got.Description)
	}
	if got := st.errs[sub]; got != "the summarizer's title was a cut-off copy of the transcript" {
		t.Errorf("recorded reason %q", got)
	}
}

// TestALongEntryIsClampedOnAWordBoundary: an entry past MaxEntryBytes is cut
// at the last word before the bound, not mid-word, and marked "…". Red
// before: the cut fell at byte 1024, mid-word ("… retry wor…").
func TestALongEntryIsClampedOnAWordBoundary(t *testing.T) {
	pad := strings.Repeat("a ", 500) // 1000 bytes: "worker" then spans byte 1024
	text := pad + "Billing export retry worker is waiting on a review"
	tail, _ := RenderTail([]Entry{{Role: "assistant", Text: text}})
	if want := "assistant: " + pad + "Billing export retry…"; tail != want {
		t.Errorf("tail ends %q, want it to end %q", tail[len(tail)-40:], want[len(want)-40:])
	}
	// A whole-word copy of what the clamped line ends with is refused.
	if _, err := Accept(Summary{Title: "Billing export retry", Description: "x."}, tail, "", ""); !errors.Is(err, ErrTitleCutOff) {
		t.Errorf("Accept of the clamped fragment = %v, want ErrTitleCutOff", err)
	}
}

// TestAnEntryWithoutSpacesIsClampedOnARuneBoundary: no word boundary to cut
// at: the cut stays on a rune boundary (an invariant guard; the old clamp
// held it too).
func TestAnEntryWithoutSpacesIsClampedOnARuneBoundary(t *testing.T) {
	if got, want := clampEntry(strings.Repeat("é", 600)), strings.Repeat("é", 512)+"…"; got != want {
		t.Errorf("clampEntry = %d bytes, want %d", len(got), len(want))
	}
	if got := clampEntry("short line"); got != "short line" {
		t.Errorf("clampEntry(short) = %q", got)
	}
}
