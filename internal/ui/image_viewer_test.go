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

// THE IMAGE VIEWER (image_viewer.go): a thumbnail in muster's own documents
// opens full size in ONE shared viewer, the pages gallery's, drawn for the
// shell. These pin the markup hook each surface draws and that every document
// that draws a thumbnail carries the script.

// viewerTrigger matches the trigger attribute itself, not the group's.
var viewerTrigger = regexp.MustCompile(`data-image-viewer(="")?[\s>]`)

func TestATaskImageAttachmentIsAThumbnailThatOpensInTheViewer(t *testing.T) {
	got := renderRaw(t, noteAttachments([]notes.Attachment{
		{ID: 5, NoteID: 101, Filename: "shot.png", ContentType: "image/png", SizeBytes: 900},
		{ID: 6, NoteID: 101, Filename: "trace.log", ContentType: "text/plain", SizeBytes: 90},
		{ID: 7, NoteID: 101, Filename: "logo.svg", ContentType: "image/svg+xml", SizeBytes: 90},
	}))
	if !strings.Contains(got, ImageViewerGroupAttr) {
		t.Fatalf("the attachments are not one group the viewer walks:\n%s", got)
	}
	if n := len(viewerTrigger.FindAllString(got, -1)); n != 1 {
		t.Fatalf("want exactly one viewer trigger (the PNG), got %d:\n%s", n, got)
	}
	for _, want := range []string{`href="/tasks/101/attachments/5"`, `<img src="/tasks/101/attachments/5" alt="shot.png"`} {
		if !strings.Contains(got, want) {
			t.Errorf("the PNG's thumbnail lacks %q:\n%s", want, got)
		}
	}
	// A log and an SVG (a document that runs script) stay chips, never an <img>.
	if strings.Count(got, "<img") != 1 || !strings.Contains(got, ">trace.log<") || !strings.Contains(got, ">logo.svg<") {
		t.Errorf("only the raster image is a thumbnail:\n%s", got)
	}
}

func TestEveryDocumentThatDrawsAThumbnailCarriesTheViewerScript(t *testing.T) {
	f := Features{}
	task := detailFixture()
	task.Note.Attachments = []notes.Attachment{{ID: 5, NoteID: 613, Filename: "shot.png", ContentType: "image/png"}}
	docs := map[string]string{
		"task detail": renderRaw(t, g.NodeFunc(func(w io.Writer) error { return RenderTaskDetail(w, task, f) })),
	}
	for name, doc := range docs {
		if !strings.Contains(doc, "/static/js/image-viewer.js?v=") {
			t.Errorf("%s does not link the image viewer's script", name)
		}
		if !strings.Contains(doc, ImageViewerAttr) {
			t.Errorf("%s draws no viewer trigger for its image attachment", name)
		}
	}
	for name, doc := range scriptedDocuments(t, f) {
		if !strings.Contains(doc, "/static/js/image-viewer.js?v=") {
			t.Errorf("%s carries the app script but not the viewer's", name)
		}
	}
}

// TestTheViewerScriptDoesWhatThePagesGalleryDoes pins the viewer's behaviours
// by their code: Back closes it (one history entry, popped by a close), arrows
// and keys, swipe through the group, pinch and double-tap zoom.
func TestTheViewerScriptDoesWhatThePagesGalleryDoes(t *testing.T) {
	b, err := fs.ReadFile(web.Files, "static/js/image-viewer.js")
	if err != nil {
		t.Fatalf("the viewer's script is not served: %v", err)
	}
	js := string(b)
	for _, want := range []string{
		"history.pushState({ musterImageViewer: 1 }",
		"addEventListener('popstate'",
		"history.back()",
		"scroll-snap-type:x mandatory",
		"'ArrowRight'", "'Escape'",
		"touchmove", "dblclick",
		"}, true);",
		ImageViewerGroupAttr,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("the viewer's script lacks %q", want)
		}
	}
}
