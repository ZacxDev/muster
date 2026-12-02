package api

import (
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
)

// TestThePageSwitcherThroughTheRealStore: the switcher's route (page_switcher.go)
// against Postgres and its row-level security.
//
//   - The owner's three pages are given change times whose order is NOT their
//     ids' (venue changed last; budget and room at the same moment, so the
//     higher id, room, comes first): the switcher lists them as the Pages
//     screen does, newest activity first, then the higher id, with the page it
//     was opened from marked current.
//   - Its search is the list's: a title's word keeps that page alone.
//   - Another member reading the owner's page through it gets the 404 of no
//     such page and no card; their own switcher lists none of the owner's
//     pages; a request with no session at all (a link's viewer) is refused.
func TestThePageSwitcherThroughTheRealStore(t *testing.T) {
	f := newPageFixture(t)
	const q = `[{"type":"markdown","text":"# Plan"}]`
	venue := f.create(t, f.agent, "Venue survey", q)
	budget := f.create(t, f.agent, "Budget review", q)
	room := f.create(t, f.agent2, "Room booking", q)
	sys := authz.System(f.ctx)
	at10 := time.Date(2031, 3, 2, 10, 0, 0, 0, time.UTC)
	for id, at := range map[int64]time.Time{venue: at10.Add(2 * time.Hour), budget: at10, room: at10} {
		if _, err := f.pool.Exec(sys, `UPDATE pages SET updated_at = $2 WHERE id = $1`, id, at); err != nil {
			t.Fatal(err)
		}
	}
	want := []int64{venue, room, budget}
	if screen := pagesListIDs(t, f.get(t, "/pages", f.ownerHdr()).Body.String()); !slices.Equal(screen, want) {
		t.Fatalf("CONTROL: the Pages screen lists %v, want %v", screen, want)
	}
	sb := strconv.FormatInt(budget, 10)
	w := f.get(t, "/pages/"+sb+"/switcher", f.ownerHdr())
	if w.Code != http.StatusOK {
		t.Fatalf("the owner's switcher: %d %s", w.Code, w.Body.String())
	}
	if got := pswIDs(w.Body.String()); !slices.Equal(got, want) {
		t.Errorf("the switcher lists %v, want the Pages list's %v", got, want)
	}
	if got := pswCurrent(w.Body.String()); !slices.Equal(got, []int64{budget}) {
		t.Errorf("marked current: %v, want [%d]", got, budget)
	}
	if got := pswIDs(f.get(t, "/pages/"+sb+"/switcher?q=venue", f.ownerHdr()).Body.String()); !slices.Equal(got, []int64{venue}) {
		t.Errorf("?q=venue: %v, want [%d]", got, venue)
	}

	// Another member.
	mine := f.create(t, f.otherAgent, "Someone else's notes", q)
	f.session = f.other
	if w := f.get(t, "/pages/"+sb+"/switcher", f.ownerHdr()); w.Code != http.StatusNotFound || len(pswIDs(w.Body.String())) != 0 {
		t.Errorf("another member through the owner's page: %d %s", w.Code, w.Body.String())
	}
	if got := pswIDs(f.get(t, "/pages/"+strconv.FormatInt(mine, 10)+"/switcher", f.ownerHdr()).Body.String()); !slices.Equal(got, []int64{mine}) {
		t.Errorf("another member's own switcher lists %v, want only [%d]", got, mine)
	}
	f.session = f.owner
	// No session at all.
	if w := f.get(t, "/pages/"+sb+"/switcher", nil); w.Code == http.StatusOK || len(pswIDs(w.Body.String())) != 0 {
		t.Errorf("no session: %d %s", w.Code, w.Body.String())
	}
}
