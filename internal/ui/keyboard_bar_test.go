package ui

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// TestEveryComposerDocumentsBarStepsAsideForTheKeyboard: on EVERY document
// that draws a message box and the session switcher's bar (the recent-sessions
// strip), the bar is one the keyboard rule hides — its container carries a
// room mark (switcherRoomAttr), or it is the global bar the rule names by id.
// An operator report: on the chief's chat, a long prompt typed with the phone
// keyboard open sat under the strip; the agent chat pane's room was the one
// bar room with no mark, so html[data-keyboard] never hid it. The agent pane's
// mark is "pane" (its own padding rule, below).
//
// The ledger is by DOCUMENT: a new composer document that draws the bar must
// be added here, and the assertion is on the bar's container's state, not on
// any word in the markup.
func TestEveryComposerDocumentsBarStepsAsideForTheKeyboard(t *testing.T) {
	sw := NewSwitcher(navAgentFixture(), navMirrorFixture(), nil, SwitcherCurrent{})
	agent := AgentDetailView{ID: 9, Name: "ag-nine", Status: "running", ActiveSessionID: 1, Switcher: sw}
	chief := chiefPageView(true)
	chief.Switcher = sw
	chief.ChiefChat = &ChiefChatBar{AgentID: 7, AgentName: "chief-cc", SessionID: 3, Primary: true}
	side := chiefPageView(true)
	side.Switcher = sw
	side.ChiefChat = &ChiefChatBar{AgentID: 7, AgentName: "chief-cc", SessionID: 4}
	for _, c := range []struct {
		name, doc, box string
		// mark is the room mark the bar's container must carry ("" for the
		// global bar, whose container is #global-switcher itself).
		mark string
	}{
		{"an agent's chat page", renderString(t, AgentDetailPage(agent, Features{})), "chat-input", switcherRoomPane},
		{"the chief's chat page", renderString(t, AgentDetailPage(chief, Features{})), "chat-input", switcherRoomPane},
		{"a chief's side chat", renderString(t, AgentDetailPage(side, Features{})), "chat-input", switcherRoomPane},
		{"a mirrored window's Rendered view", renderString(t, MirrorViewPage(MirrorViewView{Host: "host-a", Session: "main", Interactive: true, Switcher: sw})), "mv-input", "pinned"},
		{"a mirrored window's Terminal view", renderString(t, AgentTerminalPage(AgentTerminalView{Name: "s1", WSPath: "/mirror/terminal/ws?host=laptop&session=s1",
			Composer: &MirrorComposerView{SendPath: MirrorTerminalSendPath, Host: "laptop", Session: "s1", Window: "@8"}, StepUp: &StepUpView{}, Switcher: sw})), "mv-input", "flow"},
		// The shell (the chief panel's page; its tabs' answer boxes) draws the
		// global bar.
		{"the shell, with the chief panel", renderString(t, Page("tasks", Features{Switcher: sw})), "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := pinParse(t, c.doc)
			byID := func(id string) []*html.Node {
				return pinFind(doc, func(n *html.Node) bool { v, _ := pinAttr(n, "id"); return v == id })
			}
			if c.box != "" && len(byID(c.box)) != 1 {
				t.Fatalf("CONTROL: the document draws %d #%s, want its one message box", len(byID(c.box)), c.box)
			}
			bars := byID(SwitcherID)
			if len(bars) != 1 {
				t.Fatalf("CONTROL: %d #%s, want the one bar", len(bars), SwitcherID)
			}
			box := bars[0].Parent
			if c.mark == "" {
				if id, _ := pinAttr(box, "id"); id != GlobalSwitcherID {
					t.Fatalf("the bar's container is #%s, want #%s (the rule hides it by id)", id, GlobalSwitcherID)
				}
				return
			}
			if m, ok := pinAttr(box, switcherRoomAttr); !ok || m != c.mark {
				t.Errorf("the bar's container carries %s=%q (present %v), want %q: html[data-keyboard] does not hide this bar", switcherRoomAttr, m, ok, c.mark)
			}
		})
	}
	// The chief panel's own copy of the pane draws no bar, so no mark either:
	// a mark with no bar in it would collapse padding the panel never reserved.
	panel := renderString(t, agentChatPane(AgentDetailView{Name: "a", Status: "running", ActiveSessionID: 1, Switcher: sw, Surface: ChatSurfaceChiefPanel}))
	if strings.Contains(panel, switcherRoomAttr) {
		t.Error("the chief panel's pane carries a bar room mark with no bar")
	}
}

// cssRule is selector's declaration block in css, whitespace-free and with
// attribute quotes dropped (so the source and the minified build compare
// alike), or "" when css has no such rule. Its index is returned too.
func cssRule(css, selector string) (string, int) {
	norm := func(s string) string {
		s = regexp.MustCompile(`/\*[\s\S]*?\*/`).ReplaceAllString(s, "")
		s = strings.ReplaceAll(s, `"`, "")
		return regexp.MustCompile(`\s+`).ReplaceAllString(s, "")
	}
	c, sel := norm(css), norm(selector)+"{"
	at := strings.Index(c, "}"+sel)
	if at < 0 {
		if !strings.HasPrefix(c, sel) {
			return "", -1
		}
		at = -1
	}
	body := c[at+1+len(sel):]
	return strings.TrimSuffix(body[:strings.Index(body, "}")], ";"), at + 1
}

// TestTheKeyboardRuleHidesThePanesBarAndGivesBackItsRoom: in the stylesheet
// (web/css/input.css) AND the committed build (web/static/app.css), while
// <html data-keyboard> is set, a marked room's bar is display:none, and the
// agent pane's room ("pane") gives back ALL its padding — not down to the
// safe-area inset as a pinned room does, since the pane sits inside the
// page's already-inset column. The pane's rule ties the generic room rule on
// specificity, so it must come AFTER it.
func TestTheKeyboardRuleHidesThePanesBarAndGivesBackItsRoom(t *testing.T) {
	for _, f := range []string{"../../web/css/input.css", "../../web/static/app.css"} {
		t.Run(f, func(t *testing.T) {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			css := string(raw)
			if got, _ := cssRule(css, `html[data-keyboard] [data-switcher-room] > #session-switcher`); got != "display:none" {
				t.Errorf("a marked room's bar under the keyboard: {%s}, want {display:none}", got)
			}
			room, roomAt := cssRule(css, `html[data-keyboard] [data-switcher-room]`)
			if room != "padding-bottom:env(safe-area-inset-bottom)" {
				t.Errorf("CONTROL: the generic room rule is {%s}", room)
			}
			pane, paneAt := cssRule(css, `html[data-keyboard] [data-switcher-room="`+switcherRoomPane+`"]`)
			if pane != "padding-bottom:0" {
				t.Errorf("the pane's room under the keyboard: {%s}, want {padding-bottom:0}", pane)
			}
			if paneAt >= 0 && paneAt < roomAt {
				t.Errorf("the pane's rule (at %d) is before the generic room rule (at %d), which ties it and so wins", paneAt, roomAt)
			}
		})
	}
}
