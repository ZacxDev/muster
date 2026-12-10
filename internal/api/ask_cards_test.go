package api

import (
	"context"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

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
	if got := s.askCardsForChat(cardsAs(1), 41, row("501")); got["c1"].ID != askPlain {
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
		if got := s.askCardsForChat(cardsAs(c.as), c.agent, row(c.id)); len(got) != 0 {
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
	got := s.askCardsForChat(cardsAs(1), 41, lines)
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

// TestAskAtCallTakesTheAskFiledDuringTheCall: an opencode session stores its
// tool results empty, so the call's ask is the agent's own filed while the
// call ran — the nearest, never one taken by another call, never one filed
// outside the call (by more than the slack).
func TestAskAtCallTakesTheAskFiledDuringTheCall(t *testing.T) {
	t0 := time.Date(2031, 3, 4, 12, 0, 0, 0, time.UTC)
	asks := []attention.Ask{{ID: 1, CreatedAt: t0.Add(-time.Minute)}, {ID: 2, CreatedAt: t0.Add(300 * time.Millisecond)},
		{ID: 3, CreatedAt: t0.Add(900 * time.Millisecond)}, {ID: 4, CreatedAt: t0.Add(time.Hour)}}
	if a, ok := askAtCall(asks, map[int64]bool{}, t0, t0.Add(time.Second)); !ok || a.ID != 2 {
		t.Errorf("the nearest: %+v %v", a, ok)
	}
	if a, ok := askAtCall(asks, map[int64]bool{2: true}, t0, t0.Add(time.Second)); !ok || a.ID != 3 {
		t.Errorf("one taken: %+v %v", a, ok)
	}
	if _, ok := askAtCall(asks, map[int64]bool{2: true, 3: true}, t0, t0.Add(time.Second)); ok {
		t.Error("an ask filed outside the call was taken")
	}
	if _, ok := askAtCall(asks, map[int64]bool{}, time.Time{}, t0); ok {
		t.Error("a call with no time took an ask")
	}
}
