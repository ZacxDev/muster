package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE INLINE ASK CARD'S SERVER HALF (ask_cards.go), over mentionAsks — the
// store whose Get answers EVERY owner's row (row-level security rolled back,
// the worst case) — so each refusal below is the server's own rule.

// linkWatcher is a session share link's holder: admitted AS the owner, through
// the link door.
func linkWatcher(owner int64) context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: owner, Role: authz.RoleMember, Via: authz.ViaSessionLink})
}

// teamMember is uid acting with role in team.
func teamMember(t *testing.T, uid, team int64, role authz.TeamRole) context.Context {
	t.Helper()
	ms, err := authz.NewMemberships([]authz.Membership{{Team: team, Role: role}})
	if err != nil {
		t.Fatal(err)
	}
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: uid, Role: authz.RoleMember, Via: authz.ViaSession, Teams: ms})
}

// TestASessionLinksHolderGetsNoControls: the holder is admitted as the owner,
// so every ownership rule says yes — and the card still carries no control,
// no link to the owner's Attention view, no name of the owner's computers, and
// is never re-read. The control: the owner's own session gets the controls.
// RED by mutation: without the link check the holder's card answers.
func TestASessionLinksHolderGetsNoControls(t *testing.T) {
	s, now := mentionServer(t)
	a := mentionAskRows(now)[askPlain]
	own, ok := s.askCardOf(cardsAs(1), a, askCardOwn)
	if !ok || own.AnswerPath != "/attention/asks/501/answer" || own.Href == "" || own.Source == "" || own.Static {
		t.Fatalf("the owner's own card: %+v", own)
	}
	w, ok := s.askCardOf(linkWatcher(1), a, askCardOwn)
	if !ok || w.AnswerPath != "" || len(w.Options) != 0 || w.Href != "" || w.Source != "" || w.StepUpHref != "" || !w.Static {
		t.Fatalf("a link holder's card: %+v", w)
	}
	inline, form := ui.AskCardHTML(w)
	if form != "" || strings.Contains(inline, "<button") || strings.Contains(inline, "<textarea") || strings.Contains(inline, "<a ") {
		t.Errorf("a link holder's card draws a control:\n%s%s", inline, form)
	}
	// The mirrored view's resolver, under the same holder.
	cards := s.mirrorAskCards(linkWatcher(1), func() string { return "ws" }, func() []string { return []string{"sess-a"} })
	m := mentionAskRows(now)[askPlain]
	m.Asker = attention.Asker{MirrorHost: "ws", MirrorSession: "sess-a", Label: "main:1 @ ws"}
	s.ext.Attention = mentionAsks{rows: map[int64]attention.Ask{askPlain: m}}
	if c, ok := cards(askPlain); !ok || c.AnswerPath != "" || !c.Static {
		t.Errorf("the view's card for a link holder: %+v %v", c, ok)
	}
}

// TestATeamViewerReadsAnOfficersAskWithoutControls: on an officer's chat the
// card is the scope owner's (a team's, here); a VIEWER of the team reads it
// without controls, an operator of the team answers it — the queue's own rule
// (teamWatcherOf). RED by mutation: drop the watcher check and the viewer
// answers.
func TestATeamViewerReadsAnOfficersAskWithoutControls(t *testing.T) {
	s, now := mentionServer(t)
	a := mentionAskRows(now)[askTeam]
	a.Asker = attention.Asker{System: true, Label: "officer"}
	viewer, ok := s.askCardOf(teamMember(t, 7, 900, authz.TeamViewer), a, askCardOfficer)
	if !ok || viewer.AnswerPath != "" {
		t.Errorf("a team viewer's officer card: %+v %v", viewer, ok)
	}
	op, ok := s.askCardOf(teamMember(t, 7, 900, authz.TeamOperator), a, askCardOfficer)
	if !ok || op.AnswerPath != "/attention/asks/507/answer" {
		t.Errorf("a team operator's officer card: %+v %v", op, ok)
	}
	// The same ask is no card at all on a session's chat: only one's OWN asks
	// are drawn there (askHasPage), as the chief's reply draws them.
	if _, ok := s.askCardOf(teamMember(t, 7, 900, authz.TeamOperator), a, askCardOwn); ok {
		t.Error("a team's ask drawn as a member's own")
	}
}

// TestAnAskWithFilesIsOpenedNotAnsweredOnItsCard: the card cannot show an
// ask's files, so it is not answered without them — Open, no control — while
// a notification's buttons (one tapped option, askAnswersByTap) are as they
// were. RED by mutation: drop the files case and the card answers.
func TestAnAskWithFilesIsOpenedNotAnsweredOnItsCard(t *testing.T) {
	s, now := mentionServer(t)
	a := mentionAskRows(now)[askPlain]
	a.Attachments = []attention.Attachment{{ID: "u1", Name: "plan.pdf"}}
	c, ok := s.askCardOf(cardsAs(1), a, askCardOwn)
	if !ok || c.AnswerPath != "" || c.Href == "" {
		t.Errorf("an ask with files: %+v %v", c, ok)
	}
	if !askAnswersByTap(a, 1) {
		t.Error("a notification no longer answers an ask with files by its option")
	}
	multi := mentionAskRows(now)[askMulti]
	if askAnswersByTap(multi, 1) || !askAnswersInline(multi, 1) {
		t.Error("a multi-select ask: a card answers it, a notification's one tap does not")
	}
}

// TestAForgedResultDrawsNoCard:an agent's chat whose attention_ask result
// names an ask ANOTHER agent raised — or another owner's, or one that does not
// exist — draws the call's row alone; the agent's own ask is drawn. The asker
// is the ask's, never the result's.
func TestAForgedResultDrawsNoCard(t *testing.T) {
	s, _ := mentionServer(t)
	row := func(id string) []ui.ChatLine {
		return []ui.ChatLine{
			{Kind: "tool_call", ToolID: "c1", ToolName: "attention_ask", Content: `{"question":"x"}`},
			{Kind: "tool_result", ToolID: "c1", ToolName: "attention_ask", ToolOK: true, Content: `{"id":` + id + `,"status":"pending"}`},
		}
	}
	if got := s.askCardsForChat(cardsAs(1), agents.ChatSession{AgentID: 41}, row("501")); got["c1"].ID != askPlain {
		t.Fatalf("the agent's own ask: %+v", got)
	}
	for name, c := range map[string]struct {
		agent int64
		id    string
		as    int64
	}{
		"another agent's ask":  {agent: 42, id: "501", as: 1},
		"another owner's ask":  {agent: 41, id: "505", as: 1},
		"an ask that is none":  {agent: 41, id: "999999", as: 1},
		"another viewer":       {agent: 41, id: "501", as: 2},
		"a question for chief": {agent: 41, id: "508", as: 1},
	} {
		if got := s.askCardsForChat(cardsAs(c.as), agents.ChatSession{AgentID: c.agent}, row(c.id)); len(got) != 0 {
			t.Errorf("%s: drew %+v", name, got)
		}
	}
}

// TestAChatReadsAsksForItsNewestCallsOnly: a chat with more attention_ask
// calls than the bound draws cards for its NEWEST 32 (each costs reads); the
// older ones are their plain rows.
func TestAChatReadsAsksForItsNewestCallsOnly(t *testing.T) {
	s, _ := mentionServer(t)
	var lines []ui.ChatLine
	for i := 0; i < 40; i++ {
		id := "c" + strconv.Itoa(i)
		lines = append(lines,
			ui.ChatLine{Kind: "tool_call", ToolID: id, ToolName: "attention_ask", Content: `{"question":"x"}`},
			ui.ChatLine{Kind: "tool_result", ToolID: id, ToolName: "attention_ask", ToolOK: true, Content: `{"id":501}`})
	}
	got := s.askCardsForChat(cardsAs(1), agents.ChatSession{AgentID: 41}, lines)
	if len(got) != 32 {
		t.Fatalf("%d cards, want 32", len(got))
	}
	if _, ok := got["c7"]; ok {
		t.Error("an old call drew a card")
	}
	if _, ok := got["c8"]; !ok {
		t.Error("the oldest of the newest 32 drew none")
	}
}

// TestTheLiveReadDrawsOnlyWhatTheViewerSees:GET /ui/ask-cards answers each
// named ask the viewer may see — in its CURRENT state — and leaves every other
// out, so an id says nothing of another owner's ask.
func TestTheLiveReadDrawsOnlyWhatTheViewerSees(t *testing.T) {
	s, _ := mentionServer(t)
	read := func(ctx context.Context, q string) string {
		r := httptest.NewRequest("GET", ui.AskCardsPath+"?"+q, nil).WithContext(ctx)
		w := httptest.NewRecorder()
		s.handleAskCards(w, r)
		return w.Body.String()
	}
	body := read(cardsAs(1), "id=501&id=502&id=505&id=508&id=999999&id=x")
	if strings.Count(body, `data-ask-card-row="`) != 2 || !strings.Contains(body, `data-ask-card="open" data-ask-card-id="501"`) ||
		!strings.Contains(body, `data-ask-card="answered" data-ask-card-id="502"`) {
		t.Errorf("owner 1's live read:\n%s", body)
	}
	for _, leak := range []string{"505", "508", "999999", "Owner two", "Chief only"} {
		if strings.Contains(body, leak) {
			t.Errorf("the live read names %q:\n%s", leak, body)
		}
	}
	if got := read(cardsAs(2), "id=501"); got != "" {
		t.Errorf("another viewer's live read of 501: %s", got)
	}
}

// TestAnEmptyCallsTurnStartsWhereItsInputSays: a call's lower bound
// (turnStartBound) is the row BEFORE its turn's input row — the previous
// turn's, stored as that turn ended — or, with none in the window, a TYPED
// input row's own time (stored as its turn begins). An untyped input row (a
// delivered answer's, a relay's) is stored AFTER its turn, so alone it bounds
// nothing: the asks its turn filed are earlier than it, and still match.
func TestAnEmptyCallsTurnStartsWhereItsInputSays(t *testing.T) {
	t0 := time.Date(2031, 3, 4, 12, 0, 0, 0, time.UTC)
	args := `{"question":"Which week?","options":["a","b"]}`
	rows := func(input ui.ChatLine, before ...ui.ChatLine) []ui.ChatLine {
		return append(before, input,
			ui.ChatLine{Role: "assistant", Kind: "tool_call", ToolID: "c1", ToolName: "attention_ask", Content: args, At: t0.Add(3 * time.Minute)},
			ui.ChatLine{Role: "assistant", Kind: "tool_result", ToolID: "c1", ToolName: "attention_ask", ToolOK: true, At: t0.Add(3 * time.Minute)})
	}
	prev := ui.ChatLine{Role: "assistant", Content: "earlier reply", At: t0}
	typed := ui.ChatLine{Role: "user", Content: "go", Typed: true, At: t0.Add(time.Minute)}
	delivered := ui.ChatLine{Role: "user", Content: "muster: your owner answered", At: t0.Add(3 * time.Minute)}
	for name, c := range map[string]struct {
		lines []ui.ChatLine
		want  time.Time
	}{
		"the previous turn's row":            {rows(typed, prev), t0},
		"a typed input row, first in window": {rows(typed), t0.Add(time.Minute)},
		"a delivered input row after a row":  {rows(delivered, prev), t0},
		"a delivered input row alone":        {rows(delivered), time.Time{}},
	} {
		calls := unnamedAskCalls(c.lines, ui.AttentionAskTool, attentionAskCallKey)
		if len(calls) != 1 || !calls[0].from.Equal(c.want) {
			t.Errorf("%s: %+v, want from %v", name, calls, c.want)
		}
	}
	// A delivered turn's own ask, filed during the turn (before its input row
	// was stored), is its call's.
	calls := unnamedAskCalls(rows(delivered, prev), ui.AttentionAskTool, attentionAskCallKey)
	got := matchAskCalls(calls, []attention.Ask{{ID: 7, Question: "Which week?", Options: []string{"a", "b"}, CreatedAt: t0.Add(2 * time.Minute)}}, nil, nil)
	if got["c1"].ID != 7 {
		t.Errorf("a delivered turn's ask: %+v", got)
	}
}

// TestMatchAskCallsIsExactAndUnique: an opencode session stores its tool
// results empty, so a call's ask is found by what it asked (matchAskCalls):
// the ask whose stored question and options are exactly the call's, filed no
// later than the call's result row, that keep admits and no named result took
// — and nothing at all when the pairing is not unique, either way. Every
// fixture's time is the END of the turn, as a turn's rows are stored.
func TestMatchAskCallsIsExactAndUnique(t *testing.T) {
	end := time.Date(2031, 3, 4, 12, 0, 0, 0, time.UTC)
	ask := func(id int64, q string, ago time.Duration, opts ...string) attention.Ask {
		return attention.Ask{ID: id, Question: q, Options: opts, CreatedAt: end.Add(-ago)}
	}
	call := func(tool, q string, opts ...string) askCall {
		return askCall{toolID: tool, key: askShapeKey(q, opts), at: end}
	}
	cases := []struct {
		name  string
		calls []askCall
		cands []attention.Ask
		used  map[int64]bool
		keep  func(attention.Ask) bool
		want  map[string]int64
	}{
		{"two calls of one turn keep their own asks", []askCall{call("c1", "Which build?", "Stable", "Beta"), call("c2", "Which region?", "east", "west")},
			[]attention.Ask{ask(11, "Which build?", 40*time.Second, "Stable", "Beta"), ask(12, "Which region?", time.Second, "east", "west")},
			nil, nil, map[string]int64{"c1": 11, "c2": 12}},
		{"filed long before the rows were stored", []askCall{call("c1", "Which build?", "Stable")},
			[]attention.Ask{ask(11, "Which build?", 10*time.Minute, "Stable")}, nil, nil, map[string]int64{"c1": 11}},
		{"the store's cleaning: trimmed, blanks dropped", []askCall{call("c1", "  Which build? ", " Stable ", "", "Beta")},
			[]attention.Ask{ask(11, "Which build?", time.Second, "Stable", "Beta")}, nil, nil, map[string]int64{"c1": 11}},
		{"a refused call takes no other card", []askCall{call("c1", "Which build?", "Stable")},
			[]attention.Ask{ask(11, "Approve dispatch?", 0, "Start", "Don't start")}, nil, nil, map[string]int64{}},
		{"other options are another question", []askCall{call("c1", "Which build?", "Stable", "Beta")},
			[]attention.Ask{ask(11, "Which build?", time.Second, "Stable")}, nil, nil, map[string]int64{}},
		{"the same question filed twice: ambiguous", []askCall{call("c1", "Which build?", "Stable")},
			[]attention.Ask{ask(11, "Which build?", time.Hour, "Stable"), ask(12, "Which build?", time.Second, "Stable")}, nil, nil, map[string]int64{}},
		{"the same question asked twice: ambiguous", []askCall{call("c1", "Which build?", "Stable"), call("c2", "Which build?", "Stable")},
			[]attention.Ask{ask(11, "Which build?", time.Second, "Stable")}, nil, nil, map[string]int64{}},
		{"one a named result took", []askCall{call("c1", "Which build?", "Stable")},
			[]attention.Ask{ask(11, "Which build?", time.Second, "Stable")}, map[int64]bool{11: true}, nil, map[string]int64{}},
		{"filed before the turn began", []askCall{{toolID: "c1", key: askShapeKey("Which build?", []string{"Stable"}), from: end.Add(-time.Minute), at: end}},
			[]attention.Ask{ask(11, "Which build?", 2*time.Minute, "Stable")}, nil, nil, map[string]int64{}},
		{"filed at the turn's start", []askCall{{toolID: "c1", key: askShapeKey("Which build?", []string{"Stable"}), from: end.Add(-time.Minute), at: end}},
			[]attention.Ask{ask(11, "Which build?", time.Minute, "Stable")}, nil, nil, map[string]int64{"c1": 11}},
		{"filed after the rows were stored", []askCall{call("c1", "Which build?", "Stable")},
			[]attention.Ask{ask(11, "Which build?", -time.Minute, "Stable")}, nil, nil, map[string]int64{}},
		{"one keep refuses", []askCall{call("c1", "Which build?", "Stable")},
			[]attention.Ask{ask(11, "Which build?", time.Second, "Stable")}, nil, func(attention.Ask) bool { return false }, map[string]int64{}},
		{"keep decides between two", []askCall{call("c1", "Which build?", "Stable")},
			[]attention.Ask{ask(11, "Which build?", time.Second, "Stable"), ask(12, "Which build?", time.Second, "Stable")}, nil,
			func(a attention.Ask) bool { return a.ID == 12 }, map[string]int64{"c1": 12}},
	}
	for _, c := range cases {
		got := matchAskCalls(c.calls, c.cands, c.used, c.keep)
		ids := map[string]int64{}
		for k, a := range got {
			ids[k] = a.ID
		}
		if fmt.Sprint(ids) != fmt.Sprint(c.want) {
			t.Errorf("%s: %v, want %v", c.name, ids, c.want)
		}
	}
}
