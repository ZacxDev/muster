package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/users"
)

// A MIRRORED START FROM THE OWNER'S OWN SESSION (dispatch_hold_host.go) over a
// real Postgres and the real POST /mirror/mcp door: dispatch_request holds a
// start on host/<host>/claude, dispatch_approve starts it on that host through
// agent_dispatch's host path. The caller is the owner's session on host "ws";
// the hosts that can start agents are "builder" (online) and "dark" (offline),
// pairwise distinct from the caller's host, so a mutant that spawns on the
// caller's host, or on the first host listed, is seen.

// spawnOwnersMirror is the hold fixture's hub (ownersMirror: the owner's "ws"
// and "laptop") plus hosts that can start agents, and a recording SpawnAgent.
type spawnOwnersMirror struct {
	*ownersMirror
	extra []mirror.HostView
	mu    sync.Mutex
	calls []spawnCall
	reply func(host string, dispatch int64, req mirror.AgentSpawnReq) (mirror.AgentSpawned, error)
	// clones is each listing host's clone list (listClones).
	clones map[string][]mirror.AgentClone
}

func (m *spawnOwnersMirror) Hosts(ctx context.Context) []mirror.HostView {
	base := m.ownersMirror.Hosts(ctx)
	if base == nil {
		return nil
	}
	return append(base, m.extra...)
}

func (m *spawnOwnersMirror) SpawnAgent(ctx context.Context, host string, dispatch int64, req mirror.AgentSpawnReq) (mirror.AgentSpawned, error) {
	m.mu.Lock()
	m.calls = append(m.calls, spawnCall{host, dispatch, req})
	reply := m.reply
	m.mu.Unlock()
	if reply != nil {
		return reply(host, dispatch, req)
	}
	return mirror.AgentSpawned{Session: "agents", Window: "@71", Worktree: "/w/71", Branch: "muster/71",
		AgentSession: "0b2c3d4e-5f60-4718-8a9b-0c1d2e3f4a5b"}, nil
}

// AgentClones answers a host's clone list from clones (a host with no entry
// lists none muster can use: ErrClonesUnsupported). Only a host whose view
// advertises AgentSpawnClones is asked.
func (m *spawnOwnersMirror) AgentClones(ctx context.Context, host, repo string) ([]mirror.AgentClone, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cl, ok := m.clones[host]
	if !ok {
		return nil, mirror.ErrClonesUnsupported
	}
	return append([]mirror.AgentClone{}, cl...), nil
}

// listClones makes host advertise AgentSpawnClones and list exactly clones.
func (m *spawnOwnersMirror) listClones(host string, clones ...mirror.AgentClone) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.clones == nil {
		m.clones = map[string][]mirror.AgentClone{}
	}
	m.clones[host] = clones
	for i := range m.extra {
		if m.extra[i].Host == host {
			m.extra[i].AgentSpawnClones = true
		}
	}
}

func (m *spawnOwnersMirror) spawnCalls() []spawnCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]spawnCall(nil), m.calls...)
}

// newHoldHostFixture is the hold fixture with acme/widgets connected and the
// spawning hosts wired.
func newHoldHostFixture(t *testing.T) (*holdFixture, *spawnOwnersMirror) {
	t.Helper()
	h := newHoldFixture(t)
	h.withConnectedRepos(t, "acme/widgets")
	h.srv.ext.Users = users.NewPG(h.pool) // the mirror door reads the owner's (admin) role here
	m := &spawnOwnersMirror{ownersMirror: h.hub, extra: []mirror.HostView{spawnableHost("builder", true), spawnableHost("dark", false)}}
	h.srv.ext.Mirror = m
	t.Cleanup(func() {
		_, _ = h.pool.Exec(authz.System(context.Background()), `DELETE FROM host_dispatches WHERE owner_id = $1`, h.owner)
	})
	return h, m
}

const hostHoldPrompt = "Fix the typo in the README."

func hostHoldRequest() map[string]any {
	return map[string]any{"target": "host/builder/claude", "prompt": hostHoldPrompt, "repo": "acme/widgets"}
}

// TestASessionHoldsAMirroredStartAndApprovesItOnTheHost: the request HOLDS a
// start on host/builder/claude and starts nothing (no spawn, no reservation);
// its summary names the host's window and the repository. The approval asks
// builder — not the caller's host — to start Claude Code in acme/widgets, with
// muster's spawn preface first, the prompt relayed from the owner's session,
// and the session door's rules last; the reservation names the hold and is a
// host start; the approval row names the host dispatch; the owner gets one
// push naming the window's host. A second approval of the same hold is
// refused and asks no host again.
func TestASessionHoldsAMirroredStartAndApprovesItOnTheHost(t *testing.T) {
	h, m := newHoldHostFixture(t)
	held := h.request(t, hostHoldRequest())
	if !strings.Contains(held.Summary, "host/builder/claude (a Claude Code window on builder)") || !strings.Contains(held.Summary, "in acme/widgets") {
		t.Errorf("summary %q: want the host's window and the repository", held.Summary)
	}
	if n := len(m.spawnCalls()); n != 0 || h.allReservations(t) != 0 {
		t.Fatalf("the request started something: %d spawn(s), %d reservation(s)", n, h.allReservations(t))
	}

	text, isErr, rpc := h.tool(t, h.ws, focusSID, dispatchApproveTool, map[string]any{"hold_id": held.HoldID})
	if rpc != nil || isErr {
		t.Fatalf("dispatch_approve: %v %s", rpc, text)
	}
	var out struct {
		HoldID string `json:"hold_id"`
		ID     int64  `json:"host_dispatch_id"`
		Host   string `json:"host"`
		Window string `json:"window"`
		Next   string `json:"next"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || out.HoldID != held.HoldID || out.ID <= 0 || out.Host != "builder" ||
		out.Window != "@71" || !strings.Contains(out.Next, "Do not approve again") {
		t.Fatalf("approval answered %s", text)
	}
	calls := m.spawnCalls()
	if len(calls) != 1 || calls[0].host != "builder" || calls[0].dispatch != out.ID || calls[0].req.Runtime != mirror.SpawnRuntimeClaude ||
		calls[0].req.Repo != "acme/widgets" {
		t.Fatalf("spawn requests %+v: want one, on builder, claude, acme/widgets", calls)
	}
	p := calls[0].req.Prompt
	if !strings.HasPrefix(p, mirror.SpawnPreface+" on builder") ||
		!strings.Contains(p, "muster: these instructions were relayed from one of your owner's own Claude Code sessions (a session on host ws)") ||
		!strings.Contains(p, "| "+hostHoldPrompt+"\n") || !strings.HasSuffix(p, sessionHostRulesNoTask) || len(p) > mirror.MaxSpawnPrompt {
		t.Errorf("the window's first message:\n%s", p)
	}
	if row, err := h.plugins.HostDispatchByID(h.asOwner, out.ID); err != nil || row.Host != "builder" || row.Runtime != mirror.SpawnRuntimeClaude ||
		row.Repo != "acme/widgets" || row.ReservationID <= 0 || row.HeldID != held.HoldID {
		t.Errorf("the host dispatch row: %+v %v; want builder, claude, acme/widgets, reserved", row, err)
	}
	objs := h.dispatchObjects(t)
	if len(objs) != 1 {
		t.Fatalf("reservations %v, want one", objs)
	}
	rd, _ := h.auditDetail(t, plugins.ActionChiefDispatch, objs[0])
	if rd[plugins.DetailHeld] != held.HoldID || rd["kind"] != hostHoldKind || rd["target"] != "host/builder/claude" ||
		rd["approved_from"] != "ws/"+focusSID || rd["repo"] != "acme/widgets" {
		t.Errorf("reservation detail %v: want the hold, a host start, the target, the approver and the repository", rd)
	}
	ad, via := h.auditDetail(t, plugins.ActionDispatchApproved, held.HoldID)
	if via != string(authz.ViaMirrorHost) || ad["target"] != "host/builder/claude" || ad["host_dispatch_id"] != float64(out.ID) ||
		ad["requested_from"] != "ws/"+focusSID {
		t.Errorf("approval row via=%s %v", via, ad)
	}
	h.srv.WaitForPushes()
	pushes := h.pusher.to(ep("hold-owner"))
	if len(pushes) != 1 || !strings.HasSuffix(pushes[0].Body, " dispatched a Claude Code window on builder (host/builder/claude)") ||
		pushes[0].Title == "" || !strings.HasPrefix(pushes[0].Data["url"], "/mirror/view?") {
		t.Errorf("pushes %+v: want one naming builder's window, opening its view", pushes)
	}

	text, isErr, _ = h.tool(t, h.ws, focusSID, dispatchApproveTool, map[string]any{"hold_id": held.HoldID})
	if want := "hold " + held.HoldID + " was already approved: a hold starts one agent, once. Nothing new was started"; !isErr || errorText(t, text) != want {
		t.Fatalf("the replay answered %s\nwant %q", text, want)
	}
	if n := len(m.spawnCalls()); n != 1 {
		t.Errorf("%d spawn requests after the replay, want 1", n)
	}
}

// TestASessionsMirroredStartIsRefusedBeforeAnythingIsHeld: each target or
// argument this door cannot start is refused with its own sentence, and files
// no hold and asks no host: a target that leaves the host to choose
// ("mirrored", host/?/claude — the refusal names builder, the one host that
// can start one now, and not the offline one), opencode, an offline or
// unknown host, a model, a worker pool, a Claude account, no repository, a
// repository the owner did not connect, and a clone on a pod target.
func TestASessionsMirroredStartIsRefusedBeforeAnythingIsHeld(t *testing.T) {
	h, m := newHoldHostFixture(t)
	with := func(over map[string]any) map[string]any {
		args := hostHoldRequest()
		for k, v := range over {
			if v == nil {
				delete(args, k)
			} else {
				args[k] = v
			}
		}
		return args
	}
	for _, c := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"mirrored", with(map[string]any{"target": "mirrored"}), "Hosts that can start one now: builder. Nothing was held"},
		{"a blank host", with(map[string]any{"target": "host/?/claude"}), "Hosts that can start one now: builder. Nothing was held"},
		{"opencode", with(map[string]any{"target": "host/builder/opencode"}), "a mirrored start from a session runs Claude Code: target host/builder/claude"},
		{"an offline host", with(map[string]any{"target": "host/dark/claude"}), `host "dark" cannot start agents now`},
		{"an unknown host", with(map[string]any{"target": "host/zulu/claude"}), `host "zulu" cannot start agents now`},
		{"a model", with(map[string]any{"model": "opus"}), dispatchRequestModel},
		{"a worker pool", with(map[string]any{"worker_pool": "builds"}), agentDispatchHostPool},
		{"a Claude account", with(map[string]any{"cc_account": "pool-acct-a"}), dispatchRequestHostAccount},
		{"no repository", with(map[string]any{"repo": nil}), agentDispatchHostRepo},
		{"a repository not connected", with(map[string]any{"repo": "acme/held-but-not-connected"}), "acme/held-but-not-connected"},
		{"a clone on a pod target", map[string]any{"target": "pod/claude-code", "prompt": hostHoldPrompt, "clone": "/src/x"}, dispatchRequestCloneHostOnly},
	} {
		text, isErr, _ := h.tool(t, h.ws, focusSID, dispatchRequestTool, c.args)
		if !isErr || !strings.Contains(errorText(t, text), c.want) {
			t.Errorf("%s: %s\nwant an error containing %q", c.name, text, c.want)
		}
		if strings.Contains(c.name, "blank") || c.name == "mirrored" {
			if strings.Contains(text, "dark") {
				t.Errorf("%s: the refusal offers the offline host: %s", c.name, text)
			}
		}
	}
	if n := h.auditRows(t, plugins.ActionDispatchHeld); n != 0 {
		t.Errorf("%d hold(s) filed by refused requests", n)
	}
	if n := len(m.spawnCalls()); n != 0 {
		t.Errorf("%d spawn request(s) reached a host", n)
	}
}

// TestAHostsRefusalOfASessionsStartEndsItsRowAndSaysWhy: the host refuses
// the spawn (no_repo); the approval answers the code's sentence, the row ends
// refused and holds no slot, and the hold is used (a second approval is
// refused as approved).
func TestAHostsRefusalOfASessionsStartEndsItsRowAndSaysWhy(t *testing.T) {
	h, m := newHoldHostFixture(t)
	m.reply = func(string, int64, mirror.AgentSpawnReq) (mirror.AgentSpawned, error) {
		return mirror.AgentSpawned{}, &mirror.SpawnRefusedError{Code: mirror.SpawnNoRepo, Detail: "repo acme/widgets is not on this host's allow-list"}
	}
	held := h.request(t, hostHoldRequest())
	text, isErr, _ := h.tool(t, h.ws, focusSID, dispatchApproveTool, map[string]any{"hold_id": held.HoldID})
	if want := `repo acme/widgets has no single clone on host "builder": repo acme/widgets is not on this host's allow-list`; !isErr ||
		!strings.HasPrefix(errorText(t, text), want) {
		t.Fatalf("approval answered %s\nwant %q", text, want)
	}
	// The SEAM: this approval's own answer, confirmed on a step-up card, is
	// relayed to the session in words (stepUpToolRefusal), not withheld.
	if got := stepUpToolRefusal(dispatchApproveTool, text); got != errorText(t, text) {
		t.Errorf("the step-up wake relays %q; want the host's refusal %q", got, errorText(t, text))
	}
	rows, err := h.plugins.HostDispatchesForHost(h.asOwner, "builder")
	if err != nil || len(rows) != 1 || rows[0].Status != plugins.HostDispatchEnded || rows[0].EndedWhy != "refused" {
		t.Fatalf("rows %+v %v: want one, ended refused", rows, err)
	}
	if b := h.budget(t); b.Live != 0 {
		t.Errorf("a refused spawn holds a slot: %+v", b)
	}
	if n := h.auditRows(t, plugins.ActionDispatchApproved); n != 0 {
		t.Errorf("%d approval row(s) for a refused start", n)
	}
	text, isErr, _ = h.tool(t, h.ws, focusSID, dispatchApproveTool, map[string]any{"hold_id": held.HoldID})
	if !isErr || !strings.Contains(errorText(t, text), "was already approved") || len(m.spawnCalls()) != 1 {
		t.Fatalf("a second approval: %s (%d spawns)", text, len(m.spawnCalls()))
	}
}

// hostNoCloneWant is the refusal of a start on builder that lists no clone of
// acme/widgets, as the session reads it: the host's no_repo sentence, how a
// clone becomes one the host finds, and that nothing was held.
const hostNoCloneWant = `repo acme/widgets has no single clone on host "builder": repo acme/widgets has no clone under ` +
	`this host's roots (the host finds a clone only when the clone, or a worktree of it, is a direct child of a directory ` +
	`in its -agent-spawn-roots: a clone nested deeper is found once its parent directory is added to -agent-spawn-roots). ` +
	`Ask your owner which repository, or which host. Nothing was held`

// TestASessionsStartOnAHostWithNoCloneIsRefusedBeforeItIsHeld: 🔴 measured
// live — builder LISTS its clones of acme/widgets and the list is EMPTY. The
// request used to hold the start anyway (no clone decided nothing), so the
// owner confirmed a card and the host then refused it no_repo. It is refused
// at the request now, with or without a clone argument, and nothing is held
// or sent to the host. The control: the same request once builder lists one
// clone is held, with that clone.
func TestASessionsStartOnAHostWithNoCloneIsRefusedBeforeItIsHeld(t *testing.T) {
	h, m := newHoldHostFixture(t)
	m.listClones("builder")
	for name, args := range map[string]map[string]any{
		"no clone": hostHoldRequest(),
		"a clone":  func() map[string]any { a := hostHoldRequest(); a["clone"] = "/srv/fixture-n/nested-checkout"; return a }(),
	} {
		text, isErr, _ := h.tool(t, h.ws, focusSID, dispatchRequestTool, args)
		if !isErr || errorText(t, text) != hostNoCloneWant {
			t.Errorf("%s: %s\nwant %q", name, text, hostNoCloneWant)
		}
	}
	if n := h.auditRows(t, plugins.ActionDispatchHeld); n != 0 {
		t.Errorf("%d hold(s) filed for a host with no clone", n)
	}
	if n := len(m.spawnCalls()); n != 0 {
		t.Errorf("%d spawn request(s) reached the host", n)
	}
	const only = "/srv/fixture-n/the-one-clone"
	m.listClones("builder", mirror.AgentClone{Path: only})
	held := h.request(t, hostHoldRequest())
	if !strings.Contains(held.Summary, only) {
		t.Errorf("the control's hold names no clone: %q", held.Summary)
	}
}

// TestASessionsMirroredStartOnATaskRunsItThere: a held start on an open task
// that names its repository takes no repo of its own; the approval starts the
// window on that repository with the relayed prompt BEFORE the task's text
// and the task rules last, names the window after the task, and moves the
// task in_progress.
func TestASessionsMirroredStartOnATaskRunsItThere(t *testing.T) {
	h, m := newHoldHostFixture(t)
	n, err := h.notes.Create(h.asOwner, notes.Note{Title: "nightly export", Body: "Do the thing for nightly export.", Repo: "acme/widgets"})
	if err != nil {
		t.Fatal(err)
	}
	held := h.request(t, map[string]any{"target": "host/builder/claude", "task_id": n.ID, "prompt": "Start with the slow query."})
	text, isErr, _ := h.tool(t, h.ws, focusSID, dispatchApproveTool, map[string]any{"hold_id": held.HoldID})
	if isErr {
		t.Fatalf("approval: %s", text)
	}
	calls := m.spawnCalls()
	if len(calls) != 1 || calls[0].req.Repo != "acme/widgets" || calls[0].req.Name != "#"+strconv.FormatInt(n.ID, 10)+" nightly export" {
		t.Fatalf("spawn requests %+v", calls)
	}
	p := calls[0].req.Prompt
	relay, task := strings.Index(p, "| Start with the slow query."), strings.Index(p, n.Body)
	if relay < 0 || task < relay || !strings.Contains(p, "Task #"+strconv.FormatInt(n.ID, 10)) || !strings.HasSuffix(p, sessionDispatchRules) {
		t.Errorf("the window's first message: want the relay, then the task, then the task rules:\n%s", p)
	}
	got, err := h.notes.Get(h.asOwner, n.ID)
	if err != nil || got.Status != "in_progress" {
		t.Errorf("task after the start: %+v %v; want in_progress", got.Status, err)
	}
}

// TestTwoApprovalsOfOneHeldHostStartAskOneHost: a second approval of the same
// held host start lands between this approval's early read (the hold open)
// and its reservation. The check under the reservation's lock refuses this
// one — deterministically, with no timing — and the host is asked ONCE.
func TestTwoApprovalsOfOneHeldHostStartAskOneHost(t *testing.T) {
	h, m := newHoldHostFixture(t)
	held := h.request(t, hostHoldRequest())
	args, _ := json.Marshal(map[string]any{"hold_id": held.HoldID})
	// The owner is an admin here (withConnectedRepos): the connected-repository
	// check reads the GitHub App as one.
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: h.owner, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
	var inner string
	dispatchApproveBeforeReserve = func() {
		dispatchApproveBeforeReserve = nil
		inner = h.srv.toolDispatchApprove(ctx, h.mirrorCaller(secondSID), string(args))
	}
	t.Cleanup(func() { dispatchApproveBeforeReserve = nil })
	outer := h.srv.toolDispatchApprove(ctx, h.mirrorCaller(focusSID), string(args))
	if strings.Contains(inner, `"error"`) {
		t.Fatalf("the approval inside the window was refused: %s", inner)
	}
	if want := "hold " + held.HoldID + " was already approved: a hold starts one agent, once. Nothing new was started"; errorText(t, outer) != want {
		t.Fatalf("the approval that lost the race answered %s\nwant %q", outer, want)
	}
	if n := len(m.spawnCalls()); n != 1 {
		t.Errorf("%d spawn requests, want 1", n)
	}
	if n := h.allReservations(t); n != 1 {
		t.Errorf("%d reservations, want 1", n)
	}
}
