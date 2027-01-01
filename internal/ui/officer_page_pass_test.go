package ui

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// THE OFFICER PAGE PASS, the ui half: the officer page's layout is the agent
// page's column with the layout's breadcrumbs; the sidebar's officer row
// says paused, trial run, stuck and "needs you" (never "Idle" while
// something waits on the viewer); and future and past times in words.

// mainClass is the class of the document's <main data-nav-document>.
func mainClass(t *testing.T, doc string) string {
	t.Helper()
	m := regexp.MustCompile(`<main data-nav-document="" class="([^"]*)"`).FindStringSubmatch(doc)
	if m == nil {
		t.Fatalf("no nav document <main>:\n%.600s", doc)
	}
	return m[1]
}

// TestAnAgentColumnPageIsTheAgentPagesColumn: a nav page drawn with
// AgentColumn has EXACTLY the agent page's box (chatColumnWidth, the function
// AgentDetailPage's column is built from) — no max-w-xl base step, so on a
// window under lg it is as wide as the window, as the agent page is — where
// the default column keeps max-w-xl. Red at origin/main: the field did not
// exist, and the officer page drew the default column.
func TestAnAgentColumnPageIsTheAgentPagesColumn(t *testing.T) {
	agent := mainClass(t, renderNode(t, NavDocument(NavDocumentView{Title: "x", Main: "<p>x</p>", AgentColumn: true})))
	def := mainClass(t, renderNode(t, NavDocument(NavDocumentView{Title: "x", Main: "<p>x</p>"})))
	if agent != NavDocumentAgentClass {
		t.Fatalf("an agent-column page's column is %q, want NavDocumentAgentClass %q", agent, NavDocumentAgentClass)
	}
	if !strings.HasPrefix(agent, chatColumnWidth()+" ") {
		t.Errorf("the agent column %q is not built on the agent page's chatColumnWidth() %q", agent, chatColumnWidth())
	}
	for _, step := range []string{"lg:max-w-5xl", "xl:max-w-6xl", "2xl:max-w-[110rem]", "min-[2560px]:max-w-[150rem]"} {
		if !strings.Contains(" "+agent+" ", " "+step+" ") {
			t.Errorf("the agent column lacks the ladder's %s: %q", step, agent)
		}
	}
	if strings.Contains(" "+agent+" ", " max-w-xl ") {
		t.Errorf("the agent column keeps the 576px base step: %q", agent)
	}
	if !strings.Contains(" "+def+" ", " max-w-xl ") {
		t.Errorf("control: the default column lost its base step, so this test cannot see one: %q", def)
	}
}

// TestTheLayoutDrawsThePagesBreadcrumbs: Crumbs are drawn by the LAYOUT, as
// the first thing in the column, before the page's own content: each step a
// link but the last, the page itself, plain and aria-current.
func TestTheLayoutDrawsThePagesBreadcrumbs(t *testing.T) {
	doc := renderNode(t, NavDocument(NavDocumentView{Title: "x", Main: `<p id="page-body">body</p>`, AgentColumn: true,
		Crumbs: []Breadcrumb{{Label: "Officers", Href: "/officers"}, {Label: "Example officer"}}}))
	nav := strings.Index(doc, `<nav aria-label="Breadcrumb" data-breadcrumbs="">`)
	body := strings.Index(doc, `id="page-body"`)
	main := strings.Index(doc, `<main data-nav-document=""`)
	if nav < 0 || body < 0 || main < 0 || !(main < nav && nav < body) {
		t.Fatalf("the breadcrumbs are not in the column above the page's content (main %d, nav %d, body %d):\n%s", main, nav, body, doc[max(main, 0):])
	}
	for _, want := range []string{`<a href="/officers" class="` + BreadcrumbLinkClass + `" data-breadcrumb="">Officers</a>`,
		`<span aria-current="page" class="` + BreadcrumbCurrentClass + `">Example officer</span>`} {
		if !strings.Contains(doc, want) {
			t.Errorf("the breadcrumbs lack %s", want)
		}
	}
	if none := renderNode(t, NavDocument(NavDocumentView{Title: "x", Main: "<p>x</p>"})); strings.Contains(none, "data-breadcrumbs") {
		t.Error("a page with no crumbs draws a breadcrumb trail")
	}
}

// rowFacts renders officer o's sidebar row and answers its facts line and its
// "needs you" marker's words ("" for none).
func rowFacts(t *testing.T, o NavOfficer, waiting bool) (facts, marker, row string) {
	t.Helper()
	var ins []navOfficerInstance
	if waiting {
		ins = append(ins, navOfficerInstance{e: listEntry{agent: &AgentCardView{ID: 9, Name: "officer-example-1", Status: "running", Officer: o.Key, AwaitingApproval: true}}})
	}
	n, _ := navOfficerRow(o, ins)
	row = renderNode(t, n)
	if m := regexp.MustCompile(`data-nav-officer-facts="" class="[^"]*">([^<]*)<`).FindStringSubmatch(row); m != nil {
		facts = strings.ReplaceAll(m[1], "&#183;", "·")
	}
	if m := regexp.MustCompile(`title="Something from it needs you" class="[^"]*">([^<]*)<`).FindStringSubmatch(row); m != nil {
		marker = m[1]
	}
	return facts, marker, row
}

// TestTheSidebarRowSaysPausedTrialStuckAndNeedsYou pins each row's literal
// words. Red at origin/main: a paused officer read "asleep · 3 queued", a
// trial run nothing of it, a stuck one "running · 4 queued" (36 h stuck),
// and one with something waiting on the viewer "Idle".
func TestTheSidebarRowSaysPausedTrialStuckAndNeedsYou(t *testing.T) {
	q := func(n int) *int { return &n }
	for _, c := range []struct {
		name          string
		o             NavOfficer
		waiting       bool
		facts, marker string
	}{
		{"paused, work queued", NavOfficer{Key: "k1", ID: "example:one", Href: "/officers/example:one", Paused: true, Queued: q(3)}, false, "Paused · 3 queued", ""},
		{"paused, nothing queued: never Idle", NavOfficer{Key: "k2", ID: "example:two", Href: "/officers/example:two", Paused: true, Queued: q(0)}, false, "Paused", ""},
		{"trial run, idle", NavOfficer{Key: "k3", ID: "example:three", Href: "/officers/example:three", Trial: true, Queued: q(0)}, false, "Trial run · Idle", ""},
		{"stuck 36 h with 4 queued", NavOfficer{Key: "k4", ID: "example:four", Href: "/officers/example:four", Queued: q(4), StuckFor: 36*time.Hour + 20*time.Minute}, false, "stuck: nothing claimed for 36 h", ""},
		{"trial run and stuck", NavOfficer{Key: "k5", ID: "example:five", Href: "/officers/example:five", Trial: true, Queued: q(1), StuckFor: 2 * time.Hour}, false, "Trial run · stuck: nothing claimed for 2 h", ""},
		{"two need you, nothing queued: not Idle", NavOfficer{Key: "k6", ID: "example:six", Href: "/officers/example:six", Queued: q(0), NeedsYou: 2}, false, "asleep", "2 need you"},
		{"one needs you", NavOfficer{Key: "k7", ID: "example:seven", Href: "/officers/example:seven", Queued: q(0), NeedsYou: 1}, false, "asleep", "1 needs you"},
		{"an instance waits on the operator", NavOfficer{Key: "k8", ID: "example:eight", Href: "/officers/example:eight", Queued: q(0)}, true, "running", "needs you"},
		{"plain idle (the control)", NavOfficer{Key: "k9", ID: "example:nine", Href: "/officers/example:nine", Queued: q(0)}, false, "Idle", ""},
	} {
		facts, marker, row := rowFacts(t, c.o, c.waiting)
		if facts != c.facts || marker != c.marker {
			t.Errorf("%s: facts %q marker %q, want %q %q\n%s", c.name, facts, marker, c.facts, c.marker, row)
		}
		if strings.Contains(row, ">waiting<") {
			t.Errorf("%s: the row still says waiting, not needs you", c.name)
		}
	}
}

// TestRelativeUntilAndWhenWithAFixedClock pins the words of a time to come
// and one past at a fixed now, on both sides of each step.
func TestRelativeUntilAndWhenWithAFixedClock(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{-time.Minute, "now"},
		{30 * time.Second, "in under a minute"},
		{59 * time.Minute, "in 59 min"},
		{time.Hour, "in 1 h"},
		{3*time.Hour + 59*time.Minute, "in 3 h"},
		{24 * time.Hour, "in 1 day"},
		{6 * 24 * time.Hour, "in 6 days"},
		{8 * 24 * time.Hour, "on Mar 18"},
	} {
		if got := RelativeUntil(now.Add(c.d), now); got != c.want {
			t.Errorf("RelativeUntil(now+%v) = %q, want %q", c.d, got, c.want)
		}
	}
	if got := RelativeWhen(now.Add(-2*time.Hour-5*time.Minute), now); got != "2 h ago" {
		t.Errorf("RelativeWhen(now-2h5m) = %q, want 2 h ago", got)
	}
}

// TestTheRelativeScriptRedrawsATimeToCome: the app's relative-time script
// (loaded on every nav document) redraws a <time data-rel-until> with
// RelativeUntil's words, so a "Next run" is never a server-frozen string.
func TestTheRelativeScriptRedrawsATimeToCome(t *testing.T) {
	for _, want := range []string{`document.querySelectorAll('time[data-rel-until]')`, `if (d < 3600000) return 'in ' + Math.floor(d / 60000) + ' min';`, `if (d <= 0) return 'now';`} {
		if !strings.Contains(relativeWhenJS, want) {
			t.Errorf("the relative-time script lacks %q", want)
		}
	}
	at := time.Date(2026, 3, 10, 15, 10, 0, 0, time.UTC)
	if got, want := RelativeUntilHTML(at, at.Add(-3*time.Hour)), `<time datetime="2026-03-10T15:10:00Z" data-rel-until="1773155400000">in 3 h</time>`; got != want {
		t.Errorf("RelativeUntilHTML = %s, want %s", got, want)
	}
	doc := renderNode(t, NavDocument(NavDocumentView{Title: "x", Main: "<p>x</p>"}))
	if !strings.Contains(doc, "time[data-rel-until]") {
		t.Error("a nav document does not load the script that redraws it")
	}
}

// TestTheOfficersBadgeSumsTheRows (round 1's 🟡2): the Officers head's count
// is the sum of the rows' "needs you" markers — 3 + 1 (an instance waiting)
// + 0 — never the number of officers marked.
func TestTheOfficersBadgeSumsTheRows(t *testing.T) {
	waiting := []navOfficerInstance{{e: listEntry{agent: &AgentCardView{ID: 9, Name: "officer-example-1", Status: "running", Officer: "k2", AwaitingApproval: true}}}}
	_, n := navOfficersGroup([]NavOfficer{
		{Key: "k1", ID: "example:one", Href: "/officers/example:one", NeedsYou: 3},
		{Key: "k2", ID: "example:two", Href: "/officers/example:two"},
		{Key: "k3", ID: "example:three", Href: "/officers/example:three"},
	}, waiting)
	if n != 4 {
		t.Errorf("the badge counts %d, want 4 (3 + 1 + 0)", n)
	}
}
