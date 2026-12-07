package ui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/uploads"
)

// File attachments (attach.go) in the composer and in transcripts.

// attachSurface is one composer that carries a paperclip, rendered with
// upload path up, and the element ids its attachments are drawn under.
type attachSurface struct {
	page string
	ids  attachIDs
}

// attachSurfaces is EVERY composer that carries a paperclip, rendered with
// upload path up: the three of the mirrored and Terminal views (composerAttach)
// and the chief's chat, on its page and in its panel (chatAttach). A new
// composer with a paperclip belongs here.
func attachSurfaces(t *testing.T, up string) map[string]attachSurface {
	t.Helper()
	chief := chiefPageView(true)
	chief.ChiefChat = &ChiefChatBar{AgentID: 7, AgentName: "chief-cc", SessionID: 3, Primary: true}
	chief.Upload = up
	panel := chiefPanelWithSessions()
	panel.Chat.Upload = up
	var b strings.Builder
	if err := RenderChiefPanelBody(&b, panel); err != nil {
		t.Fatal(err)
	}
	return map[string]attachSurface{
		"mirror rendered": {renderString(t, MirrorViewPage(MirrorViewView{Host: "host-a", Session: "main", Interactive: true,
			StepUp: stepUpFixture(), Nonce: "0123456789abcdef", Upload: up})), composerAttach},
		"mirror terminal": {renderString(t, AgentTerminalPage(AgentTerminalView{Name: "main", StepUp: stepUpFixture(),
			Composer: &ComposerView{SendPath: MirrorTerminalSendPath, Host: "host-a", Session: "main", Upload: up}})), composerAttach},
		"agent terminal": {renderString(t, AgentTerminalPage(AgentTerminalView{Name: "keen-wren",
			Composer: &ComposerView{SendPath: AgentSendPath("keen-wren"), Upload: up}})), composerAttach},
		"chief chat page":  {renderString(t, AgentDetailPage(chief, Features{})), chatAttach},
		"chief chat panel": {b.String(), chatAttach},
	}
}

// TestTheComposerHasAPaperclipOnlyWhenUploadsAreOn: on, each composer draws
// the button (posting to /uploads), the hidden file input, the chips' box and
// the script, bound to that composer's own form; off — or a disabled
// composer — draws none of them.
func TestTheComposerHasAPaperclipOnlyWhenUploadsAreOn(t *testing.T) {
	surfaces := attachSurfaces(t, UploadPath)
	if len(surfaces) != 5 {
		t.Fatalf("%d surfaces; the ledger lists 5", len(surfaces))
	}
	for name, sf := range surfaces {
		page, ids := sf.page, sf.ids
		for _, want := range []string{`id="` + ids.Button + `"`, `data-upload="/uploads"`, `id="` + ids.Picker + `"`, `id="` + ids.Box + `"`,
			`form.musterAttach = {`, `var form = document.getElementById("` + ids.Form + `");`} {
			if c := strings.Count(page, want); c != 1 {
				t.Errorf("%s: %q appears %d times; want 1", name, want, c)
			}
		}
		// The file input is NOT a form field the browser would submit.
		if strings.Contains(page, `id="`+ids.Picker+`" name=`) {
			t.Errorf("%s: the file input has a name, so a native submit would carry it", name)
		}
	}
	for name, sf := range attachSurfaces(t, "") {
		ids := sf.ids
		banned := []string{`id="` + ids.Button + `"`, `id="` + ids.Picker + `"`, `id="` + ids.Box + `"`, `musterAttach = {`}
		if ids.OwnNote {
			banned = append(banned, `id="`+ids.Note+`"`)
		}
		for _, banned := range banned {
			if strings.Contains(sf.page, banned) {
				t.Errorf("%s with uploads OFF draws %q", name, banned)
			}
		}
	}
	off := renderString(t, MirrorViewPage(MirrorViewView{Host: "host-a", Session: "main", Interactive: false, Upload: UploadPath}))
	if strings.Contains(off, `id="mv-attach"`) {
		t.Error("a read-only (disabled) composer draws the paperclip")
	}
}

// TestTheComposerScriptSendsTheAttachmentLines: the send script composes the
// message through window.musterAttach at the press, and that one text is what
// every path sends — the fetch body and the browser's own submit — and the
// empty-text check counts attachments.
func TestTheComposerScriptSendsTheAttachmentLines(t *testing.T) {
	js := renderString(t, mirrorComposerScript())
	for _, want := range []string{
		// The message is composed ONCE, at the press (composer_pending.go):
		// that text is what is drawn pending, posted (bodyOf) and, handed to
		// the browser, put back in the box for its own submit (native).
		"var text = att ? att.compose(typed) : typed;",
		"if (el === input) b.append(el.name, p.text);", // bodyOf()
		"input.value = p.text;",                         // native()
		"att.pending()",                                 // a Send while uploading waits
		"!(att && att.count())",                         // attachments alone are a message
		"if (att) att.sent();",                          // cleared with the box, at the press
	} {
		if !strings.Contains(js, want) {
			t.Errorf("the composer script lacks %q", want)
		}
	}
}

func signedLine(t *testing.T, name, ct string, size int64, id string) string {
	t.Helper()
	s, err := uploads.NewSigner("ui-attach-test-key-0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	return uploads.AgentLine(name, ct, size, s.URL("https://muster.example.test", id, time.Unix(1_900_000_000, 0)))
}

const (
	imgID  = "IIIIIIIIIIIIIIIIIIIIII"
	fileID = "FFFFFFFFFFFFFFFFFFFFFF"
)

// TestATranscriptShowsAChipNotTheSignedURL: a prompt carrying two attachment
// lines renders its text as markdown and each line as a chip — the image with
// a thumbnail from the OWNER's route, the other with an icon — and the signed
// link appears nowhere in the HTML.
func TestATranscriptShowsAChipNotTheSignedURL(t *testing.T) {
	msg := "please look at **these**\n" + signedLine(t, "shot.png", "image/png", 319_488, imgID) + "\n" +
		signedLine(t, "notes.txt", "text/plain; charset=utf-8", 120, fileID) + "\nthanks"
	html := renderString(t, promptBody(msg))
	for _, banned := range []string{"sig=", "exp=", "/f/" + imgID, "curl", "[attached:"} {
		if strings.Contains(html, banned) {
			t.Errorf("the rendered prompt carries %q:\n%s", banned, html)
		}
	}
	if c := strings.Count(html, `data-attachment-chip`); c != 2 {
		t.Errorf("%d chips; want 2:\n%s", c, html)
	}
	if !strings.Contains(html, `<img src="/uploads/`+imgID+`/file"`) {
		t.Errorf("no owner-route thumbnail for the image:\n%s", html)
	}
	if strings.Contains(html, `<img src="/uploads/`+fileID+`/file"`) {
		t.Error("a thumbnail was drawn for a text file")
	}
	for _, want := range []string{"<strong>these</strong>", "thanks", "shot.png", "image/png · 312 KB", "notes.txt",
		`data-upload-revoke="/uploads/` + imgID + `/revoke"`} {
		if !strings.Contains(html, want) {
			t.Errorf("the rendered prompt lacks %q:\n%s", want, html)
		}
	}
	// Plain text is unchanged: no chip, the markdown it always was.
	if plain := renderString(t, promptBody("just **text**")); plain != renderString(t, renderMarkdown("just **text**")) {
		t.Errorf("a prompt with no attachment renders differently: %s", plain)
	}
}

// TestBothTranscriptsDrawTheChip: the mirrored session's rendered view (a
// prompt op) and an agent's chat bubble both route a user message through
// promptBody.
func TestBothTranscriptsDrawTheChip(t *testing.T) {
	msg := "see\n" + signedLine(t, "shot.png", "image/png", 2048, imgID)
	var tr MirrorTranscript
	ops := tr.Ops([]cctranscript.Event{{Kind: cctranscript.KindPrompt, Text: msg, Line: 3}})
	if len(ops) != 1 || !strings.Contains(ops[0].HTML, "data-attachment-chip") || strings.Contains(ops[0].HTML, "sig=") {
		t.Errorf("the mirrored prompt op = %+v", ops)
	}
	user := renderString(t, chatBubble("user", msg, 7, nil))
	if !strings.Contains(user, "data-attachment-chip") || strings.Contains(user, "sig=") || strings.Contains(user, "data-md=") {
		t.Errorf("the agent chat's user bubble: %s", user)
	}
	if !strings.Contains(user, `data-msg-id="7"`) {
		t.Errorf("the bubble lost its message id: %s", user)
	}
	// An assistant quoting a line is not the user's attachment: drawn as markdown.
	asst := renderString(t, chatBubble("assistant", msg, 8, nil))
	if !strings.Contains(asst, "data-md-rendered") || strings.Contains(asst, "data-attachment-chip") || strings.Contains(asst, "data-md=") {
		t.Errorf("an assistant bubble: %s", asst)
	}
	var b bytes.Buffer
	_ = chatBubble("user", "no **attachment**", 9, nil).Render(&b)
	if !strings.Contains(b.String(), `data-md-rendered=""><p class="my-1">no <strong>attachment</strong></p></div>`) {
		t.Errorf("a plain user bubble is not server-rendered markdown: %s", b.String())
	}
}
