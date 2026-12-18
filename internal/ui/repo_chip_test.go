package ui

import (
	"strings"
	"testing"
	"time"
)

// THE REPO CHIP (entryRepoAttrs): the switcher's pills and the sidebar's rows
// — what the dock's rows and the palette's results are drawn from — carry the
// repository the entry works in, as the server decided it: the short name the
// chip says, and the whole label for its tooltip.
//
// The fixtures' repositories are pairwise distinct, and the window with both
// a GitHub origin and a checkout folder names DIFFERENT ones, so a chip read
// from the wrong field, or from the wrong entry, reads wrong.

func repoChipFixtures(now time.Time) ([]AgentCardView, []MirrorCardView) {
	list := []AgentCardView{{ID: 1, Name: "ag-wren", Status: "running", Repo: "Bramble-Co/Ledgerd",
		Focus: &FocusView{Title: "Indexing the wren archive", UpdatedAt: now.Add(-50 * time.Hour)}}}
	mirrors := []MirrorCardView{
		// GitHub origin and checkout folder disagree: the origin wins, lower-cased.
		{Host: "box-a", Session: "w", Window: "@1", Label: "fig:1", Online: true, GitHubRepo: "Orchard-Labs/Fig-Press", Repo: "fp-worktree-2",
			Focus: &FocusView{Title: "Pruning the fig orchard", UpdatedAt: now.Add(-5*24*time.Hour - 3*time.Hour)}},
		// A checkout folder only: its name as written.
		{Host: "box-a", Session: "w", Window: "@2", Label: "kiwi:2", Online: true, Repo: "Kiwi-Crate",
			Focus: &FocusView{Title: "Peeling the kiwi crate", UpdatedAt: now.Add(-2 * time.Hour)}},
		// No repository at all, and a focus: nothing extra.
		{Host: "box-a", Session: "w", Window: "@3", Label: "plum:3", Online: true,
			Focus: &FocusView{Title: "Stewing the plum jam", UpdatedAt: now.Add(-30 * time.Hour)}},
	}
	return list, mirrors
}

// TestThePillsAndRowsCarryTheRepository: each entry's data-switcher-repo is
// its repository's short name and data-switcher-repo-full the whole label,
// on a switcher pill and on a sidebar row alike; an entry with no repository
// carries neither (no placeholder).
func TestThePillsAndRowsCarryTheRepository(t *testing.T) {
	now := time.Now()
	list, mirrors := repoChipFixtures(now)
	page := renderString(t, switcherBar(NewSwitcher(list, mirrors, nil, SwitcherCurrent{}), true))
	all := page[strings.Index(page, `data-switcher-list="all"`):strings.Index(page, `id="switcher-views"`)]
	nav := renderString(t, NavAgentsList(list, mirrors, "", now))
	for name, html := range map[string]string{"the switcher's All row": all, "the sidebar": nav} {
		for _, c := range []struct{ code, want string }{
			{"ag-wren", `data-switcher-repo="ledgerd" data-switcher-repo-full="bramble-co/ledgerd"`},
			{"fig:1", `data-switcher-repo="fig-press" data-switcher-repo-full="orchard-labs/fig-press"`},
			{"kiwi:2", `data-switcher-repo="Kiwi-Crate" data-switcher-repo-full="Kiwi-Crate"`},
		} {
			if el := entryOf(html, c.code); !strings.Contains(el, c.want) {
				t.Errorf("%s: %s lacks %s:\n%s", name, c.code, c.want, el)
			}
		}
		// CONTROL: no repository, no attribute — but the entry is there, with its focus.
		el := entryOf(html, "plum:3")
		if el == "" {
			t.Fatalf("%s: plum:3 is not drawn", name)
		}
		if strings.Contains(el, "data-switcher-repo") {
			t.Errorf("%s: an entry with no repository carries one:\n%s", name, el)
		}
	}
	// The pill (what the dock's row draws) carries its focus title and age beside the repo.
	if el := entryOf(all, "fig:1"); !strings.Contains(el, `data-switcher-focus="Pruning the fig orchard" data-switcher-focus-age="5d" data-switcher-focus-stale`) {
		t.Errorf("the pill's focus title and age moved:\n%s", el)
	}
}

// TestTheSwitcherItemsRepositoryIsTheFleetRule: SwitcherItem.Repository is
// focus.RepoOf's label — an <owner>/<name> lower-cased, the GitHub origin
// over the checkout folder, a folder's name kept as written, "" for none.
// Literal values, one per entry.
func TestTheSwitcherItemsRepositoryIsTheFleetRule(t *testing.T) {
	list, mirrors := repoChipFixtures(time.Now())
	got := map[string]string{}
	for _, it := range NewSwitcher(list, mirrors, nil, SwitcherCurrent{}).All {
		got[it.Code] = it.Repository
	}
	for code, want := range map[string]string{"ag-wren": "bramble-co/ledgerd", "fig:1": "orchard-labs/fig-press", "kiwi:2": "Kiwi-Crate", "plum:3": ""} {
		if got[code] != want {
			t.Errorf("%s: repository %q, want %q (all: %v)", code, got[code], want, got)
		}
	}
}

// TestTheRepoChipsLabelIsEscaped: a checkout folder's name is a host's word
// (untrusted); markup in it reaches the page as text inside the attribute,
// never as an element or a broken-out attribute.
func TestTheRepoChipsLabelIsEscaped(t *testing.T) {
	mirrors := []MirrorCardView{{Host: "box-a", Session: "w", Window: "@4", Label: "quince:4", Online: true, Repo: `q"x<b>&y`}}
	for name, html := range map[string]string{
		"the switcher": renderString(t, switcherBar(NewSwitcher(nil, mirrors, nil, SwitcherCurrent{}), true)),
		"the sidebar":  renderString(t, NavAgentsList(nil, mirrors, "", time.Now())),
	} {
		el := entryOf(html, "quince:4")
		if want := `data-switcher-repo="q&#34;x&lt;b&gt;&amp;y"`; !strings.Contains(el, want) {
			t.Errorf("%s: lacks %s:\n%s", name, want, el)
		}
		if strings.Contains(html, "<b>") {
			t.Errorf("%s: the folder's markup reached the page as markup", name)
		}
	}
}

// TestRepoShortName: the chip says an <owner>/<name>'s name alone, a folder's
// name as it is, and nothing for none.
func TestRepoShortName(t *testing.T) {
	for in, want := range map[string]string{
		"orchard-labs/fig-press": "fig-press",
		"Kiwi-Crate":             "Kiwi-Crate",
		"  plum-tools  ":         "plum-tools",
		"":                       "",
	} {
		if got := RepoShortName(in); got != want {
			t.Errorf("RepoShortName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestTheChipWeighsTheCachedPullRequests: a window's PRRepos (what fleet_list
// weighs, internal/api's cache) outvote its checkout's one vote — two pull
// requests in orchard-labs/cider-mill (one spelled in another case) beat the
// hub checkout — and nil
// PRRepos (not known yet) leaves the checkout's.
func TestTheChipWeighsTheCachedPullRequests(t *testing.T) {
	mirrors := []MirrorCardView{
		{Host: "box-a", Session: "w", Window: "@5", Label: "pear:5", Online: true, GitHubRepo: "orchard-labs/hub-infra", Repo: "hub-infra",
			PRRepos: []string{"Orchard-Labs/Cider-Mill", "orchard-labs/cider-mill"}},
		{Host: "box-a", Session: "w", Window: "@6", Label: "lime:6", Online: true, GitHubRepo: "orchard-labs/hub-infra", Repo: "hub-infra"},
	}
	got := map[string]string{}
	for _, it := range NewSwitcher(nil, mirrors, nil, SwitcherCurrent{}).All {
		got[it.Code] = it.Repository
	}
	if got["pear:5"] != "orchard-labs/cider-mill" || got["lime:6"] != "orchard-labs/hub-infra" {
		t.Errorf("repositories %v, want pear:5 orchard-labs/cider-mill and lime:6 orchard-labs/hub-infra", got)
	}
}

// TestTypingTheChipsTextFindsTheEntry: the palette and the dock's filter
// match data-switcher-words, so the chip's repository is among them whenever
// it is not the folder word already there — a worktree folder under a GitHub
// origin (fig:1), pull requests landing elsewhere (pear:5) — and is not
// repeated when it is (kiwi:2, folder and chip alike). Literal words.
func TestTypingTheChipsTextFindsTheEntry(t *testing.T) {
	list, mirrors := repoChipFixtures(time.Now())
	mirrors = append(mirrors, MirrorCardView{Host: "box-a", Session: "w", Window: "@5", Label: "pear:5", Online: true,
		GitHubRepo: "orchard-labs/hub-infra", Repo: "hub-infra", PRRepos: []string{"orchard-labs/cider-mill", "orchard-labs/cider-mill"}})
	words := map[string]string{}
	for _, it := range NewSwitcher(list, mirrors, nil, SwitcherCurrent{}).All {
		words[it.Code] = it.Words
	}
	for code, want := range map[string]string{
		"fig:1":  "fp-worktree-2 orchard-labs/fig-press w box-a",
		"pear:5": "hub-infra orchard-labs/cider-mill w box-a",
		"kiwi:2": "kiwi-crate w box-a",
		"plum:3": "w box-a",
	} {
		if words[code] != want {
			t.Errorf("%s: words %q, want %q", code, words[code], want)
		}
	}
	// An agent: its repository once (the chip's is the same, lower-cased).
	if w := words["ag-wren"]; !strings.HasPrefix(w, "bramble-co/ledgerd ") || strings.Count(w, "ledgerd") != 1 {
		t.Errorf("ag-wren: words %q, want its repository once, first", w)
	}
}
