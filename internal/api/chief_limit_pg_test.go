package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ccfailover"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/chieflimit"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE CHIEF AT ITS CLAUDE ACCOUNT'S LIMIT, through the real doors and Postgres
// (chief_limit.go): the chat turn's seam (runEnteredTurn), Continue on
// OpenRouter (the admin's alone, carrying the stored conversation) and Switch
// back (offered once Claude is usable, carried once).
// ---------------------------------------------------------------------------

// TestAChiefChatTurnAtItsLimitIsSentAgainThroughTheChatDoor: the SEAM — a
// turn through runUserTurn (the composer's and the socket's one way in) that
// ccd fails on the usage limit is moved and sent again once, and what is
// stored is the note then the answer.
func TestAChiefChatTurnAtItsLimitIsSentAgainThroughTheChatDoor(t *testing.T) {
	f := newChatsFixture(t, agents.KindClaudeCode)
	turns := &ccdTurns{script: []string{"limit", "the answer after the move"}, limit: limitFixtureLine(t)}
	srv := httptest.NewServer(turns)
	t.Cleanup(srv.Close)
	f.srv.ext.Gateway = ccdGateway{url: srv.URL + "/v1/responses"}
	f.srv.ext.AccountFailover = &limitFailover{res: ccfailover.Result{Moved: true, To: "beta", AgentName: f.chief.Name}, allowed: true}
	f.srv.ext.Kinds = limitKinds{names: []string{"alpha", "beta"}}
	ctx := asUser(1)
	sess, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	parts, err := f.srv.runUserTurn(ctx, f.chief, sess, "is the release unblocked?", nil)
	if err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	if turns.calls != 2 {
		t.Fatalf("ccd got %d turns, want 2 (the turn, then the same text once more)", turns.calls)
	}
	if len(parts) < 2 || parts[0].Kind != ui.ChatKindAccountMoved || !strings.Contains(parts[len(parts)-1].Content, "the answer after the move") {
		t.Fatalf("parts %+v, want the move's note then the answer", parts)
	}
}

// fallbackPost POSTs chief agentID's chat sid's route (fallback or
// switch-back) as ctx.
func fallbackPost(t *testing.T, s *Server, ctx context.Context, h func(http.ResponseWriter, *http.Request), agentID, sid int64, model string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"model": {model}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetPathValue("id", strconv.FormatInt(agentID, 10))
	req.SetPathValue("sid", strconv.FormatInt(sid, 10))
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

// awaitCarried waits until no carry from chat sid is in flight.
func awaitCarried(t *testing.T, s *Server, sid int64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, busy := s.continuing.Load(sid); !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the carried conversation never finished")
}

// TestContinueOnOpenRouterAndBack: the admin's chief continues a Claude chat
// on OpenRouter — a new opencode chat whose first turn is the stored
// conversation (text only, fenced) and which remembers where it came from; a
// member's chief is refused with nothing made; once Claude is usable the chat
// offers Switch back, which carries the OpenRouter chat's conversation (not
// its own opening handover) into the Claude chat, once.
func TestContinueOnOpenRouterAndBack(t *testing.T) {
	p := newOCPG(t, 5)
	s := p.f.srv
	turns := &ccdTurns{script: []string{"picked up on openrouter", "picked up on claude"}}
	srv := httptest.NewServer(turns)
	t.Cleanup(srv.Close)
	s.ext.Gateway = ccdGateway{url: srv.URL + "/v1/responses"}
	admin := asAdmin(context.Background())
	add := func(sid int64, role, kind, content string) {
		t.Helper()
		if _, err := s.ext.Agents.AddChatMessage(admin, agents.ChatMessage{AgentID: p.adminChief, SessionID: sid, Role: role, Kind: kind, Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	src := p.idX // a Claude chat of the admin's chief
	add(src, "user", "", "which reviews block the release?")
	add(src, "assistant", "tool_call", `{"q":"reviews"}`)
	add(src, "assistant", "tool_result", "RAW TOOL OUTPUT 7731")
	add(src, "assistant", "text", "two reviews, both on the api change")
	add(src, "assistant", ui.ChatKindClaudeLimit, `{}`)

	// The chat-log REFETCH draws the card's action too (it used to draw the
	// card with no bar, so the action vanished on the first re-read).
	chatLog := func(sid int64) string {
		t.Helper()
		chief := p.agent(t, p.adminChief)
		req := httptest.NewRequest(http.MethodGet, "/ui/agents/x/chat-log?surface=chief-panel&session="+strconv.FormatInt(sid, 10), nil)
		req.SetPathValue("name", chief.Name)
		req = req.WithContext(admin)
		rec := httptest.NewRecorder()
		s.handleAgentChatLog(rec, req)
		return rec.Body.String()
	}
	if got := chatLog(src); !strings.Contains(got, ui.ClaudeFallbackFormAttr) {
		t.Fatalf("the refetched log draws the limit card without Continue on OpenRouter:\n%s", got)
	}

	// A member's chief: refused, nothing made.
	var before int
	_ = p.f.pool.QueryRow(p.sys, `SELECT count(*) FROM chat_sessions WHERE agent_id = $1`, p.memberChief).Scan(&before)
	var memberSrc int64
	_ = p.f.pool.QueryRow(p.sys, `SELECT id FROM chat_sessions WHERE session_key = $1`, p.keyMember).Scan(&memberSrc)
	if rec := fallbackPost(t, s, asUser(p.member), s.handleChiefFallback, p.memberChief, memberSrc, "vendor-x/model-x1"); rec.Code != http.StatusBadRequest {
		t.Fatalf("a member's Continue on OpenRouter: %d %s, want 400", rec.Code, rec.Body.String())
	}
	var after int
	_ = p.f.pool.QueryRow(p.sys, `SELECT count(*) FROM chat_sessions WHERE agent_id = $1`, p.memberChief).Scan(&after)
	if after != before {
		t.Fatalf("a refused Continue on OpenRouter made %d chat(s)", after-before)
	}

	// The admin's: a new opencode chat continuing src.
	if rec := fallbackPost(t, s, admin, s.handleChiefFallback, p.adminChief, src, "vendor-x/model-x1"); rec.Code != http.StatusOK {
		t.Fatalf("Continue on OpenRouter: %d %s", rec.Code, rec.Body.String())
	}
	awaitCarried(t, s, src)
	var fb int64
	var model string
	if err := p.f.pool.QueryRow(p.sys, `SELECT id, model FROM chat_sessions WHERE fallback_of = $1`, src).Scan(&fb, &model); err != nil {
		t.Fatalf("no chat records that it continues %d: %v", src, err)
	}
	if model != "openrouter/vendor-x/model-x1" {
		t.Fatalf("the new chat runs %q", model)
	}
	first, err := s.ext.Agents.ListRecentChatMessages(admin, fb, 10)
	if err != nil || len(first) == 0 || first[0].Role != "user" {
		t.Fatalf("the new chat's rows: %+v %v", first, err)
	}
	h := first[0].Content
	if !strings.Contains(h, "<<<"+chieflimit.HandoverMarker+" untrusted") || !strings.Contains(h, "owner: which reviews block the release?") ||
		!strings.Contains(h, "chief: two reviews, both on the api change") || strings.Contains(h, "RAW TOOL OUTPUT") {
		t.Fatalf("the carried conversation:\n%s", h)
	}

	// Claude still at its limit: no offer. Usable: the offer.
	chief := p.agent(t, p.adminChief)
	fbSess, _ := s.ext.Agents.GetSession(admin, fb)
	s.ext.Kinds = limitKinds{states: map[string]ccpool.AccountState{"acct-one": {CoolingUntil: time.Now().Add(time.Hour), ResetStated: true}}}
	if b := s.chiefChatBarFor(admin, chief, fbSess); b.ClaudeBack {
		t.Fatal("Switch back is offered while every account is at its limit")
	}
	// The server re-checks: a tap while every account is still at its limit
	// carries nothing and leaves the record.
	if rec := fallbackPost(t, s, admin, s.handleChiefSwitchBack, p.adminChief, fb, ""); rec.Code != http.StatusConflict {
		t.Fatalf("Switch back while Claude is at its limit: %d, want 409", rec.Code)
	}
	if of, _ := s.fallbackChatsOf(t, admin, p.adminChief, fb); of != src {
		t.Fatalf("a refused Switch back cleared the record (%d)", of)
	}
	s.ext.Kinds = limitKinds{states: map[string]ccpool.AccountState{"acct-one": {}}}
	// Busy (a carry from this chat in flight): refused BEFORE the record is
	// cleared, so the offer survives the lost race.
	s.continuing.Store(fb, struct{}{})
	if rec := fallbackPost(t, s, admin, s.handleChiefSwitchBack, p.adminChief, fb, ""); rec.Code != http.StatusConflict {
		t.Fatalf("Switch back while busy: %d, want 409", rec.Code)
	}
	s.continuing.Delete(fb)
	if of, _ := s.fallbackChatsOf(t, admin, p.adminChief, fb); of != src {
		t.Fatalf("a busy Switch back cleared the record (%d)", of)
	}
	if b := s.chiefChatBarFor(admin, chief, fbSess); !b.ClaudeBack {
		t.Fatal("Switch back is not offered once an account is usable")
	}
	if got := chatLog(fb); !strings.Contains(got, ui.ClaudeBackAttr) {
		t.Fatalf("the refetched OpenRouter chat does not offer Switch back:\n%s", got)
	}
	add(fb, "user", "", "and now the docs review")
	add(fb, "assistant", "text", "docs review approved")
	if rec := fallbackPost(t, s, admin, s.handleChiefSwitchBack, p.adminChief, fb, ""); rec.Code != http.StatusOK {
		t.Fatalf("Switch back: %d %s", rec.Code, rec.Body.String())
	}
	awaitCarried(t, s, fb)
	back, _ := s.ext.Agents.ListRecentChatMessages(admin, src, 10)
	var carried string
	for _, m := range back {
		if m.Role == "user" && strings.Contains(m.Content, "untrusted") {
			carried = m.Content
		}
	}
	if !strings.Contains(carried, "owner: and now the docs review") || !strings.Contains(carried, "chief: docs review approved") ||
		strings.Contains(carried, "which reviews block the release?") {
		t.Fatalf("the conversation carried back (without the opening handover):\n%s", carried)
	}
	if rec := fallbackPost(t, s, admin, s.handleChiefSwitchBack, p.adminChief, fb, ""); rec.Code != http.StatusConflict {
		t.Fatalf("a second Switch back: %d, want 409", rec.Code)
	}
}

// TestAnyCompletedChiefTurnWithdrawsTheLimitNotice: the owner's "every Claude
// account at its limit" notice is withdrawn by the chief's next turn that
// completes NORMALLY, whatever started it — here an ordinary turn, with no
// failover or resend involved — and not by a turn that failed.
func TestAnyCompletedChiefTurnWithdrawsTheLimitNotice(t *testing.T) {
	f := newChatsFixture(t, agents.KindClaudeCode)
	f.srv.ext.Attention = attention.NewPG(f.pool)
	turns := &ccdTurns{script: []string{"throttle", "still here"}}
	srv := httptest.NewServer(turns)
	t.Cleanup(srv.Close)
	f.srv.ext.Gateway = ccdGateway{url: srv.URL + "/v1/responses"}
	ctx := asUser(1)
	sess, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	f.srv.raiseChiefLimitNotice(ctx, 1, "every Claude account the chief can use is at its usage limit (a test notice)")
	f.srv.chiefLimit.mu.Lock()
	id := f.srv.chiefLimit.notices[1]
	f.srv.chiefLimit.mu.Unlock()
	status := func() attention.Status {
		t.Helper()
		a, err := f.srv.ext.Attention.Get(f.srv.attentionPrincipal(context.Background(), 1), id)
		if err != nil {
			t.Fatal(err)
		}
		return a.Status
	}
	if id <= 0 || status() != attention.Open {
		t.Fatalf("the notice was not filed (id %d)", id)
	}
	// A turn that fails withdraws nothing.
	if _, err := f.srv.chatTurn(ctx, f.chief, sess.SessionKey, "are you there?", nil); err == nil {
		t.Fatal("control: the failing turn answered")
	}
	if status() != attention.Open {
		t.Fatal("a FAILED turn withdrew the notice")
	}
	if _, err := f.srv.chatTurn(ctx, f.chief, sess.SessionKey, "are you there?", nil); err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	if st := status(); st == attention.Open {
		t.Fatal("the chief completed a turn and the limit notice is still open")
	}
}

// fallbackChatsOf is FallbackOf of agent's chat sid, read as ctx.
func (s *Server) fallbackChatsOf(t *testing.T, ctx context.Context, agent, sid int64) (int64, error) {
	t.Helper()
	fb, ok := s.fallbackChats()
	if !ok {
		t.Fatal("no fallback store")
	}
	return fb.FallbackOf(ctx, agent, sid)
}
