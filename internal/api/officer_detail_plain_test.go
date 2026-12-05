package api

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestTheDeleteAsksForTheOfficersName (UI audit B5): an officer is deleted by
// typing its NAME — the one its page is headed by — with whitespace compared
// as the page draws it (runs collapsed, none around); a wrong name, its name
// in another case, a part of it, its id and nothing are refused. Red before:
// only the id confirmed; then the id still confirmed beside the name, and a
// name stored with a double space (drawn as one) refused what was shown.
func TestTheDeleteAsksForTheOfficersName(t *testing.T) {
	for _, c := range []struct {
		typed, typeName, id string
		want                bool
	}{
		{"Ledger Officer", "Ledger Officer", "ledger:main", true},
		{"  Ledger Officer ", "Ledger Officer", "ledger:main", true},
		{"Ledger  Officer", "Ledger Officer", "ledger:main", true},    // a typed double space
		{"Ledger Officer", "Ledger  Officer", "ledger:main", true},    // stored with one; drawn as one space
		{"Ledger\tOfficer", "Ledger \n Officer", "ledger:main", true}, // any whitespace run is one space
		{"ledger:main", "Ledger Officer", "ledger:main", false},       // its id is not its name
		{"Marketing — Acme", "", "marketing:acme", true},              // no name: the words its page shows
		{"marketing:acme", "", "marketing:acme", false},
		{"LedgerOfficer", "Ledger Officer", "ledger:main", false},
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
		// What is typed is a name, verbatim: no capitalising, correcting or
		// spell-check underline on a phone keyboard.
		`<input id="officer-delete-confirm" name="confirm" autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" class="`,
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
	form := scheduleAddFormHTML(officerScope{Owner: 1, Manage: true}, "ledger:main", scheduleFormState{})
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

// TestCustomOpensItsFields (UI audit B6, round 2): Custom…'s only input is the
// five fields under Advanced, so the form opens Advanced for it — its script
// on picking Custom…, and the server when it redraws a refused save, which
// keeps the posted preset, five fields and name rather than resetting to the
// first preset. Red before: a refused save drew a closed Advanced with the
// first preset selected and the fields empty, and nothing opened it on
// picking Custom….
func TestCustomOpensItsFields(t *testing.T) {
	sc := officerScope{Owner: 1, Manage: true}
	adv := regexp.MustCompile(`<details class="[^"]*" id="schedule-advanced"( open)?>`)
	selected := regexp.MustCompile(`<option value="([a-z]+)" selected>`)
	for _, c := range []struct {
		name          string
		st            scheduleFormState
		open          bool
		selected      []string
		cron, schName string
	}{
		{"fresh", scheduleFormState{}, false, nil, "", ""},
		{"refused custom", scheduleFormState{Refused: true, Preset: "custom", Cron: "61 * * * *", Name: "nightly"}, true, []string{"custom"}, "61 * * * *", "nightly"},
		{"refused weekly", scheduleFormState{Refused: true, Preset: "weekly", Name: "pass"}, true, []string{"weekly"}, "", "pass"},
		{"custom, not refused", scheduleFormState{Preset: "custom"}, true, []string{"custom"}, "", ""},
	} {
		form := scheduleAddFormHTML(sc, "ledger:main", c.st)
		m := adv.FindStringSubmatch(form)
		if m == nil {
			t.Fatalf("%s: no Advanced:\n%s", c.name, form)
		}
		if got := m[1] == " open"; got != c.open {
			t.Errorf("%s: Advanced open = %v, want %v", c.name, got, c.open)
		}
		var sel []string
		for _, s := range selected.FindAllStringSubmatch(form, -1) {
			sel = append(sel, s[1])
		}
		if strings.Join(sel, ",") != strings.Join(c.selected, ",") {
			t.Errorf("%s: selected presets %v, want %v", c.name, sel, c.selected)
		}
		if !strings.Contains(form, `id="schedule-cron" name="cron" class="`+adminInput+`" placeholder="30 8 * * 1-5" value="`+c.cron+`">`) ||
			!strings.Contains(form, `id="schedule-name" name="name" class="`+adminInput+`" placeholder="pass" value="`+c.schName+`">`) {
			t.Errorf("%s: the fields do not keep %q / %q:\n%s", c.name, c.cron, c.schName, form)
		}
	}
	// The posted state comes from the Add a schedule post only.
	for _, c := range []struct {
		method, path string
		want         scheduleFormState
	}{
		{http.MethodPost, "/officers/ledger:main/schedules", scheduleFormState{Refused: true, Preset: "custom", Cron: "1 2 * * *", Name: "nightly"}},
		{http.MethodGet, "/officers/ledger:main/schedules", scheduleFormState{}},
		{http.MethodPost, "/officers/ledger:main/schedules/pass/delete", scheduleFormState{}},
		{http.MethodPost, "/officers/ledger:main/delete", scheduleFormState{}},
	} {
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(url.Values{"schedule_preset": {"custom"}, "cron": {" 1 2 * * * "}, "name": {" nightly "}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if got := postedScheduleForm(r); got != c.want {
			t.Errorf("%s %s: posted form %+v, want %+v", c.method, c.path, got, c.want)
		}
	}
	// SEAM: the script opens what the form draws — every element it looks up
	// by id is in the form, the select it reads is the form's preset field,
	// and the value it opens on is the Custom… option's.
	form := scheduleAddFormHTML(sc, "ledger:main", scheduleFormState{})
	if !strings.HasSuffix(form, scheduleFormScript) {
		t.Fatal("the form does not carry its script")
	}
	html := strings.TrimSuffix(form, scheduleFormScript)
	ids := regexp.MustCompile(`getElementById\('([^']+)'\)`).FindAllStringSubmatch(scheduleFormScript, -1)
	if len(ids) != 3 {
		t.Fatalf("the script looks up %d ids, want the form, its Advanced and its five fields", len(ids))
	}
	for _, id := range ids {
		if !strings.Contains(html, `id="`+id[1]+`"`) {
			t.Errorf("the script looks up #%s, which the form does not draw", id[1])
		}
	}
	field := regexp.MustCompile(`f\.elements\['([^']+)'\]`).FindStringSubmatch(scheduleFormScript)
	if field == nil || !strings.Contains(html, `<select id="schedule-preset" name="`+field[1]+`"`) {
		t.Errorf("the script reads field %v, not the preset select", field)
	}
	opens := regexp.MustCompile(`if \(sel\.value !== '([^']+)'\) return;\s*adv\.open = true;`).FindStringSubmatch(scheduleFormScript)
	if opens == nil || !strings.Contains(html, `<option value="`+opens[1]+`">Custom…</option>`) {
		t.Errorf("the script does not open Advanced on the Custom… option's value: %v", opens)
	}
}

// TestAnUnnamedScheduleTakesAFreeName (UI audit B6, round 2): a schedule
// added with no name takes "pass", else the first free "pass-N" — never the
// name of one that exists, which PutSchedule would replace and switch back
// on. Red before: it was always "pass".
func TestAnUnnamedScheduleTakesAFreeName(t *testing.T) {
	named := func(names ...string) []builtin.Schedule {
		var out []builtin.Schedule
		for _, n := range names {
			out = append(out, builtin.Schedule{Name: n})
		}
		return out
	}
	for _, c := range []struct {
		have []string
		want string
	}{
		{nil, "pass"},
		{[]string{"nightly"}, "pass"},
		{[]string{"pass"}, "pass-2"},
		{[]string{"pass", "pass-2"}, "pass-3"},
		{[]string{"pass-2", "pass"}, "pass-3"},
		{[]string{"pass", "pass-3"}, "pass-2"},
		{[]string{"pass-2"}, "pass"},
	} {
		if got := defaultScheduleName(named(c.have...)); got != c.want {
			t.Errorf("with %v the new schedule is named %q, want %q", c.have, got, c.want)
		}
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
