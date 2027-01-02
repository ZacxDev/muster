package api

import (
	"slices"
	"testing"

	"github.com/ZacxDev/muster/internal/ui"
)

// TestTheSidebarsPagesAreTheViewersOwn: through Postgres and its row-level
// security, the sidebar's Pages tab lists the owner their page and another
// member theirs, and neither the other's.
func TestTheSidebarsPagesAreTheViewersOwn(t *testing.T) {
	f := newPageFixture(t)
	const q = `[{"type":"markdown","text":"# Plan"}]`
	mine := f.create(t, f.agent, "Venue survey", q)
	theirs := f.create(t, f.otherAgent, "Someone else's notes", q)
	if got := navPageIDs(f.get(t, ui.NavPagesTabPath, f.ownerHdr()).Body.String()); !slices.Equal(got, []int64{mine}) {
		t.Errorf("the owner's tab lists %v, want [%d]", got, mine)
	}
	f.session = f.other
	if got := navPageIDs(f.get(t, ui.NavPagesTabPath, f.ownerHdr()).Body.String()); !slices.Equal(got, []int64{theirs}) {
		t.Errorf("another member's tab lists %v, want [%d]", got, theirs)
	}
}
