package ui

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/web"
)

// TestAnOfficersEmptyChatOffersItsStartersAsQuickActions: an officer's chat
// log with no message draws each starter prompt as THE quick action (the
// chief's: a type=button carrying the prompt, naming the box it fills, and the
// line saying a tap fills, not sends); a log with a message draws none; and
// the chief's own intro is the same block, aimed at #chat-input (no target).
func TestAnOfficersEmptyChatOffersItsStartersAsQuickActions(t *testing.T) {
	starters := []string{"What now?", "What waits on me?", "Draft one & stop."}
	v := AgentDetailView{Status: "running", Surface: ChatSurfaceOfficer, Starters: starters, StarterTarget: "mv-input"}
	body, _, err := ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	empty := string(body)
	for _, p := range []string{"What now?", "What waits on me?", "Draft one &amp; stop."} {
		want := `<button type="button" ` + QuickActionAttr + `="` + p + `" ` + QuickActionTargetAttr + `="mv-input"`
		if !strings.Contains(empty, want) {
			t.Errorf("the empty officer chat lacks %q\n%s", want, empty)
		}
	}
	if !strings.Contains(empty, "data-officer-starters") || !strings.Contains(empty, QuickActionsNote) || !strings.Contains(empty, "data-chat-empty") {
		t.Errorf("the empty officer chat lacks its starters block, its note or its empty line:\n%s", empty)
	}
	v.Messages = []ChatLine{{Role: "user", Content: "hello"}}
	body, _, err = ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), QuickActionAttr) || strings.Contains(string(body), "data-officer-starters") {
		t.Errorf("an officer chat with a message still offers its starters:\n%s", body)
	}
	// None on another surface, and none when the type has none.
	for _, other := range []AgentDetailView{
		{Status: "running", Surface: ChatSurfacePage, Starters: starters},
		{Status: "running", Surface: ChatSurfaceOfficer},
	} {
		b, _, err := ChatLogBody(other)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "data-officer-starters") {
			t.Errorf("surface %q with %d starters draws them", other.Surface, len(other.Starters))
		}
	}
	// The chief's intro is the same quick actions, filling #chat-input.
	var chief strings.Builder
	if err := chiefIntro().Render(&chief); err != nil {
		t.Fatal(err)
	}
	for _, a := range chiefQuickActions {
		if !strings.Contains(chief.String(), `<button type="button" `+QuickActionAttr+`="`+strings.ReplaceAll(a, "'", "&#39;")+`" class=`) {
			t.Errorf("the chief's intro lacks its quick action %q (with no target)\n%s", a, chief.String())
		}
	}
	if strings.Contains(chief.String(), QuickActionTargetAttr) {
		t.Error("the chief's quick actions name a target: they fill #chat-input")
	}
}

// TestTheQuickActionHandlerFillsTheNamedBoxNeverSends: the one delegated
// handler (quickActionsScript) fills the box the button names, else
// #chat-input, appending to a draft — and submits nothing, swallows nothing;
// the chief panel's script carries no second copy of it, and fills its
// prefill through the same fill.
func TestTheQuickActionHandlerFillsTheNamedBoxNeverSends(t *testing.T) {
	raw, err := fs.ReadFile(web.Files, strings.TrimPrefix(quickActionsScriptSrc, "/"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := stripJSComments(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`document.getElementById(target || 'chat-input')`,
		`fillInput(qa.getAttribute('` + QuickActionAttr + `') || '', qa.getAttribute('` + QuickActionTargetAttr + `'))`,
		`draft.trim() === '' ? text : draft.replace(/\s+$/, '') + '\n' + text`,
		`window.musterFillInput = fillInput;`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("the quick-action handler lacks %q", want)
		}
	}
	i := strings.Index(src, "function fillInput(")
	j := strings.Index(src[i:], "\n  }\n")
	fill := src[i : i+j]
	for _, sends := range []string{"submit", ".click()", "send("} {
		if strings.Contains(fill, sends) {
			t.Errorf("fillInput sends (%q):\n%s", sends, fill)
		}
	}
	// It observes clicks: nothing in it suppresses a default or a propagation.
	for _, swallow := range []string{"preventDefault", "stopPropagation", "stopImmediatePropagation"} {
		if strings.Contains(src, swallow) {
			t.Errorf("the quick-action script swallows clicks (%s)", swallow)
		}
	}
	chief, err := fs.ReadFile(web.Files, strings.TrimPrefix(chiefPanelScriptSrc, "/"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(chief), "function fillInput(") || strings.Contains(string(chief), "closest('["+QuickActionAttr+"]')") {
		t.Error("the chief panel's script carries its own quick-action fill: two rules")
	}
	if !strings.Contains(string(chief), "window.musterFillInput(text)") {
		t.Error("the chief panel's prefill does not fill through the one fill")
	}
}

// quickActionHandlers is the <script src>s of document doc whose served file
// binds the quick-action fill (a delegated closest() on the quick-action
// attribute, filling from it) — read from the file each src names, not from
// a symbol, so it says the same thing of any build.
func quickActionHandlers(t *testing.T, doc string) []string {
	t.Helper()
	var found []string
	for _, m := range regexp.MustCompile(`<script src="(/static/js/[^"?]+)(\?[^"]*)?"`).FindAllStringSubmatch(doc, -1) {
		raw, err := fs.ReadFile(web.Files, strings.TrimPrefix(m[1], "/"))
		if err != nil {
			t.Fatalf("the document names %s, which is not served: %v", m[1], err)
		}
		js, err := stripJSComments(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(js, "closest('["+QuickActionAttr+"]')") && strings.Contains(js, "qa.getAttribute('"+QuickActionAttr+"')") {
			found = append(found, m[1])
		}
	}
	return found
}

// TestEveryDocumentThatDrawsQuickActionsLoadsTheirHandler: the documents
// QuickActions renders on — the tabs shell (the chief panel's opener) and a
// nav document (an officer's page: its Chat tab's starter prompts) — each
// load exactly one script that handles a tap, and the agent page's and the
// rest of appScripts' documents with them. Red before: only the tabs shell
// did (its chief panel script), so an officer's starters were dead buttons.
func TestEveryDocumentThatDrawsQuickActionsLoadsTheirHandler(t *testing.T) {
	// The positive control: the tabs shell has always carried a handler, so
	// the scan can see one.
	if got := quickActionHandlers(t, nodeString(Page("tasks", navFeatures))); len(got) != 1 {
		t.Fatalf("the tabs shell: want one quick-action handler, got %v", got)
	}
	if got := quickActionHandlers(t, nodeString(appScripts(Features{}))); len(got) != 1 {
		t.Errorf("appScripts: want one quick-action handler, got %v", got)
	}
	for name, doc := range navDocuments() {
		if got := quickActionHandlers(t, nodeString(doc)); len(got) != 1 {
			t.Errorf("%s: want exactly one quick-action handler, got %v", name, got)
		}
	}
	// The officer page's own layout: a nav document carrying an officer's
	// empty chat with its starters, as internal/api draws it.
	body, _, err := ChatLogBody(AgentDetailView{Status: "running", Surface: ChatSurfaceOfficer, Starters: []string{"What now?"}, StarterTarget: "mv-input"})
	if err != nil {
		t.Fatal(err)
	}
	doc := nodeString(NavDocument(NavDocumentView{Title: "Example officer", Entry: NavOfficers, Feat: navFeatures, Main: string(body)}))
	if !strings.Contains(doc, QuickActionAttr+`="What now?"`) {
		t.Fatalf("the officer document draws no starter:\n%.2000s", doc)
	}
	if got := quickActionHandlers(t, doc); len(got) != 1 {
		t.Errorf("the officer page's document: want exactly one quick-action handler, got %v", got)
	}
}

// TestTheOfficerChatComposerIsTheComposer: the officer chat's box is THE
// composer (its form, box, draft key and Send) and carries its send script.
func TestTheOfficerChatComposerIsTheComposer(t *testing.T) {
	key := OfficerChatDraftKey(7, 9, "marketing:example")
	var b strings.Builder
	if err := OfficerChatComposer(ComposerView{SendPath: "/officers/marketing:example/chat", Placeholder: "Message it", Aria: "Message to it", DraftKey: key}).Render(&b); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	for _, want := range []string{`id="mv-form"`, `method="post"`, `action="/officers/marketing:example/chat"`, `id="mv-input"`, `name="text"`,
		composerFitClass, `data-draft-key="` + strings.ReplaceAll(key, `"`, "&#34;") + `"`, `id="mv-send"`, `enterkeyhint="send"`,
		"var form = document.getElementById('mv-form');"} {
		if !strings.Contains(got, want) {
			t.Errorf("the officer chat composer lacks %q", want)
		}
	}
	if OfficerChatDraftKey(7, 9, "a:b") == OfficerChatDraftKey(7, 9, "a:c") || OfficerChatDraftKey(7, 9, "a:b") == OfficerChatDraftKey(8, 9, "a:b") ||
		OfficerChatDraftKey(7, 9, "a:b") == OfficerChatDraftKey(7, 10, "a:b") {
		t.Error("two officers', owners' or users' chats share a draft")
	}
}
