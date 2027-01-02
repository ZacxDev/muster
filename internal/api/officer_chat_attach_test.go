package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/ui"
)

// TestAnEgressLockedOfficersChatDrawsTheMutedPaperclip: the Chat tab's
// composer, as withComposerTools leaves it on a server WITH attachments, then
// officerChatAttach for an officer whose instances do not reach a public
// address (an egress-locked pod: it could never fetch the file's link) draws
// the MUTED paperclip saying why — no live paperclip, no upload route, no
// link to Features — and for one that does (the Compose container) the live
// paperclip, unchanged. A server with attachments OFF and a locked officer
// says the officer's reason too: turning the feature on would not help.
//
// RED at ff801cc72 (with a test-only shim officerChatAttach returning c
// unchanged, which is what the tab did): the locked officer drew the live
// paperclip posting to /uploads.
func TestAnEgressLockedOfficersChatDrawsTheMutedPaperclip(t *testing.T) {
	render := func(c ui.ComposerView) string {
		var b strings.Builder
		if err := ui.OfficerChatComposer(c).Render(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	withUploads := ui.ComposerView{SendPath: "/officers/o1/chat", Upload: ui.UploadPath}
	live := `data-upload="` + ui.UploadPath + `"`
	const words = "It can&#39;t open files attached here: where it runs, it can&#39;t reach the link a file is sent as."

	locked := render(officerChatAttach(withUploads, false))
	if strings.Contains(locked, live) || strings.Contains(locked, `id="mv-attach"`) {
		t.Errorf("an egress-locked officer's composer draws the live paperclip:\n%.2000s", locked)
	}
	off := openTag(locked, "mv-attach-off")
	if off == "" || !strings.Contains(off, `data-attach-unreachable`) || !strings.Contains(off, `aria-label="`+words+`"`) ||
		!strings.Contains(off, `title="`+words+`"`) || strings.Contains(off, "href=") {
		t.Errorf("an egress-locked officer's muted paperclip is not the one saying why (and linking nowhere): %q", off)
	}

	open := render(officerChatAttach(withUploads, true))
	if !strings.Contains(open, live) || strings.Contains(open, `id="mv-attach-off"`) {
		t.Errorf("an officer that reaches the link lost its live paperclip:\n%.2000s", open)
	}

	// Attachments off on the server, the officer locked: the officer's reason,
	// not "an admin turns them on".
	featureOff := render(officerChatAttach(ui.ComposerView{SendPath: "/officers/o1/chat", UploadOff: true}, false))
	if tag := openTag(featureOff, "mv-attach-off"); !strings.Contains(tag, `aria-label="`+words+`"`) {
		t.Errorf("attachments off, officer locked: the muted paperclip says %q", tag)
	}
	// CONTROL: attachments off, the officer reaches the link — the feature's
	// own muted paperclip, linking to Features.
	plainOff := render(officerChatAttach(ui.ComposerView{SendPath: "/officers/o1/chat", UploadOff: true}, true))
	if tag := openTag(plainOff, "mv-attach-off"); !strings.Contains(tag, "href=") || strings.Contains(tag, `data-attach-unreachable`) {
		t.Errorf("attachments off, officer reaches the link: not the Features paperclip: %q", tag)
	}
}
