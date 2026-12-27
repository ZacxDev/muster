package linkcard

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
)

// THE PICTURE CARD. Every picture here is drawn by the test.

// filled is a w×h picture of what at says.
func filled(w, h int, at func(x, y int) color.RGBA) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, at(x, y))
		}
	}
	return img
}

func plain(w, h int, c color.RGBA) image.Image {
	return filled(w, h, func(int, int) color.RGBA { return c })
}

var white, black, red = color.RGBA{255, 255, 255, 255}, color.RGBA{0, 0, 0, 255}, color.RGBA{200, 30, 30, 255}

// noise is a picture that compresses as badly as one can.
func noise(w, h int) image.Image {
	r := rand.New(rand.NewPCG(1, 2))
	return filled(w, h, func(int, int) color.RGBA {
		return color.RGBA{uint8(r.IntN(256)), uint8(r.IntN(256)), uint8(r.IntN(256)), 255}
	})
}

func drawnPicture(t *testing.T, c Card, pic image.Image) (image.Image, []byte) {
	t.Helper()
	c.Colours, c.PictureID = testColours, "p"
	b, err := DrawPicture(c, pic)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 1200, 630) {
		t.Fatalf("the card is %v, want 1200x630", img.Bounds())
	}
	return img, b
}

// luminance is a colour's relative luminance (WCAG 2).
func luminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	lin := func(v uint32) float64 {
		s := float64(v) / 0xffff
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

// TestTheWordsAreReadableOnAnyPicture: behind the title and the name, in the
// margin beside them, white keeps a contrast of 4.5 to 1 whatever the picture
// is, for one line of title and for three. The top of the card, the control,
// is the picture as it was.
func TestTheWordsAreReadableOnAnyPicture(t *testing.T) {
	const most = 1.05/4.5 - 0.05
	for name, pic := range map[string]image.Image{
		"white": plain(1600, 900, white),
		"busy":  noise(1200, 630),
		"checks": filled(1600, 900, func(x, y int) color.RGBA {
			if (x/40+y/40)%2 == 0 {
				return white
			}
			return red
		}),
		"portrait": plain(700, 1260, white),
	} {
		for _, c := range []struct {
			title string
			from  int // the first row of the title's first line
		}{{"Launch plan", 458}, {strings.Repeat("Quarterly review of everything ", 6), 354}} {
			img, _ := drawnPicture(t, Card{Title: c.title, Name: "Example Studio"}, pic)
			for y := c.from; y < 586; y++ {
				for _, x := range []int{8, 30, 50, 1170} {
					if l := luminance(img.At(x, y)); l > most {
						t.Fatalf("%s, %.12q: at %d,%d the ground's luminance is %.3f, more than %.3f", name, c.title, x, y, l, most)
					}
				}
			}
			if name == "white" && luminance(img.At(600, 40)) < 0.95 {
				t.Errorf("control: the top of a white picture is %v", img.At(600, 40))
			}
		}
	}
}

// TestAPictureFillsTheCardOrIsShownWhole: an ordinary shape is cut to the
// card; one that would lose more than half, or be enlarged past twice, is
// shown whole over a darkened blur, with no bar of the ground at its sides.
func TestAPictureFillsTheCardOrIsShownWhole(t *testing.T) {
	near := func(a, b color.Color) bool {
		x, y := color.RGBAModel.Convert(a).(color.RGBA), color.RGBAModel.Convert(b).(color.RGBA)
		d := func(p, q uint8) int { return max(int(p)-int(q), int(q)-int(p)) }
		return d(x.R, y.R)+d(x.G, y.G)+d(x.B, y.B) < 24
	}
	for name, c := range map[string]struct {
		w, h int
		cut  bool
	}{
		"16:9": {1600, 900, true}, "4:3": {1200, 900, true}, "square": {900, 900, true}, "21:9": {1470, 630, true},
		"portrait": {900, 1200, false}, "tall": {200, 1260, false}, "wide": {1600, 300, false}, "small": {300, 160, false},
	} {
		img, _ := drawnPicture(t, Card{}, plain(c.w, c.h, red))
		if got := near(img.At(4, 4), red); got != c.cut {
			t.Errorf("%s: its corner is %v; cut to fill: %v, want %v", name, img.At(4, 4), got, c.cut)
		}
		if !near(img.At(600, 200), red) {
			t.Errorf("%s: its middle is %v", name, img.At(600, 200))
		}
		if near(img.At(4, 300), testColours.Ground) {
			t.Errorf("%s: a bar of the ground is at its side", name)
		}
	}
}

// TestAPictureCardIsLight: even noise is under the size chat apps take.
func TestAPictureCardIsLight(t *testing.T) {
	_, b := drawnPicture(t, Card{Title: "Launch plan", Name: "Example Studio"}, noise(1200, 630))
	if len(b) > 300<<10 {
		t.Errorf("a card of noise is %d KiB, want at most 300", len(b)>>10)
	}
}

// TestADarkLogoIsSeenOnTheFade: the logo has a tile of the theme's ground
// behind it, so one drawn for a light theme is not lost; without a logo there
// is none.
func TestADarkLogoIsSeenOnTheFade(t *testing.T) {
	light := testColours
	light.Ground = color.RGBA{250, 250, 248, 255}
	at := func(logo []byte) color.Color {
		b, err := DrawPicture(Card{Title: "Launch plan", Logo: logo, Colours: light}, plain(1200, 630, black))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		return img.At(67, 562) // the tile's edge, left of the logo
	}
	if l := luminance(at(testLogo(t, 300, 300))); l < 0.8 {
		t.Errorf("beside the logo the luminance is %.2f, want the light ground's", l)
	}
	if l := luminance(at(nil)); l > 0.1 {
		t.Errorf("control: with no logo it is %.2f", l)
	}
}

// TestATransparentPictureIsOnTheThemesGround, and a tiny one draws too.
func TestATransparentPictureIsOnTheThemesGround(t *testing.T) {
	img, _ := drawnPicture(t, Card{}, image.NewRGBA(image.Rect(0, 0, 1200, 630)))
	if l := luminance(img.At(600, 100)); l > 0.03 {
		t.Errorf("the ground is %v", img.At(600, 100))
	}
	drawnPicture(t, Card{Title: "x"}, plain(1, 1, red))
}

// TestTheTitleCardsAddressIsUnchanged: a card with no picture has the key it
// had before there were pictures (read from the code before them), so no
// page's title card got a new address; a picture's differs, by which picture
// it is.
func TestTheTitleCardsAddressIsUnchanged(t *testing.T) {
	c := Card{Title: "Launch plan", Name: "Example Studio", LogoID: "e1", Colours: testColours}
	if was := "e1cb69c7cb23c4265fc4fc6e480c9a86"; c.Key() != was {
		t.Errorf("its key is %s, was %s", c.Key(), was)
	}
	one, two := c, c
	one.PictureID, two.PictureID = "a", "b"
	if one.Key() == c.Key() || one.Key() == two.Key() {
		t.Error("two pictures, or one and none, have one key")
	}
}
