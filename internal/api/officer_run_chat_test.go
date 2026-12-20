package api

import (
	"context"
	"encoding/json"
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

// TestFromRunTurnStartsAtTheTurnThatTookIt: a run's conversation starts at
// the prompt of the turn that took its item — the last message muster sent
// at or before the claim — leaving out what came before it (another run's
// tail); a tool row is not a prompt; with no prompt before the claim, it
// starts at the claim.
//
// 🔴 RED at origin/main: fromRunTurn does not exist.
func TestFromRunTurnStartsAtTheTurnThatTookIt(t *testing.T) {
	claimed := time.Date(2000, 1, 15, 13, 30, 40, 0, time.UTC)
	at := func(s int) time.Time { return claimed.Add(time.Duration(s) * time.Second) }
	msgs := []agents.ChatMessage{
		{ID: 1, Role: "user", Kind: "text", Content: "an earlier run's prompt", CreatedAt: at(-900)},
		{ID: 2, Role: "assistant", Kind: "text", Content: "an earlier run's reply", CreatedAt: at(-880)},
		{ID: 3, Role: "user", Kind: "text", Content: "New work for you", CreatedAt: at(-20)},
		{ID: 4, Role: "user", Kind: "tool_result", Content: "a tool's result", CreatedAt: at(-5)},
		{ID: 5, Role: "assistant", Kind: "text", Content: "Claimed it.", CreatedAt: at(3)},
		{ID: 6, Role: "user", Kind: "text", Content: "later prompt", CreatedAt: at(60)},
	}
	ids := func(ms []agents.ChatMessage) string {
		var out []string
		for _, m := range ms {
			out = append(out, strconv.FormatInt(m.ID, 10))
		}
		return strings.Join(out, ",")
	}
	if got := ids(fromRunTurn(msgs, claimed)); got != "3,4,5,6" {
		t.Errorf("from the turn that took it: %s, want 3,4,5,6", got)
	}
	if got := ids(fromRunTurn(msgs[3:], claimed)); got != "5,6" {
		t.Errorf("with no prompt before the claim: %s, want 5,6 (from the claim)", got)
	}
	if got := ids(fromRunTurn(msgs[:2], claimed)); got != "1,2" {
		t.Errorf("only an earlier prompt: %s, want 1,2", got)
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

// TestInstructionsShowWhatItsSchedulesSend: under its Instructions, each
// schedule that carries a prompt is shown, labelled in words by what it is,
// its prompt as written (escaped), a long one folded to its first lines with
// the rest behind "Show all"; with schedules and no prompt, one line says its
// runs are sent nothing of their own; with no schedules, nothing.
//
// 🔴 RED at origin/main: the section showed no schedule's prompt.
func TestInstructionsShowWhatItsSchedulesSend(t *testing.T) {
	long := "Line one of the brief.\nLine two.\nLine three.\nLine four.\nLine five: <b>not markup</b>."
	out := schedulePromptsHTML([]builtin.Schedule{
		{Name: "daily", Cron: "30 13 * * *", Payload: json.RawMessage(`{"prompt":"Count the new ad sets and say which are not in the register."}`)},
		{Name: "weekly", Cron: "0 14 * * 1", Payload: json.RawMessage(`{}`)},
		{Name: "pass-instagram", Cron: "0 17 * * *", Payload: json.RawMessage(`{"message":` + strconv.Quote(long) + `}`)},
	})
	text := strings.Join(strings.Fields(visibleText(out)), " ")
	for _, want := range []string{
		"What its schedules send it",
		"Its daily run sends: Count the new ad sets and say which are not in the register.",
		"Its run that posts to Instagram sends:",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the prompts lack %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "weekly") || strings.Count(out, "data-schedule-prompt=") != 2 {
		t.Errorf("a schedule with no prompt is listed:\n%s", out)
	}
	if !strings.Contains(out, `data-prompt-fold`) || !strings.Contains(out, ">Show all<") || strings.Contains(out, "<b>not markup</b>") ||
		!strings.Contains(out, "Line five: &lt;b&gt;not markup&lt;/b&gt;.") {
		t.Errorf("a long prompt is not folded, or its markup is live:\n%s", out)
	}
	if got := visibleText(schedulePromptsHTML([]builtin.Schedule{{Name: "daily", Payload: json.RawMessage(`{}`)}})); strings.TrimSpace(got) !=
		"Its schedules send it no message of their own: each run works from these instructions." {
		t.Errorf("with no prompt: %q", got)
	}
	if got := schedulePromptsHTML(nil); got != "" {
		t.Errorf("with no schedules: %q, want nothing", got)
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
	d := runDoes{version: 6, chat: true, runs: map[string][]builtin.Run{"daily": {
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
		"Each run is sent no message of its own: it works from its instructions.", "It works from its instructions, version 6. Read them",
		"Its latest runs", "3 h ago · Nothing to do · Daily run: no cuts"} {
		if !strings.Contains(dt, want) {
			t.Errorf("the daily schedule's view lacks %q:\n%s", want, dt)
		}
	}
	if !strings.Contains(daily[1], `href="/officers/gtm:example?tab=chat&amp;run=740#officer-chat"`) {
		t.Errorf("its run does not open as a chat:\n%s", daily[1])
	}
	wt := strings.Join(strings.Fields(visibleText(weekly[1])), " ")
	for _, want := range []string{"Its schedule is switched off, so nothing starts it now.", "Each run is sent: Sum up the week.", "It has not run yet."} {
		if !strings.Contains(wt, want) {
			t.Errorf("the weekly schedule's view lacks %q:\n%s", want, wt)
		}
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
		"It was sent: Count the ad sets.", "Instance officer-gtm-example-1 took it at 2000-01-15T13:30:40Z.", "Status done, outcome no_action.",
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
