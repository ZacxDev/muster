package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
)

// THE PAGE'S OWN TEXT BOXES' MICROPHONE THROUGH muster (internal/pages
// field_dictate.go; docs/pages.md "Dictating an answer"). Every name is
// invented.

// fieldDictateBlocks is a script-free page with every box that takes a mic:
// a chat's feedback note, a form's textarea field, an approval's comment.
const fieldDictateBlocks = `[
 {"type":"markdown","text":"## Replies"},
 {"type":"chat","id":"ana","label":"Ana (WhatsApp)","messages":[{"from":"them","text":"Hola"}],"draft":{"text":"Hola Ana"}},
 {"type":"form","id":"notes","fields":[{"name":"why","type":"textarea","label":"Why"}]},
 {"type":"approval","id":"ship","label":"Ship it?","comment":true}
]`

// fieldDictateHTMLBlocks is the same approval beside an html block.
const fieldDictateHTMLBlocks = `[
 {"type":"html","html":"<p id=\"own\">own</p>"},
 {"type":"approval","id":"ship","label":"Ship it?","comment":true}
]`

// shellParts splits a shell response at its script: the markup, the script.
func shellParts(t *testing.T, body string) (string, string) {
	t.Helper()
	i := strings.Index(body, "<script nonce=")
	if i < 0 {
		t.Fatalf("no shell script in %.200q", body)
	}
	return body[:i], body[i:]
}

// TestTheFieldMicIsDrawnForTheOwnerOfAScriptFreePageOnly: on a server with
// speech-to-text, the owner's view of a version with no html block carries
// the hidden field control (the recorder's mic for the shell's own hidden
// box), its script, and the shell's microphone grant — and still no "Send as
// you?" bar, so one tap of Approve or Send records at once. The owner's view
// of a version WITH an html block, a share link's viewer of the script-free
// page, and the owner on a server without speech-to-text get none of it.
func TestTheFieldMicIsDrawnForTheOwnerOfAScriptFreePageOnly(t *testing.T) {
	f := newPageFixture(t)
	f.srv.ext.Transcriber = stubTranscriber{}
	plain := f.create(t, f.agent, "Replies", fieldDictateBlocks)
	withHTML := f.create(t, f.agent, "Mixed", fieldDictateHTMLBlocks)
	view := func(id int64) *http.Response {
		w := f.get(t, "/pages/"+strconv.FormatInt(id, 10)+"/view", f.ownerHdr())
		if w.Code != http.StatusOK {
			t.Fatalf("the owner's view of page %d: %d", id, w.Code)
		}
		return w.Result()
	}
	drawn := func(markup, script string) bool {
		return strings.Contains(markup, `data-field-dictate`) || strings.Contains(markup, `id="`+pages.FieldDictateMicID+`"`) ||
			strings.Contains(script, `window.__musterFieldMic={`)
	}

	r := view(plain)
	body := readAll(t, r)
	markup, script := shellParts(t, body)
	for _, want := range []string{`<div hidden data-field-dictate>`, `id="` + pages.FieldDictateMicID + `"`, `data-dictate-input="` + pages.FieldDictateInputID + `"`,
		`data-dictate="/transcribe"`, `id="` + pages.FieldDictateNoteID + `"`} {
		if !strings.Contains(markup, want) {
			t.Errorf("the owner's view of a script-free page lacks %q", want)
		}
	}
	if !strings.Contains(script, `window.__musterFieldMic={`) {
		t.Error("the owner's view of a script-free page lacks the field mic's script")
	}
	// The Feedback pill is gone: the owner's view draws none, nor its strip,
	// and its script posts to no /feedback.
	if strings.Contains(markup, "data-feedback") || strings.Contains(body, ".fbp{") || strings.Contains(script, `/feedback"`) {
		t.Error("the owner's view still draws the Feedback pill")
	}
	if pp := r.Header.Get("Permissions-Policy"); !strings.Contains(pp, "microphone=(self)") {
		t.Errorf("the owner's shell does not grant itself the microphone: %q", pp)
	}
	// 🔴 One tap still sends.
	if strings.Contains(markup, "data-send-confirm") || !strings.Contains(script, ",CONFIRM=false,") {
		t.Error("the field mic brought the Send as you? bar back")
	}
	// The content document carries the frame's mic code; its own policy
	// still grants no microphone.
	cw := f.get(t, "/pages/"+strconv.FormatInt(plain, 10)+"/versions/1/content", merge(f.ownerHdr(), map[string]string{"Sec-Fetch-Dest": "iframe"}))
	if cw.Code != http.StatusOK {
		t.Fatalf("the owner's content document: %d", cw.Code)
	}
	if !strings.Contains(cw.Body.String(), `op:"dictate",toggle:true`) {
		t.Error("the script-free content lacks the frame's mic")
	}
	if pp := cw.Header().Get("Permissions-Policy"); !strings.Contains(pp, "microphone=()") {
		t.Errorf("the content frame is granted the microphone: %q", pp)
	}

	r = view(withHTML)
	markup, script = shellParts(t, readAll(t, r))
	if drawn(markup, script) {
		t.Error("the owner's view of a page with an html block draws the field mic")
	}
	if !strings.Contains(markup, "data-send-confirm") {
		t.Error("the owner's view of a page with an html block lost its bar")
	}

	l := f.liveLink(t, f.owner, plain)
	lw := f.get(t, "/s/"+l.Token, nil)
	if lw.Code != http.StatusOK {
		t.Fatalf("the link's shell: %d", lw.Code)
	}
	markup, script = shellParts(t, lw.Body.String())
	if drawn(markup, script) || strings.Contains(markup, `data-dictate=`) {
		t.Error("a share link's viewer is drawn a microphone")
	}
	if pp := lw.Header().Get("Permissions-Policy"); !strings.Contains(pp, "microphone=()") {
		t.Errorf("the link's shell grants the microphone: %q", pp)
	}

	f.srv.ext.Transcriber = nil
	markup, script = shellParts(t, readAll(t, view(plain)))
	if drawn(markup, script) {
		t.Error("a server without speech-to-text draws the field mic")
	}

	// And the owner's dictated note goes by the ordinary route, at once.
	f.srv.ext.Transcriber = stubTranscriber{}
	if w := f.ownerSubmit(t, plain, 1, "ana", `{"decision":"feedback","feedback":"dictated note, edited"}`, f.ownerHdr()); w.Code != http.StatusOK {
		t.Fatalf("the owner's feedback: %d %s", w.Code, w.Body.String())
	}
	rs, err := f.pages.Responses(f.as(f.owner, authz.ViaSession), plain, 0, 10)
	if err != nil || len(rs) != 1 || !rs[0].ByOwner || !strings.Contains(string(rs[0].Data), "dictated note, edited") {
		t.Fatalf("after one press: %v %+v", err, rs)
	}
}
