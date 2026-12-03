package ui

import (
	"io"
	"io/fs"
	"regexp"
	"strings"
	"testing"

	g "maragu.dev/gomponents"

	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/web"
)

// A PDF ATTACHMENT IS A VIEWER ITEM (pdf_viewer.go): drawn on the device by
// pdf.js, opened in the page's own viewer — never a download link, a new tab
// or a navigation — and only a document that draws one links the script.

// pdfScriptTag is the PDF script's tag, any build's hash.
var pdfScriptTag = regexp.MustCompile(`<script src="/static/js/pdf-viewer\.js\?v=[0-9a-f]{12}"></script>`)

// viewerItemTag is every opening tag that carries the viewer's trigger hook.
var viewerItemTag = regexp.MustCompile(`<(a|img|button)\b[^>]*\bdata-image-viewer(="[^"]*")?[\s>][^>]*>|<(a|img|button)\b[^>]*\bdata-image-viewer>`)

func TestAnAsksPDFIsAViewerItemNotADownload(t *testing.T) {
	got := AskMediaStrip([]AskFile{
		{Name: "shot.png", Type: "image/png", Size: "12 KB", URL: "/attention/asks/9/attachments/AAAAAAAAAAAAAAAAAAAAAA", Image: true},
		{Name: "carousels.pdf", Type: "application/pdf", Size: "2.4 MB", URL: "/attention/asks/9/attachments/DDDDDDDDDDDDDDDDDDDDDD", PDF: true},
	})
	open := `<a role="listitem" data-ask-media-pdf href="/attention/asks/9/attachments/DDDDDDDDDDDDDDDDDDDDDD" hx-boost="false" class="` + AskChipClass +
		`" title="carousels.pdf (2.4 MB)" data-image-viewer data-image-viewer-pdf data-image-viewer-caption="carousels.pdf">` +
		`<span data-pdf-thumb hidden></span><svg data-pdf-icon class="h-4 w-4 shrink-0" viewBox="0 0 24 24"`
	tail := `<span class="min-w-0 truncate">carousels.pdf</span><span class="shrink-0 tabular-nums text-fg2" data-pdf-pages>2.4 MB</span></a>`
	if !strings.Contains(got, open) || !strings.Contains(got, tail) {
		t.Fatalf("the PDF is not a viewer item with its name and size:\n%s", got)
	}
	for _, bad := range []string{"download", "target=", "<iframe", "<object", "<embed", "data-ask-media-file"} {
		if strings.Contains(got, bad) {
			t.Errorf("the strip holds %q:\n%s", bad, got)
		}
	}
	if n := len(pdfScriptTag.FindAllString(got, -1)); n != 1 {
		t.Errorf("want the PDF script linked once beside the strip, got %d:\n%s", n, got)
	}
	// The page's strip (large images) draws the PDF the same way.
	if large := AskMediaStripLarge([]AskFile{{Name: "carousels.pdf", Size: "2.4 MB", URL: "/attention/asks/9/attachments/DDDDDDDDDDDDDDDDDDDDDD", PDF: true}}); !strings.Contains(large, open) || len(pdfScriptTag.FindAllString(large, -1)) != 1 {
		t.Errorf("the ask page's strip does not draw the PDF as a viewer item:\n%s", large)
	}
}

func TestOnlyAStripOrTaskThatDrawsAPDFLinksItsScript(t *testing.T) {
	none := AskMediaStrip([]AskFile{
		{Name: "shot.png", Size: "1 KB", URL: "/attention/asks/9/attachments/AAAAAAAAAAAAAAAAAAAAAA", Image: true},
		{Name: "logs.zip", Type: "application/zip", Size: "1 KB", URL: "/attention/asks/9/attachments/BBBBBBBBBBBBBBBBBBBBBB"},
	})
	if strings.Contains(none, "pdf-viewer") {
		t.Errorf("a strip with no PDF links the PDF script:\n%s", none)
	}
	two := AskMediaStrip([]AskFile{
		{Name: "a.pdf", Size: "1 KB", URL: "/attention/asks/9/attachments/DDDDDDDDDDDDDDDDDDDDDD", PDF: true},
		{Name: "b.pdf", Size: "1 KB", URL: "/attention/asks/9/attachments/EEEEEEEEEEEEEEEEEEEEEE", PDF: true},
	})
	if n := len(pdfScriptTag.FindAllString(two, -1)); n != 1 {
		t.Errorf("two PDFs: want the script once, got %d", n)
	}
	task := renderRaw(t, noteAttachments([]notes.Attachment{{ID: 5, NoteID: 101, Filename: "shot.png", ContentType: "image/png"}}))
	if strings.Contains(task, "pdf-viewer") {
		t.Errorf("a task with no PDF links the PDF script:\n%s", task)
	}
	taskPDF := renderRaw(t, noteAttachments([]notes.Attachment{{ID: 8, NoteID: 101, Filename: "brief.pdf", ContentType: "application/pdf", SizeBytes: 2048}}))
	if n := len(pdfScriptTag.FindAllString(taskPDF, -1)); n != 1 {
		t.Errorf("a task with a PDF: want the script once, got %d:\n%s", n, taskPDF)
	}

	// Whole documents: a task page with a PDF carries it; no shell document
	// without one does.
	f := Features{Attention: true}
	v := detailFixture()
	v.Note.Attachments = []notes.Attachment{{ID: 8, NoteID: 613, Filename: "brief.pdf", ContentType: "application/pdf; name=brief.pdf", SizeBytes: 2048}}
	doc := renderRaw(t, g.NodeFunc(func(w io.Writer) error { return RenderTaskDetail(w, v, f) }))
	if len(pdfScriptTag.FindAllString(doc, -1)) != 1 || !strings.Contains(doc, "/static/js/image-viewer.js?v=") {
		t.Errorf("the task page with a PDF links the viewer's or the PDF script %d time(s)", len(pdfScriptTag.FindAllString(doc, -1)))
	}
	docs := scriptedDocuments(t, f)
	if len(docs) < 5 {
		t.Fatalf("control: only %d documents to look at", len(docs))
	}
	for name, d := range docs {
		if strings.Contains(d, "pdf-viewer.js") || strings.Contains(d, "pdf.min.mjs") {
			t.Errorf("%s draws no PDF but loads the PDF script", name)
		}
	}
}

func TestATasksPDFIsAViewerItemAndItsImageOpensInThePage(t *testing.T) {
	got := renderRaw(t, noteAttachments([]notes.Attachment{
		{ID: 5, NoteID: 101, Filename: "shot.png", ContentType: "image/png", SizeBytes: 900},
		{ID: 8, NoteID: 101, Filename: "brief.pdf", ContentType: "Application/PDF", SizeBytes: 2048},
		{ID: 6, NoteID: 101, Filename: "trace.log", ContentType: "text/plain", SizeBytes: 90},
	}))
	pdf := `<a data-task-attachment-pdf href="/tasks/101/attachments/8" hx-boost="false" class="inline-flex items-center gap-1.5 rounded-lg bg-s2/80 px-2.5 py-1 text-xs font-medium text-fg2 ring-1 ring-inset ring-line transition hover:bg-s3/80 hover:text-fg"` +
		` title="brief.pdf (2 KB)" data-image-viewer data-image-viewer-pdf data-image-viewer-caption="brief.pdf"><span data-pdf-thumb hidden></span>`
	if !strings.Contains(got, pdf) || !strings.Contains(got, `data-pdf-pages>2 KB</span></a>`) {
		t.Fatalf("the task's PDF is not a viewer item:\n%s", got)
	}
	img := `<a href="/tasks/101/attachments/5" hx-boost="false" data-image-viewer="" data-task-attachment-image=""`
	if !strings.Contains(got, img) {
		t.Fatalf("the task's image does not open in the page (no target, no new tab):\n%s", got)
	}
	// The log stays the download chip it was: a link that opens the file.
	log := `<a href="/tasks/101/attachments/6" target="_blank" hx-boost="false" class="inline-flex items-center gap-1.5 rounded-lg bg-s2/80 px-2.5 py-1 text-xs font-medium text-fg2 ring-1 ring-inset ring-line transition hover:bg-s3/80 hover:text-fg">`
	if !strings.Contains(got, log) || strings.Count(got, "data-image-viewer=") != 1 || strings.Count(got, "data-image-viewer ") != 1 {
		t.Fatalf("the log is not the plain chip, or a hook is missing or extra:\n%s", got)
	}
}

// TestNoViewerItemLeavesThePage: on every surface ui draws, no element that
// opens in the viewer carries a target or a download — so a tap never opens a
// tab (which the Android app hands to one with no session) or saves the file.
func TestNoViewerItemLeavesThePage(t *testing.T) {
	surfaces := map[string]string{
		"ask strip": AskMediaStrip([]AskFile{
			{Name: "a.png", Size: "1 KB", URL: "/attention/asks/9/attachments/AAAAAAAAAAAAAAAAAAAAAA", Image: true},
			{Name: "b.pdf", Size: "1 KB", URL: "/attention/asks/9/attachments/DDDDDDDDDDDDDDDDDDDDDD", PDF: true},
		}),
		"ask page strip": AskMediaStripLarge([]AskFile{
			{Name: "a.png", Size: "1 KB", URL: "/attention/asks/9/attachments/AAAAAAAAAAAAAAAAAAAAAA", Image: true},
			{Name: "b.pdf", Size: "1 KB", URL: "/attention/asks/9/attachments/DDDDDDDDDDDDDDDDDDDDDD", PDF: true},
		}),
		"task attachments": renderRaw(t, noteAttachments([]notes.Attachment{
			{ID: 5, NoteID: 1, Filename: "a.png", ContentType: "image/png"},
			{ID: 6, NoteID: 1, Filename: "b.pdf", ContentType: "application/pdf"},
		})),
	}
	for name, html := range surfaces {
		tags := viewerItemTag.FindAllString(html, -1)
		if len(tags) != 2 {
			t.Fatalf("%s: control: want the image and the PDF as viewer items, found %d:\n%s", name, len(tags), html)
		}
		for _, tag := range tags {
			if strings.Contains(tag, "target=") || strings.Contains(tag, "download") {
				t.Errorf("%s: a viewer item leaves the page: %s", name, tag)
			}
		}
	}
}

// TestThePDFScriptsAreConfiguredSafely pins the configuration by its code: the
// bytes are fetched same-origin as data, pdf.js runs with no eval, no XFA, no
// WebAssembly and no scripting layer, from the vendored copy; the viewer walks
// a PDF's pages and loads the script itself when a document's tag did not run.
func TestThePDFScriptsAreConfiguredSafely(t *testing.T) {
	read := func(p string) string {
		b, err := fs.ReadFile(web.Files, p)
		if err != nil {
			t.Fatalf("%s is not served: %v", p, err)
		}
		return string(b)
	}
	js := read("static/js/pdf-viewer.js")
	for _, want := range []string{
		"fetch(url, { credentials: 'same-origin' })", "r.arrayBuffer()", "data: new Uint8Array(v[1])",
		"isEvalSupported: false, enableXfa: false, useWasm: false",
		"import(LIB)", "/static/vendor/pdfjs/pdf.min.mjs?v=", "/static/vendor/pdfjs/pdf.worker.min.mjs?v=",
		"new IntersectionObserver(",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("pdf-viewer.js lacks %q", want)
		}
	}
	for _, bad := range []string{"enableScripting", "AnnotationLayer", "iframe", "<embed", "<object", "blob:", "wasmUrl", "eval("} {
		if strings.Contains(js, bad) {
			t.Errorf("pdf-viewer.js holds %q", bad)
		}
	}
	vw := read("static/js/image-viewer.js")
	for _, want := range []string{"'" + PDFAttr + "'", "/static/js/pdf-viewer.js?v=", "P.open(d.src)", "release(q)", "data-image-viewer-download", "history.pushState({ musterImageViewer: 1 }"} {
		if !strings.Contains(vw, want) {
			t.Errorf("image-viewer.js lacks %q", want)
		}
	}
}
