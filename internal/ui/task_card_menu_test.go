package ui

import (
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/ZacxDev/muster/internal/notes"
)

// insidePopover is whether n sits inside an element carrying popover.
func insidePopover(n *html.Node) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if _, ok := pinAttr(p, "popover"); ok && p.Type == html.ElementNode {
			return true
		}
	}
	return false
}

// TestATaskCardsEditAndDeleteAreInItsMenu (A19): a task card's action row
// holds the status select and ONE ⋯ button; Edit and Delete exist only inside
// the popover that ⋯ opens (its popovertarget and aria-controls name it, and it
// is a role=menu). Delete stays two steps — a summary, then a Confirm that
// fires hx-delete — and stays LAST. On an in-progress task the menu's Edit is
// disabled and carries no edit trigger.
func TestATaskCardsEditAndDeleteAreInItsMenu(t *testing.T) {
	for _, c := range []struct {
		status   string
		editable bool
	}{{notes.StatusOpen, true}, {notes.StatusInProgress, false}, {notes.StatusComplete, true}} {
		doc := voDoc(t, renderTagCard(t, notes.Note{ID: 41, Body: "b", Status: c.status}))
		rows := pinFind(doc, pinHas("data-task-actions"))
		if len(rows) != 1 {
			t.Fatalf("%s: %d action rows", c.status, len(rows))
		}
		triggers := pinFind(rows[0], pinHas("data-task-menu-open"))
		if len(triggers) != 1 {
			t.Fatalf("%s: %d ⋯ triggers in the row, want 1", c.status, len(triggers))
		}
		target, _ := pinAttr(triggers[0], "popovertarget")
		controls, _ := pinAttr(triggers[0], "aria-controls")
		if target != "card-menu-41" || controls != target {
			t.Errorf("%s: the ⋯ opens %q (aria-controls %q), want card-menu-41", c.status, target, controls)
		}
		menus := pinFind(doc, func(n *html.Node) bool { v, _ := pinAttr(n, "id"); return v == target })
		if len(menus) != 1 {
			t.Fatalf("%s: %d menus #%s", c.status, len(menus), target)
		}
		menu := menus[0]
		if v, _ := pinAttr(menu, "popover"); v != "auto" {
			t.Errorf("%s: the menu is popover=%q, want auto (Escape and a tap outside close it)", c.status, v)
		}
		if v, _ := pinAttr(menu, "role"); v != "menu" {
			t.Errorf("%s: the menu's role is %q", c.status, v)
		}
		// Nothing that edits or deletes is outside the menu.
		for _, attr := range []string{"data-edit-trigger", "data-delete-trigger", "data-delete-confirm", "data-delete-control"} {
			for _, n := range pinFind(doc, pinHas(attr)) {
				if !insidePopover(n) {
					t.Errorf("%s: [%s] is in the card's row, not its menu", c.status, attr)
				}
			}
		}
		edits := pinFind(menu, pinHas("data-edit-trigger"))
		if c.editable != (len(edits) == 1) {
			t.Errorf("%s: %d edit triggers in the menu, editable=%v", c.status, len(edits), c.editable)
		}
		if c.editable {
			if v, _ := pinAttr(edits[0], "hx-get"); v != "/ui/tasks/41/edit" {
				t.Errorf("%s: Edit loads %q", c.status, v)
			}
		} else {
			dis := pinFind(menu, func(n *html.Node) bool {
				v, _ := pinAttr(n, "aria-label")
				return v == "Edit disabled while in progress"
			})
			if len(dis) != 1 {
				t.Fatalf("%s: no disabled Edit in the menu", c.status)
			}
			if _, ok := pinAttr(dis[0], "disabled"); !ok {
				t.Errorf("%s: the in-progress Edit is not disabled", c.status)
			}
		}
		// Delete: a <details> whose summary reveals the confirm, which deletes.
		ctl := pinFind(menu, pinHas("data-delete-control"))
		if len(ctl) != 1 || ctl[0].Data != "details" {
			t.Fatalf("%s: Delete is not a two-step <details> in the menu", c.status)
		}
		confirm := pinFind(ctl[0], pinHas("data-delete-confirm"))
		if len(confirm) != 1 {
			t.Fatalf("%s: no Confirm delete", c.status)
		}
		if v, _ := pinAttr(confirm[0], "hx-delete"); v != "/tasks/41" {
			t.Errorf("%s: Confirm deletes %q", c.status, v)
		}
		if _, ok := pinAttr(confirm[0], "hx-confirm"); ok {
			t.Errorf("%s: hx-confirm came back (native confirm is suppressed in a standalone PWA)", c.status)
		}
		// Delete is the menu's last control.
		var last *html.Node
		for _, n := range pinFind(menu, func(n *html.Node) bool {
			return n.Type == html.ElementNode && (n.Data == "button" || n.Data == "summary")
		}) {
			last = n
		}
		if last != confirm[0] {
			t.Errorf("%s: Delete's Confirm is not the menu's last control", c.status)
		}
	}
}

// TestATasksAttachIsOneControlThatUploadsOnChoose (A20): the task page's
// attach is ONE styled control — a <label> for a visually hidden file input —
// whose form is sent when files are chosen (hx-trigger=change). No second
// submit button, no bare native input on screen; the cap in words beside it.
func TestATasksAttachIsOneControlThatUploadsOnChoose(t *testing.T) {
	doc := voDoc(t, renderString(t, taskAttachForm(5)))
	forms := pinFind(doc, pinHas("data-task-attach"))
	if len(forms) != 1 || forms[0].Data != "form" {
		t.Fatalf("%d attach forms", len(forms))
	}
	f := forms[0]
	for k, want := range map[string]string{"hx-post": "/tasks/5/attachments", "hx-trigger": "change", "hx-encoding": "multipart/form-data", "hx-request": `{"timeout":180000}`} {
		if v, _ := pinAttr(f, k); v != want {
			t.Errorf("the form's %s is %q, want %q", k, v, want)
		}
	}
	if subs := pinFind(f, func(n *html.Node) bool { v, _ := pinAttr(n, "type"); return n.Data == "button" || v == "submit" }); len(subs) != 0 {
		t.Errorf("%d buttons in the form, want none: choosing the file is the upload", len(subs))
	}
	inputs := pinFind(f, func(n *html.Node) bool { v, _ := pinAttr(n, "type"); return n.Data == "input" && v == "file" })
	if len(inputs) != 1 {
		t.Fatalf("%d file inputs", len(inputs))
	}
	in := inputs[0]
	if cls, _ := pinAttr(in, "class"); !strings.Contains(" "+cls+" ", " sr-only ") {
		t.Errorf("the native file input is drawn (class %q), want it visually hidden", cls)
	}
	if v, _ := pinAttr(in, "name"); v != "file" {
		t.Errorf("the input's name is %q, want file (the route reads it)", v)
	}
	if _, ok := pinAttr(in, "multiple"); !ok {
		t.Error("the input lost multiple")
	}
	id, _ := pinAttr(in, "id")
	labels := pinFind(f, pinHas("data-task-attach-button"))
	if len(labels) != 1 || labels[0].Data != "label" {
		t.Fatalf("the control is not one <label>: %d", len(labels))
	}
	if v, _ := pinAttr(labels[0], "for"); v != id || id == "" {
		t.Errorf("the control labels %q, the input is %q", v, id)
	}
	if !strings.Contains(nodeText(labels[0]), TaskAttachLabel) || !strings.Contains(nodeText(f), TaskAttachCap) {
		t.Errorf("the words: %q", nodeText(f))
	}
	if cls, _ := pinAttr(labels[0], "class"); !strings.Contains(cls, "min-h-[44px]") {
		t.Errorf("the control is not a 44px target: %q", cls)
	}
}

// TestTheEmptyAgentsTabOffersStartAnAgent (A21): the sidebar's Agents tab with
// nothing in it says so and offers ONE link on — to the onboarding page — and
// a tab with an entry draws neither.
func TestTheEmptyAgentsTabOffersStartAnAgent(t *testing.T) {
	empty := voDoc(t, renderString(t, NavAgentsList(nil, nil, "", fixedNow)))
	boxes := pinFind(empty, pinHas("data-nav-agents-empty"))
	if len(boxes) != 1 || !strings.Contains(nodeText(boxes[0]), NavAgentsEmptyText) {
		t.Fatalf("no empty state: %d", len(boxes))
	}
	links := pinFind(boxes[0], pinHas("data-nav-agents-start"))
	if len(links) != 1 || links[0].Data != "a" {
		t.Fatalf("%d Start-an-agent links in the empty state, want one <a>", len(links))
	}
	if v, _ := pinAttr(links[0], "href"); v != HomeFallbackPath {
		t.Errorf("Start an agent goes to %q, want the onboarding page %q", v, HomeFallbackPath)
	}
	if got := nodeText(links[0]); got != "Start an agent" {
		t.Errorf("the link reads %q", got)
	}
	full := renderString(t, NavAgentsList([]AgentCardView{{ID: 1, Name: "keen-wren", Status: "running"}}, nil, "", fixedNow))
	if strings.Contains(full, "data-nav-agents-start") || strings.Contains(full, "data-nav-agents-empty") {
		t.Error("a tab with an agent still draws the empty state")
	}
}
