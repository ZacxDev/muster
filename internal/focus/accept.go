package focus

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// WHAT A SUMMARIZER'S ANSWER MUST BE BEFORE IT IS STORED (Accept). The prompt
// ASKS for a short, plain title in the summarizer's own words; this is
// where the code ENFORCES it, for every Summarizer, because a model is free to
// ignore a prompt — and the one in production did: titles past 60 characters,
// sentences in transcript voice, and a title that was the session's own
// assistant text word for word, markdown included.

// TitleCapRunes is the longest title Accept lets through: the length the
// prompt asks for, enforced in code. A longer one is REFUSED (ErrTitleTooLong),
// not cut: a cut title reads as a phrase that trails off. It is a DISPLAY
// bound, distinct from MaxTitleRunes, the storage guard migration 0023 holds —
// a stored title from before this cap can still be longer.
const TitleCapRunes = 60

// MaxTitleWords is the most words (runs between spaces) a title may have: the
// prompt's "3 to 8 words", enforced in code.
const MaxTitleWords = 8

// The verbatim-text test (verbatim): an answer of at least verbatimMinWords
// words, of whose word verbatimN-grams at least verbatimShare also occur in
// the tail's ASSISTANT lines, is the session's own reply echoed back. Shorter
// answers are not judged, and neither are the person's own lines: a title that
// names the job in the words the person asked for it with is what the prompt
// wants, not a copy.
//
// ⚠ A QUALITY GUARD AGAINST ECHOED TEXT, NOT A PRIVACY GUARD. It catches long
// prose copied from a reply — the runaway titles this was written for. A short
// title that carries a host name or a token copied from the transcript passes
// it; nothing here redacts, and nothing should be read as if it did.
const (
	verbatimN        = 4
	verbatimMinWords = 6
	verbatimShare    = 0.6
)

// markdownTitle matches what makes a title MARKDOWN rather than a name: a
// heading at its start, **bold**, or a [link](…). "C#", "#123", "a*b" and
// "__init__" are NOT matched — they are ordinary title text
// (TestCleanStripsNoMarkdown). Backticks and a leading list or quote marker are
// not refused but removed (plainTitle): they wrap or lead a name, they do not
// replace it.
var markdownTitle = regexp.MustCompile(`^#+\s|\*\*\S|\[[^\]]*\]\([^)]*\)`)

// listMarker is a leading list item or quote marker, removed by plainTitle.
var listMarker = regexp.MustCompile(`^(?:[-*+>]\s+)+`)

// plainTitle is title with its backticks and any leading list or quote marker
// removed.
func plainTitle(title string) string {
	return strings.TrimSpace(listMarker.ReplaceAllString(strings.ReplaceAll(title, "`", ""), ""))
}

// Accept is sum as it may be stored for a session whose tail is tail and whose
// current title is prev ("" = none), or why it may not. In order:
//   - a code fence in either part, or a title that is markdown (markdownTitle,
//     after plainTitle), is ErrMarkdown;
//   - a title that names prev — the same words, ignoring case, spacing and
//     punctuation — is prev itself, byte-identical, so the title does not
//     flicker; and a KEPT title is never judged a copy or by the title rules.
//     A prev that is a cut-off copy of tail (FeedableTitleFor) is never kept;
//   - any other title that is mostly the tail's assistant lines word for word
//     (verbatim) is ErrTranscriptText;
//   - a description that is mostly the assistant lines word for word is
//     DROPPED (""), and the title kept;
//   - a description that QUOTES prev (quotesTitle: prev, in straight, curly or
//     backtick quotes) is the old title leaking into it: it is replaced by
//     prevDesc, the description stored now, so the session keeps the one it
//     had rather than an empty one. A description that merely names the job
//     prev names, unquoted, is kept: that is a correct description;
//   - any other title that breaks a title rule (CheckTitle) is that rule's
//     error, wrapping ErrTitleRule — and, unlike every other refusal, it comes
//     back WITH sum (its description checked as above), so the refresh can
//     keep the stored title and still store the description;
//   - any other title that is a CUT-OFF COPY of the tail (cutOffCopy) is
//     ErrTitleCutOff, which also wraps ErrTitleRule and comes back WITH sum
//     the same way.
//
// Any other refusal stores nothing: the refresh records the reason and the
// session keeps the focus it had.
//
// Accept knows no other session: it is AcceptAmong with none.
func Accept(sum Summary, tail, prev, prevDesc string) (Summary, error) {
	return AcceptAmong(sum, tail, prev, prevDesc, Others{})
}

// AcceptAmong is Accept for a session among others (copied.go), with one more
// check: any title that is not kept and IS another session's current name or
// title (Others.Copies), checked after the cut-off rule, is ErrTitleCopied,
// which wraps ErrTitleRule and comes back WITH sum the same way. A kept prev
// is never judged by it.
func AcceptAmong(sum Summary, tail, prev, prevDesc string, others Others) (Summary, error) {
	if strings.Contains(sum.Title+sum.Description, "```") {
		return Summary{}, ErrMarkdown
	}
	sum.Title = trimTitle(plainTitle(sum.Title))
	if markdownTitle.MatchString(sum.Title) {
		return Summary{}, ErrMarkdown
	}
	replies := assistantText(tail)
	// Only a previous title the rules accept can be KEPT: a rule-breaking one
	// (a legacy title, never fed back: FeedableTitle) echoed by the model is
	// judged like any other title, or it would keep itself forever.
	// A stored title that is a cut-off copy of this tail is not kept either:
	// echoed back, it is judged like any other title, so it heals.
	kept := prev != "" && FeedableTitleFor(prev, tail) && sameTitle(sum.Title, prev)
	if kept {
		sum.Title = prev
	} else if verbatim(sum.Title, replies) {
		return Summary{}, ErrTranscriptText
	}
	switch {
	case verbatim(sum.Description, replies):
		sum.Description = ""
	case quotesTitle(sum.Description, prev):
		sum.Description = prevDesc
	}
	if sum.Title == "" {
		return Summary{}, ErrEmpty
	}
	if !kept {
		if err := CheckTitle(sum.Title); err != nil {
			return sum, err
		}
		if cutOffCopy(sum.Title, tail) {
			return sum, ErrTitleCutOff
		}
		if others.Copies(sum.Title) {
			return sum, ErrTitleCopied
		}
	}
	return sum, nil
}

// cutOffCopy reports whether title is a CUT-OFF COPY of something in tail:
// its text (lower-cased, whitespace collapsed) occurs in a tail line, and
// every occurrence ends mid-word — followed at once by a letter or digit
// ("Billing export retry wor" in "… billing export retry worker …") or by
// the tail's own cut mark, the "…" that ends a line tailLines clamped. A
// title that occurs whole at least once (followed by anything else, or by
// the end of its line) is not a cut-off copy, and neither is a title that is
// not in the tail at all.
//
// The letter-or-digit test applies only where words are separated by spaces:
// when the title's last rune and the rune after it are both outside
// unspacedScripts. A Chinese or Japanese phrase is followed by the next word's
// letter almost every time it is reused.
//
// Plain substring search, no word lists: the production case was another
// session's NAME, read in the transcript, copied by the summarizer and cut
// mid-word ("… and Rol"). Every other title rule passed it.
//
// ⚠ A title that drops a plural the tail only ever spells with it ("Billing
// export" where the tail only says "billing exports") is refused too: the
// test cannot tell a dropped "s" from a cut. The refresh then keeps the
// stored title for that pass.
func cutOffCopy(title, tail string) bool {
	t := foldText(title)
	if t == "" {
		return false
	}
	last, _ := utf8.DecodeLastRuneInString(t)
	cut := false
	for _, line := range strings.Split(tail, "\n") {
		l := foldText(line)
		for from := 0; ; {
			i := strings.Index(l[from:], t)
			if i < 0 {
				break
			}
			end := from + i + len(t)
			rest := l[end:]
			r, _ := utf8.DecodeRuneInString(rest)
			switch {
			case rest == "…":
				cut = true
			case rest != "" && (unicode.IsLetter(r) || unicode.IsNumber(r)) && spaced(last) && spaced(r):
				cut = true
			default:
				return false
			}
			from += i + 1
			for from < len(l) && !utf8.RuneStart(l[from]) {
				from++
			}
		}
	}
	return cut
}

// unspacedScripts are the scripts written WITHOUT spaces between words: in
// them a letter after a copied phrase is the next word, not the rest of a cut
// one, so cutOffCopy's letter-or-digit test does not apply. The one list.
var unspacedScripts = []*unicode.RangeTable{
	unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar,
}

// spaced reports whether r is not in one of unspacedScripts.
func spaced(r rune) bool { return !unicode.In(r, unspacedScripts...) }

// FeedableTitleFor is FeedableTitle for a session whose tail is tail: a title
// that is a cut-off copy of that tail (cutOffCopy) — stored before the rule
// existed — is not fed back, kept, or held against a new one (HoldTitle's
// caller passes it as no title), so the next passing title replaces it at once.
func FeedableTitleFor(title, tail string) bool {
	return FeedableTitle(title) && !cutOffCopy(title, tail)
}

// foldText is s lower-cased with every run of whitespace collapsed to one
// space and surrounding space removed.
func foldText(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

// CheckTitle is nil for a title the title rules accept, or the first rule it
// breaks:
//   - longer than TitleCapRunes: ErrTitleTooLong (refused, never cut);
//   - more than MaxTitleWords words (runs between spaces):
//     ErrTitleTooManyWords;
//   - a greeting or "carry on" opener (leadOpeners, the name bar's own
//     vocabulary) as its first word, followed by nothing or by one of
//     openerFollowers ("Resume work on …", "Continue session", "Hi"):
//     ErrTitleOpener. An opener word that starts a job's own name ("Resume
//     parser upgrade", "Continue billing fixes") is allowed;
//   - the words "status update(s)": ErrTitleStatusUpdate — a focus title
//     names the work, not a report on it. ("session" is NOT refused: in this
//     product it is a word of real work — "tmux session restore chain".)
//   - only a pull request or issue number ("PR #123", "#123", "Issue 42",
//     "2026"): ErrTitleBareNumber. A number beside other words is not.
func CheckTitle(title string) error {
	if utf8.RuneCountInString(title) > TitleCapRunes {
		return ErrTitleTooLong
	}
	if len(strings.Fields(title)) > MaxTitleWords {
		return ErrTitleTooManyWords
	}
	w := words(title)
	if len(w) > 0 && leadOpenerWords[w[0]] && (len(w) == 1 || openerFollowers[w[1]]) {
		return ErrTitleOpener
	}
	for i, x := range w {
		if x == "status" && i+1 < len(w) && (w[i+1] == "update" || w[i+1] == "updates") {
			return ErrTitleStatusUpdate
		}
	}
	if bareNumber(w) {
		return ErrTitleBareNumber
	}
	return nil
}

// openerFollowers are the words that, right after a leading opener word, make
// the title an opener rather than a job's name: "Resume WORK on …", "Continue
// SESSION", "Continuing WITH the …", "Hello THE team".
var openerFollowers = setOf("work", "session", "sessions", "the", "with")

// numberWords are the words a bare pull request or issue number title may hold
// besides the number itself.
var numberWords = setOf("pr", "prs", "pull", "request", "issue", "issues", "ticket", "number", "no")

// bareNumber reports whether w (a title's words) is only a number, with at most
// the words that name what it numbers (numberWords).
func bareNumber(w []string) bool {
	digits := false
	for _, x := range w {
		switch {
		case strings.Trim(x, "0123456789") == "":
			digits = true
		case !numberWords[x]:
			return false
		}
	}
	return digits
}

// titleQuotes are the quote marks quotesTitle reads a quoted title between:
// straight, curly and backtick.
const titleQuotes = "'\"`\u2018\u2019\u201c\u201d"

// maxQuotedBytes bounds the text between two quote marks quotesTitle compares:
// past any title Accept could have stored.
const maxQuotedBytes = 4 * TitleCapRunes

// quotesTitle reports whether text holds title between two quote marks
// (titleQuotes, any pairing): "resolved the 'Nightly export repair' issue".
// The quoted text is the same title when sameTitle says so (case, spacing and
// punctuation ignored). An unquoted mention of the same words is not a quote.
func quotesTitle(text, title string) bool {
	if len(words(title)) == 0 {
		return false
	}
	var at []int
	for i, r := range text {
		if strings.ContainsRune(titleQuotes, r) {
			at = append(at, i)
		}
	}
	for x, i := range at {
		_, n := utf8.DecodeRuneInString(text[i:])
		for _, j := range at[x+1:] {
			if j-(i+n) > maxQuotedBytes {
				break
			}
			if sameTitle(text[i+n:j], title) {
				return true
			}
		}
	}
	return false
}

// assistantText is the text of tail's assistant lines (RenderTail writes one
// "assistant: …" line per reply).
func assistantText(tail string) string {
	var b strings.Builder
	for _, l := range strings.Split(tail, "\n") {
		if t, ok := strings.CutPrefix(l, "assistant: "); ok {
			b.WriteString(t)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// trimTitle is title with surrounding space, a trailing ellipsis and trailing
// punctuation removed.
func trimTitle(title string) string {
	return strings.TrimRightFunc(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(title), "…"), "..."),
		func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(",;:.-–—…", r) })
}

// FeedableTitle reports whether a stored title may be fed back to the
// summarizer as the previous title (Request.PrevTitle): one Accept could have
// produced and kept — within TitleCapRunes, not markdown, passing the title
// rules (CheckTitle) and not an opener (isOpener). A title stored before
// these rules (a runaway up to the 300-rune guard, a status-update or opener
// title) is not fed back, so the summarizer is never handed one to echo.
func FeedableTitle(title string) bool {
	return title != "" && utf8.RuneCountInString(title) <= TitleCapRunes && plainTitle(title) == title &&
		!markdownTitle.MatchString(title) && CheckTitle(title) == nil && !isOpener(title)
}

// sameTitle reports whether a and b are one title written differently: the
// same words, ignoring case, spacing and punctuation.
func sameTitle(a, b string) bool {
	return strings.Join(words(a), " ") == strings.Join(words(b), " ")
}

// verbatim reports whether text is mostly the tail word for word: at least
// verbatimMinWords words, and at least verbatimShare of its word
// verbatimN-grams found in the tail.
func verbatim(text, tail string) bool {
	w := words(text)
	if len(w) < verbatimMinWords {
		return false
	}
	have := map[string]bool{}
	tw := words(tail)
	for i := 0; i+verbatimN <= len(tw); i++ {
		have[strings.Join(tw[i:i+verbatimN], " ")] = true
	}
	total, hit := 0, 0
	for i := 0; i+verbatimN <= len(w); i++ {
		total++
		if have[strings.Join(w[i:i+verbatimN], " ")] {
			hit++
		}
	}
	return total > 0 && float64(hit) >= verbatimShare*float64(total)
}

// words is s lower-cased and split into runs of letters and digits.
func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}
