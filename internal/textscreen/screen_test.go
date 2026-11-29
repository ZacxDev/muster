package textscreen

import (
	"fmt"
	"strings"
	"testing"
)

func TestVisibleEscapeIsOneToOne(t *testing.T) {
	for _, v := range []string{"", "plain", `back\slash`, "two\nlines\tand tab", "caf\u00E9 \u043Ek \U0001F600",
		"hello" + strings.Repeat("\U000E0041", 3), "\u202Egnp.exe", `\u{41}`, `\n`} {
		esc := VisibleEscape(v)
		for _, r := range esc {
			if r < 0x20 || r > 0x7e {
				t.Fatalf("VisibleEscape(%q) = %q carries a non-printable-ASCII rune %U", v, esc, r)
			}
		}
		back, ok := unescapeVisible(esc)
		if !ok || back != v {
			t.Fatalf("round trip of %q: escaped %q, decoded %q ok=%v", v, esc, back, ok)
		}
	}
	// Distinct inputs that LOOK alike must escape differently.
	if VisibleEscape("ok") == VisibleEscape("\u043Ek") {
		t.Fatal("a Cyrillic look-alike escapes the same as its ASCII twin")
	}
	for _, bad := range []string{`\`, `\x`, `\u{`, `\u{zz}`, "raw\nnewline", "caf\u00E9"} {
		if _, ok := unescapeVisible(bad); ok {
			t.Errorf("unescapeVisible(%q) accepted something VisibleEscape cannot produce", bad)
		}
	}
}

// unescapeVisible inverts VisibleEscape (the round trip's proof that the
// escape is one-to-one). ok is false on anything VisibleEscape
// cannot have produced.
func unescapeVisible(s string) (string, bool) {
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
