package builtin

import (
	"errors"
	"strings"
	"testing"
)

// TestAProposalWithAnInvisibleCharacterIsRefused (audit F1): what an officer
// proposes for its owner to read may carry no character the owner could not
// see in the before/after — Unicode Cf (zero-width, bidi overrides and
// isolates, tag characters, the byte-order mark) or Co (private use). The
// refusal is ErrInvalid and names the character and its line, so the
// officer can remove it.
//
// 🔴 RED at 4cdcd8832: there was no such check (CheckProposedText absent;
// ProposeCharter checked CheckCharter only, which allows every one of these).
func TestAProposalWithAnInvisibleCharacterIsRefused(t *testing.T) {
	for _, c := range []struct {
		name, text, want string
	}{
		{"zero-width space", "Be brief.\nThank\u200b them.", "(U+200B, on line 2)"},
		{"bidi override", "Reply \u202egnol\u202c.", "(U+202E)"},
		{"tag character", "Be kind.\U000E0041\U000E0042", "(U+E0041)"},
		{"private use", "Sign \ue000 it.", "(U+E000)"},
		{"byte-order mark", "\ufeffBe kind.", "(U+FEFF)"},
		{"word joiner", "a\u2060b", "(U+2060)"},
		{"zero-width joiner", "a\u200db", "(U+200D)"},
	} {
		err := CheckProposedText("your proposed instructions", c.text)
		if err == nil || !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err %v, want ErrInvalid", c.name, err)
			continue
		}
		if !strings.Contains(err.Error(), "there is an invisible character in your proposed instructions "+c.want) ||
			!strings.Contains(err.Error(), "remove every invisible or formatting character") {
			t.Errorf("%s: %q does not name %s and say what to do", c.name, err, c.want)
		}
	}
	// control: visible text of every kind passes — accents, other scripts,
	// emoji, tabs and new lines
	for _, ok := range []string{"Be brief.", "Café — naïve façade", "Привет, 你好, مرحبا", "Thanks 🎉👍", "a\tb\nc\r\nd"} {
		if err := CheckProposedText("your proposed instructions", ok); err != nil {
			t.Errorf("control: %q is refused: %v", ok, err)
		}
	}
}

// TestTheOwnersOwnSaveStillAllowsAJoinedEmoji: the invisible-character rule
// is the officer's proposal's only; the owner's own Save (CheckCharter) is
// left as it was — they see what they type, and a joined emoji needs U+200D.
// An invariant guard (it held at 4cdcd8832 too), not regression coverage.
func TestTheOwnersOwnSaveStillAllowsAJoinedEmoji(t *testing.T) {
	if err := CheckCharter("Sign off with 👩\u200d💻."); err != nil {
		t.Fatalf("the owner's Save refuses a joined emoji: %v", err)
	}
}
