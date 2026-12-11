package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/asklog"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
)

// askLogTeamPageFixture is newTeamPageFixture with the ask log ON
// (production's setting), so s.ext.Attention is askLoggingAttention.
func askLogTeamPageFixture(t *testing.T) *teamPageFixture {
	t.Helper()
	f := newTeamPageFixture(t, func(ext *Extensions, pool *pgxpool.Pool) {
		ext.AskLog = &AskLog{Store: asklog.NewPG(pool)}
	})
	if _, ok := f.srv.ext.Attention.(askLoggingAttention); !ok {
		t.Fatalf("the ask log is not on: s.ext.Attention is %T", f.srv.ext.Attention)
	}
	return f
}

// TestWithTheAskLogOnATeamMemberAnswersATeamsPageCard, over the real stores
// with the ask log on: a team member's answer to a team agent's page share
// card is recorded (teamPageCardAnswerer, through the wrapper), the link goes
// live, and the ask log records the card answered (the settle goes through
// the wrapper's capture). Red at origin/main: the wrapper hid the door, so
// the answer was refused ("This card cannot be answered by a team member on
// this server.").
func TestWithTheAskLogOnATeamMemberAnswersATeamsPageCard(t *testing.T) {
	f := askLogTeamPageFixture(t)
	id := f.teamPage(t, "Launch")
	out := f.teamTool(t, pageShareRequestTool, map[string]any{"page_id": id})
	ask := pnum(out["ask_id"])
	if ask <= 0 {
		t.Fatalf("share request: %v", out)
	}
	member := authz.WithPrincipal(context.Background(), f.srv.principalFor(context.Background(), f.viewer, authz.ViaSession))
	a, err := f.srv.answerAskFrom(member, ask, pageShareApproveLabel, attention.AnswerSource{})
	if err != nil || a.Status != attention.Answered {
		t.Fatalf("a member approving the team's share card: %+v %v; want it answered", a, err)
	}
	if l, _ := f.pages.LinkByAsk(f.asTeam(f.teamA), ask); l.State != pages.LinkLive {
		t.Fatalf("after the member's tap the link is %s; want live", l.State)
	}
	var logged *asklog.Ask
	for _, r := range asksOf(t, f.srv, f.teamA) {
		if r.Kind == asklog.KindAttention && r.SourceRef == strconv.FormatInt(ask, 10) {
			logged = &r
		}
	}
	if logged == nil || logged.Outcome != asklog.OutcomeAnswered || logged.Answer != pageShareApproveLabel {
		t.Fatalf("the ask log's row for the card: %+v; want it answered %q", logged, pageShareApproveLabel)
	}
}

// TestWithTheAskLogOnTheFollowsChipDraws, over the real stores with the ask
// log on: an officer's ask that follows an earlier one on the same item draws
// its "Follows ask #N" chip (followedAskReader, through the wrapper). Red at
// origin/main: the wrapper hid the read, so no chip drew.
func TestWithTheAskLogOnTheFollowsChipDraws(t *testing.T) {
	f := askLogTeamPageFixture(t)
	file := func(q string) attention.Ask {
		t.Helper()
		a, err := f.srv.ext.Attention.Create(f.srv.attentionPrincipal(context.Background(), f.creator), attention.New{
			Asker: attention.Asker{System: true, Label: officerAskLabel(builtinOfficerID)}, Question: q,
			Context: &attention.ItemContext{Officer: builtinOfficerID, ItemID: 4242, Kind: "plugin.plan", Subject: "s"}})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	earlier, later := file("Draft the thread?"), file("Post the thread now?")
	code, page := f.req(t, f.creator, http.MethodGet, askPagePath(later.ID), "", map[string]string{"Sec-Fetch-Dest": "document", "Sec-Fetch-Mode": "navigate"})
	if code != http.StatusOK {
		t.Fatalf("GET the later ask's page: %d %s", code, page)
	}
	if want := `data-ask-follows>Follows ask #` + strconv.FormatInt(earlier.ID, 10) + `</a>`; !strings.Contains(page, want) {
		t.Errorf("the later ask's page lacks %q", want)
	}
}

// TestWithTheAskLogOnAMembersRevokeWithdrawsTheTeamsPageCard, over the real
// stores with the ask log on: the creator (a member, not the team) revokes
// the team agent's pending link, so withdrawLinkCard cancels its card through
// the team door (teamPageCardCanceller, through the wrapper); the card ends
// cancelled and the ask log records it cancelled (the settle goes through
// the wrapper's capture). Red at origin/main: the wrapper hid the door, so
// the card stayed open over a revoked link.
func TestWithTheAskLogOnAMembersRevokeWithdrawsTheTeamsPageCard(t *testing.T) {
	f := askLogTeamPageFixture(t)
	id := f.teamPage(t, "Budget review")
	out := f.teamTool(t, pageShareRequestTool, map[string]any{"page_id": id})
	ask := pnum(out["ask_id"])
	if ask <= 0 {
		t.Fatalf("share request: %v", out)
	}
	l, err := f.pages.LinkByAsk(f.asTeam(f.teamA), ask)
	if err != nil {
		t.Fatal(err)
	}
	path := "/pages/" + strconv.FormatInt(id, 10) + "/links/" + strconv.FormatInt(l.ID, 10) + "/revoke"
	if code, body := f.req(t, f.creator, http.MethodPost, path, "", formHdr); code != http.StatusSeeOther {
		t.Fatalf("the creator's revoke: %d %s", code, body)
	}
	var status string
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT status FROM attention_asks WHERE id = $1`, ask).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" {
		t.Errorf("after the creator revoked the link its card is %q; want cancelled", status)
	}
	var logged *asklog.Ask
	for _, r := range asksOf(t, f.srv, f.teamA) {
		if r.Kind == asklog.KindAttention && r.SourceRef == strconv.FormatInt(ask, 10) {
			logged = &r
		}
	}
	if logged == nil || logged.Outcome != asklog.OutcomeCancelled {
		t.Fatalf("the ask log's row for the card: %+v; want it cancelled", logged)
	}
}
