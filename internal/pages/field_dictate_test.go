package pages

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fieldShell is the owner's shell of a version, scriptFree or not, with the
// owner chrome a server with speech-to-text gives (fc), or a link's (owner
// false).
func fieldShell(owner, scriptFree bool, fc *FeedbackChrome) string {
	v := ShellView{Title: "Replies", FrameSrc: "/pages/7/versions/2/content", Base: "/pages/7/versions/2", Nonce: "N7", Feedback: fc}
	if owner {
		v.Owner = &OwnerChrome{PageID: 7, Version: 2, ScriptFree: scriptFree}
	} else {
		v.FrameSrc, v.Base = "/s/tok-f/content", "/s/tok-f"
	}
	return Shell(v)
}

func micChrome() *FeedbackChrome {
	return &FeedbackChrome{Mic: `<button data-dictate="/transcribe" id="page-feedback-mic">mic-3</button>`, MicNote: `<p id="page-feedback-note"></p>`,
		MicScript: `/*recorder-js-5*/`, FieldMic: `<button data-dictate="/transcribe" id="page-field-dictate-mic">field-mic-11</button><p id="page-field-dictate-note" hidden></p>`}
}

// TestTheFieldMicIsTheOwnersOnAScriptFreeVersionOnly: the shell draws the
// hidden field-dictation control and its script (and with it, the frame's
// mics: the shell is what says {on:true}) in exactly one case — the owner's
// view of a version with no html block, on a server with speech-to-text. A
// version with an html block, a link's viewer, an owner on a server without
// speech-to-text, and a shell with no Feedback chrome (a team member) draw
// none. Where it is drawn the one-tap send is untouched: no "Send as you?"
// bar, CONFIRM false.
func TestTheFieldMicIsTheOwnersOnAScriptFreeVersionOnly(t *testing.T) {
	on := fieldShell(true, true, micChrome())
	i := strings.Index(on, "<script nonce=")
	if i < 0 {
		t.Fatal("no shell script")
	}
	for _, want := range []string{`<div hidden data-field-dictate><textarea id="` + FieldDictateInputID + `"`, `field-mic-11</button>`, `id="page-field-dictate-note"`} {
		if !strings.Contains(on[:i], want) {
			t.Errorf("the owner's script-free shell lacks %q", want)
		}
	}
	for _, want := range []string{`window.__musterFieldMic={`, `/*recorder-js-5*/`, `if(m.toggle!==true||btn.disabled)return;`, `else if(m.op==="dictate"){if(fm)fm.on(m);}`, `if(fm)fm.attach(port);`} {
		if !strings.Contains(on[i:], want) {
			t.Errorf("the owner's script-free shell's script lacks %q", want)
		}
	}
	// 🔴 One tap still sends: the mic does not bring the bar back.
	if strings.Contains(on[:i], "data-send-confirm") || !strings.Contains(on[i:], ",CONFIRM=false,") {
		t.Error("the field mic brought the Send as you? bar back")
	}
	// The hidden control comes before the script that wires it.
	if strings.Index(on, FieldDictateMicID) > i {
		t.Error("the hidden control is drawn after the script")
	}

	for name, s := range map[string]string{
		"the owner's view of a version with an html block": fieldShell(true, false, micChrome()),
		"a link's viewer":                     fieldShell(false, true, &FeedbackChrome{}),
		"a link's viewer, given the chrome":   fieldShell(false, true, micChrome()),
		"an owner on a server without speech": fieldShell(true, true, &FeedbackChrome{}),
		"a team member (no Feedback chrome)":  fieldShell(true, true, nil),
		"chrome without the recorder script":  fieldShell(true, true, &FeedbackChrome{FieldMic: "x-field-mic-13"}),
		"chrome without the field control":    fieldShell(true, true, &FeedbackChrome{Mic: "m", MicScript: "/*recorder-js-17*/"}),
	} {
		if strings.Contains(s, "data-field-dictate") || strings.Contains(s, "__musterFieldMic={") || strings.Contains(s, "field-mic-11") || strings.Contains(s, "x-field-mic-13") {
			t.Errorf("%s draws the field microphone", name)
		}
		// The port still ignores "dictate" there: fm is undefined.
		if !strings.Contains(s, "var fm=window.__musterFieldMic;") {
			t.Errorf("%s: the port's dictate dispatch is missing", name)
		}
	}
	// The html-block owner's view keeps its bar.
	if html := fieldShell(true, false, micChrome()); !strings.Contains(html[:strings.Index(html, "<script nonce=")], "data-send-confirm") {
		t.Error("the owner's view of a version with an html block lost its bar")
	}
}

// TestTheContentCarriesTheFrameMicOnlyWithoutAnHTMLBlock: the SDK's mic code
// (drawing a mic after each built-in textarea once the shell says on, and
// sending only {toggle:true}) is in a content document with no html block; one
// with an html block carries only an inert dictate() and mics(), so no mic
// can ever be drawn there whatever the port says.
func TestTheContentCarriesTheFrameMicOnlyWithoutAnHTMLBlock(t *testing.T) {
	plain := Content(Version{Title: "Replies", Version: 2, Blocks: []Block{
		{Type: BlockForm, ID: "f1", Fields: []Field{{Name: "notes", Type: FieldTextarea}}},
		{Type: BlockApproval, ID: "a1", Label: "Ship it?", Comment: true},
	}}, RenderOptions{})
	for _, want := range []string{
		`if(d.op==="dictate"&&d.id===undefined){dictate(d);return;}`,
		`gal();rev();chat();toc();keyHints();mics();`,
		`D.querySelectorAll("section[data-muster-component] textarea")`,
		`R(PM,port,[{muster:1,op:"dictate",toggle:true}]);`,
		`if(ev.isTrusted!==true||!port||!dOn||b.disabled)return;`,
		`.mp-dictate .mp-mic{`,
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("the script-free content lacks %q", want)
		}
	}
	withHTML := Content(Version{Title: "Mixed", Version: 1, Blocks: []Block{
		{Type: BlockHTML, HTML: "<p>own</p>"},
		{Type: BlockApproval, ID: "a1", Label: "Ship it?", Comment: true},
	}}, RenderOptions{})
	if !strings.Contains(withHTML, "function mics(){}function dictate(){}") {
		t.Error("the html-block content lacks the inert dictate()")
	}
	for _, not := range []string{`op:"dictate",toggle:true`, `data-muster-mic`, `.mp-dictate .mp-mic{`} {
		if strings.Contains(withHTML, not) {
			t.Errorf("the html-block content carries %q", not)
		}
	}
}

// TestTheFieldMicShellFixtureIsCurrent keeps e2e/testdata/pages-field-mic-shell.js
// — the shell's field-mic script (fieldDictateShellJS) — the one Shell writes,
// so the node test that runs it (e2e/pages-field-mic-shell.test.mjs: the
// port's message allowlist, the toggle, the state and transcript it hands
// back) runs the real script. After a change to it:
//
//	MUSTER_UPDATE_GOLDEN=1 go test ./internal/pages -run TestTheFieldMicShellFixtureIsCurrent
func TestTheFieldMicShellFixtureIsCurrent(t *testing.T) {
	got := fieldDictateShellJS() + "\n"
	if on := fieldShell(true, true, micChrome()); !strings.Contains(on, fieldDictateShellJS()) {
		t.Fatal("CONTROL: the owner's script-free shell does not carry fieldDictateShellJS")
	}
	path := filepath.Join("..", "..", "e2e", "testdata", "pages-field-mic-shell.js")
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != got {
		t.Errorf("%s is not the current field-mic shell script (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/pages -run TestTheFieldMicShellFixtureIsCurrent", path, err)
	}
}

// TestTheFieldMicSDKFixtureIsCurrent keeps e2e/testdata/pages-field-mic-sdk.js
// — the content document's SDK for a script-free page whose every kind of
// box has a field mic (a chat with its own submit_label, a form's textarea, a
// multi-line question, an approval's comment) — the one Content renders, so
// the node test that runs it (e2e/pages-chat-sdk.test.mjs, "Transcribe &
// send") runs the real script. After a change to the SDK:
//
//	MUSTER_UPDATE_GOLDEN=1 go test ./internal/pages -run 'Fixture'
func TestTheFieldMicSDKFixtureIsCurrent(t *testing.T) {
	blocks, _, err := Parse([]byte(`[{"type":"chat","id":"ana","submit_label":"Send feedback","messages":[{"from":"them","text":"hola"}],"draft":{"text":"hola Ana"}},
{"type":"form","id":"notes","fields":[{"name":"why","type":"textarea","label":"Why"}]},
{"type":"question","id":"q1","label":"Anything else?","multiline":true,"submit_label":"Answer"},
{"type":"approval","id":"ship","label":"Ship it?","comment":true}]`))
	if err != nil {
		t.Fatal(err)
	}
	doc := Content(Version{Title: "Dictation", Version: 1, Blocks: blocks}, RenderOptions{})
	i, j := strings.Index(doc, "<script>"), strings.LastIndex(doc, "</script></head>")
	if i < 0 || j < i {
		t.Fatal("no SDK script in the content document")
	}
	got := doc[i+len("<script>"):j] + "\n"
	path := filepath.Join("..", "..", "e2e", "testdata", "pages-field-mic-sdk.js")
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != got {
		t.Errorf("%s is not the current field-mic SDK script (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/pages -run 'Fixture'", path, err)
	}
	if !strings.Contains(got, "function dictate(d){") {
		t.Error("CONTROL: the fixture's script has no field-mic dictate")
	}
}

// TestTheFeedbackShellFixtureIsCurrent keeps e2e/testdata/pages-feedback-shell.js
// — the owner's Feedback panel script (feedbackScript) — the one Shell writes,
// so the node test that runs it (e2e/pages-field-mic-shell.test.mjs, the
// panel's "Transcribe & send") runs the real script. After a change to it:
//
//	MUSTER_UPDATE_GOLDEN=1 go test ./internal/pages -run 'Fixture'
func TestTheFeedbackShellFixtureIsCurrent(t *testing.T) {
	got := feedbackScript("/pages/7/versions/2/feedback", true) + "\n"
	if on := fieldShell(true, true, micChrome()); !strings.Contains(on, strings.TrimSuffix(got, "\n")) {
		t.Fatal("CONTROL: the owner's shell does not carry this feedbackScript")
	}
	path := filepath.Join("..", "..", "e2e", "testdata", "pages-feedback-shell.js")
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != got {
		t.Errorf("%s is not the current Feedback panel script (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/pages -run 'Fixture'", path, err)
	}
}
