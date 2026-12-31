// Package searchrank is how well a label matches what was typed into a search,
// as a TIER: the order the operator asked searches to list their matches in.
//
//	0  the label STARTS with the query            "gpt" → "gpt-4o"
//	1  a WORD in the label starts with it          "4o"  → "gpt-4o"
//	2  the query is anywhere else in the label     "pt"  → "gpt-4o"
//	3  its letters appear in the label, in order   "g4o" → "gpt-4o"
//	   or each of its words is in the label        "gpt 6 luna" → "openai/gpt-6-luna"
//	-1 no match
//
// Both sides are compared after Fold, and a word starts at the label's start or
// after any character that is not a letter or a number. An empty query (after
// Fold) matches everything at tier 0.
//
// A LIST IS SORTED BY Key, not by Tier alone: within a tier, a label in which
// every word of the query is a WHOLE word comes first — "gpt 6 luna" lists
// openai/gpt-6-luna before openai/gpt-5.6-luna, whose "6" is part of the
// number 5.6 (see Key). Past that the caller keeps its own order.
//
// 🔴 TIER 3 IS KEPT ON PURPOSE. The pickers matched letters-in-order before
// they were ranked, and an operator who types "g4o" or "mstr" expects the entry
// they always found that way. Dropped, those entries would simply vanish; kept
// LAST, they cannot push a better match down.
//
// 🔴 THE BROWSER HAS THE SAME RULE (appScript's window.musterRank for Tier,
// window.musterKey for Key), and testdata/cases.json is the ONE table both are
// held to: this package's tests read its tier rows ("cases") and its order rows
// ("orders"), and e2e/tests/pickers.spec.ts runs the browser's copy over the
// same file. WHICH SURFACES ARE HELD TO IT:
//
//   - the new-task sheet's repo, model and directory pickers (they sort by
//     window.musterKey: cbArrange), the model search's server-side cut
//     (handleOpenRouterModels) and the chief model picker (rankCatalog), both
//     sorting by Key — all of them, through the table;
//   - the composer's / and : menu, by window.musterRank (tier, then the
//     command's name length) — through the tier rows only;
//   - NOT the chief thread search, which ranks in SQL (agents.PGStore
//     .SearchSessions: ILIKE and a regexp, case-insensitive by Postgres's own
//     rules, with no Fold). It agrees with the table on ASCII; outside it the
//     differences Fold exists for (accents, final sigma, compatibility forms)
//     are not applied there.
//
// (The retired Agents list's filter ranked each card's titles with
// window.musterRank too.)
package searchrank

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Fold is the ONE normalisation a label and a query go through before they are
// compared, spelled identically in the browser (window.musterFold):
//
//  1. NFKD — compatibility forms become their plain letters and digits ("²" →
//     "2", "𝐀" → "A") and accented letters split from their accents;
//  2. combining marks and U+FEFF are dropped (so "é" matches "e", and a BOM
//     pasted with a query is not a character);
//  3. lower case, letter by letter — then the final sigma "ς" is "σ" (the
//     browser lower-cases a word-final Σ to ς, Go never does);
//  4. surrounding white space is trimmed.
func Fold(s string) string {
	s = norm.NFKD.String(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\uFEFF' || unicode.Is(unicode.M, r) {
			continue
		}
		r = unicode.ToLower(r)
		if r == 'ς' {
			r = 'σ'
		}
		b.WriteRune(r)
	}
	return strings.TrimFunc(b.String(), unicode.IsSpace)
}

func isWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }

// Key is the order a list of labels matching query is sorted in, ascending:
// 2×Tier, plus 1 when some word of the query (split on white space; the whole
// query when it is one word, or past MaxQueryWords or MaxQueryBytes) is a whole
// word of the label NOWHERE; -1 for no match. So within a tier the labels that
// hold each typed word whole come first, and ties keep the caller's order (the
// model search's: alphabetical).
//
// A WHOLE word is an occurrence with no letter or number on either side, and
// that does not continue a number after its dot: the "6" in "gpt-6-luna" is
// whole, the "6" in "gpt-5.6-luna" is not, and "ai" in "x.ai" is. A number's
// LEADING part is whole: "sonnet 5" finds claude-sonnet-5.5 as it finds
// claude-sonnet-5 (the 5.x line), not claude-sonnet-4.5. Each side is folded ONCE, here; the browser's copy is
// window.musterKey, held to the order rows of testdata/cases.json.
func Key(label, query string) int {
	q := []rune(Fold(query))
	if len(q) == 0 {
		return 0
	}
	l := []rune(Fold(label))
	t := tierOf(l, q)
	if t < 0 {
		return -1
	}
	if allWhole(l, q) {
		return 2 * t
	}
	return 2*t + 1
}

// allWhole is whether each word of folded query q is a whole word of folded
// label l (Key's rule), the words split as wordsTier splits them — or q whole,
// as one word, when wordsTier would take no words from it.
func allWhole(l, q []rune) bool {
	qs := string(q)
	words := []string{qs}
	if len(qs) <= MaxQueryBytes {
		if ws := strings.Fields(qs); len(ws) <= MaxQueryWords {
			words = ws
		}
	}
	for _, w := range words {
		if !wholeIn(l, []rune(w)) {
			return false
		}
	}
	return true
}

// wholeIn is whether w (non-empty) occurs in l as a whole word: no letter or
// number just before or after it, and not after a number's dot — a digit, then
// the dot, then w starting with a digit. A dot AFTER w is a boundary like any
// other: the 5 of "5.5" leads its number.
func wholeIn(l, w []rune) bool {
	num := unicode.IsNumber
	for i := 0; i+len(w) <= len(l); i++ {
		match := true
		for j, r := range w {
			if l[i+j] != r {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		e := i + len(w)
		if i > 0 && (isWord(l[i-1]) || l[i-1] == '.' && i > 1 && num(l[i-2]) && num(w[0])) {
			continue
		}
		if e < len(l) && isWord(l[e]) {
			continue
		}
		return true
	}
	return false
}

// The several-words rule's bounds (wordsTier): a query longer than
// MaxQueryBytes (folded, in UTF-8 bytes) or of more than MaxQueryWords words is
// no model or picker search anyone types, and gets no words match — only the
// whole-query tiers. Without them a long query cost one comparison per word
// per label: measured on GET /api/openrouter/models, 20,000 words took 3.98s
// where the whole-query tiers alone took 0.16s. The browser's copy is held to
// the same two numbers (rankJS splices them).
const (
	MaxQueryWords = 8
	MaxQueryBytes = 200
)

// Tier is how well label matches query; see the package doc. Each side is
// folded ONCE, here.
func Tier(label, query string) int {
	q := []rune(Fold(query))
	if len(q) == 0 {
		return 0
	}
	return tierOf([]rune(Fold(label)), q)
}

// tierOf is Tier of folded label l and folded query q (non-empty).
func tierOf(l, q []rune) int {
	l = append([]rune{}, l...)
	if t := tierFolded(l, q); t >= 0 {
		return t
	}
	return wordsTier(l, q)
}

// tierFolded is tiers 0-3 of folded query q (non-empty) in folded label l, by
// the whole query; -1 when none matches.
func tierFolded(l, q []rune) int {
	at := func(i int) bool { // q occurs at rune i of l
		if i+len(q) > len(l) {
			return false
		}
		for j, r := range q {
			if l[i+j] != r {
				return false
			}
		}
		return true
	}
	if at(0) {
		return 0
	}
	found := false
	for i := 1; i+len(q) <= len(l); i++ {
		if at(i) {
			found = true
			if !isWord(l[i-1]) {
				return 1
			}
		}
	}
	if found {
		return 2
	}
	k := 0
	for _, r := range l {
		if k < len(q) && r == q[k] {
			k++
		}
	}
	if k == len(q) {
		return 3
	}
	return -1
}

// wordsTier is tier 3's second way in: a query of SEVERAL words (split on
// white space) matches when EACH word matches the label on its own, at any
// tier, in any order — "gpt 6 luna" finds "openai/gpt-6-luna", whose letters
// hold no space for the whole query to match in order. -1 otherwise, for a
// one-word query (the whole-query tiers already answered it), and for a query
// past MaxQueryBytes or MaxQueryWords. l and q are folded already: no word
// folds the label again.
func wordsTier(l, q []rune) int {
	qs := string(q)
	if len(qs) > MaxQueryBytes {
		return -1
	}
	words := strings.Fields(qs)
	if len(words) < 2 || len(words) > MaxQueryWords {
		return -1
	}
	for _, w := range words {
		if tierFolded(l, []rune(w)) < 0 {
			return -1
		}
	}
	return 3
}
