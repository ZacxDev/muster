package api

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE OFFICER PAGE PASS — the halves built in this change (no origin/main
// counterpart to be red against): How it runs' next and last run, the last
// run's link target, the instance cards' states, the stuck rule at its
// boundary, the sidebar roster's state, Edit limit, and the unclaimed
// notice drawn relative to now. Literal expected words throughout.

var passNow = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

// TestHowItRunsSaysOnlyTheNextAndTheLastRun (item 5): "Next run" in
// relative words with its time in words, "Last run" how long ago and what it
// was, ONE link to what it did; nothing scheduled and never run say so.
func TestHowItRunsSaysOnlyTheNextAndTheLastRun(t *testing.T) {
	next := passNow.Add(3*time.Hour + 10*time.Minute)
	out := runTimesHTML(runTimes{schedulesRead: true, next: &next, nextWords: "Weekdays at 15:10 UTC",
		last: &lastRun{at: passNow.Add(-2*time.Hour - 5*time.Minute), title: "Checked the overnight backups", href: "/agents/officer-example-1/s/41"}}, passNow)
	top := strings.Join(strings.Fields(visibleText(out)), " ")
	if want := "Next run In 3 h · Weekdays at 15:10 UTC Last run 2 h ago · Checked the overnight backups"; top != want {
		t.Errorf("How it runs' top reads\n%q\nwant\n%q", top, want)
	}
	links := regexp.MustCompile(`<a href="([^"]*)"[^>]*data-last-run-link>`).FindAllStringSubmatch(out, -1)
	if len(links) != 1 || links[0][1] != "/agents/officer-example-1/s/41" {
		t.Errorf("the last run's link %v, want one to its session", links)
	}
	if strings.Contains(top, "2026-") {
		t.Errorf("an absolute timestamp is in the top: %q", top)
	}
	empty := strings.Join(strings.Fields(visibleText(runTimesHTML(runTimes{schedulesRead: true}, passNow))), " ")
	if want := "Next run Not scheduled: it runs when you give it work or something sends it some. Last run Not yet."; empty != want {
		t.Errorf("with no schedule and no run: %q, want %q", empty, want)
	}
	working := visibleText(runTimesHTML(runTimes{schedulesRead: true, working: true}, passNow))
	if !strings.Contains(working, "It is working on something now.") {
		t.Errorf("a held item is not said: %q", working)
	}
}

// TestTheLastRunLinksToWhatItDid: the session it ran in when there is one,
// else the officer's Activity tab (a team's with its owner=).
func TestTheLastRunLinksToWhatItDid(t *testing.T) {
	for _, c := range []struct {
		session string
		sc      officerScope
		want    string
	}{
		{"/agents/officer-example-1/s/41", officerScope{Owner: 1}, "/agents/officer-example-1/s/41"},
		{"", officerScope{Owner: 1}, "/officers/example:officer?tab=activity"},
		{"", officerScope{Owner: 900, Team: true}, "/officers/example:officer?owner=900&tab=activity"},
	} {
		if got := lastRunHref(c.session, c.sc, "example:officer"); got != c.want {
			t.Errorf("lastRunHref(%q, %+v) = %q, want %q", c.session, c.sc, got, c.want)
		}
	}
}

// TestNextFireIsTheSoonestSwitchedOnSchedule: a switched-off schedule's
// sooner fire is not the next run.
func TestNextFireIsTheSoonestSwitchedOnSchedule(t *testing.T) {
	a, b := passNow.Add(time.Hour), passNow.Add(5*time.Hour)
	next, words := nextFire([]builtin.Schedule{
		{Name: "off", Cron: "0 13 * * *", Enabled: false, NextFireAt: &a},
		{Name: "on", Cron: "0 9 * * 1-5", Enabled: true, NextFireAt: &b},
	})
	if next == nil || !next.Equal(b) || words != "Weekdays at 09:00 UTC" {
		t.Errorf("next %v %q, want %v Weekdays at 09:00 UTC", next, words, b)
	}
	if n, _ := nextFire(nil); n != nil {
		t.Errorf("no schedules: next %v", n)
	}
}

// TestInstanceCardsSayTheirState (item 6): running links its page, stopped
// says since when relative to now, not started is a card that is no link;
// "-rN" is a routine copy.
func TestInstanceCardsSayTheirState(t *testing.T) {
	started := passNow.Add(-3 * time.Hour)
	stopped := passNow.Add(-26 * time.Hour)
	for _, c := range []struct {
		card       instanceCard
		status     string
		link, want string
	}{
		{instanceCard{name: "officer-ex-1", label: instanceLabel("officer-ex-1"), state: instanceRunning, since: &started, href: "/agents/officer-ex-1"},
			"Running, started 3 h ago", "/agents/officer-ex-1", "Copy 1"},
		{instanceCard{name: "officer-ex-2", label: instanceLabel("officer-ex-2"), state: instanceStopped, since: &stopped, href: "/agents/officer-ex-2"},
			"Stopped 1 day ago", "/agents/officer-ex-2", "Copy 2"},
		{instanceCard{name: "officer-ex-r3", label: instanceLabel("officer-ex-r3"), state: instanceNotStarted},
			"Not started: it starts when there is work", "", "Routine copy 3"},
	} {
		out := instanceCardHTML(c.card, passNow)
		if !strings.Contains(out, `data-instance-label>`+c.want+`</span>`) || !strings.Contains(out, `data-instance-status>`+c.status+`</span>`) {
			t.Errorf("%s: %s", c.card.name, out)
		}
		link := regexp.MustCompile(`<a href="([^"]*)" class="` + regexp.QuoteMeta(ui.OfficerCardClass) + `" data-instance-link>`).FindStringSubmatch(out)
		switch {
		case c.link == "" && link != nil:
			t.Errorf("%s: a not-started copy is a link: %s", c.card.name, out)
		case c.link != "" && (link == nil || link[1] != c.link):
			t.Errorf("%s: the card does not open %s: %s", c.card.name, c.link, out)
		}
	}
	for name, want := range map[string]string{"officer-a-b-12": "Copy 12", "officer-a-b-r2": "Routine copy 2", "officer-a-b-x": "A copy", "officer-a-b-07": "A copy"} {
		if got := instanceLabel(name); got != want {
			t.Errorf("instanceLabel(%q) = %q, want %q", name, got, want)
		}
	}
}

// TestTheStuckRuleAtItsBoundary (item 8), measured on both sides of the 2 h
// threshold: open work queued 1 h 59 m 59 s ago is not stuck, 2 h is; a
// finish since then moves the start; an instance holding an item, a paused
// officer and no due work are never stuck.
func TestTheStuckRuleAtItsBoundary(t *testing.T) {
	at := func(d time.Duration) *time.Time { x := passNow.Add(-d); return &x }
	for _, c := range []struct {
		name  string
		st    builtin.NavState
		stuck bool
		for_  time.Duration
	}{
		{"just under", builtin.NavState{Enabled: true, OldestOpen: at(2*time.Hour - time.Second)}, false, 0},
		{"at the threshold", builtin.NavState{Enabled: true, OldestOpen: at(2 * time.Hour)}, true, 2 * time.Hour},
		{"36 h", builtin.NavState{Enabled: true, OldestOpen: at(36 * time.Hour), LastFinished: at(40 * time.Hour)}, true, 36 * time.Hour},
		{"finished since the work was queued", builtin.NavState{Enabled: true, OldestOpen: at(36 * time.Hour), LastFinished: at(time.Hour)}, false, 0},
		{"finished 3 h ago, work since", builtin.NavState{Enabled: true, OldestOpen: at(10 * time.Hour), LastFinished: at(3 * time.Hour)}, true, 3 * time.Hour},
		{"an instance holds an item", builtin.NavState{Enabled: true, OldestOpen: at(36 * time.Hour), Working: 1}, false, 0},
		{"paused", builtin.NavState{Enabled: false, OldestOpen: at(36 * time.Hour)}, false, 0},
		{"nothing due", builtin.NavState{Enabled: true}, false, 0},
	} {
		d, stuck := officerStuckFor(c.st, passNow)
		if stuck != c.stuck || (stuck && d != c.for_) {
			t.Errorf("%s: stuck %v for %v, want %v for %v", c.name, stuck, d, c.stuck, c.for_)
		}
	}
	if got := ui.OfficerStuckWords(36*time.Hour + 59*time.Minute); got != "stuck: nothing claimed for 36 h" {
		t.Errorf("the words: %q", got)
	}
}

// TestTheRosterSaysPausedTrialStuckAndNeedsYou (items 8, 9): the state
// read's answers reach each row — paused, trial run, stuck for 36 h, the
// refusals counted as needing the viewer — in ONE state read however many
// officers; a held officer, one that does not run and one under the
// threshold are never stuck.
func TestTheRosterSaysPausedTrialStuckAndNeedsYou(t *testing.T) {
	now := time.Date(2000, 1, 2, 3, 0, 0, 0, time.UTC) // navRosterServer's clock
	ago := func(d time.Duration) *time.Time { x := now.Add(-d); return &x }
	s := navRosterServer(t, 3) // scout:areaa ($7.50), scout:areab (none), scout:areac ($9.50)
	reads := &navCountingReads{
		queued: map[builtin.OfficerRef]int{{Owner: 1, Officer: "scout:areaa"}: 4},
		spent:  map[builtin.OfficerRef]float64{{Owner: 1, Officer: "scout:areac"}: 9.5}, // held
		states: map[builtin.OfficerRef]builtin.NavState{
			{Owner: 1, Officer: "scout:areaa"}:     {Enabled: true, Mode: "live", OldestOpen: ago(36 * time.Hour), LastFinished: ago(40 * time.Hour)},
			{Owner: 1, Officer: "scout:areab"}:     {Enabled: false, Mode: "live"},
			{Owner: 1, Officer: "scout:areac"}:     {Enabled: true, Mode: "shadow", OldestOpen: ago(5 * time.Hour)},
			{Owner: navTeam, Officer: "ops:watch"}: {Enabled: true, Mode: "live", OldestOpen: ago(2*time.Hour - time.Minute), Refusals: 2},
			{Owner: 1, Officer: "draft:desk"}:      {Enabled: true, Mode: "live", OldestOpen: ago(10 * time.Hour)},
		},
	}
	got := map[string]ui.NavOfficer{}
	for _, o := range s.navOfficerRoster(navViewer(t), reads) {
		got[o.ID] = o
	}
	if reads.stateReads != 1 {
		t.Errorf("%d state reads, want 1", reads.stateReads)
	}
	for id, want := range map[string]struct {
		paused, trial bool
		stuck         time.Duration
		needs         int
	}{
		"scout:areaa": {stuck: 36 * time.Hour},
		"scout:areab": {paused: true},
		"scout:areac": {trial: true}, // held: never stuck
		"ops:watch":   {needs: 2},    // under the threshold
		"draft:desk":  {},            // does not run: never stuck
	} {
		o := got[id]
		if o.Paused != want.paused || o.Trial != want.trial || o.StuckFor != want.stuck || o.NeedsYou != want.needs {
			t.Errorf("%s = paused %v trial %v stuck %v needs %d; want %+v", id, o.Paused, o.Trial, o.StuckFor, o.NeedsYou, want)
		}
	}
}

// TestEditLimitHoldsWhatTheOldCardScattered (item 4): Edit limit is a closed
// button beside Run now and Pause; it opens to the limit, where it comes
// from, the last 7 days and the form — and is not drawn for someone who may
// not change it.
func TestEditLimitHoldsWhatTheOldCardScattered(t *testing.T) {
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession})
	set := 6.4
	week := "Last 7 days: 41 requests · about $3.17 (an estimate at list price)."
	v := declaredOfficerView{ID: "example:officer", Backend: officers.BackendBuiltin, RunsOn: officers.RuntimePod}
	out := dailyLimitHTML(ctx, officerScope{Owner: 1, Manage: true}, v, officerBudget{known: true, today: 6.4, limit: 6.4, declared: 10, set: &set},
		officerSpend{read: true, spent: 1, budget: 6.4, reset: "00:00 UTC"}, week)
	if !regexp.MustCompile(`^<details class="[^"]*" id="officer-daily-limit" data-daily-limit="6.4" data-daily-limit-edit><summary class="[^"]*">Edit limit</summary>`).MatchString(out) {
		t.Fatalf("Edit limit is not a closed disclosure button:\n%s", out)
	}
	for _, want := range []string{">Daily limit: $6.40.</p>", ">You set it here; it was declared as $10.</p>", week, `data-daily-limit-form`, "Go back to the declared $10"} {
		if !strings.Contains(out, want) {
			t.Errorf("Edit limit lacks %q:\n%s", want, out)
		}
	}
	viewer := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 2, Role: authz.RoleMember, Via: authz.ViaSession})
	if got := dailyLimitHTML(viewer, officerScope{Owner: 900, Team: true}, v, officerBudget{limit: 6.4}, officerSpend{}, week); got != "" {
		t.Errorf("a viewer who may not change it gets Edit limit:\n%s", got)
	}
}

// TestTheUnclaimedNoticeReadsRelativeToNow (item 11): the stored start time
// is drawn against the moment it is read — 30 min, then 3 h, then a day
// later — and a notice stored the old way is left as it was.
func TestTheUnclaimedNoticeReadsRelativeToNow(t *testing.T) {
	start := time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)
	q := "Officer example:officer: instance officer-example-1 " + unclaimedStartedWords("laptop", start) + " (window agents:@3) and has not claimed its item. Open the window to see."
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{start.Add(30 * time.Minute), "Officer example:officer: instance officer-example-1 started on laptop 30 min ago (window agents:@3) and has not claimed its item. Open the window to see."},
		{start.Add(3 * time.Hour), "Officer example:officer: instance officer-example-1 started on laptop 3 h ago (window agents:@3) and has not claimed its item. Open the window to see."},
		{start.Add(25 * time.Hour), "Officer example:officer: instance officer-example-1 started on laptop 1 day ago (window agents:@3) and has not claimed its item. Open the window to see."},
	} {
		if got := unclaimedQuestionAt(q, c.at); got != c.want {
			t.Errorf("read at %v:\n got %q\nwant %q", c.at, got, c.want)
		}
	}
	old := "Officer example:officer: instance officer-example-1 started on laptop 10 minutes ago (window agents:@3) and has not claimed its item."
	if got := unclaimedQuestionAt(old, start); got != old {
		t.Errorf("an old notice was rewritten: %q", got)
	}
}
