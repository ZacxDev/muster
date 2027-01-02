// Package askdrive types an answer into Claude Code's own AskUserQuestion
// picker, the way a person would — one key at a time, READING THE PANE before
// and after every key — so a question asked in a mirrored session can be
// answered from muster while the terminal shows its picker too.
//
// It is the host half of "answered in both places": the picker is on screen at
// once (no hook holds it), muster shows the same question, and whichever is
// answered first wins. So nothing here may type into a picker that is not the
// one it expects, in the state it expects:
//
//   - before the first key it requires the picker UNTOUCHED (the first question,
//     nothing chosen, the cursor on the first row) and every question's text and
//     options to match what muster was asked — or, continuing an answer an
//     earlier drive of muster's stopped part way through (DriveFrom), exactly
//     the screen that drive's own keys left;
//   - before EVERY key it re-reads the pane and requires the state the previous
//     key was meant to produce — a person answering in the terminal meanwhile
//     closes or changes the picker, and the driver stops without a key. It
//     reads it TWICE, Options.Steady apart, and requires the same screen both
//     times: a key someone typed that the CLI has not drawn yet shows up in the
//     second look (Claude Code's redraw lag is measured below);
//   - right before every key, when the pane can tell (Activity), it reads
//     when the terminal last had input (muster's own pasted keys do not
//     count); if a key from then might not be drawn by its second look, it
//     waits until it would be and looks again. Input that changed nothing —
//     a focus event, the mouse — does not stop it; a key that changed the
//     picker does;
//   - after every key it waits for the screen that key must produce; anything
//     else stops it.
//
// It never sends the final key (the submit) unless the screen shows exactly the
// answers it was asked to give — the review screen when there is one — so a
// stopped drive leaves at most an unsubmitted, partly filled picker, never a
// half answer.
//
// The picker's behaviour is MEASURED, Claude Code 2.1.289 (the PR's gate):
//
//   - redraw lag, key pasted to screen changed (capture-pane every 2 ms, an
//     80x23 pane): idle, median 8–9 ms and at most 19 ms over 55 keys; with
//     every core of a 24-core host busy, median 14 ms and at most 72 ms over 40
//     keys. Options.Steady (250 ms) is over three times the worst of those;
//
//   - single-select: a digit chooses its option; it answers the question (and
//     submits a one-question ask, which has no review screen);
//
//   - multi-select: a digit toggles its option and leaves the cursor where it
//     was; the rows are the options, the "Type something" row, then "Next"
//     (or "Submit" on a one-question ask), reached with Down and taken with
//     Enter;
//
//   - the "Type something" row (option k+1): on a single-select question its
//     digit focuses it for typing; on a multi-select question Down moves onto
//     it; typed text is the answer (and checks it, multi-select); in that row
//     digits and letters are TEXT;
//
//   - an ask with several questions (or a multi-select one) ends on a review
//     screen listing every "question → answer"; "1" submits it;
//
//   - LONG TEXT (measured 2.1.289, synthetic text at 80, 100 and 120
//     columns: testdata/long-*): a question over 80 characters is drawn
//     inside a box, "│ " down its left edge (on the review screen " │ ● …"),
//     wrapped inside it when it does not fit the line — and on ONE line, the
//     bar and no right edge, when it does (a wide pane; gutterOver,
//     testdata/boxrule-*, oneline-*);
//     a long label, and a long answer typed into the "Type something" row,
//     wrap onto the row's further lines at its label's column — the answer
//     is never truncated or scrolled within the row (650+ characters drawn in
//     full), and a word longer than a line breaks mid-word; a picker taller
//     than the pane loses its TOP (header and question) off the screen.
//     Parse takes the box off and keeps each text's lines, and where each
//     ends on screen; Match reads them back together (wrapEq): a line break
//     stands for a space, or — only after a line that fills the pane, where
//     the CLI breaks a word — for a space or none.
//
// RE-MEASURED, Claude Code 2.1.353 (synthetic text in a private tmux server,
// 51, 80, 100, 120 and 160 columns: testdata/*-2.1.353). Its picker is drawn
// differently in every line (Layout353), so a 2.1.289 reading saw no picker
// at all; Parse reads both, each by its own rules (layouts), and the drive
// plans for the one on screen (PlanFor). What changed, and what did not:
//
//   - the header is "  Ask · Color" (one question) or a tab bar "  Ask
//     Color ✔   Pets   Name   Submit" (✔: answered; the current tab is shown
//     in reverse video only, which a plain capture does not carry), not ☐/☒
//     tabs; the question, its rows and the footer are indented two columns
//     ("  ❯ 1. Red", descriptions at column 7, 11 under a checkbox); the
//     "Type something" row reads "Type something else"; there is no rule and
//     no "Chat about this" row under the options; the footer is lowercase,
//     its hints depending on the state and the width ("↑/↓ to navigate ·
//     enter to select · esc to cancel"; "←/→ to switch" with a tab bar;
//     "space to toggle" on a multi-select option; "enter to submit/confirm ·
//     ctrl+g to edit in Nvim" in the text row; at 51 columns "↑/↓ to
//     navigate" is dropped, and the footer wraps; at 30 it is "esc to cancel"
//     alone);
//   - a tab bar wider than the pane is WRAPPED by the CLI at a tab's edge,
//     each further line three columns in (four 10- to 12-character headers at
//     30, 40, 45, 51, 60 and 72 columns: testdata/tabwrap-*); a header may
//     hold a colon ("Step 1: DB"), which the review draws "  Step 1: DB:
//     Beta" — the answer column is two spaces past the longest header's
//     colon, so the item splits at the first colon two spaces follow;
//   - the picker's header is always below the screen's last rule; the input
//     box lies between two, and a picker quoted into it has the picker's own
//     indent (testdata/not-picker-quote-in-box-100), so only a header below
//     the last rule is a picker's (headerAt);
//   - the REVIEW lists "  Color:  Blue" by HEADER (each answer in one
//     column, a long one wrapped to it), no question text and no "Review
//     your answers"; its rows are "  ❯ 1. Submit answers" / "    2. Cancel",
//     with the footer under them; "1" submits it (unchanged);
//   - a ONE-QUESTION MULTI-SELECT ask has NO review: Enter on its Submit row
//     submits it (on 2.1.289 it opened the review). Several questions still
//     end on the review; the last one's row reads "Next";
//   - a full line ends three columns short of the pane's edge, not one (a
//     text row's mid-word break in column 77 of 80, 97 of 100, 117 of 120;
//     the review's in 78 of 80, 118 of 120: layoutRules.edge);
//   - a picker taller than the pane shows its bottom with " ↑ N more lines"
//     over the footer; a titled session draws its title's rule under the
//     footer; the permission prompt is indented one column (" ❯ 1. Yes",
//     " tab to amend · … · esc to cancel"), so it reads as no picker;
//   - unchanged: a digit chooses (single-select) or toggles and leaves the
//     cursor (multi-select; on the Next/Submit row a digit does nothing);
//     Down/Up move a row, Up from Next/Submit to the "Type something" row
//     while it is empty (in a row holding typed text over several lines, Up
//     moves within the text first); the "Type something" row's digit focuses
//     it and typed text is the answer (and ticks it, multi-select); the
//     80-character boxing rule (gutterOver: 80 bare, 81 and 114 boxed on one
//     line at 160 columns); a long label and a long typed answer wrap at
//     their label's column, never truncated; ONE Escape dismisses the ask
//     from a question or the review (the CLI records it declined, and puts
//     any text typed into the picker in its prompt box, unsent: muster's
//     dismissal then says so, and clears nothing — it cannot tell its own
//     text from a person's draft);
//   - redraw lag, idle in name only (a host whose load average was about 28
//     on 8 cores): median 6.5 ms and at most 26 ms over 50 keys in a 100x40
//     pane, median 4.4 ms and at most 9 ms over 50 keys at 80x23 — under
//     Options.Steady as before;
//   - NOT measured: previews and notes — 2.1.353's AskUserQuestion offers no
//     `preview` field (its option schema is label and description only), so
//     the preview reading stays 2.1.289's; the redraw lag with every core
//     busy; a review taller than the pane.
package askdrive

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Kind is what the pane shows.
type Kind int

const (
	// None: no picker (it was answered, cancelled, or was never there).
	None Kind = iota
	// Question: one question's options.
	Question
	// Review: the review screen of a multi-question (or multi-select) ask.
	Review
	// Unknown: something that looks like the picker (its footer's words, or
	// the review's Submit row) that does not parse as either screen — the
	// CLI's layout has probably changed (ErrUnrecognised).
	Unknown
	// Clipped: the BOTTOM of a picker — its footer (or the review's Submit
	// and Cancel rows) under numbered rows — whose header is not on screen: a
	// picker taller than the pane, its top scrolled off (measured 2.1.289: a
	// long typed answer in an 80x20 pane; 2.1.353 draws " ↑ N more lines"
	// over its footer). Which question it is, and what the
	// rows above say, cannot be read, so nothing may be typed into it; it is
	// never what a key should produce (ErrUnreadable).
	Clipped
)

// Row is one numbered row of a question screen.
type Row struct {
	Num int
	// Label is the row's text: an option's label, or the "Type something" row's
	// placeholder or typed text.
	Label string
	// Box is "" for a single-select row, else "[ ]" / "[✔]".
	Box    string
	Cursor bool
	// More is the row's further lines, trimmed, in order: the rest of a label
	// (or of typed text) the CLI wrapped, then the option's description. The
	// screen does not say where the one ends and the other begins; Match
	// decides it against the label it expects (labelMatch). The "Type
	// something" row has no description, so all of its More is typed text.
	More []string
	// Ends is, for the Label line and then each More line, the screen column
	// its text ends in: whether the line is FULL (fullLines), the one place
	// the CLI breaks a word.
	Ends []int
}

// Tab is one question's tab in a multi-question header.
type Tab struct {
	Header   string
	Answered bool
}

// ReviewItem is one "question → answer" of the review screen: each is its
// screen lines joined by "\n" (a long one is wrapped, and its question boxed —
// see Screen.Question), so where the CLI wrapped it is kept.
type ReviewItem struct {
	// Question is "" on 2.1.353, whose review names each question by its
	// Header instead ("" on 2.1.289).
	Question string
	Header   string
	Answer   string
	// QuestionEnds and AnswerEnds are, per line of each, the screen column
	// its text ends in (Row.Ends).
	QuestionEnds []int
	AnswerEnds   []int
}

// Screen is the picker as the pane shows it.
type Screen struct {
	Kind Kind
	// Layout is which Claude Code's picker the screen is drawn as.
	Layout Layout
	// Tabs are the question tabs (the header line), in order; Current is the
	// index of the one shown (Question), -1 when no tab is marked current.
	Tabs []Tab
	// Question is the shown question's text: its screen lines, the box border
	// and its padding stripped, joined by "\n" — the CLI draws a question over
	// 80 characters inside a box ("│ " down its left edge, measured 2.1.289:
	// gutterOver) and wraps one too long for the line, and where it wrapped is
	// kept so Match can tell a wrap from the text
	// (wrapEq).
	Question string
	// QuestionEnds is, per line of Question, the screen column its text ends
	// in (Row.Ends).
	QuestionEnds []int
	// Width is the pane's width in columns: the picker's rule, a line of "─"
	// drawn across the whole pane (the widest one on the capture). 0 when
	// there is none, and then no line is full (fullLines).
	Width int
	// Rows are the numbered rows: above the "Chat about this" separator
	// (2.1.289), above the footer (2.1.353).
	Rows []Row
	// Nav is the "Next"/"Submit" row's text ("" when there is none), and
	// NavCursor whether the cursor is on it.
	Nav       string
	NavCursor bool
	// Review is the review screen's items, and ReviewCursor the numbered row
	// the cursor is on there (1 = Submit answers).
	Review       []ReviewItem
	ReviewCursor int
	// PreviewCol is, on a question drawn with previews (the package doc), the
	// screen column the preview box starts in: every row line was cut there.
	// 0: no preview box.
	PreviewCol int
	// Notes is a preview question's notes line, as drawn under the box (from
	// PreviewCol, trimmed; "" when there is none): NotesUntouched when nobody
	// has added a note. NoteEditing says the footer offers "ctrl+g to edit":
	// the notes line is being typed into (measured 2.1.289: n opens it, keys —
	// digits too — then go INTO the note, and Escape leaves it, the note
	// kept).
	Notes       string
	NoteEditing bool
}

// NotesUntouched is a preview question's notes line while it has no note.
const NotesUntouched = "Notes: press n to add notes"

// Layout is which Claude Code's picker a screen is drawn as: the two differ
// in every line but the rule, and in one key (Plan). Parse tells them apart by
// the footer, and reads each by its own rules (layouts) — the same Screen.
type Layout int

const (
	// Layout289: Claude Code 2.1.289 (the package doc). The header is the
	// question tabs' ☐/☒ boxes ("←  ☐ Color  ☒ Pets  ✔ Submit  →", or
	// " ☐ Color"); the question, its rows and the review from column 0; a rule
	// and "Chat about this" under the rows; the footer "Enter to select · …";
	// the review lists "● question" / "→ answer".
	Layout289 Layout = iota
	// Layout353: Claude Code 2.1.353 (the package doc). The header is
	// "  Ask · Color" (one question) or a tab bar "  Ask  Color ✔   Pets
	// Submit" (✔: answered — which tab is current is drawn in reverse video
	// only, so it cannot be read off a plain capture); everything indented two
	// columns ("  ❯ 1. …"); no rule and no "Chat about this"; "Type something
	// else"; a lowercase footer ("  ↑/↓ to navigate · enter to select · esc to
	// cancel", its hints varying with the state and the width); the review
	// lists "  Header:  answer", by HEADER, not question.
	Layout353
)

// layoutRules are what differs between the layouts in how one line reads.
type layoutRules struct {
	// row is a numbered row (an option, the "Type something" row, a review's
	// Submit/Cancel): the cursor, the number, a multi-select box, the text.
	row *regexp.Regexp
	// nav is a multi-select question's "Next"/"Submit" row.
	nav *regexp.Regexp
	// footer is the first line of a question's (2.1.353: and the review's)
	// footer, which may wrap onto further lines.
	footer *regexp.Regexp
	// edge is how many columns short of the pane's last a FULL line can end
	// (fullLines, Screen.textWidth): 1 on 2.1.289 (a text row's mid-word
	// break ends in column 79 of 80, the review's in 80), 3 on 2.1.353 (a text
	// row's in 77 of 80, 97 of 100 and 117 of 120; the review's in 78 of 80
	// and 118 of 120).
	edge int
}

// layouts is each Layout's rules: the one place a line's shape is said.
var layouts = [...]layoutRules{
	Layout289: {
		row:    regexp.MustCompile(`^(❯| ) (\d+)\. (?:\[(✔| )\] )?(.*?)\s*$`),
		nav:    regexp.MustCompile(`^(❯| ) {4}(Next|Submit)\s*$`),
		footer: regexp.MustCompile(`^Enter to select · `),
		edge:   1,
	},
	Layout353: {
		row: regexp.MustCompile(`^  (❯| ) (\d+)\. (?:\[(✔| )\] )?(.*?)\s*$`),
		nav: regexp.MustCompile(`^  (❯| ) {4}(Next|Submit)\s*$`),
		// Each hint the CLI was measured drawing first: "↑/↓ to navigate"
		// (wide), "←/→ to switch" (a tab bar, narrow), "enter to …" or "space
		// to toggle" (narrow) — then " · " and more, "esc to cancel" last. A
		// permission prompt's footer is indented one column and starts "tab to
		// amend": not this.
		// At 30 columns the footer is "esc to cancel" alone (tabwrap-q1-30).
		footer: regexp.MustCompile(`^  (?:(?:↑/↓ to navigate|←/→ to switch|enter to [a-z]+|space to toggle) · |esc to cancel\s*$)`),
		edge:   3,
	},
}

var (
	// "←  ☐ Color  ☒ Pets  ✔ Submit  →" or, one single-select question, " ☐ Color".
	tabsRE = regexp.MustCompile(`^\s*(?:←\s+)?((?:[☐☒] .+?\s{2,})*[☐☒] .+?)(?:\s+✔ Submit\s+→)?\s*$`)
	tabRE  = regexp.MustCompile(`([☐☒]) (.+?)(?:\s{2,}|$)`)
	// 2.1.353's header: "  Ask · Color" (one question), or the tab bar
	// "  Ask  Color ✔   Pets   Name   Submit".
	// A tab bar wider than the pane is wrapped by the CLI at a tab's edge,
	// each further line three columns in ("   Step 1: DB   Release plan
	// Submit": testdata/tabwrap-*): askTabStartRE starts it, askTabMoreRE
	// continues it, and askTabsRE reads the lines joined.
	askOneRE      = regexp.MustCompile(`^  Ask · (\S.*?)\s*$`)
	askTabsRE     = regexp.MustCompile(`^  Ask  (\S.*?)\s{2,}Submit\s*$`)
	askTabStartRE = regexp.MustCompile(`^  Ask  \S`)
	askTabMoreRE  = regexp.MustCompile(`^   (\S.*?)\s*$`)
	sepRE         = regexp.MustCompile(`^─{10,}\s*$`)
	// A session's title set into a rule ("──── widget-check ─"): 2.1.353
	// draws it at the bottom of the pane, UNDER the picker's footer, in a
	// titled session — with blank lines between when the pane is taller than
	// the picker (testdata/titled-q3-80x23-2.1.353).
	titleRuleRE = regexp.MustCompile(`^─{3,} \S.*\s─+\s*$`)
	// A review item's question, boxed when long (" │ ● …", its further lines
	// " │   …"); its answer, wrapped when long ("   → …", then "   …").
	reviewQ    = regexp.MustCompile(`^ (?:[│┃] )?● (.*?)\s*$`)
	reviewA    = regexp.MustCompile(`^ (?:[│┃] )?  → (.*?)\s*$`)
	reviewMore = regexp.MustCompile(`^ (?:[│┃] )?  (\S.*?)\s*$`)
	// 2.1.353's review item: "  Color:  Blue", the answers in one column
	// (each header's colon padded to the longest's, so TWO spaces or more
	// follow it), a long answer's further lines starting in that column. A
	// header may hold a colon of its own: "  Step 1: DB:    Beta"
	// (testdata/colon-review-100) splits at the first colon two spaces follow.
	reviewItemRE = regexp.MustCompile(`^  (\S.*?:) {2,}(\S.*?)\s*$`)
	chatRE       = regexp.MustCompile(`^  \d+\. Chat about this\s*$`)
	// 2.1.353's line under a picker taller than the pane, its top cut off
	// (measured: " ↑ 4 more lines", above the footer).
	moreAboveRE = regexp.MustCompile(`^ ↑ \d+ more lines?\s*$`)
)

func trimRight(s string) string { return strings.TrimRight(s, " \t") }

// Parse reads the picker from a pane capture (tmux capture-pane -p -J). The
// picker is the bottom of the screen: its header line is the LAST header line
// above a footer ("Enter to select · …"; 2.1.353: "  ↑/↓ to navigate · …")
// or a 2.1.289 review screen's Submit row. Anything that does not parse as
// one of the two screens is None.
func Parse(capture string) Screen {
	s := parse(capture)
	if s.Kind == None && looksLikeAPicker(capture) {
		s.Kind = Unknown
	}
	return s
}

// screenLines is capture's lines, right-trimmed, and the index of its bottom
// line: the last non-empty one that is not a titled rule (titleRuleRE: in a
// titled session 2.1.353 draws one under the picker, blank lines between).
// -1: nothing on screen.
func screenLines(capture string) ([]string, int) {
	lines := strings.Split(strings.ReplaceAll(capture, "\r", ""), "\n")
	for i := range lines {
		lines[i] = trimRight(lines[i])
	}
	last := len(lines) - 1
	for last >= 0 && (lines[last] == "" || titleRuleRE.MatchString(lines[last])) {
		last--
	}
	return lines, last
}

// footerAt is where a picker's footer starts in lines, and its layout: it is
// looked for in the bottom three lines (last: the bottom, screenLines) — the
// footer may wrap (the CLI wraps it itself on a narrow pane: "… Esc to" /
// "cancel"). -1 when there is none.
func footerAt(lines []string, last int) (int, Layout) {
	for i := last; i >= 0 && i >= last-2; i-- {
		for lay, r := range layouts {
			if r.footer.MatchString(lines[i]) {
				return i, Layout(lay)
			}
		}
	}
	return -1, Layout289
}

// headerAt reports whether lines[i] starts a picker's header in layout lay,
// and returns the header as one line (a wrapped 2.1.353 tab bar joined) and
// the index of its last line.
//
// 🔴 2.1.353: ONLY BELOW THE SCREEN'S LAST RULE (lastRule: its index, -1 for
// none). The picker draws its header under its own top rule, with no plain
// rule below; Claude Code's input box lies BETWEEN two rules, and a picker
// quoted into it has the picker's indent, line for line
// (testdata/not-picker-quote-in-box-100-2.1.353) — read as a picker, the
// prompt's Enter would be withheld and an Escape sent into Claude Code.
func headerAt(lines []string, i, lastRule int, lay Layout) (string, int, bool) {
	l := lines[i]
	if lay == Layout289 {
		return l, i, strings.ContainsAny(l, "☐☒") && tabsRE.MatchString(l)
	}
	if i <= lastRule {
		return "", i, false
	}
	if askOneRE.MatchString(l) {
		return l, i, true
	}
	if !askTabStartRE.MatchString(l) {
		return "", i, false
	}
	end := i
	for !askTabsRE.MatchString(l) && end+1 < len(lines) && end-i < 8 {
		m := askTabMoreRE.FindStringSubmatch(lines[end+1])
		if m == nil {
			break
		}
		l, end = trimRight(l)+"   "+m[1], end+1
	}
	return l, end, askTabsRE.MatchString(l)
}

// lastRuleOf is the index of the last plain rule in lines (sepRE), -1 for
// none.
func lastRuleOf(lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if sepRE.MatchString(lines[i]) {
			return i
		}
	}
	return -1
}

// looseFooter reports whether one of the bottom three lines (last: the
// bottom, screenLines) still reads like a footer of layout lay — more
// loosely than its footer rule, so that a footer the CLI has reworded makes
// a picker it otherwise draws Unknown (unrecognised), not None: 2.1.289's
// starts "Enter to select"; 2.1.353's is two columns in and ends "esc to
// cancel" (wrapped: "… esc" / "to cancel").
func looseFooter(lines []string, last int, lay Layout) bool {
	for i := last; i >= 0 && i >= last-2; i-- {
		t := strings.TrimSpace(lines[i])
		switch {
		case lay == Layout289 && strings.HasPrefix(t, "Enter to select"):
			return true
		case lay == Layout353 && strings.HasPrefix(lines[i], "  ") && (strings.HasSuffix(t, "esc to cancel") || t == "to cancel" || t == "cancel"):
			return true
		}
	}
	return false
}

// looksLikeAPicker reports whether capture carries the AskUserQuestion
// picker's STRUCTURE, not merely its words: 2.1.289's question tabs' ☐/☒
// boxes and, among the bottom three lines, one starting "Enter to select";
// or a 2.1.353 header ("  Ask · …" or its tab bar) below the screen's last
// rule (headerAt) and, among the bottom three lines, one ending "esc to
// cancel" two columns in (looseFooter); or 2.1.289's review screen (a
// "Review your answers" line and a "Submit answers" row). A permission prompt
// ends "Esc to cancel · …" (2.1.353: " tab to amend · … · esc to cancel",
// one column in, no header) and prose can quote "Enter to select" (or draw ☐
// boxes) — neither is a picker muster failed to read.
func looksLikeAPicker(capture string) bool {
	lines, last := screenLines(capture)
	if last < 0 {
		return false
	}
	lastRule := lastRuleOf(lines)
	for i, l := range lines[:last+1] {
		if strings.ContainsAny(l, "☐☒") && looseFooter(lines, last, Layout289) {
			return true
		}
		if _, _, ok := headerAt(lines, i, lastRule, Layout353); ok && looseFooter(lines, last, Layout353) {
			return true
		}
	}
	review, submit := false, false
	for _, l := range lines[:last+1] {
		t := strings.TrimSpace(l)
		if t == "Review your answers" {
			review = true
		}
		if strings.HasSuffix(t, "Submit answers") {
			submit = true
		}
	}
	return review && submit
}

// isReview353 reports whether body (a 2.1.353 screen between its header and
// its footer) is the review screen: its last two lines are the rows "1.
// Submit answers" and "2. Cancel" — on a question screen the last numbered
// row is "Type something else" (or the Next/Submit row under it).
func isReview353(body []string) bool {
	var rows []string
	for _, l := range body {
		if strings.TrimSpace(l) != "" {
			rows = append(rows, l)
		}
	}
	if len(rows) < 2 {
		return false
	}
	a := layouts[Layout353].row.FindStringSubmatch(rows[len(rows)-2])
	b := layouts[Layout353].row.FindStringSubmatch(rows[len(rows)-1])
	return a != nil && b != nil && a[2] == "1" && a[3] == "" && a[4] == "Submit answers" && b[2] == "2" && b[3] == "" && b[4] == "Cancel"
}

func parse(capture string) Screen {
	lines, last := screenLines(capture)
	if last < 0 {
		return Screen{}
	}
	// A question screen ends with its footer; a 2.1.289 review screen with
	// "2. Cancel" under "1. Submit answers", a 2.1.353 one with its footer.
	review := false
	footer, lay := footerAt(lines, last)
	editing := false
	switch {
	case footer >= 0:
		editing = strings.Contains(strings.Join(lines[footer:min(len(lines), footer+3)], " "), "ctrl+g to edit")
		last = footer
	case last >= 1 && strings.TrimSpace(lines[last]) == "2. Cancel" && strings.HasSuffix(strings.TrimSpace(lines[last-1]), "1. Submit answers"):
		review = true
	default:
		return Screen{}
	}
	rule := layouts[lay]
	lastRule := lastRuleOf(lines)
	// The header: the last header line above the bottom.
	head, headEnd, header := -1, -1, ""
	for i := last; i >= 0; i-- {
		if h, end, ok := headerAt(lines, i, lastRule, lay); ok {
			head, headEnd, header = i, end, h
			break
		}
	}
	if head < 0 {
		if clipped(lines[:last+1], review, lay) {
			return Screen{Kind: Clipped, Layout: lay}
		}
		return Screen{}
	}
	s := Screen{Layout: lay}
	s.Width = ruleWidth(lines)
	body := lines[headEnd+1 : last+1]
	if lay == Layout353 {
		h := header
		if m := askOneRE.FindStringSubmatch(h); m != nil {
			s.Tabs = []Tab{{Header: m[1]}}
		} else {
			for _, t := range regexp.MustCompile(`\s{2,}`).Split(askTabsRE.FindStringSubmatch(h)[1], -1) {
				hd, done := strings.CutSuffix(t, " ✔")
				s.Tabs = append(s.Tabs, Tab{Header: strings.TrimSpace(hd), Answered: done})
			}
		}
		// The footer is not part of the body: there is no rule above it.
		body = lines[headEnd+1 : last]
		review = isReview353(body)
	} else {
		for _, m := range tabRE.FindAllStringSubmatch(tabsRE.FindStringSubmatch(lines[head])[1], -1) {
			s.Tabs = append(s.Tabs, Tab{Header: strings.TrimSpace(m[2]), Answered: m[1] == "☒"})
		}
	}
	if review {
		if lay == Layout353 {
			return parseReview353(s, body)
		}
		return parseReview(s, body)
	}
	s.Kind = Question
	i := 0
	var q []string
	for ; i < len(body); i++ {
		if rule.row.MatchString(body[i]) {
			break
		}
		if sepRE.MatchString(body[i]) {
			return Screen{} // no option rows above the separator
		}
		if strings.TrimSpace(body[i]) != "" {
			q = append(q, body[i])
		}
	}
	qtext, qends := unbox(q)
	s.Question, s.QuestionEnds = strings.Join(qtext, "\n"), qends
	if col := previewCol(body[i:], lay); col > 0 {
		s.PreviewCol, s.NoteEditing = col, editing
		for j := i; j < len(body) && !sepRE.MatchString(body[j]); j++ {
			if r := []rune(body[j]); len(r) > col {
				// The notes line is the box's column's, not a row's: kept
				// before the cut, so a note someone saved is not cut away.
				if right := strings.TrimSpace(string(r[col:])); strings.HasPrefix(right, "Notes:") {
					s.Notes = right
				}
				body[j] = trimRight(string(r[:col]))
			}
		}
	}
	for ; i < len(body); i++ {
		l := body[i]
		if sepRE.MatchString(l) {
			break // 2.1.289: "Chat about this" and the footer are below it
		}
		if m := rule.nav.FindStringSubmatch(l); m != nil {
			s.Nav, s.NavCursor = m[2], m[1] == "❯"
			continue
		}
		m := rule.row.FindStringSubmatch(l)
		if m == nil {
			// A row's further line: its wrapped label or typed text, or its
			// description.
			if t := strings.TrimSpace(l); t != "" && len(s.Rows) > 0 {
				r := &s.Rows[len(s.Rows)-1]
				r.More = append(r.More, t)
				r.Ends = append(r.Ends, cols(l))
			}
			continue
		}
		n, _ := strconv.Atoi(m[2])
		r := Row{Num: n, Label: m[4], Cursor: m[1] == "❯", Ends: []int{cols(l)}}
		if m[3] != "" {
			r.Box = "[" + m[3] + "]"
		}
		s.Rows = append(s.Rows, r)
	}
	if len(s.Rows) == 0 {
		return Screen{}
	}
	return s
}

// previewTopRE is a preview box's top edge, from its first column to the
// end of the line.
var previewTopRE = regexp.MustCompile(`^┌─+┐\s*$`)

// previewCol is the screen column of the preview box drawn beside a
// question's rows (lines: the rows down to the separator, and below), 0 when
// there is none: the box's top edge on a numbered row's line, after at least
// two columns of white space (the CLI's gutter; a label is never cut). lay's
// rows (measured on 2.1.289 only: 2.1.353 offers no previews).
func previewCol(lines []string, lay Layout) int {
	for _, l := range lines {
		if sepRE.MatchString(l) {
			return 0
		}
		if !layouts[lay].row.MatchString(l) {
			continue
		}
		at := strings.Index(l, "┌")
		if at < 0 {
			return 0 // the box's top is on the first row's line, or there is none
		}
		if !previewTopRE.MatchString(l[at:]) || !strings.HasSuffix(l[:at], "  ") {
			return 0
		}
		return utf8.RuneCountInString(l[:at])
	}
	return 0
}

// clipped reports whether lines — a screen down to its bottom, a question's
// footer or (review) the Submit/Cancel rows, with no header above — are the
// bottom of a picker whose top is off the pane: on 2.1.289 a question's
// numbered rows above its separator and "Chat about this" row, or a review's
// Submit row; on 2.1.353 (lay) numbered rows above the CLI's own "↑ N more
// lines" right over the footer (measured: a long typed answer in an 80x20
// pane).
func clipped(lines []string, review bool, lay Layout) bool {
	if review {
		return true // "1. Submit answers" over "2. Cancel" at the bottom
	}
	row := layouts[lay].row
	if lay == Layout353 {
		// lines ends with the footer's first line; the line above it (blank
		// lines aside) must be "↑ N more lines", with a numbered row above.
		i := len(lines) - 2
		for i >= 0 && lines[i] == "" {
			i--
		}
		if i < 1 || !moreAboveRE.MatchString(lines[i]) {
			return false
		}
		for j := i - 1; j >= 0; j-- {
			if row.MatchString(lines[j]) {
				return true
			}
		}
		return false
	}
	for i := len(lines) - 1; i >= 1; i-- {
		if chatRE.MatchString(lines[i]) && sepRE.MatchString(lines[i-1]) {
			for j := i - 2; j >= 0; j-- {
				if row.MatchString(lines[j]) {
					return true
				}
			}
			return false
		}
	}
	return false
}

// vbars are the box-drawing glyphs that can draw a box's left or right edge.
const vbars = "│┃║╎╏┆┇┊┋"

// hborderRE is a box's top or bottom edge.
var hborderRE = regexp.MustCompile(`^\s*[╭┌┏╔╰└┗╚][─━═]*[╮┐┓╗╯┘┛╝]\s*$`)

// gutterOver is the CLI's own rule for boxing a question: a text longer than
// this many columns (or holding a line break) gets the "│ " gutter, whatever
// the pane's width (Claude Code 2.1.289's bundle: needsGutter is
// `text.includes("\n") || width(text) > 80`). MEASURED on 2.1.289 in 100- and
// 160-column panes (testdata/boxrule-*, oneline-*): an 80-character question
// is drawn bare on one line at both widths; 81, 90 and 114 characters are
// drawn "│ " + text on ONE line, no right edge, where the line has room —
// and wrapped inside the gutter where it has not (testdata/long-*).
const gutterOver = 80

// gutters reports whether the CLI draws text (a question) in its gutter box
// (gutterOver). Its width is counted as cols does, one column a rune: a wide
// character makes the text read shorter than the CLI counts it, never longer.
func gutters(text string) bool {
	return strings.Contains(text, "\n") || cols(text) > gutterOver
}

// unbox is lines (a question's screen lines, right-trimmed) with the box the
// CLI draws round a long one taken off: a top or bottom edge, and a left
// (right) edge glyph with the padding beside it when EVERY line has one and
// the frame is really there — a left edge down two or more lines; a left and
// a right edge; or ONE line with only a left edge whose text, the edge off,
// is long enough that the CLI boxes it (gutters). A text whose own first
// character happens to be "│" is drawn inside the box and keeps it, and so
// does a one-line question that merely starts or ends with one and is too
// short to be boxed. Each line comes back trimmed, with the screen column its
// text ends in (inside a right edge, when one is taken off).
func unbox(lines []string) ([]string, []int) {
	var ls []string
	var ends []int
	for _, l := range lines {
		if !hborderRE.MatchString(l) {
			ls = append(ls, strings.TrimSpace(l))
			ends = append(ends, cols(trimRight(l)))
		}
	}
	all := func(f func(string) bool) bool {
		for _, l := range ls {
			if !f(l) {
				return false
			}
		}
		return len(ls) > 0
	}
	isBar := func(r rune) bool { return strings.ContainsRune(vbars, r) }
	left := all(func(l string) bool { r, _ := utf8.DecodeRuneInString(l); return isBar(r) })
	right := all(func(l string) bool { r, _ := utf8.DecodeLastRuneInString(l); return isBar(r) })
	// 🔴 ONLY A FRAME THAT IS REALLY THERE: a left edge down two or more
	// lines (the CLI's box, measured), or both edges, or one line with a left
	// edge that the CLI's own rule says is its box. ONE line with only a left
	// "│ " is either a boxed question (the CLI boxes by LENGTH, not by whether
	// it wraps: a long question in a wide pane is one line, "│ " and no right
	// edge — the live refusals) or a short question whose own text starts so.
	// The rule tells them apart, both ways: the text after the bar is boxed
	// only if it is over gutterOver (a text that short would be drawn bare),
	// and a bare text that long would have been boxed in turn. A right edge
	// with no left one is text.
	oneBoxed := func() bool {
		r, n := utf8.DecodeRuneInString(ls[0])
		return r == '│' && gutters(strings.TrimSpace(ls[0][n:]))
	}
	if !left || (len(ls) < 2 && !right && !oneBoxed()) {
		return ls, ends
	}
	for i, l := range ls {
		_, n := utf8.DecodeRuneInString(l)
		ls[i] = strings.TrimSpace(l[n:])
	}
	if right {
		for i, l := range ls {
			_, n := utf8.DecodeLastRuneInString(l)
			t := strings.TrimSpace(l[:len(l)-n])
			// The edge and the padding before it are not text.
			ends[i] -= cols(l[len(strings.TrimRight(l[:len(l)-n], " \t")):])
			ls[i] = t
		}
	}
	return ls, ends
}

// cols is how many screen columns s takes: one per rune. A wide character
// (two columns) is counted as one, so a line holding one reads as shorter
// than it is — never as full when it is not (fullLines), only the reverse,
// which refuses a mid-word break muster could not be sure of.
func cols(s string) int { return utf8.RuneCountInString(s) }

// ruleWidth is the widest line of "─" in lines (right-trimmed): the pane's
// width, which the picker's rule spans. 0 when there is none.
func ruleWidth(lines []string) int {
	w := 0
	for _, l := range lines {
		if sepRE.MatchString(l) {
			w = max(w, cols(trimRight(l)))
		}
	}
	return w
}

// textWidth is the width fullLines takes for s's lines: the pane's (Width),
// less how much further short of its edge s's layout ends a full line than
// 2.1.289 does (layoutRules.edge). 0 when the width is unknown.
func (s Screen) textWidth() int {
	if s.Width == 0 {
		return 0
	}
	return s.Width - (layouts[s.Layout].edge - layouts[Layout289].edge)
}

// fullLines is, per line end (a screen column, as Row.Ends), whether that
// line is FULL: it ends in the pane's last or last-but-one column. Only a
// full line can end mid-word (measured 2.1.289: the text row's "…hyphens-ev"
// ends in column 79 of 80; the review's "…of/the/ter" in 80 of 80 and
// "…/at/all/be" in 119 of 120); a line that ends sooner was wrapped at white
// space. width 0 (unknown) makes no line full.
func fullLines(ends []int, width int) []bool {
	full := make([]bool, len(ends))
	for i, e := range ends {
		full[i] = width > 0 && e >= width-1
	}
	return full
}

func parseReview(s Screen, body []string) Screen {
	s.Kind = Review
	seen := false
	// more is where a further line of the item above goes: its question, its
	// answer, or nowhere (a blank line or anything else ends an item); ends
	// is where that line's end column goes.
	var more *string
	var ends *[]int
	for i := 0; i < len(body); i++ {
		l := body[i]
		if strings.TrimSpace(l) == "Review your answers" {
			seen = true
			more = nil
			continue
		}
		if m := reviewQ.FindStringSubmatch(l); m != nil {
			s.Review = append(s.Review, ReviewItem{Question: m[1], QuestionEnds: []int{cols(l)}})
			it := &s.Review[len(s.Review)-1]
			more, ends = &it.Question, &it.QuestionEnds
			continue
		}
		if m := reviewA.FindStringSubmatch(l); m != nil && len(s.Review) > 0 {
			it := &s.Review[len(s.Review)-1]
			it.Answer, it.AnswerEnds = m[1], []int{cols(l)}
			more, ends = &it.Answer, &it.AnswerEnds
			continue
		}
		if m := layouts[Layout289].row.FindStringSubmatch(l); m != nil {
			if m[1] == "❯" {
				s.ReviewCursor, _ = strconv.Atoi(m[2])
			}
			more = nil
			continue
		}
		if m := reviewMore.FindStringSubmatch(l); m != nil && more != nil {
			*more += "\n" + m[1]
			*ends = append(*ends, cols(l))
			continue
		}
		more = nil
	}
	if !seen {
		return Screen{}
	}
	return s
}

// parseReview353 reads a 2.1.353 review screen's body (between its header
// and its footer): an item per question, "  Header:  answer", the answers in
// one column and a long one's further lines starting in that column; then
// the Submit/Cancel rows. Anything else in the items ends them: a line that
// does not read so is refused by Match (too few items, or an answer cut
// short), never guessed at.
func parseReview353(s Screen, body []string) Screen {
	s.Kind = Review
	col := -1 // the answers' column; -1: no item yet
	open := false
	for _, l := range body {
		if m := layouts[Layout353].row.FindStringSubmatch(l); m != nil {
			if m[1] == "❯" {
				s.ReviewCursor, _ = strconv.Atoi(m[2])
			}
			open = false
			continue
		}
		if m := reviewItemRE.FindStringSubmatch(l); m != nil && (col < 0 || cols(l)-cols(strings.TrimLeft(l[len("  "+m[1]):], " ")) == col) {
			col = cols(l) - cols(strings.TrimLeft(l[len("  "+m[1]):], " "))
			s.Review = append(s.Review, ReviewItem{Header: strings.TrimSuffix(m[1], ":"), Answer: m[2], AnswerEnds: []int{cols(l)}})
			open = true
			continue
		}
		t := strings.TrimSpace(l)
		if open && t != "" && col > 0 && len(l)-len(strings.TrimLeft(l, " ")) == col {
			it := &s.Review[len(s.Review)-1]
			it.Answer += "\n" + t
			it.AnswerEnds = append(it.AnswerEnds, cols(l))
			continue
		}
		open = false
	}
	return s
}

// norm is s with runs of white space as one space, trimmed: how question text
// and labels are compared (the picker wraps a long question over lines).
func norm(s string) string { return strings.Join(strings.Fields(s), " ") }

// wrapEq reports whether lines — a text as the picker drew it, one screen line
// each (the box already off) — are want, wrapped. ONLY the line breaks are
// read, and each stands for the white space the CLI wrapped at — or, after a
// FULL line (full[i]: fullLines), for that or for none at all: a word too long
// for its line is broken mid-word or after a "/" only where the line runs out
// (measured 2.1.289: "…hyphens-ev" / "erywhere-…", ".../of/the/" /
// "terminal/…"). Every character on a line must be want's, in order, and
// every character of want must be on a line: an extra or a different
// character anywhere — a person typing into the row — is a mismatch.
//
// 🔴 A BREAK IS NOT FREE AFTER A LINE THAT ENDS SHORT. A space someone types
// inside a word can become a break (the CLI re-wraps the row at it: "…the
// interactive sess" / "ions, …"), and every character on screen is then
// still want's; only the short line says a space is there. So a break after
// a line that is not full must be a space of want's, and a line whose end is
// unknown (full shorter than lines, or nil) is not full.
//
// exact compares the text as typed (the "Type something" row); otherwise both
// sides' runs of white space count as one space (norm), as question text and
// labels always have been.
func wrapEq(lines []string, full []bool, want string, exact bool) bool {
	if !exact {
		want = norm(want)
	}
	pos, first, prevFull := 0, true, false
	for i, l := range lines {
		if exact {
			if !first {
				l = strings.TrimLeft(l, " ")
			}
		} else {
			l = norm(l)
		}
		if l == "" {
			continue
		}
		if !first {
			if !prevFull && (pos >= len(want) || want[pos] != ' ') {
				return false // a break after a short line is a space
			}
			for pos < len(want) && want[pos] == ' ' {
				pos++
			}
		}
		if !strings.HasPrefix(want[pos:], l) {
			return false
		}
		pos += len(l)
		first = false
		prevFull = i < len(full) && full[i]
	}
	return pos == len(want)
}

// labelMatch reports whether row r's label is want: its first line and as
// many of its further lines as the CLI wrapped the label over (the rest are
// its description). The screen cannot say where a wrapped label ends and its
// description begins, so a label "Red" over a description "Warm" also reads
// as a label "Red Warm" — accepted: it picks the same row with the same key,
// and an ask that differs from the registered one only so must also match
// its question, headers and every other row. Descriptions are not compared
// (they never were).
func labelMatch(r Row, width int, want string) bool {
	lines := append([]string{r.Label}, r.More...)
	full := fullLines(r.Ends, width)
	for n := 1; n <= len(lines); n++ {
		if wrapEq(lines[:n], full, want, false) {
			return true
		}
	}
	return false
}

// textLines is the "Type something" row's text as screen lines: every line of
// it (that row has no description).
func textLines(r Row) []string { return append([]string{r.Label}, r.More...) }

// splitLines is a "\n"-joined Screen text as its screen lines.
func splitLines(s string) []string { return strings.Split(s, "\n") }
