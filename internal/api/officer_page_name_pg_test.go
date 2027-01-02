package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// THE OFFICER PAGE'S BREADCRUMB SAYS WHAT ITS CARD'S HEADING SAYS. Both are
// renderOfficerDetail's one `name` (ui.OfficerPlainName(v.Name, v.ID)), so a
// page can never call an officer one thing above its card and another on it.
//
// For a MUSTER_OFFICERS officer that name is its id in words ("Scout — Alpha"),
// NOT its type's name: viewOfEnv carries none, because env officers share a
// type by their id's prefix and the type's name alone would not tell two of
// them apart (TestTheHeadShowsItsTitleAndItsCharterSummary pins the heading).
// The type here is named "Backup check" — sharing no word with the id — so a
// crumb drawn from the type's name, or from anything but the heading's name,
// fails.
//
// ⚠ An INVARIANT guard: it was green before the e2e fix that prompted it (the
// e2e spec, not the page, expected the type's name).
const (
	nmA        = "scout:alpha"
	nmB        = "scout:beta"
	nmTypeName = "Backup check"
	nmEnv      = `[{"id":"` + nmA + `","backend":"builtin","daily_budget_usd":10},{"id":"` + nmB + `","backend":"builtin","daily_budget_usd":10}]`
)

func TestTheOfficerBreadcrumbIsItsHeadingsName(t *testing.T) {
	r := newPageRig(t, declRigOpts{pods: true, env: nmEnv})
	sys := authz.System(context.Background())
	if err := r.store.PutType(sys, 1, builtin.Type{Key: "scout", Name: nmTypeName, Charter: "Check the backups."}); err != nil {
		t.Fatal(err)
	}
	if err := r.store.PutDef(sys, 1, builtin.Def{Officer: nmA, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{nmA: "Scout — Alpha", nmB: "Scout — Beta"} {
		doc := parseHTML(t, r.page(t, 1, http.MethodGet, "/officers/"+id, nil).Body.String())
		var cur []string
		for _, nav := range nodesWith(doc, "aria-label", "Breadcrumb") {
			for _, n := range nodesWith(nav, "aria-current", "page") {
				cur = append(cur, strings.TrimSpace(nodeText(n)))
			}
		}
		var h1 []string
		for _, head := range nodesWith(doc, "id", "officer-head") {
			for _, n := range elementsNamed(head, "h1") {
				h1 = append(h1, strings.TrimSpace(nodeText(n)))
			}
		}
		if len(cur) != 1 || cur[0] != want {
			t.Errorf("%s: the breadcrumb's current crumb is %q, want [%q]", id, cur, want)
		}
		if len(h1) != 1 || h1[0] != want {
			t.Errorf("%s: the card's heading is %q, want [%q]", id, h1, want)
		}
	}
}
