package ui

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// SESSION CARDS IN THE CHIEF'S CHAT (operator decision, #871). When the
// chief names one of its owner's sessions, the chat draws a card — the
// session's title, its computer and its status as a dot and in words — that
// opens the session on a tap: a full block card when the name is on a line
// of its own or a list item of its own, a pill inside a sentence
// (SessionCardBlock, SessionCardInline). Its tmux address is behind the
// card's ⓘ, never in the text.
//
// 🔴 THE CHIEF WRITES A MARKER; THE SERVER RESOLVES IT. The marker is
//
//	[[session:<id>]]
//
// where <id> is the session's id exactly as the chief's tools hand it out
// (sessions_overview, fleet_list, focus_search, route_to_session's subject,
// a hand-back's head): "mirror:<conversation key>" or "agent:<n>". The id is
// a KEY, never a name: the card's title, computer, status and link are what
// the server's own index holds for it (internal/api sessionCards), read under
// the VIEWER's principal from the viewer's OWN sessions. So:
//
//   - a marker naming a session the index holds draws its card;
//   - any other marker — another owner's session, a team's, an ended one, a
//     made-up id — draws the plain words "a session": never a card, and never
//     anything the marker's id could have looked up (no title leaks, because
//     nothing is looked up outside the viewer's own sessions).
//
// For old replies and for a model's slip, a raw `tmux <session>:<index> @
// <host>` or `mirror:<key>` in the text (or alone in a code span) is drawn as
// the same card ONLY when it is EXACTLY a key of the index; anything else —
// a near miss, another owner's — is left as written. No pattern alone ever
// makes a card: the index decides (the mention rule, mentions.go).

// SessionCard is one session a chief's reply can name, as the server read it.
type SessionCard struct {
	// Title is the session's name as the top layer shows it.
	Title string
	// Computer is the name of the computer it runs on ("" for an agent, which
	// runs in muster's own cluster).
	Computer string
	// Status is SessionCardBusy, SessionCardIdle or SessionCardWaiting.
	Status string
	// Href is the session's page. "" marks a key two sessions share: no card.
	Href string
	// Address is the session's technical address (its tmux target, an
	// agent's slug): shown only in the card's ⓘ.
	Address string
}

// The card's statuses.
const (
	SessionCardBusy    = "busy"
	SessionCardIdle    = "idle"
	SessionCardWaiting = "waiting"
)

// SessionCardMarker is the marker the chief writes for session id.
func SessionCardMarker(id string) string { return "[[session:" + id + "]]" }

// sessionCardUnknown is what a marker no card answers for draws.
const sessionCardUnknown = "a session"

// sessionCardStatusWords are each status's words, drawn beside the dot and in
// the card's accessible name: the status is never told by colour alone. Each
// is what the status means (mirror.Status*, internal/api sessionCardStatus):
// busy — a turn is running; waiting — the session is waiting on its owner (a
// permission prompt, a question), and a card is only ever the viewer's OWN
// session, so "you" is true; idle — neither.
var sessionCardStatusWords = map[string]string{
	SessionCardBusy:    "Busy",
	SessionCardIdle:    "Idle",
	SessionCardWaiting: "Waiting on you",
}

// A card's two forms (data-session-card-form), decided by WHERE its marker
// sits in the rendered markdown, never by the chief's words
// (markdownRenderOpts):
//
//   - SessionCardBlock: the marker is the whole of a paragraph line or of a
//     list item (white space and the bullet aside) — the usual fleet report, a
//     list of sessions. A full card: a large dot, the name on up to two lines,
//     the computer and the status in words under it. Consecutive block cards
//     flow into one grid (sessionCardGridClass).
//   - SessionCardInline: the marker is inside a sentence. A pill that sits in
//     the line: the dot, the name, the computer, and the status in words where
//     there is room (sm and up; on a phone it is in the link's accessible
//     name).
//
// Both open the session on one tap anywhere on the card (a link at least
// 44px tall), and both keep the address behind a separate 44px ⓘ.
const (
	SessionCardBlock  = "block"
	SessionCardInline = "inline"
)

// sessionCardGridClass lays consecutive block cards out on the card grid's
// ladder (NavCardGridClass: one column on a phone, two from lg, three at
// 2xl), as a list with no bullets.
//
// 🔴 THE CHIEF PANEL IS NOT A PAGE COLUMN. The ladder steps on the WINDOW's
// width, and the panel is a fixed 28rem drawer at any window width, so the
// ladder would cut a card there to a third of 28rem at 2xl. Inside the panel
// (its data-chief-panel attribute, chiefPanelAttr) the grid keeps one column.
// The variant is spelled out here, not built from the constant, because
// Tailwind reads the class from this file's text;
// TestTheCardGridIsTheNavCardGridLadder ties the two together.
const sessionCardGridClass = "my-2 list-none pl-0 " + NavCardGridClass + " [[data-chief-panel]_&]:grid-cols-1"

// sessionCardDotClass is each status's dot colour.
var sessionCardDotClass = map[string]string{
	SessionCardBusy:    "bg-accent",
	SessionCardIdle:    "bg-idle-5",
	SessionCardWaiting: "bg-st-warning-fg",
}

var (
	// sessionCardTmuxRe is a raw tmux target as mirror.WhereTarget spells it,
	// in escaped text; its host may carry the sentence's punctuation.
	sessionCardTmuxRe = regexp.MustCompile(`tmux ([^\s\x00]{1,200}) @ ([^\s\x00]{1,200})`)
	// sessionCardSubjectRe is a raw mirrored session id.
	sessionCardSubjectRe = regexp.MustCompile(`mirror:[A-Za-z0-9][A-Za-z0-9:_-]{0,200}`)
)

// sessionCardTrail is what a raw reference may end with that belongs to the
// sentence, not the reference.
const sessionCardTrail = `.,;:!?)]}"'’`

// THE CHAT CARDS' SHARED LOOK: a session card's pill and an ask card
// (ask_mention_card.go) are one shell, so a change to the one's outline
// (another ring, another radius) is a change to both.
const (
	// chatCardShellClass is a card's outline: phrasing content, in a sentence.
	chatCardShellClass = "mx-0.5 inline-flex max-w-full items-center gap-0.5 rounded-xl bg-bg/60 align-middle ring-1 ring-inset ring-line"
)

// chatCardOpenClass is a card's tap target (the link that opens what it
// names), minH tall.
func chatCardOpenClass(minH string) string {
	return "press inline-flex " + minH + " min-w-0 items-center gap-1.5 rounded-xl py-0.5 pl-2 pr-1 text-fg no-underline hover:bg-s2"
}

// sessionCardSeq numbers the cards' ⓘ sheets, process-wide, so two renders on
// one page (the log and a streamed reply) never share an element id.
var sessionCardSeq atomic.Uint64

// card is key's card, when the index holds a resolvable one.
func (mc *mentionCtx) card(key string) (SessionCard, bool) {
	if mc == nil || mc.mx == nil {
		return SessionCard{}, false
	}
	c, ok := mc.mx.sessionCard(key)
	return c, ok && c.Href != ""
}

// stashCard stashes card c's inline markup in v and keeps its sheet for the
// end of the message (markdownRender): the sheet is a <div>, which may not sit
// inside the paragraph the card is in. v remembers which of its items is a
// card, so the renderer can tell a line that is ONLY a card (mdInlineParts)
// and draw the block form there instead.
func (mc *mentionCtx) stashCard(c SessionCard, v *mdVault) string {
	id := "sc-" + strconv.FormatUint(sessionCardSeq.Add(1), 10)
	inline, sheet := sessionCardHTML(c, id, SessionCardInline)
	mc.sheets = append(mc.sheets, sheet)
	tok := v.stash(inline)
	if v.cards == nil {
		v.cards = map[string]sessionCardItem{}
	}
	v.cards[tok] = sessionCardItem{card: c, id: id}
	return tok
}

// sessionCardItem is one card a render drew, and its ⓘ sheet's element id.
type sessionCardItem struct {
	card SessionCard
	id   string
}

// block is the item's block form (its sheet is already written: stashCard).
func (it sessionCardItem) block() string {
	var b strings.Builder
	_ = sessionCardNode(it.card, it.id, SessionCardBlock).Render(&b)
	return b.String()
}

// sessionCardCode is the card a code span's ESCAPED content stands for: a
// marker of any kind (chatCardMarkerRe: a card, or the plain words for one
// that does not resolve), or a raw session reference that resolves exactly.
// ok false: the span stays code.
func sessionCardCode(content string, v *mdVault, mc *mentionCtx) (string, bool) {
	if mc == nil || mc.mx == nil || !mc.mx.cardsOn() {
		return "", false
	}
	raw := strings.TrimSpace(html.UnescapeString(content))
	if m := chatCardMarkerRe.FindStringSubmatch(raw); m != nil && m[0] == raw {
		return mc.markerCard(m[1], m[2], v), true
	}
	if c, ok := mc.card(raw); ok && (strings.HasPrefix(raw, "tmux ") || strings.HasPrefix(raw, "mirror:")) {
		return mc.stashCard(c, v), true
	}
	return "", false
}

// mdSessionCards replaces s's markers — every kind (chatCardMarkerRe) — and
// the raw session references that resolve exactly with cards. s is escaped
// inline text with code spans stashed.
func mdSessionCards(s string, v *mdVault, mc *mentionCtx) string {
	if mc == nil || mc.mx == nil || !mc.mx.cardsOn() {
		return s
	}
	s = chatCardMarkerRe.ReplaceAllStringFunc(s, func(m string) string {
		g := chatCardMarkerRe.FindStringSubmatch(m)
		return mc.markerCard(g[1], html.UnescapeString(g[2]), v)
	})
	s = sessionCardRaw(s, sessionCardTmuxRe, v, mc)
	return sessionCardRaw(s, sessionCardSubjectRe, v, mc)
}

// sessionCardRaw draws each match of re in s that starts at a word boundary
// and, less any trailing punctuation, is EXACTLY a key of the index, as its
// card; every other match is left as it was.
func sessionCardRaw(s string, re *regexp.Regexp, v *mdVault, mc *mentionCtx) string {
	var b strings.Builder
	done := 0
	for _, loc := range re.FindAllStringIndex(s, -1) {
		i, j := loc[0], loc[1]
		if i > 0 && sessionCardWordByte(s[i-1]) {
			continue
		}
		raw := html.UnescapeString(span(s, i, j))
		key := raw
		var c SessionCard
		ok := false
		for {
			if c, ok = mc.card(key); ok || key == "" {
				break
			}
			// Trailing punctuation one character at a time: a host may end
			// in a "." of its own.
			n := sessionCardLastRuneLen(key)
			if !strings.Contains(sessionCardTrail, span(key, len(key)-n, len(key))) {
				break
			}
			key = span(key, 0, len(key)-n)
		}
		if !ok {
			continue
		}
		b.WriteString(span(s, done, i))
		b.WriteString(mc.stashCard(c, v))
		b.WriteString(mdEscape(span(raw, len(key), len(raw))))
		done = j
	}
	if done == 0 {
		return s
	}
	b.WriteString(span(s, done, len(s)))
	return b.String()
}

// sessionCardLineCandidate is whether the escaped paragraph line l could be a
// session card and nothing else — a marker or a raw reference, bare or alone
// in a code span — so mdWriteParagraph draws it on its own and asks the
// render (mdInlineParts) whether it IS one. Only a pre-filter: the render
// decides.
func sessionCardLineCandidate(l string, mc *mentionCtx) bool {
	if mc == nil || !mc.mx.cardsOn() {
		return false
	}
	l = strings.TrimSpace(l)
	if len(l) > 2 && strings.HasPrefix(l, "`") && strings.HasSuffix(l, "`") {
		l = strings.TrimSpace(strings.Trim(l, "`"))
	}
	for _, re := range []*regexp.Regexp{chatCardMarkerRe, sessionCardTmuxRe, sessionCardSubjectRe} {
		if loc := re.FindStringIndex(l); loc != nil && loc[0] == 0 {
			return true
		}
	}
	return false
}

func sessionCardWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == ':' || c == '/'
}

// sessionCardLastRuneLen is the byte length of s's last rune.
func sessionCardLastRuneLen(s string) int {
	_, n := utf8.DecodeLastRuneInString(s)
	return n
}

// sessionCardHTML is card c's markup in form (SessionCardInline or
// SessionCardBlock) and its ⓘ sheet, the sheet's element id id.
func sessionCardHTML(c SessionCard, id, form string) (card, sheet string) {
	var a, b strings.Builder
	_ = sessionCardNode(c, id, form).Render(&a)
	if c.Address != "" {
		_ = sessionCardInfo(c, id).sheet().Render(&b)
	}
	return a.String(), b.String()
}

// sessionCardInfo is card c's ⓘ: headed by the session's name
// (sessionPlaceHeading, SessionPlaceSheet's rule), never by its address
// alone. Its trigger is the full 44px control in both forms (not Inline's
// 20px glyph with a widened hit area): the card is 44px tall itself.
func sessionCardInfo(c SessionCard, id string) InfoSheet {
	return InfoSheet{ID: id, Label: "Where this session runs", Heading: sessionPlaceHeading(plainOr(c.Title, "")),
		Lead: "Its address, for a terminal on its computer:", Code: c.Address}
}

// The cards' classes, by form. The link is the card's one tap target: at
// least 44px tall in both forms (min-h-[44px]). press is the app's press
// effect (web/css/input.css), which honours reduced motion.
const (
	// The pill is phrasing content (a span holding the link and the ⓘ), so
	// it sits inside a sentence; align-middle centres its 44px on the line.
	sessionCardInlineClass     = chatCardShellClass
	sessionCardInlineOpenClass = "press inline-flex min-h-[44px] min-w-0 items-center gap-2 rounded-xl py-1 pl-3 pr-2 text-base leading-snug text-fg no-underline hover:bg-s2"
	sessionCardInlineDotClass  = "inline-block h-2.5 w-2.5 shrink-0 rounded-full "
	// The block card fills its grid cell; the name may take two lines, then
	// clamps.
	sessionCardBlockClass     = "flex min-w-0 items-center rounded-xl bg-bg/60 ring-1 ring-inset ring-line"
	sessionCardBlockOpenClass = "press flex min-h-[44px] min-w-0 flex-1 items-start gap-3 rounded-xl py-2.5 pl-3 pr-2 text-fg no-underline hover:bg-s2"
	sessionCardBlockDotClass  = "mt-1.5 inline-block h-3 w-3 shrink-0 rounded-full "
)

// sessionCardNode is card c in form; id is its ⓘ sheet's element id.
func sessionCardNode(c SessionCard, id, form string) g.Node {
	status := c.Status
	if sessionCardStatusWords[status] == "" {
		status = SessionCardIdle
	}
	words := sessionCardStatusWords[status]
	// The name as every list draws a session's: through the title rule
	// (plainOr), so a markdown name draws as words.
	title := plainOr(c.Title, sessionCardUnknown)
	name := title
	if c.Computer != "" {
		name += " on " + c.Computer
	}
	open := func(class string, body ...g.Node) g.Node {
		return A(append([]g.Node{
			Href(c.Href),
			hx("hx-boost", "false"),
			g.Attr("data-session-card-open", ""),
			g.Attr("aria-label", "Open "+name+", "+words),
			Class(class),
		}, body...)...)
	}
	dot := func(class string) g.Node {
		return Span(
			g.Attr("data-session-status", status),
			g.Attr("aria-hidden", "true"),
			g.Attr("title", words),
			Class(class+sessionCardDotClass[status]),
		)
	}
	computer := g.If(c.Computer != "", Span(g.Attr("data-session-card-computer", ""), g.Text(c.Computer)))
	var info g.Node
	if c.Address != "" {
		info = sessionCardInfo(c, id).trigger()
	}
	if form == SessionCardBlock {
		return Div(
			g.Attr("data-session-card", status),
			g.Attr("data-session-card-form", SessionCardBlock),
			Class(sessionCardBlockClass),
			open(sessionCardBlockOpenClass,
				dot(sessionCardBlockDotClass),
				Span(Class("flex min-w-0 flex-col gap-0.5"),
					Span(g.Attr("data-session-card-title", ""), Class("line-clamp-2 break-words text-base font-medium leading-snug"), g.Text(title)),
					Span(Class("text-sm text-muted"),
						computer,
						g.If(c.Computer != "", g.Text(" · ")),
						Span(g.Attr("data-session-card-status", status), g.Text(words)),
					),
				),
			),
			info,
		)
	}
	return Span(
		g.Attr("data-session-card", status),
		g.Attr("data-session-card-form", SessionCardInline),
		Class(sessionCardInlineClass),
		open(sessionCardInlineOpenClass,
			dot(sessionCardInlineDotClass),
			// When the line is short the status words give way first, then
			// the computer, and the name last (flex-shrink weights): the name
			// is what the pill is for.
			Span(g.Attr("data-session-card-title", ""), Class("min-w-0 truncate font-medium"), g.Text(title)),
			g.If(c.Computer != "", Span(Class("min-w-0 shrink-[4] truncate text-sm text-muted"), computer)),
			Span(g.Attr("data-session-card-status", status), Class("hidden min-w-0 shrink-[8] truncate text-sm text-muted sm:inline"), g.Text(words)),
		),
		info,
	)
}

// sessionCardGrid is consecutive block cards (sessionCardItem.block) as one
// grid: a list, each card its item.
func sessionCardGrid(cards []string) string {
	var b strings.Builder
	b.WriteString(`<ul role="list" data-session-card-grid="" class="` + sessionCardGridClass + `">`)
	for _, c := range cards {
		b.WriteString(`<li class="min-w-0">` + c + `</li>`)
	}
	b.WriteString(`</ul>`)
	return b.String()
}
