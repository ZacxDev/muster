package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/users"
)

// THE CHIEF'S SLOTS CARD (chief_slots_card.go), over a real Postgres, the real
// chief-dispatch ledger and the real attention store: a start refused for the
// live cap raises ONE card (a second refusal reuses it); the card lists the
// agents holding the slots with their task, its status, their last activity
// and "Working now"; a Stop from the card stops that agent (stopped, not
// deleted: it keeps its task) and frees the slot, closes the card and tells the
// chief, after which a start succeeds; another owner, or an agent the card
// does not list, stops nothing; and chief_slots_card raises the card and
// stops nothing.
//
// ⚠ RED ON THE PRE-CHANGE TREE: TestALiveCapRefusalRaisesOneSlotsCard reads
// the queue with SQL and the tool's own refusal constant, both of which exist
// before this change, so it is red there for a behavioural reason (no card is
// ever raised). The Stop route, the tool and the rows are new surfaces.

// slotsFixture is the completed-task fixture (its recording Stop writes
// `stopped`), with the cap filled by the chief's own starts.
type slotsFixture struct {
	*completeStopFixture
	tasks   []notes.Note
	started []agents.Agent
}

func newSlotsFixture(t *testing.T) *slotsFixture {
	t.Helper()
	f := &slotsFixture{completeStopFixture: newCompleteStopFixture(t)}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE owner_id = $1`, f.owner)
	})
	return f
}

// fill has the chief start agents until its live cap is full.
func (f *slotsFixture) fill(t *testing.T) {
	t.Helper()
	for i := 0; i < plugins.MaxChiefLiveAgents; i++ {
		n := f.task(t, "slot fixture "+strconv.Itoa(i))
		f.tasks = append(f.tasks, n)
		f.started = append(f.started, f.dispatch(t, n))
	}
}

// openNotices is the owner's open notices, read with SQL (no new API).
func (f *slotsFixture) openNotices(t *testing.T) []int64 {
	t.Helper()
	rows, err := f.pool.Query(authz.System(context.Background()), `SELECT id FROM attention_asks
		WHERE owner_id = $1 AND kind = 'notice' AND status = 'open' AND question LIKE 'Chief''s slots are full%' ORDER BY id`, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

// stopFromCard posts a row's Stop as ctx's principal.
func (f *slotsFixture) stopFromCard(ctx context.Context, card, agent int64, back string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/attention/chief-slots/"+strconv.FormatInt(card, 10)+"/agents/"+strconv.FormatInt(agent, 10)+"/stop",
		strings.NewReader(url.Values{"back": {back}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(ctx)
	req.SetPathValue("ask", strconv.FormatInt(card, 10))
	req.SetPathValue("id", strconv.FormatInt(agent, 10))
	rec := httptest.NewRecorder()
	f.srv.handleChiefSlotsStop(rec, req)
	return rec
}

// slotsNotes is muster's slot notes in the chief's chat.
func (f *slotsFixture) slotsNotes(t *testing.T) []string {
	t.Helper()
	rows, err := f.pool.Query(f.asOwner, `SELECT content FROM chat_messages WHERE agent_id = $1 AND role = 'user' ORDER BY id`, f.chief.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		// Every slots note ends naming the card (open or closed).
		if strings.HasPrefix(c, "[muster] ") && (strings.Contains(c, "The slots card stays open") || strings.Contains(c, "The slots card is closed")) {
			out = append(out, c)
		}
	}
	return out
}

// capWords is "<live> of <cap>" with the cap full less freed: the live cap
// as plugins pins it, so the expectations follow the constant, not the card.
func capWords(freed int) string {
	return strconv.Itoa(plugins.MaxChiefLiveAgents-freed) + " of " + strconv.Itoa(plugins.MaxChiefLiveAgents)
}

// TestALiveCapRefusalRaisesOneSlotsCard: at the live cap a refused start
// raises exactly one open card on the owner's queue, and a second refused
// start reuses it (no second card). The refusal names the card.
func TestALiveCapRefusalRaisesOneSlotsCard(t *testing.T) {
	f := newSlotsFixture(t)
	f.fill(t)
	if got := f.openNotices(t); len(got) != 0 {
		t.Fatalf("control: with the cap just filled (nothing refused) the queue holds slots cards %v", got)
	}
	first := f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "refused one").ID})
	if !strings.Contains(first, chiefDispatchLiveCap[:40]) {
		t.Fatalf("at the cap a start answered %s; want the live cap's refusal", first)
	}
	cards := f.openNotices(t)
	if len(cards) != 1 {
		t.Fatalf("after one refusal the queue holds %d open slots cards (%v), want 1", len(cards), cards)
	}
	var out struct {
		Error     string `json:"error"`
		SlotsCard int64  `json:"slots_card"`
	}
	if err := json.Unmarshal([]byte(first), &out); err != nil || out.SlotsCard != cards[0] || out.Error != chiefDispatchLiveCap {
		t.Fatalf("the refusal %s does not name card %d with the live cap's sentence", first, cards[0])
	}
	second := f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "refused two").ID})
	if again := f.openNotices(t); len(again) != 1 || again[0] != cards[0] {
		t.Fatalf("a second refusal left open slots cards %v, want only %d", again, cards[0])
	}
	if !strings.Contains(second, `"slots_card":`+strconv.FormatInt(cards[0], 10)) {
		t.Fatalf("the second refusal %s does not reuse card %d", second, cards[0])
	}
}

// TestTheSlotsCardListsTheOccupants: the card lists every agent the chief
// started that holds a slot, each with its task's number and status, its last
// activity, "Working now" on the one whose turn runs, and a Stop.
func TestTheSlotsCardListsTheOccupants(t *testing.T) {
	f := newSlotsFixture(t)
	f.fill(t)
	sys := authz.System(context.Background())
	// Pairwise-distinct facts: the first agent's task is in review and it was
	// last active 3 days ago; the second's turn is running now.
	if _, err := f.pool.Exec(sys, `UPDATE notes SET status = 'ready_for_review' WHERE id = $1`, f.tasks[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(sys, `UPDATE agents SET activity_at = now() - interval '3 days 2 hours' WHERE id = $1`, f.started[0].ID); err != nil {
		t.Fatal(err)
	}
	if !f.srv.turns.enter(f.started[1].ID) {
		t.Fatal("fixture: the turn gate refused a turn")
	}
	defer f.srv.turns.leave(f.started[1].ID)
	f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "refused").ID})
	cards := f.openNotices(t)
	if len(cards) != 1 {
		t.Fatalf("open slots cards %v, want 1", cards)
	}
	a, err := f.srv.ext.Attention.Get(f.asOwner, cards[0])
	if err != nil {
		t.Fatal(err)
	}
	v := f.srv.chiefSlotsViewFor(f.asOwner, a, chiefSlotsBackFeed)
	if v == nil {
		t.Fatal("the owner's slots card draws no rows")
	}
	html := chiefSlotsCardHTML(v)
	if !strings.Contains(html, "Chief&#39;s slots are full: "+capWords(0)+" live") {
		t.Errorf("the card's headline is not the live count:\n%s", html)
	}
	rows := strings.Split(html, "<li ")[1:]
	if len(rows) != plugins.MaxChiefLiveAgents {
		t.Fatalf("the card draws %d rows, want %d:\n%s", len(rows), plugins.MaxChiefLiveAgents, html)
	}
	working := 0
	for i, ag := range f.started {
		row := rows[i]
		if !strings.Contains(row, `data-agent-id="`+strconv.FormatInt(ag.ID, 10)+`"`) {
			t.Errorf("row %d is not agent %d's:\n%s", i, ag.ID, row)
		}
		if !strings.Contains(row, ">Task #"+strconv.FormatInt(f.tasks[i].ID, 10)+"</a>") {
			t.Errorf("row %d does not name task %d:\n%s", i, f.tasks[i].ID, row)
		}
		if !strings.Contains(row, "slot fixture "+strconv.Itoa(i)) {
			t.Errorf("row %d does not carry its task's title:\n%s", i, row)
		}
		if !strings.Contains(row, "/attention/chief-slots/"+strconv.FormatInt(cards[0], 10)+"/agents/"+strconv.FormatInt(ag.ID, 10)+"/stop") {
			t.Errorf("row %d has no Stop for agent %d:\n%s", i, ag.ID, row)
		}
		if strings.Contains(row, chiefSlotsWorking) {
			working++
		}
	}
	if !strings.Contains(rows[0], "Ready for review") || !strings.Contains(rows[0], "Active <time") || !strings.Contains(rows[0], ">3d ago</time>") {
		t.Errorf("the first row does not say its task is in review and it was active 3d ago:\n%s", rows[0])
	}
	if strings.Contains(rows[2], "Ready for review") {
		t.Errorf("a row whose task is not in review says it is:\n%s", rows[2])
	}
	if working != 1 || !strings.Contains(rows[1], chiefSlotsWorking) || !strings.Contains(rows[1], "data-chief-slot-confirm") {
		t.Errorf("%d rows say Working now, want only the second, behind a confirm:\n%s", working, html)
	}
	if strings.Contains(rows[0], "data-chief-slot-confirm") {
		t.Errorf("an idle row's Stop is behind a confirm, want one tap:\n%s", rows[0])
	}
}

// TestAStopKeepsTheSlotsCardOpenAndMarksTheRow: a row's Stop stops that agent
// (status stopped, the agent and its task kept); the card STAYS OPEN, that
// row reads Stopped with no button while every other row keeps its Stop; the
// chief is told a slot is free, and the start the cap refused then succeeds.
func TestAStopKeepsTheSlotsCardOpenAndMarksTheRow(t *testing.T) {
	f := newSlotsFixture(t)
	f.fill(t)
	waiting := f.task(t, "approved but refused")
	f.call(f.chief, agentDispatchTool, map[string]any{"task_id": waiting.ID})
	cards := f.openNotices(t)
	if len(cards) != 1 {
		t.Fatalf("open slots cards %v, want 1", cards)
	}
	victim := f.started[2]
	rec := f.stopFromCard(f.asOwner, cards[0], victim.ID, chiefSlotsBackFeed)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("the Stop answered HTTP %d %s", rec.Code, rec.Body)
	}
	if loc := rec.Header().Get("Location"); loc != "/attention#ask-"+strconv.FormatInt(cards[0], 10) {
		t.Errorf("the Stop landed on %q; want the open card on the feed", loc)
	}
	if n := f.sp.stops(victim.ID, 1); n != 1 {
		t.Fatalf("agent %d was stopped %d time(s), want 1", victim.ID, n)
	}
	for _, a := range f.started {
		if a.ID != victim.ID && f.sp.stops(a.ID, 0) != 0 {
			t.Errorf("agent %d, not tapped, was stopped", a.ID)
		}
	}
	got, err := agents.NewPG(f.pool).Get(f.asOwner, victim.ID)
	if err != nil {
		t.Fatalf("the stopped agent is gone (a Stop must not delete): %v", err)
	}
	if got.Status != agents.StatusStopped || got.NoteID == nil || *got.NoteID != f.tasks[2].ID {
		t.Fatalf("the stopped agent: status %q, task %v; want stopped on task %d", got.Status, got.NoteID, f.tasks[2].ID)
	}
	if n, err := f.notes.Get(f.asOwner, f.tasks[2].ID); err != nil || n.Status == notes.StatusComplete {
		t.Fatalf("the stopped agent's task: %+v %v; want it kept, not completed", n.Status, err)
	}
	card, err := f.srv.ext.Attention.Get(f.asOwner, cards[0])
	if err != nil || card.Status != attention.Open {
		t.Fatalf("the card after one Stop: %q %v; want it still open", card.Status, err)
	}
	html := chiefSlotsCardHTML(f.srv.chiefSlotsViewFor(f.asOwner, card, chiefSlotsBackFeed))
	rows := strings.Split(html, "<li ")[1:]
	if len(rows) != plugins.MaxChiefLiveAgents {
		t.Fatalf("the open card draws %d rows, want all %d it lists:\n%s", len(rows), plugins.MaxChiefLiveAgents, html)
	}
	for i, row := range rows {
		stopped := strings.Contains(row, "data-chief-slot-stopped>Stopped<")
		hasStop := strings.Contains(row, "data-chief-slot-stop>")
		if i == 2 && (!stopped || hasStop) {
			t.Errorf("the stopped agent's row does not read Stopped without a button:\n%s", row)
		}
		if i != 2 && (stopped || !hasStop) {
			t.Errorf("row %d (agent %d, running) lost its Stop:\n%s", i, f.started[i].ID, row)
		}
	}
	if !strings.Contains(html, "Chief&#39;s slots: "+capWords(1)+" live") {
		t.Errorf("the headline is not the live count after the Stop:\n%s", html)
	}
	if ns := f.slotsNotes(t); len(ns) != 1 || !strings.Contains(ns[0], "id "+strconv.FormatInt(victim.ID, 10)+") from the slots card") ||
		!strings.Contains(ns[0], capWords(1)+" — a slot is free") || !strings.Contains(ns[0], "stays open") {
		t.Fatalf("the chief's notes about the stop: %q; want one saying a slot is free and the card stays open", ns)
	}
	// The stopped row stops nothing again.
	if rec := f.stopFromCard(f.asOwner, cards[0], victim.ID, chiefSlotsBackFeed); rec.Code != http.StatusConflict {
		t.Errorf("a second Stop of the stopped agent answered HTTP %d, want 409", rec.Code)
	}
	text := f.call(f.chief, agentDispatchTool, map[string]any{"task_id": waiting.ID})
	if strings.Contains(text, `"error"`) || !strings.Contains(text, `"agent_id"`) {
		t.Fatalf("after the Stop, the refused start is still refused: %s", text)
	}
}

// TestTheSlotsCardClosesWhenTheLastListedAgentStops: two stops in one sitting
// — the first keeps the card open, the second (its last running agent)
// closes it, lands settled on the feed, and tells the chief; a closed card
// stops nothing more.
func TestTheSlotsCardClosesWhenTheLastListedAgentStops(t *testing.T) {
	f := newSlotsFixture(t)
	pair := []agents.Agent{f.dispatch(t, f.task(t, "pair one")), f.dispatch(t, f.task(t, "pair two"))}
	var raised struct {
		SlotsCard int64 `json:"slots_card"`
	}
	if err := json.Unmarshal([]byte(f.call(f.chief, chiefSlotsCardTool, map[string]any{})), &raised); err != nil || raised.SlotsCard <= 0 {
		t.Fatalf("raise the card: %+v %v", raised, err)
	}
	id := raised.SlotsCard
	// A start made after the card was raised holds a slot but is not on it.
	late := f.dispatch(t, f.task(t, "not on the card"))
	if rec := f.stopFromCard(f.asOwner, id, late.ID, chiefSlotsBackFeed); rec.Code != http.StatusConflict {
		t.Errorf("a Stop of an agent the card does not list answered HTTP %d, want 409", rec.Code)
	}
	f.mustNotStop(t, late.ID, "a Stop of an agent the card does not list")
	if rec := f.stopFromCard(f.asOwner, id, pair[0].ID, chiefSlotsBackFeed); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/attention#ask-"+strconv.FormatInt(id, 10) {
		t.Fatalf("the first Stop: HTTP %d to %q; want the open card", rec.Code, rec.Header().Get("Location"))
	}
	if a, _ := f.srv.ext.Attention.Get(f.asOwner, id); a.Status != attention.Open {
		t.Fatalf("after the first of two Stops the card is %q, want open", a.Status)
	}
	rec := f.stopFromCard(f.asOwner, id, pair[1].ID, chiefSlotsBackFeed)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/attention?settled="+strconv.FormatInt(id, 10)+"#ask-"+strconv.FormatInt(id, 10) {
		t.Fatalf("the last Stop: HTTP %d to %q; want the card settled on the feed", rec.Code, rec.Header().Get("Location"))
	}
	if a, _ := f.srv.ext.Attention.Get(f.asOwner, id); a.Status != attention.Cancelled {
		t.Fatalf("after its last running agent stopped the card is %q, want closed", a.Status)
	}
	if ns := f.slotsNotes(t); len(ns) != 2 || !strings.Contains(ns[1], "The slots card is closed") {
		t.Fatalf("the chief's notes: %q; want two, the second saying the card closed", ns)
	}
	if rec := f.stopFromCard(f.asOwner, id, late.ID, chiefSlotsBackFeed); rec.Code != http.StatusNotFound {
		t.Errorf("a Stop through the closed card answered HTTP %d, want 404", rec.Code)
	}
	f.mustNotStop(t, late.ID, "a Stop through the closed card")
}

// TestDismissClosesTheSlotsCard: the owner's Dismiss closes the card, and the
// dismissed card stops nothing.
func TestDismissClosesTheSlotsCard(t *testing.T) {
	f := newSlotsFixture(t)
	f.fill(t)
	f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "refused").ID})
	cards := f.openNotices(t)
	if len(cards) != 1 {
		t.Fatalf("open slots cards %v, want 1", cards)
	}
	req := httptest.NewRequest(http.MethodPost, "/attention/asks/"+strconv.FormatInt(cards[0], 10)+"/cancel", nil)
	req = req.WithContext(f.asOwner)
	req.SetPathValue("id", strconv.FormatInt(cards[0], 10))
	rec := httptest.NewRecorder()
	f.srv.handleAttentionCancelForm(rec, req)
	if rec.Code >= 400 {
		t.Fatalf("Dismiss answered HTTP %d %s", rec.Code, rec.Body)
	}
	if a, _ := f.srv.ext.Attention.Get(f.asOwner, cards[0]); a.Status != attention.Cancelled {
		t.Fatalf("after Dismiss the card is %q, want closed", a.Status)
	}
	if rec := f.stopFromCard(f.asOwner, cards[0], f.started[0].ID, chiefSlotsBackFeed); rec.Code != http.StatusNotFound {
		t.Errorf("a Stop through the dismissed card answered HTTP %d, want 404", rec.Code)
	}
	f.mustNotStop(t, f.started[0].ID, "a Stop through the dismissed card")
}

// TestALaterRefusalRefreshesTheOpenSlotsCard: a card raised with two
// occupants, then a refusal at the cap after the starts that fill it: the SAME
// card now lists all of them, in the order they were added, and no second card.
func TestALaterRefusalRefreshesTheOpenSlotsCard(t *testing.T) {
	f := newSlotsFixture(t)
	first := []agents.Agent{f.dispatch(t, f.task(t, "early one")), f.dispatch(t, f.task(t, "early two"))}
	var raised struct {
		SlotsCard int64 `json:"slots_card"`
	}
	if err := json.Unmarshal([]byte(f.call(f.chief, chiefSlotsCardTool, map[string]any{})), &raised); err != nil || raised.SlotsCard <= 0 {
		t.Fatalf("raise the card: %+v %v", raised, err)
	}
	a, _ := f.srv.ext.Attention.Get(f.asOwner, raised.SlotsCard)
	if want := []int64{first[0].ID, first[1].ID}; !slices.Equal(a.ChiefSlotsAgents, want) {
		t.Fatalf("the raised card lists %v, want %v", a.ChiefSlotsAgents, want)
	}
	var later []agents.Agent
	for i := len(first); i < plugins.MaxChiefLiveAgents; i++ {
		later = append(later, f.dispatch(t, f.task(t, "later "+strconv.Itoa(i))))
	}
	text := f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "refused").ID})
	if !strings.Contains(text, `"slots_card":`+strconv.FormatInt(raised.SlotsCard, 10)) {
		t.Fatalf("the refusal %s does not name the open card %d", text, raised.SlotsCard)
	}
	var all []int64
	for _, ag := range append(first, later...) {
		all = append(all, ag.ID)
	}
	a, _ = f.srv.ext.Attention.Get(f.asOwner, raised.SlotsCard)
	if !slices.Equal(a.ChiefSlotsAgents, all) {
		t.Fatalf("after the refusal the card lists %v, want %v", a.ChiefSlotsAgents, all)
	}
	var open int
	if err := f.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM attention_asks WHERE owner_id = $1 AND chief_slots AND status = 'open'`,
		f.owner).Scan(&open); err != nil || open != 1 {
		t.Fatalf("open slots cards: %d %v, want 1", open, err)
	}
}

// TestTheSlotsCardStopsOnlyWhatItLists: another owner cannot stop through the
// card — not with the owner's card (row-level security: not found), not with
// their own card naming the owner's agent (not one of their slots) — and the
// owner's own card does not stop an agent it does not list (one started by
// hand). Nothing is stopped by any of them.
func TestTheSlotsCardStopsOnlyWhatItLists(t *testing.T) {
	f := newSlotsFixture(t)
	f.fill(t)
	f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "refused").ID})
	cards := f.openNotices(t)
	if len(cards) != 1 {
		t.Fatalf("open slots cards %v, want 1", cards)
	}
	target := f.started[0]

	other := f.newMember(t)
	asOther := f.as(other)
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM attention_asks WHERE owner_id = $1`, other)
	})
	if rec := f.stopFromCard(asOther, cards[0], target.ID, chiefSlotsBackFeed); rec.Code != http.StatusNotFound {
		t.Errorf("another owner's Stop on the owner's card answered HTTP %d, want 404", rec.Code)
	}
	theirs, err := f.srv.ext.Attention.Create(asOther, attention.New{Asker: attention.Asker{System: true, Label: chiefSlotsLabel},
		Question: "Chief's slots are full: 0 of 5 live", Notice: true, ChiefSlots: true, ChiefSlotsAgents: []int64{target.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if rec := f.stopFromCard(asOther, theirs.ID, target.ID, chiefSlotsBackFeed); rec.Code != http.StatusConflict {
		t.Errorf("another owner's Stop on their own card naming the owner's agent answered HTTP %d, want 409", rec.Code)
	}
	byHand := f.byHand(t, f.tasks[1], "slots-by-hand")
	if rec := f.stopFromCard(f.asOwner, cards[0], byHand.ID, chiefSlotsBackFeed); rec.Code != http.StatusConflict {
		t.Errorf("the owner's Stop of an agent the card does not list answered HTTP %d, want 409", rec.Code)
	}
	// An ask of the owner's that is not a slots card is no door either.
	plain, err := f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: attention.Asker{System: true, Label: "muster"},
		Question: "A plain notice of the owner's", Notice: true})
	if err != nil {
		t.Fatal(err)
	}
	if rec := f.stopFromCard(f.asOwner, plain.ID, target.ID, chiefSlotsBackFeed); rec.Code != http.StatusNotFound {
		t.Errorf("a Stop through a notice that is no slots card answered HTTP %d, want 404", rec.Code)
	}
	f.mustNotStop(t, target.ID, "another owner's Stops")
	f.mustNotStop(t, byHand.ID, "a Stop of an agent the card does not list")
	if got := f.agentStatus(t, byHand.ID); got != agents.StatusRunning {
		t.Errorf("the hand-started agent is %q, want running", got)
	}
}

// TestTheSlotsCardIsItsOwnersEvenToThoseWhoReadIt: attention_asks is
// team-shared (0127), so row-level security lets a team member read the
// team's card, which is not theirs. Its Stop is still its owner's only
// (card.Owner == the reader): the member is refused as not found, and nothing
// stops. The member is shown to READ the card first (the positive control),
// so the refusal is the owner check's, not row-level security's.
func TestTheSlotsCardIsItsOwnersEvenToThoseWhoReadIt(t *testing.T) {
	f := newSlotsFixture(t)
	f.fill(t)
	f.call(f.chief, agentDispatchTool, map[string]any{"task_id": f.task(t, "refused").ID})
	cards := f.openNotices(t)
	if len(cards) != 1 {
		t.Fatalf("open slots cards %v, want 1", cards)
	}
	target := f.started[0]
	sys := authz.System(context.Background())

	// (An admin's session does not read another owner's card: attention_asks'
	// team_read policy admits the owner, the owner's teams, and scope 'all',
	// which only authz.System carries. The team member is the reader that
	// row-level security lets through.)
	// A team the owner manages, a second person its operator, and the team's
	// own slots card listing the owner's agent.
	store := users.NewPG(f.pool)
	by := users.Actor{UserID: authz.OperatorUserID, Via: authz.ViaSession}
	team, err := store.CreateTeam(sys, by, "Slots team "+strconv.FormatInt(time.Now().UnixNano(), 36), f.owner)
	if err != nil {
		t.Fatal(err)
	}
	mate := f.newMember(t)
	if err := store.SetTeamMember(sys, by, team.ID, mate, authz.TeamOperator); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := authz.System(context.Background())
		_, _ = f.pool.Exec(bg, `DELETE FROM attention_asks WHERE owner_id = $1`, team.ID)
		_, _ = f.pool.Exec(bg, `DELETE FROM team_members WHERE team_id = $1`, team.ID)
		_, _ = f.pool.Exec(bg, `DELETE FROM audit_log WHERE object = $1 OR team_id = $2`, users.TeamObject(team.ID), team.ID)
		_, _ = f.pool.Exec(bg, `DELETE FROM users WHERE id = $1`, team.ID)
	})
	var teamCard int64
	if err := f.pool.QueryRow(sys, `INSERT INTO attention_asks (owner_id, system_asker, asker_label, question, expires_at, kind, chief_slots, chief_slots_agents)
		VALUES ($1, true, 'Chief''s slots', 'Chief''s slots are full', now() + interval '1 day', 'notice', true, ARRAY[$2]::bigint[]) RETURNING id`,
		team.ID, target.ID).Scan(&teamCard); err != nil {
		t.Fatal(err)
	}
	ms, err := authz.NewMemberships([]authz.Membership{{Team: team.ID, Role: authz.TeamOperator}})
	if err != nil {
		t.Fatal(err)
	}
	asMate := authz.WithPrincipal(context.Background(), authz.Principal{UserID: mate, Role: authz.RoleMember, Via: authz.ViaSession, Teams: ms})
	if a, err := f.srv.ext.Attention.Get(asMate, teamCard); err != nil || a.ID != teamCard {
		t.Fatalf("control: the team member cannot read the team's card (%v), so this case would not reach the owner check", err)
	}
	if rec := f.stopFromCard(asMate, teamCard, target.ID, chiefSlotsBackFeed); rec.Code != http.StatusNotFound {
		t.Errorf("a team member's Stop on the team's card answered HTTP %d, want 404 (the card is its owner's)", rec.Code)
	}
	f.mustNotStop(t, target.ID, "a team member's Stop on a card not theirs")
}

// TestCompletingAListedAgentsTaskSettlesTheSlotsCard: the most common way a
// slot frees. Completing the task of an agent the card lists marks its row
// Stopped and notes the chief; completing the last one running closes it.
func TestCompletingAListedAgentsTaskSettlesTheSlotsCard(t *testing.T) {
	f := newSlotsFixture(t)
	t1, t2 := f.task(t, "complete one"), f.task(t, "complete two")
	pair := []agents.Agent{f.dispatch(t, t1), f.dispatch(t, t2)}
	var raised struct {
		SlotsCard int64 `json:"slots_card"`
	}
	if err := json.Unmarshal([]byte(f.call(f.chief, chiefSlotsCardTool, map[string]any{})), &raised); err != nil || raised.SlotsCard <= 0 {
		t.Fatalf("raise the card: %+v %v", raised, err)
	}
	id := raised.SlotsCard
	notesNow := func(want int) []string {
		deadline := time.Now().Add(3 * time.Second)
		for {
			ns := f.slotsNotes(t)
			if len(ns) >= want || time.Now().After(deadline) {
				return ns
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	f.humanPatch(t, t1.ID, notes.StatusComplete)
	if n := f.sp.stops(pair[0].ID, 1); n != 1 {
		t.Fatalf("completing task %d stopped its agent %d time(s), want 1", t1.ID, n)
	}
	ns := notesNow(1)
	if len(ns) != 1 || !strings.Contains(ns[0], "id "+strconv.FormatInt(pair[0].ID, 10)+") because its task was completed") ||
		!strings.Contains(ns[0], "stays open") {
		t.Fatalf("the chief's notes after the completion: %q; want one naming the completed task's agent, the card open", ns)
	}
	card, _ := f.srv.ext.Attention.Get(f.asOwner, id)
	if card.Status != attention.Open {
		t.Fatalf("after one of two listed agents stopped the card is %q, want open", card.Status)
	}
	html := chiefSlotsCardHTML(f.srv.chiefSlotsViewFor(f.asOwner, card, chiefSlotsBackFeed))
	rows := strings.Split(html, "<li ")[1:]
	if len(rows) != 2 || !strings.Contains(rows[0], "data-chief-slot-stopped>Stopped<") || !strings.Contains(rows[1], "data-chief-slot-stop>") {
		t.Fatalf("the card after the completion does not mark the first row Stopped and keep the second's Stop:\n%s", html)
	}
	f.humanPatch(t, t2.ID, notes.StatusComplete)
	if n := f.sp.stops(pair[1].ID, 1); n != 1 {
		t.Fatalf("completing task %d stopped its agent %d time(s), want 1", t2.ID, n)
	}
	ns = notesNow(2)
	if len(ns) != 2 || !strings.Contains(ns[1], "The slots card is closed") {
		t.Fatalf("the chief's notes after the last completion: %q; want a second saying the card closed", ns)
	}
	if card, _ := f.srv.ext.Attention.Get(f.asOwner, id); card.Status != attention.Cancelled {
		t.Fatalf("after its last listed agent's task completed the card is %q, want closed", card.Status)
	}
}

// TestTheChiefSlotsToolRaisesTheCardAndStopsNothing: chief_slots_card with no
// live slot raises nothing; with some it raises the card (once: a second call
// reuses it), and it stops no agent, whatever it is passed.
func TestTheChiefSlotsToolRaisesTheCardAndStopsNothing(t *testing.T) {
	f := newSlotsFixture(t)
	if text := f.call(f.chief, chiefSlotsCardTool, map[string]any{}); errorText(t, text) != chiefSlotsNoneHeld {
		t.Fatalf("with no live slot the tool answered %s; want %q", text, chiefSlotsNoneHeld)
	}
	near := []agents.Agent{f.dispatch(t, f.task(t, "near one")), f.dispatch(t, f.task(t, "near two"))}
	var first struct {
		SlotsCard int64 `json:"slots_card"`
		Raised    bool  `json:"raised"`
		Budget    struct {
			Live int `json:"live"`
		} `json:"budget"`
	}
	if err := json.Unmarshal([]byte(f.call(f.chief, chiefSlotsCardTool, map[string]any{"agent_id": near[0].ID})), &first); err != nil ||
		first.SlotsCard <= 0 || !first.Raised || first.Budget.Live != 2 {
		t.Fatalf("the tool's first answer: %+v %v; want a raised card with live 2", first, err)
	}
	a, err := f.srv.ext.Attention.Get(f.asOwner, first.SlotsCard)
	if err != nil || !a.ChiefSlots || a.Kind != attention.KindNotice || !strings.HasPrefix(a.Question, "Chief's slots are nearly full: 2 of "+strconv.Itoa(plugins.MaxChiefLiveAgents)+" live") {
		t.Fatalf("the raised card: %+v %v", a, err)
	}
	var second struct {
		SlotsCard int64 `json:"slots_card"`
		Raised    bool  `json:"raised"`
	}
	if err := json.Unmarshal([]byte(f.call(f.chief, chiefSlotsCardTool, map[string]any{})), &second); err != nil ||
		second.SlotsCard != first.SlotsCard || second.Raised {
		t.Fatalf("the tool's second answer: %+v %v; want card %d reused", second, err, first.SlotsCard)
	}
	for _, ag := range near {
		f.mustNotStop(t, ag.ID, "chief_slots_card")
	}
}

// TestTheSlotsStopRouteIsTheRegisteredOne: the literal pattern the route is
// registered under (provisioner_seam_test derives routes from literals) is
// the path the card's rows post to.
func TestTheSlotsStopRouteIsTheRegisteredOne(t *testing.T) {
	if chiefSlotsStopPath != "/attention/chief-slots/{ask}/agents/{id}/stop" {
		t.Fatalf("chiefSlotsStopPath = %q; the registered route is /attention/chief-slots/{ask}/agents/{id}/stop", chiefSlotsStopPath)
	}
}
