package ui

import (
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/ZacxDev/muster/internal/features"
)

// THE CHIEF'S CHAT HAS THE COMPOSER'S PAPERCLIP (attach.go's chatAttach; the
// owner's only, internal/api chief_attach.go).

// chiefChatWith is the chief's chat page with upload path up and the
// feature-off flag off.
func chiefChatWith(t *testing.T, up string, off bool) *html.Node {
	t.Helper()
	v := chiefPageView(true)
	v.ChiefChat = &ChiefChatBar{AgentID: 7, AgentName: "chief-cc", SessionID: 3, Primary: true}
	v.Upload, v.UploadOff = up, off
	return ccParse(t, renderString(t, AgentDetailPage(v, Features{})))
}

// TestTheChiefChatDrawsTheAttachControl: the chat form's paperclip is a
// BUTTON named "Attach a file", posting to the upload route, in the same row
// as the message box (its first control); beside it a hidden file input with
// no name (a native submit never carries a file), and inside the form a hidden
// chips box and a status line (role=status) for the upload's refusals.
func TestTheChiefChatDrawsTheAttachControl(t *testing.T) {
	doc := chiefChatWith(t, UploadPath, false)
	btn := byID(doc, "chat-attach")
	if btn == nil || btn.Data != "button" || attrOf(btn, "type") != "button" || attrOf(btn, "aria-label") != "Attach a file" ||
		attrOf(btn, "data-upload") != "/uploads" {
		t.Fatalf("#chat-attach = %+v; want a button named Attach a file posting to /uploads", btn)
	}
	input := byID(doc, "chat-input")
	if input == nil || btn.Parent != input.Parent {
		t.Fatal("the paperclip is not in the message box's row")
	}
	if first := btn.Parent.FirstChild; first == nil || (first != btn && !(first.Type == html.ElementNode && attrOf(first, "id") == "chat-file")) {
		t.Error("the paperclip (with its file input) is not the row's first control")
	}
	picker := byID(doc, "chat-file")
	if picker == nil || attrOf(picker, "type") != "file" {
		t.Fatal("no #chat-file file input")
	}
	if _, named := nodeAttr(picker, "name"); named {
		t.Error("the file input has a name: a native submit would carry it")
	}
	form := byID(doc, "chat-form")
	for _, id := range []string{"chat-attachments", "chat-attach-note"} {
		el := byID(doc, id)
		if el == nil {
			t.Fatalf("no #%s", id)
		}
		if _, hidden := nodeAttr(el, "hidden"); !hidden {
			t.Errorf("#%s is drawn shown while empty", id)
		}
		inForm := false
		for p := el.Parent; p != nil; p = p.Parent {
			if p == form {
				inForm = true
			}
		}
		if !inForm {
			t.Errorf("#%s is not inside #chat-form", id)
		}
	}
	if attrOf(byID(doc, "chat-attach-note"), "role") != "status" {
		t.Error("the attachments' status line is not role=status")
	}
}

// TestTheChiefChatHasNoPaperclipUnlessTheServerGivesIt: with no upload path —
// the server's answer for anyone but the chief's owner, and on every other
// agent's chat — none of the control is drawn; with the feature off for the
// owner, the MUTED paperclip linking to its Features ⓘ is drawn instead.
func TestTheChiefChatHasNoPaperclipUnlessTheServerGivesIt(t *testing.T) {
	none := chiefChatWith(t, "", false)
	for _, id := range []string{"chat-attach", "chat-file", "chat-attachments", "chat-attach-note", "chat-attach-off"} {
		if byID(none, id) != nil {
			t.Errorf("a chief chat with no upload path draws #%s", id)
		}
	}
	off := chiefChatWith(t, "", true)
	muted := byID(off, "chat-attach-off")
	if muted == nil || muted.Data != "a" || attrOf(muted, "href") != FeatureHref(features.Attachments) {
		t.Fatalf("#chat-attach-off = %+v; want a link to the feature's ⓘ", muted)
	}
	if byID(off, "chat-attach") != nil {
		t.Error("the feature-off chat draws the working paperclip too")
	}
	// CONTROL: the same fixture, given the path, draws the button.
	if byID(chiefChatWith(t, UploadPath, false), "chat-attach") == nil {
		t.Fatal("CONTROL: the fixture never draws the paperclip")
	}
}

// TestTheChatSendsTheAttachmentLines: the chat page's send (agentChatScript)
// composes the message through its OWN form's attachments at the press — the
// text, then a line per attachment — and that one text is what every path
// sends: the socket, and the browser's own submit (in a hidden field, so the
// box never shows the signed link). A Send while a file uploads waits.
func TestTheChatSendsTheAttachmentLines(t *testing.T) {
	js := renderString(t, agentChatScript("chief-cc"))
	for _, want := range []string{
		"var att = form.musterAttach;",
		"if (att && att.pending()) { att.say(att.pendingMessage); return; }",
		"var t = att ? att.compose(typed) : typed;",
		"nativeSend(t !== typed ? t : null)",
		"h.value = composed;",
		"input.removeAttribute('name');",
		"sentBubble(typed, chips);",
		"ws.send(JSON.stringify({ type: 'message', text: t }));",
		"if (att) att.sent();",
	} {
		if strings.Count(js, want) < 1 {
			t.Errorf("the chat script lacks %q", want)
		}
	}
}

// TestNoAttachmentLineIsGivenBackToTheBox: a message given back to the box
// (not sent) loses its attachment lines and keeps what was typed.
func TestNoAttachmentLineIsGivenBackToTheBox(t *testing.T) {
	line := signedLine(t, "shot.png", "image/png", 2048, imgID)
	for in, want := range map[string]string{
		"look at this\n" + line: "look at this",
		line:                    "",
		"a\n" + line + "\nb":    "a\n\nb",
		"no attachment":         "no attachment",
	} {
		if got := WithoutAttachmentLines(in); got != want {
			t.Errorf("WithoutAttachmentLines(%q) = %q; want %q", in, got, want)
		}
	}
}
