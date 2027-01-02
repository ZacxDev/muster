package ui

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
)

// lw is n distinct words ("w1 w2 …"), one paragraph of n words.
func lw(n int) string {
	f := make([]string, n)
	for i := range f {
		f[i] = "w" + strings.Repeat("x", i%7) + "y"
	}
	return strings.Join(f, " ")
}

func lmd(s string) pages.Block { return pages.Block{Type: pages.BlockMarkdown, Text: s} }

// paras is paragraphs of the given word counts, a blank line between them.
func paras(ns ...int) string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = lw(n)
	}
	return strings.Join(out, "\n\n")
}

const (
	wallTail = "-word wall: break it up with headings or lists, lead with a callout or stats, or move detail into sections."
	paraTail = "-word paragraph: split it."
)

// TestTheLayoutCheckFindsAWall: a markdown block of LayoutWallWords+1 words
// with no heading, list, table or quote is a wall; one of LayoutWallWords-1 is
// not; and a heading anywhere in it makes the same words no wall.
func TestTheLayoutCheckFindsAWall(t *testing.T) {
	if got, want := PageLayoutNotes([]pages.Block{lmd(paras(100, 100, 51))}), []string{"blocks[0] (markdown): a 251" + wallTail}; !reflect.DeepEqual(got, want) {
		t.Errorf("251 words:\n got  %q\n want %q", got, want)
	}
	if got := PageLayoutNotes([]pages.Block{lmd(paras(100, 100, 49))}); got != nil {
		t.Errorf("249 words: %q", got)
	}
	for _, structure := range []string{"## Heading", "- a list item", "1. an ordered item", "> a quote", "| a | b |\n|---|---|\n| 1 | 2 |"} {
		if got := PageLayoutNotes([]pages.Block{lmd(structure + "\n\n" + paras(100, 100, 51))}); got != nil {
			t.Errorf("251 words after %q: %q", structure, got)
		}
	}
}

// TestTheLayoutCheckFindsALongParagraph: a paragraph of
// LayoutParagraphWords+1 words is named, one of LayoutParagraphWords-1 is
// not, in a block that is no wall.
func TestTheLayoutCheckFindsALongParagraph(t *testing.T) {
	q := pages.Block{Type: pages.BlockQuestion, ID: "q", Label: "Q"}
	if got, want := PageLayoutNotes([]pages.Block{q, lmd("## Why\n\n" + paras(30, 121, 12))}), []string{"blocks[1] (markdown): a 121" + paraTail}; !reflect.DeepEqual(got, want) {
		t.Errorf("a 121-word paragraph:\n got  %q\n want %q", got, want)
	}
	if got := PageLayoutNotes([]pages.Block{q, lmd("## Why\n\n" + paras(30, 119, 12))}); got != nil {
		t.Errorf("a 119-word paragraph: %q", got)
	}
	// A wall is said once, as a wall, not again as a paragraph.
	if got, want := PageLayoutNotes([]pages.Block{q, lmd(lw(260))}), []string{"blocks[1] (markdown): a 260" + wallTail}; !reflect.DeepEqual(got, want) {
		t.Errorf("a one-paragraph wall:\n got  %q\n want %q", got, want)
	}
}

// TestTheLayoutCheckFindsAMarkdownOnlyPage: a page of unstructured markdown
// blocks alone over LayoutPageWords words gets one page note, first; under
// it, or with a callout, stats or sections block beside it, none. Each block
// is under the wall and paragraph bounds, so only the page rule can speak.
func TestTheLayoutCheckFindsAMarkdownOnlyPage(t *testing.T) {
	page := "the page is 401 words of markdown alone: lead with a callout or stats block for the takeaway, and move long detail into a sections block."
	if got, want := PageLayoutNotes([]pages.Block{lmd(paras(100, 100)), lmd(paras(100, 101))}), []string{page}; !reflect.DeepEqual(got, want) {
		t.Errorf("401 words:\n got  %q\n want %q", got, want)
	}
	if got := PageLayoutNotes([]pages.Block{lmd(paras(100, 100)), lmd(paras(100, 99))}); got != nil {
		t.Errorf("399 words: %q", got)
	}
	for _, other := range []pages.Block{
		{Type: pages.BlockCallout, Tone: "info", Text: "x"},
		{Type: pages.BlockStats, Items: []pages.GalleryItem{{Value: "1", Label: "L"}}},
		{Type: pages.BlockSections, Items: []pages.GalleryItem{{Title: "T", Text: "x"}}},
	} {
		if got := PageLayoutNotes([]pages.Block{other, lmd(paras(100, 100)), lmd(paras(100, 101))}); got != nil {
			t.Errorf("401 words with a %s: %q", other.Type, got)
		}
	}
}

// TestAStructuredMarkdownPageHasNoPageNote: the same 401-odd words of
// markdown alone get no page note once a heading, a list or a table is
// anywhere on the page, in either block; the unstructured page (the control,
// TestTheLayoutCheckFindsAMarkdownOnlyPage) does.
func TestAStructuredMarkdownPageHasNoPageNote(t *testing.T) {
	for _, structure := range []string{"## Heading", "- a list item", "| a | b |\n|---|---|\n| 1 | 2 |"} {
		if got := PageLayoutNotes([]pages.Block{lmd(paras(100, 100)), lmd(structure + "\n\n" + paras(100, 101))}); got != nil {
			t.Errorf("401 words and %q in the second block: %q", structure, got)
		}
		if got := PageLayoutNotes([]pages.Block{lmd(structure + "\n\n" + paras(100, 100)), lmd(paras(100, 101))}); got != nil {
			t.Errorf("401 words and %q in the first block: %q", structure, got)
		}
	}
}

// TestTheLayoutCheckLeavesCodeOut: words inside a fenced code block count
// toward no rule, and a markdown syntax token (a list's -, a table's |---|)
// is not a word.
func TestTheLayoutCheckLeavesCodeOut(t *testing.T) {
	code := "```\n" + paras(130, 200) + "\n```"
	if got := PageLayoutNotes([]pages.Block{lmd(paras(100, 100) + "\n\n" + code + "\n\n" + lw(40))}); got != nil {
		t.Errorf("240 words around 330 of code: %q", got)
	}
	// The control: the same words outside a fence are a wall.
	if got := PageLayoutNotes([]pages.Block{lmd(paras(100, 100) + "\n\n" + paras(130, 200) + "\n\n" + lw(40))}); len(got) == 0 {
		t.Error("the same words unfenced have no note")
	}
	if n := layoutWords("- | --- | a1 *b* ## ` c"); n != 3 {
		t.Errorf("layoutWords: %d, want 3 (a1, *b*, c)", n)
	}
}

// TestAWellMadeLongPageHasNoLayoutNotes: 1,000 words led by a callout and
// stats, under headings, in lists and short paragraphs, with detail in
// sections, gets no layout note.
func TestAWellMadeLongPageHasNoLayoutNotes(t *testing.T) {
	blocks := []pages.Block{
		{Type: pages.BlockCallout, Tone: "success", Title: "Shipped", Text: lw(40)},
		{Type: pages.BlockStats, Items: []pages.GalleryItem{{Value: "42", Label: "Signups", Change: "+3", Tone: "good"}}},
		lmd("## What changed\n\n" + paras(80, 90, 60) + "\n\n- " + lw(30) + "\n- " + lw(30)),
		lmd("## Why\n\n" + paras(110, 100, 100) + "\n\n| a | b |\n|---|---|\n| " + lw(20) + " | x |"),
		{Type: pages.BlockSections, Items: []pages.GalleryItem{{Title: "Full log", Text: lw(400)}}},
	}
	if got := PageLayoutNotes(blocks); got != nil {
		t.Errorf("a well-made page: %q", got)
	}
}

// TestTheLayoutNotesAreBounded: past MaxLayoutNotes, one line says how many
// more.
func TestTheLayoutNotesAreBounded(t *testing.T) {
	var blocks []pages.Block
	for i := 0; i < 6; i++ {
		blocks = append(blocks, lmd(lw(251+i)))
	}
	want := []string{
		"the page is 1521 words of markdown alone: lead with a callout or stats block for the takeaway, and move long detail into a sections block.",
		"blocks[0] (markdown): a 251" + wallTail,
		"blocks[1] (markdown): a 252" + wallTail,
		"blocks[2] (markdown): a 253" + wallTail,
		"3 more like these not listed.",
	}
	if got := PageLayoutNotes(blocks); !reflect.DeepEqual(got, want) {
		t.Errorf("seven notes:\n got  %q\n want %q", got, want)
	}
}

// TestThePhoneCheckReadsTheDisplayBlocksMarkdown: a callout's text and each
// section's text are checked as a markdown block's is, named by the block
// (and the section, from 1); a stats block holds no markdown.
func TestThePhoneCheckReadsTheDisplayBlocksMarkdown(t *testing.T) {
	wide := "| a | b | c | d | e | f |\n|---|---|---|---|---|---|\n| 1 | 2 | 3 | 4 | 5 | 6 |"
	table := "a table with 6 columns is cramped on a phone (it scrolls sideways). Keep a table to 5 columns or fewer: split it, or make the extra columns a list under a heading per row."
	got := PagePhoneNotes([]pages.Block{
		{Type: pages.BlockCallout, Tone: "info", Text: wide},
		{Type: pages.BlockSections, Items: []pages.GalleryItem{{Title: "A", Text: "fine"}, {Title: "B", Text: wide}}},
		{Type: pages.BlockStats, Items: []pages.GalleryItem{{Value: "| a | b | c | d | e | f |", Label: "x"}}},
	})
	want := []string{"blocks[0] (callout): " + table, "blocks[1] (sections) item 2: " + table}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the phone notes:\n got  %q\n want %q", got, want)
	}
}
