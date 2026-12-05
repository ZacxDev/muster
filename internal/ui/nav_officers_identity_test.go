package ui

import (
	"testing"
)

// TestSameNamedOfficersAreToldApartByWhatTheyAreFor: officers of one type
// share a name ("Ledger Officer"); each row's second line leads with what that
// officer is for (its id's area, in words), so seven rows of one name read as
// seven officers. A team's officer says its team first. A row whose name
// already says its area (a name that is its id, or one naming the area) does
// not say it twice, and an id with no area adds nothing.
func TestSameNamedOfficersAreToldApartByWhatTheyAreFor(t *testing.T) {
	offs := []NavOfficer{
		{Key: "l1", ID: "ledger:billing-eu", Name: "Ledger Officer", Href: "/officers/ledger:billing-eu"},
		{Key: "l2", ID: "ledger:payroll", Name: "Ledger Officer", Href: "/officers/ledger:payroll", Queued: navIntP(2)},
		{Key: "l3", ID: "ledger:vendors", Name: "Ledger Officer", TeamOwner: 900, Team: "Finance", Href: "/officers/ledger:vendors?owner=900"},
		{Key: "named", ID: "scout:docs", Name: "Docs scout", Href: "/officers/scout:docs"},
		{Key: "bare", ID: "sweeper:night-shift", Href: "/officers/sweeper:night-shift"},
		{Key: "noarea", ID: "solo", Name: "Solo", Href: "/officers/solo"},
		// "main" says nothing: the repository it works on says what it is for;
		// with none, "Main" is all there is.
		{Key: "mainrepo", ID: "ledger:main", Name: "Ledger Officer", Repo: "example-org/billing-api", Href: "/officers/ledger:main"},
		{Key: "mainbare", ID: "audit:main", Name: "Audit Officer", Href: "/officers/audit:main"},
	}
	root, _ := navOfficersRender(t, nil, offs, "")
	_, by := navOfficerRows(root)
	facts := func(k string) string {
		f := ccWithAttr(navOfficerRowOf(t, by, k), "data-nav-officer-facts", "")
		if len(f) != 1 {
			return ""
		}
		return ccText(f[0])
	}
	for k, want := range map[string]string{
		"l1":       "Billing eu · Idle",
		"l2":       "Payroll · asleep · 2 queued",
		"l3":       "Finance · Vendors · Idle",
		"named":    "Idle",
		"bare":     "Idle",
		"noarea":   "Idle",
		"mainrepo": "billing-api · Idle",
		"mainbare": "Main · Idle",
	} {
		if got := facts(k); got != want {
			t.Errorf("%s: second line %q, want %q", k, got, want)
		}
	}
	// The three Ledger Officers' lines differ pairwise.
	seen := map[string]string{}
	for _, k := range []string{"l1", "l2", "l3"} {
		f := facts(k)
		if other, dup := seen[f]; dup {
			t.Errorf("%s and %s read the same: %q", k, other, f)
		}
		seen[f] = k
	}
}

// TestOfficerAreaNameIsTheIDsAreaInWords pins the one reading of an id's area.
func TestOfficerAreaNameIsTheIDsAreaInWords(t *testing.T) {
	for id, want := range map[string]string{
		"ledger:billing-eu": "Billing eu",
		"marketing:acme":    "Acme",
		"a:b_c:d":           "B c — D",
		"solo":              "",
		"":                  "",
		"ledger:":           "",
	} {
		if got := OfficerAreaName(id); got != want {
			t.Errorf("OfficerAreaName(%q) = %q, want %q", id, got, want)
		}
	}
}
