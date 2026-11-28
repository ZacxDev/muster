package api

import (
	"context"
	"html"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/cronspec"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// THE OFFICER PAGE'S "HOW IT RUNS" (operator: "see its schedule and what
// triggers it. Does it trigger on a cron? Does it get triggered by some
// event?"). It EXPLAINS; it adds no trigger:
//
//   - each schedule in plain words (cronspec.Describe: "Weekdays at 09:00
//     UTC"), its next and last fire, its raw cron behind an ⓘ — with the
//     add and delete it always had;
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

// itemWakeSource is THE rule for where one of an officer's items came from:
// a schedule (its recorded officer_items.schedule_name: never inferred), a Run now — the person's
// (run-now) or the chief's (chiefRunNowSubject) — work the owner queued
// (origin owner: the command line, officer_item_enqueue), a plugin's message
// (plugin.*), a refused draft's follow-up, a stopped session (the session
// minder), else "other work". Recent activity and How it runs both classify
// by it.
func itemWakeSource(kind, origin, runSubject string, scheduled bool) string {
	switch {
	case scheduled:
		return wakeSchedule
	case kind == runNowKind && runSubject == chiefRunNowSubject:
		return wakeChiefRun
	case kind == runNowKind && runSubject == runNowSubject && origin == officers.OriginOwner:
		return wakeRunNow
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
	case origin == officers.OriginOwner:
		return wakeYouQueued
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

// howItRunsHTML is the section for officer v: its schedules (with add and
// delete when writable) and what else wakes it. chat says the page draws a
// chat with it (which wakes it too).
func (s *Server) howItRunsHTML(ctx context.Context, sc officerScope, v declaredOfficerView, writable, chat bool) string {
	esc := html.EscapeString
	now := s.officerNow()
	list, err := s.officerStore.ListSchedules(ctx, sc.Owner, v.ID)
	var b strings.Builder
	b.WriteString(`<section class="` + adminCard + `" id="officer-schedules"><h2 class="text-base font-semibold text-fg">How it runs</h2>`)
	b.WriteString(`<h3 class="text-sm font-semibold text-fg">Its schedules</h3>`)
	switch {
	case err != nil:
		b.WriteString(`<p class="text-sm text-fg2">Its schedules could not be read just now.</p>`)
	case len(list) == 0:
		b.WriteString(`<p class="text-sm text-fg2" id="officer-schedules-none">None: it works only when you give it work (Run now) or something sends it some.</p>`)
	default:
		b.WriteString(`<ul class="flex flex-col divide-y divide-line">`)
		for _, sch := range list {
			b.WriteString(scheduleRowHTML(sc, v.ID, sch, writable))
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
		b.WriteString(scheduleAddFormHTML(sc, v.ID))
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
	b.WriteString(`</div></section>`)
	return b.String()
}

// scheduleRowHTML is one schedule's row: what it does in words, when it next
// and last fired, its cron behind an ⓘ, and Delete when writable.
func scheduleRowHTML(sc officerScope, officer string, sch builtin.Schedule, writable bool) string {
	esc := html.EscapeString
	words := cronspec.Describe(sch.Cron)
	when := []string{}
	if !sch.Enabled {
		when = append(when, "Switched off")
	} else if sch.NextFireAt != nil {
		when = append(when, "Next "+fmtTime(*sch.NextFireAt))
	}
	if sch.LastFiredAt != nil {
		when = append(when, "last ran "+fmtTime(*sch.LastFiredAt))
	} else {
		when = append(when, "has not run yet")
	}
	var b strings.Builder
	b.WriteString(`<li class="flex flex-wrap items-center gap-2 py-2" data-schedule="` + esc(sch.Name) + `"><span class="flex min-w-0 flex-1 flex-col">` +
		`<span class="text-sm text-fg" data-schedule-words>` + esc(words) + `</span>` +
		`<span class="text-xs text-fg2" data-schedule-when>` + esc(strings.Join(when, " · ")) + `</span></span>` +
		ui.InfoSheetHTML(ui.InfoSheet{ID: "schedule-" + sch.Name + "-info", Label: "Details of this schedule", Heading: "Details",
			Lead: "What muster records for it:", Code: "schedule " + sch.Name + " · cron " + sch.Cron + " (UTC) · item " + sch.Kind + " · " + sch.SubjectKey}))
	if writable {
		b.WriteString(`<form method="POST" action="` + esc(officersPagePath+"/"+url.PathEscape(officer)+"/schedules/"+url.PathEscape(sch.Name)+"/delete") + `">` + sc.ownerField() +
			`<button type="submit" class="` + adminQuiet + `">Delete</button></form>`)
	}
	b.WriteString(`</li>`)
	return b.String()
}

// scheduleAddFormHTML is the "Add a schedule" form.
func scheduleAddFormHTML(sc officerScope, officer string) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<form method="POST" action="` + esc(officersPagePath+"/"+url.PathEscape(officer)+"/schedules") + `" class="flex flex-col gap-2" id="officer-schedule-add">` + sc.ownerField() + `
<label for="schedule-preset" class="text-sm font-medium text-fg">Add a schedule</label><select id="schedule-preset" name="schedule_preset" class="` + adminInput + `">`)
	for _, p := range schedulePresets {
		b.WriteString(`<option value="` + p.Key + `">` + esc(presetLabel(p.Cron)) + `</option>`)
	}
	b.WriteString(`<option value="custom">Custom…</option></select>
<label for="schedule-cron" class="text-xs text-fg2">Custom: five fields, in UTC</label><input id="schedule-cron" name="cron" class="` + adminInput + `" placeholder="30 8 * * 1-5">
<label for="schedule-name" class="text-xs text-fg2">Name (one schedule per name)</label><input id="schedule-name" name="name" class="` + adminInput + `" placeholder="pass">
<button type="submit" class="` + adminQuiet + `">Save schedule</button></form>`)
	return b.String()
}
