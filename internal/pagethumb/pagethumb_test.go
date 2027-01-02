package pagethumb

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"runtime"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/imagecost/imagecosttest"
)

func pngOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// drawn is a data: URI's type and picture.
func drawn(t *testing.T, uri string) (string, image.Image) {
	t.Helper()
	ct, b64, ok := strings.Cut(strings.TrimPrefix(uri, "data:"), ";base64,")
	raw, err := base64.StdEncoding.DecodeString(b64)
	if !ok || err != nil {
		t.Fatalf("not a data: URI: %.60s %v", uri, err)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return ct, img
}

// TestAPictureIsCroppedAndScaled: a large picture becomes a 320x240 card and
// a 96 square icon, of its middle; one smaller than that is not enlarged; one
// with transparency stays a PNG.
func TestAPictureIsCroppedAndScaled(t *testing.T) {
	wide := image.NewRGBA(image.Rect(0, 0, 2000, 600))
	for y := range 600 {
		for x := range 2000 {
			c := color.RGBA{200, 0, 0, 255} // the edges are red, the middle blue
			if x >= 500 && x < 1500 {
				c = color.RGBA{0, 0, 200, 255}
			}
			wide.SetRGBA(x, y, c)
		}
	}
	th, err := Make(pngOf(t, wide), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	for name, x := range map[string]struct {
		uri  string
		w, h int
	}{"card": {th.Card, 320, 240}, "icon": {th.Icon, 96, 96}} {
		ct, img := drawn(t, x.uri)
		if img.Bounds().Dx() != x.w || img.Bounds().Dy() != x.h || ct != "image/jpeg" {
			t.Errorf("%s: %s %v, want a %dx%d JPEG", name, ct, img.Bounds(), x.w, x.h)
		}
		if r, _, b, _ := img.At(3, 3).RGBA(); r > b {
			t.Errorf("%s: its corner is the picture's edge, not its middle", name)
		}
	}
	small := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	small.SetNRGBA(1, 1, color.NRGBA{9, 9, 9, 128})
	th, err = Make(pngOf(t, small), "")
	if err != nil {
		t.Fatal(err)
	}
	if ct, img := drawn(t, th.Card); ct != "image/png" || img.Bounds().Dx() != 40 {
		t.Errorf("a small transparent picture: %s %v", ct, img.Bounds())
	}
}

// TestAPhonePhotoIsDrawnUpright: a JPEG whose camera says "turn me right"
// (EXIF orientation 6) is.
func TestAPhonePhotoIsDrawnUpright(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 80, 60))
	for y := range 60 {
		for x := range 80 {
			c := color.RGBA{0, 0, 220, 255}
			if x < 40 {
				c = color.RGBA{220, 0, 0, 255} // stored left is held top
			}
			img.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	exif := "Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00"
	seg := append([]byte{0xff, 0xe1, 0, byte(len(exif) + 2)}, exif...)
	photo := append(append([]byte{0xff, 0xd8}, seg...), b.Bytes()[2:]...)
	if o := orientation(photo); o != 6 {
		t.Fatalf("orientation %d", o)
	}
	for name, x := range map[string]struct {
		src []byte
		red [2]int
	}{"turned": {photo, [2]int{30, 4}}, "control: as stored": {b.Bytes(), [2]int{4, 30}}} {
		th, err := Make(x.src, "image/jpeg")
		if err != nil {
			t.Fatal(err)
		}
		_, got := drawn(t, th.Card)
		if r, _, bl, _ := got.At(x.red[0], x.red[1]).RGBA(); r < bl {
			t.Errorf("%s: the red half is not where it is held (%v)", name, got.Bounds())
		}
	}
}

// TestWhatIsNotDecoded: a file over a bound, a damaged one and one that is no
// picture make none; a small SVG is passed on whole and a large one is not.
func TestWhatIsNotDecoded(t *testing.T) {
	big := pngOf(t, image.NewGray(image.Rect(0, 0, 1, 1)))
	// Its header says 60000 by 60000 (the checksum over it corrected by
	// nothing: DecodeConfig refuses the chunk, or the pixel bound does).
	huge := bytes.Clone(big)
	copy(huge[16:], []byte{0, 0, 0xea, 0x60, 0, 0, 0xea, 0x60})
	for name, src := range map[string][]byte{"empty": nil, "too many pixels": huge, "truncated": big[:len(big)-20], "text": []byte("hello"),
		"too large": append(bytes.Clone(big), make([]byte, MaxSource)...)} {
		if th, err := Make(src, "image/png"); err == nil {
			t.Errorf("%s: %+v", name, th)
		}
	}
	if _, err := decodeCard(pngOf(t, image.NewGray(image.Rect(0, 0, 4097, 4097)))); err != ErrNoThumb {
		t.Errorf("4097x4097, past the pixel bound: %v", err)
	}
	// Within the pixel bound, and past what decoding may take: refused before
	// it is decoded, so the refusal itself takes next to nothing.
	for name, src := range map[string][]byte{"a progressive CMYK JPEG": imagecosttest.JPEG(2000, 2000, 4, true, false),
		"an interlaced 16-bit PNG": imagecosttest.PNG(2100, 2100, 6, 16, true)} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := Make(src, "")
		runtime.ReadMemStats(&after)
		if took := after.TotalAlloc - before.TotalAlloc; err != ErrNoThumb || took > 1<<20 {
			t.Errorf("%s: %v, having taken %d bytes", name, err, took)
		}
	}
	// An ordinary phone photo and a large screenshot are not.
	for name, src := range map[string][]byte{"a 12-megapixel photo": imagecosttest.JPEG(4032, 3024, 3, false, true), "a 3840x2160 screenshot": imagecosttest.PNG(3840, 2160, 2, 8, false)} {
		if _, err := Make(src, ""); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
	if th, err := Make(svg, "image/svg+xml"); err != nil || !strings.HasPrefix(th.Card, "data:image/svg+xml;base64,") {
		t.Errorf("a small SVG: %+v %v", th, err)
	}
	if _, err := Make(append(svg, make([]byte, maxWhole)...), "image/svg+xml"); err == nil {
		t.Error("a large SVG was passed on whole")
	}
}
