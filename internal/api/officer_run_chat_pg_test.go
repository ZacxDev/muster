package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/users"
)

// A RUN, OPENED AS A CHAT, through the real server, the real stores and a
// real officer instance (officer_run_chat.go; docs/officers-builtin.md "A run
// as a chat").
//
// ⚠ THIS FILE NAMES ONLY WHAT origin/main ALREADY HAS (its routes, helpers,
// stores and columns, but for the one this change adds — ran_by, written by
// SQL in the team test), so it compiles there and each test is shown RED
// against the code before the change, not merely absent.

// runChatKey is the session key of person uid's follow-up on owner's
// officer's run item, spelled out here (the contract), never derived from the
// code under test: "officer-chat:operator-<uid>-" and the first 8 bytes of the
// SHA-256 of "<owner>\x00<officer>\x00run\x00<item>", in lower-case hex.
func runChatKey(uid, owner int64, officer string, item int64) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(owner, 10) + "\x00" + officer + "\x00run\x00" + strconv.FormatInt(item, 10)))
	return "officer-chat:operator-" + strconv.FormatInt(uid, 10) + "-" + hex.EncodeToString(sum[:8])
}

// tRunFollowUpNote is what a follow-up's first turn says of its run.
const tRunFollowUpNote = "This chat follows up on one of your earlier runs"

// runItem queues one of owner's officer's items as its schedule "daily" does,
// its payload carrying prompt, and answers its id.
func runItem(t *testing.T, w *outboundWorld, owner int64, officer, prompt string) int64 {
	t.Helper()
	var id int64
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `INSERT INTO officer_items (owner_id, officer, kind, subject_key, payload, schedule_name)
		VALUES ($1, $2, 'example.daily', 'daily-'||$3::text, jsonb_build_object('prompt', $4::text), 'daily') RETURNING id`,
		owner, officer, strconv.FormatInt(time.Now().UnixNano(), 36), prompt).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// say stores one message in session sess of agent a, as its turns are stored.
func say(t *testing.T, w *outboundWorld, a agents.Agent, sess agents.ChatSession, role, text string) {
	t.Helper()
	if _, err := w.srv.ext.Agents.AddChatMessage(authz.System(w.ctx), agents.ChatMessage{AgentID: a.ID, SessionID: sess.ID, Role: role, Kind: "text", Content: text}); err != nil {
		t.Fatal(err)
	}
	// created_at is the database's clock: keep each message apart from the
	// claim around it.
	time.Sleep(30 * time.Millisecond)
}

// TestARunOpensAsAChatAndAFollowUpRunsInALaneOfItsOwn: the officer's
// instance runs a scheduled item in its own conversation — the prompt muster
// sent it, its claim, its work, its completion with a headline. Opened from
// the page (the Chat tab on that run), the run's card says what woke it, what
// it was sent and how it ended, and the log draws what it did there. A
// follow-up sent on the run goes to a chat lane of its own — the person's,
// for that run — never the instance's own conversation (where its next run
// goes, which stays its latest) and never the person's chat with it; the
// officer is told which run. The follow-up's answer is drawn on the run, and
// not in the person's own chat.
//
// RED at origin/main: the Chat tab ignored the run (no card, none of its
// conversation), and a send naming it went to the person's own chat.
func TestARunOpensAsAChatAndAFollowUpRunsInALaneOfItsOwn(t *testing.T) {
	canary := "rnc" + strconv.FormatInt(time.Now().UnixNano(), 36)
	gw := &laneChat{reply: func() (string, error) { return "Follow-up answer " + canary, nil }}
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw})
	item := runItem(t, w, 1, builtinOfficerID, "Count the new ad sets "+canary)
	own, err := w.srv.ext.Agents.LatestOrCreateSession(authz.System(w.ctx), w.agent.ID, w.agent.Name)
	if err != nil {
		t.Fatal(err)
	}
	say(t, w, w.agent, own, "user", "A prompt before this run "+canary)
	say(t, w, w.agent, own, "user", "New work for you "+canary)
	n := strconv.FormatInt(item, 10)
	if out := w.call(officers.ToolClaim, `{"item_id":"`+n+`"}`); isToolErr(out) {
		t.Fatalf("claim: %s", out)
	}
	time.Sleep(30 * time.Millisecond)
	say(t, w, w.agent, own, "assistant", "Checked the register "+canary)
	if out := w.call(officers.ToolComplete, `{"item_id":"`+n+`","outcome":"no_action","headline":"Daily run: no cuts","summary":"Six new ad sets are not in my register."}`); isToolErr(out) {
		t.Fatalf("complete: %s", out)
	}
	ownBefore, err := w.srv.ext.Agents.ListChatMessages(authz.System(w.ctx), own.ID)
	if err != nil {
		t.Fatal(err)
	}

	page := chatSection(w.officerPageOf(builtinOfficerID, "?tab=chat&run="+n))
	text := strings.Join(strings.Fields(visibleText(page)), " ")
	for _, want := range []string{"From its daily schedule", "Nothing to do Daily run: no cuts", "It was sent: New work for you " + canary, "With this data: prompt: Count the new ad sets " + canary,
		"New work for you " + canary, "Checked the register " + canary, "Above: what it did in this run. Below: your follow-up.", "Back to your chat with it"} {
		if !strings.Contains(text, want) {
			t.Errorf("the Chat tab on the run lacks %q:\n%.4000s", want, text)
		}
	}
	if strings.Contains(text, "A prompt before this run "+canary) {
		t.Errorf("the run's conversation starts before the turn that took it:\n%.4000s", text)
	}
	if !strings.Contains(page, `name="run" value="`+n+`"`) {
		t.Errorf("the run's message box does not name the run:\n%.3000s", page)
	}

	// The follow-up.
	before := len(gw.sent())
	if rec := w.post(tChatPath, url.Values{"text": {"Why no cuts?"}, "run": {n}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("the follow-up: %d %.400s", rec.Code, rec.Body.String())
	}
	w.srv.WaitForOfficerChats()
	sent := gw.sent()
	if len(sent) != before+1 {
		t.Fatalf("%d turns went out, want 1", len(sent)-before)
	}
	turn := sent[len(sent)-1]
	if want := runChatKey(1, 1, builtinOfficerID, item); turn.sessionKey != want || turn.sessionKey == tOperatorLane {
		t.Errorf("the follow-up went to %q, want its own lane %q (not the person's chat %q)", turn.sessionKey, want, tOperatorLane)
	}
	// …with the run's own messages, as stored: "Checked the register" is in
	// them only (not in the run's summary or headline).
	for _, want := range []string{tRunFollowUpNote, "Daily run: no cuts", "item " + n, "New work for you " + canary, "Checked the register " + canary} {
		if !strings.Contains(turn.text, want) {
			t.Errorf("the officer is not told %q:\n%s", want, turn.text)
		}
	}
	if strings.Contains(turn.text, "A prompt before this run "+canary) || strings.Contains(turn.text, officers.ToolProposeInstructions) {
		t.Errorf("the follow-up carries a message from before the run, or offers %s:\n%s", officers.ToolProposeInstructions, turn.text)
	}
	if !strings.HasSuffix(turn.text, "Why no cuts?") {
		t.Errorf("the turn does not end with the person's words:\n%s", turn.text)
	}
	// The instance's own conversation is untouched, and still its latest.
	ownAfter, err := w.srv.ext.Agents.ListChatMessages(authz.System(w.ctx), own.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ownAfter) != len(ownBefore) {
		t.Errorf("the instance's own conversation went from %d to %d messages: the follow-up wrote into it", len(ownBefore), len(ownAfter))
	}
	if latest, err := w.srv.ext.Agents.LatestOrCreateSession(authz.System(w.ctx), w.agent.ID, w.agent.Name); err != nil || latest.ID != own.ID {
		t.Errorf("the instance's latest session is %d (%v), want its own %d: the next run would go to the follow-up", latest.ID, err, own.ID)
	}
	// Drawn on the run, and not in the person's own chat.
	runLog := w.do("GET", tChatLogPath+"?run="+n, "", func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("HX-Request", "true")
	})
	if rl := runLog.Body.String(); runLog.Code != http.StatusOK || !strings.Contains(rl, "Follow-up answer "+canary) || !strings.Contains(rl, "Checked the register "+canary) ||
		strings.Index(rl, "Checked the register "+canary) > strings.Index(rl, "Follow-up answer "+canary) {
		t.Errorf("the run's log (%d) does not draw the run, then the follow-up:\n%.4000s", runLog.Code, rl)
	}
	if rl := runLog.Body.String(); strings.Count(rl, "Follow-up answer "+canary) != 1 {
		t.Errorf("the follow-up's answer is drawn %d times on the run (its lane read as the run's conversation?)", strings.Count(rl, "Follow-up answer "+canary))
	}
	if own := w.chatLog(); strings.Contains(own, canary) {
		t.Errorf("the person's own chat draws the run or its follow-up:\n%.3000s", own)
	}
	// The Overview: its schedule's prompt under its Instructions; How it
	// runs' Last run, and its schedule's latest runs, open it as a chat.
	if _, err := w.store.PutSchedule(w.ctx, 1, builtinOfficerID, builtin.Schedule{Name: "daily", Cron: "30 13 * * *", Kind: "example.daily", SubjectKey: "daily",
		Payload: json.RawMessage(`{"prompt":"Count the new ad sets ` + canary + `"}`), Enabled: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	over := w.officerPageOf(builtinOfficerID, "?tab=overview")
	ot := strings.Join(strings.Fields(visibleText(over)), " ")
	for _, want := range []string{"What muster sends it at the start of each run Its daily run starts with this message: New work for officer " + builtinOfficerID,
		"Its daily run also hands it this data: prompt: Count the new ad sets " + canary} {
		if !strings.Contains(ot, want) {
			t.Errorf("the Instructions do not show %q:\n%.3000s", want, ot)
		}
	}
	if !strings.Contains(over, `data-run-does-run="`+n+`"`) {
		t.Errorf("What its runs do does not list the run:\n%.3000s", section(over, "officer-schedules", "</section>"))
	}
	if !strings.Contains(over, `href="/officers/`+builtinOfficerID+`?tab=chat&amp;run=`+n+`#officer-chat"`) {
		t.Errorf("the Overview does not open the run as a chat:\n%.3000s", section(over, "officer-schedules", "</section>"))
	}
}

// TestOnlyItsManagersOpenATeamOfficersRunAndEachFollowUpIsTheirOwn: a team
// officer's run opened as a chat, and a follow-up on it, are for its
// managers. A viewer member of the team reads none of the run's conversation
// on the Chat tab, its log or its card, and their follow-up is refused, no
// turn sent. A second manager opens the same run — its conversation is the
// officer's — but never the first manager's follow-up, which stays theirs.
//
// RED at origin/main: the CONTROL fails — the first manager's Chat tab on the
// run drew none of it (and ran_by does not exist). The viewer's refusals are
// INVARIANT GUARDS of the chat's gate, which held before.
func TestOnlyItsManagersOpenATeamOfficersRunAndEachFollowUpIsTheirOwn(t *testing.T) {
	const teamOfficer = "marketing:runs-team"
	canary := "rnt" + strconv.FormatInt(time.Now().UnixNano(), 36)
	gw := &laneChat{reply: func() (string, error) { return "Answer for the first manager " + canary, nil }}
	var team int64
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw, moreOfficers: func(t *testing.T, f *connFixture) string {
		team = newTeam(t, f.pool, 1)
		return `,{"id":"` + teamOfficer + `","backend":"builtin","owner":` + strconv.FormatInt(team, 10) + `}`
	}})
	inst := startPoolInstance(t, w.f, w.srv, teamOfficer, "", 1, "fixture-run-chat-team")
	if err := w.store.PutType(authz.System(w.ctx), team, builtin.Type{Key: "marketing", Name: "Example", Charter: "neutral fixture charter", Policy: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if err := w.store.PutDef(authz.System(w.ctx), team, builtin.Def{Officer: teamOfficer, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = w.f.pool.Exec(sys, `DELETE FROM officer_items WHERE owner_id = $1`, team)
		_, _ = w.f.pool.Exec(sys, `DELETE FROM officer_defs WHERE owner_id = $1`, team)
		_, _ = w.f.pool.Exec(sys, `DELETE FROM officer_types WHERE owner_id = $1`, team)
	})
	q := "owner=" + strconv.FormatInt(team, 10)
	item := runItem(t, w, team, teamOfficer, "Team prompt "+canary)
	n := strconv.FormatInt(item, 10)
	own, err := w.srv.ext.Agents.LatestOrCreateSession(authz.System(w.ctx), inst.ID, inst.Name)
	if err != nil {
		t.Fatal(err)
	}
	say(t, w, inst, own, "user", "New work for the team "+canary)
	if _, err := w.f.pool.Exec(authz.System(w.ctx), `UPDATE officer_items SET status = 'done', outcome = 'no_action', headline = 'Team run: no cuts',
		ran_by = $2, claimed_at = now() WHERE id = $1`, item, inst.Name); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	say(t, w, inst, own, "assistant", "Team work done "+canary)

	runPage := func() string { return chatSection(w.officerPageOf(teamOfficer, "?"+q+"&tab=chat&run="+n)) }
	get := func(path string) (int, string) {
		rec := w.do("GET", path, "", func(r *http.Request) {
			r.Header.Set("Cookie", sessionCookieFor(w.srv))
			r.Header.Set("HX-Request", "true")
		})
		return rec.Code, rec.Body.String()
	}
	logPath := "/officers/" + teamOfficer + "/chat-log?" + q + "&run=" + n
	cardPath := "/officers/" + teamOfficer + "/chat-questions?" + q + "&run=" + n

	// CONTROL: the first manager (user 1) opens it, and follows up.
	if p := runPage(); !strings.Contains(p, "Team work done "+canary) || !strings.Contains(p, "Team run: no cuts") {
		t.Fatalf("CONTROL: the manager's Chat tab on the run lacks it:\n%.3000s", visibleText(p))
	}
	before := len(gw.sent())
	if rec := w.post("/officers/"+teamOfficer+"/chat?"+q, url.Values{"text": {"Mine " + canary}, "run": {n}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("the manager's follow-up: %d %.300s", rec.Code, rec.Body.String())
	}
	w.srv.WaitForOfficerChats()
	if sent := gw.sent(); len(sent) != before+1 || sent[len(sent)-1].sessionKey != runChatKey(1, team, teamOfficer, item) {
		t.Fatalf("the manager's follow-up: %d turns, last %+v", len(sent)-before, sent[len(sent)-1:])
	}

	// A viewer member of the team.
	w.srv.sessionUserOverride = func(*http.Request) int64 { return w.other }
	t.Cleanup(func() { w.srv.sessionUserOverride = nil })
	sys := authz.System(context.Background())
	us := users.NewPG(w.f.pool)
	if err := us.SetTeamMember(sys, users.Actor{UserID: authz.OperatorUserID, Via: authz.ViaSession}, team, w.other, authz.TeamViewer); err != nil {
		t.Fatal(err)
	}
	if p := runPage(); strings.Contains(p, canary) {
		t.Errorf("LEAK: a viewer's Chat tab on the run draws it:\n%.2000s", visibleText(p))
	}
	for _, path := range []string{logPath, cardPath} {
		if code, body := get(path); strings.Contains(body, canary) {
			t.Errorf("LEAK: a viewer GET %s → %d carries the run", path, code)
		}
	}
	before = len(gw.sent())
	if rec := w.post("/officers/"+teamOfficer+"/chat?"+q, url.Values{"text": {"Viewer words"}, "run": {n}}); rec.Code == http.StatusSeeOther {
		t.Errorf("a viewer's follow-up was taken (%d)", rec.Code)
	}
	w.srv.WaitForOfficerChats()
	if got := len(gw.sent()) - before; got != 0 {
		t.Errorf("a viewer's follow-up sent %d turns", got)
	}

	// A second manager: the run's conversation, never the first's follow-up.
	if err := us.SetTeamMember(sys, users.Actor{UserID: authz.OperatorUserID, Via: authz.ViaSession}, team, w.other, authz.TeamManager); err != nil {
		t.Fatal(err)
	}
	p := runPage()
	if !strings.Contains(p, "Team work done "+canary) {
		t.Errorf("a second manager cannot open the run:\n%.2000s", visibleText(p))
	}
	if strings.Contains(p, "Mine "+canary) || strings.Contains(p, "Answer for the first manager "+canary) {
		t.Errorf("LEAK: a second manager reads the first manager's follow-up on the run:\n%.3000s", visibleText(p))
	}
	if code, body := get(logPath); code != http.StatusOK || strings.Contains(body, "Answer for the first manager "+canary) {
		t.Errorf("a second manager's run log: %d, or it carries the first manager's follow-up", code)
	}
}
