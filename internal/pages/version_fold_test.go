package pages

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestTheShellsVersionMenuFoldsItsOlderVersions: the owner's view's version
// menu lists the newest VersionListLimit (lowered to 3) and the CURRENT
// version (2, older than them) and folds the rest behind "Show N older
// versions", a <details> that opens in place, each folded version still a
// link to itself — the current one never only inside the fold; within the
// limit there is no fold.
func TestTheShellsVersionMenuFoldsItsOlderVersions(t *testing.T) {
	defer func(v int) { VersionListLimit = v }(VersionListLimit)
	VersionListLimit = 3
	menu := func(n int) string {
		var vs []ShellVersion
		for v := n; v >= 1; v-- {
			vs = append(vs, ShellVersion{Version: v, Current: v == 2, Href: "/pages/7/view?v=" + strconv.Itoa(v)})
		}
		html := Shell(ShellView{Title: "x", FrameSrc: "/c", Base: "/pages/7/versions/2", Nonce: "N",
			Owner: &OwnerChrome{PageID: 7, Version: 2, Versions: vs, DetailHref: "/pages/7"}})
		i := strings.Index(html, `id="page-versions"`)
		j := strings.Index(html[i:], `</ul><hr>`)
		return html[i : i+j]
	}
	links := func(html string) string {
		var out []string
		for _, m := range regexp.MustCompile(`data-version-link="(\d+)"`).FindAllStringSubmatch(html, -1) {
			out = append(out, m[1])
		}
		return strings.Join(out, ",")
	}
	m := menu(7)
	fold := strings.Index(m, `<details data-versions-older>`)
	if fold < 0 {
		t.Fatalf("seven versions with a limit of 3: no fold in the menu:\n%s", m)
	}
	if got := links(m[:fold]); got != "7,6,5,2" {
		t.Fatalf("the menu lists %s before its fold; want the newest 3 and the current one, 7,6,5,2", got)
	}
	if got := links(m[fold:]); got != "4,3,1" || !strings.Contains(m[fold:], `<summary data-versions-older-summary>Show 3 older versions</summary>`) ||
		!strings.Contains(m[fold:], `href="/pages/7/view?v=1"`) {
		t.Fatalf("the fold holds %s; want 4,3,1 behind Show 3 older versions, each a link:\n%s", got, m[fold:])
	}
	if one := menu(5); !strings.Contains(one, `>Show 1 older version</summary>`) || links(one) != "5,4,3,2,1" {
		t.Fatalf("one older version (5..3, the current 2, then 1 folded): %s", one)
	}
	if m := menu(3); strings.Contains(m, "data-versions-older") || links(m) != "3,2,1" {
		t.Fatalf("a page within the limit: %s", m)
	}
}
