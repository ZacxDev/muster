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

// TestAReusedPhraseInAnUnspacedScriptIsNotACut: in scripts written without
// spaces the next word's letter follows a reused phrase, so the letter test
// does not apply there; a Latin cut is still refused. The mixed cases pin
// that BOTH the title's last rune and the following one must be spaced.
func TestAReusedPhraseInAnUnspacedScriptIsNotACut(t *testing.T) {
	for _, c := range []struct{ title, tail string }{
		{"修复登录问题", "user: 请修复登录问题然后部署"},
		{"ログイン修正", "user: ログイン修正をお願いします"},
		{"修复登录", "user: 请修复登录bug"},
		{"Deploy API", "user: deploy API修正"},
	} {
		if _, err := Accept(Summary{Title: c.title, Description: "x."}, c.tail, "", ""); err != nil {
			t.Errorf("Accept(%q) over %q = %v, want nil", c.title, c.tail, err)
		}
	}
	if _, err := Accept(Summary{Title: "Billing export retry wor", Description: "x."}, cutoffTail, "", ""); !errors.Is(err, ErrTitleCutOff) {
		t.Errorf("control: Latin cut = %v, want ErrTitleCutOff", err)
	}
}

// TestAStoredCutOffTitleIsNotKept: a cut-off title stored before the rule,
// echoed back as the previous title, is judged like any other — refused —
// rather than kept as the previous title.
func TestAStoredCutOffTitleIsNotKept(t *testing.T) {
	cut := "Billing export retry wor"
	if _, err := Accept(Summary{Title: cut, Description: "x."}, cutoffTail, cut, "Earlier."); !errors.Is(err, ErrTitleCutOff) {
		t.Errorf("Accept(echoed cut title) = %v, want ErrTitleCutOff", err)
	}
	if FeedableTitleFor(cut, cutoffTail) {
		t.Errorf("FeedableTitleFor(%q) = true over a tail it is cut from", cut)
	}
	if !FeedableTitleFor(cut, "user: something else") {
		t.Errorf("control: FeedableTitleFor(%q) = false over a tail without its source", cut)
	}
}

// TestAStoredCutOffTitleIsReplacedAtOnce: through the refresher, a stored
// cut-off title is not sent back as the previous title and a passing title
// replaces it on the FIRST pass; the control (a stored title that is not a
// cut) holds for a pass, as the hysteresis says.
func TestAStoredCutOffTitleIsReplacedAtOnce(t *testing.T) {
	tail := []Entry{
		{Role: "user", Text: "what is waiting on me"},
		{Role: "assistant", Text: "The session Billing export retry worker is waiting on a review."},
	}
	for _, c := range []struct{ prev, want, wantPrevSent string }{
		{"Billing export retry wor", "Review queue triage", ""},
		{"Nightly export repair", "Nightly export repair", "Nightly export repair"},
	} {
		sm := &fakeSummarizer{sum: Summary{Title: "Review queue triage", Description: "Triaging the review queue."}}
		r, st, sub := titledFixture(c.prev, tail, sm)
		if o, err := r.Refresh(context.Background(), 1, sub); o != OutcomeUpdated || err != nil {
			t.Fatalf("prev %q: refresh %s %v, want updated", c.prev, o, err)
		}
		if got := st.rows[sub].Title; got != c.want {
			t.Errorf("prev %q: stored title %q, want %q", c.prev, got, c.want)
		}
		if len(sm.reqs) != 1 || sm.reqs[0].PrevTitle != c.wantPrevSent {
			t.Errorf("prev %q: PrevTitle sent %+v, want %q", c.prev, sm.reqs, c.wantPrevSent)
		}
	}
}

// clampPad is 1000 bytes of filler, so what follows it straddles byte 1024.
var clampPad = strings.Repeat("a ", 500)

// TestClampEntryRules: each clampEntry rule, with the literal line it must
// produce.
func TestClampEntryRules(t *testing.T) {
	url := "https://example.test/" + strings.Repeat("a", 1100)
	for _, c := range []struct{ name, in, want string }{
		// No space in the kept half: cut on the rune boundary, not back to "see".
		{"space only in the first half", "see " + url, "see " + url[:1020] + "…"},
		// Byte 1024 is inside "worker"; the word cut leaves "retry," and the
		// comma goes before the mark.
		{"trailing punctuation trimmed", clampPad + "billing export retry, worker is next", clampPad + "billing export retry…"},
		// Byte 1024 is a space: "abc" is whole and kept.
		{"cut on a space", clampPad + "Billing export retry abc worker", clampPad + "Billing export retry abc…"},
		// Byte 1024 is a comma: "abc" is whole and kept.
		{"cut on punctuation", clampPad + "Billing export retry abc, worker", clampPad + "Billing export retry abc…"},
	} {
		if got := clampEntry(c.in); got != c.want {
			t.Errorf("%s: clampEntry ends %q, want it to end %q", c.name, tailOf(got), tailOf(c.want))
		}
	}
}

func tailOf(s string) string {
	if len(s) > 30 {
		return s[len(s)-30:]
	}
	return s
}
