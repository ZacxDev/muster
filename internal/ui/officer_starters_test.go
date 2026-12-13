package ui

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/web"
)

// TestAnOfficersEmptyChatOffersItsStartersAsQuickActions: an officer's chat
// log with no message draws each starter prompt as THE quick action (the
// chief's: a type=button carrying the prompt, naming the box it fills, and the
// line saying a tap fills, not sends); a log with a message draws none; and
// the chief's own intro is the same block, aimed at #chat-input (no target).
func TestAnOfficersEmptyChatOffersItsStartersAsQuickActions(t *testing.T) {
	starters := []string{"What now?", "What waits on me?", "Draft one & stop."}
	v := AgentDetailView{Status: "running", Surface: ChatSurfaceOfficer, Starters: starters, StarterTarget: "mv-input"}
	body, _, err := ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	empty := string(body)
	for _, p := range []string{"What now?", "What waits on me?", "Draft one &amp; stop."} {
		want := `<button type="button" ` + QuickActionAttr + `="` + p + `" ` + QuickActionTargetAttr + `="mv-input"`
		if !strings.Contains(empty, want) {
			t.Errorf("the empty officer chat lacks %q\n%s", want, empty)
		}
	}
	if !strings.Contains(empty, "data-officer-starters") || !strings.Contains(empty, QuickActionsNote) || !strings.Contains(empty, "data-chat-empty") {
		t.Errorf("the empty officer chat lacks its starters block, its note or its empty line:\n%s", empty)
	}
	v.Messages = []ChatLine{{Role: "user", Content: "hello"}}
	body, _, err = ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), QuickActionAttr) || strings.Contains(string(body), "data-officer-starters") {
		t.Errorf("an officer chat with a message still offers its starters:\n%s", body)
	}
	// None on another surface, and none when the type has none.
	for _, other := range []AgentDetailView{
		{Status: "running", Surface: ChatSurfacePage, Starters: starters},
		{Status: "running", Surface: ChatSurfaceOfficer},
	} {
		b, _, err := ChatLogBody(other)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "data-officer-starters") {
			t.Errorf("surface %q with %d starters draws them", other.Surface, len(other.Starters))
		}
	}
	// The chief's intro is the same quick actions, filling #chat-input.
	var chief strings.Builder
	if err := chiefIntro().Render(&chief); err != nil {
		t.Fatal(err)
	}
	for _, a := range chiefQuickActions {
		if !strings.Contains(chief.String(), `<button type="button" `+QuickActionAttr+`="`+strings.ReplaceAll(a, "'", "&#39;")+`" class=`) {
			t.Errorf("the chief's intro lacks its quick action %q (with no target)\n%s", a, chief.String())
		}
	}
	if strings.Contains(chief.String(), QuickActionTargetAttr) {
		t.Error("the chief's quick actions name a target: they fill #chat-input")
	}
}

// TestTheQuickActionHandlerFillsTheNamedBoxNeverSends: the one delegated
// handler (chiefPanelScript) fills the box the button names, else
// #chat-input, appending to a draft — and submits nothing.
func TestTheQuickActionHandlerFillsTheNamedBoxNeverSends(t *testing.T) {
	raw, err := fs.ReadFile(web.Files, strings.TrimPrefix(chiefPanelScriptSrc, "/"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, want := range []string{
		`document.getElementById(target || 'chat-input')`,
		`fillInput(qa.getAttribute('` + QuickActionAttr + `') || '', qa.getAttribute('` + QuickActionTargetAttr + `'))`,
		`draft.replace(/\s+$/, '') + '\n' + text`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("the quick-action handler lacks %q", want)
		}
	}
	i := strings.Index(src, "function fillInput(")
	j := strings.Index(src[i:], "\n  }\n")
	fill := src[i : i+j]
	for _, sends := range []string{"submit", ".click()", "send("} {
		if strings.Contains(fill, sends) {
			t.Errorf("fillInput sends (%q):\n%s", sends, fill)
		}
	}
}

// TestTheOfficerChatComposerIsTheComposer: the officer chat's box is THE
// composer (its form, box, draft key and Send) and carries its send script.
func TestTheOfficerChatComposerIsTheComposer(t *testing.T) {
	key := OfficerChatDraftKey(7, 9, "marketing:example")
	var b strings.Builder
	if err := OfficerChatComposer(ComposerView{SendPath: "/officers/marketing:example/chat", Placeholder: "Message it", Aria: "Message to it", DraftKey: key}).Render(&b); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	for _, want := range []string{`id="mv-form"`, `method="post"`, `action="/officers/marketing:example/chat"`, `id="mv-input"`, `name="text"`,
		composerFitClass, `data-draft-key="` + strings.ReplaceAll(key, `"`, "&#34;") + `"`, `id="mv-send"`, `enterkeyhint="send"`,
		"var form = document.getElementById('mv-form');"} {
		if !strings.Contains(got, want) {
			t.Errorf("the officer chat composer lacks %q", want)
		}
	}
	if OfficerChatDraftKey(7, 9, "a:b") == OfficerChatDraftKey(7, 9, "a:c") || OfficerChatDraftKey(7, 9, "a:b") == OfficerChatDraftKey(8, 9, "a:b") ||
		OfficerChatDraftKey(7, 9, "a:b") == OfficerChatDraftKey(7, 10, "a:b") {
		t.Error("two officers', owners' or users' chats share a draft")
	}
}
