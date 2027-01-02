package plugins

import (
	"strings"
	"testing"
	"time"
)

// TestATrustedHostAdmitsOnlyItsOwnHostsSessions: a set filed from a host
// session qualifies only on the policy's ONE trusted host; a pod agent's set
// (host "") is unaffected. Each case names its own term's words.
func TestATrustedHostAdmitsOnlyItsOwnHostsSessions(t *testing.T) {
	now := time.Date(2030, 3, 4, 5, 6, 7, 0, time.UTC)
	p, cs := policyFixture(now)
	host := "host-trusted"
	p.TrustedHost = &host
	if why := ContentPolicyRefusalFrom(p, cs, "content:example", "host-trusted", 1, 4, now); why != "" {
		t.Fatalf("control: a session on the trusted host was declined: %s", why)
	}
	if why := ContentPolicyRefusalFrom(p, cs, "content:example", "", 1, 4, now); why != "" {
		t.Fatalf("control: a pod agent's set was declined: %s", why)
	}
	if why := ContentPolicyRefusalFrom(p, cs, "content:example", "host-other", 1, 4, now); !strings.Contains(why, "host host-other, which content policy 7 does not trust") {
		t.Fatalf("another host's session: %q", why)
	}
	p.TrustedHost = nil
	if why := ContentPolicyRefusalFrom(p, cs, "content:example", "host-trusted", 1, 4, now); !strings.Contains(why, "does not trust") {
		t.Fatalf("a host session under a policy that trusts no host: %q", why)
	}
}

// TestTheBindingCoversTheTrustedHostAndTheAutoStart: naming, changing or
// dropping the trusted host, or the auto-start's repository or cap, moves the
// binding — so an Enable shown other terms is refused.
func TestTheBindingCoversTheTrustedHostAndTheAutoStart(t *testing.T) {
	now := time.Date(2030, 3, 4, 5, 6, 7, 0, time.UTC)
	base, _ := policyFixture(now)
	h, h2, repo, repo2 := "host-a", "host-b", "example/render", "example/other"
	seen := map[string]string{"none": ContentPolicySHA256(base)}
	for name, mut := range map[string]func(*ContentPolicy){
		"trusted":    func(p *ContentPolicy) { p.TrustedHost = &h },
		"other host": func(p *ContentPolicy) { p.TrustedHost = &h2 },
		"auto-start": func(p *ContentPolicy) {
			p.TrustedHost, p.AutoStart, p.AutoStartRepo, p.MaxStartsPerWeek = &h, true, &repo, 3
		},
		"other repo": func(p *ContentPolicy) {
			p.TrustedHost, p.AutoStart, p.AutoStartRepo, p.MaxStartsPerWeek = &h, true, &repo2, 3
		},
		"other cap": func(p *ContentPolicy) {
			p.TrustedHost, p.AutoStart, p.AutoStartRepo, p.MaxStartsPerWeek = &h, true, &repo, 4
		},
	} {
		p := base
		mut(&p)
		got := ContentPolicySHA256(p)
		for other, sha := range seen {
			if sha == got {
				t.Errorf("%s has the same binding as %s", name, other)
			}
		}
		seen[name] = got
	}
}

// TestAutoStartTermsAreValidated: auto-start needs a trusted host, a
// repository and a cap of 1-50; its fields without it are refused.
func TestAutoStartTermsAreValidated(t *testing.T) {
	now := time.Date(2030, 3, 4, 5, 6, 7, 0, time.UTC)
	ok := NewContentPolicy{Plugin: "example-relay", PostingOfficer: "social:example", AuthorOfficer: "content:example", MaxEntriesPerSet: 3,
		MaxSetsPerDay: 2, MaxSetsPerWeek: 5, Venues: []string{"example.social"}, MinVetoHours: 2, ExpiresAt: now.Add(time.Hour),
		TrustedHost: "host-a", AutoStart: true, AutoStartRepo: "example/render", MaxStartsPerWeek: 3}
	if err := ok.validate(now); err != nil {
		t.Fatalf("control: %v", err)
	}
	for name, mut := range map[string]func(*NewContentPolicy){
		"no trusted host": func(p *NewContentPolicy) { p.TrustedHost = "" },
		"bad host":        func(p *NewContentPolicy) { p.TrustedHost = "Host_A" },
		"no repo":         func(p *NewContentPolicy) { p.AutoStartRepo = "" },
		"cap 0":           func(p *NewContentPolicy) { p.MaxStartsPerWeek = 0 },
		"cap over":        func(p *NewContentPolicy) { p.MaxStartsPerWeek = MaxPolicyStartsPerWeek + 1 },
		"repo without it": func(p *NewContentPolicy) { p.AutoStart, p.MaxStartsPerWeek = false, 0 },
	} {
		p := ok
		mut(&p)
		if err := p.validate(now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
