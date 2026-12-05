package api

import (
	"context"
	"errors"
	"html"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/itemorigin"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S ASKS, AND WHAT IT DID AFTER THE ANSWER, IN THE CHAT WITH IT
// (docs/officers-builtin.md "Chat with it")
//
// An officer working an item asks its owner something (officer_ask_person:
// an Attention ask, recorded on the item's asks[]). Its work runs in its
// instance's own session, not in the chat, so the chat used to look idle
// while the owner answered and the officer carried on. The chat now draws,
// IN TIME ORDER among its messages (ui.AgentDetailView.Inserts):
//
//   - each ask as a card where it was asked: the question, its options as
//     buttons, "Open the question" (the ask's own page) and "Show session"
//     (where it was asked). Answered — here, on the Asks page, from a phone —
//     the card shows the answer, who gave it and when, and no buttons;
//     withdrawn or expired, it says so;
//   - after the answer, what the officer does with the item, compact: a live
//     "Working on it…" while it is picked back up and worked, then how it
//     ended (done, nothing to do, handed back) with the officer's summary —
//     and a new ask on it is the next card. The full transcript is one tap
//     away (Show session), never drawn here.
//
// 🔴 ONE ANSWER PATH. A card's buttons post to the Attention view's own
// route (POST /attention/asks/{id}/answer: answerAsk, its checks and its
// principal) with `return` naming this tab; nothing here records an answer.
// An ask with no options, or several to tick, is answered on its own page
// (Open the question): a box typed into here would be wiped by the log's
// live re-read.
//
// 🔴 ONLY WHAT THE VIEWER MAY SEE. The items are the scope owner's officer's,
// read under the viewer's principal (row-level security), and each ask is
// read as the viewer (Attention.Get): an ask they cannot read is not drawn,
// nor anything after it. An ask is drawn only when it is the scope owner's
// and raised by THIS officer (its label), whatever the item says.
//
// LIVE with the log's own re-read (officer_chat_tab.go): a row still moving
// (being picked up, worked) carries data-chat-working, which re-reads the log
// every few seconds; an answer given anywhere reaches the tab through the
// page's event stream (attention_queue.changed).
// ---------------------------------------------------------------------------

// Bounds on what the chat draws of the officer's queue work.
const (
	// operatorChatAskItems is how many of its newest items with asks it reads.
	operatorChatAskItems = 20
	// operatorChatPickUpLive is how long after an answer a not-yet-picked-up
	// item still reads as "picking it back up" (live); after it, plainly
	// "not picked up yet", with no fast re-read.
	operatorChatPickUpLive = 10 * time.Minute
	// operatorChatAsksRead bounds the Attention reads of one refresh.
	operatorChatAsksRead = 40
)

// chatTrailRow is one row of the officer's queue work in the chat: at is
// where it goes in time.
type chatTrailRow struct {
	at   time.Time
	html string
}

// officerChatReturn is officer id's Chat tab, as an answer's `return`
// (officerPageReturn admits it).
func officerChatReturn(sc officerScope, id string) string {
	back := officerHref(sc, id, "")
	if strings.Contains(back, "?") {
		return back + "&" + officerTabParam + "=" + officerTabChat
	}
	return back + "?" + officerTabParam + "=" + officerTabChat
}

// officerChatTrail is the rows of scope sc's officer's asks the viewer may
// read, and what followed each item's answered asks, oldest first.
//
// What one refresh costs: one read of the items (0215's index), one
// Attention read per ask (at most operatorChatAsksRead), ONE read of where
// they were all asked (askOrigins), and one agent read per distinct session
// link (chatLinks).
func (s *Server) officerChatTrail(ctx context.Context, sc officerScope, officer string, uid int64, now time.Time) []chatTrailRow {
	if s.officerStore == nil || s.ext.Attention == nil {
		return nil
	}
	items, err := s.officerStore.ChatAskItems(ctx, sc.Owner, officer, operatorChatAskItems)
	if err != nil {
		s.logger.Printf("officers: read %s's asks for user %d's chat: %v", officer, uid, err)
		return nil
	}
	type itemAsks struct {
		it    builtin.ChatAskItem
		shown []attention.Ask
		asked []time.Time
	}
	var all []itemAsks
	var every []attention.Ask
	reads := 0
	for _, it := range items {
		ia := itemAsks{it: it}
		for _, e := range it.Asks {
			if reads >= operatorChatAsksRead {
				break
			}
			reads++
			a, err := s.ext.Attention.Get(ctx, e.AskID)
			switch {
			case errors.Is(err, attention.ErrNotFound):
				continue
			case err != nil:
				s.logger.Printf("officers: read ask %d of %s for user %d's chat: %v", e.AskID, officer, uid, err)
				continue
			}
			// 🔴 THE SCOPE OWNER'S ASK, RAISED BY THIS OFFICER — never another
			// owner's or officer's, whatever the item's asks[] names.
			if a.Owner != sc.Owner || !a.Asker.System || a.Asker.Label != officerAskLabel(officer) {
				continue
			}
			at := e.AskedAt
			if at.IsZero() {
				at = a.CreatedAt
			}
			ia.shown, ia.asked = append(ia.shown, a), append(ia.asked, at)
		}
		if len(ia.shown) > 0 {
			all = append(all, ia)
			every = append(every, ia.shown...)
		}
	}
	if len(all) == 0 {
		return nil
	}
	origins := s.askOrigins(ctx, sc.Owner, every)
	links := chatLinks{s: s, ctx: ctx, sc: sc, officer: officer, first: s.officerFirstInstance(sc.Owner, officer), seen: map[string]string{}}
	back := officerChatReturn(sc, officer)
	var rows []chatTrailRow
	for _, ia := range all {
		open := false
		var after time.Time
		for i, a := range ia.shown {
			rows = append(rows, chatTrailRow{at: ia.asked[i], html: s.chatAskCardHTML(ctx, sc, a, back, uid, links.of(origins[a.ID], ""))})
			if ia.asked[i].After(after) {
				after = ia.asked[i]
			}
			if a.Status == attention.Open {
				open = true
			} else if a.ResolvedAt.After(after) {
				after = a.ResolvedAt
			}
		}
		// Still waiting on an answer: the card is the newest thing.
		if open {
			continue
		}
		if row, ok := s.chatWorkRow(sc, officer, ia.it, after.Add(time.Microsecond), now, links); ok {
			rows = append(rows, row)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].at.Before(rows[j].at) })
	return rows
}

// chatLinks draws a row's "Show session" (officerOriginHref), each distinct
// one read once per refresh.
type chatLinks struct {
	s       *Server
	ctx     context.Context
	sc      officerScope
	officer string
	// first is the officer's first instance: the session a row with no
	// recorded origin and no holder opens.
	first string
	seen  map[string]string
}

// of is the "Show session" of origin o, else of instance (else first).
func (l chatLinks) of(o itemorigin.Origin, instance string) string {
	if instance == "" {
		instance = l.first
	}
	key := strconv.FormatInt(o.AgentID, 10) + "/" + strconv.FormatInt(o.SessionID, 10) + "/" + strconv.FormatInt(o.MessageID, 10) + "/" + instance
	if h, ok := l.seen[key]; ok {
		return h
	}
	h := showSessionHTML(l.s.officerOriginHref(l.ctx, l.sc, l.officer, o, instance), false)
	l.seen[key] = h
	return h
}

// chatAskCardHTML is ask a's card: the question, and — open, single choice —
// its options as the Attention view's own buttons and route; else how it
// settled (who answered what, and when). link is its "Show session".
func (s *Server) chatAskCardHTML(ctx context.Context, sc officerScope, a attention.Ask, back string, uid int64, link string) string {
	esc := html.EscapeString
	id := strconv.FormatInt(a.ID, 10)
	state := "open"
	switch a.Status {
	case attention.Open:
	case attention.Answered, attention.AnsweredInSession:
		state = "answered"
	case attention.Expired:
		state = "expired"
	default:
		state = "withdrawn"
	}
	var b strings.Builder
	b.WriteString(`<div class="flex flex-col gap-2 rounded-xl bg-bg px-3 py-3 ring-1 ring-inset ring-edge" data-chat-ask="` + id + `" data-chat-ask-state="` + state + `">`)
	b.WriteString(`<span class="text-xs font-semibold text-fg2">It asks you</span>`)
	// THE ask text renderer every other ask surface draws with (askTextHTML:
	// an em dash, an apostrophe, an emoji and a line break read as written; a
	// hidden character flagged in place).
	b.WriteString(`<div class="whitespace-pre-wrap break-words text-sm text-fg" data-chat-ask-question>` + askTextHTML(a.Question) + `</div>`)
	full := `<a href="` + esc(askPagePath(a.ID)) + `" class="text-sm text-fg underline underline-offset-2" data-chat-ask-open>Open the question</a>`
	switch state {
	case "open":
		if len(a.Options) > 0 && !a.Multi {
			cls := ui.AsksOptionsClass
			if askOptionsShort(a.Options) {
				cls = ui.AsksOptionsPairClass
			}
			// THE Attention view's answer route, as its own option buttons
			// post to it (answerFromForm reads `option`), coming back here.
			b.WriteString(`<form method="POST" action="` + esc(attentionPath+"/asks/"+id+"/answer") + `" class="min-w-0" data-chat-ask-form>` +
				`<input type="hidden" name="return" value="` + esc(back) + `">` +
				`<div class="` + cls + `" role="group" aria-label="Its options">`)
			for _, o := range a.Options {
				b.WriteString(`<button type="submit" name="option" value="` + esc(o) + `" class="` + ui.AsksOptionClass + `" data-chat-ask-option>` + esc(o) + `</button>`)
			}
			b.WriteString(`</div></form>`)
		} else {
			full = `<a href="` + esc(askPagePath(a.ID)) + `" class="` + ui.AsksPrimaryButtonClass + `" data-chat-ask-open>Answer it</a>`
		}
	case "answered":
		who := s.chatAskAnswerer(ctx, sc, a, uid)
		when := ""
		if !a.ResolvedAt.IsZero() {
			when = ` · ` + esc(fmtTime(a.ResolvedAt))
		}
		from := ""
		if a.AnsweredVia.Via == attention.ViaDevice {
			from = " from a phone"
		}
		b.WriteString(`<div class="flex flex-col gap-1" data-chat-ask-answer><span class="text-xs font-semibold text-fg2" data-chat-ask-answerer>` + esc(who) + ` answered` + from + when + `</span>` +
			`<div class="whitespace-pre-wrap break-words text-sm text-fg" data-chat-ask-answer-text>` + askTextHTML(a.Answer) + `</div></div>`)
	case "expired":
		b.WriteString(`<p class="text-sm text-fg2" data-chat-ask-settled>No answer came in time, so it handed this to you.</p>`)
	default:
		b.WriteString(`<p class="text-sm text-fg2" data-chat-ask-settled>This question was withdrawn.</p>`)
	}
	b.WriteString(`<div class="flex flex-wrap items-center gap-2">` + full + link + `</div></div>`)
	return b.String()
}

// chatAskAnswerer is who answered a, as the viewer reads it: You, another
// member by their display name (never an email: chatTyperName).
func (s *Server) chatAskAnswerer(ctx context.Context, sc officerScope, a attention.Ask, uid int64) string {
	switch {
	case a.AnsweredByUser == uid:
		return "You"
	case a.AnsweredByUser > 0:
		return s.chatTyperName(ctx, a.AnsweredByUser)
	case sc.Team:
		return "Someone on the team"
	}
	return "You"
}

// chatWorkRow is what the officer did with item it after its asks settled
// (the newest at settled): picked back up, being worked, waiting on a draft
// it filed, or finished. ok false when there is nothing to say.
func (s *Server) chatWorkRow(sc officerScope, officer string, it builtin.ChatAskItem, settled, now time.Time, links chatLinks) (chatTrailRow, bool) {
	esc := html.EscapeString
	link := links.of(itemorigin.Origin{}, it.ClaimedBy)
	live := now.Sub(settled) < operatorChatPickUpLive
	at := settled
	var state, title, detail string
	working := false
	switch it.Status {
	case officers.StatusClaimed:
		if it.ClaimedAt != nil && it.ClaimedAt.After(at) {
			at = *it.ClaimedAt
		}
		// 🔴 ONLY A LIVE LEASE IS "WORKING" (ChatAskItem.Live, the store's one
		// rule): a lapsed claim stays `claimed` until something takes it again,
		// which a spent budget can hold off for hours — never a fast re-read
		// for it, and never "Working on it…".
		if it.Live(now) {
			state, title, working = "working", "Working on it…", true
		} else {
			state, title = "stalled", "It stopped before finishing this and has not picked it back up yet."
		}
	case officers.StatusOpen:
		if live {
			state, title, working = "picking-up", "Your answer is with it. It is picking this back up…", true
		} else {
			state, title = "not-picked-up", "It has not picked this back up yet."
		}
	case officers.StatusWaiting:
		stillOpen := false
		for _, e := range it.Asks {
			if e.Status == builtin.AskOpen {
				stillOpen = true
			}
		}
		switch {
		case stillOpen && live:
			state, title, working = "on-its-way", "Your answer is on its way to it…", true
		case stillOpen:
			state, title = "not-picked-up", "It has not picked this back up yet."
		default:
			state, title = "draft", "It filed a draft for you to approve."
			link = `<a href="` + esc(officerHref(sc, officer, "")+sepFor(officerHref(sc, officer, ""))+officerTabParam+"="+officerTabOverview+"#"+officerNeedsYouID) +
				`" class="text-sm text-fg underline underline-offset-2" data-chat-work-needs>See it in Needs you</a>` + link
		}
	case officers.StatusDone, officers.StatusEscalated:
		if it.UpdatedAt.After(at) {
			at = it.UpdatedAt
		}
		state = it.Outcome
		switch {
		case it.Status == officers.StatusEscalated:
			state, title = officers.StatusEscalated, "It handed this back to you."
		case it.Outcome == "no_action":
			title = "It finished: nothing more to do."
		default:
			state, title = "done", "It finished this."
		}
		if it.Summary != "" {
			detail = `<div class="whitespace-pre-wrap break-words text-sm text-fg2" data-chat-work-summary>` + askTextHTML(it.Summary) + `</div>`
		}
	default:
		return chatTrailRow{}, false
	}
	attrs := ` data-chat-work="` + strconv.FormatInt(it.ID, 10) + `" data-chat-work-state="` + esc(state) + `"`
	role := ""
	if working {
		// The log re-reads itself every few seconds while this is drawn
		// (officerChatTabHTML's trigger).
		attrs += ` data-chat-working`
		role = ` role="status"`
	}
	return chatTrailRow{at: at, html: `<div class="flex flex-col gap-1 rounded-xl bg-bg px-3 py-2 ring-1 ring-inset ring-edge"` + attrs + role + `>` +
		`<p class="text-sm text-fg" data-chat-work-title>` + esc(title) + `</p>` + detail +
		`<div class="flex flex-wrap items-center gap-2"><span class="text-xs text-fg2">` + esc(lowerFirstWord(itemKindWords(it.Kind))) + ` · ` + esc(fmtTime(at)) + `</span>` + link + `</div></div>`}, true
}

// sepFor is the separator a query parameter is added to href with.
func sepFor(href string) string {
	if strings.Contains(href, "?") {
		return "&"
	}
	return "?"
}

// chatInserts places rows among msgs (the chat's messages, oldest first, as
// read: chatLinesOf keeps their order) by time, BETWEEN TURNS ONLY: each row
// before the first message at or after it that STARTS a turn (the person's or
// their chief's message, chatTurnStart), or after the last — never inside a
// turn, between its tool calls, their results and its closing words. A row
// whose moment fell mid-turn is drawn after that whole turn. rows must be
// oldest first.
func chatInserts(msgs []agents.ChatMessage, rows []chatTrailRow) []ui.ChatInsert {
	out := make([]ui.ChatInsert, 0, len(rows))
	i := 0
	for _, r := range rows {
		for i < len(msgs) && (msgs[i].CreatedAt.Before(r.at) || !chatTurnStart(msgs[i])) {
			i++
		}
		out = append(out, ui.ChatInsert{Before: i, HTML: r.html})
	}
	return out
}

// chatTurnStart reports whether m starts a turn: a user text message.
func chatTurnStart(m agents.ChatMessage) bool {
	return m.Role == "user" && (m.Kind == "" || m.Kind == "text")
}
