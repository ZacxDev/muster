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
// alike), its index, and how many rules in css have exactly that selector —
// at the top level or inside an at-rule — so a caller can require ONE: a
// second rule for the same selector later in the file would win the cascade
// while the first still read as the answer.
func cssRule(css, selector string) (body string, at, n int) {
	norm := func(s string) string {
		s = regexp.MustCompile(`/\*[\s\S]*?\*/`).ReplaceAllString(s, "")
		s = strings.ReplaceAll(s, `"`, "")
		return regexp.MustCompile(`\s+`).ReplaceAllString(s, "")
	}
	c, sel := norm(css), norm(selector)+"{"
	at = -1
	for i := 0; ; {
		j := strings.Index(c[i:], sel)
		if j < 0 {
			break
		}
		j += i
		// A whole selector starts the file or follows the end of a rule or
		// the opening of an at-rule's block — not mid-way through a longer one.
		if j == 0 || c[j-1] == '}' || c[j-1] == '{' {
			n++
			if at < 0 {
				b := c[j+len(sel):]
				body, at = strings.TrimSuffix(b[:strings.Index(b, "}")], ";"), j
			}
		}
		i = j + len(sel)
	}
	return body, at, n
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
			one := func(sel string, n int) {
				if n != 1 {
					t.Errorf("%d rules for %s, want exactly one", n, sel)
				}
			}
			barSel := `html[data-keyboard] [data-switcher-room] > #session-switcher`
			got, _, n := cssRule(css, barSel)
			one(barSel, n)
			if got != "display:none" {
				t.Errorf("a marked room's bar under the keyboard: {%s}, want {display:none}", got)
			}
			roomSel := `html[data-keyboard] [data-switcher-room]`
			room, roomAt, n := cssRule(css, roomSel)
			one(roomSel, n)
			if room != "padding-bottom:env(safe-area-inset-bottom)" {
				t.Errorf("CONTROL: the generic room rule is {%s}", room)
			}
			paneSel := `html[data-keyboard] [data-switcher-room="` + switcherRoomPane + `"]`
			pane, paneAt, n := cssRule(css, paneSel)
			one(paneSel, n)
			if pane != "padding-bottom:0" {
				t.Errorf("the pane's room under the keyboard: {%s}, want {padding-bottom:0}", pane)
			}
			if paneAt >= 0 && paneAt < roomAt {
				t.Errorf("the pane's rule (at %d) is before the generic room rule (at %d), which ties it and so wins", paneAt, roomAt)
			}
		})
	}
}

// TestTheKeyboardMarkNeedsATouchScreenAndAFieldOutsideTheBar pins two clauses
// of the keyboard predicate (switcherKeyboardJS), as the script's own text —
// a STRUCTURAL pin of the source, not a behaviour test: the behaviour is
// e2e/tests/chat-keyboard-bar.spec.ts's ("a fine pointer", "⋯ → Tags…").
//
//   - the mark is gated on the touch layout's query (DockTouchQuery), read
//     live: a fine pointer has no soft keyboard, and a height drop there is a
//     window split or docked developer tools;
//   - a focused field INSIDE the bar (its Tags… editor, its Rename dialog) is
//     not typing for the mark: hiding the bar would take that field's box
//     away and cycle.
func TestTheKeyboardMarkNeedsATouchScreenAndAFieldOutsideTheBar(t *testing.T) {
	js := switcherKeyboardJS
	for _, want := range []string{
		`var touch = window.matchMedia ? window.matchMedia('` + DockTouchQuery + `') : null;`,
		`var up = !!touch && touch.matches && typing() && tallest - h >= `,
		`if (a.closest && a.closest('#` + SwitcherID + `')) return false;`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("the keyboard predicate lost a clause: %s", want)
		}
	}
	// The in-bar clause is inside typing(), before any field counts as typing.
	ty := js[strings.Index(js, "function typing()"):]
	ty = ty[:strings.Index(ty, "function kbCheck()")]
	if c, f := strings.Index(ty, "a.closest('#"+SwitcherID+"')"), strings.Index(ty, "a.tagName === 'TEXTAREA'"); c < 0 || f < 0 || c > f {
		t.Errorf("typing() does not rule out a field in the bar before it counts a field (closest at %d, textarea at %d)", c, f)
	}
}
