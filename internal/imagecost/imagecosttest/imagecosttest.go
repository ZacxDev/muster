// Package imagecosttest makes plain images of one colour in the shapes Go's
// encoders do not write (a progressive or four-component JPEG, an interlaced
// or 16-bit PNG, an interlaced GIF, a lossless WebP), for tests of what
// decoding them costs.
package imagecosttest

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
)

// JPEG is a w by h JPEG of comps components (1, 3 or 4), none subsampled, or
// with sub the second and third halved each way.
func JPEG(w, h, comps int, progressive, sub bool) []byte {
	var b bytes.Buffer
	seg := func(marker byte, data ...byte) {
		b.Write([]byte{0xff, marker, byte((len(data) + 2) >> 8), byte(len(data) + 2)})
		b.Write(data)
	}
	b.Write([]byte{0xff, 0xd8})
	if comps == 4 {
		seg(0xee, append([]byte("Adobe"), 0, 100, 0, 0, 0, 0, 0)...)
	}
	seg(0xdb, append([]byte{0}, bytes.Repeat([]byte{1}, 64)...)...)
	sof, sos := byte(0xc0), []byte{byte(comps)}
	if progressive {
		sof = 0xc2
	}
	frame := []byte{8, byte(h >> 8), byte(h), byte(w >> 8), byte(w), byte(comps)}
	perUnit, side := comps, 8
	for i := range comps {
		hv := byte(0x11)
		if sub && (i == 0 || i == 3) {
			hv = 0x22
			perUnit += 3
			side = 16
		}
		frame = append(frame, byte(i+1), hv, 0)
		sos = append(sos, byte(i+1), 0)
	}
	seg(sof, frame...)
	// One code, the bit 0, for "no difference" and for "end of block".
	table := append([]byte{1}, make([]byte, 16)...)
	seg(0xc4, append([]byte{0}, table...)...)
	seg(0xc4, append([]byte{0x10}, table...)...)
	bits := perUnit * ((w + side - 1) / side) * ((h + side - 1) / side)
	if progressive {
		seg(0xda, append(sos, 0, 0, 0)...)
	} else {
		seg(0xda, append(sos, 0, 63, 0)...)
		bits *= 2
	}
	b.Write(make([]byte, bits/8+1))
	b.Write([]byte{0xff, 0xd9})
	return b.Bytes()
}

// PNG is a w by h PNG of colour type colour (0 grey, 2 RGB, 6 RGBA) and depth
// 8 or 16.
func PNG(w, h, colour, depth int, interlaced bool) []byte {
	per := map[int]int{0: 1, 2: 3, 6: 4}[colour] * depth / 8
	var raw bytes.Buffer
	z := zlib.NewWriter(&raw)
	pass := func(w, h int) {
		row := make([]byte, 1+w*per)
		for range h {
			if w > 0 {
				_, _ = z.Write(row)
			}
		}
	}
	lace := byte(0)
	if interlaced {
		lace = 1
		for _, p := range [7][4]int{{8, 8, 0, 0}, {8, 8, 4, 0}, {4, 8, 0, 4}, {4, 4, 2, 0}, {2, 4, 0, 2}, {2, 2, 1, 0}, {1, 2, 0, 1}} {
			pass((w-p[2]+p[0]-1)/p[0], (h-p[3]+p[1]-1)/p[1])
		}
	} else {
		pass(w, h)
	}
	_ = z.Close()
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(id string, data []byte) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
		body := append([]byte(id), data...)
		b.Write(body)
		_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(body))
	}
	head := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, uint32(w)), uint32(h))
	chunk("IHDR", append(head, byte(depth), byte(colour), 0, 0, lace))
	chunk("IDAT", raw.Bytes())
	chunk("IEND", nil)
	return b.Bytes()
}

// GIF is a w by h interlaced GIF.
func GIF(w, h int) []byte {
	var b bytes.Buffer
	_ = gif.Encode(&b, image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.Black, color.White}), nil)
	out := b.Bytes()
	// The frame's descriptor: a comma, its place and size, then its flags.
	at := bytes.Index(out, append([]byte{',', 0, 0, 0, 0}, byte(w), byte(w>>8), byte(h), byte(h>>8)))
	out[at+9] |= 0x40
	return out
}

// WebP is a w by h lossless WebP.
func WebP(w, h int) []byte {
	var data []byte
	var acc, n uint64
	put := func(v uint64, bits uint64) {
		acc |= v << n
		for n += bits; n >= 8; n -= 8 {
			data = append(data, byte(acc))
			acc >>= 8
		}
	}
	put(0x2f, 8)
	put(uint64(w-1), 14)
	put(uint64(h-1), 14)
	put(0, 4) // no transparency, version 0
	put(0, 1) // no transform
	put(0, 1) // no colour cache
	put(0, 1) // one group of codes
	for range 5 {
		put(1, 4) // simple, one symbol, of one bit: 0
	}
	put(0, 8)
	data = append(data, 0)
	if len(data)%2 == 1 {
		data = append(data, 0)
	}
	b := binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(len(data)+12))
	b = binary.LittleEndian.AppendUint32(append(b, "WEBPVP8L"...), uint32(len(data)))
	return append(b, data...)
}
