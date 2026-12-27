package pages

import (
	"encoding/binary"
	"errors"
)

// What a preview's video is, read from the MP4 itself (preview.go): its size,
// its codec and where its index sits. No frame is decoded.
//
// 🔴 IT READS A FILE SOMEONE SENT. The caller bounds it (at most
// MaxPreviewVideoBytes); every length in it is checked against the bytes that
// are there, and each level is walked a fixed number of times, so the work is
// at most a few passes over the file.

// MP4 is what ReadMP4 found.
type MP4 struct {
	// Width and Height are the video's as it is shown: turned as its file
	// says to (a phone's portrait clip is stored on its side).
	Width, Height int
	// Codec is its video's sample entry: "avc1" or "avc3" for H.264.
	Codec string
	// Profile is an H.264 stream's profile, 0 when the file does not say.
	Profile int
	// IndexLast: the index (moov) follows the frames, so a player has to
	// reach the end of the file before it can start.
	IndexLast bool
}

// H264 reports whether the video is H.264.
func (m MP4) H264() bool { return m.Codec == "avc1" || m.Codec == "avc3" }

// CommonProfile reports whether its H.264 profile is one browsers and phones
// decode: Baseline, Main, Extended or High (or one the file does not say). The
// others hold more colour, as a screen recording made without -pix_fmt yuv420p
// does.
func (m MP4) CommonProfile() bool {
	switch m.Profile {
	case 0, 66, 77, 88, 100:
		return true
	}
	return false
}

// CodecName is the video's codec in words.
func (m MP4) CodecName() string {
	switch m.Codec {
	case "avc1", "avc3":
		return "H.264"
	case "hvc1", "hev1":
		return "HEVC (H.265)"
	case "av01":
		return "AV1"
	case "vp08", "vp09":
		return "VP8 or VP9"
	}
	return "another format"
}

var (
	errNotMP4     = errors.New("pages: not an MP4 that can be read")
	errMP4NoVideo = errors.New("pages: the MP4 has no video in it")
)

// mp4Boxes calls each with every box of b, in order, until it says stop. A
// box that runs past b's end is an error; a last few bytes too short to begin
// one are not: some writers leave them.
func mp4Boxes(b []byte, each func(kind string, body []byte) (more bool)) error {
	for len(b) >= 8 {
		size, head := uint64(binary.BigEndian.Uint32(b)), uint64(8)
		switch size {
		case 0: // to the end
			size = uint64(len(b))
		case 1:
			if len(b) < 16 {
				return errNotMP4
			}
			size, head = binary.BigEndian.Uint64(b[8:]), 16
		}
		if size < head || size > uint64(len(b)) {
			return errNotMP4
		}
		if !each(string(b[4:8]), b[head:size]) {
			return nil
		}
		b = b[size:]
	}
	return nil
}

// mp4Box is the first box at path kinds inside b, nil for none.
func mp4Box(b []byte, kinds ...string) []byte {
	for _, kind := range kinds {
		var body []byte
		_ = mp4Boxes(b, func(k string, x []byte) bool {
			if k == kind {
				body = x
			}
			return k != kind
		})
		if body == nil {
			return nil
		}
		b = body
	}
	return b
}

// ReadMP4 reads b, a whole MP4 file. One cut short is refused, wherever its
// index is: every box of the file is walked, and there must be frames.
func ReadMP4(b []byte) (MP4, error) {
	var out MP4
	var moov []byte
	frames := false
	err := mp4Boxes(b, func(kind string, body []byte) bool {
		switch kind {
		case "mdat":
			frames = true
		case "moov":
			if moov == nil {
				moov, out.IndexLast = body, frames
			}
		}
		return true
	})
	if err != nil || moov == nil || !frames {
		return MP4{}, errNotMP4
	}
	found := false
	if err := mp4Boxes(moov, func(kind string, trak []byte) bool {
		if kind == "trak" {
			found = out.track(trak)
		}
		return !found
	}); err != nil {
		return MP4{}, err
	}
	if !found {
		return MP4{}, errMP4NoVideo
	}
	return out, nil
}

// track reads one track into m; false when it is not a video that says its
// size.
func (m *MP4) track(trak []byte) bool {
	hdlr := mp4Box(trak, "mdia", "hdlr")
	if len(hdlr) < 12 || string(hdlr[8:12]) != "vide" {
		return false
	}
	stsd := mp4Box(trak, "mdia", "minf", "stbl", "stsd")
	if len(stsd) < 8 {
		return false
	}
	var entry []byte
	_ = mp4Boxes(stsd[8:], func(kind string, body []byte) bool {
		m.Codec, entry = kind, body
		return false
	})
	const visual = 78 // the fixed fields of a visual sample entry
	if len(entry) < visual {
		return false
	}
	w, h := int(binary.BigEndian.Uint16(entry[24:])), int(binary.BigEndian.Uint16(entry[26:]))
	m.Profile = 0
	if avcC := mp4Box(entry[visual:], "avcC"); m.H264() && len(avcC) > 1 {
		m.Profile = int(avcC[1])
	}
	// The track's own size (16.16 fixed point) and the matrix it is shown
	// through, which follow its times: longer in version 1.
	if tkhd := mp4Box(trak, "tkhd"); len(tkhd) > 0 {
		at := 40
		if tkhd[0] == 1 {
			at = 52
		}
		if len(tkhd) >= at+44 {
			num := func(o int) uint32 { return binary.BigEndian.Uint32(tkhd[at+o:]) }
			if tw, th := int(num(36)>>16), int(num(40)>>16); tw > 0 && th > 0 {
				w, h = tw, th
			}
			// A quarter turn: the matrix has nothing on its diagonal.
			if num(0) == 0 && num(16) == 0 && num(4) != 0 && num(12) != 0 {
				w, h = h, w
			}
		}
	}
	m.Width, m.Height = w, h
	return w > 0 && h > 0
}
