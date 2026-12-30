package api

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// EVERY ASK THE CHIEF RAISES IS ANSWERABLE IN ITS CHAT (chief_chat_asks.go),
// over a real Postgres. An operator report: the chief requested a call invite
// and said muster was waiting for the owner's approval, and the approval was
// on the Asks page alone; its chat drew no ask card at all. And asks raised
// in a primary that rolled over to a fresh one stayed in the old chat.
//
// Every fixture string is invented and pairwise distinct (questions, options,
// marker lines), so a card drawn at the wrong call, or with another ask's
// words, is seen.

// askChatFixture is a hostFixture (a chief that can hold a start, route a
// task and raise cards) with a primary chat of record.
type askChatFixture struct {
	*hostFixture
	st      *agents.PGStore
	primary agents.ChatSession
}

func newAskChatFixture(t *testing.T) *askChatFixture {
	t.Helper()
	f := &askChatFixture{hostFixture: newHostFixture(t)}
	f.st = agents.NewPG(f.pool)
	var err error
	if f.primary, err = f.st.CreateSession(f.asOwner, f.chief.ID, f.chief.Name); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetDefaultSession(f.asOwner, f.chief.ID, f.primary.ID); err != nil {
		t.Fatal(err)
	}
	if f.primary, err = f.st.DefaultSession(f.asOwner, f.chief.ID, f.chief.Name); err != nil || !f.primary.IsDefault {
		t.Fatalf("control: the fixture's primary is not the chief's default chat (%+v, %v)", f.primary, err)
	}
	if _, chief, err := f.srv.agentIsChief(f.asOwner, f.chief.ID); err != nil || !chief {
		t.Fatalf("control: the fixture's chief is not the chief (%v)", err)
	}
	return f
}

// in is ctx as a turn of the chief's in chat sess: what raiseCard records as
// the chat a card was asked in (turnSessionOf).
func (f *askChatFixture) in(sess agents.ChatSession) context.Context {
	return withTurnSession(f.asOwner, sess.SessionKey)
}

// seedCall stores, in chat sess, the assistant's line marker, then tool's
// call (args) and its result (out), as a turn stores them.
func (f *askChatFixture) seedCall(t *testing.T, sess agents.ChatSession, marker, toolID, tool, args, out string) {
	t.Helper()
	for _, m := range []agents.ChatMessage{
		{Role: "assistant", Content: marker},
		{Role: "assistant", Kind: "tool_call", ToolID: toolID, ToolName: tool, Content: args},
		{Role: "assistant", Kind: "tool_result", ToolID: toolID, ToolName: tool, ToolOK: true, Content: out},
	} {
		m.AgentID, m.SessionID = f.chief.ID, sess.ID
		if _, err := f.st.AddChatMessage(f.asOwner, m); err != nil {
			t.Fatal(err)
		}
	}
}

// chat is chat sess's #chat-log as the owner reads it (fresh: a sign-in
// from just now), through withChatLogLive — every renderer's composer.
func (f *askChatFixture) chat(t *testing.T, sess agents.ChatSession, fresh bool) string {
	t.Helper()
	msgs, err := f.st.ListChatMessages(f.asOwner, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := f.asOwner
	if fresh {
		ctx = stepup.WithAuthTime(ctx, time.Now())
	}
	v := ui.AgentDetailView{Name: f.chief.Name, Status: "running", Messages: chatLinesOf(msgs)}
	f.srv.withChatLogLive(ctx, &v, sess)
	body, _, err := ui.ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// answerFromCard posts answer (an option button's value) as an inline card's
// script posts it (ui askCardJS: HX-Request and the card header) to the
// card's form action, through the answer route's own handler, as the owner's
// signed-in browser (fresh: a sign-in from just now).
func (f *askChatFixture) answerFromCard(t *testing.T, action, option string, fresh bool) *httptest.ResponseRecorder {
	t.Helper()
	m := regexp.MustCompile(`^/asks/asks/([0-9]+)/answer$`).FindStringSubmatch(action)
	if m == nil {
		t.Fatalf("the card's form posts to %q, not the answer route", action)
	}
	r := httptest.NewRequest(http.MethodPost, action, strings.NewReader(url.Values{"option": {option}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	r.Header.Set(ui.AsksCardHeader, "1")
	r.SetPathValue("id", m[1])
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleMember, Via: authz.ViaSession})
	if fresh {
		ctx = stepup.WithAuthTime(ctx, time.Now())
	}
	w := httptest.NewRecorder()
	f.srv.handleAttentionAnswerForm(w, r.WithContext(ctx))
	return w
}

// ccCard is ask id's inline card row in page (its card and its form), "" when
// the page draws none.
func ccCard(page string, id int64) string {
	i := strings.Index(page, `data-ask-card-row="`+strconv.FormatInt(id, 10)+`"`)
	if i < 0 {
		return ""
	}
	rest := page[i:]
	// Up to the next row, then up to this row's own form's end.
	if j := strings.Index(rest[1:], "data-ask-card-row="); j >= 0 {
		rest = rest[:j+1]
	}
	if j := strings.Index(rest, "</form>"); j >= 0 {
		return rest[:j+len("</form>")]
	}
	return rest
}

var (
	ccTitleRe  = regexp.MustCompile(`data-ask-card-title=""[^>]*>([^<]*)<`)
	ccOptionRe = regexp.MustCompile(`name="option" value="([^"]*)" data-ask-card-option=""`)
	ccActionRe = regexp.MustCompile(`<form id="akf-[0-9]+" method="post" action="([^"]+)"`)
)

// ccParts is a card row's title, its option buttons and its form's action.
func ccParts(row string) (title string, options []string, action string) {
	if m := ccTitleRe.FindStringSubmatch(row); m != nil {
		title = html.UnescapeString(m[1])
	}
	for _, m := range ccOptionRe.FindAllStringSubmatch(row, -1) {
		options = append(options, html.UnescapeString(m[1]))
	}
	if m := ccActionRe.FindStringSubmatch(row); m != nil {
		action = html.UnescapeString(m[1])
	}
	return title, options, action
}

// ccBetween reports whether ask id's card is drawn after marker before and
// before marker after ("" for the end): at the call between them.
func ccBetween(page string, id int64, before, after string) bool {
	c := strings.Index(page, `data-ask-card-row="`+strconv.FormatInt(id, 10)+`"`)
	b := strings.Index(page, before)
	if c < 0 || b < 0 || c < b {
		return false
	}
	if after == "" {
		return true
	}
	a := strings.Index(page, after)
	return a > c
}

func ccJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestEveryAskTheChiefRaisesIsACardAtItsCall: one chat in which the chief
// raised one ask of every kind — a call invite, a "Task #N needs you" card, a
// question proposing a route, a page share, a held start (an approval card)
// and a plain question. Each is drawn under the call that raised it, with its
// literal question and options, its form posting to the ask's own answer
// route; the plain question stays the ask_owner card. RED at origin/main: no
// card but the plain question's (the chat drew ask_owner and attention_ask
// alone, and a held start as the question card answered by a chat line).
func TestEveryAskTheChiefRaisesIsACardAtItsCall(t *testing.T) {
	f := newAskChatFixture(t)
	ctx := f.in(f.primary)

	// A call invite HQ did not vouch for: its approval card, as
	// raiseCallInviteCard files it.
	invite := &attention.Proposal{Approve: callInviteApprove, Tool: callInviteToolName, Subject: "mirror:0f6c2a51-6b0e-4c55-9f7e-1d2c3b4a5e60",
		SubjectName: "harbor-lights", Text: "it wrote the export job", InviteID: 4411, InviteCode: "cai_" + strings.Repeat("Q", 43),
		InviteRecordingID: 8812, InviteExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	inv, err := f.srv.raiseCard(ctx, f.chief, callInviteCardQuestion, proposalOptions(invite), true, "", 0, nil, invite)
	if err != nil {
		t.Fatal(err)
	}
	f.seedCall(t, f.primary, "Marker one: pulling the export session in.", "call_inv", "mcp__muster__call_invite",
		`{"session":"mirror:0f6c2a51-6b0e-4c55-9f7e-1d2c3b4a5e60","invite_id":4411,"invite_code":"cai_x","reason":"it wrote the export job"}`,
		ccJSON(t, map[string]any{"status": callInviteAwaitingApproval, "ask_id": inv.ID, "say": "That needs my owner's approval first; I've asked them."}))

	// A task's card, by the tool itself: its real result is stored.
	n := f.task(t, "Lantern queue stalls")
	out := f.call(f.chief, taskRouteAttentionTool, map[string]any{"task_id": n.ID, "note": "which runtime?"})
	var routed struct {
		ID int64 `json:"id"`
	}
	if json.Unmarshal([]byte(out), &routed) != nil || routed.ID <= 0 {
		t.Fatalf("task_route_attention: %s", out)
	}
	f.seedCall(t, f.primary, "Marker two: the task needs you.", "call_task", "mcp__muster__task_route_attention",
		ccJSON(t, map[string]any{"task_id": n.ID, "note": "which runtime?"}), out)

	// A question proposing a route (ask_owner's proposes).
	route := &attention.Proposal{Approve: proposalApprove, Tool: routeToSessionToolName, Subject: "mirror:7d1e9c40-2a3b-4c5d-8e6f-0a1b2c3d4e5f",
		SubjectName: "copper-kettle", Text: "Rebase onto the release branch."}
	prop, err := f.srv.raiseCard(ctx, f.chief, "Send the rebase note to copper-kettle?", proposalOptions(route), true, "", 0, nil, route)
	if err != nil {
		t.Fatal(err)
	}
	f.seedCall(t, f.primary, "Marker three: a route to approve.", "call_route", "mcp__muster__ask_owner",
		`{"question":"Send the rebase note to copper-kettle?","proposes":{"tool":"route_to_session","subject":"mirror:7d1e9c40-2a3b-4c5d-8e6f-0a1b2c3d4e5f","text":"Rebase onto the release branch."}}`,
		ccJSON(t, map[string]any{"asked": true, "ask_id": prop.ID}))

	// A page share's card, by the tools themselves: a page, then its link.
	// (Its page goes with its owner: newMember's cleanup.)
	f.srv.ext.Pages = pages.NewPG(f.pool)
	created := f.callRaw(f.chief, pageCreateTool, map[string]any{"title": "Orchard rota", "blocks": []map[string]any{{"type": "markdown", "text": "Rota."}}})
	var pg struct {
		ID int64 `json:"page_id"`
	}
	if json.Unmarshal([]byte(created), &pg) != nil || pg.ID <= 0 {
		t.Fatalf("page_create: %s", created)
	}
	shared := f.callRaw(f.chief, pageShareRequestTool, map[string]any{"page_id": pg.ID, "reason": "for the rota"})
	var share struct {
		ID int64 `json:"ask_id"`
	}
	if json.Unmarshal([]byte(shared), &share) != nil || share.ID <= 0 {
		t.Fatalf("page_share_request: %s", shared)
	}
	f.seedCall(t, f.primary, "Marker four: a link to approve.", "call_share", "mcp__muster__page_share_request",
		ccJSON(t, map[string]any{"page_id": pg.ID, "reason": "for the rota"}), shared)

	// A held start: an approval card, by the tool itself (owner_asked false).
	held := f.callRaw(f.chief, agentDispatchTool, hostCall("host/host-bravo/claude", "cc-held-1", false))
	hold, ok := ui.ReadOwnerCardResult(held)
	if !ok || !strings.Contains(held, `"held":true`) {
		t.Fatalf("agent_dispatch did not hold: %s", held)
	}
	f.seedCall(t, f.primary, "Marker five: a start to approve.", "call_hold", "mcp__muster__agent_dispatch",
		ccJSON(t, hostCall("host/host-bravo/claude", "cc-held-1", false)), held)

	// A plain question (ask_owner): its own card, as before — asked after
	// the owner's typed line (#496's one card per answer: the route question
	// above, an ask_owner call too, would shadow it otherwise).
	typed := agents.ChatMessage{AgentID: f.chief.ID, SessionID: f.primary.ID, Role: "user", Content: "And the tides?", TypedBy: f.owner}
	if _, err := f.st.AddChatMessage(f.asOwner, typed); err != nil {
		t.Fatal(err)
	}
	plain := f.srv.toolAskOwner(ctx, f.chief, `{"question":"Which tide table?","options":[{"label":"Spring"},{"label":"Neap"}]}`)
	plainID, ok := ui.ReadOwnerCardResult(plain)
	if !ok {
		t.Fatalf("ask_owner: %s", plain)
	}
	f.seedCall(t, f.primary, "Marker six: a plain question.", "call_plain", "mcp__muster__ask_owner",
		`{"question":"Which tide table?","options":[{"label":"Spring"},{"label":"Neap"}]}`, plain)

	page := f.chat(t, f.primary, true)
	for _, c := range []struct {
		name          string
		id            int64
		before, after string
		title         string
		options       []string
	}{
		{"call invite", inv.ID, "Marker one", "Marker two",
			"Not confirmed as asked by you: your chief wants to pull one of your sessions into the HQ call. Invite it?",
			[]string{"Invite to the call", "Don't invite"}},
		{"task card", routed.ID, "Marker two", "Marker three", "Task #" + strconv.FormatInt(n.ID, 10) + " needs you: Lantern queue stalls",
			[]string{"Start a new agent on OpenRouter", "Start a new agent on Claude Code"}},
		{"route proposal", prop.ID, "Marker three", "Marker four", "Send the rebase note to copper-kettle?", []string{"Send this text", "Don't send"}},
		// Its question is one long line, cut on the card: its head, literally.
		{"page share", share.ID, "Marker four", "Marker five", "Share the page “Orchard rota”? …", []string{"Approve link", "Not now"}},
		{"dispatch hold", hold, "Marker five", "Marker six",
			approvalCardLead,
			[]string{"Approve and start", "Change repo", "Don't start"}},
	} {
		row := ccCard(page, c.id)
		if row == "" {
			t.Errorf("%s: no card for ask %d in the chat", c.name, c.id)
			continue
		}
		if !ccBetween(page, c.id, c.before, c.after) {
			t.Errorf("%s: the card is not drawn at its call (between %q and %q)", c.name, c.before, c.after)
		}
		title, options, action := ccParts(row)
		titleOK := title == c.title
		if head, cut := strings.CutSuffix(c.title, " …"); cut {
			titleOK = strings.HasPrefix(title, head+" ") && strings.HasSuffix(title, "…")
		}
		if !titleOK || strings.Join(options, "|") != strings.Join(c.options, "|") {
			t.Errorf("%s: the card reads %q %q\nwant %q %q", c.name, title, options, c.title, c.options)
		}
		if want := "/asks/asks/" + strconv.FormatInt(c.id, 10) + "/answer"; action != want {
			t.Errorf("%s: the card posts to %q, want the ask's answer route %q", c.name, action, want)
		}
		if !strings.Contains(row, `href="/asks/asks/`+strconv.FormatInt(c.id, 10)+`" hx-boost="false" data-ask-card-details=""`) {
			t.Errorf("%s: no Details link to the ask's page:\n%s", c.name, row)
		}
	}
	// The plain question: the ask_owner card, naming its stored ask, its
	// buttons the chat's own.
	if !strings.Contains(page, `data-owner-ask-state="waiting" data-tool-id="call_plain" data-owner-ask-id="`+strconv.FormatInt(plainID, 10)+`"`) ||
		!strings.Contains(page, `data-owner-ask-pick="Spring"`) || !strings.Contains(page, `data-owner-ask-pick="Neap"`) {
		t.Errorf("the plain question is not its ask_owner card:\n%s", page)
	}
	if ccCard(page, plainID) != "" {
		t.Error("the plain question is drawn twice (its own card and an inline ask card)")
	}
	// And none is drawn a second time at the chat's end.
	if i := strings.Index(page, `id="`+ui.TurnAsksID+`"`); i < 0 || askRows(page[i:]) != "" {
		t.Errorf("a chat drawing every ask at its call draws some at its end too:\n%s", page)
	}
}

// TestAnAnswerFromTheChatIsTheAnswerRoutes: a card's answer goes through the
// answer route's own handler, with its checks. The held start's approval card
// asks for a fresh sign-in on its form (its dialog's sentence), and its
// handler refuses a stale one with the step-up header the card's script
// confirms on; the same answer on a fresh sign-in is recorded through the
// browser door, and the card is drawn answered. The task card's option is
// recorded as the ask's answer. RED at origin/main: no such card.
func TestAnAnswerFromTheChatIsTheAnswerRoutes(t *testing.T) {
	f := newAskChatFixture(t)
	held := f.callRaw(f.chief, agentDispatchTool, hostCall("host/host-charlie/claude", "cc-held-2", false))
	hold, ok := ui.ReadOwnerCardResult(held)
	if !ok {
		t.Fatalf("agent_dispatch did not hold: %s", held)
	}
	f.seedCall(t, f.primary, "Marker seven: approve this start.", "call_hold2", "mcp__muster__agent_dispatch",
		ccJSON(t, hostCall("host/host-charlie/claude", "cc-held-2", false)), held)
	n := f.task(t, "Brass gauge drift")
	out := f.call(f.chief, taskRouteAttentionTool, map[string]any{"task_id": n.ID, "note": "who takes it?"})
	var routed struct {
		ID int64 `json:"id"`
	}
	if json.Unmarshal([]byte(out), &routed) != nil || routed.ID <= 0 {
		t.Fatalf("task_route_attention: %s", out)
	}
	f.seedCall(t, f.primary, "Marker eight: the gauge task.", "call_task2", "mcp__muster__task_route_attention",
		ccJSON(t, map[string]any{"task_id": n.ID, "note": "who takes it?"}), out)

	page := f.chat(t, f.primary, false)
	row := ccCard(page, hold)
	_, _, action := ccParts(row)
	if !strings.Contains(row, `data-ask-card-step-up-why="`+html.EscapeString(DispatchCardStepUpWhy())+`"`) {
		t.Fatalf("the approval card's form does not ask for a fresh sign-in:\n%s", row)
	}
	// Stale: the route's own refusal, with the header the card confirms on.
	w := f.answerFromCard(t, action, "Don't start", false)
	if w.Code != http.StatusForbidden || w.Header().Get("X-Muster-Step-Up") == "" {
		t.Fatalf("a stale answer: %d %q %s; want 403 with X-Muster-Step-Up", w.Code, w.Header().Get("X-Muster-Step-Up"), w.Body)
	}
	if a := f.askStatus(t, hold); a.Status != attention.Open {
		t.Fatalf("a refused answer settled the card: %+v", a.Status)
	}
	// Fresh: recorded, through the owner's browser.
	if w := f.answerFromCard(t, action, "Don't start", true); w.Code/100 != 2 {
		t.Fatalf("a fresh answer: %d %s", w.Code, w.Body)
	}
	a := f.askStatus(t, hold)
	if a.Status != attention.Answered || a.Answer != "Don't start" || a.AnsweredVia.Via != attention.ViaBrowser {
		t.Fatalf("the approval card after the chat's answer: %+v %q via %q", a.Status, a.Answer, a.AnsweredVia.Via)
	}
	if again := ccCard(f.chat(t, f.primary, true), hold); !strings.Contains(again, `data-ask-card="answered"`) || strings.Contains(again, "<form") {
		t.Errorf("the card is not drawn answered:\n%s", again)
	}
	// The task card: its option, recorded as the answer.
	_, options, taskAction := ccParts(ccCard(page, routed.ID))
	if len(options) == 0 {
		t.Fatalf("the task card has no options")
	}
	if w := f.answerFromCard(t, taskAction, options[1], true); w.Code/100 != 2 {
		t.Fatalf("the task card's answer: %d %s", w.Code, w.Body)
	}
	if a := f.askStatus(t, routed.ID); a.Status != attention.Answered || a.Answer != "Start a new agent on Claude Code" {
		t.Fatalf("the task card after the chat's answer: %+v %q", a.Status, a.Answer)
	}
}

// askStatus is ask id as the owner reads it now.
func (f *askChatFixture) askStatus(t *testing.T, id int64) attention.Ask {
	t.Helper()
	a, err := f.srv.ext.Attention.Get(f.asOwner, id)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// TestAnEarlierPrimarysAskStaysInItsChat: the chief asked in its primary, then
// a fresh primary replaced it. The new primary draws neither that ask nor a
// live side chat's; each is drawn, answerable, at the end of the chat that
// asked it, and an answered one nowhere. And an ask of another owner's, or of
// another agent's, named by a call's result, is drawn nowhere.
func TestAnEarlierPrimarysAskStaysInItsChat(t *testing.T) {
	f := newAskChatFixture(t)
	old := f.primary
	side, err := f.st.CreateSession(f.asOwner, f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(sess agents.ChatSession, q string, opts ...string) attention.Ask {
		a, err := f.srv.raiseCard(f.in(sess), f.chief, q, opts, false, "", 0, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	carried := ask(old, "Keep the night build on?", "Keep it", "Turn it off")
	sided := ask(side, "Rename the ferry board?", "Rename", "Leave it")
	done := ask(old, "Archive the old harbor notes?", "Archive", "Keep")
	if _, err := f.srv.answerAsk(stepup.WithAuthTime(f.asOwner, time.Now()), done.ID, "Archive"); err != nil {
		t.Fatal(err)
	}
	// The rollover: the old primary archived, a fresh one the default.
	cs, ok := f.srv.chiefChatStore()
	if !ok {
		t.Fatal("control: no chief chat store")
	}
	_, fresh, err := cs.FreshPrimary(f.asOwner, f.chief.ID, old.ID, f.chief.Name, agents.SessionRuntimeLegacy, "")
	if err != nil {
		t.Fatal(err)
	}
	if fresh, err = f.st.DefaultSession(f.asOwner, f.chief.ID, f.chief.Name); err != nil || !fresh.IsDefault {
		t.Fatalf("control: the fresh primary is not the default (%v)", err)
	}

	// Another owner's ask, named by a call's result in the new primary.
	other := f.newMember(t)
	theirs, err := f.srv.ext.Attention.Create(f.as(other), attention.New{Asker: attention.Asker{System: true, Label: "muster"},
		Question: "Another owner's question about the mill?", Options: []string{"Mill yes"}})
	if err != nil {
		t.Fatal(err)
	}
	f.seedCall(t, fresh, "Marker nine: a forged name.", "call_forged", "mcp__muster__call_invite", `{}`,
		ccJSON(t, map[string]any{"status": callInviteAwaitingApproval, "ask_id": theirs.ID}))
	// The owner's OWN ask, but another agent's (the worker's), named the same
	// way: the chief's chat draws only the chief's.
	workers, err := f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: callerOfAgent(f.worker).asker,
		Question: "The worker's question about the sluice?", Options: []string{"Sluice yes"}})
	if err != nil {
		t.Fatal(err)
	}
	f.seedCall(t, fresh, "Marker ten: another agent's ask.", "call_worker", "mcp__muster__task_route_attention", `{}`,
		ccJSON(t, map[string]any{"id": workers.ID, "status": "pending"}))

	page := f.chat(t, fresh, true)
	if got := askRows(page); got != "" {
		t.Errorf("the new primary draws asks %q; none was raised in it", got)
	}
	if strings.Contains(page, "Another owner") || strings.Contains(page, "sluice") {
		t.Error("another owner's or another agent's ask is drawn in the chief's chat")
	}
	for _, c := range []struct {
		name string
		sess agents.ChatSession
		// The old primary's answered one is drawn too, answered: no reply of
		// its chat is stored since (turnAskOf).
		want []attention.Ask
	}{{"the old primary", old, []attention.Ask{carried, done}}, {"the side chat", side, []attention.Ask{sided}}} {
		var ids []string
		for _, a := range c.want {
			ids = append(ids, strconv.FormatInt(a.ID, 10))
		}
		if got, want := askRows(f.chat(t, c.sess, true)), strings.Join(ids, ","); got != want {
			t.Errorf("%s draws asks %q, want its own %s", c.name, got, want)
		}
	}
	// Answered there, through the answer route, it leaves.
	_, _, action := ccParts(ccCard(f.chat(t, old, true), carried.ID))
	if w := f.answerFromCard(t, action, "Turn it off", true); w.Code/100 != 2 {
		t.Fatalf("the card's answer: %d %s", w.Code, w.Body)
	}
	if a := f.askStatus(t, carried.ID); a.Status != attention.Answered || a.Answer != "Turn it off" || a.AnsweredVia.Via != attention.ViaBrowser {
		t.Fatalf("the ask after its answer: %+v %q", a.Status, a.Answer)
	}
	if got := f.slotRead(t, old); strings.Contains(got, `<form`) {
		t.Errorf("the answered ask can still be answered in its chat:\n%s", got)
	}
}
