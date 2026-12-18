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
		// A plain folder only (no GitHub origin, no pull requests): no
		// repository — the folder's name is not one.
		{Host: "box-a", Session: "w", Window: "@2", Label: "kiwi:2", Online: true, Repo: "2026",
			Focus: &FocusView{Title: "Peeling the kiwi crate", UpdatedAt: now.Add(-2 * time.Hour)}},
		// A home directory: no repository either.
		{Host: "box-a", Session: "w", Window: "@7", Label: "date:7", Online: true, Repo: "home",
			Focus: &FocusView{Title: "Drying the dates", UpdatedAt: now.Add(-3 * time.Hour)}},
		// No repository at all, and a focus: nothing extra.
		{Host: "box-a", Session: "w", Window: "@3", Label: "plum:3", Online: true,
			Focus: &FocusView{Title: "Stewing the plum jam", UpdatedAt: now.Add(-30 * time.Hour)}},
	}
	return list, mirrors
}

// TestThePillsAndRowsCarryTheRepository: each entry's data-switcher-repo is
// its repository's short name and data-switcher-repo-full the whole label,
// on a switcher pill and on a sidebar row alike; an entry with no repository
// — none at all, or only a plain folder ("2026", "home") — carries neither (no
// placeholder, no chip naming the folder).
//
// Red at the commit before the plain-folder rule: kiwi:2 and date:7 carried
// data-switcher-repo="2026" / "home".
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
		} {
			if el := entryOf(html, c.code); !strings.Contains(el, c.want) {
				t.Errorf("%s: %s lacks %s:\n%s", name, c.code, c.want, el)
			}
		}
		// No repository, no attribute — but the entry is there, with its focus.
		for _, code := range []string{"plum:3", "kiwi:2", "date:7"} {
			el := entryOf(html, code)
			if el == "" {
				t.Fatalf("%s: %s is not drawn", name, code)
			}
			if strings.Contains(el, "data-switcher-repo") {
				t.Errorf("%s: %s, with no repository, carries one:\n%s", name, code, el)
			}
		}
	}
	// The pill (what the dock's row draws) carries its focus title and age beside the repo.
	if el := entryOf(all, "fig:1"); !strings.Contains(el, `data-switcher-focus="Pruning the fig orchard" data-switcher-focus-age="5d" data-switcher-focus-stale`) {
		t.Errorf("the pill's focus title and age moved:\n%s", el)
	}
}

// TestTheSwitcherItemsRepositoryIsTheFleetRule: SwitcherItem.Repository is
// focus.RepoOf's label — an <owner>/<name> lower-cased, the GitHub origin
// over the checkout folder, "" for none — a plain folder's name included.
// Literal values, one per entry. Red at the commit before the plain-folder
// rule: kiwi:2 "2026", date:7 "home".
func TestTheSwitcherItemsRepositoryIsTheFleetRule(t *testing.T) {
	list, mirrors := repoChipFixtures(time.Now())
	got := map[string]string{}
	for _, it := range NewSwitcher(list, mirrors, nil, SwitcherCurrent{}).All {
		got[it.Code] = it.Repository
	}
	for code, want := range map[string]string{"ag-wren": "bramble-co/ledgerd", "fig:1": "orchard-labs/fig-press", "kiwi:2": "", "date:7": "", "plum:3": ""} {
		if got[code] != want {
			t.Errorf("%s: repository %q, want %q (all: %v)", code, got[code], want, got)
		}
	}
}

// TestTheRepoChipsLabelIsEscaped: a checkout folder's name is a host's word
// (untrusted); markup in it reaches the page as text inside the attribute (the
// search words), never as an element or a broken-out attribute — and, a plain
// folder's name being no repository, never as a chip.
func TestTheRepoChipsLabelIsEscaped(t *testing.T) {
	mirrors := []MirrorCardView{{Host: "box-a", Session: "w", Window: "@4", Label: "quince:4", Online: true, Repo: `q"x<b>&y`}}
	for name, html := range map[string]string{
		"the switcher": renderString(t, switcherBar(NewSwitcher(nil, mirrors, nil, SwitcherCurrent{}), true)),
		"the sidebar":  renderString(t, NavAgentsList(nil, mirrors, "", time.Now())),
	} {
		el := entryOf(html, "quince:4")
		if want := `data-switcher-words="q&#34;x&lt;b&gt;&amp;y w box-a"`; !strings.Contains(el, want) {
			t.Errorf("%s: lacks %s:\n%s", name, want, el)
		}
		if strings.Contains(el, "data-switcher-repo") {
			t.Errorf("%s: a folder's name drew a chip:\n%s", name, el)
		}
		if strings.Contains(html, "<b>") {
			t.Errorf("%s: the folder's markup reached the page as markup", name)
		}
	}
}

// TestRepoShortName: the chip says an <owner>/<name>'s name alone, any other
// label as it is, and nothing for none.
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
// origin (fig:1), pull requests landing elsewhere (pear:5) — and a plain
// folder, which has no chip, adds no repository word: only its folder word
// (kiwi:2, date:7). Literal words.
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
		"kiwi:2": "2026 w box-a",
		"date:7": "home w box-a",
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
