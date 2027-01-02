package pagethumb

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"strings"
	"testing"
)

func fitPNG(t *testing.T, w, h int, at func(x, y int) color.Color) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, at(x, y))
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestFitKeepsThePictureWhole: it fits the box in its own shape, nothing cut
// off, and is never enlarged.
func TestFitKeepsThePictureWhole(t *testing.T) {
	// Left edge red, right edge blue: a crop to the middle loses both.
	edges := func(w int) func(x, y int) color.Color {
		return func(x, _ int) color.Color {
			switch {
			case x < w/10:
				return color.NRGBA{255, 0, 0, 255}
			case x >= w-w/10:
				return color.NRGBA{0, 0, 255, 255}
			}
			return color.White
		}
	}
	for name, c := range map[string]struct{ w, h, wantW, wantH int }{
		"wide": {1200, 300, 960, 240}, "tall": {300, 2400, 150, 1200}, "small": {40, 30, 40, 30},
	} {
		x, err := Fit(fitPNG(t, c.w, c.h, edges(c.w)), "image/png", 960, 1200, 96<<10)
		if err != nil || x.Width != c.wantW || x.Height != c.wantH {
			t.Errorf("%s: %d by %d, %v; want %d by %d", name, x.Width, x.Height, err, c.wantW, c.wantH)
			continue
		}
		_, b64, _ := strings.Cut(x.URI, ",")
		raw, _ := base64.StdEncoding.DecodeString(b64)
		img, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		r, _, b, _ := img.At(1, c.wantH/2).RGBA()
		r2, _, b2, _ := img.At(c.wantW-2, c.wantH/2).RGBA()
		if r < b || r2 > b2 {
			t.Errorf("%s: its edges are gone", name)
		}
	}
}

// TestFitStaysUnderItsLimit: a picture no encoder makes small is made smaller
// until its file is; an SVG is passed on whole or not at all; and what is no
// picture is none.
func TestFitStaysUnderItsLimit(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	noise := fitPNG(t, 900, 900, func(int, int) color.Color {
		v := rnd.Uint32()
		return color.NRGBA{uint8(v), uint8(v >> 8), uint8(v >> 16), 255}
	})
	x, err := Fit(noise, "image/png", 960, 1200, 40<<10)
	if n := base64.StdEncoding.DecodedLen(len(x.URI) - len("data:image/jpeg;base64,")); err != nil || n > 40<<10+2 || x.Width >= 900 || x.Width < 200 {
		t.Errorf("noise: %d bytes, %d wide, %v", n, x.Width, err)
	}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
	if x, err := Fit(svg, "image/svg+xml", 960, 1200, 96<<10); err != nil || x.Width != 0 || !strings.HasPrefix(x.URI, "data:image/svg+xml;base64,") {
		t.Errorf("an SVG: %+v %v", x, err)
	}
	for name, src := range map[string][]byte{"none": nil, "a large SVG": append(svg, make([]byte, 48<<10)...), "words": []byte("words")} {
		kind := "image/svg+xml"
		if name == "words" {
			kind = "image/png"
		}
		if x, err := Fit(src, kind, 960, 1200, 96<<10); !errors.Is(err, ErrNoThumb) {
			t.Errorf("%s: %+v %v, want ErrNoThumb", name, x, err)
		}
	}
}
