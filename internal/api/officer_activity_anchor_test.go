package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plugins"
)

// TestAnItemDrawnAsItsSentDraftCarriesItsAnchor: an item a sent draft
// finished is drawn as that draft on the Activity timeline (officerFeed), so
// the draft's entry — the one drawn anchored — carries the item's anchor, the
// one an ask's item chip links to; a draft drawn unanchored, or one of no
// item, carries none.
func TestAnItemDrawnAsItsSentDraftCarriesItsAnchor(t *testing.T) {
	venue, kind, item := plugins.VenueX, plugins.TargetPost, int64(740)
	d := plugins.Draft{ID: 77, Venue: &venue, TargetKind: &kind, Body: "The recap.", Status: plugins.DraftSent, CreatedAt: time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC), OfficerItemID: &item}
	if got := sentEntryHTMLAnchored(d, false, "", true, time.Time{}); !strings.HasPrefix(got, `<li class="min-w-0" id="item-740" `) {
		t.Fatalf("anchored: %.120s", got)
	}
	if got := sentEntryHTMLAnchored(d, false, "", false, time.Time{}); strings.Contains(got, `id="item-`) {
		t.Fatalf("unanchored: %.120s", got)
	}
	d.OfficerItemID = nil
	if got := sentEntryHTMLAnchored(d, false, "", true, time.Time{}); strings.Contains(got, `id="item-`) {
		t.Fatalf("no item: %.120s", got)
	}
}
