package plugins

import (
	"strings"
	"testing"
	"time"
)

// policyFixture is an enabled policy and a set that satisfies every term of
// it, with values pairwise distinct (and distinct from every bound), so a
// mutant comparing the wrong pair of fields is seen.
func policyFixture(now time.Time) (ContentPolicy, ContentSet) {
	p := ContentPolicy{ID: 7, PluginID: 41, PostingOfficer: "social:example", AuthorOfficer: "content:example", Status: ContentPolicyEnabled,
		MaxEntriesPerSet: 3, MaxSetsPerDay: 2, MaxSetsPerWeek: 5, Venues: []string{"example.social", "example.status"}, MinVetoHours: 6,
		ExpiresAt: now.Add(30 * 24 * time.Hour)}
	author := "content:example"
	cs := ContentSet{ID: 9, PluginID: 41, Officer: "social:example", Status: ContentSetPending, VetoHours: 8, ExpiresAt: now.Add(20 * 24 * time.Hour),
		AuthorOfficer: &author,
		Entries: []ContentEntry{
			{Key: "a", Venue: "example.social", MediaSHA256: []string{strings.Repeat("a", 64)}},
			{Key: "b", Venue: "example.status", MediaSHA256: []string{strings.Repeat("b", 64)}},
		}}
	return p, cs
}

// TestContentPolicyRefusalNamesEachTerm: the control set qualifies; each
// case breaks ONE term and must be declined with that term's own words (so
// an earlier term cannot be the one that fired).
func TestContentPolicyRefusalNamesEachTerm(t *testing.T) {
	now := time.Date(2030, 3, 4, 5, 6, 7, 0, time.UTC)
	p, cs := policyFixture(now)
	if why := ContentPolicyRefusal(p, cs, "content:example", 1, 4, now); why != "" {
		t.Fatalf("control: the qualifying set was declined: %s", why)
	}
	cases := []struct {
		name        string
		mut         func(*ContentPolicy, *ContentSet, *string, *int, *int)
		wantContain string
	}{
		{"proposed", func(p *ContentPolicy, _ *ContentSet, _ *string, _, _ *int) { p.Status = ContentPolicyProposed }, "is proposed, not enabled"},
		{"disabled", func(p *ContentPolicy, _ *ContentSet, _ *string, _, _ *int) { p.Status = ContentPolicyDisabled }, "is disabled, not enabled"},
		{"expired", func(p *ContentPolicy, _ *ContentSet, _ *string, _, _ *int) { p.ExpiresAt = now }, "expired"},
		{"other plugin", func(_ *ContentPolicy, cs *ContentSet, _ *string, _, _ *int) { cs.PluginID = 42 }, "plugin is not"},
		{"other posting officer", func(_ *ContentPolicy, cs *ContentSet, _ *string, _, _ *int) { cs.Officer = "social:other" }, "posting officer"},
		{"other author", func(_ *ContentPolicy, _ *ContentSet, a *string, _, _ *int) { *a = "content:other" }, "authoring officer"},
		{"no author", func(_ *ContentPolicy, _ *ContentSet, a *string, _, _ *int) { *a = "" }, "authoring officer"},
		{"not pending", func(_ *ContentPolicy, cs *ContentSet, _ *string, _, _ *int) { cs.Status = ContentSetRejected }, "not pending"},
		{"templates", func(_ *ContentPolicy, cs *ContentSet, _ *string, _, _ *int) {
			cs.Templates = []ContentTemplate{{Key: "t"}}
		}, "DM templates"},
		{"too many entries", func(p *ContentPolicy, _ *ContentSet, _ *string, _, _ *int) { p.MaxEntriesPerSet = 1 }, "has 2 entries"},
		{"no entries", func(_ *ContentPolicy, cs *ContentSet, _ *string, _, _ *int) { cs.Entries = nil }, "has 0 entries"},
		{"venue", func(_ *ContentPolicy, cs *ContentSet, _ *string, _, _ *int) { cs.Entries[1].Venue = "example.forum" }, "venue example.forum is not"},
		{"media later", func(_ *ContentPolicy, cs *ContentSet, _ *string, _, _ *int) { cs.Entries[0].MediaSHA256 = nil }, "media later"},
		{"veto window", func(_ *ContentPolicy, cs *ContentSet, _ *string, _, _ *int) { cs.VetoHours = 5 }, "veto window is 5 hours"},
		{"outlives the policy", func(p *ContentPolicy, _ *ContentSet, _ *string, _, _ *int) {
			p.ExpiresAt = now.Add(10 * 24 * time.Hour)
		}, "expires after"},
		{"day cap", func(_ *ContentPolicy, _ *ContentSet, _ *string, d, _ *int) { *d = 2 }, "last 24 hours"},
		{"week cap", func(_ *ContentPolicy, _ *ContentSet, _ *string, _, w *int) { *w = 5 }, "last 7 days"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, cs := policyFixture(now)
			cs.Entries = append([]ContentEntry(nil), cs.Entries...)
			author, day, week := "content:example", 1, 4
			c.mut(&p, &cs, &author, &day, &week)
			why := ContentPolicyRefusal(p, cs, author, day, week, now)
			if !strings.Contains(why, c.wantContain) {
				t.Fatalf("declined with %q; want it to name %q", why, c.wantContain)
			}
		})
	}
}

// TestContentPolicySHA256BindsEveryTerm: changing any one term changes the
// binding (so an enable naming the old one is refused); the venues' order
// and the status do not.
func TestContentPolicySHA256BindsEveryTerm(t *testing.T) {
	now := time.Date(2030, 3, 4, 5, 6, 7, 0, time.UTC)
	base, _ := policyFixture(now)
	want := ContentPolicySHA256(base)
	if len(want) != 64 {
		t.Fatalf("binding %q", want)
	}
	same := base
	same.Venues = []string{"example.status", "example.social"}
	same.Status = ContentPolicyProposed
	if ContentPolicySHA256(same) != want {
		t.Error("the venues' order or the status moved the binding")
	}
	for name, mut := range map[string]func(*ContentPolicy){
		"plugin":      func(p *ContentPolicy) { p.PluginID++ },
		"posting":     func(p *ContentPolicy) { p.PostingOfficer = "social:other" },
		"author":      func(p *ContentPolicy) { p.AuthorOfficer = "content:other" },
		"max entries": func(p *ContentPolicy) { p.MaxEntriesPerSet++ },
		"per day":     func(p *ContentPolicy) { p.MaxSetsPerDay++ },
		"per week":    func(p *ContentPolicy) { p.MaxSetsPerWeek++ },
		"venues":      func(p *ContentPolicy) { p.Venues = []string{"example.social"} },
		"veto":        func(p *ContentPolicy) { p.MinVetoHours++ },
		"expiry":      func(p *ContentPolicy) { p.ExpiresAt = p.ExpiresAt.Add(time.Second) },
	} {
		p := base
		mut(&p)
		if ContentPolicySHA256(p) == want {
			t.Errorf("changing %s did not move the binding", name)
		}
	}
}

// TestNewContentPolicyValidate: the bounds, each at the edge it refuses, with
// a control that passes.
func TestNewContentPolicyValidate(t *testing.T) {
	now := time.Date(2030, 3, 4, 5, 6, 7, 0, time.UTC)
	ok := NewContentPolicy{Plugin: "example-relay", PostingOfficer: "social:example", AuthorOfficer: "content:example", MaxEntriesPerSet: 3,
		MaxSetsPerDay: 2, MaxSetsPerWeek: 5, Venues: []string{"example.social"}, MinVetoHours: 2, ExpiresAt: now.Add(time.Hour)}
	if err := ok.validate(now); err != nil {
		t.Fatalf("control: %v", err)
	}
	for name, mut := range map[string]func(*NewContentPolicy){
		"veto under the floor":  func(p *NewContentPolicy) { p.MinVetoHours = 1 },
		"same officer":          func(p *NewContentPolicy) { p.AuthorOfficer = p.PostingOfficer },
		"bad officer":           func(p *NewContentPolicy) { p.AuthorOfficer = "content" },
		"week under day":        func(p *NewContentPolicy) { p.MaxSetsPerWeek = 1 },
		"no venues":             func(p *NewContentPolicy) { p.Venues = nil },
		"venue twice":           func(p *NewContentPolicy) { p.Venues = []string{"example.social", "example.social"} },
		"expired":               func(p *NewContentPolicy) { p.ExpiresAt = now },
		"past the longest life": func(p *NewContentPolicy) { p.ExpiresAt = now.Add((MaxContentSetDays*24 + 1) * time.Hour) },
		"no entries":            func(p *NewContentPolicy) { p.MaxEntriesPerSet = 0 },
	} {
		p := ok
		mut(&p)
		if err := p.validate(now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
