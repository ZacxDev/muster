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
	"unicode"

	"github.com/ZacxDev/muster/internal/itemorigin"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/textscreen"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
	g "maragu.dev/gomponents"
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
// FILTERS are chips (?activity_kind=) BY OUTCOME, never by origin (an origin
// chip set made every schedule-driven officer's chips the same list): Needs
// you (an item it escalated, or one waiting on an answer), Did something (an
// item it finished with outcome done), Nothing to do (no_action) and Posted
// (what its plugin sent). All is every entry, its chief's acts and its
// instructions' changes included — they have no outcome, and no chip of their
// own. A chip that would show nothing for this officer is not drawn (the one
// a link chose always is). The origin chips' old names (work, schedule,
// chief, instructions, sent) still open the feed: sent is Posted, the rest
// All (feedOldKinds).
//
// A ROW is titled by the officer's own HEADLINE (officer_complete's, 0234),
// else by its schedule's words, else its kind's — never "A piece of work" —
// with its outcome as a chip and at most one line of what it needs, proposes
// or did. Its DETAIL leads with those sections; the summary, the whole report,
// is behind a closed "Full report".
//
// The "new since last look" mark (officer_seen, MarkSeen) is kept, on what
// it always marked — finished work, what it sent, its chief's acts: what the
// Officers list's "N new" counts. A pick-up and an instructions change are
// context, never marked. The page records the look
// only when it is drawn for itself, never for a Show more.
// ---------------------------------------------------------------------------

// feedPageSize is how many entries one page of the feed draws.
const feedPageSize = 20

// The feed's outcome filters, as ?activity_kind= names them.
const (
	feedNeedsYou = "needs_you"
	feedDid      = "did"
	feedNothing  = "nothing"
	feedPosted   = "posted"
)

// feedKinds are the chips, in order, with their words.
var feedKinds = []struct{ key, label string }{
	{feedNeedsYou, "Needs you"},
	{feedDid, "Did something"},
	{feedNothing, "Nothing to do"},
	{feedPosted, "Posted"},
}

// feedOldKinds are the origin chips' names, which links made before the
// outcome chips still carry, and the filter each now opens ("" is All).
var feedOldKinds = map[string]string{
	"work":         "",
	"schedule":     "",
	"chief":        "",
	"instructions": "",
	"sent":         feedPosted,
}

// feedItemOutcome is THE map from a chip to the store's outcome filter of
// its items (builtin.ActivityItemsWhere); Posted reads no items.
var feedItemOutcome = map[string]string{
	"":           builtin.ActivityAll,
	feedNeedsYou: builtin.ActivityNeedsYou,
	feedDid:      builtin.ActivityDid,
	feedNothing:  builtin.ActivityNothing,
}

// feedQuery is which page of the feed is asked for.
type feedQuery struct {
	// kind is one of feedKinds' keys, "" for all.
	kind string
	// before is the cursor: entries strictly before it (zero: the newest).
	before time.Time
}

// feedQueryOf is r's feed query: an old origin chip's name is the filter it
// now opens (feedOldKinds), any other unknown kind is all, an unreadable
// cursor the first page.
func feedQueryOf(r *http.Request) feedQuery {
	q := r.URL.Query()
	var f feedQuery
	kind := q.Get("activity_kind")
	if k, ok := feedOldKinds[kind]; ok {
		kind = k
	}
	for _, k := range feedKinds {
		if kind == k.key {
			f.kind = k.key
		}
	}
	if t, err := time.Parse(time.RFC3339Nano, q.Get("activity_before")); err == nil {
		f.before = t
	}
	return f
}

// wantsAll reports whether f is the whole feed (no chip).
func (f feedQuery) wantsAll() bool { return f.kind == "" }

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
	// item is the item whose run the entry is drawn under (officer_activity_runs.go):
	// its own, or the one a post was sent for; 0 for an entry that is its own
	// run. trigger is what that item records about what created it, as far as
	// the entry knows it (the run's heading reads the item's own record).
	item    int64
	trigger builtin.ItemTrigger
	// kind and ownTrigger are an own run's class and words (a chief's act, an
	// instructions change, a post for no item).
	kind, ownTrigger string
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
	now := s.officerNow()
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
	if q.wantsAll() || q.kind == feedPosted {
		drafts, err := s.officerSentDrafts(ctx, sc, v.ID, before, n)
		if err != nil {
			return feedPage{}, err
		}
		for _, d := range drafts {
			// the item's anchor (what an ask's item chip links to) is on
			// its newest sent draft's entry — the first drawn, newest first
			anchored := d.OfficerItemID != nil && !sentItems[*d.OfficerItemID]
			if d.OfficerItemID != nil {
				sentItems[*d.OfficerItemID] = true
			}
			at := sentAt(d)
			e := timelineEntry{at: at, html: sentEntryHTMLAnchored(d, isNew(at), showSessionHTML(showSession(d.Origin, d.AgentName), d.Origin.SessionID > 0), anchored, now)}
			if d.OfficerItemID != nil {
				e.item = *d.OfficerItemID
			} else {
				e.kind, e.ownTrigger = "sent", triggerPostedAlone
			}
			entries = append(entries, e)
		}
	}
	// Its work: every item for All; for an outcome chip, the items the
	// store's filter of it keeps (feedItemOutcome) — a schedule's item is drawn
	// as its own entry with the schedule's name; a fire is not an entry of its
	// own.
	if outcome, ok := feedItemOutcome[q.kind]; ok {
		items, err := s.officerStore.ActivityItemsWhere(ctx, sc.Owner, v.ID, []string{builtin.EventFinished, builtin.EventWorking},
			false, outcome, before, n)
		if err != nil {
			return feedPage{}, err
		}
		for _, it := range items {
			trig := builtin.ItemTrigger{ID: it.ID, Kind: it.Kind, SubjectKey: it.SubjectKey, Origin: it.Origin, Schedule: it.Schedule, Holder: it.ClaimedBy}
			switch it.Event {
			case builtin.EventFinished:
				if sentItems[it.ID] {
					continue
				}
				entries = append(entries, timelineEntry{at: it.At, html: itemEntryHTML(it, isNew(it.At), now), item: it.ID, trigger: trig})
			case builtin.EventWorking:
				link := ""
				if it.ClaimedBy != "" {
					link = showSessionHTML(showSession(itemorigin.Origin{}, it.ClaimedBy), false)
				}
				entries = append(entries, timelineEntry{at: it.At, html: workingEntryHTML(it, link, now), item: it.ID, trigger: trig})
			}
		}
	}
	if q.wantsAll() {
		entries = append(entries, s.chiefActionEntriesBefore(ctx, sc, v.ID, before, n, isNew, now)...)
	}
	if q.wantsAll() {
		edits, err := s.officerStore.CharterEditsOf(ctx, sc.Owner, v.ID, before, n)
		if err != nil {
			return feedPage{}, err
		}
		for _, e := range edits {
			entries = append(entries, timelineEntry{at: e.At, html: charterEditEntryHTML(e, now), kind: "instructions", ownTrigger: triggerInstructions})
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
func (s *Server) chiefActionEntriesBefore(ctx context.Context, sc officerScope, id string, before time.Time, limit int, isNew func(time.Time) bool, now time.Time) []timelineEntry {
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
		out = append(out, timelineEntry{at: e.At, html: chiefActionEntryHTML(e, isNew(e.At), now), kind: "chief", ownTrigger: triggerChief})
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
	b.WriteString(feedChipsHTML(sc, v.ID, q.kind, s.feedChipsShown(ctx, sc, v.ID)))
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
	// By run: each under what woke it (officer_activity_runs.go).
	b.WriteString(`<ol class="` + ui.OfficerFeedRunsClass + `" data-timeline>`)
	// A run opens as a chat for whoever may chat with it (officer_run_chat.go).
	b.WriteString(s.feedRunsHTML(ctx, sc, v.ID, page.entries, s.officerNow(), s.officerChatAvailable(sc, v) && s.officerRT != nil))
	if !page.next.IsZero() {
		more := feedQuery{kind: q.kind, before: page.next}.href(sc, v.ID)
		b.WriteString(`<li class="` + ui.OfficerFeedMoreClass + `" data-feed-more><a href="` + esc(more) + `" hx-get="` + esc(more) +
			`" hx-select="[data-timeline] > li" hx-target="closest li" hx-swap="outerHTML" class="` + adminQuiet + ` inline-flex min-h-[44px] items-center" data-feed-more-link>Show more</a></li>`)
	}
	b.WriteString(`</ol></section>`)
	return b.String()
}

// feedChipsShown is which outcome chips have anything to show for owner's
// officer id: its items' outcomes (builtin.Store.ActivityOutcomes) and
// whether it has posted anything. A read that fails shows every chip
// (logged): a chip too many is better than one hidden wrongly.
func (s *Server) feedChipsShown(ctx context.Context, sc officerScope, id string) map[string]bool {
	shown := map[string]bool{}
	outs, err := s.officerStore.ActivityOutcomes(ctx, sc.Owner, id)
	if err != nil {
		s.logger.Printf("officers: read which of %s's activity filters have anything: %v", id, err)
		for _, k := range feedKinds {
			shown[k.key] = true
		}
		return shown
	}
	for chip, outcome := range feedItemOutcome {
		if chip != "" && outs[outcome] {
			shown[chip] = true
		}
	}
	sent, err := s.officerSentDrafts(ctx, sc, id, feedNoCursor, 1)
	if err != nil {
		s.logger.Printf("officers: read whether %s has posted: %v", id, err)
	}
	shown[feedPosted] = err != nil || len(sent) > 0
	return shown
}

// feedChipsHTML is the feed's filter chips: All, then each outcome chip that
// has anything to show (shown) or is the one shown; the one shown is marked
// current. With no chip but All to draw, none is drawn.
func feedChipsHTML(sc officerScope, id, current string, shown map[string]bool) string {
	esc := html.EscapeString
	chip := func(key, label string) string {
		cls, cur := ui.AsksChipClass+" "+ui.AsksChipIdleClass, ""
		if key == current {
			cls, cur = ui.AsksChipClass+" "+ui.AsksChipActiveClass, ` aria-current="true"`
		}
		return `<a href="` + esc(feedQuery{kind: key}.href(sc, id)) + `" class="` + cls + `"` + cur + ` data-feed-chip="` + esc(key) + `">` + esc(label) + `</a>`
	}
	var chips strings.Builder
	for _, k := range feedKinds {
		if shown[k.key] || k.key == current {
			chips.WriteString(chip(k.key, k.label))
		}
	}
	if chips.Len() == 0 {
		return ""
	}
	return `<nav class="` + ui.AsksChipsClass + `" aria-label="Show only"><div class="` + ui.AsksChipsRowClass + `">` + chip("", "All") + chips.String() + `</div></nav>`
}

// newMark is a feed entry's "new" mark.
const newMark = `<span class="rounded-full bg-accent px-1.5 text-[11px] font-semibold text-on-accent" data-timeline-new>new</span>`

// activityCard is one feed entry as the Activity tab draws it: a CARD (its kind,
// when, a one-line title and its first lines) that opens its DETAIL (the
// whole text or summary, its links — See the post, Show session — and its
// ids behind an ⓘ) as a sheet (ui.OfficerCardSheetHTML).
type activityCard struct {
	// id is the entry's id in the page ("draft-12"); attrs the <li>'s data
	// attributes; anchor the <li>'s own id ("item-740": what an ask's item
	// chip links to, officerItemHref), "" for none.
	id, attrs, anchor string
	// kind is its badge's words; title its line; at when; fresh its "new".
	kind, title string
	at          time.Time
	fresh       bool
	// now is the clock the card's time is said against ("2 h ago"); its
	// exact time is the <time>'s title and the detail's line.
	now time.Time
	// summary is the card's first lines (plain text, "" for none) and hint
	// its one line (plain text, "" for none: drawn instead of summary); lead
	// the sheet's body above its time, detail below it (HTML, escaped by the
	// caller); foot its links (HTML), drawn beside the ⓘ (sheet).
	summary, hint, lead, detail, foot string
	sheet                             ui.InfoSheet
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
	anchor := ""
	if c.anchor != "" {
		anchor = ` id="` + esc(c.anchor) + `"`
	}
	b.WriteString(`<li class="min-w-0"` + anchor + ` ` + c.attrs + `>`)
	b.WriteString(`<button type="button" popovertarget="` + sheetID + `" aria-haspopup="dialog" class="` + ui.OfficerCardClass + `" data-timeline-card>` +
		`<span class="flex flex-wrap items-center gap-2"><span class="` + ui.OfficerKindBadgeClass + `" data-timeline-kind-label>` + esc(c.kind) + `</span>` +
		`<span class="min-w-0 flex-1 text-xs text-fg2" data-timeline-when>` + ui.RelativeWhenHTML("", c.at, c.now) + `</span>` + n + `</span>` +
		`<span class="break-words text-sm font-semibold text-fg" data-timeline-title>` + esc(c.title) + `</span>`)
	switch {
	case c.hint != "":
		b.WriteString(`<span class="` + ui.OfficerCardHintClass + `" data-timeline-hint>` + esc(c.hint) + `</span>`)
	case c.summary != "":
		b.WriteString(`<span class="` + ui.OfficerCardTextClass + `" data-timeline-line>` + esc(c.summary) + `</span>`)
	}
	b.WriteString(`</button>`)
	body := c.lead + `<p class="text-xs text-fg2"><time datetime="` + c.at.UTC().Format(time.RFC3339) + `">` + esc(fmtTime(c.at)) + `</time></p>` + c.detail +
		`<div class="flex flex-wrap items-center justify-end gap-2">` + c.foot + ui.InfoSheetHTML(c.sheet) + `</div>`
	b.WriteString(ui.OfficerCardSheetHTML(sheetID, c.title, body) + `</li>`)
	return b.String()
}

// sentEntryHTML is a sent draft's entry: what it did and where, the text it
// sent, a link to the post where muster can build one, the session it was
// filed from (link: showSessionHTML), and its ids behind an ⓘ.
func sentEntryHTML(d plugins.Draft, fresh bool, link string, now time.Time) string {
	return sentEntryHTMLAnchored(d, fresh, link, false, now)
}

// sentEntryHTMLAnchored is sentEntryHTML, with — anchored — the anchor of the
// item the draft finished (officerItemAnchor): the item is drawn as its draft
// (officerFeed), so its link lands here.
func sentEntryHTMLAnchored(d plugins.Draft, fresh bool, link string, anchored bool, now time.Time) string {
	esc := html.EscapeString
	id := "draft-" + strconv.FormatInt(d.ID, 10)
	c := activityCard{id: id, attrs: `data-timeline-entry="sent" data-timeline-draft="` + strconv.FormatInt(d.ID, 10) + `"`, kind: "Posted",
		title: sentWords(d), at: sentAt(d), fresh: fresh, now: now}
	if anchored && d.OfficerItemID != nil {
		c.anchor = officerItemAnchor(*d.OfficerItemID)
	}
	if d.Status == plugins.DraftShadow {
		// shadow mode: what it WOULD have sent, never sent (DraftShadow)
		c.attrs = `data-timeline-entry="shadow" data-timeline-draft="` + strconv.FormatInt(d.ID, 10) + `"`
		c.kind, c.title = "Would have posted", "Would have sent (shadow mode): "+sentWords(d)
	}
	var spelled string
	if body := strings.TrimSpace(d.Body); body != "" {
		st := sentTextHTML(body)
		c.summary = st.plain
		c.detail = `<p class="whitespace-pre-wrap break-words text-sm text-fg" data-timeline-body>` + st.html + `</p>`
		if st.marked() {
			// The card's face would draw the hidden character raw, or the
			// look-alike word as the real one: it says so instead, and the
			// detail marks each where it sits.
			c.hint = st.hint()
			c.detail = st.notesHTML(`<p class="text-sm font-medium text-fg" `, `</p>`) + c.detail
			spelled = body
		}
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
	if spelled != "" {
		c.sheet.Extra = g.Raw(sentSpelledHTML(spelled))
	}
	return activityCardHTML(c)
}

// A SENT POST IS A RECORD, NOT A DECISION. Its owner reads what went out as
// it was written — "página", "¿Conoces", its blank lines — so its text is
// drawn as written (sentTextHTML), never through textscreen.VisibleEscape:
// that is the APPROVAL card's spelling, and on a record it wrote every accent
// as "\u{e1}" and every line break as "\n". Approval and decision cards keep it.
//
// 🔴 What VisibleEscape guarded is still guarded, as marks instead of
// spelling:
//   - a HIDDEN character is never written raw: it is flagged where it sits.
//     Which characters are hidden is the POSTING SCREEN's rule
//     (textscreen.HiddenInPostAt, the one HiddenCharRefusalInPost refuses by),
//     so an emoji sequence the screen accepted (👩🏽‍💻, ↔️) is not flagged;
//   - a LOOK-ALIKE word ("Pаypal" with a Cyrillic а, a link with a non-ASCII
//     letter, an overlay mark) is highlighted (stepUpLookalike, the step-up
//     card's rule), while "página" and "café" are ordinary text;
//   - either one puts a plain line on the post (sentHiddenNote,
//     sentLookalikeNote) and the spelled-out form behind its ⓘ
//     (sentSpelledHTML). Each is decided from what was DRAWN, so the line never
//     claims a mark the text does not show.

// sentHiddenNote is the line above a sent post's text that shows a hidden
// character's flag.
const sentHiddenNote = "This post contains hidden characters. Each is marked where it sits, and was part of what was sent. ⓘ shows the text spelled out."

// sentLookalikeNote is the line above a sent post's text that shows a
// highlighted look-alike word.
const sentLookalikeNote = "Some words in this post use letters that only look like the usual ones. They are highlighted. ⓘ shows the text spelled out."

// sentHiddenHint and sentLookalikeHint are a sent post's card line, in place
// of its first lines, when its text shows a hidden character or a look-alike
// word (hidden first).
const (
	sentHiddenHint    = "This post contains hidden characters. Open it to see where."
	sentLookalikeHint = "Some words in this post use look-alike letters. Open it to see which."
)

// sentText is a sent post's text as drawn (sentTextHTML), and which marks the
// drawing shows; plain is the text it drew, line breaks made "\n" and tabs
// spaces (a card's first lines, which draw no marks: only when marked() is
// false is it what the owner should see).
type sentText struct {
	html, plain       string
	hidden, lookalike bool
}

// marked reports whether the drawing shows any mark.
func (s sentText) marked() bool { return s.hidden || s.lookalike }

// hint is the card's line for a marked text.
func (s sentText) hint() string {
	if s.hidden {
		return sentHiddenHint
	}
	return sentLookalikeHint
}

// notesHTML is a marked text's note lines, each open + its data attribute +
// ">" + its words + closer.
func (s sentText) notesHTML(open, closer string) string {
	out := ""
	if s.hidden {
		out += open + `data-sent-hidden-note>` + sentHiddenNote + closer
	}
	if s.lookalike {
		out += open + `data-sent-lookalike-note>` + sentLookalikeNote + closer
	}
	return out
}

// sentTextHTML is a sent post's text as HTML, as written: line by line (a
// "\r\n" or a lone "\r" is a line break, a tab a space), each line escaped
// with its look-alike words highlighted and its hidden characters flagged
// (stepUpMarkedHTMLBy under the posting screen's rule: sentSpace,
// sentFlagHTML), its line breaks kept for a whitespace-pre-wrap box. Its
// marks are read off the drawing itself.
func sentTextHTML(body string) sentText {
	plain := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n"), "\t", " ")
	lines := strings.Split(plain, "\n")
	for i, l := range lines {
		lines[i] = stepUpMarkedHTMLBy(l, sentSpace, sentFlagHTML)
	}
	h := strings.Join(lines, "\n")
	return sentText{html: h, plain: plain, hidden: strings.Contains(h, "data-stepup-hidden="), lookalike: strings.Contains(h, "data-stepup-lookalike")}
}

// sentSpace reports whether r is a space a sent post's line splits into words
// on: a space the posting screen does not refuse (a refused one stays in its
// word, and is flagged there).
func sentSpace(r rune) bool { return unicode.IsSpace(r) && !textscreen.HiddenInPostAt([]rune{r}, 0) }

// sentFlagHTML is word w escaped, each character the posting screen refuses
// (textscreen.HiddenInPostAt) drawn as its flag.
func sentFlagHTML(w string) string { return ui.HiddenFlagHTMLBy(w, textscreen.HiddenInPostAt) }

// sentSpelledHTML is the spelled-out form of a sent post's text for its ⓘ:
// textscreen.VisibleEscape, every character that is not plain ASCII written
// as its code, so a hidden one can be told from its neighbours.
func sentSpelledHTML(body string) string {
	return `<p class="text-sm text-fg2">The text spelled out, every character that is not a plain letter, digit or sign written as its code:</p>` +
		`<code class="whitespace-pre-wrap break-all font-mono text-xs text-fg" data-sent-spelled>` + html.EscapeString(textscreen.VisibleEscape(body)) + `</code>`
}

// itemEntryHTML is a finished item's entry: its title (itemTitle) and how it
// ended as a chip, at most one line of what it needs, proposes or did; its
// detail the officer's report (itemReportHTML), where it came from, and the
// summary behind Full report; its ids behind an ⓘ.
func itemEntryHTML(it builtin.ActivityItem, fresh bool, now time.Time) string {
	esc := html.EscapeString
	id := strconv.FormatInt(it.ID, 10)
	outcome, words := itemOutcomeChip(it)
	c := activityCard{id: "item-" + id, anchor: officerItemAnchor(it.ID), attrs: `data-timeline-entry="item" data-timeline-item="` + id + `" data-timeline-kind="` + esc(it.Kind) +
		`" data-timeline-outcome="` + outcome + `"`, kind: words, title: itemTitle(it), at: it.At, fresh: fresh, hint: itemHint(it), now: now}
	c.lead = itemReportHTML(it)
	c.detail = fromScheduleHTML(it) + fullReportHTML(it)
	c.sheet = itemSheet("timeline-item-"+id+"-info", it)
	return activityCardHTML(c)
}

// workingEntryHTML is an item it is on now: picked up, or waiting on an
// answer or a decision; link is its instance's session.
func workingEntryHTML(it builtin.ActivityItem, link string, now time.Time) string {
	id := strconv.FormatInt(it.ID, 10)
	outcome, words := itemOutcomeChip(it)
	hint := ""
	if it.Status == officers.StatusWaiting {
		hint = "Waiting on an answer"
	}
	return activityCardHTML(activityCard{id: "working-" + id, anchor: officerItemAnchor(it.ID), attrs: `data-timeline-entry="working" data-timeline-item="` + id + `" data-timeline-kind="` + html.EscapeString(it.Kind) +
		`" data-timeline-outcome="` + outcome + `"`, kind: words, title: itemTitle(it), hint: hint, at: it.At, now: now, detail: fromScheduleHTML(it), foot: link, sheet: itemSheet("timeline-working-"+id+"-info", it)})
}

// itemOutcomeChip is THE outcome an item's row shows — its key (the row's
// data-timeline-outcome) and its words — from the same status and outcome the
// chips filter by (builtin.ActivityItemsWhere): escalated or waiting on an
// answer is Needs you, held Working…, finished no_action Nothing to do, and
// finished done Did something.
func itemOutcomeChip(it builtin.ActivityItem) (key, words string) {
	switch {
	case it.Status == officers.StatusEscalated || it.Status == officers.StatusWaiting:
		return feedNeedsYou, "Needs you"
	case it.Event == builtin.EventWorking:
		return "working", "Working…"
	case it.Outcome == "no_action":
		return feedNothing, "Nothing to do"
	}
	return feedDid, "Did something"
}

// itemTitle is an item row's title: the officer's own headline, else
// itemFallbackTitle.
func itemTitle(it builtin.ActivityItem) string {
	if h := strings.TrimSpace(it.Headline); h != "" {
		return h
	}
	return itemFallbackTitle(it)
}

// itemFallbackTitle is the title of an item its officer wrote no headline
// for (one finished before 0234, or by muster itself): what its schedule does
// (scheduleDoesWords) for an item a schedule queued, else its kind's own words
// (officers.KnownItemKindWords), else its kind as words (humanKind).
//
// 🔴 NEVER "A piece of work" (ItemKindWords' fallback), which made every
// schedule-defined kind's row read the same.
func itemFallbackTitle(it builtin.ActivityItem) string {
	if it.Schedule != "" {
		return scheduleDoesWords(builtin.Schedule{Name: it.Schedule})
	}
	if w, ok := officers.KnownItemKindWords(it.Kind); ok {
		return w
	}
	return humanKind(it.Kind)
}

// humanKind is an item kind as words: its parts ("acme.daily-check") joined by
// spaces, the first capitalised ("Acme daily check"); "Its work" for none.
func humanKind(kind string) string {
	words := strings.Join(strings.FieldsFunc(kind, func(c rune) bool { return c == '-' || c == '_' || c == '.' || c == ':' || c == '/' }), " ")
	if words == "" {
		return "Its work"
	}
	return capFirst(words)
}

// itemHint is an item row's one line: the first line of what it needs from
// its owner, else of what it proposes, else of what it did; "" for none.
// Never the summary — but an item that ended with nobody acting on it says
// that, over what it needed: one that expired held back on a trial run, and
// one its owner closed after it was handed back.
func itemHint(it builtin.ActivityItem) string {
	if builtin.ExpiredHeldBack(it.Summary) {
		return builtin.HeldBackExpiredSummary
	}
	if line := builtin.ClosedByOwner(it.Summary); line != "" {
		return line
	}
	for _, v := range []string{it.NeedsYou, it.Proposes, it.Did} {
		if v = strings.TrimSpace(v); v != "" {
			line, _, _ := strings.Cut(v, "\n")
			return line
		}
	}
	return ""
}

// itemReportSections are an item report's sections in the order its detail
// draws them, with their headings.
var itemReportSections = []struct {
	key, heading string
	of           func(builtin.ActivityItem) string
}{
	{"needs_you", "Needs you", func(it builtin.ActivityItem) string { return it.NeedsYou }},
	{"proposes", "Proposes", func(it builtin.ActivityItem) string { return it.Proposes }},
	{"did", "Did", func(it builtin.ActivityItem) string { return it.Did }},
	{"checked", "Checked", func(it builtin.ActivityItem) string { return it.Checked }},
}

// itemReportHTML is the head of an item's detail: each section of its report
// the officer wrote, in itemReportSections' order, as a short block; "" for
// none.
func itemReportHTML(it builtin.ActivityItem) string {
	esc := html.EscapeString
	var b strings.Builder
	for _, sec := range itemReportSections {
		v := strings.TrimSpace(sec.of(it))
		if v == "" {
			continue
		}
		b.WriteString(`<section class="flex flex-col gap-1" data-timeline-section="` + sec.key + `"><h3 class="text-sm font-semibold text-fg">` + esc(sec.heading) +
			`</h3><p class="whitespace-pre-wrap break-words text-sm text-fg">` + esc(v) + `</p></section>`)
	}
	return b.String()
}

// fullReportHTML is an item's summary — the officer's whole report — behind
// a closed "Full report" disclosure; an item with no report of its own (no
// headline and no section: one finished before 0234) shows the summary's
// first sentence above it. "" for an item with no summary.
func fullReportHTML(it builtin.ActivityItem) string {
	esc := html.EscapeString
	sum := strings.TrimSpace(it.Summary)
	if sum == "" {
		return ""
	}
	first := ""
	if strings.TrimSpace(it.Headline) == "" && itemReportHTML(it) == "" {
		if f := firstSentence(sum); f != "" {
			first = `<p class="break-words text-sm text-fg" data-timeline-first>` + esc(f) + `</p>`
		}
	}
	return first + `<details class="flex min-w-0 flex-col gap-2" data-timeline-full-report><summary class="` + ui.OfficerFullReportSummaryClass + `">Full report</summary>` +
		`<p class="whitespace-pre-wrap break-words text-sm text-fg" data-timeline-summary>` + esc(sum) + `</p></details>`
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
func charterEditEntryHTML(e builtin.CharterEdit, now time.Time) string {
	title := "Its instructions changed: now version " + strconv.Itoa(e.Version)
	if e.Version <= 1 {
		title = "Its instructions were written"
	}
	v := strconv.Itoa(e.Version)
	return activityCardHTML(activityCard{id: "charter-" + v, attrs: `data-timeline-entry="instructions" data-timeline-version="` + v + `"`, kind: "Instructions",
		title: title, at: e.At, now: now, sheet: ui.InfoSheet{ID: "timeline-charter-" + v + "-info", Label: "Details of this entry", Heading: "Details",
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
