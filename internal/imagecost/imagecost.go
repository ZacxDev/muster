// Package imagecost is what decoding an image someone sent costs the server,
// known before it is decoded, and the one turn every such decode takes.
//
// 🔴 PIXELS ALONE ARE NOT THE COST. The same number of pixels takes from 1 to
// 24 bytes each, depending on the format and on choices a file's header makes
// (a progressive JPEG keeps every coefficient until its last scan; a CMYK one
// is copied whole into another image; an interlaced PNG is decoded in seven
// images and then a whole one), and a lossless WebP holds code tables whose
// size has nothing to do with its pixels. Of reads the header and adds up what
// Go's decoders allocate for that file. TestTheCostIsWhatTheDecoderTakes holds
// it to them, so a toolchain that allocates more fails it.
package imagecost

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image/gif"
	"time"
)

// Turn is the server's one decode of an image someone sent: whoever holds it
// may decode and scale one, and nobody else is. A decode cannot be stopped
// once it has begun, so it is this, and never a timeout, that keeps them from
// piling up: whoever tires of waiting has started nothing.
var Turn = turn{c: make(chan struct{}, 1)}

type turn struct{ c chan struct{} }

// Lock waits for the turn.
func (t turn) Lock() { t.c <- struct{}{} }

// Unlock gives it back.
func (t turn) Unlock() { <-t.c }

// LockWithin waits for the turn at most d, or until ctx ends; false when it
// did not come.
func (t turn) LockWithin(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case t.c <- struct{}{}:
		return true
	case <-timer.C:
	case <-ctx.Done():
	}
	return false
}

// ErrUnread is a file whose cost cannot be told: no JPEG, PNG, GIF or WebP, or
// one whose header is damaged or unusual. It is not decoded.
var ErrUnread = errors.New("imagecost: not an image whose cost can be read from its header")

// Kind is an image format.
type Kind int

// The formats.
const (
	JPEG Kind = iota + 1
	PNG
	GIF
	WebP
)

// Cost is a file's format, its size in pixels, and the most bytes decoding it
// allocates, the file itself not counted.
type Cost struct {
	Kind          Kind
	Width, Height int
	Bytes         int64
}

// Of reads src's header.
func Of(src []byte) (Cost, error) {
	c, ok := Cost{}, false
	switch {
	case bytes.HasPrefix(src, []byte("\xff\xd8\xff")):
		c, ok = jpegCost(src)
	case bytes.HasPrefix(src, []byte("\x89PNG\r\n\x1a\n")):
		c, ok = pngCost(src)
	case bytes.HasPrefix(src, []byte("GIF8")):
		c, ok = gifCost(src)
	case len(src) >= 12 && string(src[:4]) == "RIFF" && string(src[8:12]) == "WEBP":
		c, ok = webpCost(src[12:])
	}
	if !ok || c.Width <= 0 || c.Height <= 0 {
		return Cost{}, ErrUnread
	}
	// Buffers of a fixed size, and the decoder itself.
	c.Bytes += 256 << 10
	return c, nil
}

// maxScans bounds a progressive JPEG's scans: each one walks the whole image
// again. A real one has about ten; any other JPEG has at most one a component.
const maxScans = 32

// jpegCost: each component's samples, four times as much again in
// coefficients (32 bits each) when progressive, and a whole RGBA or CMYK copy
// for a file with four components or one marked RGB.
func jpegCost(b []byte) (Cost, bool) {
	for i := 2; i+4 <= len(b); {
		if b[i] != 0xff {
			return Cost{}, false
		}
		if b[i+1] == 0xff { // a fill byte
			i++
			continue
		}
		marker, n := b[i+1], int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || i+2+n > len(b) || marker == 0xda || (marker >= 0xd0 && marker <= 0xd9) {
			return Cost{}, false
		}
		seg := b[i+4 : i+2+n]
		if marker < 0xc0 || marker > 0xc2 {
			i += 2 + n
			continue
		}
		if len(seg) < 6 || len(seg) != 6+3*int(seg[5]) {
			return Cost{}, false
		}
		c := Cost{Kind: JPEG, Height: int(binary.BigEndian.Uint16(seg[1:])), Width: int(binary.BigEndian.Uint16(seg[3:]))}
		comps := seg[6:]
		h0, v0 := int64(comps[1]>>4), int64(comps[1]&15)
		if len(comps) == 3 {
			h0, v0 = 1, 1
		}
		if h0 == 0 || v0 == 0 {
			return Cost{}, false
		}
		units := up(c.Width, 8*h0) * up(c.Height, 8*v0) * 64
		for k := 0; k < len(comps); k += 3 {
			h, v := int64(comps[k+1]>>4), int64(comps[k+1]&15)
			if len(comps) == 3 {
				h, v = 1, 1
			}
			c.Bytes += units * h * v
		}
		limit := len(comps) / 3
		if marker == 0xc2 {
			c.Bytes *= 5
			limit = maxScans
		}
		if scans(b[i+2+n:]) > limit {
			return Cost{}, false
		}
		if len(comps) == 12 || rgbJPEG(b, comps) {
			c.Bytes += 4 * int64(c.Width) * int64(c.Height)
		}
		return c, true
	}
	return Cost{}, false
}

// scans counts a JPEG's scans in b, what follows its frame's header, up to its
// end: not those of another JPEG a phone puts after it.
func scans(b []byte) (n int) {
	for i := 0; i+4 <= len(b); {
		marker := b[i+1]
		switch {
		case b[i] != 0xff, marker == 0: // a scan's data
			i++
			continue
		case marker == 0xff: // a fill byte
			i++
			continue
		case marker >= 0xd0 && marker <= 0xd7: // a restart
			i += 2
			continue
		case marker == 0xd9:
			return n
		case marker == 0xda:
			n++
		}
		i += 2 + int(binary.BigEndian.Uint16(b[i+2:]))
	}
	return n
}

// rgbJPEG reports whether a three-component JPEG may be converted from RGB:
// its components say so, or an Adobe marker does, wherever it is.
func rgbJPEG(b, comps []byte) bool {
	if len(comps) != 9 {
		return false
	}
	if comps[0] == 'R' && comps[3] == 'G' && comps[6] == 'B' {
		return true
	}
	for i := 0; ; i++ {
		k := bytes.Index(b[i:], []byte("Adobe"))
		if k < 0 {
			return false
		}
		if i += k; i >= 4 && b[i-4] == 0xff && b[i-3] == 0xee && i+11 < len(b) && b[i+11] == 0 {
			return true
		}
	}
}

// up is n/by, rounded up.
func up(n int, by int64) int64 { return (int64(n) + by - 1) / by }

// pngCost: the pixels as Go keeps them, twice when interlaced (each pass is
// an image of its own), and the two rows it reads into.
func pngCost(b []byte) (Cost, bool) {
	if len(b) < 33 || string(b[12:16]) != "IHDR" {
		return Cost{}, false
	}
	w, h := binary.BigEndian.Uint32(b[16:]), binary.BigEndian.Uint32(b[20:])
	if w > 1<<30 || h > 1<<30 {
		return Cost{}, false
	}
	c := Cost{Kind: PNG, Width: int(w), Height: int(h)}
	depth, colour, per := b[24], b[25], int64(4)
	clear := bytes.Contains(b, []byte("tRNS"))
	switch {
	case depth == 16 && colour == 0 && !clear:
		per = 2
	case depth == 16:
		per = 8
	case colour == 3, colour == 0 && !clear:
		per = 1
	}
	c.Bytes = per * int64(w) * int64(h)
	if b[28] != 0 {
		c.Bytes *= 2
	}
	c.Bytes += 2 * (8*int64(w) + 1)
	return c, true
}

// gifCost: a byte a pixel, and as much again for an interlaced frame. Only
// the first is decoded, and it is never larger than the screen.
func gifCost(b []byte) (Cost, bool) {
	cfg, err := gif.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return Cost{}, false
	}
	return Cost{Kind: GIF, Width: cfg.Width, Height: cfg.Height, Bytes: 2 * int64(cfg.Width) * int64(cfg.Height)}, true
}

// webpCost adds up its chunks: a lossy frame, a lossless one, and the
// transparency beside a lossy one, which may be a lossless image itself.
func webpCost(b []byte) (Cost, bool) {
	c := Cost{Kind: WebP}
	seen := func(w, h int) {
		c.Width, c.Height = max(c.Width, w), max(c.Height, h)
	}
	var alpha []int64
	for len(b) >= 8 {
		id, n := string(b[:4]), int64(binary.LittleEndian.Uint32(b[4:]))
		b = b[8:]
		n = min(n, int64(len(b)))
		d := b[:n]
		switch id {
		case "VP8X":
			if len(d) < 10 {
				return Cost{}, false
			}
			seen(1+int(uint32(d[4])|uint32(d[5])<<8|uint32(d[6])<<16), 1+int(uint32(d[7])|uint32(d[8])<<8|uint32(d[9])<<16))
		case "VP8 ":
			if len(d) < 10 {
				return Cost{}, false
			}
			w, h := int(binary.LittleEndian.Uint16(d[6:])&0x3fff), int(binary.LittleEndian.Uint16(d[8:])&0x3fff)
			seen(w, h)
			mbs := up(w, 16) * up(h, 16)
			c.Bytes += mbs*(384+16) + 64*up(w, 16) + 2*n
		case "VP8L":
			if len(d) < 5 {
				return Cost{}, false
			}
			bits := binary.LittleEndian.Uint32(d[1:])
			w, h := int(bits&0x3fff)+1, int(bits>>14&0x3fff)+1
			seen(w, h)
			c.Bytes += lossless(w, h, n)
		case "ALPH":
			alpha = append(alpha, n)
		}
		b = b[min(n+n&1, int64(len(b))):]
	}
	for _, n := range alpha {
		c.Bytes += lossless(c.Width, c.Height, n)
	}
	return c, c.Bytes > 0
}

// lossless is a lossless WebP image of n bytes: its pixels, their copy when a
// transform is undone, the transforms' own (under a byte a pixel) and the
// transparency taken out of them; then its Huffman tables, up to 2600 groups
// of five (vp8l maxHuffImageSize) in as many tiles of 4 by 4: 2680 bytes a
// group, then 16 bytes a symbol, of which a group has at most 3144 — but a
// symbol costs the file at least half a bit, so a small file holds few.
func lossless(w, h int, n int64) int64 {
	px := int64(w) * int64(h)
	groups := min(2600, up(w, 4)*up(h, 4)+1)
	return 10*px + groups*2680 + min(groups*3144*16, 256*n)
}
