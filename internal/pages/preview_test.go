package pages

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// LINK PREVIEWS (preview.go). Every title, name and address is invented.

// metaTags is doc's <meta property|name=… content=…> elements as a browser's
// parser reads them: key to its values.
func metaTags(t *testing.T, doc string) map[string][]string {
	t.Helper()
	root, err := html.Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "meta" {
			key, content := "", ""
			for _, a := range n.Attr {
				switch a.Key {
				case "property", "name":
					key = a.Val
				case "content":
					content = a.Val
				}
			}
			out[key] = append(out[key], content)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}

func previewKeys(tags map[string][]string) (keys []string) {
	for k := range tags {
		if strings.HasPrefix(k, "og:") || strings.HasPrefix(k, "twitter:") {
			keys = append(keys, k)
		}
	}
	return keys
}

func testPreview() *LinkPreview {
	return &LinkPreview{Title: "Launch plan", Description: "Pick a date.", SiteName: "Example Studio",
		URL: "https://pages.example.com/s/tok", Image: "https://pages.example.com/s/tok/card.png?v=1", ImageType: "image/png", ImageWidth: 1200, ImageHeight: 630}
}

// TestALinksShellCarriesItsPreview: every tag, once, with its value; and the
// document still tells search engines not to index it and sends no referrer.
func TestALinksShellCarriesItsPreview(t *testing.T) {
	got := metaTags(t, Shell(ShellView{Title: "Launch plan", Nonce: "n", Preview: testPreview()}))
	want := map[string]string{
		"og:type": "website", "og:title": "Launch plan", "og:description": "Pick a date.", "og:site_name": "Example Studio",
		"og:url": "https://pages.example.com/s/tok", "og:image": "https://pages.example.com/s/tok/card.png?v=1", "og:image:type": "image/png",
		"og:image:width": "1200", "og:image:height": "630", "og:image:alt": "Launch plan",
		"twitter:card": "summary_large_image", "twitter:title": "Launch plan", "twitter:description": "Pick a date.",
		"twitter:image": "https://pages.example.com/s/tok/card.png?v=1",
	}
	for k, v := range want {
		if len(got[k]) != 1 || got[k][0] != v {
			t.Errorf("%s = %q, want one %q", k, got[k], v)
		}
	}
	if n := len(previewKeys(got)); n != len(want) {
		t.Errorf("%d preview tags %v, want %d", n, previewKeys(got), len(want))
	}
	if got["robots"][0] != "noindex, nofollow" || got["referrer"][0] != "no-referrer" {
		t.Errorf("robots %q, referrer %q", got["robots"], got["referrer"])
	}
}

// TestAPreviewsVideoIsTagged: with a video, its tags and a video type; the
// image stays, and so does the large card, which is no player. Under http
// there is no secure address.
func TestAPreviewsVideoIsTagged(t *testing.T) {
	p := testPreview()
	p.Video, p.VideoWidth, p.VideoHeight = "https://pages.example.com/s/tok/preview.mp4?v=2", 1080, 1920
	got := metaTags(t, Shell(ShellView{Title: "Launch plan", Nonce: "n", Preview: p}))
	for k, v := range map[string]string{"og:type": "video.other", "og:video": p.Video, "og:video:secure_url": p.Video, "og:video:type": "video/mp4", "og:video:width": "1080",
		"og:video:height": "1920", "og:image": p.Image, "twitter:card": "summary_large_image"} {
		if len(got[k]) != 1 || got[k][0] != v {
			t.Errorf("%s = %q, want one %q", k, got[k], v)
		}
	}
	p.Video = "http://pages.example.com/s/tok/preview.mp4?v=2"
	got = metaTags(t, Shell(ShellView{Title: "Launch plan", Nonce: "n", Preview: p}))
	if len(got["og:video:secure_url"]) != 0 || got["og:video"][0] != p.Video || len(got["twitter:player"]) != 0 {
		t.Errorf("under http: %v", got)
	}
}

// TestTheOwnersViewHasNoPreview: the owner's shell draws no preview tag even
// handed one; so does a shell handed none. The link's shell is the control.
func TestTheOwnersViewHasNoPreview(t *testing.T) {
	for name, v := range map[string]ShellView{
		"the owner's view": {Title: "Launch plan", Nonce: "n", Owner: &OwnerChrome{PageID: 1, Version: 1}, Preview: testPreview()},
		"no preview":       {Title: "Launch plan", Nonce: "n"},
	} {
		if k := previewKeys(metaTags(t, Shell(v))); len(k) != 0 {
			t.Errorf("%s has preview tags %v", name, k)
		}
	}
	if len(previewKeys(metaTags(t, Shell(ShellView{Title: "Launch plan", Nonce: "n", Preview: testPreview()})))) == 0 {
		t.Fatal("control: a link's shell has none either")
	}
}

// TestAPreviewsWordsCannotLeaveTheirAttribute: quotes and markup in every
// value come back from a parser exactly as written, and add no element.
func TestAPreviewsWordsCannotLeaveTheirAttribute(t *testing.T) {
	const evil = `"><script>alert(1)</script><meta property="og:evil" content='x' & "`
	p := testPreview()
	p.Title, p.Description, p.SiteName, p.URL, p.Image, p.ImageType, p.Video = evil, evil, evil, evil, evil, evil, evil
	doc := Shell(ShellView{Title: "Launch plan", Nonce: "n", Preview: p})
	got := metaTags(t, doc)
	for _, k := range []string{"og:title", "og:description", "og:site_name", "og:url", "og:image", "og:image:type", "og:image:alt", "og:video", "twitter:title", "twitter:description", "twitter:image"} {
		if len(got[k]) != 1 || got[k][0] != evil {
			t.Errorf("%s = %q, want the words as written", k, got[k])
		}
	}
	if _, ok := got["og:evil"]; ok || strings.Contains(doc, "<script>alert(1)") {
		t.Error("a value broke out of its attribute")
	}
}

// TestAPreviewWithNoAddressLeavesItOut: with no absolute address there is no
// og:url and no image tag, and the card is the small one; no name, no
// og:site_name.
func TestAPreviewWithNoAddressLeavesItOut(t *testing.T) {
	p := testPreview()
	p.URL, p.Image, p.SiteName = "", "", ""
	got := metaTags(t, Shell(ShellView{Title: "Launch plan", Nonce: "n", Preview: p}))
	for k := range got {
		if strings.HasPrefix(k, "og:image") || k == "og:url" || k == "og:site_name" || k == "twitter:image" {
			t.Errorf("%s = %q", k, got[k])
		}
	}
	if got["twitter:card"][0] != "summary" || got["og:title"][0] != "Launch plan" || got["og:description"][0] != "Pick a date." {
		t.Errorf("the rest: %v", got)
	}
}

// TestAPreviewsPictureIsThePagesOwn: the cover, else the first image shown;
// nothing with the title card, which offers no video either. A page it embeds
// and a picture on another host are neither.
func TestAPreviewsPictureIsThePagesOwn(t *testing.T) {
	types := map[string]string{assetID(1): "image/png", assetID(2): "image/jpeg", assetID(3): "video/mp4"}
	b, _ := blocksOf(t, `[{"type":"page","page":7},{"type":"markdown","text":"![a](https://example.com/a.png) ![v](asset:`+assetID(3)+`) ![b](asset:`+assetID(1)+`)"}]`)
	v := Version{Blocks: b, PreviewVideo: PreviewVideo{ID: assetID(3), Width: 1, Height: 1}}
	check := func(step, want string, video bool) {
		t.Helper()
		if id, data := v.PreviewImage(types); id != want || data != "" || (v.ShownVideo().ID != "") != video {
			t.Errorf("%s: %q %q, video %v", step, id, data, v.ShownVideo())
		}
	}
	check("the first image", assetID(1), true)
	v.Cover = assetID(2)
	check("the cover", assetID(2), true)
	v.Preview = PreviewTitle
	check("the title card", "", false)
	v = Version{Blocks: b[:1]}
	check("an embed alone", "", false)
}

// TestCleanPreview: "title" or nothing.
func TestCleanPreview(t *testing.T) {
	for in, want := range map[string]string{"": "", " Title ": "title", "title": "title"} {
		if got, err := CleanPreview(in); err != nil || got != want {
			t.Errorf("CleanPreview(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"none", "off", "false"} {
		if _, err := CleanPreview(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("CleanPreview(%q) = %v, want refused", bad, err)
		}
	}
}

// TestCleanSummary: one trimmed line of at most 200 characters, or nothing.
func TestCleanSummary(t *testing.T) {
	for in, want := range map[string]string{"  Pick a date.  ": "Pick a date.", "": "", "   ": "",
		strings.Repeat("é", 200): strings.Repeat("é", 200)} {
		if got, err := CleanSummary(in); err != nil || got != want {
			t.Errorf("CleanSummary(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{strings.Repeat("a", 201), "two\nlines", "a\tb", "evil\u202eexe", "a\u2028b", "a\x00b"} {
		if _, err := CleanSummary(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("CleanSummary(%q) = %v, want refused", bad, err)
		}
	}
}
