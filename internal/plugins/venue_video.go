package plugins

import (
	"encoding/binary"
	"time"
)

// VideoInfo is an MP4's width and height (as shown: a track header whose
// matrix turns it a quarter, as a phone's portrait video, has them swapped)
// and its duration, read from its boxes: moov's mvhd (timescale, duration)
// and the first trak whose tkhd has a width and a height (the video track:
// an audio track's are 0). ok is false when the bytes say neither.
//
// It reads the box headers only (ISO/IEC 14496-12): no codec is decoded, so a
// video that reads here can still be one a venue refuses for its codec.
func VideoInfo(b []byte) (width, height int, duration time.Duration, ok bool) {
	moov, found := mp4Box(b, "moov")
	if !found {
		return 0, 0, 0, false
	}
	if mvhd, found := mp4Box(moov, "mvhd"); found && len(mvhd) >= 4 {
		var scale, dur uint64
		switch mvhd[0] { // version
		case 0:
			if len(mvhd) >= 20 {
				scale, dur = uint64(binary.BigEndian.Uint32(mvhd[12:16])), uint64(binary.BigEndian.Uint32(mvhd[16:20]))
			}
		case 1:
			if len(mvhd) >= 32 {
				scale, dur = uint64(binary.BigEndian.Uint32(mvhd[20:24])), binary.BigEndian.Uint64(mvhd[24:32])
			}
		}
		if scale > 0 && dur > 0 && dur/scale < 1<<20 {
			duration = time.Duration(float64(dur) / float64(scale) * float64(time.Second))
		}
	}
	for rest := moov; ; {
		trak, next, found := mp4NextBox(rest, "trak")
		if !found {
			break
		}
		rest = next
		tkhd, found := mp4Box(trak, "tkhd")
		if !found || len(tkhd) < 4 {
			continue
		}
		m := 40 // the matrix, after version/flags, times, track id, duration, layer, group, volume
		if tkhd[0] == 1 {
			m = 52
		}
		if len(tkhd) < m+44 {
			continue
		}
		w := int(binary.BigEndian.Uint32(tkhd[m+36:m+40]) >> 16) // 16.16 fixed point
		h := int(binary.BigEndian.Uint32(tkhd[m+40:m+44]) >> 16)
		if w <= 0 || h <= 0 {
			continue
		}
		// a quarter turn: the matrix's a and d are 0 (b and c are ±1)
		if binary.BigEndian.Uint32(tkhd[m:m+4]) == 0 && binary.BigEndian.Uint32(tkhd[m+16:m+20]) == 0 {
			w, h = h, w
		}
		width, height = w, h
		break
	}
	return width, height, duration, width > 0 || duration > 0
}

// mp4Box is the payload of the first box of type typ among b's top-level boxes.
func mp4Box(b []byte, typ string) ([]byte, bool) {
	p, _, ok := mp4NextBox(b, typ)
	return p, ok
}

// mp4NextBox is the payload of the first box of type typ among b's top-level
// boxes, and the bytes after that box.
func mp4NextBox(b []byte, typ string) (payload, rest []byte, ok bool) {
	for len(b) >= 8 {
		size := uint64(binary.BigEndian.Uint32(b[0:4]))
		hdr := uint64(8)
		switch size {
		case 0: // to the end
			size = uint64(len(b))
		case 1: // a 64-bit size follows the type
			if len(b) < 16 {
				return nil, nil, false
			}
			size, hdr = binary.BigEndian.Uint64(b[8:16]), 16
		}
		if size < hdr || size > uint64(len(b)) {
			return nil, nil, false
		}
		if string(b[4:8]) == typ {
			return b[hdr:size], b[size:], true
		}
		b = b[size:]
	}
	return nil, nil, false
}
