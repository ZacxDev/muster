package ui

import (
	"html"
	"strings"
	"testing"
)

// TestThePrimarysMenuOffersThePrimaryModelWithTheNewSessionPicker: the
// primary's ⋯ holds "Primary model" — the "+ New session" menu's own choices
// (chiefModelChoices: Default, each Claude model, the OpenRouter search),
// each posting to the primary-model route naming the primary, behind the
// confirm; a side chat's ⋯ has none, and nor does a primary where no model is
// offered (the "+" menu has none either).
func TestThePrimarysMenuOffersThePrimaryModelWithTheNewSessionPicker(t *testing.T) {
	b := &ChiefChatBar{AgentID: 71, SessionID: 500, Primary: true, NewChatModels: []string{"opus", "sonnet", "haiku"}, OpenRouter: true}
	primary := SessionView{ID: 500, IsDefault: true, Active: true}
	out := renderString(t, chiefChipMenu(b, primary, ChiefChatKindPrimary, "Primary", ChatSurfacePage))
	if !strings.Contains(out, chiefPrimaryModelAttr) || !strings.Contains(out, ">"+ChiefPrimaryModelLabel+"<") {
		t.Fatalf("the primary's menu has no Primary model section:\n%s", out)
	}
	for _, m := range []string{"", "opus", "sonnet", "haiku"} {
		if !strings.Contains(out, chiefPrimaryModelEntryAttr+`="`+m+`"`) {
			t.Errorf("no Primary model entry for %q", m)
		}
	}
	if !strings.Contains(out, chiefPrimaryModelOpenRouterAttr) || !strings.Contains(out, `name="runtime" value="opencode"`) {
		t.Error("no OpenRouter search in Primary model")
	}
	unescaped := html.UnescapeString(out)
	if n := strings.Count(unescaped, `hx-post="/agents/71/sessions/primary-model?primary=500&current=500"`); n != 5 {
		t.Errorf("%d forms post to the primary-model route naming the primary, want 5 (Default, 3 models, OpenRouter)", n)
	}
	if n := strings.Count(unescaped, `hx-confirm="`+PrimaryModelConfirm+`"`); n != 5 {
		t.Errorf("%d Primary model forms ask the confirm, want 5", n)
	}
	// The "+" menu's own picker, unchanged: no confirm there.
	plus := html.UnescapeString(renderString(t, chiefNewChatChip(b, ChatSurfacePage)))
	if strings.Contains(plus, PrimaryModelConfirm) || strings.Contains(plus, "primary-model") {
		t.Error("the + menu picks the primary model")
	}

	side := SessionView{ID: 600, Active: true}
	b.SessionID, b.Primary = 600, false
	if out := renderString(t, chiefChipMenu(b, side, ChiefChatKindSide, "New chat", ChatSurfacePage)); strings.Contains(out, chiefPrimaryModelAttr) {
		t.Error("a side chat's menu offers the primary model")
	}
	// Make primary: offered on a Claude side chat, not on an OpenRouter one
	// (Primary model is the one way to put the primary on OpenRouter).
	side.DefaultPath = "/agents/71/sessions/600/default"
	if out := renderString(t, chiefChipMenu(b, side, ChiefChatKindSide, "New chat", ChatSurfacePage)); !strings.Contains(out, chiefMakePrimaryAttr) {
		t.Error("control: a Claude side chat's menu has no Make primary")
	}
	side.Runtime = OpenRouterRuntime
	if out := renderString(t, chiefChipMenu(b, side, ChiefChatKindSide, "New chat", ChatSurfacePage)); strings.Contains(out, chiefMakePrimaryAttr) {
		t.Error("an OpenRouter side chat's menu offers Make primary")
	}
	none := &ChiefChatBar{AgentID: 71, SessionID: 500, Primary: true}
	if out := renderString(t, chiefChipMenu(none, primary, ChiefChatKindPrimary, "Primary", ChatSurfacePage)); strings.Contains(out, chiefPrimaryModelAttr) {
		t.Error("Primary model offered where no model is")
	}
}

// TestThePrimaryModelConfirmIsPlainWords pins the confirm whole (the owner's
// top layer: no ids, no jargon).
func TestThePrimaryModelConfirmIsPlainWords(t *testing.T) {
	const want = "Run your chief's primary chat on this model from now on? A fresh primary chat starts on it: " +
		"this one is archived (its history is kept), the chief writes a short handover here and starts the new one with " +
		"it, and every delivery goes to the new chat."
	if PrimaryModelConfirm != want {
		t.Errorf("the confirm is\n%q\nwant\n%q", PrimaryModelConfirm, want)
	}
}
