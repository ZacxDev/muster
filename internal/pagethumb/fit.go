package pagethumb

import "image"

// Fitted is a picture made to be read: a data: URI and its size in pixels, 0
// when it was passed on whole (an SVG, an AVIF).
type Fitted struct {
	URI           string
	Width, Height int
}

// Fit is src whole and upright, made to fit w by h (never enlarged) in at most
// limit bytes of file, coarser and then smaller until it does: what a large
// embed shows of a page's picture. ErrNoThumb as Make.
//
// 🔴 MAKE'S OWN BUDGET, AND ITS CALLER HOLDS THE SAME TURN (imagecost.Turn).
// What it scales takes 4 bytes a pixel of w by h more than a thumbnail does,
// while the image is still held.
func Fit(src []byte, contentType string, w, h, limit int) (Fitted, error) {
	if len(src) == 0 || len(src) > MaxSource {
		return Fitted{}, ErrNoThumb
	}
	if contentType == "image/svg+xml" || contentType == "image/avif" {
		if len(src) > min(maxWhole, limit) {
			return Fitted{}, ErrNoThumb
		}
		return Fitted{URI: dataURI(contentType, src)}, nil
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
		return Fitted{}, ErrNoThumb
	}
	for {
		b := img.Bounds()
		for _, quality := range []int{80, 60} {
			kind, out, err := encoded(img, quality)
			if err != nil {
				return Fitted{}, err
			}
			if len(out) <= limit {
				return Fitted{dataURI(kind, out), b.Dx(), b.Dy()}, nil
			}
		}
		if min(b.Dx(), b.Dy()) < 64 {
			return Fitted{}, ErrNoThumb
		}
		img = scale(img, b.Dx()*3/4, b.Dy()*3/4)
	}
}
