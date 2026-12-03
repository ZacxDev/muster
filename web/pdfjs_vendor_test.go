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
// and its worker byte for byte, with its Apache-2.0 licence beside them.
// Changing any of them is a decision made here, in review.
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
	lic, err := fs.ReadFile(Static, "static/vendor/pdfjs/LICENSE")
	if err != nil {
		t.Fatalf("pdf.js's licence does not ship beside it: %v", err)
	}
	if !strings.Contains(string(lic), "Apache License") || !strings.Contains(string(lic), "Version 2.0, January 2004") {
		t.Error("static/vendor/pdfjs/LICENSE is not the Apache-2.0 licence")
	}
}
