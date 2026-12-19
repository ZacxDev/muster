package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE "N NEW" OF AN OFFICER (builtin.MarkSeen, builtin.UnreadCounts): what
// finished since the viewer last opened its page, on the sidebar and the
// Officers list, cleared by opening the page.

// TestNewCountsClearWhenTheOwnerOpensThePage: two finished items are "2 new"
// on the Officers list and on the sidebar's officer row; opening the
// officer's page clears both; one more finished item is "1 new" again. An
// open item is never counted.
func TestNewCountsClearWhenTheOwnerOpensThePage(t *testing.T) {
	w := newOutboundWorld(t, true)
	sys := authz.System(w.ctx)
	finish := func(subject string) {
		t.Helper()
		id, _, err := w.store.Enqueue(w.ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "plugin.note", SubjectKey: subject}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.store.ResolveItem(sys, 1, builtinOfficerID, id, "done", "read "+subject, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	finish("n-1")
	finish("n-2")
	if _, _, err := w.store.Enqueue(w.ctx, 1, builtin.NewItem{Officer: builtinOfficerID, Kind: "plugin.note", SubjectKey: "still-open"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	viewer := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession})
	newOf := func() (store int, sidebar int, list string) {
		t.Helper()
		m, err := w.store.UnreadCounts(viewer, []int64{1}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range w.srv.navOfficers(viewer) {
			if o.ID == builtinOfficerID {
				sidebar = o.Unread
			}
		}
		rec := w.do("GET", "/officers", "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) })
		page := rec.Body.String()
		if i := strings.Index(page, `data-officer="`+builtinOfficerID+`"`); i >= 0 {
			row := page[i:]
			if j := strings.Index(row, "</li>"); j > 0 {
				row = row[:j]
			}
			list = row
		}
		return m[builtin.OfficerRef{Owner: 1, Officer: builtinOfficerID}], sidebar, list
	}
	if s, side, row := newOf(); s != 2 || side != 2 || !strings.Contains(row, "2 new") {
		t.Fatalf("before the look: store %d, sidebar %d, list row has 2 new %v; want 2, 2, true", s, side, strings.Contains(row, "2 new"))
	}
	page := w.officerPage()
	if strings.Count(page, "data-timeline-new") != 2 {
		t.Fatalf("the page marks %d entries new, want the 2 finished since the last look", strings.Count(page, "data-timeline-new"))
	}
	if s, side, row := newOf(); s != 0 || side != 0 || strings.Contains(row, " new") {
		t.Fatalf("after the look: store %d, sidebar %d, list row %q", s, side, row)
	}
	time.Sleep(10 * time.Millisecond)
	finish("n-3")
	if s, side, row := newOf(); s != 1 || side != 1 || !strings.Contains(row, "1 new") {
		t.Fatalf("after one more: store %d, sidebar %d, list row has 1 new %v", s, side, strings.Contains(row, "1 new"))
	}
}

// TestTheOfficersListRowSaysWhatNeedsYou: the officer's row on the Officers
// list names the first thing waiting on the viewer (a pending draft, before
// a refusal: the officer page's Needs-you order), links straight to that
// draft's card, and counts the rest; with nothing waiting it draws no such
// line. The separate combined "Needs you" block is gone (the rows carry it),
// and the page is in the officer page's column, its sections not in the card
// grid (operator walkthrough).
func TestTheOfficersListRowSaysWhatNeedsYou(t *testing.T) {
	w := newOutboundWorld(t, true)
	list := func() (page, row string) {
		rec := w.do("GET", "/officers", "", func(r *http.Request) { r.Header.Set("Cookie", sessionCookieFor(w.srv)) })
		page = rec.Body.String()
		i := strings.Index(page, `data-officer="`+builtinOfficerID+`"`)
		if i < 0 {
			t.Fatalf("no row for the officer:\n%.1500s", page)
		}
		row = page[i:]
		return page, row[:strings.Index(row, "</li>")]
	}
	p, row := list()
	if strings.Contains(row, "data-officer-needs") {
		t.Fatalf("control: an officer with nothing waiting draws a needs-you line:\n%s", row)
	}
	if !strings.Contains(p, `class="`+ui.NavDocumentAgentClass+`"`) || strings.Contains(p, `class="`+ui.NavDocumentColumnClass+`"`) ||
		strings.Contains(p, ui.NavCardGridClass) {
		t.Errorf("the Officers list is not in the officer page's column, or its sections are in the card grid")
	}
	draft := w.readyDraft()
	w.refusedDraft("A cadence post.", "cadence: later")
	p, row = list()
	if strings.Contains(p, `id="officers-needs-you"`) {
		t.Errorf("the list still draws the separate Needs you block")
	}
	for _, want := range []string{
		`data-officer-needs="2"`,
		`<a href="/asks?tab=drafts#draft-` + strconv.FormatInt(draft, 10) + `" class="relative z-10 font-semibold text-accent underline-offset-2 hover:underline" data-officer-needs-link>Needs you: Reply on example.forum</a>`,
		`<span class="text-fg2" data-officer-needs-more>and 1 more</span>`,
	} {
		if !strings.Contains(row, want) {
			t.Errorf("the officer's row has no\n%s\nin\n%s", want, row)
		}
	}
}
