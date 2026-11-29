package cctranscript

import (
	"regexp"
	"strings"
)

// THE CLI'S PASTE WRAPPER, READ BACK. A paste the Claude Code TUI collapses
// into a "[Pasted text]" placeholder is recorded — in the transcript and in the
// UserPromptSubmit hook's prompt alike — wrapped in its own tags, and any
// `<pasted_content` the prompt itself holds is escaped. These are the one
// reading of both: cmd/ccd matches a turn it pasted with them, and the
// mirrored view (internal/plugins RoutedPromptText) reads a routed paste back
// with them. Moved here from cmd/ccd/server.go unchanged.

// escapedPastedContentTag finds a `<` followed by a backslash, any run of
// characters that are neither ASCII name characters nor angle brackets
// (whitespace included), and the tag name in any ASCII case.
var escapedPastedContentTag = regexp.MustCompile(`(?i)<\\([^A-Za-z0-9_<>-]*pasted_content)`)

// UnescapePastedContentTag removes the backslash the CLI puts after a `<` that
// could be read as its paste-wrapper tag.
//
// The CLI's rule, read from the pinned CLI's bundle (2.1.296) and measured on its
// real TUI: in ANY submitted prompt, wrapped or not, a `<` that is not already
// followed by a backslash, then any run of characters that are not name
// characters or angle brackets (so `/`, spaces, punctuation), then
// `pasted_content` in any case, then a non-name character or the end, has `\`
// inserted after the `<`. Measured: `<pasted_content id="abcd">` →
// `<\pasted_content id="abcd">`, `</pasted_content>` → `<\/pasted_content>`,
// `<PASTED_CONTENT>` → `<\PASTED_CONTENT>`, `< pasted_content` →
// `<\ pasted_content`, `<#/pasted_content` → `<\#/pasted_content`; a
// `<\pasted_content` already in the prompt is left as it is (2.1.296 in the
// image, `tengu_virtual_pancake` on, 2026-10-11; not measured with it off).
//
// ccd cannot tell an inserted backslash from one the prompt already had, so it
// does not try: the backslash is removed on both sides of the comparison, and a
// real one cancels out.
//
// ⚠ ACCEPTED LIMITS. (1) Two prompts that differ ONLY in such a backslash have
// the same key, so an operator submitting `<\pasted_content` while ccd waits on
// the same text with `<pasted_content` would bind to ccd's turn. (2) The CLI also
// escapes look-alike spellings — a fullwidth `＜`, which it REPLACES with `<\`
// (measured: `＜pasted_content>` came back `<\pasted_content>`, a not_submitted),
// look-alike letters, other underscore-like characters. Those are not undone, so
// ccd's OWN prompt holding one is a not_submitted. The other direction is a wrong
// match ccd cannot prevent: a kickoff holding `<pasted_content>` and an operator
// typing the same text with `＜` or `‹` are made byte-identical by the CLI (both
// reported as `<\pasted_content>`), so the operator's submit binds to ccd's turn.
// (3) The CLI requires the name to END there (`<pasted_contents` is not escaped);
// this does not check that. It only widens (1) to longer names.
func UnescapePastedContentTag(key string) string {
	return escapedPastedContentTag.ReplaceAllString(key, "<$1")
}

func isTagNameByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '-'
}

// UnwrapPastedContent returns the body of a prompt that is, whitespace around it
// aside, exactly ONE block of the CLI's paste wrapper:
//
//	\n\n<pasted_content id="1c0d">\n…body…\n</pasted_content id="1c0d">\n
//
// The CLOSING tag repeats the opening tag's id. ok is false for anything else —
// text before or after the block, differing ids, an empty id, a plain
// `</pasted_content>` close (the pinned CLI never writes one), or a body holding
// another unescaped tag (two blocks) — so a prompt that merely CONTAINS the paste
// is still not ccd's turn. The body is returned as reported, tag escaping and all
// (cmd/ccd turnKey removes that).
//
// What makes this safe is the anchoring and the id repeated in both tags, not the
// id's spelling: the pinned CLI writes four lowercase hex digits, and any
// non-empty run of ASCII letters, digits, `_` and `-` is accepted so that a CLI
// that lengthens its id does not bring the false not_submitted back.
//
// Measured on the pinned CLI (2.1.296, the real TUI in the image, pasted by ccd,
// hook payloads captured with CCD_HOOK_LOG, 2026-10-11): with the CLI's
// `tengu_virtual_pancake` feature flag on, a paste the TUI collapses into a
// "[Pasted text]" placeholder is reported — in the hook's `prompt` and in the
// transcript alike — in that wrapper: 960, 3690, 10990 and 12000 characters and a
// single 900-character line were wrapped; 19 characters on one line and on two
// lines were not. With the flag off (a CLI with no cached flags) the same seven
// came back verbatim. The flag is served to the CLI per account, so which one a
// pod gets is not ccd's to know: both are accepted. A paste's trailing newline is
// not doubled inside the block (promptKey ignores it).
func UnwrapPastedContent(reported string) (body string, ok bool) {
	const open, tagEnd, closeStart = `<pasted_content id="`, "\">\n", "\n</pasted_content id=\""
	s := strings.TrimSpace(reported)
	rest, found := strings.CutPrefix(s, open)
	if !found {
		return "", false
	}
	n := 0
	for n < len(rest) && isTagNameByte(rest[n]) {
		n++
	}
	if n == 0 {
		return "", false
	}
	id := rest[:n]
	if rest, found = strings.CutPrefix(rest[n:], tagEnd); !found {
		return "", false
	}
	if body, found = strings.CutSuffix(rest, closeStart+id+`">`); !found {
		return "", false
	}
	if strings.Contains(body, "<pasted_content") || strings.Contains(body, "</pasted_content") {
		return "", false
	}
	return body, true
}

// PastedSegment is one run of a prompt as SplitPastedContent reads it: text
// the person typed (Pasted false), or the body of one paste-wrapper block
// (Pasted true). Text is as reported, with the CLI's tag escaping undone
// (UnescapePastedContentTag) — so it is what the person typed or pasted.
type PastedSegment struct {
	Text   string
	Pasted bool
}

// SplitPastedContent reads a prompt the way the person wrote it, for DRAWING
// it: every well-formed block of the CLI's paste wrapper becomes a Pasted
// segment holding its body, and everything around the blocks a plain one. It
// is the reading for the view; UnwrapPastedContent (one whole-prompt block,
// strict) stays ccd's reading for matching a turn.
//
// A block is an opening tag `<pasted_content id="ID">` (or a bare
// `<pasted_content>`), ID a non-empty run of ASCII letters, digits, `_` and
// `-`, and the FIRST closing tag after it that is either
// `</pasted_content id="ID">` with the SAME id or a plain `</pasted_content>`.
// A closing tag naming a different id is part of the body. Anything else — an
// opening tag with no such close, a malformed tag, a stray close — is plain
// text, character for character. The id is never part of any segment.
//
// The CLI writes a newline after the opening tag and before the closing one;
// exactly one of each is removed from the body. Its escaping of a
// `<pasted_content` the prompt itself holds (`<\pasted_content`,
// `<\/pasted_content`) is undone in each segment AFTER the split, so an
// escaped tag is never read as a delimiter: it is shown as the text it was.
//
// Segments are in order, adjacent plain runs never split, and empty plain
// runs are omitted (an empty Pasted body is kept: it was a block). nil for
// "".
//
// 🔴 LINEAR IN len(s): it runs on every render of a message (and on every poll
// of the send queue), over text anyone can paste. Every closing tag is read
// ONCE, up front, into per-id position lists; finding a block's close is then
// a cursor that only moves forward (opening tags are met in order), so an
// adversarial run of unclosed opens or of mismatched pairs costs one pass, not
// one scan to the end per open (measured before: 1 MB of unclosed opens took
// 10.4 s).
func SplitPastedContent(s string) []PastedSegment {
	var out []PastedSegment
	plain := func(t string) {
		if t == "" {
			return
		}
		out = append(out, PastedSegment{Text: UnescapePastedContentTag(t)})
	}
	closes := readPastedCloses(s)
	const openTag = "<pasted_content"
	at := 0 // the start of what is not yet a segment
	for from := 0; ; {
		i := strings.Index(s[from:], openTag)
		if i < 0 {
			break
		}
		start := from + i
		id, bodyAt, ok := pastedOpenTag(s, start+len(openTag))
		if !ok {
			from = start + len(openTag)
			continue
		}
		bodyEnd, next, ok := closes.first(bodyAt, id)
		if !ok {
			from = start + len(openTag)
			continue
		}
		plain(s[at:start])
		body := s[bodyAt:bodyEnd]
		body = trimEdgeNewline(body)
		out = append(out, PastedSegment{Text: UnescapePastedContentTag(body), Pasted: true})
		at, from = next, next
	}
	plain(s[at:])
	return out
}

// trimEdgeNewline removes ONE newline — LF or CRLF — at each end of a block's
// body: the ones the CLI writes after the opening tag and before the closing.
func trimEdgeNewline(body string) string {
	if !strings.HasPrefix(body, "\r\n") {
		body = strings.TrimPrefix(body, "\n")
	} else {
		body = body[2:]
	}
	if !strings.HasSuffix(body, "\r\n") {
		body = strings.TrimSuffix(body, "\n")
	} else {
		body = body[:len(body)-2]
	}
	return body
}

// pastedOpenTag reads the rest of an opening tag whose `<pasted_content` ends
// at i: `>` (no id) or ` id="ID">`. It returns the id ("" for none) and where
// the body begins.
func pastedOpenTag(s string, i int) (id string, bodyAt int, ok bool) {
	if strings.HasPrefix(s[i:], ">") {
		return "", i + 1, true
	}
	rest, found := strings.CutPrefix(s[i:], ` id="`)
	if !found {
		return "", 0, false
	}
	n := 0
	for n < len(rest) && isTagNameByte(rest[n]) {
		n++
	}
	if n == 0 || !strings.HasPrefix(rest[n:], `">`) {
		return "", 0, false
	}
	return rest[:n], i + len(` id="`) + n + len(`">`), true
}

// pastedCloses is every well-formed closing tag of a prompt, by kind: the
// plain `</pasted_content>` ones and, per id, the `</pasted_content
// id="ID">` ones — each a list of [start, end) in order, with a cursor.
type pastedCloses struct {
	plain closeList
	byID  map[string]*closeList
}

type closeList struct {
	at  [][2]int
	cur int
}

// next is the first close in l starting at or after pos. Calls must not ask
// for an earlier pos than before (the cursor only moves forward).
func (l *closeList) next(pos int) ([2]int, bool) {
	for l.cur < len(l.at) && l.at[l.cur][0] < pos {
		l.cur++
	}
	if l.cur == len(l.at) {
		return [2]int{}, false
	}
	return l.at[l.cur], true
}

// readPastedCloses reads every closing tag of s, once.
func readPastedCloses(s string) *pastedCloses {
	const closeTag = "</pasted_content"
	c := &pastedCloses{byID: map[string]*closeList{}}
	for from := 0; ; {
		j := strings.Index(s[from:], closeTag)
		if j < 0 {
			return c
		}
		at := from + j
		i := at + len(closeTag)
		from = i
		if strings.HasPrefix(s[i:], ">") {
			c.plain.at = append(c.plain.at, [2]int{at, i + 1})
			continue
		}
		rest, ok := strings.CutPrefix(s[i:], ` id="`)
		if !ok {
			continue
		}
		n := 0
		for n < len(rest) && isTagNameByte(rest[n]) {
			n++
		}
		if n == 0 || !strings.HasPrefix(rest[n:], `">`) {
			continue
		}
		id := rest[:n]
		l := c.byID[id]
		if l == nil {
			l = &closeList{}
			c.byID[id] = l
		}
		end := i + len(` id="`) + n + len(`">`)
		l.at = append(l.at, [2]int{at, end})
		from = end
	}
}

// first finds the first closing tag at or after pos that ends a block opened
// with id: `</pasted_content id="ID">` with the same id, or a plain
// `</pasted_content>`. It returns where the body ends and where the text after
// the tag begins. A block opened with no id is ended only by a plain close.
func (c *pastedCloses) first(pos int, id string) (bodyEnd, next int, ok bool) {
	best, found := c.plain.next(pos)
	if id != "" {
		if l := c.byID[id]; l != nil {
			if m, ok := l.next(pos); ok && (!found || m[0] < best[0]) {
				best, found = m, true
			}
		}
	}
	return best[0], best[1], found
}

// PastedPlainText is s as SplitPastedContent reads it, joined back into one
// string: the wrapper tags (and their ids) gone, each block's body in its
// place. What a one-line preview, a search or a notification says of a prompt.
func PastedPlainText(s string) string {
	segs := SplitPastedContent(s)
	if len(segs) == 1 && !segs[0].Pasted {
		return segs[0].Text
	}
	var b strings.Builder
	for _, seg := range segs {
		b.WriteString(seg.Text)
	}
	return b.String()
}

// IsPastedOpenTagLine reports whether line is, white space aside, nothing but
// an opening tag of the paste wrapper — the first line an older host reports
// for a long message's index entry (PromptRef.Text), before Prompts read the
// wrapper off.
func IsPastedOpenTagLine(line string) bool {
	line = strings.TrimSpace(line)
	rest, ok := strings.CutPrefix(line, "<pasted_content")
	if !ok {
		return false
	}
	_, at, ok := pastedOpenTag(line, len(line)-len(rest))
	return ok && at == len(line)
}

// CutLeadingPastedOpenTag is s without an opening tag of the paste wrapper at
// its start (white space before and after it too), and whether there was one.
// For a message CUT SHORT before its block's close (a queued message the host
// bounds to mirror.MaxQueuedText, which the CLI wraps from ~960 characters):
// SplitPastedContent cannot read that block, so its opening tag would lead the
// preview.
func CutLeadingPastedOpenTag(s string) (string, bool) {
	t := strings.TrimLeft(s, " \t\r\n")
	rest, ok := strings.CutPrefix(t, "<pasted_content")
	if !ok {
		return s, false
	}
	_, at, ok := pastedOpenTag(t, len(t)-len(rest))
	if !ok {
		return s, false
	}
	return strings.TrimLeft(t[at:], " \t\r\n"), true
}
