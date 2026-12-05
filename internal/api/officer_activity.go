package api

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/itemorigin"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/textscreen"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// THE OFFICER PAGE'S "RECENT ACTIVITY" (operator: "some easy way to see all
// of its recent activity and recent actions"), replacing "What it did": ONE
// feed, newest first, of
//
//   - its work: each item it finished, and each it is working on now (an
//     item a schedule queued says "From schedule <name>":
//     officer_items.schedule_name, 0194);
//   - what it sent: each post, reply, message, follow or like its plugin sent;
//   - what its chief did to it (its audit rows);
//   - each change of its instructions (officer_types.charter_edits, 0194).
//
// A PAGE AT A TIME (feedPageSize): each source is read newest first strictly
// before the cursor, at most a page and one, and the merge keeps a page — and
// every further entry at the SAME instant as its last, so no entry is split
// across two pages by a tie. "Show more" asks for the entries before the last
// one shown: a plain link to the page (?activity_before=), which htmx turns
// into an in-place append (hx-select of the next page's rows).
//
// FILTERS are chips (?activity_kind=): one kind, or all. Each kind reads only
// its own sources; Schedule is the work its schedules queued.
//
// The "new since last look" mark (officer_seen, MarkSeen) is kept, on what
// it always marked — finished work, what it sent, its chief's acts: what the
// Officers list's "N new" counts. A pick-up and an instructions change are
// context, never marked. The page records the look
// only when it is drawn for itself, never for a Show more.
// ---------------------------------------------------------------------------

// feedPageSize is how many entries one page of the feed draws.
const feedPageSize = 20

// The feed's kinds, as ?activity_kind= names them.
const (
	feedWork     = "work"
	feedSent     = "sent"
	feedSchedule = "schedule"
	feedChief    = "chief"
	feedCharter  = "instructions"
)

// feedKinds are the chips, in order, with their words.
var feedKinds = []struct{ key, label string }{
	{feedWork, "Work"},
	{feedSent, "Sent"},
	{feedSchedule, "Schedule"},
	{feedChief, "Chief"},
	{feedCharter, "Instructions"},
}

// feedQuery is which page of the feed is asked for.
type feedQuery struct {
	// kind is one of feedKinds' keys, "" for all.
	kind string
	// before is the cursor: entries strictly before it (zero: the newest).
	before time.Time
}

// feedQueryOf is r's feed query: an unknown kind is all, an unreadable
// cursor the first page.
func feedQueryOf(r *http.Request) feedQuery {
	q := r.URL.Query()
	var f feedQuery
	for _, k := range feedKinds {
		if q.Get("activity_kind") == k.key {
			f.kind = k.key
		}
	}
	if t, err := time.Parse(time.RFC3339Nano, q.Get("activity_before")); err == nil {
		f.before = t
	}
	return f
}

// wants reports whether f's page includes kind.
func (f feedQuery) wants(kind string) bool { return f.kind == "" || f.kind == kind }

// href is the page for f, at the feed.
func (f feedQuery) href(sc officerScope, id string) string {
	v := url.Values{}
	if sc.Team {
		v.Set("owner", strconv.FormatInt(sc.Owner, 10))
	}
	if f.kind != "" {
		v.Set("activity_kind", f.kind)
	}
	if !f.before.IsZero() {
		v.Set("activity_before", f.before.UTC().Format(time.RFC3339Nano))
	}
	h := officersPagePath + "/" + url.PathEscape(id)
	if e := v.Encode(); e != "" {
		h += "?" + e
	}
	return h + "#" + officerTimelineID
}

// feedNoCursor is the first page's "before": later than any row.
var feedNoCursor = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// officerTimelineID is the feed's section id (it was "What it did"'s).
const officerTimelineID = "officer-timeline"

// timelineEntry is one line of the feed.
type timelineEntry struct {
	at   time.Time
	html string
}

// sentByOfficerReader is the plugins store's paged read of an officer's sent
// drafts (plugins.PGStore.SentByOfficer), asserted: a store without it
// (a test's fake) gives the feed its first page from DraftCards.
type sentByOfficerReader interface {
	SentByOfficer(ctx context.Context, owner int64, officer string, before time.Time, limit int) ([]plugins.Draft, error)
}

// chiefAuditPager is the users store's paged read of the chief's acts
// (users.PGStore.ChiefOfficerAuditBefore), asserted as chiefAuditReader is.
type chiefAuditPager interface {
	ChiefOfficerAuditBefore(ctx context.Context, owner int64, object string, before time.Time, limit int) ([]users.AuditEntry, error)
}

// feedPage is one page of the feed: its entries, and the cursor of the next
// (zero: there is none).
type feedPage struct {
	entries []timelineEntry
	next    time.Time
}

// officerFeed is page q of owner's officer v's feed; seen is when the viewer
// last looked (nil: never), for the "new" mark.
func (s *Server) officerFeed(ctx context.Context, sc officerScope, v declaredOfficerView, q feedQuery, seen *time.Time) (feedPage, error) {
	before := q.before
	if before.IsZero() {
		// The first page has no upper bound: not "now", whose clock a row's
		// time need not share (a charter edit is stamped by the database).
		before = feedNoCursor
	}
	n := feedPageSize + 1
	isNew := func(t time.Time) bool { return seen == nil || t.After(*seen) }
	sessions := map[string]string{}
	showSession := func(o itemorigin.Origin, name string) string {
		key := fmt.Sprintf("%d/%d/%d/%s", o.AgentID, o.SessionID, o.MessageID, name)
		if h, ok := sessions[key]; ok {
			return h
		}
		h := s.officerOriginHref(ctx, sc, v.ID, o, name)
		sessions[key] = h
		return h
	}
	var entries []timelineEntry
	// What it sent, first: an item a sent draft finished is drawn as the
	// draft, not twice.
	sentItems := map[int64]bool{}
	if q.wants(feedSent) {
		drafts, err := s.officerSentDrafts(ctx, sc, v.ID, before, n)
		if err != nil {
			return feedPage{}, err
		}
		for _, d := range drafts {
			if d.OfficerItemID != nil {
				sentItems[*d.OfficerItemID] = true
			}
			at := sentAt(d)
			entries = append(entries, timelineEntry{at, sentEntryHTML(d, isNew(at), showSessionHTML(showSession(d.Origin, d.AgentName), d.Origin.SessionID > 0))})
		}
	}
	// Its work: every item for All and Work; for Schedule, only the items a
	// schedule queued (schedule_name), each drawn as its own entry with the
	// schedule's name — a fire is not an entry of its own.
	if q.wants(feedWork) || q.kind == feedSchedule {
		items, err := s.officerStore.ActivityItems(ctx, sc.Owner, v.ID, []string{builtin.EventFinished, builtin.EventWorking},
			q.kind == feedSchedule, before, n)
		if err != nil {
			return feedPage{}, err
		}
		for _, it := range items {
			switch it.Event {
			case builtin.EventFinished:
				if sentItems[it.ID] {
					continue
				}
				entries = append(entries, timelineEntry{it.At, itemEntryHTML(it, isNew(it.At))})
			case builtin.EventWorking:
				link := ""
				if it.ClaimedBy != "" {
					link = showSessionHTML(showSession(itemorigin.Origin{}, it.ClaimedBy), false)
				}
				entries = append(entries, timelineEntry{it.At, workingEntryHTML(it, link)})
			}
		}
	}
	if q.wants(feedChief) {
		entries = append(entries, s.chiefActionEntriesBefore(ctx, sc, v.ID, before, n, isNew)...)
	}
	if q.wants(feedCharter) {
		edits, err := s.officerStore.CharterEditsOf(ctx, sc.Owner, v.ID, before, n)
		if err != nil {
			return feedPage{}, err
		}
		for _, e := range edits {
			entries = append(entries, timelineEntry{e.At, charterEditEntryHTML(e)})
		}
	}
	return cutFeedPage(entries, feedPageSize), nil
}

// cutFeedPage is THE page rule: entries newest first, the first size of them
// and every further one at the same instant as the last kept (so a tie is
// never split across pages), and the next page's cursor — that last instant
// — when any entry was left out.
func cutFeedPage(entries []timelineEntry, size int) feedPage {
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].at.After(entries[j].at) })
	if len(entries) <= size {
		return feedPage{entries: entries}
	}
	keep := size
	last := entries[size-1].at
	for keep < len(entries) && entries[keep].at.Equal(last) {
		keep++
	}
	p := feedPage{entries: entries[:keep]}
	if keep < len(entries) {
		p.next = last
	}
	return p
}

// sentAt is when draft d was sent: its result, else its filing.
func sentAt(d plugins.Draft) time.Time {
	if d.FinishedAt != nil {
		return *d.FinishedAt
	}
	return d.CreatedAt
}

// officerSentDrafts is owner's officer id's sent drafts before before, newest
// first, at most limit: the store's paged read, or — a store without one —
// its newest cards filtered to them (the first page only).
func (s *Server) officerSentDrafts(ctx context.Context, sc officerScope, id string, before time.Time, limit int) ([]plugins.Draft, error) {
	if s.ext.Plugins == nil {
		return nil, nil
	}
	if rd, ok := s.ext.Plugins.(sentByOfficerReader); ok {
		return rd.SentByOfficer(ctx, sc.Owner, id, before, limit)
	}
	cards, err := s.ext.Plugins.DraftCards(ctx, 100)
	if err != nil {
		return nil, err
	}
	var out []plugins.Draft
	for _, c := range cards {
		d := c.Draft
		if (d.Status == plugins.DraftSent || d.Status == plugins.DraftShadow) && d.Officer != nil && *d.Officer == id && d.OwnerID == sc.Owner && sentAt(d).Before(before) {
			out = append(out, d)
		}
	}
	return out, nil
}

// chiefActionEntriesBefore is the chief's acts on officer id before before
// (at most limit) as feed entries; none for a team's officer.
func (s *Server) chiefActionEntriesBefore(ctx context.Context, sc officerScope, id string, before time.Time, limit int, isNew func(time.Time) bool) []timelineEntry {
	if sc.Team {
		return nil
	}
	var rows []users.AuditEntry
	var err error
	switch rd := s.ext.Users.(type) {
	case chiefAuditPager:
		rows, err = rd.ChiefOfficerAuditBefore(ctx, sc.Owner, chiefActionObject(id), before, limit)
	case chiefAuditReader:
		var all []users.AuditEntry
		all, err = rd.ChiefOfficerAudit(ctx, sc.Owner, chiefActionObject(id), chiefActionsShown)
		for _, e := range all {
			if e.At.Before(before) {
				rows = append(rows, e)
			}
		}
	default:
		return nil
	}
	if err != nil {
		s.logger.Printf("officers: read the chief's acts on %s for its feed: %v", id, err)
		return nil
	}
	out := make([]timelineEntry, 0, len(rows))
	for _, e := range rows {
		out = append(out, timelineEntry{e.At, chiefActionEntryHTML(e, isNew(e.At))})
	}
	return out
}

// timelineHTML is the Recent activity section: its filter chips, page q of
// the feed (officerFeed) and its Show more. Today's spend heads it.
func (s *Server) timelineHTML(ctx context.Context, sc officerScope, v declaredOfficerView, seen *time.Time, q feedQuery) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<section class="` + adminCard + `" id="` + officerTimelineID + `" data-feed-kind="` + esc(q.kind) + `"><h2 class="text-base font-semibold text-fg">Recent activity</h2>`)
	if v.Backend != officers.BackendBuiltin {
		b.WriteString(`<p class="text-sm text-fg2">What it did is in its HQ.</p></section>`)
		return b.String()
	}
	if spent, ok := s.officerSpentToday(ctx, sc.Owner, v.ID, s.officerNow()); ok {
		b.WriteString(`<p class="text-sm text-fg2" data-timeline-spend>Today it has spent ` + esc(fmt.Sprintf("$%.2f", spent)) + `.</p>`)
	}
	b.WriteString(feedChipsHTML(sc, v.ID, q.kind))
	page, err := s.officerFeed(ctx, sc, v, q, seen)
	if err != nil {
		s.logger.Printf("officers: read %s's activity: %v", v.ID, err)
		b.WriteString(`<p class="text-sm text-fg2">It could not be read just now.</p></section>`)
		return b.String()
	}
	if len(page.entries) == 0 {
		words := "Nothing yet."
		if !q.before.IsZero() {
			words = "Nothing older."
		} else if q.kind != "" {
			words = "Nothing of this kind yet."
		}
		b.WriteString(`<p class="text-sm text-fg2" id="officer-timeline-empty">` + esc(words) + `</p></section>`)
		return b.String()
	}
	b.WriteString(`<ol class="` + ui.OfficerCardGridClass + `" data-timeline>`)
	for _, e := range page.entries {
		b.WriteString(e.html)
	}
	if !page.next.IsZero() {
		more := feedQuery{kind: q.kind, before: page.next}.href(sc, v.ID)
		b.WriteString(`<li class="` + ui.OfficerFeedMoreClass + `" data-feed-more><a href="` + esc(more) + `" hx-get="` + esc(more) +
			`" hx-select="[data-timeline] > li" hx-target="closest li" hx-swap="outerHTML" class="` + adminQuiet + ` inline-flex min-h-[44px] items-center" data-feed-more-link>Show more</a></li>`)
	}
	b.WriteString(`</ol></section>`)
	return b.String()
}

// feedChipsHTML is the feed's filter chips: All, then each kind; the one
// shown is marked current.
func feedChipsHTML(sc officerScope, id, current string) string {
	esc := html.EscapeString
	chip := func(key, label string) string {
		cls, cur := ui.AsksChipClass+" "+ui.AsksChipIdleClass, ""
		if key == current {
			cls, cur = ui.AsksChipClass+" "+ui.AsksChipActiveClass, ` aria-current="true"`
		}
		return `<a href="` + esc(feedQuery{kind: key}.href(sc, id)) + `" class="` + cls + `"` + cur + ` data-feed-chip="` + esc(key) + `">` + esc(label) + `</a>`
	}
	var b strings.Builder
	b.WriteString(`<nav class="` + ui.AsksChipsClass + `" aria-label="Show only"><div class="` + ui.AsksChipsRowClass + `">`)
	b.WriteString(chip("", "All"))
	for _, k := range feedKinds {
		b.WriteString(chip(k.key, k.label))
	}
	b.WriteString(`</div></nav>`)
	return b.String()
}

// newMark is a feed entry's "new" mark.
const newMark = `<span class="rounded-full bg-accent px-1.5 text-[11px] font-semibold text-on-accent" data-timeline-new>new</span>`

// activityCard is one feed entry as the Activity tab draws it: a CARD (its kind,
// when, a one-line title and its first lines) that opens its DETAIL (the
// whole text or summary, its links — See the post, Show session — and its
// ids behind an ⓘ) as a sheet (ui.OfficerCardSheetHTML).
type activityCard struct {
	// id is the entry's id in the page ("draft-12"); attrs the <li>'s data
	// attributes.
	id, attrs string
	// kind is its badge's words; title its line; at when; fresh its "new".
	kind, title string
	at          time.Time
	fresh       bool
	// summary is the card's first lines (plain text, "" for none); detail
	// the sheet's body (HTML, escaped by the caller); foot its links (HTML),
	// drawn beside the ⓘ (sheet).
	summary, detail, foot string
	sheet                 ui.InfoSheet
}

// activityCardHTML is c as a card <li> and its detail sheet.
func activityCardHTML(c activityCard) string {
	esc := html.EscapeString
	sheetID := "timeline-" + c.id + "-detail"
	n := ""
	if c.fresh {
		n = newMark
	}
	var b strings.Builder
	b.WriteString(`<li class="min-w-0" ` + c.attrs + `>`)
	b.WriteString(`<button type="button" popovertarget="` + sheetID + `" aria-haspopup="dialog" class="` + ui.OfficerCardClass + `" data-timeline-card>` +
		`<span class="flex flex-wrap items-center gap-2"><span class="` + ui.OfficerKindBadgeClass + `" data-timeline-kind-label>` + esc(c.kind) + `</span>` +
		`<time class="min-w-0 flex-1 text-xs text-fg2" datetime="` + c.at.UTC().Format(time.RFC3339) + `">` + esc(fmtTime(c.at)) + `</time>` + n + `</span>` +
		`<span class="break-words text-sm font-semibold text-fg" data-timeline-title>` + esc(c.title) + `</span>`)
	if c.summary != "" {
		b.WriteString(`<span class="` + ui.OfficerCardTextClass + `" data-timeline-line>` + esc(c.summary) + `</span>`)
	}
	b.WriteString(`</button>`)
	body := `<p class="text-xs text-fg2"><time datetime="` + c.at.UTC().Format(time.RFC3339) + `">` + esc(fmtTime(c.at)) + `</time></p>` + c.detail +
		`<div class="flex flex-wrap items-center justify-end gap-2">` + c.foot + ui.InfoSheetHTML(c.sheet) + `</div>`
	b.WriteString(ui.OfficerCardSheetHTML(sheetID, c.title, body) + `</li>`)
	return b.String()
}

// sentEntryHTML is a sent draft's entry: what it did and where, the text it
// sent, a link to the post where muster can build one, the session it was
// filed from (link: showSessionHTML), and its ids behind an ⓘ.
func sentEntryHTML(d plugins.Draft, fresh bool, link string) string {
	esc := html.EscapeString
	id := "draft-" + strconv.FormatInt(d.ID, 10)
	c := activityCard{id: id, attrs: `data-timeline-entry="sent" data-timeline-draft="` + strconv.FormatInt(d.ID, 10) + `"`, kind: "Sent",
		title: sentWords(d), at: sentAt(d), fresh: fresh}
	if d.Status == plugins.DraftShadow {
		// shadow mode: what it WOULD have sent, never sent (DraftShadow)
		c.attrs = `data-timeline-entry="shadow" data-timeline-draft="` + strconv.FormatInt(d.ID, 10) + `"`
		c.kind, c.title = "Would have sent", "Would have sent (shadow mode): "+sentWords(d)
	}
	if body := strings.TrimSpace(d.Body); body != "" {
		c.summary = textscreen.VisibleEscape(body)
		c.detail = `<p class="whitespace-pre-wrap break-words text-sm text-fg" data-timeline-body>` + esc(textscreen.VisibleEscape(body)) + `</p>`
	}
	if u := postURL(d.VenueText(), d.Target().Kind, d.ExternalRef); u != "" {
		link = `<a href="` + esc(u) + `" target="_blank" rel="noopener noreferrer" class="text-sm text-fg underline underline-offset-2" data-timeline-post-link>See the post</a>` + link
	}
	c.foot = link
	code := "draft " + strconv.FormatInt(d.ID, 10)
	if d.OfficerItemID != nil {
		code = "item " + strconv.FormatInt(*d.OfficerItemID, 10) + " · " + code
	}
	if d.ExternalRef != "" {
		code += " · reference " + d.ExternalRef
	}
	c.sheet = ui.InfoSheet{ID: "timeline-" + id + "-info", Label: "Details of this post", Heading: "Details", Lead: "What muster records for it:", Code: code}
	return activityCardHTML(c)
}

// itemEntryHTML is a finished item's entry: its kind and how it ended in
// words, the officer's own summary, and its ids behind an ⓘ.
func itemEntryHTML(it builtin.ActivityItem, fresh bool) string {
	esc := html.EscapeString
	id := strconv.FormatInt(it.ID, 10)
	c := activityCard{id: "item-" + id, attrs: `data-timeline-entry="item" data-timeline-item="` + id + `" data-timeline-kind="` + esc(it.Kind) + `"`, kind: feedKindWords(it),
		title: itemKindWords(it.Kind) + ": " + itemOutcomeWords(it.Status, it.Outcome), at: it.At, fresh: fresh, summary: it.Summary}
	c.detail = fromScheduleHTML(it)
	if it.Summary != "" {
		c.detail += `<p class="whitespace-pre-wrap break-words text-sm text-fg" data-timeline-summary>` + esc(it.Summary) + `</p>`
	}
	c.sheet = itemSheet("timeline-item-"+id+"-info", it)
	return activityCardHTML(c)
}

// workingEntryHTML is an item it is on now: picked up, or waiting on an
// answer or a decision; link is its instance's session.
func workingEntryHTML(it builtin.ActivityItem, link string) string {
	id := strconv.FormatInt(it.ID, 10)
	title := "Working on it: " + lowerFirstWord(itemKindWords(it.Kind))
	if it.Status == officers.StatusWaiting {
		title = "Waiting on an answer: " + lowerFirstWord(itemKindWords(it.Kind))
	}
	return activityCardHTML(activityCard{id: "working-" + id, attrs: `data-timeline-entry="working" data-timeline-item="` + id + `" data-timeline-kind="` + html.EscapeString(it.Kind) + `"`,
		kind: "Now", title: title, at: it.At, detail: fromScheduleHTML(it), foot: link, sheet: itemSheet("timeline-working-"+id+"-info", it)})
}

// feedKindWords is a finished item's badge: Schedule for an item a schedule
// queued, else Work.
func feedKindWords(it builtin.ActivityItem) string {
	if it.Schedule != "" {
		return "Schedule"
	}
	return "Work"
}

// fromScheduleHTML is an item entry's "From schedule <name>" line, "" for an
// item no schedule queued.
func fromScheduleHTML(it builtin.ActivityItem) string {
	if it.Schedule == "" {
		return ""
	}
	return `<p class="text-xs text-fg2" data-timeline-schedule="` + html.EscapeString(it.Schedule) + `">From schedule ` + html.EscapeString(it.Schedule) + `</p>`
}

// charterEditEntryHTML is a change of its instructions.
func charterEditEntryHTML(e builtin.CharterEdit) string {
	title := "Its instructions changed: now version " + strconv.Itoa(e.Version)
	if e.Version <= 1 {
		title = "Its instructions were written"
	}
	v := strconv.Itoa(e.Version)
	return activityCardHTML(activityCard{id: "charter-" + v, attrs: `data-timeline-entry="instructions" data-timeline-version="` + v + `"`, kind: "Instructions",
		title: title, at: e.At, sheet: ui.InfoSheet{ID: "timeline-charter-" + v + "-info", Label: "Details of this entry", Heading: "Details",
			Lead: "What muster records for it:", Code: "charter_version " + v}})
}

// itemSheet is an item entry's ⓘ: its ids in the store's own terms.
func itemSheet(id string, it builtin.ActivityItem) ui.InfoSheet {
	code := "item " + strconv.FormatInt(it.ID, 10) + " · " + it.Kind + " · " + it.SubjectKey
	if it.ClaimedBy != "" {
		code += " · " + it.ClaimedBy
	}
	return ui.InfoSheet{ID: id, Label: "Details of this entry", Heading: "Details", Lead: "What muster records for it:", Code: code}
}

// lowerFirstWord is s with its first letter lower-cased ("A run you asked
// for" → "a run you asked for").
func lowerFirstWord(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}
