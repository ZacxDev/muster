package api

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// A DISPATCHED AGENT'S ASK IS IN ITS CHAT WHILE ITS TURN RUNS
// (agent_turn_asks.go). The chat is drawn through withChatLogLive, the one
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

// turnAsksAgents is mentionAgents whose agents' latest session is latest.
type turnAsksAgents struct {
	mentionAgents
	latest int64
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
	turnAtCall    = int64(605) // drawn under its stored call
	turnOwnerCard = int64(606)
	turnOther     = int64(607) // another agent's (40, the chief)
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
		turnAtCall:    ask(turnAtCall, 1, 41, "Bump the lint version?", 2*time.Minute, "bump"),
		turnOwnerCard: ask(turnOwnerCard, 1, 41, "Start a helper agent?", 6*time.Minute, "Start"),
		turnOther:     ask(turnOther, 1, 40, "Chief side question?", 7*time.Minute, "ok"),
	}
	a := rows[turnAnswered]
	a.Status, a.Answer, a.ResolvedAt = attention.Answered, "green-slot-picked", turnAt.Add(4*time.Minute)
	rows[turnAnswered] = a
	c := rows[turnOwnerCard]
	c.OwnerCard = true
	rows[turnOwnerCard] = c
	ext := s.ext
	ext.Attention = turnAsksStore{mentionAsks{rows: rows}}
	ext.Agents = turnAsksAgents{latest: latest}
	s.UseExtensions(ext)
	return s, turnAt
}

// turnLog draws fix-login's chat (agent 41, session turnSession) as ctx's
// principal: a stored turn that asked turnAtCall at its call and replied at
// turnAt; the turn running now is not stored.
func turnLog(t *testing.T, s *Server, ctx context.Context, turnAt time.Time) string {
	t.Helper()
	v := ui.AgentDetailView{Name: "fix-login", Status: "running", Messages: []ui.ChatLine{
		{ID: 1, Role: "user", Content: "Fix the parser.", At: turnAt.Add(-30 * time.Minute)},
		{ID: 2, Role: "assistant", Kind: "tool_call", ToolID: "t1", ToolName: "mcp__muster__attention_ask", Content: `{"question":"Bump the lint version?"}`, At: turnAt},
		{ID: 3, Role: "assistant", Kind: "tool_result", ToolID: "t1", ToolName: "mcp__muster__attention_ask", ToolOK: true, Content: `{"id":605}`, At: turnAt},
		{ID: 4, Role: "assistant", Content: "Working on the parser now.", At: turnAt},
		// A message the owner typed while the turn runs (held for it), stored
		// AFTER the turn's ask 602: not a reply, so the turn is still the one
		// not stored.
		{ID: 5, Role: "user", Content: "Also check the lexer.", At: turnAt.Add(4 * time.Minute)},
	}}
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
// another owner's, an owner card or another agent's.
// RED on a tree without turnAsksFor: neither card is in the chat.
func TestARunningTurnsAskIsInTheAgentsChatAnswerable(t *testing.T) {
	s, turnAt := turnAsksFixture(t, turnSession)
	html := turnLog(t, s, cardsAs(1), turnAt)
	for _, want := range []string{
		`data-ask-card="open" data-ask-card-id="601"`, `>Merge the parser branch?</a>`,
		`action="` + askAnswerPath("601") + `"`, `name="option" value="Merge"`, `name="option" value="Wait"`, `name="answer"`,
		`data-ask-card="answered" data-ask-card-id="602"`, `>green-slot-picked</span>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the chat lacks %s:\n%s", want, html)
		}
	}
	if strings.Contains(html, `action="`+askAnswerPath("602")+`"`) {
		t.Errorf("the answered ask is still answerable:\n%s", html)
	}
	// After the conversation: the running turn's place.
	if i, j := strings.Index(html, "Also check the lexer."), strings.Index(html, `data-ask-card-id="601"`); i < 0 || j < i {
		t.Errorf("the running turn's ask is not after the conversation (%d, %d):\n%s", i, j, html)
	}
	if n := strings.Count(html, `data-ask-card-id="605"`); n != 1 {
		t.Errorf("the ask at its call is drawn %d times, want 1:\n%s", n, html)
	}
	for _, leak := range []string{"Reset the fixture cache", "Owner two parser", "Start a helper agent", "Chief side question",
		`data-ask-card-id="603"`, `data-ask-card-id="604"`, `data-ask-card-id="606"`, `data-ask-card-id="607"`} {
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

// TestTurnAskOfAdmitsOnlyTheTurnsOwnQuestions: the predicate on its own,
// beside the store's filter (SessionAsks already names the agent, the owner
// and the kind): each case differs from the admitted one in ONE field.
func TestTurnAskOfAdmitsOnlyTheTurnsOwnQuestions(t *testing.T) {
	since := time.Date(2031, 3, 4, 11, 0, 0, 0, time.UTC)
	sess := agents.ChatSession{ID: 7, AgentID: 41, SessionKey: "sk-a"}
	base := attention.Ask{ID: 9, Kind: attention.KindAsk, Status: attention.Open, Asker: attention.Asker{AgentID: 41}, CreatedAt: since.Add(time.Minute)}
	for _, c := range []struct {
		name string
		mut  func(*attention.Ask)
		want bool
	}{
		{"its own open question", func(*attention.Ask) {}, true},
		{"answered", func(a *attention.Ask) { a.Status = attention.Answered }, true},
		{"answered in the session", func(a *attention.Ask) { a.Status = attention.AnsweredInSession }, true},
		{"asked in this session", func(a *attention.Ask) { a.AskedSession = "sk-a" }, true},
		{"another agent's", func(a *attention.Ask) { a.Asker.AgentID = 40 }, false},
		{"no agent's", func(a *attention.Ask) { a.Asker.AgentID = 0 }, false},
		{"asked in another chat", func(a *attention.Ask) { a.AskedSession = "sk-b" }, false},
		{"raised before the stored reply", func(a *attention.Ask) { a.CreatedAt = since.Add(-time.Minute) }, false},
		{"raised at the stored reply", func(a *attention.Ask) { a.CreatedAt = since }, false},
		{"expired", func(a *attention.Ask) { a.Status = attention.Expired }, false},
		{"withdrawn", func(a *attention.Ask) { a.Status = attention.Cancelled }, false},
		{"a notice", func(a *attention.Ask) { a.Kind = attention.KindNotice }, false},
		{"an owner card", func(a *attention.Ask) { a.OwnerCard = true }, false},
		{"put to the chief", func(a *attention.Ask) { a.ToChief = true }, false},
		{"drawn at its call", func(a *attention.Ask) { a.ID = 5 }, false},
	} {
		a := base
		c.mut(&a)
		if got := turnAskOf(a, sess, since, map[int64]bool{5: true}); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestTheChiefsChatDrawsNoTurnAsks: the chief's chat pins its open asks
// (chiefPinnedAsks); the running-turn group is the dispatched agents'.
func TestTheChiefsChatDrawsNoTurnAsks(t *testing.T) {
	s, turnAt := turnAsksFixture(t, turnSession)
	v := ui.AgentDetailView{Name: "chief", Status: "running", Messages: []ui.ChatLine{{ID: 1, Role: "assistant", Content: "Done.", At: turnAt}}}
	s.withChatLogLive(cardsAs(1), &v, agents.ChatSession{ID: turnSession, AgentID: 40, SessionKey: "sk-chief"})
	body, _, err := ui.ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	// 607 is the chief's own open ask: the pin draws it, not a turn group.
	if html := string(body); strings.Count(html, `data-ask-card-id="607"`) != 1 || !strings.Contains(html, `data-ask-pin`) {
		t.Errorf("the chief's chat: want its ask once, in the pin:\n%s", html)
	}
}
