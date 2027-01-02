package linkcard

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"golang.org/x/image/font"
)

// Every title, name and logo here is invented.

var testColours = Colours{Ground: color.RGBA{17, 15, 28, 255}, Text: color.RGBA{238, 235, 247, 255},
	Name: color.RGBA{195, 189, 217, 255}, Accent: color.RGBA{228, 181, 86, 255}}

// testLogo is a w×h logo of one colour.
func testLogo(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = []byte{90, 169, 240, 255}[i%4]
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// drawn is c's picture, decoded and as bytes.
func drawn(t *testing.T, file string, c Card) (image.Image, []byte) {
	t.Helper()
	b, err := Draw(c)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if got := img.Bounds(); got != image.Rect(0, 0, 1200, 630) {
		t.Fatalf("%s is %v, want 1200x630", file, got)
	}
	return img, b
}

// inked counts the pixels of r that are not the ground.
func inked(img image.Image, r image.Rectangle) int {
	n := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if color.RGBAModel.Convert(img.At(x, y)) != testColours.Ground {
				n++
			}
		}
	}
	return n
}

// TestACardIsAPictureOfTheRightSize: every shape of card decodes at 1200x630,
// draws something, and leaves its side margins clear however long the title.
func TestACardIsAPictureOfTheRightSize(t *testing.T) {
	logo := testLogo(t, 300, 300)
	for name, c := range map[string]Card{
		"short":        {Title: "Launch plan", Name: "Example Studio", Logo: logo},
		"long":         {Title: strings.TrimSpace(strings.Repeat("Quarterly review of everything we shipped ", 5))[:200], Name: "Example Studio", Logo: logo},
		"three-lines":  {Title: "Which of these four homepage directions should we take into the next round?", Name: "Example Studio"},
		"one-word":     {Title: strings.Repeat("W", 200), Name: strings.Repeat("W", 64), Logo: testLogo(t, 1024, 20)},
		"accents":      {Title: "Žluťoučký kůň — Ωμέγα, Привет", Name: "Example Studio", Logo: testLogo(t, 20, 1024)},
		"unbranded":    {Title: "Launch plan"},
		"no-title":     {Title: "発表の計画", Name: "Example Studio", Logo: logo},
		"wordmark":     {Title: "発表の計画", Name: "Example Studio", Logo: testLogo(t, 900, 200), LogoShowsName: true},
		"nothing":      {Title: "🚀"},
		"broken-logo":  {Title: "Launch plan", Name: "Example Studio", Logo: []byte("not a png"), LogoShowsName: true},
		"nothing-long": {Title: "🚀", Name: strings.Repeat("W", 64)},
	} {
		t.Run(name, func(t *testing.T) {
			c.Colours = testColours
			img, _ := drawn(t, name, c)
			if inked(img, image.Rect(margin, 40, Width-margin, Height-40)) == 0 {
				t.Error("the card is blank")
			}
			// A glyph may lean a few pixels past its advance.
			if n := inked(img, image.Rect(0, 12, margin-8, Height)) + inked(img, image.Rect(Width-margin+8, 12, Width, Height)); n != 0 {
				t.Errorf("%d pixels drawn in the side margins", n)
			}
			if n := inked(img, image.Rect(0, Height-40, Width, Height)); n != 0 {
				t.Errorf("%d pixels drawn in the bottom margin", n)
			}
		})
	}
}

// TestATitleTheFontLacksIsNotDrawn: one character without a glyph anywhere in
// the title gives exactly the card of no title; a title of covered characters
// (the control) does not.
func TestATitleTheFontLacksIsNotDrawn(t *testing.T) {
	base := Card{Name: "Example Studio", Logo: testLogo(t, 300, 300), Colours: testColours}
	_, none := drawn(t, "none", base)
	for _, title := range []string{"発表の計画", "Launch 🚀", "خطة الإطلاق", "תוכנית", "Cafe\u0301", "done ✓"} {
		c := base
		c.Title = title
		if _, got := drawn(t, "lacks", c); !bytes.Equal(got, none) {
			t.Errorf("%q was drawn, though the font lacks a character of it", title)
		}
	}
	for _, title := range []string{"Launch plan", "Café “Ωμέγα” — Привет…"} {
		c := base
		c.Title = title
		if _, got := drawn(t, "has", c); bytes.Equal(got, none) {
			t.Errorf("control: %q was not drawn", title)
		}
	}
}

// TestALongTitleEndsInAnEllipsis: what does not fit in the last line is cut,
// and every line fits.
func TestALongTitleEndsInAnEllipsis(t *testing.T) {
	f, err := fonts()
	if err != nil {
		t.Fatal(err)
	}
	face, err := newFace(f.bold, 62)
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("word ", 40) + strings.Repeat("x", 90)
	for _, l := range wrap(face, long, 1040) {
		if w := font.MeasureString(face, l).Ceil(); w > 1040 {
			t.Errorf("a line is %d wide: %q", w, l)
		}
	}
	got := cut(face, strings.Repeat("x", 90), 1040)
	if !strings.HasSuffix(got, "x…") || font.MeasureString(face, got).Ceil() > 1040 {
		t.Errorf("cut = %q", got)
	}
	if got := cut(face, "short", 1040); got != "short" {
		t.Errorf("cut(short) = %q", got)
	}
}

// TestALogoLargerThanMusterStoresIsNotDecoded: it is refused by its header.
func TestALogoLargerThanMusterStoresIsNotDecoded(t *testing.T) {
	if decodeLogo(testLogo(t, 1025, 1)) != nil {
		t.Error("a 1025 pixel wide logo was decoded")
	}
	if decodeLogo(testLogo(t, 1024, 1)) == nil {
		t.Error("control: a 1024 pixel wide logo was refused")
	}
}

// TestTheKeyChangesWithWhatIsDrawn: each field has its own say, and equal
// cards agree.
func TestTheKeyChangesWithWhatIsDrawn(t *testing.T) {
	base := Card{Title: "a", Name: "b", LogoID: "e1", Colours: testColours}
	seen := map[string]string{base.Key(): "base"}
	if (Card{Title: "a", Name: "b", LogoID: "e1", Colours: testColours}).Key() != base.Key() {
		t.Error("equal cards have different keys")
	}
	for name, change := range map[string]func(*Card){
		"title":  func(c *Card) { c.Title = "ab" },
		"name":   func(c *Card) { c.Name = "" },
		"logo":   func(c *Card) { c.LogoID = "e2" },
		"shows":  func(c *Card) { c.LogoShowsName = true },
		"colour": func(c *Card) { c.Colours.Accent.R++ },
	} {
		c := base
		change(&c)
		if prev, dup := seen[c.Key()]; dup {
			t.Errorf("changing the %s gives the key of %s", name, prev)
		}
		seen[c.Key()] = name
	}
}
