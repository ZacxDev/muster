package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/prroute"
	"github.com/ZacxDev/muster/internal/sendqueue"
)

// THE CHIEF ROUTES A TASK OR A MESSAGE BY AN EXACT IDENTIFIER ONLY
// (route_exact_target.go), through the real server and Postgres: a pull
// request or branch the item names that a session created or pushed
// (session_prs), or a session linked to the task as working or creating it
// (task_sessions). Anything else — the chief's pick by words — is refused and
// put in front of the owner. And A ROUTE TO A BUSY SESSION WAITS FOR IT
// (plugins.waitForPaste) instead of being cancelled at its deadline.
//
// Two windows on host tower: @4 runs routeSID, @5 runs otherRouteSID. Every
// repository, pull request and title is invented.

const (
	exRepo     = "acme-labs/widget-api"
	exPROther  = 4001 // the pull request routeSID authored
	exPRTarget = 4002 // the pull request otherRouteSID authored, the one the task names
)

// newExactRouteFixture is the route fixture with both windows online, the
// owner's attention queue (where an unresolved item goes) and pull-request
// authorship (session_prs) wired.
func newExactRouteFixture(t *testing.T) *routeFixture {
	t.Helper()
	f := newRouteFixture(t)
	f.srv.ext.Attention = attention.NewPG(f.pool)
	f.srv.ext.PRSessions = f.plugins
	f.srv.ext.ChiefDispatch = f.plugins
	f.mirror.set(func(m *routeMirror) { m.otherSession = otherRouteSID })
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM session_prs WHERE owner_id = $1`, f.owner)
	})
	return f
}

// authored records that session sid created pull request pr of exRepo.
func (f *routeFixture) authored(t *testing.T, sid string, pr int64) {
	t.Helper()
	if _, err := f.plugins.RecordPRSession(f.asOwner, sid, "tower", prroute.Signal{Kind: prroute.KindPRCreate, Repo: exRepo, PR: pr}); err != nil {
		t.Fatal(err)
	}
}

// linkTask links session sid to task n with role, as muster does when a
// session reads, works or files it.
func (f *routeFixture) linkTask(t *testing.T, n notes.Note, sid, role string) {
	t.Helper()
	if _, _, err := f.srv.ext.Notes.LinkSession(f.asOwner, n.ID, notes.SessionLink{SessionID: sid, Role: role}, false); err != nil {
		t.Fatal(err)
	}
}

// taskWith files one owner's task with title, body and tags.
func (f *routeFixture) taskWith(t *testing.T, title, body string, tags ...string) notes.Note {
	t.Helper()
	n, err := f.srv.ext.Notes.Create(f.asOwner, notes.Note{Title: title, Body: body, Status: "open", Tags: tags})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// chiefRoute is route_to_session through the chief's own dispatch.
func (f *routeFixture) chiefRoute(t *testing.T, args string) string {
	t.Helper()
	return f.srv.AgentToolDispatch(f.asOwner, f.chief)("route_to_session", args)
}

// routesOf is every route target the owner has (target_key, oldest first).
func (f *routeFixture) routeTargets(t *testing.T) []string {
	t.Helper()
	rows, err := f.pool.Query(authz.System(context.Background()), `SELECT target_key FROM session_routes WHERE owner_id = $1 ORDER BY id`, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		out = append(out, k)
	}
	return out
}

// taskAsks is the open asks naming task n's id, their questions.
func (f *routeFixture) taskAsks(t *testing.T, n notes.Note) []string {
	t.Helper()
	asks, err := f.srv.ext.Attention.OpenForTask(f.asOwner, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range asks {
		out = append(out, a.Question)
	}
	return out
}

// refusal is a route_to_session refusal's fields.
type exactRefusal struct {
	Refused    string   `json:"refused"`
	Error      string   `json:"error"`
	Candidates []string `json:"candidates"`
}

// exactSurfaced ends a no_exact_target refusal muster put in front of the owner.
const exactSurfaced = " muster has put it in front of your owner to decide: do nothing more with it (do not route it, file it or raise it again)."

// surfaced reports whether r says muster put the item in front of the owner.
func (r exactRefusal) surfaced() bool { return strings.HasSuffix(r.Error, exactSurfaced) }

func parseRefusal(t *testing.T, text string) exactRefusal {
	t.Helper()
	var r exactRefusal
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		t.Fatalf("not JSON: %s", text)
	}
	return r
}

// TestAWordOnlyTaskRouteIsRefusedAndPutInFrontOfTheOwner (REGRESSION): a task
// no pull request, branch or task link names — the chief picked a session by
// its words — is routed NOWHERE, with or without the chief's subject, and
// muster raises the owner's "Task #N needs you" card itself, saying why.
func TestAWordOnlyTaskRouteIsRefusedAndPutInFrontOfTheOwner(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Rotate the desktop wallpaper hourly", "Pick a new wallpaper every hour.")
	id := strconv.FormatInt(n.ID, 10)
	wantErr := "no exact identifier names exactly one live session for this task (no pull request, branch or task link " +
		"names a live session), so muster routes it nowhere: focus titles, folder names and other words are never a target." +
		exactSurfaced
	for name, args := range map[string]string{
		"the chief's pick": `{"task_id":` + id + `,"subject":"mirror:` + routeSID + `"}`,
		"no subject":       `{"task_id":` + id + `}`,
	} {
		text := f.chiefRoute(t, args)
		r := parseRefusal(t, text)
		if r.Refused != RefusedNoExactTarget || r.Error != wantErr || !isToolErr(text) {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if got := f.routeTargets(t); len(got) != 0 {
		t.Fatalf("a word-only task was routed to %v", got)
	}
	asks := f.taskAsks(t, n)
	wantQ := "Task #" + id + " needs you: Rotate the desktop wallpaper hourly\n\nYour chief's note: muster could not tell " +
		"which session is on this task: no pull request, branch or task link names a live session."
	if len(asks) == 0 || len(asks[0]) < len(wantQ) || asks[0][:len(wantQ)] != wantQ {
		t.Fatalf("the owner's card: %q\nwant it to begin %q", asks, wantQ)
	}
}

// TestAnAmbiguousTaskRouteIsRefusedAndPutInFrontOfTheOwner (REGRESSION): two
// online sessions both worked the task — two exact candidates — so muster
// picks neither, names both, and asks the owner.
func TestAnAmbiguousTaskRouteIsRefusedAndPutInFrontOfTheOwner(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Bump the widget client", "Bump it.")
	f.linkTask(t, n, routeSID, notes.RoleWorked)
	f.linkTask(t, n, otherRouteSID, notes.RoleWorked)
	r := parseRefusal(t, f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`,"subject":"mirror:`+routeSID+`"}`))
	if r.Refused != RefusedNoExactTarget || !r.surfaced() || len(r.Candidates) != 2 ||
		r.Candidates[0] != "mirror:"+routeSID || r.Candidates[1] != "mirror:"+otherRouteSID {
		t.Fatalf("refusal: %+v", r)
	}
	if got := f.routeTargets(t); len(got) != 0 {
		t.Fatalf("an ambiguous task was routed to %v", got)
	}
	if asks := f.taskAsks(t, n); len(asks) != 1 {
		t.Fatalf("the owner's cards: %q, want 1", asks)
	}
}

// TestAPullRequestTaskGoesToItsAuthorNotTheChiefsWordPick (REGRESSION, the
// review-follow-up shape): routeSID authored exRepo#4001, otherRouteSID
// authored exRepo#4002, and the task is a follow-up for #4002. The chief's pick
// of routeSID (same repository, closer words) is refused naming the exact
// target; with no subject the task goes to otherRouteSID.
func TestAPullRequestTaskGoesToItsAuthorNotTheChiefsWordPick(t *testing.T) {
	f := newExactRouteFixture(t)
	f.authored(t, routeSID, exPROther)
	f.authored(t, otherRouteSID, exPRTarget)
	n := f.taskWith(t, "Review follow-up for "+exRepo+"#"+strconv.FormatInt(exPRTarget, 10),
		"Address the widget-api review comments on "+exRepo+"#"+strconv.FormatInt(exPRTarget, 10)+".")
	id := strconv.FormatInt(n.ID, 10)
	r := parseRefusal(t, f.chiefRoute(t, `{"task_id":`+id+`,"subject":"mirror:`+routeSID+`"}`))
	want := "muster resolves this task to mirror:" + otherRouteSID + " (pull request or branch " + exRepo + "#" +
		strconv.FormatInt(exPRTarget, 10) + "), not mirror:" + routeSID + ": route it there, or omit subject"
	if r.Refused != RefusedNotExactTarget || len(r.Candidates) != 1 || r.Candidates[0] != "mirror:"+otherRouteSID || r.Error != want {
		t.Fatalf("the chief's word pick: %+v", r)
	}
	if got := f.routeTargets(t); len(got) != 0 {
		t.Fatalf("the word pick was routed to %v", got)
	}
	text := f.chiefRoute(t, `{"task_id":`+id+`}`)
	if refusedAs(text) != "" {
		t.Fatalf("no subject: %s", text)
	}
	if got := f.routeTargets(t); len(got) != 1 || got[0] != otherRouteSID {
		t.Fatalf("routed to %v, want [%s]", got, otherRouteSID)
	}
}

// TestALinkedTaskGoesToTheSessionThatWorkedIt (REGRESSION): routeSID worked
// the task; otherRouteSID only READ it, which is no link for routing. With no
// subject the task goes to routeSID.
func TestALinkedTaskGoesToTheSessionThatWorkedIt(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Renew the staging certificate", "It expires soon.")
	f.linkTask(t, n, routeSID, notes.RoleWorked)
	f.linkTask(t, n, otherRouteSID, notes.RoleRead)
	if text := f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`}`); refusedAs(text) != "" {
		t.Fatalf("route: %s", text)
	}
	if got := f.routeTargets(t); len(got) != 1 || got[0] != routeSID {
		t.Fatalf("routed to %v, want [%s]", got, routeSID)
	}
}

// TestAnArcTaggedTaskThatNothingElseNamesAsksTheOwner: muster's server has no
// cairn client, so an arc tag resolves nothing here; the card says so.
func TestAnArcTaggedTaskThatNothingElseNamesAsksTheOwner(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Rotate the desktop wallpaper hourly", "Pick a new wallpaper every hour.", "arc:wallpaper-rotation")
	r := parseRefusal(t, f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`}`))
	want := "no exact identifier names exactly one live session for this task (no pull request, branch or task link names a " +
		"live session; its arc:wallpaper-rotation cannot be resolved here (muster's server has no cairn client)), so muster " +
		"routes it nowhere: focus titles, folder names and other words are never a target." + exactSurfaced
	if r.Refused != RefusedNoExactTarget || r.Error != want {
		t.Fatalf("refusal: %+v", r)
	}
	if asks := f.taskAsks(t, n); len(asks) != 1 {
		t.Fatalf("the owner's cards: %q, want 1", asks)
	}
}

// TestAWordOnlyMessageRouteIsRefusedAndAsked (REGRESSION): a plugin message
// naming no pull request or branch a session authored is routed nowhere;
// muster raises its one ask for the message, saying why.
func TestAWordOnlyMessageRouteIsRefusedAndAsked(t *testing.T) {
	f := newExactRouteFixture(t)
	m := f.gatedFixture.deliveredMessage(t, f.owner, f.chief.ID, "exact-word-only")
	r := parseRefusal(t, f.chiefRoute(t, routeArgs(m, "mirror:"+routeSID)))
	if r.Refused != RefusedNoExactTarget || !r.surfaced() {
		t.Fatalf("refusal: %+v", r)
	}
	if got := f.routeTargets(t); len(got) != 0 {
		t.Fatalf("a word-only message was routed to %v", got)
	}
	var q string
	if err := f.pool.QueryRow(f.asOwner, `SELECT question FROM attention_asks WHERE plugin_message_id = $1 AND status = 'open'`,
		m.ID).Scan(&q); err != nil {
		t.Fatalf("the message's ask: %v", err)
	}
	want := "Example inbox: someone@example.test (unverified)\n\nNot routed to a session: no pull request, branch " +
		"or task link names a live session. muster routes a message only to a session a pull request or branch it names " +
		"points to, or to the one live session on a repository it names.\n\nFrom: "
	if len(q) < len(want) || q[:len(want)] != want {
		t.Fatalf("the ask:\n got %q\nwant it to begin %q", q, want)
	}
}

// TestAMessageNamingAPullRequestGoesToItsAuthor: the message names
// exRepo#4002, which otherRouteSID authored; with no subject it goes there.
func TestAMessageNamingAPullRequestGoesToItsAuthor(t *testing.T) {
	f := newExactRouteFixture(t)
	f.authored(t, routeSID, exPROther)
	f.authored(t, otherRouteSID, exPRTarget)
	_, m := f.pluginMessageWith(t, "exact-pr-message", "Re: "+exRepo+"#"+strconv.FormatInt(exPRTarget, 10), "Looks good, one nit.")
	if text := f.chiefRoute(t, `{"message_id":`+strconv.FormatInt(m.ID, 10)+`}`); refusedAs(text) != "" {
		t.Fatalf("route: %s", text)
	}
	if got := f.routeTargets(t); len(got) != 1 || got[0] != otherRouteSID {
		t.Fatalf("routed to %v, want [%s]", got, otherRouteSID)
	}
}

// pluginMessageWith stores one message with subject and body through the
// owner's first plugin and records it delivered to the chief.
func (f *routeFixture) pluginMessageWith(t *testing.T, external, subject, body string) (plugins.Plugin, plugins.Message) {
	t.Helper()
	seed := f.deliveredMessage(t, f.owner, f.chief.ID, external+"-seed") // creates the plugin on first use
	m, _, err := f.plugins.Submit(f.asOwner, seed.PluginID, plugins.MessageIn{ExternalID: external, Sender: "someone@example.test",
		Subject: subject, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := f.plugins.BeginDelivery(f.asOwner, m.ID, f.chief.ID); err != nil || !ok {
		t.Fatalf("begin delivery: %v %v", ok, err)
	}
	if ok, err := f.plugins.RecordDelivery(f.asOwner, m.ID, f.chief.ID, plugins.StatusDelivered); err != nil || !ok {
		t.Fatalf("record delivery: %v %v", ok, err)
	}
	p, err := f.plugins.Plugin(f.asOwner, m.PluginID)
	if err != nil {
		t.Fatal(err)
	}
	return p, m
}

// TestARouteToABusySessionWaitsAndIsDeliveredWhenItFrees (REGRESSION): the
// session stays busy past the route's deadline. The deadline MOVES instead of
// cancelling the queued paste; once the session is idle the paste goes in;
// and the session still gets RouteWaitStep to answer after it.
func TestARouteToABusySessionWaitsAndIsDeliveredWhenItFrees(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Rebuild the search index", "It is stale.")
	f.linkTask(t, n, routeSID, notes.RoleWorked)
	now := time.Now()
	f.srv.sendQueueClock = func() time.Time { return now }
	f.mirror.set(func(m *routeMirror) {
		m.state = &mirror.AgentState{Status: mirror.StatusBusy, Since: 1000, Observed: now}
	})
	text := f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`,"subject":"mirror:`+routeSID+`"}`)
	var res struct {
		RouteID string `json:"route_id"`
	}
	if err := json.Unmarshal([]byte(text), &res); err != nil || res.RouteID == "" {
		t.Fatalf("route: %s", text)
	}
	id := res.RouteID
	r := f.routeState(t, id)
	d := f.srv.newSendQueueDispatcher()
	if _, err := d.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.mirror.pastes() != 0 {
		t.Fatal("pasted into a busy session")
	}

	// Busy past the deadline: not timed out, the paste still queued, the
	// deadline moved about RouteWaitStep ahead.
	deadlinePassed(t, id)
	if k, err := f.srv.RouteTimeoutPass(context.Background()); err != nil || k != 0 {
		t.Fatalf("a busy session's route: %d timed out (%v), want 0", k, err)
	}
	waited := f.routeState(t, id)
	if waited.State != plugins.RouteRouted || f.queueRow(t, *r.SendQueueID).State != sendqueue.Queued {
		t.Fatalf("after the deadline: route %s, paste %s; want routed and queued", waited.State, f.queueRow(t, *r.SendQueueID).State)
	}
	if ahead := time.Until(waited.TimeoutAt); ahead < plugins.RouteWaitStep-time.Minute || ahead > plugins.RouteWaitStep+time.Minute {
		t.Fatalf("the deadline moved to %s from now, want about %s", ahead, plugins.RouteWaitStep)
	}

	// The session frees up: the paste goes in.
	f.mirror.set(func(m *routeMirror) {
		m.state = &mirror.AgentState{Status: mirror.StatusIdle, Since: 1000, Observed: now.Add(-10 * time.Second)}
	})
	now = now.Add(f.srv.sendQueueIdle())
	if _, err := d.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.mirror.pastes() != 1 || f.queueRow(t, *r.SendQueueID).State != sendqueue.Sent {
		t.Fatalf("once idle: %d paste(s), row %s; want 1 and sent", f.mirror.pastes(), f.queueRow(t, *r.SendQueueID).State)
	}

	// Its moved deadline passes right after the paste: the session still
	// has RouteWaitStep from the paste to answer.
	deadlinePassed(t, id)
	if k, err := f.srv.RouteTimeoutPass(context.Background()); err != nil || k != 0 {
		t.Fatalf("just after the paste: %d timed out (%v), want 0", k, err)
	}
	if r := f.routeState(t, id); r.State != plugins.RouteRouted {
		t.Fatalf("just after the paste: %s, want routed", r.State)
	}
}

// TestARouteStillQueuedAtTheGiveUpTimesOutUndelivered: a paste still queued a
// day after its route was made times out as before — cancelled, "never
// delivered" — and its hand-back is owed. An INVARIANT GUARD (green before
// the wait existed too): the wait is bounded.
func TestARouteStillQueuedAtTheGiveUpTimesOutUndelivered(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Rebuild the search index", "It is stale.")
	f.linkTask(t, n, routeSID, notes.RoleWorked)
	text := f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`,"subject":"mirror:`+routeSID+`"}`)
	var res struct {
		RouteID string `json:"route_id"`
	}
	if err := json.Unmarshal([]byte(text), &res); err != nil || res.RouteID == "" {
		t.Fatalf("route: %s", text)
	}
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE session_routes SET created_at = now() - interval '25 hours',
		timeout_at = now() - interval '1 minute' WHERE route_id = '`+res.RouteID+`'`)
	if k, err := f.srv.RouteTimeoutPass(context.Background()); err != nil || k < 1 {
		t.Fatalf("past the give-up: %d timed out (%v), want at least 1", k, err)
	}
	r := f.routeState(t, res.RouteID)
	if r.State != plugins.RouteTimedOut || r.Error != plugins.RouteNeverDeliveredError {
		t.Fatalf("the route: %s %q", r.State, r.Error)
	}
	if it := f.queueRow(t, *r.SendQueueID); it.State != sendqueue.Cancelled {
		t.Fatalf("the paste: %s, want cancelled", it.State)
	}
}

// deadlinePassed moves route id's deadline a minute into the past and leaves
// its creation alone, so the route is still within RouteQueueGiveUp
// (pastDeadline moves both).
func deadlinePassed(t *testing.T, id string) {
	t.Helper()
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE session_routes SET timeout_at = now() - interval '1 minute' WHERE route_id = '`+id+`'`)
}
