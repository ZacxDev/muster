package api

import (
	"context"
	"io"
	"log"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestTheDeleteAsksForTheOfficersName (UI audit B5): an officer is deleted by
// typing its NAME — the one its page is headed by — exactly; a wrong name, its
// name in another case, a part of it and nothing are refused. Its id still
// confirms (a script posting it), and neither is weaker than the id alone
// was: each is a value only this officer's page shows, matched exactly. Red
// before: only the id confirmed.
func TestTheDeleteAsksForTheOfficersName(t *testing.T) {
	for _, c := range []struct {
		typed, typeName, id string
		want                bool
	}{
		{"Ledger Officer", "Ledger Officer", "ledger:main", true},
		{"  Ledger Officer ", "Ledger Officer", "ledger:main", true},
		{"ledger:main", "Ledger Officer", "ledger:main", true},
		{"Marketing — Acme", "", "marketing:acme", true}, // no name: the words its page shows
		{"Ledger", "Ledger Officer", "ledger:main", false},
		{"ledger officer", "Ledger Officer", "ledger:main", false},
		{"Other Officer", "Ledger Officer", "ledger:main", false},
		{"ledger:other", "Ledger Officer", "ledger:main", false},
		{"", "Ledger Officer", "ledger:main", false},
		{"   ", "", "x", false},
	} {
		if got := officerDeleteConfirmed(c.typed, c.typeName, c.id); got != c.want {
			t.Errorf("typed %q for %q (%s): confirmed = %v, want %v", c.typed, c.typeName, c.id, got, c.want)
		}
	}
	// The page asks for the name it is headed by, folded, its button quiet.
	v := declaredOfficerView{ID: "ledger:main", Name: "Ledger Officer"}
	html := officerDeleteHTML(officerScope{Owner: 1, Manage: true}, v, false)
	for _, want := range []string{
		`<details class="` + adminCard + `" id="officer-delete"><summary class="min-h-[44px] `,
		`To confirm, type its name: <strong data-delete-name>Ledger Officer</strong></label>`,
		`<button type="submit" class="` + ui.QuietDangerButtonClass + ` self-start">Delete officer</button>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the delete lacks %s:\n%s", want, html)
		}
	}
	if strings.Contains(html, "<code>") || strings.Contains(html, "bg-danger") {
		t.Errorf("the delete still asks for a code, or is a filled danger button:\n%s", html)
	}
	if !strings.Contains(officerDeleteHTML(officerScope{Owner: 1, Manage: true}, v, true), `id="officer-delete" open>`) {
		t.Error("a refused confirmation does not reopen the delete")
	}
}

// TestInstancesAreCopiesNotIDs (UI audit B6): the Instances card counts its
// copies in words — "2 copies, not started" on one line when none has
// started — and their names are behind the heading's ⓘ, never its text.
// Red before: each copy's name (officer-<id>-<n>) was a line of its own.
func TestInstancesAreCopiesNotIDs(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	names := []string{"officer-ledger-main-a1b2-1", "officer-ledger-main-a1b2-2"}
	v := declaredOfficerView{ID: "ledger:main", RunsOn: officers.RuntimeHost, Instances: names}
	out := s.officerInstances(context.Background(), officerScope{Owner: 1, Manage: true}, v)
	if !strings.Contains(out, `<p class="text-sm text-fg" data-instances-count>2 copies, not started: it starts when there is work.</p>`) {
		t.Errorf("no copy count:\n%s", out)
	}
	sheet := regexp.MustCompile(`(?s)id="officer-instances-info.*`).FindString(out)
	top := strings.Replace(out, sheet, "", 1)
	for _, n := range names {
		if !strings.Contains(sheet, n) {
			t.Errorf("%s is not behind the ⓘ:\n%s", n, out)
		}
		if strings.Contains(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(top, ""), n) {
			t.Errorf("%s is in the top layer:\n%s", n, out)
		}
	}
	one := s.officerInstances(context.Background(), officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "x:y", RunsOn: officers.RuntimeHost, Instances: names[:1]})
	if !strings.Contains(one, `data-instances-count>1 copy, not started`) {
		t.Errorf("one copy is not counted as one:\n%s", one)
	}
}

// TestACustomScheduleIsAdvanced (UI audit B6): the schedule form's top layer
// is its presets; a custom schedule's five fields and the schedule's name
// fold under one closed Advanced. Red before: both were in the top layer.
func TestACustomScheduleIsAdvanced(t *testing.T) {
	form := scheduleAddFormHTML(officerScope{Owner: 1, Manage: true}, "ledger:main")
	adv := regexp.MustCompile(`(?s)<details class="[^"]*" id="schedule-advanced"><summary class="[^"]*min-h-\[44px\][^"]*">Advanced</summary>.*?</details>`).FindString(form)
	if adv == "" {
		t.Fatalf("no closed Advanced:\n%s", form)
	}
	for _, id := range []string{`id="schedule-cron"`, `id="schedule-name"`} {
		if !strings.Contains(adv, id) || strings.Contains(strings.Replace(form, adv, "", 1), id) {
			t.Errorf("%s is not (only) under Advanced", id)
		}
	}
	if !strings.Contains(strings.Replace(form, adv, "", 1), `id="schedule-preset"`) {
		t.Error("the presets left the top layer")
	}
}

// TestDeletingAPageIsQuietDanger (UI audit B18): the page screen's "Delete
// this page" is drawn in danger colours with no fill — not Share's quiet
// weight, and not a filled primary. Red before: it wore pageQuietButton.
func TestDeletingAPageIsQuietDanger(t *testing.T) {
	btn := regexp.MustCompile(`<button type="button" class="([^"]*)">Delete this page</button>`).FindStringSubmatch(pageDeleteAskHTML)
	if btn == nil {
		t.Fatalf("no Delete this page: %s", pageDeleteAskHTML)
	}
	have := " " + btn[1] + " "
	for _, c := range []string{"text-st-error-fg", "ring-st-error-fg/40", "min-h-[44px]"} {
		if !strings.Contains(have, " "+c+" ") {
			t.Errorf("Delete this page lacks %s: %q", c, btn[1])
		}
	}
	if btn[1] == pageQuietButton || strings.Contains(have, " bg-danger ") || strings.Contains(have, " bg-accent ") {
		t.Errorf("Delete this page is not quiet danger: %q", btn[1])
	}
}

// TestEmptyTeamsAreOneCard (UI audit B16): the teams a manager runs with no
// officers yet are ONE card naming each (its data-officers-team its id) with
// ONE New team officer — not a card and a button per team; none, no card.
func TestEmptyTeamsAreOneCard(t *testing.T) {
	if got := emptyTeamsHTML(nil); got != "" {
		t.Errorf("no empty team draws %q", got)
	}
	one := emptyTeamsHTML([]officerScope{{Owner: 41, Team: true, Name: "Docs", Manage: true}})
	if !strings.Contains(one, `<p class="text-sm text-fg2"><span class="font-semibold text-fg" data-officers-team="41">Docs</span> has no officers yet.</p>`) {
		t.Errorf("one team:\n%s", one)
	}
	three := emptyTeamsHTML([]officerScope{{Owner: 41, Team: true, Name: "Docs", Manage: true}, {Owner: 42, Team: true, Name: "Ops", Manage: true},
		{Owner: 43, Team: true, Name: "Sales <EU>", Manage: true}})
	if n := strings.Count(three, `id="officers-teams-empty"`); n != 1 {
		t.Errorf("%d cards for three empty teams", n)
	}
	if n := strings.Count(three, ">New team officer</a>"); n != 1 {
		t.Errorf("%d New team officer buttons for three empty teams", n)
	}
	for _, want := range []string{
		`data-officers-team="41">Docs</span>, <span class="font-semibold text-fg" data-officers-team="42">Ops</span> and <span class="font-semibold text-fg" data-officers-team="43">Sales &lt;EU&gt;</span> have no officers yet.`,
		`<a href="/officers/new?owner=41" class="` + adminQuiet + ` inline-flex items-center" id="officers-team-new">New team officer</a>`,
	} {
		if !strings.Contains(three, want) {
			t.Errorf("three teams lack %s:\n%s", want, three)
		}
	}
}
