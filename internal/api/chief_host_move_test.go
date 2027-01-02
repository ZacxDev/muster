package api

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/stepup"
)

// ---------------------------------------------------------------------------
// THE CHIEF MOVES FROM ITS POD TO A MACHINE, AND BACK (chief_host_move.go;
// docs/design/three-components.md, "As built: PR 5c"), on a real Postgres: the
// pod chief (its provisioner's RetireInstance), its agents row, the host row
// that replaces it, and the spawn on the machine, together.
// ---------------------------------------------------------------------------

// retireProv is a provisioner whose RetireInstance records the call and, as
// agentprovision.Adapter does, keeps the row; it can fail, and it records how
// many spawns the mirror had sent when it ran (the pod must go FIRST).
type retireProv struct {
	stubProvisioner
	mu             sync.Mutex
	retired        []int64
	retireErr      error
	spawnsAtRetire []int
	spawns         func() int
	destroyed      []int64
	dispatched     chan int64
}

func (p *retireProv) RetireInstance(_ context.Context, id int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.retireErr != nil {
		return p.retireErr
	}
	p.retired = append(p.retired, id)
	p.spawnsAtRetire = append(p.spawnsAtRetire, p.spawns())
	return nil
}

func (p *retireProv) Destroy(_ context.Context, id int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.destroyed = append(p.destroyed, id)
	return errors.New("the move must never Destroy (it deletes the row outside the swap)")
}

func (p *retireProv) Dispatch(_ context.Context, id int64, kickoff bool) error {
	if kickoff && p.dispatched != nil {
		p.dispatched <- id
	}
	return nil
}

func (p *retireProv) calls() ([]int64, []int, []int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]int64(nil), p.retired...), append([]int(nil), p.spawnsAtRetire...), append([]int64(nil), p.destroyed...)
}

type moveFixture struct {
	*attnFixture
	prov  *retireProv
	m     *hostOfficerMirror
	host  *chiefpref.MemHost
	prefs *memChiefPrefs
	owner int64
	pod   agents.Agent
}

// newMoveFixture: a member whose chief runs in a pod (a provisioned row of the
// reserved name), on an install with the chief on a host offered beside the
// provisioner (Kubernetes with MUSTER_CHIEF_RUNTIME=host).
func newMoveFixture(t *testing.T) *moveFixture {
	t.Helper()
	f := &moveFixture{prov: &retireProv{dispatched: make(chan int64, 4)}, host: chiefpref.NewMemHost(), prefs: &memChiefPrefs{}}
	f.attnFixture = &attnFixture{}
	var owner int64
	f.attnFixture.connFixture = newConnFixtureWith(t, func(ext *Extensions, pool *pgxpool.Pool) {
		ext.Provisioner, ext.Kinds, ext.ChiefHost, ext.ChiefPrefs = f.prov, stubKinds{}, f.host, f.prefs
		ext.SessionLiveness = stubLiveness{}
	})
	owner = f.newMember(t)
	f.owner = owner
	f.m = newHostOfficerMirrorFor(owner)
	f.m.setHost(hostOffHost, chiefReadyHost)
	f.prov.spawns = func() int { n, _, _ := f.m.counts(); return n }
	f.srv.ext.Mirror = f.m
	f.pod = f.agentFor(t, owner, agents.ChiefNameFor(owner), ChiefDisplayName, "move-pod-chief-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM agents WHERE owner_id = $1`, owner)
	})
	return f
}

// post posts the Runs on form as the owner (the fresh sign-in is the route's,
// TestMovingTheChiefNeedsAFreshSignIn) and returns where it sent them back.
func (f *moveFixture) post(t *testing.T, move bool) string {
	t.Helper()
	form := url.Values{"host": {hostOffHost}}
	if move {
		form.Set("move", "1")
	}
	req := httptest.NewRequest(http.MethodPost, accountChiefHostPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(asUser(f.owner))
	rec := httptest.NewRecorder()
	f.srv.handleAccountChiefHost(rec, req)
	if rec.Code != http.StatusSeeOther {
		return "status " + strconv.Itoa(rec.Code) + ": " + strings.TrimSpace(rec.Body.String())
	}
	return rec.Header().Get("Location")
}

// chiefRows is every row of the owner's reserved chief name (one at most, by
// the unique name; listed so a second one would show).
func (f *moveFixture) chiefRows(t *testing.T) []agents.Agent {
	t.Helper()
	list, err := agents.NewPG(f.pool).List(asUser(f.owner))
	if err != nil {
		t.Fatal(err)
	}
	var out []agents.Agent
	for _, a := range list {
		if a.OwnerID == f.owner && (a.Name == agents.ChiefNameFor(f.owner) || strings.EqualFold(a.DisplayName, ChiefDisplayName)) {
			out = append(out, a)
		}
	}
	return out
}

// TestMovingTheChiefFromItsPodToAMachine is THE SEAM: the pod chief, its row,
// the host row and the spawn, together.
//
//  1. Without move=1 the choice is refused as before: nothing retired, the
//     pod row unchanged, nothing spawned.
//  2. The pod's teardown fails: nothing else happens — the pod row is still
//     the chief (same id, provisioned), no host row, no spawn, no record.
//  3. The move: the pod is retired ONCE, BEFORE any spawn; the owner has
//     exactly ONE chief row — the reserved name, a NEW id, on the machine, not
//     provisioned; the old id is gone; one chief-kind scratch spawn went to
//     that machine and is the record; the chief is on. Destroy was never
//     called.
//  4. A retry is idempotent: nothing retired again, no row made, no second
//     spawn (the chief is starting there).
func TestMovingTheChiefFromItsPodToAMachine(t *testing.T) {
	f := newMoveFixture(t)
	spawns := func() int { n, _, _ := f.m.counts(); return n }
	// 1.
	if back := f.post(t, false); !strings.Contains(back, "chief=hostcontainer") {
		t.Fatalf("no move=1: back to %s", back)
	}
	if r, _, _ := f.prov.calls(); len(r) != 0 || spawns() != 0 {
		t.Fatalf("a choice without move=1 retired %v / spawned %d", r, spawns())
	}
	// 2.
	f.prov.retireErr = errors.New("the cluster is unreachable")
	if back := f.post(t, true); !strings.Contains(back, "chief=movefailed") {
		t.Fatalf("a failed teardown: back to %s", back)
	}
	if rows := f.chiefRows(t); len(rows) != 1 || rows[0].ID != f.pod.ID || !rows[0].Provisioned() {
		t.Fatalf("after a failed teardown the chief rows are %+v; want the pod row %d alone", rows, f.pod.ID)
	}
	if rec, _ := f.host.HostChief(authz.System(context.Background()), f.owner); spawns() != 0 || rec != (chiefpref.HostChief{}) {
		t.Fatalf("a failed teardown spawned %d / recorded %+v", spawns(), rec)
	}
	// 3.
	f.prov.retireErr = nil
	if back := f.post(t, true); !strings.Contains(back, "chief=hostmovedin") {
		t.Fatalf("the move: back to %s", back)
	}
	select {
	case <-f.m.spawned:
	case <-time.After(5 * time.Second):
		t.Fatal("no spawn reached the machine")
	}
	retired, atRetire, destroyed := f.prov.calls()
	if len(retired) != 1 || retired[0] != f.pod.ID || atRetire[0] != 0 || len(destroyed) != 0 {
		t.Fatalf("retired %v (spawns sent when it ran: %v), destroyed %v; want the pod %d once, before any spawn, and no Destroy",
			retired, atRetire, destroyed, f.pod.ID)
	}
	rows := f.chiefRows(t)
	if len(rows) != 1 {
		t.Fatalf("the owner has %d chief rows after the move: %+v", len(rows), rows)
	}
	a := rows[0]
	if a.ID == f.pod.ID || a.Name != agents.ChiefNameFor(f.owner) || a.RunsOnHost != hostOffHost || a.Provisioned() ||
		a.Namespace != "" || agents.ResolveKind(a.Kind) != agents.KindGateway || a.DisplayName != ChiefDisplayName {
		t.Fatalf("the chief's row after the move = %+v", a)
	}
	if _, err := agents.NewPG(f.pool).Get(asUser(f.owner), f.pod.ID); err == nil {
		t.Fatal("the pod chief's row is still there")
	}
	f.m.mu.Lock()
	calls := append([]spawnCall(nil), f.m.spawns...)
	f.m.mu.Unlock()
	rec, _ := f.host.HostChief(authz.System(context.Background()), f.owner)
	if len(calls) != 1 || calls[0].host != hostOffHost || calls[0].dispatch != rec.SpawnID || rec.Host != hostOffHost || !calls[0].req.Scratch {
		t.Fatalf("spawns %+v, record %+v: want one scratch spawn on %s, the record's", calls, rec, hostOffHost)
	}
	if kind, _ := mirror.SpawnKindOf(calls[0].req.Prompt); kind != mirror.SpawnKindChief {
		t.Fatalf("the spawn is kind %q, want the chief's", kind)
	}
	if chose, on := f.prefs.get(f.owner); !chose || !on {
		t.Fatalf("after the move the chief is chose=%v on=%v", chose, on)
	}
	// The binding follows the new row: a call from the recorded window running
	// the recorded session is the chief's.
	deadline := time.Now().Add(5 * time.Second)
	for rec.Window == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		rec, _ = f.host.HostChief(authz.System(context.Background()), f.owner)
	}
	if got, ok := f.srv.hostChiefCaller(chiefHostAsMember(f.owner), hostOffHost, chiefCaller(hostOffHost, rec.Session, rec.Window)); !ok || got.ID != a.ID {
		t.Fatalf("the moved chief's window is not bound to its row: %+v %v (record %+v)", got, ok, rec)
	}
	// 4.
	if back := f.post(t, true); !strings.Contains(back, "chief=hostrunning") && !strings.Contains(back, "chief=hostsaved") {
		t.Fatalf("a retry: back to %s", back)
	}
	if r, _, _ := f.prov.calls(); len(r) != 1 {
		t.Fatalf("a retry retired again: %v", r)
	}
	if rows := f.chiefRows(t); len(rows) != 1 || rows[0].ID != a.ID {
		t.Fatalf("a retry changed the chief rows: %+v", rows)
	}
}

// chiefHostAsMember is a member's context on the mirror door (chiefHostAs
// gives user 1 the admin role; a fixture's member is a member).
func chiefHostAsMember(owner int64) context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: owner, Role: authz.RoleMember, Via: authz.ViaMirrorHost})
}

// TestAMoveIsRefusedWhileATurnIsInFlight: the chief's session claim held by a
// delivery refuses the move with nothing retired and the pod row kept.
func TestAMoveIsRefusedWhileATurnIsInFlight(t *testing.T) {
	f := newMoveFixture(t)
	if won, err := f.srv.ext.Agents.ClaimKickoff(asUser(f.owner), f.pod.ID, "plugin-delivery/test", time.Minute); err != nil || !won {
		t.Fatalf("hold the claim: %v %v", won, err)
	}
	if back := f.post(t, true); !strings.Contains(back, "chief=movebusy") {
		t.Fatalf("a turn in flight: back to %s", back)
	}
	if r, _, _ := f.prov.calls(); len(r) != 0 {
		t.Fatalf("a busy chief was retired: %v", r)
	}
	if rows := f.chiefRows(t); len(rows) != 1 || rows[0].ID != f.pod.ID {
		t.Fatalf("a busy move changed the rows: %+v", rows)
	}
}

// TestMovingTheChiefNeedsAFreshSignIn: the move is the Runs on form's own
// route, so it is behind the same step-up gate as choosing a machine: a stale
// sign-in with move=1 retires nothing and spawns nothing.
func TestMovingTheChiefNeedsAFreshSignIn(t *testing.T) {
	r := newHostChiefRig(t)
	prov := &retireProv{spawns: func() int { n, _, _ := r.m.counts(); return n }}
	r.s.ext.Provisioner = prov
	r.rows.rows = append(r.rows.rows, agents.Agent{ID: 81, Name: agents.ChiefName, DisplayName: ChiefDisplayName, OwnerID: chiefHostOwner, Namespace: "ns-chief"})
	w := do(r.s.Handler(), http.MethodPost, accountChiefHostPath, url.Values{"host": {hostOffHost}, "move": {"1"}},
		passwordCookie(r.s, time.Now().Add(-stepup.Window()-time.Minute)))
	if w.Code != http.StatusForbidden || w.Header().Get("X-Muster-Step-Up") == "" {
		t.Fatalf("stale: %d; want 403 with the step-up header", w.Code)
	}
	if got, _, _ := prov.calls(); len(got) != 0 {
		t.Fatalf("a stale sign-in retired %v", got)
	}
	if n, _, _ := r.m.counts(); n != 0 {
		t.Fatal("a stale sign-in spawned")
	}
}

// TestTheAccountPageOffersTheMoveAndSaysWhatItDoes: with a chief in a
// container, Runs on says so, says what moving it does to its conversation
// BEFORE the owner confirms, and its form carries move=1 with its own button;
// with no chief there, the form is the plain choice. Both say what the
// machine's user can reach.
func TestTheAccountPageOffersTheMoveAndSaysWhatItDoes(t *testing.T) {
	page := func(r *hostChiefRig) string {
		req := httptest.NewRequest(http.MethodGet, accountPath, nil)
		req = req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: chiefHostOwner, Role: authz.RoleAdmin, Via: authz.ViaSession}))
		return r.s.accountChiefHostBlock(req, chiefHostOwner)
	}
	r := newHostChiefRig(t)
	plain := page(r)
	if strings.Contains(plain, `name="move"`) || !strings.Contains(plain, "Start the chief there") {
		t.Fatalf("no container chief: the block offers a move:\n%s", plain)
	}
	r.s.ext.Provisioner = &retireProv{spawns: func() int { return 0 }}
	r.rows.rows = append(r.rows.rows, agents.Agent{ID: 82, Name: agents.ChiefName, DisplayName: ChiefDisplayName, OwnerID: chiefHostOwner, Namespace: "ns-chief"})
	got := page(r)
	for _, want := range []string{`data-state="container"`, html.EscapeString(ChiefHostMoveNote), `<input type="hidden" name="move" value="1">`,
		"Move the chief there", "its chat history in muster is deleted"} {
		if !strings.Contains(got, want) {
			t.Errorf("the block with a container chief lacks %q", want)
		}
	}
	if strings.Index(got, html.EscapeString(ChiefHostMoveNote)) > strings.Index(got, `id="chief-host-form"`) {
		t.Error("what the move does is said after the form, not before it")
	}
	for _, b := range []string{plain, got} {
		if !strings.Contains(b, html.EscapeString(ChiefHostReach)) || !strings.Contains(b, "think about what its user can reach") {
			t.Errorf("the block does not say what the machine's user can reach:\n%s", b)
		}
	}
	// A provisioner that cannot retire: said, and no form.
	r.s.ext.Provisioner = stubProvisioner{}
	if got := page(r); strings.Contains(got, `id="chief-host-form"`) || !strings.Contains(got, "cannot move it") {
		t.Fatalf("a provisioner that cannot retire still offers the move:\n%s", got)
	}
}

// TestReplacingAChiefOnAMachineMakesAPodChief (machine → pod, on a real
// Postgres): after the move, the confirmed replacement deletes the HOST row
// (never through the provisioner, which refuses a host row, and never "keeps"
// it as if it were the pod chief asked for), creates a provisioned chief of
// the same name and dispatches it, and closes the old chief's window on the
// machine, which is then bound to nothing.
func TestReplacingAChiefOnAMachineMakesAPodChief(t *testing.T) {
	f := newMoveFixture(t)
	if back := f.post(t, true); !strings.Contains(back, "chief=hostmovedin") {
		t.Fatalf("the move: back to %s", back)
	}
	<-f.m.spawned
	var rec chiefpref.HostChief
	deadline := time.Now().Add(5 * time.Second)
	for rec.Window == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		rec, _ = f.host.HostChief(authz.System(context.Background()), f.owner)
	}
	f.m.list(hostOffHost, mirror.Window{ID: rec.Window, Session: mirror.AgentSpawnSession, Dispatch: rec.SpawnID, Claude: true, ClaudeSession: rec.Session})
	host := f.chiefRows(t)[0]
	code, out := f.srv.replaceChief(asUser(f.owner), f.owner, chiefReplaceRequest{Confirm: agents.ChiefNameFor(f.owner)})
	if code != http.StatusOK || out["created"] != true {
		t.Fatalf("replace the chief on a machine: %d %v; want 200, created", code, out)
	}
	select {
	case <-f.prov.dispatched:
	case <-time.After(10 * time.Second):
		t.Fatal("the pod chief was never dispatched")
	}
	rows := f.chiefRows(t)
	if len(rows) != 1 || rows[0].ID == host.ID || !rows[0].Provisioned() || rows[0].Name != agents.ChiefNameFor(f.owner) {
		t.Fatalf("after the replacement the chief rows are %+v; want one provisioned row, not %d", rows, host.ID)
	}
	if _, _, destroyed := f.prov.calls(); len(destroyed) != 0 {
		t.Fatalf("the host row went through the provisioner's Destroy: %v", destroyed)
	}
	if _, closes, _ := f.m.counts(); closes != 1 {
		t.Fatalf("%d windows closed on the machine, want the old chief's", closes)
	}
	if _, ok := f.srv.hostChiefCaller(chiefHostAsMember(f.owner), hostOffHost, chiefCaller(hostOffHost, rec.Session, rec.Window)); ok {
		t.Fatal("the old chief's window is still bound to a chief")
	}
}

// TestAChiefLeftOnAMachineIsSaidAndNotTurnedOn (MUSTER_CHIEF_RUNTIME unset or
// none beside a provisioner, after it was host): Account → Chief says the
// chief on the machine is not the chief now and how to get one back, and
// turning it on stores nothing (it would be a switch over nothing).
func TestAChiefLeftOnAMachineIsSaidAndNotTurnedOn(t *testing.T) {
	r := newHostChiefRig(t)
	r.s.ext.ChiefHost = nil
	r.s.ext.Provisioner = stubProvisioner{}
	r.rows.rows = append(r.rows.rows, agents.Agent{ID: 83, Name: agents.ChiefName, DisplayName: ChiefDisplayName, OwnerID: chiefHostOwner, RunsOnHost: hostOffHost})
	as := func(req *http.Request) *http.Request {
		return req.WithContext(authz.WithPrincipal(req.Context(), authz.Principal{UserID: chiefHostOwner, Role: authz.RoleAdmin, Via: authz.ViaSession}))
	}
	req := as(httptest.NewRequest(http.MethodPost, accountChiefPath, strings.NewReader(url.Values{"on": {"1"}}.Encode())))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	r.s.handleAccountChief(w, req)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "chief=hostoff") {
		t.Fatalf("turn on a chief left on a machine: %d %s", w.Code, w.Header().Get("Location"))
	}
	if chose, _ := r.prefs.get(chiefHostOwner); chose {
		t.Fatal("the switch was stored over a chief that cannot run")
	}
	page := r.s.accountChiefSection(as(httptest.NewRequest(http.MethodGet, accountPath+"?chief=hostoff", nil)))
	for _, want := range []string{`data-state="hostoff"`, html.EscapeString(ChiefHostOffState(hostOffHost)), "muster chief replace", "Nothing was changed"} {
		if !strings.Contains(page, html.EscapeString(want)) && !strings.Contains(page, want) {
			t.Errorf("the Chief section lacks %q:\n%s", want, page)
		}
	}
	// Control: with the chief on a host offered, the same row is the chief.
	r.s.ext.ChiefHost = r.host
	if page := r.s.accountChiefSection(as(httptest.NewRequest(http.MethodGet, accountPath, nil))); strings.Contains(page, `data-state="hostoff"`) {
		t.Fatal("with the chief on a host offered, its row reads as left behind")
	}
}

// SwapForHostRow is agents.PGStore.SwapForHostRow's rule over the rig's rows.
func (s chiefHostAgents) SwapForHostRow(_ context.Context, id int64, a agents.Agent) (agents.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rows {
		if s.rows[i].ID == id && s.rows[i].Name == a.Name && s.rows[i].OwnerID == a.OwnerID && s.rows[i].Provisioned() && a.RunsOnHost != "" {
			a.ID = id + 1000
			s.rows[i] = a
			return a, nil
		}
	}
	return agents.Agent{}, agents.ErrSwapGone
}

// waitHostChief polls the spawn record (as the system) until ok accepts it, or
// fails the test after five seconds.
func waitHostChief(t *testing.T, st chiefpref.HostStore, owner int64, ok func(chiefpref.HostChief) bool) chiefpref.HostChief {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec, err := st.HostChief(authz.System(context.Background()), owner)
		if err == nil && ok(rec) {
			return rec
		}
		if time.Now().After(deadline) {
			t.Fatalf("the spawn record never settled: %+v %v", rec, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestAChiefReplacedOffAMachineIsStartedAfreshWhenMovedBack (PR 5c round 1,
// F1; the spawn record on a real Postgres): machine → pod → machine, with the
// old chief's window NOT closed by the replacement (its machine does not
// advertise agent-close) and still listed. The replacement forgets the spawn
// record (no machine, no spawn), so moving the pod chief back to that machine
// is a move — not "already running there", which would have removed the pod
// and started nothing — and a NEW spawn is the record: the old window is bound
// to nothing, the new one is the chief.
func TestAChiefReplacedOffAMachineIsStartedAfreshWhenMovedBack(t *testing.T) {
	f := newMoveFixture(t)
	st := chiefpref.NewPG(f.pool)
	f.srv.ext.ChiefHost = st
	spawns := func() int { n, _, _ := f.m.counts(); return n }
	if back := f.post(t, true); !strings.Contains(back, "chief=hostmovedin") {
		t.Fatalf("the first move: back to %s", back)
	}
	<-f.m.spawned
	old := waitHostChief(t, st, f.owner, func(r chiefpref.HostChief) bool { return r.Window != "" })
	f.m.list(hostOffHost, mirror.Window{ID: old.Window, Session: mirror.AgentSpawnSession, Dispatch: old.SpawnID, Claude: true, ClaudeSession: old.Session})
	f.m.setHost(hostOffHost, func(v *mirror.HostView) { v.AgentClose = false })

	code, out := f.srv.replaceChief(asUser(f.owner), f.owner, chiefReplaceRequest{Confirm: agents.ChiefNameFor(f.owner)})
	if code != http.StatusOK || out["created"] != true {
		t.Fatalf("replace the chief on a machine: %d %v", code, out)
	}
	select {
	case <-f.prov.dispatched:
	case <-time.After(10 * time.Second):
		t.Fatal("the pod chief was never dispatched")
	}
	if _, closes, _ := f.m.counts(); closes != 0 {
		t.Fatalf("%d windows closed: the scenario needs the old window left open", closes)
	}
	if rec, err := st.HostChief(authz.System(context.Background()), f.owner); err != nil || rec != (chiefpref.HostChief{}) {
		t.Fatalf("after the replacement the spawn record is %+v %v; want it forgotten", rec, err)
	}
	rows := f.chiefRows(t)
	if len(rows) != 1 || !rows[0].Provisioned() {
		t.Fatalf("after the replacement the chief rows are %+v; want one pod chief", rows)
	}
	pod2 := rows[0]

	// Back to the machine, the old window still listed there.
	if back := f.post(t, true); !strings.Contains(back, "chief=hostmovedin") {
		t.Fatalf("moving the pod chief back: back to %s; want hostmovedin (a fresh spawn), not the old window read as running", back)
	}
	select {
	case <-f.m.spawned:
	case <-time.After(5 * time.Second):
		t.Fatal("moving back sent no spawn")
	}
	if n := spawns(); n != 2 {
		t.Fatalf("%d spawns after moving back, want 2 (one per move)", n)
	}
	if retired, _, _ := f.prov.calls(); len(retired) != 2 || retired[1] != pod2.ID {
		t.Fatalf("retired %v; want the second pod %d last", retired, pod2.ID)
	}
	rows = f.chiefRows(t)
	if len(rows) != 1 || rows[0].RunsOnHost != hostOffHost || rows[0].Provisioned() {
		t.Fatalf("after moving back the chief rows are %+v; want one host row on %s", rows, hostOffHost)
	}
	cur := waitHostChief(t, st, f.owner, func(r chiefpref.HostChief) bool { return r.Window != "" })
	if cur.SpawnID == old.SpawnID || cur.Window == old.Window || cur.Host != hostOffHost {
		t.Fatalf("the record after moving back is %+v; want a new spawn, not the old one %+v", cur, old)
	}
	if _, ok := f.srv.hostChiefCaller(chiefHostAsMember(f.owner), hostOffHost, chiefCaller(hostOffHost, old.Session, old.Window)); ok {
		t.Fatal("the old chief's window is bound as the chief again")
	}
	if got, ok := f.srv.hostChiefCaller(chiefHostAsMember(f.owner), hostOffHost, chiefCaller(hostOffHost, cur.Session, cur.Window)); !ok || got.ID != rows[0].ID {
		t.Fatalf("the new window is not the chief: %+v %v", got, ok)
	}
}

// TestAMoveIgnoresASpawnRecordLeftByAnEarlierRow (PR 5c round 1, F1's second
// half; on a real Postgres): a pod chief, and a spawn record on the machine
// from an earlier host row whose window is still listed (a record written
// before replacing forgot it, or one whose forgetting failed). Moving the pod
// chief there forgets that record after the swap, so the move starts the chief
// (hostmovedin, one new spawn) and the earlier window is bound to nothing.
func TestAMoveIgnoresASpawnRecordLeftByAnEarlierRow(t *testing.T) {
	f := newMoveFixture(t)
	st := chiefpref.NewPG(f.pool)
	f.srv.ext.ChiefHost = st
	stale, err := st.BeginChiefSpawn(asUser(f.owner), f.owner, hostOffHost, "claude")
	if err != nil {
		t.Fatal(err)
	}
	const staleWindow = "@5"
	if ok, err := st.RecordChiefSpawnWindow(asUser(f.owner), f.owner, stale.SpawnID, hostOffHost, staleWindow, hostOffSess); err != nil || !ok {
		t.Fatalf("record the stale window: %v %v", ok, err)
	}
	f.m.list(hostOffHost, mirror.Window{ID: staleWindow, Session: mirror.AgentSpawnSession, Dispatch: stale.SpawnID, Claude: true, ClaudeSession: hostOffSess})
	if back := f.post(t, true); !strings.Contains(back, "chief=hostmovedin") {
		t.Fatalf("the move over a stale record: back to %s; want hostmovedin", back)
	}
	select {
	case <-f.m.spawned:
	case <-time.After(5 * time.Second):
		t.Fatal("the move sent no spawn")
	}
	cur := waitHostChief(t, st, f.owner, func(r chiefpref.HostChief) bool { return r.Window != "" })
	if cur.SpawnID == stale.SpawnID || cur.Window == staleWindow {
		t.Fatalf("the record after the move is %+v; want a new spawn, not the stale %d", cur, stale.SpawnID)
	}
	if _, ok := f.srv.hostChiefCaller(chiefHostAsMember(f.owner), hostOffHost, chiefCaller(hostOffHost, hostOffSess, staleWindow)); ok {
		t.Fatal("the stale window is bound as the chief")
	}
}

// TestAReplacementWhileTheHostChiefStartsForgetsItsSpawn (PR 5c round 1, the
// same family as F1; the spawn record on a real Postgres): the machine has not
// answered the chief's spawn when the chief is replaced by a pod. The record
// is forgotten, so the spawn's late reply records nothing (it would otherwise
// name a window as the chief's on that machine) and the window it names is
// closed, as any replaced spawn's is.
func TestAReplacementWhileTheHostChiefStartsForgetsItsSpawn(t *testing.T) {
	f := newMoveFixture(t)
	st := chiefpref.NewPG(f.pool)
	f.srv.ext.ChiefHost = st
	f.m.mu.Lock()
	f.m.spawnErr = mirror.ErrSpawnUnconfirmed
	f.m.mu.Unlock()
	if back := f.post(t, true); !strings.Contains(back, "chief=hostmovedin") {
		t.Fatalf("the move: back to %s", back)
	}
	<-f.m.spawned
	pending := waitHostChief(t, st, f.owner, func(r chiefpref.HostChief) bool { return r.SpawnID > 0 })
	if pending.Window != "" {
		t.Fatalf("the spawn is answered already: %+v", pending)
	}
	code, out := f.srv.replaceChief(asUser(f.owner), f.owner, chiefReplaceRequest{Confirm: agents.ChiefNameFor(f.owner)})
	if code != http.StatusOK || out["created"] != true {
		t.Fatalf("replace the starting chief: %d %v", code, out)
	}
	if rec, err := st.HostChief(authz.System(context.Background()), f.owner); err != nil || rec != (chiefpref.HostChief{}) {
		t.Fatalf("after the replacement the spawn record is %+v %v; want it forgotten", rec, err)
	}
	late := mirror.AgentSpawned{Session: mirror.AgentSpawnSession, Window: "@" + strconv.FormatInt(pending.SpawnID+31, 10), AgentSession: hostOffSess}
	if !f.srv.applyChiefSpawnReply(context.Background(), f.owner, hostOffHost, mirror.Msg{Type: mirror.TypeAgentSpawned, Dispatch: pending.SpawnID, Spawned: &late}) {
		t.Fatal("the late reply was not taken as the chief's replaced spawn")
	}
	if rec, _ := st.HostChief(authz.System(context.Background()), f.owner); rec != (chiefpref.HostChief{}) {
		t.Fatalf("the late reply wrote the record: %+v", rec)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.m.mu.Lock()
		closes := append([]mirror.AgentCloseReq(nil), f.m.closes...)
		f.m.mu.Unlock()
		if len(closes) == 1 && closes[0].Window == late.Window {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("closes %+v; want the late reply's window %s closed", closes, late.Window)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
