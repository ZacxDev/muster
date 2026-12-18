package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestTheDockAndPaletteNameTheRepositoryFleetListDoes: THE SEAM between the
// chief's fleet_list and the human UI. For the same sessions, the switcher's
// items (the dock draws its rows from them) and the sidebar's rows (the
// palette draws from them and from the pills) name each session's
// repository exactly as fleet_list's `repository` does with the digest off
// (no pull requests read) — one literal per session, asserted on all three
// surfaces, so a surface that reads another field, or skips the GitHub
// origin, disagrees with the others.
//
// Fixture: the labelled window's GitHub origin and its checkout folder name
// different repositories (the origin must win); the unlabelled window has a
// folder only; the agent's repository is mixed-case (one spelling: lower).
func TestTheDockAndPaletteNameTheRepositoryFleetListDoes(t *testing.T) {
	s := fleetTasksServer(t)
	fm := s.ext.Mirror.(*fakeMirror)
	fm.repos = map[string]string{"@37": "hub-worktree-3", "@4": "tally-desk"}
	fm.githubRepos = map[string]string{"@37": "Nimbus-Works/Cargo-Hub"}
	s.ext.Agents = repoChipAgents{listAgents{list: []agents.Agent{{ID: 7, OwnerID: 1, Name: "ag-wren", Status: agents.StatusRunning,
		Repo: "Bramble-Co/Ledgerd", CreatedAt: fleetTasksNow.Add(-10 * time.Hour)}}}}
	ctx := s.attentionPrincipal(context.Background(), 1)

	type want struct{ full, short string }
	byFleetID := map[string]want{
		focus.MirrorSubject(whereLabelledSID).String():   {"nimbus-works/cargo-hub", "cargo-hub"},
		focus.MirrorSubject(whereUnlabelledSID).String(): {"tally-desk", "tally-desk"},
		focus.AgentSubject(7).String():                   {"bramble-co/ledgerd", "ledgerd"},
	}

	// fleet_list, the chief's surface.
	text := s.toolFleetList(ctx, `{"view":"full"}`)
	for id, w := range byFleetID {
		if !strings.Contains(text, `"id":"`+id+`"`) {
			t.Fatalf("instrument check FAILED: fleet_list has no row %s:\n%s", id, text)
		}
		if !strings.Contains(text, `"repository":"`+w.full+`"`) {
			t.Errorf("fleet_list: no row names %q:\n%s", w.full, text)
		}
	}

	// The switcher's items: what the dock draws.
	sw := s.switcher(ctx, ui.SwitcherCurrent{})
	if sw == nil {
		t.Fatal("instrument check FAILED: no switcher was built")
	}
	got := map[string]string{}
	for _, it := range sw.All {
		got[it.Code] = it.Repository
	}
	for code, w := range map[string]string{"mango:1": "nimbus-works/cargo-hub", "build:7": "tally-desk", "ag-wren": "bramble-co/ledgerd"} {
		if got[code] != w {
			t.Errorf("the switcher's %s: repository %q, want %q (all: %v)", code, got[code], w, got)
		}
	}

	// The sidebar's rows: what the palette draws.
	rec := httptest.NewRecorder()
	s.handleNavAgents(rec, httptest.NewRequest("GET", ui.NavAgentsPath, nil).WithContext(ctx))
	body := rec.Body.String()
	for _, w := range byFleetID {
		if a := `data-switcher-repo="` + w.short + `" data-switcher-repo-full="` + w.full + `"`; !strings.Contains(body, a) {
			t.Errorf("the sidebar lacks %s:\n%s", a, body)
		}
	}
}

// repoChipAgents is listAgents with the last-message read the sidebar's list
// makes (none recorded).
type repoChipAgents struct{ listAgents }

func (repoChipAgents) LastMessageByAgentIDs(context.Context, []int64) (map[int64]time.Time, error) {
	return nil, nil
}
