package mdfence

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// PROPERTY TESTS FOR THE FENCE PARSER. mdfence_test.go pins the rules one
// example at a time; these GENERATE messages from a list of blocks — each with
// a fence of a random character, length and indent, a body built to contain
// the lines that only LOOK like a fence (the other character's run, a run of
// the same character too short to close, a fence indented four spaces, an
// opener-shaped line with an info string), and prose between them that looks
// like a fence the same ways — and check that Blocks gives the list back.
//
// The expectation is the generator's own list, never a second parse: the
// rules a generated line must satisfy are stated where it is built, from the
// package comment's grammar, not by calling opening or closing.
//
// Deterministic: fixed seeds, printed in every failure.

const fencePropSeed = 20000102

// Bodies and prose mix in non-ASCII text (an emoji, an accent, a CJK
// character), tabs and lone backticks, so a byte/rune confusion or a
// whitespace rule shows up.
var fenceWords = []string{"alpha", "é", "日本", "🙂", "x", "`", "``", "~", "\t", "a b", "--", "#", ">"}

func fenceWord(r *rand.Rand) string {
	var b strings.Builder
	for n := 1 + r.Intn(4); n > 0; n-- {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(fenceWords[r.Intn(len(fenceWords))])
	}
	return b.String()
}

// fenceLike is a line that resembles a fence of ch at least n long but, by the
// package comment's grammar, neither opens nor closes one in the context it is
// generated for. inBody says whether it is inside an open block of (ch, n).
func fenceLike(r *rand.Rand, ch byte, n int, inBody bool) string {
	other := byte('~')
	if ch == '~' {
		other = '`'
	}
	switch r.Intn(4) {
	case 0: // indented four or more spaces: never a fence line
		return strings.Repeat(" ", 4+r.Intn(3)) + strings.Repeat(string(ch), n+r.Intn(3))
	case 1: // two of a fence character: too short to open anything
		return strings.Repeat(" ", r.Intn(4)) + strings.Repeat(string(ch), 2) + " " + fenceWord(r)
	case 2:
		if inBody && n > 3 { // the same character, too short to close this block
			return strings.Repeat(string(ch), 3+r.Intn(n-3))
		}
		return "x" + strings.Repeat(string(ch), 3) // not at the line's start
	default:
		if inBody { // the other character's run, or this one's followed by text
			if r.Intn(2) == 0 {
				return strings.Repeat(string(other), 3+r.Intn(4))
			}
			return strings.Repeat(string(ch), n) + " " + "x"
		}
		return "x " + strings.Repeat(string(other), 3)
	}
}

type fenceDoc struct {
	lines  []string
	blocks []Block
}

func genFenceDoc(r *rand.Rand) fenceDoc {
	var d fenceDoc
	prose := func() {
		for k := r.Intn(3); k > 0; k-- {
			if r.Intn(3) == 0 {
				d.lines = append(d.lines, fenceLike(r, "`~"[r.Intn(2)], 3, false))
			} else {
				d.lines = append(d.lines, fenceWord(r))
			}
		}
	}
	nBlocks := r.Intn(4)
	for b := 0; b < nBlocks; b++ {
		prose()
		ch := "`~"[r.Intn(2)]
		n := 3 + r.Intn(4)
		lang := ""
		if r.Intn(3) > 0 {
			lang = []string{"go", "sh", "c++", "日本", "x-y"}[r.Intn(5)]
		}
		info := lang
		if lang != "" && r.Intn(2) == 0 {
			info += strings.Repeat(" ", 1+r.Intn(2)) + "title=x ~"
		}
		if r.Intn(2) == 0 {
			info = strings.Repeat(" ", r.Intn(3)) + info
		}
		blk := Block{Lang: lang, Line: len(d.lines)}
		d.lines = append(d.lines, strings.Repeat(" ", r.Intn(4))+strings.Repeat(string(ch), n)+info)
		var body []string
		for k := r.Intn(5); k > 0; k-- {
			if r.Intn(2) == 0 {
				body = append(body, fenceLike(r, ch, n, true))
			} else if r.Intn(5) == 0 {
				body = append(body, "")
			} else {
				body = append(body, fenceWord(r))
			}
		}
		blk.Body = strings.Join(body, "\n")
		d.lines = append(d.lines, body...)
		d.blocks = append(d.blocks, blk)
		if b == nBlocks-1 && r.Intn(4) == 0 {
			// Never closed: runs to the end of the message, so nothing follows.
			// A body ending in an empty line cannot be told from one without
			// it once the message is split, so drop a trailing empty line.
			for len(body) > 0 && body[len(body)-1] == "" {
				body = body[:len(body)-1]
				d.lines = d.lines[:len(d.lines)-1]
			}
			d.blocks[b].Body = strings.Join(body, "\n")
			return d
		}
		// The closer: the same character, at least as long, indent 0..3,
		// trailing spaces allowed.
		d.lines = append(d.lines, strings.Repeat(" ", r.Intn(4))+strings.Repeat(string(ch), n+r.Intn(3))+strings.Repeat(" ", r.Intn(3)))
	}
	prose()
	return d
}

// TestPropertyBlocksGivesBackTheGeneratedBlocks is the ROUND TRIP: a message
// rendered from a list of blocks parses to exactly that list — language,
// body and opening line — with LF and with CRLF line endings alike.
func TestPropertyBlocksGivesBackTheGeneratedBlocks(t *testing.T) {
	r := rand.New(rand.NewSource(fencePropSeed))
	total := 0
	for i := 0; i < 3000; i++ {
		d := genFenceDoc(r)
		for _, eol := range []string{"\n", "\r\n"} {
			text := strings.Join(d.lines, eol)
			got := Blocks(text)
			if len(got) == 0 && len(d.blocks) == 0 {
				continue
			}
			if !reflect.DeepEqual(got, d.blocks) {
				t.Fatalf("seed %d case %d eol %q:\n%s\n got %#v\nwant %#v", fencePropSeed, i, eol, text, got, d.blocks)
			}
		}
		total += len(d.blocks)
	}
	// CONTROL: the generator spells blocks, not only empty messages.
	if total < 2000 {
		t.Fatalf("seed %d: only %d blocks across 3000 messages", fencePropSeed, total)
	}
}

// TestPropertyBlocksAreWellFormedOnArbitraryText: on any text at all (fence
// characters, spaces, CRs, newlines and multi-byte runes in random order)
// Blocks does not panic, its blocks are in increasing, non-overlapping line
// order inside the message, and each block's body is exactly the lines that
// follow its opening line, CRs removed.
func TestPropertyBlocksAreWellFormedOnArbitraryText(t *testing.T) {
	alphabet := []string{"```", "~~~", "`", "~", " ", " ", "\n", "\n", "\r", "a", "é", "🙂", "\t"}
	r := rand.New(rand.NewSource(fencePropSeed + 1))
	sawBlock := 0
	for i := 0; i < 5000; i++ {
		var b strings.Builder
		for n := r.Intn(80); n > 0; n-- {
			b.WriteString(alphabet[r.Intn(len(alphabet))])
		}
		text := b.String()
		lines := strings.Split(text, "\n")
		var blocks []Block
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Fatalf("seed %d case %d: Blocks(%q) panicked: %v", fencePropSeed+1, i, text, p)
				}
			}()
			blocks = Blocks(text)
		}()
		next := 0 // the first line a block may open on
		for k, blk := range blocks {
			if blk.Line < next || blk.Line >= len(lines) {
				t.Fatalf("seed %d case %d: block %d opens on line %d (next allowed %d, %d lines) in %q", fencePropSeed+1, i, k, blk.Line, next, len(lines), text)
			}
			var body []string
			if blk.Body != "" {
				body = strings.Split(blk.Body, "\n")
			}
			end := blk.Line + 1 + len(body)
			if end > len(lines) {
				t.Fatalf("seed %d case %d: block %d body runs past the message in %q", fencePropSeed+1, i, k, text)
			}
			for j, l := range body {
				if want := strings.TrimSuffix(lines[blk.Line+1+j], "\r"); l != want {
					t.Fatalf("seed %d case %d: block %d body line %d = %q, message line is %q", fencePropSeed+1, i, k, j, l, want)
				}
			}
			next = end + 1 // past the closing fence
			sawBlock++
		}
	}
	if sawBlock < 300 {
		t.Fatalf("seed %d: only %d blocks found in 5000 random texts — the alphabet is not reaching the parser", fencePropSeed+1, sawBlock)
	}
}

// TestPropertyProseAroundABlockDoesNotMoveIt: prepending prose lines that
// open no fence shifts every block's Line by exactly that many lines and
// changes nothing else.
func TestPropertyProseAroundABlockDoesNotMoveIt(t *testing.T) {
	r := rand.New(rand.NewSource(fencePropSeed + 2))
	for i := 0; i < 1000; i++ {
		d := genFenceDoc(r)
		base := Blocks(strings.Join(d.lines, "\n"))
		var pre []string
		for k := 1 + r.Intn(3); k > 0; k-- {
			pre = append(pre, fenceLike(r, "`~"[r.Intn(2)], 3, false))
		}
		shifted := Blocks(strings.Join(append(pre, d.lines...), "\n"))
		if len(shifted) != len(base) {
			t.Fatalf("seed %d case %d: %d blocks became %d after prefix %q", fencePropSeed+2, i, len(base), len(shifted), pre)
		}
		for k := range base {
			want := base[k]
			want.Line += len(pre)
			if shifted[k] != want {
				t.Fatalf("seed %d case %d: block %d = %#v after prefix %q, want %#v", fencePropSeed+2, i, k, shifted[k], pre, want)
			}
		}
	}
}
