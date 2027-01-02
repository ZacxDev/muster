package api

import (
	"context"
	"encoding/json"
	"html"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// A RUN, OPENED AS A CHAT (officer_run_chat.go): the halves that need no
// database. The literal routes and words are pinned here, never derived from
// the code under test. Through the real server and store:
// officer_run_chat_pg_test.go.

// TestOnlyWhoMayChatOpensARun: opening one of an officer's runs (the Chat
// tab on it, its log, a follow-up) is the chat's own gate, before anything
// is read — its owner, or a manager of its team, on a builtin officer. A
// team's viewer or operator member, and an HQ officer's manager, are refused
// and nothing is read for them. CONTROLS: a manager reads the run (the read
// is reached), a malformed id and a read that fails open nothing.
//
// 🔴 RED at origin/main: openRun does not exist (no run is opened).
func TestOnlyWhoMayChatOpensARun(t *testing.T) {
	builtinView := declaredOfficerView{ID: "gtm:example", Backend: officers.BackendBuiltin}
	hqView := declaredOfficerView{ID: "gtm:example", Backend: "hq"}
	for _, c := range []struct {
		name  string
		sc    officerScope
		v     declaredOfficerView
		raw   string
		read  error
		open  bool
		reads int
	}{
		{"its owner", officerScope{Owner: 1, Manage: true}, builtinView, "42", nil, true, 1},
		{"a manager of its team", officerScope{Owner: 900, Team: true, Manage: true}, builtinView, "42", nil, true, 1},
		{"a team member who does not manage it", officerScope{Owner: 900, Team: true}, builtinView, "42", nil, false, 0},
		{"an HQ officer's manager", officerScope{Owner: 1, Manage: true}, hqView, "42", nil, false, 0},
		{"a malformed id", officerScope{Owner: 1, Manage: true}, builtinView, "42x", nil, false, 0},
		{"no id", officerScope{Owner: 1, Manage: true}, builtinView, "0", nil, false, 0},
		{"not one of its runs", officerScope{Owner: 1, Manage: true}, builtinView, "42", builtin.ErrNotFound, false, 1},
	} {
		reads := 0
		run, ok := openRun(c.sc, c.v, c.raw, func(id int64) (builtin.Run, error) {
			reads++
			if id != 42 {
				t.Errorf("%s: read run %d, want 42", c.name, id)
			}
			if c.read != nil {
				return builtin.Run{}, c.read
			}
			return builtin.Run{ID: id, Headline: "Daily run: no cuts"}, nil
		})
		if ok != c.open || reads != c.reads {
			t.Errorf("%s: opened %v after %d reads, want %v after %d", c.name, ok, reads, c.open, c.reads)
		}
		if ok && run.Headline != "Daily run: no cuts" {
			t.Errorf("%s: opened %+v, not the run read", c.name, run)
		}
	}
}

// TestAnotherManagerNeverReadsAPersonsRunFollowUp: a person's follow-up on a
// run is theirs, as their chat is — otherPersonsOfficerChat (unchanged) reads
// its session as that person's, so another manager of the officer (who may
// open the same run) never reads it on the instance's page; the person does.
//
// 🔴 RED at origin/main: OperatorRunChatID does not exist.
func TestAnotherManagerNeverReadsAPersonsRunFollowUp(t *testing.T) {
	sess := agents.ChatSession{SessionKey: officers.ChatSessionKey(officers.OperatorRunChatID(7, 900, "gtm:example", 42))}
	as := func(uid int64) context.Context {
		return authz.WithPrincipal(context.Background(), authz.Principal{UserID: uid, Role: authz.RoleMember, Via: authz.ViaSession})
	}
	if !otherPersonsOfficerChat(as(8), sess) {
		t.Error("another manager may read person 7's follow-up on the run")
	}
	if otherPersonsOfficerChat(as(7), sess) {
		t.Error("CONTROL: person 7 may not read their own follow-up")
	}
}

// TestARunsRowsAreItsOwn: a run's messages are the prompt of the turn that
// took it (however long before the claim), then everything from the claim to
// its end, then — past its end — only the rest of that turn's text, up to the
// next prompt; never the next run's prompt or work, never a tool row past
// its end. A turn that worked two items stores its reply at the turn's end:
// the earlier item's run still shows it. With no end yet, up to the next
// prompt. A cut read, or a cut at the limit, says so (more).
//
// 🔴 RED at this PR's previous head 7d564513f: the window ran to updated_at
// (or now) and read 30 minutes before the claim, oldest first (runOwnRows did
// not exist).
func TestARunsRowsAreItsOwn(t *testing.T) {
	claim := time.Date(2000, 1, 15, 13, 30, 40, 0, time.UTC)
	at := func(s int) time.Time { return claim.Add(time.Duration(s) * time.Second) }
	msg := func(id int64, role, kind, text string, s int) agents.ChatMessage {
		return agents.ChatMessage{ID: id, Role: role, Kind: kind, Content: text, CreatedAt: at(s)}
	}
	ids := func(ms []agents.ChatMessage) string {
		var out []string
		for _, m := range ms {
			out = append(out, strconv.FormatInt(m.ID, 10))
		}
		return strings.Join(out, ",")
	}
	prompt := msg(3, "user", "text", "New work", -1200) // the turn began 20 minutes before the claim
	end := at(60)
	rows := []agents.ChatMessage{
		msg(2, "assistant", "text", "an earlier turn's reply, read for the clocks' skew", -1), // before the prompt: not its own
		msg(5, "assistant", "tool_call", "claim", 1),
		msg(6, "assistant", "text", "working on it", 30),
		msg(7, "assistant", "tool_call", "the next item's claim", 90), // past its end, same turn: not its own
		msg(8, "assistant", "text", "Both done.", 200),                // the turn's reply, stored at its end
		msg(9, "user", "text", "New work again", 300),                 // the next turn's prompt
		msg(10, "assistant", "text", "the next run's reply", 400),
	}
	got, more := runOwnRows(&prompt, rows, false, claim, &end, 200)
	if ids(got) != "3,5,6,8" || more {
		t.Errorf("the run's rows: %s (more %v), want 3,5,6,8", ids(got), more)
	}
	// Not ended yet: up to the next prompt.
	if got, _ := runOwnRows(&prompt, rows, false, claim, nil, 200); ids(got) != "3,5,6,7,8" {
		t.Errorf("a run still being worked: %s, want 3,5,6,7,8", ids(got))
	}
	// A read that was cut, and a cut at the limit, both say so.
	if _, more := runOwnRows(&prompt, rows[:4], true, claim, nil, 200); !more {
		t.Error("a cut read does not say so")
	}
	if got, more := runOwnRows(&prompt, rows, false, claim, &end, 2); ids(got) != "3,5" || !more {
		t.Errorf("at the limit: %s (more %v), want 3,5 and more", ids(got), more)
	}
	// The prompt read with the rows is not drawn twice; no prompt, no head.
	if got, _ := runOwnRows(&prompt, append([]agents.ChatMessage{prompt}, rows...), false, claim, &end, 200); ids(got) != "3,5,6,8" {
		t.Errorf("with the prompt among the rows: %s", ids(got))
	}
	if got, _ := runOwnRows(nil, rows[1:], false, claim, &end, 200); ids(got) != "5,6,8" {
		t.Errorf("with no prompt: %s", ids(got))
	}
}

// TestARunEndsAtItsOwnEndOrTheNextClaim: a run is over at the earlier of its
// claim's end (ran_until) and its copy's next claim — never at updated_at; nil
// while neither is known.
//
// 🔴 RED at this PR's previous head: runEnd did not exist (updated_at or now).
func TestARunEndsAtItsOwnEndOrTheNextClaim(t *testing.T) {
	t0 := time.Date(2000, 1, 15, 13, 0, 0, 0, time.UTC)
	a, b := t0.Add(time.Minute), t0.Add(2*time.Minute)
	for _, c := range []struct {
		until, next *time.Time
		want        *time.Time
	}{
		{&a, &b, &a}, {&b, &a, &a}, {nil, &b, &b}, {&a, nil, &a}, {nil, nil, nil},
	} {
		got := runEnd(builtin.Run{RanUntil: c.until, NextClaimAt: c.next, UpdatedAt: t0.Add(time.Hour)})
		if (got == nil) != (c.want == nil) || (got != nil && !got.Equal(*c.want)) {
			t.Errorf("runEnd(until %v, next %v) = %v, want %v", c.until, c.next, got, c.want)
		}
	}
}

// TestRunsOpenAsAChatFromActivityAndLastRun: for a viewer who may chat with
// the officer, every run of one of its items — a chat's aside — has "Open as
// a chat", the Chat tab on that run, and the Overview's Last run opens it
// too; for anyone else neither does (Last run lands on its run in Activity).
// A team's carries its owner.
//
// 🔴 RED at origin/main: no run had such a link; Last run went to Activity.
func TestRunsOpenAsAChatFromActivityAndLastRun(t *testing.T) {
	now := time.Date(2000, 1, 15, 15, 0, 0, 0, time.UTC)
	entry := func(item int64) timelineEntry {
		return timelineEntry{at: now.Add(-time.Hour), html: "<li>card " + strconv.FormatInt(item, 10) + "</li>", item: item}
	}
	runs := groupFeedRuns([]timelineEntry{entry(61), entry(62)})
	triggers := map[int64]builtin.ItemTrigger{
		61: {ID: 61, Kind: "gtm.daily", SubjectKey: "daily", Schedule: "daily"},
		62: {ID: 62, Kind: officers.ItemKindChat, SubjectKey: "chat:c-1"},
	}
	none := func(string) string { return "" }
	chatLink := regexp.MustCompile(`<a href="([^"]*)"[^>]*data-run-chat>Open as a chat</a>`)
	out := feedRunsBody(officerScope{Owner: 1}, "gtm:example", runs, triggers, none, now, true)
	got := chatLink.FindAllStringSubmatch(out, -1)
	if len(got) != 1 || got[0][1] != "/officers/gtm:example?tab=chat&amp;run=61#officer-chat" {
		t.Errorf("Open as a chat links %v, want run 61's alone", got)
	}
	if off := feedRunsBody(officerScope{Owner: 1}, "gtm:example", runs, triggers, none, now, false); chatLink.MatchString(off) {
		t.Errorf("a viewer who may not chat with it is offered Open as a chat")
	}
	for _, c := range []struct {
		sc   officerScope
		chat bool
		want string
	}{
		{officerScope{Owner: 1}, true, "/officers/gtm:example?tab=chat&run=41#officer-chat"},
		{officerScope{Owner: 900, Team: true}, true, "/officers/gtm:example?owner=900&tab=chat&run=41#officer-chat"},
		{officerScope{Owner: 1}, false, "/officers/gtm:example?tab=activity#run-41"},
	} {
		if got := lastRunLink(41, c.sc, "gtm:example", c.chat); got != c.want {
			t.Errorf("lastRunLink(%+v, chat %v) = %q, want %q", c.sc, c.chat, got, c.want)
		}
	}
}

// TestInstructionsShowWhatMusterSendsEachRun: under its Instructions, the
// actual message muster sends at the start of each run — the wake loop's turn
// to an idle copy — drawn as written under the schedules it starts, in plain
// words, schedules that get the same text sharing it; and each schedule's
// item data under it. A payload's "message" field is shown as DATA, never as
// the run's message (it may be a plugin's inbound text). No schedules,
// nothing.
//
// 🔴 RED at origin/main: scheduleMessagesHTML does not exist (the section
// showed nothing of what muster sends).
func TestInstructionsShowWhatMusterSendsEachRun(t *testing.T) {
	o := officers.Officer{ID: "gtm:example", Backend: officers.BackendBuiltin, MaxInstances: 1}
	out := scheduleMessagesHTML(o, []builtin.Schedule{
		{Name: "daily", Cron: "30 13 * * *", Payload: json.RawMessage(`{}`)},
		{Name: "weekly", Cron: "0 14 * * 1", Payload: json.RawMessage(`{"message":"Reply to <b>this</b> person now"}`)},
		{Name: "pass-instagram", Cron: "0 17 * * *", Payload: json.RawMessage(`{"venue":"instagram"}`)},
	})
	text := strings.Join(strings.Fields(visibleText(out)), " ")
	for _, want := range []string{
		"What muster sends it at the start of each run",
		"Its daily run, its weekly run and its run that posts to Instagram start with this message: New work for officer gtm:example (you are instance",
		"Its weekly run also hands it this data: message: Reply to <b>this</b> person now",
		"Its run that posts to Instagram also hands it this data: venue: instagram",
		"When none of its copies is running, the copy started for the run gets its start-up message instead.",
	} {
		if !strings.Contains(html.UnescapeString(text), want) {
			t.Errorf("the messages lack %q:\n%s", want, text)
		}
	}
	if strings.Count(out, "data-schedule-message>") != 1 || strings.Contains(out, "<b>this</b>") {
		t.Errorf("the one shared message is not drawn once, or a payload's markup is live:\n%s", out)
	}
	if strings.Contains(text, "message: Reply to") && strings.Index(text, "Reply to") < strings.Index(text, "also hands it this data") {
		t.Errorf("a payload's message field is drawn as the run's message:\n%s", text)
	}
	if got := scheduleMessagesHTML(o, nil); got != "" {
		t.Errorf("with no schedules: %q, want nothing", got)
	}
}

// TestTheRunCardSaysWhatTheConversationOpensWith: the run's card says it was
// sent EXACTLY the message its conversation opens with ("Sent to it"), never
// "no message of its own" beside it; with no conversation read, that it is
// not recorded; and the item's data under it.
//
// 🔴 RED at origin/main 15f6299f9 (this PR's previous head): the card read
// the payload's guessed prompt field and said "no message of its own" while
// the conversation opened with muster's message.
func TestTheRunCardSaysWhatTheConversationOpensWith(t *testing.T) {
	msgs := []agents.ChatMessage{
		{Role: "user", Kind: "text", Content: "New work for officer gtm:example: call officer_items"},
		{Role: "assistant", Kind: "text", Content: "Claimed it."},
	}
	got := strings.Join(strings.Fields(visibleText(runSentHTML(msgs, []byte(`{"venue":"x"}`)))), " ")
	if want := "It was sent: New work for officer gtm:example: call officer_items With this data: venue: x"; got != want {
		t.Errorf("the card says %q, want %q", got, want)
	}
	if got := strings.Join(strings.Fields(visibleText(runSentHTML(nil, []byte(`{}`)))), " "); got != "What muster sent it for this run is not recorded." {
		t.Errorf("with no conversation: %q", got)
	}
}

// TestWhatItsRunsDo: under How it runs, each schedule opens to what a run of
// it is — what starts it, in words; what it is sent (its prompt as written,
// or none of its own); the instructions it works from, linked; its newest
// runs, each opening as a chat for a viewer who may chat with it (else at
// its run in Activity); and "It has not run yet" for one that has not. Its
// time is said relatively: in words it is said once, on its time line.
//
// 🔴 RED at origin/main: How it runs said only the next and last run.
func TestWhatItsRunsDo(t *testing.T) {
	now := time.Date(2000, 1, 15, 15, 0, 0, 0, time.UTC)
	next, last := now.Add(22*time.Hour+30*time.Minute), now.Add(-90*time.Minute)
	list := []builtin.Schedule{
		{Name: "daily", Cron: "30 13 * * *", Enabled: true, Payload: json.RawMessage(`{}`), NextFireAt: &next, LastFiredAt: &last},
		{Name: "weekly", Cron: "0 14 * * 1", Enabled: false, Payload: json.RawMessage(`{"prompt":"Sum up the week."}`)},
	}
	d := runDoes{chat: true, runs: map[string][]builtin.Run{"daily": {
		{ID: 740, Kind: "gtm.daily", Schedule: "daily", Status: "done", Outcome: "no_action", Headline: "Daily run: no cuts", CreatedAt: now.Add(-3 * time.Hour)},
	}}}
	out := runDoesHTML(officerScope{Owner: 1}, "gtm:example", list, d, now)
	daily := regexp.MustCompile(`(?s)data-run-does="daily">(.*?)</details>`).FindStringSubmatch(out)
	weekly := regexp.MustCompile(`(?s)data-run-does="weekly">(.*?)</details>`).FindStringSubmatch(out)
	if daily == nil || weekly == nil {
		t.Fatalf("a schedule is missing:\n%s", out)
	}
	dt := strings.Join(strings.Fields(visibleText(daily[1])), " ")
	for _, want := range []string{"Its daily run", "Its schedule starts it: next in 22 h, last 1 h ago.",
		"Its latest runs", "3 h ago · Nothing to do · Daily run: no cuts"} {
		if !strings.Contains(dt, want) {
			t.Errorf("the daily schedule's view lacks %q:\n%s", want, dt)
		}
	}
	if !strings.Contains(daily[1], `href="/officers/gtm:example?tab=chat&amp;run=740#officer-chat"`) {
		t.Errorf("its run does not open as a chat:\n%s", daily[1])
	}
	wt := strings.Join(strings.Fields(visibleText(weekly[1])), " ")
	for _, want := range []string{"Its schedule is switched off, so nothing starts it now.", "It has not run yet."} {
		if !strings.Contains(wt, want) {
			t.Errorf("the weekly schedule's view lacks %q:\n%s", want, wt)
		}
	}
	if strings.Contains(out, "is sent") || strings.Contains(out, "version") {
		t.Errorf("What its runs do still says what a run is sent or its instructions' version:\n%s", out)
	}
	d.chat = false
	if off := runDoesHTML(officerScope{Owner: 1}, "gtm:example", list, d, now); !strings.Contains(off, `href="/officers/gtm:example?tab=activity#run-740"`) ||
		strings.Contains(off, "tab=chat") {
		t.Errorf("for a viewer who may not chat with it, a run opens as a chat:\n%s", off)
	}
}

// TestRunAboutTellsTheOfficerWhichRun: a follow-up's first turn tells the
// officer which of its runs it follows up and what muster records of it —
// its item, what queued it, what it was sent, who took it, how it ended and
// its own report — and that it takes no queue work there.
//
// 🔴 RED at origin/main: runAbout does not exist.
func TestRunAboutTellsTheOfficerWhichRun(t *testing.T) {
	claimed := time.Date(2000, 1, 15, 13, 30, 40, 0, time.UTC)
	about := runAbout(builtin.Run{ID: 740, Kind: "gtm.daily", SubjectKey: "daily", Schedule: "daily", Payload: json.RawMessage(`{"prompt":"Count the ad sets."}`),
		Status: "done", Outcome: "no_action", Headline: "Daily run: no cuts", Did: "Read the register.", RanBy: "officer-gtm-example-1", ClaimedAt: &claimed,
		CreatedAt: claimed.Add(-40 * time.Second), Summary: "Six new ad sets are not in my register."})
	for _, want := range []string{"item 740, kind gtm.daily, subject daily, queued 2000-01-15T13:30:00Z (From its daily schedule).",
		"Its data: prompt: Count the ad sets.", "Instance officer-gtm-example-1 took it at 2000-01-15T13:30:40Z.", "Status done, outcome no_action.",
		"Your headline: Daily run: no cuts.", "Did: Read the register.", "Your summary: Six new ad sets are not in my register."} {
		if !strings.Contains(about, want) {
			t.Errorf("runAbout lacks %q:\n%s", want, about)
		}
	}
}

// TestARunsFirstTurnGoesToItsFollowUp: a follow-up's chat is its run's lane,
// and its first turn names the run; the person's own chat's first turn does
// not.
//
// 🔴 RED at origin/main: there was one chat per person and officer.
func TestARunsFirstTurnGoesToItsFollowUp(t *testing.T) {
	o := officers.Officer{ID: "gtm:example", Owner: 31}
	run := runOfficerChat(7, o, builtin.Run{ID: 42, Kind: "gtm.daily", Headline: "Daily run: no cuts"})
	if run.id != officers.OperatorRunChatID(7, 31, "gtm:example", 42) {
		t.Errorf("the follow-up's chat is %q", run.id)
	}
	if first := run.firstTurn(o, "Why no cuts?"); !strings.Contains(first, "Daily run: no cuts") || officers.OperatorChatHeaderCut(first) != "Why no cuts?" {
		t.Errorf("the follow-up's first turn:\n%s", first)
	}
	own := personOfficerChat(7, o)
	if own.id != officers.OperatorChatID(7, 31, "gtm:example") || strings.Contains(own.firstTurn(o, "Hi"), "earlier runs") {
		t.Errorf("the person's own chat is %q, or its first turn names a run", own.id)
	}
}

// TestAFollowUpLaneIsRefusedTheOwnerChatTools: a call from a person's
// follow-up on a run (its lane's verified chat) is NOT their own chat with
// the officer, so the owner-chat-only tool (officer_propose_instructions,
// listed and dispatched only to operatorChatUserOf's callers) and the acting
// own-state tools are never offered or run there. CONTROL: the same person's
// own chat is.
//
// 🔴 An INVARIANT GUARD at this PR's previous head (the lane was already not
// the person's chat); the change it pins with it is the header no longer
// asking for those tools (officers TestAFollowUpIsNeverOfferedToProposeInstructions).
func TestAFollowUpLaneIsRefusedTheOwnerChatTools(t *testing.T) {
	o := officers.Officer{ID: "gtm:example", Owner: 31, Backend: officers.BackendBuiltin}
	run := withChatLaneCall(context.Background(), officers.ChatSessionKey(officers.OperatorRunChatID(7, 31, "gtm:example", 42)))
	if _, ok := chatLaneCall(run); !ok {
		t.Fatal("the follow-up's lane call is not read as a lane call")
	}
	if uid, ok := operatorChatUserOf(run, o); ok {
		t.Errorf("a follow-up's lane reads as person %d's own chat: officer_propose_instructions would be offered there", uid)
	}
	own := withChatLaneCall(context.Background(), officers.ChatSessionKey(officers.OperatorChatID(7, 31, "gtm:example")))
	if uid, ok := operatorChatUserOf(own, o); !ok || uid != 7 {
		t.Errorf("CONTROL: the person's own chat reads as %d (%v), want 7", uid, ok)
	}
}
