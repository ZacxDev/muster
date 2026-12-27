package pagethumb

import "image"

// TEMPORARY until the base branch's decode budget lands.
func Picture(src []byte, w, h int) (*image.NRGBA, error) {
	img, err := decode(src)
	if err != nil {
		return nil, ErrNoThumb
	}
	return within(img, w, h), nil
}

func within(img image.Image, w, h int) *image.NRGBA {
	b := img.Bounds()
	if b.Dx()*h > b.Dy()*w {
		h = max(1, b.Dy()*w/b.Dx())
	} else {
		w = max(1, b.Dx()*h/b.Dy())
	}
	return scale(img, w, h)
}
