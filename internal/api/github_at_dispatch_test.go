package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/githubapp"
)

// dispatchGrantStore is the connector store the dispatch door's request needs:
// grants filed through RequestGrant (the one store call every request door
// makes), each recorded; no standing grants; the audit discarded.
type dispatchGrantStore struct {
	connectors.Store
	mu       sync.Mutex
	grants   []connectors.Grant
	requests []string // "<agent id> <connector> <reason>", one per RequestGrant that created a row
}

func (d *dispatchGrantStore) latest(agentID int64, connector string) (connectors.Grant, bool) {
	for i := len(d.grants) - 1; i >= 0; i-- {
		if g := d.grants[i]; g.AgentID == agentID && g.Connector == connector {
			return g, true
		}
	}
	return connectors.Grant{}, false
}

func (d *dispatchGrantStore) LatestGrant(_ context.Context, agentID int64, connector string) (connectors.Grant, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if g, ok := d.latest(agentID, connector); ok {
		return g, nil
	}
	return connectors.Grant{}, connectors.ErrNotFound
}

func (d *dispatchGrantStore) RequestGrant(_ context.Context, agentID int64, connector, reason string) (connectors.Grant, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if g, ok := d.latest(agentID, connector); ok && (g.Status == connectors.StatusPending || g.Usable()) {
		return g, false, nil
	}
	g := connectors.Grant{ID: int64(len(d.grants) + 1), AgentID: agentID, Connector: connector, Reason: reason, Status: connectors.StatusPending}
	d.grants = append(d.grants, g)
	d.requests = append(d.requests, strings.Join([]string{strconv.FormatInt(agentID, 10), connector, reason}, " "))
	return g, true, nil
}

// approve records an approved grant for the agent's repository (repo), as
// an approval of its request does.
func (d *dispatchGrantStore) approve(agentID int64, connector, repo string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.grants = append(d.grants, connectors.Grant{ID: int64(len(d.grants) + 1), AgentID: agentID, Connector: connector,
		Status: connectors.StatusApproved, Source: connectors.SourceStored, Repo: repo})
}

func (d *dispatchGrantStore) filed() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.requests...)
}

func (d *dispatchGrantStore) GetConnector(_ context.Context, name string) (connectors.Connector, error) {
	return connectors.Connector{Name: name, Hosts: []string{"github.com", "api.github.com"}}, nil
}

func (d *dispatchGrantStore) MatchStandingGrant(context.Context, int64, string, string, string) (connectors.StandingGrant, error) {
	return connectors.StandingGrant{}, connectors.ErrNotFound
}

func (d *dispatchGrantStore) Audit(context.Context, connectors.AuditEntry) error { return nil }

// gettableStore is preflightStore that can read back a row it created (the
// standing-grant check reads the requesting agent).
type gettableStore struct{ *preflightStore }

func (g gettableStore) Get(_ context.Context, id int64) (agents.Agent, error) {
	for _, a := range g.rows() {
		if a.ID == id {
			return a, nil
		}
	}
	return agents.Agent{}, pgx.ErrNoRows
}

// dispatchGrantServer is POST /api/agents with a claude-code account pool,
// the GitHub App (example-org/widget installed; access as given) and
// dispatchGrantStore as the connector store.
func dispatchGrantServer(t *testing.T, access githubapp.Access) (*Server, http.Handler, *preflightStore, *dispatchGrantStore) {
	t.Helper()
	s, h, store := kindsServer(t, stubKinds{pick: "work"})
	conns := &dispatchGrantStore{}
	s.ext.GitHubApp = &listingApp{repos: []string{"example-org/widget"}, access: access}
	s.ext.Connectors = conns
	s.ext.Agents = gettableStore{store}
	return s, h, store, conns
}

// TestADispatchWithARepositoryFilesItsGitHubRequestOnce: a claude-code agent
// dispatched with a repository has exactly ONE `github` request filed at its
// create (with the reason naming the repository), so its owner approves the
// push up front — whether it is started or saved. Without a repository there
// is none, and a worker-pool member (refused a GitHub grant at every approval
// door) gets none.
//
// RED at main: no create door filed a request; it was filed only when ccd's
// clone failed, so a public repository's agent never asked and could not push.
func TestADispatchWithARepositoryFilesItsGitHubRequestOnce(t *testing.T) {
	for _, start := range []bool{true, false} {
		s, h, store, conns := dispatchGrantServer(t, githubapp.AccessWrite)
		rec := apiCreateAgent(t, s, h, map[string]any{"prompt": "fix the bug", "start": start, "kind": "claude-code", "repo": "example-org/widget"})
		if rec.Code != http.StatusCreated {
			t.Fatalf("start=%v: %d %s", start, rec.Code, rec.Body)
		}
		rows := store.rows()
		want := []string{strconv.FormatInt(rows[0].ID, 10) + " github " + githubAtDispatchReason("example-org/widget")}
		if got := conns.filed(); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("start=%v: requests filed %q, want exactly %q", start, got, want)
		}
	}

	s, h, store, conns := dispatchGrantServer(t, githubapp.AccessWrite)
	if rec := postDispatch(t, s, h, url.Values{"kind": {"claude-code"}, "note_text": {"no repo"}}); !dispatched(rec, store) {
		t.Fatalf("no repository: %d %s", rec.Code, rec.Body)
	}
	if rec := postDispatch(t, s, h, url.Values{"kind": {"claude-code"}, "note_text": {"pool"}, "repo": {"example-org/widget"},
		"worker_pool": {"reviewers"}}); !dispatched(rec, store) {
		t.Fatalf("pool worker: %d %s", rec.Code, rec.Body)
	}
	if got := conns.filed(); len(got) != 0 {
		t.Fatalf("an agent without a repository, or a pool worker, had a request filed: %q", got)
	}
}

// TestNoGitHubRequestAtDispatchWhenReadOnlyOrAlreadyAsked: under
// MUSTER_GITHUB_APP_ACCESS=read the agent reports its branch instead of
// pushing, so nothing is asked; and a request the door files for an agent
// whose grant already exists finds it instead of filing a second.
func TestNoGitHubRequestAtDispatchWhenReadOnlyOrAlreadyAsked(t *testing.T) {
	s, h, _, conns := dispatchGrantServer(t, githubapp.AccessRead)
	rec := apiCreateAgent(t, s, h, map[string]any{"prompt": "fix", "start": true, "kind": "claude-code", "repo": "example-org/widget"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("read-only: %d %s", rec.Code, rec.Body)
	}
	if got := conns.filed(); len(got) != 0 {
		t.Fatalf("read-only access: a request was filed at dispatch: %q", got)
	}

	// Already granted (an approval that landed first): the same door files
	// nothing new for that agent.
	s, _, _, conns = dispatchGrantServer(t, githubapp.AccessWrite)
	a := agents.Agent{ID: 4242, Name: "quiet-otter", Kind: agents.KindClaudeCode, Repo: "example-org/widget"}
	conns.approve(a.ID, "github", a.Repo)
	s.requestGitHubAtDispatch(context.Background(), a)
	if got := conns.filed(); len(got) != 0 {
		t.Fatalf("an agent already granted github had another request filed: %q", got)
	}
	// Control: the same agent with no grant gets one.
	b := a
	b.ID = 4243
	s.requestGitHubAtDispatch(context.Background(), b)
	if got := conns.filed(); len(got) != 1 {
		t.Fatalf("control: an agent with no grant got %d requests, want 1: %q", len(got), got)
	}
}

// TestGitHubAtDispatchLeavesOfficersAndTheChiefAlone: the decision refuses
// the chief (by its reserved name) and every kind but claude-code, and needs
// a connector store.
func TestGitHubAtDispatchLeavesOfficersAndTheChiefAlone(t *testing.T) {
	s, _, _, _ := dispatchGrantServer(t, githubapp.AccessWrite)
	base := agents.Agent{ID: 1, Name: "quiet-otter", Kind: agents.KindClaudeCode, Repo: "example-org/widget"}
	if !s.publishesToGitHub(base) {
		t.Fatal("control: a claude-code agent with a repository is not asked for")
	}
	chief := base
	chief.Name = agents.ChiefName
	labelled := base
	labelled.DisplayName = " Chief " // the chief by its label (labelledChief), not its slug
	gw := base
	gw.Kind = agents.KindGateway
	for name, a := range map[string]agents.Agent{"chief": chief, "a labelled chief": labelled, "gateway": gw} {
		if s.publishesToGitHub(a) {
			t.Errorf("%s: asked for github at dispatch", name)
		}
	}
	s.ext.Connectors = nil
	if s.publishesToGitHub(base) {
		t.Error("no connector store: asked for github at dispatch")
	}

	// An officer instance (its own connector rules: officers.MayRequestConnector),
	// even one whose row named a repository.
	r := newOfficerRig(t)
	r.s.ext.Connectors = &dispatchGrantStore{}
	inst := r.addInstance(r.a, 1, 803)
	inst.Repo = "example-org/widget"
	if r.s.publishesToGitHub(inst) {
		t.Error("an officer instance: asked for github at dispatch")
	}
	plain := inst
	plain.Name = "quiet-otter"
	if !r.s.publishesToGitHub(plain) {
		t.Error("control: the same row under a task agent's name is not asked for")
	}
}

// TestATaskAgentIsToldHowToPushAndOpenADraft: a task agent with a repository
// is told, whole, to push, open a DRAFT pull request with the pod's gh, and —
// when either is refused — to check connector_status and ask its owner to
// approve the github request. An agent with no repository, the chief, and any
// agent under MUSTER_GITHUB_APP_ACCESS=read are not.
func TestATaskAgentIsToldHowToPushAndOpenADraft(t *testing.T) {
	const want = "To publish your work: commit on a branch, `git push origin <branch>`, then open a DRAFT pull request " +
		"with `gh pr create --draft --title <title> --body-file <file>` (the `gh` here is muster's: reads, and this one write " +
		"on your own repository). Both need your `github` grant, which muster requested when you were dispatched. If " +
		"`git push` or `gh pr create` is refused, call connector_status{name: \"github\"}: while it is pending, ask your " +
		"owner to approve your github request in muster, wait with connector_status{name: \"github\", wait_seconds: 50}, " +
		"then retry; if it shows no request and no grant at all, file one with connector_request{name: \"github\", " +
		"reason: \"push <branch> and open a draft pull request\"} and wait the same way — do not report the refusal as a " +
		"blocker before that."
	s, chief, worker := chiefAndWorkerServer(t)
	ctx := context.Background()
	worker.Kind = agents.KindClaudeCode // the MCP server is served to claude-code agents only
	withRepo := worker
	withRepo.Repo = "example-org/widget"
	if in := s.mcpInstructionsFor(ctx, withRepo); !strings.Contains(in, want) {
		t.Fatalf("a task agent with a repository is not told how to push:\n%s", in)
	}
	// A worker-pool member with a repository is filed no request at dispatch
	// (publishesToGitHub), so it is not told to push or that one was filed.
	pooled := withRepo
	pooled.WorkerPool = "reviewers"
	for name, a := range map[string]agents.Agent{"no repository": worker, "the chief": chief, "a pool worker": pooled} {
		if in := s.mcpInstructionsFor(ctx, a); strings.Contains(in, "gh pr create") {
			t.Errorf("%s is told to open a pull request:\n%s", name, in)
		}
	}
	s.ext.GitHubApp = &listingApp{access: githubapp.AccessRead}
	if in := s.mcpInstructionsFor(ctx, withRepo); strings.Contains(in, "gh pr create") {
		t.Errorf("read-only access: the agent is told to open a pull request:\n%s", in)
	}

	// An officer instance, even with a repository on its row.
	r := newOfficerRig(t)
	r.s.ext.Connectors = &dispatchGrantStore{} // the push note needs the store: without it the officer case would pass vacuously
	inst := r.addInstance(r.a, 1, 804)
	inst.Repo = "example-org/widget"
	if in := r.s.mcpInstructionsFor(ctx, inst); strings.Contains(in, "gh pr create") {
		t.Errorf("an officer instance is told to open a pull request:\n%s", in)
	}
}

// TestATaskAgentWithARepositoryGetsBothNotes: a claude-code task agent with a
// repository and public egress is told BOTH where its tools come from (the
// toolchain note, with the push-to-CI clause) AND how to push and open a
// draft (the push note): the two are appended independently, never as two
// cases of one switch, which would give it only the first that matched.
func TestATaskAgentWithARepositoryGetsBothNotes(t *testing.T) {
	s, _, worker := chiefAndWorkerServer(t)
	worker.Kind, worker.Repo = agents.KindClaudeCode, "example-org/widget"
	in := s.mcpInstructionsFor(context.Background(), worker)
	for name, note := range map[string]string{"toolchain": mcpToolchainNote, "CI": mcpCINote, "push": mcpPushNote} {
		if !strings.Contains(in, note) {
			t.Errorf("a task agent with a repository lacks the %s note:\n%s", name, in)
		}
	}
}
