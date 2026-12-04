package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// THE VENDORED PDF LIBRARY (internal/ui pdf_viewer.go) IS PINNED: pdf.js
// 6.5.438, the "legacy" build of the pdfjs-dist package (its polyfills keep
// the Android app's WebView and older phone browsers working), the library
// and its worker byte for byte, with its Apache-2.0 licence beside them — and
// the two JavaScript image decoders from the same package (wasm/: JBIG2 and
// CCITT fax, JPEG 2000), which a scanned page needs with WebAssembly off, with
// their licences (PDFium's and OpenJPEG's BSD, Mozilla's). Changing any of
// them is a decision made here, in review.
//
// It also pins what the bytes can run: no Function constructor and no eval
// call beyond the single polyfill fallback the build carries
// (`Function("return this")()`, reached only where globalThis does not exist,
// which is no browser pdf.js supports).

var pdfjsFiles = map[string]string{
	"static/vendor/pdfjs/pdf.min.mjs":        "522ad2c83bc8a0010e7f0cc60d0892b77c8d2bf2c9702dc12288311d94270f42",
	"static/vendor/pdfjs/pdf.worker.min.mjs": "b4c8353ded0d88d2e2009574a29eb4e0c3ff7e942ecdf51ef5f71566a9667f31",
}

// evalLike is code that compiles a string: an eval call, or the Function
// constructor (with or without new).
// pdfjsDecoders are the decoders, from pdfjs-dist@6.5.438's wasm/ (they carry
// no version line, so the sha256 is the pin), and their licence files.
var pdfjsDecoders = map[string]string{
	"static/vendor/pdfjs/wasm/jbig2_nowasm_fallback.js":    "70150223396487e1ccfef7eac61fc780074ad7fcc9e843b702a8a3bc23107494",
	"static/vendor/pdfjs/wasm/openjpeg_nowasm_fallback.js": "2855f1590e7fd7abbbf204cd13a5c09d30c92fe2c9313fb72b64aa763fe8b4f3",
}

var pdfjsDecoderLicences = map[string]string{
	"static/vendor/pdfjs/wasm/LICENSE_JBIG2":          "The PDFium Authors",
	"static/vendor/pdfjs/wasm/LICENSE_OPENJPEG":       "2-clauses",
	"static/vendor/pdfjs/wasm/LICENSE_PDFJS_JBIG2":    "Apache License, Version 2.0",
	"static/vendor/pdfjs/wasm/LICENSE_PDFJS_OPENJPEG": "Mozilla Foundation",
}

var evalLike = regexp.MustCompile(`(^|[^A-Za-z0-9_$.])(eval|Function)\s*\(`)

func TestTheVendoredPDFLibraryIsPinned(t *testing.T) {
	// Positive and negative controls on the pattern.
	for _, s := range []string{"x=eval(s)", "new Function('a')", `||Function("return this")()`} {
		if !evalLike.MatchString(s) {
			t.Fatalf("control: the pattern misses %q", s)
		}
	}
	for _, s := range []string{"new FunctionBasedShading(d)", "a.evaluate(x)", "isEvalSupported:false"} {
		if evalLike.MatchString(s) {
			t.Fatalf("control: the pattern flags %q", s)
		}
	}
	for path, want := range pdfjsFiles {
		b, err := fs.ReadFile(Static, path)
		if err != nil {
			t.Fatalf("%s does not ship: %v", path, err)
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s is sha256 %s, want %s: a different copy of pdf.js", path, got, want)
		}
		if !strings.Contains(string(b), "pdfjsVersion = 6.5.438\n") {
			t.Errorf("%s does not say it is pdf.js 6.5.438", path)
		}
		got := evalLike.FindAllString(string(b), -1)
		if len(got) != 1 || !strings.Contains(string(b), `||Function("return this")()`) {
			t.Errorf("%s: want exactly the polyfill's Function(\"return this\") and no other eval, got %q", path, got)
		}
	}
	for path, want := range pdfjsDecoders {
		b, err := fs.ReadFile(Static, path)
		if err != nil {
			t.Fatalf("%s does not ship: %v", path, err)
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s is sha256 %s, want %s: a different decoder", path, got, want)
		}
		if got := evalLike.FindAllString(string(b), -1); len(got) != 0 {
			t.Errorf("%s compiles a string: %q", path, got)
		}
	}
	for path, want := range pdfjsDecoderLicences {
		b, err := fs.ReadFile(Static, path)
		if err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%s does not ship, or is not the licence it names (%q): %v", path, want, err)
		}
	}
	lic, err := fs.ReadFile(Static, "static/vendor/pdfjs/LICENSE")
	if err != nil {
		t.Fatalf("pdf.js's licence does not ship beside it: %v", err)
	}
	if !strings.Contains(string(lic), "Apache License") || !strings.Contains(string(lic), "Version 2.0, January 2004") {
		t.Error("static/vendor/pdfjs/LICENSE is not the Apache-2.0 licence")
	}
}
