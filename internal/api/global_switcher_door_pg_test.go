package api

import (
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// TestTheRotatePageListsTheManagersOwnSessionsNotTheTeams: rotating a team
// agent's credentials swaps the request to the TEAM's acting principal
// (teamLifecycle); the result page it answers is still the MANAGER's page, so
// its navigation — the global switcher bar and the sidebar's first rows — is
// built as the manager: their own agent is listed. Built as the team, it was
// the team's list, without the manager's own agent.
//
// 🔴 REGRESSION TEST: red at c8d626ea9 (the bar was the team's).
func TestTheRotatePageListsTheManagersOwnSessionsNotTheTeams(t *testing.T) {
	tw := newTeamAgentWalk(t)
	w := tw.w
	worker := tw.teamWorker(t, "trotnav")
	own, err := agents.NewPG(w.pool).Create(asUser(w.a.uid), agents.Agent{Name: "arotown-" + w.suffix, Namespace: "ns-arotown-" + w.suffix,
		Status: agents.StatusStopped, Kind: agents.KindClaudeCode, CCAccount: isoEnvAccount, HooksToken: "a-own-" + w.suffix})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = w.pool.Exec(w.sys, `DELETE FROM agents WHERE id = $1`, own.ID) })

	got := docPost(w, "/agents/"+strconv.FormatInt(worker.ID, 10)+"/credentials/rotate", w.a.uid)
	page := got.Body.String()
	// Positive control: it is the rotation's own result page.
	if got.Code != 200 || !strings.Contains(page, `id="rotate-outcome"`) {
		t.Fatalf("the rotate result page: %d %.400s", got.Code, page)
	}
	at := strings.Index(page, `id="global-switcher"`)
	if at < 0 {
		t.Fatal("the rotate result page draws no global bar (the manager's own door should)")
	}
	if !strings.Contains(page[at:], `href="/agents/`+own.Name) {
		t.Errorf("the rotate result page's bar does not list the manager's own agent %s: it was built as someone else", own.Name)
	}
}
