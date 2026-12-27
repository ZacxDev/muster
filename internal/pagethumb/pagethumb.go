// Package pagethumb makes the two small pictures an embed of a page shows
// (docs/pages.md "Linking another page"): a card's, 4:3, and an icon, square,
// each as a data: URI that goes into the document itself.
//
// A picture is decoded, cropped to its middle, scaled down and encoded again,
// so what is drawn is a few KiB whatever the author attached, and carries
// nothing else the file held (a photo's location, say).
//
// 🔴 IT DECODES A FILE AN AGENT SENT, ON A VIEWER'S REQUEST. The bounds are
// here: MaxSource bytes, MaxPixels read from the file's header before a pixel
// is decoded, and the first frame of an animation. How many are made at once,
// and that each is made once, is the caller's (internal/api page_embeds.go).
package pagethumb

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

const (
	// MaxSource is the largest file read.
	MaxSource = 20 << 20
	// MaxPixels is the most pixels decoded: a 12-megapixel photo and a 4K
	// screenshot fit.
	MaxPixels = 16 << 20
	// CardWidth and CardHeight are a card's picture, drawn at half that; an
	// icon is IconSide square.
	CardWidth, CardHeight = 320, 240
	IconSide              = 96
	// maxWhole is the largest file of a kind this package cannot decode (SVG,
	// AVIF) that is passed on as it is.
	maxWhole = 48 << 10
	// maxPNG is the largest transparent picture kept as a PNG; a larger one is
	// put on white and is a JPEG.
	maxPNG = 64 << 10
)

// ErrNoThumb is a picture none can be made of: too large, damaged, or of a
// kind that cannot be scaled. It will not change for the same bytes.
var ErrNoThumb = errors.New("pagethumb: no small picture can be made of this image")

// Thumb is the two pictures, as data: URIs.
type Thumb struct{ Card, Icon string }

// Make is src's pictures. contentType is the asset's own; "" reads it from
// the bytes.
func Make(src []byte, contentType string) (Thumb, error) {
	if len(src) == 0 || len(src) > MaxSource {
		return Thumb{}, ErrNoThumb
	}
	if contentType == "image/svg+xml" || contentType == "image/avif" {
		// Drawn in an <img>, where an SVG runs no script and loads nothing.
		if len(src) > maxWhole {
			return Thumb{}, ErrNoThumb
		}
		u := dataURI(contentType, src)
		return Thumb{Card: u, Icon: u}, nil
	}
	img, err := decode(src)
	if err != nil {
		return Thumb{}, ErrNoThumb
	}
	card := scale(img, CardWidth, CardHeight)
	icon := scale(card, IconSide, IconSide)
	c, err := encode(card)
	if err != nil {
		return Thumb{}, err
	}
	i, err := encode(icon)
	return Thumb{Card: c, Icon: i}, err
}

func decode(src []byte) (image.Image, error) {
	var config func() (image.Config, error)
	var whole func() (image.Image, error)
	r := func() *bytes.Reader { return bytes.NewReader(src) }
	kind := http.DetectContentType(src)
	switch kind {
	case "image/png":
		config, whole = func() (image.Config, error) { return png.DecodeConfig(r()) }, func() (image.Image, error) { return png.Decode(r()) }
	case "image/jpeg":
		config, whole = func() (image.Config, error) { return jpeg.DecodeConfig(r()) }, func() (image.Image, error) { return jpeg.Decode(r()) }
	case "image/gif":
		config, whole = func() (image.Config, error) { return gif.DecodeConfig(r()) }, func() (image.Image, error) { return gif.Decode(r()) }
	case "image/webp":
		config, whole = func() (image.Config, error) { return webp.DecodeConfig(r()) }, func() (image.Image, error) { return webp.Decode(r()) }
	default:
		return nil, ErrNoThumb
	}
	c, err := config()
	if err != nil {
		return nil, err
	}
	if c.Width <= 0 || c.Height <= 0 || c.Width > MaxPixels/c.Height {
		return nil, ErrNoThumb
	}
	img, err := whole()
	if err != nil {
		return nil, err
	}
	if kind == "image/jpeg" {
		if o := orientation(src); o > 1 {
			return turned{img, o}, nil
		}
	}
	return img, nil
}

// scale is the middle of img in w:h, at most w by h pixels, never enlarged.
func scale(img image.Image, w, h int) *image.NRGBA {
	b := img.Bounds()
	cw, ch := b.Dx(), b.Dy()
	if cw*h > ch*w {
		cw = max(1, ch*w/h)
	} else {
		ch = max(1, cw*h/w)
	}
	x, y := b.Min.X+(b.Dx()-cw)/2, b.Min.Y+(b.Dy()-ch)/2
	dst := image.NewNRGBA(image.Rect(0, 0, min(w, cw), min(h, ch)))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), img, image.Rect(x, y, x+cw, y+ch), xdraw.Src, nil)
	return dst
}

func encode(img *image.NRGBA) (string, error) {
	var b bytes.Buffer
	if !img.Opaque() {
		if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&b, img); err != nil {
			return "", err
		}
		if b.Len() <= maxPNG {
			return dataURI("image/png", b.Bytes()), nil
		}
		b.Reset()
		flat := image.NewNRGBA(img.Bounds())
		draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		draw.Draw(flat, flat.Bounds(), img, image.Point{}, draw.Over)
		img = flat
	}
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 80}); err != nil {
		return "", err
	}
	return dataURI("image/jpeg", b.Bytes()), nil
}

func dataURI(contentType string, b []byte) string {
	return "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(b)
}

// turned is a JPEG as its camera says to hold it (EXIF orientation 2 to 8):
// Go's decoder leaves the pixels as they were stored, and a phone's portrait
// photo would lie on its side.
type turned struct {
	image.Image
	o int
}

func (t turned) Bounds() image.Rectangle {
	b := t.Image.Bounds()
	if t.o >= 5 {
		return image.Rect(0, 0, b.Dy(), b.Dx())
	}
	return image.Rect(0, 0, b.Dx(), b.Dy())
}

func (t turned) At(x, y int) color.Color {
	b := t.Image.Bounds()
	r, d := b.Dx()-1, b.Dy()-1
	switch t.o {
	case 2:
		x = r - x
	case 3:
		x, y = r-x, d-y
	case 4:
		y = d - y
	case 5:
		x, y = y, x
	case 6:
		x, y = y, d-x
	case 7:
		x, y = r-y, d-x
	case 8:
		x, y = r-y, x
	}
	return t.Image.At(b.Min.X+x, b.Min.Y+y)
}

// orientation is a JPEG's EXIF orientation, 1 for none or one not understood.
func orientation(b []byte) int {
	for i := 2; i+4 <= len(b) && b[i] == 0xff && b[i+1] != 0xda; {
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || i+2+n > len(b) {
			return 1
		}
		seg := b[i+4 : i+2+n]
		if b[i+1] == 0xe1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

func tiffOrientation(t []byte) int {
	var order binary.ByteOrder = binary.BigEndian
	if string(t[:2]) == "II" {
		order = binary.LittleEndian
	}
	at := uint64(order.Uint32(t[4:]))
	if at+2 > uint64(len(t)) {
		return 1
	}
	count := uint64(order.Uint16(t[at:]))
	for e := at + 2; count > 0 && e+12 <= uint64(len(t)); e, count = e+12, count-1 {
		if order.Uint16(t[e:]) == 0x0112 {
			if v := int(order.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}
