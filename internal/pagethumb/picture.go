package pagethumb

import "image"

// Picture is the whole of src's image (a GIF's first frame), upright and made
// small enough to fit w by h, never enlarged: what a link preview is drawn
// from (internal/linkcard DrawPicture). ErrNoThumb for one that cannot be
// decoded within the budget, an SVG and an AVIF among them.
//
// 🔴 MAKE'S OWN BUDGET, AND ITS CALLER HOLDS THE SAME TURN (imagecost.Turn).
// What it returns takes 4 bytes a pixel of w by h more than a thumbnail does,
// while the image is still held.
func Picture(src []byte, w, h int) (*image.NRGBA, error) {
	if len(src) == 0 || len(src) > MaxSource {
		return nil, ErrNoThumb
	}
	img, err := decoded(src, func(img image.Image) *image.NRGBA {
		b := img.Bounds()
		if b.Dx() <= w && b.Dy() <= h {
			return scale(img, b.Dx(), b.Dy())
		}
		if b.Dx()*h > b.Dy()*w {
			return scale(img, w, max(1, b.Dy()*w/b.Dx()))
		}
		return scale(img, max(1, b.Dx()*h/b.Dy()), h)
	})
	if err != nil {
		return nil, ErrNoThumb
	}
	return img, nil
}
