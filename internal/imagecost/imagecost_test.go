package imagecost_test

import (
	"bytes"
	"context"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"runtime"
	"testing"
	"time"

	"golang.org/x/image/webp"

	"github.com/ZacxDev/muster/internal/imagecost"
	"github.com/ZacxDev/muster/internal/imagecost/imagecosttest"
)

// TestTheCostIsWhatTheDecoderTakes: for each shape of each format, what Of
// says decoding allocates is at least what Go's decoder does allocate, and
// not wildly more — so the budget kept by it is the memory really used, and a
// toolchain whose decoder takes more fails here.
func TestTheCostIsWhatTheDecoderTakes(t *testing.T) {
	const w, h = 1200, 900
	j := func(comps int, progressive, sub bool) []byte {
		return imagecosttest.JPEG(w, h, comps, progressive, sub)
	}
	for name, c := range map[string]struct {
		src    []byte
		decode func(io.Reader) (image.Image, error)
		most   int64 // Of may say this many times what is taken
	}{
		"JPEG":                         {j(3, false, true), jpeg.Decode, 2},
		"JPEG, not subsampled":         {j(3, false, false), jpeg.Decode, 2},
		"JPEG, grey":                   {j(1, false, false), jpeg.Decode, 2},
		"JPEG, progressive":            {j(3, true, true), jpeg.Decode, 2},
		"JPEG, CMYK":                   {j(4, false, false), jpeg.Decode, 2},
		"JPEG, CMYK, progressive":      {j(4, true, false), jpeg.Decode, 2},
		"JPEG, CMYK, progressive, sub": {j(4, true, true), jpeg.Decode, 2},
		"PNG":                          {imagecosttest.PNG(w, h, 2, 8, false), png.Decode, 2},
		"PNG, grey":                    {imagecosttest.PNG(w, h, 0, 8, false), png.Decode, 2},
		"PNG, grey, 16-bit":            {imagecosttest.PNG(w, h, 0, 16, false), png.Decode, 2},
		"PNG, 16-bit":                  {imagecosttest.PNG(w, h, 6, 16, false), png.Decode, 2},
		"PNG, 16-bit, interlaced":      {imagecosttest.PNG(w, h, 6, 16, true), png.Decode, 2},
		"GIF, interlaced":              {imagecosttest.GIF(w, h), gif.Decode, 2},
		// Its tables may be far larger than this one's.
		"WebP, lossless": {imagecosttest.WebP(w, h), webp.Decode, 5},
	} {
		got, err := imagecost.Of(c.src)
		if err != nil || got.Width != w || got.Height != h {
			t.Errorf("%s: %+v %v", name, got, err)
			continue
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		img, err := c.decode(bytes.NewReader(c.src))
		runtime.ReadMemStats(&after)
		if err != nil || img.Bounds().Dx() != w {
			t.Errorf("%s: CONTROL: it does not decode: %v", name, err)
			continue
		}
		took := int64(after.TotalAlloc - before.TotalAlloc)
		if took > got.Bytes || took*c.most < got.Bytes {
			t.Errorf("%s: decoding took %d bytes, and Of says %d", name, took, got.Bytes)
		}
	}
}

// TestAnUnusualFileHasNoCost, so it is never decoded: one that is no image,
// is cut short, hides its frame behind something else, or whose scans are
// many.
func TestAnUnusualFileHasNoCost(t *testing.T) {
	ok, plain := imagecosttest.JPEG(64, 64, 3, true, false), imagecosttest.JPEG(64, 64, 3, false, false)
	// scanned is a JPEG with its one scan n times.
	scanned := func(src []byte, n int) []byte {
		at := bytes.Index(src, []byte{0xff, 0xda})
		out := bytes.Clone(src[:at])
		for range n {
			out = append(out, src[at:len(src)-2]...)
		}
		return append(out, 0xff, 0xd9)
	}
	for name, src := range map[string][]byte{"nothing": nil, "text": []byte("hello"), "a JPEG cut before its frame": ok[:30], "a JPEG with a stray byte": append([]byte{0xff, 0xd8, 0xff, 0xdb, 0, 2, 7}, ok[2:]...),
		"a JPEG of many scans": scanned(ok, 33), "a JPEG not progressive, of more scans than components": scanned(plain, 4), "a PNG cut short": imagecosttest.PNG(9, 9, 2, 8, false)[:20], "an empty WebP": []byte("RIFF\x04\x00\x00\x00WEBP")} {
		if c, err := imagecost.Of(src); err == nil {
			t.Errorf("%s: %+v", name, c)
		}
	}
	// Another JPEG after it, as a phone's photo may have, is not its scans.
	for name, src := range map[string][]byte{"plain": ok, "32 scans": scanned(ok, 32), "three scans": scanned(plain, 3), "with others after": append(bytes.Clone(plain), scanned(plain, 9)...)} {
		if _, err := imagecost.Of(src); err != nil {
			t.Errorf("CONTROL: %s: %v", name, err)
		}
	}
}

// TestTheLossyWebPsCost reads a lossy WebP's own frame, and what its
// transparency may take beside it. (Literal sums: 1024x768 is 48 rows of 64
// blocks; the transparency 10 bytes a pixel, 2600 groups and 256 a byte.)
func TestTheLossyWebPsCost(t *testing.T) {
	frame := "VP8 \x0a\x00\x00\x00\x00\x00\x00\x9d\x01\x2a\x00\x04\x00\x03"
	c, err := imagecost.Of([]byte("RIFF\x00\x00\x00\x00WEBP" + frame))
	if want := int64(64*48*400 + 64*64 + 2*10 + 256<<10); err != nil || c.Bytes != want || c.Width != 1024 || c.Height != 768 {
		t.Errorf("%+v %v, want %d", c, err, want)
	}
	c, err = imagecost.Of([]byte("RIFF\x00\x00\x00\x00WEBP" + "VP8X\x0a\x00\x00\x00\x10\x00\x00\x00\xff\x03\x00\xff\x02\x00" + "ALPH\x02\x00\x00\x00\x01\x00" + frame))
	if want := int64(64*48*400 + 64*64 + 2*10 + 256<<10 + 10*1024*768 + 2600*2680 + 2*256); err != nil || c.Bytes != want {
		t.Errorf("with transparency: %+v %v, want %d", c, err, want)
	}
}

// TestTheTurnIsOne: a second taker is refused when its wait is over, or its
// request is, and nothing of it has begun; it has the turn once it is free.
func TestTheTurnIsOne(t *testing.T) {
	imagecost.Turn.Lock()
	if imagecost.Turn.LockWithin(context.Background(), time.Millisecond) {
		t.Fatal("two turns at once")
	}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if imagecost.Turn.LockWithin(gone, time.Minute) {
		t.Fatal("a turn for a request that is over")
	}
	imagecost.Turn.Unlock()
	if !imagecost.Turn.LockWithin(context.Background(), time.Minute) {
		t.Fatal("no turn when it is free")
	}
	imagecost.Turn.Unlock()
}
