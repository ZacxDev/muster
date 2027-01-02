package api

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestThePageScreenIsOneReadableColumn: the owner's page screen (/pages/{id})
// is one column of rows, capped (ui.PageDetailWidthClass) — on the wide nav
// column its rows ran ~2400px across an ultrawide — and its bottom row
// (Delete, its ⓘ, All pages) is one group: All pages is IN the delete row,
// after Delete, with no ml-auto pushing it to the far edge.
//
// 🔴 RED at the base: the section had no cap and All pages carried ml-auto.
func TestThePageScreenIsOneReadableColumn(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Width check page", `[{"type":"markdown","text":"one"}]`)
	doc := f.get(t, "/pages/"+strconv.FormatInt(id, 10), f.ownerHdr()).Body.String()
	sec := regexp.MustCompile(`<section class="([^"]*)" data-testid="page-detail"`).FindStringSubmatch(doc)
	if sec == nil {
		t.Fatalf("no page-detail section:\n%.1500s", doc)
	}
	if !strings.Contains(" "+sec[1]+" ", " max-w-4xl ") {
		t.Errorf("the page screen is not capped: %q", sec[1])
	}
	row := regexp.MustCompile(`(?s)<div class="([^"]*)" data-page-delete-box>(.*?)</div>\n</section>`).FindStringSubmatch(doc)
	if row == nil {
		t.Fatalf("no delete row (the owner manages the page):\n%.3000s", doc[strings.Index(doc, `data-testid="page-detail"`):])
	}
	if strings.Contains(row[1], "ml-auto") || strings.Contains(row[2], "ml-auto") {
		t.Errorf("the delete row pushes an action to the far edge: %q", row[0])
	}
	del, all := strings.Index(row[2], "Delete this page</button>"), strings.Index(row[2], `data-page-all>All pages</a>`)
	if del < 0 || all < 0 || all < del {
		t.Errorf("All pages is not in the delete row after Delete (delete %d, all %d): %s", del, all, row[2])
	}
}
