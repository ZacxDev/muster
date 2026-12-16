package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// chatTurnAsks's own parts (chat_turn_asks.go), over chat_turn_asks_test.go's
// fixture: the predicate, the slot's read, and the event it listens for.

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
		{"an owner card of the chief's, asked here", func(a *attention.Ask) { a.OwnerCard, a.AskedSession = true, "sk-a" }, true},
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

// turnSlot is the slot's own read (?part=turn-asks) of agent's chat as ctx's
// principal.
func turnSlot(t *testing.T, s *Server, ctx context.Context, agent agents.Agent, key string) string {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/ui/agents/"+agent.Name+"/chat-log?part=turn-asks", nil).WithContext(ctx)
	s.serveChatTurnAsks(w, r, agent, agents.ChatSession{ID: turnSession, AgentID: agent.ID, SessionKey: key})
	if w.Code != 200 {
		t.Fatalf("the slot's read: %d %s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

// TestTheSlotsReadDrawsADispatchedAgentsTurnAsks: the slot's re-read answers
// for a dispatched agent (not the chief alone), with the same cards as the
// log, and the turn's start is its newest REPLY row: the owner's message typed
// mid-turn (the newest row of all) does not hide the turn's earlier ask 602.
func TestTheSlotsReadDrawsADispatchedAgentsTurnAsks(t *testing.T) {
	s, _ := turnAsksFixture(t, turnSession)
	html := turnSlot(t, s, cardsAs(1), agents.Agent{ID: 41, Name: "fix-login", OwnerID: 1}, "sk-fix-login")
	for _, want := range []string{`data-ask-card="open" data-ask-card-id="601"`, `action="` + askAnswerPath("601") + `"`,
		`data-ask-card="answered" data-ask-card-id="602"`, `>green-slot-picked</span>`, `id="ask-card-601"`} {
		if !strings.Contains(html, want) {
			t.Errorf("the slot lacks %s:\n%s", want, html)
		}
	}
	for _, leak := range []string{"603", "604", "605", "606", "607", "608"} {
		if strings.Contains(html, `data-ask-card-id="`+leak+`"`) {
			t.Errorf("the slot draws ask %s:\n%s", leak, html)
		}
	}
	// Another owner's read (the route refuses them the agent first): none of
	// the owner's asks.
	if html := turnSlot(t, s, cardsAs(2), agents.Agent{ID: 41, Name: "fix-login", OwnerID: 1}, "sk-fix-login"); strings.Contains(html, `data-ask-card-id="601"`) || strings.Contains(html, `data-ask-card-id="602"`) {
		t.Errorf("another owner's slot draws the owner's ask:\n%s", html)
	}
}

// TestTheSlotsReadDrawsTheChiefsStampedAskOnly: in the chief's chat the slot
// draws the ask the chief stamped with THIS chat (608, the chief's card), and
// not its unstamped one (607: the pin's).
func TestTheSlotsReadDrawsTheChiefsStampedAskOnly(t *testing.T) {
	s, _ := turnAsksFixture(t, turnSession)
	html := turnSlot(t, s, cardsAs(1), agents.Agent{ID: 40, Name: "chief", OwnerID: 1}, "sk-chief")
	if !strings.Contains(html, `data-ask-card="open" data-ask-card-id="608"`) || strings.Contains(html, `data-ask-card-id="607"`) {
		t.Errorf("the chief's slot: want 608 and not 607:\n%s", html)
	}
}

// TestTheSlotListensForTheEventTheServerSends: the slot's trigger names the
// event the server broadcasts on every change of the asks (an invariant
// guard: a rename on one side would leave the slot deaf).
func TestTheSlotListensForTheEventTheServerSends(t *testing.T) {
	if ui.AttentionChangedEvent != EventAttentionChanged || ui.TurnAsksTrigger != "sse:"+EventAttentionChanged+" from:body" {
		t.Errorf("the slot hears %q, the server sends %q", ui.TurnAsksTrigger, EventAttentionChanged)
	}
}
