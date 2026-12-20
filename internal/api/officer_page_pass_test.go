package api

import (
	"context"
	"html"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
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
	out := runTimesHTML(runTimes{schedulesRead: true, next: &next, nextWords: "Its morning run",
		last: &lastRun{at: passNow.Add(-2*time.Hour - 5*time.Minute), title: "Checked the overnight backups", href: "/agents/officer-example-1/s/41"}}, passNow)
	top := strings.Join(strings.Fields(visibleText(out)), " ")
	if want := "Next run in 3 h · Its morning run Last run 2 h ago · Checked the overnight backups"; top != want {
		t.Errorf("How it runs' top reads\n%q\nwant\n%q", top, want)
	}
	// Next run is LIVE: a <time> the relative-time script redraws (its
	// instant in data-rel-until), never a server-frozen string.
	if !strings.Contains(out, `<span data-next-run-at><time datetime="2026-03-10T15:10:00Z" data-rel-until="`+strconv.FormatInt(next.UnixMilli(), 10)+`">in 3 h</time></span>`) {
		t.Errorf("Next run is not a live <time data-rel-until>:\n%s", out)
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

// TestTheLastRunLinksToWhatItDid: the officer's Activity tab AT that run —
// the run of its item (#run-<item>), whose heading says what woke it and
// links the session — a team's with its owner=.
//
// 🔴 RED at origin/main: the link was the session when there was one, else
// the tab's top (no fragment), where the run was one card among others.
func TestTheLastRunLinksToWhatItDid(t *testing.T) {
	for _, c := range []struct {
		item int64
		sc   officerScope
		want string
	}{
		{41, officerScope{Owner: 1}, "/officers/example:officer?tab=activity#run-41"},
		{9007, officerScope{Owner: 900, Team: true}, "/officers/example:officer?owner=900&tab=activity#run-9007"},
	} {
		if got := lastRunHref(c.item, c.sc, "example:officer"); got != c.want {
			t.Errorf("lastRunHref(%d, %+v) = %q, want %q", c.item, c.sc, got, c.want)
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
	if next == nil || !next.Equal(b) || words != "Its on run" {
		t.Errorf("next %v %q, want %v Its on run", next, words, b)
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

// TestTheStuckRuleAtItsBoundary (item 8, round 1's 🟡1), measured on both
// sides of the 2 h threshold for EACH thing that starts its clock: work
// queued, a deferred item that came due (its not_before), the last finish, a
// resume (its def's change) and a release by its daily limit (a raise, or the
// new day after a held yesterday). An instance holding an item, a paused
// officer and no due work are never stuck.
func TestTheStuckRuleAtItsBoundary(t *testing.T) {
	at := func(d time.Duration) *time.Time { x := passNow.Add(-d); return &x }
	long := at(36 * time.Hour)
	under, over := 2*time.Hour-time.Second, 2*time.Hour
	var none time.Time
	for _, c := range []struct {
		name     string
		st       builtin.NavState
		released time.Time
		stuck    bool
		for_     time.Duration
	}{
		{"queued just under", builtin.NavState{Enabled: true, OldestDue: at(under)}, none, false, 0},
		{"queued at the threshold", builtin.NavState{Enabled: true, OldestDue: at(over)}, none, true, over},
		{"36 h", builtin.NavState{Enabled: true, OldestDue: long, LastFinished: at(40 * time.Hour)}, none, true, 36 * time.Hour},
		// A deferred item: OldestDue is its not_before (NavStates' coalesce).
		{"deferred, came due just under", builtin.NavState{Enabled: true, OldestDue: at(under)}, none, false, 0},
		{"deferred, came due at the threshold", builtin.NavState{Enabled: true, OldestDue: at(over)}, none, true, over},
		{"finished just under ago", builtin.NavState{Enabled: true, OldestDue: long, LastFinished: at(under)}, none, false, 0},
		{"finished at the threshold", builtin.NavState{Enabled: true, OldestDue: long, LastFinished: at(over)}, none, true, over},
		{"resumed just under ago", builtin.NavState{Enabled: true, OldestDue: long, EnabledAt: *at(under)}, none, false, 0},
		{"resumed at the threshold", builtin.NavState{Enabled: true, OldestDue: long, EnabledAt: *at(over)}, none, true, over},
		{"released just under ago", builtin.NavState{Enabled: true, OldestDue: long}, *at(under), false, 0},
		{"released at the threshold", builtin.NavState{Enabled: true, OldestDue: long}, *at(over), true, over},
		{"an instance holds an item", builtin.NavState{Enabled: true, OldestDue: long, Working: 1}, none, false, 0},
		{"paused", builtin.NavState{Enabled: false, OldestDue: long}, none, false, 0},
		{"nothing due", builtin.NavState{Enabled: true}, none, false, 0},
	} {
		d, stuck := officerStuckFor(c.st, passNow, c.released)
		if stuck != c.stuck || (stuck && d != c.for_) {
			t.Errorf("%s: stuck %v for %v, want %v for %v", c.name, stuck, d, c.stuck, c.for_)
		}
	}
	if got := ui.OfficerStuckWords(36*time.Hour + 59*time.Minute); got != "stuck: nothing claimed for 36 h" {
		t.Errorf("the words: %q", got)
	}
}

// TestTheLimitReleaseStartsTheStuckClock (round 1's 🟡1): an officer its $10
// limit held yesterday ($10 spent) was released at today's 00:00 UTC — so at
// 01:59 it is not stuck and at 02:00 it is (both sides); one under its limit
// yesterday ($9.99) was never held, so 36 h of waiting is stuck at 01:59;
// today's raise releases it at the raise.
func TestTheLimitReleaseStartsTheStuckClock(t *testing.T) {
	o := officers.Officer{ID: "example:officer", Owner: 1, Backend: officers.BackendBuiltin, Budget: officers.Budget{DeclaredUSD: 10}}
	midnight := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	queued := midnight.Add(-36 * time.Hour)
	ref := builtin.OfficerRef{Owner: 1, Officer: o.ID}
	stateAt := func(spentYesterday float64, raised *time.Time, now time.Time) officerState {
		in := officerStateInputs{states: map[builtin.OfficerRef]builtin.NavState{ref: {Enabled: true, Mode: "live", OldestDue: &queued, SpentYesterday: spentYesterday, RaisedAt: raised}},
			statesOK: true, capsOK: true, spentOK: true, spentRead: true, needs: needsReads{ok: true}}
		return officerStateOf(in, ref, &o, true, now)
	}
	for _, c := range []struct {
		name  string
		spent float64
		at    time.Duration
		stuck time.Duration
	}{
		{"held yesterday, 01:59", 10, 2*time.Hour - time.Minute, 0},
		{"held yesterday, 02:00", 10, 2 * time.Hour, 2 * time.Hour},
		{"not held yesterday, 01:59", 9.99, 2*time.Hour - time.Minute, 36*time.Hour + 2*time.Hour - time.Minute},
	} {
		if got := stateAt(c.spent, nil, midnight.Add(c.at)).stuckFor; got != c.stuck {
			t.Errorf("%s: stuck for %v, want %v", c.name, got, c.stuck)
		}
	}
	raised := midnight.Add(5 * time.Hour)
	if got := stateAt(9.99, &raised, raised.Add(2*time.Hour-time.Second)).stuckFor; got != 0 {
		t.Errorf("raised just under 2 h ago: stuck for %v", got)
	}
	if got := stateAt(9.99, &raised, raised.Add(2*time.Hour)).stuckFor; got != 2*time.Hour {
		t.Errorf("raised 2 h ago: stuck for %v, want 2h", got)
	}
}

// TestTheFailureRuleIsOneRule (round 1's 🟡4): a failed state, limit or
// spend read shows no stuck; a failed drafts/asks read — or, for a builtin
// officer, the state read — shows no count. The same function the sidebar,
// the list and the page call.
func TestTheFailureRuleIsOneRule(t *testing.T) {
	o := officers.Officer{ID: "example:officer", Owner: 1, Backend: officers.BackendBuiltin}
	ref := builtin.OfficerRef{Owner: 1, Officer: o.ID}
	long := passNow.Add(-36 * time.Hour)
	full := func() officerStateInputs {
		return officerStateInputs{states: map[builtin.OfficerRef]builtin.NavState{ref: {Enabled: true, OldestDue: &long, Refusals: 2}},
			statesOK: true, capsOK: true, spentOK: true, spentRead: true, needs: needsReads{ok: true}}
	}
	if st := officerStateOf(full(), ref, &o, true, passNow); st.stuckFor != 36*time.Hour || !st.needsKnown || st.needsYou != 2 {
		t.Fatalf("control: every read answered: %+v", st)
	}
	for name, mut := range map[string]func(*officerStateInputs){
		"states": func(in *officerStateInputs) { in.statesOK = false },
		"caps":   func(in *officerStateInputs) { in.capsOK = false },
		"spend":  func(in *officerStateInputs) { in.spentOK = false },
	} {
		in := full()
		mut(&in)
		if st := officerStateOf(in, ref, &o, true, passNow); st.stuckFor != 0 {
			t.Errorf("a failed %s read still shows stuck: %+v", name, st)
		}
	}
	in := full()
	in.needs.ok = false
	if st := officerStateOf(in, ref, &o, true, passNow); st.needsKnown {
		t.Errorf("a failed needs read still shows a count: %+v", st)
	}
	in = full()
	in.statesOK = false
	if st := officerStateOf(in, ref, &o, true, passNow); st.needsKnown {
		t.Errorf("a failed state read still counts a builtin officer's refusals: %+v", st)
	}
	// A non-builtin officer's count needs no state read.
	in.needs = needsReads{ok: true, asks: []attention.Ask{{ID: 1, Owner: 1, Asker: attention.Asker{System: true, Label: officerAskLabel("hq:desk")}}}}
	if st := officerStateOf(in, builtin.OfficerRef{Owner: 1, Officer: "hq:desk"}, nil, false, passNow); !st.needsKnown || st.needsYou != 1 {
		t.Errorf("a non-builtin officer's ask: %+v", st)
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
			{Owner: 1, Officer: "scout:areaa"}:     {Enabled: true, Mode: "live", OldestDue: ago(36 * time.Hour), LastFinished: ago(40 * time.Hour)},
			{Owner: 1, Officer: "scout:areab"}:     {Enabled: false, Mode: "live"},
			{Owner: 1, Officer: "scout:areac"}:     {Enabled: true, Mode: "shadow", OldestDue: ago(5 * time.Hour)},
			{Owner: navTeam, Officer: "ops:watch"}: {Enabled: true, Mode: "live", OldestDue: ago(2*time.Hour - time.Minute), Refusals: 2},
			{Owner: 1, Officer: "draft:desk"}:      {Enabled: true, Mode: "live", OldestDue: ago(10 * time.Hour)},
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
	// An ICON button: its name in aria-label and title, a 44px target.
	if !regexp.MustCompile(`^<details class="[^"]*" id="officer-daily-limit" data-daily-limit="6.4" data-daily-limit-edit><summary class="[^"]*min-h-\[44px\][^"]*min-w-\[44px\][^"]*" aria-label="Edit limit" title="Edit limit"><svg [^>]*aria-hidden="true"[^>]*>(?:<[^>]+>)+</svg></summary>`).MatchString(out) {
		t.Fatalf("Edit limit is not a closed disclosure icon button:\n%s", out)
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

// TestThePRQueueCardIsCompactAndOnlyWhenNonEmpty (D2): the queue's one
// surface draws nothing for an empty queue, and one line per queued create —
// repository · branch, how long it waited — with no item ids or heads.
func TestThePRQueueCardIsCompactAndOnlyWhenNonEmpty(t *testing.T) {
	if got := prQueueCardHTML(nil, passNow); got != "" {
		t.Fatalf("an empty queue draws %q", got)
	}
	out := prQueueCardHTML([]officers.QueuedPR{{ID: 7, Repo: "example-org/example-repo", Branch: "fix-backup-check", Item: 41, HeadSHA: "0123456789abcdef0123", QueuedAt: passNow.Add(-2 * time.Hour)}}, passNow)
	top := strings.Join(strings.Fields(visibleText(out)), " ")
	if want := "Queued pull requests example-org/example-repo · fix-backup-check queued 2 h ago"; top != want {
		t.Errorf("the card reads %q, want %q", top, want)
	}
}

// passPlugins is a plugin store answering DraftCards with cards.
type passPlugins struct {
	plugins.Store
	cards []plugins.DraftCard
}

func (p *passPlugins) DraftCards(context.Context, int) ([]plugins.DraftCard, error) {
	return p.cards, nil
}
func (p *passPlugins) DraftCard(context.Context, int64) (plugins.DraftCard, error) {
	return plugins.DraftCard{}, plugins.ErrNotFound
}

// passAttention is an attention store answering Open with asks.
type passAttention struct {
	attention.Store
	asks []attention.Ask
}

func (a *passAttention) Open(context.Context) ([]attention.Ask, error) { return a.asks, nil }
func (a *passAttention) ConfirmAsksForDrafts(context.Context, []int64, int) (map[int64]attention.DraftConfirmAsks, error) {
	return nil, nil
}

// TestEverySurfaceCountsWhatNeedsYouAlike (round 1's 🟡2): with 70 pending
// drafts from a builtin officer (more than the Asks page's 50), two asks
// from an HQ officer and one refusal, the sidebar's row (the roster), the
// Officers list's base read and the officer page's decorated read all count
// the SAME number for each officer — the 50 the Asks page draws, never 70 —
// through needsYouOf; the tab badge sums the rows (ui's test).
func TestEverySurfaceCountsWhatNeedsYouAlike(t *testing.T) {
	s := navRosterServer(t, 1) // scout:areaa (builtin, $7.50)
	s.officerRT.env = append(s.officerRT.env, officers.Officer{ID: "hq:desk", Owner: 1, MaxInstances: 1})
	officer := "scout:areaa"
	post := plugins.TargetPost
	pid := int64(3)
	var cards []plugins.DraftCard
	for i := 0; i < 70; i++ {
		cards = append(cards, plugins.DraftCard{Draft: plugins.Draft{ID: int64(1000 - i), OwnerID: 1, Status: plugins.DraftPending, Officer: &officer,
			PluginID: &pid, TargetKind: &post, ExpiresAt: time.Now().Add(time.Hour)}})
	}
	s.ext.Plugins = &passPlugins{cards: cards}
	label := officerAskLabel("hq:desk")
	s.ext.Attention = &passAttention{asks: []attention.Ask{{ID: 1, Owner: 1, Asker: attention.Asker{System: true, Label: label}}, {ID: 2, Owner: 1, Asker: attention.Asker{System: true, Label: label}}}}
	ctx := navViewer(t)
	refs := map[string]builtin.OfficerRef{"builtin": {Owner: 1, Officer: officer}, "hq": {Owner: 1, Officer: "hq:desk"}}
	reads := &navCountingReads{states: map[builtin.OfficerRef]builtin.NavState{refs["builtin"]: {Enabled: true, Mode: "live", Refusals: 1}}}
	rows := map[string]int{}
	for _, o := range s.navOfficerRoster(ctx, reads) {
		rows[o.ID] = o.NeedsYou
	}
	base, decorated := s.readNeedsBase(ctx), s.readNeeds(ctx)
	if !base.ok || !decorated.ok {
		t.Fatalf("a needs read failed: base %v decorated %v", base.ok, decorated.ok)
	}
	for kind, want := range map[string]int{"builtin": 50 + 1, "hq": 2} {
		ref := refs[kind]
		refusals := 0
		if kind == "builtin" {
			refusals = 1
		}
		list := needsYouOf(base, ref.Owner, ref.Officer, refusals)
		page := needsYouOf(decorated, ref.Owner, ref.Officer, refusals)
		if rows[ref.Officer] != want || list != want || page != want {
			t.Errorf("%s officer: sidebar row %d, list %d, page %d; want %d on all", kind, rows[ref.Officer], list, page, want)
		}
	}
}

// TestTheWaitingCardShowsWhatIsQueued (round 1's 🟡3): nothing queued draws
// nothing; five queued draw "5 queued", the OLDEST three by what they are,
// their subjects and how long they waited, and "and 2 more".
func TestTheWaitingCardShowsWhatIsQueued(t *testing.T) {
	if got := waitingCardHTML(nil, passNow); got != "" {
		t.Fatalf("an empty queue draws %q", got)
	}
	var items []pageItem // newest first, as the store lists them
	for i := 5; i >= 1; i-- {
		// id 5 the newest (1 h ago), id 1 the oldest (5 h ago).
		items = append(items, pageItem{ID: int64(i), Status: "open", Kind: "manual.run", SubjectKey: "backup-job-" + strconv.Itoa(i), CreatedAt: passNow.Add(-time.Duration(6-i) * time.Hour)})
	}
	out := waitingCardHTML(items, passNow)
	top := strings.Join(strings.Fields(visibleText(out)), " ")
	want := "Waiting 5 queued A run you asked for backup-job-1 queued 5 h ago A run you asked for backup-job-2 queued 4 h ago " +
		"A run you asked for backup-job-3 queued 3 h ago and 2 more"
	if top != want {
		t.Errorf("the card reads\n%q\nwant\n%q", top, want)
	}
	if strings.Count(out, `data-item-status="open"`) != 3 {
		t.Errorf("each named item does not carry its machine state:\n%s", out)
	}
	if !strings.Contains(out, `id="officer-waiting" data-waiting-count="5"`) {
		t.Errorf("no card id and count:\n%s", out)
	}
}

// TestNextRunSaysPausedOrHeld (round 1's 🟢): a paused or held officer's
// Next run says so, never a countdown it will not honour.
func TestNextRunSaysPausedOrHeld(t *testing.T) {
	next := passNow.Add(3 * time.Hour)
	for _, c := range []struct {
		rt   runTimes
		want string
	}{
		{runTimes{schedulesRead: true, next: &next, paused: true}, "Next run Paused: it does not run until you resume it. Last run Not yet."},
		{runTimes{schedulesRead: true, next: &next, held: true}, "Next run Held: today's limit is spent, so it is not woken until the next UTC day or a raise. Last run Not yet."},
	} {
		out := runTimesHTML(c.rt, passNow)
		if top := strings.Join(strings.Fields(html.UnescapeString(visibleText(out))), " "); top != c.want {
			t.Errorf("got %q, want %q", top, c.want)
		}
		if strings.Contains(out, "data-rel-until") {
			t.Errorf("a countdown is drawn: %s", out)
		}
	}
}
