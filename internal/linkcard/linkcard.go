// Package linkcard draws the picture a chat app shows for a page's share link
// (docs/pages.md "Link previews"), 1200x630. There are two:
//
//   - the TITLE CARD (Draw), a PNG of the instance's logo and name, its
//     theme's colours and the page's title, with nothing from the page;
//   - the PICTURE CARD (DrawPicture, picture.go), a JPEG of a picture its
//     caller chose from the page, with the title and the brand over it.
//
// 🔴 A TITLE IS DRAWN WHOLE OR NOT AT ALL. The fonts are the Go fonts, which
// golang.org/x/image ships (no font file is in this repository). They cover
// Latin, Greek and Cyrillic; a title holding any character they lack (CJK,
// Arabic, emoji, a combining mark) gives a card with no title, never one with
// boxes where its characters should be. The chat app draws the title as text
// beside the picture either way.
//
// 🔴 IT RUNS FOR A STRANGER'S REQUEST, so its cost is fixed: one canvas of
// one size, a title and a name cut to MaxTitleRunes and MaxNameRunes, and a
// logo refused past MaxLogoSide before its pixels are decoded. It decodes no
// page's picture: DrawPicture is handed one already decoded and made small
// (internal/pagethumb Picture, which bounds that).
package linkcard

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strconv"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

const (
	// Width and Height are the card's size, the one every chat app's large
	// preview is drawn from.
	Width, Height = 1200, 630
	// MaxTitleRunes and MaxNameRunes bound the text laid out.
	MaxTitleRunes, MaxNameRunes = 200, 64
	// MaxLogoSide bounds the logo decoded (a stored one is at most
	// branding.LogoMaxSide on a side).
	MaxLogoSide = 1024

	// layoutRev names this drawing. 🔴 RAISE IT WHEN THE DRAWING CHANGES: it is
	// in Key, and so in the picture's address, which chat apps cache by.
	layoutRev = 1

	margin   = 80
	ellipsis = "…"
	untitled = "Shared page"
)

// Colours are the theme's, as the card uses them. Text and Name are read on
// Ground, so the caller passes pairs its theme already holds to a contrast.
type Colours struct {
	Ground, Text, Name, Accent color.RGBA
}

// Card is what is drawn.
type Card struct {
	Title string
	// Name is the instance's name, "" for none.
	Name string
	// Logo is the instance's logo as a PNG, nil for none; LogoID names it (it
	// changes when the logo does) and is what Key reads.
	Logo   []byte `json:"-"`
	LogoID string
	// LogoShowsName: the logo already spells the name, so the name is not
	// drawn beside it.
	LogoShowsName bool
	Colours       Colours
	// PictureID names the picture DrawPicture is to be handed, "" for the
	// title card. It is only read by Key.
	PictureID string `json:"-"`
}

// Key names the drawing: two cards that draw alike have one, and it changes
// with anything drawn.
func (c Card) Key() string {
	pic := ""
	if c.PictureID != "" {
		pic = strconv.Itoa(pictureRev) + "|" + c.PictureID
	}
	// The title card's key is what it was before there was another card
	// (Picture is left out), so its address did not change either.
	b, _ := json.Marshal(struct {
		Rev int
		Card
		PictureID string `json:"Picture,omitempty"`
	}{layoutRev, c, pic})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:32]
}

// fonts are the two parsed faces' sources: safe to share, unlike a font.Face.
var fonts = sync.OnceValues(func() (f struct{ bold, regular *sfnt.Font }, err error) {
	if f.bold, err = opentype.Parse(gobold.TTF); err != nil {
		return f, err
	}
	f.regular, err = opentype.Parse(goregular.TTF)
	return f, err
})

// words is what of c is drawn: its title and name as one line each, "" for
// one the font does not cover, and its logo. A logo that cannot be read is
// left out, and a name the logo already spells.
func words(bold, regular *sfnt.Font, c Card) (title, name string, logo image.Image) {
	title, name = line(c.Title, MaxTitleRunes), line(c.Name, MaxNameRunes)
	if !covers(bold, title) {
		title = ""
	}
	if !covers(regular, name) || !covers(bold, name) {
		name = ""
	}
	logo = decodeLogo(c.Logo)
	if logo != nil && c.LogoShowsName {
		name = ""
	}
	return title, name, logo
}

// Draw is the title card, as a PNG.
func Draw(c Card) ([]byte, error) {
	f, err := fonts()
	if err != nil {
		return nil, fmt.Errorf("linkcard: fonts: %w", err)
	}
	title, name, logo := words(f.bold, f.regular, c)

	dst := image.NewRGBA(image.Rect(0, 0, Width, Height))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(c.Colours.Ground), image.Point{}, draw.Src)
	draw.Draw(dst, image.Rect(0, 0, Width, 12), image.NewUniform(c.Colours.Accent), image.Point{}, draw.Src)

	if title == "" {
		err = drawBrand(dst, f.bold, logo, name, c.Colours)
	} else {
		err = drawTitled(dst, f.bold, f.regular, logo, title, name, c.Colours)
	}
	if err != nil {
		return nil, fmt.Errorf("linkcard: %w", err)
	}
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, fmt.Errorf("linkcard: %w", err)
	}
	return out.Bytes(), nil
}

// drawTitled is the usual card: the brand in a row at the top, the title
// below it at the largest size it fits.
func drawTitled(dst *image.RGBA, bold, regular *sfnt.Font, logo image.Image, title, name string, col Colours) error {
	const (
		rowTop, rowH = 76, 72
		bottom       = Height - 72
	)
	top := rowTop + rowH + 48
	if logo == nil && name == "" {
		top = 12 + 72 // no brand row: the title is centred in the whole card
	}
	x := margin
	if logo != nil {
		x += drawLogo(dst, logo, image.Rect(x, rowTop, x+360, rowTop+rowH), false) + 24
	}
	if name != "" {
		face, err := newFace(regular, 38)
		if err != nil {
			return err
		}
		text(dst, face, col.Name, x, rowTop+rowH/2, cut(face, name, Width-margin-x))
	}
	for _, s := range []struct {
		size  float64
		lines int
	}{{92, 2}, {76, 3}, {62, 4}} {
		face, err := newFace(bold, s.size)
		if err != nil {
			return err
		}
		lines := wrap(face, title, Width-2*margin)
		if len(lines) > s.lines {
			if s.lines < 4 {
				continue
			}
			lines = lines[:s.lines]
			lines[s.lines-1] = cut(face, lines[s.lines-1]+ellipsis, Width-2*margin)
		}
		lead := int(s.size * 1.18)
		y := top + (bottom-top-lead*len(lines))/2
		for i, l := range lines {
			text(dst, face, col.Text, margin, y+lead*i+lead/2, l)
		}
		return nil
	}
	return nil
}

// drawBrand is the card with no title: the brand alone, large and centred,
// or a generic line for an instance with none.
func drawBrand(dst *image.RGBA, bold *sfnt.Font, logo image.Image, name string, col Colours) error {
	if logo == nil && name == "" {
		name = untitled
	}
	face, err := newFace(bold, 76)
	if err != nil {
		return err
	}
	mid := Height / 2
	if logo != nil {
		box := image.Rect(Width/2-320, mid-130, Width/2+320, mid+130)
		if name != "" {
			box = image.Rect(Width/2-320, mid-190, Width/2+320, mid+30)
			mid += 110
		}
		drawLogo(dst, logo, box, true)
	}
	if name != "" {
		name = cut(face, name, Width-2*margin)
		text(dst, face, col.Text, (Width-font.MeasureString(face, name).Ceil())/2, mid, name)
	}
	return nil
}

// line is s as one line of at most n characters, its runs of white space each
// one space.
func line(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > n {
		r = append(r[:n-1], []rune(ellipsis)...)
	}
	return string(r)
}

// covers reports whether f has a glyph for every character of s.
func covers(f *sfnt.Font, s string) bool {
	var b sfnt.Buffer
	for _, r := range s {
		if g, err := f.GlyphIndex(&b, r); err != nil || g == 0 {
			return false
		}
	}
	return true
}

func newFace(f *sfnt.Font, size float64) (font.Face, error) {
	return opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
}

// text draws s from x, its capitals centred on y.
func text(dst draw.Image, face font.Face, col color.Color, x, y int, s string) {
	d := font.Drawer{Dst: dst, Src: image.NewUniform(col), Face: face,
		Dot: fixed.Point26_6{X: fixed.I(x), Y: fixed.I(y) + face.Metrics().CapHeight/2}}
	d.DrawString(s)
}

// cut is s, shortened to end in an ellipsis when it is wider than width.
func cut(face font.Face, s string, width int) string {
	if font.MeasureString(face, s).Ceil() <= width {
		return s
	}
	r := []rune(strings.TrimSuffix(s, ellipsis))
	for len(r) > 0 {
		r = r[:len(r)-1]
		if t := strings.TrimRight(string(r), " ") + ellipsis; font.MeasureString(face, t).Ceil() <= width {
			return t
		}
	}
	return ellipsis
}

// wrap breaks s into lines no wider than width, between words, and inside a
// word only when it alone is wider than a line.
func wrap(face font.Face, s string, width int) []string {
	fits := func(t string) bool { return font.MeasureString(face, t).Ceil() <= width }
	var lines []string
	cur := ""
	for _, w := range strings.Fields(s) {
		if cur != "" && fits(cur+" "+w) {
			cur += " " + w
			continue
		}
		if cur != "" {
			lines = append(lines, cur)
		}
		cur = ""
		for _, r := range w {
			if cur != "" && !fits(cur+string(r)) {
				lines = append(lines, cur)
				cur = ""
			}
			cur += string(r)
		}
	}
	return append(lines, cur)
}

// decodeLogo is the logo's pixels, or nil for none, one that is not a PNG,
// and one larger than muster stores (checked before it is decoded).
func decodeLogo(b []byte) image.Image {
	if len(b) == 0 {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > MaxLogoSide || cfg.Height > MaxLogoSide {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	return img
}

// logoSize is logo's size as large as fits box, keeping its shape.
func logoSize(logo image.Image, box image.Rectangle) (w, h int) {
	b := logo.Bounds()
	w, h = box.Dx(), box.Dx()*b.Dy()/b.Dx()
	if h > box.Dy() {
		w, h = box.Dy()*b.Dx()/b.Dy(), box.Dy()
	}
	return max(w, 1), max(h, 1)
}

// drawLogo draws logo as large as fits box, keeping its shape: centred in it,
// or at its left. It returns the width drawn.
func drawLogo(dst draw.Image, logo image.Image, box image.Rectangle, centred bool) int {
	w, h := logoSize(logo, box)
	x, y := box.Min.X, box.Min.Y+(box.Dy()-h)/2
	if centred {
		x += (box.Dx() - w) / 2
	}
	xdraw.CatmullRom.Scale(dst, image.Rect(x, y, x+w, y+h), logo, logo.Bounds(), xdraw.Over, nil)
	return w
}
