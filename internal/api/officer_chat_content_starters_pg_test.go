package api

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sse"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/web"
)

// THE OFFICER PAGE'S CONTENT TAB, ITS CHAT'S COMPOSER AND LIVE LOG, AND ITS
// TYPE'S STARTER PROMPTS, through the real server and store.

// contentTab is the page's Content tab button ("" when it draws none).
func contentTab(page string) string {
	i := strings.Index(page, `data-tab="`+officerTabContent+`"`)
	if i < 0 {
		return ""
	}
	return page[i : i+40]
}

// officerPageAt is user 1's officer page with query q (a document load).
func (w *outboundWorld) officerPageAt(q string) (int, string) {
	w.t.Helper()
	rec := w.do("GET", tOfficerBack+q, "", func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("Sec-Fetch-Dest", "document")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
	})
	return rec.Code, rec.Body.String()
}

// TestTheContentTabIsOnlyForAnOfficerThatPosts: an officer bound to a posting
// plugin has a Content tab — with no set and nothing posted yet, its two
// sections and their empty lines — and the same officer UNBOUND, with no set
// and no post, has none: its page draws Overview · Activity · Chat, and a
// link to ?tab=content opens the Overview.
func TestTheContentTabIsOnlyForAnOfficerThatPosts(t *testing.T) {
	w := newOutboundWorld(t, true)
	code, page := w.officerPageAt("")
	if code != http.StatusOK || contentTab(page) == "" {
		t.Fatalf("the bound officer's page (%d) has no Content tab", code)
	}
	for _, want := range []string{`data-content-section="upcoming"`, `data-content-section="posted"`, `id="officer-content-none"`, "data-content-posted-none"} {
		if !strings.Contains(page, want) {
			t.Errorf("the bound officer's Content tab lacks %q", want)
		}
	}
	if _, sel := w.officerPageAt("?tab=" + officerTabContent); !strings.Contains(sel, `data-tab="`+officerTabContent+`" aria-controls="`+officerTabsID+`-panel-`+officerTabContent+`" aria-selected="true"`) {
		t.Fatal("?tab=content on the bound officer does not open its Content tab")
	}
	sess := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession})
	if _, _, err := w.ps.SetDeliverTo(sess, w.plugin.ID, ""); err != nil {
		t.Fatalf("unbind the plugin: %v", err)
	}
	code, page = w.officerPageAt("")
	if code != http.StatusOK {
		t.Fatalf("the unbound officer's page: %d", code)
	}
	if got := contentTab(page); got != "" {
		t.Fatalf("an officer with no posting plugin, no set and no post has a Content tab: %s", got)
	}
	if strings.Contains(page, `data-officer-panel="`+officerTabContent+`"`) || strings.Contains(page, `data-content-section=`) {
		t.Fatal("…or its panel")
	}
	for _, tab := range []string{officerTabOverview, officerTabActivity, officerTabChat} {
		if !strings.Contains(page, `data-tab="`+tab+`"`) {
			t.Errorf("the page lost its %s tab", tab)
		}
	}
	code, page = w.officerPageAt("?tab=" + officerTabContent)
	if code != http.StatusOK || !strings.Contains(page, `id="`+officerTabsID+`-tab-`+officerTabOverview+`" role="tab" data-tab="`+officerTabOverview+`" aria-controls="`+officerTabsID+`-panel-`+officerTabOverview+`" aria-selected="true"`) {
		t.Fatalf("?tab=content on an officer without one (%d) does not open the Overview", code)
	}
	// Unbound, it keeps its tab while it has posted (its history)…
	post := sentDraftOf(t, w, 1, "An earlier post, sent while it was bound.")
	if _, page = w.officerPageAt(""); contentTab(page) == "" || !strings.Contains(page, `data-content-posted="`+strconv.FormatInt(post, 10)+`"`) {
		t.Fatal("an unbound officer that posted has no Content tab with its post")
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `DELETE FROM plugin_reply_drafts WHERE id = `+strconv.FormatInt(post, 10))
	if _, page = w.officerPageAt(""); contentTab(page) != "" {
		t.Fatal("control: with its post gone the unbound officer still has a Content tab")
	}
	// …and while it has a content set (made while it was bound).
	if _, _, err := w.ps.SetDeliverTo(sess, w.plugin.ID, plugins.DeliverToOfficerPrefix+builtinOfficerID); err != nil {
		t.Fatalf("bind the plugin again: %v", err)
	}
	t.Cleanup(func() { _, _ = w.f.pool.Exec(authz.System(context.Background()), `DELETE FROM plugin_content_sets`) })
	cs, err := w.ps.CreateContentSet(w.ctx, plugins.NewContentSet{Plugin: outboundPluginName, Officer: builtinOfficerID, Title: "Autumn posts",
		Entries: []plugins.NewContentEntry{{Key: "a-001", Venue: "example.social", TargetKind: plugins.TargetPost, Body: "A planned post.", PostOn: "2000-01-15", TZ: "UTC"}}})
	if err != nil {
		t.Fatalf("create a set: %v", err)
	}
	if _, _, err := w.ps.SetDeliverTo(sess, w.plugin.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, page = w.officerPageAt(""); contentTab(page) == "" || !strings.Contains(page, `data-officer-content-set="`+strconv.FormatInt(cs.ID, 10)+`"`) {
		t.Fatal("an unbound officer with a content set has no Content tab with its set")
	}
}

// TestTheContentTabSaysWhatIsComingUpAndWhatWasPosted: of an approved set's
// two entries, the one that went out is drawn ONLY under Posted (as the post
// that sent it: where, when, its text and a link to it) and the one still to
// go ONLY under Coming up.
func TestTheContentTabSaysWhatIsComingUpAndWhatWasPosted(t *testing.T) {
	w := newContentSetsWorld(t)
	w.approveSet(t, w.set.ID)
	w.bind(t, 0, outPNGBytes)
	const postedBody = "Hola, a first post."
	draft := sentDraftOf(t, w.outboundWorld, 1, postedBody)
	// Entry d-001 went out as that draft (the plugin's result records it so).
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_content_entries SET consumed_draft_id = `+strconv.FormatInt(draft, 10)+
		`, consumed_at = now(), external_ref = '1865000000000000001' WHERE id = `+strconv.FormatInt(w.set.Entries[0].ID, 10))
	code, page := w.officerPageAt("")
	if code != http.StatusOK {
		t.Fatalf("the page: %d", code)
	}
	upcoming := section(page, "officer-content-upcoming", `data-content-section="posted"`)
	posted := section(page, "officer-content-posted", `data-officer-panel="`+officerTabActivity+`"`)
	if upcoming == "" || posted == "" {
		t.Fatalf("the Content tab has no Coming up or no Posted section:\n%.3000s", page)
	}
	if !strings.Contains(upcoming, "Coming up") || !strings.Contains(posted, "Posted") {
		t.Error("a section is not named")
	}
	if !strings.Contains(upcoming, "Adiós, a second post.") || !strings.Contains(upcoming, `data-content-entry="`+strconv.FormatInt(w.set.Entries[1].ID, 10)+`"`) {
		t.Errorf("Coming up lacks the entry still to go:\n%s", upcoming)
	}
	if strings.Contains(upcoming, postedBody) || strings.Contains(upcoming, `data-content-entry="`+strconv.FormatInt(w.set.Entries[0].ID, 10)+`"`) {
		t.Errorf("Coming up draws the entry that went out:\n%s", upcoming)
	}
	for _, want := range []string{`data-content-posted="` + strconv.FormatInt(draft, 10) + `"`, postedBody, ">Posted on X<", ">X<",
		`href="https://x.com/i/web/status/1865000000000000001"`, "See the post", "data-content-posted-at"} {
		if !strings.Contains(posted, want) {
			t.Errorf("Posted lacks %q:\n%s", want, posted)
		}
	}
	if strings.Contains(posted, "Adiós, a second post.") {
		t.Errorf("Posted draws the entry still to go:\n%s", posted)
	}
}

// putStarters gives user 1's officer type key the tests' starter prompts.
func putStarters(t *testing.T, store *builtin.Store, key string) {
	t.Helper()
	sys := authz.System(context.Background())
	ty, err := store.GetType(sys, 1, key)
	if err != nil {
		t.Fatal(err)
	}
	pol, err := builtin.PolicyWithStarterPrompts(ty.Policy, strings.Split(tStarterLines, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutType(sys, 1, builtin.Type{Key: key, Name: ty.Name, Charter: ty.Charter, Policy: pol}); err != nil {
		t.Fatal(err)
	}
}

// TestTheOfficerChatIsTheSharedComposerWithItsStarters: the Chat tab's box is
// THE composer (its form, its box that grows, its draft kept per officer),
// posting to the officer's chat route; its empty chat offers the type's
// starter prompts as quick actions that FILL the box (type=button, the box's
// id) — once a message is in, they are gone; and the log re-reads on its
// chat's turn event, with no timed re-read while idle.
func TestTheOfficerChatIsTheSharedComposerWithItsStarters(t *testing.T) {
	gw := &laneChat{reply: func() (string, error) { return "Two drafts wait on you.", nil }}
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	// A type with no starter prompts (written before they were required)
	// still draws its chat, with no quick actions.
	chat := chatSection(w.officerPage())
	if !strings.Contains(chat, "data-chat-empty") || strings.Contains(chat, "data-officer-starters") {
		t.Fatalf("a starter-less type's empty chat:\n%.2000s", chat)
	}
	putStarters(t, w.store, "marketing")
	chat = chatSection(w.officerPage())
	for _, want := range []string{`id="mv-form"`, `method="post"`, `action="` + tChatPath + `"`, `id="mv-input"`, `name="text"`, "composer-fit",
		`data-draft-key="` + strings.ReplaceAll(ui.OfficerChatDraftKey(1, 1, builtinOfficerID), `"`, "&#34;") + `"`, `id="mv-send"`, "/static/js/"} {
		if !strings.Contains(chat, want) {
			t.Errorf("the Chat tab's composer lacks %q", want)
		}
	}
	if strings.Contains(chat, `id="officer-chat-message"`) {
		t.Error("the Chat tab still draws its own plain form")
	}
	for _, p := range strings.Split(tStarterLines, "\n") {
		want := `<button type="button" ` + ui.QuickActionAttr + `="` + htmlEsc(p) + `" ` + ui.QuickActionTargetAttr + `="` + officerChatInputID + `"`
		if !strings.Contains(chat, want) {
			t.Errorf("the empty chat lacks the starter %q as a fill-only quick action\n%.3000s", p, chat)
		}
	}
	trigger := officerChatLogTrigger(officers.Officer{Owner: 1, ID: builtinOfficerID})
	if !strings.Contains(chat, `hx-trigger="`+htmlEsc(trigger)+`"`) {
		t.Errorf("the log's trigger is not its turn event's:\n%.2000s", chat)
	}
	if !strings.Contains(trigger, `sse:chat.turn[JSON.parse(detail.data).id==="officer-chat/1/`+builtinOfficerID+`"]`) {
		t.Errorf("the trigger %q does not re-read on its chat's turn event", trigger)
	}
	for _, idle := range strings.Split(trigger, ", ") {
		if strings.HasPrefix(idle, "every ") && !strings.Contains(idle, "data-chat-working") {
			t.Errorf("the log re-reads on a timer while idle: %q", idle)
		}
	}
	if rec := w.post(tChatPath, url.Values{"text": {"What waits on me?"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("send: %d", rec.Code)
	}
	w.srv.WaitForOfficerChats()
	chat = chatSection(w.officerPage())
	if !strings.Contains(chat, "Two drafts wait on you.") || strings.Contains(chat, "data-officer-starters") || strings.Contains(chat, ui.QuickActionAttr+`=`) {
		t.Errorf("a chat with messages still offers the starters, or lacks its reply:\n%.2000s", chat)
	}
}

// TestTheOfficerPagesStartersHaveTheirTapHandler: the officer page's own
// document (its Chat tab, ?tab=chat, with its type's starter prompts) loads a
// script whose served file handles a tap on a quick action — a delegated
// closest() on the quick-action attribute, filling from it. Red before: the
// handler was only in the chief panel's script, which only the tabs shell
// loads, so the starters rendered and a tap filled nothing. CONTROL: the
// same scan finds the starters' buttons themselves in that document.
func TestTheOfficerPagesStartersHaveTheirTapHandler(t *testing.T) {
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: &laneChat{reply: func() (string, error) { return "ok", nil }}})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	putStarters(t, w.store, "marketing")
	code, page := w.officerPageAt("?tab=" + officerTabChat)
	if code != http.StatusOK {
		t.Fatalf("the officer's page: %d", code)
	}
	first := strings.Split(tStarterLines, "\n")[0]
	if !strings.Contains(page, ui.QuickActionAttr+`="`+htmlEsc(first)+`" `+ui.QuickActionTargetAttr+`="`+officerChatInputID+`"`) {
		t.Fatalf("the Chat tab draws no starter %q:\n%.3000s", first, chatSection(page))
	}
	var handlers []string
	for _, m := range regexp.MustCompile(`<script src="(/static/js/[^"?]+)(\?[^"]*)?"`).FindAllStringSubmatch(page, -1) {
		raw, err := fs.ReadFile(web.Files, strings.TrimPrefix(m[1], "/"))
		if err != nil {
			t.Fatalf("the page names %s, which is not served: %v", m[1], err)
		}
		js := string(raw)
		if strings.Contains(js, "closest('["+ui.QuickActionAttr+"]')") && strings.Contains(js, "qa.getAttribute('"+ui.QuickActionAttr+"')") {
			handlers = append(handlers, m[1])
		}
	}
	if len(handlers) != 1 {
		t.Errorf("the officer page loads %d scripts that fill a starter's box (%v): want exactly one", len(handlers), handlers)
	}
}

// htmlEsc is the page's escaping of an attribute value.
func htmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "'", "&#39;", "<", "&lt;", ">", "&gt;", `"`, "&#34;").Replace(s)
}

// TestTheComposersSendStaysOnThePageAndRunsOnTheOfficerLane: the composer's
// send (X-Requested-With) is answered 204 with no redirect, its turn runs on
// the person's chat lane with the officer and books the instance's usage, and
// the person's stream hears the turn start and end (chat.turn, the chat's
// id). A refusal is its words, plain text.
func TestTheComposersSendStaysOnThePageAndRunsOnTheOfficerLane(t *testing.T) {
	today := time.Now().UTC().Truncate(24 * time.Hour)
	src := fixedUsage{buckets: []cctranscript.UsageBucket{{Session: "lane-1", Hour: today.Add(time.Hour), APICalls: 5,
		InputTokens: 200, OutputTokens: 30, Model: "claude-sonnet-5-5"}}}
	gw := &laneChat{reply: func() (string, error) { return "Nothing waits on you.", nil }}
	bus := sse.New(64)
	_, events := bus.Subscribe(1)
	w := newOutboundWorldWith(t, true, outboundFixture{usage: src, gateway: gw, bus: bus})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	llmCleanup(t, w.f, builtinOfficerID)
	xhr := func(form url.Values) *http.Response {
		rec := w.do("POST", tChatPath, form.Encode(), w.operatorForm, func(r *http.Request) {
			r.Header.Set("X-Requested-With", "XMLHttpRequest")
			r.Header.Set("Sec-Fetch-Dest", "empty")
			r.Header.Set("Sec-Fetch-Mode", "cors")
		})
		return rec.Result()
	}
	res := xhr(url.Values{"text": {"   "}})
	if res.StatusCode != http.StatusBadRequest || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") {
		t.Fatalf("an empty send: %d %q; want 400 in words", res.StatusCode, res.Header.Get("Content-Type"))
	}
	const msg = "Anything for me today?"
	res = xhr(url.Values{"text": {msg}, "nonce": {"0123456789abcdef"}})
	if res.StatusCode != http.StatusNoContent || res.Header.Get("Location") != "" {
		t.Fatalf("the composer's send: %d, Location %q; want 204 and no redirect", res.StatusCode, res.Header.Get("Location"))
	}
	w.srv.WaitForOfficerChats()
	sent := gw.sent()
	if len(sent) != 1 || sent[0].sessionKey != tOperatorLane || !strings.HasSuffix(sent[0].text, msg) {
		t.Fatalf("turns: %+v; want one on the person's chat lane (%s)", sent, tOperatorLane)
	}
	// The same message again (its answer lost, the browser re-posting it
	// under its nonce) is answered as sent and starts no second turn.
	if res := xhr(url.Values{"text": {msg}, "nonce": {"0123456789abcdef"}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("the repeat: %d; want 204 as sent", res.StatusCode)
	}
	w.srv.WaitForOfficerChats()
	if n := len(gw.sent()); n != 1 {
		t.Fatalf("a repeat of one message under its nonce ran %d turns; want 1", n)
	}
	var reqs int64
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT coalesce(sum(requests), 0) FROM officer_llm_usage WHERE officer = $1 AND instance = 1 AND day = $2`,
		builtinOfficerID, today).Scan(&reqs); err != nil {
		t.Fatal(err)
	}
	if reqs != 5 {
		t.Fatalf("usage booked for the turn: %d requests; want the lane's 5", reqs)
	}
	want, _ := json.Marshal(map[string]any{"id": officerChatEventID(officers.Officer{Owner: 1, ID: builtinOfficerID})})
	turns := 0
	for done := false; !done; {
		select {
		case ev := <-events:
			if ev.Name == EventChatTurn && ev.Data == string(want) {
				turns++
			}
		default:
			done = true
		}
	}
	if turns != 2 {
		t.Fatalf("the person's stream heard %d chat.turn events for the chat; want its start and its end", turns)
	}
	// CONTROL: the same words as a NEW message (a new nonce) are a new turn.
	if res := xhr(url.Values{"text": {msg}, "nonce": {"fedcba9876543210"}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("a new message: %d", res.StatusCode)
	}
	w.srv.WaitForOfficerChats()
	if n := len(gw.sent()); n != 2 {
		t.Fatalf("a new message of the same words ran %d turns in all; want 2", n)
	}
}

// TestEveryTypeWriteNeedsItsStarterPrompts: the admin API's type put, a
// declared officer's create and a replace that writes a policy each refuse a
// policy without 3 to 5 plain starter prompts of at most 120 characters, by
// name; 3 and 5 are taken. A replace that writes no policy keeps the stored
// one, and an officer whose type has none still runs and draws its page.
func TestEveryTypeWriteNeedsItsStarterPrompts(t *testing.T) {
	r := newPageRig(t, declRigOpts{pods: true})
	list := func(n int, long bool) string {
		ps := make([]string, n)
		for i := range ps {
			ps[i] = "Prompt number " + strconv.Itoa(i+1) + "?"
		}
		if long {
			ps[0] = strings.Repeat("x", builtin.MaxStarterPromptRunes+1)
		}
		b, _ := json.Marshal(ps)
		return string(b)
	}
	for _, c := range []struct {
		name, policy string
		ok           bool
	}{
		{"no policy", ``, false},
		{"a policy without them", `,"policy":{"capabilities":["contacts"]}`, false},
		{"two", `,"policy":{"starter_prompts":` + list(2, false) + `}`, false},
		{"three", `,"policy":{"starter_prompts":` + list(3, false) + `}`, true},
		{"five", `,"policy":{"starter_prompts":` + list(5, false) + `}`, true},
		{"six", `,"policy":{"starter_prompts":` + list(6, false) + `}`, false},
		{"one too long", `,"policy":{"starter_prompts":` + list(3, true) + `}`, false},
	} {
		rec := r.hook(t, http.MethodPut, "/api/officers/types/starters", `{"name":"S","charter":"c"`+c.policy+`}`)
		if c.ok != (rec.Code == http.StatusOK) || (!c.ok && (rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"starter_prompts: `))) {
			t.Errorf("type put, %s: %d %s", c.name, rec.Code, rec.Body.String())
		}
	}
	// A declared officer's create, refused by the field's name…
	rec := r.hook(t, http.MethodPost, "/api/officers/declared", `{"id":"`+declID+`","name":"Scout","charter":"c","runtime":"pod"}`)
	var out struct {
		Fields []fieldRefusal `json:"fields"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusBadRequest || len(out.Fields) != 1 || out.Fields[0].Field != builtin.PolicyStarterPrompts {
		t.Fatalf("a create without starter prompts: %d %s", rec.Code, rec.Body.String())
	}
	if rec := r.hook(t, http.MethodPost, "/api/officers/declared", declPodBody); rec.Code != http.StatusCreated {
		t.Fatalf("control: the create with them: %d %s", rec.Code, rec.Body.String())
	}
	// …a replace that writes a policy without them too, and one that
	// writes none keeps the stored policy.
	put := `{"charter":"c2","runtime":"pod","mode":"shadow","paused":false`
	if rec := r.hook(t, http.MethodPut, "/api/officers/declared/"+declID, put+`,"policy":{"capabilities":[]}}`); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), `"field":"starter_prompts"`) {
		t.Fatalf("a replace writing a policy without them: %d %s", rec.Code, rec.Body.String())
	}
	if rec := r.hook(t, http.MethodPut, "/api/officers/declared/"+declID, put+`}`); rec.Code != http.StatusOK {
		t.Fatalf("a replace writing no policy: %d %s", rec.Code, rec.Body.String())
	}
	// An officer whose type was stored without them still runs and draws.
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE officer_types SET policy = '{}' WHERE owner_id = 1 AND key = '`+declSlug(1, declID)+`'`)
	r.reloadAfterWriteFor(t)
	if o := r.officerFor(t, 1, declID); !o.FromDB() {
		t.Fatalf("the starter-less officer is not in the roster: %+v", o)
	}
	if rec := r.page(t, 1, http.MethodGet, "/officers/"+declID, nil); rec.Code != http.StatusOK {
		t.Fatalf("the starter-less officer's page: %d", rec.Code)
	}
}

// reloadAfterWriteFor reloads r's roster as a write does.
func (r *declRig) reloadAfterWriteFor(t *testing.T) {
	t.Helper()
	if err := r.s.reloadDeclaredOfficers(dbtest.AsOperator(context.Background())); err != nil {
		t.Fatal(err)
	}
}

// TestTheFormsAskForTheStarterPrompts: the New-officer wizard refuses a create
// without starter prompts in its own words, on the field, and takes one with
// them; each template starts with its own; and the edit form of an officer
// whose type was stored without them draws the field empty, refuses a save
// that leaves it so, and saves once it is filled — never blocked for good.
func TestTheFormsAskForTheStarterPrompts(t *testing.T) {
	r := newPageRig(t, declRigOpts{pods: true})
	for _, tm := range officerTemplates {
		if err := builtin.CheckStarterPrompts(mustPolicy(t, tm.Values.Starters)); err != nil {
			t.Errorf("template %s starts without valid starter prompts: %v", tm.Key, err)
		}
	}
	f := wizardForm()
	f.Del(starterPromptsField)
	rec := r.page(t, 1, http.MethodPost, "/officers/new", f)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `data-field-error="`+starterPromptsField+`"`) ||
		!strings.Contains(rec.Body.String(), htmlEsc(StarterPromptsRefused)) {
		t.Fatalf("a wizard create without starter prompts: %d\n%.1500s", rec.Code, rec.Body.String())
	}
	if rec := r.page(t, 1, http.MethodPost, "/officers/new", wizardForm()); rec.Code != http.StatusSeeOther {
		t.Fatalf("control: the wizard with them: %d %.800s", rec.Code, rec.Body.String())
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE officer_types SET policy = '{}' WHERE owner_id = 1 AND key = '`+declSlug(1, declID)+`'`)
	rec = r.page(t, 1, http.MethodGet, "/officers/"+declID+"/edit", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `name="`+starterPromptsField+`" required rows="5"`) {
		t.Fatalf("the edit form of a starter-less type: %d, field drawn %v", rec.Code, strings.Contains(rec.Body.String(), "data-starter-prompts"))
	}
	edit := url.Values{"name": {"Scout"}, "charter": {"changed"}, "runtime": {"auto"}, "mode": {"shadow"}}
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+declID+"/edit", edit); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), `data-field-error="`+starterPromptsField+`"`) {
		t.Fatalf("an edit leaving them empty: %d", rec.Code)
	}
	edit.Set(starterPromptsField, tStarterLines)
	if rec := r.page(t, 1, http.MethodPost, "/officers/"+declID+"/edit", edit); rec.Code != http.StatusSeeOther {
		t.Fatalf("an edit filling them: %d %.800s", rec.Code, rec.Body.String())
	}
	ty, err := r.store.GetType(authz.System(context.Background()), 1, declSlug(1, declID))
	if err != nil || strings.Join(builtin.StarterPrompts(ty.Policy), "\n") != tStarterLines {
		t.Fatalf("the saved type's starter prompts: %s, %v", ty.Policy, err)
	}
}

// mustPolicy is a policy carrying list as its starter prompts.
func mustPolicy(t *testing.T, list []string) json.RawMessage {
	t.Helper()
	p, err := builtin.PolicyWithStarterPrompts(nil, list)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestPostedPagesOnlyRealPostsHoweverManyOtherDraftsAreNewer: 90 shadow posts
// (would-have-sent drafts), all newer than its 25 real posts, do not hide them: the
// tab is drawn, Posted's first page is the newest 20 real posts with Show
// older posts, and that link's page is the other 5, with none. REGRESSION
// (audit 🟡2): the page read the newest 80 drafts of every kind and kept the
// posts among them, so here it said "Nothing posted yet." and hid the tab.
func TestPostedPagesOnlyRealPostsHoweverManyOtherDraftsAreNewer(t *testing.T) {
	w := newOutboundWorld(t, true)
	sess := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession})
	if _, _, err := w.ps.SetDeliverTo(sess, w.plugin.ID, ""); err != nil {
		t.Fatal(err) // unbound: only "has posted" can draw the tab
	}
	first := sentDraftOf(t, w, 1, "Real post 0")
	sys := authz.System(context.Background())
	t.Cleanup(func() {
		_, _ = w.f.pool.Exec(sys, `DELETE FROM plugin_reply_drafts WHERE officer = $1 AND body LIKE 'bulk %'`, builtinOfficerID)
	})
	// The fixture's columns, copied from the one sent post: n rows of status
	// st and kind k, each finished hours before now (i hours more for row i).
	bulk := func(n int, st, k, body string, hours int) {
		t.Helper()
		if _, err := w.f.pool.Exec(sys, `INSERT INTO plugin_reply_drafts (owner_id, agent_id, agent_name, body, expires_at, plugin_id, venue, target_kind, target_ref, officer,
				status, decided_at, approved_at, claimed_at, lease_until, finished_at, external_ref, approved_body_sha256, approved_media_sha256)
			SELECT d.owner_id, d.agent_id, d.agent_name, $2 || ' ' || g, d.expires_at, d.plugin_id, d.venue, $4, d.target_ref, d.officer,
				$3, d.decided_at, d.approved_at, CASE WHEN $3 = 'sent' THEN d.claimed_at END, CASE WHEN $3 = 'sent' THEN d.lease_until END, now() - make_interval(hours => $5 + g), CASE WHEN $3 = 'sent' THEN d.external_ref ELSE '' END,
				encode(sha256(convert_to($2 || ' ' || g, 'UTF8')), 'hex'), '{}'
			FROM plugin_reply_drafts d, generate_series(1, $6) g WHERE d.id = $1`, first, body, st, k, hours, n); err != nil {
			t.Fatalf("insert %d %s %s drafts: %v", n, st, k, err)
		}
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE plugin_reply_drafts SET finished_at = now() - interval '1000 hours' WHERE id = `+strconv.FormatInt(first, 10))
	bulk(24, "sent", "post", "bulk post", 1000) // the real posts: 25 with the first
	bulk(90, "shadow", "post", "bulk shadow", 0)
	count := func(page string) int { return strings.Count(page, `data-content-posted="`) }
	_, page := w.officerPageAt("")
	if contentTab(page) == "" {
		t.Fatal("an officer with 25 real posts under 90 newer shadow drafts has no Content tab")
	}
	posted := section(page, "officer-content-posted", `data-officer-panel="`+officerTabActivity+`"`)
	if n := count(posted); n != officerPostedPageSize || strings.Contains(posted, "bulk shadow") {
		t.Fatalf("Posted's first page draws %d posts (want %d, none a shadow draft)", n, officerPostedPageSize)
	}
	i := strings.Index(page, `data-content-posted-more`)
	if i < 0 {
		t.Fatal("25 posts and no Show older posts")
	}
	href := page[strings.LastIndex(page[:i], `href="`)+len(`href="`):]
	href = strings.ReplaceAll(href[:strings.Index(href, `"`)], "&amp;", "&")
	_, older := w.officerPageAt(strings.TrimPrefix(href, tOfficerBack))
	if n := count(older); n != 25-officerPostedPageSize || strings.Contains(older, "data-content-posted-more") || !strings.Contains(older, "bulk post 24") || strings.Contains(older, "Real post 0") {
		t.Fatalf("the older page draws %d posts (want %d, the oldest among them and not the newest, and no further link)", n, 25-officerPostedPageSize)
	}
}
