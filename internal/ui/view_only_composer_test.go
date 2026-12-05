package ui

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// voDoc parses a rendered page for the view-only composer tests.
func voDoc(t *testing.T, page string) *html.Node {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// voCount is how many elements under doc carry id.
func voCount(doc *html.Node, id string) int {
	return len(pinFind(doc, func(n *html.Node) bool { v, _ := pinAttr(n, "id"); return v == id }))
}

// voNoticeText is the HTML-unescaped text the server put in the A6 fixture's
// notice: distinct from every constant the composer names, so a composer that
// drew some other line could not pass for drawing this one.
const voNoticeText = "Fixture notice 7f3c: that message was not sent."

// TestAComposerThatCannotSendDrawsNoSendAndNoNotice (A5, A6): a composer that
// is Disabled with no chief mode (composerCannotSend) draws NO Send — neither
// the plain one nor the split group — and no send's outcome, even when the page
// was reached with one. Its box stays, disabled, and so does the note saying
// why. A composer that CAN send (an interactive host), or a disabled one that
// offers the chief mode (whose Send writes to the chief), draws Send and the
// notice as before: the controls this suppression must not reach.
func TestAComposerThatCannotSendDrawsNoSendAndNoNotice(t *testing.T) {
	type want struct{ send, notice bool }
	rendered := func(v MirrorViewView) string {
		v.Host, v.Session, v.Window, v.StepUp = "atlas", "main", "@1", stepUpFixture()
		v.Notice = voNoticeText
		return renderString(t, MirrorViewPage(v))
	}
	terminal := func(disabled string) string {
		c := &MirrorComposerView{SendPath: MirrorTerminalSendPath, Host: "atlas", Session: "main", Disabled: disabled, Notice: voNoticeText}
		return renderString(t, AgentTerminalPage(AgentTerminalView{Name: "main", WSPath: "/mirror/terminal/ws?host=atlas&session=main", Composer: c, StepUp: &StepUpView{}}))
	}
	cases := map[string]struct {
		page string
		want want
	}{
		"rendered, view-only host":         {rendered(MirrorViewView{Interactive: false}), want{false, false}},
		"rendered, view-only with a queue": {rendered(MirrorViewView{Interactive: false, Queue: &ComposerQueue{Src: SendQueuePath}}), want{false, false}},
		"rendered, a team viewer":          {rendered(MirrorViewView{Interactive: true, Owner: 9, TeamNote: "Watching only."}), want{false, false}},
		"rendered, opencode view-only":     {rendered(MirrorViewView{Interactive: true, ViewOnly: "opencode"}), want{false, false}},
		"terminal, view-only host":         {terminal(MirrorViewOnlyComposerNote), want{false, false}},
		// Controls: the same composer where something CAN be sent.
		"rendered, interactive host":         {rendered(MirrorViewView{Interactive: true}), want{true, true}},
		"rendered, view-only with the chief": {rendered(MirrorViewView{Interactive: false, Chief: true}), want{true, true}},
		"terminal, interactive host":         {terminal(""), want{true, true}},
	}
	for name, c := range cases {
		doc := voDoc(t, c.page)
		if got := voCount(doc, "mv-send") == 1; got != c.want.send {
			t.Errorf("%s: Send drawn = %v, want %v", name, got, c.want.send)
		}
		if !c.want.send && voCount(doc, "mv-send-group") != 0 {
			t.Errorf("%s: the split Send group is drawn on a composer that cannot send", name)
		}
		note := pinFind(doc, func(n *html.Node) bool { v, _ := pinAttr(n, "id"); return v == "mv-note" })
		if len(note) != 1 {
			t.Fatalf("%s: %d #mv-note, want 1 (the line stays, for the script)", name, len(note))
		}
		_, hidden := pinAttr(note[0], "hidden")
		shown := !hidden && strings.Contains(nodeText(note[0]), voNoticeText)
		if shown != c.want.notice {
			t.Errorf("%s: the notice shown = %v (hidden=%v, text %q), want %v", name, shown, hidden, nodeText(note[0]), c.want.notice)
		}
		if voCount(doc, "mv-input") != 1 {
			t.Errorf("%s: the message box is gone", name)
		}
		if !c.want.send && voCount(doc, "mv-readonly") != 1 {
			t.Errorf("%s: the note saying why is gone", name)
		}
	}
}

// TestComposerCannotSendIsOnePredicate: the predicate both suppressions read,
// pinned on its own across the cases that decide it.
func TestComposerCannotSendIsOnePredicate(t *testing.T) {
	for _, c := range []struct {
		v    ComposerView
		want bool
	}{
		{ComposerView{}, false},
		{ComposerView{Disabled: "x"}, true},
		{ComposerView{Disabled: "x", Chief: &ComposerChief{Agent: "Claude"}}, false},
		{ComposerView{Chief: &ComposerChief{Agent: "Claude"}}, false},
	} {
		if got := composerCannotSend(c.v); got != c.want {
			t.Errorf("composerCannotSend(Disabled=%q, chief=%v) = %v, want %v", c.v.Disabled, c.v.Chief != nil, got, c.want)
		}
	}
}

// TestAViewOnlyTerminalDrawsNoKeyBar (A5): a Terminal view whose far side takes
// no keys (ReadOnlyOnly) draws no quick-key bar at all — no ↑ ↓ ⏎, no ⋯, no
// menu — while the terminal still says its keys are off (data-keys-off, which
// the page's script reads). The same page with keys on draws the bar.
func TestAViewOnlyTerminalDrawsNoKeyBar(t *testing.T) {
	page := func(readOnly bool) *html.Node {
		v := termKeysPages()["mirror"]
		v.ReadOnlyOnly = readOnly
		return voDoc(t, renderString(t, AgentTerminalPage(v)))
	}
	off, on := page(true), page(false)
	for _, id := range []string{"term-keys", "term-keys-more", quickKeysMenuID} {
		if n := voCount(off, id); n != 0 {
			t.Errorf("view-only: #%s drawn %d times, want none", id, n)
		}
		if n := voCount(on, id); n != 1 {
			t.Errorf("control, keys on: #%s drawn %d times, want 1", id, n)
		}
	}
	if keys := pinFind(off, pinHas("data-key")); len(keys) != 0 {
		t.Errorf("view-only: %d quick keys drawn, want none", len(keys))
	}
	term := pinFind(off, func(n *html.Node) bool { v, _ := pinAttr(n, "id"); return v == "term" })
	if len(term) != 1 {
		t.Fatal("no #term")
	}
	if _, ok := pinAttr(term[0], "data-keys-off"); !ok {
		t.Error("view-only: #term lost data-keys-off")
	}
}

// TestTheViewOnlyNoteNamesNoComputerAndItsInfoDoes (A7): the view-only
// composer's note is the one fixed sentence on BOTH views — it does not spell
// the computer's name — and the ⓘ beside it does, for an admin and for anyone
// else. The header's "On <computer>" pill is untouched (it keeps the name).
func TestTheViewOnlyNoteNamesNoComputerAndItsInfoDoes(t *testing.T) {
	const host = "atlas-fixture-7"
	for _, admin := range []bool{true, false} {
		mv := MirrorViewView{Host: host, Session: "main", Window: "@1", Interactive: false}
		mv.Nav.Feat.Setup = admin
		tv := AgentTerminalView{Name: "main", WSPath: "/mirror/terminal/ws?host=x&session=main", StepUp: &StepUpView{},
			Composer: &MirrorComposerView{SendPath: MirrorTerminalSendPath, Host: host, Session: "main",
				Disabled: MirrorViewOnlyComposerNote, DisabledSetting: "-interactive"}}
		tv.Nav.Feat.Setup = admin
		for name, page := range map[string]string{
			"rendered": renderString(t, MirrorViewPage(mv)),
			"terminal": renderString(t, AgentTerminalPage(tv)),
		} {
			doc := voDoc(t, page)
			note := pinFind(doc, func(n *html.Node) bool { v, _ := pinAttr(n, "id"); return v == "mv-readonly" })
			if len(note) != 1 {
				t.Fatalf("%s admin=%v: %d notes", name, admin, len(note))
			}
			if got := nodeText(note[0]); got != "View only. You can't type here." {
				t.Errorf("%s admin=%v: the note reads %q", name, admin, got)
			}
			sheet := pinFind(doc, func(n *html.Node) bool { v, _ := pinAttr(n, "id"); return v == "mv-readonly-info" })
			if len(sheet) != 1 {
				t.Fatalf("%s admin=%v: %d ⓘ sheets", name, admin, len(sheet))
			}
			if got := nodeText(sheet[0]); !strings.Contains(got, "Typing from muster is turned off on "+host+".") {
				t.Errorf("%s admin=%v: the ⓘ does not name the computer: %q", name, admin, got)
			}
		}
		// The header still names it: the pill is the computer's own name.
		if !strings.Contains(renderString(t, MirrorViewPage(mv)), MirrorBadgeText(host)) {
			t.Errorf("admin=%v: the header's pill lost the computer's name", admin)
		}
	}
}
