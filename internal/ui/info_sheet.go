package ui

import (
	"strings"
	"unicode"
	"unicode/utf8"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE ⓘ DETAILS SHEET (the operator rule): muster is for people who are
// not engineers, so its own chrome shows no raw address, id, host:port, flag
// or command in its top layer. When a technical detail is genuinely needed —
// the tmux window a session runs in, so its owner can open it in a terminal —
// the surface says it in plain words ("on atlas") and puts an ⓘ beside them;
// the ⓘ opens this sheet, which holds the exact text and a Copy button.
//
// 🔴 ONE COMPONENT, EVERY SURFACE. Every ⓘ is InfoSheet (as a node) or
// InfoSheetHTML (as text, for a surface built as a string): a second copy is
// how one sheet ends up unreachable by keyboard or unlabelled for a screen
// reader while the others are fine.
//
// How it works, with no script of its own:
//   - The ⓘ is a <button popovertarget>: a native popover toggle. Keyboard
//     (Tab, Enter/Space) and a screen reader's activation open it, and the
//     browser exposes its expanded state; Escape and a tap outside close it
//     (popover="auto"), and so does its own Close button.
//   - The sheet is the popover: it renders in the top layer, so no card,
//     scroller or clipped header cuts it off. On a phone it is a bottom sheet
//     the width of the screen; from `sm` up it is centred — the focus history
//     dialog's own look.
//   - Copy calls window.cgCopy (the app script's), which copies the sheet's
//     own <code> text (never a second copy of it in an attribute: a long
//     code would be drawn twice) and falls back to
//     execCommand where the async clipboard is unavailable; the text is also
//     selectable in place.
//
// 🔴 IT IS A SIBLING, NEVER A CHILD, OF A LINK OR A TOGGLE. A button inside an
// <a> or a <button> is invalid HTML and its tap goes to the outer control.
// Callers put the sheet beside the control they annotate.
type InfoSheet struct {
	// ID is the sheet's element id, unique in the document; the trigger and
	// the heading take ids derived from it.
	ID string
	// Label is the trigger's accessible name ("Where this session runs"):
	// what a screen reader says for the ⓘ. Also its tooltip.
	Label string
	// Heading is the sheet's title ("Where it runs").
	Heading string
	// Lead is the plain sentence above the technical text.
	Lead string
	// Code is the exact technical text (a tmux address), drawn verbatim in
	// monospace and what Copy copies. "" draws no code row.
	Code string
	// Withheld: the code is a SETUP detail (an environment variable, a
	// command) and the viewer is not an admin — the sheet says to ask their
	// admin instead, and carries no code at all (not hidden: absent).
	// A session's own address is never withheld from its owner. Its callers
	// are the setup ⓘs (HostSettingSheet, HostDetailSheet), for a viewer who
	// is not an admin (Features.Setup).
	Withheld bool
	// Live: the code is filled in by a page script, so its row and Copy are
	// drawn even while Code is "". Its caller is the Manage servers row's
	// address ⓘ (server_switcher.go), whose address servers.js reads from
	// the browser's own list. (#839 removed the flag with its first caller,
	// the Pages Share link; this one needs it.)
	Live bool
	// WithheldText is what a withheld sheet says instead of its code; ""
	// is InfoSheetWithheldText.
	WithheldText string
	// Multiline keeps Code's line breaks (several .env lines, a whole
	// message muster handed an agent): drawn as written, in a scroller
	// bounded to half the screen so the sheet's Copy stays on it, and copied
	// as written.
	Multiline bool
	// Extra is more of the technical detail, drawn under the code: absent,
	// like the code, when the sheet is withheld.
	Extra g.Node
	// Codename is a session's codename as its notifications spell it
	// (mirror.Place.Codename: "mango:1@laptop"), drawn FIRST — above Lead and
	// Code — with its own Copy; "" draws no codename row. Set only by
	// sessionPlaceCodename, for a session's place sheet.
	Codename string
	// CodenameLead is the plain words above Codename.
	CodenameLead string
	// Mark follows the sheet's first code row (the codename's, else Code's),
	// outside the <code> so Copy never copies it: mirror.HostOfflineMark for
	// a window whose host has dropped.
	Mark string
	// Inline draws the ⓘ for a 16px text line (a header's status row): a
	// 20px-tall glyph whose 44px thumb target is its ::before, raised above a
	// title's hit area (z-20) — the Preview button's in-row shape
	// (plugin_chip.go), so the row does not grow and the title keeps its
	// width.
	Inline bool
}

// infoCodeWrap is how a code row wraps: at a space or a hyphen first, and
// inside a token only when one is wider than the row (overflow-wrap:
// anywhere). It was break-all, which broke every line at the row's last
// column, mid-word ("MUSTER_GITHUB_APP_ACCOUNTS=<lo" / "gin:id,…>": the
// v0.250.0 phone check, F4). word-break stays normal; Copy reads the <code>'s
// text, which this does not change.
const infoCodeWrap = "[overflow-wrap:anywhere]"

// SentenceStart is s with its first letter capitalised, for a sentence the
// server assembles from a lower-case fragment: a feature ⓘ sheet's reason and
// note ("the VAPID keys are unset", internal/api featureSheet) start like
// sentences (the v0.250.0 phone check, F4). Not applied to InfoSheet.Lead:
// every lead is written as a sentence, and one that starts with a host or a
// command must stay as written. A first word that is a name is kept as written:
// muster's own (lower-case wherever it appears, the brand: "muster",
// "muster's", "muster-mirror"), and an identifier — one that is not all
// lower-case ("iOS", "MUSTER_X") or holds an underscore ("attention_ask").
func SentenceStart(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 || !unicode.IsLower(r) {
		return s
	}
	word := s
	if i := strings.IndexFunc(s, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) && c != '_' && c != '-' }); i >= 0 {
		word = s[:i]
	}
	if word == "muster" || strings.HasPrefix(word, "muster-") || strings.Contains(word, "_") || strings.ToLower(word) != word {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

// InfoSheetWithheldText is what a withheld sheet says instead of its code.
const InfoSheetWithheldText = "Ask your admin for these details."

// infoIcon is the ⓘ glyph, decorative: the button's name is its label.
const infoIcon = `<svg class="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 11v5"/><path d="M12 8h.01"/></svg>`

// Node is the ⓘ trigger and its sheet, in that order.
func (s InfoSheet) Node() g.Node {
	return g.Group{s.trigger(), s.sheet()}
}

// namedOOB is what names the session in s — the trigger (its accessible name
// and tooltip) and the sheet's heading — as out-of-band swaps, for an
// in-place rename (MirrorViewRenamed). The heading alone, not the sheet: an
// open sheet stays open, its Copy row untouched.
func (s InfoSheet) namedOOB() g.Node {
	oob := hx("hx-swap-oob", "outerHTML")
	return g.Group{s.trigger(oob), s.heading(oob)}
}

// trigger is the ⓘ button; extra is an out-of-band swap's attribute.
func (s InfoSheet) trigger(extra ...g.Node) g.Node {
	icon := infoIcon
	if s.Inline {
		icon = strings.Replace(infoIcon, `class="h-5 w-5"`, `class="h-4 w-4"`, 1)
	}
	return Button(
		Type("button"),
		ID(s.ID+"-open"),
		g.Attr("popovertarget", s.ID),
		g.Attr("aria-haspopup", "dialog"),
		g.Attr("aria-controls", s.ID),
		g.Attr("aria-label", s.Label),
		g.Attr("title", s.Label),
		g.Attr("data-info-open", s.ID),
		g.Group(extra),
		g.If(!s.Inline, Class("press inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-lg text-fg2 transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus")),
		g.If(s.Inline, Class("press relative z-20 -my-0.5 inline-flex h-5 w-11 shrink-0 items-center justify-center rounded-full text-fg2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus "+
			"before:absolute before:-inset-x-1 before:top-1/2 before:h-11 before:-translate-y-1/2 before:content-['']")),
		g.Raw(icon),
	)
}

// heading is the sheet's title line (it names the dialog: aria-labelledby);
// extra is an out-of-band swap's attribute.
func (s InfoSheet) heading(extra ...g.Node) g.Node {
	return P(ID(s.ID+"-title"), g.Group(extra), Class("flex-1 text-sm font-semibold text-fg"), g.Text(s.Heading))
}

// sheet is the popover the trigger opens.
//
// data-asks-controls: inside an Asks card a tap on the sheet's text is the
// sheet's, never the card's expand toggle (ui/asks_card.go's CONTROLS);
// data-own-swipe likewise keeps a drag on it from swiping the card.
func (s InfoSheet) sheet() g.Node {
	heading := s.ID + "-title"
	var code g.Node
	switch {
	case s.Withheld:
		text := s.WithheldText
		if text == "" {
			text = InfoSheetWithheldText
		}
		code = P(Class("text-sm text-fg"), g.Attr("data-info-withheld", ""), g.Text(text))
	case s.Code != "" || s.Live:
		codeClass, rowClass := "min-w-0 flex-1 "+infoCodeWrap+" font-mono text-sm text-fg", "flex items-center gap-2 rounded-lg bg-s2 px-3 py-2"
		if s.Multiline {
			codeClass = "block max-h-[50dvh] min-w-0 flex-1 overflow-y-auto whitespace-pre-wrap " + infoCodeWrap + " font-mono text-sm text-fg"
			rowClass = "flex items-start gap-2 rounded-lg bg-s2 px-3 py-2"
		}
		code = Div(
			Class(rowClass),
			Code(Class(codeClass), g.Attr("data-info-code", ""), g.Text(s.Code)),
			g.If(s.Codename == "" && s.Mark != "", infoMark(s.Mark)),
			Button(
				Type("button"),
				g.Attr("data-info-copy", ""),
				g.Attr("onclick", "window.cgCopy && window.cgCopy(this)"),
				Class("press inline-flex min-h-[44px] shrink-0 items-center rounded-lg px-4 text-sm font-medium text-fg2 ring-1 ring-inset ring-line transition hover:bg-s2"),
				g.Text("Copy"),
			),
		)
	}
	return Div(
		ID(s.ID),
		g.Attr("popover", "auto"),
		g.Attr("role", "dialog"),
		g.Attr("aria-labelledby", heading),
		g.Attr("data-info-sheet", ""),
		g.Attr("data-asks-controls", ""),
		g.Attr("data-own-swipe", ""),
		Class("hidden [&:popover-open]:flex mx-auto mb-0 mt-auto max-h-[90dvh] w-full max-w-lg flex-col overflow-hidden rounded-t-2xl bg-s1 p-0 text-left text-fg shadow-2xl ring-1 ring-line backdrop:bg-black/60 sm:m-auto sm:rounded-2xl"),
		Div(
			Class("flex items-center gap-2 border-b border-line px-4 py-2"),
			// Not a heading element: the sheet sits inside cards and lists
			// whose outline is theirs; the dialog is named by it
			// (aria-labelledby) all the same.
			s.heading(),
			Button(
				Type("button"),
				g.Attr("popovertarget", s.ID),
				g.Attr("popovertargetaction", "hide"),
				g.Attr("aria-label", "Close"),
				Class("press inline-flex h-11 w-11 items-center justify-center rounded-lg text-muted transition hover:bg-s2 hover:text-fg"),
				g.Raw(`<svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 6 6 18M6 6l12 12"/></svg>`),
			),
		),
		Div(
			Class("flex min-h-0 flex-col gap-3 overflow-y-auto px-4 py-3"),
			s.codenameRow(),
			g.If(s.Lead != "", P(Class("text-sm text-fg2"), g.Text(s.Lead))),
			code,
			g.If(!s.Withheld && s.Extra != nil, s.Extra),
		),
	)
}

// codenameRow is the sheet's codename (Codename) under its words, with its own
// Copy, nil for none. It is the sheet's FIRST row and its largest text: what
// the owner reads to tell which session this is. Its Copy is not
// data-info-copy (that is the code row's: cgCopy copies [data-info-code]); it
// carries data-info-copy-codename, and cgCopy copies the sheet's
// [data-info-codename] for it — the codename is never drawn a second time in
// an attribute either.
func (s InfoSheet) codenameRow() g.Node {
	if s.Codename == "" || s.Withheld {
		return nil
	}
	return Div(
		Class("flex flex-col gap-1"),
		g.If(s.CodenameLead != "", P(Class("text-sm text-fg2"), g.Text(s.CodenameLead))),
		Div(
			Class("flex items-center gap-2 rounded-lg bg-s2 px-3 py-2"),
			Code(Class("min-w-0 flex-1 "+infoCodeWrap+" font-mono text-base font-semibold text-fg"), g.Attr("data-info-codename", ""), g.Text(s.Codename)),
			g.If(s.Mark != "", infoMark(s.Mark)),
			Button(
				Type("button"),
				g.Attr("data-info-copy-codename", ""),
				g.Attr("aria-label", "Copy codename"),
				g.Attr("onclick", "window.cgCopy && window.cgCopy(this)"),
				Class("press inline-flex min-h-[44px] shrink-0 items-center rounded-lg px-4 text-sm font-medium text-fg2 ring-1 ring-inset ring-line transition hover:bg-s2"),
				g.Text("Copy"),
			),
		),
	)
}

// infoMark is a code row's mark (InfoSheet.Mark), beside the code, not in it.
func infoMark(mark string) g.Node {
	return Span(g.Attr("data-info-mark", ""), Class("shrink-0 text-sm text-muted"), g.Text(strings.TrimSpace(mark)))
}

// InfoSheetHTML is s.Node() as HTML, for a surface built as a string.
func InfoSheetHTML(s InfoSheet) string {
	var b strings.Builder
	_ = s.Node().Render(&b)
	return b.String()
}

// SessionPlaceSheet is THE ⓘ of a mirrored session's place: id is the sheet's
// id (unique in its document), name the session's name as the surface shows
// it, ALREADY PLAINED by the caller — never plained again here (the title
// rule is applied once; internal/textplain's sink ledger) — (in the ⓘ's
// accessible name, so a screen reader moving between cards
// hears whose place each one is: "Where Billing migration runs"; "" for "this
// session"), at the window's place (mirror.SessionView.Place: the computer it
// runs on, at.Host, and the codename sessionPlaceCodename leads the sheet
// with) and where its exact tmux target ("tmux fern:1 @ atlas"), copied whole.
// Callers draw it only when they hold an address.
//
// 🔴 THE SHEET IS HEADED BY THE SESSION'S NAME (sessionPlaceHeading), not by
// "Where it runs" (an operator report: tapping the icon showed only the
// session's tmux name, not the readable stable name shown elsewhere). The
// sheet's only other words were the lead and the tmux address, so the ⓘ — the
// header's one icon that opens something about the session — showed the
// session as "tmux fern:1 @ atlas" and nothing else. The name now heads it; the
// address stays under it, the technical detail the ⓘ exists to hold.
//
// Never withheld: a session's own address is its owner's to see.
func SessionPlaceSheet(id, name string, at mirror.Place, where string) InfoSheet {
	lead := "This session runs in a tmux window"
	if at.Host != "" {
		lead += " on " + at.Host
	}
	lead += ". To open it in a terminal on that computer, use this address:"
	label := "Where this session runs"
	if name != "" {
		label = "Where " + name + " runs"
	}
	s := InfoSheet{ID: id, Label: label, Heading: sessionPlaceHeading(name), Lead: lead, Code: where}
	sessionPlaceCodename(&s, at)
	return s
}

// sessionPlaceCodename leads session place sheet s with the window's CODENAME
// as its notifications spell it (an operator report: the ⓘ showed only the
// raw tmux target, so its owner could not tell which session a push about
// "mango:1@laptop" was). ONE RULE FOR EVERY PLACE SHEET — SessionPlaceSheet
// (the Rendered view header's, every Asks card's) and the chief chat's
// session cards (sessionCardInfo) — and the codename is mirror.Place.Codename,
// the rule a push title's front is spelled by, so the two cannot drift:
//
//   - a LABELLED window (mirror.Place.Labelled): its codename first
//     ("mango:1@laptop", with its own Copy), the tmux address under it as
//     before — the line for opening it in a terminal;
//   - an UNLABELLED window: its codename IS its tmux address ("main:1@laptop";
//     a push's codename-first title says it alone, with no " · tmux …", for
//     the same reason: internal/api codenamePlace), so the sheet does not say
//     it twice. No codename row: the lead says notifications call it by its
//     tmux address, and the one address row stays the Copy target;
//   - a window whose host has dropped: mirror.HostOfflineMark beside the
//     sheet's first row (codenamePlace carries the same mark);
//   - no window (at's zero value: an agent's card): s unchanged.
func sessionPlaceCodename(s *InfoSheet, at mirror.Place) {
	codename := at.Codename()
	if codename == "" {
		return
	}
	if at.Offline {
		s.Mark = mirror.HostOfflineMark
	}
	if !at.Labelled() {
		s.Lead = sessionPlaceUnlabelledLead + " " + s.Lead
		return
	}
	s.Codename, s.CodenameLead = codename, sessionPlaceCodenameLead
}

// The place sheet's words about the codename (sessionPlaceCodename).
const (
	sessionPlaceCodenameLead   = "Its codename, as notifications show it:"
	sessionPlaceUnlabelledLead = "Notifications call it by its tmux address."
)

// mirrorPlaceSheet is the Rendered view header's ⓘ (mirrorPlaceInfo) as v
// names it — false when v has no address (a team host's session), which
// draws none. The page and a rename's in-place answer (MirrorViewRenamed)
// both build it here. Its place is v.PlaceAt (its host v.Host when the view
// set none).
func mirrorPlaceSheet(v MirrorViewView) (InfoSheet, bool) {
	if v.PlaceAddress == "" {
		return InfoSheet{}, false
	}
	at := v.PlaceAt
	if at.Host == "" {
		at.Host = v.Host
	}
	s := SessionPlaceSheet(MirrorPlaceSheetID, mirrorViewName(v), at, v.PlaceAddress)
	s.Inline = true
	return s, true
}

// sessionPlaceHeading is a session's place sheet's title: the session's name
// as its surface already shows it (plained by the caller), else — a surface
// that has none — "Where it runs". ONE rule for every place sheet
// (SessionPlaceSheet, the chief chat's session cards: sessionCardHTML).
func sessionPlaceHeading(name string) string {
	if name == "" {
		return sessionPlaceHeadingUnnamed
	}
	return name
}

// sessionPlaceHeadingUnnamed is a place sheet's title when its surface has no
// name for the session.
const sessionPlaceHeadingUnnamed = "Where it runs"
