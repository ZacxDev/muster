package api

import (
	"context"
	"errors"
	"html"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN ASK'S LIVE REFERENCE CARDS (migration 0206; internal/askref;
// docs/attention.md "Reference cards").
//
// An ask stores pointers — a draft, an officer item, a post, a content entry
// — and every surface draws what they name AS IT IS NOW, read at render time
// under the VIEWER's principal (row-level security decides whose):
//
//   - a draft: where it goes and what it does, its text's start, and its
//     state in words ("Sent — posted Dec 1"), with the post's link when muster
//     can build one and the draft's own card one tap away;
//   - an item: a chip in the ask's source row, not a card (ask_source.go):
//     what the work is (its first line of content), whose, its state and
//     the way to it on its officer's page, in the chip's popover (its
//     subject key behind the ⓘ);
//   - a post: its venue and its link;
//   - a content entry: its venue, its day, its state.
//
// 🔴 A REFERENCE THAT HAS REACHED A FINAL STATE SAYS SO, PLAINLY: a draft sent,
// rejected or expired, an item done, an entry posted or vetoed — marked
// data-ask-ref-final, with "This has already happened" before its state. An ask raised
// about a draft that was already sent then reads as moot on sight.
//
// 🔴 A REFERENCE THAT CANNOT BE READ IS DRAWN AS NOTHING: another owner's, a
// deleted one, an outage. Never an error on the card, never a placeholder
// that says one exists.
// ---------------------------------------------------------------------------

// askRefCard is one reference as its card draws it: muster's words and the
// referenced row's own (untrusted: escaped where drawn).
type askRefCard struct {
	Kind string
	// Title is what it is ("Post on X", "A reply to one of your posts").
	Title string
	// Excerpt is the start of its text, "" for none.
	Excerpt string
	// State is where it stands now, in words; Final: it will not change.
	State string
	Final bool
	// Href is the link to it (the post itself, muster's page for it), "" for
	// none; HrefLabel the link's words; External: it leaves muster.
	Href, HrefLabel string
	External        bool
	// Code is its ids, for the card's ⓘ.
	Code string
	// An officer item's (itemRefCardOf), drawn as a chip in the source row:
	// ItemID is the item, Chip the chip's words, Lead the first line of what
	// the work is ("" when muster has none: its popover says Title instead).
	ItemID int64
	Chip   string
	Lead   string
}

// askRefExcerptRunes bounds a reference card's excerpt.
const askRefExcerptRunes = 140

// askReadRefs is what an ask's cards and chips are read from: its refs, with
// the officer item it was raised from (c, its item context) FIRST among the
// items — added when the ask does not reference it, moved when it does, so
// one item is never two chips. refs alone for an ask with no item context.
func askReadRefs(refs []askref.Ref, c *attention.ItemContext) []askref.Ref {
	if c == nil || c.ItemID <= 0 {
		return refs
	}
	out := []askref.Ref{{Kind: askref.KindItem, ID: c.ItemID}}
	for _, r := range refs {
		if r.Kind != askref.KindItem || r.ID != c.ItemID {
			out = append(out, r)
		}
	}
	return out
}

// askRefCards is refs as ctx's principal may read them now, in order; the
// ones that cannot be read are left out.
func (s *Server) askRefCards(ctx context.Context, refs []askref.Ref) []askRefCard {
	var out []askRefCard
	for _, r := range refs {
		var (
			c  askRefCard
			ok bool
		)
		switch r.Kind {
		case askref.KindDraft:
			c, ok = s.draftRefCard(ctx, r.ID)
		case askref.KindItem:
			c, ok = s.itemRefCard(ctx, r.ID)
		case askref.KindPost:
			c, ok = postRefCard(r.URL)
		case askref.KindContentEntry:
			c, ok = s.contentEntryRefCard(ctx, r.ID)
		}
		if ok {
			c.Kind = r.Kind
			out = append(out, c)
		}
	}
	return out
}

// draftRefCard is draft id's card, read as ctx's principal.
func (s *Server) draftRefCard(ctx context.Context, id int64) (askRefCard, bool) {
	if s.ext.Plugins == nil || id <= 0 {
		return askRefCard{}, false
	}
	d, err := s.ext.Plugins.Draft(ctx, id)
	if err != nil {
		if !errors.Is(err, plugins.ErrNotFound) {
			s.logger.Printf("asks: reference card: draft %d: %v", id, err)
		}
		return askRefCard{}, false
	}
	c := askRefCard{Title: draftRefTitle(d), Excerpt: excerptOf(d.Body), Href: draftLink(d.ID), HrefLabel: "Open the draft"}
	c.State, c.Final = draftRefState(d)
	if u := postURL(d.VenueText(), d.Target().Kind, d.ExternalRef); u != "" && d.Status == plugins.DraftSent {
		c.Href, c.HrefLabel, c.External = u, "See the post", true
	}
	c.Code = "draft " + strconv.FormatInt(d.ID, 10) + " · status " + string(d.Status)
	if d.OfficerItemID != nil {
		c.Code = "item " + strconv.FormatInt(*d.OfficerItemID, 10) + " · " + c.Code
	}
	if d.ExternalRef != "" {
		c.Code += " · reference " + d.ExternalRef
	}
	return c, true
}

// draftRefTitle is what a draft is, in words.
func draftRefTitle(d plugins.Draft) string {
	if !d.IsOutbound() {
		return "Reply draft"
	}
	where := venueWords(d.VenueText())
	switch d.Target().Kind {
	case plugins.TargetReply:
		return "Reply on " + where
	case plugins.TargetDM:
		return "Message on " + where
	case plugins.TargetFollow:
		return "Follow on " + where
	case plugins.TargetLike:
		return "Like on " + where
	}
	return "Post on " + where
}

// draftRefState is where draft d stands now, in words, and whether that is
// final. A status with no words of its own reads as draftRefStateUnknown —
// never the raw enum, which the card's ⓘ carries (draftRefCard's Code).
func draftRefState(d plugins.Draft) (string, bool) {
	switch d.Status {
	case plugins.DraftPending:
		return "Waiting for your decision", false
	case plugins.DraftApproved:
		return "Approved — not sent yet", false
	case plugins.DraftSent:
		if d.FinishedAt != nil {
			return "Sent — posted " + refDay(*d.FinishedAt), true
		}
		return "Sent", true
	case plugins.DraftFailed:
		return "Failed — not sent", true
	case plugins.DraftUnconfirmed:
		return "Unconfirmed — it may have gone out", false
	case plugins.DraftRejected:
		return "Rejected — not sent", true
	case plugins.DraftSuperseded:
		return "Replaced by a newer draft — not sent", true
	case plugins.DraftExpired:
		return "Expired — not sent", true
	case plugins.DraftShadow:
		return "Would have sent — shadow mode, not sent", true
	}
	return draftRefStateUnknown, false
}

// draftRefStateUnknown is a draft's state when muster has no words for it.
const draftRefStateUnknown = "State not known"

// itemRefCard is officer item id's card, read as ctx's principal.
func (s *Server) itemRefCard(ctx context.Context, id int64) (askRefCard, bool) {
	if s.officerStore == nil || id <= 0 {
		return askRefCard{}, false
	}
	it, err := s.officerStore.ItemRefOf(ctx, id)
	if err != nil {
		if !errors.Is(err, builtin.ErrNotFound) {
			s.logger.Printf("asks: reference card: item %d: %v", id, err)
		}
		return askRefCard{}, false
	}
	return itemRefCardOf(it, requestOwner(ctx)), true
}

// itemRefCardOf is item it's card as viewer reads it. An item is drawn as a
// small chip in the ask's source row (ask_source.go), never as a card of its
// own: Chip is its words ("Plan · waiting"), and its popover says what the
// work actually is (Lead: its first line of real content), whose it is
// (Excerpt), its state in words, and links to it on its officer's page.
func itemRefCardOf(it builtin.ItemRef, viewer int64) askRefCard {
	// 🔴 PLAIN WORDS ON TOP: what kind of work it is and whose; the subject
	// key is an id (a pr number, a plugin's own key) and stays in the ⓘ.
	c := askRefCard{ItemID: it.ID, Title: itemKindWords(it.Kind), Excerpt: "For " + ui.OfficerSourceName(it.Officer)}
	// Its first line as a title reads (textplain.Title: one line, markdown
	// and tags dropped), with no invisible or bidi code point (fence), cut to
	// a card's excerpt: an outside sender's or an agent's words, escaped
	// where drawn.
	c.Lead = cutRunes(textplain.Title(fence.Sanitize(it.FirstLine)), askRefExcerptRunes)
	short := ""
	switch it.Status {
	case officers.StatusDone, officers.StatusEscalated:
		c.State, c.Final = "Finished — "+itemOutcomeWords(it.Status, it.Outcome), it.Status == officers.StatusDone
		short = itemOutcomeWords(it.Status, it.Outcome)
		if it.Status == officers.StatusEscalated {
			c.State = "Handed to you"
		}
	case officers.StatusWaiting:
		c.State, short = "Waiting on an answer", "waiting"
	case officers.StatusClaimed:
		c.State, short = "Being worked on", "in progress"
	default:
		c.State, short = "In the queue", "queued"
	}
	c.Chip = itemChipWords(it.Kind) + " · " + short
	c.Href, c.HrefLabel = officerItemHref(it.OwnerID, viewer, it.Officer, it.ID, it.UpdatedAt), "See it on the officer's page"
	c.Code = "officer " + it.Officer + " · item " + strconv.FormatInt(it.ID, 10) + " · " + it.Kind + " · " + it.SubjectKey
	return c
}

// itemChipWords is an item's kind as its chip names it, in one or two plain
// words; "Work" for a kind with no word of its own.
func itemChipWords(kind string) string {
	switch kind {
	case "plugin.plan":
		return "Plan"
	case "plugin.note":
		return "Note"
	case "plugin.snapshot":
		return "Snapshot"
	case "plugin.reply":
		return "Reply"
	case "plugin.engagement":
		return "Engagement"
	case "manual.run":
		return "Run"
	case "scheduled.pass":
		return "Scheduled pass"
	case "draft.refused":
		return "Refused draft"
	case "session.stalled":
		return "Stopped session"
	}
	return "Work"
}

// officerActivityHref is officer's page, on its Activity tab at its feed, as
// viewer opens it: an officer of owner's, a team's (?owner=) when owner is
// not the viewer. "" for an officer muster cannot name.
func officerActivityHref(owner, viewer int64, officer string) string {
	if officer == "" {
		return ""
	}
	v := url.Values{}
	v.Set(officerTabParam, officerTabActivity)
	if owner > 0 && owner != viewer {
		v.Set("owner", strconv.FormatInt(owner, 10))
	}
	return officersPagePath + "/" + url.PathEscape(officer) + "?" + v.Encode() + "#" + officerTimelineID
}

// officerItemAnchor is item id's entry's anchor on its officer's activity
// timeline (activityCard.anchor).
func officerItemAnchor(id int64) string { return "item-" + strconv.FormatInt(id, 10) }

// officerItemHref is item id ON its officer's page: the Activity tab's page
// that starts at the item (activity_before just after its last change, so it
// is at the top of that page however old it is) at the item's own entry
// (officerItemAnchor). "" for no officer.
func officerItemHref(owner, viewer int64, officer string, id int64, at time.Time) string {
	if officer == "" {
		return ""
	}
	v := url.Values{}
	v.Set(officerTabParam, officerTabActivity)
	if owner > 0 && owner != viewer {
		v.Set("owner", strconv.FormatInt(owner, 10))
	}
	if !at.IsZero() {
		v.Set("activity_before", at.Add(time.Microsecond).UTC().Format(time.RFC3339Nano))
	}
	return officersPagePath + "/" + url.PathEscape(officer) + "?" + v.Encode() + "#" + officerItemAnchor(id)
}

// postRefCard is a post's card: its venue (from its address) and its link.
func postRefCard(raw string) (askRefCard, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return askRefCard{}, false
	}
	return askRefCard{Title: "Post on " + postVenueWords(u.Hostname()), State: "Posted", Final: true,
		Href: u.String(), HrefLabel: "See the post", External: true, Code: u.String()}, true
}

// postVenueWords is the venue a post's host is, in words.
func postVenueWords(host string) string {
	host = strings.TrimPrefix(strings.ToLower(host), "www.")
	switch host {
	case "x.com", "twitter.com", "mobile.twitter.com":
		return "X"
	case "reddit.com", "old.reddit.com":
		return "Reddit"
	}
	return host
}

// contentEntryRefCard is content entry id's card, read as ctx's principal.
func (s *Server) contentEntryRefCard(ctx context.Context, id int64) (askRefCard, bool) {
	ps, ok := s.contentStore()
	if !ok || id <= 0 {
		return askRefCard{}, false
	}
	e, _, err := ps.ContentEntry(ctx, id)
	if err != nil {
		if !errors.Is(err, plugins.ErrNotFound) {
			s.logger.Printf("asks: reference card: content entry %d: %v", id, err)
		}
		return askRefCard{}, false
	}
	c := askRefCard{Title: "Scheduled post on " + venueWords(e.Venue) + " for " + refDay(e.PostOn), Excerpt: excerptOf(e.Body)}
	switch {
	case e.VetoedAt != nil:
		c.State, c.Final = "Vetoed — it will not go out", true
	case e.ExternalRef != nil:
		c.State, c.Final = "Posted", true
		if u := postURL(e.Venue, e.TargetKind, *e.ExternalRef); u != "" {
			c.Href, c.HrefLabel, c.External = u, "See the post", true
		}
	case e.ConsumedDraftID != nil:
		c.State = "Drafted — on its way"
		c.Href, c.HrefLabel = draftLink(*e.ConsumedDraftID), "Open the draft"
	default:
		c.State = "Scheduled"
	}
	c.Code = "content entry " + strconv.FormatInt(e.ID, 10) + " · set " + strconv.FormatInt(e.SetID, 10) + " · " + e.Key
	return c, true
}

// refDay is t as a reference card's day: "Dec 1", with the year when it is
// not this one.
func refDay(t time.Time) string {
	if t.Year() != time.Now().Year() {
		return t.Format("Jan 2, 2006")
	}
	return t.Format("Jan 2")
}

// excerptOf is text's start on one line: what a reference card quotes. Its
// hidden code points are flagged where the card draws it (ui.HiddenFlagHTML),
// never spelled out here: textscreen.VisibleEscape spelled out EVERY
// non-ASCII letter too, so a post in Spanish read "\u{bf}Qu\u{e9}…".
func excerptOf(text string) string {
	return cutRunes(oneLineText(text), askRefExcerptRunes)
}

// askRefFinalLead starts a final reference card's state line.
const askRefFinalLead = "This has already happened: "

// askRefsHTML is an ask's reference cards (the frame's refs part), "" for
// none. key makes each card's ⓘ id unique in the document. An officer item is
// not drawn here: it is a chip in the source row (askWorkChipHTML), so the
// cards are the references with content of their own to show — a draft, a
// post, a content entry.
func askRefsHTML(key string, cards []askRefCard) string {
	shown := 0
	for _, c := range cards {
		if c.Kind != askref.KindItem {
			shown++
		}
	}
	if shown == 0 {
		return ""
	}
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<ul class="flex min-w-0 flex-col gap-2" ` + askPartAttr(askPartRefs) + ` data-ask-refs>`)
	for i, c := range cards {
		if c.Kind == askref.KindItem {
			continue
		}
		final := ""
		state := esc(c.State)
		if c.Final {
			final = ` data-ask-ref-final`
			state = `<strong>` + esc(askRefFinalLead) + `</strong>` + state
		}
		b.WriteString(`<li class="flex min-w-0 flex-col gap-1 rounded-xl bg-s1 px-3 py-2 ring-1 ring-line" data-ask-ref="` + esc(c.Kind) + `"` + final + `>`)
		b.WriteString(`<span class="break-words text-sm font-semibold text-fg" data-ask-ref-title>` + esc(textplain.Title(c.Title)) + `</span>`)
		if c.Excerpt != "" {
			// hidden code points flagged in place; every letter as itself
			b.WriteString(`<span class="break-words text-sm text-fg2" data-ask-ref-excerpt>` + ui.HiddenFlagHTML(c.Excerpt) + `</span>`)
		}
		b.WriteString(`<span class="break-words text-sm text-fg" data-ask-ref-state>` + state + `</span>`)
		var foot []string
		if c.Href != "" {
			ext := ""
			if c.External {
				ext = ` target="_blank" rel="noopener noreferrer"`
			}
			foot = append(foot, `<a href="`+esc(c.Href)+`"`+ext+` class="`+ui.AsksCardLinkClass+`" data-ask-ref-link>`+esc(c.HrefLabel)+`</a>`)
		}
		if c.Code != "" {
			foot = append(foot, ui.InfoSheetHTML(ui.InfoSheet{ID: key + "-ref-" + strconv.Itoa(i) + "-info", Label: "Details of this reference",
				Heading: "Details", Lead: "What muster records for it:", Code: c.Code}))
		}
		if len(foot) > 0 {
			b.WriteString(`<span class="flex min-w-0 items-center justify-between gap-2">` + strings.Join(foot, "") + `</span>`)
		}
		b.WriteString(`</li>`)
	}
	b.WriteString("</ul>\n")
	return b.String()
}
