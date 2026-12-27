package pagethumb

import (
	"image"
	"image/color"
)

// MinPictureSide is the shortest side Picture's source may have: a smaller one
// is an icon or a spacer, not a page's picture.
const MinPictureSide = 64

// A picture longer than these is cut to them, a wide one to its middle and a
// tall one to its top (a screenshot of a whole page starts there): all of it
// would be a sliver on the card.
const (
	maxWide     = 4 // times as wide as it is high
	maxTallHalf = 5 // halves: two and a half times as high as it is wide
)

// Picture is src's image (a GIF's first frame), upright, whole but for a very
// long one, and made small enough to fit w by h, never enlarged: what a link
// preview is drawn from (internal/linkcard DrawPicture). ErrNoThumb for one
// that cannot be decoded within the budget, an SVG and an AVIF among them, and
// for one under MinPictureSide.
//
// 🔴 MAKE'S OWN BUDGET, AND ITS CALLER HOLDS THE SAME TURN (imagecost.Turn).
// What it returns takes 4 bytes a pixel of w by h more than a thumbnail does,
// while the image is still held.
func Picture(src []byte, w, h int) (*image.NRGBA, error) {
	if len(src) == 0 || len(src) > MaxSource {
		return nil, ErrNoThumb
	}
	small := false
	img, err := decoded(src, func(img image.Image) *image.NRGBA {
		b := img.Bounds()
		if small = min(b.Dx(), b.Dy()) < MinPictureSide; small {
			return nil
		}
		if over := b.Dx() - maxWide*b.Dy(); over > 0 {
			b.Min.X += over / 2
			b.Max.X = b.Min.X + maxWide*b.Dy()
		}
		b.Max.Y = min(b.Max.Y, b.Min.Y+b.Dx()*maxTallHalf/2)
		img = part{img, b, pixelAt(img)}
		if b.Dx() <= w && b.Dy() <= h {
			return scale(img, b.Dx(), b.Dy())
		}
		if b.Dx()*h > b.Dy()*w {
			return scale(img, w, max(1, b.Dy()*w/b.Dx()))
		}
		return scale(img, max(1, b.Dx()*h/b.Dy()), h)
	})
	if err != nil || small {
		return nil, ErrNoThumb
	}
	return img, nil
}

// part is a rectangle of an image, with no copy of it.
type part struct {
	image.Image
	r  image.Rectangle
	at func(x, y int) color.RGBA64
}

func (p part) Bounds() image.Rectangle        { return p.r }
func (p part) RGBA64At(x, y int) color.RGBA64 { return p.at(x, y) }
