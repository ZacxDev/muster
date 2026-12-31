package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/provision"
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
// draws the ask the chief stamped with THIS chat after its newest stored reply
// (608, the chief's card), and not its unstamped one (607: asked in no chat) —
// whether or not a turn is still counted there: the stored rows decide, and a
// turn's count ends before its rows are stored ("THE ROWS DECIDE").
func TestTheSlotsReadDrawsTheChiefsStampedAskOnly(t *testing.T) {
	s, _ := turnAsksFixture(t, turnSession)
	chief := agents.Agent{ID: 40, Name: "chief", OwnerID: 1}
	for _, counted := range []bool{false, true} {
		end := func() bool { return false }
		if counted {
			_, end = s.sessionTurns.beginEdge("sk-chief")
		}
		html := turnSlot(t, s, cardsAs(1), chief, "sk-chief")
		end()
		if !strings.Contains(html, `data-ask-card="open" data-ask-card-id="608"`) || strings.Contains(html, `data-ask-card-id="607"`) {
			t.Errorf("the chief's slot (a turn counted: %v): want 608 and not 607:\n%s", counted, html)
		}
	}
}

// TestTheSlotListensForTheEventTheServerSends: the slot's trigger names the
// event the server broadcasts on every change of the asks (an invariant
// guard: a rename on one side would leave the slot deaf).
func TestTheSlotListensForTheEventTheServerSends(t *testing.T) {
	if ui.AttentionChangedEvent != EventAttentionChanged || ui.TurnAsksTrigger != "sse:"+EventAttentionChanged+" from:body delay:50ms, muster:live-catch-up" {
		t.Errorf("the slot hears %q, the server sends %q", ui.TurnAsksTrigger, EventAttentionChanged)
	}
}

// TestAFullWindowWithNoReplyDoesNotReachBackToTheSessionsStart: the slot reads
// the chat's newest turnAsksWindow rows; when none of them is a reply (a long
// run of the owner's lines), the turn began before the window's oldest row,
// never at the session's start — so an ask filed before that row (603, 605:
// drawn by the log, if anywhere) is not the slot's, while the turn's own
// (601, 602, after it) are. Fewer rows than the window: the session's start.
func TestAFullWindowWithNoReplyDoesNotReachBackToTheSessionsStart(t *testing.T) {
	s, turnAt := turnAsksFixture(t, turnSession)
	var msgs []agents.ChatMessage
	for i := 0; i < turnAsksWindow+10; i++ {
		msgs = append(msgs, agents.ChatMessage{ID: int64(100 + i), Role: "user", TypedBy: 1, Content: "a line of the owner's",
			CreatedAt: turnAt.Add(2*time.Minute + time.Duration(i)*time.Second)})
	}
	ext := s.ext
	ag := ext.Agents.(turnAsksAgents)
	ag.msgs = msgs
	ext.Agents = ag
	s.UseExtensions(ext)
	html := turnSlot(t, s, cardsAs(1), agents.Agent{ID: 41, Name: "fix-login", OwnerID: 1}, "sk-fix-login")
	for _, want := range []string{`data-ask-card-id="601"`, `data-ask-card-id="602"`} {
		if !strings.Contains(html, want) {
			t.Errorf("the slot lacks %s:\n%s", want, html)
		}
	}
	for _, leak := range []string{`data-ask-card-id="603"`, `data-ask-card-id="605"`} {
		if strings.Contains(html, leak) {
			t.Errorf("a full window reached back to the session's start, drawing %s:\n%s", leak, html)
		}
	}
	// The control: the same rows, not a full window — the session's start.
	if got := turnAsksSince(agents.ChatSession{CreatedAt: turnAt.Add(-time.Hour)}, chatLinesOf(msgs[:3]), false); !got.Equal(turnAt.Add(-time.Hour)) {
		t.Errorf("fewer rows than the window: since %v, want the session's start", got)
	}
}

// teamTurnAsks is turnAsksStore whose session list also returns a TEAM's ask
// the agent raised — what row-level security would let through if the query
// did not name the owner: the worst case, so only the card's rule decides.
type teamTurnAsks struct{ turnAsksStore }

func (m teamTurnAsks) SessionAsks(_ context.Context, q attention.SessionAsksQuery) ([]attention.Ask, error) {
	var out []attention.Ask
	for _, a := range m.rows {
		if a.Asker.AgentID == q.AgentID && a.Owner == 900 {
			out = append(out, a)
		}
	}
	return out, nil
}

// TestTheSlotsCardIsTheChatsOwn: a dispatched agent's slot draws askCardOwn's
// card — the viewer's own asks only — so a team's ask an operator of the team
// may read is not drawn there; the chief's chat draws askCardChief's, which
// does draw it, answerable. Swap the variants and one side fails.
func TestTheSlotsCardIsTheChatsOwn(t *testing.T) {
	s, turnAt := turnAsksFixture(t, turnSession)
	team := attention.Ask{ID: 690, Kind: attention.KindAsk, Owner: 900, Asker: attention.Asker{AgentID: 41, Label: "team-bot"},
		Question: "Team release window?", Options: []string{"tonight"}, Status: attention.Open, AskedSession: "sk-fix-login",
		CreatedAt: turnAt.Add(5 * time.Minute), ExpiresAt: turnAt.Add(time.Hour)}
	ext := s.ext
	ext.Attention = teamTurnAsks{turnAsksStore{mentionAsks{rows: map[int64]attention.Ask{690: team}}}}
	s.UseExtensions(ext)
	ctx := teamMember(t, 7, 900, authz.TeamOperator)
	sess := agents.ChatSession{ID: turnSession, AgentID: 41, SessionKey: "sk-fix-login"}
	if cards := s.chatTurnAsks(ctx, sess, nil, false, nil, false, ""); len(cards) != 0 {
		t.Errorf("an agent's chat draws a team's ask: %+v", cards)
	}
	cards := s.chatTurnAsks(ctx, sess, nil, false, nil, true, "")
	if len(cards) != 1 || cards[0].ID != 690 || cards[0].AnswerPath != askAnswerPath("690") {
		t.Errorf("the chief's chat: want the team's ask, answerable: %+v", cards)
	}
}

// countingProvisioner counts the instance reads the full log's status takes.
type countingProvisioner struct {
	Provisioner
	reads *int
}

func (p countingProvisioner) InstancesOf(context.Context, []agents.Agent) ([]provision.Instance, error) {
	*p.reads++
	return nil, nil
}

// TestTheSlotsPartReadsNoInstanceStatus: the slot's re-read runs on every
// change of the owner's asks, so its part takes no instance read (the full
// log's status); the full log, the control, does take one.
func TestTheSlotsPartReadsNoInstanceStatus(t *testing.T) {
	s, _ := turnAsksFixture(t, turnSession)
	reads := 0
	ext := s.ext
	ext.Provisioner = countingProvisioner{reads: &reads}
	s.UseExtensions(ext)
	get := func(q string) string {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/ui/agents/fix-login/chat-log?session=7"+q, nil).WithContext(cardsAs(1))
		r.SetPathValue("name", "fix-login")
		s.handleAgentChatLog(w, r)
		return w.Body.String()
	}
	if body := get("&part=turn-asks"); reads != 0 || !strings.Contains(body, `data-ask-card-id="601"`) {
		t.Errorf("the slot's part: %d instance reads (want 0):\n%s", reads, body)
	}
	get("")
	if reads == 0 {
		t.Errorf("the full log took no instance read: the counter sees nothing")
	}
}
