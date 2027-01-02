package api

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE OFFICER PAGE'S TABS AND ITS MERGED HEAD CARD (officer_page_tabs.go),
// through the real server and store.

// tabsCharter has six lines, none a constant the code writes: the preview
// shows the first four, the editor all six.
const tabsCharter = "Line one: read the queue.\nLine two: label each item.\nLine three: draft a reply.\nLine four: wait for approval.\nLine five: post it.\nLine six: say what it did."

// tabsRig is two builtin env officers of user 1 on type "tabs": tabs:alpha on
// a fixed Claude model, tabs:beta on the account's default.
func tabsRig(t *testing.T) *declRig {
	t.Helper()
	r := newPageRig(t, declRigOpts{pods: true, env: `[{"id":"tabs:alpha","backend":"builtin","model":"claude-opus-4-5-20251101"},{"id":"tabs:beta","backend":"builtin"}]`})
	sys := authz.System(context.Background())
	if err := r.store.PutType(sys, 1, builtin.Type{Key: "tabs", Name: "Tabs", Charter: tabsCharter}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"tabs:alpha", "tabs:beta"} {
		if err := r.store.PutDef(sys, 1, builtin.Def{Officer: id, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// headCard is the page's head card (it ends where the Budget card starts).
func headCard(t *testing.T, page string) string {
	t.Helper()
	head := section(page, "officer-head", `id="officer-budget"`)
	if head == "" {
		t.Fatalf("the page has no head card:\n%.2000s", page)
	}
	return head
}

// TestTheHeadCardMergesTheInstructionsPreviewAndWhatItUses (a): ONE card holds
// the name, status, the instructions' PREVIEW (its first four lines, not the
// fifth), what it uses (Claude Code, its model in words, where it runs) — the
// model id only behind the ⓘ — and the full editor, with the same Save: a new
// text is version 2, saved through the same route.
func TestTheHeadCardMergesTheInstructionsPreviewAndWhatItUses(t *testing.T) {
	r := tabsRig(t)
	page := r.page(t, 1, http.MethodGet, "/officers/tabs:alpha", nil).Body.String()
	head := headCard(t, page)
	preview := regexp.MustCompile(`(?s)data-charter-preview>(.*?)</div><details`).FindStringSubmatch(head)
	if preview == nil || !strings.Contains(preview[1], "Line four: wait for approval.") || strings.Contains(preview[1], "Line five") {
		t.Errorf("the preview is not the first four lines: %q", preview)
	}
	for _, want := range []string{`id="officer-charter"`, `data-officer-status="live"`,
		`data-officer-harness>Claude Code</dd>`, `data-officer-model>Opus, a fixed version</dd>`, `data-officer-where>On muster&#39;s own servers</dd>`,
		`<details class="group flex min-w-0 flex-col gap-3" data-charter-body>`, `action="/officers/tabs:alpha/charter"`, `id="officer-charter-text"`,
		"Line six: say what it did.</textarea>", "data-charter-save-refresh", "model claude-opus-4-5-20251101"} {
		if !strings.Contains(head, want) {
			t.Errorf("the head card lacks %q", want)
		}
	}
	// The model id is not in the top layer (only the ⓘ's code holds it). Change
	// model's picker carries it as its current option's VALUE (what a save
	// posts back), never as words: its option reads "Opus, a fixed version".
	picker := regexp.MustCompile(`(?s)<details [^>]*id="officer-model-edit".*?</details>`).FindString(head)
	if !strings.Contains(picker, `<option value="claude-opus-4-5-20251101" selected>Opus, a fixed version</option>`) || strings.Contains(visibleText(picker), "claude-opus") {
		t.Errorf("Change model does not offer its current model in words:\n%s", picker)
	}
	if rest := strings.Replace(head, picker, "", 1); strings.Count(rest, "claude-opus-4-5-20251101") != 1 {
		t.Errorf("the model id is drawn %d times in the head outside Change model's value; want once, in the ⓘ", strings.Count(rest, "claude-opus-4-5-20251101"))
	}
	// The other officer is on the account's default.
	if beta := headCard(t, r.page(t, 1, http.MethodGet, "/officers/tabs:beta", nil).Body.String()); !strings.Contains(beta, `data-officer-model>Your account&#39;s default</dd>`) {
		t.Errorf("tabs:beta's model words:\n%s", beta)
	}
	// The same Save: a changed text is version 2.
	code, loc := postCharter(t, r, "tabs:alpha", tabsCharter+"\nLine seven.", false)
	if code != http.StatusSeeOther || loc != "/officers/tabs:alpha?notice=charter-saved" {
		t.Fatalf("Save: %d %q", code, loc)
	}
	if c, err := r.store.CharterOf(authz.System(context.Background()), 1, "tabs:alpha"); err != nil || c.Version != 2 {
		t.Fatalf("after Save: version %d (%v), want 2", c.Version, err)
	}
}

// TestATabIsChosenByTheURLAndARedirectLandsOnIt (h): a bare load draws
// Overview selected and NOT pinned (the remembered choice may restore);
// ?tab=chat draws Chat selected and pinned; a feed link opens Activity; the
// redirect after a chat send lands on Chat and after a charter save on
// Overview; a refused POST to the chat is drawn on Chat.
func TestATabIsChosenByTheURLAndARedirectLandsOnIt(t *testing.T) {
	r := tabsRig(t)
	selected := func(page string) (string, bool) {
		t.Helper()
		list := regexp.MustCompile(`(?s)<div id="` + officerTabsID + `"[^>]*>`).FindString(page)
		if list == "" {
			t.Fatalf("no tablist:\n%.1500s", page)
		}
		// The officer page's OWN tabs: read from its tablist on. The sidebar
		// draws a tablist of its own (internal/ui nav_tabs.go) earlier in the
		// document, whose selected tab is not this page's.
		own := page[strings.Index(page, list):]
		if end := strings.Index(own, "</div>"); end >= 0 {
			own = own[:end]
		}
		m := regexp.MustCompile(`aria-selected="true" tabindex="0"`).FindStringIndex(own)
		tab := regexp.MustCompile(`data-tab="([a-z]+)" aria-controls="[^"]*" aria-selected="true"`).FindStringSubmatch(own)
		if m == nil || tab == nil {
			t.Fatalf("no selected tab:\n%.1500s", list)
		}
		return tab[1], strings.Contains(list, "data-tabs-pinned")
	}
	for _, c := range []struct {
		path   string
		tab    string
		pinned bool
	}{
		{"/officers/tabs:alpha", officerTabOverview, false},
		{"/officers/tabs:alpha?tab=chat", officerTabChat, true},
		// tabs:alpha posts nothing (no plugin, no set, no post), so it has no
		// Content tab: a link to it opens the Overview (officerTabsHTML).
		{"/officers/tabs:alpha?tab=content", officerTabOverview, true},
		{"/officers/tabs:alpha?tab=nonsense", officerTabOverview, false},
		{"/officers/tabs:alpha?activity_kind=sent", officerTabActivity, true},
		{"/officers/tabs:alpha?notice=chat-sent", officerTabChat, true},
		{"/officers/tabs:alpha?notice=content-entry-vetoed", officerTabOverview, true},
		{"/officers/tabs:alpha?notice=charter-saved", officerTabOverview, true},
	} {
		tab, pinned := selected(r.page(t, 1, http.MethodGet, c.path, nil).Body.String())
		if tab != c.tab || pinned != c.pinned {
			t.Errorf("%s: tab %q pinned %v, want %q pinned %v", c.path, tab, pinned, c.tab, c.pinned)
		}
	}
	// A refused chat POST (an empty message) is drawn on the Chat tab.
	rec := r.page(t, 1, http.MethodPost, "/officers/tabs:alpha/chat", url.Values{"message": {""}})
	if tab, pinned := selected(rec.Body.String()); rec.Code == http.StatusSeeOther || tab != officerTabChat || !pinned {
		t.Errorf("a refused chat POST: %d, drawn on %q (pinned %v), want the Chat tab", rec.Code, tab, pinned)
	}
	// A refused limit is drawn on the Overview (where its form is).
	rec = r.page(t, 1, http.MethodPost, "/officers/tabs:alpha/daily-limit", url.Values{"daily_usd": {"-3"}})
	if tab, _ := selected(rec.Body.String()); rec.Code != http.StatusBadRequest || tab != officerTabOverview {
		t.Errorf("a refused limit: %d, drawn on %q, want 400 on the Overview", rec.Code, tab)
	}
}

// TestTheOfficerPageTakesTheFullWidth (i): its column is THE AGENT PAGE'S
// (ui.NavDocumentAgentClass, built from the same chatColumnWidth the agent
// page's column is: ui's TestAnAgentColumnPageIsTheAgentPagesColumn), not a
// narrow one — no 576px base step below lg, the same ladder above it, so it
// is never narrower than the default column at any width — with the 16px
// gutter (px-4) on a phone.
func TestTheOfficerPageTakesTheFullWidth(t *testing.T) {
	r := tabsRig(t)
	page := r.page(t, 1, http.MethodGet, "/officers/tabs:alpha", nil).Body.String()
	main := regexp.MustCompile(`<main data-nav-document="" class="([^"]*)"`).FindStringSubmatch(page)
	if main == nil || main[1] != ui.NavDocumentAgentClass {
		t.Fatalf("the officer page's column: %q, want the agent page's %q", main, ui.NavDocumentAgentClass)
	}
	if strings.Contains(" "+main[1]+" ", " max-w-xl ") {
		t.Errorf("the column keeps the 576px base step: %q", main[1])
	}
	for _, want := range []string{"px-4", "lg:max-w-5xl", "min-w-0"} {
		if !strings.Contains(main[1], want) {
			t.Errorf("the column lacks %q", want)
		}
	}
	if strings.Contains(main[1], "md:max-w-2xl") || strings.Contains(main[1], "max-w-sm") {
		t.Error("the column is still a narrow one")
	}
	// The Officers list takes the officer page's own column (the list rows'
	// pass: its layout follows the officer page's).
	list := r.page(t, 1, http.MethodGet, "/officers", nil).Body.String()
	if !strings.Contains(list, `class="`+ui.NavDocumentAgentClass+`"`) {
		t.Error("the Officers list does not take the officer page's column")
	}
}

// TestTheModelPickerOffersAndKeepsOnlyAllowedModels (c): the edit form offers
// the account's default and the Claude Code picker's models; a pick is
// stored; a model it does not offer is refused on its field and stores
// nothing; a form without the picker keeps the stored model.
func TestTheModelPickerOffersAndKeepsOnlyAllowedModels(t *testing.T) {
	r := newPageRig(t, declRigOpts{pods: true})
	if rec := r.page(t, 1, http.MethodPost, "/officers/new", wizardForm()); rec.Code != http.StatusSeeOther {
		t.Fatalf("seed: %d %.400s", rec.Code, rec.Body.String())
	}
	sys := authz.System(context.Background())
	model := func() string {
		t.Helper()
		row, err := r.store.GetDeclared(sys, 1, declID)
		if err != nil {
			t.Fatal(err)
		}
		return row.Fields.Model
	}
	edit := r.page(t, 1, http.MethodGet, "/officers/"+declID+"/edit", nil).Body.String()
	picker := regexp.MustCompile(`(?s)<select id="officer-model".*?</select>`).FindString(edit)
	var offered []string
	for _, m := range regexp.MustCompile(`<option value="([^"]*)"`).FindAllStringSubmatch(picker, -1) {
		offered = append(offered, m[1])
	}
	if strings.Join(offered, ",") != ",opus,sonnet,haiku" || !strings.Contains(edit, "next time it starts") {
		t.Fatalf("the picker offers %q; want the default, opus, sonnet, haiku, and says when it applies:\n%s", offered, picker)
	}
	form := wizardForm()
	form.Set(editModelShownField, "1")
	form.Set("model", "sonnet")
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+declID+"/edit", form); rec.Code != http.StatusSeeOther {
		t.Fatalf("save sonnet: %d %.600s", rec.Code, rec.Body.String())
	}
	if got := model(); got != "sonnet" {
		t.Fatalf("stored %q, want sonnet", got)
	}
	form.Set("model", "gpt-unknown-9")
	rec := r.page(t, 1, http.MethodPost, "/officers/"+declID+"/edit", form)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `data-field-error="model"`) {
		t.Fatalf("a model not offered: %d %.600s", rec.Code, rec.Body.String())
	}
	if got := model(); got != "sonnet" {
		t.Fatalf("a refused model stored %q", got)
	}
	// A form that did not draw the picker keeps the stored model.
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+declID+"/edit", wizardForm()); rec.Code != http.StatusSeeOther {
		t.Fatalf("save without the picker: %d", rec.Code)
	}
	if got := model(); got != "sonnet" {
		t.Fatalf("a form without the picker changed the model to %q", got)
	}
	// The page says it in words.
	if head := headCard(t, r.page(t, 1, http.MethodGet, "/officers/"+declID, nil).Body.String()); !strings.Contains(head, `data-officer-model>Sonnet</dd>`) {
		t.Errorf("the head does not say Sonnet:\n%s", head)
	}
}

// TestTheChatTabEmbedsTheStandardChatLog (g): before any message the Chat tab
// is the officer's empty line and the composer, with a live log that re-reads
// GET /officers/{id}/chat-log; after a message sent through the officer's
// chat lane, that log is THE standard chat log (ui.ChatLogBody's bubbles) of
// the person's chat session: their words without muster's header, and its
// reply.
func TestTheChatTabEmbedsTheStandardChatLog(t *testing.T) {
	gw := &laneChat{reply: func() (string, error) { return "Three posts are planned.", nil }}
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	logPath := "/officers/" + builtinOfficerID + "/chat-log"
	chat := chatSection(w.officerPage())
	for _, want := range []string{`hx-get="` + logPath + `"`, `id="chat-log"`, "data-chat-empty", ui.OfficerChatEmpty, `action="` + tChatPath + `"`} {
		if !strings.Contains(chat, want) {
			t.Errorf("the empty Chat tab lacks %q\n%.1500s", want, chat)
		}
	}
	const msg = "Which posts are planned this week?"
	if rec := w.post(tChatPath, url.Values{"message": {msg}}); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=chat-sent") {
		t.Fatalf("send: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	w.srv.WaitForOfficerChats()
	rec := w.do("GET", logPath, "", func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("HX-Request", "true")
	})
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("the chat log: %d %.600s", rec.Code, body)
	}
	for _, want := range []string{`data-bubble="user"`, `data-md-rendered`, msg, `data-bubble="assistant"`, "Three posts are planned."} {
		if !strings.Contains(body, want) {
			t.Errorf("the chat log lacks %q\n%.2000s", want, body)
		}
	}
	if strings.Contains(body, "[muster] This is a chat") || strings.Contains(body, "data-chat-empty") || strings.Contains(body, "<html") {
		t.Errorf("the chat log draws muster's header, the empty line or a whole document:\n%.2000s", body)
	}
	// Each message's time label (ui chat_time.go), in the log and in the
	// tab, and the script that keeps them current, in the reader's zone, and
	// answers a tap. REGRESSION TEST (round-1 audit F2): the tab drew the
	// labels but never loaded the script.
	if n := strings.Count(body, "<time data-chat-time="); n != 2 {
		t.Errorf("the chat log has %d time labels, want 2 (its message and the reply):\n%.2000s", n, body)
	}
	chat = chatSection(w.officerPage())
	if !strings.Contains(chat, "<time data-chat-time=") {
		t.Errorf("the Chat tab draws no time label:\n%.2000s", chat)
	}
	if !strings.Contains(chat, `src="/static/js/chat-time.js?v=`) {
		t.Errorf("the Chat tab does not load chat-time.js:\n%.3000s", chat)
	}
}
