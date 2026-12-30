package api

import (
	"html"
	"net/http"
	"strings"

	g "maragu.dev/gomponents"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/openaiprice"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S PAGE IS FOUR TABS: Overview · Content · Activity · Chat, in the
// full content width (every nav page's default column), with the app's one tabs pattern (ui.Tabs:
// arrow keys, a remembered choice, a sideways swipe as on the Asks page).
//
//   - Overview: the head card (who, status, what it does, a preview of its
//     instructions that opens the editor, what it uses), Needs you, How it
//     runs, its page, what waits, its instances and Delete.
//   - Content: what it plans to post and what it posted (content_sets_ui.go)
//     — drawn only for an officer that posts (officerContentShown).
//   - Activity: its feed, each row a card (officer_activity.go).
//   - Chat: the standard chat log, live (officer_chat_tab.go).
//
// 🔴 THE URL PICKS THE TAB, THEN THE REMEMBERED CHOICE (officerTabOf): a deep
// link (?tab=chat), a feed link (?activity_kind=, ?activity_before=), the
// notice a form's redirect lands with (chat-sent: Chat; content-entry-vetoed:
// Content; every other: Overview), and a refusal drawn in answer to a POST
// (by the path it was posted to) each draw their tab selected and PINNED —
// the stored choice does not override them. Only a bare page load restores
// the stored choice. A tab change keeps the URL in step (?tab=), so a reload
// stays on it.
// ---------------------------------------------------------------------------

// The tabs, as ?tab= names them.
const (
	officerTabOverview = "overview"
	officerTabContent  = "content"
	officerTabActivity = "activity"
	officerTabChat     = "chat"
	officerTabParam    = "tab"
	// officerTabsID is the tablist's id; officerTabsKey what the choice is
	// stored under (one choice for every officer's page).
	officerTabsID  = "officer-tabs"
	officerTabsKey = "officer-page"
)

// officerTabs are the tabs in order, with their labels.
var officerTabs = []struct{ id, label string }{
	{officerTabOverview, "Overview"},
	{officerTabContent, "Content"},
	{officerTabActivity, "Activity"},
	{officerTabChat, "Chat"},
}

// officerNoticeTabs is the tab a notice code lands on, where it is not the
// Overview (every other notice of the page is: officerPageNotice).
var officerNoticeTabs = map[string]string{
	"content-set-suspended":      officerTabContent,
	"content-entry-vetoed":       officerTabContent,
	"content-template-suspended": officerTabContent,
	"content-template-resumed":   officerTabContent,
	"chat-sent":                  officerTabChat,
	"card-approved":              officerTabChat,
	"card-rejected":              officerTabChat,
	"card-dismissed":             officerTabChat,
}

// validOfficerTab reports whether t names a tab.
func validOfficerTab(t string) bool {
	for _, x := range officerTabs {
		if x.id == t {
			return true
		}
	}
	return false
}

// officerTabOf is THE rule for which tab r draws selected, and whether the
// request named it (pinned) rather than leaving it to the stored choice.
func officerTabOf(r *http.Request) (tab string, pinned bool) {
	q := r.URL.Query()
	if t := q.Get(officerTabParam); validOfficerTab(t) {
		return t, true
	}
	if q.Get("activity_kind") != "" || q.Get("activity_before") != "" {
		return officerTabActivity, true
	}
	if q.Get(officerPostedBeforeParam) != "" {
		return officerTabContent, true
	}
	if n := q.Get("notice"); n != "" {
		if t, ok := officerNoticeTabs[n]; ok {
			return t, true
		}
		if _, ok := officerPageNotice(n); ok {
			return officerTabOverview, true
		}
	}
	if r.Method == http.MethodPost {
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, officersPagePath+"/") && strings.Contains(p, "/chat"):
			return officerTabChat, true
		case strings.HasSuffix(p, "/veto"), strings.HasSuffix(p, "/suspend"):
			return officerTabContent, true
		}
		return officerTabOverview, true
	}
	return officerTabOverview, false
}

// officerTabMark is a mark drawn after a tab's label (the Chat tab's unread
// dot).
type officerTabMark struct {
	tab  string
	node g.Node
}

// officerTabsHTML is the page's tablist and panels: panels maps a tab's id
// to its HTML; a tab it has no entry for is not drawn.
func officerTabsHTML(r *http.Request, panels map[string]string, marks ...officerTabMark) string {
	sel, pinned := officerTabOf(r)
	tabs := make([]ui.Tab, 0, len(officerTabs))
	for _, t := range officerTabs {
		// A tab with no panel is not drawn (an officer that does not post has
		// no Content tab); one the URL picked then falls back to the first.
		if _, ok := panels[t.id]; !ok {
			continue
		}
		tab := ui.Tab{ID: t.id, Label: t.label,
			Panel: g.Raw(`<div class="` + ui.OfficerPanelClass + `" data-officer-panel="` + t.id + `">` + panels[t.id] + `</div>`)}
		for _, m := range marks {
			if m.tab == t.id {
				tab.Count = m.node
			}
		}
		tabs = append(tabs, tab)
	}
	set := ui.TabsChosen(officerTabsID, officerTabsKey, "This officer", sel, pinned, tabs...)
	var b strings.Builder
	b.WriteString(`<div class="flex min-w-0 flex-col" data-officer-tabs><div class="` + ui.OfficerTabsBarClass + `">`)
	_ = set.List.Render(&b)
	// The panels in document flow (ui.TabsInFlowAttr): the page scrolls them.
	b.WriteString(`</div><div class="flex min-w-0 flex-col" ` + ui.TabSwipeAttr + `="` + officerTabsID + `" ` + ui.TabsInFlowAttr + `>`)
	_ = set.Panels.Render(&b)
	b.WriteString(`</div></div>`)
	_ = ui.TabsScript().Render(&b)
	b.WriteString(ui.TabSwipeScriptHTML())
	b.WriteString(`<div id="` + ui.OfficerSheetMountID + `"></div>` + officerTabsScript)
	return b.String()
}

// officerTabsScript keeps the URL on the tab shown (?tab=, replaced, never
// pushed: a reload or a shared link opens the same tab) and closes a loaded
// detail (ui.OfficerModalHTML) on Escape.
const officerTabsScript = `<script>
(function () {
  var list = document.getElementById('` + officerTabsID + `');
  if (!list) return;
  function sync() {
    var t = list.querySelector('[role="tab"][aria-selected="true"]');
    if (!t) return;
    try {
      var u = new URL(window.location.href);
      u.searchParams.set('` + officerTabParam + `', t.getAttribute('data-tab'));
      if (u.href !== window.location.href) history.replaceState(history.state, '', u.href);
    } catch (e) {}
  }
  list.addEventListener('click', function () { setTimeout(sync, 0); });
  list.addEventListener('keydown', function () { setTimeout(sync, 0); });
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape') return;
    var m = document.getElementById('` + ui.OfficerSheetMountID + `');
    if (m && m.firstChild) m.innerHTML = '';
  });
})();
</script>`

// officerUsesHTML is the head card's "what it uses" list: where it runs, its
// harness and its model, in plain words (the ids are behind the head's ⓘ).
// 🔴 THE HARNESS IS CLAUDE CODE: every officer instance is a Claude Code
// session (a pod's, or a host's window); nothing in an officer's record names
// another, so nothing else is said.
func officerUsesHTML(sc officerScope, v declaredOfficerView) string {
	esc := html.EscapeString
	where := capFirst(plainWhere(v))
	if sc.Team {
		where = sc.Name + "'s · " + plainWhere(v)
	}
	row := func(label, attr, value string) string {
		return `<dt class="text-fg2">` + label + `</dt><dd class="min-w-0 break-words text-fg" ` + attr + `>` + esc(value) + `</dd>`
	}
	return `<dl class="` + ui.OfficerUsesClass + `" data-officer-uses>` +
		row("Runs", "data-officer-where", where) +
		row("Uses", "data-officer-harness", "Claude Code") +
		row("Model", "data-officer-model", officerModelRowWords(v)) + `</dl>`
}

// officerModelRowWords is the head's Model line: its model in words and, when
// the one chosen on its page differs from what this server's settings
// declare, both — so an edit of the server's settings is never silently
// overridden on the page that shows it.
func officerModelRowWords(v declaredOfficerView) string {
	w := officerModelWords(v)
	if v.ManagedBy == officers.ManagedByEnv && v.ModelChosen && v.DeclaredModel != v.Model {
		w += " (you chose it here; this server's settings say " + lowerFirst(modelWords(v.DeclaredModel)) + ")"
	}
	return w
}

// officerModelWords is an officer's model in a person's words: the account's
// default, an alias by its name ("Opus"), a full Claude model id by its
// family ("Opus, a fixed version": the id is behind the ⓘ), any other as "A
// custom model" (its id behind the ⓘ too), and a host officer's machine
// default.
func officerModelWords(v declaredOfficerView) string {
	if officerOnHost(v) {
		return "That machine's own default"
	}
	return modelWords(v.Model)
}

// modelWords is a model's name as the page says it (officerModelWords).
func modelWords(m string) string {
	m = strings.TrimSpace(m)
	long := strings.HasSuffix(m, "[1m]")
	base := strings.ToLower(strings.TrimSuffix(m, "[1m]"))
	words := ""
	if p, ok := openaiprice.Lookup(m); ok {
		return ui.CodexModelLabel(p)
	}
	switch {
	case base == "":
		return "Your account's default"
	case base == "opus", base == "sonnet", base == "haiku":
		words = capFirst(base)
	case strings.HasPrefix(base, "claude-"):
		for _, fam := range []string{"opus", "sonnet", "haiku"} {
			if strings.Contains(base, fam) {
				words = capFirst(fam) + ", a fixed version"
			}
		}
		if words == "" {
			words = "A fixed Claude model"
		}
	default:
		// A model muster does not name: its id is behind the head's ⓘ
		// (officerModelSheetCode), never in the top layer.
		words = "A custom model"
	}
	if long {
		words += ", with the long context"
	}
	return words
}

// officerModelSheetCode is the head ⓘ's model line ("" for the default).
func officerModelSheetCode(v declaredOfficerView) string {
	if v.Model == "" || officerOnHost(v) {
		return ""
	}
	return " · model " + v.Model
}

// officerModelPickerHTML is the edit form's model picker: the models muster
// offers an officer (officerModelChoices), in words, the stored one chosen.
// It applies at the officer's next start, and the form says so; a machine of
// yours runs its own default (the save takes no model for a host officer).
func officerModelPickerHTML(f formValues, errs fieldErrs) string {
	esc := html.EscapeString
	stored := ""
	if f.Kept != nil {
		stored = f.Kept.Model
	}
	var b strings.Builder
	described := ` aria-describedby="officer-model-note"`
	if _, bad := errs["model"]; bad {
		described = describedBy(errs, "model")
	}
	b.WriteString(`<input type="hidden" name="` + editModelShownField + `" value="1">` +
		`<label for="officer-model" class="text-sm font-medium text-fg">Model</label>` +
		`<p class="text-xs text-fg2" id="officer-model-note">It switches to the model you choose the next time it starts. On one of your machines it uses that machine's own default.</p>` +
		`<select id="officer-model" name="model" class="` + adminInput + `"` + described + ` data-model-picker>`)
	for _, m := range officerModelChoices(stored, keptOnCodex(f)) {
		sel := ""
		if m == f.Model || keptOnCodex(f) && f.Model == "" && m == openaiprice.DefaultModel {
			sel = " selected"
		}
		b.WriteString(`<option value="` + esc(m) + `"` + sel + `>` + esc(modelWords(m)) + `</option>`)
	}
	b.WriteString(`</select>` + fieldErrNode(errs, "model"))
	return b.String()
}
