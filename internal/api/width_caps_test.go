package api

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plugins"
)

// TestTheContentEntrysBodyIsAtTheProseMeasure: an officer's content entry —
// the sheet and the page alike — draws the post's body capped at the prose
// measure (ui.ProseWidthClass): on the wide nav column the page's card is
// wide, and a post at full width is unreadable. Fixture text distinct from
// every constant the entry writes.
//
// 🔴 RED at the base: the body carried no cap.
func TestTheContentEntrysBodyIsAtTheProseMeasure(t *testing.T) {
	h := contentEntryDetailHTML(officerScope{}, plugins.ContentSet{Title: "Heron set"},
		plugins.ContentEntry{ID: 31, Body: "Marigold body text"}, nil, time.Now())
	m := regexp.MustCompile(`<p class="([^"]*)" data-content-body>Marigold body text</p>`).FindStringSubmatch(h)
	if m == nil {
		t.Fatalf("no body in the entry:\n%s", h)
	}
	if !strings.Contains(" "+m[1]+" ", " max-w-[70ch] ") {
		t.Errorf("the body is not capped at the prose measure: %q", m[1])
	}
}

// TestThePageScreensActionRowIsOneGroup: the page screen's bottom row (Delete,
// its ⓘ, All pages) pushes nothing to the far edge — no ml-auto anywhere in
// the row's class or the All pages link — so on an ultrawide its actions sit
// together. The rendered row is TestThePageScreenIsOneReadableColumn's (a
// Postgres test).
//
// 🔴 RED at the base: "All pages" carried ml-auto (~1750px from Delete at
// 2560).
func TestThePageScreensActionRowIsOneGroup(t *testing.T) {
	if strings.Contains(pageActionRowClass, "ml-auto") || !strings.Contains(pageActionRowClass, "flex") {
		t.Errorf("the action row's class: %q", pageActionRowClass)
	}
}
