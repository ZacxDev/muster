package flows

import (
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// WHAT AN AGENT WRITES AND WHAT ITS OWNER APPROVES MUST BE THE SAME THING.
//
// 🔴 THE CONTROL IS THE OWNER'S APPROVAL OF THE EXACT VISIBLE TEXT. Everything in
// this file serves that: (1) an agent-composed value may not carry a character
// the owner cannot SEE — measured before this existed: "hello" followed by 29
// tag-block characters was approved from a card reading `text: hello`, and the
// job carried all 34 runes; (2) the approval card renders every value through
// VisibleEscape, where anything outside printable ASCII is spelled out, with
// the length in runes beside it. The deny patterns in requests.go are a
// HEURISTIC on top (a prompt-injected agent can paraphrase past any pattern) and
// must never be described as the gate.

// NormalizeAgentText is the form an agent-composed value is screened, stored,
// shown and sent in: NFKC, so compatibility look-alikes (full-width letters,
// ligatures, the many Unicode spaces) are folded to the plain characters the
// ASCII deny patterns and the owner's eyes both read.
func NormalizeAgentText(v string) string { return norm.NFKC.String(v) }

// hiddenRune reports whether r is a character an approval card cannot show: a
// control, format (zero-width, bidi override, tag block), private-use,
// surrogate or unassigned code point, a default-ignorable one or a variation
// selector, a line/paragraph separator, or a space other than U+0020. Newline
// and tab are the two controls free text may carry (the card spells them out).
func hiddenRune(r rune) bool {
	if r == '\n' || r == '\t' || r == ' ' {
		return false
	}
	if !unicode.IsGraphic(r) { // Cc, Cf, Co, Cs, Cn, Zl, Zp
		return true
	}
	return unicode.Is(unicode.Zs, r) ||
		unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) ||
		unicode.Is(unicode.Variation_Selector, r)
}

// HiddenCharRefusal reports why v is refused for carrying a character its
// approver could not see, or "". v is expected to be NFKC already.
func HiddenCharRefusal(v string) string {
	for i, r := range v {
		if hiddenRune(r) {
			return fmt.Sprintf("it carries an invisible or non-printing character (U+%04X at byte %d); "+
				"an agent's request may contain only characters its owner can see", r, i)
		}
	}
	return ""
}

// EMOJI SEQUENCES IN POSTED TEXT. A caption written by a person carries
// emoji that are SEQUENCES, not single code points: a symbol followed by
// U+FE0F (VARIATION SELECTOR-16, "show as emoji": ☀️ 🍽️ ⛰️) or U+FE0E (its
// text twin), people and professions joined by U+200D (ZERO WIDTH JOINER:
// 👩‍💻), and keycaps (a digit, '#' or '*', an optional U+FE0F, then U+20E3:
// 1️⃣). Each of these characters is invisible ON ITS OWN, which is why
// HiddenCharRefusal refuses them; inside its sequence it is what makes the
// emoji the owner SEES, so refusing it refuses ordinary text.
//
// 🔴 ONLY INSIDE A VALID SEQUENCE. A selector at the start, after a plain
// letter or after another selector; a joiner that does not join two emoji;
// a keycap mark that does not end a keycap — each is still refused, as is
// every other hidden character (the tag block among them, flag-tag sequences
// included: they spell text the card cannot show).

// emojiBase reports whether r is a character with an emoji or a text
// presentation that a variation selector may follow (the Unicode emoji
// variation bases and the emoji blocks, as ranges; it errs WIDE only within
// symbol blocks, never onto a letter, a digit-less mark or a space).
func emojiBase(r rune) bool {
	switch {
	case r == '#' || r == '*' || (r >= '0' && r <= '9'):
		return true
	case r == 0x00A9 || r == 0x00AE || r == 0x203C || r == 0x2049 || r == 0x2122 || r == 0x2139 || r == 0x24C2 ||
		r == 0x25B6 || r == 0x25C0 || r == 0x2B50 || r == 0x2B55 || r == 0x3030 || r == 0x303D || r == 0x3297 || r == 0x3299:
		return true
	case r >= 0x2194 && r <= 0x2199, r >= 0x21A9 && r <= 0x21AA, r >= 0x231A && r <= 0x231B, r == 0x2328, r == 0x23CF,
		r >= 0x23E9 && r <= 0x23F3, r >= 0x23F8 && r <= 0x23FA, r >= 0x25AA && r <= 0x25AB, r >= 0x25FB && r <= 0x25FE,
		r >= 0x2600 && r <= 0x27BF, r >= 0x2934 && r <= 0x2935, r >= 0x2B05 && r <= 0x2B07, r >= 0x2B1B && r <= 0x2B1C:
		return true
	}
	return emojiPictograph(r)
}

// emojiPictograph reports whether r is an emoji a joiner may join: the emoji
// blocks (U+1F000-U+1FAFF, skin-tone modifiers included) and the symbol and
// dingbat blocks (U+2600-U+27BF: ♀ ♂ ⚕ ❤ …).
func emojiPictograph(r rune) bool {
	return (r >= 0x1F000 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF)
}

// HiddenCharRefusalInPost is HiddenCharRefusal for text that is POSTED to a
// venue (a draft's body, a content set's entry): the same refusal, except
// that U+FE0F/U+FE0E, U+200D and U+20E3 are taken inside a valid emoji
// sequence (see EMOJI SEQUENCES above), and only there.
func HiddenCharRefusalInPost(v string) string {
	rs := []rune(v)
	at := make([]int, len(rs))
	for i, n := 0, 0; i < len(rs); i++ {
		at[i] = n
		n += len(string(rs[i]))
	}
	refuse := func(i int) string {
		return fmt.Sprintf("it carries an invisible or non-printing character (U+%04X at byte %d) outside an emoji sequence; "+
			"an agent's request may contain only characters its owner can see", rs[i], at[i])
	}
	// prevEmoji: the rune before i is an emoji pictograph, or a selector
	// directly after one (👩🏽, ❤️ before a joiner).
	prevEmoji := func(i int) bool {
		switch {
		case i >= 1 && emojiPictograph(rs[i-1]):
			return true
		case i >= 2 && rs[i-1] == 0xFE0F && emojiPictograph(rs[i-2]):
			return true
		}
		return false
	}
	for i, r := range rs {
		switch r {
		case 0xFE0F, 0xFE0E:
			if i == 0 || !emojiBase(rs[i-1]) {
				return refuse(i)
			}
		case 0x200D:
			if !prevEmoji(i) || i+1 >= len(rs) || !emojiPictograph(rs[i+1]) {
				return refuse(i)
			}
		case 0x20E3:
			keycap := func(r rune) bool { return r == '#' || r == '*' || (r >= '0' && r <= '9') }
			if !(i >= 1 && keycap(rs[i-1])) && !(i >= 2 && rs[i-1] == 0xFE0F && keycap(rs[i-2])) {
				return refuse(i)
			}
		default:
			if hiddenRune(r) {
				return refuse(i)
			}
		}
	}
	return ""
}

// VisibleEscape renders v so that NOTHING in it is left to the eye's guess:
// printable ASCII is itself (a backslash is doubled), newline and tab are the
// two-character escapes \n and \t, and every other code point — every
// non-ASCII letter included, since a look-alike letter reads as the ASCII one
// — is \u{HEX}. The mapping is one-to-one, so the card can be decoded back to
// the exact bytes (UnescapeVisible); the approval test does exactly that.
func VisibleEscape(v string) string {
	var b strings.Builder
	for _, r := range v {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r >= 0x20 && r <= 0x7e:
			b.WriteRune(r)
		default:
			fmt.Fprintf(&b, `\u{%x}`, r)
		}
	}
	return b.String()
}

// UnescapeVisible inverts VisibleEscape. ok is false on anything VisibleEscape
// cannot have produced.
func UnescapeVisible(s string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' {
			if c < 0x20 || c > 0x7e {
				return "", false
			}
			b.WriteByte(c)
			continue
		}
		i++
		if i >= len(s) {
			return "", false
		}
		switch s[i] {
		case '\\':
			b.WriteByte('\\')
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'u':
			end := strings.IndexByte(s[i:], '}')
			if end < 3 || s[i+1] != '{' {
				return "", false
			}
			var r rune
			if _, err := fmt.Sscanf(s[i+2:i+end], "%x", &r); err != nil {
				return "", false
			}
			b.WriteRune(r)
			i += end
		default:
			return "", false
		}
	}
	return b.String(), true
}
