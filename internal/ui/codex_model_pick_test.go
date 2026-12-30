package ui

import (
	"encoding/json"
	"html"
	"strings"
	"testing"
	"time"

	g "maragu.dev/gomponents"
)

func codexHTML(t *testing.T, n g.Node) string {
	t.Helper()
	var b strings.Builder
	if err := n.Render(&b); err != nil {
		t.Fatal(err)
	}
	return html.UnescapeString(b.String())
}

// Where Codex is offered, starting a chat on it says what it costs and that it is billed
// by use, next to the button. Where it is not, nothing names it.
func TestACodexChatIsOfferedWithWhatItCosts(t *testing.T) {
	bar := &ChiefChatBar{AgentID: 7, SessionID: 3, Codex: true}
	menu := codexHTML(t, chiefNewChatControl(bar, ChatSurfacePage, "m", true))
	for _, want := range []string{codexNewChatAttr, `name="runtime" value="codex"`, CodexBilledWords, `<option value="gpt-6.2-sol" selected>GPT-6.2 Sol (medium cost)</option>`,
		"GPT-6 Luna (lowest cost)", "GPT-6.3 Astra (high cost)", "/sessions/side"} {
		if !strings.Contains(menu, want) {
			t.Errorf("the new chat menu has no %q", want)
		}
	}
	forms := codexHTML(t, g.Group(runtimeModelForms([]SessionRuntimeView{{Runtime: CodexRuntime, Label: "Codex"}}, nil, ChatSurfacePage, "/x", "data-f", "Continue")))
	if !strings.Contains(forms, `value="codex"`) || !strings.Contains(forms, CodexBilledWords) {
		t.Errorf("Continue in a new session: %s", forms)
	}
	bar.Codex = false
	bar.NewChatModels = []string{"opus"}
	if off := codexHTML(t, chiefNewChatControl(bar, ChatSurfacePage, "m", true)); strings.Contains(off, "odex") {
		t.Error("Codex is offered where it is off")
	}
	// The primary's own model is never picked from Codex's.
	bar.Codex = true
	if p := codexHTML(t, g.Group(chiefModelChoices(bar, chiefModelChoice{post: g.Group{}, fieldID: "f", modelAttr: "data-a", openRouterAttr: "data-b", start: "Use"}))); strings.Contains(p, "odex") {
		t.Error("the primary chat can be put on Codex")
	}
}

func TestTheCodexLimitCardNamesCodex(t *testing.T) {
	b, _ := json.Marshal(SpendCapCard{Codex: true, DaySpentUSD: 20.1, DailyCapUSD: 20, ResetsAt: time.Date(2031, 3, 15, 0, 0, 0, 0, time.UTC)})
	out := codexHTML(t, spendCapCard(string(b), nil, nil))
	if !strings.Contains(out, "spending limit is reached") || !strings.Contains(out, "$20.10 of the $20.00") || strings.Contains(out, "OpenRouter") {
		t.Errorf("%s", out)
	}
}
