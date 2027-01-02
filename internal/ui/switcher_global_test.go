package ui

import (
	"sort"
	"strings"
	"testing"

	g "maragu.dev/gomponents"
)

// globalBarFixture is a Switcher with no page session (the global bar's) over
// switcherFixture's entries, ag-one opened last.
func globalBarFixture() *Switcher {
	list, mirrors := switcherFixture()
	return NewSwitcher(list, mirrors, []RecentRef{{AgentID: 1}, {Mirror: MirrorRef{Host: "tower", Session: "w", Window: "@2"}}}, SwitcherCurrent{})
}

// globalBarDocuments is every nav document that is NOT a session page, each
// rendered with feat: the documents that draw the global bar.
var globalBarDocuments = map[string]func(Features) g.Node{
	"PageWith":    func(f Features) g.Node { return PageWith("tasks", f, ShellData{}) },
	"ComposePage": func(f Features) g.Node { return ComposePage(f, "") },
	"NavDocument": func(f Features) g.Node {
		return NavDocument(NavDocumentView{Title: "Asks", Entry: NavAttention, Feat: f, Main: `<p id="last-line">end</p>`})
	},
	// The same document as a phone app screen (the ask page): another body.
	"NavDocument/app": func(f Features) g.Node {
		return NavDocument(NavDocumentView{Title: "Question", Entry: NavAttention, Feat: f, Main: `<p>q</p>`,
			App: &NavApp{Back: "/asks", BackLabel: "Back to Asks", Heading: "Question"}})
	},
	"TaskDetailPage":   func(f Features) g.Node { return TaskDetailPage(sampleTaskDetailView(), f) },
	"TaskNotFoundPage": func(f Features) g.Node { return TaskNotFoundPage("7", f) },
	"AppPage":          func(f Features) g.Node { return AppPage(sampleAppPageView(NavChrome{Feat: f})) },
}

// sessionDocuments is every SESSION page: each draws its own bar below its
// input, and never the global one.
var sessionDocuments = map[string]func(Features) g.Node{
	"AgentDetailPage": func(f Features) g.Node {
		return AgentDetailPage(AgentDetailView{ID: 7, Name: "keen-wren", DisplayName: "keen-wren", Status: "running", Kind: "claude-code",
			Switcher: globalBarFixture()}, f)
	},
	"MirrorViewPage": func(f Features) g.Node {
		return MirrorViewPage(MirrorViewView{Host: "laptop", Session: "work", Interactive: true, Nav: NavChrome{Feat: f}, Switcher: globalBarFixture()})
	},
	"AgentTerminalPage": func(f Features) g.Node {
		return AgentTerminalPage(AgentTerminalView{Name: "keen-wren", RenderedHref: "/agents/keen-wren", Nav: NavChrome{Feat: f}, Switcher: globalBarFixture()})
	},
}

// TestEveryNavDocumentIsAGlobalBarPageOrASessionPage: the two tables above
// name exactly the side-nav ledger's documents (navLedgerNav), so a nav
// document added without deciding which bar it draws fails here.
func TestEveryNavDocumentIsAGlobalBarPageOrASessionPage(t *testing.T) {
	var got []string
	for k := range globalBarDocuments {
		got = append(got, strings.SplitN(k, "/", 2)[0])
	}
	for k := range sessionDocuments {
		got = append(got, k)
	}
	// The sidebar's own document is a layer over a page's view: no bar.
	got = append(got, "NavFramePage")
	if doc := documentSource(t, NavFramePage(Features{Connectors: true, Switcher: globalBarFixture()}, NavPages)); strings.Contains(doc, `id="`+GlobalSwitcherID+`"`) {
		t.Error("the sidebar's own document draws the global bar")
	}
	sort.Strings(got)
	got = dedupe(got)
	want := append([]string(nil), navLedgerNav...)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("the bar tables name %v; the nav ledger names %v", got, want)
	}
}

func dedupe(s []string) []string {
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// TestEveryGlobalBarPageReservesItsRoom: given the global bar (Features.
// Switcher), every non-session nav document draws exactly one switcher bar —
// in the fixed container at the window's foot, linking the viewer's sessions —
// and exactly one element reserving its room (data-switcher-room="fixed" with
// the pinned room's padding); without it, none of either.
func TestEveryGlobalBarPageReservesItsRoom(t *testing.T) {
	for name, doc := range globalBarDocuments {
		t.Run(name, func(t *testing.T) {
			on := documentSource(t, doc(Features{Connectors: true, Switcher: globalBarFixture()}))
			if n := strings.Count(on, `id="`+SwitcherID+`"`); n != 1 {
				t.Errorf("%d switcher bars, want 1", n)
			}
			if n := strings.Count(on, `id="`+GlobalSwitcherID+`"`); n != 1 {
				t.Errorf("%d global bar containers, want 1", n)
			}
			cont := on[strings.Index(on, `id="`+GlobalSwitcherID+`"`):]
			if !strings.HasPrefix(cont, `id="global-switcher" class="fixed inset-x-0 bottom-0 z-20`) {
				t.Errorf("the container is not fixed to the window's foot: %.120s", cont)
			}
			// The bar is the container's child, and links the viewer's sessions.
			if !strings.HasPrefix(cont[strings.Index(cont, ">")+1:], `<nav id="`+SwitcherID+`"`) {
				t.Errorf("the bar is not the container's child: %.200s", cont)
			}
			if !strings.Contains(cont, `href="/agents/ag-one"`) {
				t.Error("the bar links no session")
			}
			if n := strings.Count(on, `data-switcher-room="fixed"`); n != 1 {
				t.Errorf("%d room marks, want 1", n)
			}
			room := on[:strings.Index(on, `data-switcher-room="fixed"`)]
			room = room[strings.LastIndex(room, "<"):]
			if !strings.Contains(room, "pb-[calc(2.8125rem+env(safe-area-inset-bottom))]") {
				t.Errorf("the room mark's element reserves no room: %s", room)
			}
			// No page session: no ⋯ and no pin.
			if strings.Contains(on, `id="`+switcherMoreBtnID+`"`) {
				t.Error("the global bar draws a ⋯")
			}

			off := documentSource(t, doc(Features{Connectors: true}))
			for _, s := range []string{`id="` + SwitcherID + `"`, `id="` + GlobalSwitcherID + `"`, `data-switcher-room="fixed"`} {
				if strings.Contains(off, s) {
					t.Errorf("without Features.Switcher the page still draws %s", s)
				}
			}
		})
	}
}

// TestTheGlobalBarSitsBesideTheRail: from lg up the rail is on screen, so the
// bar starts at its edge — except on an app tab, whose sidebar is an overlay
// at every width.
func TestTheGlobalBarSitsBesideTheRail(t *testing.T) {
	f := Features{Switcher: globalBarFixture()}
	for name, want := range map[string]bool{"NavDocument": true, "PageWith": true, "AppPage": false} {
		src := documentSource(t, globalBarDocuments[name](f))
		cont := src[strings.Index(src, `id="`+GlobalSwitcherID+`"`):]
		cont = cont[:strings.Index(cont, ">")]
		if got := strings.Contains(cont, "lg:left-72"); got != want {
			t.Errorf("%s: lg:left-72 = %v, want %v (%s)", name, got, want, cont)
		}
	}
}

// TestSessionPagesDrawTheirBarOnceAndNeverTheGlobalOne: a session page draws
// exactly its own bar — even when its Features carry the global one — so the
// bar is never drawn twice there.
func TestSessionPagesDrawTheirBarOnceAndNeverTheGlobalOne(t *testing.T) {
	for name, doc := range sessionDocuments {
		t.Run(name, func(t *testing.T) {
			src := documentSource(t, doc(Features{Connectors: true, Switcher: globalBarFixture()}))
			if n := strings.Count(src, `id="`+SwitcherID+`"`); n != 1 {
				t.Errorf("%d switcher bars, want 1", n)
			}
			if strings.Contains(src, `id="`+GlobalSwitcherID+`"`) || strings.Contains(src, `data-switcher-room="fixed"`) {
				t.Error("a session page draws the global bar")
			}
		})
	}
}

// TestTheShellsFABsStandOnTheGlobalBar: with the global bar, the New task FAB
// and the 💬 (and its panel) are lifted by the bar's 2.8125rem; without it they
// stay where they were.
func TestTheShellsFABsStandOnTheGlobalBar(t *testing.T) {
	for _, tc := range []struct {
		sw        *Switcher
		fab, pane string
	}{
		{nil, "bottom-[calc(1.5rem+env(safe-area-inset-bottom))]", "bottom-[calc(6rem+env(safe-area-inset-bottom))]"},
		{globalBarFixture(), "bottom-[calc(4.3125rem+env(safe-area-inset-bottom))]", "bottom-[calc(8.8125rem+env(safe-area-inset-bottom))]"},
	} {
		src := documentSource(t, PageWith("tasks", Features{Switcher: tc.sw}, ShellData{}))
		for _, id := range []string{"fab-tasks", "notif-fab"} {
			el := src[strings.Index(src, `id="`+id+`"`):]
			el = el[:strings.Index(el, ">")]
			if !strings.Contains(el, " "+tc.fab+" ") {
				t.Errorf("bar=%v: #%s is not at %s: %s", tc.sw != nil, id, tc.fab, el)
			}
		}
		el := src[strings.Index(src, `id="notif-panel"`):]
		el = el[:strings.Index(el, ">")]
		if !strings.Contains(el, " "+tc.pane+" ") {
			t.Errorf("bar=%v: #notif-panel is not at %s: %s", tc.sw != nil, tc.pane, el)
		}
	}
}

// TestTheSidebarsFirstRowsMarkThePageAndKeepTheLoadWhenIncomplete: a list
// drawn with the page (Features.NavFirst) marks the row of the page's own URL
// (CurrentURL, as the partial's HX-Current-URL does), and drops its load
// only when every read behind it answered (Complete) — an incomplete one keeps
// the load, so the partial fills the gap.
func TestTheSidebarsFirstRowsMarkThePageAndKeepTheLoadWhenIncomplete(t *testing.T) {
	list, mirrors := switcherFixture()
	for _, tc := range []struct {
		url      string
		complete bool
		current  bool
		loadsNow bool
	}{
		{"/officers", true, false, false},
		{"/agents/ag-three", true, true, false},
		{"/officers", false, false, true},
	} {
		f := Features{Switcher: globalBarFixture(), NavFirst: &NavFirstPaint{List: list, Mirrors: mirrors, CurrentURL: tc.url, Complete: tc.complete}}
		src := documentSource(t, NavDocument(NavDocumentView{Title: "Officers", Entry: NavOfficers, Feat: f, Main: "<p>x</p>"}))
		slot := src[strings.Index(src, `id="`+NavAgentsListID+`"`):]
		tag := slot[:strings.Index(slot, ">")]
		if loads := strings.Contains(tag, `hx-trigger="load[`); loads != tc.loadsNow {
			t.Errorf("%s complete=%v: loads on load = %v, want %v", tc.url, tc.complete, loads, tc.loadsNow)
		}
		if !strings.Contains(slot, `href="/agents/ag-one"`) {
			t.Errorf("%s: the rows are not drawn with the page", tc.url)
		}
		row := slot[strings.Index(slot, `href="/agents/ag-three"`):]
		row = row[:strings.Index(row, ">")]
		if cur := strings.Contains(row, `aria-current="true"`); cur != tc.current {
			t.Errorf("%s: ag-three's row current = %v, want %v (%s)", tc.url, cur, tc.current, row)
		}
	}
}
