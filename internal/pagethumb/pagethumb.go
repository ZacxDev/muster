// Package pagethumb makes the two small pictures an embed of a page shows
// (docs/pages.md "Linking another page"): a card's, 4:3, and an icon, square,
// each as a data: URI that goes into the document itself.
//
// A picture is decoded, cropped to its middle, scaled down and encoded again,
// so what is drawn is a few KiB whatever the author attached, and carries
// nothing else the file held (a photo's location, say).
//
// 🔴 IT DECODES A FILE AN AGENT SENT, ON A VIEWER'S REQUEST. What that may
// cost is decided from the file's header, before a pixel is decoded: at most
// MaxDecode bytes (imagecost.Of, which counts what the format and its header
// make of each pixel), MaxPixels of them, and MaxSource bytes of file. One is
// decoded at a time on the server, the admin's logo included
// (imagecost.Turn), and a large one's memory is handed back at once.
//
// An ordinary photo of 12 megapixels and a screenshot of 3840 by 2160 fit; a
// progressive photo does up to about 8 megapixels.
//
// MEASURED: peak RSS of a fresh process (3 MB bare, default GOGC) making one
// thumbnail of the costliest file of each kind that is accepted, itself and
// padded to MaxSource; none, nor a flat progressive JPEG of 31 scans, took a
// second:
//
//	JPEG, 12-megapixel photo          22 MB    32 MB
//	JPEG, 4:4:4, 4088x4088            54 MB    63 MB
//	JPEG, progressive, 2103x2103      70 MB    80 MB
//	JPEG, CMYK, 2883x2883             69 MB    78 MB
//	JPEG, progressive CMYK, 1662x1662 69 MB    79 MB
//	PNG, 16-bit, 2883x2883            68 MB    78 MB
//	PNG, 16-bit interlaced, 2040x2040 69 MB    79 MB
//	GIF, interlaced, 4088x4088        37 MB    48 MB
//	WebP, lossy, 4096x4096            29 MB    39 MB
//	WebP, lossless, largest tables    65 MB    76 MB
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
	"runtime/debug"

	"golang.org/x/image/webp"

	"github.com/ZacxDev/muster/internal/imagecost"
)

const (
	// MaxSource is the largest file read.
	MaxSource = 10 << 20
	// MaxPixels is the most pixels decoded, which bounds the time it takes.
	MaxPixels = 16 << 20
	// MaxDecode is the most memory decoding may allocate.
	MaxDecode = 64 << 20
	// freeAbove is the decode whose memory is handed back to the system at
	// once, rather than at the collector's next turn.
	freeAbove = 8 << 20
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
	card, err := decodeCard(src)
	if err != nil {
		return Thumb{}, ErrNoThumb
	}
	icon := scale(card, IconSide, IconSide)
	c, err := encode(card)
	if err != nil {
		return Thumb{}, err
	}
	i, err := encode(icon)
	return Thumb{Card: c, Icon: i}, err
}

// decodeCard is src's card.
func decodeCard(src []byte) (*image.NRGBA, error) {
	return decoded(src, func(img image.Image) *image.NRGBA { return scale(img, CardWidth, CardHeight) })
}

// decoded is what small makes of src's image, within the budget. It is a
// function of its own so the decoded image is out of reach, and its memory
// given back, when it returns.
func decoded(src []byte, small func(image.Image) *image.NRGBA) (made *image.NRGBA, err error) {
	c, err := imagecost.Of(src)
	if err != nil {
		return nil, err
	}
	if c.Bytes > MaxDecode || int64(c.Width)*int64(c.Height) > MaxPixels {
		return nil, ErrNoThumb
	}
	if c.Bytes > freeAbove {
		defer debug.FreeOSMemory()
	}
	// A decoder that panics on a damaged file refuses it, as an error does.
	defer func() {
		if recover() != nil {
			made, err = nil, ErrNoThumb
		}
	}()
	img, err := decode(src, c.Kind)
	if err != nil {
		return nil, err
	}
	return small(img), nil
}

func decode(src []byte, kind imagecost.Kind) (image.Image, error) {
	r := bytes.NewReader(src)
	switch kind {
	case imagecost.PNG:
		return png.Decode(r)
	case imagecost.GIF:
		return gif.Decode(r)
	case imagecost.WebP:
		return webp.Decode(r)
	}
	img, err := jpeg.Decode(r)
	if err != nil {
		return nil, err
	}
	if o := orientation(src); o > 1 {
		return turned{img, o, pixelAt(img)}, nil
	}
	return img, nil
}

// scale is the middle of img in w:h, at most w by h pixels, never enlarged:
// each pixel the mean of the ones it covers. It keeps no copy of the picture,
// and a library scaler's working memory is a multiple of a row for every row.
func scale(img image.Image, w, h int) *image.NRGBA {
	b := img.Bounds()
	cw, ch := b.Dx(), b.Dy()
	if cw*h > ch*w {
		cw = max(1, ch*w/h)
	} else {
		ch = max(1, cw*h/w)
	}
	x0, y0 := b.Min.X+(b.Dx()-cw)/2, b.Min.Y+(b.Dy()-ch)/2
	w, h = min(w, cw), min(h, ch)
	at := pixelAt(img)
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for dy := range h {
		for dx := range w {
			var r, g, bl, a, n uint64
			for y := y0 + dy*ch/h; y < y0+(dy+1)*ch/h; y++ {
				for x := x0 + dx*cw/w; x < x0+(dx+1)*cw/w; x++ {
					c := at(x, y)
					r, g, bl, a, n = r+uint64(c.R), g+uint64(c.G), bl+uint64(c.B), a+uint64(c.A), n+1
				}
			}
			dst.Set(dx, dy, color.RGBA64{R: uint16(r / n), G: uint16(g / n), B: uint16(bl / n), A: uint16(a / n)})
		}
	}
	return dst
}

// pixelAt reads img's pixels, without an allocation for each where the image
// can.
func pixelAt(img image.Image) func(x, y int) color.RGBA64 {
	if m, ok := img.(image.RGBA64Image); ok {
		return m.RGBA64At
	}
	return func(x, y int) color.RGBA64 { return color.RGBA64Model.Convert(img.At(x, y)).(color.RGBA64) }
}

func encode(img *image.NRGBA) (string, error) {
	kind, b, err := encoded(img, 80)
	if err != nil {
		return "", err
	}
	return dataURI(kind, b), nil
}

// encoded is img as a PNG when it is transparent and small enough, else as a
// JPEG at quality.
func encoded(img *image.NRGBA, quality int) (contentType string, _ []byte, err error) {
	var b bytes.Buffer
	if !img.Opaque() {
		if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&b, img); err != nil {
			return "", nil, err
		}
		if b.Len() <= maxPNG {
			return "image/png", b.Bytes(), nil
		}
		b.Reset()
		flat := image.NewNRGBA(img.Bounds())
		draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		draw.Draw(flat, flat.Bounds(), img, image.Point{}, draw.Over)
		img = flat
	}
	err = jpeg.Encode(&b, img, &jpeg.Options{Quality: quality})
	return "image/jpeg", b.Bytes(), err
}

func dataURI(contentType string, b []byte) string {
	return "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(b)
}

// turned is a JPEG as its camera says to hold it (EXIF orientation 2 to 8):
// Go's decoder leaves the pixels as they were stored, and a phone's portrait
// photo would lie on its side.
type turned struct {
	image.Image
	o  int
	at func(x, y int) color.RGBA64
}

func (t turned) Bounds() image.Rectangle {
	b := t.Image.Bounds()
	if t.o >= 5 {
		return image.Rect(0, 0, b.Dy(), b.Dx())
	}
	return image.Rect(0, 0, b.Dx(), b.Dy())
}

func (t turned) At(x, y int) color.Color { return t.RGBA64At(x, y) }

func (t turned) RGBA64At(x, y int) color.RGBA64 {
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
	return t.at(b.Min.X+x, b.Min.Y+y)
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
