package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/stepup"
)

// ---------------------------------------------------------------------------
// THE CHIEF ON A HOST (chief_host.go; docs/design/three-components.md, PR 5a).
//
// Owner 1's machines are host-bravo (the one chosen) and host-charlie (also
// able to start the chief, so a mutant that serves "any host of the owner's"
// or "the first spawnable host" is seen). The chief's recorded window and
// session come from the fake hub's spawn reply ("@"+(spawn id+7), and
// hostOffSess); every other window, session and owner below is distinct from
// them and from every constant the code names.
// ---------------------------------------------------------------------------

const (
	chiefHostOwner   = int64(1)
	chiefHostOther   = int64(2)
	chiefHostSess2   = "8e9fa0b1-c2d3-44e5-86f7-08192a3b4c5d"
	chiefHostWinElse = "@63"
	chiefAskArgs     = `{"question":"Which first?","options":[{"label":"the release"}]}`
)

// chiefHostAgents is the officers' agent fake plus the chat reads ask_owner
// makes of the chief's (empty) primary chat.
type chiefHostAgents struct{ *officerAgents }

func (chiefHostAgents) LatestOrCreateSession(_ context.Context, id int64, _ string) (agents.ChatSession, error) {
	return agents.ChatSession{ID: 4100 + id, AgentID: id}, nil
}

func (chiefHostAgents) ListRecentChatMessages(context.Context, int64, int) ([]agents.ChatMessage, error) {
	return nil, nil
}

// MoveHostRow is agents.PGStore.MoveHostRow's rule over the fake's rows.
func (s chiefHostAgents) MoveHostRow(_ context.Context, id int64, from, to string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rows {
		if s.rows[i].ID == id && s.rows[i].RunsOnHost == from && from != "" && to != "" {
			s.rows[i].RunsOnHost = to
			return true, nil
		}
	}
	return false, nil
}

type hostChiefRig struct {
	s     *Server
	m     *hostOfficerMirror
	rows  *officerAgents
	prefs *memChiefPrefs
	host  *chiefpref.MemHost
	logs  *lockedBuffer
}

// chiefReadyHost marks a fake host able to start the chief: a current
// muster-mirror (scratch spawns) where claude is found.
func chiefReadyHost(v *mirror.HostView) {
	v.SpawnReady = &mirror.SpawnReadiness{Claude: mirror.ClaudeFound, Scratch: true, Chief: true}
}

// newHostChiefRig is the server with MUSTER_CHIEF_RUNTIME=host's wiring
// (Extensions.ChiefHost) and no provisioner: the Compose stack's shape.
func newHostChiefRig(t *testing.T) *hostChiefRig {
	t.Helper()
	r := &hostChiefRig{m: newHostOfficerMirror(), rows: &officerAgents{}, prefs: &memChiefPrefs{}, host: chiefpref.NewMemHost(), logs: &lockedBuffer{}}
	r.m.setHost(hostOffHost, chiefReadyHost)
	r.m.setHost(hostOffOther, chiefReadyHost)
	r.s = New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(r.logs, "", 0))
	r.s.UseExtensions(Extensions{Mirror: r.m, SessionLiveness: stubLiveness{}, Agents: chiefHostAgents{r.rows}, ChiefPrefs: r.prefs, ChiefHost: r.host})
	return r
}

// as is a context acting as owner through the mirror door.
func chiefHostAs(owner int64) context.Context {
	role := authz.RoleMember
	if owner == authz.OperatorUserID {
		role = authz.RoleAdmin
	}
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: owner, Role: role, Via: authz.ViaMirrorHost})
}

// choose posts the Runs on form as owner and returns where it sent them back.
func (r *hostChiefRig) choose(t *testing.T, owner int64, host string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, accountChiefHostPath, strings.NewReader(url.Values{"host": {host}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	p := authz.Principal{UserID: owner, Role: authz.RoleAdmin, Via: authz.ViaSession}
	req = req.WithContext(authz.WithPrincipal(req.Context(), p))
	rec := httptest.NewRecorder()
	r.s.handleAccountChiefHost(rec, req)
	if rec.Code != http.StatusSeeOther {
		return "status " + strconv.Itoa(rec.Code) + ": " + strings.TrimSpace(rec.Body.String())
	}
	return rec.Header().Get("Location")
}

// started designates hostOffHost and waits until the spawn's reply is
// recorded, returning the record.
func (r *hostChiefRig) started(t *testing.T) chiefpref.HostChief {
	t.Helper()
	if back := r.choose(t, chiefHostOwner, hostOffHost); !strings.Contains(back, "chief=hostsaved") {
		t.Fatalf("choosing %s: %s", hostOffHost, back)
	}
	select {
	case <-r.m.spawned:
	case <-time.After(5 * time.Second):
		t.Fatal("no spawn reached the host")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec, _ := r.host.HostChief(authz.System(context.Background()), chiefHostOwner)
		if rec.Window != "" || rec.Refusal != "" {
			return rec
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the spawn's reply was never recorded")
	return chiefpref.HostChief{}
}

// chiefHostCallCtx is ctx as the agent door runs chief a's call.
func chiefHostCallCtx(t *testing.T, r *hostChiefRig, a agents.Agent) context.Context {
	t.Helper()
	ctx, ok := r.s.hostChiefCallContext(context.Background(), a)
	if !ok {
		t.Fatalf("no principal for %+v", a)
	}
	return ctx
}

// caller is a mirrored Claude Code caller on host, in window, running sid.
func chiefCaller(host, sid, window string) toolCaller {
	return toolCaller{asker: attention.Asker{MirrorHost: host, MirrorSession: sid}, mirrorWindow: window}
}

// TestChoosingAMachineStartsTheChiefThere: the Runs on form makes the chief's
// row — the reserved slug, the chief's display name, never provisioned (it
// runs on that host) — records a spawn and sends it to THAT host as the chief
// kind (its preface, a scratch directory, claude, no repository), records the
// host's reply on the spawn's own id, and turns the chief on.
func TestChoosingAMachineStartsTheChiefThere(t *testing.T) {
	r := newHostChiefRig(t)
	rec := r.started(t)
	r.m.mu.Lock()
	calls := append([]spawnCall(nil), r.m.spawns...)
	r.m.mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("%d spawns, want 1", len(calls))
	}
	call := calls[0]
	if call.host != hostOffHost || call.dispatch != rec.SpawnID || rec.Host != hostOffHost {
		t.Fatalf("spawn %+v, record %+v: want spawn %d on %s", call, rec, rec.SpawnID, hostOffHost)
	}
	if kind, _ := mirror.SpawnKindOf(call.req.Prompt); kind != mirror.SpawnKindChief || !call.req.Scratch ||
		call.req.Runtime != mirror.SpawnRuntimeClaude || call.req.Repo != "" || call.req.Model != "" {
		t.Fatalf("spawn request %+v (kind %q): want the chief kind, scratch, claude, no repo", call.req, kind)
	}
	if rec.Window != "@"+strconv.FormatInt(rec.SpawnID+7, 10) || rec.Session != hostOffSess || rec.Refusal != "" {
		t.Fatalf("record %+v: want the host's reply", rec)
	}
	a, err := r.rows.GetByName(context.Background(), agents.ChiefNameFor(chiefHostOwner))
	if err != nil {
		t.Fatal(err)
	}
	if a.RunsOnHost != hostOffHost || a.Provisioned() || a.DisplayName != ChiefDisplayName || a.OwnerID != chiefHostOwner ||
		a.Namespace != "" || agents.ResolveKind(a.Kind) != agents.KindGateway || a.Status != agents.StatusStopped {
		t.Fatalf("the chief's row = %+v", a)
	}
	if !chiefPredicate([]agents.Agent{a})(a) {
		t.Fatal("the host chief's row is not the chief")
	}
	if chose, on := r.prefs.get(chiefHostOwner); !chose || !on {
		t.Fatalf("choosing a machine left the chief chose=%v on=%v", chose, on)
	}
}

// TestChoosingTheMachineAgainNeverStartsASecondChief (round 0's D1): while
// the recorded spawn is up on that host — its window listed, or its reply
// still awaited inside the pending countdown — choosing the machine again
// sends no spawn and moves no record; once the window is gone (past the
// countdown), or the host refused the spawn, it starts the chief again, on
// the same row.
func TestChoosingTheMachineAgainNeverStartsASecondChief(t *testing.T) {
	r := newHostChiefRig(t)
	// A locked clock: a choose's spawn reply is applied on its own goroutine,
	// which reads s.now after the mirror has seen the spawn, while the test
	// moves the clock on.
	clock := &outcomeClock{t: time.Now()}
	r.s.now = clock.Now
	r.host.Now = clock.Now
	rec := r.started(t)
	spawns := func() int { n, _, _ := r.m.counts(); return n }
	again := func(want string) {
		t.Helper()
		if back := r.choose(t, chiefHostOwner, hostOffHost); !strings.Contains(back, want) {
			t.Fatalf("choosing again: back to %s, want %s", back, want)
		}
	}
	// Its window listed (the recorded id, running the recorded session).
	r.m.list(hostOffHost, mirror.Window{ID: rec.Window, Session: mirror.AgentSpawnSession, Dispatch: rec.SpawnID, Claude: true, ClaudeSession: rec.Session})
	again("chief=hostrunning")
	if spawns() != 1 {
		t.Fatalf("%d spawns with the chief's window listed, want 1", spawns())
	}
	if got, _ := r.host.HostChief(authz.System(context.Background()), chiefHostOwner); got != rec {
		t.Fatalf("the record moved: %+v, was %+v", got, rec)
	}
	// Its window gone: started again, on the same row.
	r.m.list(hostOffHost)
	again("chief=hostsaved")
	<-r.m.spawned
	if spawns() != 2 {
		t.Fatalf("%d spawns once the window is gone, want 2", spawns())
	}
	// A spawn whose reply has not come: up inside the countdown, down past it.
	pending, _ := r.host.BeginChiefSpawn(chiefHostAs(chiefHostOwner), chiefHostOwner, hostOffHost, "claude")
	clock.Add(hostPendingCountdown - time.Second)
	again("chief=hostrunning")
	clock.Add(2 * time.Second)
	again("chief=hostsaved")
	<-r.m.spawned
	// A refused spawn is not up.
	refused, _ := r.host.BeginChiefSpawn(chiefHostAs(chiefHostOwner), chiefHostOwner, hostOffHost, "claude")
	_, _ = r.host.RecordChiefSpawnRefusal(chiefHostAs(chiefHostOwner), chiefHostOwner, refused.SpawnID, hostOffHost, "failed: no tmux server")
	again("chief=hostsaved")
	<-r.m.spawned
	if spawns() != 4 || pending.SpawnID == 0 {
		t.Fatalf("%d spawns, want 4", spawns())
	}
	r.rows.mu.Lock()
	n := len(r.rows.created)
	r.rows.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d chief rows created, want 1", n)
	}
}

// TestChoosingAMachineNeedsAFreshSignIn (round 0's Q2): through the real
// route, a stale sign-in is refused 403 with the step-up header, and a plain
// form post gets the Account page back saying why, with the Runs on form
// marked to confirm in place and the dialog — nothing is spawned, no row or
// record is made; a fresh sign-in chooses the machine.
// TestAChiefNotUpOnItsMachineMovesToTheOneChosen (round 1): the chief's row
// on another machine, whose chief is not up there — its spawn refused (an
// older muster-mirror), or its window gone — moves to the machine chosen, and
// the chief starts there; the owner is never locked to a machine that cannot
// run it. While it is up there (its window listed), choosing another machine
// is still refused and nothing moves.
func TestAChiefNotUpOnItsMachineMovesToTheOneChosen(t *testing.T) {
	for _, c := range []struct {
		name string
		was  func(r *hostChiefRig, rec chiefpref.HostChief)
		want string
	}{
		{"its spawn refused there", func(r *hostChiefRig, rec chiefpref.HostChief) {
			_, _ = r.host.RecordChiefSpawnRefusal(chiefHostAs(chiefHostOwner), chiefHostOwner, rec.SpawnID, hostOffOther, "failed: the prompt does not begin with muster's preface")
		}, "chief=hostsaved"},
		{"its window gone there", func(r *hostChiefRig, rec chiefpref.HostChief) {
			_, _ = r.host.RecordChiefSpawnWindow(chiefHostAs(chiefHostOwner), chiefHostOwner, rec.SpawnID, hostOffOther, "@21", chiefHostSess2)
		}, "chief=hostsaved"},
		{"its window listed there", func(r *hostChiefRig, rec chiefpref.HostChief) {
			_, _ = r.host.RecordChiefSpawnWindow(chiefHostAs(chiefHostOwner), chiefHostOwner, rec.SpawnID, hostOffOther, "@21", chiefHostSess2)
			r.m.list(hostOffOther, mirror.Window{ID: "@21", Session: mirror.AgentSpawnSession, Dispatch: rec.SpawnID, Claude: true, ClaudeSession: chiefHostSess2})
		}, "chief=hostmoved"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newHostChiefRig(t)
			r.rows.rows = append(r.rows.rows, agents.Agent{ID: 74, Name: agents.ChiefName, DisplayName: ChiefDisplayName, OwnerID: chiefHostOwner,
				RunsOnHost: hostOffOther, Kind: agents.KindGateway})
			rec, _ := r.host.BeginChiefSpawn(chiefHostAs(chiefHostOwner), chiefHostOwner, hostOffOther, "claude")
			c.was(r, rec)
			if back := r.choose(t, chiefHostOwner, hostOffHost); !strings.Contains(back, c.want) {
				t.Fatalf("back to %s, want %s", back, c.want)
			}
			row, _ := r.rows.GetByName(context.Background(), agents.ChiefName)
			got, _ := r.host.HostChief(authz.System(context.Background()), chiefHostOwner)
			if c.want == "chief=hostmoved" {
				if n, _, _ := r.m.counts(); n != 0 || row.RunsOnHost != hostOffOther || got.Host != hostOffOther {
					t.Fatalf("a chief still up moved: %d spawns, row on %s, record on %s", n, row.RunsOnHost, got.Host)
				}
				return
			}
			<-r.m.spawned
			if row.RunsOnHost != hostOffHost || got.Host != hostOffHost || got.SpawnID == rec.SpawnID || row.ID != 74 || len(r.rows.created) != 0 {
				t.Fatalf("after the move: row %+v, record %+v; want the same row and a new spawn on %s", row, got, hostOffHost)
			}
		})
	}
}

// TestAnotherAgentLabelledChiefRefusesChoosingAMachine (round 1): another
// agent of the owner's labelled chief would shadow the host chief (resolveChief
// takes the lowest id), so choosing a machine is refused with replaceChief's
// own sentence, on the Account page, and nothing is made or sent.
func TestAnotherAgentLabelledChiefRefusesChoosingAMachine(t *testing.T) {
	r := newHostChiefRig(t)
	r.rows.rows = append(r.rows.rows, agents.Agent{ID: 5, Name: "brave-otter", DisplayName: "Chief", OwnerID: chiefHostOwner, Namespace: "ns-otter"})
	req := httptest.NewRequest(http.MethodPost, accountChiefHostPath, strings.NewReader(url.Values{"host": {hostOffHost}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: chiefHostOwner, Role: authz.RoleAdmin, Via: authz.ViaSession}))
	w := httptest.NewRecorder()
	r.s.handleAccountChiefHost(w, req)
	want := `agent "brave-otter" (id 5) is also labelled "chief" and would keep answering as the chief after choosing a machine; rename it first`
	if w.Code != http.StatusConflict || !says(w.Body.String(), want) {
		t.Fatalf("%d, want 409 saying %q:\n%.600s", w.Code, want, w.Body.String())
	}
	if n, _, _ := r.m.counts(); n != 0 || len(r.rows.created) != 0 {
		t.Fatal("a shadowed chief was made or sent")
	}
	// The same predicate, worded for the swap, is replaceChief's.
	if why := shadowingChiefRefusal(r.rows.rows, chiefHostOwner, "the swap"); !strings.HasSuffix(why, "after the swap; rename it first") {
		t.Fatalf("replaceChief's sentence = %q", why)
	}
	if why := shadowingChiefRefusal(r.rows.rows, chiefHostOther, "the swap"); why != "" {
		t.Fatalf("another owner's labelled agent shadows: %q", why)
	}
}

func TestChoosingAMachineNeedsAFreshSignIn(t *testing.T) {
	r := newHostChiefRig(t)
	h := r.s.Handler()
	form := url.Values{"host": {hostOffHost}}
	w := do(h, http.MethodPost, accountChiefHostPath, form, passwordCookie(r.s, time.Now().Add(-stepup.Window()-time.Minute)), asNavigation)
	body := w.Body.String()
	if w.Code != http.StatusForbidden || w.Header().Get("X-Muster-Step-Up") == "" {
		t.Fatalf("stale: %d (X-Muster-Step-Up %q); want 403 with the step-up header", w.Code, w.Header().Get("X-Muster-Step-Up"))
	}
	for _, want := range []string{html.EscapeString(ChiefHostStepUp), `id="chief-host-form" data-step-up-form`, `id="term-confirm"`, "window.musterStepUpForms"} {
		if !strings.Contains(body, want) {
			t.Errorf("the refused choice's page lacks %q", want)
		}
	}
	if n, _, _ := r.m.counts(); n != 0 || len(r.rows.rows) != 0 {
		t.Fatalf("a stale choice spawned %d / made %d rows", n, len(r.rows.rows))
	}
	if rec, _ := r.host.HostChief(authz.System(context.Background()), chiefHostOwner); rec != (chiefpref.HostChief{}) {
		t.Fatalf("a stale choice wrote a record: %+v", rec)
	}
	w = do(h, http.MethodPost, accountChiefHostPath, form, passwordCookie(r.s, time.Now()))
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "chief=hostsaved") {
		t.Fatalf("control, a fresh sign-in: %d %s %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	<-r.m.spawned
}

// TestChoosingAMachineIsRefusedWhereItCannotWork: no spawn and no row when
// the host chief is not offered (the opt-in is off), the host is not the
// owner's or is not connected, cannot start a scratch spawn (an older
// muster-mirror); the owner's chief already runs in a
// container, or on another machine — each with its own answer.
func TestChoosingAMachineIsRefusedWhereItCannotWork(t *testing.T) {
	off := newHostChiefRig(t)
	off.s.ext.ChiefHost = nil
	if back := off.choose(t, chiefHostOwner, hostOffHost); !strings.Contains(back, "status 409") || !strings.Contains(back, "MUSTER_CHIEF_RUNTIME=host") {
		t.Errorf("opt-in off: %s, want the 409 naming the setting", back)
	}
	for _, c := range []struct {
		name  string
		setup func(r *hostChiefRig)
		host  string
		want  string
	}{
		{"not one of the owner's hosts", nil, "host-zulu", "chief=hostbad"},
		{"offline", func(r *hostChiefRig) { r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.Online = false }) }, hostOffHost, "chief=hostbad"},
		{"an older muster-mirror", func(r *hostChiefRig) {
			r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.SpawnReady = nil })
		}, hostOffHost, "chief=hostbad"},
		// Round 1: a muster-mirror that does not say it starts the chief
		// (an older build, which refuses the chief's preface) is not offered.
		{"a muster-mirror without the chief kind", func(r *hostChiefRig) {
			r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.SpawnReady.Chief = false })
		}, hostOffHost, "chief=hostbad"},
		{"no scratch spawns", func(r *hostChiefRig) {
			r.m.setHost(hostOffHost, func(v *mirror.HostView) { v.SpawnReady.Scratch = false })
		}, hostOffHost, "chief=hostbad"},
		{"a chief in a container", func(r *hostChiefRig) {
			r.rows.rows = append(r.rows.rows, agents.Agent{ID: 71, Name: agents.ChiefName, DisplayName: ChiefDisplayName, OwnerID: chiefHostOwner, Namespace: "ns-chief"})
		}, hostOffHost, "chief=hostcontainer"},
		{"a chief still up on another machine", func(r *hostChiefRig) {
			// Its spawn is recorded there and its reply still awaited: up.
			_, _ = r.host.BeginChiefSpawn(chiefHostAs(chiefHostOwner), chiefHostOwner, hostOffOther, "claude")

			r.rows.rows = append(r.rows.rows, agents.Agent{ID: 72, Name: agents.ChiefName, DisplayName: ChiefDisplayName, OwnerID: chiefHostOwner, RunsOnHost: hostOffOther})
		}, hostOffHost, "chief=hostmoved"},
		// A row of the chief's name the caller does not own (row-level
		// security shows a member their teams' agents too): never adopted.
		{"a row of that name that is not the caller's", func(r *hostChiefRig) {
			r.rows.rows = append(r.rows.rows, agents.Agent{ID: 73, Name: agents.ChiefName, DisplayName: ChiefDisplayName, OwnerID: chiefHostOther, RunsOnHost: hostOffHost})
		}, hostOffHost, "chief=hostfailed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newHostChiefRig(t)
			if c.setup != nil {
				c.setup(r)
			}
			before := len(r.rows.rows)
			before0, _ := r.host.HostChief(authz.System(context.Background()), chiefHostOwner)
			if back := r.choose(t, chiefHostOwner, c.host); !strings.Contains(back, c.want) {
				t.Fatalf("%s: back to %s, want %s", c.name, back, c.want)
			}
			if n, _, _ := r.m.counts(); n != 0 {
				t.Fatalf("%s: a spawn was sent", c.name)
			}
			if len(r.rows.rows) != before {
				t.Fatalf("%s: a row was made", c.name)
			}
			if rec, _ := r.host.HostChief(authz.System(context.Background()), chiefHostOwner); rec != before0 {
				t.Fatalf("%s: the record moved: %+v, was %+v", c.name, rec, before0)
			}
		})
	}
}

// TestTheChiefToolsAreBoundToTheChiefsSpawnRecord is THE SECURITY CORE: a
// chief-only tool on the mirror door runs only for the owner's host chief —
// the chosen host, the window and the Claude session the spawn reply named —
// as the chief's row (through the agent door's own dispatcher), and is
// refused, with the binding's own sentence, to: another session of that
// host; the chief's session named from another window; the chief's window
// running another session; the same window and session reported by another
// host of the owner's; a session of ANOTHER OWNER on a host of the same
// name; an opencode caller; a remote caller; a team host; a window of an
// EARLIER spawn once a new one is recorded; a spawn the host refused; and
// everyone once the opt-in is off. With the chief turned off the chief's own
// call gets the agent door's off sentence.
func TestTheChiefToolsAreBoundToTheChiefsSpawnRecord(t *testing.T) {
	r := newHostChiefRig(t)
	rec := r.started(t)
	ctx := chiefHostAs(chiefHostOwner)
	call := func(ctx context.Context, host string, team bool, c toolCaller) (string, bool) {
		return r.s.hostChiefMirrorTool(ctx, host, team, c, askOwnerTool, chiefAskArgs)
	}
	chief := chiefCaller(hostOffHost, rec.Session, rec.Window)

	out, ok := call(ctx, hostOffHost, false, chief)
	if !ok || isToolErr(out) || !strings.Contains(out, `"asked":true`) {
		t.Fatalf("the chief's own call: %v %s, want ask_owner served", ok, out)
	}
	if a, bound := r.s.hostChiefCaller(ctx, hostOffHost, chief); !bound || a.Name != agents.ChiefNameFor(chiefHostOwner) || a.RunsOnHost != hostOffHost {
		t.Fatalf("the binding = %+v %v, want the chief's row", a, bound)
	}
	refused := func(name string, ctx context.Context, host string, team bool, c toolCaller, want string) {
		t.Helper()
		out, ok := call(ctx, host, team, c)
		if !ok || !isToolErr(out) || !strings.Contains(out, want) {
			t.Errorf("%s: %v %s, want refused with %q", name, ok, out, want)
		}
	}
	binding := "is one of the chief's tools: on a machine it is served only to the window muster started"
	refused("another session of the chief's host", ctx, hostOffHost, false, chiefCaller(hostOffHost, chiefHostSess2, chiefHostWinElse), binding)
	refused("the chief's session from another window", ctx, hostOffHost, false, chiefCaller(hostOffHost, rec.Session, chiefHostWinElse), binding)
	refused("the chief's window, another session", ctx, hostOffHost, false, chiefCaller(hostOffHost, chiefHostSess2, rec.Window), binding)
	refused("no window", ctx, hostOffHost, false, chiefCaller(hostOffHost, rec.Session, ""), binding)
	refused("another host of the owner's", ctx, hostOffOther, false, chiefCaller(hostOffOther, rec.Session, rec.Window), binding)
	refused("another owner, a host of the same name", chiefHostAs(chiefHostOther), hostOffHost, false, chief, binding)
	refused("an opencode caller", ctx, hostOffHost, false, chiefCaller(hostOffHost, "opencode:ses_chief", rec.Window), binding)
	remote := chief
	remote.remote, remote.mirrorWindow = true, ""
	refused("a remote caller", ctx, hostOffHost, false, remote, binding)
	// A remote caller that somehow named the recorded window and session too:
	// still not the chief (it is never bound to a listed window).
	remote.mirrorWindow = rec.Window
	refused("a remote caller naming the recorded window", ctx, hostOffHost, false, remote, binding)
	unproven := chief
	unproven.unproven = true
	refused("a program naming the chief's session and window", ctx, hostOffHost, false, unproven, binding)
	refused("a team host", ctx, hostOffHost, true, chief, "a team host's sessions are never the chief")

	// The chief turned off: still bound, and the agent door's own gate refuses.
	_ = r.prefs.SetEnabled(ctx, chiefHostOwner, false)
	refused("the chief turned off", ctx, hostOffHost, false, chief, "your owner turned the chief off")
	_ = r.prefs.SetEnabled(ctx, chiefHostOwner, true)

	// A new spawn replaces the record: the earlier window is no longer the
	// chief's, before the new reply and after it.
	next, _ := r.host.BeginChiefSpawn(ctx, chiefHostOwner, hostOffHost, "claude")
	refused("the earlier spawn's window, a new spawn pending", ctx, hostOffHost, false, chief, binding)
	if _, err := r.host.RecordChiefSpawnWindow(ctx, chiefHostOwner, next.SpawnID, hostOffHost, "@88", chiefHostSess2); err != nil {
		t.Fatal(err)
	}
	refused("the earlier spawn's window, the new one recorded", ctx, hostOffHost, false, chief, binding)
	if out, ok := call(ctx, hostOffHost, false, chiefCaller(hostOffHost, chiefHostSess2, "@88")); !ok || isToolErr(out) {
		t.Fatalf("the new spawn's window: %v %s, want served", ok, out)
	}
	// A refused spawn binds nothing.
	refusedSpawn, _ := r.host.BeginChiefSpawn(ctx, chiefHostOwner, hostOffHost, "claude")
	_, _ = r.host.RecordChiefSpawnRefusal(ctx, chiefHostOwner, refusedSpawn.SpawnID, hostOffHost, "failed: no tmux server")
	refused("a refused spawn", ctx, hostOffHost, false, chiefCaller(hostOffHost, chiefHostSess2, "@88"), binding)

	// The opt-in off: nobody, the chief's recorded window included.
	third, _ := r.host.BeginChiefSpawn(ctx, chiefHostOwner, hostOffHost, "claude")
	_, _ = r.host.RecordChiefSpawnWindow(ctx, chiefHostOwner, third.SpawnID, hostOffHost, "@89", chiefHostSess2)
	if out, ok := call(ctx, hostOffHost, false, chiefCaller(hostOffHost, chiefHostSess2, "@89")); !ok || isToolErr(out) {
		t.Fatalf("control before the opt-in goes off: %v %s", ok, out)
	}
	r.s.ext.ChiefHost = nil
	refused("the opt-in off", ctx, hostOffHost, false, chiefCaller(hostOffHost, chiefHostSess2, "@89"), binding)
}

// TestTheHostChiefsRowMustBeTheChosenHosts: the record alone is not enough —
// the owner's chief row must run on that host. A container chief's row under
// the same slug (left from before), or a host row of another machine, binds
// nothing, whatever the record says.
func TestTheHostChiefsRowMustBeTheChosenHosts(t *testing.T) {
	r := newHostChiefRig(t)
	rec := r.started(t)
	ctx := chiefHostAs(chiefHostOwner)
	chief := chiefCaller(hostOffHost, rec.Session, rec.Window)
	for _, c := range []struct {
		name string
		set  func(a *agents.Agent)
	}{
		{"a container chief's row", func(a *agents.Agent) { a.RunsOnHost = "" }},
		{"a row on another machine", func(a *agents.Agent) { a.RunsOnHost = hostOffOther }},
		{"another owner's row", func(a *agents.Agent) { a.OwnerID = chiefHostOther }},
	} {
		r.rows.mu.Lock()
		saved := append([]agents.Agent(nil), r.rows.rows...)
		for i := range r.rows.rows {
			if r.rows.rows[i].Name == agents.ChiefNameFor(chiefHostOwner) {
				c.set(&r.rows.rows[i])
			}
		}
		r.rows.mu.Unlock()
		if out, ok := r.s.hostChiefMirrorTool(ctx, hostOffHost, false, chief, askOwnerTool, chiefAskArgs); !ok || !isToolErr(out) ||
			!strings.Contains(out, "is one of the chief's tools") {
			t.Errorf("%s: %v %s, want the binding refusal", c.name, ok, out)
		}
		r.rows.mu.Lock()
		r.rows.rows = saved
		r.rows.mu.Unlock()
	}
	if out, _ := r.s.hostChiefMirrorTool(ctx, hostOffHost, false, chief, askOwnerTool, chiefAskArgs); isToolErr(out) {
		t.Fatalf("control, the row restored: %s", out)
	}
	// And the row alone is not enough: a record naming ANOTHER host (with a
	// window and session that host's reply would carry) leaves the chosen
	// host's row and window bound to nothing.
	moved, _ := r.host.BeginChiefSpawn(ctx, chiefHostOwner, hostOffOther, "claude")
	_, _ = r.host.RecordChiefSpawnWindow(ctx, chiefHostOwner, moved.SpawnID, hostOffOther, rec.Window, rec.Session)
	if out, ok := r.s.hostChiefMirrorTool(ctx, hostOffHost, false, chief, askOwnerTool, chiefAskArgs); !ok || !isToolErr(out) ||
		!strings.Contains(out, "is one of the chief's tools") {
		t.Errorf("a record on another host: %v %s, want the binding refusal", ok, out)
	}
}

// TestTheMirrorDoorRoutesOnlyChiefOnlyNames: a name that is not chief-only
// (one the door serves every session) is left to the door, from the chief's
// window or any other — the chief route never takes it.
func TestTheMirrorDoorRoutesOnlyChiefOnlyNames(t *testing.T) {
	r := newHostChiefRig(t)
	rec := r.started(t)
	ctx := chiefHostAs(chiefHostOwner)
	for _, name := range []string{attentionAskTool, agentReportDoneTool, chiefAskTool, "tasks_list", "no_such_tool"} {
		for _, c := range []toolCaller{chiefCaller(hostOffHost, rec.Session, rec.Window), chiefCaller(hostOffHost, chiefHostSess2, chiefHostWinElse)} {
			if out, ok := r.s.hostChiefMirrorTool(ctx, hostOffHost, false, c, name, `{}`); ok {
				t.Errorf("%s from %s was taken by the chief route: %s", name, c.mirrorWindow, out)
			}
		}
	}
}

// TestBothDoorsListTheSameChiefTools is the SEAM's behavioural half: on the
// chosen host the mirror door lists EXACTLY the chief-only tools the agent
// door lists the same chief row (one predicate, toolsFor), none of them a
// name the mirror door already serves; nothing on another host, for another
// owner, with the opt-in off; and none with the chief turned off (the agent
// door's own rule).
func TestBothDoorsListTheSameChiefTools(t *testing.T) {
	r := newHostChiefRig(t)
	r.started(t)
	// The connector store on: the agent door then offers the chief
	// connectors_list, an MCP tool that is NOT chief-only and that the mirror
	// door does not list — which the mirror door must not list either.
	r.s.ext.Connectors = presenceStore{}
	ctx := chiefHostAs(chiefHostOwner)
	a, _ := r.rows.GetByName(ctx, agents.ChiefNameFor(chiefHostOwner))
	names := func(defs []agents.ToolDef) []string {
		var out []string
		for _, d := range defs {
			out = append(out, d.Name)
		}
		slices.Sort(out)
		return out
	}
	door := r.s.mirrorTools()
	claudeRT, _ := mirror.LookupRuntime("claude")
	codexRT, _ := mirror.LookupRuntime("codex")
	got := names(r.s.hostChiefToolDefs(ctx, hostOffHost, claudeRT))
	var want []string
	for _, t := range r.s.toolsFor(ctx, a) {
		if t.mcp && t.chiefOnly {
			want = append(want, t.def.Name)
		}
	}
	slices.Sort(want)
	if len(got) == 0 || !slices.Equal(got, want) || !slices.Contains(got, askOwnerTool) {
		t.Fatalf("the mirror door lists %v, the agent door's chief-only MCP tools are %v", got, want)
	}
	// The positive control for the filter: the agent door does offer this
	// chief an MCP tool that is not chief-only.
	var other bool
	for _, d := range r.s.MCPToolDefsFor(chiefHostCallCtx(t, r, a), a) {
		if co, _ := r.s.toolAxis(d.Name); !co && !slices.ContainsFunc(door, func(x agents.ToolDef) bool { return x.Name == d.Name }) {
			other = true
		}
	}
	if !other {
		t.Fatal("instrument check FAILED: the agent door offers this chief no non-chief MCP tool the mirror door lacks, so the filter is unobserved")
	}
	for _, n := range got {
		if co, _ := r.s.toolAxis(n); !co {
			t.Errorf("the mirror door lists %s on the chief's host, which is not chief-only", n)
		}
	}
	for _, d := range door {
		if slices.Contains(got, d.Name) {
			t.Errorf("%s is both a mirror door tool and a chief tool there", d.Name)
		}
	}
	for name, n := range map[string]int{
		"a chief that is Claude Code, to Codex": len(r.s.hostChiefToolDefs(ctx, hostOffHost, codexRT)),
		"another host":                          len(r.s.hostChiefToolDefs(ctx, hostOffOther, claudeRT)),
		"another owner":                         len(r.s.hostChiefToolDefs(chiefHostAs(chiefHostOther), hostOffHost, claudeRT)),
		"a team host":                           len(r.s.hostChiefToolDefs(authz.WithPrincipal(context.Background(), authz.Principal{UserID: chiefHostOwner, Team: true, Role: authz.RoleMember, Via: authz.ViaMirrorHost}), hostOffHost, claudeRT)),
		"the system":                            len(r.s.hostChiefToolDefs(authz.System(context.Background()), hostOffHost, claudeRT)),
		"no principal":                          len(r.s.hostChiefToolDefs(context.Background(), hostOffHost, claudeRT)),
		"the chief off": func() int {
			_ = r.prefs.SetEnabled(ctx, chiefHostOwner, false)
			defer func() { _ = r.prefs.SetEnabled(ctx, chiefHostOwner, true) }()
			return len(r.s.hostChiefToolDefs(ctx, hostOffHost, claudeRT))
		}(),
		"the opt-in off": func() int {
			r.s.ext.ChiefHost = nil
			defer func() { r.s.ext.ChiefHost = r.host }()
			return len(r.s.hostChiefToolDefs(ctx, hostOffHost, claudeRT))
		}(),
	} {
		if n != 0 {
			t.Errorf("%s: %d chief tools listed, want none", name, n)
		}
	}
}

// TestALateChiefSpawnReplyIsRecordedOnItsOwnHostOnly: the hub's late-reply
// hook records the chief's window — not from another host's connection, not
// for an earlier spawn — and the listing reconciler knows the chief's tag.
func TestALateChiefSpawnReplyIsRecordedOnItsOwnHostOnly(t *testing.T) {
	r := newHostChiefRig(t)
	ctx := chiefHostAs(chiefHostOwner)
	old, _ := r.host.BeginChiefSpawn(ctx, chiefHostOwner, hostOffHost, "claude")
	rec, _ := r.host.BeginChiefSpawn(ctx, chiefHostOwner, hostOffHost, "claude")
	reply := func(id int64, win string) mirror.Msg {
		return mirror.Msg{Type: mirror.TypeAgentSpawned, Dispatch: id, Spawned: &mirror.AgentSpawned{Session: mirror.AgentSpawnSession, Window: win, AgentSession: hostOffSess}}
	}
	r.s.HostDispatchSpawnReply(chiefHostOwner, hostOffOther, reply(rec.SpawnID, "@57"))
	r.s.HostDispatchSpawnReply(chiefHostOwner, hostOffHost, reply(old.SpawnID, "@56"))
	r.s.HostDispatchSpawnReply(chiefHostOther, hostOffHost, reply(rec.SpawnID, "@55"))
	if got, _ := r.host.HostChief(ctx, chiefHostOwner); got.Window != "" {
		t.Fatalf("a reply from another host, for an earlier spawn or of another owner recorded %+v", got)
	}
	r.s.HostDispatchSpawnReply(chiefHostOwner, hostOffHost, reply(rec.SpawnID, "@57"))
	if got, _ := r.host.HostChief(ctx, chiefHostOwner); got.Window != "@57" || got.Session != hostOffSess {
		t.Fatalf("the late reply recorded %+v, want window @57", got)
	}
	if id := r.s.hostChiefSpawnID(context.Background(), chiefHostOwner, hostOffHost); id != rec.SpawnID {
		t.Fatalf("the reconciler's known id = %d, want %d", id, rec.SpawnID)
	}
	if id := r.s.hostChiefSpawnID(context.Background(), chiefHostOwner, hostOffOther); id != 0 {
		t.Fatalf("another host's known id = %d, want 0", id)
	}
	// A frame that is not the chief's spawn is left to the chief's
	// dispatches: never swallowed by the host chief's application.
	if r.s.applyChiefSpawnReply(context.Background(), chiefHostOwner, hostOffHost, reply(rec.SpawnID+500, "@58")) {
		t.Fatal("a reply for another dispatch was taken as the chief's")
	}
	if r.s.applyChiefSpawnReply(context.Background(), chiefHostOwner, hostOffHost, reply(old.SpawnID, "@58")) {
		t.Fatal("a reply for an earlier chief spawn was taken as the current one's")
	}
}

// TestAHostChiefTakesNoTurnThroughMuster: everything that needs muster's OWN
// turn of the chief (chiefAgent: a recap, a digest, a triage) reads a host
// chief as no chief (ErrChiefOnHost, an ErrNoChief); the paths that deliver a
// turn to its window are chief_host_turns_test.go's (PR 5b). It is still the
// chief for its tools; the switch turns it on and off without asking a
// provisioner; home never opens its agent page's (empty) chat — it opens its
// window's Rendered view (TestTheChiefsChatIsItsWindowsRenderedView).
func TestAHostChiefTakesNoTurnThroughMuster(t *testing.T) {
	r := newHostChiefRig(t)
	r.started(t)
	ctx := chiefHostAs(chiefHostOwner)
	if _, err := r.s.chiefAgent(ctx); !errors.Is(err, ErrChiefOnHost) || !errors.Is(err, ErrNoChief) {
		t.Fatalf("chiefAgent = %v, want ErrChiefOnHost (an ErrNoChief)", err)
	}
	a, _ := r.rows.GetByName(ctx, agents.ChiefNameFor(chiefHostOwner))
	if !r.s.isChiefAgent(ctx, a) || !r.s.chiefActing(ctx, a) {
		t.Fatal("the host chief is not the acting chief for its tools")
	}
	// The switch, with a provisioner wired that must not be asked.
	prov := &officerProv{store: r.rows, phase: map[string]provision.Phase{}}
	r.s.ext.Provisioner = prov
	for _, on := range []string{"0", "1"} {
		req := httptest.NewRequest(http.MethodPost, accountChiefPath, strings.NewReader("on="+on))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req = req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: chiefHostOwner, Role: authz.RoleAdmin, Via: authz.ViaSession}))
		rec := httptest.NewRecorder()
		r.s.handleAccountChief(rec, req)
		if loc := rec.Header().Get("Location"); !strings.Contains(loc, "chief=saved") {
			t.Fatalf("switch %s: %d %s", on, rec.Code, loc)
		}
	}
	if d, s, st := prov.counts(); d+s+st != 0 {
		t.Fatalf("the switch asked the provisioner about a host chief (%d %d %d)", d, s, st)
	}
	r.s.ext.Provisioner = nil
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req = req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: chiefHostOwner, Role: authz.RoleAdmin, Via: authz.ViaSession}))
	if to, _, err := r.s.homeResolve(req, homeExcept{}); err != nil || strings.Contains(to, agents.ChiefNameFor(chiefHostOwner)) {
		t.Fatalf("home = %q %v, want not the host chief's chat", to, err)
	}
}

// TestTheAccountPageSaysWhereTheChiefRuns: the Runs on block appears only
// with the opt-in, offers the machines that can start the chief (and says
// why the others cannot), and draws the record's state.
func TestTheAccountPageSaysWhereTheChiefRuns(t *testing.T) {
	r := newHostChiefRig(t)
	// Closing windows is not asked for (round 0's D1): host-charlie without
	// agent-close is offered; host-delta, an older muster-mirror, is not.
	r.m.setHost(hostOffOther, func(v *mirror.HostView) { v.AgentClose = false })
	r.m.mu.Lock()
	older := spawnableHost("host-delta", true)
	r.m.hosts = append(r.m.hosts, older)
	// host-echo would start the chief but its MCP endpoint is not up (audit
	// round 1, F1): not offered, with that reason, not "update muster".
	noMCP := spawnableHost("host-echo", true)
	noMCP.SpawnReady = &mirror.SpawnReadiness{Claude: mirror.ClaudeFound, Scratch: true, ChiefNoMCP: true}
	r.m.hosts = append(r.m.hosts, noMCP)
	r.m.mu.Unlock()
	page := func() string {
		req := httptest.NewRequest(http.MethodGet, accountPath, nil)
		req = req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: chiefHostOwner, Role: authz.RoleAdmin, Via: authz.ViaSession}))
		return r.s.accountChiefSection(req)
	}
	got := page()
	for _, want := range []string{`id="chief-host"`, `data-state="none"`, `<option value="` + hostOffHost + `"`, `<option value="` + hostOffOther + `"`,
		"host-delta: " + hostChiefOldMirror, "host-echo: " + html.EscapeString(hostChiefNoMCP),
		// The form confirms in place (the join approval's way), with its own
		// sentence, and the page has the dialog.
		`id="chief-host-form" data-step-up-form data-step-up-why="` + html.EscapeString(ChiefHostStepUpWhy()) + `"`, `id="term-confirm"`, "window.musterStepUpForms",
		// The boundary, said whole.
		html.EscapeString(ChiefHostBoundary)} {
		if !strings.Contains(got, want) {
			t.Errorf("before choosing: no %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, `<option value="host-delta"`) {
		t.Error("an older muster-mirror is offered")
	}
	if strings.Contains(got, `<option value="host-echo"`) {
		t.Error("a host without its MCP endpoint is offered")
	}
	rec := r.started(t)
	if got := page(); !strings.Contains(got, `data-state="running"`) || !strings.Contains(got, rec.Window) {
		t.Errorf("after the reply: %s", got)
	}
	r.s.ext.ChiefHost = nil
	if got := page(); strings.Contains(got, "chief-host") {
		t.Errorf("the opt-in off still draws Runs on:\n%s", got)
	}
}

// chiefHostTokens is the mirror token store: one token per (owner, host).
type chiefHostTokens map[string]mirror.Token

func (m chiefHostTokens) Authenticate(_ context.Context, tok string) (mirror.Token, error) {
	if t, ok := m[tok]; ok {
		return t, nil
	}
	return mirror.Token{}, mirror.ErrBadToken
}

// chiefHostToken is a well-shaped mirror token whose 32 bytes are all b.
func chiefHostToken(b byte) string {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = b
	}
	return mirror.TokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

// TestTheMirrorDoorServesTheChiefToolsEndToEnd drives POST /mirror/mcp
// itself: with the chief's window and another session listed on the chosen
// host, tools/list there carries ask_owner and the other host's does not;
// tools/call of ask_owner runs from the chief's window and is refused from
// the other session (the binding's own sentence) and, on the other host, as
// an unlisted name (serveMCP's -32602) — and with the opt-in off nothing of
// it is listed anywhere.
func TestTheMirrorDoorServesTheChiefToolsEndToEnd(t *testing.T) {
	r := newHostChiefRig(t)
	rec := r.started(t)
	chiefWin := mirror.Window{ID: rec.Window, Session: mirror.AgentSpawnSession, Dispatch: rec.SpawnID, Claude: true, ClaudeSession: rec.Session}
	otherWin := mirror.Window{ID: chiefHostWinElse, Session: "work", Claude: true, ClaudeSession: chiefHostSess2}
	r.m.list(hostOffHost, chiefWin, otherWin)
	r.m.list(hostOffOther, mirror.Window{ID: rec.Window, Session: mirror.AgentSpawnSession, Claude: true, ClaudeSession: rec.Session})
	onHost, onOther := chiefHostToken('a'), chiefHostToken('b')
	r.s.ext.MirrorTokens = chiefHostTokens{onHost: {ID: 31, OwnerID: chiefHostOwner, Host: hostOffHost}, onOther: {ID: 32, OwnerID: chiefHostOwner, Host: hostOffOther}}
	h := r.s.Handler()
	rpc := func(tok, sid, body string) *mcpReply {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/mirror/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set(mirrorSessionHeader, sid)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("POST /mirror/mcp: %d %s", w.Code, w.Body)
		}
		var out mcpReply
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("not JSON-RPC: %s", w.Body)
		}
		return &out
	}
	listed := func(tok, sid string) map[string]bool {
		t.Helper()
		var res struct {
			Tools []struct{ Name string } `json:"tools"`
		}
		_ = json.Unmarshal(rpc(tok, sid, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Result, &res)
		out := map[string]bool{}
		for _, tl := range res.Tools {
			out[tl.Name] = true
		}
		return out
	}
	askOwner := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ask_owner","arguments":` + chiefAskArgs + `}}`

	if l := listed(onHost, rec.Session); !l[askOwnerTool] {
		t.Fatalf("the chosen host lists no ask_owner: %v", l)
	}
	if l := listed(onOther, rec.Session); l[askOwnerTool] {
		t.Fatalf("another host lists ask_owner: %v", l)
	}
	if text, isErr := toolText(t, rpc(onHost, rec.Session, askOwner)); isErr || !strings.Contains(text, `"asked":true`) {
		t.Fatalf("the chief's window: %s (error %v), want ask_owner served", text, isErr)
	}
	if text, isErr := toolText(t, rpc(onHost, chiefHostSess2, askOwner)); !isErr || !strings.Contains(text, "is one of the chief's tools") {
		t.Fatalf("another session of the chosen host: %s (error %v), want the binding refusal", text, isErr)
	}
	if out := rpc(onOther, rec.Session, askOwner); out.Error == nil || out.Error.Code != -32602 {
		t.Fatalf("the same session on another host: %+v, want an unlisted name", out)
	}
	r.s.ext.ChiefHost = nil
	if l := listed(onHost, rec.Session); l[askOwnerTool] {
		t.Fatal("the opt-in off still lists ask_owner on the chosen host")
	}
	if out := rpc(onHost, rec.Session, askOwner); out.Error == nil || out.Error.Code != -32602 {
		t.Fatalf("the opt-in off, the chief's own window: %+v, want an unlisted name", out)
	}
}

// TestTheHostChiefSeamsAreALedger is the SEAM's structural half: WHO can
// reach a chief-only tool, as a ledger that fails when it grows or shrinks.
// A chief-only tool executes only in dispatchAgentTool, reached from exactly
// the gateway's in-process turn (AgentToolDispatch), the agent door (handleMCP)
// and the mirror door's host chief route; that route only from the mirror
// door, binding through hostChiefCaller alone; the chief tools are listed on
// the mirror door only through hostChiefToolDefs. The record's writers each
// from their one caller, and the spawn only from the Runs on form.
func TestTheHostChiefSeamsAreALedger(t *testing.T) {
	assertCallers(t, ".", "dispatchAgentTool", []string{"agent.go:AgentToolDispatch", "mcp.go:handleMCP", "chief_host.go:hostChiefMirrorTool",
		// The agent door's call from a Codex chat, at once or once its owner confirmed it.
		"codex_containers.go:codexTool", "codex_containers.go:codexToolConfirmed"})
	// And once more from a call the owner confirmed on its card (a chief that asks first).
	assertCallers(t, ".", "hostChiefMirrorTool", []string{"mirror_mcp.go:handleMirrorMCP", "host_stepup.go:runStepUpTool"})
	assertCallers(t, ".", "hostChiefToolDefs", []string{"mirror_mcp.go:handleMirrorMCP"})
	assertCallers(t, ".", "hostChiefCaller", []string{"chief_host.go:hostChiefMirrorTool",
		// PR 5b round 1, F4: chief_ask refuses the chief's own window.
		"chief_ask_tool.go:toolChiefAsk",
		// What it does in a plugin message's turn, noted on the message.
		"attention_tools.go:dispatchCallerTool", "chief_turn_acts.go:askAbout",
		// The chief's wider page reads (page_list, page_get) in its window.
		"page_tools.go:pageReadsOwners"})
	// PR 5b round 1, F2: a replaced spawn's window is closed from its late reply only.
	assertCallers(t, ".", "closeReplacedChiefWindow", []string{"chief_host.go:applyChiefSpawnReply"})
	assertCallers(t, ".", "hostChiefSpawnSent", []string{"chief_host.go:startHostChief"})
	assertCallers(t, ".", "hostChiefOf", []string{"chief_host.go:hostChiefCaller", "chief_host.go:hostChiefToolDefs",
		// The chief's own window is never a managed session.
		"managed_sessions.go:managedRefusal"})
	assertCallers(t, ".", "hostChiefCallContext", []string{"chief_host.go:hostChiefMirrorTool", "chief_host.go:hostChiefToolDefs"})
	assertCallers(t, ".", "BeginChiefSpawn", []string{"chief_host.go:startHostChief"})
	assertCallers(t, ".", "RecordChiefSpawnWindow", []string{"chief_host.go:applyChiefSpawnReply"})
	assertCallers(t, ".", "RecordChiefSpawnRefusal", []string{"chief_host.go:applyChiefSpawnReply"})
	assertCallers(t, ".", "applyChiefSpawnReply", []string{"host_dispatch_reconcile.go:HostDispatchSpawnReply", "chief_host.go:startHostChief"})
	// PR 5b: the restart is the spawn's second caller, and reached only from
	// the reconciler and chief_restart.
	assertCallers(t, ".", "startHostChief", []string{"chief_host.go:handleAccountChiefHost", "chief_host_turns.go:restartHostChief"})
	assertCallers(t, ".", "restartHostChief", []string{"chief_host_turns.go:reconcileHostChief", "chief_host_turns.go:toolChiefRestartOnHost"})
	assertCallers(t, ".", "reconcileHostChief", []string{"chief_host_turns.go:hostChiefListing", "chief_host_turns.go:sweepHostChiefs"})
	assertCallers(t, ".", "hostChiefListing", []string{"host_dispatch_reconcile.go:HostDispatchListing"})
	assertCallers(t, ".", "RecordChiefSpawnSession", []string{"chief_host_turns.go:followHostChiefSession"})
	assertCallers(t, ".", "followHostChiefSession", []string{"chief_host_turns.go:reconcileHostChief"})
	// PR 5b: THE turn into the chief's window, from the two delivery paths
	// alone: the plugin deliverer (wired in UseExtensions, a method value) and
	// a session's question. Never the hook token's `muster chief ask` door
	// (round 0, D1): TestTheHookTokenNeverTypesIntoAHostChief.
	// And an ADMIN's "Update with an agent" put to their own chief on a host
	// (updates.go updateByChief): an admin's route on a fresh sign-in
	// (requireAdminRole, updateStartGate), muster's own fenced text, once per
	// release.
	assertCallers(t, ".", "hostChiefTurn", []string{"chief_host_turns.go:putQuestionToHostChief", "updates.go:updateByChief"})
	assertCallers(t, ".", "putQuestionToHostChief", []string{"chief_ask_tool.go:putQuestionToChief"})
	assertCallers(t, ".", "toolChiefRestartOnHost", []string{"chief_restart_tool.go:toolChiefRestart"})
	// PR 5c: the move hands a chief no longer in a container back to it.
	assertCallers(t, ".", "ensureHostChiefRow", []string{"chief_host.go:handleAccountChiefHost", "chief_host_move.go:moveChiefToHost"})
	assertCallers(t, ".", "hostChiefRunning", []string{"chief_host.go:handleAccountChiefHost", "chief_host.go:ensureHostChiefRow"})
	// Round 1: the one move of a host row, and the one shadow check (PR 5c:
	// and the move out of a container, under the same sentence).
	assertCallers(t, ".", "MoveHostRow", []string{"chief_host.go:ensureHostChiefRow"})
	assertCallers(t, ".", "shadowingChiefRefusal", []string{"chief_replace.go:replaceChief", "chief_host.go:ensureHostChiefRow", "chief_host_move.go:moveChiefToHost"})
	// PR 5c: THE move out of a container, from the Runs on form alone (behind
	// chiefHostGate), and its two irreversible steps from it alone; the one
	// delete of a host chief's row, from the confirmed replacement alone.
	assertCallers(t, ".", "moveChiefToHost", []string{"chief_host.go:handleAccountChiefHost"})
	assertCallers(t, ".", "RetireInstance", []string{"chief_host_move.go:moveChiefToHost"})
	assertCallers(t, ".", "SwapForHostRow", []string{"chief_host_move.go:moveChiefToHost"})
	assertCallers(t, ".", "DeleteHostRow", []string{"chief_host_move.go:retireHostChiefRow"})
	assertCallers(t, ".", "quiesceChief", []string{"chief_replace.go:replaceChief", "chief_host_move.go:moveChiefToHost"})
}

// TestTheChiefsTeamPageReadIsALedger: the owner's team memberships reach the
// database on an agent's or a machine's door only through
// chiefPageReadContext (authz's own ledger pins that), and that only from the
// chief's two page reads and which pages it may embed; the decision whose reads they are is made once,
// pageReadsOwners, from the page tools' dispatch and their new versions.
func TestTheChiefsTeamPageReadIsALedger(t *testing.T) {
	assertCallers(t, ".", "chiefPageReadContext", []string{"page_embeds.go:chiefEmbeddable", "page_tools.go:toolPageGet", "page_tools.go:toolPageList"})
	assertCallers(t, ".", "pageReadsOwners", []string{"page_embeds.go:pageVersionOptions", "page_tools.go:dispatchPageTool"})
}
