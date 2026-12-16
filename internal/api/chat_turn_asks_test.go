package api

import (
	"context"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// A DISPATCHED AGENT'S ASK IS IN ITS CHAT WHILE ITS TURN RUNS
// (chat_turn_asks.go). The chat is drawn through withChatLogLive, the one
// composer of #chat-log, and read as HTML only, so the same test runs against
// a tree without the change.

// turnAsksStore is mentionAsks with the session's list, as SessionAsks reads
// it: the principal's own asks the agent raised, open or answered, none put to
// the chief and no notice.
type turnAsksStore struct{ mentionAsks }

func (m turnAsksStore) SessionAsks(ctx context.Context, q attention.SessionAsksQuery) ([]attention.Ask, error) {
	var out []attention.Ask
	for _, a := range m.rows {
		if a.Owner != requestOwner(ctx) || a.Asker.AgentID != q.AgentID || a.ToChief || a.Kind != attention.KindAsk {
			continue
		}
		if a.Status == attention.Open || a.Status == attention.Answered || a.Status == attention.AnsweredInSession {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// turnAsksAgents is mentionAgents whose agents' latest session is latest,
// and whose every chat's stored rows are rows (oldest first).
type turnAsksAgents struct {
	mentionAgents
	latest int64
	msgs   []agents.ChatMessage
}

func (m turnAsksAgents) GetByName(ctx context.Context, name string) (agents.Agent, error) {
	for _, a := range m.mentionAgents.rows(ctx) {
		if a.Name == name {
			return a, nil
		}
	}
	return agents.Agent{}, pgx.ErrNoRows
}

// GetSession: every session asked for is fix-login's.
func (m turnAsksAgents) GetSession(_ context.Context, id int64) (agents.ChatSession, error) {
	return agents.ChatSession{ID: id, AgentID: 41, SessionKey: "sk-fix-login"}, nil
}

func (m turnAsksAgents) ListRecentChatMessages(_ context.Context, _ int64, limit int) ([]agents.ChatMessage, error) {
	if limit > 0 && len(m.msgs) > limit {
		return m.msgs[len(m.msgs)-limit:], nil
	}
	return m.msgs, nil
}

func (m turnAsksAgents) LatestSessionIDs(_ context.Context, ids []int64) (map[int64]int64, error) {
	out := map[int64]int64{}
	for _, id := range ids {
		out[id] = m.latest
	}
	return out, nil
}

// The fixture's turn: the stored conversation's newest reply is at turnAt;
// every ask is fix-login's (agent 41) or says whose it is.
const (
	turnOpen      = int64(601) // raised in the running turn, open, two options
	turnAnswered  = int64(602) // raised in the running turn, answered
	turnStored    = int64(603) // raised in the stored turn, before its reply
	turnTheirs    = int64(604) // owner 2's
	turnAtCall    = int64(605) // drawn under its stored call, raised before it
	turnOtherChat = int64(606) // stamped with another chat's key
	turnOther     = int64(607) // another agent's (40, the chief), stamped with no chat
	turnChiefHere = int64(608) // the chief's, stamped with its chat's key
	turnSession   = int64(7)
)

func turnAsksFixture(t *testing.T, latest int64) (*Server, time.Time) {
	t.Helper()
	s, now := mentionServer(t)
	turnAt := now.Add(-20 * time.Minute)
	ask := func(id, owner, agent int64, q string, at time.Duration, opts ...string) attention.Ask {
		return attention.Ask{ID: id, Kind: attention.KindAsk, Owner: owner, Asker: attention.Asker{AgentID: agent, Label: "fix-login"},
			Question: q, Options: opts, Status: attention.Open, CreatedAt: turnAt.Add(at), ExpiresAt: now.Add(time.Hour)}
	}
	rows := map[int64]attention.Ask{
		turnOpen:      ask(turnOpen, 1, 41, "Merge the parser branch?", 5*time.Minute, "Merge", "Wait"),
		turnAnswered:  ask(turnAnswered, 1, 41, "Which staging slot?", 3*time.Minute, "blue", "green"),
		turnStored:    ask(turnStored, 1, 41, "Reset the fixture cache?", -5*time.Minute, "reset"),
		turnTheirs:    ask(turnTheirs, 2, 41, "Owner two parser plan?", 4*time.Minute, "yes"),
		turnAtCall:    ask(turnAtCall, 1, 41, "Bump the lint version?", -time.Minute, "bump"),
		turnOtherChat: ask(turnOtherChat, 1, 41, "Start a helper agent?", 6*time.Minute, "Start"),
		turnOther:     ask(turnOther, 1, 40, "Chief side question?", 7*time.Minute, "ok"),
		turnChiefHere: ask(turnChiefHere, 1, 40, "Chief turn question?", 8*time.Minute, "go"),
	}
	a := rows[turnAnswered]
	a.Status, a.Answer, a.ResolvedAt = attention.Answered, "green-slot-picked", turnAt.Add(4*time.Minute)
	rows[turnAnswered] = a
	c := rows[turnOtherChat]
	c.AskedSession = "sk-other"
	rows[turnOtherChat] = c
	c = rows[turnChiefHere]
	c.AskedSession = "sk-chief"
	rows[turnChiefHere] = c
	ext := s.ext
	ext.Attention = turnAsksStore{mentionAsks{rows: rows}}
	ext.Agents = turnAsksAgents{latest: latest, msgs: turnRows(turnAt)}
	s.UseExtensions(ext)
	return s, turnAt
}

// turnRows is fix-login's stored chat (session turnSession): a stored turn
// that asked turnAtCall at its call and replied at turnAt, then a message the
// owner typed while the turn running now runs (held for it), stored AFTER that
// turn's ask 602 — not a reply, so the turn is still the one not stored.
func turnRows(turnAt time.Time) []agents.ChatMessage {
	return []agents.ChatMessage{
		{ID: 1, Role: "user", Content: "Fix the parser.", CreatedAt: turnAt.Add(-30 * time.Minute)},
		{ID: 2, Role: "assistant", Kind: "tool_call", ToolID: "t1", ToolName: "mcp__muster__attention_ask", Content: `{"question":"Bump the lint version?"}`, CreatedAt: turnAt},
		{ID: 3, Role: "assistant", Kind: "tool_result", ToolID: "t1", ToolName: "mcp__muster__attention_ask", ToolOK: true, Content: `{"id":605}`, CreatedAt: turnAt},
		{ID: 4, Role: "assistant", Content: "Working on the parser now.", CreatedAt: turnAt},
		{ID: 5, Role: "user", Content: "Also check the lexer.", CreatedAt: turnAt.Add(4 * time.Minute), TypedBy: 1},
	}
}

// turnLog draws fix-login's chat (agent 41, session turnSession) as ctx's
// principal: a stored turn that asked turnAtCall at its call and replied at
// turnAt; the turn running now is not stored.
func turnLog(t *testing.T, s *Server, ctx context.Context, turnAt time.Time) string {
	t.Helper()
	v := ui.AgentDetailView{Name: "fix-login", Status: "running", ActiveSessionID: turnSession, Messages: chatLinesOf(turnRows(turnAt))}
	s.withChatLogLive(ctx, &v, agents.ChatSession{ID: turnSession, AgentID: 41, SessionKey: "sk-fix-login"})
	body, _, err := ui.ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TestARunningTurnsAskIsInTheAgentsChatAnswerable: an ask raised in the turn
// not stored yet (the agent waits on it) is drawn in its chat, after the
// conversation, with its options, a box for an answer of the owner's own and
// the ask's own answer route; one answered in that turn is drawn answered,
// with the answer. Nothing else is: not an ask of the stored turn (its call
// draws it, or nothing does), not the one already under its call (once), not
// another owner's, one asked in another chat or another agent's. They are in
// the slot that re-reads them on its own (ui.TurnAsksSlot).
// RED on a tree without chatTurnAsks: neither card is in the chat.
func TestARunningTurnsAskIsInTheAgentsChatAnswerable(t *testing.T) {
	s, turnAt := turnAsksFixture(t, turnSession)
	html := turnLog(t, s, cardsAs(1), turnAt)
	for _, want := range []string{
		`data-ask-card="open" data-ask-card-id="601"`, `>Merge the parser branch?</a>`,
		`action="` + askAnswerPath("601") + `"`, `name="option" value="Merge"`, `name="option" value="Wait"`, `name="answer"`,
		`data-ask-card="answered" data-ask-card-id="602"`, `>green-slot-picked</span>`,
		`id="chat-turn-asks"`, `hx-get="/ui/agents/fix-login/chat-log?session=7&amp;part=turn-asks"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the chat lacks %s:\n%s", want, html)
		}
	}
	if strings.Contains(html, `action="`+askAnswerPath("602")+`"`) {
		t.Errorf("the answered ask is still answerable:\n%s", html)
	}
	// In the slot, after the conversation: the running turn's place.
	if i, k, j := strings.Index(html, "Also check the lexer."), strings.Index(html, `id="chat-turn-asks"`), strings.Index(html, `data-ask-card-id="601"`); i < 0 || k < i || j < k {
		t.Errorf("the running turn's ask is not in the slot after the conversation (%d, %d, %d):\n%s", i, k, j, html)
	}
	if n := strings.Count(html, `data-ask-card-id="605"`); n != 1 {
		t.Errorf("the ask at its call is drawn %d times, want 1:\n%s", n, html)
	}
	for _, leak := range []string{"Reset the fixture cache", "Owner two parser", "Start a helper agent", "Chief side question",
		`data-ask-card-id="603"`, `data-ask-card-id="604"`, `data-ask-card-id="606"`, `data-ask-card-id="607"`, `data-ask-card-id="608"`} {
		if strings.Contains(html, leak) {
			t.Errorf("the chat draws %q:\n%s", leak, html)
		}
	}
}

// TestAnotherViewerOrAnOlderSessionDrawsNoTurnAsk: the asks are the owner's
// own — another owner opening the agent's chat reads none of them — and only
// in the agent's latest session, the one its turn runs in: an older session's
// newest reply is older still, and would claim every later ask. The control is
// the owner's latest session (above).
func TestAnotherViewerOrAnOlderSessionDrawsNoTurnAsk(t *testing.T) {
	s, turnAt := turnAsksFixture(t, turnSession)
	if html := turnLog(t, s, cardsAs(2), turnAt); strings.Contains(html, "data-ask-card-id=\"60") {
		t.Errorf("another owner's view draws an ask:\n%s", html)
	}
	s, turnAt = turnAsksFixture(t, turnSession+1)
	html := turnLog(t, s, cardsAs(1), turnAt)
	for _, leak := range []string{`data-ask-card-id="601"`, `data-ask-card-id="602"`} {
		if strings.Contains(html, leak) {
			t.Errorf("an older session draws %s:\n%s", leak, html)
		}
	}
}

// TestTheChiefsChatDrawsItsAskOnce: the chief's unstamped open ask is its
// pin's (chiefPinnedAsks), drawn once — never a second time as a turn's ask.
// An invariant guard across the fold with the chief's own slot wiring.
func TestTheChiefsChatDrawsItsAskOnce(t *testing.T) {
	s, turnAt := turnAsksFixture(t, turnSession)
	v := ui.AgentDetailView{Name: "chief", Status: "running", Messages: []ui.ChatLine{{ID: 1, Role: "assistant", Content: "Done.", At: turnAt}}}
	s.withChatLogLive(cardsAs(1), &v, agents.ChatSession{ID: turnSession, AgentID: 40, SessionKey: "sk-chief"})
	body, _, err := ui.ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	// 607 is the chief's own open ask, stamped with no chat: the pin draws it.
	if html := string(body); strings.Count(html, `data-ask-card-id="607"`) != 1 || !strings.Contains(html, `data-ask-pin`) {
		t.Errorf("the chief's chat: want its ask once, in the pin:\n%s", html)
	}
}

// TestTheChatLogRouteAnswersTheSlotsPart: GET the chat log with
// ?part=turn-asks answers the slot's cards alone for a dispatched agent — the
// route the slot re-reads, not the whole log.
func TestTheChatLogRouteAnswersTheSlotsPart(t *testing.T) {
	s, _ := turnAsksFixture(t, turnSession)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/ui/agents/fix-login/chat-log?session=7&part=turn-asks", nil).WithContext(cardsAs(1))
	r.SetPathValue("name", "fix-login")
	s.handleAgentChatLog(w, r)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `data-ask-card-id="601"`) || strings.Contains(body, "Working on the parser now.") {
		t.Errorf("the slot's part: %d\n%s", w.Code, body)
	}
}
