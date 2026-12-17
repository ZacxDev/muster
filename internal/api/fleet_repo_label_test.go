package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/focus"
)

// TestFleetViewRowsCarryTheRepoLabel: fleet_view (fleet_list) rows carry the
// repository their session works in as `repository`, by the one repository
// rule (focus.RepoOf) — here an agent's own repository, kept whole. A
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
		agent.String():    "Example-Org/ledger-api",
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
