package pagethumb

import (
	"errors"
	"image"
	"image/color"
	"testing"

	"github.com/ZacxDev/muster/internal/imagecost/imagecosttest"
)

// TestAWholePictureIsMadeToFit: all of it, in its own shape, within the box,
// and one already within it as it is.
func TestAWholePictureIsMadeToFit(t *testing.T) {
	for name, c := range map[string]struct{ w, h, toW, toH int }{
		"landscape": {2400, 1200, 1600, 800}, "portrait": {1000, 2400, 525, 1260}, "within": {300, 200, 300, 200},
	} {
		got, err := Picture(pngOf(t, image.NewGray(image.Rect(0, 0, c.w, c.h))), 1600, 1260)
		if err != nil || got.Bounds() != image.Rect(0, 0, c.toW, c.toH) {
			t.Errorf("%s: %v %v, want %dx%d", name, got.Bounds(), err, c.toW, c.toH)
		}
	}
}

// TestAVeryLongPictureIsCut: a banner to its middle and a tall one to its top,
// however thin the whole would have been, so neither is a sliver; and one
// whose own short side is under 64 pixels is refused.
func TestAVeryLongPictureIsCut(t *testing.T) {
	marked := func(w, h, from, to int, tall bool) []byte {
		img := image.NewGray(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				if at := map[bool]int{true: y, false: x}[tall]; at >= from && at < to {
					img.SetGray(x, y, color.Gray{255})
				}
			}
		}
		return pngOf(t, img)
	}
	for name, c := range map[string]struct {
		src      []byte
		toW, toH int
	}{
		"banner": {marked(2400, 90, 1020, 1380, false), 360, 90}, "tall": {marked(390, 8000, 0, 975, true), 390, 975},
		"large banner": {marked(4800, 480, 1440, 3360, false), 1600, 400},
	} {
		got, err := Picture(c.src, 1600, 1260)
		if err != nil || got.Bounds() != image.Rect(0, 0, c.toW, c.toH) {
			t.Errorf("%s: %v %v, want %dx%d", name, got.Bounds(), err, c.toW, c.toH)
			continue
		}
		for _, p := range []image.Point{{2, 2}, {c.toW - 3, c.toH - 3}} {
			if r, _, _, _ := got.At(p.X, p.Y).RGBA(); r < 0xf000 {
				t.Errorf("%s: %v is not of the part kept", name, p)
			}
		}
	}
	for name, src := range map[string][]byte{"flat": marked(2400, 63, 0, 0, false), "thin": marked(63, 900, 0, 0, true)} {
		if _, err := Picture(src, 1600, 1260); !errors.Is(err, ErrNoThumb) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
}

// TestAWholePictureHasTheSameBudget: what no thumbnail is made of, by its
// header, its size or its kind, no picture is either. Just under each limit of
// the header's, the control, one is.
func TestAWholePictureHasTheSameBudget(t *testing.T) {
	for name, src := range map[string][]byte{
		"too much memory": imagecosttest.PNG(2900, 2900, 6, 16, false),
		"too many pixels": imagecosttest.PNG(4097, 4097, 0, 8, false),
		"too large":       append(imagecosttest.PNG(100, 100, 2, 8, false), make([]byte, MaxSource)...),
		"SVG":             []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="800" height="500"/>`),
		"empty":           nil,
	} {
		if got, err := Picture(src, 1600, 1260); !errors.Is(err, ErrNoThumb) {
			t.Errorf("%s: %v %v, want refused", name, got != nil, err)
		}
	}
	for name, src := range map[string][]byte{"memory": imagecosttest.PNG(2850, 2850, 6, 16, false), "pixels": imagecosttest.PNG(4090, 4090, 0, 8, false)} {
		if _, err := Picture(src, 1600, 1260); err != nil {
			t.Errorf("control: just under the limit of %s: %v", name, err)
		}
	}
}
