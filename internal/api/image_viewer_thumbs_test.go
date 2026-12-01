package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
)

// EVERY THUMBNAIL ON THE ASKS PAGE OPENS IN THE SHARED VIEWER (ui
// image_viewer.go): a content set's media and a draft's images carry its hook,
// inside a group it walks. A video is not an image: it keeps its own link.

func TestAContentEntrysImageThumbnailsOpenInTheViewer(t *testing.T) {
	got := contentThumbsHTML(plugins.ContentEntry{ID: 5, Media: []plugins.ContentMedia{{ContentType: "image/png"}, {ContentType: "video/mp4"}, {ContentType: "image/jpeg"}}})
	if !strings.Contains(got, `data-content-thumbs data-image-viewer-group>`) {
		t.Errorf("the thumbnails are not one group:\n%s", got)
	}
	if n := strings.Count(got, `data-content-thumb data-image-viewer role="button" tabindex="0">`); n != 2 {
		t.Errorf("want both images to carry the viewer's hook, got %d:\n%s", n, got)
	}
	if strings.Count(got, "data-image-viewer ") != 2 || !strings.Contains(got, `data-content-thumb>video 2</a>`) {
		t.Errorf("the video must stay a plain link:\n%s", got)
	}
}

func TestADraftsImageIsATriggerAndItsVideoIsNot(t *testing.T) {
	img := stepUpMediumHTML(41, attention.StepUpMedium{N: 0, Type: "image/png"}, stepUpMediumThumb)
	if !strings.Contains(img, ` data-image-viewer role="button" tabindex="0">`) {
		t.Errorf("a draft's image does not open in the viewer:\n%s", img)
	}
	vid := stepUpMediumHTML(41, attention.StepUpMedium{N: 1, Type: "video/mp4"}, stepUpMediumOne)
	if strings.Contains(vid, "data-image-viewer") {
		t.Errorf("a video is not a viewer trigger:\n%s", vid)
	}
}
