package api

import (
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
)

// TestALinksByteBudgetScalesWithTheAssetCaps: the per-link budget is 2 GiB, or
// four whole views of a full page, or one asset at its cap, whichever is
// most — so a link holds several cold views of a page at its cap, and no
// asset is ever too large to be served whole (a read over the budget is
// refused outright). A test's override wins.
func TestALinksByteBudgetScalesWithTheAssetCaps(t *testing.T) {
	defer func(one, all int64, b int) {
		pages.MaxAssetBytes, pages.MaxAssetBytesPerPage, pageAssetByteBudget = one, all, b
	}(pages.MaxAssetBytes, pages.MaxAssetBytesPerPage, pageAssetByteBudget)
	pageAssetByteBudget = 0
	for _, c := range []struct {
		one, all int64
		want     int
	}{
		{15 << 20, 100 << 20, 2 << 30}, // small caps: the floor
		{200 << 20, 1 << 30, 4 << 30},  // the defaults: four 1 GiB views
		{3 << 30, 256 << 20, 3 << 30},  // one asset over 2 GiB: served whole
		{4 << 30, 10 << 30, 40 << 30},  // a large page: four views of it
	} {
		pages.MaxAssetBytes, pages.MaxAssetBytesPerPage = c.one, c.all
		got := pageAssetBudget()
		if got != c.want {
			t.Errorf("caps %d/%d: budget %d, want %d", c.one, c.all, got, c.want)
		}
		if int64(got) < pages.MaxAssetBytes || int64(got) < pageAssetBudgetViews*pages.MaxAssetBytesPerPage {
			t.Errorf("caps %d/%d: budget %d holds less than one asset or four page views", c.one, c.all, got)
		}
	}
	pageAssetByteBudget = 250
	if pageAssetBudget() != 250 {
		t.Error("a test's override is not the budget in force")
	}
}
