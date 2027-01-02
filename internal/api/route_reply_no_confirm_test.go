package api

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/users"
)

// THE OWNER'S "LET SESSIONS ANSWER ROUTED REQUESTS WITHOUT CONFIRMING" SWITCH,
// at the step-up gate's one predicate (host_stepup.go routeReplySpared), with
// no database: each case reaches rule 2 (hostOfficers true, so rule 1 — the
// machine only starts agents and runs none — never applies) and differs from
// the sparing case in exactly one fact. The same rule through the real
// server and Postgres is route_reply_no_confirm_pg_test.go.

// The rig's caller: a mirrored session on a host. Every fixture value is
// distinct from every other and from the constants the code names.
const (
	spareOwner = int64(4217)
	spareHost  = "kestrel-host"
	spareSID   = "6a1d0c3e-5b7f-4e2a-9c81-d4f0b2a7e913"
	spareOther = "0b9e7d21-3c4a-4f5b-8e6d-1a2b3c4d5e6f"
)

// The rig's routes, each sent to spareSID on spareHost unless said otherwise.
var (
	spareReq    = plugins.Route{RouteID: "rt_aaaaaaaaaaaaaaaaaaaaaa01", RequestMessageID: 9101}
	spareOneWay = plugins.Route{RouteID: "rt_aaaaaaaaaaaaaaaaaaaaaa02", MessageID: 9102, OneWay: true}
	spareTask   = plugins.Route{RouteID: "rt_aaaaaaaaaaaaaaaaaaaaaa03", TaskID: 9103}
	spareRef    = plugins.Route{RouteID: "rt_aaaaaaaaaaaaaaaaaaaaaa04", TaskID: 9104}
	spareMsg    = plugins.Route{RouteID: "rt_aaaaaaaaaaaaaaaaaaaaaa05", MessageID: 9105}
	spareElse   = plugins.Route{RouteID: "rt_aaaaaaaaaaaaaaaaaaaaaa06", RequestMessageID: 9106}
	spareFar    = plugins.Route{RouteID: "rt_aaaaaaaaaaaaaaaaaaaaaa07", RequestMessageID: 9107}
	// A task route whose task cannot be read (deleted): the card is filed.
	spareGone = plugins.Route{RouteID: "rt_aaaaaaaaaaaaaaaaaaaaaa08", TaskID: 9108}
	// A request route already answered: no longer waiting.
	spareDone = plugins.Route{RouteID: "rt_aaaaaaaaaaaaaaaaaaaaaa09", RequestMessageID: 9109}
)

// spareRoutes is a plugins.RouteStore serving Route by id.
type spareRoutes struct {
	plugins.RouteStore
	m map[string]plugins.Route
}

func (s spareRoutes) Route(_ context.Context, id string) (plugins.Route, error) {
	if r, ok := s.m[id]; ok {
		return r, nil
	}
	return plugins.Route{}, plugins.ErrRouteNotFound
}

// spareNotes serves Get: 9103 a local task, 9104 a reference (synced from a
// tracker), anything else missing.
type spareNotes struct{ notes.Store }

func (spareNotes) Get(_ context.Context, id int64) (notes.Note, error) {
	switch id {
	case 9103:
		return notes.Note{ID: id, Title: "local"}, nil
	case 9104:
		return notes.Note{ID: id, Title: "synced", Ref: &notes.Reference{Key: "tracker:KEY-12", PluginID: 77}}, nil
	}
	return notes.Note{}, errors.New("no such task")
}

// spareAuditRow is one audit_log row the rig's users store took.
type spareAuditRow struct {
	by             users.Actor
	action, object string
	detail         map[string]any
}

// spareAudit is a users.Store whose Audit records its rows (or fails).
type spareAudit struct {
	users.Store
	rows *[]spareAuditRow
	fail bool
}

// Account answers a person (the officer machinery reads its owner's).
func (spareAudit) Account(context.Context, int64) (users.Account, error) {
	return users.Account{Role: authz.RoleAdmin}, nil
}

func (a spareAudit) Audit(_ context.Context, by users.Actor, action, object string, detail map[string]any) error {
	if a.fail {
		return errors.New("audit store down")
	}
	*a.rows = append(*a.rows, spareAuditRow{by: by, action: action, object: object, detail: detail})
	return nil
}

// alwaysOnRoutedPrefs reads the switch ON for every owner, a team included:
// the store's own team rule taken away, so the gate's alone is tested.
type alwaysOnRoutedPrefs struct{ *memNotifyPrefs }

func (alwaysOnRoutedPrefs) RouteReplyNoConfirm(context.Context, int64) (bool, error) {
	return true, nil
}

type spareRig struct {
	s     *Server
	prefs *memNotifyPrefs
	rows  *[]spareAuditRow
	ctx   context.Context
}

func newSpareRig(t *testing.T) *spareRig {
	t.Helper()
	to := func(r plugins.Route, sid, host string) plugins.Route {
		r.TargetKind, r.TargetKey, r.TargetHost, r.State = plugins.RouteTargetMirror, sid, host, plugins.RouteRouted
		return r
	}
	m := map[string]plugins.Route{}
	for _, r := range []plugins.Route{spareReq, spareOneWay, spareTask, spareRef, spareMsg, spareGone} {
		m[r.RouteID] = to(r, spareSID, spareHost)
	}
	m[spareElse.RouteID] = to(spareElse, spareOther, spareHost)
	m[spareFar.RouteID] = to(spareFar, spareSID, "other-host")
	done := to(spareDone, spareSID, spareHost)
	done.State = plugins.RouteAnswered
	m[spareDone.RouteID] = done
	rows := &[]spareAuditRow{}
	prefs := &memNotifyPrefs{}
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Routes: spareRoutes{m: m}, Routing: &Routing{}, NotifyPrefs: prefs, Notes: spareNotes{},
		Users: spareAudit{rows: rows}})
	return &spareRig{s: s, prefs: prefs, rows: rows,
		ctx: authz.WithPrincipal(context.Background(), authz.Principal{UserID: spareOwner, Role: authz.RoleMember, Via: authz.ViaMirrorHost})}
}

func spareCaller(sid string) toolCaller {
	return toolCaller{asker: attention.Asker{MirrorHost: spareHost, MirrorSession: sid}, mirrorWindow: "@7"}
}

func spareArgs(r plugins.Route) string {
	return `{"route_id":"` + r.RouteID + `","body":"Done: the export is fixed."}`
}

// spared calls the predicate as c, on a machine with a host officer.
func (r *spareRig) spared(c toolCaller, rt plugins.Route) bool {
	return r.s.routeReplySpared(r.ctx, c, spareArgs(rt), true) == routeSparedBySwitch
}

// TestTheSwitchSparesAnInternalReplyAndAuditsIt: with the switch at its
// default (no choice made: on), a reply to a request route, a one-way route
// and a local task route from the session and host it was routed to files no
// card on a host officer's machine — and each writes exactly one audit row
// naming the owner, the route, its destination kind and the switch.
func TestTheSwitchSparesAnInternalReplyAndAuditsIt(t *testing.T) {
	r := newSpareRig(t)
	for _, c := range []struct {
		rt   plugins.Route
		dest string
	}{{spareReq, "request"}, {spareOneWay, "one_way"}, {spareTask, "task"}} {
		before := len(*r.rows)
		if !r.spared(spareCaller(spareSID), c.rt) {
			t.Fatalf("%s (%s): carded, want it spared by the switch", c.rt.RouteID, c.dest)
		}
		if len(*r.rows) != before+1 {
			t.Fatalf("%s: %d audit row(s) written, want 1", c.rt.RouteID, len(*r.rows)-before)
		}
		row := (*r.rows)[len(*r.rows)-1]
		if row.action != "stepup.route_reply_auto_confirmed" || row.object != "route:"+c.rt.RouteID ||
			row.by.UserID != spareOwner || row.by.Via != authz.ViaMirrorHost {
			t.Errorf("%s: audit row %+v", c.rt.RouteID, row)
		}
		if row.detail["destination"] != c.dest || row.detail["route_id"] != c.rt.RouteID || row.detail["allowed_by"] != "route_reply_no_confirm" ||
			row.detail["tool"] != "route_reply" || row.detail["host"] != spareHost || row.detail["session"] != spareSID {
			t.Errorf("%s: audit detail %v", c.rt.RouteID, row.detail)
		}
		if tid, ok := row.detail["task_id"]; ok != c.rt.IsTask() || (ok && tid != c.rt.TaskID) {
			t.Errorf("%s: audit task_id %v (present %v)", c.rt.RouteID, tid, ok)
		}
	}
}

// TestTheSwitchOffCardsTheReply: the owner turned it off — the same request
// reply is carded, and nothing is audited. Turned back on, it is spared
// (the control, through the same call).
func TestTheSwitchOffCardsTheReply(t *testing.T) {
	r := newSpareRig(t)
	ownerCtx := r.ctx
	if err := r.prefs.SetRouteReplyNoConfirm(ownerCtx, spareOwner, false); err != nil {
		t.Fatal(err)
	}
	for _, rt := range []plugins.Route{spareReq, spareOneWay, spareTask} {
		if r.spared(spareCaller(spareSID), rt) {
			t.Fatalf("%s with the switch off: spared, want the card", rt.RouteID)
		}
	}
	if len(*r.rows) != 0 {
		t.Fatalf("the switch off wrote %d audit row(s)", len(*r.rows))
	}
	if err := r.prefs.SetRouteReplyNoConfirm(ownerCtx, spareOwner, true); err != nil {
		t.Fatal(err)
	}
	if !r.spared(spareCaller(spareSID), spareReq) {
		t.Fatal("control: turned back on, the request reply is carded")
	}
}

// TestTheSwitchNeverSparesWhatLeavesMusterOrAnotherCaller: with the switch
// on, each of these is still carded, and audits nothing — a reference task's
// route (its comment goes to the tracker), an outside sender's plugin message,
// a task that cannot be read, a remote caller, a route sent to another
// session of the host, a route sent to another host, an invalid route id, and
// with no audit store able to record the skip.
func TestTheSwitchNeverSparesWhatLeavesMusterOrAnotherCaller(t *testing.T) {
	r := newSpareRig(t)
	remote := spareCaller(spareSID)
	remote.remote = true
	// A caller that is not the session it names is spared by no rule: not the switch,
	// not "no agent runs here", not a session's own route.
	unproven := spareCaller(spareSID)
	unproven.unproven = true
	session := r.s.ext.Routes.(spareRoutes).m[spareReq.RouteID]
	session.RouteID = "rt_" + strings.Repeat("5e", 12)
	session.FromSession = "mirror:x"
	r.s.ext.Routes.(spareRoutes).m[session.RouteID] = session
	for _, officers := range []bool{true, false} {
		for what, rt := range map[string]plugins.Route{"a request": spareReq, "a session's route": session} {
			if got := r.s.routeReplySpared(r.ctx, unproven, spareArgs(rt), officers); got != routeCarded {
				t.Errorf("an unproven caller, %s, officers %v: %v, want the card", what, officers, got)
			}
		}
	}
	if got := r.s.routeReplySpared(r.ctx, spareCaller(spareSID), spareArgs(session), true); got != routeSparedSessionRoute {
		t.Errorf("CONTROL: a session's own route: %v", got)
	}
	if got := r.s.routeReplySpared(r.ctx, spareCaller(spareSID), spareArgs(spareReq), false); got != routeSparedNoAgentRunning {
		t.Errorf("CONTROL: no agent running: %v", got)
	}
	for _, c := range []struct {
		what string
		c    toolCaller
		rt   plugins.Route
	}{
		{"a reference task", spareCaller(spareSID), spareRef},
		{"an outside sender's message", spareCaller(spareSID), spareMsg},
		{"an unreadable task", spareCaller(spareSID), spareGone},
		{"a remote caller", remote, spareReq},
		{"another session's route", spareCaller(spareSID), spareElse},
		{"the routed session naming another session", spareCaller(spareOther), spareReq},
		{"a route sent to another host", spareCaller(spareSID), spareFar},
		{"an invalid route id", spareCaller(spareSID), plugins.Route{RouteID: "rt_" + strings.Repeat("0", 32)}},
		{"a route no longer waiting", spareCaller(spareSID), spareDone},
	} {
		if r.spared(c.c, c.rt) {
			t.Errorf("%s: spared, want the card", c.what)
		}
	}
	if len(*r.rows) != 0 {
		t.Fatalf("a carded reply wrote %d audit row(s)", len(*r.rows))
	}
	// Control: the same rig spares the request route from its own session.
	if !r.spared(spareCaller(spareSID), spareReq) {
		t.Fatal("control: the request route from its own session is carded")
	}
	// An audit store that cannot record the skip: the card is filed.
	rows := &[]spareAuditRow{}
	r.s.ext.Users = spareAudit{rows: rows, fail: true}
	if r.spared(spareCaller(spareSID), spareReq) {
		t.Fatal("a skip whose audit row could not be written was made")
	}
	r.s.ext.Users = nil
	if r.spared(spareCaller(spareSID), spareReq) {
		t.Fatal("a skip with no audit store was made")
	}
}

// TestTheSwitchIsNeverOnForATeam: a team principal is carded even with a
// store that reads the switch ON for everyone (the store's own team rule
// taken away), while a person through the same store is spared (control).
//
// ⚠ THE DIRECT-CALL HALF IS AN INVARIANT GUARD, not regression coverage of a
// reachable path: through the mirror door a team host never reaches the
// step-up gate with route_reply (teamHostTools refuses every owner-authority
// tool to a team token first), so routeReplyNoConfirmOn's ownerIsTeam check
// is unreachable there today. It pins that the switch stays off for a team if
// that filter ever changes. The store's own rule (the second half) is the
// notifypref Postgres test's too.
func TestTheSwitchIsNeverOnForATeam(t *testing.T) {
	r := newSpareRig(t)
	r.s.ext.NotifyPrefs = alwaysOnRoutedPrefs{r.prefs}
	team := authz.WithPrincipal(context.Background(), authz.Principal{UserID: spareOwner, Team: true, Role: authz.RoleMember, Via: authz.ViaMirrorHost})
	if r.s.routeReplySpared(team, spareCaller(spareSID), spareArgs(spareReq), true) != routeCarded {
		t.Fatal("a team's route_reply was spared")
	}
	if len(*r.rows) != 0 {
		t.Fatalf("a team's carded reply wrote %d audit row(s)", len(*r.rows))
	}
	if !r.spared(spareCaller(spareSID), spareReq) {
		t.Fatal("control: a person through the same store is carded")
	}
	// And the store's own rule alone: a team owner with the default (no row).
	r.s.ext.NotifyPrefs = &memNotifyPrefs{teams: map[int64]bool{spareOwner: true}}
	if r.spared(spareCaller(spareSID), spareReq) {
		t.Fatal("an owner the store knows as a team was spared")
	}
}

// TestTheGateSparesOnlyRouteReply: through hostStepUpGate on a machine that
// starts agents (a marked host token), with the switch on, route_reply to the
// session's own request route is not the gate's (no card), while another
// gated tool from the same caller, with the same arguments, is.
func TestTheGateSparesOnlyRouteReply(t *testing.T) {
	r := newSpareRig(t)
	marked := time.Now()
	ctx := context.WithValue(r.ctx, mirrorHostCtxKey{}, mirror.Token{ID: 31, OwnerID: spareOwner, Host: spareHost, SpawnedAt: &marked})
	c := spareCaller(spareSID)
	if out, gated := r.s.hostStepUpGate(ctx, spareHost, c, routeReplyToolName, spareArgs(spareReq)); gated {
		t.Fatalf("route_reply to its own request on a covered machine: gated %s", out)
	}
	if out, gated := r.s.hostStepUpGate(ctx, spareHost, c, pluginDraftDecideTool, spareArgs(spareReq)); !gated {
		t.Fatalf("another gated tool from the same caller: not gated (%s)", out)
	}
	if out, gated := r.s.hostStepUpGate(ctx, spareHost, c, routeReplyToolName, spareArgs(spareMsg)); gated {
		// Rule 1 (no agent muster started runs there: this rig has no
		// host-dispatch store) spares any destination, as before.
		t.Fatalf("rule 1 no longer spares a plugin message reply on a machine that runs no spawned agent: %s", out)
	}
}

// answerRecorder is spareRoutes whose AnswerRoute records whether the answer
// came marked as one no card confirmed (plugins.AnswerUnconfirmed), then
// refuses it as missing (nothing further is exercised).
type answerRecorder struct {
	spareRoutes
	marked *[]bool
}

func (a answerRecorder) AnswerRoute(ctx context.Context, _ string, _ string) (plugins.Route, bool, error) {
	*a.marked = append(*a.marked, plugins.AnswerUnconfirmed(ctx))
	return plugins.Route{}, false, plugins.ErrRouteNotFound
}

// TestOnAHostOfficerMachineTheSwitchSparesOnlyAnInternalReply: through
// hostStepUpGate on a machine that RUNS A HOST OFFICER (newHostOfficerRig: no
// host-dispatch store, so rule 1 would spare anything it were asked about),
// with the switch at its default:
//   - a reply to an outside sender's plugin message route bound to the
//     calling session IS carded (with no attention store: the card's refusal
//     naming the web UI), and audits nothing;
//   - a reply to that session's own request route is spared by the switch:
//     the gate runs the tool itself, the answer reaches the store MARKED as
//     unconfirmed, and one audit row is written.
//
// 🔴 RED if the gate's call site passes hostOfficers false (rule 1 then spares
// the message reply on this machine).
func TestOnAHostOfficerMachineTheSwitchSparesOnlyAnInternalReply(t *testing.T) {
	r := newHostOfficerRig(t, false)
	const sid = "3c2b1a09-8f7e-4d6c-b5a4-938271605f4e"
	at := func(rt plugins.Route) plugins.Route {
		rt.TargetKind, rt.TargetKey, rt.TargetHost, rt.State = plugins.RouteTargetMirror, sid, hostOffHost, plugins.RouteRouted
		return rt
	}
	marked := &[]bool{}
	rows := &[]spareAuditRow{}
	r.s.ext.Routes = answerRecorder{spareRoutes: spareRoutes{m: map[string]plugins.Route{
		spareReq.RouteID: at(spareReq), spareMsg.RouteID: at(spareMsg)}}, marked: marked}
	r.s.ext.Routing, r.s.ext.NotifyPrefs, r.s.ext.Notes, r.s.ext.Users = &Routing{}, &memNotifyPrefs{}, spareNotes{}, spareAudit{rows: rows}
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: hostOffOwner, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
	c := toolCaller{asker: attention.Asker{MirrorHost: hostOffHost, MirrorSession: sid}}
	if ids, _, covered := r.s.stepUpCoverage(ctx, hostOffHost, c); !covered || len(ids) == 0 {
		t.Fatalf("CONTROL: the machine is not covered by its host officer (%v %v)", ids, covered)
	}

	out, gated := r.s.hostStepUpGate(ctx, hostOffHost, c, routeReplyToolName, spareArgs(spareMsg))
	if !gated || !strings.Contains(out, "web UI") {
		t.Fatalf("an outside sender's reply on a host officer's machine: gated %v %s, want the card", gated, out)
	}
	if len(*rows) != 0 || len(*marked) != 0 {
		t.Fatalf("the carded reply audited %d row(s) and recorded %v", len(*rows), *marked)
	}

	out, gated = r.s.hostStepUpGate(ctx, hostOffHost, c, routeReplyToolName, spareArgs(spareReq))
	if !gated || strings.Contains(out, "web UI") || !strings.Contains(out, "no such route") {
		t.Fatalf("the session's own request reply on a host officer's machine: gated %v %s, want the tool run by the gate", gated, out)
	}
	if len(*marked) != 1 || !(*marked)[0] {
		t.Fatalf("the spared answer reached the store marked %v, want [true]", *marked)
	}
	if len(*rows) != 1 || (*rows)[0].detail["destination"] != "request" {
		t.Fatalf("the spared reply's audit rows: %+v", *rows)
	}
}

// TestANoAnswerTheToolRefusesIsNoSkippedCard (REGRESSION: red before, when each but the
// reference task's left an audit row of a skipped card): no_answer on a route that has no such
// ending, or beside decline, runs to the tool's refusal, with no card and no row.
func TestANoAnswerTheToolRefusesIsNoSkippedCard(t *testing.T) {
	r := newSpareRig(t)
	for name, c := range map[string]struct {
		rt   plugins.Route
		more string
	}{
		"a one-way route": {spareOneWay, ""}, "a request": {spareReq, ""}, "a task": {spareTask, ""},
		"a reference task": {spareRef, ""}, "a message, with decline": {spareMsg, `,"decline":true`},
	} {
		*r.rows = nil
		args := `{"route_id":"` + c.rt.RouteID + `","body":"thanks","no_answer":true` + c.more + `}`
		if got := r.s.routeReplySpared(r.ctx, spareCaller(spareSID), args, true); got != routeSparedRefused || len(*r.rows) != 0 {
			t.Errorf("%s: %v, audited %+v; want the tool's refusal and no row", name, got, *r.rows)
		}
	}
}

// TestHandingATaskBackNeedsNoCardWhateverTheTaskIs: a decline reaches only the
// owner's own card, so with the switch on it files no confirmation, on a
// reference task too, whose ANSWER still does (the control), and its audit row
// says where it went. It is still only for the session the route was sent to.
func TestHandingATaskBackNeedsNoCardWhateverTheTaskIs(t *testing.T) {
	r := newSpareRig(t)
	c := toolCaller{asker: attention.Asker{MirrorHost: spareHost, MirrorSession: spareSID}}
	args := func(rt plugins.Route, decline bool) string {
		return `{"route_id":"` + rt.RouteID + `","body":"not mine","decline":` + map[bool]string{true: "true", false: "false"}[decline] + `}`
	}
	if got := r.s.routeReplySpared(r.ctx, c, args(spareRef, false), true); got != routeCarded {
		t.Fatalf("CONTROL: an answer on a reference task: %v, want its card", got)
	}
	for _, rt := range []plugins.Route{spareTask, spareRef} {
		*r.rows = nil
		if got := r.s.routeReplySpared(r.ctx, c, args(rt, true), true); got != routeSparedBySwitch {
			t.Errorf("handing task %d back: %v, want no card", rt.TaskID, got)
		}
		if len(*r.rows) != 1 || (*r.rows)[0].detail["destination"] != "decline" {
			t.Errorf("task %d: the audit rows: %+v", rt.TaskID, *r.rows)
		}
	}
	// A message handed back reaches only the chief; an ANSWER to it, which may
	// reach its sender, is carded.
	if got := r.s.routeReplySpared(r.ctx, c, args(spareMsg, false), true); got != routeCarded {
		t.Errorf("CONTROL: an answer to a plugin message: %v, want its card", got)
	}
	if got := r.s.routeReplySpared(r.ctx, c, args(spareMsg, true), true); got != routeSparedBySwitch {
		t.Errorf("handing a plugin message back: %v, want no card", got)
	}
	// A message said to need no answer sends nothing. A task has no such ending.
	none := func(rt plugins.Route) string {
		return `{"route_id":"` + rt.RouteID + `","body":"thanks","no_answer":true}`
	}
	*r.rows = nil
	if got := r.s.routeReplySpared(r.ctx, c, none(spareMsg), true); got != routeSparedBySwitch || len(*r.rows) != 1 || (*r.rows)[0].detail["destination"] != "no_answer" {
		t.Errorf("a message that needs no answer: %v, audited %+v; want no card", got, *r.rows)
	}
	c.asker.MirrorSession = spareOther
	if got := r.s.routeReplySpared(r.ctx, c, args(spareRef, true), true); got != routeCarded {
		t.Errorf("another session handing it back: %v, want its card", got)
	}
}
