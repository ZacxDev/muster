package ui

import (
	"slices"
	"testing"
	"time"

	"golang.org/x/net/html"
)

// THE AGENTS TAB'S SECTIONS (nav_agents.go): the top rows (the chief, then
// every own session waiting on the operator), then the rest of the list, the
// team groups and Idle — and, 🔴 since the officers moved out of the list
// (nav_officers.go's header), NO Officers group among them and no officer
// instance in any of them.
//
// This file pinned the Officers GROUP's place between the top rows and the
// rest of the list (a decision that replaced "below the list"); that decision
// was replaced in turn by the Officers tab, now a section above the list
// (nav_officers_section_test.go), and the tests below now pin the
// replacement rather than being deleted with it.
//
// Asserted on structure — ids and data attributes, never words — so a reword
// of a heading cannot walk it, and on BOTH the sections' order and which row
// sits in which.

// navSection is which sidebar section an element opens, "" for none: the top
// rows (NavTopRowsID), the Officers group, the rest of the list (the <ul>
// labelled by the "Agents" head that is not the top rows), a team's group,
// Superseded, Idle.
func navSection(n *html.Node) string {
	if n.Type != html.ElementNode {
		return ""
	}
	id, _ := ccAttr(n, "id")
	switch id {
	case NavTopRowsID:
		return "top"
	case NavOfficersGroupID:
		return "officers"
	case NavSupersededID:
		return "superseded"
	case NavIdleID:
		return "idle"
	}
	if _, ok := ccAttr(n, "data-nav-team"); ok {
		return "team"
	}
	if v, _ := ccAttr(n, "aria-labelledby"); v == navAgentsLabelID && n.Data == "ul" {
		return "rest"
	}
	return ""
}

// navSections is the sidebar's sections in document order, and each session
// row's (data-nav-agent's id) section.
func navSections(root *html.Node) ([]string, map[string][]string) {
	var order []string
	rows := map[string][]string{}
	var walk func(n *html.Node, in string)
	walk = func(n *html.Node, in string) {
		if s := navSection(n); s != "" {
			order = append(order, s)
			in = s
		}
		if n.Type == html.ElementNode {
			if _, ok := ccAttr(n, "data-nav-agent"); ok {
				id, _ := ccAttr(n, "id")
				rows[in] = append(rows[in], id)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, in)
		}
	}
	walk(root, "")
	return order, rows
}

// TestTheAgentsTabHasNoOfficersGroupAndNoInstance: the chief and the own
// session that waits (an ordinary agent at a permission prompt) are drawn
// first, then the rest of the viewer's list, then the team's group, then Idle
// — and NOTHING of the officers: no Officers section, and the audit desk's
// WAITING instance (nav-agent-53), which the old placement put in the top
// rows, is in no section at all. Every activity time is distinct, and the
// ordinary waiting agent (2h ago) is older than both rest rows (1m, 5m), so a
// list that sorted the top rows by recency alone would not pass either.
func TestTheAgentsTabHasNoOfficersGroupAndNoInstance(t *testing.T) {
	list, offs := navOfficerFixture()
	ago := func(d time.Duration) time.Time { return navNow.Add(-d) }
	list = append(list,
		AgentCardView{ID: 45, Name: "own-blocked", DisplayName: "own-blocked", AwaitingApproval: true, LastActiveAt: ago(2 * time.Hour)},
		AgentCardView{ID: 62, Name: "team-helper", DisplayName: "team-helper", TeamOwner: navOffTeam, Team: navOffTName, LastActiveAt: ago(3 * time.Minute)},
	)
	root := ccParse(t, renderString(t, NavAgentsWithOfficers(list, nil, offs, "", navNow)))
	order, rows := navSections(root)
	if want := []string{"top", "rest", "team", "idle"}; !slices.Equal(order, want) {
		t.Fatalf("the Agents tab's sections are %v, want %v (the waiting rows, then the list; no Officers group)", order, want)
	}
	for sec, want := range map[string][]string{
		"top":  {"nav-agent-7", "nav-agent-45"},
		"rest": {"nav-agent-42", "nav-agent-44"},
		"team": {"nav-agent-62"},
		"idle": {"nav-agent-43"},
	} {
		if got := rows[sec]; !slices.Equal(got, want) {
			t.Errorf("the %s rows are %v, want %v", sec, got, want)
		}
	}
	// CONTROL: with no roster the same instance IS a session row — so its
	// absence above is the Officers section taking it, not the fixture missing it.
	_, plain := navSections(ccParse(t, renderString(t, NavAgentsWithOfficers(list, nil, nil, "", navNow))))
	if !slices.Contains(plain["top"], "nav-agent-53") {
		t.Errorf("CONTROL: with no officers the waiting instance is not a top row: %v", plain)
	}
}

// TestWithNoWaitingRowsTheListLeads: with no chief and nobody waiting there
// are no top rows, and the rest of the list is the first thing drawn — no
// Officers group above it (it led the list here before the tabs).
func TestWithNoWaitingRowsTheListLeads(t *testing.T) {
	ago := func(d time.Duration) time.Time { return navNow.Add(-d) }
	list := []AgentCardView{
		{ID: 81, Name: "plain-a", DisplayName: "plain-a", LastActiveAt: ago(4 * time.Minute)},
		{ID: 82, Name: "plain-b", DisplayName: "plain-b", LastActiveAt: ago(9 * time.Minute)},
	}
	offs := []NavOfficer{{Key: navOffDocs, ID: "scout:docs", Name: "Docs scout", Href: "/officers/scout:docs"}}
	root := ccParse(t, renderString(t, NavAgentsWithOfficers(list, nil, offs, "", navNow)))
	order, rows := navSections(root)
	if want := []string{"rest"}; !slices.Equal(order, want) {
		t.Fatalf("the Agents tab's sections are %v, want %v", order, want)
	}
	if want := []string{"nav-agent-81", "nav-agent-82"}; !slices.Equal(rows["rest"], want) {
		t.Errorf("the list's rows are %v, want %v", rows["rest"], want)
	}
}
