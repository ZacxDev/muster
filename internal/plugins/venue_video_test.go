package plugins

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

// testBox is a box of type typ around payload (a 32-bit size).
func testBox(typ string, payload ...[]byte) []byte {
	n := 8
	for _, p := range payload {
		n += len(p)
	}
	out := binary.BigEndian.AppendUint32(nil, uint32(n))
	out = append(out, typ...)
	for _, p := range payload {
		out = append(out, p...)
	}
	return out
}

// testMvhd is a movie header (version 0 or 1) of duration dur in timescale.
func testMvhd(version byte, timescale uint32, dur uint64) []byte {
	p := []byte{version, 0, 0, 0}
	if version == 1 {
		p = append(p, make([]byte, 16)...) // creation, modification
		p = binary.BigEndian.AppendUint32(p, timescale)
		p = binary.BigEndian.AppendUint64(p, dur)
	} else {
		p = append(p, make([]byte, 8)...)
		p = binary.BigEndian.AppendUint32(p, timescale)
		p = binary.BigEndian.AppendUint32(p, uint32(dur))
	}
	return testBox("mvhd", append(p, make([]byte, 80)...))
}

// testTkhd is a track header of w x h, turned a quarter when rotated.
func testTkhd(version byte, w, h int, rotated bool) []byte {
	p := []byte{version, 0, 0, 7}
	if version == 1 {
		p = append(p, make([]byte, 48)...) // times, id, reserved, duration, reserved, layer, group, volume, reserved
	} else {
		p = append(p, make([]byte, 36)...)
	}
	one, minusOne := uint32(0x00010000), uint32(0xFFFF0000)
	m := []uint32{one, 0, 0, 0, one, 0, 0, 0, 0x40000000}
	if rotated {
		m = []uint32{0, one, 0, minusOne, 0, 0, 0, 0, 0x40000000}
	}
	for _, v := range m {
		p = binary.BigEndian.AppendUint32(p, v)
	}
	p = binary.BigEndian.AppendUint32(p, uint32(w)<<16)
	p = binary.BigEndian.AppendUint32(p, uint32(h)<<16)
	return testBox("tkhd", p)
}

// testMP4 is an MP4 whose moov says w x h (its video track, after an audio
// track of 0 x 0) and secs seconds.
func testMP4(w, h int, secs float64) []byte {
	ftyp := testBox("ftyp", []byte("isom\x00\x00\x02\x00isomiso2avc1mp41"))
	moov := testBox("moov", testMvhd(0, 1000, uint64(secs*1000)),
		testBox("trak", testTkhd(0, 0, 0, false)),
		testBox("trak", testTkhd(0, w, h, false)))
	return append(append(ftyp, moov...), testBox("mdat", []byte("frames"))...)
}

// TestVideoInfo pins the MP4 header read with literal values: the video
// track's size (an audio track's 0 x 0 skipped), a quarter-turned track's
// size as shown, version 1 boxes, a 64-bit box size, and nothing for bytes
// with no moov or a moov cut short.
func TestVideoInfo(t *testing.T) {
	v1 := append(testBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42isom")),
		testBox("moov", testMvhd(1, 90000, 90*90000), testBox("trak", testTkhd(1, 720, 1280, false)))...)
	rotated := testBox("moov", testMvhd(0, 600, 600*12), testBox("trak", testTkhd(0, 1920, 1080, true)))
	inner := append(testMvhd(0, 1000, 4500), testBox("trak", testTkhd(0, 1080, 1920, false))...)
	large := binary.BigEndian.AppendUint32(nil, 1)
	large = append(large, "moov"...)
	large = binary.BigEndian.AppendUint64(large, uint64(16+len(inner)))
	large = append(large, inner...)
	whole := testMP4(1080, 1920, 30)
	for _, c := range []struct {
		name string
		b    []byte
		w, h int
		d    time.Duration
		ok   bool
	}{
		{"1080x1920, 30 s, after an audio track", whole, 1080, 1920, 30 * time.Second, true},
		{"version 1 boxes, 90 s at 90 kHz", v1, 720, 1280, 90 * time.Second, true},
		{"a quarter-turned 1920x1080 track is 1080x1920", rotated, 1080, 1920, 12 * time.Second, true},
		{"a 64-bit box size", large, 1080, 1920, 4500 * time.Millisecond, true},
		{"no moov", testBox("ftyp", []byte("isom")), 0, 0, 0, false},
		{"a moov cut short", whole[:len(whole)-40], 0, 0, 0, false},
		{"not an MP4", []byte("hello, world"), 0, 0, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, h, d, ok := VideoInfo(c.b)
			if w != c.w || h != c.h || d != c.d || ok != c.ok {
				t.Fatalf("VideoInfo = %d x %d, %v, %v; want %d x %d, %v, %v", w, h, d, ok, c.w, c.h, c.d, c.ok)
			}
		})
	}
}

// TestCheckVenueMediaReels pins a reel's rules with literal values (each
// bound at the limit and one step past it): on instagram and facebook an MP4
// of at most 100 MiB, 3 to 90 seconds, 9:16 within 1%, at least 540x960; on
// any other venue a video of at most 16 MiB, as before reels.
func TestCheckVenueMediaReels(t *testing.T) {
	const mp4, MiB = "video/mp4", int64(1) << 20
	s := time.Second
	for _, venue := range []string{VenueInstagram, VenueFacebook} {
		unreadable := "the video's width, height and length could not be read (an MP4 with its video track's header), so it cannot be checked as a reel on " + venue
		for _, c := range []struct {
			name string
			size int64
			w, h int
			d    time.Duration
			want string
		}{
			{"1080x1920, 30 s", 20 * MiB, 1080, 1920, 30 * s, ""},
			{"100 MiB", 100 * MiB, 1080, 1920, 30 * s, ""},
			{"100 MiB and a byte", 100*MiB + 1, 1080, 1920, 30 * s, "a reel on " + venue + " is at most 100 MiB; this one is 104857601 bytes"},
			{"3 s", MiB, 1080, 1920, 3 * s, ""},
			{"2.9 s", MiB, 1080, 1920, 2900 * time.Millisecond, "a reel on " + venue + " is 3 to 90 seconds long; this one is 2.9 s"},
			{"90 s", MiB, 1080, 1920, 90 * s, ""},
			{"90.1 s", MiB, 1080, 1920, 90100 * time.Millisecond, "a reel on " + venue + " is 3 to 90 seconds long; this one is 90.1 s"},
			{"1080x1918, within 1%", MiB, 1080, 1918, 30 * s, ""},
			{"1080x1080, square", MiB, 1080, 1080, 30 * s, "a reel on " + venue + " is 9:16 (width:height, portrait); this one is 1080x1080: crop it"},
			{"1920x1080, landscape", MiB, 1920, 1080, 30 * s, "a reel on " + venue + " is 9:16 (width:height, portrait); this one is 1920x1080: crop it"},
			{"1080x2000, too tall", MiB, 1080, 2000, 30 * s, "a reel on " + venue + " is 9:16 (width:height, portrait); this one is 1080x2000: crop it"},
			{"540x960", MiB, 540, 960, 30 * s, ""},
			{"360x640, too small", MiB, 360, 640, 30 * s, "a reel on " + venue + " is at least 540x960; this one is 360x640"},
			{"unreadable", MiB, 0, 0, 0, unreadable},
			{"no duration", MiB, 1080, 1920, 0, unreadable},
		} {
			t.Run(venue+" "+c.name, func(t *testing.T) {
				got := ""
				if err := CheckVenueMedia(venue, mp4, c.size, c.w, c.h, c.d); err != nil {
					if !errors.Is(err, ErrInvalid) {
						t.Fatalf("%v; want ErrInvalid", err)
					}
					got = err.Error()
				}
				want := c.want
				if want != "" {
					want = "plugins: invalid: " + want
				}
				if got != want {
					t.Fatalf("got  %q\nwant %q", got, want)
				}
			})
		}
	}
	for _, c := range []struct {
		venue string
		size  int64
		want  string
	}{
		{VenueX, 16 * MiB, ""},
		{VenueX, 16*MiB + 1, "plugins: invalid: a video on x is at most 16 MiB; this one is 16777217 bytes"},
		{"example.forum", 16*MiB + 1, "plugins: invalid: a video on example.forum is at most 16 MiB; this one is 16777217 bytes"},
	} {
		got := ""
		if err := CheckVenueMedia(c.venue, mp4, c.size, 0, 0, 0); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%s, a %d-byte video: got %q; want %q", c.venue, c.size, got, c.want)
		}
	}
	if MaxVideoBytes != 100<<20 || MaxOtherVideoBytes != 16<<20 || MediaTypes["video/mp4"] != 100<<20 || MediaTypes["image/jpeg"] != 5<<20 {
		t.Fatalf("caps: video %d, other video %d, MediaTypes %v", MaxVideoBytes, MaxOtherVideoBytes, MediaTypes)
	}
}

// TestCheckVenueVideoAlone: on instagram and facebook a video is a reel, one
// medium alone; an image among several, and a video anywhere else, are not
// this rule's.
func TestCheckVenueVideoAlone(t *testing.T) {
	for _, c := range []struct {
		venue, ct string
		media     int
		want      string
	}{
		{VenueInstagram, "video/mp4", 1, ""},
		{VenueInstagram, "video/mp4", 2, "plugins: invalid: a reel on instagram is one video alone; this post has 2 media: post the video by itself, and the images as their own post"},
		{VenueFacebook, "video/mp4", 3, "plugins: invalid: a reel on facebook is one video alone; this post has 3 media: post the video by itself, and the images as their own post"},
		{VenueInstagram, "image/jpeg", 10, ""},
		{VenueFacebook, "image/png", 2, ""},
		{VenueX, "video/mp4", 2, ""},
	} {
		got := ""
		if err := CheckVenueVideoAlone(c.venue, c.ct, c.media); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%s %s x%d: got %q; want %q", c.venue, c.ct, c.media, got, c.want)
		}
	}
}
