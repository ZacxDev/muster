package plugins

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

// orientedJPEG is a real w x h JPEG carrying an EXIF APP1 segment whose IFD0
// orientation tag is orient (as a phone writes it, right after SOI), in
// big-endian ("MM") or little-endian ("II") TIFF order.
func orientedJPEG(t *testing.T, w, h, orient int, bigEndian bool) []byte {
	t.Helper()
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	put16 := func(v int) []byte {
		if bigEndian {
			return []byte{byte(v >> 8), byte(v)}
		}
		return []byte{byte(v), byte(v >> 8)}
	}
	put32 := func(v int) []byte {
		if bigEndian {
			return []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
		}
		return []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}
	}
	var tiff []byte
	if bigEndian {
		tiff = append(tiff, 'M', 'M')
	} else {
		tiff = append(tiff, 'I', 'I')
	}
	tiff = append(tiff, put16(42)...)
	tiff = append(tiff, put32(8)...) // IFD0 right after the header
	tiff = append(tiff, put16(1)...) // one entry
	tiff = append(tiff, put16(0x0112)...)
	tiff = append(tiff, put16(3)...) // SHORT
	tiff = append(tiff, put32(1)...)
	tiff = append(tiff, put16(orient)...)
	tiff = append(tiff, 0, 0)
	tiff = append(tiff, put32(0)...) // no next IFD
	seg := append([]byte("Exif\x00\x00"), tiff...)
	n := len(seg) + 2
	app1 := append([]byte{0xFF, 0xE1, byte(n >> 8), byte(n)}, seg...)
	b := img.Bytes()
	return append(append(append([]byte{}, b[:2]...), app1...), b[2:]...)
}

// TestImageSizeHonoursTheEXIFOrientation: a JPEG stored 60x40 is shown
// 40x60 when its EXIF orientation is 5-8 (a quarter turn), in either byte
// order, and 60x40 for 1-4 and with no EXIF; and the instagram aspect rule
// judges the image as shown — the same bytes pass as stored landscape and
// fail as a portrait taller than 4:5 once the tag says they are turned.
func TestImageSizeHonoursTheEXIFOrientation(t *testing.T) {
	var plain bytes.Buffer
	if err := jpeg.Encode(&plain, image.NewRGBA(image.Rect(0, 0, 60, 40)), nil); err != nil {
		t.Fatal(err)
	}
	if w, h, ok := ImageSize(plain.Bytes()); !ok || w != 60 || h != 40 {
		t.Fatalf("control: a JPEG with no EXIF: %dx%d %v; want 60x40", w, h, ok)
	}
	for _, c := range []struct {
		orient int
		big    bool
		w, h   int
	}{
		{1, true, 60, 40}, {3, false, 60, 40}, {4, true, 60, 40},
		{5, false, 40, 60}, {6, true, 40, 60}, {6, false, 40, 60}, {7, true, 40, 60}, {8, false, 40, 60},
	} {
		b := orientedJPEG(t, 60, 40, c.orient, c.big)
		if _, _, err := image.DecodeConfig(bytes.NewReader(b)); err != nil {
			t.Fatalf("the fixture for orientation %d does not decode: %v", c.orient, err)
		}
		w, h, ok := ImageSize(b)
		if !ok || w != c.w || h != c.h {
			t.Errorf("orientation %d (big-endian %v): %dx%d; want %dx%d", c.orient, c.big, w, h, c.w, c.h)
		}
	}
	turned := orientedJPEG(t, 60, 40, 6, true)
	w, h, _ := ImageSize(turned)
	want := "plugins: invalid: an instagram image is at most as tall as 4:5 (width:height); this one is 40x60: crop it"
	if err := CheckVenueMedia(VenueInstagram, "image/jpeg", int64(len(turned)), w, h, 0); err == nil || err.Error() != want {
		t.Errorf("a 60x40 JPEG turned a quarter by its EXIF on instagram: %v; want %q", err, want)
	}
	w, h, _ = ImageSize(orientedJPEG(t, 60, 40, 1, true))
	if err := CheckVenueMedia(VenueInstagram, "image/jpeg", 1, w, h, 0); err != nil {
		t.Errorf("control: the same JPEG upright: %v; want accepted", err)
	}
}
