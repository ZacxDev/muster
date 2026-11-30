package plugins

import "testing"

// TestPostedTextTakesEmojiSequences: the outbound screen (a draft's body, a
// content set's entry: one screen, ScreenOutbound, and the reply screen
// ScreenDraft) takes an emoji's variation selector, joiner and keycap
// inside their sequences, after the screen's own NFKC normalisation, and
// still refuses a stray selector, a joiner between letters and a hidden
// character.
func TestPostedTextTakesEmojiSequences(t *testing.T) {
	for _, body := range []string{"Hoy \u2600\ufe0f y mañana \u2601\ufe0f", "Almuerzo \U0001F37D\ufe0f listo", "Subida \u26f0\ufe0f",
		"Hecho por \U0001F469\u200d\U0001F4BB", "Paso 1\ufe0f\u20e3"} {
		if _, err := ScreenOutbound(body, nil, nil); err != nil {
			t.Errorf("ScreenOutbound(%q): %v; want accepted", body, err)
		}
		if _, err := ScreenDraft(body, nil); err != nil {
			t.Errorf("ScreenDraft(%q): %v; want accepted", body, err)
		}
	}
	for _, body := range []string{"hola\ufe0f", "\ufe0fhola", "a\u200db", "ho\u200bla"} {
		if _, err := ScreenOutbound(body, nil, nil); err == nil {
			t.Errorf("ScreenOutbound(%q): accepted; want refused", body)
		}
		if _, err := ScreenDraft(body, nil); err == nil {
			t.Errorf("ScreenDraft(%q): accepted; want refused", body)
		}
	}
}
