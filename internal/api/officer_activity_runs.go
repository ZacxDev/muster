package api

import (
	"context"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/itemorigin"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE ACTIVITY FEED BY RUN (operator: "it's not organized … I'd like to see
// why it's running each of these so that they're traceable … back to the
// check or the job"). The feed's entries are drawn under the RUN that made
// them, and each run says what woke it in plain words:
//
//   - A RUN IS ONE OF ITS ITEMS: one schedule fire queues one item, a Run now
//     one, a chat turn one, a plugin's message one. Its entries are the item's
//     own (finished, or being worked on) and every post it sent for that item
//     (plugins.Draft.OfficerItemID). Its chief's acts, its instructions'
//     changes and a post sent for no item are runs of their own.
//   - ITS TRIGGER is read from what the item RECORDS about what created it
//     (builtin.ItemTrigger: kind, subject, origin, schedule_name) by THE one
//     rule How it runs counts with (itemWakeSource) — nothing is inferred
//     from configuration, and no new stamp was needed: a schedule's fire
//     already writes schedule_name (0194), a Run now its subject, a chat its
//     kind, a plugin its kind.
//   - ORDER: newest run first, by its newest entry; inside a run, newest first.
//     The page cut (cutFeedPage) is by entry, so a long run may continue on
//     the next page under the same heading.
//   - TRACEABLE: a schedule's trigger links to How it runs (its schedules),
//     a chat's to the Chat tab; the session that ran it is one more link.
//   - OPENED AS A CHAT: for whoever may chat with the officer, every run of
//     one of its items (a chat's aside) has "Open as a chat" — the Chat tab
//     on that run, its conversation and a follow-up (officer_run_chat.go);
//     the Overview's Last run opens it too (else lands on its run here:
//     runAnchor).
// ---------------------------------------------------------------------------

// The trigger words of what is not one of its items.
const (
	triggerChief        = "Your chief acted on it"
	triggerInstructions = "Its instructions were changed"
	triggerPostedAlone  = "It posted this outside its queued work"
)

// runAnchor is item id's run's anchor on the Activity tab ("run-740"): what
// the Overview's Last run links to (lastRunHref).
func runAnchor(id int64) string { return "run-" + strconv.FormatInt(id, 10) }

// itemTriggerWords is THE words of what woke an officer for one of its items,
// from what the item records (t), by itemWakeSource's classes. Plain words
// only: no kind, no subject, no id.
func itemTriggerWords(t builtin.ItemTrigger) string {
	switch itemTriggerSource(t) {
	case triggerChat:
		return "Answered a message in its chat"
	case wakeSchedule:
		return scheduleTriggerWords(t.Schedule)
	case wakeRunNow:
		return "You pressed Run now"
	case wakeChiefRun:
		return "Your chief asked it to run"
	case wakeRefused:
		return "A post it drafted was turned down"
	case wakeReplies:
		return "Someone replied to one of its posts"
	case wakeEngagement:
		return "People engaged with its posts"
	case wakePlugin:
		return "An app connected to it sent it something to handle"
	case wakeSession:
		return "One of your sessions stopped"
	case wakeYouQueued:
		if t.Requested {
			return "One of your sessions sent it this work"
		}
		return "You sent it this work"
	}
	switch t.Kind {
	case officers.TaskDoneKind:
		return "A task it handed off finished"
	case officers.HandoffNotStartedKind:
		return "A task it handed off did not start"
	}
	return "Other work sent to it"
}

// triggerChat is a chat turn's trigger class: a chat item is not one
// itemWakeSource classes (How it runs says the chat wakes it in words of its
// own), so the feed tells it apart.
const triggerChat = "chat"

// itemTriggerSource is the class of what created t: itemWakeSource's, which
// reads WHO created it (its schedule, its origin) before its kind — a kind is
// the creator's to choose (officer_item_enqueue takes any), so an item the
// owner queued (origin owner, from a session, the command line or the admin
// API) is never classed by a reserved kind it borrowed. A chat item is
// triggerChat only when nothing of the owner's queued it.
func itemTriggerSource(t builtin.ItemTrigger) string {
	if t.Kind == officers.ItemKindChat && t.Schedule == "" && t.Origin != officers.OriginOwner && !t.Requested {
		return triggerChat
	}
	if t.Requested && t.Schedule == "" {
		// Only officer_item_enqueue, from one of the owner's own sessions,
		// records a requester: whatever kind it chose (manual.run run-now
		// included — the Run now button records none), the session sent it.
		return wakeYouQueued
	}
	runSubject := ""
	if t.Kind == runNowKind {
		runSubject = t.SubjectKey
	}
	return itemWakeSource(t.Kind, t.Origin, runSubject, t.Schedule != "")
}

// scheduleTriggerWords is a schedule's fire as a trigger, from its name: the
// wizard's "pass" is its regular schedule, a posting schedule names its venue
// (scheduleVenue), any other name is read as words ("weekly-digest": "From its
// weekly digest schedule").
func scheduleTriggerWords(name string) string {
	if name == "pass" {
		return "From its regular schedule"
	}
	if v := scheduleVenue(builtin.Schedule{Name: name}); v != "" {
		return "From its schedule to post to " + venueWords(v)
	}
	words := strings.Join(strings.FieldsFunc(name, func(c rune) bool { return c == '-' || c == '_' || c == '.' || c == ':' }), " ")
	if words == "" {
		return "From its schedule"
	}
	return "From its " + words + " schedule"
}

// feedRun is one run of a page of the feed: its key (runKeyOf), its entries
// newest first, and when its newest entry was.
type feedRun struct {
	key     string
	item    int64
	entries []timelineEntry
	at      time.Time
}

// runKeyOf is the run entry e is drawn under: its item's ("item:740"), else
// its own (a chief's act, an instructions change, a post for no item).
func runKeyOf(e timelineEntry, i int) string {
	if e.item > 0 {
		return "item:" + strconv.FormatInt(e.item, 10)
	}
	return "own:" + strconv.Itoa(i)
}

// groupFeedRuns is THE grouping rule: entries (newest first, as cutFeedPage
// leaves them) under their runs, newest run first (by its newest entry), each
// run's entries newest first.
func groupFeedRuns(entries []timelineEntry) []feedRun {
	var runs []feedRun
	at := map[string]int{}
	for i, e := range entries {
		k := runKeyOf(e, i)
		j, ok := at[k]
		if !ok {
			j = len(runs)
			at[k] = j
			runs = append(runs, feedRun{key: k, item: e.item, at: e.at})
		}
		runs[j].entries = append(runs[j].entries, e)
		if e.at.After(runs[j].at) {
			runs[j].at = e.at
		}
	}
	return runs
}

// feedRunsHTML is a page of the feed drawn by run: each run's heading (what
// woke it, when, its links: feedRunHeadHTML) above its entries' cards.
// triggers are the page's items' records (a run whose item is not in it —
// unreadable — falls back to what its entries carry).
func (s *Server) feedRunsHTML(ctx context.Context, sc officerScope, officer string, entries []timelineEntry, now time.Time, chat bool) string {
	runs := groupFeedRuns(entries)
	var ids []int64
	for _, r := range runs {
		if r.item > 0 {
			ids = append(ids, r.item)
		}
	}
	triggers := map[int64]builtin.ItemTrigger{}
	if len(ids) > 0 && s.officerStore != nil {
		got, err := s.officerStore.ItemTriggers(ctx, sc.Owner, officer, ids)
		if err != nil {
			s.logger.Printf("officers: read what woke %s for its activity: %v", officer, err)
		} else {
			triggers = got
		}
	}
	sessions := map[string]string{}
	sessionOf := func(holder string) string {
		link, seen := sessions[holder]
		if !seen {
			link = s.officerOriginHref(ctx, sc, officer, itemorigin.Origin{}, holder)
			sessions[holder] = link
		}
		return link
	}
	return feedRunsBody(sc, officer, runs, triggers, sessionOf, now, chat)
}

// feedRunsBody draws runs: each run's heading from its item's record in
// triggers (else what its first entry carries), and — for a run some copy
// held, never a chat's — Show session, sessionOf(holder) ("" for none); with
// chat (the viewer may chat with the officer), every item's run but a chat's
// opens as a chat (runChatHref).
func feedRunsBody(sc officerScope, officer string, runs []feedRun, triggers map[int64]builtin.ItemTrigger, sessionOf func(string) string, now time.Time, chat bool) string {
	var b strings.Builder
	for _, r := range runs {
		h := runHead{at: r.at}
		switch {
		case r.item > 0:
			t, ok := triggers[r.item]
			if !ok {
				t = r.entries[0].trigger
			}
			h.words, h.source = itemTriggerWords(t), itemTriggerSource(t)
			if !t.CreatedAt.IsZero() {
				h.at = t.CreatedAt
			}
			h.anchor = runAnchor(r.item)
			switch h.source {
			case wakeSchedule:
				h.href = officerHref(sc, officer, "") + joinQuery(sc, officerTabParam+"="+officerTabOverview) + "#officer-schedules"
			case triggerChat:
				h.href = officerHref(sc, officer, "") + joinQuery(sc, officerTabParam+"="+officerTabChat)
			}
			// A chat turn runs in a lane of its own, not the copy's session.
			if t.Holder != "" && h.source != triggerChat {
				h.session = sessionOf(t.Holder)
			}
			if chat && h.source != triggerChat {
				h.chat = runChatHref(sc, officer, r.item)
			}
		default:
			h.words, h.source = r.entries[0].ownTrigger, r.entries[0].kind
		}
		b.WriteString(feedRunHTML(h, r.entries, now))
	}
	return b.String()
}

// runHead is a run's heading: its trigger's words and class (source: one of
// itemTriggerSource's, or an own entry's kind), when (the item's
// queueing, else its newest entry), its anchor ("" for none), the link of
// its trigger ("" for none) and of the session that ran it ("" for none).
type runHead struct {
	// chat is the link that opens it as a chat ("" for none: runChatHref).
	words, source, anchor, href, session, chat string
	at                                         time.Time
}

// feedRunHTML is one run: an <li> holding its heading and its entries' cards.
func feedRunHTML(h runHead, entries []timelineEntry, now time.Time) string {
	esc := html.EscapeString
	var b strings.Builder
	id := ""
	if h.anchor != "" {
		id = ` id="` + esc(h.anchor) + `"`
	}
	b.WriteString(`<li class="` + ui.OfficerFeedRunClass + `"` + id + ` data-run="` + esc(h.source) + `">`)
	b.WriteString(`<p class="` + ui.OfficerFeedRunHeadClass + `" data-run-head>`)
	if h.href != "" {
		b.WriteString(`<a href="` + esc(h.href) + `" class="` + ui.OfficerFeedTriggerLinkClass + `" data-run-trigger>` + esc(h.words) + `</a>`)
	} else {
		b.WriteString(`<span class="` + ui.OfficerFeedTriggerClass + `" data-run-trigger>` + esc(h.words) + `</span>`)
	}
	b.WriteString(`<span class="text-xs text-fg2" data-run-when>` + ui.RelativeWhenHTML("", h.at, now) + `</span>`)
	if h.chat != "" {
		b.WriteString(`<a href="` + esc(h.chat) + `" class="` + ui.OfficerFeedRunLinkClass + `" data-run-chat>Open as a chat</a>`)
	}
	if h.session != "" {
		b.WriteString(`<a href="` + esc(h.session) + `" class="` + ui.OfficerFeedRunLinkClass + `" data-run-session>Show session</a>`)
	}
	b.WriteString(`</p><ol class="` + ui.OfficerCardGridClass + `" data-run-entries>`)
	for _, e := range entries {
		b.WriteString(e.html)
	}
	b.WriteString(`</ol></li>`)
	return b.String()
}
