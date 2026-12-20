package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/ui"
)

// TestALockedOfficersPaperclipIsLiveOnlyWhereTheConnectPathIs: the Chat tab's
// paperclip for an officer whose instances reach no public address
// (egress-locked) is LIVE where they reach muster's connect surface — a file
// then goes to them there (officer_chat_files.go) — and MUTED, saying why,
// where they do not. The paperclip is read as the Chat tab reads it
// (officerChatAttach over officerRuntime.chatFilesReach). CONTROLS: an
// officer that reaches a public link keeps the live paperclip either way.
//
// RED at origin/main (with a test-only shim: the reachConnect field and
// chatFilesReach returning reachPublic, which is what the tab read there): a
// locked officer with the connect path drew the muted paperclip.
func TestALockedOfficersPaperclipIsLiveOnlyWhereTheConnectPathIs(t *testing.T) {
	render := func(rt *officerRuntime) string {
		var b strings.Builder
		c := officerChatAttach(ui.ComposerView{SendPath: "/officers/o1/chat", Upload: ui.UploadPath}, rt.chatFilesReach())
		if err := ui.OfficerChatComposer(c).Render(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	live := `data-upload="` + ui.UploadPath + `"`
	for _, c := range []struct {
		name                string
		public, connect     bool
		wantLive, wantMuted bool
	}{
		{"locked, connect path", false, true, true, false},
		{"locked, no connect path", false, false, false, true},
		{"public link, connect path", true, true, true, false},
		{"public link, no connect path", true, false, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := render(&officerRuntime{reachPublic: c.public, reachConnect: c.connect})
			if got := strings.Contains(out, live) && strings.Contains(out, `id="mv-attach"`); got != c.wantLive {
				t.Errorf("live paperclip = %v, want %v:\n%.1500s", got, c.wantLive, out)
			}
			muted := strings.Contains(openTag(out, "mv-attach-off"), `data-attach-unreachable`)
			if muted != c.wantMuted {
				t.Errorf("muted 'can't reach' paperclip = %v, want %v:\n%.1500s", muted, c.wantMuted, out)
			}
		})
	}
}

// TestAChatFileLineIsTheLiteralInPodCurl pins the line a locked instance is
// given for a file, whole: name, type and size as an attachment line writes
// them, then a curl that reads the connect address and the instance's own
// token from the pod's environment — no public URL, no token in the text.
func TestAChatFileLineIsTheLiteralInPodCurl(t *testing.T) {
	got := officerChatFileLine("notes.txt", "text/plain; charset=utf-8", 2048,
		"/agent/officer/chat-files/AAAAAAAAAAAAAAAAAAAAAA?chat=operator-7-0011223344556677&exp=1800000600&sig=SIG")
	const want = `[attached: notes.txt (text/plain; charset=utf-8, 2 KB) — fetch it inside your pod with curl -sSfo notes.txt ` +
		`-H "X-Muster-Token: $MUSTER_HOOK_TOKEN" ` +
		`"$MUSTER_CONNECT_URL/agent/officer/chat-files/AAAAAAAAAAAAAAAAAAAAAA?chat=operator-7-0011223344556677&exp=1800000600&sig=SIG"]`
	if got != want {
		t.Errorf("the line:\n got %s\nwant %s", got, want)
	}
}
