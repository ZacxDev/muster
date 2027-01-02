package ui

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// The agent page's width steps from lg up: the shell's, unchanged by the chat
// column losing its base step. Literal, not read off chatColumnMaxW.
var chatColumnWideSteps = []string{"lg:max-w-5xl", "xl:max-w-6xl", "2xl:max-w-[110rem]", "min-[2560px]:max-w-[150rem]"}

// baseMaxW returns the class tokens of cls that cap the width at EVERY size: a
// max-w-* with no breakpoint prefix.
func baseMaxW(cls string) []string {
	var out []string
	for _, c := range strings.Fields(cls) {
		if strings.HasPrefix(c, "max-w-") {
			out = append(out, c)
		}
	}
	return out
}

// TestTheChatColumnHasNoCapBelowLg: on the chief's page and on a dispatched
// agent's (both kinds: a gateway agent's two-row header, a claude-code agent's
// folded one), every element sized by the page's width ladder — the header row,
// the chat column, the folded header's search bar, the chief's strip — has no
// width cap below lg, and the shell's lg+ steps. A mirrored session's Rendered
// view fills the window below lg; the chat capped at max-w-xl (576px) did not:
// 544px of chat in a 749px window (e2e/tests/chief-chat-width.spec.ts measures
// the layout).
//
// 🔴 RED at the base: the chat column and the header row carried max-w-xl.
func TestTheChatColumnHasNoCapBelowLg(t *testing.T) {
	bar := ChiefChatBar{SessionID: 7}
	for _, tc := range []struct {
		name string
		v    AgentDetailView
	}{
		{"dispatched gateway agent", AgentDetailView{Name: "worker", ID: 1}},
		{"dispatched claude-code agent", AgentDetailView{Name: "worker", ID: 1, Kind: agents.KindClaudeCode}},
		{"gateway chief", AgentDetailView{Name: "chief", ID: 2, ActiveSessionID: 7, ChiefChat: &bar}},
		{"claude-code chief", AgentDetailView{Name: "chief", ID: 2, ActiveSessionID: 7, ChiefChat: &bar, Kind: agents.KindClaudeCode}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := renderString(t, AgentDetailPage(tc.v, Features{}))
			sized, chat := 0, false
			for _, cls := range classAttrs(doc) {
				if !hasClass(cls, "lg:max-w-5xl") {
					continue
				}
				sized++
				if hasClass(cls, "flex-1") && hasClass(cls, "gap-4") && hasClass(cls, "min-h-0") {
					chat = true
				}
				if caps := baseMaxW(cls); len(caps) > 0 {
					t.Errorf("an element sized by the page's ladder caps its width below lg with %v: class=%q", caps, cls)
				}
				for _, step := range chatColumnWideSteps {
					if !hasClass(cls, step) {
						t.Errorf("an element sized by the page's ladder lacks the shell's %q: class=%q", step, cls)
					}
				}
			}
			if !chat {
				t.Fatalf("no chat column (the <main> with flex-1 gap-4 min-h-0) carries the ladder; %d elements did", sized)
			}
			if sized < 2 {
				t.Errorf("%d elements carry the ladder, want the header row and the chat column at least", sized)
			}
			if tc.v.ChiefChat != nil && !strings.Contains(doc, "data-chief-strip-row") {
				t.Error("the chief's page drew no chief strip: this case is not the chief's page")
			}
		})
	}
}

// TestTheShellColumnKeepsItsCapBelowLg: the change is the agent page's alone.
// The other users of contentWidth() — the shell's tab column, the task-not-found
// page, a nav document — keep max-w-xl below lg.
func TestTheShellColumnKeepsItsCapBelowLg(t *testing.T) {
	docs := map[string]string{
		"shell /" + visibleTabs(Features{})[0].Key: renderString(t, Page(visibleTabs(Features{})[0].Key, Features{})),
		"task not found": renderString(t, TaskNotFoundPage("42", Features{})),
		"nav document":   renderString(t, NavDocument(NavDocumentView{Title: "Plain", Main: `<p>x</p>`})),
	}
	for name, doc := range docs {
		n := 0
		for _, cls := range classAttrs(doc) {
			if hasClass(cls, "lg:max-w-5xl") {
				n++
				if !hasClass(cls, "max-w-xl") {
					t.Errorf("%s: a column lost its max-w-xl below lg: class=%q", name, cls)
				}
			}
		}
		if n == 0 {
			t.Errorf("%s: no element carries the shell's ladder; this guard measured nothing", name)
		}
	}
}
