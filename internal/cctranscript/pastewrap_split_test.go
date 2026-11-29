package cctranscript

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestSplitPastedContent pins the view's reading of the CLI's paste wrapper
// with literal expected segments.
func TestSplitPastedContent(t *testing.T) {
	P := func(s string) PastedSegment { return PastedSegment{Text: s, Pasted: true} }
	T := func(s string) PastedSegment { return PastedSegment{Text: s} }
	for _, c := range []struct {
		name string
		in   string
		want []PastedSegment
	}{
		{"empty", "", nil},
		{"no wrapper", "just text <b>", []PastedSegment{T("just text <b>")}},
		{"single block, as the CLI writes it",
			"\n\n<pasted_content id=\"fb3a\">\nline one\nline two\n</pasted_content id=\"fb3a\">\n",
			[]PastedSegment{T("\n\n"), P("line one\nline two"), T("\n")}},
		{"text around a block",
			"before <pasted_content id=\"a1\">\nbody\n</pasted_content id=\"a1\"> after",
			[]PastedSegment{T("before "), P("body"), T(" after")}},
		{"multiple blocks",
			"x<pasted_content id=\"a\">\none\n</pasted_content id=\"a\">y<pasted_content id=\"b\">\ntwo\n</pasted_content id=\"b\">z",
			[]PastedSegment{T("x"), P("one"), T("y"), P("two"), T("z")}},
		{"plain closing tag",
			"<pasted_content id=\"c0de\">\nbody\n</pasted_content>",
			[]PastedSegment{P("body")}},
		{"bare opening tag with a plain close",
			"<pasted_content>body</pasted_content>",
			[]PastedSegment{P("body")}},
		{"id mismatch is plain text",
			"<pasted_content id=\"a\">\nbody\n</pasted_content id=\"b\">",
			[]PastedSegment{T("<pasted_content id=\"a\">\nbody\n</pasted_content id=\"b\">")}},
		{"unclosed tag is plain text",
			"start <pasted_content id=\"a\">\nnever closed",
			[]PastedSegment{T("start <pasted_content id=\"a\">\nnever closed")}},
		{"malformed opening tag is plain text",
			"<pasted_content id=\"\">x</pasted_content> <pasted_content id=a>y</pasted_content id=\"a\">",
			[]PastedSegment{T("<pasted_content id=\"\">x</pasted_content> <pasted_content id=a>y</pasted_content id=\"a\">")}},
		{"stray closing tag is plain text",
			"a </pasted_content id=\"a\"> b",
			[]PastedSegment{T("a </pasted_content id=\"a\"> b")}},
		{"a fake close with another id is body; the matching one ends it",
			"<pasted_content id=\"a\">\nevil</pasted_content id=\"b\"><script>alert(1)</script>\n</pasted_content id=\"a\">tail",
			[]PastedSegment{P("evil</pasted_content id=\"b\"><script>alert(1)</script>"), T("tail")}},
		{"a block opened without an id is not ended by a close with one",
			"<pasted_content>x</pasted_content id=\"a\">",
			[]PastedSegment{T("<pasted_content>x</pasted_content id=\"a\">")}},
		{"a mismatched open is text, the well-formed block after it is a block",
			"<pasted_content id=\"z\"> <pasted_content id=\"q\">\nok\n</pasted_content id=\"q\">",
			[]PastedSegment{T("<pasted_content id=\"z\"> "), P("ok")}},
		{"the CLI's escaping is undone after the split, never a delimiter",
			"<pasted_content id=\"a\">\nsee <\\/pasted_content id=\"a\"> here\n</pasted_content id=\"a\"> and <\\pasted_content>",
			[]PastedSegment{P("see </pasted_content id=\"a\"> here"), T(" and <pasted_content>")}},
		{"CRLF at the body's edges is the CLI's, trimmed once",
			"<pasted_content id=\"r\">\r\nbody\r\nmore\r\n</pasted_content id=\"r\">",
			[]PastedSegment{P("body\r\nmore")}},
		{"empty block is kept",
			"<pasted_content id=\"e\">\n</pasted_content id=\"e\">",
			[]PastedSegment{P("")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := SplitPastedContent(c.in); !reflect.DeepEqual(got, c.want) {
				t.Errorf("SplitPastedContent(%q)\n got %#v\nwant %#v", c.in, got, c.want)
			}
		})
	}
}

func TestPastedPlainText(t *testing.T) {
	for in, want := range map[string]string{
		"plain": "plain",
		"hi <pasted_content id=\"a\">\nbody\n</pasted_content id=\"a\">": "hi body",
		"<pasted_content id=\"a\">x</pasted_content id=\"b\">":           "<pasted_content id=\"a\">x</pasted_content id=\"b\">",
	} {
		if got := PastedPlainText(in); got != want {
			t.Errorf("PastedPlainText(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSplitPastedContentIsLinear: adversarial input — a megabyte of opening
// tags no close ends, and of pairs whose ids never match — is read in one
// pass. Quadratic, the first took 10.4 s (measured at 1b25bd6d4); the bound
// is generous for a slow, -race CI runner, and far below that.
func TestSplitPastedContentIsLinear(t *testing.T) {
	for name, in := range map[string]string{
		"unclosed opens":      strings.Repeat(`<pasted_content id="a">x`, 1<<20/24),
		"mismatched pairs":    strings.Repeat(`<pasted_content id="a">x</pasted_content id="b">`, 1<<20/48),
		"bare opens, id ends": strings.Repeat(`<pasted_content>x</pasted_content id="z">`, 1<<20/42),
	} {
		start := time.Now()
		segs := SplitPastedContent(in)
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: %d bytes took %v", name, len(in), d)
		}
		if len(segs) != 1 || segs[0].Pasted {
			t.Errorf("%s: %d segments; want the one plain run", name, len(segs))
		}
	}
}

func TestCutLeadingPastedOpenTag(t *testing.T) {
	for in, want := range map[string]string{
		` <pasted_content id="fb3a"> the message…`: "the message…",
		"<pasted_content>\nbody":                   "body",
		"no tag <pasted_content id=\"a\">":         "no tag <pasted_content id=\"a\">",
		`<pasted_content id=""> x`:                 `<pasted_content id=""> x`,
	} {
		if got, _ := CutLeadingPastedOpenTag(in); got != want {
			t.Errorf("CutLeadingPastedOpenTag(%q) = %q, want %q", in, got, want)
		}
	}
}
