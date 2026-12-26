package pages

import (
	"encoding/binary"
	"errors"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A PAGE'S ASSETS FOR REAL APPS (asset.go, asset_serve.go): what the bytes may
// be, how an asset goes out, and how a Range reads it. Every byte here is
// synthetic.

// pad is head followed by zeros up to 600 bytes: past the sniff window, and
// binary (a zero is no text byte).
func pad(head string) []byte {
	b := make([]byte, 600)
	copy(b, head)
	return b
}

// usdzHead is a zip's first local file header naming the stage name.
func usdzHead(name string) []byte {
	b := make([]byte, 30, 600)
	copy(b, "PK\x03\x04")
	binary.LittleEndian.PutUint16(b[26:], uint16(len(name)))
	b = append(b, name...)
	return append(b, make([]byte, 600-len(b))...)
}

// binarySTL is an 80-byte header (text, then zeros) and a triangle count.
func binarySTL() []byte {
	b := pad("exported by a modeller")
	binary.LittleEndian.PutUint32(b[80:], 12)
	return b
}

// assetFixtures are one file of every asset type, by its bytes, and a type
// each CANNOT be (the mismatch a sender may not declare).
var assetFixtures = []struct {
	want, wrong string
	data        []byte
}{
	{"image/png", "text/javascript", pad("\x89PNG\r\n\x1a\n")},
	{"image/jpeg", "image/png", pad("\xff\xd8\xff\xe0")},
	{"image/gif", "video/mp4", pad("GIF89a")},
	{"image/webp", "audio/wav", pad("RIFF\x00\x00\x00\x00WEBPVP8 ")},
	{"image/avif", "video/mp4", pad("\x00\x00\x00\x1cftypavif\x00\x00\x00\x00avifmif1miaf")},
	{"image/svg+xml", "text/javascript", []byte(`<?xml version="1.0"?>` + "\n" + `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"></svg>`)},
	{"video/mp4", "image/avif", pad("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom")},
	{"video/webm", "audio/ogg", pad("\x1a\x45\xdf\xa3")},
	{"audio/mpeg", "audio/flac", pad("ID3\x04\x00")},
	{"audio/ogg", "video/webm", pad("OggS\x00\x02")},
	{"audio/wav", "image/webp", pad("RIFF\x24\x00\x00\x00WAVEfmt ")},
	{"audio/aac", "audio/mpeg", pad("\xff\xf1\x50\x80")},
	{"audio/mp4", "image/avif", pad("\x00\x00\x00\x20ftypM4A \x00\x00\x00\x00M4A mp42isom")},
	{"audio/flac", "audio/wav", pad("fLaC\x00\x00\x00\x22")},
	{"model/gltf-binary", "model/gltf+json", pad("glTF\x02\x00\x00\x00")},
	{"model/gltf+json", "model/gltf-binary", []byte(`{"asset":{"version":"2.0"},"scenes":[]}`)},
	{"model/obj", "model/gltf+json", []byte("# a cube\nv 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n")},
	{"model/mtl", "font/woff2", []byte("newmtl red\nKd 1 0 0\n")},
	{"model/stl", "model/obj", binarySTL()},
	{"model/vnd.usdz+zip", "model/gltf-binary", usdzHead("scene.usdc")},
	{"text/javascript", "image/png", []byte("export function spin(x) { return x + 1; }\n")},
	{"text/css", "font/ttf", []byte("body { color: #123456 }\n")},
	{"application/wasm", "text/javascript", pad("\x00asm\x01\x00\x00\x00")},
	{"application/json", "image/gif", []byte(`[1, 2, 3]`)},
	{"text/csv", "audio/aac", []byte("name,score\nada,3\n")},
	{"text/plain", "video/webm", []byte("plain words\n")},
	{"font/woff2", "font/woff", pad("wOF2\x00\x01\x00\x00")},
	{"font/woff", "font/woff2", pad("wOFF\x00\x01\x00\x00")},
	{"font/ttf", "font/otf", pad("\x00\x01\x00\x00\x00\x0c")},
	{"font/otf", "font/ttf", pad("OTTO\x00\x0c")},
}

// TestEveryAssetTypeIsReadFromItsBytes: each type's file, declared as itself,
// is that type; a file declared as a type its bytes cannot be is refused,
// naming both. Every asset type has a fixture (none is untested), and the
// fixtures' types are pairwise distinct.
func TestEveryAssetTypeIsReadFromItsBytes(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range assetFixtures {
		if seen[f.want] {
			t.Fatalf("two fixtures of %s", f.want)
		}
		seen[f.want] = true
		got, err := SniffAsset(f.data[:min(len(f.data), 512)], f.want)
		if err != nil || got != f.want {
			t.Errorf("%s declared as itself: %q %v", f.want, got, err)
		}
		_, err = SniffAsset(f.data[:min(len(f.data), 512)], f.wrong)
		say := "the file was sent as " + f.wrong + ", but its bytes are"
		if f.want == "model/stl" {
			// A binary STL has no signature: undeclared as STL, its bytes are
			// no type at all.
			say = "the file is application/octet-stream; a page asset is"
		}
		if !errors.Is(err, ErrAssetType) || !strings.Contains(err.Error(), say) {
			t.Errorf("%s declared as %s: %v, want the mismatch refused", f.want, f.wrong, err)
		}
	}
	for _, ty := range AssetTypes() {
		if !seen[ty] {
			t.Errorf("asset type %s has no fixture", ty)
		}
	}
}

// TestWithNoDeclarationTheBytesDecide: a binary file's type is its
// signature's; a text one is plain text (only a declaration names which text
// it is), or JSON when it begins as JSON; SVG is SVG.
func TestWithNoDeclarationTheBytesDecide(t *testing.T) {
	for _, f := range assetFixtures {
		got, err := SniffAsset(f.data[:min(len(f.data), 512)], "")
		want := f.want
		switch f.want {
		case "text/javascript", "text/css", "text/csv", "model/obj", "model/mtl":
			want = "text/plain"
		case "model/gltf+json":
			want = "application/json"
		case "model/stl":
			// A binary STL has no signature: it is taken only when declared.
			if err == nil {
				t.Errorf("an undeclared binary STL was taken as %s", got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("%s undeclared: %q %v, want %s", f.want, got, err, want)
		}
	}
}

// TestNoMarkupButSVGIsAnAsset: HTML is no type — not as itself, not as
// JavaScript or text, not behind a BOM or whitespace — nor is other XML, a
// PDF or PostScript header, or a plain zip; an aliased declaration reads as
// its type; an unknown declared type is refused before the bytes.
func TestNoMarkupButSVGIsAnAsset(t *testing.T) {
	for _, c := range []struct{ name, declared, data string }{
		{"html", "", "<!DOCTYPE html><html><script>alert(1)</script></html>"},
		{"html as js", "text/javascript", "<!DOCTYPE html><html><script>alert(1)</script></html>"},
		{"html as text", "text/plain", "\xef\xbb\xbf  \n<html><body>hi</body></html>"},
		{"html as svg", "image/svg+xml", "<html><svg></svg></html>"},
		{"a script tag as js", "text/javascript", "<script>alert(1)</script>"},
		{"xml", "", `<?xml version="1.0"?><note>hi</note>`},
		{"pdf as text", "text/plain", "%PDF-1.7\n"},
		{"postscript as text", "text/plain", "%!PS-Adobe-3.0\n"},
		{"a zip", "", string(usdzHead("readme.txt"))},
		{"declared html", "text/html", "hello"},
		{"declared exe", "application/x-msdownload", "MZ"},
	} {
		if got, err := SniffAsset([]byte(c.data), c.declared); !errors.Is(err, ErrAssetType) {
			t.Errorf("%s: taken as %q (%v)", c.name, got, err)
		}
	}
	for declared, want := range map[string]string{"application/javascript": "text/javascript", "TEXT/JavaScript; charset=utf-8": "text/javascript",
		"application/octet-stream": "text/plain"} {
		if got, err := SniffAsset([]byte("let a = 1\n"), declared); err != nil || got != want {
			t.Errorf("declared %q: %q %v, want %s", declared, got, err, want)
		}
	}
}

// TestTheAssetTypesAreTheMigrationsCheck: 0260's CHECK holds exactly
// AssetTypes, so a type added to one and not the other is red here, not a
// refused INSERT in production.
func TestTheAssetTypesAreTheMigrationsCheck(t *testing.T) {
	raw, err := os.ReadFile("../db/migrations/0260_page_assets_open.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	i := strings.Index(sql, "page_assets_content_type_check CHECK (content_type IN (")
	if i < 0 {
		t.Fatal("0260 has no content type check")
	}
	body := sql[i:]
	body = body[:strings.Index(body, "));")]
	var got []string
	for _, m := range regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(body, -1) {
		got = append(got, m[1])
	}
	slices.Sort(got)
	if want := AssetTypes(); !slices.Equal(got, want) {
		t.Errorf("0260 checks %v\nAssetTypes is  %v", got, want)
	}
	if !strings.Contains(sql, "CHECK (size_bytes BETWEEN 1 AND 4294967296)") || MaxAssetBytesCeiling != 4294967296 {
		t.Error("0260's size bound is not MaxAssetBytesCeiling")
	}
}

// TestARangeReadsWhatItNames: one range of an asset of 1000 bytes — a
// closed one, a suffix, an open one (cut to AssetRangeChunk on a large
// asset) — and what is ignored (200: several ranges, another unit, a
// malformed one) or unsatisfiable (416).
func TestARangeReadsWhatItNames(t *testing.T) {
	type r struct {
		off, n   int64
		ok, full bool
	}
	big := 3 * AssetRangeChunk
	for _, c := range []struct {
		h    string
		size int64
		want r
	}{
		{"", 1000, r{0, 0, false, true}},
		{"bytes=0-99", 1000, r{0, 100, true, false}},
		{"bytes=100-199", 1000, r{100, 100, true, false}},
		{"bytes=990-5000", 1000, r{990, 10, true, false}},
		{"bytes=-10", 1000, r{990, 10, true, false}},
		{"bytes=-5000", 1000, r{0, 1000, true, false}},
		{"bytes=500-", 1000, r{500, 500, true, false}},
		{"bytes=0-", big, r{0, AssetRangeChunk, true, false}},
		{"bytes=7-", big, r{7, AssetRangeChunk, true, false}},
		{"bytes=0-" + "999999999", big, r{0, big, true, false}},
		{"bytes=1000-", 1000, r{0, 0, false, false}},
		{"bytes=-0", 1000, r{0, 0, false, false}},
		{"bytes=0-9,20-29", 1000, r{0, 0, false, true}},
		{"items=0-9", 1000, r{0, 0, false, true}},
		{"bytes=9-1", 1000, r{0, 0, false, true}},
		{"bytes=x-", 1000, r{0, 0, false, true}},
	} {
		off, n, ok, full := AssetRange(c.h, c.size)
		if got := (r{off, n, ok, full}); got != c.want {
			t.Errorf("Range %q of %d: %+v, want %+v", c.h, c.size, got, c.want)
		}
	}
}

// TestOnlyAFetchOrAMediaElementReadsAnAsset: the fetch routes take the
// shell's fetch (or no Sec-Fetch-Dest); the stream also a video or audio
// element; nothing takes a script, a style, a document or a frame.
func TestOnlyAFetchOrAMediaElementReadsAnAsset(t *testing.T) {
	for dest, want := range map[string][2]bool{
		"": {true, true}, "empty": {true, true}, "EMPTY": {true, true},
		"video": {false, true}, "audio": {false, true},
		"script": {false, false}, "style": {false, false}, "document": {false, false}, "iframe": {false, false},
		"frame": {false, false}, "object": {false, false}, "embed": {false, false}, "image": {false, false},
		"worker": {false, false}, "font": {false, false}, "track": {false, false},
	} {
		if got := [2]bool{AssetFetchDestOK(dest, false), AssetFetchDestOK(dest, true)}; got != want {
			t.Errorf("Sec-Fetch-Dest %q: fetch route %v, stream %v; want %v", dest, got[0], got[1], want)
		}
	}
}

// TestAnAssetGoesOutAsItsTypeInertAndAnAttachment: every header, whole
// values, for an SVG (the type that could be a document), a script and a
// video.
func TestAnAssetGoesOutAsItsTypeInertAndAnAttachment(t *testing.T) {
	for ct, want := range map[string]string{"image/svg+xml": "image/svg+xml; charset=utf-8", "text/javascript": "text/javascript; charset=utf-8",
		"video/mp4": "video/mp4", "model/gltf+json": "model/gltf+json; charset=utf-8", "font/woff2": "font/woff2"} {
		h := http.Header{}
		h.Set("Content-Security-Policy", "script-src 'self'")
		SetAssetHeaders(h, Asset{ContentType: ct}, `attachment; filename="x"`, false)
		for k, v := range map[string]string{"Content-Type": want, "Content-Disposition": `attachment; filename="x"`, "X-Content-Type-Options": "nosniff",
			"Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'; sandbox", "Cross-Origin-Resource-Policy": "same-origin",
			"Referrer-Policy": "no-referrer", "Accept-Ranges": "bytes"} {
			if got := h.Values(k); len(got) != 1 || got[0] != v {
				t.Errorf("%s: %s = %q, want %q", ct, k, got, v)
			}
		}
	}
}

// TestTheShellStreamsOnlyWhenTheFramesPolicyLetsItPlayAStream: today's
// content policy (media-src data: blob:) plays no stream; a policy whose
// media-src names the stream's path (MediaStreamSource), or 'self', does; a
// default-src stands in for a missing media-src; a source elsewhere does not.
func TestTheShellStreamsOnlyWhenTheFramesPolicyLetsItPlayAStream(t *testing.T) {
	if MediaStreamAllowed(NoCaps().CSP) {
		t.Fatal("today's content policy is read as playing a stream")
	}
	if got := MediaStreamSource("https://muster.example.test/"); got != "https://muster.example.test/page-media/" {
		t.Fatalf("MediaStreamSource = %q", got)
	}
	for csp, want := range map[string]bool{
		strings.Replace(NoCaps().CSP, "media-src data: blob:", "media-src data: blob: "+MediaStreamSource("https://muster.example.test"), 1): true,
		"default-src 'none'; media-src 'self'":                                   true,
		"default-src https://muster.example.test/page-media/":                    true,
		"default-src https://muster.example.test/page-media/; media-src blob:":   false,
		"media-src https://muster.example.test/other/ https://cdn.example.test/": false,
		"img-src https://muster.example.test/page-media/; media-src data: blob:": false,
		"": false,
	} {
		if got := MediaStreamAllowed(csp); got != want {
			t.Errorf("MediaStreamAllowed(%q) = %v, want %v", csp, got, want)
		}
	}
	if s := Shell(ShellView{Title: "x", FrameSrc: "/s/T/content", Base: "/s/T", Nonce: "N", MediaStream: true}); !strings.Contains(s, `var STREAM=true,MEDIA="/page-media/";`) {
		t.Error("a shell told to stream does not say so to its relay")
	}
}

// TestAnAssetIsDrawnByItsKind: in markdown an image is an <img>, a video a
// <video>, audio an <audio>; a script, model or font is left as written (a
// page's script uses it).
func TestAnAssetIsDrawnByItsKind(t *testing.T) {
	id := func(c byte) string { return strings.Repeat(string(c), 22) }
	o := RenderOptions{Markdown: func(s string) string { return "<p>" + s + "</p>" }, Assets: []Asset{
		{PublicID: id('a'), ContentType: "image/svg+xml"}, {PublicID: id('b'), ContentType: "video/webm"},
		{PublicID: id('c'), ContentType: "audio/mpeg"}, {PublicID: id('d'), ContentType: "model/gltf-binary"},
		{PublicID: id('e'), ContentType: "text/javascript"},
	}}
	got := markdownWithAssets("![logo](asset:"+id('a')+") ![clip](asset:"+id('b')+") ![song](asset:"+id('c')+") ![ship](asset:"+id('d')+") ![code](asset:"+id('e')+")", o)
	for _, want := range []string{`<img src="asset:` + id('a') + `" alt="logo">`,
		`<video src="asset:` + id('b') + `" controls playsinline preload="metadata" aria-label="clip"></video>`,
		`<audio src="asset:` + id('c') + `" controls preload="metadata" aria-label="song"></audio>`,
		`![ship](asset:` + id('d') + `)`, `![code](asset:` + id('e') + `)`} {
		if !strings.Contains(got, want) {
			t.Errorf("the markdown lacks %q: %s", want, got)
		}
	}
}

// TestTheSDKRunsAPagesCodeAssetsInPlaceWithNoNewSource: a script asset is
// run as an inline script of its text in its place, a stylesheet as a style
// element, a font as a data: URL — so the content policy needs no new
// source — and the page goes in only once those have come; muster.asset and
// muster.assetBytes exist, built on the SDK's own saved functions. (The
// content policy's exact value is TestTheContentHeadersAreExactlyTheSandbox's.)
func TestTheSDKRunsAPagesCodeAssetsInPlaceWithNoNewSource(t *testing.T) {
	sdk := sdkScript(Version{Title: "x", Version: 1}, `<script src="asset:`+strings.Repeat("j", 22)+`"></script>`,
		[]Asset{{PublicID: strings.Repeat("j", 22), ContentType: "text/javascript", Size: 40}})
	for _, want := range []string{
		`TYPES={"jjjjjjjjjjjjjjjjjjjjjj":"text/javascript"},SIZES={"jjjjjjjjjjjjjjjjjjjjjj":40}`,
		// Every font (a stylesheet asset may name one the markup does not).
		`function code(a){var k=kind(a);return k==="font"||(k==="script"||k==="style")&&BLOCKS.indexOf("asset:"+a)>=0;}`,
		`if(port&&!ready())return;`,
		`if(k==="script"){n=D.createElement("script");`,
		`n.text=texts[a]+"\n//# sourceURL=asset-"+a+".js";}`,
		`else{n=D.createElement("style");`,
		`var fr=r.createContextualFragment(BLOCKS);inline(fr);m.appendChild(fr);`,
		`R(PT,R(BT,x,[]),[function(t){texts[a]=t;done();},done]);`,
		`if(k==="font"&&FRD){var fr=new FRD();`,
		`asset:function(id){return new P(function(res,rej){`,
		// asset:<id> in the page's script is swapped like any reference
		// (PH+id) before it runs: the SDK reads either back as the id.
		`function aid(x){x=String(x);if(x.indexOf(PH)===0)x=x.slice(PH.length);return x.replace(/^asset:/,"");}`,
		`assetBytes:function(id){return new P(function(res,rej){`,
		`send("asset",a,kind(a)==="media",function(ok,x){`,
	} {
		if !strings.Contains(sdk, want) {
			t.Errorf("the SDK lacks %q", want)
		}
	}
	if strings.Contains(sdk, "fetch(") || strings.Contains(sdk, ".then(") || strings.Contains(sdk, "new Promise") {
		t.Error("the SDK reaches the network or uses the page's Promise")
	}
}
