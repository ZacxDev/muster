package askdrive

import (
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/askq"
)

// FakePicker is a stand-in for Claude Code's AskUserQuestion picker: the same
// screens (laid out as the CLI draws them — Parse reads both, and the real
// screens are its test fixtures) and the same response to keys as measured on
// 2.1.289, or (NewFakePickerLayout) on 2.1.353 (the package doc). The
// browser suite's fake host and the real-tmux test run it (as 2.1.289) where
// no Claude Code is; it is never a substitute for the measured behaviour,
// only a copy of it.
type FakePicker struct {
	mu        sync.Mutex
	qs        []askq.Question
	tab       int
	cursor    int // 1-based row; 0 = the Next/Submit row
	checked   []map[int]bool
	text      []string
	review    bool
	done      bool
	cancelled bool
	answers   map[string]string
	pending   string // an incomplete escape sequence
	width     int    // the pane's width in columns: its rule, and where text wraps
	layout    Layout // which Claude Code's picker it draws and answers as
}

// NewFakePicker shows qs, untouched, in an 80-column pane, as Claude Code
// 2.1.289 draws it.
func NewFakePicker(qs []askq.Question) *FakePicker { return newFakePickerWidth(qs, fakeWidth) }

// NewFakePickerLayout is NewFakePicker drawn, and answering keys, as the
// picker of layout lay. Layout353 draws no previews (2.1.353 offers none): a
// question with previews is drawn as one without.
func NewFakePickerLayout(qs []askq.Question, lay Layout) *FakePicker {
	f := newFakePickerWidth(qs, fakeWidth)
	f.layout = lay
	return f
}

// newFakePickerWidth is NewFakePicker in a pane width columns wide: a wide
// pane draws a boxed question (boxed) on one line, as the CLI does.
func newFakePickerWidth(qs []askq.Question, width int) *FakePicker {
	f := &FakePicker{qs: qs, cursor: 1, checked: make([]map[int]bool, len(qs)), text: make([]string, len(qs)), width: width}
	for i := range f.checked {
		f.checked[i] = map[int]bool{}
	}
	return f
}

// Result is the answers the picker submitted (nil while it is open), and
// whether it was cancelled instead.
func (f *FakePicker) Result() (answers map[string]string, cancelled, done bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.answers, f.cancelled, f.done
}

// multiTabs reports whether the ask ends on a review screen (2.1.289: also
// a one-question multi-select ask, whose header is then a tab bar too).
func (f *FakePicker) multiTabs() bool {
	return len(f.qs) > 1 || (f.qs[0].MultiSelect && f.layout == Layout289)
}

// previews reports whether question q is drawn, and answered, with previews.
func (f *FakePicker) previews(q askq.Question) bool { return q.Previews() && f.layout == Layout289 }

// answered reports whether question i has an answer chosen.
func (f *FakePicker) answered(i int) bool {
	return len(f.checked[i]) > 0 || f.text[i] != ""
}

func (f *FakePicker) answerOf(i int) string {
	q := f.qs[i]
	var parts []string
	for j, o := range q.Options {
		if f.checked[i][j+1] {
			parts = append(parts, o.Label)
		}
	}
	if f.text[i] != "" && (!q.MultiSelect || f.checked[i][len(q.Options)+1]) {
		parts = append(parts, f.text[i])
	}
	return strings.Join(parts, askq.MultiJoin)
}

func (f *FakePicker) submit() {
	f.answers = map[string]string{}
	for i, q := range f.qs {
		f.answers[q.Question] = f.answerOf(i)
	}
	f.done = true
}

// advance moves past an answered question.
func (f *FakePicker) advance() {
	if f.tab+1 < len(f.qs) {
		f.tab++
		f.cursor = 1
		return
	}
	if f.multiTabs() {
		f.review = true
		return
	}
	f.submit()
}

// Type feeds keys (terminal bytes) to the picker.
func (f *FakePicker) Type(keys string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys = f.pending + keys
	f.pending = ""
	for keys != "" && !f.done {
		switch {
		case strings.HasPrefix(keys, "\x1b["):
			if len(keys) < 3 {
				f.pending = keys
				return
			}
			f.arrow(keys[2])
			keys = keys[3:]
			continue
		case keys[0] == 0x1b:
			if len(keys) == 1 {
				// A lone Esc cancels the ask.
				f.cancelled, f.done = true, true
				return
			}
		}
		r, n := utf8.DecodeRuneInString(keys)
		keys = keys[n:]
		f.key(r)
	}
}

func (f *FakePicker) arrow(c byte) {
	if f.review {
		return
	}
	q := f.qs[f.tab]
	k := len(q.Options)
	last := k + 1
	if f.previews(q) {
		last = k
	}
	switch c {
	case 'B': // Down
		switch {
		case f.cursor == 0:
		case f.cursor < last:
			f.cursor++
		case q.MultiSelect:
			f.cursor = 0
		}
	case 'A': // Up
		switch {
		case f.cursor == 0:
			f.cursor = last
		case f.cursor > 1:
			f.cursor--
		}
	}
}

func (f *FakePicker) key(r rune) {
	if f.review {
		if r == '1' || (r == '\r') {
			f.submit()
		} else if r == '2' {
			f.cancelled, f.done = true, true
		}
		return
	}
	i := f.tab
	q := f.qs[i]
	k := len(q.Options)
	if f.previews(q) {
		// A digit moves the cursor to its row; Enter takes the option under
		// it. No text row.
		switch {
		case r == '\r' && f.cursor >= 1 && f.cursor <= k:
			f.checked[i] = map[int]bool{f.cursor: true}
			f.advance()
		case r >= '1' && r <= '9' && int(r-'0') <= k:
			f.cursor = int(r - '0')
		}
		return
	}
	editing := f.cursor == k+1
	if editing && r != '\r' && r != 0x7f {
		if r >= 0x20 {
			f.text[i] += string(r)
			if q.MultiSelect {
				f.checked[i][k+1] = true
			}
		}
		return
	}
	switch {
	case r == 0x7f:
		if editing && f.text[i] != "" {
			_, n := utf8.DecodeLastRuneInString(f.text[i])
			f.text[i] = f.text[i][:len(f.text[i])-n]
		}
	case r == '\r':
		switch {
		case q.MultiSelect && f.cursor == 0:
			if f.answered(i) {
				f.advance()
			}
		case !q.MultiSelect && editing:
			if f.text[i] != "" {
				f.advance()
			}
		case !q.MultiSelect && f.cursor >= 1 && f.cursor <= k:
			f.checked[i] = map[int]bool{f.cursor: true}
			f.advance()
		}
	case r >= '1' && r <= '9':
		d := int(r - '0')
		switch {
		// 2.1.353: a digit on the Next/Submit row does nothing (measured).
		case q.MultiSelect && f.cursor == 0 && f.layout == Layout353:
		case q.MultiSelect && d <= k+1:
			f.checked[i][d] = !f.checked[i][d]
			if !f.checked[i][d] {
				delete(f.checked[i], d)
			}
		case !q.MultiSelect && d <= k:
			f.checked[i] = map[int]bool{d: true}
			f.text[i] = ""
			f.advance()
		case !q.MultiSelect && d == k+1:
			f.cursor = k + 1
		}
	}
}

// Screen is the picker as a pane would show it ("" once it is closed: the
// session's prompt box instead).
func (f *FakePicker) Screen() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }
	rule := strings.Repeat("─", f.width)
	if f.done {
		line(rule)
		line("❯ ")
		line(rule)
		line("  ⏸ manual mode on · ? for shortcuts")
		return b.String()
	}
	if f.layout == Layout353 {
		f.screen353(line)
		return b.String()
	}
	line(rule)
	// The header.
	var tabs []string
	for i, q := range f.qs {
		mark := "☐"
		if f.answered(i) && (i < f.tab || f.review || (i == f.tab && q.MultiSelect)) {
			mark = "☒"
		}
		tabs = append(tabs, mark+" "+q.Header)
	}
	if f.multiTabs() {
		line("←  " + strings.Join(tabs, "  ") + "  ✔ Submit  →")
	} else {
		line(" " + tabs[0])
	}
	line("")
	if f.review {
		line("Review your answers")
		for i, q := range f.qs {
			lead, more := " ● ", "   "
			if boxed(q.Question) {
				lead, more = " │ ● ", " │   "
			}
			for j, l := range fakeWrap(q.Question, f.width-len([]rune(lead))) {
				if j == 0 {
					line(lead + l)
				} else {
					line(more + l)
				}
			}
			// "   → " then "   ": the answer's further lines start two
			// columns left of its first, and run to the pane's edge as the
			// CLI's do (long-review-80).
			for j, l := range fakeWrapIndent(f.answerOf(i), f.width-5, f.width-3) {
				if j == 0 {
					line("   → " + l)
				} else {
					line("   " + l)
				}
			}
		}
		line("Ready to submit your answers?")
		line("❯ 1. Submit answers")
		line("  2. Cancel")
		return b.String()
	}
	q := f.qs[f.tab]
	k := len(q.Options)
	if f.previews(q) {
		f.previewScreen(line, q)
		return b.String()
	}
	if boxed(q.Question) {
		for _, l := range fakeWrap(q.Question, f.width-2) {
			line("│ " + l)
		}
	} else {
		line(q.Question)
	}
	line("")
	cur := func(row int) string {
		if f.cursor == row {
			return "❯"
		}
		return " "
	}
	box := func(row int) string {
		if !q.MultiSelect {
			return ""
		}
		if f.checked[f.tab][row] {
			return "[✔] "
		}
		return "[ ] "
	}
	// row draws a numbered row, its label (or text) wrapped under itself.
	row := func(n int, label string) {
		lead := cur(n) + " " + itoa(n) + ". " + box(n)
		indent := strings.Repeat(" ", len([]rune(lead)))
		for j, l := range fakeWrap(label, f.width-len(indent)) {
			if j == 0 {
				line(lead + l)
			} else {
				line(indent + l)
			}
		}
	}
	for j, o := range q.Options {
		row(j+1, o.Label)
		if o.Description != "" {
			line("     " + o.Description)
		}
	}
	textLabel := f.text[f.tab]
	if textLabel == "" {
		textLabel = "Type something."
		if q.MultiSelect {
			textLabel = "Type something"
		}
	}
	row(k+1, textLabel)
	if q.MultiSelect {
		nav := "Next"
		if f.tab == len(f.qs)-1 {
			nav = "Submit"
		}
		line(cur(0) + "    " + nav)
	}
	line(rule)
	line("  " + itoa(k+2) + ". Chat about this")
	line("")
	line("Enter to select · ↑/↓ to navigate · Esc to cancel")
	return b.String()
}

// screen353 draws the open picker as Claude Code 2.1.353 does (Layout353,
// testdata/*-2.1.353): everything two columns in, a full line ending three
// columns short of the pane's edge.
func (f *FakePicker) screen353(line func(string)) {
	line(strings.Repeat("─", f.width))
	if f.multiTabs() {
		var tabs []string
		for i, q := range f.qs {
			h := q.Header
			if f.answered(i) && (i < f.tab || f.review || (i == f.tab && q.MultiSelect)) {
				h += " ✔"
			}
			tabs = append(tabs, h)
		}
		line("  Ask  " + strings.Join(append(tabs, "Submit"), "   "))
	} else {
		line("  Ask · " + f.qs[0].Header)
	}
	line("")
	end := f.width - 3 // a full line's last column
	footer := "  ↑/↓ to navigate · enter to select · esc to cancel"
	if f.multiTabs() {
		footer = "  ↑/↓ to navigate · ←/→ to switch · enter to select · esc to cancel"
	}
	if f.review {
		pad := 0
		for _, q := range f.qs {
			pad = max(pad, len([]rune(q.Header)))
		}
		col := 2 + pad + 1 + 2
		for i, q := range f.qs {
			lead := "  " + q.Header + ":" + strings.Repeat(" ", col-3-len([]rune(q.Header)))
			for j, l := range fakeWrap(f.answerOf(i), end+1-col) {
				if j == 0 {
					line(lead + l)
				} else {
					line(strings.Repeat(" ", col) + l)
				}
			}
		}
		line("")
		line("  ❯ 1. Submit answers")
		line("    2. Cancel")
		line("")
		line(footer)
		return
	}
	q := f.qs[f.tab]
	k := len(q.Options)
	if boxed(q.Question) {
		for _, l := range fakeWrap(q.Question, end-4) {
			line("  │ " + l)
		}
	} else {
		line("  " + q.Question)
	}
	cur := func(row int) string {
		if f.cursor == row {
			return "  ❯ "
		}
		return "    "
	}
	box := func(row int) string {
		if !q.MultiSelect {
			return ""
		}
		if f.checked[f.tab][row] {
			return "[✔] "
		}
		return "[ ] "
	}
	row := func(n int, label string) {
		lead := cur(n) + itoa(n) + ". " + box(n)
		indent := strings.Repeat(" ", len([]rune(lead)))
		for j, l := range fakeWrap(label, end-len(indent)) {
			if j == 0 {
				line(lead + l)
			} else {
				line(indent + l)
			}
		}
	}
	descIndent := "       "
	if q.MultiSelect {
		descIndent += "    "
	}
	for j, o := range q.Options {
		row(j+1, o.Label)
		if o.Description != "" {
			line(descIndent + o.Description)
		}
	}
	textLabel := f.text[f.tab]
	if textLabel == "" {
		textLabel = "Type something else"
	}
	row(k+1, textLabel)
	if q.MultiSelect {
		nav := "Next"
		if !f.multiTabs() {
			nav = "Submit"
		}
		line(strings.TrimSuffix(cur(0), " ") + "    " + nav)
	}
	line("")
	line(footer)
}

// The preview layout's geometry, as measured at 80 columns
// (testdata/preview-long-80): the box's left edge in column 34, 44 columns
// wide; a label wrapped within its column, its further lines 4 in.
const (
	fakePreviewCol   = 34
	fakePreviewBox   = 44
	fakePreviewLabel = 26
)

// previewScreen draws question q (Previews) as the CLI does: the options in
// a column, the preview of the one under the cursor boxed beside them.
func (f *FakePicker) previewScreen(line func(string), q askq.Question) {
	if boxed(q.Question) {
		for _, l := range fakeWrap(q.Question, f.width-2) {
			line("│ " + l)
		}
	} else {
		line(q.Question)
	}
	line("")
	var left []string
	for j, o := range q.Options {
		mark := " "
		if f.cursor == j+1 {
			mark = "❯"
		}
		for n, l := range fakeWrap(o.Label, fakePreviewLabel) {
			if n == 0 {
				left = append(left, mark+" "+itoa(j+1)+". "+l)
			} else {
				left = append(left, "    "+l)
			}
		}
	}
	inner := fakePreviewBox - 4
	right := []string{"┌" + strings.Repeat("─", fakePreviewBox-2) + "┐"}
	if c := f.cursor; c >= 1 && c <= len(q.Options) {
		for _, l := range strings.Split(q.Options[c-1].Preview, "\n") {
			r := []rune(l)
			if len(r) > inner {
				r = r[:inner]
			}
			right = append(right, "│ "+string(r)+strings.Repeat(" ", inner-len(r))+" │")
		}
	}
	right = append(right, "└"+strings.Repeat("─", fakePreviewBox-2)+"┘", "", "Notes: press n to add notes", "")
	for n := 0; n < max(len(left), len(right)); n++ {
		l, r := "", ""
		if n < len(left) {
			l = left[n]
		}
		if n < len(right) {
			r = right[n]
		}
		if r == "" {
			line(l)
			continue
		}
		line(l + strings.Repeat(" ", max(0, fakePreviewCol-len([]rune(l)))) + r)
	}
	line(strings.Repeat("─", f.width))
	line("  Chat about this")
	line("")
	if f.multiTabs() {
		line("Enter to select · ↑/↓ to navigate · n to add notes · Tab to switch questions ·")
		line("Esc to cancel")
	} else {
		line("Enter to select · ↑/↓ to navigate · n to add notes · Esc to cancel")
	}
}

// fakeWidth is NewFakePicker's pane width: the 80 columns its rule is.
const fakeWidth = 80

// boxed reports whether the CLI draws question q in a box ("│ " down its
// left edge, wrapped inside): by its own length rule (gutters), whatever the
// pane's width — so in a wide pane a boxed question can be one line.
func boxed(q string) bool { return gutters(q) }

// fakeWrap is s word-wrapped to width columns, a word longer than a line
// broken mid-word — as the CLI wraps (its exact break points differ; Parse
// and Match do not depend on them).
func fakeWrap(s string, width int) []string { return fakeWrapIndent(s, width, width) }

// fakeWrapIndent is fakeWrap with its first line width columns wide and every
// further line rest.
func fakeWrapIndent(s string, width, rest int) []string {
	if len([]rune(s)) <= width {
		return []string{s} // as typed, its own spaces kept
	}
	var out []string
	// lw is the width of the line being filled.
	lw := func() int {
		if len(out) == 0 {
			return width
		}
		return rest
	}
	cur := ""
	for _, w := range strings.Fields(s) {
		for len([]rune(w)) > lw() {
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			r := []rune(w)
			n := lw()
			out = append(out, string(r[:n]))
			w = string(r[n:])
		}
		switch {
		case cur == "":
			cur = w
		case len([]rune(cur))+1+len([]rune(w)) <= lw():
			cur += " " + w
		default:
			out = append(out, cur)
			cur = w
		}
	}
	if cur != "" || len(out) == 0 {
		out = append(out, cur)
	}
	return out
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}
