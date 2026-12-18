package api

import (
	"context"
	"errors"
	"html"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// WHERE AN ASK CAME FROM: the ask frame's source part (ask_frame.go), one row
// of chips right under who is asking, on the Asks feed's card, the card
// drawn with a return (the morning report's, an officer page's Needs you)
// and the ask's own page alike. Each chip is a link:
//
//   - the session or agent the ask came from ("View in session":
//     attentionSessionPath, the rule the footer's link followed);
//   - the task it is about ("Open task #N");
//   - an officer's ask: the officer's page;
//   - a chief's proposal card: the session the proposal is about, from the
//     proposal's own row (proposalSessionPath);
//   - an officer's ask that follows up an earlier one: "Follows ask #N"
//     (attention.FollowedAsks' rule), only where the reader may open that
//     ask's page (askHasPage);
//
// and one small chip per piece of officer work the ask is about ("Plan ·
// waiting") — the item it was raised from first, then each item it
// references, one chip per item (askReadRefs) — whose popover says what the work actually is — its first line
// of real content — whose it is, its state in words, and links to it on the
// officer's page (askWorkChipHTML). The footer's "View in session" and "Open
// task" moved here: they are not drawn twice.
//
// 🔴 THE TOP LAYER CARRIES NO IDS but an ask's own (the id chip shows them
// already): an item's and an officer's ids stay behind the popover's ⓘ.
// ---------------------------------------------------------------------------

// askSourceAttrs are the markers a surface's session and task chips carry:
// each surface keeps the one its link always carried, which the specs and
// the push's tap tests find it by.
type askSourceAttrs struct{ session, task string }

var (
	// askCardSourceAttrs: the Asks feed's card and the card drawn with a
	// return (the morning report's, an officer page's Needs you).
	askCardSourceAttrs = askSourceAttrs{session: "data-asks-view-session", task: "data-asks-task"}
	// askPageSourceAttrs: the ask's own page.
	askPageSourceAttrs = askSourceAttrs{session: "data-ask-context", task: "data-ask-task"}
)

// The source chips' words.
const (
	askOfficerPageWords   = "Officer's page"
	askAboutSessionWords  = "Session it is about"
	askFollowsWordsPrefix = "Follows ask #"
	askOriginSessionWords = "Where this came from"
	// askWorkSheetHeading heads a work chip's popover.
	askWorkSheetHeading = "Officer work"
)

// askSourceChips is ask (or notice) it's source chips, in order: session is
// where "View in session" goes ("" for none), attrs the surface's markers.
func askSourceChips(it attentionItem, session string, attrs askSourceAttrs) []string {
	esc := html.EscapeString
	chip := func(href, attr, words string) string {
		return `<a href="` + esc(href) + `" class="` + ui.AskSourceChipClass + `" ` + attr + `>` + esc(words) + `</a>`
	}
	var out []string
	if session != "" {
		out = append(out, chip(session, attrs.session, askViewInSession))
	}
	if it.taskID > 0 {
		out = append(out, chip(canonicalTaskPath(it.taskID), attrs.task, "Open task #"+strconv.FormatInt(it.taskID, 10)))
	}
	if it.officerPage != "" {
		out = append(out, chip(it.officerPage, "data-ask-officer-page", askOfficerPageWords))
	}
	if it.originSession != "" && it.originSession != session {
		out = append(out, chip(it.originSession, "data-ask-origin-session", askOriginSessionWords))
	}
	if it.aboutSession != "" && it.aboutSession != session {
		out = append(out, chip(it.aboutSession, "data-ask-about-session", askAboutSessionWords))
	}
	if it.followsAsk > 0 {
		out = append(out, chip(askPagePath(it.followsAsk), "data-ask-follows", askFollowsWordsPrefix+strconv.FormatInt(it.followsAsk, 10)))
	}
	for i, c := range askWorkChips(it.refCards) {
		out = append(out, askWorkChipHTML(it.Key+"-work-"+strconv.Itoa(i), c))
	}
	return out
}

// askSourceRowHTML is the frame's source part: chips (and, where the card
// has no context words, its lone ⓘ after them), "" for none; extra is a
// surface's own classes on the row ("" for none: the ask page's,
// askPageSourceRowClass). data-asks-controls: a tap in it is the chip's,
// never the feed card's expand.
func askSourceRowHTML(chips []string, extra string) string {
	if len(chips) == 0 {
		return ""
	}
	cls := ui.AskSourceRowClass
	if extra != "" {
		cls += " " + extra
	}
	return `<div class="` + cls + `" ` + askPartAttr(askPartSource) + ` data-asks-controls>` + strings.Join(chips, "") + "</div>\n"
}

// askWorkChips are the officer items among cards (itemRefCardOf), in order:
// the ones drawn as chips.
func askWorkChips(cards []askRefCard) []askRefCard {
	var out []askRefCard
	for _, c := range cards {
		if c.Kind == askref.KindItem && c.Chip != "" {
			out = append(out, c)
		}
	}
	return out
}

// askWorkChipHTML is officer item c as a chip and its popover (id: unique
// in the document). The chip is a popover button (ui.OfficerCardSheetHTML,
// the Activity tab's sheet: a bottom sheet on a phone, centred from sm: up;
// Tab, Enter and Space open it, Escape and a tap outside close it); a mouse
// resting on it opens it as a hover card under the chip, undimmed, that
// closes when the pointer leaves the chip and the card (ui.AskWorkItemEnter).
func askWorkChipHTML(id string, c askRefCard) string {
	esc := html.EscapeString
	cls, final, state := ui.AskSourceChipClass, "", esc(c.State)
	if c.Final {
		cls += " " + ui.AskWorkChipFinalClass
		final = ` data-ask-work-final`
		state = `<strong>` + esc(askRefFinalLead) + `</strong>` + state
	}
	// What the work IS: its first line of content; muster's words for its
	// kind only when it has none.
	line := c.Lead
	if line == "" {
		line = textplain.Title(c.Title)
	}
	var body strings.Builder
	body.WriteString(`<p class="` + ui.AskWorkLineClass + `" data-ask-work-line>` + esc(line) + `</p>`)
	if c.Excerpt != "" {
		body.WriteString(`<p class="` + ui.AskWorkNoteClass + `" data-ask-work-for>` + esc(c.Excerpt) + `</p>`)
	}
	body.WriteString(`<p class="break-words text-sm text-fg" data-ask-work-state>` + state + `</p>`)
	var foot string
	if c.Href != "" {
		foot = `<a href="` + esc(c.Href) + `" class="` + ui.AskWorkLinkClass + `" data-ask-work-link>` + esc(c.HrefLabel) + `</a>`
	}
	if c.Code != "" {
		foot += ui.InfoSheetHTML(ui.InfoSheet{ID: id + "-info", Label: "Details of this work", Heading: "Details", Lead: "What muster records for it:", Code: c.Code})
	}
	if foot != "" {
		body.WriteString(`<div class="flex min-w-0 flex-wrap items-center justify-between gap-2">` + foot + `</div>`)
	}
	return `<span class="inline-flex min-w-0 max-w-full" data-ask-work-item onpointerenter="` + esc(ui.AskWorkItemEnter) + `" onpointerleave="` + esc(ui.AskWorkItemLeave) + `">` +
		`<button type="button" popovertarget="` + esc(id) + `" popovertargetaction="show" aria-haspopup="dialog" aria-controls="` + esc(id) + `" class="` + cls + `" data-ask-work-chip` + final +
		` onclick="` + esc(ui.AskWorkChipClick) + `">` + esc(c.Chip) + `</button>` +
		ui.OfficerCardSheetHTML(id, askWorkSheetHeading, body.String()) + `</span>`
}

// askOfficerOf is the builtin officer an ask or notice is from, "" for none.
func askOfficerOf(it attentionItem) string {
	if it.Context != nil && it.Context.Officer != "" {
		return it.Context.Officer
	}
	return it.OfficerID
}

// followedAskReader is the Attention store's read of which earlier ask an
// officer's ask follows (attention.PGStore.FollowedAsks), asserted: a store
// without it (a test's fake) names none.
type followedAskReader interface {
	FollowedAsks(ctx context.Context, ids []int64) (map[int64]attention.FollowedAsk, error)
}

// withAskSources sets what each ask's and notice's source row links to that
// only the server can name, read as ctx's principal (the reader): the
// officer's page, the session a chief's proposal is about (with links: not
// on a session's own page, as for "View in session") and the earlier ask an
// officer's ask follows — one read for the whole list.
func (s *Server) withAskSources(ctx context.Context, items []attentionItem, links bool) {
	viewer := requestOwner(ctx)
	if viewer <= 0 {
		return
	}
	var follow []int64
	at := map[int64]int{}
	s.withAskOrigins(ctx, items, viewer)
	for i := range items {
		it := &items[i]
		if it.Kind != attentionKindAsk && it.Kind != attentionKindNotice || it.AskID <= 0 {
			continue
		}
		if off := askOfficerOf(*it); off != "" && s.officersOn() {
			it.officerPage = officerHref(officerScope{Owner: it.owner, Team: it.owner > 0 && it.owner != viewer}, off, "")
		}
		if it.Context != nil && askHasPage(attention.Ask{ID: it.AskID, Owner: it.owner, ToChief: it.toChief}, viewer) {
			follow = append(follow, it.AskID)
			at[it.AskID] = i
		}
		if links && it.ownerCard {
			it.aboutSession = s.proposalSessionPath(ctx, viewer, it.AskID)
		}
	}
	rd, ok := s.ext.Attention.(followedAskReader)
	if len(follow) == 0 || !ok {
		return
	}
	got, err := rd.FollowedAsks(ctx, follow)
	if err != nil {
		s.logger.Printf("asks: which earlier asks %v follow: %v", follow, err)
		return
	}
	for a, b := range got {
		// The chip links B's page: only where the reader may open it, judged
		// on B's own row (askHasPage), never on this ask's.
		if i, ok := at[a]; ok && askHasPage(attention.Ask{ID: b.ID, Owner: b.Owner, ToChief: b.ToChief}, viewer) {
			items[i].followsAsk = b.ID
		}
	}
}

// withAskOrigins sets each officer ask's originSession: the session (at the
// moment) its officer's instance made it from, where its origin is stored —
// one read per owner. The reader is viewer; a team's asks are read under
// the team (officerScope.Team).
func (s *Server) withAskOrigins(ctx context.Context, items []attentionItem, viewer int64) {
	if s.officerStore == nil || !s.officersOn() {
		return
	}
	byOwner := map[int64][]attention.Ask{}
	for _, it := range items {
		if it.ask != nil && askOfficerOf(it) != "" {
			byOwner[it.ask.Owner] = append(byOwner[it.ask.Owner], *it.ask)
		}
	}
	for owner, asks := range byOwner {
		origins := s.askOrigins(ctx, owner, asks)
		for i := range items {
			it := &items[i]
			if it.ask == nil || it.ask.Owner != owner {
				continue
			}
			if o, ok := origins[it.ask.ID]; ok && o.AgentID > 0 {
				it.originSession = s.officerOriginHref(ctx, officerScope{Owner: owner, Team: owner != viewer}, askOfficerOf(*it), o, "")
			}
		}
	}
}

// proposalSessionPath is the page of the session the chief proposal whose
// card is ask askID is about, "" when the ask is no proposal's of owner's or
// the session cannot be named: a pod agent's page (askingAgentHref's owner
// check), else the mirrored window the proposal recorded.
func (s *Server) proposalSessionPath(ctx context.Context, owner, askID int64) string {
	st := s.proposals()
	if st == nil {
		return ""
	}
	x, err := st.ProposalByAsk(ctx, askID)
	if err != nil {
		if !errors.Is(err, plugins.ErrProposalNotFound) {
			s.logger.Printf("asks: the session of card %d's proposal: %v", askID, err)
		}
		return ""
	}
	switch {
	case x.Owner != owner || x.AskID != askID:
		return ""
	case x.SubjectAgent > 0:
		return s.askingAgentHref(ctx, owner, x.SubjectAgent, 0)
	case x.SubjectHost != "" && x.SubjectTmuxSession != "":
		return ui.MirrorRef{Host: x.SubjectHost, Session: x.SubjectTmuxSession, Window: x.SubjectTmuxWindow}.ViewPath()
	}
	return ""
}
