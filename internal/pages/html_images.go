package pages

import (
	"bytes"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// htmlInlineImage is an inline image's address, whole: the kinds an html block
// may show and muster can draw.
var htmlInlineImage = regexp.MustCompile(`(?i)^data:image/(?:png|jpeg|webp|gif);base64,([A-Za-z0-9+/]+={0,2})$`)

// shownImages calls each with the address of every <img> of an html block that
// the block itself does not hide, in order, until it says stop. Hidden is: in a
// comment, a script, a style, a noscript, a text box or a template; marked
// hidden or display:none by its own attributes, or inside something that is.
// What a stylesheet's rule or a script hides cannot be known without running
// the page (docs/pages.md says so).
//
// 🔴 IT ERRS TOWARDS HIDDEN. The one harm is showing a picture nobody was
// shown, so where tags are misnested, and a browser might or might not have
// closed the hidden element, it is still open here.
//
// It reads tags, and builds no tree: a browser's tree of 512 KiB someone wrote
// can be made thousands of times larger than its text, and this may run for a
// stranger's request.
func shownImages(block string, each func(src string) (more bool)) {
	z := html.NewTokenizer(strings.NewReader(block))
	var in hiddenPart
	drawing := 0 // open <svg> and <math>, where <x/> closes itself
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			return
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken && kind != html.EndTagToken {
			continue
		}
		raw, more := z.TagName()
		name := string(raw)
		foreign := name == "svg" || name == "math"
		if kind == html.EndTagToken {
			if foreign {
				drawing = max(0, drawing-1)
			}
			in.end(name)
			continue
		}
		var src []byte
		hides, seen := name == "template" || name == "noscript", map[string]bool{}
		for more {
			var k, v []byte
			k, v, more = z.TagAttr()
			key := string(k)
			if key != "src" && key != "hidden" && key != "style" || seen[key] {
				continue // the first of a name counts, as in a browser
			}
			seen[key] = true
			switch key {
			case "src":
				src = v
			case "hidden":
				hides = true
			case "style":
				hides = hides || bytes.Contains(bytes.ToLower(bytes.Join(bytes.Fields(v), nil)), []byte("display:none"))
			}
		}
		closes := kind == html.SelfClosingTagToken && (drawing > 0 || foreign)
		in.start(name, hides, closes || htmlVoid[name])
		if foreign && !closes {
			drawing++
		}
		if name == "img" && !hides && len(in.open) == 0 && !each(strings.TrimSpace(string(src))) {
			return
		}
	}
}

// htmlVoid is the elements with no end tag.
var htmlVoid = map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true, "input": true,
	"link": true, "meta": true, "param": true, "source": true, "track": true, "wbr": true}

// htmlOpenEnded is the elements people leave open, which the next of their
// kind, or their parent's end, closes.
var htmlOpenEnded = map[string]bool{"p": true, "li": true, "dt": true, "dd": true, "option": true, "optgroup": true}

// hiddenPart is the hidden element being read and what is open inside it, the
// hidden one first; empty outside one.
type hiddenPart struct{ open []string }

func (h *hiddenPart) start(name string, hides, alone bool) {
	if n := len(h.open); n > 0 && htmlOpenEnded[name] && h.open[n-1] == name {
		h.open = h.open[:n-1]
	}
	if !alone && (hides || len(h.open) > 0) {
		h.open = append(h.open, name)
	}
}

// end closes the innermost open element when it is name, or when only
// open-ended ones are inside name's (at most 64 are looked through, so many end
// tags cost no more than their own number). Any other end tag closes nothing.
func (h *hiddenPart) end(name string) {
	from := max(0, len(h.open)-64)
	for i, x := range slices.Backward(h.open[from:]) {
		if x == name {
			h.open = h.open[:from+i]
			return
		}
		if !htmlOpenEnded[x] {
			return
		}
	}
}
