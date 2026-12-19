package ui

import (
	"reflect"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// The chief chats' inline confirm (chiefInlineConfirm): Fresh primary, a
// Primary model pick and Continue in a new session each confirm INSIDE the
// menu (or the budget card), never with a native confirm() (hx-confirm). Every
// expectation is a literal: the sentences, routes and labels are spelled out
// here, not read from the code under test.

// inlineConfirmShape is what one inline confirm draws.
type inlineConfirmShape struct {
	// Sentence is the step's explanation; Go its send button's words.
	Sentence, Go string
	// Picked: the step has a line naming the pick (hidden until a pick).
	Picked bool
	// Hidden: the step is hidden as drawn.
	Hidden bool
	// Forms is every form's hx-post in the body, in order; Choices each
	// form's own words for its pick (data-chief-confirm-choice), where it has
	// some.
	Forms, Choices []string
}

// inlineConfirmOf is the one inline confirm at or under n, checked for what
// every use must hold: a body and a step, the step a role=group holding no
// form, its send button and Cancel plain buttons (type=button) that are 44px
// targets — so nothing in the step can post by itself.
func inlineConfirmOf(t *testing.T, n *html.Node) inlineConfirmShape {
	t.Helper()
	all := allAttr(n, "data-chief-confirm")
	if len(all) != 1 {
		t.Fatalf("%d inline confirms, want 1", len(all))
	}
	c := all[0]
	bodies, panels := allAttr(c, "data-chief-confirm-body"), allAttr(c, "data-chief-confirm-panel")
	if len(bodies) != 1 || len(panels) != 1 {
		t.Fatalf("the confirm has %d bodies and %d steps, want 1 and 1", len(bodies), len(panels))
	}
	body, panel := bodies[0], panels[0]
	var s inlineConfirmShape
	s.Hidden = hasAttr(panel, "hidden")
	s.Picked = findAttr(panel, "data-chief-confirm-picked") != nil
	if attrOf(panel, "role") != "group" {
		t.Errorf("the step is not a role=group")
	}
	if insideTag(panel, "form") || len(allTag(panel, "form")) != 0 {
		t.Errorf("the step holds or is inside a form: it could post by itself")
	}
	if ps := allTag(panel, "p"); len(ps) > 0 {
		s.Sentence = focusNodeText(ps[0])
	}
	var buttons []string
	for _, b := range allTag(panel, "button") {
		if attrOf(b, "type") != "button" {
			t.Errorf("the step's %q is a %q, want a plain button", focusNodeText(b), attrOf(b, "type"))
		}
		if !nodeHasClass(b, "min-h-[44px]") {
			t.Errorf("the step's %q is not a 44px target", focusNodeText(b))
		}
		switch {
		case hasAttr(b, "data-chief-confirm-go"):
			s.Go = focusNodeText(b)
			buttons = append(buttons, "go")
		case hasAttr(b, "data-chief-confirm-cancel"):
			buttons = append(buttons, "cancel:"+focusNodeText(b))
		default:
			buttons = append(buttons, "other:"+focusNodeText(b))
		}
	}
	if got := strings.Join(buttons, " "); got != "go cancel:Cancel" {
		t.Errorf("the step's buttons are %q, want the send button then Cancel", got)
	}
	for _, f := range allTag(body, "form") {
		s.Forms = append(s.Forms, attrOf(f, "hx-post"))
		if hasAttr(f, "data-chief-confirm-choice") {
			s.Choices = append(s.Choices, attrOf(f, "data-chief-confirm-choice"))
		}
	}
	return s
}

// allTag is every element under n (n included) named tag.
func allTag(n *html.Node, tag string) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.ElementNode && x.Data == tag {
			out = append(out, x)
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return out
}

// TestPrimaryModelPicksConfirmInsideTheMenu: the primary's ⋯ "Primary model"
// — Default, each Claude model and the OpenRouter search, every one posting to
// the primary-model route naming the primary and the open chat — sits inside
// one inline confirm saying what a pick does, with "Use this model" and a
// line naming the pick; no form carries a native confirm. On both surfaces.
// RED at the base: each of the five forms carried hx-confirm, and there was no
// inline confirm.
func TestPrimaryModelPicksConfirmInsideTheMenu(t *testing.T) {
	const words = "Run your chief's primary chat on this model from now on? A fresh primary chat starts on it: " +
		"this one is archived (its history is kept), the chief writes a short handover here and starts the new one with " +
		"it, and every delivery goes to the new chat."
	for _, c := range []struct {
		surface ChatSurface
		route   string
	}{
		{ChatSurfacePage, "/agents/71/sessions/primary-model?primary=500&current=500"},
		{ChatSurfaceChiefPanel, "/agents/71/sessions/primary-model?primary=500&surface=chief-panel&current=500"},
	} {
		b := &ChiefChatBar{AgentID: 71, SessionID: 500, Primary: true, NewChatModels: []string{"opus", "sonnet", "haiku"}, OpenRouter: true}
		primary := SessionView{ID: 500, IsDefault: true, Active: true}
		doc := parseFragment(t, renderString(t, chiefChipMenu(b, primary, ChiefChatKindPrimary, "Primary", c.surface)))
		sections := allAttr(doc, "data-chief-primary-model")
		if len(sections) != 1 {
			t.Fatalf("%s: %d Primary model sections, want 1", c.surface, len(sections))
		}
		got := inlineConfirmOf(t, sections[0])
		want := inlineConfirmShape{
			Sentence: words, Go: "Use this model", Picked: true, Hidden: true,
			Forms:   []string{c.route, c.route, c.route, c.route, c.route},
			Choices: []string{ChiefDefaultModelUnknown, "Opus", "Sonnet", "Haiku"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Primary model's confirm is\n%+v\nwant\n%+v", c.surface, got, want)
		}
		if n := len(allAttr(doc, "hx-confirm")); n != 0 {
			t.Errorf("%s: the primary's menu asks %d native confirms, want none", c.surface, n)
		}
	}
	// The "+" menu's own picker (the same choices) asks nothing: a new side
	// chat replaces nothing.
	b := &ChiefChatBar{AgentID: 71, SessionID: 500, Primary: true, NewChatModels: []string{"opus"}, OpenRouter: true}
	plus := renderString(t, chiefNewChatChip(b, ChatSurfacePage))
	if strings.Contains(plus, "data-chief-confirm") || strings.Contains(plus, "hx-confirm") {
		t.Errorf("the + menu asks a confirm:\n%s", plus)
	}
}

// TestContinueConfirmsInsideTheMenu: the open side chat's ⋯ "Continue in a
// new session" — one form per offered runtime, each posting to the chat's
// continue route — sits inside one inline confirm saying what continuing does,
// with "Continue" and a line naming the pick; so does the budget card's
// Continue (Claude Code alone). No native confirm on either. RED at the base:
// every continue form carried hx-confirm.
func TestContinueConfirmsInsideTheMenu(t *testing.T) {
	const words = "Continue this chat in a new session? This chat writes a handover for it, the new session " +
		"starts from that handover, and this chat is then archived (Unarchive brings it back)."
	runtimes := []SessionRuntimeView{{Runtime: "claude-code", Label: "Claude Code"}, {Runtime: "opencode", Label: "OpenRouter"}}
	for _, c := range []struct {
		surface ChatSurface
		menu    string
		route   string
	}{
		{ChatSurfacePage, "chief-chat-menu-6", "/agents/42/sessions/6/continue"},
		{ChatSurfaceChiefPanel, "chief-panel-chat-menu-6", "/agents/42/sessions/6/continue?surface=chief-panel"},
	} {
		bar := ChiefChatBar{AgentID: 42, SessionID: 6, Runtimes: runtimes, NewChatModels: []string{"opus", "sonnet"}}
		doc := parseFragment(t, renderString(t, sessionsPanel(&bar, "chiefy", chiefSheetSessions(6), c.surface)))
		menu := byID(doc, c.menu)
		if menu == nil {
			t.Fatalf("%s: the open side chat has no ⋯ menu", c.surface)
		}
		got := inlineConfirmOf(t, menu)
		want := inlineConfirmShape{Sentence: words, Go: "Continue", Picked: true, Hidden: true, Forms: []string{c.route, c.route}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Continue's confirm is\n%+v\nwant\n%+v", c.surface, got, want)
		}
		if n := len(allAttr(doc, "hx-confirm")); n != 0 {
			t.Errorf("%s: the sessions list asks %d native confirms, want none", c.surface, n)
		}
	}
	content := `{"day_spent_usd":20,"daily_cap_usd":20,"resets_at":"2026-11-24T00:00:00Z"}`
	card := parseFragment(t, renderString(t, spendCapCard(content, &ChiefChatBar{AgentID: 7, SessionID: 9}, []string{"opus"})))
	got := inlineConfirmOf(t, card)
	want := inlineConfirmShape{Sentence: words, Go: "Continue", Picked: true, Hidden: true,
		Forms: []string{"/agents/7/sessions/9/continue?surface=chief-panel"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the budget card's Continue confirm is\n%+v\nwant\n%+v", got, want)
	}
	if n := len(allAttr(card, "hx-confirm")); n != 0 {
		t.Errorf("the budget card asks %d native confirms, want none", n)
	}
}

// TestTheSessionsScriptHoldsAnInlineConfirmsForm: the step is the sessions
// script's: it holds a form in a confirm on htmx:confirm (preventDefault,
// before anything else can return) and sends it only from the step's send
// button (issueRequest). A spelled guard on the script, paired with e2e's
// behaviour (chief-runtimes.spec.ts, chief-sessions-menu.spec.ts).
func TestTheSessionsScriptHoldsAnInlineConfirmsForm(t *testing.T) {
	js := renderString(t, chiefSessionsScript())
	i := strings.Index(js, "'htmx:confirm'")
	if i < 0 {
		t.Fatal("the sessions script has no htmx:confirm listener")
	}
	h := js[i:]
	held, bail := strings.Index(h, "ev.preventDefault();"), strings.Index(h, "if (!body || !panel || !d.issueRequest) return;")
	if held < 0 || bail < 0 || held > bail {
		t.Errorf("the htmx:confirm listener can return before it holds the form (%d, %d)", held, bail)
	}
	if !strings.Contains(js, "issue(true)") {
		t.Error("the step's send button never sends the held request")
	}
}

// TestAChiefConfirmPostsNothingWithoutItsScript: an inline confirm FAILS
// CLOSED where its script (chiefSessionsScript) is not on the page — the
// budget card drawn alone, in a transcript, is the case. Each form it asks for
// is inside an hx-disable body (htmx binds and sends nothing there) and is
// method="dialog" with no action (a native submit outside a <dialog> does
// nothing): so no tap sends it unconfirmed. Checked on the budget card alone,
// the primary's ⋯ (Fresh primary, Primary model) and the open side chat's ⋯
// (Continue). RED at 2ca0e244: the forms were live hx-post forms, so a tap on
// the budget card's Continue posted at once where the script was missing.
func TestAChiefConfirmPostsNothingWithoutItsScript(t *testing.T) {
	content := `{"day_spent_usd":20,"daily_cap_usd":20,"resets_at":"2026-11-24T00:00:00Z"}`
	runtimes := []SessionRuntimeView{{Runtime: "claude-code", Label: "Claude Code"}, {Runtime: "opencode", Label: "OpenRouter"}}
	primary := &ChiefChatBar{AgentID: 71, SessionID: 500, Primary: true, NewChatModels: []string{"opus"}, OpenRouter: true}
	side := ChiefChatBar{AgentID: 42, SessionID: 6, Runtimes: runtimes, NewChatModels: []string{"opus"}}
	for _, c := range []struct {
		name  string
		node  string
		forms int
	}{
		{"the budget card alone", renderString(t, spendCapCard(content, &ChiefChatBar{AgentID: 7, SessionID: 9}, []string{"opus"})), 1},
		{"the primary's menu", renderString(t, chiefChipMenu(primary, SessionView{ID: 500, IsDefault: true, Active: true}, ChiefChatKindPrimary, "Primary", ChatSurfacePage)), 4},
		{"the sessions list on a side chat", renderString(t, sessionsPanel(&side, "chiefy", chiefSheetSessions(6), ChatSurfacePage)), 5}, // its Continue (2), and the primary row's Fresh primary (1) and Primary model (2)
	} {
		doc := parseFragment(t, c.node)
		if strings.Contains(c.node, "<script") && c.name == "the budget card alone" {
			t.Fatalf("%s: drawn with a script, so it does not test the case", c.name)
		}
		n := 0
		for _, conf := range allAttr(doc, "data-chief-confirm") {
			for _, f := range allTag(conf, "form") {
				n++
				if attrOf(f, "method") != "dialog" || hasAttr(f, "action") {
					t.Errorf("%s: form %q is method=%q action=%v: a native submit could post it", c.name, attrOf(f, "hx-post"), attrOf(f, "method"), hasAttr(f, "action"))
				}
				disabled := false
				for p := f; p != nil && p != conf.Parent; p = p.Parent {
					if p.Type == html.ElementNode && hasAttr(p, "hx-disable") {
						disabled = true
					}
				}
				if !disabled {
					t.Errorf("%s: form %q is live to htmx without the script (no hx-disable around it)", c.name, attrOf(f, "hx-post"))
				}
			}
		}
		if n != c.forms {
			t.Errorf("%s: %d forms in inline confirms, want %d", c.name, n, c.forms)
		}
	}
}
