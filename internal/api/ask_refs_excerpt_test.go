package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/askref"
)

// TestARefExcerptKeepsItsLettersAndFlagsHiddenOnes: a reference card quoting
// a post written in Spanish draws its letters as themselves — never the
// spelled-out escapes (\u{bf}, \u{e9}) it used to — while a hidden code point
// (a bidi override) is still flagged in place and never written raw.
func TestARefExcerptKeepsItsLettersAndFlagsHiddenOnes(t *testing.T) {
	body := "¿Qué tal el menú?\nNuevo \u202esabor"
	got := askRefsHTML("a1", []askRefCard{{Kind: askref.KindContentEntry, Title: "Scheduled post", Excerpt: excerptOf(body)}})
	for _, want := range []string{"¿Qué tal el menú? Nuevo ", `data-stepup-hidden="U+202E"`, "sabor"} {
		if !strings.Contains(got, want) {
			t.Errorf("the card lacks %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{`\u{bf}`, `\u{e9}`, `\u{fa}`, "\u202e"} {
		if strings.Contains(got, bad) {
			t.Errorf("the card carries %q:\n%s", bad, got)
		}
	}
}
