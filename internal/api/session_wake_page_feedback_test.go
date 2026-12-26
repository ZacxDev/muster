package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/sessionwake"
)

// TestAStoredPageFeedbackWakeStillRendersFenced: the page viewer's Feedback
// pill is gone and files no page_feedback wake, but one stored before it was
// removed is still delivered as it was: a link viewer's message inside the
// untrusted viewer-feedback fence, naming the page, version and link by
// number in muster's sentence; the owner's own inside owner-feedback. Fixture
// fields are pairwise distinct, so a line hard-coding any one cannot pass.
func TestAStoredPageFeedbackWakeStillRendersFenced(t *testing.T) {
	w := sessionwake.Wake{Kind: sessionwake.KindPageFeedback, PageID: 17, ResponseID: 19, Count: 23, LinkID: 29,
		OperatorText: "words-37\nsecond", Host: "host-41", Session: "session-43"}
	got := renderWake(w)
	pre, _, ok := strings.Cut(got, "words-37")
	if !ok {
		t.Fatalf("the message is not on the line:\n%s", got)
	}
	for _, s := range []string{"page #17 (version 23)", "share link #29", "a stranger's words", "viewer-feedback"} {
		if !strings.Contains(got, s) {
			t.Errorf("the viewer's line lacks %q:\n%s", s, got)
		}
	}
	for _, s := range []string{"host-41", "session-43", "#19"} {
		if strings.Contains(pre, s) {
			t.Errorf("muster's sentence carries %q:\n%s", s, got)
		}
	}
	if !wakeCarriesViewerFeedback(w) || wakeCarriesOwnerText(w) {
		t.Error("a link viewer's stored feedback reads as the owner's words")
	}

	w.LinkID = 0
	own := renderWake(w)
	if !strings.Contains(own, "you sent feedback on page #17 (version 23)") || !strings.Contains(own, "owner-feedback") ||
		strings.Contains(own, "viewer-feedback") || !strings.Contains(own, "words-37") {
		t.Errorf("the owner's stored feedback line:\n%s", own)
	}
	if wakeCarriesViewerFeedback(w) || !wakeCarriesOwnerText(w) {
		t.Error("the owner's own stored feedback is not their words")
	}
}
