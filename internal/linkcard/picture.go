package linkcard

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font/sfnt"
)

// THE PICTURE CARD: a picture filling the card, with the title and the brand
// on a dark fade along its bottom. It is a JPEG: a photograph as a PNG is
// several times heavier, and some chat apps drop a heavy one.

const (
	// PictureMaxWidth and PictureMaxHeight are the largest picture DrawPicture
	// is worth handing: enough to fill the card from any shape it is filled
	// from.
	PictureMaxWidth, PictureMaxHeight = 1600, 1260
	// MinPictureSide is the shortest side a picture may have: a smaller one is
	// an icon or a spacer, and the title card says more.
	MinPictureSide = 64
	// MaxPictureBytes is what a card is kept under, by lowering its quality.
	MaxPictureBytes = 300 << 10

	// pictureRev is layoutRev for this drawing.
	pictureRev = 1

	picMargin = 64
	// picShade is how dark the fade is behind the words: white text on a white
	// picture keeps a contrast of about 9 to 1.
	picShade = 0.72
	// picEnlarge is the most a picture is enlarged to fill the card.
	picEnlarge = 2.0
	// picKeep is the least of a picture cutting it to the card's shape may
	// leave: one that would lose more is shown whole, over a blur of itself. A
	// square just passes.
	picKeep = 0.5
)

var (
	picText = color.RGBA{255, 255, 255, 255}
	picName = color.RGBA{226, 226, 232, 255}
	picFade = color.RGBA{8, 8, 12, 255}
)

// DrawPicture is the card c with pic filling it, as a JPEG.
func DrawPicture(c Card, pic image.Image) ([]byte, error) {
	f, err := fonts()
	if err != nil {
		return nil, fmt.Errorf("linkcard: fonts: %w", err)
	}
	dst := image.NewRGBA(image.Rect(0, 0, Width, Height))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(c.Colours.Ground), image.Point{}, draw.Src)
	place(dst, pic)
	if err := drawOver(dst, f.bold, f.regular, c); err != nil {
		return nil, fmt.Errorf("linkcard: %w", err)
	}
	var out bytes.Buffer
	for _, q := range []int{84, 74, 62, 50, 38} {
		out.Reset()
		if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: q}); err != nil {
			return nil, fmt.Errorf("linkcard: %w", err)
		}
		if out.Len() <= MaxPictureBytes {
			break
		}
	}
	return out.Bytes(), nil
}

// place draws pic on the card: cut to its shape, or whole over a blur of
// itself when cutting would lose more than half of it, or filling the card
// would enlarge it past picEnlarge.
func place(dst *image.RGBA, pic image.Image) {
	b := pic.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	fill, whole := max(Width/w, Height/h), min(Width/w, Height/h)
	cutW, cutH := min(w, Width/fill), min(h, Height/fill)
	// What is cut from the height comes more from below than above: faces and
	// headlines are in the upper part.
	x, y := b.Min.X+int((w-cutW)/2), b.Min.Y+int((h-cutH)*0.35)
	cut := image.Rect(x, y, x+max(1, int(cutW)), y+max(1, int(cutH)))
	if fill <= picEnlarge && cutW*cutH >= picKeep*w*h {
		xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), pic, cut, xdraw.Over, nil)
		return
	}
	small := image.NewRGBA(image.Rect(0, 0, 32, 17))
	draw.Draw(small, small.Bounds(), dst, image.Point{}, draw.Src) // the ground, behind a transparent picture
	xdraw.BiLinear.Scale(small, small.Bounds(), pic, cut, xdraw.Over, nil)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), small, small.Bounds(), xdraw.Src, nil)
	shade(dst, func(int) float64 { return 0.35 })
	whole = min(whole, picEnlarge)
	pw, ph := max(1, int(w*whole)), max(1, int(h*whole))
	// A wide picture sits above the words, not behind them.
	px, py := (Width-pw)/2, (Height-ph)/3
	xdraw.ApproxBiLinear.Scale(dst, image.Rect(px, py, px+pw, py+ph), pic, b, xdraw.Over, nil)
}

// shade darkens each row y of dst by at(y), from 0 (as it is) to 1.
func shade(dst *image.RGBA, at func(y int) float64) {
	for y := range Height {
		k := int(at(y) * 256)
		if k <= 0 {
			continue
		}
		row := dst.Pix[y*dst.Stride : y*dst.Stride+4*Width]
		for i := 0; i < len(row); i += 4 {
			row[i] = uint8((int(row[i])*(256-k) + int(picFade.R)*k) >> 8)
			row[i+1] = uint8((int(row[i+1])*(256-k) + int(picFade.G)*k) >> 8)
			row[i+2] = uint8((int(row[i+2])*(256-k) + int(picFade.B)*k) >> 8)
		}
	}
}

// drawOver draws the title and the brand along the bottom, on their fade;
// nothing at all when there is neither.
func drawOver(dst *image.RGBA, bold, regular *sfnt.Font, c Card) error {
	const (
		bottom = Height - 44
		brandH = 48
		width  = Width - 2*picMargin
	)
	title, name, logo := words(bold, regular, c)
	branded := logo != nil || name != ""
	if title == "" && !branded {
		return nil
	}
	var lines []string
	size := 0.0
	if title != "" {
		for _, s := range []struct {
			size  float64
			lines int
		}{{68, 1}, {58, 2}, {48, 3}} {
			face, err := newFace(bold, s.size)
			if err != nil {
				return err
			}
			size, lines = s.size, wrap(face, title, width)
			if len(lines) <= s.lines {
				break
			}
			if s.lines == 3 {
				lines = lines[:3]
				lines[2] = cut(face, lines[2]+ellipsis, width)
			}
		}
	}
	lead, top := int(size*1.18), bottom
	if branded {
		top -= brandH
		if len(lines) > 0 {
			top -= 16
		}
	}
	top -= lead * len(lines)
	const rise = 170 // how far above the words the fade begins
	shade(dst, func(y int) float64 {
		t := min(1, max(0, float64(y-(top-rise))/(rise-14)))
		return picShade * t * t * (3 - 2*t)
	})
	if len(lines) > 0 {
		face, err := newFace(bold, size)
		if err != nil {
			return err
		}
		for i, l := range lines {
			text(dst, face, picText, picMargin, top+lead*i+lead/2, l)
		}
	}
	x, y := picMargin, bottom-brandH
	if logo != nil {
		// On a tile of the theme's own ground, which the logo was chosen for:
		// a dark logo would be lost on the fade.
		const pad = 6
		at := image.Rect(x+pad, y+pad, x+240-pad, y+brandH-pad)
		w, _ := logoSize(logo, at)
		tile(dst, image.Rect(x, y, x+w+2*pad, y+brandH), c.Colours.Ground)
		drawLogo(dst, logo, at, false)
		x += w + 2*pad + 16
	}
	if name != "" {
		face, err := newFace(regular, 30)
		if err != nil {
			return err
		}
		text(dst, face, picName, x, y+brandH/2, cut(face, name, Width-picMargin-x))
	}
	return nil
}

// tile fills r with col, its corners rounded.
func tile(dst *image.RGBA, r image.Rectangle, col color.RGBA) {
	const radius = 8
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			dx := max(r.Min.X+radius-x, x-(r.Max.X-1-radius), 0)
			dy := max(r.Min.Y+radius-y, y-(r.Max.Y-1-radius), 0)
			if dx*dx+dy*dy <= radius*radius {
				dst.SetRGBA(x, y, col)
			}
		}
	}
}
