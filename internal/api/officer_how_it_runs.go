package api

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/cronspec"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// THE OFFICER PAGE'S "HOW IT RUNS" (operator: "see its schedule and what
// triggers it. Does it trigger on a cron? Does it get triggered by some
// event?"). It EXPLAINS; it adds no trigger:
//
//   - its schedules by TIME (scheduleGroups): each time in plain words once
//     (cronspec.Describe: "Weekdays at 09:00 UTC") with its next fire, and
//     under it what each schedule at that time does ("Posts to Instagram":
//     scheduleDoesWords) and its last run, its name and raw cron behind an
//     ⓘ — with the add and delete it always had;
//   - "What else wakes it": where its items ACTUALLY came from in the last
//     wakeWindow, counted (builtin.Store.TriggerGroups, classified by
//     itemWakeSource), plus the messages its chief sent it. Nothing is
//     inferred from configuration: a source that has not woken it in the
//     window is not listed.
// ---------------------------------------------------------------------------

// wakeWindow is how far back "What else wakes it" counts.
const wakeWindow = 30 * 24 * time.Hour

// The places an officer's work comes from, as itemWakeSource names them.
// Every label is plain words (the operator rule): no kind, no id.
const (
	wakeSchedule   = "schedule"
	wakeRunNow     = "run-now"
	wakeChiefRun   = "chief-run"
	wakeYouQueued  = "you-queued"
	wakeReplies    = "replies"
	wakeEngagement = "engagement"
	wakePlugin     = "plugin"
	wakeRefused    = "refused"
	wakeSession    = "session"
	wakeOther      = "other"
	// wakeChiefMessage is not an item: a chief's message (its audit row).
	wakeChiefMessage = "chief-message"
)

// wakeLabels are each source's words.
var wakeLabels = map[string]string{
	wakeSchedule:     "Its schedules",
	wakeRunNow:       "You pressed Run now",
	wakeChiefRun:     "Your chief asked it to run",
	wakeYouQueued:    "Work you sent it from one of your sessions or the command line",
	wakeReplies:      "Replies to its posts",
	wakeEngagement:   "People engaging with its posts",
	wakePlugin:       "Messages from an app connected to it",
	wakeRefused:      "A post it drafted was turned down",
	wakeSession:      "One of your sessions stopped",
	wakeOther:        "Other work sent to it",
	wakeChiefMessage: "Messages from your chief",
}

// itemWakeSource is THE rule for where one of an officer's items came from,
// WHO CREATED IT FIRST, its kind only where the creator agrees with it: a
// schedule (its recorded officer_items.schedule_name, written by a fire
// alone: never inferred); then an item the OWNER queued (origin owner) —
// their Run now (manual.run, run-now), their re-file of a refused draft, and
// every other kind as work they queued (officer_item_enqueue, the command
// line and the admin API take any kind, so a borrowed plugin.reply or chat
// is never read as a plugin's or a chat's); then, of what muster and its
// plugins create (origin ""), the chief's Run now (chiefRunNowSubject), a
// refused draft's follow-up, a plugin's message (plugin.*), a stopped
// session (the session minder), else "other work". Recent activity and How
// it runs both classify by it.
func itemWakeSource(kind, origin, runSubject string, scheduled bool) string {
	switch {
	case scheduled:
		return wakeSchedule
	case origin == officers.OriginOwner && kind == runNowKind && runSubject == runNowSubject:
		return wakeRunNow
	case origin == officers.OriginOwner && kind == draftRefusedKind:
		return wakeRefused
	case origin == officers.OriginOwner:
		return wakeYouQueued
	case kind == runNowKind && runSubject == chiefRunNowSubject:
		return wakeChiefRun
	case kind == draftRefusedKind:
		return wakeRefused
	case kind == "plugin.reply":
		return wakeReplies
	case kind == builtin.EngagementItemKind:
		return wakeEngagement
	case strings.HasPrefix(kind, "plugin."):
		return wakePlugin
	case kind == minderItemKind:
		return wakeSession
	}
	return wakeOther
}

// wakeCount is one line of "What else wakes it".
type wakeCount struct {
	source string
	n      int
}

// wakeCounts folds an officer's item groups (and its chief's messages, n)
// into one count per source, largest first, then by label; the schedule's
// own count apart.
func wakeCounts(groups []builtin.TriggerGroup, chiefMessages int) (others []wakeCount, scheduled int) {
	by := map[string]int{}
	for _, g := range groups {
		src := itemWakeSource(g.Kind, g.Origin, g.RunSubject, g.Scheduled)
		if src == wakeSchedule {
			scheduled += g.N
			continue
		}
		by[src] += g.N
	}
	if chiefMessages > 0 {
		by[wakeChiefMessage] += chiefMessages
	}
	for src, n := range by {
		others = append(others, wakeCount{src, n})
	}
	sort.Slice(others, func(i, j int) bool {
		if others[i].n != others[j].n {
			return others[i].n > others[j].n
		}
		return wakeLabels[others[i].source] < wakeLabels[others[j].source]
	})
	return others, scheduled
}

// timesWords is n as "once", "twice", "N times".
func timesWords(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return strconv.Itoa(n) + " times"
}

// chiefMessagesSince is how many messages owner's chief sent officer id since
// since (its audit rows), 0 when they cannot be read.
func (s *Server) chiefMessagesSince(ctx context.Context, sc officerScope, id string, since time.Time) int {
	rd, ok := s.ext.Users.(chiefAuditReader)
	if !ok || sc.Team {
		return 0
	}
	rows, err := rd.ChiefOfficerAudit(ctx, sc.Owner, chiefActionObject(id), 200)
	if err != nil {
		s.logger.Printf("officers: read the chief's acts on %s for How it runs: %v", id, err)
		return 0
	}
	n := 0
	for _, e := range rows {
		if !e.At.Before(since) && strings.TrimPrefix(e.Action, users.ChiefOfficerActionPrefix) == "message" {
			n++
		}
	}
	return n
}

// howItRunsHTML is the section for officer v, SIMPLIFIED (operator
// decision): its top says only two things, in relative words — when it
// runs next (its schedules' soonest fire, and that time in words) and when it
// last ran, a link to what that run did (runTimesHTML). Its schedules (with
// add and delete when writable) and what else wakes it are folded under one
// disclosure below them, open only when a schedule save was refused. chat
// says the page draws a chat with it (which wakes it too). form is what its
// Add a schedule form is drawn with (postedScheduleForm).
func (s *Server) howItRunsHTML(ctx context.Context, sc officerScope, v declaredOfficerView, writable, chat bool, form scheduleFormState, held bool) string {
	esc := html.EscapeString
	now := s.officerNow()
	list, err := s.officerStore.ListSchedules(ctx, sc.Owner, v.ID)
	var b strings.Builder
	b.WriteString(`<section class="` + adminCard + `" id="officer-schedules"><h2 class="text-base font-semibold text-fg">How it runs</h2>`)
	rt := runTimes{schedulesRead: err == nil, paused: v.Paused != nil && *v.Paused, held: held}
	if err == nil {
		rt.next, rt.nextWords = nextFire(list)
	}
	rt.last, rt.working = s.lastRunOf(ctx, sc, v)
	b.WriteString(runTimesHTML(rt, now))
	if err == nil && len(list) > 0 {
		// What each of its schedules' runs does, a tap each (operator: "show
		// something that we can click on to see what the run actually does").
		b.WriteString(runDoesHTML(sc, v.ID, list, s.runDoesOf(ctx, sc, v, list), now))
	}
	open := ""
	if form.Refused {
		open = " open"
	}
	b.WriteString(`<details class="flex min-w-0 flex-col gap-3" id="officer-schedules-more"` + open + `><summary class="` + ui.OfficerDisclosureClass + `">Its schedules and what wakes it</summary><div class="flex min-w-0 flex-col gap-3">`)
	b.WriteString(`<h3 class="text-sm font-semibold text-fg">Its schedules</h3>`)
	switch {
	case err != nil:
		b.WriteString(`<p class="text-sm text-fg2">Its schedules could not be read just now.</p>`)
	case len(list) == 0:
		b.WriteString(`<p class="text-sm text-fg2" id="officer-schedules-none">None: it works only when you give it work (Run now) or something sends it some.</p>`)
	default:
		b.WriteString(`<ul class="flex flex-col divide-y divide-line" data-schedule-groups>`)
		for _, g := range scheduleGroups(list) {
			b.WriteString(scheduleGroupHTML(sc, v.ID, g, writable, now))
		}
		b.WriteString(`</ul>`)
	}
	groups, gerr := s.officerStore.TriggerGroups(ctx, sc.Owner, v.ID, now.Add(-wakeWindow))
	if gerr != nil {
		s.logger.Printf("officers: read where %s's work came from: %v", v.ID, gerr)
	}
	others, scheduled := wakeCounts(groups, s.chiefMessagesSince(ctx, sc, v.ID, now.Add(-wakeWindow)))
	if scheduled > 0 {
		b.WriteString(`<p class="text-sm text-fg2" data-wakes-scheduled="` + strconv.Itoa(scheduled) + `">In the last 30 days its schedules woke it ` + esc(timesWords(scheduled)) + `.</p>`)
	}
	if writable {
		b.WriteString(scheduleAddFormHTML(sc, v.ID, form))
	}
	b.WriteString(`<div class="flex flex-col gap-2" id="officer-wakes"><h3 class="text-sm font-semibold text-fg">What else wakes it</h3>`)
	switch {
	case gerr != nil:
		b.WriteString(`<p class="text-sm text-fg2">This could not be read just now.</p>`)
	case len(others) == 0 && len(list) > 0:
		b.WriteString(`<p class="text-sm text-fg2" data-wakes-none>Only its schedules wake it: nothing else has in the last 30 days.</p>`)
	case len(others) == 0:
		b.WriteString(`<p class="text-sm text-fg2" data-wakes-none>Nothing has woken it in the last 30 days.</p>`)
	default:
		b.WriteString(`<p class="text-xs text-fg2">In the last 30 days:</p><ul class="flex flex-col gap-1">`)
		for _, w := range others {
			b.WriteString(`<li class="flex items-baseline gap-2 text-sm text-fg" data-wake="` + esc(w.source) + `" data-wake-count="` + strconv.Itoa(w.n) + `"><span class="min-w-0 flex-1 break-words">` +
				esc(wakeLabels[w.source]) + `</span><span class="text-xs text-fg2">` + esc(timesWords(w.n)) + `</span></li>`)
		}
		b.WriteString(`</ul>`)
	}
	if chat {
		b.WriteString(`<p class="text-xs text-fg2" data-wakes-chat>Writing to it in its chat on this page wakes it too.</p>`)
	}
	b.WriteString(`</div></div></details></section>`)
	return b.String()
}

// runTimes is what How it runs' top says: its next run and its last.
type runTimes struct {
	// schedulesRead: its schedules were read (next is then known).
	schedulesRead bool
	// next is its schedules' soonest fire (nil: none is on); nextWords what
	// that schedule does ("Its morning run": scheduleDoesWords) — never its
	// time in words, which its folded line below says once (grouped).
	next      *time.Time
	nextWords string
	// paused: it is paused; held: its daily limit holds it now — either
	// says so instead of a countdown nothing will honour.
	paused, held bool
	// last is the item it last finished (nil: none yet); working: an
	// instance holds an item now.
	last    *lastRun
	working bool
}

// lastRun is the item an officer last finished, as How it runs links it.
type lastRun struct {
	at    time.Time
	title string
	// href is what that run did: its run on the Activity tab (lastRunHref).
	href string
}

// nextFire is list's soonest fire among the schedules switched on, and what
// that schedule does (scheduleDoesWords); nil when none is on.
func nextFire(list []builtin.Schedule) (*time.Time, string) {
	var next *time.Time
	words := ""
	for _, sch := range list {
		if sch.Enabled && sch.NextFireAt != nil && (next == nil || sch.NextFireAt.Before(*next)) {
			next, words = sch.NextFireAt, scheduleDoesWords(sch)
		}
	}
	return next, words
}

// lastRunOf is the item officer v last finished, with the link to what it
// did — its run on the Activity tab (lastRunHref), whose heading links the
// session that ran it — and whether an instance holds an item now. nil when
// it has finished none (or they cannot be read: logged).
func (s *Server) lastRunOf(ctx context.Context, sc officerScope, v declaredOfficerView) (*lastRun, bool) {
	items, err := s.officerStore.ActivityItems(ctx, sc.Owner, v.ID, []string{builtin.EventFinished, builtin.EventWorking}, false, feedNoCursor, 10)
	if err != nil {
		s.logger.Printf("officers: read %s's last run for How it runs: %v", v.ID, err)
		return nil, false
	}
	working := false
	for _, it := range items {
		if it.Event == builtin.EventWorking {
			working = true
			continue
		}
		return &lastRun{at: it.At, title: itemTitle(it), href: lastRunLink(it.ID, sc, v.ID, s.officerChatAvailable(sc, v) && s.officerRT != nil)}, working
	}
	return nil, working
}

// lastRunHref is THE target of Last run's link: officer id's Activity tab AT
// the run of item (runAnchor) — what woke it and everything that run did, the
// session it ran in one link further (its heading's Show session). It was the
// session when there was one, else the tab's top, where the run was one card
// among others ("I'm back on the activity page … it seems kind of random").
func lastRunHref(item int64, sc officerScope, id string) string {
	return officerHref(sc, id, "") + joinQuery(sc, officerTabParam+"="+officerTabActivity) + "#" + runAnchor(item)
}

// lastRunLink is THE target of Last run's link (operator: "under how it runs
// we can have last run … clicking into it … view the session as a chat"):
// for a viewer who may chat with the officer (chat), that run opened as a
// chat (runChatHref: its conversation, and a follow-up on it); for anyone
// else, the run on the Activity tab (lastRunHref).
func lastRunLink(item int64, sc officerScope, id string, chat bool) string {
	if chat {
		return runChatHref(sc, id, item)
	}
	return lastRunHref(item, sc, id)
}

// runTimesHTML is How it runs' top at now: "Next run" — in relative words
// kept live (ui.RelativeUntilHTML), with its schedule's time in words — and "Last run" —
// how long ago (ui.RelativeWhenHTML, redrawn against the reader's clock) and
// what it was, ONE link to what it did. Nothing else.
func runTimesHTML(rt runTimes, now time.Time) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<dl class="` + ui.OfficerRunTimesClass + `" data-run-times>`)
	b.WriteString(`<dt class="text-fg2">Next run</dt><dd class="min-w-0 break-words text-fg" data-next-run>`)
	switch {
	case !rt.schedulesRead:
		b.WriteString(`Its schedules could not be read just now.`)
	case rt.paused:
		b.WriteString(`<span data-next-run-off="paused">Paused: it does not run until you resume it.</span>`)
	case rt.held:
		b.WriteString(`<span data-next-run-off="held">Held: today's limit is spent, so it is not woken until the next UTC day or a raise.</span>`)
	case rt.next == nil:
		b.WriteString(`Not scheduled: it runs when you give it work or something sends it some.`)
	default:
		// Live: the page's relative-time script redraws it as it nears.
		b.WriteString(`<span data-next-run-at>` + ui.RelativeUntilHTML(*rt.next, now) + `</span>` +
			`<span class="text-fg2"> · ` + esc(rt.nextWords) + `</span>`)
	}
	b.WriteString(`</dd><dt class="text-fg2">Last run</dt><dd class="min-w-0 break-words text-fg" data-last-run>`)
	if rt.last == nil {
		b.WriteString(`Not yet.`)
	} else {
		b.WriteString(`<a href="` + esc(rt.last.href) + `" class="` + ui.OfficerLastRunLinkClass + `" data-last-run-link>` +
			ui.RelativeWhenHTML("", rt.last.at, now) + `<span class="min-w-0 break-words"> · ` + esc(rt.last.title) + `</span></a>`)
	}
	if rt.working {
		b.WriteString(`<span class="block text-xs text-fg2" data-run-working>It is working on something now.</span>`)
	}
	b.WriteString(`</dd></dl>`)
	return b.String()
}

// runDoes is what "What its runs do" draws beside its schedules: the version
// of the instructions its runs work from now (0: not known), each
// schedule's newest runs (by its name, newest first), and whether a run
// opens as a chat for the viewer (else it opens on the Activity tab).
type runDoes struct {
	version int
	runs    map[string][]builtin.Run
	chat    bool
}

// runDoesShown is how many of each schedule's newest runs it lists.
const runDoesShown = 3

// runDoesOf reads runDoes for officer v and its schedules list (what cannot
// be read is left out, logged).
func (s *Server) runDoesOf(ctx context.Context, sc officerScope, v declaredOfficerView, list []builtin.Schedule) runDoes {
	d := runDoes{chat: s.officerChatAvailable(sc, v) && s.officerRT != nil}
	if c, ok := s.officerCharterOf(ctx, sc, v); ok {
		d.version = c.Version
	}
	names := make([]string, 0, len(list))
	for _, sch := range list {
		names = append(names, sch.Name)
	}
	runs, err := s.officerStore.ScheduleRuns(ctx, sc.Owner, v.ID, names, runDoesShown)
	if err != nil {
		s.logger.Printf("officers: read %s's schedules' runs for How it runs: %v", v.ID, err)
	}
	d.runs = runs
	return d
}

// runDoesHTML is "What its runs do": for each schedule of list, a tap that
// opens what a run of it is — what starts it (its schedule, when next and
// last: its time in words is its line under "Its schedules"), what it
// is sent (runSentHTML: its prompt as written, or none), the instructions it
// works from, and its newest runs, each opening as a chat (runChatHref) for a
// viewer who may chat with it, else at its run on the Activity tab.
func runDoesHTML(sc officerScope, officer string, list []builtin.Schedule, d runDoes, now time.Time) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<div class="flex min-w-0 flex-col gap-1" id="officer-run-does"><h3 class="text-sm font-semibold text-fg">What its runs do</h3><ul class="flex flex-col gap-1">`)
	for _, sch := range list {
		b.WriteString(`<li><details class="group min-w-0" data-run-does="` + esc(sch.Name) + `"><summary class="` + ui.OfficerDisclosureClass + `">` +
			esc(scheduleDoesWords(sch)) + `</summary><div class="flex min-w-0 flex-col gap-2 py-2">`)
		// Its timing, relatively: the time in words is its line below, once
		// for every schedule at that time (scheduleGroups).
		starts := "Its schedule starts it"
		switch {
		case !sch.Enabled:
			starts = "Its schedule is switched off, so nothing starts it now"
		case sch.NextFireAt != nil:
			starts += ": next " + ui.RelativeUntil(*sch.NextFireAt, now)
		}
		if sch.LastFiredAt != nil {
			starts += ", last " + ui.RelativeWhen(*sch.LastFiredAt, now)
		}
		starts += "."
		b.WriteString(`<p class="text-sm text-fg" data-run-does-starts>` + esc(starts) + `</p>`)
		b.WriteString(runSentHTML(sch.Payload, "Each run is sent"))
		if d.version > 0 {
			b.WriteString(`<p class="text-sm text-fg2" data-run-does-version="` + strconv.Itoa(d.version) + `">It works from its instructions, version ` + strconv.Itoa(d.version) + `. ` +
				`<a href="` + esc(officerHref(sc, officer, "")+joinQuery(sc, officerTabParam+"="+officerTabOverview)+"#"+officerCharterID) + `" class="` + ui.OfficerFeedRunLinkClass + `" data-run-does-instructions>Read them</a></p>`)
		}
		if runs := d.runs[sch.Name]; len(runs) > 0 {
			b.WriteString(`<p class="text-xs font-medium text-fg2">Its latest runs</p><ul class="flex flex-col gap-1" data-run-does-runs>`)
			for _, run := range runs {
				href := lastRunHref(run.ID, sc, officer)
				if d.chat {
					href = runChatHref(sc, officer, run.ID)
				}
				b.WriteString(`<li><a href="` + esc(href) + `" class="` + ui.OfficerLastRunLinkClass + `" data-run-does-run="` + strconv.FormatInt(run.ID, 10) + `">` +
					ui.RelativeWhenHTML("", run.CreatedAt, now) + `<span class="min-w-0 break-words"> · ` + esc(runStateWords(run)) + ` · ` + esc(runTitle(run)) + `</span></a></li>`)
			}
			b.WriteString(`</ul>`)
		} else {
			b.WriteString(`<p class="text-xs text-fg2" data-run-does-none>It has not run yet.</p>`)
		}
		b.WriteString(`</div></details></li>`)
	}
	b.WriteString(`</ul></div>`)
	return b.String()
}

// scheduleGroups is list grouped by their cron, in the order each cron first
// appears: schedules that fire at the same time are ONE time line on the page
// (two posting passes at 17:30 read as duplicates when each drew "Every day at
// 17:30 UTC" on its own).
func scheduleGroups(list []builtin.Schedule) [][]builtin.Schedule {
	var out [][]builtin.Schedule
	at := map[string]int{}
	for _, sch := range list {
		i, ok := at[sch.Cron]
		if !ok {
			i = len(out)
			at[sch.Cron] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], sch)
	}
	return out
}

// scheduleVenue is the venue a schedule posts to, "" for none it names: its
// payload's "venue", else a known venue named by a word of its name
// ("pass-instagram"). Never inferred from anything else.
func scheduleVenue(sch builtin.Schedule) string {
	var p struct {
		Venue string `json:"venue"`
	}
	if len(sch.Payload) > 0 && json.Unmarshal(sch.Payload, &p) == nil && strings.TrimSpace(p.Venue) != "" {
		return strings.ToLower(strings.TrimSpace(p.Venue))
	}
	for _, w := range strings.FieldsFunc(strings.ToLower(sch.Name), func(c rune) bool { return c == '-' || c == '_' || c == '.' || c == ':' || c == ' ' }) {
		switch w {
		case plugins.VenueInstagram, plugins.VenueFacebook, plugins.VenueReddit, plugins.VenueX:
			return w
		}
	}
	return ""
}

// scheduleDoesWords is what a schedule does, in a person's words: posting to
// the venue it names (scheduleVenue), the wizard's own "pass" (its regular
// work), else its name read as words ("weekly-digest": "Its weekly digest
// run"). Never a kind or a subject.
func scheduleDoesWords(sch builtin.Schedule) string {
	if v := scheduleVenue(sch); v != "" {
		return "Posts to " + venueWords(v)
	}
	if sch.Name == "pass" {
		return "Its regular work"
	}
	words := strings.Join(strings.FieldsFunc(sch.Name, func(c rune) bool { return c == '-' || c == '_' || c == '.' || c == ':' }), " ")
	if words == "" {
		return "A run on its schedule"
	}
	return "Its " + words + " run"
}

// scheduleGroupHTML is one time line of How it runs: the schedules of group
// (one cron), the time in words (cronspec.Describe) once, its next fire, and
// each schedule as what it does, its last run, its ⓘ (its name and cron) and
// Delete when writable.
func scheduleGroupHTML(sc officerScope, officer string, group []builtin.Schedule, writable bool, now time.Time) string {
	esc := html.EscapeString
	cron := group[0].Cron
	var next *time.Time
	for _, sch := range group {
		if sch.Enabled && sch.NextFireAt != nil && (next == nil || sch.NextFireAt.Before(*next)) {
			next = sch.NextFireAt
		}
	}
	when := "Switched off"
	if next != nil {
		when = "Next " + ui.RelativeUntil(*next, now)
	}
	var b strings.Builder
	b.WriteString(`<li class="flex flex-col gap-1 py-2" data-schedule-time="` + esc(cron) + `">` +
		`<span class="text-sm font-medium text-fg" data-schedule-words>` + esc(cronspec.Describe(cron)) + `</span>` +
		`<span class="text-xs text-fg2" data-schedule-next>` + esc(when) + `</span><ul class="flex flex-col gap-1">`)
	for _, sch := range group {
		last := "has not run yet"
		if sch.LastFiredAt != nil {
			last = "last ran " + ui.RelativeWhen(*sch.LastFiredAt, now)
		}
		if !sch.Enabled {
			last = "Switched off · " + last
		}
		b.WriteString(`<li class="flex flex-wrap items-center gap-2" data-schedule="` + esc(sch.Name) + `"><span class="flex min-w-0 flex-1 flex-col">` +
			`<span class="text-sm text-fg" data-schedule-does>` + esc(scheduleDoesWords(sch)) + `</span>` +
			`<span class="text-xs text-fg2" data-schedule-when>` + esc(capFirst(last)) + `</span></span>` +
			ui.InfoSheetHTML(ui.InfoSheet{ID: "schedule-" + sch.Name + "-info", Label: "Details of this schedule", Heading: "Details",
				Lead: "What muster records for it:", Code: "schedule " + sch.Name + " · cron " + sch.Cron + " (UTC) · item " + sch.Kind + " · " + sch.SubjectKey}))
		if writable {
			b.WriteString(`<form method="POST" action="` + esc(officersPagePath+"/"+url.PathEscape(officer)+"/schedules/"+url.PathEscape(sch.Name)+"/delete") + `">` + sc.ownerField() +
				`<button type="submit" class="` + adminQuiet + `">Delete</button></form>`)
		}
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ul></li>`)
	return b.String()
}

// scheduleFormState is what the "Add a schedule" form is drawn with: after a
// refused save (Refused), the preset, five fields and name that were posted,
// so the redraw keeps the user's choice rather than resetting to the first
// preset. The zero value is a fresh form.
type scheduleFormState struct {
	Refused            bool
	Preset, Cron, Name string
}

// postedScheduleForm is r's "Add a schedule" post as the form redraws it,
// when r is one (renderOfficerDetail answers that post only to refuse it);
// otherwise the fresh form.
func postedScheduleForm(r *http.Request) scheduleFormState {
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/schedules") {
		return scheduleFormState{}
	}
	return scheduleFormState{Refused: true, Preset: r.FormValue("schedule_preset"),
		Cron: strings.TrimSpace(r.FormValue("cron")), Name: strings.TrimSpace(r.FormValue("name"))}
}

// defaultScheduleName is the name a schedule added with none takes: "pass",
// else the first of "pass-2", "pass-3", … that no schedule in list has. Never
// an existing name: PutSchedule upserts on the name (and switches the
// schedule on), so a default that collided would silently replace a
// schedule — the wizard's "pass", or one switched off.
func defaultScheduleName(list []builtin.Schedule) string {
	taken := make(map[string]bool, len(list))
	for _, x := range list {
		taken[x.Name] = true
	}
	if !taken["pass"] {
		return "pass"
	}
	for n := 2; ; n++ {
		if c := "pass-" + strconv.Itoa(n); !taken[c] {
			return c
		}
	}
}

// scheduleAddFormHTML is the "Add a schedule" form, drawn with st.
func scheduleAddFormHTML(sc officerScope, officer string, st scheduleFormState) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<form method="POST" action="` + esc(officersPagePath+"/"+url.PathEscape(officer)+"/schedules") + `" class="flex flex-col gap-2" id="officer-schedule-add">` + sc.ownerField() + `
<label for="schedule-preset" class="text-sm font-medium text-fg">Add a schedule</label><select id="schedule-preset" name="schedule_preset" class="` + adminInput + `">`)
	sel := func(key string) string {
		if st.Preset == key {
			return " selected"
		}
		return ""
	}
	for _, p := range schedulePresets {
		b.WriteString(`<option value="` + p.Key + `"` + sel(p.Key) + `>` + esc(presetLabel(p.Cron)) + `</option>`)
	}
	// 🔴 THE CRON FIELDS ARE ADVANCED (UI audit B6): a custom schedule's five
	// fields and the schedule's name fold under one disclosure; the presets
	// above them are the top layer. It is drawn OPEN when Custom… is the
	// posted choice or a save was refused (its fields are what to fix), and
	// scheduleFormScript opens it when Custom… is picked — the five fields are
	// Custom's only input, so a closed disclosure would hide the one thing to
	// fill in.
	open := ""
	if st.Refused || st.Preset == "custom" {
		open = " open"
	}
	b.WriteString(`<option value="custom"` + sel("custom") + `>Custom…</option></select>
<details class="flex flex-col gap-2" id="schedule-advanced"` + open + `><summary class="min-h-[44px] cursor-pointer py-2 text-sm font-medium text-fg">Advanced</summary>
<div class="flex flex-col gap-2"><label for="schedule-cron" class="text-xs text-fg2">For Custom…: five fields, in UTC</label><input id="schedule-cron" name="cron" class="` + adminInput + `" placeholder="30 8 * * 1-5" value="` + esc(st.Cron) + `">
<label for="schedule-name" class="text-xs text-fg2">Name (one schedule per name)</label><input id="schedule-name" name="name" class="` + adminInput + `" placeholder="pass" value="` + esc(st.Name) + `"></div></details>
<button type="submit" class="` + adminQuiet + `">Save schedule</button></form>` + scheduleFormScript)
	return b.String()
}

// scheduleFormScript opens the form's Advanced when Custom… is picked and
// moves focus to its five fields — Custom's only input.
const scheduleFormScript = `<script>
(function () {
  var f = document.getElementById('officer-schedule-add');
  if (!f || f.musterScheduleAdd) return;
  f.musterScheduleAdd = true;
  var sel = f.elements['schedule_preset'];
  var adv = document.getElementById('schedule-advanced');
  if (!sel || !adv) return;
  sel.addEventListener('change', function () {
    if (sel.value !== 'custom') return;
    adv.open = true;
    var c = document.getElementById('schedule-cron');
    if (c) c.focus();
  });
})();
</script>`
