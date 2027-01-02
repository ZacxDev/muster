package pages

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages/mp4test"
)

// TestAnMP4IsReadForWhatAPreviewSaysOfIt: its size as it is shown, its codec
// and profile, and where its index is, in either form of the boxes that have
// two.
func TestAnMP4IsReadForWhatAPreviewSaysOfIt(t *testing.T) {
	for name, c := range map[string]struct {
		v    mp4test.Video
		want MP4
	}{
		"usual":        {mp4test.Video{Frames: 100}, MP4{Width: 1280, Height: 720, Codec: "avc1", Profile: 100}},
		"index last":   {mp4test.Video{IndexLast: true}, MP4{Width: 1280, Height: 720, Codec: "avc1", Profile: 100, IndexLast: true}},
		"64-bit":       {mp4test.Video{Long: true, IndexLast: true, Width: 640, Height: 360}, MP4{Width: 640, Height: 360, Codec: "avc1", Profile: 100, IndexLast: true}},
		"on its side":  {mp4test.Video{Turned: true, Width: 1920, Height: 1080}, MP4{Width: 1080, Height: 1920, Codec: "avc1", Profile: 100}},
		"HEVC":         {mp4test.Video{Codec: "hvc1"}, MP4{Width: 1280, Height: 720, Codec: "hvc1"}},
		"4:4:4 colour": {mp4test.Video{Profile: 244}, MP4{Width: 1280, Height: 720, Codec: "avc1", Profile: 244}},
	} {
		got, err := ReadMP4(c.v.File())
		if err != nil || got != c.want {
			t.Errorf("%s: %+v %v, want %+v", name, got, err, c.want)
		}
	}
	if !(MP4{Codec: "avc1", Profile: 100}).CommonProfile() || (MP4{Codec: "avc1", Profile: 244}).CommonProfile() || (MP4{Codec: "hvc1"}).H264() {
		t.Error("the codec or profile is judged wrongly")
	}
}

// TestAnMP4CutShortIsRefused, wherever it ends, its index whole or not; a few
// stray bytes after its last box are not damage. (REGRESSION: red while the
// reader stopped at the index.)
func TestAnMP4CutShortIsRefused(t *testing.T) {
	for name, v := range map[string]mp4test.Video{"index first": {Frames: 200}, "index last": {Frames: 200, IndexLast: true}, "64-bit": {Frames: 200, Long: true}} {
		whole := v.File()
		for n := range whole {
			if m, err := ReadMP4(whole[:n]); err == nil {
				t.Fatalf("%s: cut at %d of %d: %+v", name, n, len(whole), m)
			}
		}
		for _, tail := range []string{"\n", "\x00\x00\x00", "\x00\x00\x00\x00\x00\x00\x00", strings.Repeat("\x00", 32)} {
			if _, err := ReadMP4(append(bytes.Clone(whole), tail...)); err != nil {
				t.Errorf("%s: with %d stray bytes: %v", name, len(tail), err)
			}
		}
	}
}

// TestADamagedMP4IsRefused: cut anywhere, with any one of its lengths made
// wrong, or with no video, it is an error or a whole answer, never a panic.
func TestADamagedMP4IsRefused(t *testing.T) {
	whole := mp4test.Video{Frames: 64}.File()
	for n := range whole {
		if m, err := ReadMP4(whole[:n]); err == nil && m.Width != 1280 {
			t.Fatalf("cut at %d: %+v", n, m)
		}
	}
	for i := 0; i+4 <= len(whole); i++ {
		for _, n := range []uint32{0, 1, 7, 0x7fffffff, 0xffffffff} {
			b := bytes.Clone(whole)
			binary.BigEndian.PutUint32(b[i:], n)
			_, _ = ReadMP4(b)
		}
	}
	for name, b := range map[string][]byte{"empty": nil, "words": []byte("not a video at all"), "no index": whole[:32],
		"sound only": mp4test.Video{SoundOnly: true}.File()} {
		if m, err := ReadMP4(b); err == nil {
			t.Errorf("%s: %+v, want refused", name, m)
		}
	}
}
