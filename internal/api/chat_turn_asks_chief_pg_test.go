package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// EVERY CARD THE CHIEF ITSELF RAISES NAMES THE CHAT IT WAS ASKED IN, so that
// chat draws it even when the call's stored result names nothing
// (chiefAskedSession; chat_turn_asks.go chiefHeldAsk), over a real Postgres.
// A gateway-route chief's results are stored EMPTY: its page share's and its
// task's cards, filed with no chat, were the pin's alone.

// gwSeedEmpty stores, in chat sess, a gateway chief's call of tool (args)
// with its result stored EMPTY, then a reply line, as such a turn stores them.
func (f *askChatFixture) gwSeedEmpty(t *testing.T, sess agents.ChatSession, toolID, tool, args, reply string) {
	t.Helper()
	for _, m := range []agents.ChatMessage{
		{Role: "assistant", Kind: "tool_call", ToolID: toolID, ToolName: tool, Content: args},
		{Role: "assistant", Kind: "tool_result", ToolID: toolID, ToolName: tool, ToolOK: true},
		{Role: "assistant", Content: reply},
	} {
		m.AgentID, m.SessionID = f.chief.ID, sess.ID
		if _, err := f.st.AddChatMessage(f.asOwner, m); err != nil {
			t.Fatal(err)
		}
	}
}

// TestAChiefsPageShareAndTaskCardsReachTheChatThatAsked: page_share_request
// and task_route_attention, called by the chief in a turn of its primary,
// file cards that name that chat; with their results stored empty, the chat
// draws each once, at its end (after the turn's reply), and pins neither.
// RED before chiefAskedSession: both asks named no chat and were pinned.
func TestAChiefsPageShareAndTaskCardsReachTheChatThatAsked(t *testing.T) {
	f := newAskChatFixture(t)
	ctx := f.in(f.primary)
	call := func(tool string, args map[string]any) string {
		raw, _ := json.Marshal(args)
		return f.srv.dispatchAgentTool(ctx, f.chief, tool, string(raw))
	}
	f.srv.ext.Pages = pages.NewPG(f.pool)
	var pg struct {
		ID int64 `json:"page_id"`
	}
	if out := call(pageCreateTool, map[string]any{"title": "Quarry shifts", "blocks": []map[string]any{{"type": "markdown", "text": "Shifts."}}}); json.Unmarshal([]byte(out), &pg) != nil || pg.ID <= 0 {
		t.Fatalf("page_create: %s", out)
	}
	var share struct {
		ID int64 `json:"ask_id"`
	}
	if out := call(pageShareRequestTool, map[string]any{"page_id": pg.ID, "reason": "for the shifts"}); json.Unmarshal([]byte(out), &share) != nil || share.ID <= 0 {
		t.Fatalf("page_share_request: %s", out)
	}
	n := f.task(t, "Kiln thermostat drifts")
	var routed struct {
		ID int64 `json:"id"`
	}
	if out := call(taskRouteAttentionTool, f.withTarget(taskRouteAttentionTool, map[string]any{"task_id": n.ID, "note": "which sensor?"})); json.Unmarshal([]byte(out), &routed) != nil || routed.ID <= 0 {
		t.Fatalf("task_route_attention: %s", out)
	}
	for _, id := range []int64{share.ID, routed.ID} {
		a, err := f.srv.ext.Attention.Get(f.asOwner, id)
		if err != nil {
			t.Fatal(err)
		}
		if a.AskedSession != f.primary.SessionKey {
			t.Errorf("ask %d names chat %q, want the primary's %q", id, a.AskedSession, f.primary.SessionKey)
		}
	}
	f.gwSeedEmpty(t, f.primary, "call_gw_share", "muster_page_share_request", ccJSON(t, map[string]any{"page_id": pg.ID, "reason": "for the shifts"}), "Marker share: asked for the link.")
	f.gwSeedEmpty(t, f.primary, "call_gw_task", "muster_task_route_attention", ccJSON(t, map[string]any{"task_id": n.ID, "note": "which sensor?"}), "Marker task: the kiln task needs you.")

	page := f.chat(t, f.primary, true)
	pin := ccPin(page)
	slot, reply := strings.Index(page, `id="`+ui.TurnAsksID+`"`), strings.Index(page, "Marker task: the kiln task needs you.")
	for _, id := range []int64{share.ID, routed.ID} {
		row := `data-ask-card-row="` + strconv.FormatInt(id, 10) + `"`
		at := strings.Index(page, row)
		if strings.Count(page, row) != 1 || reply < 0 || slot < reply || at < slot {
			t.Errorf("ask %d is not drawn once at the chat's end (reply %d, slot %d, card %d):\n%s", id, reply, slot, at, page)
		}
		if strings.Contains(pin, row) {
			t.Errorf("ask %d is pinned:\n%s", id, pin)
		}
	}
}

// TestTheChiefsSlotReadsInBoundedStatements measures the chief's slot read
// (?part=turn-asks), its statements counted on the pool every store reads
// through, over a 200-row chat: with N of the chief's open cards stamped with
// this chat and raised at calls (the costly path: placing every card the log
// draws), and with the same cards stamped with another chat (the cheap path).
// The costly path sends no more statements than one draw of the log itself
// (withChatLogLive) at N = 2 and N = 10; the cheap path sends fewer. The
// positive control is that a count is not zero. The counts are logged for
// the pull request.
func TestTheChiefsSlotReadsInBoundedStatements(t *testing.T) {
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
	added := 0
	grow := func(to int, sess agents.ChatSession) {
		for ; added < to; added++ {
			i := strconv.Itoa(added)
			raised, err := f.srv.raiseCard(f.in(sess), f.chief, "Bench card "+i+" to approve?", []string{"Approve and start", "Don't start"}, true, "", 0, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			f.seedCall(t, f.primary, "Bench marker "+i+".", "call_bench_"+i, "mcp__muster__agent_dispatch", `{}`,
				ccJSON(t, map[string]any{"held": true, "ask_id": raised.ID}))
		}
	}
	fill := func() {
		msgs, err := f.st.ListChatMessages(f.asOwner, f.primary.ID)
		if err != nil {
			t.Fatal(err)
		}
		for k := len(msgs); k < chatHistoryCap; k++ {
			if _, err := f.st.AddChatMessage(f.asOwner, agents.ChatMessage{AgentID: f.chief.ID, SessionID: f.primary.ID, Role: "assistant", Content: "Bench filler " + strconv.Itoa(k) + "."}); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func() (int64, string) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/ui/agents/"+f.chief.Name+"/chat-log?part="+ui.TurnAsksPart, nil)
		before := tr.n.Load()
		f.srv.serveChatTurnAsks(w, r.WithContext(context.WithValue(f.asOwner, countedKey{}, true)), f.chief, f.primary)
		return tr.n.Load() - before, w.Body.String()
	}
	logDraw := func() int64 {
		msgs, err := f.st.ListRecentChatMessages(f.asOwner, f.primary.ID, chatHistoryCap)
		if err != nil {
			t.Fatal(err)
		}
		v := ui.AgentDetailView{Name: f.chief.Name, Status: "running", Messages: chatLinesOf(msgs)}
		before := tr.n.Load()
		f.srv.withChatLogLive(context.WithValue(f.asOwner, countedKey{}, true), &v, f.primary)
		return tr.n.Load() - before
	}
	grow(2, f.primary)
	fill()
	log2 := logDraw()
	held2, body := read()
	if strings.Contains(body, "data-ask-card-row") {
		t.Fatalf("control: the slot draws a card its call draws:\n%s", body)
	}
	grow(10, f.primary)
	held10, _ := read()
	log10 := logDraw()
	t.Logf("log draw statements: %d at N=2, %d at N=10", log2, log10)
	// The cheap path: the same kind of cards, all of another chat.
	g := newAskChatFixture(t)
	g.srv.ext.Attention, g.srv.ext.Plugins, g.srv.ext.ChiefDispatch = attention.NewPG(traced), p, p
	g.srv.ext.Agents, g.srv.ext.Pages = agents.NewPG(traced), pages.NewPG(traced)
	g.st = agents.NewPG(traced)
	gside, err := g.st.CreateSession(g.asOwner, g.chief.ID, g.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		raised, err := g.srv.raiseCard(g.in(gside), g.chief, "Other chat card "+strconv.Itoa(i)+"?", []string{"Approve and start", "Don't start"}, true, "", 0, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		g.seedCall(t, g.primary, "Other marker "+strconv.Itoa(i)+".", "call_other_"+strconv.Itoa(i), "mcp__muster__agent_dispatch", `{}`,
			ccJSON(t, map[string]any{"held": true, "ask_id": raised.ID}))
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/ui/agents/"+g.chief.Name+"/chat-log?part="+ui.TurnAsksPart, nil)
	before := tr.n.Load()
	g.srv.serveChatTurnAsks(w, r.WithContext(context.WithValue(g.asOwner, countedKey{}, true)), g.chief, g.primary)
	none := tr.n.Load() - before
	if held2 == 0 || none == 0 {
		t.Fatalf("instrument check: no statement was counted (held %d, none %d)", held2, none)
	}
	t.Logf("slot read statements: held path %d at N=2, %d at N=10; no held card %d", held2, held10, none)
	// The held path places the cards as the log's own draw does, and costs
	// no more than that draw at either size (both grow with N alike: a cost
	// of the log's raised cards, not of the slot).
	if held2 > log2 || held10 > log10 {
		t.Errorf("the held path sends more statements than the log's own draw (%d > %d at N=2, %d > %d at N=10)", held2, log2, held10, log10)
	}
	if none >= held2 {
		t.Errorf("the path with no held card sends %d statements, not fewer than the held path's %d", none, held2)
	}
}
