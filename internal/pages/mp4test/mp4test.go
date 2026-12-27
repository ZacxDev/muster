// Package mp4test writes small MP4 files for tests: the boxes a player reads
// before it plays anything, and filler where the frames would be. Nothing in
// one decodes.
package mp4test

import "encoding/binary"

// Video is the file File writes. The zero value of each field is the usual
// one: H.264 High, upright, 1280 by 720, its index first.
type Video struct {
	// Codec is the video's sample entry ("avc1").
	Codec string
	// Profile is its H.264 profile (100, High).
	Profile byte
	Width   int
	Height  int
	// Turned: stored on its side, as a phone does, and turned by its matrix.
	Turned bool
	// IndexLast puts the index after the frames.
	IndexLast bool
	// Long uses the 64-bit form of what has two (the track's times, the
	// frames' length).
	Long bool
	// SoundOnly leaves the video track out.
	SoundOnly bool
	// Frames is how many bytes of filler stand for the frames.
	Frames int
}

func box(kind string, parts ...[]byte) []byte {
	b := append(make([]byte, 4), kind...)
	for _, p := range parts {
		b = append(b, p...)
	}
	binary.BigEndian.PutUint32(b, uint32(len(b)))
	return b
}

func u16(n int) []byte { return binary.BigEndian.AppendUint16(nil, uint16(n)) }

func u32(ns ...uint32) (b []byte) {
	for _, n := range ns {
		b = binary.BigEndian.AppendUint32(b, n)
	}
	return b
}

func track(handler string, tkhd, entry []byte) []byte {
	return box("trak", tkhd, box("mdia",
		box("hdlr", u32(0, 0), []byte(handler), make([]byte, 13)),
		box("minf", box("stbl", box("stsd", u32(0, 1), entry)))))
}

// File is v as a file.
func (v Video) File() []byte {
	if v.Codec == "" {
		v.Codec = "avc1"
	}
	if v.Profile == 0 {
		v.Profile = 100
	}
	if v.Width == 0 {
		v.Width, v.Height = 1280, 720
	}
	const one = 1 << 16
	matrix := u32(one, 0, 0, 0, one, 0, 0, 0, 1<<30)
	if v.Turned {
		matrix = u32(0, one, 0, 0xffff0000, 0, 0, uint32(v.Height)<<16, 0, 1<<30)
	}
	times := u32(0, 0, 0, 1, 0, 0) // version, created, modified, id, reserved, duration
	if v.Long {
		times = append(u32(1<<24), make([]byte, 32)...)
	}
	tkhd := box("tkhd", times, make([]byte, 16), matrix, u32(uint32(v.Width)<<16, uint32(v.Height)<<16))
	entry := box(v.Codec, make([]byte, 24), u16(v.Width), u16(v.Height), make([]byte, 50),
		box("avcC", []byte{1, v.Profile, 0, 31, 0xff}))
	moov := [][]byte{box("mvhd", make([]byte, 100)), track("soun", box("tkhd", make([]byte, 84)), box("mp4a", make([]byte, 28)))}
	if !v.SoundOnly {
		moov = append(moov, track("vide", tkhd, entry))
	}
	frames := box("mdat", make([]byte, v.Frames))
	if v.Long {
		frames = append(u32(1), "mdat"...)
		frames = binary.BigEndian.AppendUint64(frames, uint64(16+v.Frames))
		frames = append(frames, make([]byte, v.Frames)...)
	}
	file := box("ftyp", []byte("isom"), u32(512), []byte("isomiso2avc1mp41"))
	if v.IndexLast {
		return append(append(file, frames...), box("moov", moov...)...)
	}
	return append(append(file, box("moov", moov...)...), frames...)
}
