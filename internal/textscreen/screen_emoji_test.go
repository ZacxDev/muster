package textscreen

import (
	"strings"
	"testing"
)

// TestHiddenCharRefusalInPost: posted text takes the emoji sequences a
// person's caption carries — a variation selector after an emoji base, a
// joiner between two emoji, a keycap — and refuses each of those characters
// anywhere else, and every other hidden character as ever. The strict check
// (HiddenCharRefusal) still refuses them all: the control.
func TestHiddenCharRefusalInPost(t *testing.T) {
	accepted := map[string]string{
		"sun with VS16":            "Hoy ☀️ y mañana ☁️",
		"fork and knife with VS16": "Almuerzo 🍽️ listo",
		"mountain with VS16":       "Subida ⛰️",
		"heart with VS16":          "Gracias ❤️",
		"text presentation VS15":   "Marca ©︎ y ™︎",
		"ZWJ profession":           "Hecho por 👩‍💻",
		"ZWJ with a skin tone":     "Equipo 👩🏽‍💻",
		"ZWJ after VS16 (❤️‍🔥)":    "Así ❤️‍🔥",
		"ZWJ family":               "Familia 👨‍👩‍👧",
		"keycap with VS16":         "Paso 1️⃣ y 2️⃣",
		"keycap without VS16":      "Paso #⃣",
		"plain text and newlines":  "Hola\nmundo\ttab",
		"emoji with no sequence":   "Listo 🎉",
	}
	for name, v := range accepted {
		if why := HiddenCharRefusalInPost(v); why != "" {
			t.Errorf("%s: refused: %s", name, why)
		}
	}
	refused := map[string]string{
		"VS16 at the start":          "️hola",
		"VS16 after a letter":        "hola️",
		"VS16 after a space":         "hola ️",
		"two selectors in a row":     "☀️️",
		"another variation selector": "☀︁",
		"ZWJ between letters":        "a‍b",
		"ZWJ at the end":             "👩‍",
		"ZWJ at the start":           "‍👩",
		"ZWJ after a letter":         "a‍💻",
		"keycap after a letter":      "a⃣",
		"keycap at the start":        "⃣",
		"zero-width space":           "ho​la",
		"bidi override":              "ho‮la",
		"tag characters":             "hello" + strings.Repeat("\U000E0061", 3),
		"flag tag sequence":          "🏴\U000E0067\U000E0062\U000E007F",
		"non-breaking space":         "hola mundo",
	}
	for name, v := range refused {
		if why := HiddenCharRefusalInPost(v); why == "" {
			t.Errorf("%s: accepted; want refused", name)
		}
	}
	for _, v := range []string{"Hoy ☀️", "Hecho por 👩‍💻", "Paso 1️⃣"} {
		if HiddenCharRefusal(v) == "" {
			t.Errorf("control: the strict check accepts %q", v)
		}
	}
}
