package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/plugins"
)

// TestFleetViewRowsCarryTheRepoLabel: fleet_view (fleet_list) rows carry the
// repository their session works in as `repository`, by the one repository
// rule (focus.RepoOf) — here an agent's own repository, kept whole and
// lower-cased (one spelling, whatever case the agent wrote it in). A
// mirrored session whose window, agent or pull requests name none has none:
// its focus working directory does not count. Red before: rows had no
// repository at all.
func TestFleetViewRowsCarryTheRepoLabel(t *testing.T) {
	s := fleetTasksServer(t)
	labelled, agent := focus.MirrorSubject(whereLabelledSID), focus.AgentSubject(7)
	s.ext.Agents = listAgents{list: []agents.Agent{{ID: 7, OwnerID: 1, Name: "ag-wren", Status: agents.StatusRunning,
		Repo: "Example-Org/ledger-api", CreatedAt: fleetTasksNow.Add(-10 * time.Hour)}}}
	s.ext.Focus = &memFocus{rows: map[focus.Subject]focus.Focus{
		labelled: {Subject: labelled, Owner: 1, Title: "Invoice rounding fix", Cwd: "/work/projects/invoice-tool"},
		agent:    {Subject: agent, Owner: 1, Title: "Ledger export rework", Cwd: "/srv/checkouts/other-folder"},
	}}
	text := s.toolFleetList(s.attentionPrincipal(context.Background(), 1), `{"view":"full"}`)
	var got struct {
		Sessions []struct {
			ID   string `json:"id"`
			Repo string `json:"repository"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("fleet_list: %v\n%s", err, text)
	}
	repos := map[string]string{}
	for _, r := range got.Sessions {
		repos[r.ID] = r.Repo
	}
	want := map[string]string{
		labelled.String(): "",
		agent.String():    "example-org/ledger-api",
		focus.MirrorSubject(whereUnlabelledSID).String(): "",
	}
	for id, w := range want {
		r, ok := repos[id]
		if !ok {
			t.Errorf("%s: no row in %s", id, text)
			continue
		}
		if r != w {
			t.Errorf("%s: repository %q, want %q", id, r, w)
		}
	}
}

// TestTheCompactLineNamesTheRepo: the compact fleet line carries the repo
// after the focus, literal.
func TestTheCompactLineNamesTheRepo(t *testing.T) {
	now := time.Date(2021, 6, 2, 9, 0, 0, 0, time.UTC)
	sub := fleetSubject{activeAt: now.Add(-2 * time.Hour)}
	r := fleetListRow{ID: "mirror:9f2c", Name: "Billing export", Status: "idle", Focus: "Refactoring the billing export", Repository: "billing-api"}
	if got, want := fleetCompactLine(sub, r, false, now),
		"mirror:9f2c | Billing export | idle | active 2h ago | focus: Refactoring the billing export | repo: billing-api"; got != want {
		t.Errorf("fleet line\n %q\nwant\n %q", got, want)
	}
}

// prListerFake is the pull-request store's newest-first per-session read
// (sessionPRLister) over a fixed list: each session's first per of by, as
// the store bounds it. Every other store method is the nil interface's (none
// is called here).
type prListerFake struct {
	plugins.PRSessionStore
	by map[string][]string // session key -> its PRs' repositories, newest first
}

func (f prListerFake) LatestSessionPRs(_ context.Context, keys []string, per int) (map[string][]plugins.PRSession, error) {
	out := map[string][]plugins.PRSession{}
	for _, k := range keys {
		for i, r := range f.by[k] {
			if i >= per {
				break
			}
			out[k] = append(out[k], plugins.PRSession{ClaudeSession: k, Repo: r, PR: int64(100 + i)})
		}
	}
	return out, nil
}

// repoAttributionServer is fleetTasksServer with the digest on (fleet_list
// and fleet_search read pull requests only then), its two windows checked
// out in pairwise-distinct repositories and pull requests recorded for both:
//
//   - the labelled window sits in a hub checkout (example-org/infra-hub) and
//     its 12 newest pull requests, newest first, are report-builder ×2,
//     billing ×4, three singles, then report-builder ×3. Its newest 3 say
//     report-builder, its newest 10 billing (4 to 3), all 12 report-builder
//     (5 to 4): only the bound of 10 names billing;
//   - the unlabelled window's checkout is example-org/ledger-api, and its two
//     pull requests tie: report-builder (the newer) and ledger-api.
func repoAttributionServer(t *testing.T) *Server {
	t.Helper()
	s := fleetTasksServer(t)
	s.ext.FleetDigest = true
	fm := s.ext.Mirror.(*fakeMirror)
	fm.repos = map[string]string{"@37": "infra-hub", "@4": "ledger-api-fix-rounding"}
	fm.githubRepos = map[string]string{"@37": "example-org/infra-hub", "@4": "example-org/ledger-api"}
	rb, bi := "example-org/report-builder", "example-org/billing"
	s.ext.PRSessions = prListerFake{by: map[string][]string{
		whereLabelledSID: {rb, rb, bi, bi, bi, bi, "example-org/one-off-a", "example-org/one-off-b", "example-org/one-off-c",
			rb, rb, rb},
		whereUnlabelledSID: {rb, "example-org/ledger-api"},
	}}
	s.ext.Agents = listAgents{list: []agents.Agent{{ID: 7, OwnerID: 1, Name: "ag-wren", Status: agents.StatusRunning,
		Repo: "Example-Org/Ledger-API", CreatedAt: fleetTasksNow.Add(-10 * time.Hour)}}}
	return s
}

// TestFleetListWeighsTheNewestPullRequests: a fleet_list row's `repository`
// is the repository most of its session's newest focus.RepoRecentPRs (10)
// pull requests target, ahead of the checkout its window sits in — billing
// for the hub window, which neither its newest 3 nor all 12 name — and a tie
// goes to the checkout's repository when it is one of the tied, though the
// other's pull request is newer. The row still shows only its newest
// fleetPRsPerSession pull requests. An agent's mixed-case owner/name comes
// out lower-cased.
//
// Red before: the hub window was example-org/infra-hub (its checkout won),
// and the agent's row said Example-Org/Ledger-API.
func TestFleetListWeighsTheNewestPullRequests(t *testing.T) {
	s := repoAttributionServer(t)
	text := s.toolFleetList(s.attentionPrincipal(context.Background(), 1), `{"view":"full"}`)
	var got struct {
		Sessions []struct {
			ID   string `json:"id"`
			Repo string `json:"repository"`
			PRs  []struct {
				Repo string `json:"repo"`
			} `json:"prs"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("fleet_list: %v\n%s", err, text)
	}
	want := map[string]string{
		focus.MirrorSubject(whereLabelledSID).String():   "example-org/billing",
		focus.MirrorSubject(whereUnlabelledSID).String(): "example-org/ledger-api",
		focus.AgentSubject(7).String():                   "example-org/ledger-api",
	}
	seen := 0
	for _, r := range got.Sessions {
		w, ok := want[r.ID]
		if !ok {
			continue
		}
		seen++
		if r.Repo != w {
			t.Errorf("%s: repository %q, want %q", r.ID, r.Repo, w)
		}
		if r.ID == focus.MirrorSubject(whereLabelledSID).String() && len(r.PRs) != 3 {
			t.Errorf("%s: shows %d pull requests, want its newest 3", r.ID, len(r.PRs))
		}
	}
	if seen != len(want) {
		t.Fatalf("saw %d of %d rows:\n%s", seen, len(want), text)
	}
}

// TestFleetSearchWeighsTheNewestPullRequests: a fleet_search (focus_search)
// hit's `repository` is fleet_list's for the same session, by the same rule
// over the same newest 10 pull requests: the hub window's billing, the
// ledger-api window's own repository on a tie.
//
// Red before: the hub window's hit said example-org/infra-hub.
func TestFleetSearchWeighsTheNewestPullRequests(t *testing.T) {
	s := repoAttributionServer(t)
	hub, other := focus.MirrorSubject(whereLabelledSID), focus.MirrorSubject(whereUnlabelledSID)
	s.ext.Focus = r1SearchFocus{memFocus: s.ext.Focus.(*memFocus), hits: []focus.Hit{
		{Subject: hub, Title: "Wiring the billing export", Snippet: "export"},
		{Subject: other, Title: "Rounding the ledger export", Snippet: "export"},
	}}
	text := s.toolFocusSearch(s.attentionPrincipal(context.Background(), 1), `{"query":"export"}`)
	var got struct {
		Results []struct {
			ID   string `json:"id"`
			Repo string `json:"repository"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil || len(got.Results) != 2 {
		t.Fatalf("focus_search %v:\n%s", err, text)
	}
	want := []string{"example-org/billing", "example-org/ledger-api"}
	for i, r := range got.Results {
		if r.Repo != want[i] {
			t.Errorf("%s: repository %q, want %q", r.ID, r.Repo, want[i])
		}
	}
}

// TestFleetSearchNamesNoRepositoryForAPlainFolder: a fleet_search
// (focus_search) hit on a session in a plain folder — no GitHub origin, no
// pull requests, its folder "2026" — carries no `repository`, while a hit on
// a GitHub checkout with no pull requests names that checkout's repository
// (not its folder).
//
// Red at the commit before the plain-folder rule: the plain folder's hit said
// "2026".
func TestFleetSearchNamesNoRepositoryForAPlainFolder(t *testing.T) {
	s := fleetTasksServer(t)
	s.ext.FleetDigest = true
	fm := s.ext.Mirror.(*fakeMirror)
	fm.repos = map[string]string{"@37": "ledger-wt-2", "@4": "2026"}
	fm.githubRepos = map[string]string{"@37": "example-org/ledger-api"}
	s.ext.PRSessions = prListerFake{by: map[string][]string{}}
	gh, plain := focus.MirrorSubject(whereLabelledSID), focus.MirrorSubject(whereUnlabelledSID)
	s.ext.Focus = r1SearchFocus{memFocus: s.ext.Focus.(*memFocus), hits: []focus.Hit{
		{Subject: gh, Title: "Wiring the ledger export", Snippet: "export"},
		{Subject: plain, Title: "Sorting the yearly notes export", Snippet: "export"},
	}}
	text := s.toolFocusSearch(s.attentionPrincipal(context.Background(), 1), `{"query":"export"}`)
	var got struct {
		Results []struct {
			ID   string  `json:"id"`
			Repo *string `json:"repository"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil || len(got.Results) != 2 {
		t.Fatalf("focus_search %v:\n%s", err, text)
	}
	want := map[string]string{gh.String(): "example-org/ledger-api", plain.String(): "<none>"}
	for _, r := range got.Results {
		g := "<none>"
		if r.Repo != nil {
			g = *r.Repo
		}
		if g != want[r.ID] {
			t.Errorf("%s: repository %q, want %q", r.ID, g, want[r.ID])
		}
	}
}
