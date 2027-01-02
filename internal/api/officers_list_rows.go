package api

import (
	"html"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE OFFICERS LIST'S ROWS (operator walkthrough: "more substantial list
// items … show the most recent action or outcome. If it needs attention, show
// me what it needs so that I can click directly into it"). Each row says what
// its officer last did — How it runs' own Last run (lastRunOf), never a second
// derivation — and the first thing waiting on the viewer, linked to THAT
// thing (firstNeedOf), with how many more. The combined "N need you" block
// that sat above the list is gone: the rows carry it.

// listNeed is the first thing from an officer that needs the viewer, as its
// row names it: its own title, in words, and where it is decided.
type listNeed struct {
	title, href string
}

// listNeedBatchTitle is an outreach batch's title on a row: what the batch
// card asks for.
const listNeedBatchTitle = "Follows and likes to tick"

// firstNeedOf is the first thing from sc's officer id that needs the viewer,
// in the order the officer page's Needs you draws them (needsYouHTML): its
// pending drafts as the store returned them (an outreach batch where its
// first entry is), then its asks newest first (sortAttentionItems), then
// refusals (as RefusalsAwaitingOwner returned them). Each is linked where it
// is decided: a draft's or batch's card and an ask's tap route
// (officerDecisionCard, the address its push opens), a refusal's card on the
// officer's page. nil when nothing waits.
func firstNeedOf(rd needsReads, sc officerScope, id string, refusals []builtin.Refusal) *listNeed {
	drafts := officerDraftsOf(rd, sc.Owner, id)
	single, batches, at := groupBatches(drafts)
	alone := make(map[int64]bool, len(single))
	for _, c := range single {
		alone[c.Draft.ID] = true
	}
	for _, c := range drafts {
		if i, ok := at[c.Draft.ID]; ok {
			return &listNeed{title: listNeedBatchTitle, href: officerDecisionCard(officerPushOutreachBatch, officerCardRef{ID: batches[i].id})}
		}
		if alone[c.Draft.ID] {
			return &listNeed{title: draftRefTitle(c.Draft), href: officerDecisionCard(officerPushDraft, officerCardRef{ID: strconv.FormatInt(c.Draft.ID, 10)})}
		}
	}
	if asks := raisedByOfficer(rd.asks, sc.Owner, id); len(asks) > 0 {
		items := make([]attentionItem, 0, len(asks))
		for _, a := range asks {
			items = append(items, askItem(a))
		}
		sortAttentionItems(items)
		title, _ := askHeadline(items[0])
		if title == "" {
			title = "A question for you"
		}
		return &listNeed{title: title, href: officerDecisionCard(officerPushAsk, officerCardRef{ID: items[0].Key})}
	}
	if len(refusals) > 0 {
		rf := refusals[0]
		return &listNeed{title: refusalTitle(rf), href: officerHref(sc, id, "") + "#refusal-" + strconv.FormatInt(rf.Item, 10)}
	}
	return nil
}

// refusalTitle is a refusal's title — the officer page's card heading and
// the list row's — "A reply on X was not sent".
func refusalTitle(rf builtin.Refusal) string {
	where := ""
	if rf.Venue != "" {
		where = " on " + venueWords(rf.Venue)
	}
	return refusalWhat(rf.TargetKind) + where + " was not sent"
}

// listLastRun is a row's last run from the list's one read (LatestActivity):
// its newest finished item as How it runs titles it (itemTitle), whether an
// item is held now, and whether that is known — false when the read failed
// (read false), so an unread officer is never drawn as one that never ran.
func listLastRun(l builtin.LatestRun, read bool) (last *lastRun, working, known bool) {
	if !read {
		return nil, false, false
	}
	if l.Finished != nil {
		last = &lastRun{at: l.Finished.At, title: itemTitle(*l.Finished)}
	}
	return last, l.Working, true
}

// listLastRunUnknown is a row's last-run line when it could not be read.
const listLastRunUnknown = "Couldn't read its last run just now."

// listLastHTML is a row's line of what its officer last did: How it runs'
// Last run in the same words (relative, redrawn against the reader's clock)
// and its title; "Has not run yet." for none; and that it is working now.
// When it could not be read (lastKnown false) it says so, quietly, and
// nothing else. "" for an officer whose runs muster does not keep (not
// builtin).
func listLastHTML(x listExtra, builtinBackend bool, now time.Time) string {
	if !builtinBackend {
		return ""
	}
	if !x.lastKnown {
		return `<p class="min-w-0 break-words text-xs text-muted" data-officer-last="unknown">` + listLastRunUnknown + `</p>`
	}
	esc := html.EscapeString
	line := "Has not run yet."
	if x.last != nil {
		line = ui.RelativeWhenHTML("Last run ", x.last.at, now) + " · " + esc(x.last.title)
	}
	if x.working {
		line += ` <span class="text-fg" data-officer-working>· Working on something now.</span>`
	}
	return `<p class="min-w-0 break-words text-sm text-fg2" data-officer-last>` + line + `</p>`
}

// listNeedsHTML is a row's needs-you line: the first thing waiting, linked
// straight to it and raised above the row's own link, and how many more;
// when that thing could not be named (a read failed), THE count linked to
// the officer page's Needs you. "" when nothing waits or it is not known.
func listNeedsHTML(x listExtra, officerPage string) string {
	if !x.needsKnown || x.needs <= 0 {
		return ""
	}
	esc := html.EscapeString
	const link = `class="relative z-10 font-semibold text-accent underline-offset-2 hover:underline"`
	var b string
	if x.need == nil {
		b = `<a href="` + esc(officerPage+"#"+officerNeedsYouID) + `" ` + link + ` data-officer-needs-link>` + esc(capFirst(needsYouWords(x.needs))) + `</a>`
	} else {
		b = `<a href="` + esc(x.need.href) + `" ` + link + ` data-officer-needs-link>Needs you: ` + esc(x.need.title) + `</a>`
		if more := x.needs - 1; more > 0 {
			b += ` <span class="text-fg2" data-officer-needs-more>and ` + strconv.Itoa(more) + ` more</span>`
		}
	}
	return `<p class="flex min-w-0 flex-wrap items-baseline gap-x-1 break-words text-sm" data-officer-needs="` + strconv.Itoa(x.needs) + `">` + b + `</p>`
}
