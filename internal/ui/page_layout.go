package ui

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/ZacxDev/muster/internal/pages"
)

// page_layout.go — the layout check page_create and page_update answer with,
// beside the phone and theme checks: a note when a page reads as a wall of
// text. Advisory and deterministic: it refuses nothing, it names the block
// and what to change.
//
// It lives HERE, beside the markdown grammar, for the phone check's reason
// (page_phone.go): what a heading, a list, a quote, a table and a code fence
// are is that grammar's (mdHeadingRe, mdBulletRe, mdOrderedRe, mdBlockquote,
// mdTableStartsAt, mdFenceRe), so the check cannot call something structure
// that the renderer draws as a paragraph.
//
// Words are counted on the markdown source: a run of non-space characters
// holding a letter or a digit (so a list's "-", a table's "|---|" and a
// heading's "#" are not words), and nothing inside a fenced code block.
//
// Only markdown blocks are read. A callout's text is short by its own bound,
// and a sections block is where long detail belongs.

const (
	// LayoutWallWords is the most words a markdown block has with no heading,
	// list, table or quote before the check calls it a wall.
	LayoutWallWords = 250
	// LayoutPageWords is the most words a page of unstructured markdown
	// blocks alone has before the check suggests a callout, stats or sections.
	LayoutPageWords = 400
	// LayoutParagraphWords is the most words one paragraph has before the
	// check says to split it.
	LayoutParagraphWords = 120
	// MaxLayoutNotes is the most layout notes one version gets; past it, one
	// more says how many were left out.
	MaxLayoutNotes = 4
)

// PageLayoutNotes is the layout check of a version's blocks, nil when there
// is nothing to say. The rules:
//
//   - a page whose blocks are all markdown, over LayoutPageWords words in
//     all, with no heading, list, table or quote anywhere: one note for the
//     page, first (a structured markdown page gets none);
//   - a markdown block over LayoutWallWords words with no heading, list,
//     table or quote: a wall;
//   - otherwise, a markdown block whose longest paragraph is over
//     LayoutParagraphWords words: split it.
//
// One note per block at most, each naming it as the phone check does
// (blocks[i], 0-based, as the call's blocks array); at most MaxLayoutNotes,
// then one saying how many more.
func PageLayoutNotes(blocks []pages.Block) []string {
	var notes []string
	more := 0
	add := func(n string) {
		if len(notes) >= MaxLayoutNotes {
			more++
			return
		}
		notes = append(notes, n)
	}
	total, allMarkdown, anyStructure := 0, len(blocks) > 0, false
	type blockScan struct {
		i              int
		words, longest int
		structured     bool
	}
	var scans []blockScan
	for i, b := range blocks {
		if b.Type != pages.BlockMarkdown {
			allMarkdown = false
			continue
		}
		words, longest, structured := layoutScan(b.Text)
		total += words
		anyStructure = anyStructure || structured
		scans = append(scans, blockScan{i, words, longest, structured})
	}
	if allMarkdown && !anyStructure && total > LayoutPageWords {
		add("the page is " + strconv.Itoa(total) + " words of markdown alone: lead with a callout or stats block for the takeaway, " +
			"and move long detail into a sections block.")
	}
	for _, s := range scans {
		at := "blocks[" + strconv.Itoa(s.i) + "] (markdown): "
		switch {
		case !s.structured && s.words > LayoutWallWords:
			add(at + "a " + strconv.Itoa(s.words) + "-word wall: break it up with headings or lists, lead with a callout or stats, or move detail into sections.")
		case s.longest > LayoutParagraphWords:
			add(at + "a " + strconv.Itoa(s.longest) + "-word paragraph: split it.")
		}
	}
	if more > 0 {
		notes = append(notes, strconv.Itoa(more)+" more like these not listed.")
	}
	return notes
}

// layoutScan walks src as the renderer does, far enough to count its words
// (fenced code left out), its longest paragraph's words, and whether it has a
// heading, a list, a table or a quote.
func layoutScan(src string) (words, longest int, structured bool) {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	lines := strings.Split(src, "\n")
	para := 0
	end := func() {
		if para > longest {
			longest = para
		}
		para = 0
	}
	for i := 0; i < len(lines); {
		line := lines[i]
		if mdFenceRe.MatchString(line) {
			end()
			for i++; i < len(lines) && !mdFenceEndRe.MatchString(lines[i]); i++ {
			}
			i++
			continue
		}
		n := layoutWords(line)
		words += n
		switch {
		case mdBlankLineRe.MatchString(line) || mdThematicBreak.MatchString(line):
			end()
		case mdHeadingRe.MatchString(line) || mdBulletRe.MatchString(line) || mdOrderedRe.MatchString(line) || mdBlockquote.MatchString(line):
			end()
			structured = true
		case mdTableStartsAt(lines, i):
			end()
			structured = true
			for i += 2; i < len(lines) && strings.Contains(lines[i], "|") && !mdBlankLineRe.MatchString(lines[i]); i++ {
				words += layoutWords(lines[i])
			}
			continue
		default:
			para += n
		}
		i++
	}
	end()
	return words, longest, structured
}

// layoutWords is the words of one line: each run of non-space characters
// holding a letter or a digit.
func layoutWords(line string) int {
	n := 0
	for _, f := range strings.Fields(line) {
		if strings.IndexFunc(f, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0 {
			n++
		}
	}
	return n
}
