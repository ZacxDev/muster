package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// ROUND 1 OF #1430's AUDIT (chief_chat_asks.go): a held start past the
// chat's window of drawn calls, a team chief's cards, and the reads one draw
// of the chief's chat costs. Fixture strings are invented and distinct.

// TestAHoldPastTheWindowIsNeverAChatLineCard: a held start's call followed by
// more raising calls than the chat draws cards for (ui.AskCardsMax). The hold
// is drawn exactly ONCE, as the inline ask card posting to its answer route
// (pinned: no call in the window draws it) — never as the question card whose
// tap is a chat line. And a chat line naming the hold's card, the line that
// card used to send, settles nothing. RED before round 1: the old question
// card (data-owner-ask-id) was drawn at the call.
func TestAHoldPastTheWindowIsNeverAChatLineCard(t *testing.T) {
	f := newAskChatFixture(t)
	held := f.callRaw(f.chief, agentDispatchTool, hostCall("host/host-bravo/claude", "cc-window-1", false))
	hold, ok := ui.ReadOwnerCardResult(held)
	if !ok {
		t.Fatalf("agent_dispatch did not hold: %s", held)
	}
	f.seedCall(t, f.primary, "Marker hold: a start to approve.", "call_hold_w", "mcp__muster__agent_dispatch",
		ccJSON(t, hostCall("host/host-bravo/claude", "cc-window-1", false)), held)
	invite := &attention.Proposal{Approve: callInviteApprove, Tool: callInviteToolName, Subject: "mirror:1a2b3c4d-0000-4000-8000-00000000c0de",
		SubjectName: "tide-mill", Text: "it knows the sluice", InviteID: 5521, InviteCode: "cai_" + strings.Repeat("W", 43),
		InviteRecordingID: 9931, InviteExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	inv, err := f.srv.raiseCard(f.in(f.primary), f.chief, callInviteCardQuestion, proposalOptions(invite), true, "", 0, nil, invite)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= ui.AskCardsMax; i++ {
		f.seedCall(t, f.primary, "Window filler "+strconv.Itoa(i)+".", "call_fill_"+strconv.Itoa(i), "mcp__muster__call_invite", `{}`,
			ccJSON(t, map[string]any{"status": callInviteAwaitingApproval, "ask_id": inv.ID}))
	}
	page := f.chat(t, f.primary, true)
	id := strconv.FormatInt(hold, 10)
	if n := strings.Count(page, `data-ask-card-row="`+id+`"`); n != 1 {
		t.Fatalf("the hold is drawn %d times; want exactly once", n)
	}
	if strings.Contains(page, `data-owner-ask-id="`+id+`"`) {
		t.Fatal("the hold is drawn as a question card whose tap is a chat line")
	}
	if _, _, action := ccParts(ccCard(page, hold)); action != "/attention/asks/"+id+"/answer" {
		t.Fatalf("the hold's card posts to %q, not its answer route", action)
	}
	if ccCard(ccPin(page), hold) == "" {
		t.Error("the hold past the window is not in the pin")
	}
	// The line the old card sent, naming the hold: nothing is settled.
	f.srv.askerAddressedCard(f.asOwner, callerOfAgent(f.chief).asker, "Approve and start", hold)
	if a := f.askStatus(t, hold); a.Status != attention.Open {
		t.Fatalf("a chat line settled the hold's card: %+v %q", a.Status, a.Answer)
	}
}

// TestATeamChiefsCardIsAnsweredByAMemberAsOnTheAsksPage: the team chief's
// call invite card is the TEAM's ask. Its operator reads it in the chief's
// chat with its controls and answers it there through the answer route — the
// Asks list's two rules (readerMayRead, teamWatcherOf); a viewer of the team
// reads it with no control; someone in no team sees nothing. RED before
// round 1: no member saw the card (askHasPage: the viewer's own asks only).
func TestATeamChiefsCardIsAnsweredByAMemberAsOnTheAsksPage(t *testing.T) {
	td := newTeamDispatchWorld(t)
	w := td.w
	st := agents.NewPG(w.pool)
	invite := &attention.Proposal{Approve: callInviteApprove, Tool: callInviteToolName, Subject: "mirror:2b3c4d5e-0000-4000-8000-0000000team",
		SubjectName: "reed-bank", Text: "it holds the map", InviteID: 6631, InviteCode: "cai_" + strings.Repeat("T", 43),
		InviteRecordingID: 7741, InviteExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	card, err := w.srv.raiseCard(withTurnSession(td.teamCtx, td.session.SessionKey), td.chief, callInviteCardQuestion, proposalOptions(invite), true, "", 0, nil, invite)
	if err != nil {
		t.Fatal(err)
	}
	if card.Owner != td.team {
		t.Fatalf("fixture: the card is owned by %d; want the team %d", card.Owner, td.team)
	}
	for _, m := range []agents.ChatMessage{
		{Role: "assistant", Kind: "tool_call", ToolID: "call_team_inv", ToolName: "mcp__muster__call_invite", Content: `{}`},
		{Role: "assistant", Kind: "tool_result", ToolID: "call_team_inv", ToolName: "mcp__muster__call_invite", ToolOK: true,
			Content: ccJSON(t, map[string]any{"status": callInviteAwaitingApproval, "ask_id": card.ID})},
	} {
		m.AgentID, m.SessionID = td.chief.ID, td.session.ID
		if _, err := st.AddChatMessage(td.teamCtx, m); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := st.ListChatMessages(td.teamCtx, td.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	chatAs := func(uid int64) string {
		v := ui.AgentDetailView{Name: td.chief.Name, Status: "running", Messages: chatLinesOf(msgs)}
		w.srv.withChatLogLive(td.personCtx(uid, authz.ViaSession, true), &v, td.session)
		body, _, err := ui.ChatLogBody(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	id := strconv.FormatInt(card.ID, 10)
	// The operator: the card, its two buttons, the answer route.
	row := ccCard(chatAs(w.b.uid), card.ID)
	title, options, action := ccParts(row)
	if title != callInviteCardQuestion || strings.Join(options, "|") != "Invite to the call|Don't invite" || action != "/attention/asks/"+id+"/answer" {
		t.Fatalf("the operator's card: %q %q %q\n%s", title, options, action, row)
	}
	// A viewer of the team: the card, read-only.
	if vrow := ccCard(chatAs(td.v.uid), card.ID); vrow == "" || strings.Contains(vrow, "<form") {
		t.Errorf("the viewer's card (want drawn, no control):\n%s", vrow)
	}
	// Someone in no team: nothing.
	if out := chatAs(td.n.uid); ccCard(out, card.ID) != "" || strings.Contains(out, callInviteCardQuestion) {
		t.Error("an outsider sees the team's card")
	}
	// The operator answers it from the chat, through the answer route's own
	// handler, as the Asks list's card posts it.
	r := httptest.NewRequest(http.MethodPost, action, strings.NewReader(url.Values{"option": {"Don't invite"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	r.Header.Set(ui.AsksCardHeader, "1")
	r.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	w.srv.handleAttentionAnswerForm(rec, r.WithContext(td.personCtx(w.b.uid, authz.ViaSession, true)))
	if rec.Code/100 != 2 {
		t.Fatalf("the operator's answer: %d %s", rec.Code, rec.Body)
	}
	a, err := w.srv.ext.Attention.Get(w.srv.attentionPrincipal(context.Background(), td.team), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != attention.Answered || a.Answer != "Don't invite" || a.AnsweredByUser != w.b.uid {
		t.Fatalf("the team's card after the operator's answer: %+v %q by %d", a.Status, a.Answer, a.AnsweredByUser)
	}
}

// countingTracer counts the statements a pool sends on behalf of a context
// marked countedKey: one draw's, never a background goroutine's (a raised
// ask's push, say) that happens to run meanwhile.
type countingTracer struct{ n atomic.Int64 }

type countedKey struct{}

func (c *countingTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if ctx.Value(countedKey{}) != nil {
		c.n.Add(1)
	}
	return ctx
}
func (c *countingTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestTheChiefsChatReadsItsCardsInConstantQueries: one draw of the chief's
// chat with N raising calls (call invites and approval-shaped cards) and N
// pinned asks sends the same number of statements for N = 2 as for N = 10:
// every card's ask, proposal, rule, page link and hold is one set read over
// the drawn asks (ask_card_facts.go). The same holds for a side chat, which
// pins the primary's open asks as well as those asked in no chat
// (chiefPinnedAsks). The statements are counted on the
// pool every store of the draw reads through; the positive control is that
// the count is not zero.
func TestTheChiefsChatReadsItsCardsInConstantQueries(t *testing.T) {
	f := newAskChatFixture(t)
	tr := &countingTracer{}
	cfg := f.pool.Config()
	cfg.ConnConfig.Tracer = tr
	traced, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(traced.Close)
	p := plugins.NewPG(traced)
	f.srv.ext.Attention, f.srv.ext.Plugins, f.srv.ext.ChiefDispatch = attention.NewPG(traced), p, p
	f.srv.ext.Agents, f.srv.ext.Pages = agents.NewPG(traced), pages.NewPG(traced)
	f.st = agents.NewPG(traced)

	// A side chat, which pins every ask of the chief's its calls do not draw
	// (chiefPinnedAsks): the primary's, and those asked in no chat.
	side, err := f.st.CreateSession(f.asOwner, f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}

	added := 0
	grow := func(to int) {
		for ; added < to; added++ {
			i := strconv.Itoa(added)
			opts := []string{"Invite to the call", "Don't invite"}
			if added%2 == 1 {
				opts = []string{"Approve and start", "Don't start"} // the hold read's shape
			}
			// One raised at a call in each chat: drawn at its call there,
			// pinned in the other.
			for _, sess := range []agents.ChatSession{f.primary, side} {
				raised, err := f.srv.raiseCard(f.in(sess), f.chief, "Card "+i+" in "+sess.SessionKey+" for the count?", opts, true, "", 0, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				f.seedCall(t, sess, "Count marker "+i+".", "call_count_"+i, "mcp__muster__call_invite", `{}`,
					ccJSON(t, map[string]any{"status": callInviteAwaitingApproval, "ask_id": raised.ID}))
			}
			// A pinned one in both: the chief's, asked in no chat.
			if _, err := f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: callerOfAgent(f.chief).asker,
				Question: "Pinned " + i + " for the count?", Options: opts, OwnerCard: true}); err != nil {
				t.Fatal(err)
			}
		}
	}
	draw := func(sess agents.ChatSession, n int) (int64, string) {
		grow(n)
		msgs, err := f.st.ListChatMessages(f.asOwner, sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		v := ui.AgentDetailView{Name: f.chief.Name, Status: "running", Messages: chatLinesOf(msgs)}
		before := tr.n.Load()
		f.srv.withChatLogLive(context.WithValue(f.asOwner, countedKey{}, true), &v, sess)
		used := tr.n.Load() - before
		body, _, err := ui.ChatLogBody(v)
		if err != nil {
			t.Fatal(err)
		}
		return used, string(body)
	}
	// Both chats at N=2, then both at N=10 (grow adds to both at once).
	pSmall, pPage2 := draw(f.primary, 2)
	sSmall, sPage2 := draw(side, 2)
	pLarge, pPage10 := draw(f.primary, 10)
	sLarge, sPage10 := draw(side, 10)
	for _, c := range []struct {
		name         string
		small, large int64
		page2, page  string
	}{{"primary", pSmall, pLarge, pPage2, pPage10}, {"side chat", sSmall, sLarge, sPage2, sPage10}} {
		if c.small == 0 {
			t.Fatalf("%s: instrument check: no statement was counted", c.name)
		}
		// Control: each draw draws N cards at its calls and 2N pinned (the
		// other chat's N and the N asked in no chat).
		if got, got2 := strings.Count(c.page, `data-ask-card-row="`), strings.Count(c.page2, `data-ask-card-row="`); got != 30 || got2 != 6 {
			t.Fatalf("%s: control: %d cards drawn at N=10 (want 30), %d at N=2 (want 6)", c.name, got, got2)
		}
		if got, got2 := len(pinnedIDs(c.page)), len(pinnedIDs(c.page2)); got != 20 || got2 != 4 {
			t.Fatalf("%s: control: %d pinned at N=10 (want 20), %d at N=2 (want 4)", c.name, got, got2)
		}
		t.Logf("%s: statements for one draw of the chief's chat: %d at N=2, %d at N=10", c.name, c.small, c.large)
		if c.large != c.small {
			t.Errorf("%s: a draw sends %d statements at N=2 and %d at N=10: the card reads grow with N", c.name, c.small, c.large)
		}
	}
}

// TestOnlyAGatedToolsResultNamesAStepUpCard: the host step-up gate's result
// shape names a card only on a tool of the gate's ledger (hostStepUpTools);
// any other tool's output spelling the same JSON names nothing.
func TestOnlyAGatedToolsResultNamesAStepUpCard(t *testing.T) {
	out := `{"status":"awaiting_owner_confirmation","card":4242}`
	if id, stepUp, _, ok := raisedAskOf("mcp__muster__"+attentionAnswerTool, out); !ok || !stepUp || id != 4242 {
		t.Fatalf("a gated tool's result: %d %v %v", id, stepUp, ok)
	}
	for _, tool := range []string{"mcp__muster__fleet_list", "mcp__other__attention_answer", "Bash"} {
		if id, _, _, ok := raisedAskOf(tool, out); ok {
			t.Errorf("%s's output named card %d", tool, id)
		}
	}
}

// TestTheViewsChiefStripDrawsNoRaisedCardAndNoPin: the session view's chief
// strip is a compact chat fixed above the view's composer, and the view
// draws its own proposal card whole. A card drawn there again (the end or
// succession proposal's) grew the strip over the view's own card and took
// its taps (e2e chief-end-session, chief-succession), so the strip draws no
// raised card and no pin. The control: the same rows on the page surface.
func TestTheViewsChiefStripDrawsNoRaisedCardAndNoPin(t *testing.T) {
	f := newAskChatFixture(t)
	invite := &attention.Proposal{Approve: callInviteApprove, Tool: callInviteToolName, Subject: "mirror:3c4d5e6f-0000-4000-8000-00000000a7e1",
		SubjectName: "weir-gate", Text: "it drew the plan", InviteID: 7741, InviteCode: "cai_" + strings.Repeat("S", 43),
		InviteRecordingID: 8851, InviteExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	inv, err := f.srv.raiseCard(f.in(f.primary), f.chief, callInviteCardQuestion, proposalOptions(invite), true, "", 0, nil, invite)
	if err != nil {
		t.Fatal(err)
	}
	f.seedCall(t, f.primary, "Strip marker.", "call_strip", "mcp__muster__call_invite", `{}`,
		ccJSON(t, map[string]any{"status": callInviteAwaitingApproval, "ask_id": inv.ID}))
	if _, err := f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: callerOfAgent(f.chief).asker,
		Question: "Pinned for the strip?", Options: []string{"Strip yes"}, OwnerCard: true}); err != nil {
		t.Fatal(err)
	}
	msgs, err := f.st.ListChatMessages(f.asOwner, f.primary.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		surface ui.ChatSurface
		cards   bool
	}{{ui.ChatSurfaceViewStrip, false}, {"", true}} {
		v := ui.AgentDetailView{Name: f.chief.Name, Status: "running", Messages: chatLinesOf(msgs), Surface: c.surface}
		f.srv.withChatLogLive(f.asOwner, &v, f.primary)
		if got := len(v.AskCards) > 0 && len(v.PinnedAsks) > 0; got != c.cards || (!c.cards && (len(v.AskCards) > 0 || len(v.PinnedAsks) > 0)) {
			t.Errorf("surface %q: raised cards %d, pinned %d; want both %v", c.surface, len(v.AskCards), len(v.PinnedAsks), c.cards)
		}
	}
}
